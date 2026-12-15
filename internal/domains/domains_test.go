package domains

import (
	"strings"
	"testing"
)

func facts(sections map[string]map[string]any) map[string]any {
	out := map[string]any{"host": "pod-01"}
	secs := map[string]any{}
	for name, sec := range sections {
		secs[name] = sec
	}
	out["sections"] = secs
	return out
}

// sec is the real census shape: probes/facts.sh stores probe keys inside `data`.
func sec(status string, data map[string]any) map[string]any {
	return map[string]any{"status": status, "data": data, "truncated": false}
}

func TestEveryDomainReported(t *testing.T) {
	model := Build(map[string]map[string]any{
		"pod-01": facts(map[string]map[string]any{
			"dpu": sec("ok", map[string]any{
				"lspci_offload_devices": "0000:61:00.0 AMD Pensando Salina",
				"eswitch_mode":          "eswitch",
				"representors":          "eth0_0 eth0_1",
			}),
			"net": sec("ok", map[string]any{"netdev_sysfs": "== eth0 ==\nspeed=800000\n"}),
		}),
	}, map[string]any{"targets": map[string]any{
		"pod-01": map[string]any{"components": map[string]any{
			"fabric_manager": map[string]any{"present": true, "version": "2.1"},
		}},
	}})
	target := model["targets"].(map[string]any)["pod-01"].(map[string]any)
	domains := target["domains"].(map[string]any)
	if len(domains) != len(Domains) {
		t.Fatalf("got %d domains, want %d", len(domains), len(Domains))
	}
	for _, d := range Domains {
		row := domains[d.ID].(map[string]any)
		v := row["verdict"].(string)
		if v != "ok" && v != "degraded" && v != "unmeasured" {
			t.Fatalf("%s: verdict %q", d.ID, v)
		}
		if row["evidence"] == "" || row["evidence"] == nil {
			t.Fatalf("%s: verdict with no evidence", d.ID)
		}
	}
	if model["degraded_count"] != 0 {
		t.Fatalf("degraded_count %v", model["degraded_count"])
	}
}

func TestRailBelowShapeIsDegraded(t *testing.T) {
	model := Build(map[string]map[string]any{
		"pod-01": facts(map[string]map[string]any{
			"net": sec("ok", map[string]any{"netdev_sysfs": "== eth0 ==\nspeed=25000\n"}),
		}),
	}, nil)
	row := model["targets"].(map[string]any)["pod-01"].(map[string]any)["domains"].(map[string]any)["ainic-vulcano"].(map[string]any)
	if row["verdict"] != "degraded" {
		t.Fatalf("verdict %v", row["verdict"])
	}
	if !strings.Contains(row["evidence"].(string), "400G") {
		t.Fatalf("evidence %v", row["evidence"])
	}
	if model["degraded_count"] != 1 {
		t.Fatalf("degraded_count %v", model["degraded_count"])
	}
}

func TestUnmeasuredIsAGapNotAPass(t *testing.T) {
	model := Build(map[string]map[string]any{"pod-01": facts(nil)}, nil)
	domains := model["targets"].(map[string]any)["pod-01"].(map[string]any)["domains"].(map[string]any)
	for _, id := range []string{"dpu-salina", "host-gpu", "ualoe-scaleup"} {
		if domains[id].(map[string]any)["verdict"] != "unmeasured" {
			t.Fatalf("%s: %v", id, domains[id])
		}
	}
}

func TestAdmissionImpactSeparatesDomains(t *testing.T) {
	want := map[string]string{
		"dpu-salina":    "degrade-node",
		"ainic-vulcano": "drain-rail",
		"ualoe-scaleup": "degrade-domain",
		"host-gpu":      "quarantine-node",
		"fabric-planes": "drain-plane",
	}
	for _, d := range Domains {
		if d.AdmissionImpact != want[d.ID] {
			t.Fatalf("%s: %s != %s", d.ID, d.AdmissionImpact, want[d.ID])
		}
	}
}

func TestSummarizeNamesEveryDomain(t *testing.T) {
	model := Build(map[string]map[string]any{"pod-01": facts(nil)}, nil)
	text := Summarize(model)
	if !strings.HasPrefix(text, "failure domains:") {
		t.Fatalf("header %q", text[:40])
	}
	for _, d := range Domains {
		if !strings.Contains(text, d.ID) {
			t.Fatalf("summary missing %s", d.ID)
		}
	}
	if !strings.Contains(text, "coverage gap") {
		t.Fatal("summary missing the gap note")
	}
}

func TestHostGPUDegradesOnXidInDmesg(t *testing.T) {
	// The census reads dmesg from `sections.kernel.data`: a Xid line degrades the node.
	model := Build(map[string]map[string]any{
		"pod-01": facts(map[string]map[string]any{
			"gpu":    sec("ok", map[string]any{"gpu_count": "8"}),
			"kernel": sec("ok", map[string]any{"dmesg_errs": "[12345.678] NVRM: Xid (PCI:0000:61:00): 79, fallen off the bus\n"}),
		}),
	}, nil)
	row := model["targets"].(map[string]any)["pod-01"].(map[string]any)["domains"].(map[string]any)["host-gpu"].(map[string]any)
	if row["verdict"] != "degraded" {
		t.Fatalf("verdict %v", row["verdict"])
	}
	if !strings.Contains(row["evidence"].(string), "dmesg") {
		t.Fatalf("evidence %v", row["evidence"])
	}
}

func TestOneDegradedRailIsNotMaskedByPeers(t *testing.T) {
	model := Build(map[string]map[string]any{
		"pod-01": facts(map[string]map[string]any{
			"net": sec("ok", map[string]any{
				"netdev_sysfs": "== eth0 ==\nspeed=800000\n== eth1 ==\nspeed=200000\n",
			}),
		}),
	}, nil)
	row := model["targets"].(map[string]any)["pod-01"].(map[string]any)["domains"].(map[string]any)["ainic-vulcano"].(map[string]any)
	if row["verdict"] != "degraded" {
		t.Fatalf("verdict %v", row["verdict"])
	}
	if !strings.Contains(row["evidence"].(string), "1 of 2") {
		t.Fatalf("evidence %v", row["evidence"])
	}
}
