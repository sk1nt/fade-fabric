package metrics

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sk1nt/fade-fabric/internal/artifact"
	"github.com/sk1nt/fade-fabric/internal/dpu"
	"github.com/sk1nt/fade-fabric/internal/jsonx"
	"github.com/sk1nt/fade-fabric/internal/overlay"
	"github.com/sk1nt/fade-fabric/internal/pyfmt"
	"github.com/sk1nt/fade-fabric/internal/radix"
	"github.com/sk1nt/fade-fabric/internal/tenancy"
)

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
	wd, _ := os.Getwd()
	return filepath.Join(wd, "..", "..")
}

func factsFixture(t *testing.T) map[string]map[string]any {
	t.Helper()
	doc := loadJSON(t, filepath.Join(repoRoot(t), "tests", "fixtures", "facts", "gpu-node.json"))
	return map[string]map[string]any{"gpu-node-01": doc}
}

func flatFixture(t *testing.T) map[string]any {
	t.Helper()
	facts := factsFixture(t)
	expectations := loadJSON(t, filepath.Join(repoRoot(t), "config", "overlay_expectations.json"))
	nos := map[string]map[string]any{}
	ov := overlay.Build(facts, nos, expectations)
	topo := radix.Build(facts, map[string]map[string]any{}, ov, nil)
	d := dpu.Build(facts)
	ten := tenancy.Build(facts, expectations)
	node := NodeMetrics(facts["gpu-node-01"])
	return Merge(
		node,
		OverlayMetrics(ov),
		TopoMetrics(topo),
		DpuMetrics(d),
		TenancyMetrics(ten),
	)
}

func TestGPUIdentityFromCapture(t *testing.T) {
	flat := flatFixture(t)
	if pyfmt.ToInt(flat["gpu.count"]) != 2 {
		t.Fatalf("gpu.count %v", flat["gpu.count"])
	}
	if flat["gpu.nccl_present"] != true {
		t.Fatalf("nccl_present %v", flat["gpu.nccl_present"])
	}
	if pyfmt.Text(flat["gpu.cuda_dirs"]) == "" {
		t.Fatal("cuda_dirs empty")
	}
	if pyfmt.ToInt(flat["gpu.min_pcie_width"]) != 16 {
		t.Fatalf("min_pcie_width %v", flat["gpu.min_pcie_width"])
	}
	if pyfmt.ToFloat(flat["gpu.temp_max_c"]) <= 0 {
		t.Fatalf("temp_max_c %v", flat["gpu.temp_max_c"])
	}
}

func TestNodeLimitsCoverBothULimitFormats(t *testing.T) {
	flat := flatFixture(t)
	if pyfmt.ToInt(flat["node.memlock_kb"]) != 8192 {
		t.Fatalf("memlock_kb %v", flat["node.memlock_kb"])
	}
	if pyfmt.ToInt(flat["node.nproc"]) <= 0 {
		t.Fatalf("nproc %v", flat["node.nproc"])
	}
	if pyfmt.ToFloat(flat["node.mem_total_gb"]) <= 100 {
		t.Fatalf("mem_total_gb %v", flat["node.mem_total_gb"])
	}
}

func TestSubstrateFlagsComeFromCapture(t *testing.T) {
	facts := factsFixture(t)
	substrate := jsonx.Map(NodeMetrics(facts["gpu-node-01"])["_substrate"])
	if substrate["gpu"] != true {
		t.Fatalf("gpu substrate %v", substrate["gpu"])
	}
	if substrate["rdma"] == true {
		t.Fatal("rdma substrate claimed")
	}
}

func TestNoInventedValues(t *testing.T) {
	flat := flatFixture(t)
	for k, v := range flat {
		switch v.(type) {
		case []any, map[string]any, bool:
			continue
		}
		if v == nil {
			t.Fatalf("nil scalar %s", k)
		}
	}
}

func TestMergeConsolidatesSubstrateFlags(t *testing.T) {
	flat := flatFixture(t)
	substrate := jsonx.Map(flat["_substrate"])
	if substrate["gpu"] != true || substrate["dpu"] != false || substrate["tenancy"] != false {
		t.Fatalf("substrate %v", substrate)
	}
	merged := Merge(
		map[string]any{"a": 1, "_substrate": map[string]any{"gpu": true}},
		map[string]any{"b": 2, "_substrate": map[string]any{"dpu": false}},
	)
	got := jsonx.Map(merged["_substrate"])
	if len(got) != 2 || got["gpu"] != true || got["dpu"] != false {
		t.Fatalf("merged substrate %v", got)
	}
	count := 0
	for k := range merged {
		if k == "_substrate" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("_substrate count %d", count)
	}
}

func TestDPUCountIsNumberOnlyWhenDeployed(t *testing.T) {
	shape := map[string]any{
		"devices": []any{},
		"mode":    map[string]any{"representors": []any{}},
		"offload": map[string]any{"offloaded_flows": 0, "tc_flower": 0},
		"gdr":     map[string]any{},
		"checks":  []any{},
	}
	absent := DpuMetrics(shape)
	if jsonx.Map(absent["_substrate"])["dpu"] != false {
		t.Fatal("dpu substrate true")
	}
	for _, key := range []string{"dpu.switchdev", "dpu.representor_count", "dpu.offloaded_flows", "dpu.tc_flower_rules"} {
		if _, ok := absent[key]; ok {
			t.Fatalf("key %s present", key)
		}
	}
	deployed := DpuMetrics(map[string]any{
		"devices": []any{map[string]any{"family": "bf3", "dpu_capable": true}},
		"mode":    map[string]any{"switchdev": true, "representors": []any{"pf0hpf", "pf1hpf"}},
		"offload": map[string]any{"offloaded_flows": 0, "tc_flower": 0},
		"gdr":     map[string]any{},
		"checks":  []any{},
	})
	if jsonx.Map(deployed["_substrate"])["dpu"] != true {
		t.Fatal("dpu substrate false")
	}
	if pyfmt.ToInt(deployed["dpu.representor_count"]) != 2 {
		t.Fatalf("representor_count %v", deployed["dpu.representor_count"])
	}
	if pyfmt.ToInt(deployed["dpu.offloaded_flows"]) != 0 {
		t.Fatalf("offloaded_flows %v", deployed["dpu.offloaded_flows"])
	}
	if pyfmt.ToInt(deployed["dpu.tc_flower_rules"]) != 0 {
		t.Fatalf("tc_flower_rules %v", deployed["dpu.tc_flower_rules"])
	}
}

func TestOneTargetFabricDoesNotClaimNoVersionSkew(t *testing.T) {
	model := func(names ...string) map[string]any {
		targets := map[string]any{}
		for _, name := range names {
			targets[name] = map[string]any{
				"components": map[string]any{"kernel": map[string]any{"present": true, "version": "6.9.0"}},
			}
		}
		return map[string]any{
			"targets":    targets,
			"components": []any{"kernel"},
			"skew":       []any{},
			"missing":    []any{},
		}
	}
	one := SwMetrics(model("gpu-01"))
	if pyfmt.ToInt(one["sw.targets_reporting"]) != 1 {
		t.Fatalf("reporting %v", one["sw.targets_reporting"])
	}
	if _, ok := one["sw.skew_count"]; ok {
		t.Fatal("skew_count present")
	}
	two := SwMetrics(model("gpu-01", "gpu-02"))
	if pyfmt.ToInt(two["sw.targets_reporting"]) != 2 {
		t.Fatalf("reporting %v", two["sw.targets_reporting"])
	}
	if pyfmt.ToInt(two["sw.skew_count"]) != 0 {
		t.Fatalf("skew_count %v", two["sw.skew_count"])
	}
}

func ptpCapture(data map[string]string) map[string]any {
	sec := map[string]any{"status": "ok", "data": map[string]any{}}
	for k, v := range data {
		sec["data"].(map[string]any)[k] = v
	}
	return map[string]any{"schema": "fade-fabric.facts.v1", "sections": map[string]any{"ptp": sec}}
}

func TestPTPMetricReadsClockCensus(t *testing.T) {
	chrony := NodeMetrics(ptpCapture(map[string]string{
		"chrony_sources": "MS Name-to-time Scope Time-last(s) Stratum Activity Source IP\n" +
			"   M == Master, S == Slave, P == Prefer\n^* 10.0.0.1 2 6 0 0x07",
	}))
	if jsonx.Map(chrony["_substrate"])["ptp"] != true {
		t.Fatal("ptp substrate false")
	}
	if chrony["ptp.clock_source_present"] != true {
		t.Fatal("clock not present")
	}
	headerOnly := NodeMetrics(ptpCapture(map[string]string{
		"chrony_sources": "MS Name-to-time Scope Time-last(s) Stratum Activity Source IP",
	}))
	if headerOnly["ptp.clock_source_present"] != false {
		t.Fatal("header names a clock source")
	}
	daemon := NodeMetrics(ptpCapture(map[string]string{
		"ptp4l_procs": "4242 ptp4l -H -m -s -f /etc/linuxptp/g7.conf",
	}))
	if daemon["ptp.clock_source_present"] != true {
		t.Fatal("daemon clock not present")
	}
	ntp := NodeMetrics(ptpCapture(map[string]string{
		"ntpq_devices": "remote refid st t when poll reach\n* time1.fabric.local 10.0.0.1 2 u 33 64 377",
	}))
	if ntp["ptp.clock_source_present"] != true {
		t.Fatal("ntp clock not present")
	}
	skipped := NodeMetrics(ptpCapture(map[string]string{}))
	if _, ok := skipped["ptp.clock_source_present"]; ok {
		t.Fatal("clock_source_present present")
	}
	if jsonx.Map(skipped["_substrate"])["ptp"] != false {
		t.Fatal("ptp substrate true")
	}
}
