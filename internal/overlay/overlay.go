// Package overlay turns the raw VXLAN/EVPN census into the derived overlay
// model: vnis, vteps, routes and tenants, four views of one fabric, plus the
// cross-view checks and the radix.
//
// The parsers are deliberately tolerant, exactly as the Python ones are: FRR,
// SONiC, EOS, NX-OS and Junos each print their own version-skewed text, and a
// parse that cannot proceed yields a skip with the text it failed on, never a
// guess. Every model value is a map[string]any so the artifact writer owns the
// bytes.
package overlay

import (
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/sk1nt/fade-fabric/internal/pyfmt"
)

// Schema is the overlay model's schema suffix.
const Schema = "fade-fabric.overlay.v1"

// DefaultVXLANDstport and EncapOverhead are the constants the checks reason over.
const (
	DefaultVXLANDstport = 4789
	// EncapOverhead is Ethernet(14) + IPv4(20) + UDP(8) + VXLAN(8) = 50; a VLAN
	// tag on the underlay adds 4.
	EncapOverhead = 50
)

var (
	macRe         = regexp.MustCompile(`([0-9a-fA-F]{2}[:-]){5}[0-9a-fA-F]{2}`)
	vniInPrefixRe = regexp.MustCompile(`^\d+-(\d+)-`)
	cidrRe        = regexp.MustCompile(`(\d{1,3}(?:\.\d{1,3}){3}/\d{1,2})`)
	ipRe          = regexp.MustCompile(`\b(\d{1,3}(?:\.\d{1,3}){3})\b`)
	linkHeaderRe  = regexp.MustCompile(`^\d+:`)
	vxlanNameRe   = regexp.MustCompile(`^\d+:\s+([^:@\s]+)`)
	vxlanWordRe   = regexp.MustCompile(`\bvxlan\b`)
	vrfWordRe     = regexp.MustCompile(`\bvrf\b`)
	masterRe      = regexp.MustCompile(`\bmaster\s+(\S+)`)
	mtuRe         = regexp.MustCompile(`\bmtu\s+(\d+)`)
	ifindexRe     = regexp.MustCompile(`^(\d+):`)
)

// vxlanFlags is the flag vocabulary a VTEP device line can carry.
var vxlanFlags = []string{
	"proxy", "nolearning", "learning", "l2miss", "l3miss", "rsc",
	"nortt", "colbg", "gbp", "external", "dontfrag", "dryrun",
}

// Section returns the `data` map of a facts section, empty when the section is
// absent or skipped. Values are rendered as strings, the way the Python one is
// typed dict[str, str].
func Section(facts map[string]any, name string) map[string]string {
	if facts == nil {
		return map[string]string{}
	}
	secs, _ := facts["sections"].(map[string]any)
	if secs == nil {
		return map[string]string{}
	}
	sec, _ := secs[name].(map[string]any)
	if sec == nil || sec["status"] != "ok" {
		return map[string]string{}
	}
	data, _ := sec["data"].(map[string]any)
	out := map[string]string{}
	for k, v := range data {
		out[k] = anyText(v)
	}
	return out
}

// FirstGroup is the first capture group of pattern in text, case-insensitively.
// Absence is ("", false).
func FirstGroup(text, pattern string) (string, bool) {
	re, err := regexp.Compile(`(?i)` + pattern)
	if err != nil {
		return "", false
	}
	m := re.FindStringSubmatch(text)
	if m == nil {
		return "", false
	}
	return m[1], true
}

// jsonValue parses the first JSON value in a capture, tolerating a shell
// preamble, the way overlay._json does. Numbers come back as the int/float64
// the pipeline convention uses (cmd/fab normalize), never float64-for-integers
// and never json.Number: a VNI or pfxRcd read as float64 fails the int tests
// downstream and the artifact writer would print 1010.0 where Python prints
// 1010.
func jsonValue(text string) any {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err == nil {
		if !dec.More() {
			return normalizeNumbers(v)
		}
	}
	start := strings.IndexByte(text, '{')
	openBracket := strings.IndexByte(text, '[')
	if openBracket >= 0 && (start < 0 || openBracket < start) {
		start = openBracket
	}
	if start < 0 {
		return nil
	}
	dec = json.NewDecoder(strings.NewReader(text[start:]))
	dec.UseNumber()
	var out any
	if err := dec.Decode(&out); err != nil {
		return nil
	}
	return normalizeNumbers(out)
}

// normalizeNumbers turns every json.Number in a decoded value into an int when
// the token is integral and a float64 otherwise, the way cmd/fab normalize does
// at the artifact boundary.
func normalizeNumbers(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			t[k] = normalizeNumbers(val)
		}
		return t
	case []any:
		for i, val := range t {
			t[i] = normalizeNumbers(val)
		}
		return t
	case json.Number:
		s := t.String()
		if !strings.ContainsAny(s, ".eE") {
			if n, err := strconv.Atoi(s); err == nil {
				return n
			}
		}
		f, err := t.Float64()
		if err != nil {
			return s
		}
		return f
	default:
		return v
	}
}

// linkBlocks splits `ip -d link show` text into (header line, joined detail).
func linkBlocks(text string) [][2]string {
	var blocks [][2]string
	header := ""
	hasHeader := false
	var detail []string
	for _, line := range strings.Split(text, "\n") {
		if linkHeaderRe.MatchString(line) {
			if hasHeader {
				blocks = append(blocks, [2]string{header, strings.Join(detail, "\n")})
			}
			header, hasHeader, detail = line, true, nil
			continue
		}
		if hasHeader {
			detail = append(detail, strings.TrimSpace(line))
		}
	}
	if hasHeader {
		blocks = append(blocks, [2]string{header, strings.Join(detail, "\n")})
	}
	return blocks
}

// token is the `\b<key>\s+(\S+)` capture, the way overlay._token does.
func token(text, key string) (string, bool) {
	re := regexp.MustCompile(`\b` + regexp.QuoteMeta(key) + `\s+(\S+)`)
	m := re.FindStringSubmatch(text)
	if m == nil {
		return "", false
	}
	return m[1], true
}

func intToken(text, key string) (int, bool) {
	raw, ok := token(text, key)
	if !ok {
		return 0, false
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, false
	}
	return n, true
}

// VxlanDevices parses `ip -d link show type vxlan` into one row per VTEP device.
func VxlanDevices(linkTypeVXLAN string) []map[string]any {
	var out []map[string]any
	for _, blk := range linkBlocks(linkTypeVXLAN) {
		header, detail := blk[0], blk[1]
		nm := vxlanNameRe.FindStringSubmatch(header)
		if nm == nil || !vxlanWordRe.MatchString(detail) {
			continue
		}
		flags := map[string]bool{}
		for _, flag := range vxlanFlags {
			re := regexp.MustCompile(`\b` + regexp.QuoteMeta(flag) + `\b`)
			if re.MatchString(detail) {
				flags[flag] = true
			}
		}
		master, _ := token(header, "master")
		mtuVal, hasMTU := 0, false
		if mm := mtuRe.FindStringSubmatch(header); mm != nil {
			mtuVal, _ = strconv.Atoi(mm[1])
			hasMTU = true
		}
		vni, hasVNI := intToken(detail, "id")
		local, _ := token(detail, "local")
		remote, _ := token(detail, "remote")
		group, _ := token(detail, "group")
		dstport, hasDst := intToken(detail, "dstport")
		// `dstport or DEFAULT_VXLAN_DSTPORT`: absent or zero both take the default.
		if !hasDst || dstport == 0 {
			dstport = DefaultVXLANDstport
		}
		source, okDev := token(detail, "dev")
		if !okDev {
			source, _ = token(detail, "sourceif")
		}
		ttl, hasTTL := intToken(detail, "ttl")
		row := map[string]any{
			"ifname":   nm[1],
			"bridge":   nilIfEmpty(master),
			"vni":      nilIfNoInt(hasVNI, vni),
			"local":    nilIfEmpty(local),
			"remote":   nilIfEmpty(remote),
			"group":    nilIfEmpty(group),
			"dstport":  dstport,
			"source":   nilIfEmpty(source),
			"proxy":    flags["proxy"],
			"learning": !flags["nolearning"],
			"l2miss":   flags["l2miss"],
			"l3miss":   flags["l3miss"],
			"rsc":      flags["rsc"],
			"nortt":    flags["nortt"],
			"colbg":    flags["colbg"],
			"gbp":      flags["gbp"],
			"ttl":      nilIfNoInt(hasTTL, ttl),
			"mtu":      nilIfNoInt(hasMTU, mtuVal),
		}
		out = append(out, row)
	}
	return out
}

// VrfDevices parses `ip -d link show type vrf` into {ifname, table, vni, ifindex}.
func VrfDevices(linkTypeVRF string) []map[string]any {
	var out []map[string]any
	for _, blk := range linkBlocks(linkTypeVRF) {
		header, detail := blk[0], blk[1]
		nm := vxlanNameRe.FindStringSubmatch(header)
		idx := ifindexRe.FindStringSubmatch(header)
		if nm == nil || !vrfWordRe.MatchString(detail) {
			continue
		}
		table, _ := token(detail, "table")
		vni, hasVNI := intToken(detail, "vni")
		ifindex := 0
		hasIdx := false
		if idx != nil {
			ifindex, _ = strconv.Atoi(idx[1])
			hasIdx = true
		}
		out = append(out, map[string]any{
			"ifname":  nm[1],
			"table":   nilIfEmpty(table),
			"vni":     nilIfNoInt(hasVNI, vni),
			"ifindex": nilIfNoInt(hasIdx, ifindex),
		})
	}
	return out
}

// FdbEntries parses `bridge -json fdb show`. A remote entry carries `vni`, and
// its `dst` is the peer VTEP IP, not a MAC.
func FdbEntries(bridgeJSONFDB string) []map[string]any {
	data := jsonValue(bridgeJSONFDB)
	rows := anyList(data)
	if rows == nil {
		if m, ok := data.(map[string]any); ok {
			rows = anyList(m["fdb"])
		}
	}
	var out []map[string]any
	for _, row := range rows {
		rm, ok := row.(map[string]any)
		if !ok {
			continue
		}
		remote := rm["vni"] != nil
		dst := orAny(rm["dst"], rm["mac"], "")
		raw := strings.ToLower(anyText(dst))
		out = append(out, map[string]any{
			"dev":       rm["dev"],
			"bridge":    orAny(rm["master"], rm["bridge"]),
			"mac":       nilIfRemote(remote, raw),
			"vni":       rm["vni"],
			"vid":       rm["vid"],
			"peer_dst":  nilIfRemoteNot(remote, raw),
			"remote":    remote,
			"permanent": pyfmt.PyBool(rm["permanent"]),
			"router":    pyfmt.PyBool(rm["router"]),
			"state":     rm["state"],
		})
	}
	return out
}

// MdbEntries parses `bridge -json mdb show`: the BUM path per bridge/VLAN.
func MdbEntries(bridgeJSONMDB string) []map[string]any {
	data := jsonValue(bridgeJSONMDB)
	rows := anyList(data)
	if rows == nil {
		if m, ok := data.(map[string]any); ok {
			rows = anyList(m["mdb"])
		}
	}
	var out []map[string]any
	for _, row := range rows {
		rm, ok := row.(map[string]any)
		if !ok {
			continue
		}
		groups := anyList(rm["groups"])
		if len(groups) == 0 {
			groups = []any{map[string]any{}}
		}
		for _, g := range groups {
			gm, _ := g.(map[string]any)
			out = append(out, map[string]any{
				"dev":    rm["dev"],
				"bridge": rm["master"],
				"vid":    rm["vid"],
				"dst":    rm["dst"],
				"group":  orAny(gm["addr"], rm["dst"]),
				"auto":   pyfmt.PyBool(gm["auto"]),
				"temp":   pyfmt.PyBool(gm["temp"]),
			})
		}
	}
	return out
}

// EvpnRoutes parses FRR `show bgp l2vpn evpn json` into flat route rows.
func EvpnRoutes(vtyshBGPEVPN string) []map[string]any {
	data := jsonValue(vtyshBGPEVPN)
	doc, ok := data.(map[string]any)
	if !ok {
		return nil
	}
	table := doc["routes"]
	var groups []any
	if tm, ok := table.(map[string]any); ok {
		keys := sortedKeys(tm)
		for _, k := range keys {
			groups = append(groups, tm[k])
		}
	} else if table != nil {
		groups = []any{table}
	}
	var out []map[string]any
	for _, g := range groups {
		gm, ok := g.(map[string]any)
		if !ok {
			continue
		}
		for _, prefix := range sortedKeys(gm) {
			entries := anyList(gm[prefix])
			if entries == nil {
				entries = []any{gm[prefix]}
			}
			for _, e := range entries {
				em, ok := e.(map[string]any)
				if !ok {
					continue
				}
				out = append(out, evpnRoute(prefix, em))
			}
		}
	}
	return out
}

func evpnRoute(prefix string, entry map[string]any) map[string]any {
	etype := 0
	hasType := false
	if prefix != "" && prefix[0] >= '0' && prefix[0] <= '9' {
		etype = int(prefix[0] - '0')
		hasType = true
	}
	vni := 0
	hasVNI := false
	if m := vniInPrefixRe.FindStringSubmatch(prefix); m != nil {
		vni, _ = strconv.Atoi(m[1])
		hasVNI = true
	}
	mac := ""
	hasMAC := false
	if m := macRe.FindString(prefix); m != "" {
		mac = strings.ToLower(strings.ReplaceAll(m, "-", ":"))
		hasMAC = true
	}
	cidr := ""
	hasCIDR := false
	if m := cidrRe.FindStringSubmatch(prefix); m != nil {
		cidr, hasCIDR = m[1], true
	}
	var ips []string
	for _, m := range ipRe.FindAllStringSubmatch(prefix, -1) {
		ips = append(ips, m[1])
	}
	hops := anyList(orAny(entry["nextHops"], entry["ners"]))
	var nh []any
	for _, hop := range hops {
		if hm, ok := hop.(map[string]any); ok && hm["ip"] != nil {
			nh = append(nh, hm["ip"])
		}
	}
	rts := orAny(entry["rt"], entry["routeTargets"])
	var rtList []any
	if s, ok := rts.(string); ok {
		for _, part := range strings.Split(s, ",") {
			if strings.TrimSpace(part) != "" {
				rtList = append(rtList, strings.TrimSpace(part))
			}
		}
	} else if rts != nil {
		rtList = anyList(rts)
	}
	ip := nilIfEmpty(cidr)
	if !hasCIDR && len(ips) > 0 {
		ip = ips[len(ips)-1]
	}
	gatewayIP := any(nil)
	if len(ips) > 0 && hasType && etype == 5 {
		gatewayIP = ips[len(ips)-1]
	}
	best := true
	if v, ok := entry["selected"]; ok {
		best = pyfmt.PyBool(v)
	} else if v, ok := entry["bestpath"]; ok {
		best = pyfmt.PyBool(v)
	}
	return map[string]any{
		"prefix":          prefix,
		"type":            nilIfNoInt(hasType, etype),
		"vni":             nilIfNoInt(hasVNI, vni),
		"mac":             nilIfNoBool(hasMAC, mac),
		"ip":              ip,
		"gateway_ip":      gatewayIP,
		"rd":              orAny(entry["rd"], entry["routeDistinguisher"]),
		"rts":             rtList,
		"tag":             entry["tag"],
		"origin":          orAny(entry["originatingRouter"], entry["from"]),
		"next_hops":       nh,
		"default_gateway": pyfmt.PyBool(entry["defaultGateway"]),
		"migration":       pyfmt.PyBool(entry["migration"]),
		"ethernet_tag":    pyfmt.PyBool(orAny(entry["ethernetTag"], entry["ethertag"])),
		"best":            best,
	}
}

// BgpPeers parses FRR `show bgp summary json`. A peer whose prefix column is a
// string is not established.
func BgpPeers(vtyshBGPSummary string) []map[string]any {
	data := jsonValue(vtyshBGPSummary)
	doc, ok := data.(map[string]any)
	if !ok {
		return nil
	}
	peers, _ := doc["peers"].(map[string]any)
	var out []map[string]any
	for _, addr := range sortedKeys(peers) {
		row, ok := peers[addr].(map[string]any)
		if !ok {
			continue
		}
		pfx := row["pfxRcd"]
		if _, present := row["pfxRcd"]; !present {
			pfx = row["prefixReceived"]
		}
		established := pyfmt.IsInt(pfx)
		pfxRCD := 0
		if established {
			pfxRCD = toInt(pfx)
		}
		state := any(nil)
		if !established {
			state = orAny(pfx, "unknown")
		}
		out = append(out, map[string]any{
			"peer":        addr,
			"asn":         row["remoteAs"],
			"pfx_rcd":     pfxRCD,
			"state":       state,
			"established": established,
			"desc":        row["description"],
			"uptime":      row["up"],
		})
	}
	return out
}

// ParseTable parses header + `----` separator tables (EOS, NX-OS, IOS, Junos).
func ParseTable(text string) []map[string]string {
	if text == "" {
		return nil
	}
	lines := strings.Split(text, "\n")
	for idx := 0; idx < len(lines)-1; idx++ {
		sep := strings.TrimSpace(lines[idx+1])
		if len(sep) < 3 || strings.Trim(sep, "-") != "" {
			continue
		}
		cols := strings.Fields(lines[idx])
		var rows []map[string]string
		for _, raw := range lines[idx+2:] {
			trimmed := strings.TrimSpace(raw)
			if trimmed == "" || strings.Trim(trimmed, "-") == "" {
				if len(rows) > 0 {
					break
				}
				continue
			}
			cells := strings.Fields(raw)
			row := map[string]string{}
			for i, col := range cols {
				if i < len(cells) {
					row[col] = cells[i]
				}
			}
			rows = append(rows, row)
		}
		if len(rows) > 0 {
			return rows
		}
		break
	}
	return nil
}

// NosValue is a captured vendor command: {ok, text, rc}, or empty when absent.
func NosValue(nos map[string]any, key string) map[string]any {
	if nos == nil {
		return map[string]any{}
	}
	commands, _ := nos["commands"].(map[string]any)
	row, _ := commands[key].(map[string]any)
	if row == nil {
		return map[string]any{}
	}
	return map[string]any{
		"ok":   pyfmt.PyBool(row["ok"]),
		"text": anyText(orAny(row["text"], "")),
		"rc":   row["rc"],
	}
}

// --------------------------------------------------------------------------- helpers

func anyText(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return pyfmt.PyStr(v)
}

func anyList(v any) []any {
	l, _ := v.([]any)
	return l
}

// orAny returns the first truthy value, the way Python's `a or b or c` does.
func orAny(vals ...any) any {
	for _, v := range vals {
		if pyfmt.PyBool(v) {
			return v
		}
	}
	return nil
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nilIfNoInt(ok bool, n int) any {
	if !ok {
		return nil
	}
	return n
}

func nilIfNoBool(ok bool, s string) any {
	if !ok {
		return nil
	}
	return s
}

func nilIfRemote(remote bool, raw string) any {
	if remote || raw == "" {
		return nil
	}
	return raw
}

func nilIfRemoteNot(remote bool, raw string) any {
	if !remote || raw == "" {
		return nil
	}
	return raw
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
