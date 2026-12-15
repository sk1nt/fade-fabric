package artifact

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// goldenRoot is the committed run tree Tier 0 recorded. One file in it is an input and
// not a writer output: `facts.json` is the committed capture, the compact bytes a
// target's census printed. The writer is graded against everything Python's `write_json`
// produced — the derived eight plus the inventory — which is the byte contract, not a
// fixture invented here.
const goldenRoot = "../../tests/fixtures/run"

// writerArtifacts are the artifacts `write_json` produced, relative to the run root. A
// missing one is a census failure, so a tree that silently shrinks cannot make the parity
// claim cheaper.
var writerArtifacts = []string{
	"hosts.json",
	"2026-11-24/gpu-node-gold00/overlay.json",
	"2026-11-24/gpu-node-gold00/topo.json",
	"2026-11-24/gpu-node-gold00/dpu.json",
	"2026-11-24/gpu-node-gold00/tenancy.json",
	"2026-11-24/gpu-node-gold00/metrics.json",
	"2026-11-24/gpu-node-gold00/gates.json",
	"2026-11-24/gpu-node-gold00/state.json",
	"2026-11-24/gpu-node-gold00/sw.json",
}

func TestGoldenTreeRoundTripsByteForByte(t *testing.T) {
	for _, rel := range writerArtifacts {
		path := filepath.Join(goldenRoot, rel)
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Errorf("read %s: %v", path, err)
			continue
		}
		out, err := RoundTrip(raw)
		if err != nil {
			t.Errorf("%s: %v", path, err)
			continue
		}
		if !bytesEqual(out, raw) {
			t.Errorf("%s: re-write differs by %d bytes (%d -> %d), first diff at %d",
				path, abs(len(out)-len(raw)), len(raw), len(out), firstDiff(out, raw))
		}
	}
}

// TestCaptureIsTheInput pins the facts capture in the tree, an artifact the writer did
// not produce. It is compact JSON on one line; a parity test that claimed to reproduce
// it byte for byte would be describing a contract the writer does not own. The bench
// capture is pinned the same way, by TestBenchCaptureIsARealRun.
func TestCaptureIsTheInput(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(goldenRoot, "2026-11-24/gpu-node-gold00/facts.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(raw), `{"schema"`) {
		t.Errorf("the capture is not the compact form it was committed as: %q", string(raw[:40]))
	}
	v, err := Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	root, ok := v.(map[string]any)
	if !ok {
		t.Fatal("the capture is not an object")
	}
	if _, hasSections := root["sections"]; !hasSections {
		t.Error("the capture carries no sections: it is not a census")
	}
}

// TestBenchCaptureIsARealRun pins the first committed nccl-tests capture: compact JSON on
// one line like the facts capture, a bench.v2 document that measured rather than skipped,
// and rows the tool actually produced. The writer does not own it — it is a committed
// capture, graded byte for byte — so what is pinned here is that the capture is a
// measurement, not that the writer reproduces it.
func TestBenchCaptureIsARealRun(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(goldenRoot, "2026-11-24/gpu-node-gold00/bench/nccl.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(raw), `{"schema"`) {
		t.Errorf("the bench capture is not the compact form it was committed as: %q", string(raw[:40]))
	}
	v, err := Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	root, ok := v.(map[string]any)
	if !ok {
		t.Fatal("the bench capture is not an object")
	}
	if root["schema"] != "fade-fabric.bench.v2" {
		t.Errorf("unexpected bench schema: %v", root["schema"])
	}
	if root["status"] != "ok" {
		t.Errorf("the bench capture did not measure: status %v", root["status"])
	}
	rows, _ := root["rows"].([]any)
	if len(rows) == 0 {
		t.Error("the bench capture carries no rows")
	}
}

func TestKeyOrderIsCodePointSorted(t *testing.T) {
	v := map[string]any{"b": 1, "a": 2, "Z": 3, "_x": 4, "10": 5, "2": 6}
	out, err := Encode(v)
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"10\": 5,\n  \"2\": 6,\n  \"Z\": 3,\n  \"_x\": 4,\n  \"a\": 2,\n  \"b\": 1\n}\n"
	if string(out) != want {
		t.Errorf("key order:\n got %q\nwant %q", string(out), want)
	}
}

func TestEmptyContainersAreBracketsNotBlocks(t *testing.T) {
	v := map[string]any{"dict": map[string]any{}, "list": []any{}}
	out, err := Encode(v)
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"dict\": {},\n  \"list\": []\n}\n"
	if string(out) != want {
		t.Errorf("empty containers:\n got %q\nwant %q", string(out), want)
	}
}

func TestEscapingMatchesEnsureASCII(t *testing.T) {
	cases := []struct {
		in   string
		want string
		why  string
	}{
		{"café", `"caf\u00e9"`, "non-ASCII is escaped, not written as UTF-8"},
		{"\u007f", `"\u007f"`, "DEL is escaped by ensure_ascii"},
		{"\u4e2d\u6587", `"\u4e2d\u6587"`, "CJK"},
		{"\U0001f600", `"\ud83d\ude00"`, "astral becomes a surrogate pair"},
		{"<a>&b</a>", `"<a>&b</a>"`, "HTML characters are not escaped (Go's default escapes them)"},
		{`quote " back \ slash`, `"quote \" back \\ slash"`, "quote and backslash"},
		{"tab\tnl\ncr\r", `"tab\tnl\ncr\r"`, "the five short escapes"},
		{"", "\"\\u0001\"", "a control byte becomes a \\u escape, exactly as ensure_ascii writes it"},
	}
	for _, c := range cases {
		out, err := Encode(c.in)
		if err != nil {
			t.Errorf("%s: %v", c.why, err)
			continue
		}
		if string(out) != c.want+"\n" {
			t.Errorf("%s:\n got %s\nwant %s", c.why, out, c.want)
		}
	}
}

func TestNonFiniteIsRefused(t *testing.T) {
	for _, f := range []float64{math.Inf(1), math.Inf(-1), math.NaN()} {
		if _, err := Encode(f); err == nil {
			t.Errorf("Encode(%v) succeeded; a non-finite number must never reach an artifact", f)
		}
	}
	if _, err := Encode(map[string]any{"x": json.Number("1e999")}); err == nil {
		t.Error("a number token that is not finite must be refused")
	}
}

func TestDecodeRefusesTrailingContent(t *testing.T) {
	if _, err := Decode([]byte(`{"a": 1} {"b": 2}`)); err == nil {
		t.Error("two documents decoded as one; json.loads would have refused")
	}
}

func TestPythonFloatRepr(t *testing.T) {
	cases := []struct {
		in   float64
		want string
	}{
		{0.0, "0.0"},
		{math.Copysign(0, -1), "-0.0"},
		{1.0, "1.0"},
		{0.1, "0.1"},
		{1.0 / 3.0, "0.3333333333333333"},
		{2.5, "2.5"},
		{1e15, "1000000000000000.0"},
		{1e16, "1e+16"},
		{1e17, "1e+17"},
		{1234567890123456.0, "1234567890123456.0"},
		{12345678901234567.0, "1.2345678901234568e+16"},
		{1e-4, "0.0001"},
		{1e-5, "1e-05"},
		{1.5e-5, "1.5e-05"},
		{2.5e22, "2.5e+22"},
		{1e100, "1e+100"},
		{0.001, "0.001"},
		{1.0 / 3.0, "0.3333333333333333"},
		{-1.5e-9, "-1.5e-09"},
	}
	for _, c := range cases {
		if got := PythonFloat(c.in); got != c.want {
			t.Errorf("PythonFloat(%v) = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestFloatsAreWrittenThroughTheNumberPath pins the property the parity gate
// depends on: a decoded payload never computes a float representation.
func TestFloatsAreWrittenThroughTheNumberPath(t *testing.T) {
	raw := []byte(`{"a": 1.5, "b": 1e999, "c": 0.1, "d": -0.0, "e": 1e16}` + "\n")
	out, err := RoundTrip(raw)
	if err == nil {
		t.Errorf("1e999 round-tripped as %s; the non-finite refusal must fire", out)
	}
	good := []byte("{\"a\": 1.5, \"b\": 0.1, \"c\": -0.0, \"d\": 1e+16}\n")
	out, err = RoundTrip(good)
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"a\": 1.5,\n  \"b\": 0.1,\n  \"c\": -0.0,\n  \"d\": 1e+16\n}\n"
	if string(out) != want {
		t.Errorf("number tokens must be reproduced verbatim:\n got %q\nwant %q", string(out), want)
	}
}

func bytesEqual(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func firstDiff(a, b []byte) int {
	n := min(len(a), len(b))
	for i := range n {
		if a[i] != b[i] {
			return i
		}
	}
	return n
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
