package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/sk1nt/fade-fabric/internal/artifact"
	"github.com/sk1nt/fade-fabric/internal/collect"
	"github.com/sk1nt/fade-fabric/internal/domains"
	"github.com/sk1nt/fade-fabric/internal/dpu"
	"github.com/sk1nt/fade-fabric/internal/gates"
	"github.com/sk1nt/fade-fabric/internal/metrics"
	"github.com/sk1nt/fade-fabric/internal/overlay"
	"github.com/sk1nt/fade-fabric/internal/radix"
	"github.com/sk1nt/fade-fabric/internal/spec"
	"github.com/sk1nt/fade-fabric/internal/swmatrix"
	"github.com/sk1nt/fade-fabric/internal/tenancy"
	"github.com/sk1nt/fade-fabric/internal/triage"
)

// normalize turns the json.Number values artifact.Decode produces back into the
// int/float64 the derivation packages expect: integral without a decimal point is
// an int, anything else a float64. This is the boundary between the on-disk JSON
// and the in-memory models.
func normalize(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			t[k] = normalize(val)
		}
		return t
	case []any:
		for i, val := range t {
			t[i] = normalize(val)
		}
		return t
	case json.Number:
		f, err := t.Float64()
		if err != nil {
			return t.String()
		}
		if !strings.Contains(t.String(), ".") && !strings.Contains(t.String(), "e") &&
			!strings.Contains(t.String(), "E") {
			return int(f)
		}
		return f
	default:
		return v
	}
}

// readArtifactN reads and normalizes a JSON artifact.
func readArtifactN(path string) map[string]any {
	m := readArtifact(path)
	if m == nil {
		return nil
	}
	return normalize(m).(map[string]any)
}

// loadJSONFile reads a JSON payload, returning nil when the file is absent — the
// way cli._expectations/_design treat a missing intent file as empty intent.
func loadJSONFile(path string) map[string]any {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	v, err := artifact.Decode(raw)
	if err != nil {
		return nil
	}
	m, _ := v.(map[string]any)
	if m == nil {
		return nil
	}
	return normalize(m).(map[string]any)
}

// selectTargets loads the inventory and applies --targets, without the vendor
// template check map/verify do not need.
func selectTargets(opts *options) ([]spec.Target, error) {
	targets, err := spec.LoadTargets(opts.hosts)
	if err != nil {
		return nil, err
	}
	return spec.Select(targets, opts.targets)
}

// newestRunDir finds the lexicographically greatest day/runid under a results root.
func newestRunDir(root string) (string, string) {
	days, err := os.ReadDir(root)
	if err != nil {
		return "", ""
	}
	bestDay, bestRun := "", ""
	for _, day := range days {
		if !day.IsDir() || len(day.Name()) != 10 {
			continue
		}
		runs, err := os.ReadDir(filepath.Join(root, day.Name()))
		if err != nil {
			continue
		}
		for _, run := range runs {
			if !run.IsDir() {
				continue
			}
			// Compare by runid, not the raw directory name: a named run
			// ("runner-scratch") must not outrank a timestamp runid.
			if day.Name() > bestDay || (day.Name() == bestDay && runIDNewer(runKey(run.Name()), runKey(bestRun))) {
				bestDay, bestRun = day.Name(), run.Name()
			}
		}
	}
	return bestDay, bestRun
}

// layoutForPhase is the map/verify layout rule: continue the newest run unless a
// day/runid is pinned.
func layoutForPhase(opts *options) collect.Layout {
	if opts.day != "" && opts.runid != "" {
		return collect.ForRun(opts.results, opts.day, opts.runid)
	}
	day, run := newestRunDir(opts.results)
	if day != "" && run != "" {
		runID := strings.TrimPrefix(run, targetOfRun(run)+"-")
		return collect.ForRun(opts.results, day, runID)
	}
	return collect.NewLayout(opts.results, opts.runid)
}

func targetOfRun(run string) string {
	if i := strings.LastIndex(run, "-"); i > 0 {
		return run[:i]
	}
	return run
}

func factsByTarget(layout collect.Layout, targets []spec.Target) map[string]map[string]any {
	out := map[string]map[string]any{}
	for _, t := range targets {
		if m := readArtifactN(layout.Artifact(t.Name, "facts.json")); m != nil {
			out[t.Name] = m
		}
	}
	return out
}

func nosByTarget(layout collect.Layout, targets []spec.Target) map[string]map[string]any {
	out := map[string]map[string]any{}
	for _, t := range targets {
		if m := readArtifactN(layout.Artifact(t.Name, "nos.json")); m != nil {
			out[t.Name] = m
		}
	}
	return out
}

// runMap derives overlay/topo/dpu/tenancy/sw/domains/triage from a census.
func runMap(opts *options) int {
	targets, err := selectTargets(opts)
	if err != nil {
		fmt.Fprintf(os.Stderr, "fab map: %v\n", err)
		return exitRejected
	}
	layout := layoutForPhase(opts)
	facts := factsByTarget(layout, targets)
	nos := nosByTarget(layout, targets)
	expectations := orEmpty(loadJSONFile(opts.expectations))
	design := loadJSONFile(opts.design)
	swModel := swmatrix.Build(facts, nos)

	names := make([]string, 0, len(targets))
	for _, t := range targets {
		names = append(names, t.Name)
	}
	sort.Strings(names)
	for _, name := range names {
		dir := layout.DirFor(name)
		one := map[string]map[string]any{name: facts[name]}
		nosOne := map[string]map[string]any{name: nos[name]}
		overlayModel := overlay.Build(one, nosOne, expectations)
		if err := collect.WriteJSON(filepath.Join(dir, "overlay.json"), overlayModel); err != nil {
			fmt.Fprintf(os.Stderr, "%s: overlay.json: %v\n", name, err)
			return exitError
		}
		topo := radix.Build(one, nosOne, overlayModel, design)
		if err := collect.WriteJSON(filepath.Join(dir, "topo.json"), topo); err != nil {
			fmt.Fprintf(os.Stderr, "%s: topo.json: %v\n", name, err)
			return exitError
		}
		dpuModel := dpu.Build(one)
		collect.WriteJSON(filepath.Join(dir, "dpu.json"), dpuModel)
		tenancyModel := tenancy.Build(one, expectations)
		collect.WriteJSON(filepath.Join(dir, "tenancy.json"), tenancyModel)
		collect.WriteJSON(filepath.Join(dir, "sw.json"), swModel)
		domainsModel := domains.Build(one, swModel)
		collect.WriteJSON(filepath.Join(dir, "domains.json"), domainsModel)
		triageModel := triage.Build(domainsModel, nil)
		collect.WriteJSON(filepath.Join(dir, "triage.json"), triageModel)

		verdict := "skip"
		if len(anyList(overlayModel["vnis"])) > 0 || len(anyList(overlayModel["vteps"])) > 0 || len(anyMap(topo["nodes"])) > 0 {
			verdict = "pass"
		}
		reason := any(nil)
		if len(anyList(overlayModel["vnis"])) == 0 {
			reason = "no VXLAN/EVPN state found"
		}
		state := loadRunState(layout, name)
		state.Record("map", collect.RecordState{
			Status:    "done",
			Verdict:   verdict,
			Artifacts: []string{"overlay.json", "topo.json", "dpu.json", "tenancy.json", "sw.json", "domains.json", "triage.json"},
			Reason:    anyText(reason),
			Detail: map[string]any{
				"vnis":        len(anyList(overlayModel["vnis"])),
				"vteps":       len(anyList(overlayModel["vteps"])),
				"tenants":     len(anyList(tenancyModel["tenants"])),
				"dpu_devices": len(anyList(dpuModel["devices"])),
				"sw_skew":     len(anyList(swModel["skew"])),
			},
		})
		state.Save(layout.Artifact(name, "state.json"))

		radixMap, _ := overlayModel["radix"].(map[string]any)
		fmt.Printf("%s: %d VNIs, %d VTEPs, max BUM fan-out %d\n", name,
			len(anyList(overlayModel["vnis"])), len(anyList(overlayModel["vteps"])), toInt(radixMap["max_bum_fanout"]))
		if path := layout.Artifact(name, "topo.json"); fileExists(path) {
			if m := readArtifact(path); m != nil {
				fmt.Printf("    %s\n", radix.Summarize(m))
			}
		}
	}
	return exitOK
}

func loadRunState(layout collect.Layout, name string) *collect.RunState {
	state, err := collect.LoadState(layout.Artifact(name, "state.json"), name, layout.Day, layout.RunID)
	if err != nil {
		state = collect.NewRunState(name, layout.Day, layout.RunID)
	}
	return state
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func orEmpty(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return m
}

// runVerify flattens metrics, evaluates gates, writes metrics.json and gates.json.
func runVerify(opts *options) int {
	targets, err := selectTargets(opts)
	if err != nil {
		fmt.Fprintf(os.Stderr, "fab verify: %v\n", err)
		return exitRejected
	}
	gatesRaw, err := gates.LoadGates(opts.gates)
	if err != nil {
		fmt.Fprintf(os.Stderr, "fab verify: %v\n", err)
		return exitRejected
	}
	layout := layoutForPhase(opts)
	defaultProfile := defaultGateProfile(gatesRaw)
	worst := exitOK
	measured := 0
	names := make([]string, 0, len(targets))
	for _, t := range targets {
		names = append(names, t.Name)
	}
	sort.Strings(names)
	for _, name := range names {
		profile := opts.profile
		if profile == "" {
			profile = recordedProfile(layout, name, gatesRaw)
		}
		if profile == "" {
			profile = defaultProfile
		}
		dir := layout.DirFor(name)
		captured := false
		for _, artifactName := range []string{"facts.json", "nos.json", "overlay.json", "topo.json", "dpu.json", "tenancy.json", "sw.json", "domains.json"} {
			if fileExists(filepath.Join(dir, artifactName)) {
				captured = true
				break
			}
		}
		state := loadRunState(layout, name)
		if !captured {
			state.Record("verify", collect.RecordState{
				Status:  "skipped",
				Verdict: "unmeasured",
				Reason:  fmt.Sprintf("no artifacts for %s in this run (probe it first)", name),
			})
			state.Save(filepath.Join(dir, "state.json"))
			continue
		}
		facts := orEmpty(readArtifactN(filepath.Join(dir, "facts.json")))
		nos := orEmpty(readArtifactN(filepath.Join(dir, "nos.json")))
		overlayModel := orEmpty(readArtifactN(filepath.Join(dir, "overlay.json")))
		topo := orEmpty(readArtifactN(filepath.Join(dir, "topo.json")))
		dpuModel := orEmpty(readArtifactN(filepath.Join(dir, "dpu.json")))
		tenancyModel := orEmpty(readArtifactN(filepath.Join(dir, "tenancy.json")))
		swModel := orEmpty(readArtifactN(filepath.Join(dir, "sw.json")))
		domainsModel := orEmpty(readArtifactN(filepath.Join(dir, "domains.json")))
		rebarModel := orEmpty(readArtifactN(filepath.Join(layout.Root, "rebar.json")))

		flat := metrics.Merge(
			metrics.NodeMetrics(facts),
			metrics.OverlayMetrics(overlayModel),
			metrics.TopoMetrics(topo),
			metrics.EvpnMetrics(map[string]any{name: nos}, map[string]any{name: facts}),
			metrics.DpuMetrics(dpuModel),
			metrics.TenancyMetrics(tenancyModel),
			metrics.SwMetrics(swModel),
			metrics.DomainMetrics(domainsModel),
			metrics.RebarMetrics(rebarModel),
		)
		substrate, _ := flat["_substrate"].(map[string]any)
		if substrate == nil {
			substrate = map[string]any{}
		}
		substrate["nos"] = nos["commands"] != nil
		substrate["overlay"] = len(anyList(overlayModel["vnis"])) > 0
		flat["_substrate"] = substrate

		collect.WriteJSON(filepath.Join(dir, "metrics.json"), flat)
		gateList, err := gates.GatesFor(gatesRaw, profile)
		if err != nil {
			fmt.Fprintf(os.Stderr, "fab verify: %v\n", err)
			return exitRejected
		}
		report := gates.Evaluate(flat, gateList, profile, true, name)
		collect.WriteJSON(filepath.Join(dir, "gates.json"), report.ToDict())
		verdict := report.Verdict()
		if verdict == "warn" {
			verdict = "pass"
		}
		reason := any(nil)
		if blocking := report.Blocking(); len(blocking) > 0 {
			var ids []string
			for _, row := range blocking {
				ids = append(ids, anyText(row["id"]))
			}
			reason = "blocking fails: " + strings.Join(ids, ", ")
		}
		state.Record("verify", collect.RecordState{
			Status:    "done",
			Verdict:   verdict,
			Artifacts: []string{"metrics.json", "gates.json"},
			Reason:    anyText(reason),
			Detail:    report.Summary,
		})
		state.Save(filepath.Join(dir, "state.json"))

		fmt.Printf("%s [%s]\n", name, profile)
		fmt.Println(strings.Join(report.Lines(), "\n"))
		if report.Measured() {
			measured++
		}
		if len(report.Blocking()) > 0 {
			worst = max(worst, exitRejected)
		} else if toInt(report.Summary["fail"]) != 0 || !report.Measured() {
			worst = max(worst, exitIncomplete)
		}
		if opts.explainSkips {
			for _, line := range gates.ExplainSkips(report) {
				fmt.Printf("  skip: %s\n", line)
			}
		}
	}
	if measured == 0 {
		fmt.Fprintf(os.Stderr, "fab: verify measured nothing on %d target(s); this tree is not an accepted fabric (every gate skipped)\n", len(names))
		return max(worst, exitIncomplete)
	}
	return worst
}

func defaultGateProfile(gatesRaw map[string]any) string {
	profiles, _ := gatesRaw["profiles"].(map[string]any)
	if _, ok := profiles["fabric"]; ok {
		return "fabric"
	}
	keys := make([]string, 0, len(profiles))
	for k := range profiles {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if len(keys) == 0 {
		return ""
	}
	return keys[0]
}

func recordedProfile(layout collect.Layout, name string, gatesRaw map[string]any) string {
	path := layout.Artifact(name, "gates.json")
	if !fileExists(path) {
		return ""
	}
	gatesDoc := readArtifactN(path)
	if gatesDoc == nil {
		return ""
	}
	recorded := anyText(gatesDoc["profile"])
	profiles, _ := gatesRaw["profiles"].(map[string]any)
	if recorded != "" {
		if _, ok := profiles[recorded]; ok {
			return recorded
		}
	}
	return ""
}

// runStatus prints one screen: newest run, phases, gate verdicts.
func runStatus(opts *options) int {
	inventory, err := selectTargets(opts)
	if err != nil {
		fmt.Fprintf(os.Stderr, "fab status: %v\n", err)
		return exitRejected
	}
	inventoryNames := map[string]bool{}
	for _, t := range inventory {
		inventoryNames[t.Name] = true
	}
	runs := discoverRuns(opts.results)
	names := map[string]bool{}
	for name := range inventoryNames {
		names[name] = true
	}
	for name := range runs {
		names[name] = true
	}
	sorted := make([]string, 0, len(names))
	for name := range names {
		sorted = append(sorted, name)
	}
	sort.Strings(sorted)
	rows := []map[string]any{}
	for _, name := range sorted {
		dir, ok := runs[name]
		if !ok {
			rows = append(rows, map[string]any{
				"target": name, "run": nil, "in_inventory": inventoryNames[name],
				"reason": fmt.Sprintf("no run for %s under %s", name, opts.results),
			})
			continue
		}
		day := filepath.Base(filepath.Dir(dir))
		run := strings.TrimPrefix(filepath.Base(dir), name+"-")
		state := readArtifactN(filepath.Join(dir, "state.json"))
		gatesDoc := readArtifactN(filepath.Join(dir, "gates.json"))
		row := map[string]any{
			"target": name, "run": day + "/" + run, "in_inventory": inventoryNames[name],
		}
		if state != nil {
			row["phases"] = state["phases"]
		}
		if gatesDoc != nil {
			row["gates"] = gatesDoc["summary"]
			row["verdict"] = gatesDoc["verdict"]
		}
		rows = append(rows, row)
	}
	enc, _ := json.MarshalIndent(rows, "", "  ")
	fmt.Println(string(enc))
	var strangers []string
	for _, row := range rows {
		if row["run"] != nil && !row["in_inventory"].(bool) {
			strangers = append(strangers, fmt.Sprintf("%s (%s)", row["target"], row["run"]))
		}
	}
	if len(strangers) > 0 {
		fmt.Fprintf(os.Stderr, "fab: runs on disk for targets absent from the inventory: %s\n", strings.Join(strangers, ", "))
	}
	return exitOK
}

// runDiff reports drift of the newest run against a metrics baseline.
func runDiff(opts *options) int {
	baseline := orEmpty(loadJSONFile(opts.baseline))
	tolerance := opts.tolerance
	if tolerance == 0 {
		tolerance = 5.0
	}
	targets, err := selectTargets(opts)
	if err != nil {
		fmt.Fprintf(os.Stderr, "fab diff: %v\n", err)
		return exitRejected
	}
	runs := discoverRuns(opts.results)
	names := make([]string, 0, len(targets))
	for _, t := range targets {
		names = append(names, t.Name)
	}
	sort.Strings(names)
	worst := exitOK
	for _, name := range names {
		dir, ok := runs[name]
		if !ok {
			fmt.Printf("%s: no run\n", name)
			continue
		}
		metricsDoc := orEmpty(readArtifactN(filepath.Join(dir, "metrics.json")))
		prior := baseline
		if b, ok := baseline[name].(map[string]any); ok {
			prior = b
		}
		rows := gates.CompareToBaseline(metricsDoc, prior, tolerance)
		fmt.Printf("%s: %d metric(s) moved >%g%%\n", name, len(rows), tolerance)
		for _, row := range rows[:min(20, len(rows))] {
			fmt.Printf("    %s: %s -> %s (%+.1f%%)\n", anyText(row["metric"]),
				pyStr(row["prior"]), pyStr(row["observed"]), toFloat(row["pct"]))
		}
		if len(rows) > 0 {
			worst = max(worst, exitIncomplete)
		}
	}
	return worst
}

func anyMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func pyStr(v any) string {
	if v == nil {
		return "None"
	}
	return fmt.Sprint(v)
}

func toInt(v any) int {
	switch t := v.(type) {
	case int:
		return t
	case float64:
		return int(t)
	default:
		return 0
	}
}

func toFloat(v any) float64 {
	switch t := v.(type) {
	case int:
		return float64(t)
	case float64:
		return t
	default:
		return 0
	}
}
