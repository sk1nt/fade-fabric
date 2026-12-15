package radix

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sk1nt/fade-fabric/internal/artifact"
)

func loadFixtureFacts(t *testing.T) map[string]map[string]any {
	t.Helper()
	wd, _ := os.Getwd()
	root := filepath.Join(wd, "..", "..")
	raw, err := os.ReadFile(filepath.Join(root, "tests", "fixtures", "facts", "gpu-node.json"))
	if err != nil {
		t.Fatal(err)
	}
	v, err := artifact.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	doc, _ := normalizeR(v).(map[string]any)
	return map[string]map[string]any{"gpu-node-01": doc}
}

func normalizeR(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			t[k] = normalizeR(val)
		}
		return t
	case []any:
		for i, val := range t {
			t[i] = normalizeR(val)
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

func tList(v any) []any {
	l, _ := v.([]any)
	return l
}

func tMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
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

func tStr(v any) string {
	s, _ := v.(string)
	return s
}

func tBool(v any) bool {
	b, _ := v.(bool)
	return b
}

func strList(v any) []string {
	out := []string{}
	for _, item := range tList(v) {
		out = append(out, tStr(item))
	}
	return out
}

const lspciNoDomain = "0000:00:1c.0 PCI bridge [0604]: Intel Corporation RST PCIe [8086:a7ab]\n" +
	"11:00.0 VGA compatible controller [0300]: NVIDIA Corporation GB202 [GeForce RTX 5090] [10de:2b85] (rev a1)\n" +
	"e1:00.0 VGA compatible controller [0300]: NVIDIA Corporation GB202 [GeForce RTX 5090] [10de:2b85] (rev a1)\n" +
	"a9:00.0 Non-Volatile memory controller [0108]: Samsung Electronics Co Ltd NVMe SSD [144d:a810]\n"

const widthsGen3X8 = "0000:41:00.0 speed=8.0 GT/s PCIe width=x8 numa=0 cpulist=0-15 " +
	"maxspeed=8.0 GT/s PCIe maxwidth=x8 driver=nvidia\n" +
	"0000:81:00.0 speed=8.0 GT/s PCIe width=x16 numa=1 cpulist=16-31 " +
	"maxspeed=16.0 GT/s PCIe maxwidth=x16 driver=nvidia\n"

func anyData(m map[string]string) map[string]any {
	out := map[string]any{}
	for k, v := range m {
		out[k] = v
	}
	return out
}

func factsPCI(pci map[string]string) map[string]any {
	return map[string]any{"sections": map[string]any{
		"pci": map[string]any{"status": "ok", "data": anyData(pci)},
		"gpu": map[string]any{"status": "ok", "data": map[string]any{}},
	}}
}

func TestDomainlessLSPCIStillGroupsBySegment(t *testing.T) {
	node := NodeRadix(factsPCI(map[string]string{"lspci_nn": lspciNoDomain, "pcie_width_speed": ""}))
	if tInt(node["gpu_count"]) != 2 {
		t.Fatalf("gpu_count %v", node["gpu_count"])
	}
	bdfs := strList(node["gpu_bdfs"])
	if len(bdfs) != 2 || bdfs[0] != "0000:11:00.0" || bdfs[1] != "0000:e1:00.0" {
		t.Fatalf("gpu_bdfs %v", bdfs)
	}
	if tInt(node["max_gpus_per_root_complex"]) != 2 {
		t.Fatalf("max_per_root %v", node["max_gpus_per_root_complex"])
	}
}

func TestLinkRateBecomesAGeneration(t *testing.T) {
	pci := "0000:41:00.0 VGA compatible controller [0300]: NVIDIA Corporation GB202 [GeForce RTX 5090] [10de:2b85] (rev a1)\n" +
		"0000:81:00.0 VGA compatible controller [0300]: NVIDIA Corporation GB202 [GeForce RTX 5090] [10de:2b85] (rev a1)\n"
	node := NodeRadix(factsPCI(map[string]string{"lspci_nn": pci, "pcie_width_speed": widthsGen3X8}))
	if tInt(node["gpu_count"]) != 2 {
		t.Fatalf("gpu_count %v", node["gpu_count"])
	}
	if tInt(node["min_pcie_gen"]) != 3 {
		t.Fatalf("min_pcie_gen %v", node["min_pcie_gen"])
	}
	if tInt(node["min_pcie_width"]) != 8 {
		t.Fatalf("min_pcie_width %v", node["min_pcie_width"])
	}
	if tInt(node["max_pcie_width"]) != 16 {
		t.Fatalf("max_pcie_width %v", node["max_pcie_width"])
	}
}

func TestNoPCIeFloorWithoutGPUBDFs(t *testing.T) {
	node := NodeRadix(factsPCI(map[string]string{"lspci_nn": "", "pcie_width_speed": widthsGen3X8}))
	if tInt(node["gpu_count"]) != 0 {
		t.Fatalf("gpu_count %v", node["gpu_count"])
	}
	if tInt(node["min_pcie_gen"]) != 0 || tInt(node["min_pcie_width"]) != 0 {
		t.Fatalf("floors %v %v", node["min_pcie_gen"], node["min_pcie_width"])
	}
}

func TestGenOfFormsAndUnknowns(t *testing.T) {
	cases := []struct {
		in   string
		want int
	}{
		{"32.0 GT/s", 5}, {"32.0", 5}, {"Gen5", 5}, {"8.0 GT/s", 3}, {"2.5 GT/s", 1},
	}
	for _, c := range cases {
		g, ok := genOf(c.in)
		if !ok || g != c.want {
			t.Fatalf("genOf(%s) = %d,%v want %d", c.in, g, ok, c.want)
		}
	}
	for _, unknown := range []string{"unknown", "100.0 GT/s"} {
		if _, ok := genOf(unknown); ok {
			t.Fatalf("genOf(%s) should be unknown", unknown)
		}
	}
	if minGen([]string{"", "", "32.0 GT/s"}) != 5 {
		t.Fatalf("minGen %d", minGen([]string{"", "", "32.0 GT/s"}))
	}
}

func TestFixtureNodeReportsRealTopology(t *testing.T) {
	facts := loadFixtureFacts(t)
	node := NodeRadix(facts["gpu-node-01"])
	if tInt(node["gpu_count"]) != 2 {
		t.Fatalf("gpu_count %v", node["gpu_count"])
	}
	if tInt(node["min_pcie_width"]) != 16 {
		t.Fatalf("min_pcie_width %v", node["min_pcie_width"])
	}
	if tInt(node["min_pcie_gen"]) != 5 {
		t.Fatalf("min_pcie_gen %v", node["min_pcie_gen"])
	}
}

const mi300xMesh = "============================  Topology for card: 0  ============================\n" +
	"        GPU0  GPU1  GPU2  GPU3  GPU4  GPU5  GPU6  GPU7  CPU Affinity    NUMA Affinity\n" +
	"GPU0     X      XGMI    XGMI    XGMI    XGMI    XGMI    XGMI    XGMI    0-95          0\n" +
	"GPU1    XGMI     X      XGMI    XGMI    XGMI    XGMI    XGMI    XGMI    0-95          0\n" +
	"GPU2    XGMI    XGMI     X      XGMI    XGMI    XGMI    XGMI    XGMI    0-95          0\n" +
	"GPU3    XGMI    XGMI    XGMI     X      XGMI    XGMI    XGMI    XGMI    0-95          0\n" +
	"GPU4    XGMI    XGMI    XGMI    XGMI     X      XGMI    XGMI    XGMI    0-95          0\n" +
	"GPU5    XGMI    XGMI    XGMI    XGMI    XGMI     X      XGMI    XGMI    0-95          0\n" +
	"GPU6    XGMI    XGMI    XGMI    XGMI    XGMI    XGMI     X      XGMI    0-95          0\n" +
	"GPU7    XGMI    XGMI    XGMI    XGMI    XGMI    XGMI    XGMI     X      0-95          0\n" +
	"\nLegend:\n  X    = Self\n  SYS  = Connection traversing PCIe\n  XGMI = Connection traversing one or more Infinity Fabric GMI links\n  PXMP = Connection traversing through the PCIe switch mesh\n"

const mi300xOneLinkDown = "============================  Topology for card: 0  ============================\n" +
	"        GPU0  GPU1  GPU2  GPU3  GPU4  GPU5  GPU6  GPU7  CPU Affinity    NUMA Affinity\n" +
	"GPU0     X      XGMI    XGMI    XGMI    XGMI    XGMI    XGMI    PXMP    0-95          0\n" +
	"GPU1    XGMI     X      XGMI    XGMI    XGMI    XGMI    XGMI    XGMI    0-95          0\n" +
	"GPU2    XGMI    XGMI     X      XGMI    XGMI    XGMI    XGMI    XGMI    0-95          0\n" +
	"GPU3    XGMI    XGMI    XGMI     X      XGMI    XGMI    XGMI    XGMI    0-95          0\n" +
	"GPU4    XGMI    XGMI    XGMI    XGMI     X      XGMI    XGMI    XGMI    0-95          0\n" +
	"GPU5    XGMI    XGMI    XGMI    XGMI    XGMI     X      XGMI    XGMI    0-95          0\n" +
	"GPU6    XGMI    XGMI    XGMI    XGMI    XGMI    XGMI     X      XGMI    0-95          0\n" +
	"GPU7    PXMP    XGMI    XGMI    XGMI    XGMI    XGMI    XGMI     X      0-95          0\n"

func eightWireTopo() string {
	header := "GPU0\tGPU1\tGPU2\tGPU3\tGPU4\tGPU5\tGPU6\tGPU7\tNIC1\tNIC2\tNIC3\tNIC4\tNIC5\tNIC6\tNIC7\tNIC8\tCPU Affinity\tNUMA Affinity\tGPU NUMA ID\n"
	body := ""
	for g := 0; g < 8; g++ {
		row := "GPU" + itoa(g) + "\t"
		for p := 0; p < 8; p++ {
			if g == p {
				row += "X"
			} else {
				row += "NV18"
			}
			row += "\t"
		}
		for n := 1; n <= 8; n++ {
			if n == g+1 {
				row += "PIX"
			} else {
				row += "PHB"
			}
			row += "\t"
		}
		row += "0-87\t0\t" + itoa(g) + "\n"
		body += row
	}
	return header + body
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	digits := ""
	for n > 0 {
		digits = string(rune('0'+n%10)) + digits
		n /= 10
	}
	return digits
}

func node(pci string, gpu, rdma map[string]string) map[string]any {
	gpuData := map[string]any{}
	for k, v := range gpu {
		gpuData[k] = v
	}
	rdmaData := map[string]any{}
	for k, v := range rdma {
		rdmaData[k] = v
	}
	sections := map[string]any{
		"pci":  map[string]any{"status": "ok", "data": map[string]any{"lspci_nn": pci, "pcie_width_speed": ""}},
		"gpu":  map[string]any{"status": "ok", "data": gpuData},
		"rdma": map[string]any{"status": "ok", "data": rdmaData},
	}
	return NodeRadix(map[string]any{"sections": sections})
}

func TestAMDMeshIsReadAsFullFabric(t *testing.T) {
	n := node("", map[string]string{"rocm_smi_showproductname": "AMD Instinct MI300X\n", "rocm_smi_showtopo": mi300xMesh}, nil)
	if tStr(n["vendor"]) != "amd" {
		t.Fatalf("vendor %v", n["vendor"])
	}
	xgmi := tMap(n["xgmi"])
	if tInt(xgmi["gpus"]) != 8 {
		t.Fatalf("xgmi gpus %v", xgmi["gpus"])
	}
	if tInt(xgmi["min_fanout"]) != 7 {
		t.Fatalf("xgmi min_fanout %v", xgmi["min_fanout"])
	}
	if tBool(xgmi["full_mesh"]) != true {
		t.Fatal("xgmi not full mesh")
	}
	nvlink := tMap(n["nvlink"])
	if tInt(nvlink["gpus"]) != 0 || tInt(nvlink["min_fanout"]) != 0 || tBool(nvlink["full_mesh"]) != false {
		t.Fatalf("nvlink %v", nvlink)
	}
}

func TestOneMissingXGMITLinkBreaksMesh(t *testing.T) {
	n := node("", map[string]string{"rocm_smi_showproductname": "AMD Instinct MI300X\n", "rocm_smi_showtopo": mi300xOneLinkDown}, nil)
	xgmi := tMap(n["xgmi"])
	if tInt(xgmi["gpus"]) != 8 {
		t.Fatalf("gpus %v", xgmi["gpus"])
	}
	if tInt(xgmi["min_fanout"]) != 6 {
		t.Fatalf("min_fanout %v", xgmi["min_fanout"])
	}
	if tBool(xgmi["full_mesh"]) != false {
		t.Fatal("full mesh")
	}
}

func TestEightWireNodeRecognisedAndRailsCounted(t *testing.T) {
	n := node("", map[string]string{
		"nvidia_smi_L":      "GPU 0: NVIDIA H100\nGPU 0: NVIDIA H100\nGPU 0: NVIDIA H100\nGPU 0: NVIDIA H100\nGPU 0: NVIDIA H100\nGPU 0: NVIDIA H100\nGPU 0: NVIDIA H100\nGPU 0: NVIDIA H100\n",
		"nvidia_smi_topo_m": eightWireTopo(),
	}, map[string]string{"sysfs_infiniband": "mlx5_0 port 1: 400 Gbps\nmlx5_7 port 1: 400 Gbps\n"})
	rails := tMap(n["rails"])
	if tStr(rails["status"]) != "ok" {
		t.Fatalf("status %v", rails["status"])
	}
	if tInt(rails["gpus"]) != 8 || tInt(rails["rails"]) != 8 {
		t.Fatalf("gpus/rails %v %v", rails["gpus"], rails["rails"])
	}
	if tBool(rails["standard_eight_wire"]) != true {
		t.Fatal("not standard eight wire")
	}
	if tBool(rails["every_gpu_has_local_nic"]) != true {
		t.Fatal("no local nic")
	}
	local, _ := rails["local_nic_per_gpu"].(map[string][]string)
	got := local["GPU3"]
	if len(got) != 1 || got[0] != "NIC4" {
		t.Fatalf("GPU3 local nics %v", got)
	}
	if tFloat(rails["rail_speed_gbps"]) != 400.0 {
		t.Fatalf("rail_speed %v", rails["rail_speed_gbps"])
	}
	if tFloat(rails["aggregate_node_gbps"]) != 3200.0 {
		t.Fatalf("aggregate %v", rails["aggregate_node_gbps"])
	}
}

func TestEightWiresToOneCPUNotEightWireNode(t *testing.T) {
	broken := ""
	for _, line := range splitLines(eightWireTopo()) {
		if hasPrefix(line, "GPU5") {
			line = replaceAll(line, "PIX", "PHB")
		}
		if broken != "" {
			broken += "\n"
		}
		broken += line
	}
	rails := tMap(node("", map[string]string{"nvidia_smi_topo_m": broken}, nil)["rails"])
	if tInt(rails["rails"]) != 8 {
		t.Fatalf("rails %v", rails["rails"])
	}
	if tBool(rails["every_gpu_has_local_nic"]) != false {
		t.Fatal("local nic")
	}
	if tBool(rails["standard_eight_wire"]) != false {
		t.Fatal("standard eight wire")
	}
}

func TestRailModelSkipWhenNoNICColumn(t *testing.T) {
	rails := tMap(node("", map[string]string{"nvidia_smi_topo_m": "GPU0\tGPU1\nGPU0\tX\tNV4\nGPU1\tNV4\tX\n"}, nil)["rails"])
	if tStr(rails["status"]) != "skip" {
		t.Fatalf("status %v", rails["status"])
	}
	if tStr(rails["reason"]) == "" {
		t.Fatal("no reason")
	}
}

func TestTierCapacityMatchesRadixArithmetic(t *testing.T) {
	rungs := []int{32, 64, 128, 144, 256}
	want := [][2]int{{512, 4096}, {2048, 32768}, {8192, 262144}, {10368, 373248}, {32768, 2097152}}
	for i, r := range rungs {
		if TierCapacity(r, 2) != want[i][0] || TierCapacity(r, 3) != want[i][1] {
			t.Fatalf("tier_capacity(%d) = %d,%d", r, TierCapacity(r, 2), TierCapacity(r, 3))
		}
	}
	if TierCapacity(0, 2) != 0 {
		t.Fatal("tier_capacity(0,2)")
	}
}

func TestClosPlanPicksTwoTiersWhenTargetFits(t *testing.T) {
	plan := ClosPlan(map[string]any{"target_nodes": 256, "leaf_radix": 64, "spine_radix": 64}, 0)
	if tStr(plan["status"]) != "ok" {
		t.Fatalf("status %v", plan["status"])
	}
	if tInt(plan["tiers_needed"]) != 2 {
		t.Fatalf("tiers %v", plan["tiers_needed"])
	}
	if tBool(plan["super_spine_needed"]) != false {
		t.Fatal("super spine")
	}
	if tInt(plan["leaves_needed"]) != 8 {
		t.Fatalf("leaves %v", plan["leaves_needed"])
	}
	if tInt(plan["spines_needed"]) != 1 {
		t.Fatalf("spines %v", plan["spines_needed"])
	}
	if tBool(plan["leaf_uplinks_fit"]) != true {
		t.Fatal("uplinks fit")
	}
	if tInt(plan["nodes_over_tier2"]) != 0 {
		t.Fatalf("over tier2 %v", plan["nodes_over_tier2"])
	}
}

func TestClosPlanAsksForSuperSpinePastCeiling(t *testing.T) {
	plan := ClosPlan(map[string]any{
		"underlay":      map[string]any{"target_nodes": 4096, "leaf_radix": 64, "spine_radix": 64, "super_spine_radix": 128},
		"radix_options": []any{map[string]any{"name": "radix-128 (102.4T, 128x800G)", "radix": 128}},
	}, 64)
	if tInt(plan["tiers_needed"]) != 3 {
		t.Fatalf("tiers %v", plan["tiers_needed"])
	}
	if tBool(plan["super_spine_needed"]) != true {
		t.Fatal("no super spine")
	}
	if tInt(plan["nodes_over_tier2"]) != 4096-2048 {
		t.Fatalf("over tier2 %v", plan["nodes_over_tier2"])
	}
	if tInt(plan["nodes_over_tier3"]) != 0 {
		t.Fatalf("over tier3 %v", plan["nodes_over_tier3"])
	}
	if tInt(plan["leaf_uplinks_needed"]) != 32 || tInt(plan["leaf_uplink_budget"]) != 32 {
		t.Fatalf("uplinks %v %v", plan["leaf_uplinks_needed"], plan["leaf_uplink_budget"])
	}
	if tBool(plan["leaf_uplinks_fit"]) != true {
		t.Fatal("uplinks fit")
	}
	if tStr(plan["tier3_bound_by"]) != "leaf/spine radix" {
		t.Fatalf("bound by %v", plan["tier3_bound_by"])
	}
	alternatives, _ := plan["radix_alternatives"].([]map[string]any)
	if len(alternatives) == 0 {
		t.Fatal("no radix alternatives")
	}
	option := tMap(alternatives[0])
	if tInt(option["radix"]) != 128 {
		t.Fatalf("option radix %v", option["radix"])
	}
	if tInt(option["tier2_capacity"]) != 8192 || tBool(option["fits_at_tier2"]) != true {
		t.Fatalf("option %v", option)
	}
}

func TestClosPlanSaysWhenRadixCannotReachTarget(t *testing.T) {
	plan := ClosPlan(map[string]any{"target_nodes": 400000, "leaf_radix": 64}, 0)
	if tInt(plan["tiers_needed"]) != 0 {
		t.Fatalf("tiers %v", plan["tiers_needed"])
	}
	if tInt(plan["nodes_over_tier3"]) != 400000-32768 {
		t.Fatalf("over tier3 %v", plan["nodes_over_tier3"])
	}
}

func TestClosPlanSkipsWithoutTarget(t *testing.T) {
	if tStr(ClosPlan(map[string]any{}, 64)["status"]) != "skip" {
		t.Fatal("empty not skip")
	}
	if tStr(ClosPlan(map[string]any{"target_nodes": 0}, 0)["status"]) != "skip" {
		t.Fatal("zero not skip")
	}
	if tStr(ClosPlan(map[string]any{"target_nodes": 256}, 0)["status"]) != "skip" {
		t.Fatal("256 not skip")
	}
}

func splitLines(s string) []string {
	var out []string
	cur := ""
	for _, r := range s {
		if r == '\n' {
			out = append(out, cur)
			cur = ""
			continue
		}
		cur += string(r)
	}
	if cur != "" {
		out = append(out, cur)
	}
	return out
}

func hasPrefix(s, p string) bool {
	return len(s) >= len(p) && s[:len(p)] == p
}

func replaceAll(s, old, new string) string {
	out := ""
	for i := 0; i < len(s); {
		if i+len(old) <= len(s) && s[i:i+len(old)] == old {
			out += new
			i += len(old)
			continue
		}
		out += string(s[i])
		i++
	}
	return out
}
