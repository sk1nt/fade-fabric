// Package rebar implements the RackN Digital Rebar
// provisioning view of a Helios bring-up. fab does not orchestrate the provisioner, it
// reads it: the snapshot is Digital Rebar's own record of where every machine is in its
// bring-up workflow, and this package turns that record into the same document the rest
// of the control plane writes — per-machine verdicts, named checks, an operator summary.
//
// The byte contract is the one internal/artifact owns: this package builds
// map[string]any all the way down and the writer encodes it. The Python and Go models
// are the same document, graded against the same fixture by internal/rebar's test.
package rebar

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/sk1nt/fade-fabric/internal/collect"
	"github.com/sk1nt/fade-fabric/internal/pyfmt"
)

// Schema is the artifact suffix; a payload whose shape changed gets a new one.
const Schema = "fade-fabric.rebar.v1"

// Provisioner is the authority this view reads, named in the artifact so a tree is
// self-describing.
const Provisioner = "rackn-digital-rebar"

// Phases is the machine lifecycle of a Digital Rebar bring-up, in the order a node
// walks them. A phase outside this set is unknownPhase: reported, never judged.
var Phases = []string{"discovered", "preparing", "provisioning", "provisioned", "done"}

// DonePhases are the phases a machine is finished in: imaging complete, handoff next.
var DonePhases = []string{"provisioned", "done"}

// ErrorPhases is the phase a machine fails in.
var ErrorPhases = []string{"error"}

// Verdicts is the machine verdict set, worst first.
var Verdicts = []string{"errored", "stuck", "unknown_phase", "handoff_open", "ok"}

// DefaultStallS is the liveness threshold, the same hour as the stack-set ledger: an
// imaging that hangs for an hour has stopped.
const DefaultStallS = 3600.0

const timeFormat = "2006-01-02T15:04:05Z"

// Machine is one row of the snapshot, normalized.
type Machine struct {
	Name            string
	Phase           string
	Workflow        string
	WorkflowVersion string
	PhaseAt         string
	Error           string
}

// Machines is the snapshot as machines. A DRP export arrives either wrapped
// ({"machines": [...]}) or as the bare list the API returns; both are accepted, and a
// row with no name is skipped rather than guessed at.
func Machines(snapshot any) []Machine {
	rows, ok := snapshot.([]any)
	if !ok {
		doc, ok := snapshot.(map[string]any)
		if !ok {
			return nil
		}
		rows, _ = doc["machines"].([]any)
	}
	out := []Machine{}
	for _, raw := range rows {
		row, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		name := pyfmt.Text(row["name"])
		if name == "" {
			name = pyfmt.Text(row["id"])
		}
		if name == "" {
			name = pyfmt.Text(row["machine"])
		}
		if name == "" {
			continue
		}
		version := pyfmt.Text(row["workflow_version"])
		if version == "" {
			version = pyfmt.Text(row["template_version"])
		}
		phaseAt := pyfmt.Text(row["phase_at"])
		if phaseAt == "" {
			phaseAt = pyfmt.Text(row["updated_at"])
		}
		phase := pyfmt.Text(row["phase"])
		if phase == "" {
			phase = "unknown"
		}
		out = append(out, Machine{
			Name:            name,
			Phase:           phase,
			Workflow:        pyfmt.Text(row["workflow"]),
			WorkflowVersion: version,
			PhaseAt:         phaseAt,
			Error:           pyfmt.Text(row["error"]),
		})
	}
	return out
}

func ageS(at string, now string) float64 {
	then, err := time.Parse(timeFormat, at)
	if err != nil {
		return 0
	}
	current, err := time.Parse(timeFormat, now)
	if err != nil {
		return 0
	}
	return current.Sub(then).Seconds()
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// judge is one machine's verdict, its handoff state and the evidence behind both.
func judge(m Machine, ledgers map[string][]any, stallS float64, now string) (string, string, string) {
	phase := m.Phase
	if contains(ErrorPhases, phase) {
		evidence := m.Error
		if evidence == "" {
			evidence = "phase " + phase
		}
		return "errored", "unmeasured", evidence
	}
	if !contains(Phases, phase) {
		return "unknown_phase", "unmeasured", fmt.Sprintf("phase %q is not a Digital Rebar phase", phase)
	}
	if !contains(DonePhases, phase) {
		age := ageS(m.PhaseAt, now)
		if age > stallS {
			return "stuck", "unmeasured", fmt.Sprintf(
				"phase %s unchanged for %.0fs (stall %.0fs)", phase, age, stallS)
		}
		return "ok", "unmeasured", fmt.Sprintf("phase %s, %.0fs ago", phase, age)
	}
	// Done: the handoff is the only question left, and only the ledger can answer it.
	if ledgers == nil {
		return "ok", "unmeasured", "phase done; no stack-set ledger in hand to check the handoff"
	}
	if _, seen := ledgers[m.Name]; seen {
		return "ok", "closed", "phase done, stack-set ledger has seen this machine"
	}
	return "handoff_open", "open", "phase done, no stack-set ledger event for this machine"
}

// Build is the provisioning view of a bring-up, from a Digital Rebar snapshot. Nothing
// is invented: a machine the snapshot does not name is not in the model, and a handoff
// with no ledger in hand is unmeasured, never closed.
func Build(snapshot any, ledgers map[string][]any, stallS float64, now string) map[string]any {
	if now == "" {
		now = collect.UTCNow()
	}
	machines := Machines(snapshot)
	rows := map[string]any{}
	checks := []any{}
	for _, m := range machines {
		verdict, handoff, evidence := judge(m, ledgers, stallS, now)
		rows[m.Name] = map[string]any{
			"name":             m.Name,
			"phase":            m.Phase,
			"workflow":         m.Workflow,
			"workflow_version": m.WorkflowVersion,
			"phase_at":         m.PhaseAt,
			"error":            m.Error,
			"verdict":          verdict,
			"handoff":          handoff,
			"evidence":         evidence,
		}
		checks = append(checks, map[string]any{
			"id":       "machine." + m.Name,
			"verdict":  verdict,
			"handoff":  handoff,
			"evidence": evidence,
		})
	}

	// The writer only encodes []any/map[string]any, so the version lists are []any even
	// though every element is a string; Python's json.dumps renders both identically.
	workflows := map[string]any{}
	for _, m := range machines {
		if m.Workflow == "" {
			continue
		}
		raw, _ := workflows[m.Workflow].([]any)
		found := false
		for _, v := range raw {
			if v == m.WorkflowVersion {
				found = true
				break
			}
		}
		if !found {
			workflows[m.Workflow] = append(raw, m.WorkflowVersion)
		}
	}
	for wf, raw := range workflows {
		versions, _ := raw.([]any)
		sort.Slice(versions, func(i, j int) bool {
			return pyfmt.Text(versions[i]) < pyfmt.Text(versions[j])
		})
		workflows[wf] = versions
	}
	skew := []string{}
	for wf, raw := range workflows {
		versions, _ := raw.([]any)
		if len(versions) > 1 {
			skew = append(skew, wf)
		}
	}
	sort.Strings(skew)
	skewEvidence := "one workflow version per workflow"
	if len(skew) > 0 {
		parts := []string{}
		for _, wf := range skew {
			raw, _ := workflows[wf].([]any)
			versions := []string{}
			for _, v := range raw {
				versions = append(versions, pyfmt.Text(v))
			}
			parts = append(parts, fmt.Sprintf("%s at %s", wf, strings.Join(versions, ", ")))
		}
		skewEvidence = strings.Join(parts, "; ")
	}
	checks = append(checks, map[string]any{
		"id":       "workflow_skew",
		"verdict":  map[bool]string{true: "skew", false: "ok"}[len(skew) > 0],
		"evidence": skewEvidence,
	})

	handoffMeasured := ledgers != nil
	open, closed := 0, 0
	for _, m := range machines {
		row := rows[m.Name].(map[string]any)
		switch row["handoff"] {
		case "open":
			open++
		case "closed":
			closed++
		}
	}
	handoffVerdict := "unmeasured"
	handoffEvidence := "no stack-set ledger in hand"
	if handoffMeasured {
		handoffVerdict = "closed"
		if open > 0 {
			handoffVerdict = "open"
		}
		handoffEvidence = fmt.Sprintf("%d open, %d closed of %d machine(s)", open, closed, len(machines))
	}
	checks = append(checks, map[string]any{
		"id":       "handoff",
		"verdict":  handoffVerdict,
		"evidence": handoffEvidence,
	})

	return map[string]any{
		"schema":           Schema,
		"generated_at":     now,
		"provisioner":      Provisioner,
		"stall_s":          stallS,
		"machines":         rows,
		"checks":           checks,
		"workflows":        workflows,
		"handoff_measured": handoffMeasured,
	}
}

// Summarize is the provisioning view as an operator reads it: machine first, then the
// two rack findings (workflow versions, handoff).
func Summarize(model map[string]any) string {
	machines, _ := model["machines"].(map[string]any)
	provisioner := pyfmt.Text(model["provisioner"])
	if provisioner == "" {
		provisioner = Provisioner
	}
	stall := DefaultStallS
	if v, ok := model["stall_s"].(float64); ok {
		stall = v
	}
	lines := []string{fmt.Sprintf(
		"--- %s: %d machine(s), stall window %.0fs", provisioner, len(machines), stall)}
	names := []string{}
	for name := range machines {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		row, _ := machines[name].(map[string]any)
		lines = append(lines, fmt.Sprintf(
			"%s  %s  %s  handoff=%s  %s",
			name, pyfmt.Text(row["phase"]), pyfmt.Text(row["verdict"]),
			pyfmt.Text(row["handoff"]), pyfmt.Text(row["evidence"])))
	}
	workflows, _ := model["workflows"].(map[string]any)
	wfNames := []string{}
	for wf := range workflows {
		wfNames = append(wfNames, wf)
	}
	sort.Strings(wfNames)
	for _, wf := range wfNames {
		raw, _ := workflows[wf].([]any)
		versions := []string{}
		for _, v := range raw {
			versions = append(versions, pyfmt.Text(v))
		}
		mark := "ok"
		if len(versions) > 1 {
			mark = "SKEW"
		}
		joined := strings.Join(versions, ", ")
		if joined == "" {
			joined = "(unversioned)"
		}
		lines = append(lines, fmt.Sprintf("workflow %s: %s %s", wf, mark, joined))
	}
	checks, _ := model["checks"].([]any)
	for _, raw := range checks {
		c, _ := raw.(map[string]any)
		if pyfmt.Text(c["id"]) != "handoff" {
			continue
		}
		lines = append(lines, fmt.Sprintf("handoff: %s — %s", pyfmt.Text(c["verdict"]), pyfmt.Text(c["evidence"])))
	}
	return strings.Join(lines, "\n")
}
