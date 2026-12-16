// Command fab is the Go execution layer: the collector that reaches a box
// the control plane has not been installed onto.
//
// It ships one static binary carrying the probes, the benches, the transports
// and the artifact writer. A run has to stay re-gatable from its artifacts,
// and the gate set is data.
//
// The exit codes are the contract `fab` already has:
//
//	0 ok          every phase answered
//	1 incomplete  a target skipped or failed, so a report is not the whole picture
//	2 rejected    the arguments are not usable, and nothing ran
//	3 error       the arguments were usable and the work failed
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"github.com/sk1nt/fade-fabric/internal/artifact"
	"github.com/sk1nt/fade-fabric/internal/collect"
	"github.com/sk1nt/fade-fabric/internal/domains"
	"github.com/sk1nt/fade-fabric/internal/probe"
	"github.com/sk1nt/fade-fabric/internal/rebar"
	"github.com/sk1nt/fade-fabric/internal/spec"
	"github.com/sk1nt/fade-fabric/internal/stackup"
	"github.com/sk1nt/fade-fabric/internal/triage"
)

const (
	exitOK         = 0
	exitIncomplete = 1
	exitRejected   = 2
	exitError      = 3
)

// options is the flag set the two live phases share.
type options struct {
	hosts      string
	templates  string
	targets    string
	results    string
	day        string
	runid      string
	ctlDir     string
	parallel   int
	timeout    int
	probes     string
	bench      string
	collective string
	sizes      string
	peer       string
	vrf        string
	sharedLoad bool
	brief      bool
	// Tier-2 analyser flags.
	expectations string
	design       string
	gates        string
	profile      string
	baseline     string
	tolerance    float64
	explainSkips bool
	// Tier-3 answer flags.
	equipment   string
	practices   string
	designs     string
	telemetry   string
	request     string
	gpus        int
	references  string
	search      string
	out         string
	hld         bool
	lld         bool
	check       bool
	offline     bool
	json        bool
	verbose     bool
	walkthrough bool
	// Exec-gate flags.
	site          string
	item          string
	done          bool
	owner         string
	note          string
	evidence      string
	claimant      string
	run           string
	into          string
	description   string
	burninMinutes int
	witnessRuns   int
	// Lifecycle and soak flags.
	minutes      int
	sampleS      int
	toPhase      string
	targetSingle string
	noBench      bool
	noVendors    bool
	bundlePath   string
	// Agent handoff flags.
	agentPhase   string
	agentBackend string
	agentModel   string
	agentURL     string
	agentExtra   string
}

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(exitRejected)
	}
	reordered := reorderArgs(os.Args[1:])
	command := reordered[0]
	args := reordered[1:]
	opts := &options{}
	if command != "preflight" && command != "stackup" && command != "rebar" && command != "exec" {
		if err := parseFlags(opts, args); err != nil {
			fmt.Fprintf(os.Stderr, "fab %s: %v\n", command, err)
			os.Exit(exitRejected)
		}
	}
	switch command {
	case "probe":
		os.Exit(runProbe(opts))
	case "bench":
		os.Exit(runBench(opts))
	case "preflight":
		os.Exit(runPreflight(args))
	case "domains":
		os.Exit(runDomains(opts))
	case "triage":
		os.Exit(runTriage(opts))
	case "stackup":
		os.Exit(runStackup(opts, args))
	case "rebar":
		os.Exit(runRebar(opts, args))
	case "mas-brief":
		os.Exit(runMasBrief(opts))
	case "agent":
		os.Exit(runAgent(opts))
	case "map":
		os.Exit(runMap(opts))
	case "verify":
		os.Exit(runVerify(opts))
	case "overlay":
		os.Exit(runOverlay(opts))
	case "topo":
		os.Exit(runTopo(opts))
	case "dpu":
		os.Exit(runDPU(opts))
	case "tenancy":
		os.Exit(runTenancy(opts))
	case "burnin":
		os.Exit(runBurnin(opts))
	case "run":
		os.Exit(runLifecycle(opts))
	case "mas":
		os.Exit(runMasBrief(opts))
	case "status":
		os.Exit(runStatus(opts))
	case "diff":
		os.Exit(runDiff(opts))
	case "report":
		os.Exit(runReport(opts))
	case "sw":
		os.Exit(runSw(opts))
	case "baseline":
		os.Exit(runBaseline(opts))
	case "references":
		os.Exit(runReferences(opts))
	case "model":
		os.Exit(runModel(opts))
	case "equipment":
		os.Exit(runEquipment(opts))
	case "practices":
		os.Exit(runPractices(opts))
	case "design":
		os.Exit(runDesign(opts))
	case "fleet":
		os.Exit(runFleet(opts))
	case "exec":
		if len(args) == 0 {
			usage()
			os.Exit(exitRejected)
		}
		// The subcommand is the first non-flag token, wherever the flags sit:
		// reorderArgs may have moved flags in front of the verb, and a flag
		// before the subcommand is still a flag, not the subcommand.
		sub := ""
		var rest []string
		skipNext := false
		for _, a := range args {
			if skipNext {
				skipNext = false
				rest = append(rest, a)
				continue
			}
			if strings.HasPrefix(a, "--") {
				name, _, inline := strings.Cut(strings.TrimPrefix(a, "--"), "=")
				if !inline {
					if _, ok := valueFlags[name]; ok {
						skipNext = true
					}
				}
				rest = append(rest, a)
				continue
			}
			if sub == "" {
				sub = a
				continue
			}
			rest = append(rest, a)
		}
		if sub == "" {
			usage()
			os.Exit(exitRejected)
		}
		if sub == "import" {
			var kept []string
			skipNext := false
			for _, a := range rest {
				if skipNext {
					skipNext = false
					kept = append(kept, a)
					continue
				}
				if strings.HasPrefix(a, "--") {
					name, _, inline := strings.Cut(strings.TrimPrefix(a, "--"), "=")
					if !inline {
						if _, ok := valueFlags[name]; ok {
							skipNext = true
						}
					}
					kept = append(kept, a)
					continue
				}
				if opts.bundlePath == "" {
					opts.bundlePath = a
					continue
				}
				kept = append(kept, a)
			}
			rest = kept
		}
		if err := parseFlags(opts, rest); err != nil {
			fmt.Fprintf(os.Stderr, "fab exec: %v\n", err)
			os.Exit(exitRejected)
		}
		os.Exit(runExec(opts, sub))
	case "-h", "--help", "help":
		usage()
		os.Exit(exitOK)
	default:
		fmt.Fprintf(os.Stderr, "fab: unknown command %q\n", command)
		usage()
		os.Exit(exitRejected)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `usage: fab <command> [flags]

commands:
  probe        run the shell census and the vendor captures, write the artifacts
  bench        run a bench script under a size sweep, write bench/<name>.json
  preflight    answer what the control plane can do, touching no host
  domains      print the derived failure-domain view of the newest runs
  triage       print the MRC spraying-incident triage of the newest runs (--brief: MAS brief JSON)
  stackup      the lockstep stack-set ledger: record | judge | quarantine
  rebar        the Digital Rebar provisioning view (--snapshot: build rebar.json)
  mas-brief    the read-only bring-up brief a MAS agent reads
  agent        hand the run to the model (omp -p, or the local router) and record the exchange
  map          derive overlay.json, topo.json, dpu.json, tenancy.json, sw.json from a census
  verify       flatten metrics, evaluate gates, write metrics.json and gates.json
  overlay      the overlay model of the newest runs
  topo         the PCIe radix view of the newest runs
  dpu          the DPU offload view of the newest runs
  tenancy      the tenant isolation view of the newest runs
  burnin       sustained soak with thermal/throttle/Xid sampling
  run          walk the lifecycle to a phase (inventory -> map -> verify -> bench -> burnin)
  mas          the bring-up brief (alias of mas-brief)
  status       one screen: newest run, phases, gate verdicts
  diff         drift of the newest run against a metrics baseline
  report       the markdown report of the newest runs: phases, gates, models, artifacts
  sw           the software matrix of the newest runs, one artifact per target
  baseline     promote the newest runs' metrics.json to a baseline file
  references   the external authorities, joined to the processes that enforce them
  model        the fabric as one object: nodes, switch adjacency, overlay, collectives, gaps
  equipment    the equipment census of a cloud frontend fabric, and the record behind each row
  practices    the expected practices, joined to the authority and the process that fails them
  design       the top-to-bottom build sheet for a GPU count (nodes, rails, tiers, tenants)
  fleet        the fleet telemetry answer: what to collect, what it costs, what size cluster
  exec         the exec gate: init | status | checklist | sign | verify | bundle | import

shared flags:
  --hosts FILE        inventory (default config/hosts.json)
  --targets SPEC      name, group:<g>, role:<r>, fabric:<f>, * (default *)
  --results DIR       run root (default results)
  --day YYYY-MM-DD    pin the run day (default today, UTC)
  --runid ID          pin the run id (default the clock)
  --ctl-dir DIR       ssh control sockets (default a temp dir)
  --parallel N        concurrent targets (default 8)
  --timeout S         per-command budget (default 30)
  --probes LIST       facts,overlay,dpu,tenancy
  --bench NAME        nccl | overlay | dpu | multitenant
  --collectives LIST  nccl bench: collectives (default allreduce,allgather)
  --sizes LIST        nccl bench: sizes (default 8M,256M,2G)
  --peer TARGET       overlay bench: peer
  --vrf NAME          overlay/multitenant bench: tenant VRF
  --i-know-load-is-shared   load a GPU that may be serving
  --minutes N        burnin soak length in minutes (default 30)
  --sample-s N       burnin sample interval in seconds (default 10)
  --to PHASE         fab run stop phase (default verify)
  --target NAME      alias for --targets with a single name
  --expectations FILE   VXLAN/EVPN intent (default config/overlay_expectations.json)
  --design FILE        wiring and tier intent (default config/fabric_design.json)
  --gates FILE         gate thresholds (default config/gates.json)
  --profile NAME       gate profile (default: the recorded one, else the file default)
  --explain-skips     print the command that measures each skipped gate
  --baseline FILE     metrics baseline for diff
  --tolerance PCT     diff tolerance percent (default 5)
  --equipment FILE    the census file (default config/oci-equipment.json)
  --practices FILE    the practices catalog (default config/best_practices.json)
  --designs FILE      design request (default config/designs/dc9k-9000.json)
  --telemetry FILE    signal contract (default config/fleet_telemetry.json)
  --request FILE      pod request (default config/designs/fleet-analytics.json)
  --gpus N            GPU count for the design sheet (default: the request's target_gpus)
  --hld               design: render the versioned high-level design from the SSoT
  --lld               design: render the versioned low-level design from the SSoT
  --references FILE   citation corpus (default config/references.json)
  --search TERM       the authorities whose subject matches every word of TERM
  --out FILE          write the generated page (docs/references.md) to a file
  --check             fetch every source and stamp a freshness verdict
  --offline           with --check: no network was asked for, all unknown
  --json              print the model payload
  --verbose           list every entry's verdict after the coverage view
`)
}

// knownVerbs is the top-level command surface: the tokens reorderArgs reads as
// the verb when one appears before its flags.
var knownVerbs = map[string]struct{}{
	"probe": {}, "bench": {}, "burnin": {}, "run": {}, "preflight": {},
	"domains": {}, "triage": {}, "stackup": {}, "rebar": {}, "mas": {},
	"mas-brief": {}, "agent": {}, "map": {}, "verify": {}, "status": {},
	"diff": {}, "report": {}, "sw": {}, "baseline": {}, "overlay": {},
	"topo": {}, "dpu": {}, "tenancy": {}, "references": {}, "model": {},
	"equipment": {}, "practices": {}, "design": {}, "fleet": {}, "exec": {},
	"help": {}, "-h": {}, "--help": {},
}

// valueFlags are the --flag keys that consume the following token; reorderArgs
// skips that token so a flag value that happens to name a verb is not read as
// the verb. The set mirrors parseFlags' valueOf, ints and floats maps.
var valueFlags = map[string]struct{}{
	"hosts": {}, "templates": {}, "targets": {}, "results": {}, "day": {},
	"runid": {}, "ctl-dir": {}, "probes": {}, "bench": {}, "collectives": {},
	"sizes": {}, "peer": {}, "vrf": {}, "expectations": {}, "design": {},
	"gates": {}, "profile": {}, "baseline": {}, "equipment": {}, "practices": {},
	"designs": {}, "telemetry": {}, "request": {}, "references": {}, "search": {},
	"out": {}, "site": {}, "item": {}, "owner": {}, "note": {}, "evidence": {},
	"claimant": {}, "run": {}, "into": {}, "description": {}, "phase": {},
	"backend": {}, "model": {}, "url": {}, "extra": {}, "target": {}, "to": {},
	"parallel": {}, "timeout": {}, "gpus": {}, "burnin-minutes": {},
	"witness-runs": {}, "minutes": {}, "sample-s": {}, "tolerance": {},
}

// reorderArgs moves a top-level verb that appears after its flags to the front,
// so `fab --hosts h.json status` and `fab status --hosts h.json` are one
// invocation. Flag values are skipped, not scanned: a value that happens to
// name a verb is not the verb. With no verb in the args, the slice is returned
// unchanged.
func reorderArgs(args []string) []string {
	verb := -1
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if _, ok := knownVerbs[arg]; ok {
			verb = i
			break
		}
		if strings.HasPrefix(arg, "--") {
			name, _, inline := strings.Cut(strings.TrimPrefix(arg, "--"), "=")
			if !inline {
				if _, ok := valueFlags[name]; ok {
					i++
				}
			}
		}
	}
	if verb < 0 {
		return args
	}
	out := make([]string, 0, len(args))
	out = append(out, args[verb])
	out = append(out, args[:verb]...)
	out = append(out, args[verb+1:]...)
	return out
}

// parseFlags accepts `--flag value` and `--flag=value`. An unknown flag is a
// rejected argument, exit 2, because a typo in a fabric command is a run that
// measures the wrong box.
func parseFlags(opts *options, args []string) error {
	valueOf := map[string]*string{
		"hosts": &opts.hosts, "templates": &opts.templates, "targets": &opts.targets,
		"results": &opts.results, "day": &opts.day, "runid": &opts.runid,
		"ctl-dir": &opts.ctlDir, "probes": &opts.probes, "bench": &opts.bench,
		"collectives": &opts.collective, "sizes": &opts.sizes, "peer": &opts.peer, "vrf": &opts.vrf,
		"expectations": &opts.expectations, "design": &opts.design, "gates": &opts.gates,
		"profile": &opts.profile, "baseline": &opts.baseline,
		"equipment":  &opts.equipment,
		"practices":  &opts.practices,
		"designs":    &opts.designs,
		"telemetry":  &opts.telemetry,
		"request":    &opts.request,
		"references": &opts.references, "search": &opts.search, "out": &opts.out,
		"site": &opts.site, "item": &opts.item, "owner": &opts.owner, "note": &opts.note,
		"evidence": &opts.evidence, "claimant": &opts.claimant, "run": &opts.run,
		"into": &opts.into, "description": &opts.description,
		"phase": &opts.agentPhase, "backend": &opts.agentBackend, "model": &opts.agentModel,
		"url": &opts.agentURL, "extra": &opts.agentExtra,
		"target": &opts.targetSingle, "to": &opts.toPhase,
	}
	ints := map[string]*int{"parallel": &opts.parallel, "timeout": &opts.timeout, "gpus": &opts.gpus,
		"burnin-minutes": &opts.burninMinutes, "witness-runs": &opts.witnessRuns,
		"minutes": &opts.minutes, "sample-s": &opts.sampleS}
	bools := map[string]*bool{"i-know-load-is-shared": &opts.sharedLoad, "brief": &opts.brief, "explain-skips": &opts.explainSkips,
		"check": &opts.check, "offline": &opts.offline, "json": &opts.json, "verbose": &opts.verbose, "walkthrough": &opts.walkthrough,
		"done": &opts.done, "no-bench": &opts.noBench, "no-vendors": &opts.noVendors,
		"hld": &opts.hld, "lld": &opts.lld}
	floats := map[string]*float64{"tolerance": &opts.tolerance}
	defaults := map[string]string{
		"hosts": "config/hosts.json", "templates": "config/nos_templates.json",
		"targets": "*", "results": "results", "bench": "nccl",
		"collectives": "allreduce,allgather", "sizes": "8M,256M,2G",
		"expectations": "config/overlay_expectations.json", "design": "config/fabric_design.json",
		"gates": "config/gates.json", "references": "config/references.json",
		"equipment": "config/oci-equipment.json",
		"practices": "config/best_practices.json",
		"designs":   "config/designs/dc9k-9000.json",
		"telemetry": "config/fleet_telemetry.json",
		"request":   "config/designs/fleet-analytics.json",
		"minutes":   "30", "sample-s": "10", "to": "verify",
	}
	for key, target := range valueOf {
		if def, ok := defaults[key]; ok {
			*target = def
		}
	}
	opts.parallel, opts.timeout = 8, 30
	opts.minutes, opts.sampleS = 30, 10
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !strings.HasPrefix(arg, "--") {
			return fmt.Errorf("unexpected argument %q", arg)
		}
		name, value, inline := strings.Cut(strings.TrimPrefix(arg, "--"), "=")
		if target, ok := valueOf[name]; ok {
			if !inline {
				if i+1 >= len(args) {
					return fmt.Errorf("--%s needs a value", name)
				}
				i++
				value = args[i]
			}
			*target = value
			continue
		}
		if target, ok := ints[name]; ok {
			if !inline {
				if i+1 >= len(args) {
					return fmt.Errorf("--%s needs a value", name)
				}
				i++
				value = args[i]
			}
			n, err := parseInt(value)
			if err != nil {
				return fmt.Errorf("--%s: %v", name, err)
			}
			*target = n
			continue
		}
		if target, ok := bools[name]; ok {
			if inline {
				b, err := strconv.ParseBool(value)
				if err != nil {
					return fmt.Errorf("--%s: %v", name, err)
				}
				*target = b
				continue
			}
			*target = true
			continue
		}
		if target, ok := floats[name]; ok {
			if !inline {
				if i+1 >= len(args) {
					return fmt.Errorf("--%s needs a value", name)
				}
				i++
				value = args[i]
			}
			f, err := strconv.ParseFloat(value, 64)
			if err != nil {
				return fmt.Errorf("--%s: %v", name, err)
			}
			*target = f
			continue
		}
		return fmt.Errorf("unknown flag --%s", name)
	}
	if opts.parallel < 1 {
		return fmt.Errorf("--parallel must be at least 1")
	}
	if opts.timeout < 1 {
		return fmt.Errorf("--timeout must be at least 1")
	}
	if opts.targetSingle != "" && opts.targets == "*" {
		opts.targets = opts.targetSingle
	}
	return nil
}

func parseInt(text string) (int, error) {
	n := 0
	sign := 1
	body := text
	if strings.HasPrefix(body, "-") {
		sign, body = -1, body[1:]
	}
	if body == "" {
		return 0, fmt.Errorf("%q is not an integer", text)
	}
	for _, r := range body {
		if r < '0' || r > '9' {
			return 0, fmt.Errorf("%q is not an integer", text)
		}
		n = n*10 + int(r-'0')
	}
	return sign * n, nil
}

func inventoryTargets(opts *options) ([]spec.Target, map[string]any, error) {
	targets, err := spec.LoadTargets(opts.hosts)
	if err != nil {
		return nil, nil, err
	}
	var vendors map[string]any
	if opts.noVendors {
		vendors = map[string]any{}
	} else {
		var err error
		vendors, err = spec.LoadTemplates(opts.templates)
		if err != nil {
			// A run with no vendor captures is a partial measurement, not a broken
			// one: say so, and keep the shell census.
			fmt.Fprintf(os.Stderr, "fab: %v (no vendor captures)\n", err)
			vendors = map[string]any{}
		}
	}
	// The same startup rule internal/spec pins: a vendor with no template
	// silently collects a switch with no captures, so it is refused before
	// any host is reached.
	var missing []string
	for _, t := range targets {
		if t.NeedsVendorTemplate() {
			if _, known := vendors[t.Vendor]; !known {
				missing = append(missing, fmt.Sprintf("%s: vendor %q", t.Name, t.Vendor))
			}
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return nil, nil, fmt.Errorf(
			"%d target(s) name a vendor with no template in %s: %s",
			len(missing), opts.templates, strings.Join(missing, "; "),
		)
	}
	selected, err := spec.Select(targets, opts.targets)
	if err != nil {
		return nil, nil, err
	}
	if len(selected) == 0 {
		return nil, nil, fmt.Errorf("--targets %q matches nothing", opts.targets)
	}
	return selected, vendors, nil
}

func layoutFor(opts *options) collect.Layout {
	if opts.day != "" && opts.runid != "" {
		return collect.ForRun(opts.results, opts.day, opts.runid)
	}
	return collect.NewLayout(opts.results, opts.runid)
}

func runProbe(opts *options) int {
	targets, vendors, err := inventoryTargets(opts)
	if err != nil {
		fmt.Fprintf(os.Stderr, "fab probe: %v\n", err)
		return exitRejected
	}
	layout := layoutFor(opts)
	ctlDir := opts.ctlDir
	if ctlDir == "" {
		ctlDir, err = os.MkdirTemp("", "fabgo-ctl-")
		if err != nil {
			fmt.Fprintf(os.Stderr, "fab probe: %v\n", err)
			return exitError
		}
		defer os.RemoveAll(ctlDir)
	}
	results := collect.Collect(targets, layout, collect.CollectOpts{
		Probes:   splitList(opts.probes),
		Vendors:  vendors,
		CTLDir:   ctlDir,
		Timeout:  opts.timeout,
		Parallel: opts.parallel,
	})
	// A run directory is self-describing: the inventory that produced it rides along in
	// the tree, byte for byte, the way the committed golden tree's `hosts.json` does. The
	// file is copied, not re-serialised: the bytes that configured the run are the record.
	if raw, err := os.ReadFile(opts.hosts); err != nil {
		fmt.Fprintf(os.Stderr, "fab probe: reading the inventory: %v\n", err)
	} else if err := os.WriteFile(filepath.Join(layout.Root, "hosts.json"), raw, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "fab probe: hosts.json: %v\n", err)
	}
	worst := exitOK
	names := make([]string, 0, len(results))
	for name := range results {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		result := results[name]
		fmt.Printf("%s: inventory %s%s\n", name, result.Status, suffix(result.Reason))
		if result.Status != "ok" {
			worst = exitIncomplete
		}
	}
	fmt.Printf("run: %s/%s  artifacts: %s\n", layout.Day, layout.RunID, layout.Root)
	return worst
}

func runBench(opts *options) int {
	targets, _, err := inventoryTargets(opts)
	if err != nil {
		fmt.Fprintf(os.Stderr, "fab bench: %v\n", err)
		return exitRejected
	}
	layout := layoutFor(opts)
	ctlDir := opts.ctlDir
	if ctlDir == "" {
		ctlDir, err = os.MkdirTemp("", "fabgo-ctl-")
		if err != nil {
			fmt.Fprintf(os.Stderr, "fab bench: %v\n", err)
			return exitError
		}
		defer os.RemoveAll(ctlDir)
	}
	env := map[string]string{}
	if opts.sharedLoad {
		env["FABRIC_I_KNOW_LOAD_IS_SHARED"] = "1"
	}
	args := benchArgv(opts)
	worst := exitOK
	for _, t := range targets {
		row := collect.RunBench(t, opts.bench, env, args, 1800, ctlDir)
		parsed := collect.ParseBench(row.Text)
		dir := filepath.Join(layout.DirFor(t.Name), "bench")
		if err := collect.WriteJSON(filepath.Join(dir, opts.bench+".json"), parsed); err != nil {
			fmt.Fprintf(os.Stderr, "%s: bench %s: %v\n", t.Name, opts.bench, err)
			worst = exitError
			continue
		}
		// `rejected` is its own verdict: the box was loaded, so the number was
		// never measured.
		verdict := benchVerdict(anyText(parsed["status"]))
		state, err := collect.LoadState(layout.Artifact(t.Name, "state.json"), t.Name, layout.Day, layout.RunID)
		if err != nil {
			// `collect._load_state` builds a RunState when state.json is absent, so a bench
			// over a target that was never probed still writes its phase record.
			state = collect.NewRunState(t.Name, layout.Day, layout.RunID)
		}
		state.Record("bench", collect.RecordState{
			Status:    "done",
			Verdict:   verdict,
			Artifacts: []string{"bench/" + opts.bench + ".json"},
			Reason:    anyText(parsed["reason"]),
			Detail:    map[string]any{"rc": row.RC},
		})
		_ = state.Save(layout.Artifact(t.Name, "state.json"))
		fmt.Printf("%s: bench %s %s%s\n", t.Name, opts.bench, verdict, suffix(anyText(parsed["reason"])))
		if coverage, ok := parsed["coverage"].(map[string]any); ok {
			measured := strings.Join(textList(coverage["ops_measured"]), ", ")
			skipped := textList(coverage["ops_skipped"])
			fmt.Printf("    collectives measured: %s; not run: %d\n", empty(measured, "none"), len(skipped))
			for _, row := range skipped[:min(4, len(skipped))] {
				fmt.Printf("      %s\n", row)
			}
		}
		if verdict != "pass" {
			worst = exitIncomplete
		}
	}
	return worst
}

// benchArgv is the per-bench argument map: each bench script understands only
// the arguments that mean something for it and refuses anything else, so the
// mapping lives here (the same rule as cli._bench_argv).
func benchArgv(opts *options) []string {
	var peer []string
	if opts.peer != "" {
		peer = []string{"--peer", opts.peer}
	}
	var vrf []string
	if opts.vrf != "" {
		vrf = []string{"--vrf", opts.vrf}
	}
	switch opts.bench {
	case "overlay", "dpu", "multitenant":
		return append(peer, vrf...)
	default:
		return []string{"--collectives", opts.collective, "--sizes", opts.sizes}
	}
}

func benchVerdict(status string) string {
	switch status {
	case "ok":
		return "pass"
	case "rejected":
		return "refused"
	default:
		return "skip"
	}
}

// runBurnin soaks every selected target for the window, writes burnin/soak.json
// and records the phase. A soak that reads no telemetry is a skip, never a
// fabricated zero, and skips make the run incomplete.
func runBurnin(opts *options) int {
	targets, _, err := inventoryTargets(opts)
	if err != nil {
		fmt.Fprintf(os.Stderr, "fab burnin: %v\n", err)
		return exitRejected
	}
	layout := layoutFor(opts)
	ctlDir := opts.ctlDir
	if ctlDir == "" {
		ctlDir, err = os.MkdirTemp("", "fabgo-ctl-")
		if err != nil {
			fmt.Fprintf(os.Stderr, "fab burnin: %v\n", err)
			return exitError
		}
		defer os.RemoveAll(ctlDir)
	}
	worst := exitOK
	for _, t := range targets {
		soak := collect.Soak(t, opts.minutes, opts.sampleS, opts.bench, ctlDir, true)
		if err := collect.WriteJSON(filepath.Join(layout.DirFor(t.Name), "burnin", "soak.json"), soak); err != nil {
			fmt.Fprintf(os.Stderr, "%s: burnin: %v\n", t.Name, err)
			worst = exitError
			continue
		}
		state, err := collect.LoadState(layout.Artifact(t.Name, "state.json"), t.Name, layout.Day, layout.RunID)
		if err != nil {
			state = collect.NewRunState(t.Name, layout.Day, layout.RunID)
		}
		verdict := "skip"
		if anyText(soak["status"]) == "ok" {
			verdict = "pass"
		}
		state.Record("burnin", collect.RecordState{
			Status:    "done",
			Verdict:   verdict,
			Artifacts: []string{"burnin/soak.json"},
			Reason:    anyText(soak["reason"]),
			Detail:    map[string]any{"duration_s": soak["duration_s"]},
		})
		_ = state.Save(layout.Artifact(t.Name, "state.json"))
		fmt.Printf("%s: soak %vs max_temp=%vC throttle=%v xid=%s\n",
			t.Name, soak["duration_s"], soak["max_gpu_temp_c"], soak["throttle_events"],
			empty(anyText(soak["xid_count"]), "none"))
		if verdict == "skip" {
			worst = exitIncomplete
		}
	}
	return worst
}

// runLifecycle walks the run to a phase: inventory -> map -> verify -> bench ->
// burnin, stopping at --to. A red verify refuses the bench and burn-in phases,
// because an untrustworthy fabric measures nothing worth keeping.
func runLifecycle(opts *options) int {
	order := []string{"inventory", "map", "verify", "bench", "burnin"}
	to := opts.toPhase
	if to == "probe" {
		to = "inventory"
	}
	idx := -1
	for i, phase := range order {
		if phase == to {
			idx = i
			break
		}
	}
	if idx < 0 {
		fmt.Fprintf(os.Stderr, "fab run: --to must be one of %s\n", strings.Join(order, ", "))
		return exitRejected
	}
	in := func(phase string) bool {
		for _, p := range order[:idx+1] {
			if p == phase {
				return true
			}
		}
		return false
	}
	// One run directory for the whole walk: every phase below pins the layout
	// probe just created, the way the Python lifecycle shares one layout.
	layout := layoutFor(opts)
	opts.day, opts.runid = layout.Day, layout.RunID
	// The lifecycle's inventory is the two probes the derive phases read.
	opts.probes = "facts,overlay"
	if code := runProbe(opts); code == exitRejected {
		return code
	}
	if in("map") {
		if code := runMap(opts); code > exitOK {
			fmt.Fprintf(os.Stderr, "fab run: map exited %d\n", code)
		}
	}
	if !in("verify") {
		return exitOK
	}
	code := runVerify(opts)
	if code == exitRejected {
		fmt.Fprintln(os.Stderr, "fab: verify is RED; bench and burn-in refuse to run on an untrustworthy fabric")
		return code
	}
	if in("bench") {
		opts.sharedLoad = true
		opts.collective = "allreduce"
		opts.sizes = "8M,2G"
		if benchCode := runBench(opts); benchCode > code {
			code = benchCode
		}
	}
	if in("burnin") {
		opts.sampleS = 10
		if burnCode := runBurnin(opts); burnCode > code {
			code = burnCode
		}
	}
	return code
}

// runPreflight answers what the control plane can do, touching no host: the
// collector census with a sha per script, the tools the transports shell out to,
// and the inventory/template join. It is the first thing to run on a new box.
func runPreflight(args []string) int {
	opts := &options{hosts: "config/hosts.json", templates: "config/nos_templates.json"}
	rest := []string{"--hosts", opts.hosts, "--templates", opts.templates}
	merged := append(rest, args...)
	if err := parseFlags(opts, merged); err != nil {
		fmt.Fprintf(os.Stderr, "fab preflight: %v\n", err)
		return exitRejected
	}
	payload := map[string]any{
		"schema":     "fade-fabric.preflight.v1",
		"go":         runtime.Version(),
		"go_os":      runtime.GOOS + "/" + runtime.GOARCH,
		"collectors": probe.Census(),
		"collector_bytes": map[string]any{
			"probes_and_benches": probe.TotalBytes(),
		},
		"tools": map[string]any{
			"ssh":  lookPath("ssh"),
			"curl": lookPath("curl"),
			"sh":   lookPath("sh"),
		},
	}
	targets, vendors, err := inventoryTargets(opts)
	switch {
	case err != nil && strings.Contains(err.Error(), "no such file"):
		payload["inventory"] = map[string]any{"status": "skip", "reason": err.Error()}
	case err != nil:
		payload["inventory"] = map[string]any{"status": "fail", "reason": err.Error()}
	default:
		byFabric := map[string]int{}
		for _, t := range targets {
			byFabric[t.Fabric]++
		}
		payload["inventory"] = map[string]any{
			"status":     "ok",
			"targets":    len(targets),
			"fabrics":    byFabric,
			"vendors":    len(vendors),
			"transports": transportCensus(targets),
		}
	}
	raw, err := artifact.Encode(payload)
	if err != nil {
		fmt.Fprintf(os.Stderr, "fab preflight: %v\n", err)
		return exitError
	}
	os.Stdout.Write(raw)
	if status, _ := payload["inventory"].(map[string]any); anyText(status["status"]) == "fail" {
		return exitRejected
	}
	return exitOK
}

// transportCensus is the preflight answer: which transports this inventory
// actually uses, so a box is judged on the paths it will take.
func transportCensus(targets []spec.Target) map[string]any {
	counts := map[string]int{}
	for _, t := range targets {
		counts[t.Transport]++
	}
	out := map[string]any{}
	for name, n := range counts {
		out[name] = n
	}
	return out
}

func lookPath(name string) map[string]any {
	path, err := exec.LookPath(name)
	if err != nil {
		return map[string]any{"present": false}
	}
	return map[string]any{"present": true, "path": path}
}

func splitList(text string) []string {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	parts := strings.Split(text, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func textList(v any) []string {
	if v == nil {
		return []string{}
	}
	list, ok := v.([]any)
	if !ok {
		return []string{}
	}
	out := make([]string, 0, len(list))
	for _, item := range list {
		out = append(out, anyText(item))
	}
	return out
}

func anyList(v any) []any {
	if v == nil {
		return nil
	}
	l, _ := v.([]any)
	return l
}

func anyText(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

func suffix(reason string) string {
	if reason == "" {
		return ""
	}
	return " — " + reason
}

func empty(text, fallback string) string {
	if text == "" {
		return fallback
	}
	return text
}

// discoverRuns maps every target with a run on disk to its run directory: the newest
// run per target, the way `fab status` reads a results tree.
func discoverRuns(root string) map[string]string {
	out := map[string]string{}
	days, err := os.ReadDir(root)
	if err != nil {
		return out
	}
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
			dir := filepath.Join(root, day.Name(), run.Name())
			if _, err := os.Stat(filepath.Join(dir, "facts.json")); err != nil {
				continue
			}
			// The run dir is <target>-<runid>: split on the last dash, not a blind
			// 7-char slice, so a runid of any length cannot corrupt the target name.
			target := run.Name()
			if i := strings.LastIndex(target, "-"); i > 0 {
				target = target[:i]
			}
			// Keep the newest runid per target: a named run ("scratch") must not
			// displace a timestamp runid that sorts earlier by name.
			if prev, ok := out[target]; !ok || runIDNewer(runKey(run.Name()), runKey(filepath.Base(prev))) {
				out[target] = dir
			}
		}
	}
	return out
}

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

// runDomains prints the derived failure-domain view of every run on disk.
func runDomains(opts *options) int {
	runs := discoverRuns(opts.results)
	if len(runs) == 0 {
		fmt.Fprintf(os.Stderr, "fab: no runs under %s\n", opts.results)
		return exitIncomplete
	}
	names := make([]string, 0, len(runs))
	for name := range runs {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		dir := runs[name]
		model := readArtifact(filepath.Join(dir, "domains.json"))
		if model == nil {
			continue
		}
		day := filepath.Base(filepath.Dir(dir))
		run := strings.TrimPrefix(filepath.Base(dir), name+"-")
		fmt.Printf("--- %s (%s/%s)\n%s", name, day, run, domains.Summarize(model))
	}
	return exitOK
}

// runTriage prints the MRC spraying-incident triage of every run on disk: which domain
// the spray degraded, and whether it degrades the collective or kills the node.
func runTriage(opts *options) int {
	runs := discoverRuns(opts.results)
	if len(runs) == 0 {
		fmt.Fprintf(os.Stderr, "fab: no runs under %s\n", opts.results)
		return exitIncomplete
	}
	names := make([]string, 0, len(runs))
	for name := range runs {
		names = append(names, name)
	}
	sort.Strings(names)
	if opts.brief {
		// One correlated brief across every discovered node, not one per node. Targets
		// are keyed by the name in domains.json, so a target whose keys differ from its
		// directory prefix still merges.
		mergedTargets := map[string]any{}
		mergedSpray := map[string]any{}
		for _, name := range names {
			dir := runs[name]
			domModel := readArtifact(filepath.Join(dir, "domains.json"))
			if domModel == nil {
				continue
			}
			if targets, ok := domModel["targets"].(map[string]any); ok {
				for tName, t := range targets {
					mergedTargets[tName] = t
				}
			}
			spray := readArtifact(filepath.Join(dir, "spray.json"))
			if spray == nil {
				continue
			}
			if st, ok := spray["targets"].(map[string]any); ok {
				for tName, c := range st {
					mergedSpray[tName] = c
				}
			}
		}
		var sprayDoc map[string]any
		if len(mergedSpray) > 0 {
			sprayDoc = map[string]any{"targets": mergedSpray}
		}
		model := triage.Build(map[string]any{"targets": mergedTargets}, sprayDoc)
		causes := []any{}
		if targets, ok := model["targets"].(map[string]any); ok {
			for tName, t := range targets {
				row, _ := t.(map[string]any)
				for _, att := range anyList(row["attributions"]) {
					am, _ := att.(map[string]any)
					causes = append(causes, map[string]any{
						"target": tName, "domain": am["domain"],
						"severity": am["severity"], "cause": am["evidence"],
					})
				}
			}
		}
		doc := map[string]any{
			"schema": "fade-fabric.mas-triage-brief.v1",
			"contract": map[string]any{
				"schema":         "fade-fabric.mas-contract.v1",
				"agents_may":     []any{"read", "correlate", "summarize", "propose_next_steps", "narrate"},
				"agents_may_not": []any{"admit_nodes", "change_gates", "mutate_fabric_state", "write_artifacts"},
				"writer":         "fab only: every artifact in the run directory is written by fab, never by an agent",
				"admission":      "a node is scheduler-visible only when `fab stackup judge` reads it admitted",
				"conflicts":      "conflicting agent recommendations are arbitrated by measured gate verdicts, not by agent confidence",
			},
			"triage":                model,
			"correlation":           triage.Correlate(model),
			"candidate_root_causes": causes,
		}
		encoded, err := artifact.Encode(doc)
		if err != nil {
			fmt.Fprintf(os.Stderr, "fab: %v\n", err)
			return exitError
		}
		fmt.Print(string(encoded))
		return exitOK
	}
	for _, name := range names {
		dir := runs[name]
		domModel := readArtifact(filepath.Join(dir, "domains.json"))
		if domModel == nil {
			continue
		}
		spray := readArtifact(filepath.Join(dir, "spray.json"))
		model := triage.Build(domModel, spray)
		day := filepath.Base(filepath.Dir(dir))
		run := strings.TrimPrefix(filepath.Base(dir), name+"-")
		fmt.Printf("--- %s (%s/%s)\n%s", name, day, run, triage.Summarize(model))
	}
	return exitOK
}

func runStackup(opts *options, args []string) int {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, "usage: fab stackup record|judge [flags]\n")
		return exitRejected
	}
	sub := args[0]
	flags := map[string]string{}
	stallS := float64(stackup.DefaultStallS)
	if opts.results == "" {
		opts.results = "results"
	}
	for i := 1; i < len(args); i++ {
		arg := args[i]
		if !strings.HasPrefix(arg, "--") {
			fmt.Fprintf(os.Stderr, "fab: unexpected argument %q\n", arg)
			return exitRejected
		}
		name, value, inline := strings.Cut(strings.TrimPrefix(arg, "--"), "=")
		if !inline {
			if i+1 >= len(args) {
				fmt.Fprintf(os.Stderr, "fab: --%s needs a value\n", name)
				return exitRejected
			}
			value = args[i+1]
			i++
		}
		if name == "results" {
			opts.results = value
			continue
		}
		if name == "stall-s" {
			n, err := strconv.ParseFloat(value, 64)
			if err != nil {
				fmt.Fprintf(os.Stderr, "fab: --stall-s: %v\n", err)
				return exitRejected
			}
			stallS = n
			continue
		}
		flags[name] = value
	}
	runs := discoverRuns(opts.results)
	if sub == "record" {
		target := flags["target"]
		dir := runs[target]
		if dir == "" {
			fmt.Fprintf(os.Stderr, "fab: no run for %s under %s\n", target, opts.results)
			return exitIncomplete
		}
		var version *string
		if v, ok := flags["version"]; ok {
			version = &v
		}
		entry, err := stackup.Record(filepath.Join(dir, "stackup.jsonl"), target, flags["component"], flags["event"], version, flags["note"])
		if err != nil {
			fmt.Fprintf(os.Stderr, "fab: %v\n", err)
			return exitRejected
		}
		line, _ := json.Marshal(entry.Map())
		fmt.Println(string(line))
		return exitOK
	}
	if sub == "quarantine" {
		target := flags["target"]
		dir := runs[target]
		if dir == "" {
			fmt.Fprintf(os.Stderr, "fab: no run for %s under %s\n", target, opts.results)
			return exitIncomplete
		}
		entry, err := stackup.Quarantine(filepath.Join(dir, "stackup.jsonl"), target, flags["component"], flags["reason"])
		if err != nil {
			fmt.Fprintf(os.Stderr, "fab: %v\n", err)
			return exitRejected
		}
		line, _ := json.Marshal(entry.Map())
		fmt.Println(string(line))
		return exitOK
	}
	if sub != "judge" {
		fmt.Fprintf(os.Stderr, "fab: unknown stackup subcommand %q\n", sub)
		return exitRejected
	}
	judged := map[string]stackup.Verdict{}
	names := make([]string, 0, len(runs))
	for name := range runs {
		names = append(names, name)
	}
	sort.Strings(names)
	worst := exitOK
	for _, name := range names {
		dir := runs[name]
		events := stackup.ReadEvents(filepath.Join(dir, "stackup.jsonl"))
		swModel := readArtifact(filepath.Join(dir, "sw.json"))
		gatesDoc := readArtifact(filepath.Join(dir, "gates.json"))
		swTargets, _ := swModel["targets"].(map[string]any)
		swTarget, _ := swTargets[name].(map[string]any)
		offSet := stackup.OffSet(events, swTarget)
		verdict := stackup.Judge(events, stackup.StackComponents, offSet, anyText(gatesDoc["verdict"]), stallS, "")
		judged[name] = verdict
		switch verdict.Phase {
		case "quarantined":
			if exitRejected > worst {
				worst = exitRejected
			}
		case "admitted", "verified":
		default:
			if exitIncomplete > worst {
				worst = exitIncomplete
			}
		}
	}
	if len(judged) == 0 {
		fmt.Fprintf(os.Stderr, "fab: no runs to judge under %s\n", opts.results)
		return exitIncomplete
	}
	if err := stackup.WriteVerdict(filepath.Join(opts.results, "stackup.json"), judged); err != nil {
		fmt.Fprintf(os.Stderr, "fab: %v\n", err)
		return exitError
	}
	fmt.Print(stackup.Summarize(judged))
	return worst
}

// runRebar is the Digital Rebar provisioning view of the bring-up: --snapshot builds
// rebar.json at the run root from the provisioner's own record; without it, the built
// view is printed. fab does not orchestrate the provisioner, it judges what it saw.
func runRebar(opts *options, args []string) int {
	snapshotPath := ""
	stallS := float64(rebar.DefaultStallS)
	if opts.results == "" {
		opts.results = "results"
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !strings.HasPrefix(arg, "--") {
			fmt.Fprintf(os.Stderr, "fab: unexpected argument %q\n", arg)
			return exitRejected
		}
		name, value, inline := strings.Cut(strings.TrimPrefix(arg, "--"), "=")
		if !inline {
			if i+1 >= len(args) {
				fmt.Fprintf(os.Stderr, "fab: --%s needs a value\n", name)
				return exitRejected
			}
			value = args[i+1]
			i++
		}
		switch name {
		case "results":
			opts.results = value
		case "snapshot":
			snapshotPath = value
		case "stall-s":
			n, err := strconv.ParseFloat(value, 64)
			if err != nil {
				fmt.Fprintf(os.Stderr, "fab: --stall-s: %v\n", err)
				return exitRejected
			}
			stallS = n
		default:
			fmt.Fprintf(os.Stderr, "fab: unknown flag --%s\n", name)
			return exitRejected
		}
	}
	runs := discoverRuns(opts.results)
	if len(runs) == 0 {
		fmt.Fprintf(os.Stderr, "fab: no runs under %s\n", opts.results)
		return exitIncomplete
	}
	// rebar.json is rack-level: it lives at the results root, the same place Python's
	// `fab rebar` and `stackup.json` write it, not in a per-target or per-day directory.
	runRoot := opts.results

	if snapshotPath != "" {
		raw, err := os.ReadFile(snapshotPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "fab: snapshot: %v\n", err)
			return exitError
		}
		snapshot, err := artifact.Decode(raw)
		if err != nil {
			fmt.Fprintf(os.Stderr, "fab: snapshot: %v\n", err)
			return exitError
		}
		ledgers := map[string][]any{}
		for target, dir := range runs {
			events := stackup.ReadEvents(filepath.Join(dir, "stackup.jsonl"))
			if len(events) == 0 {
				continue
			}
			rows := make([]any, 0, len(events))
			for _, e := range events {
				rows = append(rows, e.Map())
			}
			ledgers[target] = rows
		}
		var ledgerMap map[string][]any
		if len(ledgers) > 0 {
			ledgerMap = ledgers
		}
		model := rebar.Build(snapshot, ledgerMap, stallS, "")
		encoded, err := artifact.Encode(model)
		if err != nil {
			fmt.Fprintf(os.Stderr, "fab: %v\n", err)
			return exitError
		}
		path := filepath.Join(runRoot, "rebar.json")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			fmt.Fprintf(os.Stderr, "fab: %v\n", err)
			return exitError
		}
		if err := os.WriteFile(path, encoded, 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "fab: %v\n", err)
			return exitError
		}
		fmt.Print(rebar.Summarize(model))
		fmt.Println()
		return exitOK
	}
	path := filepath.Join(runRoot, "rebar.json")
	doc := readArtifact(path)
	if doc == nil {
		fmt.Fprintf(os.Stderr, "fab: no rebar.json under %s; build it with --snapshot\n", runRoot)
		return exitIncomplete
	}
	fmt.Print(rebar.Summarize(doc))
	fmt.Println()
	return exitOK
}

// runMasBrief is the read-only brief a MAS agent gets during a bring-up: the stack-set,
// the domain verdicts, the gate verdict, and the node phases, with the contract inside.
func runMasBrief(opts *options) int {
	runs := discoverRuns(opts.results)
	briefs := map[string]any{}
	quarantined := []string{}
	admitted := []string{}
	names := make([]string, 0, len(runs))
	for name := range runs {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if opts.targetSingle != "" && name != opts.targetSingle {
			continue
		}
		dir := runs[name]
		swModel := readArtifact(filepath.Join(dir, "sw.json"))
		domModel := readArtifact(filepath.Join(dir, "domains.json"))
		gatesDoc := readArtifact(filepath.Join(dir, "gates.json"))
		events := stackup.ReadEvents(filepath.Join(dir, "stackup.jsonl"))
		stackSet := []any{}
		for _, row := range anyList(swModel["stackset"]) {
			m, _ := row.(map[string]any)
			versions := []string{}
			if vs, ok := m["versions"].(map[string]any); ok {
				for v := range vs {
					versions = append(versions, v)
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
		domVerdicts := map[string]any{}
		targets, _ := domModel["targets"].(map[string]any)
		for tName, t := range targets {
			tm, _ := t.(map[string]any)
			domainsMap, _ := tm["domains"].(map[string]any)
			row := map[string]any{}
			for dID, d := range domainsMap {
				dm, _ := d.(map[string]any)
				row[dID] = dm["verdict"]
			}
			domVerdicts[tName] = row
		}
		failing := []any{}
		for _, g := range anyList(gatesDoc["gates"]) {
			gm, _ := g.(map[string]any)
			if gm["verdict"] == "fail" {
				failing = append(failing, gm["id"])
			}
		}
		swTargets, _ := swModel["targets"].(map[string]any)
		swTarget, _ := swTargets[name].(map[string]any)
		verdict := stackup.Judge(
			events,
			stackup.StackComponents,
			stackup.OffSet(events, swTarget),
			anyText(gatesDoc["verdict"]),
			stackup.DefaultStallS,
			"",
		)
		// The provisioning view is rack-level: rebar.json sits at the run root, not in
		// the per-target directory. Absent it, the brief says so — never a silent empty.
		provisioning := any(nil)
		rebModel := readArtifact(filepath.Join(filepath.Dir(filepath.Dir(dir)), "rebar.json"))
		if rebModel != nil {
			machinesMap, _ := rebModel["machines"].(map[string]any)
			machinesBrief := map[string]any{}
			for mName, m := range machinesMap {
				mm, _ := m.(map[string]any)
				machinesBrief[mName] = map[string]any{
					"phase":   mm["phase"],
					"verdict": mm["verdict"],
					"handoff": mm["handoff"],
				}
			}
			provisioning = map[string]any{
				"provisioner": rebModel["provisioner"],
				"machines":    machinesBrief,
				"workflows":   rebModel["workflows"],
			}
		}
		briefs[name] = map[string]any{
			"stack_set":       stackSet,
			"domain_verdicts": domVerdicts,
			"provisioning":    provisioning,
			"gates_verdict":   gatesDoc["verdict"],
			"failing_gates":   failing,
			"phase":           verdict.Phase,
			"reason":          verdict.Reason,
			"stalled":         verdict.Stalled,
		}
		if verdict.Phase == "quarantined" {
			quarantined = append(quarantined, name)
		}
		if verdict.Phase == "admitted" {
			admitted = append(admitted, name)
		}
	}
	sort.Strings(quarantined)
	sort.Strings(admitted)
	doc := map[string]any{
		"schema":      "fade-fabric.mas-brief.v1",
		"quarantined": quarantined,
		"admitted":    admitted,
		"contract": map[string]any{
			"schema":         "fade-fabric.mas-contract.v1",
			"agents_may":     []any{"read", "correlate", "summarize", "propose_next_steps", "narrate"},
			"agents_may_not": []any{"admit_nodes", "change_gates", "mutate_fabric_state", "write_artifacts"},
			"writer":         "fab only: every artifact in the run directory is written by fab, never by an agent",
			"admission":      "a node is scheduler-visible only when `fab stackup judge` reads it admitted",
			"conflicts":      "conflicting agent recommendations are arbitrated by measured gate verdicts, not by agent confidence",
		},
		"nodes": briefs,
	}
	encoded, err := artifact.Encode(doc)
	if err != nil {
		fmt.Fprintf(os.Stderr, "fab: %v\n", err)
		return exitError
	}
	fmt.Print(string(encoded))
	return exitOK
}
