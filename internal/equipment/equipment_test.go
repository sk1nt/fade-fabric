package equipment

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sk1nt/fade-fabric/internal/artifact"
	"github.com/sk1nt/fade-fabric/internal/jsonx"
	"github.com/sk1nt/fade-fabric/internal/pyfmt"
)

// The equipment census: a row is a join to a public record, and a claim about
// the repo. The joins are tested against the shipped corpus, the shipped gate
// file and the shipped capture recipes. No network, no fabric.

const (
	censusPath   = "../../config/oci-equipment.json"
	refsPath     = "../../config/references.json"
	gatesPath    = "../../config/gates.json"
	templatesPth = "../../config/nos_templates.json"
	docPath      = "../../docs/oci-equipment.md"
	rootDir      = "../.."
)

func rowOver(over map[string]any) map[string]any {
	row := map[string]any{
		"id": "acme-leaf", "role": "leaf", "model": "64 x 400G leaf",
		"vendor": "eos", "speed": "400 Gb/s", "confidence": "stated",
		"source":    []any{"nvidia-dgx-superpod-h100"},
		"statement": "A leaf pair per rack, collectable by the eos recipe.",
	}
	for k, v := range over {
		row[k] = v
	}
	return row
}

func gpuOver(over map[string]any) map[string]any {
	row := map[string]any{
		"id": "shape-acme", "shape": "BM.GPU.ACME.8", "gpu": "8 x ACME 100 GB",
		"gpus": 8, "fabric": "roce", "confidence": "stated",
		"source":    []any{"oci-gpu-quickstart-h100"},
		"statement": "The shape page states the NIC split.",
	}
	for k, v := range over {
		row[k] = v
	}
	return row
}

func improvementOver(over map[string]any) map[string]any {
	row := map[string]any{
		"id": "probe-acme", "area": "switches",
		"statement": "Nothing records the leaf count, so a drain cannot be scoped.",
		"authority": "broadcom-tomahawk5", "new_metric": "fabric.acme_planes",
		"files":  []any{"probes/facts.sh"},
		"effect": "the plane count becomes a collected number",
	}
	for k, v := range over {
		row[k] = v
	}
	return row
}

// writeCensus is a census file: the shipped shape, with the sections a test
// overrides.
func writeCensus(t *testing.T, dir string, sections map[string]any) string {
	t.Helper()
	payload := map[string]any{
		"schema": Schema, "revision": 1,
		"families": []any{"switches"}, "areas": []any{"switches", "capacity"},
		"declared_metrics": []any{"fabric.acme_planes"},
		"switches":         []any{rowOver(nil)},
		"improvements":     []any{improvementOver(nil)},
	}
	for k, v := range sections {
		payload[k] = v
	}
	raw, err := artifact.Encode(payload)
	if err != nil {
		t.Fatalf("encode census: %v", err)
	}
	path := filepath.Join(dir, "equipment.json")
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatalf("write census: %v", err)
	}
	return path
}

func writeGates(t *testing.T, dir string, ids []string) string {
	t.Helper()
	rows := make([]any, 0, len(ids))
	for _, id := range ids {
		rows = append(rows, map[string]any{"id": id})
	}
	raw, err := artifact.Encode(map[string]any{"schema": "fade-fabric.gates.v1", "gates": rows})
	if err != nil {
		t.Fatalf("encode gates: %v", err)
	}
	path := filepath.Join(dir, "gates.json")
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatalf("write gates: %v", err)
	}
	return path
}

func buildAt(t *testing.T, dir string, sections map[string]any) (map[string]any, []string) {
	t.Helper()
	c, err := Load(writeCensus(t, dir, sections))
	if err != nil {
		t.Fatalf("load census: %v", err)
	}
	model, order, err := Build(c, refsPath,
		writeGates(t, dir, []string{"topo.rail_wiring", "net.mtu_jumbo", "node.nic_speed"}),
		templatesPth, rootDir)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	return model, order
}

func shippedModel(t *testing.T) (map[string]any, []string) {
	t.Helper()
	c, err := Load(censusPath)
	if err != nil {
		t.Fatalf("load shipped census: %v", err)
	}
	model, order, err := Build(c, refsPath, gatesPath, templatesPth, rootDir)
	if err != nil {
		t.Fatalf("build shipped: %v", err)
	}
	return model, order
}

func checkByID(t *testing.T, model map[string]any, id string) map[string]any {
	t.Helper()
	for _, check := range jsonx.List(model["checks"]) {
		checkMap := jsonx.Map(check)
		if pyfmt.PyStr(checkMap["id"]) == id {
			return checkMap
		}
	}
	t.Fatalf("no check %q", id)
	return nil
}

func gapKinds(model map[string]any) map[string]bool {
	out := map[string]bool{}
	for _, gap := range jsonx.List(model["gaps"]) {
		gapMap := jsonx.Map(gap)
		out[pyfmt.PyStr(gapMap["id"])+"|"+pyfmt.PyStr(gapMap["kind"])] = true
	}
	return out
}

// --- the shipped census ----------------------------------------------------------

func TestShippedCensusJoinsAndFailsItsOwnClaims(t *testing.T) {
	model, _ := shippedModel(t)
	totals := jsonx.Map(model["totals"])
	if pyfmt.ToInt(totals["rows"]) < 30 {
		t.Fatalf("a census this size is a documented claim: %d rows", pyfmt.ToInt(totals["rows"]))
	}
	if pyfmt.ToInt(totals["gaps"]) != 0 {
		t.Fatalf("gaps: %v", jsonx.List(model["gaps"]))
	}
	if pyfmt.ToInt(totals["checks_failed"]) != 0 {
		t.Fatalf("%v", jsonx.Texts(totals["failed_ids"]))
	}
	for _, check := range jsonx.List(model["checks"]) {
		if jsonx.Map(check)["ok"] != true {
			t.Fatalf("%v", check)
		}
	}
	byConfidence := jsonx.Map(totals["by_confidence"])
	if pyfmt.ToInt(byConfidence["stated"]) < 15 {
		t.Fatal("the census must be mostly the record")
	}
	if pyfmt.ToInt(byConfidence["inferred"]) < 5 {
		t.Fatal("and must admit its inferences")
	}
}

func TestEveryRowResolvesToAPublicRecord(t *testing.T) {
	model, _ := shippedModel(t)
	for _, row := range jsonx.List(model["rows"]) {
		rowMap := jsonx.Map(row)
		resolution := jsonx.Map(rowMap["resolution"])
		if len(jsonx.List(resolution["missing"])) != 0 {
			t.Fatalf("%s: %v", pyfmt.PyStr(rowMap["id"]), jsonx.List(resolution["missing"]))
		}
		source := map[string]bool{}
		for _, name := range jsonx.Texts(rowMap["source"]) {
			source[name] = true
		}
		for _, name := range jsonx.Texts(resolution["source"]) {
			if !source[name] {
				t.Fatalf("%s: %s cited but not resolved", pyfmt.PyStr(rowMap["id"]), name)
			}
		}
		if len(jsonx.Texts(resolution["source"])) != len(source) {
			t.Fatalf("%s: resolution lost a source", pyfmt.PyStr(rowMap["id"]))
		}
	}
}

func TestEveryCollectableBoxHasACaptureRecipe(t *testing.T) {
	templates := map[string]bool{}
	raw, err := os.ReadFile(templatesPth)
	if err != nil {
		t.Fatalf("templates: %v", err)
	}
	for key := range jsonx.Map(jsonx.Map(artifactDecode(t, raw))["vendors"]) {
		templates[key] = true
	}
	model, _ := shippedModel(t)
	for _, row := range jsonx.List(model["rows"]) {
		rowMap := jsonx.Map(row)
		fields := jsonx.Map(rowMap["fields"])
		if pyfmt.PyStr(rowMap["family"]) == "switches" && fields["collectable"] != false {
			if !templates[orStr(fields["vendor"], "")] {
				t.Fatalf("%s: no recipe for %v", pyfmt.PyStr(rowMap["id"]), fields["vendor"])
			}
		}
		if pyfmt.PyStr(rowMap["family"]) == "cpe" && truthy(fields["template"]) {
			if !templates[pyfmt.PyStr(fields["template"])] {
				t.Fatalf("%s: no recipe for %v", pyfmt.PyStr(rowMap["id"]), fields["template"])
			}
		}
	}
	coverage := checkByID(t, model, "coverage.cpe_recipes")
	if coverage["ok"] != true {
		t.Fatal("at least one verified CPE family must be collectable today")
	}
	if !strings.Contains(pyfmt.PyStr(coverage["detail"]), "of") {
		t.Fatal("the CPE recipe coverage is stated as a fraction")
	}
}

func TestProviderOwnedBoxesAreRecordedAndNotCollected(t *testing.T) {
	model, _ := shippedModel(t)
	rows := map[string]map[string]any{}
	for _, row := range jsonx.List(model["rows"]) {
		rowMap := jsonx.Map(row)
		if jsonx.Map(rowMap["fields"])["collectable"] == false {
			rows[pyfmt.PyStr(rowMap["id"])] = rowMap
		}
	}
	for _, id := range []string{"fastconnect-edge-400g", "cluster-spine-ib"} {
		if _, ok := rows[id]; !ok {
			t.Fatalf("the uncollectable rows: %v", id)
		}
	}
	for id, row := range rows {
		if truthy(jsonx.Map(row["fields"])["vendor"]) {
			t.Fatalf("%s: no vendor to capture", id)
		}
		if !truthy(jsonx.Map(row["fields"])["collect_reason"]) {
			t.Fatalf("%s: and the reason is stated, not implied", id)
		}
	}
}

func TestEveryPlaneNamesGatesThatExist(t *testing.T) {
	gates := map[string]bool{}
	raw, err := os.ReadFile(gatesPath)
	if err != nil {
		t.Fatalf("gates: %v", err)
	}
	for _, row := range jsonx.List(jsonx.Map(artifactDecode(t, raw))["gates"]) {
		gates[pyfmt.PyStr(jsonx.Map(row)["id"])] = true
	}
	model, _ := shippedModel(t)
	var planes []map[string]any
	for _, row := range jsonx.List(model["rows"]) {
		rowMap := jsonx.Map(row)
		if pyfmt.PyStr(rowMap["family"]) == "planes" {
			planes = append(planes, rowMap)
		}
	}
	if len(planes) < 5 {
		t.Fatal("the frontend, cluster, admin and peering planes are objects")
	}
	for _, row := range planes {
		named := jsonx.Texts(jsonx.Map(row["fields"])["gates"])
		if len(named) == 0 {
			t.Fatalf("%s", pyfmt.PyStr(row["id"]))
		}
		for _, name := range named {
			if !gates[name] {
				t.Fatalf("%s: %s", pyfmt.PyStr(row["id"]), name)
			}
		}
		resolved := map[string]bool{}
		for _, name := range jsonx.Texts(jsonx.Map(row["resolution"])["gates"]) {
			resolved[name] = true
		}
		if len(resolved) != len(named) {
			t.Fatalf("%s: resolution lost a gate", pyfmt.PyStr(row["id"]))
		}
	}
}

func TestEveryShapeWithAClusterFabricCitesItsShapePage(t *testing.T) {
	model, _ := shippedModel(t)
	var shapes []map[string]any
	for _, row := range jsonx.List(model["rows"]) {
		rowMap := jsonx.Map(row)
		if pyfmt.PyStr(rowMap["family"]) == "gpu_skus" {
			shapes = append(shapes, rowMap)
		}
	}
	if len(shapes) < 4 {
		t.Fatal("the census names the GPU shapes the pod is built from")
	}
	for _, row := range shapes {
		if pyfmt.PyStr(jsonx.Map(row["fields"])["fabric"]) == "none" {
			continue
		}
		hasPage := false
		for _, name := range jsonx.Texts(jsonx.Map(row["resolution"])["source"]) {
			if strings.HasPrefix(name, "oci-gpu-quickstart") {
				hasPage = true
			}
		}
		if !hasPage {
			t.Fatalf("%s", pyfmt.PyStr(row["id"]))
		}
	}
	if checkByID(t, model, "provenance.shape_pages")["ok"] != true {
		t.Fatal("shape pages check")
	}
}

func TestEveryImprovementLandsOnATargetAndAFile(t *testing.T) {
	model, _ := shippedModel(t)
	declared := map[string]bool{}
	for _, key := range jsonx.Texts(model["declared_metrics"]) {
		declared[key] = true
	}
	gates := map[string]bool{}
	raw, err := os.ReadFile(gatesPath)
	if err != nil {
		t.Fatalf("gates: %v", err)
	}
	for _, row := range jsonx.List(jsonx.Map(artifactDecode(t, raw))["gates"]) {
		gates[pyfmt.PyStr(jsonx.Map(row)["id"])] = true
	}
	items := jsonx.List(model["improvements"])
	if len(items) < 10 {
		t.Fatal("a census with no self-improvement list is a photo")
	}
	for _, item := range items {
		itemMap := jsonx.Map(item)
		if itemMap["actionable"] != true {
			t.Fatalf("%s", pyfmt.PyStr(itemMap["id"]))
		}
		if len(jsonx.List(jsonx.Map(itemMap["resolution"])["files"])) == 0 {
			t.Fatalf("%s", pyfmt.PyStr(itemMap["id"]))
		}
		for _, name := range jsonx.Texts(itemMap["files"]) {
			if _, err := os.Stat(filepath.Join(rootDir, name)); err != nil {
				t.Fatalf("%s: %s", pyfmt.PyStr(itemMap["id"]), name)
			}
		}
		if metric := pyfmt.PyStr(itemMap["new_metric"]); metric != "" {
			if !declared[metric] {
				t.Fatalf("%s", pyfmt.PyStr(itemMap["id"]))
			}
			if gates[metric] {
				t.Fatalf("%s: collides with a gate id", pyfmt.PyStr(itemMap["id"]))
			}
		}
		if gate := pyfmt.PyStr(itemMap["gate"]); gate != "" && !gates[gate] {
			t.Fatalf("%s", pyfmt.PyStr(itemMap["id"]))
		}
	}
}

func TestGeneratedPageIsWhatTheCodeRenders(t *testing.T) {
	model, order := shippedModel(t)
	page, err := os.ReadFile(docPath)
	if err != nil {
		t.Fatalf("page: %v", err)
	}
	if string(page) != RenderMarkdown(model, order) {
		t.Fatal("docs/oci-equipment.md is a generated artifact: run `make gen-docs`")
	}
}

// --- the UALoE Helios scale-up family ------------------------------------

func TestUaelFamilyIsACensusFamily(t *testing.T) {
	model, order := shippedModel(t)
	found := false
	for _, name := range order {
		if name == "uael" {
			found = true
		}
	}
	if !found {
		t.Fatal("the census declares the uael family")
	}
	view := jsonx.Map(jsonx.Map(model["families"])["uael"])
	if len(jsonx.List(view["rows"])) != 1 {
		t.Fatalf("the Helios scale-up tray is one row: %v", jsonx.List(view["rows"]))
	}
	var row map[string]any
	for _, r := range jsonx.List(model["rows"]) {
		if pyfmt.PyStr(jsonx.Map(r)["family"]) == "uael" {
			row = jsonx.Map(r)
		}
	}
	if pyfmt.PyStr(row["id"]) != "uael-scaleup-helios" {
		t.Fatalf("unexpected uael row %s", pyfmt.PyStr(row["id"]))
	}
	if len(jsonx.List(jsonx.Map(row["resolution"])["source"])) == 0 {
		t.Fatal("the scale-up domain cites its published record")
	}
	if checkByID(t, model, "census.families")["ok"] != true {
		t.Fatal("the uael family carries rows")
	}
	if !strings.Contains(RenderMarkdown(model, order), "## uael") {
		t.Fatal("the page prints the scale-up family")
	}
}

// --- the joins, exercised by breaking them ---------------------------------------

func TestARowWhoseAuthorityWasRenamedIsAGap(t *testing.T) {
	dir := t.TempDir()
	model, _ := buildAt(t, dir, map[string]any{"switches": []any{rowOver(map[string]any{"source": []any{"rfc-9999-not-a-thing"}})}})
	if !gapKinds(model)["acme-leaf|source"] {
		t.Fatal("the row has no public record behind it")
	}
	if checkByID(t, model, "join.sources")["ok"] == true {
		t.Fatal("the census cannot report a row as evidenced without its record")
	}
	if pyfmt.ToInt(jsonx.Map(model["totals"])["checks_failed"]) < 1 {
		t.Fatal("checks failed")
	}
}

func TestABoxWithNoCaptureRecipeIsAGap(t *testing.T) {
	dir := t.TempDir()
	model, _ := buildAt(t, dir, map[string]any{"switches": []any{rowOver(map[string]any{"vendor": "acme_nos"})}})
	if !gapKinds(model)["acme-leaf|vendor"] {
		t.Fatal("the box is in the design and in no artifact")
	}
	if checkByID(t, model, "join.vendors")["ok"] == true {
		t.Fatal("vendor check")
	}
}

func TestAProviderOwnedBoxWithNoVendorIsNotAGap(t *testing.T) {
	dir := t.TempDir()
	model, _ := buildAt(t, dir, map[string]any{"switches": []any{rowOver(map[string]any{"vendor": nil, "collectable": false})}})
	if len(jsonx.List(model["gaps"])) != 0 {
		t.Fatalf("a box the customer cannot operate is recorded, not collected: %v", jsonx.List(model["gaps"]))
	}
	if checkByID(t, model, "join.vendors")["ok"] != true {
		t.Fatal("vendor check")
	}
}

func TestAPlaneNamingARenamedGateIsAGap(t *testing.T) {
	dir := t.TempDir()
	planes := []any{map[string]any{
		"id": "plane-a", "name": "frontend A", "function": "north-south",
		"gates": []any{"topo.gone"}, "confidence": "stated",
		"source":    []any{"oci-acceleron-multiplanar"},
		"statement": "One frontend plane, judged by a gate that no longer exists.",
	}}
	model, _ := buildAt(t, dir, map[string]any{
		"families": []any{"switches", "planes"}, "planes": planes,
	})
	if !gapKinds(model)["plane-a|gate"] {
		t.Fatal("gate gap")
	}
	if checkByID(t, model, "join.gates")["ok"] == true {
		t.Fatal("gate check")
	}
}

func TestAnImprovementMayNotAliasAnExistingGate(t *testing.T) {
	dir := t.TempDir()
	model, _ := buildAt(t, dir, map[string]any{
		"declared_metrics": []any{"net.mtu_jumbo"},
		"improvements":     []any{improvementOver(map[string]any{"new_metric": "net.mtu_jumbo"})},
	})
	if !gapKinds(model)["probe-acme|metric"] {
		t.Fatal("a new metric that reuses a gate id is an alias")
	}
	if checkByID(t, model, "metrics.declared")["ok"] == true {
		t.Fatal("metric check")
	}
}

func TestAnImprovementProposingAnUndeclaredMetricIsAGap(t *testing.T) {
	dir := t.TempDir()
	model, _ := buildAt(t, dir, map[string]any{
		"improvements": []any{improvementOver(map[string]any{"new_metric": "fabric.not_declared"})},
	})
	if !gapKinds(model)["probe-acme|metric"] {
		t.Fatal("no probe is expected to supply it")
	}
}

func TestAnImprovementPointingAtAMovedFileIsAGap(t *testing.T) {
	dir := t.TempDir()
	model, _ := buildAt(t, dir, map[string]any{
		"improvements": []any{improvementOver(map[string]any{"files": []any{"probes/gone.sh"}})},
	})
	if !gapKinds(model)["probe-acme|file"] {
		t.Fatal("file gap")
	}
	if checkByID(t, model, "join.paths")["ok"] == true {
		t.Fatal("paths check")
	}
}

func TestACensusTooSmallToBeACensusFailsItsFloor(t *testing.T) {
	dir := t.TempDir()
	model, _ := buildAt(t, dir, map[string]any{"switches": []any{rowOver(map[string]any{"id": "only-one"})}})
	if checkByID(t, model, "census.size")["ok"] == true {
		t.Fatal("size floor")
	}
	if pyfmt.ToInt(jsonx.Map(model["totals"])["checks_failed"]) < 1 {
		t.Fatal("checks failed")
	}
}

// --- the loader refuses an unattributed census ------------------------------------

func TestLoadRefuses(t *testing.T) {
	cases := []struct {
		name     string
		sections map[string]any
		want     string
	}{
		{"confidence", map[string]any{"switches": []any{rowOver(map[string]any{"confidence": "guessed"})}}, "confidence"},
		{"source", map[string]any{"switches": []any{rowOver(map[string]any{"source": []any{}})}}, "source"},
		{"fabric", map[string]any{"families": []any{"switches", "gpu_skus"}, "gpu_skus": []any{gpuOver(map[string]any{"fabric": "quantum"})}}, "fabric"},
		{"gates", map[string]any{
			"families": []any{"switches", "planes"},
			"planes": []any{map[string]any{
				"id": "plane-a", "name": "frontend A", "function": "north-south",
				"gates": []any{}, "confidence": "stated",
				"source":    []any{"oci-acceleron-multiplanar"},
				"statement": "A plane with no gate is not an operable object.",
			}},
		}, "gates"},
		{"carries no rows", map[string]any{"families": []any{"switches", "cpe"}, "cpe": []any{}}, "carries no rows"},
		{"used twice", map[string]any{"switches": []any{rowOver(nil), rowOver(nil)}}, "used twice"},
		{"neither a gate nor a new metric", map[string]any{"improvements": []any{improvementOver(map[string]any{"new_metric": ""})}}, "neither a gate nor a new metric"},
		{"not declared", map[string]any{"improvements": []any{improvementOver(map[string]any{"area": "underwater"})}}, "not declared"},
		{"namespace.key", map[string]any{"declared_metrics": []any{"plainname"}}, "namespace.key"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			_, err := Load(writeCensus(t, dir, tc.sections))
			if err == nil {
				t.Fatalf("expected a refusal mentioning %q", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("refusal %q does not mention %q", err.Error(), tc.want)
			}
		})
	}
}

func TestLoadRefusesAnotherSchema(t *testing.T) {
	dir := t.TempDir()
	path := writeCensus(t, dir, nil)
	raw, err := artifact.Encode(map[string]any{"schema": "fade-fabric.things.v1", "families": []any{"switches"}})
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	_, err = Load(path)
	if err == nil || !strings.Contains(err.Error(), "schema") {
		t.Fatalf("expected a schema refusal, got %v", err)
	}
}

func artifactDecode(t *testing.T, raw []byte) any {
	t.Helper()
	v, err := artifact.Decode(raw)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	return v
}
