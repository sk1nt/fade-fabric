// Package design is the fabric as a build sheet, before any silicon exists.
//
// `fab model` describes a fabric that has been measured; this answers the
// purchase-meeting question - top to bottom, what do we build for N GPUs, and
// what will it take to prove it works. The arithmetic is the repo's own:
// radix.ClosPlan decides tiers from measured radix, and the rail-aware bill of
// materials follows the node the request assumes. Watts, PUE and rack density
// are assumptions, stated as such and named with the census key that replaces
// them; a design with no assumptions block is refused rather than invented.
//
// Pure: Build/Summarize/Describe/RenderMarkdown are functions of data, with no
// network, no transport and no writes.
package design

import (
	"fmt"
	"math"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/sk1nt/fade-fabric/internal/artifact"
	"github.com/sk1nt/fade-fabric/internal/practices"
	"github.com/sk1nt/fade-fabric/internal/pyfmt"
	"github.com/sk1nt/fade-fabric/internal/radix"
	"github.com/sk1nt/fade-fabric/internal/spec"
)

// Schema is the design request's schema string.
const Schema = "fade-fabric.design.v1"

// AssumptionKeys are every planning figure that must be replaced by a
// measurement, with the census key that replaces it.
var AssumptionKeys = []string{
	"per_node_kw", "air_ceiling_kw_per_rack", "dlc_threshold_kw_per_rack", "pue", "verify_with",
}

// Cooling is the pair the rack density decides between.
var Cooling = []string{"air", "mixed", "dlc"}

func readFile(path string) []byte {
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
	}
	return b
}

func anyMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return nil
}

func anyList(v any) []any {
	switch l := v.(type) {
	case []any:
		return l
	case []string:
		out := make([]any, len(l))
		for i, item := range l {
			out[i] = item
		}
		return out
	case []map[string]any:
		out := make([]any, len(l))
		for i, item := range l {
			out[i] = item
		}
		return out
	}
	return nil
}

func stringList(v any) []string {
	out := []string{}
	for _, item := range anyList(v) {
		out = append(out, pyfmt.Text(item))
	}
	return out
}

func orAny(v any, def any) any {
	if v == nil {
		return def
	}
	return v
}

// truthy is Python's `or` on the values a request file carries.
func truthy(v any) bool {
	switch n := v.(type) {
	case nil:
		return false
	case bool:
		return n
	case string:
		return n != ""
	case int:
		return n != 0
	case int64:
		return n != 0
	case float64:
		return n != 0
	case []any:
		return len(n) > 0
	case map[string]any:
		return len(n) > 0
	}
	return true
}

// Load reads a design request; refuse it when the sheet would be a guess.
func Load(path string) (map[string]any, error) {
	if readFile(path) == nil {
		if _, err := os.Stat(path); err != nil {
			return nil, &spec.Error{Msg: fmt.Sprintf("missing file: %s", path)}
		}
	}
	raw, err := artifact.Decode(readFile(path))
	if err != nil {
		return nil, &spec.Error{Msg: fmt.Sprintf("%s: %v", path, err)}
	}
	doc := anyMap(raw)
	if doc == nil {
		return nil, &spec.Error{Msg: fmt.Sprintf("%s: not an object", path)}
	}
	if pyfmt.Text(doc["schema"]) != Schema {
		return nil, &spec.Error{Msg: fmt.Sprintf("%s: schema %s is not %s", path, pyfmt.PyRepr(doc["schema"]), pyfmt.PyRepr(Schema))}
	}
	for _, key := range []string{"id", "title", "node", "underlay", "assumptions", "rack"} {
		if !truthy(doc[key]) {
			return nil, &spec.Error{Msg: fmt.Sprintf("%s: missing %s", path, pyfmt.PyRepr(key))}
		}
	}
	if doc["target_gpus"] == nil {
		return nil, &spec.Error{Msg: fmt.Sprintf("%s: missing 'target_gpus'", path)}
	}
	if pyfmt.ToInt(doc["target_gpus"]) <= 0 {
		return nil, &spec.Error{Msg: fmt.Sprintf("%s: target_gpus must be positive", path)}
	}
	node := anyMap(doc["node"])
	for _, key := range []string{"gpus", "nics", "nic_gbps"} {
		if !truthy(node[key]) {
			return nil, &spec.Error{Msg: fmt.Sprintf("%s: node is missing %s", path, pyfmt.PyRepr(key))}
		}
	}
	underlay := anyMap(doc["underlay"])
	for _, key := range []string{"leaf_radix", "spine_radix"} {
		if !truthy(underlay[key]) {
			return nil, &spec.Error{Msg: fmt.Sprintf("%s: underlay is missing %s", path, pyfmt.PyRepr(key))}
		}
	}
	asm := anyMap(doc["assumptions"])
	var missing []string
	for _, key := range AssumptionKeys {
		v := asm[key]
		if v == nil || pyfmt.Text(v) == "" {
			missing = append(missing, key)
		}
	}
	if len(missing) > 0 {
		return nil, &spec.Error{Msg: fmt.Sprintf("%s: assumptions block is missing %s - a design without stated assumptions invents watts", path, strings.Join(missing, ", "))}
	}
	return doc, nil
}

// Build turns a GPU count into the top-to-bottom sheet, with every number derived.
func Build(gpus int, design map[string]any, practicesPath, gatesPath, root string) (map[string]any, error) {
	if gpus <= 0 {
		return nil, &spec.Error{Msg: "gpus must be a positive count"}
	}
	node := anyMap(design["node"])
	underlay := anyMap(design["underlay"])
	rack := anyMap(design["rack"])
	asm := anyMap(design["assumptions"])
	perNode := pyfmt.ToInt(node["gpus"])
	nics := pyfmt.ToInt(node["nics"])
	rails := pyfmt.ToInt(orAny(node["rails"], nics))
	leafRadix := pyfmt.ToInt(underlay["leaf_radix"])
	spineRadix := pyfmt.ToInt(orAny(underlay["spine_radix"], leafRadix))
	uplinkGBps := pyfmt.ToInt(orAny(underlay["uplink_gbps"], node["nic_gbps"]))
	downlinkGBps := pyfmt.ToInt(orAny(underlay["downlink_gbps"], node["nic_gbps"]))
	oversubscription := pyfmt.ToInt(orAny(underlay["oversubscription"], 1))
	uplinkMin := pyfmt.ToInt(orAny(underlay["uplink_min"], 2))

	nodes := ceilDiv(gpus, perNode)
	nodesPerLeafset := leafRadix / 2
	leafsets := ceilDiv(nodes, nodesPerLeafset)
	leaves := rails * leafsets
	uplinksPerLeaf := leafRadix - nodesPerLeafset
	spines := ceilDivFloat(leaves*uplinksPerLeaf, spineRadix)
	serverLinks := nodes * nics
	uplinkLinks := leaves * uplinksPerLeaf
	transceivers := 2 * (serverLinks + uplinkLinks)

	serverGBps := nodes * nics * downlinkGBps
	uplinkGBpsTotal := uplinkLinks * uplinkGBps
	nodesPerRack := pyfmt.ToInt(orAny(rack["nodes_per_rack"], 1))
	racks := ceilDiv(nodes, nodesPerRack)
	perNodeKW := pyfmt.ToFloat(asm["per_node_kw"])
	itKW := pyfmt.PyRound(float64(nodes)*perNodeKW, 1)
	rackKW := pyfmt.PyRound(float64(nodesPerRack)*perNodeKW, 1)
	facilityKW := pyfmt.PyRound(itKW*pyfmt.ToFloat(asm["pue"]), 1)
	cooling := coolingOf(rackKW, asm)

	gateView := gateViewOf(design, nodes, leafRadix, spineRadix, oversubscription)
	bisection := map[string]any{
		"configured":       oversubscription,
		"oversubscription": oversubscription,
		"server_gbps":      serverGBps,
		"uplink_gbps":      uplinkGBpsTotal,
		"uplink_min":       uplinkMin,
		"ratio":            pyfmt.PyRound(float64(serverGBps)/float64(uplinkGBpsTotal), 3),
		"nonblocking":      serverGBps <= uplinkGBpsTotal,
		"fits":             serverGBps <= uplinkGBpsTotal,
	}
	tenancy := tenancyOf(design)
	services := servicesOf(design, gatesPath)
	stages := stagesOf(design, nodes)
	layers := layersOf(design, practicesPath)

	bom := map[string]any{
		"gpus":              gpus,
		"gpu_capacity":      nodes * perNode,
		"nodes":             nodes,
		"nodes_per_leafset": nodesPerLeafset,
		"leafsets":          leafsets,
		"rails":             rails,
		"leaves":            leaves,
		"spines":            spines,
		"uplinks_per_leaf":  uplinksPerLeaf,
		"server_links":      serverLinks,
		"uplink_links":      uplinkLinks,
		"transceivers":      transceivers,
		"racks":             racks,
		"nodes_per_rack":    nodesPerRack,
		"kw_it":             itKW,
		"kw_per_rack":       rackKW,
		"kw_facility":       facilityKW,
		"cooling":           cooling,
	}
	assumptions := map[string]any{}
	for _, key := range append(append([]string{}, AssumptionKeys...), "note") {
		if asm[key] != nil {
			assumptions[key] = asm[key]
		}
	}
	model := map[string]any{
		"schema":         Schema,
		"id":             design["id"],
		"title":          design["title"],
		"requested_gpus": gpus,
		"node":           node,
		"underlay":       underlay,
		"bom":            bom,
		"nodes":          nodes,
		"bisection":      bisection,
		"gate_view":      gateView,
		"alternatives":   alternativesOf(design, gpus, rails),
		"assumptions":    assumptions,
		"tenancy":        tenancy,
		"services":       services,
		"stages":         stages,
		"layers":         layers,
		"operations":     orAny(design["operations"], map[string]any{}),
	}
	model["checks"] = checksOf(model)
	model["totals"] = totalsOf(model)
	return model, nil
}

func ceilDiv(a, b int) int {
	if b <= 0 {
		return 0
	}
	return (a + b - 1) / b
}

func ceilDivFloat(a, b int) int {
	if b <= 0 {
		return 0
	}
	return int(math.Ceil(float64(a) / float64(b)))
}

func coolingOf(rackKW float64, asm map[string]any) string {
	if rackKW >= pyfmt.ToFloat(asm["dlc_threshold_kw_per_rack"]) {
		return "dlc"
	}
	if rackKW <= pyfmt.ToFloat(asm["air_ceiling_kw_per_rack"]) {
		return "air"
	}
	return "mixed"
}

func gateViewOf(design map[string]any, nodes, leafRadix, spineRadix, oversubscription int) map[string]any {
	plan := radix.ClosPlan(map[string]any{
		"underlay": map[string]any{
			"target_nodes":     nodes,
			"leaf_radix":       leafRadix,
			"spine_radix":      spineRadix,
			"oversubscription": oversubscription,
		},
	}, leafRadix)
	keep := []string{
		"tiers_needed", "tier2_capacity", "tier3_capacity", "leaves_needed",
		"spines_needed", "leaf_uplinks_needed", "leaf_uplink_budget", "leaf_uplinks_fit",
		"nodes_over_tier2",
	}
	view := map[string]any{}
	for _, key := range keep {
		view[key] = plan[key]
	}
	view["status"] = plan["status"]
	view["note"] = "clos_plan counts node-leaf relationships (one port per node); the bill of " +
		"materials counts boxes, and a rail-optimised node has one port per rail, so " +
		"leaf switches = rails x leaf sets."
	return view
}

func alternativesOf(design map[string]any, gpus, rails int) []any {
	underlay := anyMap(design["underlay"])
	node := anyMap(design["node"])
	rows := []map[string]any{
		{
			"radix":    pyfmt.ToInt(underlay["leaf_radix"]),
			"platform": underlay["platform"],
			"note":     "selected",
		},
	}
	for _, row := range anyList(underlay["alternatives"]) {
		m := anyMap(row)
		if m == nil {
			continue
		}
		copy := map[string]any{}
		for k, v := range m {
			copy[k] = v
		}
		rows = append(rows, copy)
	}
	sort.SliceStable(rows, func(i, j int) bool {
		return pyfmt.ToInt(rows[i]["radix"]) < pyfmt.ToInt(rows[j]["radix"])
	})
	out := []any{}
	for _, row := range rows {
		radixSize := pyfmt.ToInt(row["radix"])
		perSet := radixSize / 2
		leafsets := ceilDivFloat(gpus, pyfmt.ToInt(node["gpus"])*perSet)
		leaves := rails * leafsets
		uplinks := radixSize - perSet
		spines := ceilDivFloat(leaves*uplinks, radixSize)
		capacity := radixSize * radixSize / 2
		out = append(out, map[string]any{
			"radix":              radixSize,
			"platform":           row["platform"],
			"note":               row["note"],
			"nodes_per_leafset":  perSet,
			"leafsets":           leafsets,
			"leaves":             leaves,
			"spines":             spines,
			"tier2_capacity":     capacity,
			"tier2_gpu_capacity": capacity * pyfmt.ToInt(node["gpus"]),
			"fits_at_tier2":      gpus <= capacity*pyfmt.ToInt(node["gpus"]),
		})
	}
	return out
}

func tenancyOf(design map[string]any) map[string]any {
	tenants := anyMap(design["tenants"])
	if tenants == nil {
		tenants = map[string]any{}
	}
	count := pyfmt.ToInt(tenants["count"])
	per := pyfmt.ToInt(orAny(tenants["vnis_per_tenant"], 1))
	base := pyfmt.ToInt(orAny(tenants["vni_base"], 1010))
	step := pyfmt.ToInt(orAny(tenants["vni_step"], 100))
	rtBase := pyfmt.ToInt(orAny(tenants["rt_base"], 65000))
	pattern := pyfmt.Text(orAny(tenants["vrf_pattern"], "vrf-{tenant}"))
	plan := []any{}
	limit := count
	if limit > 6 {
		limit = 6
	}
	for index := 0; index < limit; index++ {
		name := fmt.Sprintf("t%02d", index+1)
		vnis := []any{}
		for offset := 0; offset < per; offset++ {
			vnis = append(vnis, base+index*step+offset)
		}
		plan = append(plan, map[string]any{
			"tenant": name,
			"vrf":    strings.ReplaceAll(pattern, "{tenant}", name),
			"vnis":   vnis,
			"rt":     fmt.Sprintf("%d:%d", rtBase+index, rtBase+index),
		})
	}
	var rtRange any
	if count > 0 {
		rtRange = fmt.Sprintf("%d-%d", rtBase, rtBase+count-1)
	}
	return map[string]any{
		"tenants":         count,
		"vni_total":       count * per,
		"vnis_per_tenant": per,
		"vrf_pattern":     pattern,
		"vni_plan":        plan,
		"rt_range":        rtRange,
		"quota_classes":   stringList(tenants["quota_classes"]),
		"qos_classes":     stringList(tenants["qos_classes"]),
		"isolation":       tenants["isolation"],
	}
}

func servicesOf(design map[string]any, gatesPath string) []any {
	known := gateIDs(gatesPath)
	rows := []any{}
	for _, service := range anyList(design["services"]) {
		row := anyMap(service)
		if row == nil {
			continue
		}
		gates := stringList(row["gates"])
		var missing []string
		if len(known) > 0 {
			for _, gate := range gates {
				if !known[gate] {
					missing = append(missing, gate)
				}
			}
			sort.Strings(missing)
		}
		rows = append(rows, map[string]any{
			"id":            row["id"],
			"title":         row["title"],
			"offers":        stringList(row["offers"]),
			"promise":       row["promise"],
			"gates":         gates,
			"missing_gates": missing,
		})
	}
	return rows
}

func gateIDs(path string) map[string]bool {
	raw := readFile(path)
	if raw == nil {
		if _, err := os.Stat(path); err != nil {
			return map[string]bool{}
		}
	}
	doc, err := artifact.Decode(raw)
	if err != nil {
		return map[string]bool{}
	}
	out := map[string]bool{}
	for _, row := range anyList(anyMap(doc)["gates"]) {
		if id := pyfmt.Text(anyMap(row)["id"]); id != "" {
			out[id] = true
		}
	}
	return out
}

func stagesOf(design map[string]any, nodes int) []any {
	node := anyMap(design["node"])
	rows := []any{}
	built := 0
	for _, stage := range anyList(design["stages"]) {
		row := anyMap(stage)
		if row == nil {
			continue
		}
		waveNodes := pyfmt.ToInt(row["nodes"])
		built += waveNodes
		rows = append(rows, map[string]any{
			"wave":  row["wave"],
			"nodes": waveNodes,
			"gpus":  waveNodes * pyfmt.ToInt(node["gpus"]),
			"built": built,
			"goal":  row["goal"],
		})
	}
	rows = append(rows, map[string]any{
		"wave":  "total",
		"nodes": built,
		"gpus":  built * pyfmt.ToInt(node["gpus"]),
		"built": built,
		"goal":  fmt.Sprintf("target %d nodes", nodes),
	})
	return rows
}

func layersOf(design map[string]any, practicesPath string) []any {
	catalog := map[string]map[string]any{}
	if practicesPath != "" {
		entries, err := practices.Load(practicesPath)
		if err == nil {
			for _, entry := range entries {
				catalog[entry.ID] = map[string]any{
					"tier":      entry.Tier,
					"authority": entry.Authority,
					"statement": entry.Statement,
					"lingo":     stringList(entry.Lingo),
					"gates":     entry.Enforce["gates"],
				}
			}
		}
	}
	rows := []any{}
	for _, layer := range anyList(design["layers"]) {
		row := anyMap(layer)
		if row == nil {
			continue
		}
		ids := stringList(row["practices"])
		resolved := map[string]any{}
		var missing []string
		if len(catalog) > 0 {
			for _, pid := range ids {
				if view, ok := catalog[pid]; ok {
					resolved[pid] = view
				} else {
					missing = append(missing, pid)
				}
			}
			sort.Strings(missing)
		}
		rows = append(rows, map[string]any{
			"id":        row["id"],
			"title":     row["title"],
			"notes":     stringList(row["notes"]),
			"practices": ids,
			"resolved":  resolved,
			"missing":   missing,
		})
	}
	return rows
}

func checksOf(model map[string]any) []any {
	bom := anyMap(model["bom"])
	node := anyMap(model["node"])
	view := anyMap(model["gate_view"])
	underlay := anyMap(model["underlay"])
	bisection := anyMap(model["bisection"])
	tenancy := anyMap(model["tenancy"])
	assumptions := anyMap(model["assumptions"])
	var gatesMissing []string
	seen := map[string]bool{}
	for _, service := range anyList(model["services"]) {
		for _, gate := range stringList(anyMap(service)["missing_gates"]) {
			if !seen[gate] {
				seen[gate] = true
				gatesMissing = append(gatesMissing, gate)
			}
		}
	}
	sort.Strings(gatesMissing)
	var practicesMissing []string
	seen = map[string]bool{}
	for _, layer := range anyList(model["layers"]) {
		for _, pid := range stringList(anyMap(layer)["missing"]) {
			if !seen[pid] {
				seen[pid] = true
				practicesMissing = append(practicesMissing, pid)
			}
		}
	}
	sort.Strings(practicesMissing)
	stages := anyList(model["stages"])
	built := 0
	if len(stages) > 0 {
		built = pyfmt.ToInt(anyMap(stages[len(stages)-1])["nodes"])
	}
	tier2 := pyfmt.ToInt(view["tier2_capacity"])
	gpus := pyfmt.ToInt(model["requested_gpus"])
	nodeGPUs := pyfmt.ToInt(node["gpus"])
	rails := pyfmt.ToInt(bom["rails"])
	nics := pyfmt.ToInt(node["nics"])
	nodes := pyfmt.ToInt(bom["nodes"])
	uplinksPerLeaf := pyfmt.ToInt(bom["uplinks_per_leaf"])
	uplinkMin := pyfmt.ToInt(bisection["uplink_min"])
	leafRadix := pyfmt.ToInt(underlay["leaf_radix"])
	transceivers := pyfmt.ToInt(bom["transceivers"])
	serverLinks := pyfmt.ToInt(bom["server_links"])
	uplinkLinks := pyfmt.ToInt(bom["uplink_links"])
	kwPerRack := pyfmt.ToFloat(bom["kw_per_rack"])
	cooling := pyfmt.Text(bom["cooling"])
	assumptionsOK := true
	for _, key := range AssumptionKeys {
		v := assumptions[key]
		if v == nil || pyfmt.Text(v) == "" {
			assumptionsOK = false
		}
	}
	coolingOK := false
	for _, name := range Cooling {
		if cooling == name {
			coolingOK = true
		}
	}
	tenants := pyfmt.ToInt(tenancy["tenants"])
	vniTotal := pyfmt.ToInt(tenancy["vni_total"])
	vnisPer := pyfmt.ToInt(tenancy["vnis_per_tenant"])
	return []any{
		map[string]any{
			"id":     "size.divides",
			"ok":     gpus%nodeGPUs == 0,
			"detail": fmt.Sprintf("%d GPUs / %d per node = %d nodes", gpus, nodeGPUs, nodes),
		},
		map[string]any{
			"id":     "capacity.headroom",
			"ok":     tier2 != 0 && tier2 >= nodes,
			"detail": fmt.Sprintf("%d nodes inside tier-2 capacity %d (%s GPUs)", nodes, tier2, commaInt(tier2*nodeGPUs)),
		},
		map[string]any{
			"id":     "tiers.two",
			"ok":     pyfmt.ToInt(view["tiers_needed"]) == 2,
			"detail": fmt.Sprintf("tiers needed: %v", view["tiers_needed"]),
		},
		map[string]any{
			"id":     "bisection.nonblocking",
			"ok":     pyfmt.PyBool(bisection["nonblocking"]),
			"detail": fmt.Sprintf("server side %s Gb/s against %s Gb/s of uplinks (1:%v target)", commaInt(pyfmt.ToInt(bisection["server_gbps"])), commaInt(pyfmt.ToInt(bisection["uplink_gbps"])), bisection["configured"]),
		},
		map[string]any{
			"id":     "uplink.budget",
			"ok":     uplinksPerLeaf >= uplinkMin,
			"detail": fmt.Sprintf("%d uplinks per leaf (minimum %d), half of radix %d", uplinksPerLeaf, uplinkMin, leafRadix),
		},
		map[string]any{
			"id": "rail.wiring",
			"ok": rails == nics,
			"detail": fmt.Sprintf("%d rails / %d NICs: %s", rails, nics,
				map[bool]string{true: "one NIC per GPU, rail optimised", false: "one rail per NIC (the request's NIC count, not one per GPU)"}[rails == nodeGPUs]),
		},
		map[string]any{
			"id":     "optics.count",
			"ok":     transceivers == 2*(serverLinks+uplinkLinks),
			"detail": fmt.Sprintf("%s transceivers for %s server links and %s uplink links", commaInt(transceivers), commaInt(serverLinks), commaInt(uplinkLinks)),
		},
		map[string]any{
			"id":     "power.assumptions",
			"ok":     assumptionsOK,
			"detail": fmt.Sprintf("assumed kW, replaced by %s", pyfmt.Text(assumptions["verify_with"])),
		},
		map[string]any{
			"id":     "cooling.selected",
			"ok":     coolingOK,
			"detail": fmt.Sprintf("%s kW per rack -> %s", pyfmt.PyStr(kwPerRack), cooling),
		},
		map[string]any{
			"id":     "stages.cover",
			"ok":     built == nodes,
			"detail": fmt.Sprintf("waves build %d of %d nodes", built, nodes),
		},
		map[string]any{
			"id":     "tenants.plan",
			"ok":     vniTotal == tenants*vnisPer && tenants > 0,
			"detail": fmt.Sprintf("%d tenants, %d VNIs, RTs %s", tenants, vniTotal, pyfmt.PyStr(tenancy["rt_range"])),
		},
		map[string]any{
			"id": "services.gates",
			"ok": len(gatesMissing) == 0,
			"detail": "service-layer SLAs are gated" +
				map[bool]string{true: "", false: "; missing: " + strings.Join(gatesMissing, ", ")}[len(gatesMissing) == 0],
		},
		map[string]any{
			"id": "practices.resolve",
			"ok": len(practicesMissing) == 0,
			"detail": "every layer cites a practice that exists" +
				map[bool]string{true: "", false: "; missing: " + strings.Join(practicesMissing, ", ")}[len(practicesMissing) == 0],
		},
	}
}

func totalsOf(model map[string]any) map[string]any {
	bom := anyMap(model["bom"])
	tenancy := anyMap(model["tenancy"])
	stages := anyList(model["stages"])
	waves := 0
	for _, stage := range stages {
		if pyfmt.Text(anyMap(stage)["wave"]) != "total" {
			waves++
		}
	}
	seen := map[string]bool{}
	practices := []string{}
	layers := anyList(model["layers"])
	for _, layer := range layers {
		for _, pid := range stringList(anyMap(layer)["practices"]) {
			if !seen[pid] {
				seen[pid] = true
				practices = append(practices, pid)
			}
		}
	}
	sort.Strings(practices)
	return map[string]any{
		"gpus":           bom["gpu_capacity"],
		"requested_gpus": model["requested_gpus"],
		"nodes":          bom["nodes"],
		"leaves":         bom["leaves"],
		"spines":         bom["spines"],
		"leafsets":       bom["leafsets"],
		"server_links":   bom["server_links"],
		"uplink_links":   bom["uplink_links"],
		"transceivers":   bom["transceivers"],
		"racks":          bom["racks"],
		"kw_it":          bom["kw_it"],
		"kw_facility":    bom["kw_facility"],
		"cooling":        bom["cooling"],
		"tenants":        tenancy["tenants"],
		"vnis":           tenancy["vni_total"],
		"waves":          waves,
		"practices":      practices,
		"layers":         len(layers),
	}
}

// Summarize is the one-line verdict of the sheet.
func Summarize(model map[string]any) string {
	totals := anyMap(model["totals"])
	bom := anyMap(model["bom"])
	var fails []string
	for _, check := range anyList(model["checks"]) {
		if !pyfmt.PyBool(anyMap(check)["ok"]) {
			fails = append(fails, pyfmt.Text(anyMap(check)["id"]))
		}
	}
	failText := "none"
	if len(fails) > 0 {
		failText = strings.Join(fails, ", ")
	}
	return fmt.Sprintf("%s: %s GPUs -> %s nodes, %d leaf sets x %d rails = %d leaf switches, %d spines, %s server links, %s uplinks, %d tenants / %d VNIs, %s kW IT (%s), checks failed: %s",
		pyfmt.Text(model["id"]), commaInt(pyfmt.ToInt(totals["requested_gpus"])), commaInt(pyfmt.ToInt(totals["nodes"])),
		pyfmt.ToInt(totals["leafsets"]), pyfmt.ToInt(bom["rails"]), pyfmt.ToInt(totals["leaves"]), pyfmt.ToInt(totals["spines"]),
		commaInt(pyfmt.ToInt(totals["server_links"])), commaInt(pyfmt.ToInt(totals["uplink_links"])),
		pyfmt.ToInt(totals["tenants"]), pyfmt.ToInt(totals["vnis"]), commaFloat(pyfmt.ToFloat(totals["kw_it"])),
		pyfmt.Text(totals["cooling"]), failText)
}

// Mesh is the leaf-spine mesh as a reader checks it: reach, links per pair,
// ECMP width. A leaf spends uplinksPerLeaf ports up and a spine spends its whole
// radix on leaf links, so reach and links-per-pair are different numbers and
// must never be printed as one.
func Mesh(bom map[string]any) map[string]any {
	leaves := pyfmt.ToInt(bom["leaves"])
	spines := pyfmt.ToInt(bom["spines"])
	uplinks := pyfmt.ToInt(bom["uplinks_per_leaf"])
	reach := min(spines, uplinks)
	possible := leaves * spines
	lit := leaves * reach
	meshPct := 0
	if possible != 0 {
		meshPct = int(pyfmt.PyRound(float64(100*lit)/float64(possible), 0))
	}
	linksPerPair := 1
	if spines != 0 && uplinks >= spines {
		linksPerPair = uplinks / spines
	}
	unlit := spines - reach
	if unlit < 0 {
		unlit = 0
	}
	return map[string]any{
		"leaves":           leaves,
		"spines":           spines,
		"uplinks_per_leaf": uplinks,
		"reach":            reach,
		"lit_pairs":        lit,
		"possible_pairs":   possible,
		"mesh_pct":         meshPct,
		"links_per_pair":   linksPerPair,
		"unlit_spines":     unlit,
	}
}

// Describe is the terminal view of the sheet, top to bottom.
func Describe(model map[string]any) string {
	bom := anyMap(model["bom"])
	node := anyMap(model["node"])
	underlay := anyMap(model["underlay"])
	mesh := Mesh(bom)
	lines := []string{
		fmt.Sprintf("# %s  [%s]", pyfmt.Text(model["title"]), pyfmt.Text(model["id"])),
		Summarize(model),
		"",
		"Bill of materials:",
		fmt.Sprintf("  GPUs requested        %s (capacity %s)", commaInt(pyfmt.ToInt(model["requested_gpus"])), commaInt(pyfmt.ToInt(bom["gpu_capacity"]))),
		fmt.Sprintf("  Nodes                 %s x %d GPUs, %d NICs at %d Gb/s", commaInt(pyfmt.ToInt(bom["nodes"])), pyfmt.ToInt(node["gpus"]), pyfmt.ToInt(node["nics"]), pyfmt.ToInt(node["nic_gbps"])),
		fmt.Sprintf("  Leaf sets             %d x %d nodes, one rail", pyfmt.ToInt(bom["leafsets"]), pyfmt.ToInt(bom["nodes_per_leafset"])),
		fmt.Sprintf("  Leaf switches         %d (%d rails)", pyfmt.ToInt(bom["leaves"]), pyfmt.ToInt(bom["rails"])),
		fmt.Sprintf("  Spine switches        %d (radix %d)", pyfmt.ToInt(bom["spines"]), pyfmt.ToInt(underlay["spine_radix"])),
		fmt.Sprintf("  Server links          %s", commaInt(pyfmt.ToInt(bom["server_links"]))),
		fmt.Sprintf("  Uplink links          %s (%d per leaf)", commaInt(pyfmt.ToInt(bom["uplink_links"])), pyfmt.ToInt(bom["uplinks_per_leaf"])),
		fmt.Sprintf("  Fabric mesh             each leaf reaches %d of %d spines (%d%% of pairs), %d link per pair, ECMP width %d",
			pyfmt.ToInt(mesh["reach"]), pyfmt.ToInt(mesh["spines"]), pyfmt.ToInt(mesh["mesh_pct"]), pyfmt.ToInt(mesh["links_per_pair"]), pyfmt.ToInt(mesh["uplinks_per_leaf"])),
		fmt.Sprintf("  Transceivers          %s", commaInt(pyfmt.ToInt(bom["transceivers"]))),
		fmt.Sprintf("  Racks                 %d at %s kW -> %s", pyfmt.ToInt(bom["racks"]), pyfmt.PyStr(pyfmt.ToFloat(bom["kw_per_rack"])), pyfmt.Text(bom["cooling"])),
		fmt.Sprintf("  IT load               %s kW; facility %s kW", commaFloat(pyfmt.ToFloat(bom["kw_it"])), commaFloat(pyfmt.ToFloat(bom["kw_facility"]))),
		"",
		"Layers:",
	}
	for index, layer := range anyList(model["layers"]) {
		row := anyMap(layer)
		lines = append(lines, fmt.Sprintf("  %d. %s  (%d practices)", index+1, pyfmt.Text(row["title"]), len(stringList(row["practices"]))))
	}
	for _, check := range anyList(model["checks"]) {
		row := anyMap(check)
		mark := "ok"
		if !pyfmt.PyBool(row["ok"]) {
			mark = "FAIL"
		}
		lines = append(lines, fmt.Sprintf("  [%s] %s: %s", mark, pyfmt.Text(row["id"]), pyfmt.Text(row["detail"])))
	}
	return strings.Join(lines, "\n")
}

// RenderMarkdown is `docs/dc9k-9000.md`: the sheet on one page, top to bottom.
func RenderMarkdown(model map[string]any) string {
	bom := anyMap(model["bom"])
	node := anyMap(model["node"])
	underlay := anyMap(model["underlay"])
	view := anyMap(model["gate_view"])
	headroomGPUs := pyfmt.ToInt(view["tier2_capacity"]) * pyfmt.ToInt(node["gpus"])
	mesh := Mesh(bom)
	lines := []string{
		fmt.Sprintf("# %s", pyfmt.Text(model["title"])),
		"",
		fmt.Sprintf("Design id `%s`. Generated by "+
			"[`scripts/gen_docs.sh`](../scripts/gen_docs.sh) from "+
			"[`config/designs/%s.json`](../config/designs/%s.json); "+
			"regenerate with `make gen-docs`. Nothing here is measured: it is a build "+
			"sheet, and the last section is how each layer gets proven.",
			pyfmt.Text(model["id"]), pyfmt.Text(model["id"]), pyfmt.Text(model["id"])),
		"",
	}
	lines = append(lines, nodeParagraph(model)...)
	lines = append(lines,
		"",
		"## Bill of materials",
		"",
		"| layer | quantity | derived from |",
		"| --- | --- | --- |",
		fmt.Sprintf("| GPUs requested | %s | sale |", commaInt(pyfmt.ToInt(model["requested_gpus"]))),
		fmt.Sprintf("| GPU capacity built | %s | nodes x %d |", commaInt(pyfmt.ToInt(bom["gpu_capacity"])), pyfmt.ToInt(node["gpus"])),
		fmt.Sprintf("| Nodes | %s | ceil(GPUs / %d) |", commaInt(pyfmt.ToInt(bom["nodes"])), pyfmt.ToInt(node["gpus"])),
		fmt.Sprintf("| Leaf sets | %d | ceil(nodes / %d) |", pyfmt.ToInt(bom["leafsets"]), pyfmt.ToInt(bom["nodes_per_leafset"])),
		fmt.Sprintf("| Leaf switches | %d | rails (%d) x leaf sets |", pyfmt.ToInt(bom["leaves"]), pyfmt.ToInt(bom["rails"])),
		fmt.Sprintf("| Spine switches | %d | leaves x %d / radix %d |", pyfmt.ToInt(bom["spines"]), pyfmt.ToInt(bom["uplinks_per_leaf"]), pyfmt.ToInt(underlay["spine_radix"])),
		fmt.Sprintf("| Server links | %s | nodes x %d NICs |", commaInt(pyfmt.ToInt(bom["server_links"])), pyfmt.ToInt(node["nics"])),
		fmt.Sprintf("| Uplink links | %s | leaves x %d |", commaInt(pyfmt.ToInt(bom["uplink_links"])), pyfmt.ToInt(bom["uplinks_per_leaf"])),
		fmt.Sprintf("| Leaf-spine reach | %d of %d spines per leaf (%s of %s pairs, %d%%) | %d link%s per leaf-spine pair; ECMP width %d per leaf |",
			pyfmt.ToInt(mesh["reach"]), pyfmt.ToInt(mesh["spines"]), commaInt(pyfmt.ToInt(mesh["lit_pairs"])), commaInt(pyfmt.ToInt(mesh["possible_pairs"])), pyfmt.ToInt(mesh["mesh_pct"]),
			pyfmt.ToInt(mesh["links_per_pair"]), map[bool]string{true: "s", false: ""}[pyfmt.ToInt(mesh["links_per_pair"]) != 1], pyfmt.ToInt(mesh["uplinks_per_leaf"])),
		fmt.Sprintf("| Transceivers | %s | two ends per link |", commaInt(pyfmt.ToInt(bom["transceivers"]))),
		fmt.Sprintf("| Racks | %d | nodes / %d per rack |", pyfmt.ToInt(bom["racks"]), pyfmt.ToInt(bom["nodes_per_rack"])),
		fmt.Sprintf("| IT load | %s kW | **assumption** %s kW per node |", commaF0(pyfmt.ToFloat(bom["kw_it"])), nodeKW(model)),
		fmt.Sprintf("| Facility load | %s kW | IT x PUE (assumption) |", commaF0(pyfmt.ToFloat(bom["kw_facility"]))),
		fmt.Sprintf("| Cooling | %s | %s kW/rack vs the air ceiling |", pyfmt.Text(bom["cooling"]), commaF0(pyfmt.ToFloat(bom["kw_per_rack"]))),
		"",
		fmt.Sprintf("The gate view of the same fabric (`radix.clos_plan`) reports "+
			"**%v leaf sets, %v spine switches (the arithmetic minimum: one link "+
			"per leaf-spine pair; a production plane runs >= 2 per leaf, which is what "+
			"`topo.uplink_min` gates) and tier-2 capacity %s nodes** at "+
			"radix %d. %s",
			view["leaves_needed"], view["spines_needed"], commaInt(pyfmt.ToInt(view["tier2_capacity"])), pyfmt.ToInt(underlay["leaf_radix"]), pyfmt.Text(view["note"])),
		"",
		fmt.Sprintf("The mesh is stated, not assumed: each leaf reaches %d of "+
			"%d spines (%d%% of the possible leaf-spine pairs), "+
			"carrying %d link per pair, for an ECMP width of "+
			"%d per leaf. Where the spine count exceeds a leaf's "+
			"uplink budget, %d spines per leaf are unreachable and the mesh "+
			"is partial by construction; where it does not, a leaf-spine pair is a multi-link "+
			"LAG, so lit links and lit pairs are different numbers. Bisection and uplink width "+
			"are gates, not adjectives: `topo.oversubscription`, `topo.uplink_min` and "+
			"`topo.leaf_uplink_budget` fail the fabric when the switches report otherwise.",
			pyfmt.ToInt(mesh["reach"]), pyfmt.ToInt(mesh["spines"]), pyfmt.ToInt(mesh["mesh_pct"]), pyfmt.ToInt(mesh["links_per_pair"]), pyfmt.ToInt(mesh["uplinks_per_leaf"]), pyfmt.ToInt(mesh["unlit_spines"])),
		"",
		"## Headroom and the radix choice",
		"",
		"| radix | platform | nodes/set | sets | leaves | spines | tier2 nodes | GPUs | fit |",
		"| --- | --- | --- | --- | --- | --- | --- | --- | --- |",
	)
	for _, row := range anyList(model["alternatives"]) {
		alt := anyMap(row)
		lines = append(lines, fmt.Sprintf("| %d | %s | %d | %d | %d | %d | %s | %s | %s |",
			pyfmt.ToInt(alt["radix"]), orDash(alt["platform"]), pyfmt.ToInt(alt["nodes_per_leafset"]),
			pyfmt.ToInt(alt["leafsets"]), pyfmt.ToInt(alt["leaves"]), pyfmt.ToInt(alt["spines"]),
			commaInt(pyfmt.ToInt(alt["tier2_capacity"])), commaInt(pyfmt.ToInt(alt["tier2_gpu_capacity"])),
			map[bool]string{true: "yes", false: "no"}[pyfmt.PyBool(alt["fits_at_tier2"])]))
	}
	lines = append(lines,
		"",
		fmt.Sprintf("The fabric at radix %d is "+
			"**non-blocking %v:1**, two hops, and it stops "+
			"at the pod: %s nodes is %s GPUs of "+
			"switch, so a %s-GPU offer buys about %.1fx headroom and keeps ECMP breadth. "+
			"%s The radix is not read from a datasheet: "+
			"`topo.two_tier_capacity` and `topo.leaf_uplink_budget` fail the fabric when the "+
			"switches report something else (see [*Sizing and limits*](sizing-limits.md)).",
			pyfmt.ToInt(underlay["leaf_radix"]), orAny(underlay["oversubscription"], 1),
			commaInt(pyfmt.ToInt(view["tier2_capacity"])), commaInt(headroomGPUs),
			commaInt(pyfmt.ToInt(model["requested_gpus"])), float64(headroomGPUs)/float64(pyfmt.ToInt(model["requested_gpus"])),
			radixSentence(model)),
		"",
	)
	lines = append(lines, layerSections(model)...)
	lines = append(lines, tenantSection(model)...)
	lines = append(lines, serviceSection(model)...)
	lines = append(lines, stageSection(model)...)
	lines = append(lines, opsSection(model)...)
	lines = append(lines, assumptionSection(model)...)
	lines = append(lines, "## Checks", "", "| check | result |", "| --- | --- |")
	for _, check := range anyList(model["checks"]) {
		row := anyMap(check)
		mark := "ok"
		if !pyfmt.PyBool(row["ok"]) {
			mark = "FAIL"
		}
		lines = append(lines, fmt.Sprintf("| `%s` | %s: %s |", pyfmt.Text(row["id"]), mark, cell(pyfmt.Text(row["detail"]))))
	}
	lines = append(lines,
		"",
		"Generated pages are asserted equal to their generators by `go test ./internal/design`,",
		"so a sheet that drifts from the code fails the suite.",
		"",
	)
	return strings.Join(lines, "\n")
}

func nodeKW(model map[string]any) string {
	return gFmt(pyfmt.ToFloat(anyMap(model["assumptions"])["per_node_kw"]))
}

func layerSections(model map[string]any) []string {
	lines := []string{}
	for index, layer := range anyList(model["layers"]) {
		row := anyMap(layer)
		lines = append(lines, fmt.Sprintf("## %d. %s", index+1, pyfmt.Text(row["title"])), "")
		for _, note := range stringList(row["notes"]) {
			lines = append(lines, "- "+note)
		}
		lines = append(lines,
			"",
			"| practice | tier | judged by | authority | fails on |",
			"| --- | --- | --- | --- | --- |",
		)
		resolved := anyMap(row["resolved"])
		for _, pid := range stringList(row["practices"]) {
			view := anyMap(resolved[pid])
			if view == nil {
				lines = append(lines, fmt.Sprintf("| `%s` | - | - | - | **not in the catalog** |", pid))
				continue
			}
			gates := ""
			for i, gate := range stringList(view["gates"]) {
				if i > 0 {
					gates += ", "
				}
				gates += fmt.Sprintf("`%s`", gate)
			}
			if gates == "" {
				gates = "prose and measurement only"
			}
			lingo := stringList(view["lingo"])
			if len(lingo) > 6 {
				lingo = lingo[:6]
			}
			lines = append(lines, fmt.Sprintf("| `%s` | %s | %s | `%s` | %s |",
				pid, pyfmt.Text(view["tier"]), cell(strings.Join(lingo, ", ")), pyfmt.Text(view["authority"]), gates))
		}
		lines = append(lines, "")
	}
	return lines
}

func tenantSection(model map[string]any) []string {
	tenancy := anyMap(model["tenancy"])
	quota := []string{}
	for _, row := range stringList(tenancy["quota_classes"]) {
		quota = append(quota, "`"+row+"`")
	}
	qos := []string{}
	for _, row := range stringList(tenancy["qos_classes"]) {
		qos = append(qos, "`"+row+"`")
	}
	lines := []string{
		"## Tenant model",
		"",
		fmt.Sprintf("%d tenants, %d VNIs, VRF pattern `%s`, route targets `%s`. %s",
			pyfmt.ToInt(tenancy["tenants"]), pyfmt.ToInt(tenancy["vni_total"]), pyfmt.Text(tenancy["vrf_pattern"]),
			pyfmt.Text(tenancy["rt_range"]), pyfmt.Text(tenancy["isolation"])),
		"Quota classes: " + strings.Join(quota, ", ") + ". QoS classes: " + strings.Join(qos, ", ") + ".",
		"",
		"| tenant | VRF | VNIs | RT import:export |",
		"| --- | --- | --- | --- |",
	}
	for _, row := range anyList(tenancy["vni_plan"]) {
		plan := anyMap(row)
		vnis := []string{}
		for _, vni := range anyList(plan["vnis"]) {
			vnis = append(vnis, pyfmt.Text(vni))
		}
		lines = append(lines, fmt.Sprintf("| `%s` | `%s` | %s | `%s` |",
			pyfmt.Text(plan["tenant"]), pyfmt.Text(plan["vrf"]), strings.Join(vnis, ", "), pyfmt.Text(plan["rt"])))
	}
	lines = append(lines,
		"",
		fmt.Sprintf("Only the first %d tenants are listed: the plan is arithmetic, so "+
			"the allocation table is generated, not negotiated. Isolation is proved by",
			len(anyList(tenancy["vni_plan"]))),
		"[*Multitenancy*](multitenant.md): `tenancy.l2_separation`, `tenancy.rt_isolation`,",
		"`overlay.tenant_membership` and the multitenant bench (`benches/multitenant.sh`),",
		"which measures cross-VNI reachability and the egress shape, and by",
		"[*Tenant noisy neighbour*](runbooks/03-tenant-noisy-neighbour.md).",
		"",
	)
	return lines
}

func serviceSection(model map[string]any) []string {
	lines := []string{
		"## Service layers",
		"",
		fmt.Sprintf("The same silicon sells %s products, and each "+
			"one needs a different number to be",
			numberWord(len(anyList(model["services"])))),
		"true. The gates named below are the ones the acceptance run must turn green for that",
		"offer, so an SLA is a number an operator can fail, not a paragraph.",
		"",
		"| layer | offers | promise | gates that carry the SLA |",
		"| --- | --- | --- | --- |",
	}
	for _, service := range anyList(model["services"]) {
		row := anyMap(service)
		gates := []string{}
		for _, gate := range stringList(row["gates"]) {
			gates = append(gates, "`"+gate+"`")
		}
		gateText := strings.Join(gates, ", ")
		missing := stringList(row["missing_gates"])
		if len(missing) > 0 {
			gateText += " **MISSING: " + strings.Join(missing, ", ") + "**"
		}
		lines = append(lines, fmt.Sprintf("| %s | %s | %s | %s |",
			pyfmt.Text(row["title"]), cell(strings.Join(stringList(row["offers"]), "; ")), cell(pyfmt.Text(row["promise"])), gateText))
	}
	lines = append(lines,
		"",
		"Occupancy is a gate, not a hope: `gpu.occupant_zero` refuses a benchmark on silicon",
		"that is serving someone else, which is what makes a GPUaaS number quotable (see",
		"[*Collectives*](collectives.md)).",
		"",
	)
	return lines
}

func stageSection(model map[string]any) []string {
	bom := anyMap(model["bom"])
	lines := []string{
		"## Staging",
		"",
		fmt.Sprintf("Nobody commissions %s nodes at once. Each wave has to prove "+
			"the layer above it",
			commaInt(pyfmt.ToInt(bom["nodes"]))),
		"before the next one is cabled, and each wave is a commissioning package (the `fab",
		"exec` gate) with its own checklist and acceptance signature.",
		"",
		"| wave | nodes | GPUs | cumulative | goal |",
		"| --- | --- | --- | --- | --- |",
	}
	for _, stage := range anyList(model["stages"]) {
		row := anyMap(stage)
		lines = append(lines, fmt.Sprintf("| %s | %s | %s | %s | %s |",
			pyfmt.Text(row["wave"]), commaInt(pyfmt.ToInt(row["nodes"])), commaInt(pyfmt.ToInt(row["gpus"])),
			commaInt(pyfmt.ToInt(row["built"])), cell(pyfmt.Text(row["goal"]))))
	}
	lines = append(lines, "")
	return lines
}

func opsSection(model map[string]any) []string {
	ops := anyMap(model["operations"])
	lines := []string{
		"## How this sheet gets proven",
		"",
		"The build sheet makes claims; the phases turn them into verdicts. Every claim above",
		"maps to a gate, and the acceptance run is the commissioning gate: two witness runs, a",
		fmt.Sprintf("%d-minute soak, and a promoted baseline.", pyfmt.ToInt(orAny(ops["burnin_minutes"], 60))),
		"",
		"```sh",
	}
	for _, row := range stringList(ops["commands"]) {
		if strings.HasPrefix(row, "fab ") {
			row = row[3:]
		}
		lines = append(lines, strings.TrimSpace("fab "+row))
	}
	lines = append(lines,
		"```",
		"",
		fmt.Sprintf("Soak window: %s. Exit codes are the interface: `0` accepted,",
			pyfmt.Text(ops["soak_window"])),
		"`1` incomplete (evidence missing), `2` rejected (a blocking gate failed), `3` the tool",
		"could not run. See [*Fabric model*](fabric-models.md) for the artifact layout and",
		"[*References*](references.md) for the authorities behind the thresholds.",
		"",
		"Read the sheet and the catalog on a box with no fabric in it:",
		"",
		"```sh",
		"fab practices",
		fmt.Sprintf("fab design --designs config/designs/%s.json", pyfmt.Text(model["id"])),
		fmt.Sprintf("fab design --designs config/designs/%s.json --out docs/%s.md", pyfmt.Text(model["id"]), pyfmt.Text(model["id"])),
		"```",
		"",
	)
	return lines
}

func assumptionSection(model map[string]any) []string {
	asm := anyMap(model["assumptions"])
	return []string{
		"## Assumptions on this page",
		"",
		"These are planning figures, not measurements. Each names the census key that replaces",
		"it, so the first built node turns the page into evidence:",
		"",
		fmt.Sprintf("- power per node **%s kW**, replaced by `%s` from "+
			"`probes/facts.sh`;",
			gFmt(pyfmt.ToFloat(asm["per_node_kw"])), pyfmt.Text(asm["verify_with"])),
		fmt.Sprintf("- air-cooling ceiling **%s kW per rack** and DLC "+
			"threshold **%s kW**;",
			gFmt(pyfmt.ToFloat(asm["air_ceiling_kw_per_rack"])), gFmt(pyfmt.ToFloat(asm["dlc_threshold_kw_per_rack"]))),
		fmt.Sprintf("- PUE **%s**, which is a facility property, not a fabric one;", gFmt(pyfmt.ToFloat(asm["pue"]))),
		"- " + pyfmt.Text(asm["note"]),
		"",
	}
}

var speedRe = regexp.MustCompile(`\d+\s*x\s*(\d+G)`)

func radixSentence(model map[string]any) string {
	rows := anyList(model["alternatives"])
	var selected, narrow map[string]any
	widest := map[string]any{}
	for _, row := range rows {
		alt := anyMap(row)
		if alt == nil {
			continue
		}
		if pyfmt.Text(alt["note"]) == "selected" && selected == nil {
			selected = alt
		}
		if !pyfmt.PyBool(alt["fits_at_tier2"]) && narrow == nil {
			narrow = alt
		}
		if pyfmt.ToInt(alt["radix"]) > pyfmt.ToInt(widest["radix"]) {
			widest = alt
		}
	}
	var parts []string
	if narrow != nil {
		parts = append(parts, fmt.Sprintf("Radix %d needs a super-spine tier at this size", pyfmt.ToInt(narrow["radix"])))
	}
	if selected != nil && pyfmt.ToInt(widest["radix"]) > pyfmt.ToInt(selected["radix"]) {
		ratio := float64(pyfmt.ToInt(widest["tier2_capacity"])) / float64(max(pyfmt.ToInt(selected["tier2_capacity"]), 1))
		verb := map[int]string{2: "doubles", 4: "quadruples"}[int(ratio)]
		headroom := fmt.Sprintf("buys %.1fx the headroom", ratio)
		if verb != "" {
			headroom = verb + " headroom"
		}
		speed := platformSpeed(selected)
		cost := " and doubles the port budget per switch"
		if speed != "" {
			cost = fmt.Sprintf(" and costs %d x %s per switch", pyfmt.ToInt(widest["radix"])/2, speed)
		}
		parts = append(parts, fmt.Sprintf("radix %d %s%s", pyfmt.ToInt(widest["radix"]), headroom, cost))
	}
	if len(parts) == 0 {
		return "No alternative radix fits at this size."
	}
	sentence := strings.Join(parts, "; ")
	return strings.ToUpper(sentence[:1]) + sentence[1:] + "."
}

func platformSpeed(row map[string]any) string {
	found := speedRe.FindStringSubmatch(pyfmt.Text(row["platform"]))
	if found == nil {
		return ""
	}
	return found[1]
}

func nodeParagraph(model map[string]any) []string {
	node := anyMap(model["node"])
	bom := anyMap(model["bom"])
	perGPU := pyfmt.ToInt(bom["rails"]) == pyfmt.ToInt(node["gpus"])
	shape := "shape this request describes"
	if perGPU {
		shape = "repo's own rail-optimised shape"
	}
	lines := []string{
		"The node is the " + shape + " (see",
		"[`docs/hardware-matrix.md`](hardware-matrix.md) and",
		"[*Best practices*](best-practices.md)): ",
	}
	if perGPU {
		lines[len(lines)-1] += fmt.Sprintf("%d GPUs on one baseboard, %d NICs, one NIC per", pyfmt.ToInt(node["gpus"]), pyfmt.ToInt(node["nics"]))
	} else {
		lines[len(lines)-1] += fmt.Sprintf("%d GPUs, %d NICs at %d Gb/s, so the fabric is", pyfmt.ToInt(node["gpus"]), pyfmt.ToInt(node["nics"]), pyfmt.ToInt(node["nic_gbps"]))
	}
	if perGPU {
		lines = append(lines, fmt.Sprintf("GPU behind the same PCIe switch, so the fabric is %d rails and every leaf set carries", pyfmt.ToInt(bom["rails"])))
	} else {
		lines = append(lines, fmt.Sprintf("%d rails - not one NIC per GPU, so every leaf set carries", pyfmt.ToInt(bom["rails"])))
	}
	lines = append(lines, "`radix / 2` nodes on one rail.")
	cluster := strings.TrimSpace(pyfmt.Text(node["cluster_plane"]))
	if cluster != "" {
		lines = append(lines, fmt.Sprintf("The node's other plane, as the request states it: %s.", cluster))
	}
	return lines
}

func numberWord(count int) string {
	words := map[int]string{
		1: "one", 2: "two", 3: "three", 4: "four", 5: "five",
		6: "six", 7: "seven", 8: "eight", 9: "nine", 10: "ten",
	}
	if word, ok := words[count]; ok {
		return word
	}
	return strconv.Itoa(count)
}

func cell(text string) string {
	return strings.ReplaceAll(text, "|", "/")
}

func orDash(v any) string {
	if v == nil || pyfmt.Text(v) == "" {
		return "-"
	}
	return pyfmt.Text(v)
}

func commaInt(v int) string {
	return commas(strconv.Itoa(v))
}

func commaFloat(v float64) string {
	return commas(pyfmt.PyStr(v))
}

func commaF0(v float64) string {
	return commas(strconv.FormatFloat(v, 'f', 0, 64))
}

func commas(text string) string {
	neg := strings.HasPrefix(text, "-")
	if neg {
		text = text[1:]
	}
	dot := strings.Index(text, ".")
	intPart, fracPart := text, ""
	if dot >= 0 {
		intPart, fracPart = text[:dot], text[dot:]
	}
	var out []byte
	for i, c := range intPart {
		if i > 0 && (len(intPart)-i)%3 == 0 {
			out = append(out, ',')
		}
		out = append(out, byte(c))
	}
	if neg {
		return "-" + string(out) + fracPart
	}
	return string(out) + fracPart
}

func gFmt(v float64) string {
	return strconv.FormatFloat(v, 'g', 6, 64)
}
