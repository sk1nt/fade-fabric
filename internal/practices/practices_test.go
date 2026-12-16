package practices

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sk1nt/fade-fabric/internal/artifact"
	"github.com/sk1nt/fade-fabric/internal/jsonx"
	"github.com/sk1nt/fade-fabric/internal/pyfmt"
)

// The practice catalog: a practice is a join, and a practice nobody can fail
// is a slogan. Two failure classes this file exists to make impossible:
//
//   - A best-practice page that reads as compliance after the code stopped
//     enforcing it. Every entry cites an authority in config/references.json
//     and binds to a gate, bench, probe, doc or runbook. The tests pin that
//     the join is real for the shipped catalog, and that a renamed gate, a
//     moved doc, a dangling authority, or a practice that binds to nothing
//     becomes a gap and a non-zero exit.
//   - A status that overstates coverage. `enforced` requires a gate that
//     exists; a practice with only a doc is `documented`, one with only a
//     probe is `unenforced`. The status is computed from the resolution,
//     never asserted in the data.
//
// No network, no writes: the engine is a pure join over config and the tree.

const (
	catalogPath = "../../config/best_practices.json"
	refsPath    = "../../config/references.json"
	gatesPath   = "../../config/gates.json"
	docPath     = "../../docs/best-practices.md"
	rootDir     = "../.."
)

// practiceOver is one valid practice, with the fields a test cares about
// overridden.
func practiceOver(over map[string]any) map[string]any {
	row := map[string]any{
		"id": "acme-rail", "area": "switches", "tier": "baseline",
		"authority": "nvidia-dgx-superpod-h100",
		"statement": "Every NIC lands on its rail's leaf; the layout is measurable.",
		"lingo":     []any{"rail-optimised", "leaf"},
		"enforce": map[string]any{
			"gates": []any{"topo.rail_wiring"}, "benches": []any{},
			"probes": []any{}, "docs": []any{}, "runbooks": []any{},
		},
	}
	for key, value := range over {
		row[key] = value
	}
	return row
}

func writeCatalog(t *testing.T, dir string, rows []map[string]any) string {
	t.Helper()
	payload := map[string]any{
		"schema": Schema, "revision": 1,
		"areas": []any{"switches", "operations"}, "entries": toAnyRows(rows),
	}
	raw, err := artifact.Encode(payload)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	path := filepath.Join(dir, "practices.json")
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	return path
}

func writeGates(t *testing.T, dir string, ids []string) string {
	t.Helper()
	rows := make([]map[string]any, len(ids))
	for i, id := range ids {
		rows[i] = map[string]any{"id": id}
	}
	payload := map[string]any{"schema": "fade-fabric.gates.v1", "gates": toAnyRows(rows)}
	raw, err := artifact.Encode(payload)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	path := filepath.Join(dir, "gates.json")
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	return path
}

func buildAt(t *testing.T, dir string, rows []map[string]any, gates []string) map[string]any {
	t.Helper()
	if gates == nil {
		gates = []string{"topo.rail_wiring"}
	}
	entries, err := Load(writeCatalog(t, dir, rows))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	model, err := Build(entries, refsPath, writeGates(t, dir, gates), rootDir)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	return model
}

func shippedModel(t *testing.T) map[string]any {
	t.Helper()
	entries, err := Load(catalogPath)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	model, err := Build(entries, refsPath, gatesPath, rootDir)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	return model
}

func checkByID(t *testing.T, model map[string]any, id string) map[string]any {
	t.Helper()
	for _, check := range jsonx.List(model["checks"]) {
		c := jsonx.Map(check)
		if pyfmt.Text(c["id"]) == id {
			return c
		}
	}
	t.Fatalf("no check %q", id)
	return nil
}

func toAnyRows(rows []map[string]any) []any {
	out := make([]any, len(rows))
	for i, row := range rows {
		out[i] = row
	}
	return out
}

// --- the shipped catalog -------------------------------------------------------

func TestShippedCatalogJoinsAndHasNoGaps(t *testing.T) {
	model := shippedModel(t)
	totals := jsonx.Map(model["totals"])
	if pyfmt.ToInt(totals["practices"]) < MinPractices {
		t.Errorf("the catalog floor is a documented claim: %d practices", pyfmt.ToInt(totals["practices"]))
	}
	if pyfmt.ToInt(totals["gaps"]) != 0 {
		t.Errorf("gaps: %v", model["gaps"])
	}
	if pyfmt.ToInt(totals["gates_cited"]) <= 20 {
		t.Errorf("the catalog must reach most of the gate file: %d", pyfmt.ToInt(totals["gates_cited"]))
	}
	for _, check := range jsonx.List(model["checks"]) {
		c := jsonx.Map(check)
		if !pyBool(c["ok"]) {
			t.Errorf("check %s failed: %s", pyfmt.Text(c["id"]), pyfmt.Text(c["detail"]))
		}
	}
	coverage := checkByID(t, model, "authority.coverage")
	if strings.Contains(pyfmt.Text(coverage["detail"]), "uncited") {
		t.Errorf("every authority must carry a practice: %s", pyfmt.Text(coverage["detail"]))
	}
}

func TestEveryGateCitedByTheCatalogExists(t *testing.T) {
	model := shippedModel(t)
	for _, row := range jsonx.List(model["entries"]) {
		r := jsonx.Map(row)
		missing := jsonx.Texts(jsonx.Map(jsonx.Map(r["resolution"])["gates"])["missing"])
		if len(missing) > 0 {
			t.Errorf("%s: gates missing: %v", pyfmt.Text(r["id"]), missing)
		}
	}
}

func TestStatusIsComputedFromTheBinding(t *testing.T) {
	dir := t.TempDir()
	rows := []map[string]any{
		practiceOver(map[string]any{"id": "by-gate"}),
		practiceOver(map[string]any{"id": "by-bench", "enforce": map[string]any{"gates": []any{}, "benches": []any{"benches/nccl.sh"}}}),
		practiceOver(map[string]any{"id": "by-doc", "enforce": map[string]any{"gates": []any{}, "docs": []any{"docs/overlay.md"}}}),
		practiceOver(map[string]any{"id": "by-probe-only", "enforce": map[string]any{"gates": []any{}, "probes": []any{"probes/facts.sh"}}}),
	}
	model := buildAt(t, dir, rows, nil)
	status := map[string]string{}
	for _, row := range jsonx.List(model["entries"]) {
		r := jsonx.Map(row)
		status[pyfmt.Text(r["id"])] = pyfmt.Text(r["status"])
	}
	want := map[string]string{
		"by-gate": "enforced", "by-bench": "bench-only",
		"by-doc": "documented", "by-probe-only": "unenforced",
	}
	for id, want := range want {
		if status[id] != want {
			t.Errorf("%s: status %q, want %q", id, status[id], want)
		}
	}
	gaps := map[string]string{}
	for _, gap := range jsonx.List(model["gaps"]) {
		g := jsonx.Map(gap)
		gaps[pyfmt.Text(g["id"])] = pyfmt.Text(g["kind"])
	}
	if len(gaps) != 1 || gaps["by-probe-only"] != "none" {
		t.Errorf("a practice nothing can fail is a gap: %v", gaps)
	}
}

func TestRenamedGateBecomesAGap(t *testing.T) {
	dir := t.TempDir()
	model := buildAt(t, dir,
		[]map[string]any{practiceOver(map[string]any{"enforce": map[string]any{"gates": []any{"topo.gone_away"}}})},
		[]string{"topo.rail_wiring"})
	kinds := map[string]bool{}
	for _, gap := range jsonx.List(model["gaps"]) {
		g := jsonx.Map(gap)
		kinds[pyfmt.Text(g["id"])+"/"+pyfmt.Text(g["kind"])] = true
	}
	if !kinds["acme-rail/gates"] {
		t.Error("the renamed gate is named")
	}
	if !kinds["acme-rail/none"] {
		t.Error("and the practice is now unenforceable")
	}
	if pyBool(checkByID(t, model, "join.gates")["ok"]) {
		t.Error("join.gates must fail")
	}
}

func TestMovedDocBecomesAGap(t *testing.T) {
	dir := t.TempDir()
	model := buildAt(t, dir,
		[]map[string]any{practiceOver(map[string]any{"enforce": map[string]any{"gates": []any{}, "docs": []any{"docs/deleted-page.md"}}})},
		nil)
	gaps := jsonx.List(model["gaps"])
	if len(gaps) == 0 || pyfmt.Text(jsonx.Map(gaps[0])["kind"]) != "docs" {
		t.Fatalf("the moved doc is the gap: %v", gaps)
	}
	if pyBool(checkByID(t, model, "join.paths")["ok"]) {
		t.Error("join.paths must fail")
	}
}

func TestDanglingAuthorityBecomesAGap(t *testing.T) {
	dir := t.TempDir()
	model := buildAt(t, dir,
		[]map[string]any{practiceOver(map[string]any{"authority": "rfc-9999-not-a-thing"})}, nil)
	gaps := jsonx.List(model["gaps"])
	if len(gaps) == 0 || pyfmt.Text(jsonx.Map(gaps[0])["kind"]) != "authority" {
		t.Fatalf("the dangling authority is the gap: %v", gaps)
	}
	if pyBool(checkByID(t, model, "join.authorities")["ok"]) {
		t.Error("join.authorities must fail")
	}
}

// --- the catalog refuses to be a slogan generator -------------------------------

func TestLoadRefusesACatalogThatCouldMislead(t *testing.T) {
	dir := t.TempDir()
	good := writeCatalog(t, dir, []map[string]any{practiceOver(nil)})
	entries, err := Load(good)
	if err != nil || len(entries) != 1 || entries[0].ID != "acme-rail" {
		t.Fatalf("the good catalog loads: %v", err)
	}
	bad := func(over map[string]any) map[string]any {
		row := map[string]any{
			"schema": Schema, "revision": 1,
			"areas": []any{"switches"}, "entries": toAnyRows([]map[string]any{practiceOver(nil)}),
		}
		for key, value := range over {
			row[key] = value
		}
		return row
	}
	write := func(t *testing.T, payload map[string]any) string {
		t.Helper()
		raw, err := artifact.Encode(payload)
		if err != nil {
			t.Fatalf("encode: %v", err)
		}
		path := filepath.Join(dir, "bad.json")
		if err := os.WriteFile(path, raw, 0o644); err != nil {
			t.Fatalf("write: %v", err)
		}
		return path
	}
	refusals := []struct {
		payload map[string]any
		match   string
	}{
		{map[string]any{"schema": "fade-fabric.practices.v2", "areas": []any{"switches"}, "entries": []any{}}, "schema"},
		{bad(map[string]any{"areas": []any{}}), "areas"},
		{bad(map[string]any{"entries": []any{}}), "no entries"},
		{bad(map[string]any{"entries": toAnyRows([]map[string]any{practiceOver(map[string]any{"area": "mysticism"})})}), "area"},
		{bad(map[string]any{"entries": toAnyRows([]map[string]any{practiceOver(map[string]any{"tier": "aspirational"})})}), "tier"},
		{bad(map[string]any{"entries": toAnyRows([]map[string]any{practiceOver(nil), practiceOver(nil)})}), "used twice"},
		{bad(map[string]any{"entries": toAnyRows([]map[string]any{practiceOver(map[string]any{"lingo": []any{}})})}), "lingo"},
		{bad(map[string]any{"entries": toAnyRows([]map[string]any{practiceOver(map[string]any{"enforce": map[string]any{}})})}), "missing"},
		{bad(map[string]any{"entries": toAnyRows([]map[string]any{practiceOver(map[string]any{"enforce": map[string]any{"gates": []any{}}})})}), "binds no"},
		{bad(map[string]any{"entries": toAnyRows([]map[string]any{practiceOver(map[string]any{"enforce": map[string]any{"slogans": []any{"belief"}}})})}), "binds no"},
		{bad(map[string]any{"entries": toAnyRows([]map[string]any{practiceOver(map[string]any{"enforce": map[string]any{"gates": []any{"topo.rail_wiring"}, "slogans": []any{"x"}}})})}), "enforce"},
		{bad(map[string]any{"entries": toAnyRows([]map[string]any{practiceOver(map[string]any{"statement": ""})})}), "missing"},
	}
	for _, refusal := range refusals {
		_, err := Load(write(t, refusal.payload))
		if err == nil {
			t.Errorf("load accepted a catalog it should refuse (%q)", refusal.match)
			continue
		}
		if !strings.Contains(err.Error(), refusal.match) {
			t.Errorf("error %q does not mention %q", err.Error(), refusal.match)
		}
	}
}

// --- search, render -------------------------------------------------------------

func TestSearchAnswersTheIndustryTermAndTheGate(t *testing.T) {
	model := shippedModel(t)
	rail := Search(model, "rail-optimised")
	if len(rail) == 0 {
		t.Fatal("rail-optimised must be findable")
	}
	for _, row := range rail {
		if !strings.Contains(pyfmt.Text(row["id"]), "rail") &&
			!strings.Contains(strings.ToLower(pyfmt.Text(row["statement"])), "rail") {
			t.Errorf("%s: matched but carries no rail", pyfmt.Text(row["id"]))
		}
	}
	gates := Search(model, "gpu.occupant_zero")
	if len(gates) != 1 || pyfmt.Text(gates[0]["id"]) != "occupant-zero-bench" {
		t.Errorf("the gate search names the practice: %v", gates)
	}
	if len(Search(model, "tenant")) < 4 {
		t.Error("tenant isolation must be findable")
	}
}

func TestRenderIsDeterministicAndMatchesTheCommittedPage(t *testing.T) {
	model := shippedModel(t)
	page := RenderMarkdown(model)
	if page != RenderMarkdown(model) {
		t.Fatal("render is not deterministic")
	}
	committed, err := os.ReadFile(docPath)
	if err != nil {
		t.Fatalf("read committed page: %v", err)
	}
	if page != string(committed) {
		t.Fatal("the committed page is not what the code renders")
	}
	if !strings.Contains(page, "## multitenant") {
		t.Error("the multitenant area is on the page")
	}
	if !strings.Contains(page, "tenancy.l2_separation") {
		t.Error("the gate that fails the practice is on the page")
	}
}

// pyBool is the Python truth test for a check's ok flag.
func pyBool(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case nil:
		return false
	}
	return false
}

// keep json imported for the encode path of future helpers.
var _ = json.Marshal
