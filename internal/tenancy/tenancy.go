// Package tenancy implements VRFs, VNIs, route
// targets, and the isolation a shared fabric actually provides, measured against
// the tenant intent. Two tenants sharing an RT can read each other; one bridge
// carrying two tenants' VNIs is a shared L2 flood domain.
package tenancy

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/sk1nt/fade-fabric/internal/overlay"
	"github.com/sk1nt/fade-fabric/internal/pyfmt"
)

// Schema is the tenancy model's schema suffix.
const Schema = "fade-fabric.tenancy.v1"

var (
	kvLineRe = regexp.MustCompile(`^(\S+)\s+((?:\w+=\S+\s*)+)$`)
	pairRe   = regexp.MustCompile(`(\w+)=(\S+)`)
	chainRe  = regexp.MustCompile(`"chain"`)
)

func kvPerName(text string) map[string]map[string]int {
	out := map[string]map[string]int{}
	for _, line := range strings.Split(text, "\n") {
		m := kvLineRe.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		name, rest := m[1], m[2]
		if out[name] == nil {
			out[name] = map[string]int{}
		}
		for _, pair := range pairRe.FindAllStringSubmatch(rest, -1) {
			raw := pair[2]
			val := 0
			if isDigits(raw) {
				fmt.Sscanf(raw, "%d", &val)
			}
			out[name][pair[1]] = val
		}
	}
	return out
}

// VrfState annotates each VRF device with its per-VRF route/neighbour counts.
func VrfState(tenancy map[string]string) []map[string]any {
	counts := kvPerName(tenancy["neighbours_by_vrf"])
	defaults := kvPerName(tenancy["defaults_per_vrf"])
	var rows []map[string]any
	for _, vrf := range overlay.VrfDevices(tenancy["vrf_devices"]) {
		name := anyText(vrf["ifname"])
		row := map[string]any{}
		for k, v := range vrf {
			row[k] = v
		}
		row["neighbours"] = countsGet(counts, name, "neighbours")
		row["routes"] = countsGet(counts, name, "routes")
		row["default_routes"] = countsGet(defaults, name, "default_routes")
		rows = append(rows, row)
	}
	return rows
}

func countsGet(counts map[string]map[string]int, name, key string) int {
	if row, ok := counts[name]; ok {
		return row[key]
	}
	return 0
}

// VniState lists the VXLAN devices present on this box, with their bridge.
func VniState(tenancy map[string]string) []map[string]any {
	return overlay.VxlanDevices(tenancy["vni_parent_bridge"])
}

// TenantRtStrings is every route target a tenant advertises or imports.
func TenantRtStrings(expectations map[string]any) map[string][]string {
	out := map[string][]string{}
	for _, tenant := range anyList(orAny(expectations["tenants"], nil)) {
		tm, _ := tenant.(map[string]any)
		if tm == nil {
			continue
		}
		var rts []string
		rt, _ := tm["rt"].(map[string]any)
		if rt == nil {
			rt = map[string]any{}
		}
		for _, key := range []string{"l2", "import", "export"} {
			for _, v := range anyList(rt[key]) {
				rts = append(rts, anyText(v))
			}
		}
		slices.Sort(rts)
		out[anyText(tm["name"])] = slices.Compact(rts)
	}
	return out
}

// RtOverlaps is the pairs of tenants that share a route target.
func RtOverlaps(expectations map[string]any) []map[string]any {
	rts := TenantRtStrings(expectations)
	names := sortedStringKeys(rts)
	var overlaps []map[string]any
	for i, left := range names {
		for _, right := range names[i+1:] {
			setL := map[string]bool{}
			for _, r := range rts[left] {
				setL[r] = true
			}
			var shared []string
			for _, r := range rts[right] {
				if setL[r] {
					shared = append(shared, r)
				}
			}
			if len(shared) > 0 {
				slices.Sort(shared)
				overlaps = append(overlaps, map[string]any{"a": left, "b": right, "rts": toAny(shared)})
			}
		}
	}
	return overlaps
}

// SharedBridges lists bridges carrying VNIs the intent assigns to different tenants.
func SharedBridges(vnis []map[string]any, expectations map[string]any) []map[string]any {
	owner := map[string]string{}
	for _, tenant := range anyList(orAny(expectations["tenants"], nil)) {
		tm, _ := tenant.(map[string]any)
		if tm == nil {
			continue
		}
		for _, v := range anyList(tm["vnis"]) {
			vm, _ := v.(map[string]any)
			if vm != nil && vm["vni"] != nil {
				owner[anyText(vm["vni"])] = anyText(tm["name"])
			}
		}
	}
	byBridge := map[string]map[string]bool{}
	for _, dev := range vnis {
		vni := dev["vni"]
		bridge := dev["bridge"]
		if vni == nil || !pyfmt.PyBool(bridge) {
			continue
		}
		tenant := owner[anyText(vni)]
		if tenant == "" {
			tenant = "unassigned"
		}
		b := anyText(bridge)
		if byBridge[b] == nil {
			byBridge[b] = map[string]bool{}
		}
		byBridge[b][tenant] = true
	}
	var out []map[string]any
	for _, b := range sortedStringKeys(byBridge) {
		if len(byBridge[b]) > 1 {
			out = append(out, map[string]any{"bridge": b, "tenants": toAny(sortedBool(byBridge[b]))})
		}
	}
	return out
}

// Tenants joins tenant intent with what this box actually carries.
func Tenants(observedVrfs []map[string]any, observedVnis []map[string]any, tenancy map[string]string, expectations map[string]any) []map[string]any {
	vrfNames := map[string]bool{}
	for _, row := range observedVrfs {
		vrfNames[anyText(row["ifname"])] = true
	}
	vniNumbers := map[string]bool{}
	for _, dev := range observedVnis {
		if dev["vni"] != nil {
			vniNumbers[anyText(dev["vni"])] = true
		}
	}
	frrRdRt := tenancy["frr_rd_rt"]
	var rows []map[string]any
	for _, tenant := range anyList(orAny(expectations["tenants"], nil)) {
		tm, _ := tenant.(map[string]any)
		if tm == nil {
			continue
		}
		var wanted []string
		for _, v := range anyList(tm["vnis"]) {
			vm, _ := v.(map[string]any)
			if vm != nil {
				wanted = append(wanted, anyText(vm["vni"]))
			}
		}
		var present, missing []string
		for _, vni := range wanted {
			if vniNumbers[vni] {
				present = append(present, vni)
			} else {
				missing = append(missing, vni)
			}
		}
		vrf := anyText(tm["vrf"])
		rd := anyText(tm["rd"])
		rdSeen := rd != "" && strings.Contains(frrRdRt, rd)
		type5 := any(nil)
		if t5, ok := tm["type5"].(map[string]any); ok && t5 != nil {
			type5 = t5["prefixes"]
		}
		var anycastSet []string
		for _, v := range anyList(tm["vnis"]) {
			vm, _ := v.(map[string]any)
			if vm == nil {
				continue
			}
			for _, addr := range anyList(vm["anycast"]) {
				anycastSet = append(anycastSet, anyText(addr))
			}
		}
		slices.Sort(anycastSet)
		anycastSet = slices.Compact(anycastSet)
		rows = append(rows, map[string]any{
			"name":           anyText(tm["name"]),
			"vrf":            vrf,
			"vrf_present":    vrfNames[vrf],
			"rd":             rd,
			"rd_seen_in_frr": rdSeen,
			"vnis":           toAny(wanted),
			"vnis_present":   toAny(present),
			"vnis_missing":   toAny(missing),
			"expected_vteps": tm["expected_vteps"],
			"type5":          type5,
			"anycast":        toAny(anycastSet),
		})
	}
	return rows
}

// QosState reads the QoS census into the counters the checks reason over.
func QosState(tenancy map[string]string) map[string]any {
	tcClasses := countLines(tenancy["tc_classes"])
	nft := len(chainRe.FindAllString(tenancy["nft_ruleset"], -1))
	if nft == 0 {
		nft = countPrefixLines(tenancy["nft_ruleset"], "chain")
	}
	defaults := kvPerName(tenancy["defaults_per_vrf"])
	sharedEgress := 0
	for _, row := range defaults {
		if row["default_routes"] > 1 {
			sharedEgress++
		}
	}
	return map[string]any{
		"tc_qdisc_present":          strings.TrimSpace(tenancy["tc_qdiscs"]) != "",
		"tc_classes":                tcClasses,
		"dscp_tc_map_present":       strings.TrimSpace(tenancy["dscp_tc_maps"]) != "",
		"pfc_configured":            strings.TrimSpace(tenancy["roce_per_priority"]) != "",
		"ecn_present":               strings.TrimSpace(tenancy["ecn_sysfs"]) != "",
		"nft_rulesets":              nft,
		"iptables_rules":            countLines(tenancy["iptables_rules"]),
		"vrf_limited_shared_egress": sharedEgress,
	}
}

// Checks is the tenancy verdict set.
func Checks(vrfs []map[string]any, vnis []map[string]any, tenantRows []map[string]any, overlaps []map[string]any, bridges []map[string]any, qos map[string]any, expectations map[string]any) []map[string]any {
	var out []map[string]any
	add := func(id, verdict, detail string) {
		out = append(out, map[string]any{"id": id, "verdict": verdict, "detail": detail})
	}
	if len(tenantRows) == 0 {
		add("tenancy.configured", "skip", "no tenants in the expectations file: this fabric is modelled as single-tenant")
		return out
	}
	add("tenancy.configured", "pass",
		fmt.Sprintf("%d tenants, %d VRFs and %d VXLAN devices on this box", len(tenantRows), len(vrfs), len(vnis)))

	var unserved []string
	for _, row := range tenantRows {
		if len(anyList(row["vnis_present"])) == 0 {
			unserved = append(unserved, anyText(row["name"]))
		}
	}
	add("tenancy.vnis_present", verdictOf(len(unserved) > 0), listOrNone("tenants with no VNI here", unserved))

	var missingVrf []string
	for _, row := range tenantRows {
		if anyText(row["vrf"]) != "" && !pyfmt.PyBool(row["vrf_present"]) {
			missingVrf = append(missingVrf, anyText(row["name"]))
		}
	}
	add("tenancy.vrf_present", verdictOf(len(missingVrf) > 0), listOrNone("tenants whose VRF is absent", missingVrf))

	if len(overlaps) > 0 {
		add("tenancy.rt_isolation", "fail", "shared route targets: "+pyReprList(mapsToAny(overlaps)))
	} else {
		add("tenancy.rt_isolation", "pass", "no route target is shared between tenants")
	}

	if len(bridges) > 0 {
		var names []string
		for _, row := range bridges {
			names = append(names, anyText(row["bridge"]))
		}
		add("tenancy.l2_separation", "fail", "bridges carrying more than one tenant: "+pyReprList(strsToAny(names)))
	} else {
		add("tenancy.l2_separation", "pass", "no bridge mixes tenants")
	}

	var tables []any
	for _, row := range vrfs {
		if row["table"] != nil {
			tables = append(tables, row["table"])
		}
	}
	counts := map[string]int{}
	for _, t := range tables {
		counts[anyText(t)]++
	}
	var dupes []string
	for k, c := range counts {
		if c > 1 {
			dupes = append(dupes, k)
		}
	}
	slices.Sort(dupes)
	if len(dupes) > 0 {
		add("tenancy.vrf_tables_unique", "fail", "duplicate VRF routing tables: "+pyReprList(strsToAny(dupes)))
	} else {
		add("tenancy.vrf_tables_unique", "pass", fmt.Sprintf("%d VRFs, distinct tables", len(vrfs)))
	}

	var multiDefault []string
	for _, row := range vrfs {
		if toInt(row["default_routes"]) > 1 {
			multiDefault = append(multiDefault, anyText(row["ifname"]))
		}
	}
	if len(multiDefault) > 0 {
		add("tenancy.egress_shape", "warn", "VRFs with more than one default route: "+pyReprList(strsToAny(multiDefault)))
	} else {
		add("tenancy.egress_shape", "pass", "one default per VRF")
	}

	qosVerdict := "skip"
	if toInt(qos["tc_classes"]) != 0 || pyfmt.PyBool(qos["dscp_tc_map_present"]) {
		qosVerdict = "pass"
	} else if pyfmt.PyBool(qos["tc_qdisc_present"]) == false {
		qosVerdict = "warn"
	}
	add("tenancy.qos_per_tenant", qosVerdict,
		fmt.Sprintf("tc classes=%d dscp map=%s pfc=%s",
			toInt(qos["tc_classes"]), pyfmt.PyBoolStr(pyfmt.PyBool(qos["dscp_tc_map_present"])), pyfmt.PyBoolStr(pyfmt.PyBool(qos["pfc_configured"]))))

	underlay, _ := expectations["underlay"].(map[string]any)
	if underlay == nil {
		underlay = map[string]any{}
	}
	lbVerdict := "skip"
	if pyfmt.PyBool(underlay["loopback_pool"]) {
		lbVerdict = "pass"
	}
	add("tenancy.lost_in_underlay", lbVerdict,
		fmt.Sprintf("loopback pool=%s vtep_source=%s", pyfmt.PyStr(underlay["loopback_pool"]), pyfmt.PyStr(underlay["vtep_source"])))
	return out
}

func verdictOf(fail bool) string {
	if fail {
		return "fail"
	}
	return "pass"
}

func listOrNone(prefix string, list []string) string {
	if len(list) == 0 {
		return prefix + ": none"
	}
	return prefix + ": " + pyReprList(strsToAny(list))
}

func mapsToAny(list []map[string]any) []any {
	out := make([]any, len(list))
	for i, m := range list {
		out[i] = m
	}
	return out
}

// Build derives the tenancy model for one target from its `tenancy` census section.
func Build(factsByTarget map[string]map[string]any, expectations map[string]any) map[string]any {
	target := ""
	for _, name := range sortedKeys(factsByTarget) {
		target = name
		break
	}
	facts := factsByTarget[target]
	tenancy := overlay.Section(facts, "tenancy")
	vrfs := VrfState(tenancy)
	vnis := VniState(tenancy)
	rows := Tenants(vrfs, vnis, tenancy, expectations)
	overlaps := RtOverlaps(expectations)
	bridges := SharedBridges(vnis, expectations)
	qos := QosState(tenancy)

	vniList := make([]map[string]any, 0, len(vnis))
	for _, dev := range vnis {
		vniList = append(vniList, map[string]any{
			"vni": dev["vni"], "ifname": dev["ifname"], "bridge": dev["bridge"],
			"local": dev["local"], "group": dev["group"], "remote": dev["remote"], "mtu": dev["mtu"],
		})
	}
	var vrfTables []string
	for _, row := range vrfs {
		if row["table"] != nil {
			vrfTables = append(vrfTables, anyText(row["table"]))
		}
	}
	slices.Sort(vrfTables)
	vrfTables = slices.Compact(vrfTables)
	census := map[string]any{}
	for k, v := range tenancy {
		census[k] = strings.TrimSpace(v) != ""
	}
	host := any(nil)
	if facts != nil {
		host = facts["host"]
	}
	return map[string]any{
		"schema":  Schema,
		"target":  nilIfEmpty(target),
		"host":    host,
		"site":    expectations["site"],
		"vrfs":    vrfs,
		"vnis":    vniList,
		"tenants": rows,
		"isolation": map[string]any{
			"rt_overlaps":        overlaps,
			"shared_bridges":     bridges,
			"vrf_tables":         toAny(vrfTables),
			"shared_egress_vrfs": qos["vrf_limited_shared_egress"],
		},
		"qos":    qos,
		"census": census,
		"checks": Checks(vrfs, vnis, rows, overlaps, bridges, qos, expectations),
	}
}

// Summarize is a few lines for `fab tenancy` and the report.
func Summarize(model map[string]any) string {
	rows := anyList(model["tenants"])
	iso, _ := model["isolation"].(map[string]any)
	qos, _ := model["qos"].(map[string]any)
	if iso == nil {
		iso = map[string]any{}
	}
	if qos == nil {
		qos = map[string]any{}
	}
	lines := []string{
		fmt.Sprintf("tenancy: %d tenant(s), %d VRF(s), %d VXLAN device(s) on this box",
			len(rows), len(anyList(model["vrfs"])), len(anyList(model["vnis"]))),
		fmt.Sprintf("  isolation: rt_overlaps=%d shared_bridges=%d shared_egress_vrfs=%d",
			len(anyList(iso["rt_overlaps"])), len(anyList(iso["shared_bridges"])), toInt(iso["shared_egress_vrfs"])),
		fmt.Sprintf("  qos: tc_classes=%d dscp_map=%s pfc=%s",
			toInt(qos["tc_classes"]), pyfmt.PyBoolStr(pyfmt.PyBool(qos["dscp_tc_map_present"])), pyfmt.PyBoolStr(pyfmt.PyBool(qos["pfc_configured"]))),
	}
	for _, row := range rows {
		rm, _ := row.(map[string]any)
		if rm == nil {
			continue
		}
		present := "NO VNI HERE"
		if pyfmt.PyBool(rm["vnis_present"]) && len(anyList(rm["vnis_present"])) > 0 {
			present = "present"
		}
		vrfState := "ABSENT"
		if pyfmt.PyBool(rm["vrf_present"]) {
			vrfState = "ok"
		}
		vnis := strings.Join(textList(rm["vnis"]), ",")
		if vnis == "" {
			vnis = "-"
		}
		lines = append(lines, fmt.Sprintf("  %s: vrf=%s %s vnis=%s (%s)",
			pyfmt.PyStr(rm["name"]), pyfmt.PyStr(rm["vrf"]), vrfState, vnis, present))
	}
	for _, c := range anyList(model["checks"]) {
		if cm, ok := c.(map[string]any); ok && cm["verdict"] != "pass" {
			lines = append(lines, fmt.Sprintf("  %s: %s — %s", pyfmt.PyStr(cm["verdict"]), pyfmt.PyStr(cm["id"]), pyfmt.PyStr(cm["detail"])))
		}
	}
	return strings.Join(lines, "\n")
}

func countLines(text string) int {
	n := 0
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) != "" {
			n++
		}
	}
	return n
}

func countPrefixLines(text, prefix string) int {
	n := 0
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, prefix) {
			n++
		}
	}
	return n
}

func pyReprList(items []any) string {
	return pyfmt.PyRepr(items)
}

func strsToAny(list []string) []any {
	out := make([]any, len(list))
	for i, s := range list {
		out[i] = s
	}
	return out
}

func toInt(v any) int {
	switch t := v.(type) {
	case int:
		return t
	case float64:
		return int(t)
	default:
		return 0
	}
}

func anyList(v any) []any {
	l, _ := v.([]any)
	return l
}

func textList(v any) []string {
	var out []string
	for _, item := range anyList(v) {
		out = append(out, anyText(item))
	}
	return out
}

func anyText(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return pyfmt.PyStr(v)
}

func orAny(vals ...any) any {
	for _, v := range vals {
		if pyfmt.PyBool(v) {
			return v
		}
	}
	return nil
}

func toAny(strs []string) []any {
	out := make([]any, len(strs))
	for i, s := range strs {
		out[i] = s
	}
	return out
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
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

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func sortedStringKeys[V any](m map[string]V) []string { return sortedKeys(m) }

func sortedBool(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
