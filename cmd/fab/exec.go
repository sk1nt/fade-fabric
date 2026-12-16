package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/sk1nt/fade-fabric/internal/artifact"
	"github.com/sk1nt/fade-fabric/internal/collect"
	"github.com/sk1nt/fade-fabric/internal/commission"
	"github.com/sk1nt/fade-fabric/internal/domains"
	"github.com/sk1nt/fade-fabric/internal/dpu"
	"github.com/sk1nt/fade-fabric/internal/gates"
	"github.com/sk1nt/fade-fabric/internal/metrics"
	"github.com/sk1nt/fade-fabric/internal/overlay"
	"github.com/sk1nt/fade-fabric/internal/pyfmt"
	"github.com/sk1nt/fade-fabric/internal/radix"
	"github.com/sk1nt/fade-fabric/internal/spec"
	"github.com/sk1nt/fade-fabric/internal/swmatrix"
	"github.com/sk1nt/fade-fabric/internal/tenancy"
	"github.com/sk1nt/fade-fabric/internal/triage"
)

// runExec is `fab exec`: the exec gate. The claimant builds the fabric and
// asserts it is complete; the verifier re-measures. A claim is only accepted
// when the live fabric agrees with it — "complete" is a measurement, not a
// sentence.
//
// Exit codes: 0 accepted, 1 incomplete, 2 rejected, 3 verification could not
// run.
func runExec(opts *options, sub string) int {
	// Every subcommand but init reads the package from the fixed commission/
	// directory, exactly as the Python CLI pins it; init writes wherever
	// --out says.
	packageDir := filepath.Join("commission", opts.site)
	switch sub {
	case "init":
		return execInit(opts, filepath.Join(execOutDir(opts), opts.site))
	case "status":
		return execStatus(packageDir)
	case "checklist":
		return execChecklist(opts, packageDir)
	case "sign":
		return execSign(opts, packageDir)
	case "verify":
		return execVerify(opts, packageDir)
	case "bundle":
		return execBundle(opts, packageDir)
	case "import":
		return execImport(opts)
	default:
		fmt.Fprintf(os.Stderr, "fab exec: unknown subcommand %q\n", sub)
		return exitRejected
	}
}

// execOutDir is the package root: --out for init, the fixed "commission"
// directory for every other subcommand, exactly as the Python CLI pins it.
func execOutDir(opts *options) string {
	if opts.out != "" {
		return opts.out
	}
	return "commission"
}

func execInit(opts *options, packageDir string) int {
	targets, err := selectTargets(opts)
	if err != nil {
		fmt.Fprintf(os.Stderr, "fab exec init: %v\n", err)
		return exitRejected
	}
	profile := opts.profile
	if profile == "" {
		profile = "fabric"
	}
	minutes := opts.burninMinutes
	if minutes == 0 {
		minutes = 30
	}
	witness := opts.witnessRuns
	if witness == 0 {
		witness = 2
	}
	if err := os.MkdirAll(packageDir, 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "fab exec init: %v\n", err)
		return exitError
	}
	names := make([]string, 0, len(targets))
	for _, t := range targets {
		names = append(names, t.Name)
	}
	scope := commission.Scope{
		Site:          opts.site,
		Fabric:        "default",
		Description:   opts.description,
		Targets:       names,
		GatesProfile:  profile,
		Pinned:        map[string]any{"repo_sha": repoSHA()},
		Expected:      map[string]any{},
		BurninMinutes: minutes,
		WitnessRuns:   witness,
		CreatedAt:     collect.UTCNow(),
	}
	scopeDict := scope.ToDict()
	if err := collect.WriteJSON(filepath.Join(packageDir, "scope.json"), scopeDict); err != nil {
		fmt.Fprintf(os.Stderr, "fab exec init: %v\n", err)
		return exitError
	}
	accept := commission.DefaultAcceptance(profile)
	if err := collect.WriteJSON(filepath.Join(packageDir, "acceptance.json"), accept); err != nil {
		fmt.Fprintf(os.Stderr, "fab exec init: %v\n", err)
		return exitError
	}
	checklist, err := commission.NewChecklist(defaultChecklist(targets, minutes))
	if err != nil {
		fmt.Fprintf(os.Stderr, "fab exec init: %v\n", err)
		return exitRejected
	}
	if err := collect.WriteJSON(filepath.Join(packageDir, "checklist.json"), checklist); err != nil {
		fmt.Fprintf(os.Stderr, "fab exec init: %v\n", err)
		return exitError
	}
	scopeMarkdown, err := commission.RenderScopeMarkdown(scopeDict, checklist, accept)
	if err != nil {
		fmt.Fprintf(os.Stderr, "fab exec init: %v\n", err)
		return exitError
	}
	if err := os.WriteFile(filepath.Join(packageDir, "SCOPE.md"), []byte(scopeMarkdown), 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "fab exec init: %v\n", err)
		return exitError
	}
	if err := os.WriteFile(filepath.Join(packageDir, "HOWTO.md"), []byte(commission.RenderHowTo(scopeDict)), 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "fab exec init: %v\n", err)
		return exitError
	}
	fmt.Printf("created %s\n", packageDir)
	fmt.Printf("  hand it over with: fab exec bundle --site %s\n", opts.site)
	return exitOK
}

func execStatus(packageDir string) int {
	status, err := commission.Status(packageDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "fab exec status: %v\n", err)
		return exitError
	}
	printJSON(status)
	return exitOK
}

func execChecklist(opts *options, packageDir string) int {
	checklist, err := readPackageJSON(filepath.Join(packageDir, "checklist.json"))
	if err != nil {
		fmt.Fprintf(os.Stderr, "fab exec checklist: %v\n", err)
		return exitError
	}
	evidence := splitList(opts.evidence)
	if _, err := commission.MarkItem(checklist, opts.item, opts.done, opts.owner, opts.note, evidence); err != nil {
		fmt.Fprintf(os.Stderr, "fab exec checklist: %v\n", err)
		return exitRejected
	}
	if err := collect.WriteJSON(filepath.Join(packageDir, "checklist.json"), checklist); err != nil {
		fmt.Fprintf(os.Stderr, "fab exec checklist: %v\n", err)
		return exitError
	}
	printJSON(commission.ChecklistProgress(checklist))
	return exitOK
}

func execSign(opts *options, packageDir string) int {
	scope, err := commission.LoadScope(packageDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "fab exec sign: %v\n", err)
		return exitRejected
	}
	checklist, err := readPackageJSON(filepath.Join(packageDir, "checklist.json"))
	if err != nil {
		fmt.Fprintf(os.Stderr, "fab exec sign: %v\n", err)
		return exitError
	}
	run := opts.run
	if run == "" {
		day, runID := newestRunForTarget(opts.results, opts.site)
		if day != "" {
			run = day + "/" + runID
		}
	}
	claim, err := commission.MakeClaim(packageDir, opts.claimant, opts.note, run, checklist, scope, "")
	if err != nil {
		fmt.Fprintf(os.Stderr, "fab exec sign: %v\n", err)
		return exitError
	}
	signature := pyfmt.Text(claim["signature"])
	if signature == "unsigned" {
		signature = "unsigned"
	} else if len(signature) > 16 {
		signature = signature[:16]
	}
	printJSON(map[string]any{
		"claimant":  claim["claimant"],
		"run":       claim["run"],
		"signature": signature,
		"evidence":  len(orMap(claim["evidence_hashes"])),
	})
	return exitOK
}

func execVerify(opts *options, packageDir string) int {
	var baseline map[string]any
	if opts.baseline != "" {
		raw, err := readPackageJSON(opts.baseline)
		if err != nil {
			fmt.Fprintf(os.Stderr, "fab exec verify: %v\n", err)
			return exitError
		}
		baseline = raw
	}
	var collector commission.Collector
	var bench commission.BenchRunner
	if !opts.offline {
		if !fileExists(opts.hosts) {
			fmt.Fprintln(os.Stderr, "fab: --offline was not asked for and config/hosts.json is absent")
			return exitError
		}
		targets, err := spec.LoadTargets(opts.hosts)
		if err != nil {
			fmt.Fprintf(os.Stderr, "fab exec verify: %v\n", err)
			return exitRejected
		}
		scope, err := commission.LoadScope(packageDir)
		if err != nil {
			fmt.Fprintf(os.Stderr, "fab exec verify: %v\n", err)
			return exitRejected
		}
		inScope := textSet(scope["targets"])
		var scoped []spec.Target
		for _, t := range targets {
			if inScope[t.Name] {
				scoped = append(scoped, t)
			}
		}
		gatesRaw, err := gates.LoadGates("config/gates.json")
		if err != nil {
			fmt.Fprintf(os.Stderr, "fab exec verify: %v\n", err)
			return exitRejected
		}
		vendors, err := spec.LoadTemplates(opts.templates)
		if err != nil {
			vendors = map[string]any{}
		}
		collector = liveCollector(opts, scoped, vendors, gatesRaw)
		if !opts.noBench {
			bench = witnessBench(scoped, opts)
		}
	}
	gatesRaw, err := gates.LoadGates("config/gates.json")
	if err != nil {
		fmt.Fprintf(os.Stderr, "fab exec verify: %v\n", err)
		return exitRejected
	}
	payload, err := commission.Verify(packageDir, commission.VerifyOpts{
		Collector:       collector,
		BenchRunner:     bench,
		BaselineMetrics: baseline,
		GatesConfig:     gatesRaw,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "fab exec verify: %v\n", err)
		return exitError
	}
	fmt.Println(strings.Join(verificationLines(payload), "\n"))
	code, ok := commission.ExitCodes[pyfmt.Text(payload["verdict"])]
	if !ok {
		return exitError
	}
	return code
}

func execBundle(opts *options, packageDir string) int {
	out := opts.out
	if out == "" {
		out = "dist"
	}
	target, err := commission.Bundle(packageDir, out)
	if err != nil {
		fmt.Fprintf(os.Stderr, "fab exec bundle: %v\n", err)
		return exitError
	}
	fmt.Printf("wrote %s\n", target)
	return exitOK
}

func execImport(opts *options) int {
	into := opts.into
	if into == "" {
		into = "commission"
	}
	destination, err := commission.ImportBundle(opts.bundlePath, into)
	if err != nil {
		fmt.Fprintf(os.Stderr, "fab exec import: %v\n", err)
		return exitError
	}
	fmt.Printf("imported to %s\nnext: fab exec verify --site %s\n", destination, filepath.Base(destination))
	return exitOK
}

// verificationLines is the terminal form of a verify payload: the verdict
// line, then one line per check with its detail truncated to 150.
func verificationLines(payload map[string]any) []string {
	lines := []string{fmt.Sprintf("verify[%s]: %s", pyfmt.Text(payload["site"]), strings.ToUpper(pyfmt.Text(payload["verdict"])))}
	for _, raw := range anyList(payload["checks"]) {
		row := anyMap(raw)
		// Python renders the detail through json.dumps, so a string detail
		// arrives quoted; the terminal line is not the raw reason.
		b, err := artifact.Dumps(row["detail"])
		detail := ""
		if err == nil {
			detail = string(b)
		}
		if len(detail) > 150 {
			detail = detail[:150]
		}
		lines = append(lines, fmt.Sprintf("  %-10s %s :: %s", strings.ToUpper(pyfmt.Text(row["verdict"])), pyfmt.Text(row["check"]), detail))
	}
	return lines
}

// liveCollector is the commission.verify collector: a real fan-out behind the
// injected protocol. It collects, maps and verifies the scoped targets into a
// fresh run layout, then reads the artifacts back as the collected facts.
func liveCollector(opts *options, scoped []spec.Target, vendors map[string]any, gatesRaw map[string]any) commission.Collector {
	return func(scope map[string]any, layout collect.Layout) (map[string]any, error) {
		collect.Collect(scoped, layout, collect.CollectOpts{
			Probes:   splitList(opts.probes),
			Vendors:  vendors,
			CTLDir:   opts.ctlDir,
			Timeout:  opts.timeout,
			Parallel: opts.parallel,
		})
		expectations := orEmpty(loadJSONFile(opts.expectations))
		design := loadJSONFile(opts.design)
		profile := pyfmt.Text(scope["gates_profile"])
		gateList, err := gates.GatesFor(gatesRaw, profile)
		if err != nil {
			return nil, err
		}
		metricsOut := map[string]any{}
		overlayFails := map[string]any{}
		runs := map[string]any{}
		var burnin map[string]any
		for _, t := range scoped {
			name := t.Name
			dir := layout.DirFor(name)
			facts := readArtifactN(filepath.Join(dir, "facts.json"))
			nos := readArtifactN(filepath.Join(dir, "nos.json"))
			one := map[string]map[string]any{name: facts}
			nosOne := map[string]map[string]any{name: nos}
			overlayModel := overlay.Build(one, nosOne, expectations)
			collect.WriteJSON(filepath.Join(dir, "overlay.json"), overlayModel)
			topo := radix.Build(one, nosOne, overlayModel, design)
			collect.WriteJSON(filepath.Join(dir, "topo.json"), topo)
			dpuModel := dpu.Build(one)
			collect.WriteJSON(filepath.Join(dir, "dpu.json"), dpuModel)
			tenancyModel := tenancy.Build(one, expectations)
			collect.WriteJSON(filepath.Join(dir, "tenancy.json"), tenancyModel)
			swModel := swmatrix.Build(map[string]map[string]any{name: facts}, map[string]map[string]any{name: nos})
			collect.WriteJSON(filepath.Join(dir, "sw.json"), swModel)
			domainsModel := domains.Build(one, swModel)
			collect.WriteJSON(filepath.Join(dir, "domains.json"), domainsModel)
			triageModel := triage.Build(domainsModel, nil)
			collect.WriteJSON(filepath.Join(dir, "triage.json"), triageModel)

			flat := metrics.Merge(
				metrics.NodeMetrics(facts),
				metrics.OverlayMetrics(overlayModel),
				metrics.TopoMetrics(topo),
				metrics.EvpnMetrics(map[string]any{name: nos}, map[string]any{name: facts}),
				metrics.DpuMetrics(dpuModel),
				metrics.TenancyMetrics(tenancyModel),
				metrics.SwMetrics(swModel),
				metrics.DomainMetrics(domainsModel),
			)
			substrate, _ := flat["_substrate"].(map[string]any)
			if substrate == nil {
				substrate = map[string]any{}
			}
			substrate["nos"] = nos["commands"] != nil
			substrate["overlay"] = len(anyList(overlayModel["vnis"])) > 0
			flat["_substrate"] = substrate
			collect.WriteJSON(filepath.Join(dir, "metrics.json"), flat)
			report := gates.Evaluate(flat, gateList, profile, true, name)
			collect.WriteJSON(filepath.Join(dir, "gates.json"), report.ToDict())

			if m := loadJSONFile(filepath.Join(dir, "metrics.json")); m != nil {
				metricsOut[name] = m
			}
			var fails []string
			for _, raw := range anyList(overlayModel["checks"]) {
				if pyfmt.Text(anyMap(raw)["verdict"]) == "fail" {
					fails = append(fails, pyfmt.Text(anyMap(raw)["check"]))
				}
			}
			overlayFails[name] = anyOf(fails)
			runs[name] = layout.Day + "/" + layout.RunID
			if burnin == nil {
				if soak := loadJSONFile(filepath.Join(dir, "burnin", "soak.json")); soak != nil {
					burnin = soak
				}
			}
		}
		return map[string]any{
			"metrics":             metricsOut,
			"runs":                runs,
			"overlay_check_fails": overlayFails,
			"burnin":              burnin,
		}, nil
	}
}

// witnessBench re-runs the NCCL bench witness-runs times and returns the
// bus-bw samples the acceptance contract judges.
func witnessBench(targets []spec.Target, opts *options) commission.BenchRunner {
	return func(scope map[string]any, target string) []map[string]any {
		runs := pyfmt.ToInt(scope["witness_runs"])
		if runs == 0 {
			runs = 2
		}
		var named *spec.Target
		for i := range targets {
			if targets[i].Name == target {
				named = &targets[i]
				break
			}
		}
		if named == nil {
			return nil
		}
		samples := make([]map[string]any, 0, runs)
		for i := 0; i < runs; i++ {
			row := collect.RunBench(*named, "nccl",
				map[string]string{"FABRIC_I_KNOW_LOAD_IS_SHARED": "1"},
				[]string{"--collectives", "allreduce", "--sizes", "256M"},
				opts.timeout, opts.ctlDir)
			parsed := collect.ParseBench(row.Text)
			var busbws []float64
			for _, raw := range anyList(parsed["collectives"]) {
				rowMap := anyMap(raw)
				if rowMap["busbw_gbps"] != nil {
					busbws = append(busbws, pyfmt.ToFloat(rowMap["busbw_gbps"]))
				}
			}
			var minBW any
			if len(busbws) > 0 {
				min := busbws[0]
				for _, bw := range busbws {
					if bw < min {
						min = bw
					}
				}
				minBW = min
			}
			samples = append(samples, map[string]any{
				"bench.min_busbw_gbps": minBW,
				"status":               parsed["status"],
				"reason":               parsed["reason"],
			})
		}
		return samples
	}
}

// newestRunForTarget mirrors state.newest_run: the most recent run day/runid
// with a state.json, restricted to one target.
func newestRunForTarget(root, target string) (string, string) {
	days, err := os.ReadDir(root)
	if err != nil {
		return "", ""
	}
	var dayNames []string
	for _, d := range days {
		if d.IsDir() && len(d.Name()) == 10 && strings.HasPrefix(d.Name(), "20") {
			dayNames = append(dayNames, d.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(dayNames)))
	found := false
	bestDay, bestRun, bestTarget := "", "", ""
	for _, day := range dayNames {
		runs, err := os.ReadDir(filepath.Join(root, day))
		if err != nil {
			continue
		}
		var runNames []string
		for _, r := range runs {
			if r.IsDir() {
				runNames = append(runNames, r.Name())
			}
		}
		sort.Sort(sort.Reverse(sort.StringSlice(runNames)))
		for _, run := range runNames {
			_, targetName, runID := splitRunDir(run)
			if target != "" && targetName != target {
				continue
			}
			if !fileExists(filepath.Join(root, day, run, "state.json")) {
				continue
			}
			if !found || day > bestDay || (day == bestDay && (runIDNewer(runID, bestRun) || (runID == bestRun && targetName > bestTarget))) {
				bestDay, bestRun, bestTarget = day, runID, targetName
				found = true
			}
		}
		if found {
			return bestDay, bestRun
		}
	}
	return "", ""
}

func readPackageJSON(path string) (map[string]any, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	v, err := artifact.Decode(raw)
	if err != nil {
		return nil, err
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s: not a JSON object", path)
	}
	return m, nil
}

// defaultChecklist is the ten-item checklist every package starts with, with
// the two items a fabric without vendor targets or without GPU targets does
// not carry as required.
func defaultChecklist(targets []spec.Target, minutes int) []map[string]any {
	items := []map[string]any{
		{"id": "1", "phase": "inventory", "text": "Every target answers and the census parses",
			"owner": nil, "required": true, "evidence": []any{"facts.json"}, "gates": []any{}},
		{"id": "2", "phase": "inventory", "text": "Vendor captures collected on every switch (no placeholder commands left)",
			"owner": nil, "required": true, "evidence": []any{"nos.json"}, "gates": []any{}},
		{"id": "3", "phase": "map",
			"text":  "Topology + radix recorded; every node's PCIe width and root-complex grouping is understood",
			"owner": nil, "required": true, "evidence": []any{"topo.json"},
			"gates": []any{"gpu.pcie_width", "gpu.pcie_gen"}},
		{"id": "4", "phase": "map", "text": "Overlay model recorded: VNIs, VTEPs, RD/RTs, IRB/anycast, BUM path",
			"owner": nil, "required": true, "evidence": []any{"overlay.json"},
			"gates": []any{"overlay.vni_count", "overlay.vtep_count"}},
		{"id": "5", "phase": "verify", "text": "All blocking gates green, none skipped, on a re-run",
			"owner": nil, "required": true, "evidence": []any{"gates.json"},
			"gates": []any{"gpu.nccl_present", "net.memlock_raised", "overlay.anycast_mac_uniform"}},
		{"id": "6", "phase": "bench", "text": "Collective bus bandwidth measured, twice, within 15% of each other",
			"owner": nil, "required": true, "evidence": []any{"bench/nccl.json"},
			"gates": []any{"bench.min_busbw"}},
		{"id": "7", "phase": "bench", "text": "Overlay data path measured: cross-VNI reachability, PMTU, throughput",
			"owner": nil, "required": true, "evidence": []any{"bench/overlay.json"},
			"gates": []any{"overlay.pmtu", "overlay.rtt"}},
		{"id": "8", "phase": "burnin", "text": fmt.Sprintf("%d min soak with zero throttle events and zero Xid errors", minutes),
			"owner": nil, "required": true, "evidence": []any{"burnin/soak.json"},
			"gates": []any{"burnin.temp", "burnin.throttle", "burnin.xid"}},
		{"id": "9", "phase": "operate", "text": "Baseline promoted and a drift report generated from it",
			"owner": nil, "required": true, "evidence": []any{"metrics.json"}, "gates": []any{}},
		{"id": "10", "phase": "operate", "text": "Runbooks written for the faults most likely on this fabric, citing this run",
			"owner": nil, "required": true, "evidence": []any{}, "gates": []any{}},
	}
	hasVendor, hasGPU := false, false
	for _, t := range targets {
		if t.Vendor != "" {
			hasVendor = true
		}
		if t.HasRole("gpu-node") {
			hasGPU = true
		}
	}
	if !hasVendor {
		items[1]["required"] = false
		items[1]["note"] = "no vendor targets in scope"
	}
	if !hasGPU {
		items[6]["required"] = false
		items[6]["note"] = "no GPU targets in scope"
	}
	return items
}

func orMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	if m == nil {
		return map[string]any{}
	}
	return m
}

func textSet(v any) map[string]bool {
	out := map[string]bool{}
	for _, item := range anyList(v) {
		if s, ok := item.(string); ok {
			out[s] = true
		}
	}
	return out
}

func anyOf(items []string) []any {
	out := make([]any, len(items))
	for i, item := range items {
		out[i] = item
	}
	return out
}

// repoSHA is the pinned provenance the verifier demands: the repo's HEAD. It
// walks up from the working directory to the repo root, the way Python's
// provenance pins itself to REPO_ROOT rather than to wherever it was invoked.
func repoSHA() string {
	root, err := os.Getwd()
	if err == nil {
		for {
			if _, err := os.Stat(filepath.Join(root, ".git")); err == nil {
				break
			}
			parent := filepath.Dir(root)
			if parent == root {
				break
			}
			root = parent
		}
	}
	out, err := exec.Command("git", "-C", root, "rev-parse", "HEAD").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
