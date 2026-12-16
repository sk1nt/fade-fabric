// Package radix implements topology and radix.
// Radix is fan-out at a stage of the fabric — GPUs per PCIe root complex,
// server-facing ports per leaf, uplinks per leaf, oversubscription — and the
// tier plan that says whether a target fits under the radix on the box.
package radix

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/sk1nt/fade-fabric/internal/overlay"
	"github.com/sk1nt/fade-fabric/internal/pyfmt"
)

// StandardRailCount is the 8-wire GPU node: 8 GPUs, 8 NICs, one NIC per GPU.
const StandardRailCount = 8

// TierAssumptions is stated with every tier number, because a capacity claim
// without them is a number with no meaning.
const TierAssumptions = "same radix per layer, half of leaf ports down, one leaf-to-spine link each, 1:1"

var (
	uplinkRe    = regexp.MustCompile(`(?i)\b(spine|sp[0-9]|fabric|uplink|core|mh|mlag|peer|isl|l3|underlay)\b`)
	downlinkRe  = regexp.MustCompile(`(?i)\b(srv|server|node|host|gpu|worker|access|tor|db|edge|tail)\b`)
	speedRe     = regexp.MustCompile(`(?i)(\d+(?:\.\d+)?)\s*(G|T)`)
	bdfLooseRe  = regexp.MustCompile(`\b(?:([0-9a-fA-F]{4}):)?([0-9a-fA-F]{2}:[0-9a-fA-F]{2}\.[0-9a-fA-F])\b`)
	gpuClassRe  = regexp.MustCompile(`(?i)(VGA|3D controller|Display controller|Infiniband|Ethernet controller)`)
	vgaRe       = regexp.MustCompile(`(?i)(vga|3d controller|display controller)`)
	topoLinkRe  = regexp.MustCompile(`\b(X|SYS|NODE|PHB|PXB|PIX|NV\d+|CFL|INT)\b`)
	xgmiLinkRe  = regexp.MustCompile(`\b(X|XGMI\d*|PXMP|P2P|SYS|NODE|PHB|PXB|PIX)\b`)
	directRe    = regexp.MustCompile(`^(NV\d+|XGMI\d*)$`)
	cellSplitRe = regexp.MustCompile("\t| {2,}")
	nicColRe    = regexp.MustCompile(`^NIC\d+$`)
	rdmaSpeedRe = regexp.MustCompile(`(?i)(\d+(?:\.\d+)?)\s*Gbps`)
	ifaceRe     = regexp.MustCompile(`^==+\s*([a-zA-Z0-9._-]+)\s*==+$`)
	genLabelRe  = regexp.MustCompile(`gen\s*(\d+)`)
	numRe       = regexp.MustCompile(`\d+(?:\.\d+)?`)
	gtRe        = regexp.MustCompile(`(\d+(?:\.\d+)?)\s*GT/s`)
	widthRe     = regexp.MustCompile(`x(\d+)`)
	numaRe      = regexp.MustCompile(`numa[_ ]node[:=]?\s*(\d+)`)
)

var gpuDirectLocal = map[string]bool{"PIX": true, "PXB": true}

func ints(text string) []string {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) != "" {
			out = append(out, line)
		}
	}
	return out
}

// NodeRadix is GPUs per PCIe root complex, per-link width/gen, from sysfs + lspci.
func NodeRadix(facts map[string]any) map[string]any {
	pci := overlay.Section(facts, "pci")
	gpu := overlay.Section(facts, "gpu")
	bdfs := gpuBDFs(pci["lspci_nn"], gpu["nvidia_smi_L"])
	widths := map[string]map[string]string{}
	for _, line := range ints(pci["pcie_width_speed"]) {
		bdf := normBDF(line)
		if bdf == "" {
			continue
		}
		speed, _ := overlay.FirstGroup(line, `(\d+(?:\.\d+)?)\s*GT/s`)
		width, _ := overlay.FirstGroup(line, `x(\d+)`)
		numa, _ := overlay.FirstGroup(line, `numa[_ ]node[:=]?\s*(\d+)`)
		widths[bdf] = map[string]string{"speed": speed, "width": width, "numa": numa}
	}
	byRoot := map[string][]string{}
	for _, bdf := range bdfs {
		segment := strings.SplitN(bdf, ":", 2)[0]
		byRoot[segment] = append(byRoot[segment], bdf)
	}
	var gen []string
	var widthValues []int
	var numaSet []string
	for _, bdf := range bdfs {
		w, ok := widths[bdf]
		if !ok {
			continue
		}
		if w["speed"] != "" {
			gen = append(gen, w["speed"])
		}
		if isDigits(w["width"]) {
			n, _ := strconv.Atoi(w["width"])
			widthValues = append(widthValues, n)
		}
		if w["numa"] != "" {
			numaSet = append(numaSet, w["numa"])
		}
	}
	vendor := gpuVendor(gpu)
	amd := LinkFanout(XgmiMatrix(gpu["rocm_smi_showtopo"]), directRe)
	nvlink := LinkFanout(TopoMatrix(gpu["nvidia_smi_topo_m"]), directRe)
	pairs := mergePairs(TopoMatrix(gpu["nvidia_smi_topo_m"]), XgmiMatrix(gpu["rocm_smi_showtopo"]))
	rails := RailModel(pairs, overlay.Section(facts, "rdma"))

	gpusPerRoot := map[string]int{}
	for _, segment := range sortedStringKeys(byRoot) {
		gpusPerRoot[segment] = len(byRoot[segment])
	}
	maxPerRoot := 0
	for _, members := range byRoot {
		if len(members) > maxPerRoot {
			maxPerRoot = len(members)
		}
	}
	minWidth, maxWidth := 0, 0
	if len(widthValues) > 0 {
		minWidth, maxWidth = widthValues[0], widthValues[0]
		for _, w := range widthValues {
			if w < minWidth {
				minWidth = w
			}
			if w > maxWidth {
				maxWidth = w
			}
		}
	}
	slices.Sort(numaSet)
	numaSet = slices.Compact(numaSet)

	return map[string]any{
		"gpu_count":                 len(bdfs),
		"gpu_bdfs":                  toAny(bdfs),
		"vendor":                    vendor,
		"gpus_per_root_complex":     gpusPerRoot,
		"max_gpus_per_root_complex": maxPerRoot,
		"min_pcie_width":            minWidth,
		"max_pcie_width":            maxWidth,
		"min_pcie_gen":              minGen(gen),
		"numa_nodes":                toAny(numaSet),
		"aer":                       pci["aer_counters"],
		"nvlink":                    nvlink,
		"xgmi":                      amd,
		"rails":                     rails,
	}
}

// normBDF domain-qualifies a PCIe address so sysfs width tables join by segment.
func normBDF(text string) string {
	m := bdfLooseRe.FindStringSubmatch(text)
	if m == nil {
		return ""
	}
	segment, rest := m[1], m[2]
	if segment == "" {
		segment = "0000"
	}
	return strings.ToLower(segment + ":" + rest)
}

func gpuBDFs(lspciNN, nvidiaSmiL string) []string {
	var out []string
	for _, line := range ints(lspciNN) {
		if gpuClassRe.MatchString(line) && vgaRe.MatchString(line) {
			if bdf := normBDF(line); bdf != "" {
				out = append(out, bdf)
			}
		}
	}
	if len(out) == 0 {
		for _, line := range ints(nvidiaSmiL) {
			if bdf := normBDF(line); bdf != "" {
				out = append(out, bdf)
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func genOf(value string) (int, bool) {
	text := strings.ToLower(strings.TrimSpace(value))
	if m := genLabelRe.FindStringSubmatch(text); m != nil {
		n, _ := strconv.Atoi(m[1])
		return n, true
	}
	m := numRe.FindString(text)
	if m == "" {
		return 0, false
	}
	speed, _ := strconv.ParseFloat(m, 64)
	table := []struct {
		gen  int
		base float64
	}{{1, 2.5}, {2, 5.0}, {3, 8.0}, {4, 16.0}, {5, 32.0}, {6, 64.0}}
	for _, row := range table {
		if math.Abs(speed-row.base) < 0.05 {
			return row.gen, true
		}
	}
	return 0, false
}

func minGen(values []string) int {
	min := 0
	first := true
	for _, v := range values {
		gen, ok := genOf(v)
		if !ok {
			continue
		}
		if first || gen < min {
			min = gen
		}
		first = false
	}
	return min
}

// linkMatrix is a vendor GPU-to-GPU link table -> {"GPU0-GPU1": "XGMI"}.
func linkMatrix(text string, pattern *regexp.Regexp) map[string]string {
	var header []string
	pairs := map[string]string{}
	for _, line := range ints(text) {
		cells := cellSplitRe.Split(strings.TrimSpace(line), -1)
		for i := range cells {
			cells[i] = strings.TrimSpace(cells[i])
		}
		if len(header) == 0 && len(cells) > 0 && cells[0] == "GPU0" {
			header = cells
			continue
		}
		if len(header) > 0 && len(cells) > 0 && strings.HasPrefix(cells[0], "GPU") {
			row := cells[0]
			limit := len(cells)
			if len(header)+1 < limit {
				limit = len(header) + 1
			}
			for idx := 1; idx < limit; idx++ {
				label := header[idx-1]
				if label == "" || strings.HasPrefix(label, "CPU") || strings.HasPrefix(label, "NUMA") || strings.HasPrefix(label, "GPU NUMA") {
					continue
				}
				m := pattern.FindStringSubmatch(cells[idx])
				if m != nil {
					pairs[row+"-"+label] = m[1]
				}
			}
		}
	}
	return pairs
}

// TopoMatrix is `nvidia-smi topo -m` -> {"GPU0-GPU1": "NV4"}.
func TopoMatrix(nvidiaSmiTopoM string) map[string]string {
	return linkMatrix(nvidiaSmiTopoM, topoLinkRe)
}

// XgmiMatrix is `rocm-smi --showtopo` -> {"GPU0-GPU1": "XGMI"}.
func XgmiMatrix(rocmSmiShowtopo string) map[string]string {
	return linkMatrix(rocmSmiShowtopo, xgmiLinkRe)
}

func mergePairs(a, b map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range a {
		out[k] = v
	}
	for k, v := range b {
		out[k] = v
	}
	return out
}

// LinkFanout is direct links per GPU, and whether every GPU reaches every other.
func LinkFanout(pairs map[string]string, direct *regexp.Regexp) map[string]any {
	counts := map[string]int{}
	gpus := map[string]bool{}
	for key, cls := range pairs {
		parts := strings.SplitN(key, "-", 2)
		left, right := parts[0], ""
		if len(parts) > 1 {
			right = parts[1]
		}
		gpus[left] = true
		if right != "" {
			gpus[right] = true
		}
		if direct.MatchString(cls) {
			counts[left]++
		}
	}
	names := sortedStringKeys(gpus)
	perGPU := map[string]int{}
	min := 0
	first := true
	for _, gpu := range names {
		perGPU[gpu] = counts[gpu]
		if first || counts[gpu] < min {
			min = counts[gpu]
		}
		first = false
	}
	fullMesh := len(names) > 0 && min >= len(names)-1
	return map[string]any{
		"per_gpu":    perGPU,
		"gpus":       len(names),
		"min_fanout": min,
		"full_mesh":  fullMesh,
	}
}

// GpuVendor says which accelerator stack the box runs.
func GpuVendor(gpu map[string]string) string {
	if strings.TrimSpace(gpu["nvidia_smi_L"]) != "" {
		return "nvidia"
	}
	if strings.TrimSpace(gpu["rocm_smi_showproductname"]) != "" || strings.TrimSpace(gpu["rocminfo"]) != "" {
		return "amd"
	}
	return "none"
}

func gpuVendor(gpu map[string]string) string { return GpuVendor(gpu) }

// NicCensus lists physical NICs, speed, MTU, pause counters.
func NicCensus(facts map[string]any) []map[string]any {
	data := overlay.Section(facts, "net")
	var rows []map[string]any
	current := map[string]any{}
	hasCurrent := false
	for _, line := range ints(data["netdev_sysfs"]) {
		m := ifaceRe.FindStringSubmatch(strings.TrimSpace(line))
		if m != nil {
			if hasCurrent {
				rows = append(rows, current)
			}
			current = map[string]any{"ifname": m[1]}
			hasCurrent = true
			continue
		}
		parts := strings.SplitN(line, "=", 2)
		if len(parts) == 2 && hasCurrent && strings.TrimSpace(parts[0]) != "" {
			current[strings.TrimSpace(parts[0])] = strings.TrimSpace(parts[1])
		}
	}
	if hasCurrent {
		rows = append(rows, current)
	}
	for _, row := range rows {
		speed := anyText(row["speed"])
		if isDigits(speed) {
			n, _ := strconv.Atoi(speed)
			if n > 0 {
				row["speed_mbps"] = n
			}
		}
		delete(row, "ifname_mtu")
	}
	return rows
}

// GpuNICAffinity reads GPU-to-NIC pairing out of a vendor link table.
func GpuNICAffinity(pairs map[string]string) []map[string]any {
	keys := sortedStringKeys(pairs)
	var rows []map[string]any
	for _, key := range keys {
		cls := pairs[key]
		parts := strings.SplitN(key, "-", 2)
		left, right := parts[0], ""
		if len(parts) > 1 {
			right = parts[1]
		}
		var gpu, nic string
		if strings.HasPrefix(left, "GPU") && nicColRe.MatchString(right) {
			gpu, nic = left, right
		} else if strings.HasPrefix(right, "GPU") && nicColRe.MatchString(left) {
			gpu, nic = right, left
		} else {
			continue
		}
		rows = append(rows, map[string]any{
			"gpu": gpu, "nic": nic, "class": cls, "same_switch": gpuDirectLocal[cls],
		})
	}
	return rows
}

// RailModel is the rail layout as built: rails, per-GPU local NIC, speed, and
// the standard-8-wire check.
func RailModel(pairs map[string]string, rdma map[string]string) map[string]any {
	affinity := GpuNICAffinity(pairs)
	gpuSet := map[string]bool{}
	railSet := map[string]bool{}
	local := map[string][]string{}
	for _, row := range affinity {
		gpuSet[row["gpu"].(string)] = true
		railSet[row["nic"].(string)] = true
		if row["same_switch"].(bool) {
			local[row["gpu"].(string)] = append(local[row["gpu"].(string)], row["nic"].(string))
		}
	}
	gpus := sortedStringKeys(gpuSet)
	rails := sortedStringKeys(railSet)
	for gpu := range local {
		slices.Sort(local[gpu])
	}
	var joined []string
	for _, v := range rdma {
		joined = append(joined, v)
	}
	var speeds []float64
	for _, m := range rdmaSpeedRe.FindAllStringSubmatch(strings.Join(joined, " "), -1) {
		f, _ := strconv.ParseFloat(m[1], 64)
		speeds = append(speeds, f)
	}
	speed := 0.0
	for _, s := range speeds {
		if s > speed {
			speed = s
		}
	}
	everyGPULocal := len(gpus) > 0
	for _, gpu := range gpus {
		if len(local[gpu]) == 0 {
			everyGPULocal = false
		}
	}
	status := "skip"
	reason := any("the vendor link table names no NIC column: the GPU-to-NIC pairing is unknown")
	if len(affinity) > 0 {
		status = "ok"
		reason = nil
	}
	return map[string]any{
		"status":                  status,
		"reason":                  reason,
		"gpus":                    len(gpus),
		"rails":                   len(rails),
		"rail_names":              toAny(rails),
		"local_nic_per_gpu":       local,
		"gpu_to_nic":              affinity,
		"every_gpu_has_local_nic": everyGPULocal,
		"standard_eight_wire":     len(gpus) == StandardRailCount && len(rails) == StandardRailCount && everyGPULocal,
		"rail_speed_gbps":         speed,
		"aggregate_node_gbps":     speed * float64(len(rails)),
	}
}

// TierCapacity is the endpoints a Clos of `tiers` layers holds.
func TierCapacity(radix, tiers int) int {
	if radix <= 0 {
		return 0
	}
	if tiers <= 2 {
		return radix * radix / 2
	}
	return radix * radix * radix / 8
}

// ClosPlan says whether the target fits under the radix on the box.
func ClosPlan(design map[string]any, measuredRadix int) map[string]any {
	block, _ := orAny(design["underlay"], design).(map[string]any)
	if block == nil {
		block = design
	}
	target := toInt(orAny(block["target_nodes"], 0))
	leafRadix := toInt(orAny(block["leaf_radix"], measuredRadix, 0))
	spineRadix := toInt(orAny(block["spine_radix"], leafRadix, 0))
	superRadix := toInt(orAny(block["super_spine_radix"], max(leafRadix, spineRadix), 0))
	oversub := toFloat(orAny(block["oversubscription"], 1))
	options := anyList(orAny(design["radix_options"], block["radix_options"]))
	if target == 0 {
		return map[string]any{"status": "skip", "reason": "design file names no target_nodes: nothing to size against"}
	}
	if leafRadix == 0 {
		return map[string]any{"status": "skip", "reason": "no leaf radix in the design file and no switch radix measured"}
	}
	radix := min(leafRadix, spineRadix)
	two := float64(TierCapacity(radix, 2)) * oversub
	three := float64(TierCapacity(radix, 3)) * oversub
	tiers := 0
	if float64(target) <= two {
		tiers = 2
	} else if float64(target) <= three {
		tiers = 3
	}
	leaves := ceilDiv(target, max(radix/2, 1))
	spineDiv := radix
	if tiers != 2 {
		spineDiv = radix / 2
	}
	spines := ceilDiv(leaves, max(spineDiv, 1))
	superSpines := 0
	if tiers >= 3 {
		superSpines = ceilDiv(spines, max(radix/2, 1))
	}
	uplinksNeeded := spines
	if tiers != 2 {
		uplinksNeeded = max(spines, radix/2)
	}
	fits := float64(uplinksNeeded) <= float64(radix)/2
	overTier3 := max(0, target-int(three))
	tier3Bound := "super-spine radix"
	if superRadix >= radix {
		tier3Bound = "leaf/spine radix"
	}
	measured := any(nil)
	if measuredRadix != 0 {
		measured = measuredRadix
	}
	var alternatives []map[string]any
	for _, opt := range options {
		om, _ := opt.(map[string]any)
		if om == nil {
			continue
		}
		optRadix := toInt(om["radix"])
		name := anyText(om["name"])
		if name == "" {
			name = fmt.Sprintf("radix-%d", optRadix)
		}
		t2 := float64(TierCapacity(optRadix, 2)) * oversub
		t3 := float64(TierCapacity(optRadix, 3)) * oversub
		alternatives = append(alternatives, map[string]any{
			"name":           name,
			"radix":          optRadix,
			"tier2_capacity": int(t2),
			"tier3_capacity": int(t3),
			"fits_at_tier2":  float64(target) <= t2,
		})
	}
	return map[string]any{
		"status":              "ok",
		"assumptions":         TierAssumptions,
		"target_nodes":        target,
		"leaf_radix":          leafRadix,
		"spine_radix":         spineRadix,
		"super_spine_radix":   superRadix,
		"tier3_bound_by":      tier3Bound,
		"measured_radix":      measured,
		"oversubscription":    oversub,
		"tiers_needed":        tiers,
		"super_spine_needed":  tiers >= 3,
		"tier2_capacity":      int(two),
		"tier3_capacity":      int(three),
		"nodes_over_tier2":    max(0, target-int(two)),
		"nodes_over_tier3":    overTier3,
		"leaves_needed":       leaves,
		"spines_needed":       spines,
		"super_spines_needed": superSpines,
		"leaf_uplinks_needed": uplinksNeeded,
		"leaf_uplink_budget":  radix / 2,
		"leaf_uplinks_fit":    fits,
		"radix_alternatives":  alternatives,
	}
}

func ceilDiv(a, b int) int {
	if b <= 0 {
		return 0
	}
	return (a + b - 1) / b
}

// SwitchRadix is ports per switch, up/down classification, LAGs, oversubscription.
func SwitchRadix(nos map[string]any) map[string]any {
	rows := overlay.ParseTable(anyText(overlay.NosValue(nos, "interfaces.status")["text"]))
	if len(rows) == 0 {
		return map[string]any{"status": "skip", "reason": "no interfaces.status capture"}
	}
	up, down, lagPorts := 0, 0, 0
	upBW, downBW := 0.0, 0.0
	for _, row := range rows {
		name := orStr(row["Interface"], row["Port"], row["Name"], "")
		var descParts []string
		for _, k := range sortedStringKeys(row) {
			if row[k] != "" {
				descParts = append(descParts, row[k])
			}
		}
		description := strings.Join(descParts, " ")
		speed := speedMbps(orStr(row["Speed"], row["Bandwidth"], ""))
		isUp := uplinkRe.MatchString(description) && !downlinkRe.MatchString(name)
		isDown := downlinkRe.MatchString(description)
		if isUp {
			up++
			upBW += speed
		} else if isDown {
			down++
			downBW += speed
		}
		if strings.HasPrefix(strings.ToUpper(row["Type"]), "LAG") ||
			startsWithAny(strings.ToLower(name), "port-channel", "po", "bond", "lag") {
			lagPorts++
		}
	}
	oversub := any(nil)
	if upBW != 0 {
		oversub = pyfmt.PyRound(downBW/upBW, 2)
	}
	return map[string]any{
		"status":                  "ok",
		"port_count":              len(rows),
		"uplinks":                 up,
		"downlinks":               down,
		"lag_ports":               lagPorts,
		"uplink_bandwidth_gbps":   pyfmt.PyRound(upBW, 1),
		"downlink_bandwidth_gbps": pyfmt.PyRound(downBW, 1),
		"oversubscription":        oversub,
		"radix":                   down,
	}
}

// oversubOut is Python's max(..., default=0): the float max when any switch has a
// truthy oversubscription, else the int 0 — not 0.0.
func oversubOut(max float64, found bool) any {
	if found {
		return max
	}
	return 0
}

// aggregateOut is the same rule for node_aggregate_gbps: Python's
// max(..., default=0) yields the int 0 when no node has an ok rail model, and
// the artifact must not print 0.0 in its place.
func aggregateOut(max float64, found bool) any {
	if found {
		return max
	}
	return 0
}

func speedMbps(text string) float64 {
	m := speedRe.FindStringSubmatch(text)
	if m == nil {
		return 0.0
	}
	value, _ := strconv.ParseFloat(m[1], 64)
	if strings.ToUpper(m[2]) == "T" {
		return value * 1000
	}
	return value
}

// LldpLinks is the underlay adjacency as the switch sees it.
func LldpLinks(nos map[string]any) []map[string]any {
	rows := overlay.ParseTable(anyText(overlay.NosValue(nos, "underlay.lldp_neighbors")["text"]))
	var out []map[string]any
	for _, row := range rows {
		local := orStr(row["LocalPort"], row["Port"], row["Interface"], "")
		remote := orStr(row["RemoteSystem"], row["Neighbor"], row["RemoteDevice"], "")
		remotePort := orStr(row["RemotePort"], row["Port ID"], "")
		if local != "" && remote != "" {
			out = append(out, map[string]any{"local": local, "remote": remote, "remote_port": remotePort})
		}
	}
	return out
}

// Build is topo.json: nodes, switches, links, and every radix number in one place.
func Build(factsByTarget map[string]map[string]any, nosByTarget map[string]map[string]any, overlayModel map[string]any, design map[string]any) map[string]any {
	nodes := map[string]map[string]any{}
	for _, name := range sortedStringKeys(factsByTarget) {
		nodes[name] = NodeRadix(factsByTarget[name])
	}
	switches := map[string]map[string]any{}
	for _, name := range sortedStringKeys(nosByTarget) {
		switches[name] = SwitchRadix(nosByTarget[name])
	}
	var links []map[string]any
	for _, name := range sortedStringKeys(nosByTarget) {
		for _, link := range LldpLinks(nosByTarget[name]) {
			row := map[string]any{"switch": name}
			for k, v := range link {
				row[k] = v
			}
			links = append(links, row)
		}
	}
	linkClasses := map[string]map[string]string{}
	nics := map[string]any{}
	rails := map[string]any{}
	for _, name := range sortedStringKeys(factsByTarget) {
		facts := factsByTarget[name]
		linkClasses[name] = mergePairs(TopoMatrix(overlay.Section(facts, "gpu")["nvidia_smi_topo_m"]), XgmiMatrix(overlay.Section(facts, "gpu")["rocm_smi_showtopo"]))
		nics[name] = NicCensus(facts)
		rails[name] = nodes[name]["rails"]
	}
	var switchMetrics []map[string]any
	for _, name := range sortedStringKeys(switches) {
		if switches[name]["status"] == "ok" {
			switchMetrics = append(switchMetrics, switches[name])
		}
	}
	measuredRadix := 0
	for _, sw := range switchMetrics {
		if r := toInt(sw["radix"]) + toInt(sw["uplinks"]); r > measuredRadix {
			measuredRadix = r
		}
	}
	clos := ClosPlan(design, measuredRadix)

	nodeMetrics := make([]map[string]any, 0, len(nodes))
	for _, name := range sortedStringKeys(nodes) {
		nodeMetrics = append(nodeMetrics, nodes[name])
	}

	vendorSet := map[string]bool{}
	minNVLink, hasNVLink := 0, false
	nvMesh, hasNVMesh := 0, false
	minXGMI, hasXGMI := 0, false
	xgmiMesh, hasXGMITMesh := 0, false
	railMin, hasRailMin := 0, false
	eightWire, hasEight := 0, false
	localAffinity, hasAffinity := 0, false
	maxPerRoot, minWidth, minGen := 0, 0, 0
	downlinkMax, uplinkMin := 0, 0
	hasUplink := false
	oversubMax := 0.0
	hasOversub := false
	hasAggregate := false
	aggregate := 0.0
	for _, node := range nodeMetrics {
		if v := node["vendor"].(string); v != "none" {
			vendorSet[v] = true
		}
		if m := node["max_gpus_per_root_complex"].(int); m > maxPerRoot {
			maxPerRoot = m
		}
		if w := node["min_pcie_width"].(int); w > 0 && (minWidth == 0 || w < minWidth) {
			minWidth = w
		}
		if g := node["min_pcie_gen"].(int); g > 0 && (minGen == 0 || g < minGen) {
			minGen = g
		}
		nv := node["nvlink"].(map[string]any)
		if nv["gpus"].(int) > 0 {
			f := nv["min_fanout"].(int)
			if !hasNVLink || f < minNVLink {
				minNVLink = f
			}
			hasNVLink = true
			mesh := 0
			if nv["full_mesh"].(bool) {
				mesh = 1
			}
			if !hasNVMesh || mesh < nvMesh {
				nvMesh = mesh
			}
			hasNVMesh = true
		}
		xg := node["xgmi"].(map[string]any)
		if xg["gpus"].(int) > 0 {
			f := xg["min_fanout"].(int)
			if !hasXGMI || f < minXGMI {
				minXGMI = f
			}
			hasXGMI = true
			mesh := 0
			if xg["full_mesh"].(bool) {
				mesh = 1
			}
			if !hasXGMITMesh || mesh < xgmiMesh {
				xgmiMesh = mesh
			}
			hasXGMITMesh = true
		}
		rl := node["rails"].(map[string]any)
		if rl["status"] == "ok" {
			if r := rl["rails"].(int); !hasRailMin || r < railMin {
				railMin = r
			}
			hasRailMin = true
			ew := 0
			if rl["standard_eight_wire"].(bool) {
				ew = 1
			}
			if !hasEight || ew < eightWire {
				eightWire = ew
			}
			hasEight = true
			la := 0
			if rl["every_gpu_has_local_nic"].(bool) {
				la = 1
			}
			if !hasAffinity || la < localAffinity {
				localAffinity = la
			}
			hasAffinity = true
			if a := rl["aggregate_node_gbps"].(float64); !hasAggregate || a > aggregate {
				aggregate = a
			}
			hasAggregate = true
		}
	}
	for _, sw := range switchMetrics {
		if r := toInt(sw["radix"]); r > downlinkMax {
			downlinkMax = r
		}
		if u := toInt(sw["uplinks"]); !hasUplink || u < uplinkMin {
			uplinkMin = u
		}
		hasUplink = true
		if o := sw["oversubscription"]; o != nil && toFloat(o) != 0 {
			hasOversub = true
			if toFloat(o) > oversubMax {
				oversubMax = toFloat(o)
			}
		}
	}
	vendors := sortedBool(vendorSet)
	overlayRadix := map[string]any{}
	if overlayModel != nil {
		if r, ok := overlayModel["radix"].(map[string]any); ok {
			overlayRadix = r
		}
	}
	return map[string]any{
		"schema":       "fade-fabric.topo.v1",
		"nodes":        nodes,
		"switches":     switches,
		"links":        links,
		"link_classes": linkClasses,
		"nics":         nics,
		"rails":        rails,
		"clos":         clos,
		"radix": map[string]any{
			"node_gpu_max_per_root_complex": maxPerRoot,
			"node_gpu_min_pcie_width":       minWidth,
			"node_gpu_min_pcie_gen":         minGen,
			"switch_downlink_max":           downlinkMax,
			"switch_uplink_min":             uplinkMin,
			"switch_oversubscription_max":   oversubOut(oversubMax, hasOversub),
			"link_count":                    len(links),
			"node_gpu_vendor":               toAny(vendors),
			"node_gpu_min_nvlink_fanout":    nilIfNoInt(hasNVLink, minNVLink),
			"node_gpu_nvlink_full_mesh":     nilIfNoInt(hasNVMesh, nvMesh),
			"node_gpu_min_xgmi_fanout":      nilIfNoInt(hasXGMI, minXGMI),
			"node_gpu_xgmi_full_mesh":       nilIfNoInt(hasXGMITMesh, xgmiMesh),
			"rail_min":                      nilIfNoInt(hasRailMin, railMin),
			"standard_eight_wire":           nilIfNoInt(hasEight, eightWire),
			"gpu_nic_local_affinity":        nilIfNoInt(hasAffinity, localAffinity),
			"node_aggregate_gbps":           aggregateOut(aggregate, hasAggregate),
			"clos":                          clos,
			"overlay":                       overlayRadix,
		},
	}
}

// Summarize is the topo one-liner block.
func Summarize(topo map[string]any) string {
	radix, _ := topo["radix"].(map[string]any)
	if radix == nil {
		radix = map[string]any{}
	}
	overlayR, _ := radix["overlay"].(map[string]any)
	vendors := textList(radix["node_gpu_vendor"])
	var linkParts []string
	for _, name := range []string{"nvlink", "xgmi"} {
		fan := radix["node_gpu_min_"+name+"_fanout"]
		if fan == nil {
			continue
		}
		linkParts = append(linkParts, fmt.Sprintf("%s fan-out %s, full mesh %s",
			name, pyfmt.PyStr(fan), pyfmt.PyStr(radix["node_gpu_"+name+"_full_mesh"])))
	}
	links := strings.Join(linkParts, " ")
	if links == "" {
		links = "no accelerator link table"
	}
	railsMap, _ := topo["rails"].(map[string]any)
	var rails []map[string]any
	for _, name := range sortedStringKeys(railsMap) {
		if rm, ok := railsMap[name].(map[string]any); ok && rm["status"] == "ok" {
			rails = append(rails, rm)
		}
	}
	railLine := "no NIC column in any link table"
	if len(rails) > 0 {
		eight := "8-wire"
		minR := 0
		for i, row := range rails {
			if i == 0 || row["rails"].(int) < minR {
				minR = row["rails"].(int)
			}
			if !row["standard_eight_wire"].(bool) {
				eight = ""
			}
		}
		if eight == "" {
			eight = fmt.Sprintf("%d-wire", minR)
		}
		aggregate := 0
		for _, row := range rails {
			if a := int(row["aggregate_node_gbps"].(float64)); a > aggregate {
				aggregate = a
			}
		}
		localNIC := true
		for _, row := range rails {
			if !row["every_gpu_has_local_nic"].(bool) {
				localNIC = false
			}
		}
		railLine = fmt.Sprintf("rails %s/node, %d Gb/s/node, local NIC per GPU %t", eight, aggregate, localNIC)
	}
	clos, _ := topo["clos"].(map[string]any)
	tierLine := "no tier plan"
	if clos != nil {
		if r, ok := clos["reason"].(string); ok {
			tierLine = r
		}
		if clos["status"] == "ok" {
			tierRadix := min(toInt(clos["leaf_radix"]), toInt(clos["spine_radix"]))
			super := "not needed"
			if pyfmt.PyBool(clos["super_spine_needed"]) {
				super = "needed"
			}
			tierLine = fmt.Sprintf("%d nodes: %d tiers at radix %d (2-tier cap %d), leaves %d, spines %d, super-spine %s",
				toInt(clos["target_nodes"]), toInt(clos["tiers_needed"]), tierRadix, toInt(clos["tier2_capacity"]),
				toInt(clos["leaves_needed"]), toInt(clos["spines_needed"]), super)
		}
	}
	return fmt.Sprintf(
		"topo: %d nodes, %d switches, %d LLDP links | gpu vendor %s, max GPUs/root %d, min PCIe x%d gen%d | %s | %s | leaf downlinks %d, oversub %s | %s | overlay VTEPs/VNI %d, BUM fan-out %d",
		len(anyMap(topo["nodes"])), len(anyMap(topo["switches"])), toInt(radix["link_count"]),
		empty(strings.Join(vendors, "/"), "none"), toInt(radix["node_gpu_max_per_root_complex"]),
		toInt(radix["node_gpu_min_pcie_width"]), toInt(radix["node_gpu_min_pcie_gen"]),
		// The f-string renders the raw value: an int 0 is "0", a float 0.0 is
		// "0.0", and the artifact carries whichever the build produced. A
		// missing key is the default 0; a present null is None, not 0.
		links, railLine, toInt(radix["switch_downlink_max"]), pyfmt.PyRepr(oversubMax(radix)),
		tierLine, toInt(orAny(overlayR["max_vni_vtep_radix"], 0)), toInt(orAny(overlayR["max_bum_fanout"], 0)),
	)
}

func anyMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

// oversubMax is radix.get("switch_oversubscription_max", 0): the raw value for
// the summary line, defaulting to 0 only when the key is absent.
func oversubMax(radix map[string]any) any {
	if v, ok := radix["switch_oversubscription_max"]; ok {
		return v
	}
	return 0
}

func toAny(strs []string) []any {
	out := make([]any, len(strs))
	for i, s := range strs {
		out[i] = s
	}
	return out
}

func nilIfNoInt(ok bool, n int) any {
	if !ok {
		return nil
	}
	return n
}

func orAny(vals ...any) any {
	for _, v := range vals {
		if pyfmt.PyBool(v) {
			return v
		}
	}
	return nil
}

func orStr(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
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

func toFloat(v any) float64 {
	switch t := v.(type) {
	case int:
		return float64(t)
	case float64:
		return t
	default:
		return 0
	}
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

func startsWithAny(s string, prefixes ...string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

func empty(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}

func sortedStringKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func sortedBool(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
