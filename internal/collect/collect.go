// Package collect is the execution layer: the phase drivers that reach a live
// box, the parsers that turn a script's stdout into an artifact, and the run
// layout that owns where the artifacts land.
//
// It is the port of the Python collector's live half (probe, bench, soak) plus
// its run layout and ledger. Four rules carry over verbatim, because they are
// what makes an artifact trustworthy:
//
//   - Absence is never zero. A box that answers nothing gets a `skip` with a
//     reason; it never gets a fabricated number.
//   - Every artifact is written by internal/artifact, so a Go-produced tree and
//     a Python-produced tree are byte-comparable.
//   - Every command is recorded. run.json carries `{name, cmd, rc, ms, ok,
//     transport, truncated, redacted, bytes}` for each call, so a number can be
//     traced to the call that produced it.
//   - An artifact that fails to write is a named failure on the phase, never a
//     silently missing file.
//
// The analysis half (map, verify, report, fleet, design, equipment) stays
// Python by decision: a run must stay re-gatable from its artifacts alone, and
// the gate set is data, not a compiled binary.
package collect

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/sk1nt/fade-fabric/internal/artifact"
	"github.com/sk1nt/fade-fabric/internal/probe"
	"github.com/sk1nt/fade-fabric/internal/spec"
	"github.com/sk1nt/fade-fabric/internal/transports"
)

// Payload schemas. The suffix is the contract: a Go-produced artifact keeps
// `facts.v1` while both binaries exist, and the bump to `facts.v2` is the
// cutover act, so a committed tree never has to say which runtime wrote it by
// inspection.
const (
	FactsSchema = "fade-fabric.facts.v1"
	BenchSchema = "fade-fabric.bench.v1"
	NosSchema   = "fade-fabric.nos.v1"
	RunSchema   = "fade-fabric.run.v1"
	StateSchema = "fade-fabric.state.v1"
)

// UTCNow is the timestamp format every artifact uses: second resolution, UTC,
// the Z suffix Python's strftime writes.
func UTCNow() string { return time.Now().UTC().Format("2006-01-02T15:04:05Z") }

// Layout owns one immutable run directory.
type Layout struct {
	Root  string
	Day   string
	RunID string
}

// NewLayout picks the day and runid from the clock, as `fab` does.
func NewLayout(root, runid string) Layout {
	now := time.Now().UTC()
	if runid == "" {
		runid = now.Format("150405")
	}
	return Layout{Root: root, Day: now.Format("2006-01-02"), RunID: runid}
}

// ForRun reopens an existing run, which is what the parity gate uses: a pinned
// day and runid make the run's paths arguments instead of a clock.
func ForRun(root, day, runid string) Layout { return Layout{Root: root, Day: day, RunID: runid} }

// DirFor is `<root>/<day>/<target>-<runid>`.
func (l Layout) DirFor(target string) string {
	return filepath.Join(l.Root, l.Day, target+"-"+l.RunID)
}

// Artifact is one file inside a target's directory.
func (l Layout) Artifact(target, name string) string { return filepath.Join(l.DirFor(target), name) }

// Ledger is the results root's append-only one-line-per-run index, the file `fab
// status` reads with no inventory present: `RunLayout.ledger` is `root / "ledger.jsonl"`.
func (l Layout) Ledger() string { return filepath.Join(l.Root, "ledger.jsonl") }

// AppendLedger writes one line: sorted keys, one `ts` first.
func (l Layout) AppendLedger(row map[string]any) error {
	line := map[string]any{"ts": UTCNow()}
	for k, v := range row {
		line[k] = v
	}
	raw, err := artifact.Encode(line)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(l.Ledger()), 0o755); err != nil {
		return err
	}
	fh, err := os.OpenFile(l.Ledger(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer fh.Close()
	_, err = fh.Write(raw)
	return err
}

// PhaseState is one phase's record.
type PhaseState struct {
	Status     string // pending | running | done | failed | blocked
	Verdict    string // pass | fail | skip | ""
	Artifacts  []string
	Reason     string
	Detail     map[string]any
	FinishedAt string
}

func (p PhaseState) toMap() map[string]any {
	artifacts := make([]any, 0, len(p.Artifacts))
	for _, a := range p.Artifacts {
		artifacts = append(artifacts, a)
	}
	detail := p.Detail
	if detail == nil {
		detail = map[string]any{}
	}
	return map[string]any{
		"status":      p.Status,
		"verdict":     nilIfBlank(p.Verdict),
		"artifacts":   artifacts,
		"reason":      nilIfBlank(p.Reason),
		"detail":      detail,
		"finished_at": nilIfBlank(p.FinishedAt),
	}
}

// RecordState is the argument set of RunState.Record.
type RecordState struct {
	Status    string
	Verdict   string
	Artifacts []string
	Reason    string
	Detail    map[string]any
}

// RunState is one target's phase ledger, the payload of `state.json`.
type RunState struct {
	Target    string
	Day       string
	RunID     string
	Phases    map[string]PhaseState
	UpdatedAt string
}

// NewRunState is an empty ledger for a run.
func NewRunState(target, day, runid string) *RunState {
	return &RunState{Target: target, Day: day, RunID: runid, Phases: map[string]PhaseState{}, UpdatedAt: UTCNow()}
}

// LoadState reads an existing ledger, or starts one when the file is absent.
func LoadState(path, target, day, runid string) (*RunState, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return NewRunState(target, day, runid), nil
		}
		return nil, err
	}
	doc, err := artifact.Decode(raw)
	if err != nil {
		return nil, err
	}
	root, ok := doc.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("state: %s is not an object", path)
	}
	s := NewRunState(anyText(root["target"]), anyText(root["day"]), anyText(root["runid"]))
	s.UpdatedAt = anyText(root["updated_at"])
	phases, _ := root["phases"].(map[string]any)
	for name, row := range phases {
		ph, _ := row.(map[string]any)
		state := PhaseState{
			Status:     anyText(ph["status"]),
			Verdict:    anyText(ph["verdict"]),
			Reason:     anyText(ph["reason"]),
			FinishedAt: anyText(ph["finished_at"]),
			Detail:     map[string]any{},
		}
		for _, item := range asList(ph["artifacts"]) {
			state.Artifacts = append(state.Artifacts, anyText(item))
		}
		if detail, ok := ph["detail"].(map[string]any); ok {
			state.Detail = detail
		}
		s.Phases[name] = state
	}
	return s, nil
}

// Record writes one phase's verdict. Artifacts accumulate without duplicates,
// and a detail map merges rather than replaces, so a later phase can add to a
// measurement without erasing the producer's own counts.
func (s *RunState) Record(name string, rec RecordState) {
	ph := s.Phases[name]
	ph.Status = rec.Status
	if rec.Verdict != "" {
		ph.Verdict = rec.Verdict
	}
	if len(rec.Artifacts) > 0 {
		seen := map[string]bool{}
		merged := []string{}
		for _, a := range append(append([]string{}, ph.Artifacts...), rec.Artifacts...) {
			if !seen[a] {
				seen[a] = true
				merged = append(merged, a)
			}
		}
		ph.Artifacts = merged
	}
	ph.Reason = rec.Reason
	if ph.Detail == nil {
		ph.Detail = map[string]any{}
	}
	for k, v := range rec.Detail {
		ph.Detail[k] = v
	}
	ph.FinishedAt = UTCNow()
	s.Phases[name] = ph
}

// Save writes the ledger through the canonical writer.
func (s *RunState) Save(path string) error {
	s.UpdatedAt = UTCNow()
	phases := map[string]any{}
	for name, ph := range s.Phases {
		phases[name] = ph.toMap()
	}
	return WriteJSON(path, map[string]any{
		"schema":     StateSchema,
		"target":     s.Target,
		"day":        s.Day,
		"runid":      s.RunID,
		"updated_at": s.UpdatedAt,
		"phases":     phases,
	})
}

// TargetResult is one target's collection.
type TargetResult struct {
	Target string
	Facts  map[string]any
	Nos    map[string]any
	Log    []map[string]any
	Status string
	Reason string
}

// CollectOpts are the knobs of the inventory phase.
type CollectOpts struct {
	Probes   []string
	Vendors  map[string]any
	CTLDir   string
	Timeout  int
	Parallel int
}

// ParseFacts accepts a JSON object from a stdout that may carry a shell
// preamble: a login banner, a locale warning, a `mesg` nag. The preamble is
// skipped, the document is not.
func ParseFacts(stdout string) map[string]any {
	text := strings.TrimSpace(stdout)
	if v, err := artifact.Decode([]byte(text)); err == nil {
		if obj, ok := v.(map[string]any); ok {
			return obj
		}
	}
	unparseable := func(detail string) map[string]any {
		return map[string]any{
			"schema": FactsSchema, "sections": map[string]any{},
			"_parse_error": detail,
		}
	}
	start := strings.Index(text, `{"schema"`)
	if start < 0 {
		start = strings.Index(text, "{")
	}
	if start < 0 {
		return unparseable(clip(text, 400))
	}
	v, err := artifact.Decode([]byte(text[start:]))
	if err != nil {
		return unparseable(fmt.Sprintf("%v: %s", err, clip(text, 300)))
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return unparseable("the document is not an object: " + clip(text, 300))
	}
	return obj
}

// MergeSections folds one probe's sections into the facts built so far. Two
// probes that both fill `gpu` merge their data keys; a parse error joins a list,
// never overwrites.
func MergeSections(base, extra map[string]any) map[string]any {
	if len(base) == 0 {
		return extra
	}
	if errText, present := extra["_parse_error"]; present {
		base["_parse_errors"] = append(asList(base["_parse_errors"]), errText)
		return base
	}
	sections, _ := base["sections"].(map[string]any)
	if sections == nil {
		sections = map[string]any{}
	}
	incoming, _ := extra["sections"].(map[string]any)
	for name, row := range incoming {
		if existing, seen := sections[name]; seen {
			merged, _ := existing.(map[string]any)
			if merged == nil {
				merged = map[string]any{}
			}
			data := map[string]any{}
			if old, ok := merged["data"].(map[string]any); ok {
				for k, v := range old {
					data[k] = v
				}
			}
			newRow, _ := row.(map[string]any)
			if add, ok := newRow["data"].(map[string]any); ok {
				for k, v := range add {
					data[k] = v
				}
			}
			merged["data"] = data
			sections[name] = merged
			continue
		}
		sections[name] = row
	}
	base["sections"] = sections
	return base
}

// CollectTarget runs the shell census and the vendor captures on one target.
func CollectTarget(t spec.Target, opts CollectOpts, subs map[string]string) *TargetResult {
	log := []map[string]any{}
	facts := map[string]any{}
	nos := map[string]any{}
	probes := opts.Probes
	if len(probes) == 0 {
		probes = probe.Probes
	}
	pagerMode, pagerText := "none", ""
	_, vendorKnown := opts.Vendors[t.Vendor]
	if t.Vendor != "" && vendorKnown {
		pagerMode, pagerText = spec.PagerStyle(opts.Vendors, t.Vendor)
	}
	transport, err := transports.Open(t, opts.CTLDir, pagerMode, pagerText, opts.Timeout)
	if err != nil {
		return &TargetResult{
			Target: t.Name, Status: "skip",
			Reason: fmt.Sprintf("transport open failed: %v", err),
		}
	}
	defer transport.Close()

	if t.Transport == "local" || t.Transport == "ssh-sh" {
		for _, name := range probes {
			text, known := probe.Text("probe", name)
			if !known {
				log = append(log, transports.Exec{
					Name: name, RC: 127, Text: "no probe " + name + "; known: " + strings.Join(probe.Probes, ", "),
					Transport: transport.Kind(),
				}.ToDict())
				continue
			}
			row := transport.Script(name, text, "sh -s")
			log = append(log, row.ToDict())
			facts = MergeSections(facts, ParseFacts(row.Text))
		}
	}
	if vendorKnown {
		nos = collectVendor(t, transport, opts.Vendors, &log, subs)
	}

	sections, _ := facts["sections"].(map[string]any)
	anyOK := false
	for _, row := range sections {
		if r, ok := row.(map[string]any); ok && anyText(r["status"]) == "ok" {
			anyOK = true
			break
		}
	}
	commands, _ := nos["commands"].(map[string]any)
	status, reason := "ok", ""
	if !(len(sections) > 0 && anyOK) {
		if len(commands) == 0 {
			status, reason = "skip", "no section collected: probe output was empty or unparseable"
		}
	}
	if parseErr, present := facts["_parse_error"]; present {
		reason = anyText(parseErr)
	}
	return &TargetResult{Target: t.Name, Facts: facts, Nos: nos, Log: log, Status: status, Reason: reason}
}

func collectVendor(
	t spec.Target,
	transport transports.Transport,
	vendors map[string]any,
	log *[]map[string]any,
	subs map[string]string,
) map[string]any {
	template, err := spec.TemplateCommands(vendors, t.Vendor)
	if err != nil {
		return map[string]any{}
	}
	if subs == nil {
		subs = t.Fills(nil)
	}
	commands := map[string]any{}
	for _, key := range sortedKeys(template) {
		entry := template[key]
		cmd, err := spec.FillTemplate(anyText(entry["cmd"]), subs)
		if err != nil {
			commands[key] = map[string]any{"ok": false, "rc": nil, "text": "", "skipped": err.Error()}
			continue
		}
		row := transport.Run(key, cmd, transports.RunOpts{Redact: anyText(entry["redact"]) != ""})
		*log = append(*log, row.ToDict())
		commands[key] = map[string]any{
			"ok": row.Ok(), "rc": row.RC, "text": row.Text, "section": entry["section"],
		}
	}
	return map[string]any{
		"schema":      NosSchema,
		"vendor":      t.Vendor,
		"transport":   t.Transport,
		"detect":      spec.VendorDetect(vendors, t.Vendor),
		"commands":    commands,
		"unavailable": spec.VendorUnavailable(vendors, t.Vendor),
	}
}

// Collect runs the inventory phase over a fan-out, then writes each target's
// artifacts, ledger row and phase record.
func Collect(targets []spec.Target, layout Layout, opts CollectOpts) map[string]*TargetResult {
	parallel := opts.Parallel
	if parallel < 1 {
		parallel = 1
	}
	results := map[string]*TargetResult{}
	var mu sync.Mutex
	sem := make(chan struct{}, parallel)
	var wg sync.WaitGroup
	for _, t := range targets {
		wg.Add(1)
		go func(t spec.Target) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			result := CollectTarget(t, opts, t.Fills(nil))
			mu.Lock()
			results[t.Name] = result
			mu.Unlock()
		}(t)
	}
	wg.Wait()

	collectors := collectedCollectors(opts.Probes)
	for _, t := range targets {
		result := results[t.Name]
		dir := layout.DirFor(t.Name)
		record := func(name string, payload map[string]any) {
			if err := WriteJSON(filepath.Join(dir, name), payload); err != nil {
				result.Status = "fail"
				result.Reason = fmt.Sprintf("artifact write failed for %s: %v", name, err)
			}
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			result.Status = "fail"
			result.Reason = fmt.Sprintf("%s: %v", dir, err)
			continue
		}
		facts := result.Facts
		if len(facts) == 0 {
			facts = map[string]any{
				"schema": FactsSchema, "sections": map[string]any{},
				"_status": result.Status, "_reason": result.Reason,
			}
		}
		// facts.json is the probe's own payload, byte-for-byte what Python
		// commits: the producer's identity rides in run.json, not inside the
		// measurement.
		record("facts.json", facts)
		if len(result.Nos) > 0 {
			record("nos.json", result.Nos)
		}
		record("run.json", map[string]any{
			"schema":     RunSchema,
			"target":     t.ToDict(),
			"provenance": Provenance(collectors),
			"commands":   logToAny(result.Log),
			"status":     result.Status,
			"reason":     result.Reason,
		})
		runState, err := LoadState(filepath.Join(dir, "state.json"), t.Name, layout.Day, layout.RunID)
		if err != nil {
			runState = NewRunState(t.Name, layout.Day, layout.RunID)
		}
		artifacts := []string{"facts.json"}
		if len(result.Nos) > 0 {
			artifacts = append(artifacts, "nos.json")
		}
		runState.Record("inventory", RecordState{
			Status:    "done",
			Verdict:   verdictOf(result.Status),
			Artifacts: artifacts,
			Reason:    result.Reason,
			Detail:    map[string]any{"commands": len(result.Log)},
		})
		if err := runState.Save(filepath.Join(dir, "state.json")); err != nil {
			result.Status = "fail"
			result.Reason = fmt.Sprintf("artifact write failed for state.json: %v", err)
		}
		_ = layout.AppendLedger(map[string]any{
			"site":   layout.RunID,
			"run":    layout.Day + "/" + layout.RunID,
			"target": t.Name,
			"status": result.Status,
			"reason": result.Reason,
		})
	}
	return results
}

// verdictOf maps a collection status onto a phase verdict.
func verdictOf(status string) string {
	if status == "ok" {
		return "pass"
	}
	return "skip"
}

// Provenance records the versions that produced a number, and on the Go side
// the identity of the collector that ran: the binary carries the script, so the
// script's sha is part of the measurement, not an implementation detail.
func Provenance(collectors map[string]any) map[string]any {
	sha := map[string]any{}
	for name, row := range collectors {
		sha[name] = row
	}
	return map[string]any{
		"repo_sha":      git("rev-parse", "HEAD"),
		"repo_dirty":    git("status", "--porcelain") != "",
		"go":            runtime.Version(),
		"go_os":         runtime.GOOS + "/" + runtime.GOARCH,
		"ssh":           toolVersion("ssh", "-V"),
		"curl":          toolVersion("curl", "--version"),
		"collector_sha": sha,
	}
}

func collectedCollectors(names []string) map[string]any {
	census := probe.Census()
	if len(names) == 0 {
		names = probe.Probes
	}
	out := map[string]any{}
	for _, name := range names {
		if row, ok := census["probe/"+name]; ok {
			out["probe/"+name] = row
		}
	}
	return out
}

// RunBench runs a bench script on a target, env prefix first.
func RunBench(t spec.Target, name string, env map[string]string, args []string, timeout int, ctlDir string) transports.Exec {
	script, known := probe.Text("bench", name)
	if !known {
		return transports.Exec{
			Name: name, RC: 127,
			Text: "no bench " + name + "; known: " + strings.Join(probe.Benches, ", "),
		}
	}
	words := []string{}
	for _, key := range sortedStringKeys(env) {
		words = append(words, key+"="+env[key])
	}
	words = append(words, "sh", "-s")
	words = append(words, args...)
	transport, err := transports.Open(t, ctlDir, "none", "", timeout)
	if err != nil {
		return transports.Exec{Name: name, RC: 127, Text: fmt.Sprintf("transport open failed: %v", err)}
	}
	defer transport.Close()
	return transport.Script(name, script, shlexJoin(words))
}

// ParseBench turns a bench script's stdout into its artifact, stamping
// provenance. A bench that printed no JSON is a named skip, never an empty
// artifact.
func ParseBench(text string) map[string]any {
	parsed := ParseFacts(text)
	_, hasSections := parsed["sections"]
	if len(parsed) == 0 || hasSections {
		head := strings.Join(strings.Fields(text), " ")
		return map[string]any{
			"schema": BenchSchema, "status": "skip",
			"reason": fmt.Sprintf(
				"bench printed no JSON (missing binary, refused load gate, or tool gap): %s",
				clip(head, 200),
			),
			"collectives": []any{},
		}
	}
	if _, ok := parsed["schema"]; !ok {
		parsed["schema"] = BenchSchema
	}
	if _, ok := parsed["status"]; !ok {
		parsed["status"] = "ok"
	}
	if _, ok := parsed["collectives"]; !ok {
		parsed["collectives"] = []any{}
	}
	parsed["provenance"] = Provenance(benchCollectors())
	return parsed
}

func benchCollectors() map[string]any {
	census := probe.Census()
	out := map[string]any{}
	for _, name := range probe.Benches {
		if row, ok := census["bench/"+name]; ok {
			out["bench/"+name] = row
		}
	}
	return out
}

// WriteJSON writes a payload through the canonical writer, temp file then
// rename, so a reader never sees a half-written artifact.
func WriteJSON(path string, v any) error {
	raw, err := artifact.Encode(v)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".write-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	return os.Rename(name, path)
}

// shlexJoin quotes words the way Python's shlex.join does, so the remote
// command line is one string that parses back to the same words.
func shlexJoin(words []string) string {
	out := make([]string, 0, len(words))
	for _, w := range words {
		out = append(out, shlexQuote(w))
	}
	return strings.Join(out, " ")
}

func shlexQuote(word string) string {
	if word == "" {
		return "''"
	}
	for _, r := range word {
		ok := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') ||
			strings.ContainsRune("_@%+=:,./-", r)
		if !ok {
			return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
		}
	}
	return word
}

func logToAny(log []map[string]any) []any {
	out := make([]any, 0, len(log))
	for _, row := range log {
		out = append(out, row)
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func sortedStringKeys(m map[string]string) []string { return sortedKeys(m) }

func asList(v any) []any {
	list, _ := v.([]any)
	return list
}

func anyText(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case json.Number:
		return t.String()
	case bool:
		if t {
			return "true"
		}
		return "false"
	default:
		return fmt.Sprint(t)
	}
}

func nilIfBlank(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// git runs a git read and trims it. An unavailable git, or a tree with no commit,
// reports an empty string: provenance says unknown, never invents a sha.
func git(args ...string) string {
	out, err := exec.Command("git", args...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// toolVersion is the first line of a tool's own version report, the number that
// makes a measured bandwidth attributable to a stack.
func toolVersion(name string, args ...string) string {
	out, err := exec.Command(name, args...).Output()
	if err != nil || len(out) == 0 {
		return ""
	}
	line, _, _ := strings.Cut(string(out), "\n")
	return strings.TrimSpace(line)
}

// clip bounds an excerpt in characters, not bytes, so a parse error quoted into an
// artifact never cuts a multi-byte rune in half.
func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
