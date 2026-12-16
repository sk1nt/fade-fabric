package commission

import (
	"archive/tar"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sk1nt/fade-fabric/internal/artifact"
	"github.com/sk1nt/fade-fabric/internal/fsx"
	"github.com/sk1nt/fade-fabric/internal/jsonx"
	"github.com/sk1nt/fade-fabric/internal/pyfmt"
)

// The canonical bytes and the signature below were produced by the Python
// path: commission.canonical(payload) and hmac.new(b"secret", canon,
// sha256). They are the cross-language contract — a claim signed by Python
// verifies under Go, and the bytes Go signs over are the bytes Python signed.
const (
	pyCanonical = `{"acceptance_sha256":"efefefefefefefefefefefefefefefefefefefefefefefefefefefefefefefef","checklist_progress":{"done":1,"open_required":[],"required":1,"required_done":1,"total":1},"claimant":"op","claimed_at":"2026-01-01T00:00:00Z","evidence_hashes":{"facts.json":"abababababababababababababababababababababababababababababababab"},"note":"all items closed","run":"2026-12-15/lab9-111111","schema":"fade-fabric.claim.v1","scope_sha256":"cdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcd","site":"lab9"}`
	pySignature = "210dac8a95182862859e2e482242200300b40043439fb53eba1914073044ffc5"
)

func fixturePayload() map[string]any {
	return map[string]any{
		"schema":             ClaimSchema,
		"site":               "lab9",
		"claimant":           "op",
		"note":               "all items closed",
		"run":                "2026-12-15/lab9-111111",
		"claimed_at":         "2026-01-01T00:00:00Z",
		"checklist_progress": map[string]any{"total": 1, "required": 1, "done": 1, "required_done": 1, "open_required": []any{}},
		"evidence_hashes":    map[string]any{"facts.json": strings.Repeat("ab", 32)},
		"scope_sha256":       strings.Repeat("cd", 32),
		"acceptance_sha256":  strings.Repeat("ef", 32),
	}
}

func TestCanonicalMatchesPython(t *testing.T) {
	got, err := Canonical(fixturePayload())
	if err != nil {
		t.Fatalf("canonical: %v", err)
	}
	if string(got) != pyCanonical {
		t.Fatalf("canonical bytes diverge from Python:\n got %s\nwant %s", got, pyCanonical)
	}
}

func TestSignMatchesPython(t *testing.T) {
	got, err := Sign(fixturePayload(), "secret")
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	if got != pySignature {
		t.Fatalf("signature diverges from Python:\n got %s\nwant %s", got, pySignature)
	}
}

func TestVerifyClaimSignatureCrossLanguage(t *testing.T) {
	claim := fixturePayload()
	claim["signature"] = pySignature

	t.Run("python-signed claim verifies under go", func(t *testing.T) {
		t.Setenv("FABRIC_SIGNING_KEY", "secret")
		verdict, _ := VerifyClaimSignature(claim)
		if verdict != "signed" {
			t.Fatalf("verdict = %q, want signed", verdict)
		}
	})
	t.Run("wrong key is tampered", func(t *testing.T) {
		t.Setenv("FABRIC_SIGNING_KEY", "other")
		verdict, _ := VerifyClaimSignature(claim)
		if verdict != "tampered" {
			t.Fatalf("verdict = %q, want tampered", verdict)
		}
	})
	t.Run("no key at verify time is unverifiable", func(t *testing.T) {
		t.Setenv("FABRIC_SIGNING_KEY", "")
		verdict, _ := VerifyClaimSignature(claim)
		if verdict != "unverifiable" {
			t.Fatalf("verdict = %q, want unverifiable", verdict)
		}
	})
	t.Run("unsigned claim is recorded, not authenticated", func(t *testing.T) {
		t.Setenv("FABRIC_SIGNING_KEY", "secret")
		claim["signature"] = "unsigned"
		verdict, _ := VerifyClaimSignature(claim)
		if verdict != "unsigned" {
			t.Fatalf("verdict = %q, want unsigned", verdict)
		}
	})
}

func TestSignWithoutKeyIsUnsigned(t *testing.T) {
	t.Setenv("FABRIC_SIGNING_KEY", "")
	got, err := Sign(fixturePayload(), "")
	if err != nil {
		t.Fatal(err)
	}
	if got != "unsigned" {
		t.Fatalf("signature = %q, want unsigned", got)
	}
}

func TestNewChecklistRefusesIncompleteItem(t *testing.T) {
	_, err := NewChecklist([]map[string]any{{"id": "1", "text": "x"}})
	if err == nil {
		t.Fatal("item without phase accepted")
	}
	checklist, err := NewChecklist([]map[string]any{{"id": "1", "text": "x", "phase": "probe"}})
	if err != nil {
		t.Fatal(err)
	}
	if checklist["schema"] != ChecklistSchema {
		t.Fatalf("schema = %v", checklist["schema"])
	}
}

func TestMarkItemDedupsEvidenceAndRefusesUnknown(t *testing.T) {
	checklist, _ := NewChecklist([]map[string]any{{"id": "1", "text": "x", "phase": "probe", "evidence": []any{"a.json"}}})
	if _, err := MarkItem(checklist, "1", true, "op", "note", []string{"a.json", "b.json"}); err != nil {
		t.Fatal(err)
	}
	items := jsonx.List(checklist["items"])
	row := jsonx.Map(items[0])
	if row["status"] != "done" || row["owner"] != "op" || row["note"] != "note" {
		t.Fatalf("item not marked: %v", row)
	}
	got := jsonx.Texts(row["evidence"])
	if len(got) != 2 || got[0] != "a.json" || got[1] != "b.json" {
		t.Fatalf("evidence = %v, want [a.json b.json] deduplicated in order", got)
	}
	if _, err := MarkItem(checklist, "99", true, "", "", nil); err == nil {
		t.Fatal("unknown item accepted")
	}
}

func TestChecklistProgress(t *testing.T) {
	checklist, _ := NewChecklist([]map[string]any{
		{"id": "1", "text": "a", "phase": "probe", "required": true},
		{"id": "2", "text": "b", "phase": "probe", "required": false},
	})
	progress := ChecklistProgress(checklist)
	if progress["total"] != 2 || progress["required"] != 1 || progress["done"] != 0 {
		t.Fatalf("progress = %v", progress)
	}
	open := jsonx.Texts(progress["open_required"])
	if len(open) != 1 || open[0] != "1" {
		t.Fatalf("open_required = %v", open)
	}
	MarkItem(checklist, "1", true, "", "", nil)
	progress = ChecklistProgress(checklist)
	if progress["done"] != 1 || progress["required_done"] != 1 || len(jsonx.Texts(progress["open_required"])) != 0 {
		t.Fatalf("progress after close = %v", progress)
	}
}

func TestBenchVerdict(t *testing.T) {
	accept := []any{map[string]any{"metric": "bench.min_busbw_gbps", "min_value": 10.0, "tolerance_pct": 15.0}}
	cases := []struct {
		name     string
		samples  []map[string]any
		runs     int
		baseline map[string]any
		verdict  string
	}{
		{"too few witness runs", []map[string]any{{"bench.min_busbw_gbps": 20.0}}, 2, nil, "fail"},
		{"not measured in every run", []map[string]any{{"bench.min_busbw_gbps": 20.0}, {}}, 2, nil, "fail"},
		{"below the floor", []map[string]any{{"bench.min_busbw_gbps": 5.0}, {"bench.min_busbw_gbps": 6.0}}, 2, nil, "fail"},
		{"witness spread over tolerance", []map[string]any{{"bench.min_busbw_gbps": 20.0}, {"bench.min_busbw_gbps": 30.0}}, 2, nil, "fail"},
		{"off the accepted baseline", []map[string]any{{"bench.min_busbw_gbps": 20.0}, {"bench.min_busbw_gbps": 21.0}}, 2, map[string]any{"bench.min_busbw_gbps": 40.0}, "fail"},
		{"two runs within tolerance", []map[string]any{{"bench.min_busbw_gbps": 20.0}, {"bench.min_busbw_gbps": 21.0}}, 2, map[string]any{"bench.min_busbw_gbps": 20.5}, "pass"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := benchVerdict(tc.samples, accept, tc.runs, tc.baseline)
			if len(got) != 1 {
				t.Fatalf("verdict shape = %v", got)
			}
			for key, value := range got {
				if key != tc.verdict {
					t.Fatalf("verdict = %s (%v), want %s", key, value, tc.verdict)
				}
			}
		})
	}
}

func TestBurninVerdict(t *testing.T) {
	accept := map[string]any{"minutes_min": 30, "max_gpu_temp_c": 90, "throttle_events_max": 0, "xid_max": 0}
	cases := []struct {
		name    string
		burnin  map[string]any
		verdict string
	}{
		{"no artifact", nil, "incomplete"},
		{"soak too short", map[string]any{"duration_s": 60.0}, "fail"},
		{"hot", map[string]any{"duration_s": 1900.0, "max_gpu_temp_c": 95.0}, "fail"},
		{"throttled", map[string]any{"duration_s": 1900.0, "throttle_events": 2}, "fail"},
		{"xid", map[string]any{"duration_s": 1900.0, "xid_count": 1}, "fail"},
		{"clean", map[string]any{"duration_s": 1900.0, "max_gpu_temp_c": 70.0}, "pass"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := burninVerdict(tc.burnin, accept, 30)
			for key := range got {
				if key != tc.verdict {
					t.Fatalf("verdict = %s, want %s", key, tc.verdict)
				}
			}
		})
	}
}

func TestCheckEvidenceHashes(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "facts.json"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	digest, err := SHA256File(filepath.Join(dir, "facts.json"))
	if err != nil {
		t.Fatal(err)
	}
	claim := map[string]any{"evidence_hashes": map[string]any{
		"facts.json": digest,
		"gone.json":  strings.Repeat("ab", 32),
	}}
	rows := CheckEvidenceHashes(claim, dir)
	if len(rows) != 2 {
		t.Fatalf("rows = %v", rows)
	}
	byName := map[string]string{}
	for _, row := range rows {
		byName[pyfmt.Text(row["evidence"])] = pyfmt.Text(row["verdict"])
	}
	if byName["facts.json"] != "pass" || byName["gone.json"] != "fail" {
		t.Fatalf("verdicts = %v", byName)
	}
}

func TestBundleImportRoundTrip(t *testing.T) {
	pkg := t.TempDir()
	out := t.TempDir()
	scope := Scope{Site: "lab9", Targets: []string{"gpu-01"}, GatesProfile: "fabric", CreatedAt: "2026-01-01T00:00:00Z"}
	scopeDict := scope.ToDict()
	writeFile(t, filepath.Join(pkg, "scope.json"), scopeDict)
	writeFile(t, filepath.Join(pkg, "acceptance.json"), DefaultAcceptance("fabric"))
	checklist, _ := NewChecklist([]map[string]any{{"id": "1", "text": "x", "phase": "probe"}})
	writeFile(t, filepath.Join(pkg, "checklist.json"), checklist)
	os.WriteFile(filepath.Join(pkg, "SCOPE.md"), []byte("# x\n"), 0o644)
	os.WriteFile(filepath.Join(pkg, "HOWTO.md"), []byte("# y\n"), 0o644)

	target, err := Bundle(pkg, out)
	if err != nil {
		t.Fatal(err)
	}
	into := t.TempDir()
	destination, err := ImportBundle(target, into)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(destination) != "lab9" {
		t.Fatalf("destination = %s", destination)
	}
	for _, name := range PackageFiles {
		want, _ := os.ReadFile(filepath.Join(pkg, name))
		got, err := os.ReadFile(filepath.Join(destination, name))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if string(want) != string(got) {
			t.Fatalf("%s diverged through the bundle", name)
		}
	}
	manifest, err := os.ReadFile(filepath.Join(destination, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(manifest), "fab exec verify --site lab9") {
		t.Fatalf("manifest = %s", manifest)
	}
}

func TestImportRefusesNonPackage(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "other.tar.gz")
	fh, err := os.Create(target)
	if err != nil {
		t.Fatal(err)
	}
	writeTarGz(t, fh, "other/readme.txt", []byte("x"))
	fh.Close()
	if _, err := ImportBundle(target, dir); err == nil {
		t.Fatal("tar without scope.json accepted")
	}
}

func TestRenderScopeMarkdownGolden(t *testing.T) {
	scope := map[string]any{
		"schema": ScopeSchema, "site": "lab9", "fabric": "default", "description": "a lab",
		"targets": []any{"gpu-01", "vtep-01"}, "gates_profile": "fabric",
		"pinned": map[string]any{"repo_sha": "0123"}, "expected": map[string]any{},
		"burnin_minutes": 60, "witness_runs": 2, "baseline_run": nil,
	}
	checklist := map[string]any{"items": []any{map[string]any{
		"id": "i1", "text": "probe", "phase": "probe", "required": true,
		"evidence": []any{"facts.json"}, "gates": []any{"gpu.nccl_present"}, "owner": nil,
	}}}
	got, err := RenderScopeMarkdown(scope, checklist, DefaultAcceptance("fabric"))
	if err != nil {
		t.Fatal(err)
	}
	want := readGolden(t, "scope.md.golden")
	if got != want {
		t.Fatalf("SCOPE.md diverges from the Python renderer:\n got:\n%s\nwant:\n%s", got, want)
	}
}

func TestRenderHowToGolden(t *testing.T) {
	scope := map[string]any{
		"schema": ScopeSchema, "site": "lab9", "targets": []any{"gpu-01", "vtep-01"},
		"gates_profile": "fabric", "burnin_minutes": 60, "witness_runs": 2,
	}
	got := RenderHowTo(scope)
	want := readGolden(t, "howto.md.golden")
	if got != want {
		t.Fatalf("HOWTO.md diverges from the Python renderer:\n got:\n%s\nwant:\n%s", got, want)
	}
}

func TestVerifyOfflineNoClaimIsIncomplete(t *testing.T) {
	pkg := newPackage(t)
	payload, err := Verify(pkg, VerifyOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if payload["verdict"] != "incomplete" {
		t.Fatalf("verdict = %v", payload["verdict"])
	}
	if !fsx.Exists(filepath.Join(pkg, "verification.json")) || !fsx.Exists(filepath.Join(pkg, "VERIFICATION.md")) {
		t.Fatal("verify did not write its artifacts")
	}
	markdown, _ := os.ReadFile(filepath.Join(pkg, "VERIFICATION.md"))
	if !strings.Contains(string(markdown), "# Verification: lab9 - INCOMPLETE") {
		t.Fatalf("VERIFICATION.md = %s", markdown)
	}
}

func TestVerifyOfflineSignedClaimDegradesToIncomplete(t *testing.T) {
	pkg := newPackage(t)
	t.Setenv("FABRIC_SIGNING_KEY", "secret")
	scope, _ := LoadScope(pkg)
	checklist, _ := artifact.ReadMap(filepath.Join(pkg, "checklist.json"))
	if _, err := MakeClaim(pkg, "op", "done", "", checklist, scope, ""); err != nil {
		t.Fatal(err)
	}
	payload, err := Verify(pkg, VerifyOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if payload["verdict"] != "incomplete" {
		t.Fatalf("verdict = %v", payload["verdict"])
	}
	var sigRow map[string]any
	for _, raw := range jsonx.List(payload["checks"]) {
		row := jsonx.Map(raw)
		if pyfmt.Text(row["check"]) == "claim.signature" {
			sigRow = row
		}
	}
	if sigRow == nil || sigRow["verdict"] != "pass" {
		t.Fatalf("signature row = %v", sigRow)
	}
	if ExitCodes["incomplete"] != 1 {
		t.Fatal("exit code contract moved")
	}
}

func TestVerificationAddNormalizesDictVerdicts(t *testing.T) {
	v := &Verification{Scope: map[string]any{"site": "lab9"}}
	v.Add("a", map[string]any{"verdict": "fail", "why": "x"}, nil)
	v.Add("b", map[string]any{"pass": "fine"}, nil)
	if len(v.Checks) != 2 {
		t.Fatalf("checks = %v", v.Checks)
	}
	if v.Checks[0]["verdict"] != "fail" || v.Checks[0]["detail"] == nil {
		t.Fatalf("dict verdict not normalized: %v", v.Checks[0])
	}
	if v.Checks[1]["verdict"] != "pass" || v.Checks[1]["detail"] != "fine" {
		t.Fatalf("first-key verdict not normalized: %v", v.Checks[1])
	}
	if len(v.Reasons) != 1 {
		t.Fatalf("reasons = %v", v.Reasons)
	}
}

func TestStatusShape(t *testing.T) {
	pkg := newPackage(t)
	status, err := Status(pkg)
	if err != nil {
		t.Fatal(err)
	}
	if status["site"] != "lab9" || status["claim"] != nil || status["verification"] != nil {
		t.Fatalf("status = %v", status)
	}
	progress := jsonx.MapOr(status["progress"])
	if progress["total"] != 1 {
		t.Fatalf("progress = %v", progress)
	}
}

// newPackage builds a minimal commissioning package on disk.
func newPackage(t *testing.T) string {
	t.Helper()
	pkg := t.TempDir()
	scope := Scope{Site: "lab9", Targets: []string{"gpu-01"}, GatesProfile: "fabric", CreatedAt: "2026-01-01T00:00:00Z"}
	writeFile(t, filepath.Join(pkg, "scope.json"), scope.ToDict())
	writeFile(t, filepath.Join(pkg, "acceptance.json"), DefaultAcceptance("fabric"))
	checklist, _ := NewChecklist([]map[string]any{{"id": "1", "text": "x", "phase": "probe", "required": true}})
	writeFile(t, filepath.Join(pkg, "checklist.json"), checklist)
	return pkg
}

func writeFile(t *testing.T, path string, v any) {
	t.Helper()
	data, err := encodeForTest(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func readGolden(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}
func encodeForTest(v any) ([]byte, error) { return artifact.Encode(v) }

func writeTarGz(t *testing.T, fh *os.File, name string, data []byte) {
	t.Helper()
	gz := gzip.NewWriter(fh)
	tw := tar.NewWriter(gz)
	tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(data))})
	tw.Write(data)
	tw.Close()
	gz.Close()
}
