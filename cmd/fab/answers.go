package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/sk1nt/fade-fabric/internal/artifact"
	"github.com/sk1nt/fade-fabric/internal/collect"
	"github.com/sk1nt/fade-fabric/internal/dpu"
	"github.com/sk1nt/fade-fabric/internal/exitcode"
	"github.com/sk1nt/fade-fabric/internal/gates"
	"github.com/sk1nt/fade-fabric/internal/jsonx"
	"github.com/sk1nt/fade-fabric/internal/overlay"
	"github.com/sk1nt/fade-fabric/internal/pyfmt"
	"github.com/sk1nt/fade-fabric/internal/radix"
	"github.com/sk1nt/fade-fabric/internal/swmatrix"
	"github.com/sk1nt/fade-fabric/internal/tenancy"
)

// The three answer verbs cut over last: report, sw and baseline. Each is read-only
// over the run tree (baseline writes one promoted file), and each renders through a
// Summarize or Lines port that already carries its own byte-parity test, so the
// verb is the join and the ports are where the byte contract is graded.

// phases lists the run phases in the order the run ledger declares them; the
// report's phases line is sorted by json.dumps(sort_keys=True), but the
// membership filter is the list, not the file: a phase the ledger does not
// know is not summarised.
var phases = []string{"inventory", "map", "verify", "bench", "burnin", "operate"}

// pyPhasesJSON is json.dumps(summary, sort_keys=True) for a string map, which
// is exactly artifact.Dumps: sorted keys, `": "` and `", "` separators,
// Python's string escaping. encoding/json would escape <, > and & and keep
// non-ASCII raw; neither is Python.
func pyPhasesJSON(summary map[string]string) string {
	if len(summary) == 0 {
		return "{}"
	}
	raw, err := artifact.Dumps(summary)
	if err != nil {
		return "{}"
	}
	return string(raw)
}

// phaseSummary is state.RunState.summary(): one "status:verdict" per phase the
// ledger carries, a missing verdict printed as "-".
func phaseSummary(stateDoc map[string]any) map[string]string {
	out := map[string]string{}
	raw, _ := stateDoc["phases"].(map[string]any)
	if raw == nil {
		return out
	}
	for _, name := range phases {
		phase, ok := raw[name].(map[string]any)
		if !ok {
			continue
		}
		verdict := pyfmt.Text(phase["verdict"])
		if verdict == "" {
			verdict = "-"
		}
		out[name] = pyfmt.Text(phase["status"]) + ":" + verdict
	}
	return out
}

// sortedJSONNames is the sorted base names of every *.json under dir, the
// directory.rglob("*.json") of the report's artifacts line. Duplicates across
// subdirectories stay duplicates: the line lists what the tree holds, not a set.
func sortedJSONNames(dir string) []string {
	var names []string
	_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if !d.IsDir() && strings.HasSuffix(d.Name(), ".json") {
			names = append(names, d.Name())
		}
		return nil
	})
	sort.Strings(names)
	return names
}

// runReport renders the markdown report of every run on disk, one per target,
// through the same Summarize ports the verify and model verbs use.
func runReport(opts *options) int {
	runs := discoverRuns(opts.results)
	names := make([]string, 0, len(runs))
	for name := range runs {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		text := renderReport(name, runs[name])
		if opts.out != "" {
			if err := os.WriteFile(opts.out, []byte(text), 0o644); err != nil {
				fmt.Fprintf(os.Stderr, "fab report: %v\n", err)
				return exitcode.Error
			}
			fmt.Printf("wrote %s\n", opts.out)
		} else {
			// The console print appends a second newline after the text's own;
			// the file write does not.
			fmt.Print(text + "\n")
		}
	}
	return exitcode.OK
}

// renderReport is cli._render_report: the header, the phase summary, the gate
// block, every derived model that exists, and the artifact census. A model that
// is absent contributes nothing — absence is never a zero line.
func renderReport(target, dir string) string {
	day := filepath.Base(filepath.Dir(dir))
	run := strings.TrimPrefix(filepath.Base(dir), target+"-")
	gatesDoc := orEmpty(readArtifactN(filepath.Join(dir, "gates.json")))
	topo := orEmpty(readArtifactN(filepath.Join(dir, "topo.json")))
	dpuModel := orEmpty(readArtifactN(filepath.Join(dir, "dpu.json")))
	tenancyModel := orEmpty(readArtifactN(filepath.Join(dir, "tenancy.json")))
	swModel := orEmpty(readArtifactN(filepath.Join(dir, "sw.json")))
	overlayModel := orEmpty(readArtifactN(filepath.Join(dir, "overlay.json")))
	stateDoc := readArtifactN(filepath.Join(dir, "state.json"))

	lines := []string{
		fmt.Sprintf("# %s — run %s/%s", target, day, run),
		"",
		"phases: " + pyPhasesJSON(phaseSummary(stateDoc)),
		"",
	}
	if len(gatesDoc) > 0 {
		profile := "?"
		if v, ok := gatesDoc["profile"]; ok {
			profile = pyfmt.Text(v)
		}
		var gateRows []map[string]any
		for _, row := range jsonx.List(gatesDoc["gates"]) {
			if m, ok := row.(map[string]any); ok {
				gateRows = append(gateRows, m)
			}
		}
		lines = append(lines, "```")
		lines = append(lines, (&gates.GateReport{
			Profile: profile,
			Gates:   gateRows,
			Summary: jsonx.Map(gatesDoc["summary"]),
		}).Lines()...)
		lines = append(lines, "```", "")
	}
	if len(topo) > 0 {
		lines = append(lines, radix.Summarize(topo), "")
	}
	if len(dpuModel) > 0 {
		lines = append(lines, dpu.Summarize(dpuModel), "")
	}
	if len(tenancyModel) > 0 {
		lines = append(lines, tenancy.Summarize(tenancyModel), "")
	}
	if len(swModel) > 0 {
		lines = append(lines, swmatrix.Summarize(swModel), "")
	}
	if len(overlayModel) > 0 {
		lines = append(lines, "```", overlay.Summarize(overlayModel), "```", "")
	}
	lines = append(lines, "", "artifacts: "+strings.Join(sortedJSONNames(dir), ", "))
	return strings.Join(lines, "\n") + "\n"
}

// runSw prints the software matrix of every run on disk, one artifact per
// target: a version skew is a fabric finding, and each target's gates must be
// able to see it.
func runSw(opts *options) int {
	runs := discoverRuns(opts.results)
	names := make([]string, 0, len(runs))
	for name := range runs {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		model := readArtifactN(filepath.Join(runs[name], "sw.json"))
		if model == nil {
			continue
		}
		dir := runs[name]
		day := filepath.Base(filepath.Dir(dir))
		run := strings.TrimPrefix(filepath.Base(dir), name+"-")
		fmt.Printf("--- %s (%s/%s)\n%s\n", name, day, run, swmatrix.Summarize(model))
	}
	return exitcode.OK
}

// runView prints one derived model of every run on disk, the way `fab overlay`,
// `fab topo`, `fab dpu` and `fab tenancy` read a results tree: a header per
// target, then the same Summarize the report renders.
func runView(opts *options, file string, summarize func(map[string]any) string) int {
	runs := discoverRuns(opts.results)
	if len(runs) == 0 {
		fmt.Fprintf(os.Stderr, "fab: no runs under %s\n", opts.results)
		return exitcode.Incomplete
	}
	names := make([]string, 0, len(runs))
	for name := range runs {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		model := artifact.ReadMapOrNil(filepath.Join(runs[name], file))
		if model == nil {
			continue
		}
		dir := runs[name]
		day := filepath.Base(filepath.Dir(dir))
		run := strings.TrimPrefix(filepath.Base(dir), name+"-")
		fmt.Printf("--- %s (%s/%s)\n%s\n", name, day, run, summarize(model))
	}
	return exitcode.OK
}

func runOverlay(opts *options) int { return runView(opts, "overlay.json", overlay.Summarize) }

func runTopo(opts *options) int { return runView(opts, "topo.json", radix.Summarize) }

func runDPU(opts *options) int { return runView(opts, "dpu.json", dpu.Summarize) }

func runTenancy(opts *options) int { return runView(opts, "tenancy.json", tenancy.Summarize) }

// runBaseline promotes the newest run's metrics.json of every target to one
// baseline file, through the canonical writer: the promoted file is an
// artifact, and diff reads it as one.
func runBaseline(opts *options) int {
	out := opts.out
	if out == "" {
		out = "baselines/metrics.json"
	}
	runs := discoverRuns(opts.results)
	names := make([]string, 0, len(runs))
	for name := range runs {
		names = append(names, name)
	}
	sort.Strings(names)
	payload := map[string]any{}
	for _, name := range names {
		metrics := readArtifactN(filepath.Join(runs[name], "metrics.json"))
		if metrics == nil {
			metrics = map[string]any{}
		}
		payload[name] = metrics
	}
	if err := collect.WriteJSON(out, payload); err != nil {
		fmt.Fprintf(os.Stderr, "fab baseline: %v\n", err)
		return exitcode.Error
	}
	fmt.Printf("wrote %s (%d targets)\n", out, len(payload))
	return exitcode.OK
}
