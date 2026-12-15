package main

// The Go CLI end to end on `transport: local`: the whole chain — probe, parse,
// map, verify, artifacts, status, report — on a real box with no GPU, no RDMA
// and no network assumptions. The assertions are about the chain and the
// artifacts, not about the verdict: a CI runner is not an accepted fabric, and
// the gates are supposed to say so.

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// repoRoot is two levels up from cmd/fab, where `go build ./cmd/fab` and the
// default config paths (config/gates.json and friends) resolve.
func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("repo root: %v", err)
	}
	return root
}

// fab runs the built binary with cmd.Dir at the repo root and absolute paths
// for every file argument, so the run is independent of where `go test` ran.
func fab(t *testing.T, bin string, args ...string) (string, string, int) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Dir = repoRoot(t)
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	code := 0
	if err != nil {
		ee, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatalf("fab %s: %v", strings.Join(args, " "), err)
		}
		code = ee.ExitCode()
	}
	return stdout.String(), stderr.String(), code
}

func exitIn(code int, allowed ...int) bool {
	for _, a := range allowed {
		if code == a {
			return true
		}
	}
	return false
}

func readJSON(t *testing.T, path string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parsing %s: %v", path, err)
	}
	return doc
}

// findRunDir locates the single run directory the lifecycle wrote:
// <results>/<day>/<target>-<runid>.
func findRunDir(t *testing.T, results, target string) string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(results, "*", target+"-*"))
	if err != nil {
		t.Fatalf("glob run dir: %v", err)
	}
	if len(matches) != 1 {
		t.Fatalf("expected exactly one run dir under %s, got %d: %v", results, len(matches), matches)
	}
	return matches[0]
}

func TestCLILocal(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "fabBinary")
	results := filepath.Join(root, "results")
	if err := os.MkdirAll(results, 0o755); err != nil {
		t.Fatalf("mkdir results: %v", err)
	}

	// Build the binary once; every phase below runs it.
	build := exec.Command("go", "build", "-o", bin, "./cmd/fab")
	build.Dir = repoRoot(t)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}

	hosts := filepath.Join(root, "hosts.json")
	hostsDoc := map[string]any{
		"schema": "fade-fabric.hosts.v1",
		"targets": []any{map[string]any{
			"name":      "ci-box",
			"host":      "localhost",
			"transport": "local",
			"roles":     []any{"gpu-node"},
			"groups":    []any{"ci"},
			"fabric":    "ci",
		}},
	}
	raw, err := json.MarshalIndent(hostsDoc, "", "  ")
	if err != nil {
		t.Fatalf("marshal hosts: %v", err)
	}
	if err := os.WriteFile(hosts, raw, 0o644); err != nil {
		t.Fatalf("write hosts: %v", err)
	}

	common := []string{"--hosts", hosts, "--results", results}

	// The three live phases. A CI runner answers most questions with a skip,
	// so the honest exit codes are 0, 1 or 2 — never a crash and never a
	// fabricated pass. The Go CLI takes the command first and flags after it.
	probeArgs := append([]string{"probe"}, common...)
	probeArgs = append(probeArgs, "--no-vendors")
	_, _, code := fab(t, bin, probeArgs...)
	if !exitIn(code, 0, 1, 2) {
		t.Fatalf("probe exit %d, want 0/1/2", code)
	}
	runDir := findRunDir(t, results, "ci-box")

	_, _, code = fab(t, bin, append([]string{"map"}, common...)...)
	if !exitIn(code, 0, 1, 2) {
		t.Fatalf("map exit %d, want 0/1/2", code)
	}
	_, _, code = fab(t, bin, append([]string{"verify"}, common...)...)
	if !exitIn(code, 0, 1, 2) {
		t.Fatalf("verify exit %d, want 0/1/2", code)
	}

	// facts.json: one complete census, and the host section answered.
	facts := readJSON(t, filepath.Join(runDir, "facts.json"))
	sections, ok := facts["sections"].(map[string]any)
	if !ok || len(sections) == 0 {
		t.Fatalf("facts.json sections empty or absent: %v", facts["sections"])
	}
	hostSec, ok := sections["host"].(map[string]any)
	if !ok || hostSec["status"] != "ok" {
		t.Fatalf("facts.json host section not ok: %v", sections["host"])
	}

	// The derived models exist, carry their schema, and name the target.
	for _, name := range []string{"overlay.json", "topo.json", "dpu.json", "tenancy.json", "sw.json", "domains.json", "triage.json"} {
		doc := readJSON(t, filepath.Join(runDir, name))
		schema, _ := doc["schema"].(string)
		if !strings.HasPrefix(schema, "fade-fabric.") {
			t.Errorf("%s: missing or invalid schema: %v", name, doc["schema"])
		}
	}
	topo := readJSON(t, filepath.Join(runDir, "topo.json"))
	nodes, ok := topo["nodes"].(map[string]any)
	if !ok {
		t.Fatalf("topo.json nodes absent: %v", topo["nodes"])
	}
	if _, ok := nodes["ci-box"]; !ok {
		t.Fatalf("topo.json nodes missing ci-box: %v", nodes)
	}

	// metrics.json carries the substrate accounting; gates.json is internally
	// consistent and every skip says why.
	metrics := readJSON(t, filepath.Join(runDir, "metrics.json"))
	substrate, ok := metrics["_substrate"].(map[string]any)
	if !ok {
		t.Fatalf("metrics.json _substrate absent: %v", metrics["_substrate"])
	}
	if _, ok := substrate["gpu"].(bool); !ok {
		t.Errorf("metrics.json _substrate.gpu not a boolean: %v", substrate["gpu"])
	}
	gatesDoc := readJSON(t, filepath.Join(runDir, "gates.json"))
	gateRows, ok := gatesDoc["gates"].([]any)
	if !ok {
		t.Fatalf("gates.json gates absent: %v", gatesDoc["gates"])
	}
	summary, ok := gatesDoc["summary"].(map[string]any)
	if !ok {
		t.Fatalf("gates.json summary absent: %v", gatesDoc["summary"])
	}
	if total, _ := summary["total"].(float64); int(total) != len(gateRows) {
		t.Errorf("gates.json summary.total %v != len(gates) %d", summary["total"], len(gateRows))
	}
	for _, row := range gateRows {
		g, ok := row.(map[string]any)
		if !ok {
			t.Fatalf("gates.json row not an object: %v", row)
		}
		if g["verdict"] != "skip" {
			continue
		}
		sev, _ := g["severity"].(string)
		if sev == "warn" || sev == "info" {
			continue
		}
		reason, _ := g["reason"].(string)
		if reason == "" {
			t.Errorf("skipped blocking gate %v has no reason", g["id"])
		}
	}

	// The answer surface: every view command runs, and the report is markdown
	// about this run.
	baseline := filepath.Join(root, "baseline.json")
	views := []struct {
		name string
		args []string
	}{
		{"status", append([]string{"status"}, common...)},
		{"report", append([]string{"report"}, common...)},
		{"sw", append([]string{"sw"}, common...)},
		{"overlay", append([]string{"overlay"}, common...)},
		{"topo", append([]string{"topo"}, common...)},
		{"dpu", append([]string{"dpu"}, common...)},
		{"tenancy", append([]string{"tenancy"}, common...)},
		{"domains", append([]string{"domains"}, common...)},
		{"baseline", append(append([]string{"baseline"}, common...), "--out", baseline)},
		{"diff", append(append([]string{"diff"}, common...), "--baseline", baseline)},
	}
	for _, v := range views {
		stdout, _, code := fab(t, bin, v.args...)
		if !exitIn(code, 0, 1) {
			t.Errorf("%s exit %d, want 0/1", v.name, code)
		}
		if v.name == "report" {
			if !strings.Contains(stdout, "# ci-box") {
				t.Errorf("report missing the target header: %s", stdout)
			}
			if !strings.Contains(stdout, "gates[") {
				t.Errorf("report missing the gate block: %s", stdout)
			}
		}
	}
}

// TestCLILocalPreVerbFlags pins the arg reorder: flags before the verb are the
// same invocation as flags after it, and neither order crashes or rejects.
func TestCLILocalPreVerbFlags(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "fabBinary")
	results := filepath.Join(root, "results")
	if err := os.MkdirAll(results, 0o755); err != nil {
		t.Fatalf("mkdir results: %v", err)
	}

	build := exec.Command("go", "build", "-o", bin, "./cmd/fab")
	build.Dir = repoRoot(t)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}

	hosts := filepath.Join(root, "hosts.json")
	hostsDoc := map[string]any{
		"schema": "fade-fabric.hosts.v1",
		"targets": []any{map[string]any{
			"name":      "ci-box",
			"host":      "localhost",
			"transport": "local",
			"roles":     []any{"gpu-node"},
			"groups":    []any{"ci"},
			"fabric":    "ci",
		}},
	}
	raw, err := json.MarshalIndent(hostsDoc, "", "  ")
	if err != nil {
		t.Fatalf("marshal hosts: %v", err)
	}
	if err := os.WriteFile(hosts, raw, 0o644); err != nil {
		t.Fatalf("write hosts: %v", err)
	}

	pre := []string{"--hosts", hosts, "--results", results}
	post := append([]string{"status"}, pre...)
	preVerb := append(append([]string{}, pre...), "status")

	_, _, codePost := fab(t, bin, post...)
	_, _, codePre := fab(t, bin, preVerb...)
	if !exitIn(codePost, 0, 1) {
		t.Errorf("status (flags after verb) exit %d, want 0/1", codePost)
	}
	if !exitIn(codePre, 0, 1) {
		t.Errorf("status (flags before verb) exit %d, want 0/1", codePre)
	}
	if codePost != codePre {
		t.Errorf("flag order changed the exit: after-verb %d, before-verb %d", codePost, codePre)
	}

	probePre := append(append([]string{}, pre...), "probe", "--no-vendors")
	_, _, code := fab(t, bin, probePre...)
	if !exitIn(code, 0, 1) {
		t.Errorf("probe (flags before verb) exit %d, want 0/1", code)
	}
}
