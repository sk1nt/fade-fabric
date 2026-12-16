package design

// Versioned HLD and LLD documents, derived from the repo's single source of
// truth: the design sheet (Build), config/overlay_expectations.json (the
// overlay/tenancy intent), config/nos_templates.json + config/references.json
// (the software matrix), and config/gates.json (the gate profiles). Every
// rendered document carries a version header - schema suffix, SSoT revision,
// content hash of the SSoT inputs - so a page on disk names the exact inputs
// it was rendered from. Re-rendering identical inputs is byte-stable: the
// generation timestamp is opt-in (pass "" for none), and every other line is a
// pure function of the document.
//
// Pure: BuildHLD/BuildLLD/RenderHLD/RenderLLD are functions of data; the only
// I/O is LoadSSoT reading its inputs. Nothing here writes.

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"

	"github.com/sk1nt/fade-fabric/internal/artifact"
	"github.com/sk1nt/fade-fabric/internal/jsonx"
	"github.com/sk1nt/fade-fabric/internal/pyfmt"
	"github.com/sk1nt/fade-fabric/internal/radix"
	"github.com/sk1nt/fade-fabric/internal/spec"
)

// The document schema suffixes. A shape change gets a new suffix, never a
// silent edit (the repo's artifact rule).
const (
	HLDSSchema = "fade-fabric.hld.v1"
	LLDSSchema = "fade-fabric.lld.v1"
)

// SSoT is the stamp of the single source of truth a document was rendered
// from: the references revision plus a content hash over the input files.
type SSoT struct {
	Revision int      // config/references.json "revision"
	Hash     string   // sha256 over the sorted input files
	Files    []string // the input paths, sorted
}

// SSoTStamp hashes the inputs deterministically: sorted by path, each as
// path \x00 len \x00 bytes \x00, so the same content in a different order on
// disk stamps the same.
func SSoTStamp(revision int, inputs map[string][]byte) SSoT {
	paths := make([]string, 0, len(inputs))
	for path := range inputs {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	digest := sha256.New()
	for _, path := range paths {
		fmt.Fprintf(digest, "%s\x00%d\x00", path, len(inputs[path]))
		digest.Write(inputs[path])
		digest.Write([]byte{0})
	}
	return SSoT{Revision: revision, Hash: hex.EncodeToString(digest.Sum(nil)), Files: paths}
}

// LoadSSoT reads the references file for its revision and hashes every input
// path. A missing input is a refusal, not a silent gap: a document may not be
// rendered from a hole in the SSoT.
func LoadSSoT(referencesPath string, inputPaths ...string) (SSoT, error) {
	refs := jsonx.Map(decodeFile(referencesPath))
	if refs == nil {
		return SSoT{}, &spec.Error{Msg: fmt.Sprintf("missing file: %s", referencesPath)}
	}
	revision := pyfmt.ToInt(refs["revision"])
	inputs := map[string][]byte{}
	for _, path := range inputPaths {
		raw := readFile(path)
		if raw == nil {
			return SSoT{}, &spec.Error{Msg: fmt.Sprintf("missing file: %s", path)}
		}
		inputs[path] = raw
	}
	return SSoTStamp(revision, inputs), nil
}

// ssotMap is the SSoT stamp as data, so a document map stays JSON-shaped.
func ssotMap(s SSoT) map[string]any {
	return map[string]any{"revision": s.Revision, "hash": s.Hash, "files": s.Files}
}

func decodeFile(path string) any {
	raw := readFile(path)
	if raw == nil {
		return nil
	}
	doc, err := artifact.Decode(raw)
	if err != nil {
		return nil
	}
	return doc
}

// BuildHLD renders the high-level design: the top-down fabric from the build
// sheet, the overlay/tenancy intent, the software matrix, the gate profile
// summary and the assumptions block. It refuses a sheet with no assumptions -
// the same convention Load pins for the request.
func BuildHLD(model map[string]any, s SSoT, overlay, gatesRaw, nosRaw, refsRaw map[string]any) (map[string]any, error) {
	assumptions := jsonx.Map(model["assumptions"])
	var missing []string
	for _, key := range AssumptionKeys {
		v := assumptions[key]
		if v == nil || pyfmt.Text(v) == "" {
			missing = append(missing, key)
		}
	}
	if len(missing) > 0 {
		return nil, &spec.Error{Msg: fmt.Sprintf("hld: assumptions block is missing %s - a design without stated assumptions invents watts", strings.Join(missing, ", "))}
	}
	bom := jsonx.Map(model["bom"])
	underlay := jsonx.Map(model["underlay"])
	nodes := pyfmt.ToInt(bom["nodes"])
	leafRadix := pyfmt.ToInt(underlay["leaf_radix"])
	spineRadix := pyfmt.ToInt(orAny(underlay["spine_radix"], leafRadix))
	oversub := pyfmt.ToInt(orAny(underlay["oversubscription"], 1))
	plan := radix.ClosPlan(map[string]any{
		"underlay": map[string]any{
			"target_nodes":     nodes,
			"leaf_radix":       leafRadix,
			"spine_radix":      spineRadix,
			"oversubscription": oversub,
		},
	}, leafRadix)
	tiers := map[string]any{}
	for _, key := range []string{"tiers_needed", "tier2_capacity", "tier3_capacity", "leaves_needed", "spines_needed", "status"} {
		tiers[key] = plan[key]
	}
	return map[string]any{
		"schema":        HLDSSchema,
		"ssot":          ssotMap(s),
		"id":            model["id"],
		"title":         model["title"],
		"gpus":          model["requested_gpus"],
		"fabric":        map[string]any{"nodes": nodes, "rails": bom["rails"], "leafsets": bom["leafsets"], "leaves": bom["leaves"], "spines": bom["spines"], "leaf_radix": leafRadix, "spine_radix": spineRadix, "oversubscription": oversub},
		"tiers":         tiers,
		"overlay":       overlayIntent(overlay),
		"software":      softwareMatrix(nosRaw, refsRaw),
		"gate_profiles": gateProfiles(gatesRaw),
		"assumptions":   assumptions,
	}, nil
}

func overlayIntent(overlay map[string]any) map[string]any {
	if overlay == nil {
		return map[string]any{}
	}
	underlay := jsonx.Map(overlay["underlay"])
	vxlan := jsonx.Map(overlay["vxlan"])
	tenants := []any{}
	for _, row := range jsonx.List(overlay["tenants"]) {
		tenant := jsonx.Map(row)
		if tenant == nil {
			continue
		}
		vnis := []any{}
		for _, vni := range jsonx.List(tenant["vnis"]) {
			row := jsonx.Map(vni)
			if row == nil {
				continue
			}
			vnis = append(vnis, map[string]any{"vni": row["vni"], "role": row["role"]})
		}
		tenants = append(tenants, map[string]any{
			"name": tenant["name"], "vrf": tenant["vrf"], "rd": tenant["rd"],
			"expected_vteps": tenant["expected_vteps"], "vnis": vnis,
		})
	}
	return map[string]any{
		"site":           overlay["site"],
		"mtu_min":        underlay["mtu_min"],
		"ecmp_min":       underlay["ecmp_min"],
		"pfc_priority":   underlay["pfc_priority"],
		"dscp_for_roce":  underlay["dscp_for_roce"],
		"anycast_mac":    vxlan["anycast_mac"],
		"encap_overhead": vxlan["encap_overhead"],
		"tenants":        tenants,
	}
}

func softwareMatrix(nosRaw, refsRaw map[string]any) map[string]any {
	vendors := []string{}
	if nosRaw != nil {
		if block := jsonx.Map(nosRaw["vendors"]); block != nil {
			for vendor := range block {
				vendors = append(vendors, vendor)
			}
		}
	}
	sort.Strings(vendors)
	authorities := []any{}
	if refsRaw != nil {
		for _, row := range jsonx.List(refsRaw["entries"]) {
			entry := jsonx.Map(row)
			if entry == nil {
				continue
			}
			has := false
			for _, sub := range jsonx.Texts(entry["subsystems"]) {
				if sub == "software" {
					has = true
				}
			}
			if !has {
				continue
			}
			authorities = append(authorities, map[string]any{
				"id": entry["id"], "title": entry["title"], "publisher": entry["publisher"], "url": entry["url"],
			})
		}
	}
	return map[string]any{"vendors": vendors, "authorities": authorities}
}

func gateProfiles(gatesRaw map[string]any) []any {
	rows := []any{}
	if gatesRaw == nil {
		return rows
	}
	profiles := jsonx.Map(gatesRaw["profiles"])
	severityOf := map[string]string{}
	for _, row := range jsonx.List(gatesRaw["gates"]) {
		gate := jsonx.Map(row)
		if gate == nil {
			continue
		}
		severityOf[pyfmt.Text(gate["id"])] = pyfmt.Text(gate["severity"])
	}
	names := make([]string, 0, len(profiles))
	for name := range profiles {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		ids := jsonx.Texts(profiles[name])
		counts := map[string]int{}
		for _, id := range ids {
			counts[severityOf[id]]++
		}
		rows = append(rows, map[string]any{
			"profile": name, "gates": len(ids),
			"block": counts["block"], "warn": counts["warn"], "degrade": counts["degrade"],
		})
	}
	return rows
}

// BuildLLD renders the low-level design: per-rack placement with BDF/PCIe
// radix, the NIC/GPU rail mapping, the overlay config snippets, and the
// bench/verify plan with the gate ids each phase must turn green.
func BuildLLD(model map[string]any, s SSoT, overlay, gatesRaw map[string]any) (map[string]any, error) {
	bom := jsonx.Map(model["bom"])
	node := jsonx.Map(model["node"])
	perRack := pyfmt.ToInt(bom["nodes_per_rack"])
	gpus := pyfmt.ToInt(node["gpus"])
	nics := pyfmt.ToInt(node["nics"])
	rackNodes := []any{}
	for index := range perRack {
		rackNodes = append(rackNodes, rackNode(index, gpus, nics))
	}
	return map[string]any{
		"schema": LLDSSchema,
		"ssot":   ssotMap(s),
		"id":     model["id"],
		"title":  model["title"],
		"placement": map[string]any{
			"racks": pyfmt.ToInt(bom["racks"]), "nodes_per_rack": perRack,
			"gpu_per_node": gpus, "nics_per_node": nics,
			"rack": rackNodes,
		},
		"config":   configSnippets(overlay),
		"verify":   verifyPlan(gatesRaw),
		"bom":      bom,
		"node":     node,
		"underlay": jsonx.Map(model["underlay"]),
	}, nil
}

func rackNode(index, gpus, nics int) map[string]any {
	gpusPerSwitch := max(gpus/2, 1)
	nodes := []any{}
	for gpu := range gpus {
		nodes = append(nodes, map[string]any{
			"gpu": gpu, "bdf": bdf(index, gpu/gpusPerSwitch, gpu%gpusPerSwitch, 0),
			"pcie_switch": gpu / gpusPerSwitch,
		})
	}
	nicRows := []any{}
	for nic := range nics {
		nicRows = append(nicRows, map[string]any{
			"nic": nic, "bdf": bdf(index, nics/2+nic/2, nic%2, 1), "gpu": nic, "rail": nic,
		})
	}
	return map[string]any{"slot": index, "gpus": nodes, "nics": nicRows}
}

// bdf is the deterministic placeholder BDF: domain 0000, bus stepped by rack
// and switch, device by switch, function by lane. It is placement arithmetic,
// not a measurement; the census replaces it.
func bdf(rack, bus, dev, fn int) string {
	return fmt.Sprintf("%04x:%02x:%02x.%d", 0, 0x10+rack*0x20+bus, dev, fn)
}

func configSnippets(overlay map[string]any) []any {
	rows := []any{}
	anycast := pyfmt.Text(jsonx.Map(orAny(overlay["vxlan"], map[string]any{}))["anycast_mac"])
	mtu := pyfmt.ToInt(jsonx.Map(orAny(overlay["underlay"], map[string]any{}))["mtu_min"])
	ecmp := pyfmt.ToInt(jsonx.Map(orAny(overlay["underlay"], map[string]any{}))["ecmp_min"])
	for _, row := range jsonx.List(orAny(overlay["tenants"], []any{})) {
		tenant := jsonx.Map(row)
		if tenant == nil {
			continue
		}
		vnis := []string{}
		for _, vni := range jsonx.List(tenant["vnis"]) {
			vnis = append(vnis, pyfmt.Text(jsonx.Map(vni)["vni"]))
		}
		rows = append(rows, map[string]any{
			"tenant": pyfmt.Text(tenant["name"]), "vrf": pyfmt.Text(tenant["vrf"]),
			"vnis": vnis, "anycast_mac": anycast, "mtu": mtu, "ecmp_min": ecmp,
		})
	}
	return rows
}

func verifyPlan(gatesRaw map[string]any) []any {
	if gatesRaw == nil {
		return []any{}
	}
	profiles := jsonx.Map(gatesRaw["profiles"])
	bench := map[string]string{
		"gpu-node": "fab bench --bench nccl",
		"vtep":     "fab bench --bench overlay",
		"tenant":   "fab bench --bench multitenant",
		"switch":   "fab verify",
	}
	rows := []any{}
	for _, name := range []string{"gpu-node", "vtep", "tenant", "switch"} {
		ids := jsonx.Texts(profiles[name])
		if len(ids) == 0 {
			continue
		}
		rows = append(rows, map[string]any{
			"profile": name, "gates": ids, "command": bench[name],
		})
	}
	return rows
}

// RenderHLD is the high-level design as markdown. The timestamp is opt-in:
// pass "" for a byte-stable page, or an RFC3339 string to stamp the render.
func RenderHLD(doc map[string]any, timestamp string) string {
	lines := versionHeader(doc, timestamp)
	lines = append(lines,
		"",
		fmt.Sprintf("# %s - high-level design", pyfmt.Text(doc["title"])),
		"",
		fmt.Sprintf("Design `%s`, %s GPUs. Top down: tiers, overlay intent, software, gates, assumptions.",
			pyfmt.Text(doc["id"]), commaInt(pyfmt.ToInt(doc["gpus"]))),
		"",
		"## Tiers and radix",
		"",
		"| quantity | value |",
		"| --- | --- |",
	)
	fabric := jsonx.Map(doc["fabric"])
	tiers := jsonx.Map(doc["tiers"])
	lines = append(lines,
		fmt.Sprintf("| Nodes | %s |", commaInt(pyfmt.ToInt(fabric["nodes"]))),
		fmt.Sprintf("| Rails | %d |", pyfmt.ToInt(fabric["rails"])),
		fmt.Sprintf("| Leaf sets | %d |", pyfmt.ToInt(fabric["leafsets"])),
		fmt.Sprintf("| Leaf switches | %d |", pyfmt.ToInt(fabric["leaves"])),
		fmt.Sprintf("| Spine switches | %d |", pyfmt.ToInt(fabric["spines"])),
		fmt.Sprintf("| Leaf/spine radix | %d / %d |", pyfmt.ToInt(fabric["leaf_radix"]), pyfmt.ToInt(fabric["spine_radix"])),
		fmt.Sprintf("| Oversubscription | %d:1 |", pyfmt.ToInt(fabric["oversubscription"])),
		fmt.Sprintf("| Tiers needed (`radix.ClosPlan`) | %v |", tiers["tiers_needed"]),
		fmt.Sprintf("| Tier-2 capacity | %s nodes |", commaInt(pyfmt.ToInt(tiers["tier2_capacity"]))),
		"",
	)
	lines = append(lines, overlaySection(doc)...)
	lines = append(lines, softwareSection(doc)...)
	lines = append(lines, gateSection(doc)...)
	lines = append(lines, assumptionSection(jsonx.Map(doc["assumptions"]))...)
	return strings.Join(lines, "\n")
}

func overlaySection(doc map[string]any) []string {
	overlay := jsonx.Map(doc["overlay"])
	lines := []string{
		"## Overlay and tenancy intent",
		"",
		fmt.Sprintf("Site `%s`: MTU >= %d, ECMP >= %d paths, PFC priority %d, DSCP %d for RoCE, anycast MAC `%s`, encap overhead %d bytes.",
			pyfmt.Text(overlay["site"]), pyfmt.ToInt(overlay["mtu_min"]), pyfmt.ToInt(overlay["ecmp_min"]),
			pyfmt.ToInt(overlay["pfc_priority"]), pyfmt.ToInt(overlay["dscp_for_roce"]),
			pyfmt.Text(overlay["anycast_mac"]), pyfmt.ToInt(overlay["encap_overhead"])),
		"",
		"| tenant | VRF | RD | expected VTEPs | VNIs |",
		"| --- | --- | --- | --- | --- |",
	}
	for _, row := range jsonx.List(overlay["tenants"]) {
		tenant := jsonx.Map(row)
		vnis := []string{}
		for _, vni := range jsonx.List(tenant["vnis"]) {
			row := jsonx.Map(vni)
			vnis = append(vnis, fmt.Sprintf("%s/%s", pyfmt.Text(row["vni"]), pyfmt.Text(row["role"])))
		}
		lines = append(lines, fmt.Sprintf("| `%s` | `%s` | `%s` | %d | %s |",
			pyfmt.Text(tenant["name"]), pyfmt.Text(tenant["vrf"]), pyfmt.Text(tenant["rd"]),
			pyfmt.ToInt(tenant["expected_vteps"]), strings.Join(vnis, ", ")))
	}
	lines = append(lines, "")
	return lines
}

func softwareSection(doc map[string]any) []string {
	software := jsonx.Map(doc["software"])
	vendors := jsonx.Texts(software["vendors"])
	lines := []string{
		"## Software matrix",
		"",
		"Vendor templates: " + strings.Join(vendors, ", ") + ". The stack is rotated in lockstep by the stack-set gate; the authorities below are the sources the matrix answers to.",
		"",
		"| authority | publisher |",
		"| --- | --- |",
	}
	for _, row := range jsonx.List(software["authorities"]) {
		entry := jsonx.Map(row)
		lines = append(lines, fmt.Sprintf("| [%s](%s) | %s |", pyfmt.Text(entry["title"]), pyfmt.Text(entry["url"]), pyfmt.Text(entry["publisher"])))
	}
	lines = append(lines, "")
	return lines
}

func gateSection(doc map[string]any) []string {
	lines := []string{
		"## Gate profile summary",
		"",
		"| profile | gates | block | warn | degrade |",
		"| --- | --- | --- | --- | --- |",
	}
	for _, row := range jsonx.List(doc["gate_profiles"]) {
		profile := jsonx.Map(row)
		lines = append(lines, fmt.Sprintf("| `%s` | %d | %d | %d | %d |",
			pyfmt.Text(profile["profile"]), pyfmt.ToInt(profile["gates"]),
			pyfmt.ToInt(profile["block"]), pyfmt.ToInt(profile["warn"]), pyfmt.ToInt(profile["degrade"])))
	}
	lines = append(lines, "")
	return lines
}

// RenderLLD is the low-level design as markdown. Same byte-stability rule as
// RenderHLD: the timestamp is opt-in.
func RenderLLD(doc map[string]any, timestamp string) string {
	lines := versionHeader(doc, timestamp)
	placement := jsonx.Map(doc["placement"])
	lines = append(lines,
		"",
		fmt.Sprintf("# %s - low-level design", pyfmt.Text(doc["title"])),
		"",
		fmt.Sprintf("Design `%s`: %d racks x %d nodes, %d GPUs and %d NICs per node. BDFs are placement arithmetic; the census replaces them.",
			pyfmt.Text(doc["id"]), pyfmt.ToInt(placement["racks"]), pyfmt.ToInt(placement["nodes_per_rack"]),
			pyfmt.ToInt(placement["gpu_per_node"]), pyfmt.ToInt(placement["nics_per_node"])),
		"",
		"## Rack 0 placement",
		"",
		"| slot | gpu | BDF | PCIe switch | nic | BDF | rail |",
		"| --- | --- | --- | --- | --- | --- | --- |",
	)
	for index, row := range jsonx.List(placement["rack"]) {
		node := jsonx.Map(row)
		gpuRows := jsonx.List(node["gpus"])
		nicRows := jsonx.List(node["nics"])
		for gpu := range gpuRows {
			g := jsonx.Map(gpuRows[gpu])
			nic := jsonx.Map(nicRows[gpu])
			lines = append(lines, fmt.Sprintf("| %d | %d | `%s` | %d | %d | `%s` | %d |",
				index, pyfmt.ToInt(g["gpu"]), pyfmt.Text(g["bdf"]), pyfmt.ToInt(g["pcie_switch"]),
				pyfmt.ToInt(nic["nic"]), pyfmt.Text(nic["bdf"]), pyfmt.ToInt(nic["rail"])))
		}
	}
	lines = append(lines, "", "## Config snippets", "")
	for _, row := range jsonx.List(doc["config"]) {
		snippet := jsonx.Map(row)
		lines = append(lines,
			fmt.Sprintf("### %s (`%s`)", pyfmt.Text(snippet["tenant"]), pyfmt.Text(snippet["vrf"])),
			"",
			"```",
			fmt.Sprintf("mtu %d", pyfmt.ToInt(snippet["mtu"])),
			fmt.Sprintf("anycast-gw mac %s", pyfmt.Text(snippet["anycast_mac"])),
			fmt.Sprintf("ecmp minimum-paths %d", pyfmt.ToInt(snippet["ecmp_min"])),
		)
		for _, vni := range jsonx.Texts(snippet["vnis"]) {
			lines = append(lines, fmt.Sprintf("vxlan vni %s", vni))
		}
		lines = append(lines, "```", "")
	}
	lines = append(lines, "## Bench and verify plan", "", "| phase | command | gates |", "| --- | --- | --- |")
	for _, row := range jsonx.List(doc["verify"]) {
		plan := jsonx.Map(row)
		lines = append(lines, fmt.Sprintf("| `%s` | `%s` | %s |",
			pyfmt.Text(plan["profile"]), pyfmt.Text(plan["command"]), gateList(plan["gates"])))
	}
	lines = append(lines, "")
	return strings.Join(lines, "\n")
}

func gateList(v any) string {
	ids := jsonx.Texts(v)
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, "`"+id+"`")
	}
	return strings.Join(out, ", ")
}

// versionHeader is the shared version block: schema suffix, SSoT revision and
// content hash, and the timestamp only when one was asked for.
func versionHeader(doc map[string]any, timestamp string) []string {
	s := jsonx.Map(doc["ssot"])
	line := fmt.Sprintf("<!-- %s | ssot rev %d | sha256 %s", pyfmt.Text(doc["schema"]), pyfmt.ToInt(s["revision"]), pyfmt.Text(s["hash"]))
	if timestamp != "" {
		line += " | generated " + timestamp
	}
	return []string{line + " -->"}
}
