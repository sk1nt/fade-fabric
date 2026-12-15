// Package triage implements MRC spraying incident triage.
// It reads the failure-domain model and attributes a sprayed collective degradation to the
// domain that owns it, classifying each as a degrade or a kill. It never admits.
//
// The byte contract is the one internal/artifact owns: this package builds map[string]any
// all the way down and the writer encodes it. The model is the same document,
// graded against the same fixture.
package triage

import (
	"fmt"
	"sort"
	"strings"

	"github.com/sk1nt/fade-fabric/internal/collect"
)

// SeverityByImpact maps a domain's admission impact to what a spraying incident of that
// domain does. `quarantine-node` is the only kill; every other domain degrades.
var SeverityByImpact = map[string]string{
	"quarantine-node": "kill",
	"degrade-node":    "degrade",
	"drain-rail":      "degrade",
	"degrade-domain":  "degrade",
	"drain-plane":     "degrade",
}

// SprayDomains is the set of domains a spray can land on, in the order an operator reads
// them. A spraying incident is attributed only to these, and only when degraded.
var SprayDomains = []string{"ainic-vulcano", "fabric-planes", "dpu-salina", "ualoe-scaleup", "host-gpu"}

// SeverityOf reads a domain's admission impact as what a spraying incident does to it.
func SeverityOf(admissionImpact string) string {
	if s, ok := SeverityByImpact[admissionImpact]; ok {
		return s
	}
	return "degrade"
}

func targetDomains(domainsModel map[string]any, target string) map[string]any {
	targets, _ := domainsModel["targets"].(map[string]any)
	row, _ := targets[target].(map[string]any)
	domains, _ := row["domains"].(map[string]any)
	return domains
}

func str(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	s, _ := m[key].(string)
	return s
}

func intOf(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	}
	return 0
}

func boolOf(v any) bool {
	b, _ := v.(bool)
	return b
}

// strList reads a string list off a decoded document. An empty list encodes as [] , never
// null: parity with Python's json.dumps of an empty list.
func strList(v any) []string {
	switch l := v.(type) {
	case []string:
		return l
	case []any:
		out := make([]string, 0, len(l))
		for _, item := range l {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return []string{}
}

// anyList reads a JSON array off a decoded document, nil when absent.
func anyList(v any) []any {
	if v == nil {
		return nil
	}
	l, _ := v.([]any)
	return l
}

// Attribute is the domains of one target a spraying incident is attributed to. Only
// `degraded` domains are attributed: an `unmeasured` domain is a coverage gap, never a
// finding, and an `ok` domain carried its share of the spray. It returns []any so the
// document encodes as a JSON array and Summarize can read it back.
func Attribute(target string, domainsModel map[string]any) []any {
	out := []any{}
	domains := targetDomains(domainsModel, target)
	for _, domainID := range SprayDomains {
		row, _ := domains[domainID].(map[string]any)
		if row == nil || str(row, "verdict") != "degraded" {
			continue
		}
		impact := str(row, "admission_impact")
		out = append(out, map[string]any{
			"domain":           domainID,
			"role":             str(row, "role"),
			"blast_radius":     str(row, "blast_radius"),
			"admission_impact": impact,
			"severity":         SeverityOf(impact),
			"evidence":         str(row, "evidence"),
			"owner_checks":     strList(row["owner_checks"]),
		})
	}
	return out
}

// Spraying is the rails and planes the spray touched, for one target. A supplied spray
// capture is echoed; without one the evidence is derived from the domain model and named
// as derived, never as measured. Derived rails and planes are filed under their own kind.
func Spraying(target string, domainsModel map[string]any, spray map[string]any) map[string]any {
	capturedTargets, _ := spray["targets"].(map[string]any)
	captured, _ := capturedTargets[target].(map[string]any)
	rails := []any{}
	planes := []any{}
	for _, rail := range anyList(captured["rails"]) {
		rm, _ := rail.(map[string]any)
		name := str(rm, "rail")
		if name == "" {
			name = str(rm, "name")
		}
		rails = append(rails, map[string]any{
			"name":       name,
			"flows":      intOf(rm["flows"]),
			"drops":      intOf(rm["drops"]),
			"congested":  boolOf(rm["congested"]),
			"speed_mbps": intOf(rm["speed_mbps"]),
		})
	}
	for _, plane := range anyList(captured["planes"]) {
		pm, _ := plane.(map[string]any)
		name := str(pm, "plane")
		if name == "" {
			name = str(pm, "name")
		}
		planes = append(planes, map[string]any{
			"name":      name,
			"flows":     intOf(pm["flows"]),
			"drops":     intOf(pm["drops"]),
			"congested": boolOf(pm["congested"]),
		})
	}
	if len(rails) > 0 || len(planes) > 0 {
		return map[string]any{"source": "spray-evidence", "rails": rails, "planes": planes}
	}
	// No capture: derive from the domain model, and name it as derived, never as measured.
	// A degraded rail domain is a rail; a degraded plane domain is a plane.
	domains := targetDomains(domainsModel, target)
	derivedRails := []any{}
	derivedPlanes := []any{}
	for _, pair := range [][2]string{{"ainic-vulcano", "rail"}, {"fabric-planes", "plane"}} {
		row, _ := domains[pair[0]].(map[string]any)
		if row == nil || str(row, "verdict") != "degraded" {
			continue
		}
		entry := map[string]any{
			"name":      pair[0],
			"kind":      pair[1],
			"congested": true,
			"evidence":  str(row, "evidence"),
		}
		if pair[1] == "rail" {
			derivedRails = append(derivedRails, entry)
		} else {
			derivedPlanes = append(derivedPlanes, entry)
		}
	}
	return map[string]any{"source": "domain-model", "rails": derivedRails, "planes": derivedPlanes}
}

func verdictOf(attributions []any) string {
	for _, item := range attributions {
		row, _ := item.(map[string]any)
		if row["severity"] == "kill" {
			return "killed"
		}
	}
	if len(attributions) > 0 {
		return "degraded"
	}
	return "ok"
}

// Build is the pod's spraying-incident triage, per target, from the domain model.
func Build(domainsModel map[string]any, spray map[string]any) map[string]any {
	targets, _ := domainsModel["targets"].(map[string]any)
	names := make([]string, 0, len(targets))
	for name := range targets {
		names = append(names, name)
	}
	sort.Strings(names)
	perTarget := map[string]any{}
	var all []any
	for _, name := range names {
		attributions := Attribute(name, domainsModel)
		all = append(all, attributions...)
		perTarget[name] = map[string]any{
			"verdict":      verdictOf(attributions),
			"attributions": attributions,
			"spraying":     Spraying(name, domainsModel, spray),
		}
	}
	killed := []string{}
	degraded := []string{}
	for _, name := range names {
		row, _ := perTarget[name].(map[string]any)
		switch row["verdict"] {
		case "killed":
			killed = append(killed, name)
		case "degraded":
			degraded = append(degraded, name)
		}
	}
	return map[string]any{
		"schema":       "fade-fabric.triage.v1",
		"generated_at": collect.UTCNow(),
		"targets":      perTarget,
		"verdict":      verdictOf(all),
		"killed":       killed,
		"degraded":     degraded,
	}
}

// Summarize is the spraying incident as an operator reads it: verdict first, then each
// domain. It is the same text the Python module prints.
func Summarize(model map[string]any) string {
	targets, _ := model["targets"].(map[string]any)
	names := make([]string, 0, len(targets))
	for name := range targets {
		names = append(names, name)
	}
	sort.Strings(names)
	var b strings.Builder
	fmt.Fprintf(&b, "mrc spraying triage: %d target(s), verdict %v\n", len(targets), model["verdict"])
	for _, name := range names {
		row, _ := targets[name].(map[string]any)
		fmt.Fprintf(&b, "--- %s (%v)\n", name, row["verdict"])
		for _, att := range anyList(row["attributions"]) {
			am, _ := att.(map[string]any)
			mark := "~"
			if am["severity"] == "kill" {
				mark = "!"
			}
			fmt.Fprintf(&b, " %s %-16s %-8s %v  [admission: %v]\n",
				mark, am["domain"], am["severity"], am["evidence"], am["admission_impact"])
		}
		spray, _ := row["spraying"].(map[string]any)
		if str(spray, "source") == "spray-evidence" {
			for _, rail := range anyList(spray["rails"]) {
				rm, _ := rail.(map[string]any)
				if intOf(rm["drops"]) > 0 || boolOf(rm["congested"]) {
					fmt.Fprintf(&b, "     rail %v: %v drop(s), %s\n",
						rm["name"], rm["drops"], congestedWord(rm["congested"]))
				}
			}
			for _, plane := range anyList(spray["planes"]) {
				pm, _ := plane.(map[string]any)
				if intOf(pm["drops"]) > 0 || boolOf(pm["congested"]) {
					fmt.Fprintf(&b, "     plane %v: %v drop(s), %s\n",
						pm["name"], pm["drops"], congestedWord(pm["congested"]))
				}
			}
		} else {
			derived := []string{}
			for _, rail := range anyList(spray["rails"]) {
				rm, _ := rail.(map[string]any)
				derived = append(derived, str(rm, "name"))
			}
			for _, plane := range anyList(spray["planes"]) {
				pm, _ := plane.(map[string]any)
				derived = append(derived, str(pm, "name"))
			}
			if len(derived) > 0 {
				fmt.Fprintf(&b, "     derived from the domain model (no per-rail capture): %s\n",
					strings.Join(derived, ", "))
			}
		}
	}
	b.WriteString(" triage attributes; it does not admit — the verdict is a gate verdict, not an opinion\n")
	return b.String()
}

func congestedWord(congested any) string {
	if boolOf(congested) {
		return "congested"
	}
	return "clear"
}

// Correlate is the cross-node correlation of a spraying incident: which domain, on which
// nodes, at what scope. A domain degraded on one node is a single-node finding; the same
// domain across nodes is pod-wide. It is the Go parity of agent._correlate.
func Correlate(model map[string]any) map[string]any {
	byDomain := map[string]map[string]any{}
	affected := []string{}
	targets, _ := model["targets"].(map[string]any)
	names := make([]string, 0, len(targets))
	for name := range targets {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		row, _ := targets[name].(map[string]any)
		atts := anyList(row["attributions"])
		if len(atts) == 0 {
			continue
		}
		affected = append(affected, name)
		for _, item := range atts {
			att, _ := item.(map[string]any)
			domain := str(att, "domain")
			group, ok := byDomain[domain]
			if !ok {
				group = map[string]any{
					"domain":   domain,
					"targets":  []string{},
					"severity": "degrade",
					"evidence": []string{},
				}
				byDomain[domain] = group
			}
			group["targets"] = append(group["targets"].([]string), name)
			if str(att, "severity") == "kill" {
				group["severity"] = "kill"
			}
			group["evidence"] = append(group["evidence"].([]string), str(att, "evidence"))
		}
	}
	domains := make([]map[string]any, 0, len(byDomain))
	for _, group := range byDomain {
		domains = append(domains, group)
	}
	sort.Slice(domains, func(i, j int) bool { return str(domains[i], "domain") < str(domains[j], "domain") })
	scope := "none"
	if len(affected) > 1 {
		scope = "pod-wide"
	} else if len(affected) > 0 {
		scope = "single-node"
	}
	parts := []string{}
	for _, group := range domains {
		parts = append(parts, fmt.Sprintf("%s on %s (%s)",
			str(group, "domain"), strings.Join(strList(group["targets"]), ", "), str(group, "severity")))
	}
	narrative := "no spraying incident attributed"
	if len(domains) > 0 {
		narrative = fmt.Sprintf("%s spraying incident across %d node(s): %s",
			scope, len(affected), strings.Join(parts, "; "))
	}
	return map[string]any{
		"scope":            scope,
		"affected_targets": affected,
		"domains":          domains,
		"narrative":        narrative,
	}
}
