package gates

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sk1nt/fade-fabric/internal/artifact"
	"github.com/sk1nt/fade-fabric/internal/dpu"
	"github.com/sk1nt/fade-fabric/internal/metrics"
	"github.com/sk1nt/fade-fabric/internal/overlay"
	"github.com/sk1nt/fade-fabric/internal/pyfmt"
	"github.com/sk1nt/fade-fabric/internal/radix"
	"github.com/sk1nt/fade-fabric/internal/tenancy"
)

// normalize turns json.Number back into int/float64, the way json.load does.
func normalize(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			t[k] = normalize(val)
		}
		return t
	case []any:
		for i, val := range t {
			t[i] = normalize(val)
		}
		return t
	case json.Number:
		f, err := t.Float64()
		if err != nil {
			return t.String()
		}
		if !strings.ContainsAny(t.String(), ".eE") {
			return int(f)
		}
		return f
	default:
		return v
	}
}

func loadJSON(t *testing.T, path string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	v, err := artifact.Decode(raw)
	if err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
	m, _ := normalize(v).(map[string]any)
	return m
}

func repoRoot(t *testing.T) string {
	t.Helper()
	// The test runs in internal/gates; the repo root is two levels up.
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(wd, "..", "..")
}

func gatesRaw(t *testing.T) map[string]any {
	t.Helper()
	return loadJSON(t, filepath.Join(repoRoot(t), "config", "gates.json"))
}

func factsFixture(t *testing.T) map[string]map[string]any {
	t.Helper()
	doc := loadJSON(t, filepath.Join(repoRoot(t), "tests", "fixtures", "facts", "gpu-node.json"))
	return map[string]map[string]any{"gpu-node-01": doc}
}

// flatFixture builds the derived metric set the way conftest.flat does.
func flatFixture(t *testing.T) map[string]any {
	t.Helper()
	facts := factsFixture(t)
	expectations := loadJSON(t, filepath.Join(repoRoot(t), "config", "overlay_expectations.json"))
	nos := map[string]map[string]any{}
	ov := overlay.Build(facts, nos, expectations)
	topo := radix.Build(facts, map[string]map[string]any{}, ov, nil)
	d := dpu.Build(facts)
	ten := tenancy.Build(facts, expectations)
	node := metrics.NodeMetrics(facts["gpu-node-01"])
	return metrics.Merge(
		node,
		metrics.OverlayMetrics(ov),
		metrics.TopoMetrics(topo),
		metrics.DpuMetrics(d),
		metrics.TenancyMetrics(ten),
	)
}

func rowsOf(report *GateReport) map[string]map[string]any {
	out := map[string]map[string]any{}
	for _, row := range report.Gates {
		out[row["id"].(string)] = row
	}
	return out
}

func TestProfilesSelectGatesAndStarProfileIsEverything(t *testing.T) {
	raw := gatesRaw(t)
	all, err := GatesFor(raw, "fabric")
	if err != nil {
		t.Fatal(err)
	}
	gatesDefs := anyList(raw["gates"])
	if len(all) != len(gatesDefs) {
		t.Fatalf("fabric profile %d gates, file has %d", len(all), len(gatesDefs))
	}
	gpu, _ := GatesFor(raw, "gpu-node")
	gpuIDs := idSet(gpu)
	allIDs := idSet(all)
	if !strictSubset(gpuIDs, allIDs) {
		t.Fatalf("gpu-node ids not a strict subset of fabric")
	}
	sw, _ := GatesFor(raw, "switch")
	if !subset(idSet(sw), allIDs) {
		t.Fatalf("switch ids not a subset of fabric")
	}
}

func TestUnknownProfileIsHardError(t *testing.T) {
	raw := gatesRaw(t)
	_, err := GatesFor(raw, "gpu-nod")
	if err == nil || !strings.Contains(err.Error(), "no gate profile") {
		t.Fatalf("expected 'no gate profile' error, got %v", err)
	}
}

func TestOCIFrontendProfileIsAllowlistOverRealGates(t *testing.T) {
	raw := gatesRaw(t)
	defined := map[string]bool{}
	for _, g := range anyList(raw["gates"]) {
		defined[anyMap(g)["id"].(string)] = true
	}
	profiles := anyMap(raw["profiles"])
	profile := anyList(profiles["oci-frontend"])
	if len(profile) == 0 {
		t.Fatal("empty allowlist")
	}
	seen := map[string]bool{}
	for _, id := range profile {
		s := id.(string)
		if !defined[s] {
			t.Fatalf("profile names unknown gate %s", s)
		}
		if seen[s] {
			t.Fatalf("duplicate id %s", s)
		}
		seen[s] = true
	}
	resolved, err := GatesFor(raw, "oci-frontend")
	if err != nil {
		t.Fatal(err)
	}
	if len(resolved) != len(profile) {
		t.Fatalf("resolved %d != allowlist %d", len(resolved), len(profile))
	}
	families := map[string]bool{}
	for _, g := range resolved {
		families[strings.Split(g.ID, ".")[0]] = true
	}
	for _, f := range []string{"topo", "net", "overlay", "evpn", "tenancy", "bench", "sw"} {
		if !families[f] {
			t.Fatalf("missing family %s", f)
		}
	}
	ids := idSet(resolved)
	if !ids["gpu.occupant_zero"] {
		t.Fatal("gpu.occupant_zero missing")
	}
	if ids["gpu.count"] {
		t.Fatal("gpu.count should not be resolved")
	}
	if ids["burnin.temp"] {
		t.Fatal("burnin.temp should not be resolved")
	}
}

func TestMissingSubstrateSkipsAndNeverPasses(t *testing.T) {
	raw := gatesRaw(t)
	flat := flatFixture(t)
	gates, _ := GatesFor(raw, "fabric")
	report := Evaluate(flat, gates, "fabric", true, "")
	rows := rowsOf(report)
	for id, row := range rows {
		if strings.HasPrefix(id, "dpu.") || strings.HasPrefix(id, "tenancy.") {
			if row["verdict"] != "skip" {
				t.Fatalf("%s verdict %v", id, row["verdict"])
			}
			if !strings.Contains(pyfmt.Text(row["reason"]), "substrate absent") {
				t.Fatalf("%s reason %v", id, row["reason"])
			}
		}
	}
}

func TestMissingMetricSkipsWithAReason(t *testing.T) {
	raw := gatesRaw(t)
	flat := flatFixture(t)
	gates, _ := GatesFor(raw, "fabric")
	report := Evaluate(flat, gates, "fabric", true, "")
	for id, row := range rowsOf(report) {
		if row["verdict"] == "skip" && pyfmt.Text(row["reason"]) == "" {
			t.Fatalf("%s skip with no reason", id)
		}
	}
}

func TestBlockSeverityOnRealMeasurementFailsReport(t *testing.T) {
	raw := gatesRaw(t)
	metricsDoc := map[string]any{
		"_substrate":         map[string]any{"gpu": true},
		"gpu.count":          2,
		"gpu.min_pcie_width": 4,
		"gpu.nccl_present":   true,
	}
	gates, _ := GatesFor(raw, "gpu-node")
	report := Evaluate(metricsDoc, gates, "gpu-node", true, "")
	row := rowsOf(report)["gpu.pcie_width"]
	if row["verdict"] != "fail" {
		t.Fatalf("gpu.pcie_width verdict %v", row["verdict"])
	}
	if report.Verdict() != "fail" {
		t.Fatalf("report verdict %s", report.Verdict())
	}
}

func TestWarnSeverityOnMeasuredTruth(t *testing.T) {
	raw := gatesRaw(t)
	flat := flatFixture(t)
	gates, _ := GatesFor(raw, "gpu-node")
	report := Evaluate(flat, gates, "gpu-node", true, "")
	row := rowsOf(report)["gpu.nvlink_expected"]
	if row["verdict"] != "warn" {
		t.Fatalf("verdict %v", row["verdict"])
	}
	if pyfmtBool(row["observed"]) != false {
		t.Fatalf("observed %v", row["observed"])
	}
}

func TestReportCountsAreTheRows(t *testing.T) {
	raw := gatesRaw(t)
	flat := flatFixture(t)
	gates, _ := GatesFor(raw, "vtep")
	report := Evaluate(flat, gates, "vtep", true, "")
	summary := report.Summary
	if pyfmt.ToInt(summary["total"]) != len(report.Gates) {
		t.Fatal("total != rows")
	}
	if pyfmt.ToInt(summary["pass"])+pyfmt.ToInt(summary["fail"])+pyfmt.ToInt(summary["warn"])+pyfmt.ToInt(summary["skip"]) != pyfmt.ToInt(summary["total"]) {
		t.Fatal("counts do not sum")
	}
	v := report.Verdict()
	if v != "pass" && v != "fail" && v != "warn" {
		t.Fatalf("verdict %s", v)
	}
	rows := rowsOf(report)
	for id, row := range rows {
		if strings.HasPrefix(id, "overlay.") || strings.HasPrefix(id, "evpn.") {
			if row["verdict"] != "skip" {
				t.Fatalf("%s verdict %v", id, row["verdict"])
			}
		}
		if id == "net.mtu_jumbo" {
			verdict := row["verdict"].(string)
			if verdict != "pass" && verdict != "fail" && verdict != "warn" {
				t.Fatalf("net.mtu_jumbo verdict %s", verdict)
			}
		}
	}
}

func TestAFailReasonStatesTheRelationThatHolds(t *testing.T) {
	raw := gatesRaw(t)
	metricsDoc := map[string]any{
		"_substrate":           map[string]any{"gpu": true},
		"gpu.count":            2,
		"gpu.min_pcie_width":   4,
		"gpu.nccl_present":     true,
		"gpu.persistence_mode": false,
		"net.mtu_min":          1280,
	}
	gates, _ := GatesFor(raw, "gpu-node")
	report := Evaluate(metricsDoc, gates, "gpu-node", true, "")
	rows := rowsOf(report)
	if rows["gpu.pcie_width"]["reason"] != "observed 4 < 16" {
		t.Fatalf("pcie reason %v", rows["gpu.pcie_width"]["reason"])
	}
	if !strings.Contains(pyfmt.Text(rows["gpu.persistence"]["reason"]), "is not truthy") {
		t.Fatalf("persistence reason %v", rows["gpu.persistence"]["reason"])
	}
	if rows["net.mtu_jumbo"]["reason"] != "observed 1280 < 9000" {
		t.Fatalf("mtu reason %v", rows["net.mtu_jumbo"]["reason"])
	}
}

func TestReportThatMeasuredNothingIsUnmeasuredNeverPass(t *testing.T) {
	raw := gatesRaw(t)
	gates, _ := GatesFor(raw, "fabric")
	report := Evaluate(map[string]any{}, gates, "fabric", true, "")
	if pyfmt.ToInt(report.Summary["pass"]) != 0 {
		t.Fatal("pass != 0")
	}
	if pyfmt.ToInt(report.Summary["skip"]) != pyfmt.ToInt(report.Summary["total"]) {
		t.Fatal("skip != total")
	}
	if report.Measured() {
		t.Fatal("measured")
	}
	if report.Verdict() != "unmeasured" {
		t.Fatalf("verdict %s", report.Verdict())
	}
	text := strings.Join(report.Lines(), "\n")
	if !strings.Contains(text, "UNMEASURED") {
		t.Fatal("no UNMEASURED")
	}
	if strings.Contains(text, "PASS") {
		t.Fatal("contains PASS")
	}
}

func TestOneJudgedGateEndsUnmeasured(t *testing.T) {
	raw := gatesRaw(t)
	gates, _ := GatesFor(raw, "fabric")
	empty := Evaluate(map[string]any{}, gates, "fabric", true, "")
	if empty.Measured() {
		t.Fatal("empty measured")
	}
	flat := flatFixture(t)
	vtep, _ := GatesFor(raw, "vtep")
	measured := Evaluate(flat, vtep, "vtep", true, "")
	if !measured.Measured() {
		t.Fatal("not measured")
	}
	v := measured.Verdict()
	if v != "pass" && v != "fail" && v != "warn" {
		t.Fatalf("verdict %s", v)
	}
}

func TestMissingMetricsDocumentNotSubstrateAbsent(t *testing.T) {
	raw := gatesRaw(t)
	gpu, _ := GatesFor(raw, "gpu-node")
	absent := Evaluate(map[string]any{}, gpu, "gpu-node", false, "runner")
	if pyfmt.ToInt(absent.Summary["total"]) <= 0 {
		t.Fatal("total <= 0")
	}
	if pyfmt.ToInt(absent.Summary["skip_not_collected"]) != pyfmt.ToInt(absent.Summary["total"]) {
		t.Fatal("skip_not_collected != total")
	}
	if pyfmt.ToInt(absent.Summary["skip_no_substrate"]) != 0 {
		t.Fatal("skip_no_substrate != 0")
	}
	reasons := map[string]bool{}
	for _, row := range absent.Gates {
		reasons[pyfmt.Text(row["reason"])] = true
	}
	if len(reasons) != 1 || !reasons["no metrics document for runner"] {
		t.Fatalf("reasons %v", reasons)
	}
	if !strings.Contains(absent.UnmeasuredNote(), "no metrics document for runner") {
		t.Fatal("note missing")
	}
	substrate := map[string]any{}
	for _, g := range gpu {
		for _, name := range g.Requires {
			substrate[name] = false
		}
	}
	deployed := Evaluate(map[string]any{"_substrate": substrate}, gpu, "gpu-node", true, "runner")
	if pyfmt.ToInt(deployed.Summary["skip_no_substrate"]) <= 0 {
		t.Fatal("skip_no_substrate <= 0")
	}
	if pyfmt.ToInt(deployed.Summary["skip_not_collected"]) >= pyfmt.ToInt(absent.Summary["skip_not_collected"]) {
		t.Fatal("skip_not_collected not reduced")
	}
	found := false
	for _, row := range deployed.Gates {
		if strings.HasPrefix(pyfmt.Text(row["reason"]), "substrate absent:") {
			found = true
		}
	}
	if !found {
		t.Fatal("no substrate absent reason")
	}
	if strings.Contains(strings.Join(deployed.Lines(), "\n"), "no metrics document") {
		t.Fatal("lines contain no metrics document")
	}
}

func TestPTPGateAnswersAQuestion(t *testing.T) {
	raw := gatesRaw(t)
	all, _ := GatesFor(raw, "fabric")
	var ptp []Gate
	for _, g := range all {
		if g.ID == "ptp.clock_source" {
			ptp = append(ptp, g)
		}
	}
	if len(ptp) != 1 {
		t.Fatalf("ptp gates %d", len(ptp))
	}
	clock := Evaluate(map[string]any{"_substrate": map[string]any{"ptp": true}, "ptp.clock_source_present": true}, ptp, "fabric", true, "")
	if rowsOf(clock)["ptp.clock_source"]["verdict"] != "pass" {
		t.Fatal("clock not pass")
	}
	noSource := Evaluate(map[string]any{"_substrate": map[string]any{"ptp": true}, "ptp.clock_source_present": false}, ptp, "fabric", true, "")
	row := rowsOf(noSource)["ptp.clock_source"]
	if row["verdict"] != "warn" {
		t.Fatalf("verdict %v", row["verdict"])
	}
	if !strings.Contains(pyfmt.Text(row["why"]), "chrony") {
		t.Fatalf("why %v", row["why"])
	}
	unprobed := Evaluate(map[string]any{"_substrate": map[string]any{"ptp": false}}, ptp, "fabric", true, "")
	urow := rowsOf(unprobed)["ptp.clock_source"]
	if urow["verdict"] != "skip" {
		t.Fatalf("verdict %v", urow["verdict"])
	}
	if !strings.Contains(pyfmt.Text(urow["reason"]), "ptp") {
		t.Fatalf("reason %v", urow["reason"])
	}
}

func idSet(gates []Gate) map[string]bool {
	out := map[string]bool{}
	for _, g := range gates {
		out[g.ID] = true
	}
	return out
}

func subset(a, b map[string]bool) bool {
	for k := range a {
		if !b[k] {
			return false
		}
	}
	return true
}

func strictSubset(a, b map[string]bool) bool {
	if len(a) >= len(b) {
		return false
	}
	return subset(a, b)
}

func anyMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func pyfmtBool(v any) bool {
	b, _ := v.(bool)
	return b
}
