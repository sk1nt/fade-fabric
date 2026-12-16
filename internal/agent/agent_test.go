package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sk1nt/fade-fabric/internal/artifact"
	"github.com/sk1nt/fade-fabric/internal/jsonx"
	"github.com/sk1nt/fade-fabric/internal/pyfmt"
)

// The agent hand-off: what the model is given, and how it is invoked. `fab agent`
// is a pipe, not a library call: the run's artifacts are summarised, the prompt asks
// for a machine-readable answer, and the child is `omp -p --mode json` with the run
// directory added as a readable directory. These tests pin the contract that the
// exchange is decidable: the failing gates are in the brief, the prompt asks for JSON,
// and the argv hands over the artifacts instead of a promise. The run directory
// is a fixture run tree of the shape a local-transport probe of a CI box produces.

func writeJSON(t *testing.T, path string, v any) {
	t.Helper()
	b, err := artifact.Encode(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

// fixtureRun is the shape a local-transport probe of a CI box leaves: phases done,
// gates failing (no GPU, no tenants), and the artifacts the brief reads.
func fixtureRun(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeJSON(t, filepath.Join(dir, "state.json"), map[string]any{
		"phases": map[string]any{"phases": map[string]any{
			"inventory": map[string]any{"status": "done"},
		}},
	})
	writeJSON(t, filepath.Join(dir, "gates.json"), map[string]any{
		"verdict": "fail",
		"gates": []any{
			map[string]any{"id": "gpu.count", "metric": "gpu.count", "observed": 0, "op": ">=", "threshold": 1, "severity": "block", "verdict": "fail", "reason": "no gpu"},
			map[string]any{"id": "gpu.nccl_present", "metric": "gpu.nccl", "observed": false, "op": "==", "threshold": true, "severity": "block", "verdict": "skip", "reason": "no gpu"},
		},
	})
	return dir
}

func TestTheBriefNamesTheFailingGates(t *testing.T) {
	dir := fixtureRun(t)
	summary := CompactSummary(dir, 12)
	if summary["run_dir"] != dir {
		t.Fatalf("run_dir = %v", summary["run_dir"])
	}
	gates := jsonx.Map(summary["gates"])
	verdict := pyfmt.Text(gates["verdict"])
	if verdict != "fail" && verdict != "warn" {
		t.Fatalf("verdict = %q", verdict)
	}
	failing := jsonx.List(gates["failing"])
	if len(failing) == 0 {
		t.Fatal("a CI box with no GPU and no tenants cannot pass every gate")
	}
	for _, raw := range failing {
		row := jsonx.Map(raw)
		if pyfmt.Text(row["id"]) == "" || pyfmt.Text(row["metric"]) == "" {
			t.Fatalf("row missing id/metric: %v", row)
		}
		for _, key := range []string{"observed", "severity"} {
			if _, ok := row[key]; !ok {
				t.Fatalf("row missing %s: %v", key, row)
			}
		}
	}
	// The skip-with-block-severity gate is reported as skipped-blocking, never done.
	skipped := jsonx.List(gates["skipped_blocking"])
	if len(skipped) != 1 || pyfmt.Text(skipped[0]) != "gpu.nccl_present" {
		t.Fatalf("skipped_blocking = %v", skipped)
	}
}

func TestThePromptAsksForAMachineReadableAnswer(t *testing.T) {
	dir := fixtureRun(t)
	summary := CompactSummary(dir, 12)
	prompt := PromptFor("verify", summary, "")
	if !strings.Contains(prompt, "JSON") {
		t.Fatal("prompt must ask for JSON")
	}
	for _, key := range []string{"gate", "cause", "next_command", "mutates"} {
		if !strings.Contains(prompt, key) {
			t.Fatalf("prompt missing %q", key)
		}
	}
	failing := jsonx.List(jsonx.Map(summary["gates"])["failing"])
	if len(failing) == 0 || !strings.Contains(prompt, pyfmt.Text(jsonx.Map(failing[0])["id"])) {
		t.Fatal("the failing gate id must reach the prompt")
	}
	if !strings.Contains(strings.ToLower(prompt), "read-only") {
		t.Fatal("the prompt must send the model to a read-only command first")
	}
}

func TestTheExtraInstructionReachesThePrompt(t *testing.T) {
	dir := fixtureRun(t)
	summary := CompactSummary(dir, 12)
	if !strings.Contains(PromptFor("verify", summary, "check the DPU"), "check the DPU") {
		t.Fatal("extra instruction lost")
	}
}

func TestTheChildIsInvokedAsAJSONPipeWithTheArtifacts(t *testing.T) {
	argv := OmpCommand("the brief", "/runs/2026-01-01/ci-box-111111", "flash-next", "", "omp")
	if argv[0] != "omp" {
		t.Fatalf("argv[0] = %q", argv[0])
	}
	if !contains(argv, "-p") {
		t.Fatal("pipe mode: the agent must not open an interactive session")
	}
	if argv[indexOf(argv, "--mode")+1] != "json" {
		t.Fatal("the exchange is decidable only in json mode")
	}
	if argv[indexOf(argv, "--model")+1] != "flash-next" {
		t.Fatal("model not passed")
	}
	if argv[indexOf(argv, "--add-dir")+1] != "/runs/2026-01-01/ci-box-111111" {
		t.Fatal("the model reads the artifacts, not a summary of a summary")
	}
	if argv[len(argv)-1] != "the brief" {
		t.Fatal("the prompt is the last argument")
	}
}

func TestTheExchangeIsRenderable(t *testing.T) {
	record := map[string]any{
		"phase": "verify", "backend": "omp", "model": "flash-next",
		"answer": []any{map[string]any{
			"gate": "gpu.count", "cause": "no GPU on this box", "next_command": "nvidia-smi", "mutates": false,
		}},
		"run_dir": "/runs/x",
	}
	text := Render(record)
	if !strings.Contains(text, "gpu.count") || !strings.Contains(text, "no GPU on this box") {
		t.Fatalf("render lost the answer: %s", text)
	}
	if strings.Contains(text, "\n") && !strings.HasPrefix(text, "[") {
		t.Fatalf("render must be indented JSON: %s", text)
	}
}

func TestParseJSONUnwrapsProse(t *testing.T) {
	if got := ParseJSON(""); got != nil {
		t.Fatalf("empty = %v", got)
	}
	if got := ParseJSON("no json here"); got != nil {
		t.Fatalf("prose without braces = %v", got)
	}
	got := ParseJSON("here you go: {\"fit\": true} trailing")
	m := jsonx.Map(got)
	if m == nil || m["fit"] != true {
		t.Fatalf("raw_decode failed: %v", got)
	}
}

func TestAskRecordsTheExchange(t *testing.T) {
	dir := fixtureRun(t)
	bin := t.TempDir()
	script := filepath.Join(bin, "omp")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho '[{\"gate\": \"gpu.count\", \"cause\": \"no GPU\", \"next_command\": \"nvidia-smi\", \"mutates\": false}]'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	record, err := Ask(dir, "verify", "omp", "flash-next", "", "", "", DefaultTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if record["schema"] != "fade-fabric.agent.v1" || record["backend"] != "omp" {
		t.Fatalf("record shape: %v", record)
	}
	if pyfmt.Text(jsonx.Map(record["brief"])["run_dir"]) != "" {
		t.Fatal("brief must not carry run_dir")
	}
	answer := jsonx.List(record["answer"])
	if len(answer) != 1 || pyfmt.Text(jsonx.Map(answer[0])["gate"]) != "gpu.count" {
		t.Fatalf("answer not parsed: %v", record["answer"])
	}
	raw, err := os.ReadFile(filepath.Join(dir, "agent", "verify.json"))
	if err != nil {
		t.Fatal(err)
	}
	onDisk, err := artifact.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	disk := jsonx.Map(onDisk)
	if disk["phase"] != "verify" || disk["model"] != "flash-next" {
		t.Fatalf("record on disk differs: %v", disk)
	}
	prompt, err := os.ReadFile(filepath.Join(dir, "agent", "verify.prompt.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(prompt) != PromptFor("verify", CompactSummary(dir, 12), "") {
		t.Fatal("prompt on disk differs from the prompt built")
	}
}

func contains(argv []string, s string) bool { return indexOf(argv, s) >= 0 }

func indexOf(argv []string, s string) int {
	for i, a := range argv {
		if a == s {
			return i
		}
	}
	return -1
}
