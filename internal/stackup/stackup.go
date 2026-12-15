// Package stackup implements the lockstep stack-set
// ledger. The ledger records updater events; the judge reads liveness, not wall
// clock, and reads convergence from the matrix, not from the updater's exit code.
//
// The ledger line is JSONL: one object per line, keys sorted, Python's default
// separators (", ", ": "), because the Python writer is `json.dumps(entry,
// sort_keys=True)` and a ledger read by both languages must be the same bytes.
package stackup

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/sk1nt/fade-fabric/internal/collect"
)

// Events is the set the ledger accepts, in lifecycle order. `admit` is the only event
// that makes a node scheduler-visible, and it is explicit: nothing promotes by inference.
var Events = []string{"start", "progress", "complete", "fail", "admit"}

// Phases is the node lifecycle, in the order a bring-up walks them.
var Phases = []string{"pending", "upgrading", "upgraded", "verified", "quarantined", "admitted"}

// DefaultStallS is the liveness threshold: a component whose last event is older than
// this is stalled, not failed. 30-60 minute updates are the norm, so an hour by default.
const DefaultStallS = 3600

// StackComponents is the lockstep set: the components a bring-up rotates together.
// It mirrors swmatrix.STACK_COMPONENTS on the Python side.
var StackComponents = []string{
	"kernel",
	"bios_ifwi",
	"gpu_vbios",
	"rocm",
	"nccl",
	"penso_nic_fw",
	"nos",
}

const timeFormat = "2006-01-02T15:04:05Z"

// Event is one ledger line.
type Event struct {
	At        string
	Component string
	Event     string
	Note      string
	Target    string
	Version   *string
}

// Map is the event as the ledger sees it: sorted-key object for the JSONL line.
func (e Event) Map() map[string]any {
	m := map[string]any{
		"at":        e.At,
		"component": e.Component,
		"event":     e.Event,
		"note":      e.Note,
		"target":    e.Target,
	}
	if e.Version != nil {
		m["version"] = *e.Version
	}
	return m
}

// encode writes one ledger line with sorted keys and Python's separators.
func encode(e Event) (string, error) {
	keys := make([]string, 0, 6)
	m := e.Map()
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString("{")
	for i, k := range keys {
		if i > 0 {
			b.WriteString(", ")
		}
		key, err := jsonString(k)
		if err != nil {
			return "", err
		}
		b.WriteString(key)
		b.WriteString(": ")
		val, err := jsonString(m[k])
		if err != nil {
			return "", err
		}
		b.WriteString(val)
	}
	b.WriteString("}")
	return b.String(), nil
}

func jsonString(v any) (string, error) {
	var enc bytes.Buffer
	e := json.NewEncoder(&enc)
	e.SetEscapeHTML(false)
	if err := e.Encode(v); err != nil {
		return "", err
	}
	return strings.TrimRight(enc.String(), "\n"), nil
}

// Record appends one event to the ledger. The ledger is append-only: fab never
// rewrites it, so a lost SSH session loses an event, never the history.
func Record(path, target, component, event string, version *string, note string) (Event, error) {
	ok := false
	for _, e := range Events {
		if e == event {
			ok = true
			break
		}
	}
	if !ok {
		return Event{}, fmt.Errorf("stackup event %q is not one of %v", event, Events)
	}
	entry := Event{
		At:        collect.UTCNow(),
		Component: component,
		Event:     event,
		Note:      note,
		Target:    target,
		Version:   version,
	}
	line, err := encode(entry)
	if err != nil {
		return entry, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return entry, err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return entry, err
	}
	defer f.Close()
	_, err = f.WriteString(line + "\n")
	return entry, err
}

// ReadEvents is the ledger as events. A malformed line is skipped, never fatal: the
// ledger is append-only and a torn last line from a killed writer is not a verdict.
func ReadEvents(path string) []Event {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out []Event
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			continue
		}
		event, _ := m["event"].(string)
		valid := false
		for _, e := range Events {
			if e == event {
				valid = true
				break
			}
		}
		if !valid {
			continue
		}
		at, _ := m["at"].(string)
		component, _ := m["component"].(string)
		note, _ := m["note"].(string)
		target, _ := m["target"].(string)
		var version *string
		if v, ok := m["version"].(string); ok {
			version = &v
		}
		out = append(out, Event{At: at, Component: component, Event: event, Note: note, Target: target, Version: version})
	}
	return out
}

func ageS(at, now string) float64 {
	then, err1 := time.Parse(timeFormat, at)
	current, err2 := time.Parse(timeFormat, now)
	if err1 != nil || err2 != nil {
		return 0
	}
	return current.Sub(then).Seconds()
}

// Stalled names the components that started and have not completed, whose last event
// is older than the stall threshold. Stalled is a liveness finding, not a failure.
func Stalled(events []Event, stallS float64, now string) []string {
	if now == "" {
		now = collect.UTCNow()
	}
	last := LastEvents(events)
	components := make([]string, 0, len(last))
	for c := range last {
		components = append(components, c)
	}
	sort.Strings(components)
	out := []string{}
	for _, component := range components {
		e := last[component]
		if e.Event != "start" && e.Event != "progress" {
			continue
		}
		if ageS(e.At, now) > stallS {
			out = append(out, component)
		}
	}
	return out
}

// LastEvents is the latest event per component: the judge reads this, never the raw
// history, so a failed step retried to completion is complete, not failed.
func LastEvents(events []Event) map[string]Event {
	last := map[string]Event{}
	for _, e := range events {
		if e.Event == "admit" {
			// `admit` is a node-level event, not a component state: it must not
			// overwrite the component's last event in the judge's reading.
			continue
		}
		last[e.Component] = e
	}
	return last
}

func anyText(v any) string {
	s, _ := v.(string)
	return s
}

// OffSet names the stack components whose censed version is not the version the ledger
// declared at completion: any of them quarantines, whatever the ledger says.
func OffSet(events []Event, swTarget map[string]any) []string {
	declared := map[string]string{}
	for _, e := range events {
		if e.Event == "complete" && e.Version != nil {
			declared[e.Component] = *e.Version
		}
	}
	components, _ := swTarget["components"].(map[string]any)
	var out []string
	for component, version := range declared {
		var censed string
		if component == "nos" {
			censed = anyText(swTarget["nos_version"])
			if censed == "" {
				censed = "absent"
			}
		} else {
			row, _ := components[component].(map[string]any)
			if present, _ := row["present"].(bool); present {
				censed = anyText(row["version"])
				if censed == "" {
					censed = "absent"
				}
			} else {
				censed = "absent"
			}
		}
		if censed != "absent" && censed != version {
			out = append(out, component)
		}
	}
	sort.Strings(out)
	return out
}

// WriteVerdict is the persistent quarantine/admission artifact: per-node phase, the
// quarantined and admitted lists. An external scheduler or MAS reads this, never the
// ledger directly.
func WriteVerdict(path string, judged map[string]Verdict) error {
	nodes := map[string]any{}
	quarantined := []string{}
	admitted := []string{}
	for name, row := range judged {
		nodes[name] = map[string]any{
			"phase":   row.Phase,
			"reason":  row.Reason,
			"stalled": row.Stalled,
		}
		if row.Phase == "quarantined" {
			quarantined = append(quarantined, name)
		}
		if row.Phase == "admitted" {
			admitted = append(admitted, name)
		}
	}
	sort.Strings(quarantined)
	sort.Strings(admitted)
	doc := map[string]any{
		"schema":       "fade-fabric.stackup-verdict.v1",
		"generated_at": collect.UTCNow(),
		"nodes":        nodes,
		"quarantined":  quarantined,
		"admitted":     admitted,
	}
	encoded, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, append(encoded, '\n'), 0o644)
}

// Verdict is one node's phase, from the ledger and the matrix.
type Verdict struct {
	Phase   string   `json:"phase"`
	Reason  string   `json:"reason"`
	Stalled []string `json:"stalled"`
}

// Judge reads one node's phase. offSet names the stack components whose censed version
// is not the set's declared version: any of them quarantines, whatever the ledger
// says. gatesVerdict is the run's verify verdict: only "pass" over a completed ledger
// reaches "verified".
func Judge(events []Event, stackComponents []string, offSet []string, gatesVerdict string, stallS float64, now string) Verdict {
	if len(offSet) > 0 {
		sorted := append([]string(nil), offSet...)
		sort.Strings(sorted)
		// Parity rule: an off-set quarantine reports no
		// stalled components — the ledger liveness is moot once the set is broken.
		return Verdict{
			Phase:   "quarantined",
			Reason:  "component(s) off the stack-set: " + strings.Join(sorted, ", "),
			Stalled: []string{},
		}
	}
	last := LastEvents(events)
	var failed []string
	completed := map[string]bool{}
	started := map[string]bool{}
	for c, e := range last {
		switch e.Event {
		case "fail":
			failed = append(failed, c)
		case "complete":
			completed[c] = true
		}
	}
	for _, e := range events {
		if e.Event == "start" || e.Event == "progress" || e.Event == "complete" {
			started[e.Component] = true
		}
	}
	sort.Strings(failed)
	admit := false
	for _, e := range events {
		if e.Event == "admit" {
			admit = true
		}
	}
	ready := len(failed) == 0 && gatesVerdict == "pass"
	for _, c := range stackComponents {
		if !completed[c] {
			ready = false
		}
	}
	prefix := ""
	if admit && !ready {
		prefix = "admit rejected; "
	}
	if admit && ready {
		// Parity rule: every branch carries an explicit
		// (possibly empty) stalled list, never a nil that encodes as null.
		return Verdict{Phase: "admitted", Reason: "explicit admit event on a ready node", Stalled: []string{}}
	}
	if len(failed) > 0 {
		return Verdict{
			Phase:   "quarantined",
			Reason:  prefix + "update failed on: " + strings.Join(failed, ", "),
			Stalled: Stalled(events, stallS, now),
		}
	}
	if len(started) == 0 {
		return Verdict{Phase: "pending", Reason: prefix + "no stackup events recorded", Stalled: []string{}}
	}
	var missing []string
	for _, c := range stackComponents {
		if !completed[c] {
			missing = append(missing, c)
		}
	}
	if len(missing) > 0 {
		return Verdict{
			Phase:   "upgrading",
			Reason:  prefix + fmt.Sprintf("completed %d/%d; missing: %s", len(completed), len(stackComponents), strings.Join(missing, ", ")),
			Stalled: Stalled(events, stallS, now),
		}
	}
	if gatesVerdict == "pass" {
		return Verdict{Phase: "verified", Reason: prefix + "ledger complete, verify passed", Stalled: []string{}}
	}
	return Verdict{
		Phase:   "upgraded",
		Reason:  prefix + "ledger complete; verify has not passed (or did not run)",
		Stalled: Stalled(events, stallS, now),
	}
}

// Summarize is the ledger as an operator reads it: phase first, reason second, stalls
// named. judged is keyed by target name.
func Summarize(judged map[string]Verdict) string {
	names := make([]string, 0, len(judged))
	for name := range judged {
		names = append(names, name)
	}
	sort.Strings(names)
	var b strings.Builder
	fmt.Fprintf(&b, "stack-set: %d node(s)\n", len(judged))
	for _, name := range names {
		row := judged[name]
		mark := "."
		switch row.Phase {
		case "admitted":
			mark = " "
		case "verified":
			mark = "+"
		case "upgraded":
			mark = "~"
		case "upgrading":
			mark = ">"
		case "quarantined":
			mark = "!"
		}
		fmt.Fprintf(&b, " %s %-16s %-12s %s\n", mark, name, row.Phase, row.Reason)
		for _, component := range row.Stalled {
			fmt.Fprintf(&b, "     stalled: %s (last event older than the stall threshold)\n", component)
		}
	}
	b.WriteString(" only `admitted` nodes are scheduler-visible; `verified` is not admission\n")
	return b.String()
}

// Quarantine pulls a node out of admission on an incident: it records a `fail` event
// naming the cause, so Judge reads the target as quarantined. This is the Go parity of
// the quarantine rule: an incident that kills — a throttling GPU, an
// Xid that drops the card — is recorded here and the node leaves the scheduler on the
// next Judge. Only an explicit admit on a ready node moves it back.
func Quarantine(path, target, component, reason string) (Event, error) {
	return Record(path, target, component, "fail", nil, reason)
}
