package model

import (
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/sk1nt/fade-fabric/internal/spec"
)

// The fixture is a mock on purpose: two 8-GPU nodes, one leaf, one VNI, one
// tenant, one measured all_reduce. It is the literal input of the generator that
// owns docs/fabric-models.md; this test asserts the Go renderer reproduces the
// committed narrative byte for byte.

func portName(name string) string {
	n, _ := strconv.Atoi(name[5:])
	return "Ethernet" + strconv.Itoa(30+n)
}

func nodeTopo(name string) map[string]any {
	return map[string]any{
		"schema": "fade-fabric.topo.v1",
		"nodes": map[string]any{
			name: map[string]any{
				"gpu_count":                 8,
				"vendor":                    "nvidia",
				"max_gpus_per_root_complex": 4,
				"min_pcie_width":            16,
				"min_pcie_gen":              5,
				"numa_nodes":                []any{"0", "1"},
				"nvlink":                    map[string]any{"gpus": 8, "min_fanout": 7, "full_mesh": true},
				"rails": map[string]any{
					"status":                  "ok",
					"gpus":                    8,
					"rails":                   8,
					"rail_names":              []any{"mlx5_0", "mlx5_1", "mlx5_2", "mlx5_3", "mlx5_4", "mlx5_5", "mlx5_6", "mlx5_7"},
					"every_gpu_has_local_nic": true,
					"standard_eight_wire":     true,
					"rail_speed_gbps":         400.0,
					"aggregate_node_gbps":     3200.0,
				},
			},
		},
		"switches": map[string]any{
			"leaf-1": map[string]any{
				"status": "ok", "downlinks": 32, "uplinks": 16, "radix": 48, "oversubscription": 2.0,
			},
		},
		"links": []any{
			map[string]any{"switch": "leaf-1", "local": portName(name), "remote": name, "remote_port": "eth0"},
		},
		"nics": map[string]any{
			name: []any{
				map[string]any{"ifname": "eth0", "speed": "400000", "mtu": "9000", "operstate": "up", "carrier": "1"},
				map[string]any{"ifname": "eth1", "speed": "400000", "mtu": "9000", "operstate": "up", "carrier": "1"},
				map[string]any{"ifname": "ens255", "speed": "1000", "mtu": "1500", "operstate": "up", "carrier": "1"},
			},
		},
		"radix": map[string]any{
			"node_gpu_max_per_root_complex": 4,
			"node_gpu_min_pcie_width":       16,
			"node_gpu_min_pcie_gen":         5,
			"switch_downlink_max":           32,
			"switch_uplink_min":             16,
			"switch_oversubscription_max":   2.0,
			"link_count":                    2,
			"node_gpu_vendor":               []any{"nvidia"},
			"node_gpu_min_nvlink_fanout":    7,
			"node_gpu_nvlink_full_mesh":     true,
			"rail_min":                      8,
			"standard_eight_wire":           true,
			"gpu_nic_local_affinity":        true,
			"node_aggregate_gbps":           3200.0,
			"overlay":                       map[string]any{"max_vni_vtep_radix": 2, "max_bum_fanout": 2},
		},
		"clos": map[string]any{
			"status": "ok", "target_nodes": 256, "tiers_needed": 2, "leaf_radix": 64, "spine_radix": 64,
			"tier2_capacity": 2048, "tier3_capacity": 32768, "leaves_needed": 8, "spines_needed": 1,
			"super_spine_needed": false, "leaf_uplinks_fit": true,
		},
	}
}

func overlayFixture(name string, peer string) map[string]any {
	return map[string]any{
		"schema": "fade-fabric.overlay.v1",
		"host":   name,
		"vnis": []any{
			map[string]any{"vni": 1010, "name": "train", "bum_group": "239.1.1.10", "vteps": []any{name, peer}},
		},
		"vteps": []any{
			map[string]any{"target": name, "kind": "linux", "vnis": []any{1010}, "vrfs": []any{"vrf-train"}, "evpn_routes": 128, "fdb_remote": 1, "bum_groups": 1},
		},
		"tenants": []any{
			map[string]any{"name": "train", "vnis": []any{1010}, "vteps": []any{name, peer}},
		},
		"radix": map[string]any{"max_vni_vtep_radix": 2, "max_bum_fanout": 2},
	}
}

func benchFixture() map[string]any {
	return map[string]any{
		"nccl": map[string]any{
			"schema": "fade-fabric.bench.v2",
			"status": "ok",
			"tool":   "nccl-collectives",
			"versions": map[string]any{
				"nccl": "2.28.7", "cuda": "13.2", "driver": "570.172.08", "nccl_tests": "v2.17.6",
			},
			"coverage": map[string]any{
				"ops_measured": []any{"all_reduce", "all_gather"},
				"ops_skipped":  []any{map[string]any{"op": "alltoall", "reason": "binary alltoall_perf absent: build nccl-tests"}},
			},
			"peak": []any{
				map[string]any{"op": "all_reduce", "size_bytes": 2147483648, "busbw_gbps": 372.4},
				map[string]any{"op": "all_gather", "size_bytes": 1073741824, "busbw_gbps": 341.9},
			},
			"h2d_gbps": 212.0,
			"d2d_gbps": 690.0,
		},
		"overlay": map[string]any{
			"schema":  "fade-fabric.bench.v1",
			"status":  "ok",
			"overlay": map[string]any{"rtt_us": 42, "tcp_stream_gbps": 312.4},
		},
	}
}

func fixture() ([]spec.Target, map[string]map[string]any) {
	targets := []spec.Target{
		{Name: "gpu-01", Host: "10.20.0.11", Roles: []string{"gpu-node", "vtep"}, Fabric: "rack-a"},
		{Name: "gpu-02", Host: "10.20.0.12", Roles: []string{"gpu-node", "vtep"}, Fabric: "rack-a"},
	}
	artifacts := map[string]map[string]any{
		"gpu-01": {
			"topo":    nodeTopo("gpu-01"),
			"overlay": overlayFixture("gpu-01", "gpu-02"),
			"tenancy": map[string]any{"tenants": []any{map[string]any{"name": "train", "target": "gpu-01", "vrf": "vrf-train", "vnis": []any{1010}}}},
			"sw":      map[string]any{"skew": []any{}, "missing": []any{}},
			"gates":   map[string]any{"verdict": "pass", "gates": []any{map[string]any{"id": "topo.rail_wiring", "verdict": "pass"}}},
			"bench":   benchFixture(),
		},
		"gpu-02": {
			"topo":    nodeTopo("gpu-02"),
			"overlay": overlayFixture("gpu-02", "gpu-01"),
			"tenancy": map[string]any{"tenants": []any{map[string]any{"name": "train", "target": "gpu-02", "vrf": "vrf-train", "vnis": []any{1010}}}},
			"sw":      map[string]any{"skew": []any{}, "missing": []any{}},
			"gates":   map[string]any{"verdict": "pass", "gates": []any{map[string]any{"id": "topo.rail_wiring", "verdict": "pass"}}},
		},
	}
	return targets, artifacts
}

// TestWalkthroughMatchesCommittedPage is the generator-equality assertion: the
// committed docs/fabric-models.md narrative is the literal output of
// Walkthrough(Build(fixture)).
func TestWalkthroughMatchesCommittedPage(t *testing.T) {
	targets, artifacts := fixture()
	built := Build(targets, artifacts)
	got := Walkthrough(built)

	raw, err := os.ReadFile("../../docs/fabric-models.md")
	if err != nil {
		t.Fatalf("read committed page: %v", err)
	}
	page := string(raw)
	idx := strings.Index(page, "## Fabric model:")
	if idx < 0 {
		t.Fatal("committed page has no walkthrough section")
	}
	want := page[idx:]
	if got != want {
		t.Fatalf("walkthrough diverges from the committed page:\n--- go ---\n%s\n--- committed ---\n%s", got, want)
	}
}
