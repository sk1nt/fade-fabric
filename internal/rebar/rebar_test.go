package rebar

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sk1nt/fade-fabric/internal/artifact"
	"github.com/sk1nt/fade-fabric/internal/pyfmt"
)

const goldenNow = "2026-12-15T02:00:00Z"

func snapshot(t *testing.T) any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "tests", "fixtures", "rebar_snapshot.json"))
	if err != nil {
		t.Fatalf("fixture: %v", err)
	}
	v, err := artifact.Decode(raw)
	if err != nil {
		t.Fatalf("fixture decode: %v", err)
	}
	return v
}

func ledgers() map[string][]any {
	return map[string][]any{
		"helios-03": {
			map[string]any{
				"event":     "start",
				"component": "kernel",
				"target":    "helios-03",
			},
		},
	}
}

// TestGoldenBytes is the parity grade: the Go model of the committed snapshot, encoded
// by the Go writer, is byte for byte the document the Python writer produced.
func TestGoldenBytes(t *testing.T) {
	golden, err := os.ReadFile(filepath.Join("testdata", "rebar_golden.json"))
	if err != nil {
		t.Fatalf("golden: %v", err)
	}
	model := Build(snapshot(t), ledgers(), DefaultStallS, goldenNow)
	encoded, err := artifact.Encode(model)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if string(encoded) != string(golden) {
		t.Errorf("rebar.json diverges from the Python writer:\nwant %s\ngot  %s", golden, encoded)
	}
}

func TestVerdictsAndHandoff(t *testing.T) {
	model := Build(snapshot(t), ledgers(), DefaultStallS, goldenNow)
	machines, _ := model["machines"].(map[string]any)
	verdict := func(name string) string {
		row, _ := machines[name].(map[string]any)
		return pyfmt.Text(row["verdict"])
	}
	handoff := func(name string) string {
		row, _ := machines[name].(map[string]any)
		return pyfmt.Text(row["handoff"])
	}
	if got := verdict("helios-01"); got != "stuck" {
		t.Errorf("helios-01 verdict = %q, want stuck", got)
	}
	if got := verdict("helios-05"); got != "errored" {
		t.Errorf("helios-05 verdict = %q, want errored", got)
	}
	if got := handoff("helios-03"); got != "closed" {
		t.Errorf("helios-03 handoff = %q, want closed", got)
	}
	if got := handoff("helios-04"); got != "open" {
		t.Errorf("helios-04 handoff = %q, want open", got)
	}
	// No ledger in hand: the handoff is unmeasured, never closed.
	blind := Build(snapshot(t), nil, DefaultStallS, goldenNow)
	if blind["handoff_measured"] != false {
		t.Errorf("handoff_measured = %v, want false", blind["handoff_measured"])
	}
	blindMachines, _ := blind["machines"].(map[string]any)
	row, _ := blindMachines["helios-03"].(map[string]any)
	if got := pyfmt.Text(row["handoff"]); got != "unmeasured" {
		t.Errorf("helios-03 handoff without ledger = %q, want unmeasured", got)
	}
}

func TestSummarizeNamesEveryMachineAndTheRackFindings(t *testing.T) {
	model := Build(snapshot(t), ledgers(), DefaultStallS, goldenNow)
	text := Summarize(model)
	for _, name := range []string{"helios-01", "helios-02", "helios-03", "helios-04", "helios-05"} {
		if !strings.Contains(text, name) {
			t.Errorf("summary missing %s:\n%s", name, text)
		}
	}
	if !strings.Contains(text, "SKEW") {
		t.Errorf("summary missing the workflow skew:\n%s", text)
	}
	if !strings.Contains(text, "handoff: open") {
		t.Errorf("summary missing the open handoff:\n%s", text)
	}
}
