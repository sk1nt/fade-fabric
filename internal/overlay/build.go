package overlay

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/sk1nt/fade-fabric/internal/pyfmt"
)

// vniAcc and vtepAcc are the typed accumulators the build mutates; the final
// model is assembled from them with the same conditional keys Python uses, so a
// key Python never sets is absent here too (absence is never zero).
type vniAcc struct {
	vni       int
	vteps     []string
	bridges   []string
	sources   []string
	dstports  []int
	bum       []string
	flags     []string
	routes    int
	routesMAC int
	routesIP  int
	gwRoutes  []map[string]any
	rds       []string
	rts       []string
}

type vtepAcc struct {
	target         string
	kind           string
	sourceLoopback any
	vnis           []int
	devices        []map[string]any
	bgpPeers       []map[string]any
	evpnRoutes     int
	fdbRemote      int
	bumGroups      int
	vrfs           []string
	nosCaptures    []string
}

// Build derives the overlay model from Linux census + vendor captures + intent.
func Build(factsByTarget map[string]map[string]any, nosByTarget map[string]map[string]any, expectations map[string]any) map[string]any {
	vnis := map[int]*vniAcc{}
	vteps := map[string]*vtepAcc{}
	var allRoutes []map[string]any

	factNames := sortedMapKeys(factsByTarget)
	for _, name := range factNames {
		facts := factsByTarget[name]
		data := Section(facts, "overlay")
		devices := VxlanDevices(data["link_type_vxlan"])
		vrfs := VrfDevices(data["link_type_vrf"])
		fdb := FdbEntries(data["bridge_json_fdb"])
		mdb := MdbEntries(data["bridge_json_mdb"])
		peers := BgpPeers(data["vtysh_bgp_summary"])
		routes := EvpnRoutes(data["vtysh_bgp_evpn"])
		allRoutes = append(allRoutes, routes...)
		source := vtepSource(devices)
		vtep := vteps[name]
		if vtep == nil {
			vtep = &vtepAcc{target: name, kind: "linux", sourceLoopback: source, bgpPeers: peers, evpnRoutes: len(routes)}
			vteps[name] = vtep
		}
		vtep.devices = append(vtep.devices, devices...)
		vtep.vnis = sortedUniqueInts(vtep.vnis, deviceVNI(devices)...)
		for _, e := range fdb {
			if pyfmt.PyBool(e["remote"]) {
				vtep.fdbRemote++
			}
		}
		vtep.bumGroups += len(mdb)
		vtep.vrfs = sortedUniqueStrings(vtep.vrfs, vrfIfNames(vrfs)...)
		for _, dev := range devices {
			vniVal := dev["vni"]
			if vniVal == nil {
				continue
			}
			vniID := vniVal.(int)
			vni := vnis[vniID]
			if vni == nil {
				vni = &vniAcc{vni: vniID}
				vnis[vniID] = vni
			}
			mergeVNI(vni, dev, name, source)
		}
		for _, entry := range fdb {
			if !pyfmt.PyBool(entry["remote"]) || entry["vni"] == nil || entry["peer_dst"] == nil {
				continue
			}
			vniID := entry["vni"].(int)
			vni := vnis[vniID]
			if vni == nil {
				vni = &vniAcc{vni: vniID}
				vnis[vniID] = vni
			}
			peer := anyText(entry["peer_dst"])
			if !slices.Contains(vni.vteps, peer) {
				vni.vteps = append(vni.vteps, peer)
			}
		}
		for _, route := range routes {
			if route["vni"] == nil {
				continue
			}
			vniID := route["vni"].(int)
			vni := vnis[vniID]
			if vni == nil {
				vni = &vniAcc{vni: vniID}
				vnis[vniID] = vni
			}
			origin := anyText(route["origin"])
			if origin != "" && !slices.Contains(vni.vteps, origin) {
				vni.vteps = append(vni.vteps, origin)
			}
			vni.routes++
			if route["type"] == 2 && route["mac"] != nil {
				vni.routesMAC++
			}
			if route["type"] == 2 && route["ip"] != nil {
				vni.routesIP++
			}
			if pyfmt.PyBool(route["default_gateway"]) && route["ip"] != nil {
				vni.gwRoutes = append(vni.gwRoutes, route)
			}
			if rd := anyText(route["rd"]); rd != "" {
				vni.rds = sortedUniqueStrings(vni.rds, rd)
			}
			if rts := anyList(route["rts"]); len(rts) > 0 {
				strs := make([]string, 0, len(rts))
				for _, r := range rts {
					strs = append(strs, anyText(r))
				}
				vni.rts = sortedUniqueStrings(vni.rts, strs...)
			}
		}
	}

	nosNames := sortedMapKeys(nosByTarget)
	for _, name := range nosNames {
		nos := nosByTarget[name]
		vtep := vteps[name]
		if vtep == nil {
			vtep = &vtepAcc{target: name, kind: "nos"}
			vteps[name] = vtep
		}
		for _, row := range ParseTable(anyText(NosValue(nos, "overlay.vteps")["text"])) {
			source := orStr(row["Source-IP"], row["sourceIP"], row["Tunnel-VTEP"])
			if source != "" {
				vtep.sourceLoopback = source
			}
		}
		for _, row := range ParseTable(anyText(NosValue(nos, "overlay.vnis")["text"])) {
			vniRaw := orStr(row["VNI"], row["vni"], row["Segment"])
			if !isDigits(vniRaw) {
				continue
			}
			vniID, _ := strconv.Atoi(vniRaw)
			vni := vnis[vniID]
			if vni == nil {
				vni = &vniAcc{vni: vniID}
				vnis[vniID] = vni
			}
			bridge := orStr(row["Vlan"], row["Interface"])
			if bridge != "" {
				vni.bridges = sortedUniqueStrings(vni.bridges, bridge)
			}
			peerText := orStr(row["Peer-IPs"], row["Peers"], "")
			for _, m := range ipRe.FindAllStringSubmatch(peerText, -1) {
				vni.vteps = sortedUniqueStrings(vni.vteps, m[1])
			}
			vtep.vnis = sortedUniqueInts(vtep.vnis, vniID)
		}
		for _, key := range []string{
			"evpn.routes_mac", "evpn.routes_ip", "evpn.routes_prefix_type5",
			"evpn.instances", "bgp.neighbors", "bgp.vrf_all_summary",
		} {
			vtep.nosCaptures = append(vtep.nosCaptures, key)
		}
	}

	var type5 []string
	for _, route := range allRoutes {
		if route["type"] == 5 {
			type5 = append(type5, anyText(route["prefix"]))
		}
	}
	slices.Sort(type5)
	type5 = slices.Compact(type5)
	tenantRows := buildTenants(vnis, expectations)

	host := ""
	if len(factNames) > 0 {
		host = factNames[0]
	} else if len(nosNames) > 0 {
		host = nosNames[0]
	}

	vniList := make([]map[string]any, 0, len(vnis))
	for _, id := range sortedIntKeys(vnis) {
		vniList = append(vniList, vnis[id].toMap())
	}
	vtepList := make([]map[string]any, 0, len(vteps))
	for _, name := range sortedStringKeys(vteps) {
		vtepList = append(vtepList, vteps[name].toMap())
	}

	return map[string]any{
		"schema":           Schema,
		"host":             nilIfEmpty(host),
		"vnis":             vniList,
		"vteps":            vtepList,
		"tenants":          tenantRows,
		"expectations":     expectations,
		"radix":            OverlayRadix(vnis, vteps),
		"evpn_type5":       type5,
		"evpn_route_count": len(allRoutes),
		"checks":           Checks(vnis, vteps, tenantRows, expectations),
	}
}

func (v *vniAcc) toMap() map[string]any {
	m := map[string]any{
		"vni":      v.vni,
		"vteps":    toAny(v.vteps),
		"bridges":  toAny(v.bridges),
		"sources":  toAny(v.sources),
		"dstports": toAnyInt(v.dstports),
		"BUM":      toAny(v.bum),
		"flags":    toAny(v.flags),
	}
	if v.routes > 0 {
		m["routes"] = v.routes
	}
	if v.routesMAC > 0 {
		m["routes_mac"] = v.routesMAC
	}
	if v.routesIP > 0 {
		m["routes_ip"] = v.routesIP
	}
	if len(v.gwRoutes) > 0 {
		m["gw_routes"] = v.gwRoutes
	}
	if len(v.rds) > 0 {
		m["rds"] = toAny(v.rds)
	}
	if len(v.rts) > 0 {
		m["rts"] = toAny(v.rts)
	}
	return m
}

func (t *vtepAcc) toMap() map[string]any {
	m := map[string]any{
		"target":          t.target,
		"kind":            t.kind,
		"source_loopback": t.sourceLoopback,
		"vnis":            toAnyInt(t.vnis),
		"devices":         t.devices,
		"bgp_peers":       t.bgpPeers,
		"evpn_routes":     t.evpnRoutes,
		"fdb_remote":      t.fdbRemote,
		"bum_groups":      t.bumGroups,
	}
	if t.vrfs != nil {
		m["vrfs"] = toAny(t.vrfs)
	}
	if t.nosCaptures != nil {
		m["nos_captures"] = toAny(t.nosCaptures)
	}
	return m
}

func vtepSource(devices []map[string]any) any {
	for _, dev := range devices {
		if s := anyText(dev["source"]); s != "" {
			return s
		}
	}
	return nil
}

func mergeVNI(vni *vniAcc, dev map[string]any, target string, source any) {
	// The bridge is `dev['bridge'] or dev['ifname']`: one name per device, the
	// master when it has one, never both.
	bridge := anyText(dev["bridge"])
	if bridge == "" {
		bridge = anyText(dev["ifname"])
	}
	if bridge != "" {
		vni.bridges = sortedUniqueStrings(vni.bridges, bridge)
	}
	if !slices.Contains(vni.vteps, target) {
		vni.vteps = append(vni.vteps, target)
	}
	if source != nil {
		vni.sources = sortedUniqueStrings(vni.sources, anyText(source))
	}
	vni.dstports = sortedUniqueInts(vni.dstports, dev["dstport"].(int))
	if g := anyText(dev["group"]); g != "" {
		vni.bum = sortedUniqueStrings(vni.bum, g)
	}
	for _, key := range []string{"proxy", "rsc", "l2miss", "l3miss", "nortt", "colbg", "gbp"} {
		if pyfmt.PyBool(dev[key]) {
			vni.flags = sortedUniqueStrings(vni.flags, key)
		}
	}
}

func buildTenants(vnis map[int]*vniAcc, expectations map[string]any) []map[string]any {
	var out []map[string]any
	for _, tenant := range anyList(orAny(expectations["tenants"], nil)) {
		tm, _ := tenant.(map[string]any)
		if tm == nil {
			continue
		}
		var vniIDs []any
		for _, v := range anyList(tm["vnis"]) {
			vm, _ := v.(map[string]any)
			if vm != nil && vm["vni"] != nil {
				vniIDs = append(vniIDs, vm["vni"])
			}
		}
		var obsVteps, obsRts, obsRds []string
		for _, vid := range vniIDs {
			acc := vnis[vid.(int)]
			if acc == nil {
				continue
			}
			obsVteps = append(obsVteps, acc.vteps...)
			obsRts = append(obsRts, acc.rts...)
			obsRds = append(obsRds, acc.rds...)
		}
		out = append(out, map[string]any{
			"name":           tm["name"],
			"vrf":            tm["vrf"],
			"rd":             tm["rd"],
			"vnis":           vniIDs,
			"expected_vteps": tm["expected_vteps"],
			"rt":             tm["rt"],
			"observed_vteps": toAny(sortedUniqueStrings(obsVteps)),
			"observed_rts":   toAny(sortedUniqueStrings(obsRts)),
			"observed_rds":   toAny(sortedUniqueStrings(obsRds)),
			"type5":          tm["type5"],
			"subnets":        orAny(tm["subnets"], []any{}),
		})
	}
	return out
}

// OverlayRadix is the overlay's fan-out: VTEPs per VNI, VNIs per VTEP, BUM
// replication, and the maxima.
func OverlayRadix(vnis map[int]*vniAcc, vteps map[string]*vtepAcc) map[string]any {
	vniVtep := map[string]int{}
	vtepVni := map[string]int{}
	bum := map[string]int{}
	maxVniVtep, maxVtepVni, maxBum := 0, 0, 0
	for _, id := range sortedIntKeys(vnis) {
		n := len(vnis[id].vteps)
		vniVtep[strconv.Itoa(id)] = n
		if n > maxVniVtep {
			maxVniVtep = n
		}
		fan := n - 1
		if fan < 0 {
			fan = 0
		}
		bum[strconv.Itoa(id)] = fan
		if fan > maxBum {
			maxBum = fan
		}
	}
	for _, name := range sortedStringKeys(vteps) {
		n := len(vteps[name].vnis)
		vtepVni[name] = n
		if n > maxVtepVni {
			maxVtepVni = n
		}
	}
	return map[string]any{
		"vni_vtep_radix":     vniVtep,
		"vtep_vni_radix":     vtepVni,
		"bum_fanout":         bum,
		"max_vni_vtep_radix": maxVniVtep,
		"max_vtep_vni_radix": maxVtepVni,
		"max_bum_fanout":     maxBum,
		"vni_count":          len(vnis),
		"vtep_count":         len(vteps),
	}
}

// Checks are the cross-view comparisons, each with the observation that made it.
func Checks(vnis map[int]*vniAcc, vteps map[string]*vtepAcc, tenants []map[string]any, expectations map[string]any) []map[string]any {
	var out []map[string]any
	vxlanCfg, _ := expectations["vxlan"].(map[string]any)
	if vxlanCfg == nil {
		vxlanCfg = map[string]any{}
	}
	expectedPort := DefaultVXLANDstport
	if v, ok := vxlanCfg["dstport"]; ok && v != nil {
		expectedPort = toInt(v)
	}
	underlayMTU := toInt(orAny(vxlanCfg["underlay_mtu"], 0))
	overhead := toInt(orAny(vxlanCfg["encap_overhead"], EncapOverhead))
	minEffective := toInt(orAny(vxlanCfg["effective_mtu_min"], 0))

	for _, id := range sortedIntKeys(vnis) {
		vni := vnis[id]
		var ports []int
		for _, p := range vni.dstports {
			if p != 0 {
				ports = append(ports, p)
			}
		}
		if len(ports) > 0 {
			sortedPorts := append([]int(nil), ports...)
			slices.Sort(sortedPorts)
			unique := slices.Compact(sortedPorts)
			if len(unique) > 1 || ports[0] != expectedPort {
				verdict := "warn"
				if len(unique) > 1 {
					verdict = "fail"
				}
				out = append(out, check("overlay.dstport_uniform", verdict, id,
					map[string]any{"dstports": toAnyInt(ports), "expected": expectedPort},
					"VXLAN dstport mismatch splits the control/data plane between VTEPs"))
			}
		}
		if (id >= 0 && id < 16) || (id >= 139192 && id < 139265) {
			out = append(out, check("overlay.vni_not_reserved", "fail", id,
				map[string]any{"vni": id}, "RFC 7348 reserves VNI 0-15 and the GPE range"))
		}
		if id >= 1<<24 {
			out = append(out, check("overlay.vni_in_range", "fail", id,
				map[string]any{"vni": id}, "VNI exceeds the 24-bit field"))
		}
		if len(vni.bum) == 0 {
			out = append(out, check("overlay.bum_path", "warn", id,
				map[string]any{"members": len(vni.vteps)},
				"no multicast group: BUM floods the underlay (head-end replication)"))
		}
		if len(vni.vteps) < 2 {
			out = append(out, check("overlay.vni_has_peers", "warn", id,
				map[string]any{"vteps": toAny(vni.vteps)},
				"a single-member VNI is usually a provisioning gap"))
		}
	}

	for _, tenant := range tenants {
		expected := tenant["expected_vteps"]
		observed := anyList(tenant["observed_vteps"])
		if expected != nil && len(observed) < toInt(expected) {
			out = append(out, check("overlay.tenant_vtep_membership", "fail", tenant["name"],
				map[string]any{"expected": expected, "observed": observed},
				"expected VTEPs are not advertising the tenant's VNIs"))
		}
		rt, _ := tenant["rt"].(map[string]any)
		if rt == nil {
			rt = map[string]any{}
		}
		imports := strSet(rt["import"])
		exports := strSet(rt["export"])
		l2 := strSet(rt["l2"])
		obsRts := strSet(tenant["observed_rts"])
		union := unionSets(imports, exports, l2)
		if len(union) > 0 && len(intersect(obsRts, union)) == 0 {
			out = append(out, check("overlay.rt_advertised", "fail", tenant["name"],
				map[string]any{"expected_rts": toAny(sortedSlice(union)), "observed": toAny(sortedSlice(obsRts))},
				"no EVPN route carries the tenant RTs: nothing leaks"))
		}
		if len(imports) > 0 && len(exports) > 0 && !setsEqual(imports, exports) &&
			!pyfmt.PyBool(rt["rt_import_only"]) && !pyfmt.PyBool(rt["one_way"]) {
			out = append(out, check("overlay.rt_symmetry", "warn", tenant["name"],
				map[string]any{"import": toAny(sortedSlice(imports)), "export": toAny(sortedSlice(exports))},
				"asymmetric RTs are deliberate in hub-and-spoke and a black hole in any-to-any"))
		}
		rds := anyList(tenant["observed_rds"])
		if len(rds) > 1 {
			out = append(out, check("overlay.rd_unique_per_site", "pass", tenant["name"],
				map[string]any{"rds": rds},
				"multiple RDs is the multi-site shape; one RD across sites collides MACs"))
		}
		if tenant["rd"] != nil && len(rds) > 0 && !containsAny(rds, tenant["rd"]) {
			out = append(out, check("overlay.rd_matches_intent", "fail", tenant["name"],
				map[string]any{"expected": tenant["rd"], "observed": rds},
				"advertised RD differs from inventory"))
		}
	}

	macs := anycastMacMap(vnis)
	for _, subnet := range sortedStringKeys(macs) {
		if len(macs[subnet]) > 1 {
			out = append(out, check("overlay.anycast_gateway_mac", "fail", subnet,
				map[string]any{"macs": toAny(sortedSlice(macs[subnet]))},
				"an IRB/anycast gateway MAC must be identical on every VTEP, or roaming hosts black-hole"))
		}
	}

	if underlayMTU != 0 {
		effective := underlayMTU - overhead
		if minEffective != 0 && effective < minEffective {
			out = append(out, check("overlay.encap_mtu_headroom", "fail", underlayMTU,
				map[string]any{"effective": effective, "min": minEffective},
				fmt.Sprintf("underlay MTU %d - %dB encapsulation < %d", underlayMTU, overhead, minEffective)))
		}
		out = append(out, check("overlay.encap_mtu_headroom.info", "pass", underlayMTU,
			map[string]any{"effective": effective, "overhead": overhead}, "effective overlay MTU"))
	}

	underlay, _ := expectations["underlay"].(map[string]any)
	if underlay != nil && pyfmt.PyBool(underlay["rr"]) {
		established := 0
		for _, name := range sortedStringKeys(vteps) {
			for _, peer := range vteps[name].bgpPeers {
				if pyfmt.PyBool(peer["established"]) {
					established++
				}
			}
		}
		if established == 0 {
			out = append(out, check("overlay.evpn_peers_established", "fail", nil,
				map[string]any{"vteps": len(vteps)},
				"inventory expects an EVPN RR and no VTEP has an established peer"))
		}
	}
	return out
}

func check(name, verdict string, subject any, observed map[string]any, why string) map[string]any {
	return map[string]any{"check": name, "verdict": verdict, "subject": subject, "observed": observed, "why": why}
}

func anycastMacMap(vnis map[int]*vniAcc) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	for _, id := range sortedIntKeys(vnis) {
		for _, route := range vnis[id].gwRoutes {
			if pyfmt.PyBool(route["default_gateway"]) && route["ip"] != nil {
				subnet := anyText(route["ip"])
				if out[subnet] == nil {
					out[subnet] = map[string]bool{}
				}
				out[subnet][anyText(route["mac"])] = true
			}
		}
	}
	return out
}

// Summarize is one compact block for a human, the agent prompt, and a runbook.
func Summarize(overlay map[string]any) string {
	radix, _ := overlay["radix"].(map[string]any)
	lines := []string{fmt.Sprintf("overlay: %d VNIs, %d VTEPs, max VTEPs/VNI %d, max BUM fan-out %d",
		toInt(orAny(radix["vni_count"], 0)), toInt(orAny(radix["vtep_count"], 0)),
		toInt(orAny(radix["max_vni_vtep_radix"], 0)), toInt(orAny(radix["max_bum_fanout"], 0)))}
	var bad []map[string]any
	for _, c := range anyList(overlay["checks"]) {
		cm, _ := c.(map[string]any)
		if cm != nil && (cm["verdict"] == "fail" || cm["verdict"] == "warn") {
			bad = append(bad, cm)
		}
	}
	for _, c := range bad[:min(12, len(bad))] {
		lines = append(lines, fmt.Sprintf("  %-4s %s subject=%s %s :: %s",
			pyfmt.PyStr(c["verdict"]), pyfmt.PyStr(c["check"]), pyfmt.PyStr(c["subject"]),
			pyReprDict(c["observed"]), pyfmt.PyStr(c["why"])))
	}
	if len(bad) == 0 {
		lines = append(lines, "  checks: no fail/warn")
	}
	return strings.Join(lines, "\n")
}

// --------------------------------------------------------------------------- helpers

func deviceVNI(devices []map[string]any) []int {
	var out []int
	for _, d := range devices {
		if d["vni"] != nil {
			out = append(out, d["vni"].(int))
		}
	}
	return out
}

func vrfIfNames(vrfs []map[string]any) []string {
	var out []string
	for _, v := range vrfs {
		out = append(out, anyText(v["ifname"]))
	}
	return out
}

func sortedUniqueStrings(existing []string, add ...string) []string {
	set := map[string]bool{}
	for _, s := range existing {
		set[s] = true
	}
	for _, s := range add {
		if s != "" {
			set[s] = true
		}
	}
	out := make([]string, 0, len(set))
	for s := range set {
		out = append(out, s)
	}
	slices.Sort(out)
	return out
}

func sortedUniqueInts(existing []int, add ...int) []int {
	set := map[int]bool{}
	for _, n := range existing {
		set[n] = true
	}
	for _, n := range add {
		set[n] = true
	}
	out := make([]int, 0, len(set))
	for n := range set {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}

func toAny(strs []string) []any {
	out := make([]any, len(strs))
	for i, s := range strs {
		out[i] = s
	}
	return out
}

func toAnyInt(ints []int) []any {
	out := make([]any, len(ints))
	for i, n := range ints {
		out[i] = n
	}
	return out
}

func orStr(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func toInt(v any) int {
	switch t := v.(type) {
	case int:
		return t
	case float64:
		return int(t)
	case string:
		n, _ := strconv.Atoi(t)
		return n
	default:
		return 0
	}
}

func strSet(v any) map[string]bool {
	set := map[string]bool{}
	for _, item := range anyList(v) {
		set[anyText(item)] = true
	}
	return set
}

func unionSets(sets ...map[string]bool) map[string]bool {
	out := map[string]bool{}
	for _, s := range sets {
		for k := range s {
			out[k] = true
		}
	}
	return out
}

func intersect(a, b map[string]bool) map[string]bool {
	out := map[string]bool{}
	for k := range a {
		if b[k] {
			out[k] = true
		}
	}
	return out
}

func setsEqual(a, b map[string]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for k := range a {
		if !b[k] {
			return false
		}
	}
	return true
}

func sortedSlice(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func containsAny(list []any, v any) bool {
	for _, item := range list {
		if pyfmt.PyStr(item) == pyfmt.PyStr(v) {
			return true
		}
	}
	return false
}

func sortedMapKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func sortedStringKeys[V any](m map[string]V) []string { return sortedMapKeys(m) }

func sortedIntKeys[V any](m map[int]V) []int {
	keys := make([]int, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// pyReprDict renders a dict the way Python's repr does, for the summarize line.
func pyReprDict(v any) string {
	m, ok := v.(map[string]any)
	if !ok {
		return pyfmt.PyRepr(v)
	}
	parts := make([]string, 0, len(m))
	for _, k := range sortedMapKeys(m) {
		parts = append(parts, fmt.Sprintf("%s: %s", pyfmt.PyRepr(k), pyfmt.PyRepr(m[k])))
	}
	return "{" + strings.Join(parts, ", ") + "}"
}
