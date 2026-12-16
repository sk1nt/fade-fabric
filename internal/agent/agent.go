// Package agent hands the measurement to the model, and keeps the handout on disk.
//
// The agent is shown a compact verdict, not a log: phase state, the gates that failed
// with their observed values, the overlay checks, the radix line, and the path to the
// run directory. It is told to read the artifacts it needs (--add-dir), which keeps the
// prompt small enough for a small local pack and makes the exchange reproducible: both
// the prompt and the answer are written under <run>/agent/.
//
// Two backends, both already on this host:
//
//	omp     `omp -p --no-session --mode json --model <model> --add-dir <run> "<prompt>"`
//	basalt  an OpenAI-compatible POST to the local router (/v1/chat/completions)
//
// Nothing here is required to run a fabric measurement; it is the analysis lane. The
// recorded exchange artifact — agent/<phase>.json and agent/<phase>.prompt.txt — is
// byte-identical to the Python path's, and the Python `agent` verb retires in favour of
// the Go binary's — same name, same argv, same exit codes.
package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/sk1nt/fade-fabric/internal/artifact"
	"github.com/sk1nt/fade-fabric/internal/collect"
	"github.com/sk1nt/fade-fabric/internal/overlay"
	"github.com/sk1nt/fade-fabric/internal/radix"
	"github.com/sk1nt/fade-fabric/internal/stackup"
	"github.com/sk1nt/fade-fabric/internal/triage"
)

// DefaultOMPModel and DefaultBasaltURL are the two backends' defaults: the
// local omp pack, and the local router.
const (
	DefaultOMPModel  = "flash-next"
	DefaultBasaltURL = "http://127.0.0.1:18014/v1/chat/completions"
	DefaultTimeout   = 300 * time.Second
)

// Prompts is one prompt per phase, phrased as a decision the model can actually make.
var Prompts = map[string]string{
	"verify": "You are triaging a fabric gate failure. For each failing gate, name the most likely root " +
		"cause, the single next command to run (read-only first), and whether the fix " +
		"mutates state. " +
		"Answer as JSON: [{gate, cause, next_command, mutates}].",
	"bench": "You are reading fabric collective benchmarks. Compare the observed bus bandwidth to the " +
		"expected order of magnitude for the interconnect class reported in the topology " +
		"(NODE/PIX/PHB/SYS/NVLink). State which measurement looks wrong, what physical explanation " +
		"fits, and what to measure next. Answer as JSON: " +
		"[{measurement, verdict, explanation, next_command}].",
	"burnin": "You are reading a burn-in soak. Identify thermal throttling, power-limit contention, Xid " +
		"errors, and bandwidth decay over time. Say whether this fabric is fit for sustained " +
		"training/inference load. Answer as JSON: {fit: bool, findings: [...], next_steps: [...]}.",
	"operate": "You are reading a drift report against the accepted baseline. Explain what changed, " +
		"rank the causes, and give the read-only command that confirms the top cause. " +
		"Answer as JSON: [{metric, change, cause, confirm_command}].",
	"overlay": "You are reading a VXLAN/EVPN census. For every failed or warned check, explain the " +
		"control-plane and data-plane consequence (black hole, BUM flood, MAC mobility flap, " +
		"PMTU black hole, RT asymmetry) and the read-only command that confirms it. " +
		"Answer as JSON: [{check, consequence, confirm_command}].",
	"bringup": "You are reading a bring-up in progress: the stack-set ledger, the per-node phases, " +
		"the failure-domain verdicts, the Digital Rebar provisioning view, and the failing " +
		"gates. For each node that is not admitted, name the blocking phase and the single " +
		"read-only command that confirms it. Do not propose mutations: admission is a gate " +
		"verdict, not an opinion. Answer as JSON: [{node, phase, blocker, confirm_command}].",
	"triage": "You are triaging an MRC spraying incident: the sprayed collective degraded, and the " +
		"domain model has attributed it to one or more domains. For each attributed domain, " +
		"name the most likely root cause and the single read-only command that confirms it, " +
		"and say whether the incident degrades the collective or kills the node. Do not " +
		"propose mutations and do not admit: the verdict is a gate verdict, not an opinion. " +
		"Answer as JSON: [{domain, severity, cause, confirm_command}].",
}

// MASContract is the MAS contract, stated in the brief itself so an agent cannot miss
// it. fade-fabric is the read-only measurement oracle: agents read, correlate, propose
// and narrate; only `fab` writes, and admission to the scheduler is a gate verdict,
// never an agent opinion.
var MASContract = map[string]any{
	"schema":         "fade-fabric.mas-contract.v1",
	"agents_may":     []any{"read", "correlate", "summarize", "propose_next_steps", "narrate"},
	"agents_may_not": []any{"admit_nodes", "change_gates", "mutate_fabric_state", "write_artifacts"},
	"writer":         "fab only: every artifact in the run directory is written by fab, never by an agent",
	"admission":      "a node is scheduler-visible only when `fab stackup judge` reads it admitted",
	"conflicts": "conflicting agent recommendations are arbitrated by measured gate verdicts, " +
		"not by agent confidence",
}

// readArtifact reads a JSON artifact, returning nil when absent or unreadable — the
// same tolerant read state.read_json gets from the callers here.
func readArtifact(path string) map[string]any {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	v, err := artifact.Decode(raw)
	if err != nil {
		return nil
	}
	m, _ := v.(map[string]any)
	return m
}

func anyList(v any) []any {
	l, _ := v.([]any)
	return l
}

func anyMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func anyText(v any) string {
	s, _ := v.(string)
	return s
}

// BringupBrief is the read-only brief a MAS agent gets during a bring-up. Everything in
// it is an artifact `fab` wrote: the stack-set ledger, the per-node phases the judge
// read from it, the failure-domain verdicts, and the failing gates. The brief carries
// the contract with it, so an agent that correlates faster cannot also mutate: there is
// no write path in this document.
func BringupBrief(runDir string) map[string]any {
	brief := map[string]any{
		"schema":   "fade-fabric.mas-brief.v1",
		"run_dir":  runDir,
		"contract": MASContract,
	}
	swModel := readArtifact(filepath.Join(runDir, "sw.json"))
	stackSet := []any{}
	for _, row := range anyList(swModel["stackset"]) {
		m := anyMap(row)
		versions := []string{}
		if vs, ok := m["versions"].(map[string]any); ok {
			for v := range vs {
				versions = append(versions, v)
			}
			sort.Strings(versions)
		} else if vs, ok := m["versions"].([]any); ok {
			for _, v := range vs {
				versions = append(versions, anyText(v))
			}
			sort.Strings(versions)
		}
		stackSet = append(stackSet, map[string]any{
			"component": m["component"],
			"converged": m["converged"],
			"measured":  m["measured"],
			"versions":  versions,
		})
	}
	brief["stack_set"] = stackSet

	domModel := readArtifact(filepath.Join(runDir, "domains.json"))
	domVerdicts := map[string]any{}
	if targets, ok := domModel["targets"].(map[string]any); ok {
		for name, t := range targets {
			row := map[string]any{}
			if domains, ok := anyMap(t)["domains"].(map[string]any); ok {
				for domainID, d := range domains {
					row[domainID] = anyMap(d)["verdict"]
				}
			}
			domVerdicts[name] = row
		}
	}
	brief["domain_verdicts"] = domVerdicts

	// The provisioning view is rack-level: rebar.json sits at the run root (the same
	// place `fab rebar` and `stackup.json` live), two levels above the per-target dir.
	// Absent it, the brief says so — never a silent empty section.
	provisioning := any(nil)
	rebModel := readArtifact(filepath.Join(filepath.Dir(filepath.Dir(runDir)), "rebar.json"))
	if rebModel != nil {
		machines := map[string]any{}
		if mm, ok := rebModel["machines"].(map[string]any); ok {
			names := make([]string, 0, len(mm))
			for name := range mm {
				names = append(names, name)
			}
			sort.Strings(names)
			for _, name := range names {
				row := anyMap(mm[name])
				machines[name] = map[string]any{
					"phase":   row["phase"],
					"verdict": row["verdict"],
					"handoff": row["handoff"],
				}
			}
		}
		provisioning = map[string]any{
			"provisioner": rebModel["provisioner"],
			"machines":    machines,
			"workflows":   rebModel["workflows"],
		}
	}
	brief["provisioning"] = provisioning

	gatesDoc := readArtifact(filepath.Join(runDir, "gates.json"))
	brief["gates_verdict"] = gatesDoc["verdict"]
	failing := []any{}
	for _, row := range anyList(gatesDoc["gates"]) {
		if anyText(anyMap(row)["verdict"]) == "fail" {
			failing = append(failing, anyMap(row)["id"])
		}
	}
	brief["failing_gates"] = failing

	nodes := map[string]any{}
	ledgers := []string{filepath.Join(runDir, "stackup.jsonl")}
	entries, _ := os.ReadDir(runDir)
	subs := []string{}
	for _, e := range entries {
		if e.IsDir() && strings.Contains(e.Name(), "-") {
			subs = append(subs, e.Name())
		}
	}
	sort.Strings(subs)
	for _, sub := range subs {
		ledgers = append(ledgers, filepath.Join(runDir, sub, "stackup.jsonl"))
	}
	swTargets := anyMap(swModel["targets"])
	for _, entry := range ledgers {
		if _, err := os.Stat(entry); err != nil {
			continue
		}
		parent := filepath.Dir(entry)
		// rsplit("-", 1): the target is everything before the last dash-run suffix.
		target := filepath.Base(parent)
		if idx := strings.LastIndex(target, "-"); idx >= 0 {
			target = target[:idx]
		}
		events := stackup.ReadEvents(entry)
		swTarget, _ := swTargets[target].(map[string]any)
		verdict := stackup.Judge(
			events,
			stackup.StackComponents,
			stackup.OffSet(events, swTarget),
			anyText(gatesDoc["verdict"]),
			stackup.DefaultStallS,
			"",
		)
		nodes[target] = map[string]any{
			"phase":   verdict.Phase,
			"reason":  verdict.Reason,
			"stalled": verdict.Stalled,
		}
	}
	brief["nodes"] = nodes
	quarantined := []string{}
	admitted := []string{}
	for name, row := range nodes {
		switch anyMap(row)["phase"] {
		case "quarantined":
			quarantined = append(quarantined, name)
		case "admitted":
			admitted = append(admitted, name)
		}
	}
	sort.Strings(quarantined)
	sort.Strings(admitted)
	brief["quarantined"] = quarantined
	brief["admitted"] = admitted
	return brief
}

// mergeTriageInputs merges per-node domain and spray models from many directories into
// one triage input. A directory contributes its own `domains.json` target(s) and, if
// present, its `spray.json` capture. Targets are keyed by the name in the document, so
// a directory whose target keys differ from its path still merges correctly.
func mergeTriageInputs(directories []string) (map[string]any, map[string]any) {
	mergedTargets := map[string]any{}
	mergedSpray := map[string]any{}
	for _, directory := range directories {
		dom := readArtifact(filepath.Join(directory, "domains.json"))
		if dom == nil {
			continue
		}
		if targets, ok := dom["targets"].(map[string]any); ok {
			for name, row := range targets {
				mergedTargets[name] = row
			}
		}
		spray := readArtifact(filepath.Join(directory, "spray.json"))
		if spray == nil {
			continue
		}
		if st, ok := spray["targets"].(map[string]any); ok {
			for name, captured := range st {
				mergedSpray[name] = captured
			}
		}
	}
	var sprayDoc map[string]any
	if len(mergedSpray) > 0 {
		sprayDoc = map[string]any{"targets": mergedSpray}
	}
	return mergedTargets, sprayDoc
}

// TriageBriefMany is the read-only MAS triage brief over many run directories, as one
// correlated object: every selected node merged into one triage model, one correlation
// spanning them, one candidate-root-cause list. It carries the contract and never admits.
func TriageBriefMany(directories []string) map[string]any {
	mergedTargets, sprayDoc := mergeTriageInputs(directories)
	model := triage.Build(map[string]any{"targets": mergedTargets}, sprayDoc)
	causes := []any{}
	if targets, ok := model["targets"].(map[string]any); ok {
		names := make([]string, 0, len(targets))
		for name := range targets {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			for _, att := range anyList(anyMap(targets[name])["attributions"]) {
				am := anyMap(att)
				causes = append(causes, map[string]any{
					"target":   name,
					"domain":   am["domain"],
					"severity": am["severity"],
					"cause":    am["evidence"],
				})
			}
		}
	}
	return map[string]any{
		"schema":                "fade-fabric.mas-triage-brief.v1",
		"contract":              MASContract,
		"triage":                model,
		"candidate_root_causes": causes,
		"correlation":           triage.Correlate(model),
	}
}

// TriageBrief is the read-only brief a MAS agent gets during an MRC spraying incident.
// It correlates evidence across nodes: a single target directory, or a day/run directory
// holding per-node subdirectories (the shape BringupBrief reads), is merged into one
// triage model, and the correlation names which domain degraded on which nodes and at
// what scope. It carries the contract with it and narrates candidate root causes; there
// is no write path in this document, and it never admits.
func TriageBrief(runDir string) map[string]any {
	directories := []string{runDir}
	entries, _ := os.ReadDir(runDir)
	subs := []string{}
	for _, e := range entries {
		if e.IsDir() && strings.Contains(e.Name(), "-") {
			subs = append(subs, filepath.Join(runDir, e.Name()))
		}
	}
	sort.Strings(subs)
	directories = append(directories, subs...)
	brief := TriageBriefMany(directories)
	brief["run_dir"] = runDir
	return brief
}

// CompactSummary is the artifact-shaped brief a model gets. Full detail stays on disk.
func CompactSummary(runDir string, maxFailing int) map[string]any {
	summary := map[string]any{"run_dir": runDir}
	for name, key := range map[string]string{
		"state.json":   "phases",
		"run.json":     "run",
		"metrics.json": "metrics",
		"overlay.json": "overlay",
		"topo.json":    "topo",
	} {
		doc := readArtifact(filepath.Join(runDir, name))
		if doc != nil {
			summary[key] = doc
		}
	}
	gatesDoc := readArtifact(filepath.Join(runDir, "gates.json"))
	rows := anyList(gatesDoc["gates"])
	failing := []any{}
	for _, row := range rows {
		if anyText(anyMap(row)["verdict"]) != "fail" {
			continue
		}
		m := anyMap(row)
		out := map[string]any{}
		for _, key := range []string{"id", "metric", "observed", "op", "threshold", "severity", "reason", "why"} {
			out[key] = m[key]
		}
		failing = append(failing, out)
	}
	if len(failing) > maxFailing {
		failing = failing[:maxFailing]
	}
	skipped := []any{}
	for _, row := range rows {
		m := anyMap(row)
		if anyText(m["verdict"]) == "skip" && anyText(m["severity"]) == "block" {
			skipped = append(skipped, m["id"])
		}
	}
	summary["gates"] = map[string]any{
		"verdict":          gatesDoc["verdict"],
		"summary":          gatesDoc["summary"],
		"failing":          failing,
		"skipped_blocking": skipped,
	}
	overlayDoc := anyMap(summary["overlay"])
	checks := []any{}
	for _, check := range anyList(overlayDoc["checks"]) {
		if v := anyText(anyMap(check)["verdict"]); v == "fail" || v == "warn" {
			checks = append(checks, check)
		}
	}
	if len(checks) > maxFailing {
		checks = checks[:maxFailing]
	}
	summary["overlay_checks"] = checks
	if topo := summary["topo"]; topo != nil {
		summary["radix_line"] = radix.Summarize(anyMap(topo))
	}
	if len(overlayDoc) > 0 {
		summary["overlay_line"] = overlay.Summarize(overlayDoc)
	}
	sizes := map[string]any{}
	_ = filepath.WalkDir(runDir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".json") {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		sizes[filepath.Base(path)] = info.Size()
		return nil
	})
	summary["artifact_sizes"] = sizes
	return summary
}

// PromptFor is the phase prompt with the brief appended: the base decision, the extra
// instruction, then the brief as sorted, indented JSON.
func PromptFor(phase string, summary map[string]any, extra string) string {
	base, ok := Prompts[phase]
	if !ok {
		base = Prompts["verify"]
	}
	brief := map[string]any{}
	for _, key := range []string{
		"gates", "overlay_checks", "radix_line", "overlay_line",
		"phases", "run_dir", "bringup_brief", "triage_brief",
	} {
		brief[key] = summary[key]
	}
	encoded, err := artifact.Encode(brief)
	if err != nil {
		encoded = []byte("{}\n")
	}
	tail := "\n\nBrief:\n" + strings.TrimSuffix(string(encoded), "\n")
	return base + "\n" + extra + tail
}

// OmpCommand is the argv that hands the artifacts to the child: pipe mode, json mode,
// the run directory readable, the prompt last.
func OmpCommand(prompt, runDir, model, systemPromptFile, bin string) []string {
	argv := []string{
		bin,
		"-p",
		"--no-session",
		"--mode",
		"json",
		"--model",
		model,
		"--cwd",
		filepath.Join(runDir, "..", "..", ".."),
		"--add-dir",
		runDir,
	}
	if systemPromptFile != "" {
		argv = append(argv, "--append-system-prompt", systemPromptFile)
	}
	return append(argv, prompt)
}

// BasaltPayload is the OpenAI-compatible chat-completions body.
func BasaltPayload(prompt, model string, maxTokens int) map[string]any {
	return map[string]any{
		"model":      model,
		"max_tokens": maxTokens,
		"messages":   []any{map[string]any{"role": "user", "content": prompt}},
	}
}

// SendOmp runs the omp pipe and returns the exchange record. A child that cannot be
// spawned reports rc 127 with the spawn error as its text, as the Python path does.
func SendOmp(prompt, runDir, model, systemPromptFile string, timeout time.Duration) map[string]any {
	argv := OmpCommand(prompt, runDir, model, systemPromptFile, "omp")
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	runErr := cmd.Run()
	text := out.String()
	if runErr != nil {
		rc := 1
		if exitErr, ok := runErr.(*exec.ExitError); ok {
			rc = exitErr.ExitCode()
		} else {
			rc = 127
			text = runErr.Error()
		}
		return map[string]any{
			"backend": "omp", "rc": rc, "text": text, "parsed": nil, "argv": argv[:len(argv)-1],
		}
	}
	return map[string]any{
		"backend": "omp", "rc": 0, "text": text, "parsed": ParseJSON(text), "argv": argv[:len(argv)-1],
	}
}

// SendBasalt POSTs the prompt to the local router and returns the exchange record.
func SendBasalt(prompt, model, url string, timeout time.Duration) map[string]any {
	payload := BasaltPayload(prompt, model, 2048)
	body, err := artifact.Compact(payload)
	if err != nil {
		body = []byte("{}")
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return map[string]any{"backend": "basalt", "rc": 1, "text": err.Error(), "parsed": nil, "url": url}
	}
	req.Header.Set("content-type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return map[string]any{"backend": "basalt", "rc": 1, "text": err.Error(), "parsed": nil, "url": url}
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	text := string(raw)
	parsed := ParseJSON(text)
	var content any
	if m := anyMap(parsed); m != nil {
		if choices := anyList(m["choices"]); len(choices) > 0 {
			content = anyMap(anyMap(choices[0])["message"])["content"]
		}
	}
	return map[string]any{
		"backend": "basalt", "rc": 0, "text": text, "parsed": parsed, "content": content, "url": url,
	}
}

// ParseJSON parses a model answer that may be wrapped in prose: the whole text first,
// then the first decodable value from the earliest brace or bracket.
func ParseJSON(text string) any {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	var v any
	if err := json.Unmarshal([]byte(text), &v); err == nil {
		return v
	}
	start := -1
	for _, opener := range []string{"{", "["} {
		if idx := strings.Index(text, opener); idx >= 0 && (start < 0 || idx < start) {
			start = idx
		}
	}
	if start < 0 {
		return nil
	}
	dec := json.NewDecoder(strings.NewReader(text[start:]))
	var out any
	if err := dec.Decode(&out); err != nil {
		return nil
	}
	return out
}

// Ask asks, records the exchange under <run>/agent/, and returns it. The record and
// the prompt are written exactly as the Python path writes them, so a recorded exchange
// is portable between the two implementations byte for byte.
func Ask(runDir, phase, backend, model, url, extra, systemPromptFile string, timeout time.Duration) (map[string]any, error) {
	summary := CompactSummary(runDir, 12)
	if phase == "bringup" {
		summary["bringup_brief"] = BringupBrief(runDir)
	}
	if phase == "triage" {
		summary["triage_brief"] = TriageBrief(runDir)
	}
	prompt := PromptFor(phase, summary, extra)
	var reply map[string]any
	switch backend {
	case "omp":
		if systemPromptFile == "" {
			systemPromptFile = filepath.Join(RepoRoot(), "AGENTS.md")
		}
		reply = SendOmp(prompt, runDir, model, systemPromptFile, timeout)
	case "basalt":
		if url == "" {
			url = os.Getenv("FABRIC_BASALT_URL")
		}
		if url == "" {
			url = DefaultBasaltURL
		}
		reply = SendBasalt(prompt, model, url, timeout)
	default:
		return nil, fmt.Errorf("unknown backend %q", backend)
	}
	answer := reply["parsed"]
	if answer == nil {
		answer = reply["content"]
	}
	if answer == nil {
		text := anyText(reply["text"])
		runes := []rune(text)
		if len(runes) > 4000 {
			runes = runes[:4000]
		}
		answer = string(runes)
	}
	record := map[string]any{
		"schema":       "fade-fabric.agent.v1",
		"phase":        phase,
		"backend":      backend,
		"model":        model,
		"asked_at":     collect.UTCNow(),
		"run_dir":      runDir,
		"prompt_bytes": utf8.RuneCountInString(prompt),
		"brief": map[string]any{
			"gates":          summary["gates"],
			"overlay_checks": summary["overlay_checks"],
			"radix_line":     summary["radix_line"],
			"overlay_line":   summary["overlay_line"],
		},
		"rc":     reply["rc"],
		"answer": answer,
	}
	dir := filepath.Join(runDir, "agent")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	encoded, err := artifact.Encode(record)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, phase+".json"), encoded, 0o644); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, phase+".prompt.txt"), []byte(prompt), 0o644); err != nil {
		return nil, err
	}
	return record, nil
}

// Render is the terminal view of an exchange: the answer verbatim when it is text,
// sorted indented JSON otherwise.
func Render(record map[string]any) string {
	answer := record["answer"]
	if s, ok := answer.(string); ok {
		return s
	}
	encoded, err := artifact.Encode(answer)
	if err != nil {
		return fmt.Sprintf("%v", answer)
	}
	return strings.TrimSuffix(string(encoded), "\n")
}

// RepoRoot walks up from the working directory to the repo root: the default
// system prompt is pinned to the repository's AGENTS.md.
func RepoRoot() string {
	root, err := os.Getwd()
	if err != nil {
		return "."
	}
	for {
		if _, err := os.Stat(filepath.Join(root, ".git")); err == nil {
			return root
		}
		parent := filepath.Dir(root)
		if parent == root {
			return root
		}
		root = parent
	}
}
