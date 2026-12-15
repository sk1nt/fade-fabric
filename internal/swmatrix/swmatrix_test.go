package swmatrix

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sk1nt/fade-fabric/internal/artifact"
	"github.com/sk1nt/fade-fabric/internal/gates"
	"github.com/sk1nt/fade-fabric/internal/metrics"
)

const header228 = "#define NCCL_MAJOR 2\n#define NCCL_MINOR 28\n#define NCCL_PATCH 7\n"
const header226 = "#define NCCL_MAJOR 2\n#define NCCL_MINOR 26\n#define NCCL_PATCH 2\n"

func facts(sw map[string]string, host, vendor string) map[string]any {
	sections := map[string]any{}
	if sw != nil {
		data := map[string]any{}
		for k, v := range sw {
			data[k] = v
		}
		sections["sw"] = map[string]any{"status": "ok", "data": data, "truncated": false}
	}
	return map[string]any{"host": host, "vendor": vendor, "sections": sections}
}

func gpuSw(ncclHeader, firmware, driver string) map[string]string {
	return map[string]string{
		"kernel":            "7.0.0-43-realtime",
		"os_release":        `PRETTY_NAME="Ubuntu 26.04.1 LTS"`,
		"gpu_driver":        driver,
		"cuda":              "{\n  \"cuda\": {\n    \"version\": \"13.5\"\n  }\n}\n",
		"rocm":              "",
		"nccl_lib":          "libnccl.so.2 (libc6,x86-64) => /usr/lib/x86_64-linux-gnu/libnccl.so.2\n",
		"nccl_header":       ncclHeader,
		"nccl_tests":        "/usr/local/nccl-tests/build/all_reduce_perf\n",
		"mpi":               "mpirun (Open MPI) 5.0.10\n",
		"ofed":              "",
		"nic_firmware":      "driver: mlx5_core\nfirmware-version: " + firmware + "\n",
		"peermem":           "nvidia_peermem 16384 0 -\nversion: 570.172.08\n",
		"fabric_manager":    "",
		"imex":              "",
		"container_runtime": "Docker version 29.1.3, build 29.1.3-0ubuntu4.1\n",
		"gds":               "",
		"linuxptp":          "4.2\n",
		"python_torch":      "",
	}
}

func loadGatesRaw(t *testing.T) map[string]any {
	t.Helper()
	wd, _ := os.Getwd()
	raw, err := os.ReadFile(filepath.Join(wd, "..", "..", "config", "gates.json"))
	if err != nil {
		t.Fatal(err)
	}
	v, err := artifact.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	doc, _ := normalizeS(v).(map[string]any)
	return doc
}

func normalizeS(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			t[k] = normalizeS(val)
		}
		return t
	case []any:
		for i, val := range t {
			t[i] = normalizeS(val)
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

func tMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func tList(v any) []any {
	l, _ := v.([]any)
	return l
}

func maps(v any) []map[string]any {
	l, _ := v.([]map[string]any)
	return l
}

func tStr(v any) string {
	s, _ := v.(string)
	return s
}

func tBool(v any) bool {
	b, _ := v.(bool)
	return b
}

func tInt(v any) int {
	switch t := v.(type) {
	case int:
		return t
	case float64:
		return int(t)
	default:
		return 0
	}
}

func tFloat(v any) float64 {
	switch t := v.(type) {
	case int:
		return float64(t)
	case float64:
		return t
	default:
		return 0
	}
}

func strSet(v any) map[string]bool {
	out := map[string]bool{}
	for _, item := range tList(v) {
		out[tStr(item)] = true
	}
	return out
}

func TestTwoVersionsOfCollectiveLibraryAreSkew(t *testing.T) {
	model := Build(map[string]map[string]any{
		"gpu-01": facts(gpuSw(header228, "32.42.1000", "570.172.08"), "10.0.0.11", ""),
		"gpu-02": facts(gpuSw(header226, "32.42.1000", "570.172.08"), "10.0.0.12", ""),
	}, nil)
	if tBool(model["uniform"]) != false {
		t.Fatal("uniform")
	}
	skew := map[string]map[string]any{}
	for _, row := range maps(model["skew"]) {
		skew[tStr(row["component"])] = tMap(row["versions"])
	}
	if len(skew) != 1 {
		t.Fatalf("skew %v", skew)
	}
	if _, ok := skew["nccl"]; !ok {
		t.Fatalf("no nccl skew %v", skew)
	}
	if got := strSet(skew["nccl"]["2.28.7"]); len(got) != 1 || !got["gpu-01"] {
		t.Fatalf("2.28.7 %v", skew["nccl"]["2.28.7"])
	}
	if got := strSet(skew["nccl"]["2.26.2"]); len(got) != 1 || !got["gpu-02"] {
		t.Fatalf("2.26.2 %v", skew["nccl"]["2.26.2"])
	}
	sw := metrics.SwMetrics(model)
	if tInt(sw["sw.skew_count"]) != 1 {
		t.Fatalf("skew_count %v", sw["sw.skew_count"])
	}
	if tInt(sw["sw.nccl_version_count"]) != 2 {
		t.Fatalf("nccl_version_count %v", sw["sw.nccl_version_count"])
	}
	var library map[string]any
	for _, row := range maps(model["checks"]) {
		if tStr(row["id"]) == "sw.collective_library" {
			library = row
		}
	}
	if library == nil || tStr(library["verdict"]) != "fail" {
		t.Fatalf("library %v", library)
	}
	detail := tStr(library["detail"])
	if !strings.Contains(detail, "2.28.7") || !strings.Contains(detail, "2.26.2") {
		t.Fatalf("detail %v", detail)
	}
}

func TestPresentOnOneAbsentOnAnotherIsSkew(t *testing.T) {
	model := Build(map[string]map[string]any{
		"gpu-01": facts(gpuSw(header228, "32.42.1000", "570.172.08"), "10.0.0.11", ""),
		"gpu-02": facts(gpuSw(header228, "", "570.172.08"), "10.0.0.12", ""),
	}, nil)
	skew := map[string]map[string]any{}
	for _, row := range maps(model["skew"]) {
		skew[tStr(row["component"])] = tMap(row["versions"])
	}
	fw := skew["nic_firmware"]
	if got := strSet(fw["32.42.1000"]); len(got) != 1 || !got["gpu-01"] {
		t.Fatalf("fw present %v", fw["32.42.1000"])
	}
	if got := strSet(fw["absent"]); len(got) != 1 || !got["gpu-02"] {
		t.Fatalf("fw absent %v", fw["absent"])
	}
	if tInt(metrics.SwMetrics(model)["sw.skew_count"]) != 1 {
		t.Fatal("skew_count")
	}
}

func TestComponentNobodyReportedIsMissingNotSkew(t *testing.T) {
	model := Build(map[string]map[string]any{
		"gpu-01": facts(gpuSw(header228, "32.42.1000", "570.172.08"), "10.0.0.11", ""),
		"gpu-02": facts(gpuSw(header228, "32.42.1000", "570.172.08"), "10.0.0.12", ""),
	}, nil)
	missing := map[string]bool{}
	for _, row := range maps(model["missing"]) {
		missing[tStr(row["component"])] = true
	}
	for _, c := range []string{"ofed", "fabric_manager", "rocm"} {
		if !missing[c] {
			t.Fatalf("missing %s", c)
		}
	}
	skewComponents := map[string]bool{}
	for _, row := range maps(model["skew"]) {
		skewComponents[tStr(row["component"])] = true
	}
	for c := range missing {
		if skewComponents[c] {
			t.Fatalf("%s both missing and skew", c)
		}
	}
	if tInt(metrics.SwMetrics(model)["sw.missing_count"]) != len(maps(model["missing"])) {
		t.Fatal("missing_count")
	}
}

func TestUniformFabricIsUniform(t *testing.T) {
	model := Build(map[string]map[string]any{
		"gpu-01": facts(gpuSw(header228, "32.42.1000", "570.172.08"), "10.0.0.11", ""),
		"gpu-02": facts(gpuSw(header228, "32.42.1000", "570.172.08"), "10.0.0.12", ""),
	}, nil)
	if tBool(model["uniform"]) != true {
		t.Fatal("not uniform")
	}
	if len(maps(model["skew"])) != 0 {
		t.Fatal("skew present")
	}
	for _, row := range maps(model["checks"]) {
		v := tStr(row["verdict"])
		if v != "pass" && v != "skip" {
			t.Fatalf("check verdict %s", v)
		}
	}
}

func TestBoxWithNoSWSectionAssertsNothing(t *testing.T) {
	model := Build(map[string]map[string]any{"gpu-01": facts(nil, "10.0.0.11", "")}, nil)
	values := metrics.SwMetrics(model)
	if tBool(tMap(values["_substrate"])["sw"]) != false {
		t.Fatal("sw substrate")
	}
	if values["sw.nccl_present"] != false {
		t.Fatal("nccl present")
	}
	if tInt(values["sw.component_count"]) != 0 {
		t.Fatal("component_count")
	}
	verdicts := map[string]bool{}
	for _, row := range maps(model["checks"]) {
		verdicts[tStr(row["verdict"])] = true
	}
	if len(verdicts) != 1 || !verdicts["skip"] {
		t.Fatalf("verdicts %v", verdicts)
	}
	if !strings.Contains(Summarize(model), "not collected") {
		t.Fatal("summary")
	}
	gatesRaw := loadGatesRaw(t)
	swGates, _ := gates.GatesFor(gatesRaw, "gpu-node")
	var filtered []gates.Gate
	for _, g := range swGates {
		if strings.HasPrefix(g.ID, "sw.") {
			filtered = append(filtered, g)
		}
	}
	report := gates.Evaluate(values, filtered, "gpu-node", true, "")
	for _, row := range report.Gates {
		if row["verdict"] != "skip" {
			t.Fatalf("verdict %v", row["verdict"])
		}
	}
	_ = maps
}

func TestNcclVersionPrefersHeader(t *testing.T) {
	version, source := NcclVersion(header228, "libnccl.so.2 (libc6,x86-64) => /usr/lib/libnccl.so.2\n")
	if version != "2.28.7" || !strings.Contains(source, "nccl.h") {
		t.Fatalf("version %q source %q", version, source)
	}
	version, source = NcclVersion("", "librccl.so.1 (libc6,x86-64) => /opt/rocm/lib/librccl.so.1\n")
	if version != "1.x-soname" || !strings.Contains(source, "librccl") {
		t.Fatalf("version %q source %q", version, source)
	}
	version, source = NcclVersion("", "")
	if version != "" || source != "not read" {
		t.Fatalf("version %q source %q", version, source)
	}
}

func TestTestBinaryOnDiskIsNotAVersion(t *testing.T) {
	section := map[string]any{}
	for k, v := range gpuSw(header228, "32.42.1000", "570.172.08") {
		section[k] = v
	}
	rows := tMap(ComponentRows(section))
	tests := tMap(rows["nccl_tests"])
	if tBool(tests["present"]) != true {
		t.Fatal("nccl_tests not present")
	}
	if tests["version"] != nil {
		t.Fatalf("nccl_tests version %v", tests["version"])
	}
	if tStr(tMap(rows["nccl"])["version"]) != "2.28.7" {
		t.Fatalf("nccl %v", rows["nccl"])
	}
	if tStr(tMap(rows["mpi"])["version"]) != "5.0.10" {
		t.Fatalf("mpi %v", rows["mpi"])
	}
	if tStr(tMap(rows["cuda"])["version"]) != "13.5" {
		t.Fatalf("cuda %v", rows["cuda"])
	}
	if tStr(tMap(rows["nic_firmware"])["version"]) != "32.42.1000" {
		t.Fatalf("nic_firmware %v", rows["nic_firmware"])
	}
	if tStr(tMap(rows["container_runtime"])["version"]) != "29.1.3" {
		t.Fatalf("container %v", rows["container_runtime"])
	}
}

func TestSwitchNosUniformitySkipsWithoutSwitches(t *testing.T) {
	model := Build(map[string]map[string]any{"gpu-01": facts(gpuSw(header228, "32.42.1000", "570.172.08"), "10.0.0.11", "")}, nil)
	var nosCheck map[string]any
	for _, row := range maps(model["checks"]) {
		if tStr(row["id"]) == "sw.nos_uniform" {
			nosCheck = row
		}
	}
	if nosCheck == nil || tStr(nosCheck["verdict"]) != "skip" {
		t.Fatalf("nos check %v", nosCheck)
	}
	twoSwitches := map[string]map[string]any{
		"leaf-1": facts(nil, "10.0.0.1", "eos"),
		"leaf-2": facts(nil, "10.0.0.2", "eos"),
	}
	nos := map[string]map[string]any{
		"leaf-1": map[string]any{"commands": map[string]any{"version.show": map[string]any{"text": "Arista Networks EOS version 4.32.2F\n"}}},
		"leaf-2": map[string]any{"commands": map[string]any{"version.show": map[string]any{"text": "Arista Networks EOS version 4.34.0F\n"}}},
	}
	model = Build(twoSwitches, nos)
	if tInt(metrics.SwMetrics(model)["sw.nos_version_count"]) != 2 {
		t.Fatal("nos_version_count")
	}
	for _, row := range maps(model["checks"]) {
		if tStr(row["id"]) == "sw.nos_uniform" {
			nosCheck = row
		}
	}
	if tStr(nosCheck["verdict"]) != "fail" {
		t.Fatalf("nos verdict %v", nosCheck["verdict"])
	}
	if NosVersion(nos["leaf-1"]) != "4.32.2F" {
		t.Fatalf("nos_version %q", NosVersion(nos["leaf-1"]))
	}
	if NosVersion(map[string]any{"commands": map[string]any{}}) != "" {
		t.Fatal("nos_version empty")
	}
}

func TestBenchMetricsReadV2AndKeepV1(t *testing.T) {
	v2 := map[string]any{
		"schema": "fade-fabric.bench.v2",
		"status": "ok",
		"rows": []any{
			map[string]any{"op": "all_reduce", "size_bytes": 1073741824, "time_us": 4000.0, "busbw_gbps": 480.0},
			map[string]any{"op": "alltoall", "size_bytes": 1073741824, "time_us": 9000.0, "busbw_gbps": 210.0},
		},
		"peak": []any{
			map[string]any{"op": "all_reduce", "size_bytes": 1073741824, "busbw_gbps": 480.0},
			map[string]any{"op": "alltoall", "size_bytes": 1073741824, "busbw_gbps": 210.0},
		},
		"coverage": map[string]any{
			"ops_requested": []any{"all_reduce", "alltoall"},
			"ops_measured":  []any{"all_reduce", "alltoall"},
			"ops_skipped":   []any{map[string]any{"op": "gather", "reason": "binary absent"}},
		},
		"matrix": []any{map[string]any{"op": "all_reduce", "algo": "Ring", "proto": "LL128", "size_bytes": 1073741824, "busbw_gbps": 480.0}},
	}
	values := metrics.BenchMetrics(v2)
	if tInt(values["bench.ops_measured"]) != 2 {
		t.Fatalf("ops_measured %v", values["bench.ops_measured"])
	}
	if tInt(values["bench.ops_skipped"]) != 1 {
		t.Fatalf("ops_skipped %v", values["bench.ops_skipped"])
	}
	if tInt(values["bench.rows_measured"]) != 2 {
		t.Fatalf("rows_measured %v", values["bench.rows_measured"])
	}
	if tFloat(values["bench.allreduce_busbw_gbps"]) != 480.0 {
		t.Fatalf("allreduce %v", values["bench.allreduce_busbw_gbps"])
	}
	if tFloat(values["bench.min_busbw_gbps"]) != 210.0 || tFloat(values["bench.max_busbw_gbps"]) != 480.0 {
		t.Fatalf("min/max %v %v", values["bench.min_busbw_gbps"], values["bench.max_busbw_gbps"])
	}
	if tInt(values["bench.matrix_combos"]) != 1 {
		t.Fatalf("matrix %v", values["bench.matrix_combos"])
	}
	v1 := map[string]any{
		"schema":      "fade-fabric.bench.v1",
		"status":      "ok",
		"collectives": []any{map[string]any{"op": "allreduce", "busbw_gbps": 48.0, "algbw_latency_us": 120.0}},
	}
	legacy := metrics.BenchMetrics(v1)
	if tFloat(legacy["bench.min_busbw_gbps"]) != 48.0 {
		t.Fatalf("legacy min %v", legacy["bench.min_busbw_gbps"])
	}
	if _, ok := legacy["bench.ops_measured"]; ok {
		t.Fatal("legacy ops_measured")
	}
}

func TestShippedGatesNameMetricsThatExist(t *testing.T) {
	gatesRaw := loadGatesRaw(t)
	rows := map[string]map[string]any{}
	for _, g := range tList(gatesRaw["gates"]) {
		gm := tMap(g)
		rows[tStr(gm["id"])] = gm
	}
	emitted := map[string]bool{}
	for k := range metrics.SwMetrics(Build(map[string]map[string]any{
		"gpu-01": facts(gpuSw(header228, "32.42.1000", "570.172.08"), "10.0.0.11", ""),
		"gpu-02": facts(gpuSw(header228, "32.42.1000", "570.172.08"), "10.0.0.12", ""),
	}, nil)) {
		emitted[k] = true
	}
	profiles := tMap(gatesRaw["profiles"])
	gpuNode := strSet(profiles["gpu-node"])
	for _, gateID := range []string{"sw.collective_library", "sw.driver_present", "sw.no_version_skew", "sw.skew_measurable", "sw.components_collected"} {
		row, ok := rows[gateID]
		if !ok {
			t.Fatalf("%s not defined", gateID)
		}
		if !gpuNode[gateID] {
			t.Fatalf("%s in no profile", gateID)
		}
		metric := tStr(row["metric"])
		if !emitted[metric] {
			t.Fatalf("%s gates %s never emitted", gateID, metric)
		}
		if !strSet(row["requires"])["sw"] {
			t.Fatalf("%s not substrate-gated", gateID)
		}
	}
	for _, gateID := range []string{"bench.ops_measured", "bench.allreduce_busbw"} {
		row, ok := rows[gateID]
		if !ok || !gpuNode[gateID] {
			t.Fatalf("%s", gateID)
		}
		parts := strings.Split(tStr(row["metric"]), ".")
		if len(parts) != 2 || parts[0] != "bench" {
			t.Fatalf("%s metric %v", gateID, row["metric"])
		}
	}
}

func TestNewGatesEvaluateWithRealNumbers(t *testing.T) {
	gatesRaw := loadGatesRaw(t)
	for _, op := range []string{"min", "max", "truthy"} {
		selected, _ := gates.GatesFor(gatesRaw, "gpu-node")
		var filtered []gates.Gate
		for _, g := range selected {
			if g.Op == op {
				filtered = append(filtered, g)
			}
		}
		if len(filtered) == 0 {
			t.Fatalf("no gpu-node gate uses op %s", op)
		}
		metricsRow := map[string]any{}
		for _, g := range filtered {
			metricsRow[g.Metric] = 5
		}
		metricsRow["_substrate"] = map[string]any{
			"sw": true, "ptp": true, "gpu": true, "tenancy": true,
			"overlay": true, "dpu": true, "nos": true,
		}
		report := gates.Evaluate(metricsRow, filtered, "gpu-node", true, "")
		for _, row := range report.Gates {
			v := tStr(row["verdict"])
			if v != "pass" && v != "fail" && v != "warn" {
				t.Fatalf("op %s verdict %s", op, v)
			}
		}
	}
}

func TestSkewGateNamesTargetsTheNumberSpans(t *testing.T) {
	gatesRaw := loadGatesRaw(t)
	rows := map[string]map[string]any{}
	for _, g := range tList(gatesRaw["gates"]) {
		gm := tMap(g)
		rows[tStr(gm["id"])] = gm
	}
	if tStr(rows["sw.skew_measurable"]["metric"]) != "sw.targets_reporting" {
		t.Fatal("skew_measurable metric")
	}
	requires := strSet(rows["sw.skew_measurable"]["requires"])
	if len(requires) != 1 || !requires["sw"] {
		t.Fatalf("skew_measurable requires %v", requires)
	}
	if !strSet(rows["sw.no_version_skew"]["context"])["sw.targets_reporting"] {
		t.Fatal("no_version_skew context")
	}
	if requires := strSet(rows["ptp.clock_source"]["requires"]); len(requires) != 1 || !requires["ptp"] {
		t.Fatalf("ptp requires %v", requires)
	}
}

func TestGateWhoseOpNeedsNoThresholdOmitsValue(t *testing.T) {
	raw := loadGatesRaw(t)
	comment := strings.Join(textListS(raw["comment"]), "\n")
	if !strings.Contains(comment, "omit `value`") {
		t.Fatal("comment")
	}
	found := false
	for _, g := range tList(raw["gates"]) {
		gm := tMap(g)
		op := tStr(gm["op"])
		if op == "truthy" || op == "falsy" {
			found = true
			if _, ok := gm["value"]; ok {
				t.Fatalf("%s has value", tStr(gm["id"]))
			}
		}
	}
	if !found {
		t.Fatal("no truthy/falsy gates")
	}
}

func textListS(v any) []string {
	var out []string
	for _, item := range tList(v) {
		out = append(out, tStr(item))
	}
	return out
}
