package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/sk1nt/fade-fabric/internal/artifact"
	"github.com/sk1nt/fade-fabric/internal/exitcode"
	"github.com/sk1nt/fade-fabric/internal/jsonx"
	"github.com/sk1nt/fade-fabric/internal/model"
	"github.com/sk1nt/fade-fabric/internal/pyfmt"
	"github.com/sk1nt/fade-fabric/internal/spec"
)

// runModel is `fab model`: the whole fabric as one object, across every
// target in the run. A results tree is readable without the inventory that
// produced it, so a target with no inventory entry is built from what the run
// knows (its hostname); its roles stay empty, because a description that
// invents a role turns an unknown box into a claimed GPU node.
func runModel(opts *options) int {
	inventory, err := selectTargets(opts)
	if err != nil {
		fmt.Fprintf(os.Stderr, "fab model: %v\n", err)
		return exitcode.Rejected
	}
	known := map[string]spec.Target{}
	for _, t := range inventory {
		known[t.Name] = t
	}

	// A results tree is readable on its own: list what is on disk too, not only
	// what the inventory names, filtered by the same --targets spec.
	specStr := strings.TrimSpace(opts.targets)
	wanted := map[string]bool{}
	for _, token := range strings.Split(specStr, ",") {
		wanted[strings.TrimSpace(token)] = true
	}
	names := map[string]bool{}
	for name := range known {
		names[name] = true
	}
	for _, name := range discoveredNames(opts.results, specStr, wanted) {
		names[name] = true
	}
	sorted := make([]string, 0, len(names))
	for name := range names {
		sorted = append(sorted, name)
	}
	sort.Strings(sorted)

	targets := []spec.Target{}
	artifacts := map[string]map[string]any{}
	runs := []string{}
	for _, name := range sorted {
		day, runid := newestRunFor(opts.results, name)
		target := known[name]
		if target.Name == "" {
			host := name
			if day != "" {
				host = orName(readArtifactN(filepath.Join(opts.results, day, name+"-"+runid, "facts.json")), name)
			}
			target = spec.Target{Name: name, Host: host, Transport: "ssh-sh", Fabric: "default"}
		}
		targets = append(targets, target)
		if day != "" {
			artifacts[name] = targetArtifacts(filepath.Join(opts.results, day, name+"-"+runid))
			stamp := day + "/" + runid
			if !containsString(runs, stamp) {
				runs = append(runs, stamp)
			}
		}
	}
	sort.Strings(runs)
	fmt.Fprintln(os.Stderr)
	built := model.Build(targets, artifacts)
	runsAny := make([]any, 0, len(runs))
	for _, r := range runs {
		runsAny = append(runsAny, r)
	}
	built["runs"] = runsAny

	var text string
	switch {
	case opts.json:
		enc, err := artifact.Encode(built)
		if err != nil {
			fmt.Fprintf(os.Stderr, "fab: %v\n", err)
			return exitcode.Error
		}
		text = strings.TrimRight(string(enc), "\n")
	case opts.walkthrough:
		text = model.Walkthrough(built)
	default:
		totals := jsonx.Map(built["totals"])
		lines := []string{
			fmt.Sprintf("run(s): %s", orJoined(runs, "none captured")),
			model.Summarize(built),
			fmt.Sprintf("gates: %d fail, %d skip", pyfmt.ToInt(totals["gate_fails"]), pyfmt.ToInt(totals["gate_skips"])),
		}
		for _, check := range jsonx.List(built["checks"]) {
			c := jsonx.Map(check)
			lines = append(lines, fmt.Sprintf("  %-5s %s: %s", pyfmt.Text(c["verdict"]), pyfmt.Text(c["id"]), pyfmt.Text(c["detail"])))
		}
		for _, gap := range jsonx.List(built["gaps"]) {
			lines = append(lines, fmt.Sprintf("  gap   %s", pyfmt.Text(gap)))
		}
		text = strings.Join(lines, "\n")
	}

	if opts.out != "" {
		if err := os.WriteFile(opts.out, []byte(text+"\n"), 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "fab: %s: %v\n", opts.out, err)
			return exitcode.Error
		}
		fmt.Printf("wrote %s\n", opts.out)
	} else {
		fmt.Println(text)
	}

	fails := []string{}
	for _, check := range jsonx.List(built["checks"]) {
		if pyfmt.Text(jsonx.Map(check)["verdict"]) == "fail" {
			fails = append(fails, pyfmt.Text(jsonx.Map(check)["id"]))
		}
	}
	if len(fails) > 0 {
		fmt.Fprintf(os.Stderr, "check failed: %s\n", strings.Join(fails, ", "))
		return exitcode.Incomplete
	}
	return exitcode.OK
}

// targetArtifacts is everything the run knows about one target, keyed the way
// model.Build wants it. The bench payloads go under "bench" by bench name.
func targetArtifacts(dir string) map[string]any {
	out := map[string]any{}
	for key, filename := range map[string]string{
		"topo": "topo.json", "overlay": "overlay.json", "dpu": "dpu.json",
		"tenancy": "tenancy.json", "sw": "sw.json", "gates": "gates.json",
	} {
		if payload := readArtifactN(filepath.Join(dir, filename)); payload != nil {
			out[key] = payload
		}
	}
	bench := map[string]any{}
	for _, name := range []string{"nccl", "overlay", "dpu", "multitenant"} {
		if payload := readArtifactN(filepath.Join(dir, "bench", name+".json")); payload != nil {
			bench[name] = payload
		}
	}
	if len(bench) > 0 {
		out["bench"] = bench
	}
	return out
}

// newestRunFor mirrors state.newest_run: the lexicographically greatest
// day/runid under the results root that has a state.json, for one target.
func newestRunFor(root, target string) (string, string) {
	days, err := os.ReadDir(root)
	if err != nil {
		return "", ""
	}
	bestDay, bestRun := "", ""
	for _, day := range days {
		if !day.IsDir() || !isDayDir(day.Name()) {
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
			_, targetName, runid := splitRunDir(run.Name())
			if targetName != target {
				continue
			}
			if _, err := os.Stat(filepath.Join(root, day.Name(), run.Name(), "state.json")); err != nil {
				continue
			}
			if bestDay == "" || day.Name() > bestDay ||
				(day.Name() == bestDay && runIDNewer(runid, bestRun)) {
				bestDay, bestRun = day.Name(), runid
			}
		}
	}
	return bestDay, bestRun
}

// discoveredNames lists target names with a run on disk, filtered by the
// --targets spec, the way state.discovered_targets does.
func discoveredNames(root, specStr string, wanted map[string]bool) []string {
	seen := map[string]bool{}
	out := []string{}
	days, err := os.ReadDir(root)
	if err != nil {
		return out
	}
	for _, day := range days {
		if !day.IsDir() || !isDayDir(day.Name()) {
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
			if _, err := os.Stat(filepath.Join(root, day.Name(), run.Name(), "state.json")); err != nil {
				continue
			}
			_, name, _ := splitRunDir(run.Name())
			if seen[name] {
				continue
			}
			if specStr == "*" || specStr == "all" || wanted[name] {
				seen[name] = true
				out = append(out, name)
			}
		}
	}
	return out
}

func isDayDir(name string) bool {
	if len(name) != 10 {
		return false
	}
	return name[4] == '-' && name[7] == '-'
}

// splitRunDir mirrors state.split_run_dir: `gpu-07-112233` -> gpu-07 / 112233.
func splitRunDir(name string) (string, string, string) {
	parts := strings.Split(name, "-")
	if len(parts) >= 2 {
		last := parts[len(parts)-1]
		if last != "" && allDigits(last) {
			return "", strings.Join(parts[:len(parts)-1], "-"), last
		}
	}
	return "", name, ""
}

// runIDNewer reports whether runid a is newer than b. Timestamp runids are
// all digits (HHMMSS, fixed width) and compare lexicographically; a timestamp
// runid always beats a named one, so a --run scratch directory cannot hijack
// the newest-run pick that map/verify/report make. Named runids (empty a or b
// from splitRunDir) fall back to name order among themselves.
func runIDNewer(a, b string) bool {
	aNum, bNum := a != "" && allDigits(a), b != "" && allDigits(b)
	switch {
	case aNum && bNum:
		return a > b
	case aNum:
		return true
	case bNum:
		return false
	default:
		return a > b
	}
}

// runKey is the comparable key of a run directory name: the runid when it is
// a timestamp, otherwise the whole name.
func runKey(runName string) string {
	_, _, rid := splitRunDir(runName)
	if rid == "" {
		return runName
	}
	return rid
}

func allDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return len(s) > 0
}

func orName(facts map[string]any, def string) string {
	if facts != nil {
		if host := pyfmt.Text(facts["host"]); host != "" {
			return host
		}
	}
	return def
}

func orJoined(list []string, def string) string {
	if len(list) == 0 {
		return def
	}
	return strings.Join(list, ", ")
}
func containsString(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}
