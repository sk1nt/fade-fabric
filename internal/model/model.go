// Package model merges the per-target artifacts with the inventory into one
// description of the whole fabric, and renders the narrative that describes it.
//
// `fab map` writes one artifact per target, because a box can only describe
// itself over a shell. A fabric is not a list of boxes: the interesting numbers
// are the ones that only exist between two of them. Nothing is inferred across
// targets, and a gap is a finding, never a zero.
//
// The byte contract is the same as every other band-C module: the model is a
// generic map[string]any so artifact.Encode reproduces `json.dumps(...,
// indent=2, sort_keys=True)` exactly, and every number a Python f-string would
// interpolate goes through pyfmt so the prose cannot drift from the artifact.
package model

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/sk1nt/fade-fabric/internal/artifact"
	"github.com/sk1nt/fade-fabric/internal/jsonx"
	"github.com/sk1nt/fade-fabric/internal/pyfmt"
	"github.com/sk1nt/fade-fabric/internal/spec"
)

// Schema is the model's schema tag, the same string the Python module emits.
const Schema = "fade-fabric.model.v1"

// num is a sysfs or `ip` field as a number, or nil when the box stated no
// value. NIC speeds arrive as strings, and -1, "" and "0" all mean "no
// transceiver information", which is a fact about the box, not a zero-bandwidth
// link.
func num(value any) *float64 {
	text := strings.TrimSpace(pyStr(value))
	if value == nil {
		text = ""
	}
	if text == "" {
		return nil
	}
	number, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return nil
	}
	if number <= 0 {
		return nil
	}
	return &number
}

// gbps is the interface speed in Gb/s: sysfs reports Mbps.
func gbps(row map[string]any) *float64 {
	speed := num(row["speed"])
	if speed == nil {
		return nil
	}
	out := *speed / 1000
	return &out
}

// activeNics returns the interfaces that are up, carrying carrier, with a speed
// the box will state.
func activeNics(topo map[string]any, target string) []any {
	out := []any{}
	nics := jsonx.List(jsonx.Map(topo["nics"])[target])
	for _, row := range jsonx.List(nics) {
		r := jsonx.Map(row)
		speed := gbps(r)
		if speed == nil {
			continue
		}
		state := strings.ToLower(pyfmt.Text(r["operstate"]))
		if state != "up" && state != "unknown" {
			continue
		}
		carrier := pyfmt.Text(r["carrier"])
		if carrier != "" && carrier != "1" {
			continue
		}
		out = append(out, map[string]any{
			"ifname": r["ifname"],
			"gbps":   *speed,
			"mtu":    deref(num(r["mtu"])),
		})
	}
	return out
}

// accelerator is the accelerator link fabric inside a node: NVLink, xGMI, or
// neither.
func accelerator(node map[string]any) map[string]any {
	for _, kind := range []string{"nvlink", "xgmi"} {
		row := jsonx.Map(node[kind])
		if pyfmt.ToInt(row["gpus"]) != 0 {
			return map[string]any{
				"kind":       kind,
				"gpus":       getOr(row["gpus"], 0),
				"min_fanout": getOr(row["min_fanout"], 0),
				"full_mesh":  pyBool(row["full_mesh"]),
			}
		}
	}
	return map[string]any{"kind": "none", "gpus": 0, "min_fanout": 0, "full_mesh": false}
}

// node describes one node, only by what this target's artifacts state.
func node(target spec.Target, artifacts map[string]any) map[string]any {
	topo := jsonx.Map(artifacts["topo"])
	overlayModel := jsonx.Map(artifacts["overlay"])
	dpuModel := jsonx.Map(artifacts["dpu"])
	tenancyModel := jsonx.Map(artifacts["tenancy"])
	nodeRow := jsonx.Map(jsonx.Map(topo["nodes"])[target.Name])
	rails := jsonx.Map(nodeRow["rails"])
	nics := activeNics(topo, target.Name)
	var vtep map[string]any
	for _, row := range jsonx.List(overlayModel["vteps"]) {
		r := jsonx.Map(row)
		if pyfmt.Text(r["target"]) == target.Name {
			vtep = r
			break
		}
	}
	// Rail bandwidth is the fabric-facing number: the NICs a GPU can actually
	// reach. The interface sum is the fallback, and it stays labelled as such.
	railGbps := deref(num(rails["aggregate_node_gbps"]))
	interfaceGbps := 0.0
	hasNics := false
	for _, nic := range nics {
		interfaceGbps += jsonx.Map(nic)["gbps"].(float64)
		hasNics = true
	}
	// sum([]) in Python is the int 0, not 0.0, and the artifact must keep that
	// distinction: a node with no NICs reports an integer zero.
	var interfaceOut any = interfaceGbps
	if !hasNics {
		interfaceOut = 0
	}
	basis := "none"
	if railGbps != nil {
		basis = "rails"
	} else if interfaceGbps > 0 {
		basis = "interfaces"
	}
	vnis := []any{}
	vrfs := []any{}
	if vtep != nil {
		vnis = sortedNumeric(jsonx.List(vtep["vnis"]))
		vrfs = sortedStrings(jsonx.List(vtep["vrfs"]))
	}
	tenantNames := []string{}
	seen := map[string]bool{}
	for _, row := range jsonx.List(tenancyModel["tenants"]) {
		name := pyfmt.Text(jsonx.Map(row)["name"])
		if name != "" && !seen[name] {
			seen[name] = true
			tenantNames = append(tenantNames, name)
		}
	}
	sort.Strings(tenantNames)
	return map[string]any{
		"name":                  target.Name,
		"host":                  target.Host,
		"fabric":                target.Fabric,
		"roles":                 stringsToAny(target.Roles),
		"groups":                stringsToAny(target.Groups),
		"transport":             target.Transport,
		"vendor":                orElse(nodeRow["vendor"], nilIfEmptyStr(target.Vendor)),
		"gpus":                  getOr(nodeRow["gpu_count"], 0),
		"gpus_per_root_complex": getOr(nodeRow["max_gpus_per_root_complex"], 0),
		"pcie": map[string]any{
			"width": getOr(nodeRow["min_pcie_width"], 0),
			"gen":   getOr(nodeRow["min_pcie_gen"], 0),
		},
		"numa_nodes":        getOr(nodeRow["numa_nodes"], []any{}),
		"accelerator_links": accelerator(nodeRow),
		"rails":             rails,
		"nics":              nics,
		"rail_gbps":         railGbps,
		"interface_gbps":    interfaceOut,
		"bandwidth_basis":   basis,
		"vtep":              vtep != nil,
		"vnis":              vnis,
		"vrfs":              vrfs,
		"vrf":               target.Expect["vrf"],
		"tenants":           textsToAny(tenantNames),
		"dpu_devices":       len(jsonx.List(dpuModel["devices"])),
		"switch_ports":      []any{},
	}
}

// switches is the switch inventory merged across every target's topo, with the
// nodes hanging off it. Two captures of the same switch produce the same row
// twice; the merge keeps one and records which targets captured it.
func switches(tops []map[string]any, links []any) map[string]any {
	out := map[string]any{}
	for _, topo := range tops {
		captured := firstKey(jsonx.Map(topo["nodes"]))
		for name, row := range jsonx.Map(topo["switches"]) {
			entry := jsonx.Map(out[name])
			if len(entry) == 0 {
				r := jsonx.Map(row)
				entry = map[string]any{
					"name":             name,
					"status":           getOr(r["status"], "skip"),
					"reason":           r["reason"],
					"downlinks":        getOr(r["downlinks"], 0),
					"uplinks":          getOr(r["uplinks"], 0),
					"radix":            getOr(r["radix"], 0),
					"oversubscription": r["oversubscription"],
					"captured_by":      []any{},
					"ports":            []any{},
					"attached_nodes":   []any{},
				}
				out[name] = entry
			}
			capturedBy := jsonx.List(entry["captured_by"])
			if captured != "" && !containsText(capturedBy, captured) {
				entry["captured_by"] = append(capturedBy, captured)
			}
		}
	}
	for _, link := range links {
		l := jsonx.Map(link)
		entry := jsonx.Map(out[pyfmt.Text(l["switch"])])
		if entry == nil {
			continue
		}
		local := pyfmt.Text(l["local"])
		if local != "" && !containsText(jsonx.List(entry["ports"]), local) {
			entry["ports"] = append(jsonx.List(entry["ports"]), local)
		}
		remote := pyfmt.Text(l["remote"])
		if remote != "" && !containsText(jsonx.List(entry["attached_nodes"]), remote) {
			entry["attached_nodes"] = append(jsonx.List(entry["attached_nodes"]), remote)
		}
	}
	return out
}

// overlayUnion is the VNI, VTEP and tenant union across targets. Each target
// sees the EVPN table from its own place in the fabric, so one target's VNI
// list is a projection, not the whole.
func overlayUnion(overlays []map[string]any) map[string]any {
	vnis := map[string]any{}
	vteps := map[string]any{}
	tenants := map[string]any{}
	for _, model := range overlays {
		host := pyfmt.Text(model["host"])
		for _, vni := range jsonx.List(model["vnis"]) {
			v := jsonx.Map(vni)
			key := pyfmt.Text(v["vni"])
			row := jsonx.Map(vnis[key])
			if len(row) == 0 {
				row = map[string]any{
					"vni":       v["vni"],
					"name":      v["name"],
					"bum_group": v["bum_group"],
					"vteps":     []any{},
					"seen_by":   []any{},
				}
				vnis[key] = row
			}
			for _, vtep := range jsonx.List(v["vteps"]) {
				if !containsText(jsonx.List(row["vteps"]), pyfmt.Text(vtep)) {
					row["vteps"] = append(jsonx.List(row["vteps"]), vtep)
				}
			}
			if host != "" && !containsText(jsonx.List(row["seen_by"]), host) {
				row["seen_by"] = append(jsonx.List(row["seen_by"]), host)
			}
		}
		for _, vtep := range jsonx.List(model["vteps"]) {
			v := jsonx.Map(vtep)
			key := pyfmt.Text(v["target"])
			row := jsonx.Map(vteps[key])
			if len(row) == 0 {
				row = map[string]any{
					"target":      v["target"],
					"kind":        v["kind"],
					"vnis":        []any{},
					"vrfs":        []any{},
					"evpn_routes": 0,
					"fdb_remote":  0,
					"bum_groups":  0,
				}
				vteps[key] = row
			}
			row["vnis"] = sortedNumeric(union(jsonx.List(row["vnis"]), jsonx.List(v["vnis"])))
			row["vrfs"] = sortedStrings(union(jsonx.List(row["vrfs"]), jsonx.List(v["vrfs"])))
			row["evpn_routes"] = maxInt(pyfmt.ToInt(row["evpn_routes"]), pyfmt.ToInt(v["evpn_routes"]))
			row["fdb_remote"] = maxInt(pyfmt.ToInt(row["fdb_remote"]), pyfmt.ToInt(v["fdb_remote"]))
			row["bum_groups"] = maxInt(pyfmt.ToInt(row["bum_groups"]), pyfmt.ToInt(v["bum_groups"]))
		}
		for _, tenant := range jsonx.List(model["tenants"]) {
			t := jsonx.Map(tenant)
			name := pyfmt.Text(t["name"])
			if name == "" {
				continue
			}
			row := jsonx.Map(tenants[name])
			if len(row) == 0 {
				row = map[string]any{"name": name, "vnis": []any{}, "vteps": []any{}, "seen_by": []any{}}
				tenants[name] = row
			}
			row["vnis"] = sortedNumeric(union(jsonx.List(row["vnis"]), jsonx.List(t["vnis"])))
			row["vteps"] = sortedStrings(union(jsonx.List(row["vteps"]), jsonx.List(t["vteps"])))
			if host != "" && !containsText(jsonx.List(row["seen_by"]), host) {
				row["seen_by"] = append(jsonx.List(row["seen_by"]), host)
			}
		}
	}
	rows := []any{}
	for _, key := range sortedAnyKeys(vnis) {
		row := jsonx.Map(vnis[key])
		row["vteps"] = sortedStrings(jsonx.List(row["vteps"]))
		row["radix"] = len(jsonx.List(row["vteps"]))
		rows = append(rows, row)
	}
	vtepRows := []any{}
	for _, key := range sortedAnyKeys(vteps) {
		vtepRows = append(vtepRows, vteps[key])
	}
	tenantRows := []any{}
	for _, key := range sortedAnyKeys(tenants) {
		tenantRows = append(tenantRows, tenants[key])
	}
	maxRadix := 0
	for _, row := range rows {
		maxRadix = maxInt(maxRadix, pyfmt.ToInt(jsonx.Map(row)["radix"]))
	}
	return map[string]any{
		"vnis":               rows,
		"vteps":              vtepRows,
		"tenants":            tenantRows,
		"max_vni_vtep_radix": maxRadix,
	}
}

// stages is the fan-out at every stage, from the per-target radix blocks.
func stages(tops []map[string]any, union map[string]any) map[string]any {
	radices := []map[string]any{}
	for _, topo := range tops {
		radices = append(radices, jsonx.Map(topo["radix"]))
	}
	var clos map[string]any
	for _, topo := range tops {
		c := jsonx.Map(topo["clos"])
		if pyfmt.Text(c["status"]) == "ok" {
			clos = c
			break
		}
	}
	pick := func(key string, kind string) any {
		values := []any{}
		for _, row := range radices {
			if row[key] != nil {
				values = append(values, row[key])
			}
		}
		if len(values) == 0 {
			return nil
		}
		best := values[0]
		for _, v := range values[1:] {
			if kind == "min" {
				if pyfmt.ToFloat(v) < pyfmt.ToFloat(best) {
					best = v
				}
			} else if pyfmt.ToFloat(v) > pyfmt.ToFloat(best) {
				best = v
			}
		}
		return best
	}
	allTrue := func(key string, present string) any {
		anyPresent := false
		for _, row := range radices {
			if row[present] != nil {
				anyPresent = true
				break
			}
		}
		if !anyPresent {
			return nil
		}
		for _, row := range radices {
			if !pyBool(row[key]) {
				return false
			}
		}
		return true
	}
	vendors := []string{}
	vendorSeen := map[string]bool{}
	for _, row := range radices {
		for _, v := range jsonx.List(row["node_gpu_vendor"]) {
			s := pyfmt.Text(v)
			if !vendorSeen[s] {
				vendorSeen[s] = true
				vendors = append(vendors, s)
			}
		}
	}
	sort.Strings(vendors)
	return map[string]any{
		"node": map[string]any{
			"gpu_vendor":                textsToAny(vendors),
			"max_gpus_per_root_complex": pick("node_gpu_max_per_root_complex", "max"),
			"min_pcie_width":            pick("node_gpu_min_pcie_width", "min"),
			"min_pcie_gen":              pick("node_gpu_min_pcie_gen", "min"),
			"nvlink_min_fanout":         pick("node_gpu_min_nvlink_fanout", "min"),
			"nvlink_full_mesh":          allTrue("node_gpu_nvlink_full_mesh", "node_gpu_min_nvlink_fanout"),
			"xgmi_min_fanout":           pick("node_gpu_min_xgmi_fanout", "min"),
			"xgmi_full_mesh":            allTrue("node_gpu_xgmi_full_mesh", "node_gpu_min_xgmi_fanout"),
			"rail_min":                  pick("rail_min", "min"),
			"standard_eight_wire":       pick("standard_eight_wire", "max"),
			"gpu_nic_local_affinity":    pick("gpu_nic_local_affinity", "max"),
			"aggregate_gbps_max":        pick("node_aggregate_gbps", "max"),
		},
		"leaf": map[string]any{
			"max_downlinks":        pick("switch_downlink_max", "max"),
			"min_uplinks":          pick("switch_uplink_min", "min"),
			"max_oversubscription": pick("switch_oversubscription_max", "max"),
			"links_captured":       pick("link_count", "max"),
		},
		"overlay": map[string]any{
			"max_vni_vtep_radix": union["max_vni_vtep_radix"],
			"max_bum_fanout":     pick("max_bum_fanout", "max"),
			"vni_count":          len(jsonx.List(union["vnis"])),
		},
		"clos": clos,
	}
}

// bench is the collective and data-path numbers for one node, reduced to what a
// description quotes.
func bench(artifacts map[string]any) map[string]any {
	payload := jsonx.Map(artifacts["bench"])
	nccl := jsonx.Map(payload["nccl"])
	peaks := map[string]map[string]any{}
	for _, row := range jsonx.List(nccl["peak"]) {
		r := jsonx.Map(row)
		if pyfmt.Text(r["op"]) != "" {
			peaks[pyfmt.Text(r["op"])] = r
		}
	}
	coverage := jsonx.Map(nccl["coverage"])
	overlayBench := jsonx.Map(jsonx.Map(payload["overlay"])["overlay"])
	ops := []string{}
	for op := range peaks {
		ops = append(ops, op)
	}
	sort.Strings(ops)
	peakRows := []any{}
	for _, op := range ops {
		row := peaks[op]
		peakRows = append(peakRows, map[string]any{
			"op":         op,
			"size_bytes": row["size_bytes"],
			"busbw_gbps": row["busbw_gbps"],
			"algo":       row["algo"],
			"proto":      row["proto"],
		})
	}
	return map[string]any{
		"status":           nccl["status"],
		"reason":           nccl["reason"],
		"tool":             nccl["tool"],
		"versions":         getOr(nccl["versions"], map[string]any{}),
		"ops_measured":     getOr(coverage["ops_measured"], []any{}),
		"ops_skipped":      getOr(coverage["ops_skipped"], []any{}),
		"peak":             peakRows,
		"h2d_gbps":         nccl["h2d_gbps"],
		"d2d_gbps":         nccl["d2d_gbps"],
		"overlay_rtt_us":   overlayBench["rtt_us"],
		"overlay_tcp_gbps": overlayBench["tcp_stream_gbps"],
	}
}

// mergeLinks is every LLDP link, once. Two targets that captured the same
// switch see the same link. Artifacts are walked in sorted target order, which
// is the insertion order the CLI establishes when it builds them.
func mergeLinks(artifacts map[string]map[string]any) []any {
	seen := map[string]bool{}
	links := []any{}
	for _, name := range sortedKeysSA(artifacts) {
		for _, link := range jsonx.List(jsonx.Map(jsonx.Map(artifacts[name])["topo"])["links"]) {
			l := jsonx.Map(link)
			key := fmt.Sprintf("%v\x00%v\x00%v\x00%v", l["switch"], l["local"], l["remote"], l["remote_port"])
			if seen[key] {
				continue
			}
			seen[key] = true
			links = append(links, link)
		}
	}
	return links
}

// gateCounts is the fail and skip count across every target's gates.json.
func gateCounts(gates []map[string]any) map[string]int {
	counts := map[string]int{"fails": 0, "skips": 0}
	for _, payload := range gates {
		for _, row := range jsonx.List(payload["gates"]) {
			switch pyfmt.Text(jsonx.Map(row)["verdict"]) {
			case "fail":
				counts["fails"]++
			case "skip":
				counts["skips"]++
			}
		}
	}
	return counts
}

// Build is model.json: the fabric as one object. artifacts[target] is any
// subset of the per-target payloads; a missing key is a gap, never a zero.
func Build(targets []spec.Target, artifacts map[string]map[string]any) map[string]any {
	topoByTarget := map[string]map[string]any{}
	for _, t := range targets {
		topoByTarget[t.Name] = jsonx.Map(artifacts[t.Name]["topo"])
	}
	topoList := make([]map[string]any, 0, len(targets))
	overlayList := make([]map[string]any, 0, len(targets))
	for _, t := range targets {
		topoList = append(topoList, topoByTarget[t.Name])
		overlayList = append(overlayList, jsonx.Map(artifacts[t.Name]["overlay"]))
	}
	links := mergeLinks(artifacts)
	nodes := map[string]any{}
	for _, t := range targets {
		nodes[t.Name] = node(t, artifacts[t.Name])
	}
	sw := switches(topoList, links)
	for _, name := range sortedAnyKeys(nodes) {
		n := jsonx.Map(nodes[name])
		for _, link := range links {
			l := jsonx.Map(link)
			if pyfmt.Text(l["remote"]) == n["name"] && pyfmt.Text(l["local"]) != "" {
				entry := map[string]any{
					"switch":      l["switch"],
					"port":        l["local"],
					"remote_port": l["remote_port"],
				}
				if !containsMap(jsonx.List(n["switch_ports"]), entry) {
					n["switch_ports"] = append(jsonx.List(n["switch_ports"]), entry)
				}
			}
		}
	}
	union := overlayUnion(overlayList)
	swModels := make([]map[string]any, 0, len(targets))
	for _, t := range targets {
		swModels = append(swModels, jsonx.Map(artifacts[t.Name]["sw"]))
	}
	var swRow map[string]any
	for _, row := range swModels {
		if len(row) > 0 {
			swRow = row
			break
		}
	}
	gates := []map[string]any{}
	for _, t := range targets {
		if g := jsonx.Map(artifacts[t.Name]["gates"]); len(g) > 0 {
			gates = append(gates, g)
		}
	}
	benchByTarget := map[string]any{}
	for _, t := range targets {
		if b := jsonx.Map(artifacts[t.Name]["bench"]); len(b) > 0 {
			benchByTarget[t.Name] = bench(artifacts[t.Name])
		}
	}
	fabrics := map[string]any{}
	for _, name := range sortedAnyKeys(nodes) {
		n := jsonx.Map(nodes[name])
		group := jsonx.Map(fabrics[pyfmt.Text(n["fabric"])])
		if len(group) == 0 {
			group = map[string]any{"fabric": n["fabric"], "nodes": []any{}, "vteps": []any{}, "gpus": 0}
			fabrics[pyfmt.Text(n["fabric"])] = group
		}
		group["nodes"] = append(jsonx.List(group["nodes"]), n["name"])
		group["gpus"] = pyfmt.ToInt(group["gpus"]) + pyfmt.ToInt(n["gpus"])
		if pyBool(n["vtep"]) {
			group["vteps"] = append(jsonx.List(group["vteps"]), n["name"])
		}
	}
	fabricRows := []any{}
	for _, key := range sortedAnyKeys(fabrics) {
		group := jsonx.Map(fabrics[key])
		group["nodes"] = sortedStrings(jsonx.List(group["nodes"]))
		group["vteps"] = sortedStrings(jsonx.List(group["vteps"]))
		fabricRows = append(fabricRows, group)
	}
	gpuNodes := []map[string]any{}
	for _, name := range sortedAnyKeys(nodes) {
		n := jsonx.Map(nodes[name])
		if containsStr(n["roles"], "gpu-node") || pyfmt.ToInt(n["gpus"]) != 0 {
			gpuNodes = append(gpuNodes, n)
		}
	}
	counts := gateCounts(gates)
	// totals.bandwidth_gbps is a float sum when any GPU node has bandwidth, the
	// int 0 otherwise; the artifact must keep that distinction.
	var bandwidthOut any = 0
	if len(gpuNodes) > 0 {
		sum := 0.0
		for _, n := range gpuNodes {
			if rail := n["rail_gbps"]; rail != nil {
				sum += rail.(float64)
			} else if iface, ok := n["interface_gbps"].(float64); ok {
				sum += iface
			}
		}
		bandwidthOut = sum
	}
	tenancyRows := []any{}
	for _, t := range targets {
		tenancyRows = append(tenancyRows, jsonx.List(jsonx.Map(artifacts[t.Name]["tenancy"])["tenants"])...)
	}
	model := map[string]any{
		"schema":   Schema,
		"fabrics":  fabricRows,
		"nodes":    nodes,
		"switches": sw,
		"links":    links,
		"overlay":  union,
		"tenancy":  tenancyRows,
		"stages":   stages(topoList, union),
		"bench":    benchByTarget,
		"totals": map[string]any{
			"targets":        len(targets),
			"captured":       capturedCount(targets, artifacts),
			"nodes":          len(nodes),
			"gpu_nodes":      len(gpuNodes),
			"gpus":           sumGpus(nodes),
			"switches":       len(sw),
			"links":          len(links),
			"vnis":           len(jsonx.List(union["vnis"])),
			"vteps":          len(jsonx.List(union["vteps"])),
			"tenants":        len(jsonx.List(union["tenants"])),
			"bandwidth_gbps": bandwidthOut,
			"software_skew":  len(jsonx.List(swRow["skew"])),
			"gate_fails":     counts["fails"],
			"gate_skips":     counts["skips"],
		},
		"checks": []any{},
		"gaps":   []any{},
	}
	model["checks"] = checks(model)
	model["gaps"] = textsToAny(gaps(targets, artifacts, model, swRow))
	return model
}

func capturedCount(targets []spec.Target, artifacts map[string]map[string]any) int {
	n := 0
	for _, t := range targets {
		if _, ok := artifacts[t.Name]; ok {
			n++
		}
	}
	return n
}

func sumGpus(nodes map[string]any) int {
	total := 0
	for _, n := range nodes {
		total += pyfmt.ToInt(jsonx.Map(n)["gpus"])
	}
	return total
}

// checks is what the model can vouch for, in the same shape as every other
// artifact's checks.
func checks(model map[string]any) []any {
	totals := jsonx.Map(model["totals"])
	stagesModel := jsonx.Map(model["stages"])
	nodeStage := jsonx.Map(stagesModel["node"])
	overlayStage := jsonx.Map(stagesModel["overlay"])
	checks := []any{}
	add := func(id string, verdict string, detail string) {
		checks = append(checks, map[string]any{"id": id, "verdict": verdict, "detail": detail})
	}
	if pyfmt.ToInt(totals["gpus"]) == 0 {
		add("model.substrate", "skip", "no target reported a GPU: nothing here is an AI fabric yet")
	} else {
		add("model.substrate", "pass", fmt.Sprintf("%d GPUs on %d node(s)", pyfmt.ToInt(totals["gpus"]), pyfmt.ToInt(totals["gpu_nodes"])))
	}
	wired := []map[string]any{}
	nodeMap := jsonx.Map(model["nodes"])
	for _, name := range sortedAnyKeys(nodeMap) {
		if pyfmt.Text(jsonx.Map(nodeMap[name])["bandwidth_basis"]) == "rails" {
			wired = append(wired, jsonx.Map(nodeMap[name]))
		}
	}
	if len(wired) == 0 {
		add("model.wiring", "skip", "no node has a GPU-to-NIC pairing: the rail layout is unknown")
	} else if pyBool(nodeStage["standard_eight_wire"]) {
		add("model.wiring", "pass", fmt.Sprintf("%d node(s) report the standard 8-wire layout", len(wired)))
	} else {
		add("model.wiring", "fail", fmt.Sprintf("%d node(s) paired at %s wires, not 8", len(wired), pyStr(nodeStage["rail_min"])))
	}
	if pyfmt.ToInt(totals["links"]) != 0 {
		add("model.adjacency", "pass", fmt.Sprintf("%d LLDP links, %d switches named", pyfmt.ToInt(totals["links"]), pyfmt.ToInt(totals["switches"])))
	} else {
		add("model.adjacency", "skip", "no LLDP adjacency: probe the switches or the underlay stays unmapped")
	}
	if pyfmt.ToInt(totals["vnis"]) != 0 {
		add("model.overlay", "pass", fmt.Sprintf("%d VNIs, %d VTEPs, max %d VTEPs on one VNI",
			pyfmt.ToInt(totals["vnis"]), pyfmt.ToInt(totals["vteps"]), pyfmt.ToInt(overlayStage["max_vni_vtep_radix"])))
	} else {
		add("model.overlay", "skip", "no VXLAN/EVPN state in any capture")
	}
	measured := []string{}
	seen := map[string]bool{}
	for _, row := range allPeaks(model) {
		op := pyfmt.Text(jsonx.Map(row)["op"])
		if !seen[op] {
			seen[op] = true
			measured = append(measured, op)
		}
	}
	sort.Strings(measured)
	if len(measured) > 0 {
		add("model.collectives", "pass", fmt.Sprintf("%d collective(s) measured: %s", len(measured), strings.Join(measured, ", ")))
	} else {
		add("model.collectives", "skip", "no collective numbers: `fab bench --bench nccl`")
	}
	if pyfmt.ToInt(totals["targets"]) > 1 {
		if pyfmt.ToInt(totals["software_skew"]) != 0 {
			add("model.software", "fail", fmt.Sprintf("%d component(s) at more than one version", pyfmt.ToInt(totals["software_skew"])))
		} else {
			add("model.software", "pass", "no version skew across the fabric")
		}
	} else {
		add("model.software", "skip", "one target: skew needs a second box to exist")
	}
	return checks
}

func allPeaks(model map[string]any) []any {
	out := []any{}
	benchModel := jsonx.Map(model["bench"])
	for _, name := range sortedAnyKeys(benchModel) {
		out = append(out, jsonx.List(jsonx.Map(benchModel[name])["peak"])...)
	}
	return out
}

// gaps is everything the artifacts never said, as sentences an operator can go
// and close.
func gaps(targets []spec.Target, artifacts map[string]map[string]any, model map[string]any, sw map[string]any) []string {
	out := []string{}
	for _, target := range targets {
		mine := artifacts[target.Name]
		if mine == nil || len(mine) == 0 {
			out = append(out, fmt.Sprintf("%s: no artifacts in this run: `fab probe --targets %s`", target.Name, target.Name))
			continue
		}
		nodeRow := jsonx.Map(jsonx.Map(model["nodes"])[target.Name])
		if containsStr(target.Roles, "gpu-node") && pyfmt.ToInt(nodeRow["gpus"]) == 0 {
			out = append(out, fmt.Sprintf("%s: role gpu-node, 0 GPUs reported: check the gpu census section", target.Name))
		}
		expected := target.Expect["gpus_expected"]
		if pyfmt.ToInt(expected) != 0 && pyfmt.ToInt(nodeRow["gpus"]) != 0 && pyfmt.ToInt(expected) != pyfmt.ToInt(nodeRow["gpus"]) {
			out = append(out, fmt.Sprintf("%s: inventory expects %d GPUs, the box reported %d", target.Name, pyfmt.ToInt(expected), pyfmt.ToInt(nodeRow["gpus"])))
		}
		rails := jsonx.Map(nodeRow["rails"])
		if pyfmt.ToInt(nodeRow["gpus"]) != 0 && pyfmt.Text(rails["status"]) != "ok" {
			reason := orElse(rails["reason"], "no vendor link table")
			out = append(out, fmt.Sprintf("%s: GPU-to-NIC pairing unknown (%s)", target.Name, reason))
		}
	}
	totals := jsonx.Map(model["totals"])
	if pyfmt.ToInt(totals["links"]) == 0 {
		out = append(out, "no switch adjacency: probe the leaf and spine targets so LLDP can name the far end")
	}
	if pyfmt.ToInt(totals["vnis"]) == 0 {
		out = append(out, "no VXLAN/EVPN state: probe a VTEP, or this fabric has no overlay to describe")
	}
	if len(jsonx.Map(model["bench"])) == 0 {
		out = append(out, "no collective numbers: `fab bench --bench nccl` on a GPU node, then `fab map`")
	}
	if len(jsonx.Map(jsonx.Map(model["stages"])["clos"])) == 0 {
		out = append(out, "no tier plan: config/fabric_design.json states the node count and the planning radix")
	}
	for _, row := range jsonx.List(sw["skew"]) {
		r := jsonx.Map(row)
		versions := []string{}
		for _, v := range jsonx.List(r["versions"]) {
			versions = append(versions, pyStr(v))
		}
		joined := strings.Join(versions, ", ")
		if joined == "" {
			joined = "unknown versions"
		}
		out = append(out, fmt.Sprintf("software skew: %s at %s", pyfmt.Text(r["component"]), joined))
	}
	for _, row := range jsonx.List(sw["missing"]) {
		r := jsonx.Map(row)
		targetsList := []string{}
		for _, v := range jsonx.List(r["targets"]) {
			targetsList = append(targetsList, pyfmt.Text(v))
		}
		out = append(out, fmt.Sprintf("%s not reported by %s", pyfmt.Text(r["component"]), strings.Join(targetsList, ", ")))
	}
	return out
}

// Summarize is one line: the fabric's size, in the numbers a gate cares about.
func Summarize(model map[string]any) string {
	totals := jsonx.Map(model["totals"])
	stagesModel := jsonx.Map(model["stages"])
	nodeStage := jsonx.Map(stagesModel["node"])
	leafStage := jsonx.Map(stagesModel["leaf"])
	overlayStage := jsonx.Map(stagesModel["overlay"])
	tier := jsonx.Map(stagesModel["clos"])
	tierLine := "no tier plan"
	if pyfmt.Text(tier["status"]) == "ok" {
		leafR, spineR := tier["leaf_radix"], tier["spine_radix"]
		radix := leafR
		if pyfmt.ToFloat(spineR) < pyfmt.ToFloat(leafR) {
			radix = spineR
		}
		tierLine = fmt.Sprintf("%d tiers at radix %s for %d nodes", pyfmt.ToInt(tier["tiers_needed"]), pyStr(radix), pyfmt.ToInt(tier["target_nodes"]))
	}
	fails := []string{}
	for _, check := range jsonx.List(model["checks"]) {
		if pyfmt.Text(jsonx.Map(check)["verdict"]) == "fail" {
			fails = append(fails, pyfmt.Text(jsonx.Map(check)["id"]))
		}
	}
	suffix := ""
	if len(fails) > 0 {
		suffix = fmt.Sprintf(", fails: %s", strings.Join(fails, ","))
	}
	return fmt.Sprintf(
		"model: %d nodes (%d GPUs) in %d fabric(s), %d switches, %d links | "+
			"node: %d GPUs/root, x%d gen%d, rails %d, 8-wire %s | "+
			"leaf: %d downlinks, %d uplinks, oversub %s | "+
			"overlay: %d VNIs, %d VTEPs, BUM %s | "+
			"%.0f Gb/s of rail bandwidth | %s | gaps %d%s",
		pyfmt.ToInt(totals["nodes"]), pyfmt.ToInt(totals["gpus"]), len(jsonx.List(model["fabrics"])),
		pyfmt.ToInt(totals["switches"]), pyfmt.ToInt(totals["links"]),
		zeroIfNil(nodeStage["max_gpus_per_root_complex"]), zeroIfNil(nodeStage["min_pcie_width"]), zeroIfNil(nodeStage["min_pcie_gen"]),
		zeroIfNil(nodeStage["rail_min"]), pyStr(nodeStage["standard_eight_wire"]),
		zeroIfNil(leafStage["max_downlinks"]), zeroIfNil(leafStage["min_uplinks"]), pyStr(orElse(leafStage["max_oversubscription"], 0)),
		pyfmt.ToInt(overlayStage["vni_count"]), pyfmt.ToInt(totals["vteps"]), pyStr(orElse(overlayStage["max_bum_fanout"], 0)),
		pyfmt.ToFloat(totals["bandwidth_gbps"]), tierLine, len(jsonx.List(model["gaps"])), suffix)
}

func zeroIfNil(v any) int {
	if v == nil {
		return 0
	}
	return pyfmt.ToInt(v)
}

// nodeLine is the one-node narrative line.
func nodeLine(nodeRow map[string]any) string {
	links := jsonx.Map(nodeRow["accelerator_links"])
	rail := jsonx.Map(nodeRow["rails"])
	pcie := jsonx.Map(nodeRow["pcie"])
	accelerator := "no accelerator link table"
	if pyfmt.Text(links["kind"]) != "none" {
		mesh := "partial"
		if pyBool(links["full_mesh"]) {
			mesh = "full mesh"
		}
		accelerator = fmt.Sprintf("%s fan-out %d (%s)", pyfmt.Text(links["kind"]), pyfmt.ToInt(links["min_fanout"]), mesh)
	}
	bandwidth := 0.0
	if rail := nodeRow["rail_gbps"]; rail != nil {
		bandwidth = rail.(float64)
	} else if iface, ok := nodeRow["interface_gbps"].(float64); ok {
		bandwidth = iface
	}
	return fmt.Sprintf(
		"`%s` (%s): %d %s GPU(s), %d behind one root complex, PCIe x%d gen%d, %s; "+
			"rails %d @ %s Gb/s, %s Gb/s from the %s, local NIC per GPU %s",
		pyfmt.Text(nodeRow["name"]), pyfmt.Text(nodeRow["host"]), pyfmt.ToInt(nodeRow["gpus"]),
		orStr(nodeRow["vendor"], "unknown-vendor"), pyfmt.ToInt(nodeRow["gpus_per_root_complex"]),
		pyfmt.ToInt(pcie["width"]), pyfmt.ToInt(pcie["gen"]), accelerator,
		pyfmt.ToInt(getOr(rail["rails"], 0)), pyStr(getOr(rail["rail_speed_gbps"], 0)),
		pyG(bandwidth), pyfmt.Text(nodeRow["bandwidth_basis"]),
		pyStr(rail["every_gpu_has_local_nic"]))
}

// collectiveLines is the one-collective narrative block.
func collectiveLines(name string, benchRow map[string]any) []string {
	status := benchRow["status"]
	if status != nil && pyfmt.Text(status) != "ok" {
		return []string{fmt.Sprintf("- `%s`: %s: %s", name, pyfmt.Text(status), orStr(orElse(benchRow["reason"], "no reason recorded"), ""))}
	}
	versions := benchRow["versions"]
	stampParts := []string{}
	if versionsMap := jsonx.Map(versions); len(versionsMap) > 0 {
		keys := sortedAnyKeys(versionsMap)
		for _, key := range keys {
			value := versionsMap[key]
			if pyStr(value) != "" {
				stampParts = append(stampParts, fmt.Sprintf("%s %s", key, pyStr(value)))
			}
		}
	}
	stamps := strings.Join(stampParts, ", ")
	suffix := ""
	if stamps != "" {
		suffix = fmt.Sprintf(" (%s)", stamps)
	}
	peakParts := []string{}
	for _, row := range jsonx.List(benchRow["peak"]) {
		r := jsonx.Map(row)
		peakParts = append(peakParts, fmt.Sprintf("%s %s Gb/s busbw at %s B", pyfmt.Text(r["op"]), pyStr(r["busbw_gbps"]), pyStr(r["size_bytes"])))
	}
	peaks := strings.Join(peakParts, ", ")
	if peaks == "" {
		peaks = "no rows measured"
	}
	lines := []string{fmt.Sprintf("- `%s`: %s%s", name, peaks, suffix)}
	carried := []string{}
	if pyBool(benchRow["h2d_gbps"]) {
		carried = append(carried, fmt.Sprintf("H2D %s Gb/s", pyStr(benchRow["h2d_gbps"])))
	}
	if pyBool(benchRow["d2d_gbps"]) {
		carried = append(carried, fmt.Sprintf("D2D %s Gb/s", pyStr(benchRow["d2d_gbps"])))
	}
	if pyBool(benchRow["overlay_rtt_us"]) {
		carried = append(carried, fmt.Sprintf("overlay RTT %s us", pyStr(benchRow["overlay_rtt_us"])))
	}
	if pyBool(benchRow["overlay_tcp_gbps"]) {
		carried = append(carried, fmt.Sprintf("overlay TCP %s Gb/s", pyStr(benchRow["overlay_tcp_gbps"])))
	}
	if len(carried) > 0 {
		lines = append(lines, fmt.Sprintf("  - carried: %s", strings.Join(carried, ", ")))
	}
	skipped := jsonx.List(benchRow["ops_skipped"])
	if len(skipped) > 0 {
		take := skipped
		if len(take) > 5 {
			take = take[:5]
		}
		reasons := []string{}
		for _, row := range take {
			r := jsonx.Map(row)
			reasons = append(reasons, fmt.Sprintf("%s (%s)", pyfmt.Text(r["op"]), orStr(orElse(r["reason"], "no reason"), "")))
		}
		lines = append(lines, fmt.Sprintf("  - not measured: %s", strings.Join(reasons, "; ")))
	}
	return lines
}

// Walkthrough is the fabric as a narrative an operator can read top to bottom.
func Walkthrough(model map[string]any) string {
	totals := jsonx.Map(model["totals"])
	stagesModel := jsonx.Map(model["stages"])
	nodeStage := jsonx.Map(stagesModel["node"])
	names := []string{}
	for _, group := range jsonx.List(model["fabrics"]) {
		names = append(names, pyfmt.Text(jsonx.Map(group)["fabric"]))
	}
	joined := strings.Join(names, ", ")
	if joined == "" {
		joined = "unnamed"
	}
	out := []string{fmt.Sprintf("## Fabric model: %s", joined), ""}
	out = append(out, fmt.Sprintf("%d nodes, %d GPUs, %d switches, %d links, %d VNIs, %d VTEPs, %d tenants.",
		pyfmt.ToInt(totals["nodes"]), pyfmt.ToInt(totals["gpus"]), pyfmt.ToInt(totals["switches"]), pyfmt.ToInt(totals["links"]),
		pyfmt.ToInt(totals["vnis"]), pyfmt.ToInt(totals["vteps"]), pyfmt.ToInt(totals["tenants"])))
	out = append(out, "")
	out = append(out, fmt.Sprintf("> %s", Summarize(model)))
	out = append(out, "")

	out = append(out, "## Fabrics", "")
	for _, group := range jsonx.List(model["fabrics"]) {
		g := jsonx.Map(group)
		out = append(out, fmt.Sprintf("- `%s`: %d nodes, %d GPUs, %d VTEP(s): %s",
			pyfmt.Text(g["fabric"]), len(jsonx.List(g["nodes"])), pyfmt.ToInt(g["gpus"]), len(jsonx.List(g["vteps"])),
			strings.Join(textsOf(jsonx.List(g["nodes"])), ", ")))
	}
	out = append(out, "")

	out = append(out, "## One node", "")
	gpuNodes := []map[string]any{}
	nodeMap := jsonx.Map(model["nodes"])
	for _, name := range sortedAnyKeys(nodeMap) {
		if pyfmt.ToInt(jsonx.Map(nodeMap[name])["gpus"]) != 0 {
			gpuNodes = append(gpuNodes, jsonx.Map(nodeMap[name]))
		}
	}
	sort.SliceStable(gpuNodes, func(i, j int) bool {
		gi, gj := pyfmt.ToInt(gpuNodes[i]["gpus"]), pyfmt.ToInt(gpuNodes[j]["gpus"])
		if gi != gj {
			return gi > gj
		}
		return pyfmt.Text(gpuNodes[i]["name"]) < pyfmt.Text(gpuNodes[j]["name"])
	})
	if len(gpuNodes) == 0 {
		out = append(out, "- no node reported a GPU, so there is nothing to describe at node level")
	}
	for _, n := range take(gpuNodes, 4) {
		out = append(out, fmt.Sprintf("- %s", nodeLine(n)))
	}
	out = append(out, "")

	out = append(out, "## One packet", "")
	attached := []map[string]any{}
	nodeMap2 := jsonx.Map(model["nodes"])
	for _, name := range sortedAnyKeys(nodeMap2) {
		if len(jsonx.List(jsonx.Map(nodeMap2[name])["switch_ports"])) > 0 {
			attached = append(attached, jsonx.Map(nodeMap2[name]))
		}
	}
	if len(attached) == 0 {
		out = append(out, "- no LLDP adjacency in any capture: the path between two nodes is unmapped, "+
			"so nothing here claims to know which leaf a rail lands on")
	}
	for _, n := range take(attached, 4) {
		ports := []string{}
		for _, row := range takeAny(jsonx.List(n["switch_ports"]), 6) {
			r := jsonx.Map(row)
			ports = append(ports, fmt.Sprintf("%s:%s", pyfmt.Text(r["switch"]), pyfmt.Text(r["port"])))
		}
		out = append(out, fmt.Sprintf("- `%s` reaches the fabric on %s", pyfmt.Text(n["name"]), strings.Join(ports, ", ")))
	}
	switchRows := []map[string]any{}
	switchMap := jsonx.Map(model["switches"])
	for _, name := range sortedAnyKeys(switchMap) {
		if pyfmt.ToInt(jsonx.Map(switchMap[name])["downlinks"]) != 0 {
			switchRows = append(switchRows, jsonx.Map(switchMap[name]))
		}
	}
	sort.SliceStable(switchRows, func(i, j int) bool {
		return pyfmt.ToInt(switchRows[i]["radix"]) > pyfmt.ToInt(switchRows[j]["radix"])
	})
	for _, switchRow := range take(switchRows, 4) {
		oversub := switchRow["oversubscription"]
		oversubText := "n/a"
		if oversub != nil {
			oversubText = pyStr(oversub)
		}
		attachedTo := strings.Join(takeStrings(textsOf(jsonx.List(switchRow["attached_nodes"])), 6), ", ")
		if attachedTo == "" {
			attachedTo = "nothing captured"
		}
		out = append(out, fmt.Sprintf("- `%s`: %d server-facing ports, %d uplinks, radix %d, oversubscription %s; attached: %s",
			pyfmt.Text(switchRow["name"]), pyfmt.ToInt(switchRow["downlinks"]), pyfmt.ToInt(switchRow["uplinks"]),
			pyfmt.ToInt(switchRow["radix"]), oversubText, attachedTo))
	}
	if pyfmt.ToFloat(nodeStage["nvlink_min_fanout"]) != 0 || pyfmt.ToFloat(nodeStage["xgmi_min_fanout"]) != 0 {
		kind := "xGMI"
		fanout := nodeStage["xgmi_min_fanout"]
		mesh := nodeStage["xgmi_full_mesh"]
		if pyfmt.ToFloat(nodeStage["nvlink_min_fanout"]) != 0 {
			kind = "NVLink"
			fanout = nodeStage["nvlink_min_fanout"]
			mesh = nodeStage["nvlink_full_mesh"]
		}
		out = append(out, fmt.Sprintf("- inside a node: %s fan-out %s, full mesh %s; off-node traffic takes the rail",
			kind, pyStr(fanout), pyStr(mesh)))
	}
	out = append(out, "")

	out = append(out, "## One collective", "")
	benchModel := jsonx.Map(model["bench"])
	if len(benchModel) == 0 {
		out = append(out, "- no collective has been measured on this fabric: `fab bench --bench nccl`")
	}
	for _, name := range sortedAnyKeys(benchModel) {
		out = append(out, collectiveLines(name, jsonx.Map(benchModel[name]))...)
	}
	out = append(out, "")

	out = append(out, "## Overlay and tenants", "")
	overlayModel := jsonx.Map(model["overlay"])
	if len(jsonx.List(overlayModel["vnis"])) == 0 {
		out = append(out, "- no VXLAN/EVPN state in any capture: this fabric has no overlay to describe")
	}
	for _, vni := range takeAny(jsonx.List(overlayModel["vnis"]), 10) {
		v := jsonx.Map(vni)
		extras := []string{}
		if pyfmt.Text(v["name"]) != "" {
			extras = append(extras, fmt.Sprintf("named `%s`", pyfmt.Text(v["name"])))
		}
		if pyBool(v["bum_group"]) {
			extras = append(extras, fmt.Sprintf("BUM %s", pyStr(v["bum_group"])))
		}
		seen := strings.Join(textsOf(jsonx.List(v["seen_by"])), ", ")
		if seen == "" {
			seen = "nobody"
		}
		extraText := ""
		if len(extras) > 0 {
			extraText = "; " + strings.Join(extras, "; ")
		}
		out = append(out, fmt.Sprintf("- VNI %s: %d VTEP(s)%s; seen by %s", pyStr(v["vni"]), pyfmt.ToInt(v["radix"]), extraText, seen))
	}
	for _, tenant := range takeAny(jsonx.List(overlayModel["tenants"]), 10) {
		t := jsonx.Map(tenant)
		vnis := []string{}
		for _, v := range jsonx.List(t["vnis"]) {
			vnis = append(vnis, pyStr(v))
		}
		vnisText := strings.Join(vnis, ", ")
		if vnisText == "" {
			vnisText = "none"
		}
		out = append(out, fmt.Sprintf("- tenant `%s`: VNIs %s, %d VTEP(s)", pyfmt.Text(t["name"]), vnisText, len(jsonx.List(t["vteps"]))))
	}
	for _, row := range takeAny(jsonx.List(model["tenancy"]), 10) {
		r := jsonx.Map(row)
		vnis := []string{}
		for _, v := range jsonx.List(r["vnis"]) {
			vnis = append(vnis, pyStr(v))
		}
		vnisText := strings.Join(vnis, ", ")
		if vnisText == "" {
			vnisText = "none"
		}
		where := orStr(r["target"], orStr(r["host"], "?"))
		out = append(out, fmt.Sprintf("- tenant `%s` on `%s`: VRF %s, VNI %s",
			pyfmt.Text(r["name"]), where, orStr(r["vrf"], "none"), vnisText))
	}
	out = append(out, "")

	out = append(out, "## What this fabric can vouch for", "")
	for _, check := range jsonx.List(model["checks"]) {
		c := jsonx.Map(check)
		out = append(out, fmt.Sprintf("- %s `%s`: %s", pyfmt.Text(c["verdict"]), pyfmt.Text(c["id"]), pyfmt.Text(c["detail"])))
	}
	out = append(out, "")

	out = append(out, "## What the artifacts never said", "")
	if len(jsonx.List(model["gaps"])) == 0 {
		out = append(out, "- nothing: every stage of this fabric has a capture behind it")
	}
	for _, gap := range jsonx.List(model["gaps"]) {
		out = append(out, fmt.Sprintf("- %s", pyfmt.Text(gap)))
	}
	out = append(out, "")
	return strings.Join(out, "\n")
}

// --- small helpers -------------------------------------------------------

func pyStr(v any) string { return pyfmt.PyStr(v) }
func pyBool(v any) bool  { return pyfmt.PyBool(v) }

func deref(f *float64) any {
	if f == nil {
		return nil
	}
	return *f
}

// getOr is Python's row.get(key, def): the default applies only when the key
// is absent (nil), never when the value is merely falsy.
func getOr(v any, def any) any {
	if v == nil {
		return def
	}
	return v
}

// orElse is Python's `x or def`: the default applies to any falsy x.
func orElse(v any, def any) any {
	if v == nil || !pyBool(v) {
		return def
	}
	return v
}

func nilIfEmptyStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func orDefault(v any, def any) any {
	if v == nil || !pyBool(v) {
		return def
	}
	return v
}

func orStr(v any, def string) string {
	if v == nil || !pyBool(v) {
		return def
	}
	return pyfmt.Text(v)
}

func textsOf(list []any) []string {
	out := make([]string, 0, len(list))
	for _, item := range list {
		out = append(out, pyfmt.Text(item))
	}
	return out
}

func textsToAny(list []string) []any {
	out := make([]any, 0, len(list))
	for _, item := range list {
		out = append(out, item)
	}
	return out
}

func stringsToAny(list []string) []any { return textsToAny(list) }

func containsText(list []any, want string) bool {
	for _, item := range list {
		if pyfmt.Text(item) == want {
			return true
		}
	}
	return false
}

func containsStr(v any, want string) bool {
	switch t := v.(type) {
	case []string:
		for _, item := range t {
			if item == want {
				return true
			}
		}
		return false
	}
	return containsText(jsonx.List(v), want)
}

func containsMap(list []any, want map[string]any) bool {
	for _, item := range list {
		if fmt.Sprint(item) == fmt.Sprint(want) {
			return true
		}
	}
	return false
}

func sortedStrings(list []any) []any {
	out := textsOf(list)
	sort.Strings(out)
	return textsToAny(out)
}

func sortedNumeric(list []any) []any {
	out := append([]any{}, list...)
	sort.SliceStable(out, func(i, j int) bool { return pyfmt.ToFloat(out[i]) < pyfmt.ToFloat(out[j]) })
	return out
}

func sortedAnyKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func union(a []any, b []any) []any {
	out := append([]any{}, a...)
	seen := map[string]bool{}
	for _, item := range out {
		seen[pyfmt.Text(item)] = true
	}
	for _, item := range b {
		if !seen[pyfmt.Text(item)] {
			seen[pyfmt.Text(item)] = true
			out = append(out, item)
		}
	}
	return out
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func take(list []map[string]any, n int) []map[string]any {
	if len(list) <= n {
		return list
	}
	return list[:n]
}

func firstKey(m map[string]any) string {
	if len(m) == 0 {
		return ""
	}
	if len(m) == 1 {
		for k := range m {
			return k
		}
	}
	return sortedAnyKeys(m)[0]
}

func sortedKeysSA(m map[string]map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func takeAny(list []any, n int) []any {
	if len(list) <= n {
		return list
	}
	return list[:n]
}

func takeStrings(list []string, n int) []string {
	if len(list) <= n {
		return list
	}
	return list[:n]
}

// pyG renders a float the way Python's %g does: six significant digits,
// trailing zeros removed, exponential past the threshold.
func pyG(f float64) string {
	return strconv.FormatFloat(f, 'g', 6, 64)
}

var _ = artifact.PythonFloat
