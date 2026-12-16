package model

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/sk1nt/fade-fabric/internal/artifact"
	"github.com/sk1nt/fade-fabric/internal/dpu"
	"github.com/sk1nt/fade-fabric/internal/jsonx"
	"github.com/sk1nt/fade-fabric/internal/overlay"
	"github.com/sk1nt/fade-fabric/internal/pyfmt"
	"github.com/sk1nt/fade-fabric/internal/radix"
	"github.com/sk1nt/fade-fabric/internal/spec"
	"github.com/sk1nt/fade-fabric/internal/swmatrix"
	"github.com/sk1nt/fade-fabric/internal/tenancy"
)

func gpuRow(gpus int) map[string]any {
	return map[string]any{
		"gpu_count": gpus, "vendor": "nvidia", "max_gpus_per_root_complex": 2,
		"min_pcie_width": 16, "min_pcie_gen": 5, "numa_nodes": []any{"0"},
		"nvlink": map[string]any{"gpus": 2, "min_fanout": 1, "full_mesh": true},
		"rails": map[string]any{
			"status": "ok", "gpus": 2, "rails": 8,
			"rail_names":              []any{"mlx5_0", "mlx5_1", "mlx5_2", "mlx5_3"},
			"every_gpu_has_local_nic": true, "standard_eight_wire": true,
			"rail_speed_gbps": 400.0, "aggregate_node_gbps": 3200.0,
		},
	}
}

func topoFor(node string, gpus int) map[string]any {
	row := gpuRow(gpus)
	return map[string]any{
		"schema": "fade-fabric.topo.v1",
		"nodes":  map[string]any{node: row},
		"switches": map[string]any{
			"leaf-1": map[string]any{"status": "ok", "downlinks": 32, "uplinks": 16, "radix": 48, "oversubscription": 2},
		},
		"links": []any{map[string]any{"switch": "leaf-1", "local": "Ethernet32", "remote": node, "remote_port": "eth0"}},
		"nics": map[string]any{
			node: []any{map[string]any{"ifname": "eth0", "speed": "400000", "mtu": "9000", "operstate": "up", "carrier": "1"}},
		},
		"radix": map[string]any{
			"node_gpu_max_per_root_complex": 2, "node_gpu_min_pcie_width": 16, "node_gpu_min_pcie_gen": 5,
			"switch_downlink_max": 32, "switch_uplink_min": 16, "switch_oversubscription_max": 2,
			"link_count": 1, "node_gpu_vendor": []any{"nvidia"}, "node_gpu_min_nvlink_fanout": 1,
			"node_gpu_nvlink_full_mesh": true, "rail_min": 8, "standard_eight_wire": true,
			"gpu_nic_local_affinity": true, "node_aggregate_gbps": 3200.0,
			"overlay": map[string]any{"max_vni_vtep_radix": 2, "max_bum_fanout": 2},
		},
		"clos": map[string]any{
			"status": "ok", "target_nodes": 64, "tiers_needed": 2, "leaf_radix": 32, "spine_radix": 32,
			"tier2_capacity": 1024, "leaves_needed": 2, "spines_needed": 32, "super_spine_needed": false,
		},
	}
}

func overlayFor(node string, vni int, peer string) map[string]any {
	return map[string]any{
		"schema": "fade-fabric.overlay.v1",
		"host":   node,
		"vnis":   []any{map[string]any{"vni": vni, "name": "tenants", "bum_group": "239.1.1.10", "vteps": []any{node, peer}}},
		"vteps": []any{map[string]any{
			"target": node, "kind": "linux", "vnis": []any{vni}, "vrfs": []any{"vrf-red"},
			"evpn_routes": 42, "fdb_remote": 1, "bum_groups": 1,
		}},
		"tenants": []any{map[string]any{"name": "red", "vnis": []any{vni}, "vteps": []any{node, peer}}},
		"radix":   map[string]any{"max_vni_vtep_radix": 2, "max_bum_fanout": 2},
	}
}

func benchFor(op string, busbw float64) map[string]any {
	return map[string]any{
		"nccl": map[string]any{
			"schema": "fade-fabric.bench.v2", "status": "ok", "tool": "nccl-collectives",
			"versions": map[string]any{"nccl": "2.28.7", "cuda": "13.2", "nccl_tests": "v2.17.6"},
			"rows":     []any{},
			"coverage": map[string]any{
				"ops_measured": []any{op},
				"ops_skipped":  []any{map[string]any{"op": "alltoall", "reason": "no nccl-tests binary: alltoall_perf"}},
			},
			"peak":     []any{map[string]any{"op": op, "size_bytes": 268435456, "busbw_gbps": busbw}},
			"matrix":   []any{},
			"h2d_gbps": 52.1, "d2d_gbps": 745.0,
		},
	}
}

func fleet() ([]spec.Target, map[string]map[string]any) {
	targets := []spec.Target{
		{Name: "gpu-01", Host: "10.0.0.11", Roles: []string{"gpu-node", "vtep"}, Fabric: "rack-a"},
		{Name: "gpu-02", Host: "10.0.0.12", Roles: []string{"gpu-node", "vtep"}, Fabric: "rack-b"},
	}
	artifacts := map[string]map[string]any{
		"gpu-01": {
			"topo": topoFor("gpu-01", 2), "overlay": overlayFor("gpu-01", 1010, "gpu-02"),
			"sw":    map[string]any{"skew": []any{}, "missing": []any{}},
			"gates": map[string]any{"verdict": "pass", "gates": []any{map[string]any{"id": "x", "verdict": "pass"}}},
			"bench": benchFor("all_reduce", 412.3),
		},
		"gpu-02": {
			"topo": topoFor("gpu-02", 2), "overlay": overlayFor("gpu-02", 1010, "gpu-01"),
			"sw":    map[string]any{"skew": []any{}, "missing": []any{}},
			"gates": map[string]any{"verdict": "skip", "gates": []any{map[string]any{"id": "y", "verdict": "skip"}}},
		},
	}
	return targets, artifacts
}

func checksByID(model map[string]any) map[string]map[string]any {
	out := map[string]map[string]any{}
	for _, row := range jsonx.List(model["checks"]) {
		c := jsonx.Map(row)
		out[pyfmt.Text(c["id"])] = c
	}
	return out
}

func gapText(model map[string]any) string {
	parts := []string{}
	for _, gap := range jsonx.List(model["gaps"]) {
		parts = append(parts, pyfmt.Text(gap))
	}
	return strings.Join(parts, "\n")
}

func TestMergesTwoNodesIntoOneFabric(t *testing.T) {
	targets, artifacts := fleet()
	built := Build(targets, artifacts)
	totals := jsonx.Map(built["totals"])
	if pyfmt.ToInt(totals["targets"]) != 2 || pyfmt.ToInt(totals["nodes"]) != 2 || pyfmt.ToInt(totals["gpus"]) != 4 {
		t.Fatalf("totals wrong: %v", totals)
	}
	if pyfmt.ToFloat(totals["bandwidth_gbps"]) != 6400.0 {
		t.Fatalf("bandwidth: %v", totals["bandwidth_gbps"])
	}
	fabrics := map[string]bool{}
	gpus := []int{}
	for _, group := range jsonx.List(built["fabrics"]) {
		g := jsonx.Map(group)
		fabrics[pyfmt.Text(g["fabric"])] = true
		gpus = append(gpus, pyfmt.ToInt(g["gpus"]))
	}
	if !fabrics["rack-a"] || !fabrics["rack-b"] || len(gpus) != 2 {
		t.Fatalf("fabrics: %v", built["fabrics"])
	}
	stagesModel := jsonx.Map(built["stages"])
	if pyfmt.ToInt(jsonx.Map(stagesModel["node"])["max_gpus_per_root_complex"]) != 2 {
		t.Fatal("node stage wrong")
	}
	if pyfmt.ToInt(jsonx.Map(stagesModel["leaf"])["max_downlinks"]) != 32 {
		t.Fatal("leaf stage wrong")
	}
	if pyfmt.ToInt(jsonx.Map(stagesModel["clos"])["tiers_needed"]) != 2 {
		t.Fatal("clos stage wrong")
	}
}

func TestOneSwitchCaptureIsMergedNotDuplicated(t *testing.T) {
	targets, artifacts := fleet()
	built := Build(targets, artifacts)
	sw := jsonx.Map(built["switches"])
	if len(sw) != 1 {
		t.Fatalf("switches: %v", sw)
	}
	leaf := jsonx.Map(sw["leaf-1"])
	if pyfmt.ToInt(leaf["radix"]) != 48 || pyfmt.ToInt(leaf["downlinks"]) != 32 {
		t.Fatalf("leaf: %v", leaf)
	}
	if pyfmt.ToInt(jsonx.Map(built["totals"])["links"]) != 2 {
		t.Fatalf("links: %v", built["links"])
	}
	nodeRow := jsonx.Map(jsonx.Map(built["nodes"])["gpu-01"])
	ports := jsonx.List(nodeRow["switch_ports"])
	if len(ports) != 1 || pyfmt.Text(jsonx.Map(ports[0])["switch"]) != "leaf-1" || pyfmt.Text(jsonx.Map(ports[0])["port"]) != "Ethernet32" {
		t.Fatalf("switch_ports: %v", ports)
	}
	// One link captured by both ends is one link.
	jsonx.Map(artifacts["gpu-02"]["topo"])["links"] = jsonx.Map(artifacts["gpu-01"]["topo"])["links"]
	deduped := Build(targets, artifacts)
	if pyfmt.ToInt(jsonx.Map(deduped["totals"])["links"]) != 1 {
		t.Fatalf("deduped links: %v", deduped["links"])
	}
}

func TestMeasuredCollectiveQuotedWithVersions(t *testing.T) {
	targets, artifacts := fleet()
	built := Build(targets, artifacts)
	text := Walkthrough(built)
	for _, want := range []string{"all_reduce 412.3 Gb/s busbw at 268435456 B", "nccl 2.28.7", "nccl_tests v2.17.6", "not measured: alltoall"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q", want)
		}
	}
	checks := checksByID(built)
	if pyfmt.Text(checks["model.collectives"]["verdict"]) != "pass" {
		t.Fatal("collectives verdict")
	}
	if pyfmt.Text(checks["model.adjacency"]["verdict"]) != "pass" {
		t.Fatal("adjacency verdict")
	}
	if pyfmt.Text(checks["model.wiring"]["verdict"]) != "pass" {
		t.Fatal("wiring verdict")
	}
}

func TestNoGPUsIsAGapNotAZero(t *testing.T) {
	targets, artifacts := fleet()
	artifacts["gpu-02"]["topo"] = map[string]any{
		"nodes":    map[string]any{"gpu-02": map[string]any{"gpu_count": 0, "rails": map[string]any{"status": "skip"}}},
		"switches": map[string]any{}, "links": []any{}, "nics": map[string]any{}, "radix": map[string]any{},
	}
	built := Build(targets, artifacts)
	if !strings.Contains(gapText(built), "gpu-02: role gpu-node, 0 GPUs reported") {
		t.Fatalf("gaps: %v", built["gaps"])
	}
	if pyfmt.ToInt(jsonx.Map(built["totals"])["gpus"]) != 2 {
		t.Fatalf("gpus: %v", built["totals"])
	}
}

func TestInventoryDisagreesIsAGap(t *testing.T) {
	targets, artifacts := fleet()
	targets[0].Expect = map[string]any{"gpus_expected": 8}
	built := Build(targets, artifacts)
	if !strings.Contains(gapText(built), "inventory expects 8 GPUs, the box reported 2") {
		t.Fatalf("gaps: %v", built["gaps"])
	}
}

func TestVersionSkewSurvivesIntoDescription(t *testing.T) {
	targets, artifacts := fleet()
	artifacts["gpu-01"]["sw"] = map[string]any{
		"skew":    []any{map[string]any{"component": "nccl", "versions": []any{"2.28.7", "2.27.3"}}},
		"missing": []any{},
	}
	built := Build(targets, artifacts)
	if pyfmt.ToInt(jsonx.Map(built["totals"])["software_skew"]) != 1 {
		t.Fatalf("skew: %v", built["totals"])
	}
	if !strings.Contains(gapText(built), "software skew: nccl") {
		t.Fatalf("gaps: %v", built["gaps"])
	}
	if pyfmt.Text(checksByID(built)["model.software"]["verdict"]) != "fail" {
		t.Fatal("software verdict")
	}
}

func TestRefusesToInventAnUnderlay(t *testing.T) {
	targets, artifacts := fleet()
	for _, row := range artifacts {
		row["topo"] = map[string]any{
			"nodes": jsonx.Map(row["topo"])["nodes"], "switches": map[string]any{}, "links": []any{},
			"nics": map[string]any{}, "radix": map[string]any{},
		}
		delete(row, "overlay")
		delete(row, "bench")
	}
	built := Build(targets, artifacts)
	text := Walkthrough(built)
	if !strings.Contains(text, "the path between two nodes is unmapped") {
		t.Fatal("unmapped missing")
	}
	if !strings.Contains(text, "no collective has been measured") {
		t.Fatal("collective missing")
	}
	totals := jsonx.Map(built["totals"])
	if pyfmt.ToInt(totals["links"]) != 0 || pyfmt.ToInt(totals["vnis"]) != 0 {
		t.Fatalf("totals: %v", totals)
	}
	if pyfmt.Text(checksByID(built)["model.adjacency"]["verdict"]) != "skip" {
		t.Fatal("adjacency verdict")
	}
	if !strings.Contains(gapText(built), "no switch adjacency") {
		t.Fatalf("gaps: %v", built["gaps"])
	}
}

func TestRealCaptureDescribesOnlyOneNode(t *testing.T) {
	raw, err := os.ReadFile("../../tests/fixtures/facts/gpu-node.json")
	if err != nil {
		t.Fatalf("facts: %v", err)
	}
	factsVal, err := artifact.Decode(raw)
	if err != nil {
		t.Fatalf("decode facts: %v", err)
	}
	facts := map[string]map[string]any{"gpu-node-01": jsonx.Map(normalize(jsonx.Map(factsVal)))}
	expRaw, err := os.ReadFile("../../config/overlay_expectations.json")
	if err != nil {
		t.Fatalf("expectations: %v", err)
	}
	expVal, _ := artifact.Decode(expRaw)
	expectations := jsonx.Map(normalize(jsonx.Map(expVal)))

	ov := roundTrip(overlay.Build(facts, nil, expectations))
	topo := roundTrip(radix.Build(facts, nil, ov, nil))
	name := "gpu-node-01"
	targets := []spec.Target{{Name: name, Host: "gpu-01", Roles: []string{"gpu-node"}, Fabric: "lab"}}
	artifacts := map[string]map[string]any{
		name: {
			"topo": topo, "overlay": ov, "dpu": roundTrip(dpu.Build(facts)),
			"tenancy": roundTrip(tenancy.Build(facts, expectations)), "sw": roundTrip(swmatrix.Build(facts, nil)),
		},
	}
	built := Build(targets, artifacts)
	nodeRow := jsonx.Map(jsonx.Map(built["nodes"])[name])
	if pyfmt.ToInt(nodeRow["gpus"]) != 2 || pyfmt.Text(nodeRow["vendor"]) != "nvidia" {
		t.Fatalf("node: %v", nodeRow)
	}
	pcie := jsonx.Map(nodeRow["pcie"])
	if pyfmt.ToInt(pcie["width"]) != 16 || pyfmt.ToInt(pcie["gen"]) != 5 {
		t.Fatalf("pcie: %v", pcie)
	}
	if pyfmt.Text(nodeRow["bandwidth_basis"]) != "interfaces" {
		t.Fatalf("basis: %v", nodeRow["bandwidth_basis"])
	}
	if pyfmt.ToFloat(nodeRow["interface_gbps"]) <= 0 {
		t.Fatalf("interface_gbps: %v", nodeRow["interface_gbps"])
	}
	totals := jsonx.Map(built["totals"])
	if pyfmt.ToInt(totals["links"]) != 0 || pyfmt.ToInt(totals["switches"]) != 0 {
		t.Fatalf("totals: %v", totals)
	}
	if !strings.Contains(gapText(built), "no switch adjacency") {
		t.Fatal("adjacency gap")
	}
	if !strings.Contains(gapText(built), "no collective numbers") {
		t.Fatal("collective gap")
	}
	text := Walkthrough(built)
	if !strings.Contains(text, "## One node") || !strings.Contains(text, "gpu-node-01") {
		t.Fatal("walkthrough node")
	}
	if !strings.Contains(Summarize(built), "model:") {
		t.Fatal("summarize")
	}
}

func TestNoArtifactsTargetNamedInGaps(t *testing.T) {
	targets, artifacts := fleet()
	delete(artifacts, "gpu-02")
	built := Build(targets, artifacts)
	if pyfmt.ToInt(jsonx.Map(built["totals"])["captured"]) != 1 {
		t.Fatalf("captured: %v", built["totals"])
	}
	if !strings.Contains(gapText(built), "gpu-02: no artifacts in this run") {
		t.Fatalf("gaps: %v", built["gaps"])
	}
}

// normalize converts json.Number tokens to Go int/float the way json.loads
// would, so the derivation packages see the numeric types they type-assert.
func normalize(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			out[k] = normalize(val)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, val := range t {
			out[i] = normalize(val)
		}
		return out
	case json.Number:
		if strings.Contains(t.String(), ".") {
			f, _ := t.Float64()
			return f
		}
		n, _ := t.Int64()
		return int(n)
	}
	return v
}

// roundTrip pushes a derivation's typed output through the artifact writer and
// back, so the model sees the generic maps it would read off disk.
func roundTrip(v map[string]any) map[string]any {
	enc, err := artifact.Encode(v)
	if err != nil {
		panic(err)
	}
	dec, err := artifact.Decode(enc)
	if err != nil {
		panic(err)
	}
	return jsonx.Map(dec)
}
