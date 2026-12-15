package triage

import (
	"encoding/json"
	"strings"
	"testing"
)

func domainsModel(rows map[string]map[string]any) map[string]any {
	domains := map[string]any{}
	for id, row := range rows {
		domains[id] = row
	}
	return map[string]any{"targets": map[string]any{"pod-01": map[string]any{"domains": domains}}}
}

func row(verdict, impact string) map[string]any {
	return map[string]any{
		"verdict":          verdict,
		"evidence":         verdict + " evidence",
		"role":             "role",
		"owner_checks":     []string{"net.ip_json_link"},
		"blast_radius":     "blast",
		"admission_impact": impact,
	}
}

// TestSummarizePrintsAttributions pins the bug the round-1 review found: Build stores
// attributions as []any and Summarize must read them back, or `fab triage` silently
// drops every attribution line.
func TestSummarizePrintsAttributions(t *testing.T) {
	model := Build(domainsModel(map[string]map[string]any{
		"ainic-vulcano": row("degraded", "drain-rail"),
	}), nil)
	text := Summarize(model)
	if !strings.Contains(text, "ainic-vulcano") {
		t.Fatalf("attribution line dropped: %q", text)
	}
	if !strings.Contains(text, "degraded evidence") {
		t.Fatalf("evidence line dropped: %q", text)
	}
	if !strings.Contains(text, "verdict degraded") {
		t.Fatalf("verdict missing: %q", text)
	}
}

// TestDerivedPlaneFiledUnderPlanes: a degraded plane domain is a plane, not a rail.
func TestDerivedPlaneFiledUnderPlanes(t *testing.T) {
	model := Build(domainsModel(map[string]map[string]any{
		"fabric-planes": row("degraded", "drain-plane"),
	}), nil)
	target := model["targets"].(map[string]any)["pod-01"].(map[string]any)
	spray := target["spraying"].(map[string]any)
	if len(spray["planes"].([]any)) != 1 {
		t.Fatalf("derived plane not filed under planes: %v", spray)
	}
	if len(spray["rails"].([]any)) != 0 {
		t.Fatalf("plane misfiled as a rail: %v", spray)
	}
	if !strings.Contains(Summarize(model), "fabric-planes") {
		t.Fatalf("derived plane not summarised: %q", Summarize(model))
	}
}

// TestOwnerChecksEncodesAsArray: an empty owner_checks must encode as [] , never null,
// matching Python's json.dumps of an empty list.
func TestOwnerChecksEncodesAsArray(t *testing.T) {
	atts := Attribute("pod-01", domainsModel(map[string]map[string]any{
		"ainic-vulcano": row("degraded", "drain-rail"),
	}))
	att := atts[0].(map[string]any)
	att["owner_checks"] = []string{}
	encoded, err := json.Marshal(att)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"owner_checks":[]`) {
		t.Fatalf("owner_checks not []: %s", encoded)
	}
}

// TestKillOutranksDegrade: a GPU fault kills; the verdict and severity follow.
func TestKillOutranksDegrade(t *testing.T) {
	model := Build(domainsModel(map[string]map[string]any{
		"host-gpu": row("degraded", "quarantine-node"),
	}), nil)
	if model["verdict"] != "killed" {
		t.Fatalf("verdict %v, want killed", model["verdict"])
	}
	if len(model["killed"].([]string)) != 1 {
		t.Fatalf("killed list %v", model["killed"])
	}
}

// TestCorrelatePodWide: the same domain degraded on two nodes correlates pod-wide.
func TestCorrelatePodWide(t *testing.T) {
	model := map[string]any{"targets": map[string]any{
		"gpu-01": map[string]any{"attributions": []any{
			map[string]any{"domain": "ainic-vulcano", "severity": "degrade", "evidence": "e1"},
		}},
		"gpu-02": map[string]any{"attributions": []any{
			map[string]any{"domain": "ainic-vulcano", "severity": "degrade", "evidence": "e2"},
		}},
	}}
	corr := Correlate(model)
	if corr["scope"] != "pod-wide" {
		t.Fatalf("scope %v, want pod-wide", corr["scope"])
	}
	if len(corr["affected_targets"].([]string)) != 2 {
		t.Fatalf("affected %v", corr["affected_targets"])
	}
}

// TestCorrelateEmptyTargets: Correlate must not panic on a model with no targets.
func TestCorrelateEmptyTargets(t *testing.T) {
	corr := Correlate(map[string]any{"targets": map[string]any{}})
	if corr["scope"] != "none" {
		t.Fatalf("scope %v, want none", corr["scope"])
	}
}
