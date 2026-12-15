// Package dpu implements the DPU / SmartNIC model —
// what offload exists, who owns the eSwitch, what GDR can do. Absence is a
// result: a box with no DPU gets devices: [] and every check skip, never a pass.
package dpu

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/sk1nt/fade-fabric/internal/overlay"
	"github.com/sk1nt/fade-fabric/internal/pyfmt"
)

// Schema is the dpu model's schema suffix.
const Schema = "fade-fabric.dpu.v1"

type family struct {
	pattern string
	name    string
	capable bool
}

var dpuFamilies = []family{
	{`bluefield`, "nvidia-bluefield", true},
	{`pensando|netronome|quickchip|nexus`, "amd-pensando", true},
	{`ipu|netxtreme-c|e2000|e2200`, "intel-ipu", true},
	{`connectx|infiniband|mt412|mt416|mt413`, "nvidia-connectx", false},
	{`bcm.*roce|broadcom.*ethernet`, "broadcom-truflow", false},
	{`qlogic|marvell.*roce|fastlinx`, "marvell-fastlinx", false},
}

var (
	offloadLineRe = regexp.MustCompile(`^([0-9a-fA-F]{4}:[0-9a-fA-F]{2}:[0-9a-fA-F]{2}\.\d):\s*(.*)$`)
	eswitchHeadRe = regexp.MustCompile(`^==\s*(\S+)\s*==$`)
	modeRe        = regexp.MustCompile(`\bmode\s+(\w+)`)
	mlxconfigRe   = regexp.MustCompile(`(?m)^\s*(INTERNAL_CPU_\w+|PCI_SWITCH_MODEL|NUM_OF_PLANES)\s*=\s*(\S+)`)
	intRe         = regexp.MustCompile(`\d+`)
	serviceRe     = regexp.MustCompile(`(\S+)=([A-Za-z]+)`)
	peermemRe     = regexp.MustCompile(`\bnvidia_peermem\b|\bpeermem\b`)
	gdsToolsRe    = regexp.MustCompile(`gdscheck|gdsio|dam\.sh`)
	nvmeFabRe     = regexp.MustCompile(`(?i)discovery\.conf|nqn`)
	rdmaLinkRe    = regexp.MustCompile(`rdma_link|link_layer`)
	migRe         = regexp.MustCompile(`(?i)MIG Mode:\s*Enabled|mig.*enabled`)
	mpsRe         = regexp.MustCompile(`mps-running`)
	vgpuRe        = regexp.MustCompile(`(?i)vGPU Type|Virtualization Mode\s*:\s*(GPU\ Remoting|vGPU)`)
	activeRe      = regexp.MustCompile(`\bactive\b`)
	docaRe        = regexp.MustCompile(`(?i)true|doca`)
	gdsPatterns   = []string{`GDS release version:\s*([\d.]+)`, `\bGDS\s+([\d.]+)`}
)

// OffloadDevices filters `lspci -nn -D` lines to offload-capable silicon.
func OffloadDevices(lspciOffloadDevices string) []map[string]any {
	var rows []map[string]any
	for _, line := range strings.Split(lspciOffloadDevices, "\n") {
		m := offloadLineRe.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		bdf, text := m[1], m[2]
		familyName, capable := "other", false
		for _, f := range dpuFamilies {
			re := regexp.MustCompile(`(?i)` + f.pattern)
			if re.MatchString(text) {
				familyName, capable = f.name, f.capable
				break
			}
		}
		rows = append(rows, map[string]any{
			"bdf": bdf, "description": text, "family": familyName, "dpu_capable": capable,
		})
	}
	return rows
}

// EswitchModes parses `devlink dev eswitch show` blocks into {dev, mode}.
func EswitchModes(eswitchMode string) []map[string]any {
	var rows []map[string]any
	current := map[string]any{}
	hasCurrent := false
	for _, line := range strings.Split(eswitchMode, "\n") {
		text := strings.TrimSpace(line)
		if m := eswitchHeadRe.FindStringSubmatch(text); m != nil {
			current = map[string]any{"dev": m[1]}
			hasCurrent = true
			rows = append(rows, current)
			continue
		}
		if m := modeRe.FindStringSubmatch(text); m != nil && hasCurrent {
			current["mode"] = m[1]
		} else if strings.HasPrefix(text, "pci/") && hasCurrent && current["dev"] == nil {
			current = map[string]any{"dev": strings.Split(text, ":")[0]}
			rows = append(rows, current)
		}
	}
	var out []map[string]any
	for _, row := range rows {
		if row["dev"] != nil {
			out = append(out, row)
		}
	}
	return out
}

// MlxconfigFlags parses `mlxconfig -q` parameters, keyed by name.
func MlxconfigFlags(mlxconfigInternalCPU string) map[string]any {
	flags := map[string]any{}
	for _, m := range mlxconfigRe.FindAllStringSubmatch(mlxconfigInternalCPU, -1) {
		flags[m[1]] = m[2]
	}
	return flags
}

// RepresentorNames collects `/sys/class/net/*/phys_port_name` values.
func RepresentorNames(representors string) []string {
	var out []string
	for _, line := range strings.Split(representors, "\n") {
		parts := strings.SplitN(line, "=", 2)
		name := strings.TrimSpace(parts[len(parts)-1])
		if name != "" && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}

func firstInt(text string) any {
	m := intRe.FindString(strings.TrimSpace(text))
	if m == "" {
		return nil
	}
	var n int
	fmt.Sscanf(m, "%d", &n)
	return n
}

func services(text string) map[string]any {
	out := map[string]any{}
	for _, m := range serviceRe.FindAllStringSubmatch(text, -1) {
		out[m[1]] = m[2]
	}
	return out
}

func firstGroup(patterns []string, text string) any {
	for _, p := range patterns {
		re := regexp.MustCompile(p)
		if m := re.FindStringSubmatch(text); m != nil {
			return m[1]
		}
	}
	return nil
}

// GdrState reads the GDR census section into the booleans and versions GDR needs.
func GdrState(gdr map[string]string) map[string]any {
	peermem := gdr["peermem"]
	gds := gdr["gds"]
	nvmeof := gdr["nvme_of"]
	gpuPart := gdr["gpu_partitioning"]
	return map[string]any{
		"peermem_loaded":     peermemRe.MatchString(peermem),
		"gds_version":        firstGroup(gdsPatterns, gds),
		"gds_tools_present":  gdsToolsRe.MatchString(gds),
		"nvme_hosts_present": strings.TrimSpace(nvmeof) != "",
		"nvme_fabrics":       nvmeFabRe.MatchString(nvmeof),
		"rdma_links":         len(rdmaLinkRe.FindAllString(gdr["rdma_resources"], -1)),
		"gpu_mig_enabled":    migRe.MatchString(gpuPart),
		"gpu_mps_running":    mpsRe.MatchString(gpuPart),
		"gpu_vgpu":           vgpuRe.MatchString(gpuPart),
		"imex_active":        activeRe.MatchString(gdr["imex"]),
	}
}

// Checks is the DPU verdict set, one row per question.
func Checks(devices []map[string]any, modes []map[string]any, flags map[string]any, reps []string, offload map[string]any, gdr map[string]any) []map[string]any {
	dpuPresent := false
	for _, row := range devices {
		if pyfmt.PyBool(row["dpu_capable"]) {
			dpuPresent = true
			break
		}
	}
	switchdev := false
	for _, row := range modes {
		if row["mode"] == "switchdev" {
			switchdev = true
			break
		}
	}
	armManaged := len(reps) > 0
	for _, row := range modes {
		if row["mode"] != nil {
			armManaged = true
		}
	}
	var out []map[string]any
	add := func(id, verdict, detail string) {
		out = append(out, map[string]any{"id": id, "verdict": verdict, "detail": detail})
	}

	if len(devices) == 0 {
		add("dpu.present", "skip", "no offload-capable silicon visible in lspci")
	} else {
		add("dpu.present", "pass", fmt.Sprintf("%d offload functions, dpu-capable=%t", len(devices), dpuPresent))
	}

	if !dpuPresent {
		add("dpu.switchdev", "skip", "no DPU-class device: eSwitch mode is not a fabric factor here")
	} else if len(modes) == 0 {
		add("dpu.switchdev", "skip", "devlink dev eswitch show returned nothing (needs root, and devlink present)")
	} else if switchdev {
		add("dpu.switchdev", "pass", "eSwitch in switchdev mode: representors and tc/OVS offload are available")
	} else {
		add("dpu.switchdev", "fail", "eSwitch in legacy mode: the Arm side cannot own the data path, so OVS-DOCA/DPU offload is off")
	}

	if !dpuPresent {
		add("dpu.arm_side_managed", "skip", "no DPU-class device")
	} else if armManaged {
		add("dpu.arm_side_managed", "pass", fmt.Sprintf("%d representors visible from the host", len(reps)))
	} else {
		add("dpu.arm_side_managed", "fail", "no representors and no eSwitch query: the DPU data path is invisible from this host")
	}

	if pyfmt.PyBool(gdr["peermem_loaded"]) {
		add("gdr.peermem", "pass", "nvidia_peermem loaded: NCCL/RCCL can register GPU memory for RDMA")
	} else {
		add("gdr.peermem", "fail", "no peermem: collectives stage through host RAM, so the GPU sits out of the RDMA path")
	}

	ovsPresent := pyfmt.PyBool(offload["ovs_present"])
	doca := pyfmt.PyBool(offload["doca"])
	flows := toInt(offload["offloaded_flows"])
	if ovsPresent && doca {
		verdict := "fail"
		if flows > 0 {
			verdict = "pass"
		}
		add("dpu.offload_active", verdict, fmt.Sprintf("OVS-DOCA support on, offloaded flows=%s", pyfmt.PyStr(offload["offloaded_flows"])))
	} else if ovsPresent {
		add("dpu.offload_active", "skip", "OVS present without the doca external-id: check hw-offload and the DOCA install")
	} else {
		add("dpu.offload_active", "skip", "no OVS on this host: offload accounting happens on the DPU Arm side")
	}

	storageVerdict := "warn"
	if pyfmt.PyBool(gdr["nvme_fabrics"]) && pyfmt.PyBool(gdr["gds_tools_present"]) {
		storageVerdict = "pass"
	} else if !pyfmt.PyBool(gdr["nvme_hosts_present"]) {
		storageVerdict = "skip"
	}
	add("gdr.storage", storageVerdict,
		fmt.Sprintf("nvme-fabrics=%s gds_tools=%s gds=%s",
			pyfmt.PyBoolStr(pyfmt.PyBool(gdr["nvme_fabrics"])), pyfmt.PyBoolStr(pyfmt.PyBool(gdr["gds_tools_present"])), pyfmt.PyStr(gdr["gds_version"])))
	return out
}

// Build derives the DPU model for one target from its `dpu` and `gdr` census sections.
func Build(factsByTarget map[string]map[string]any) map[string]any {
	target := ""
	for _, name := range sortedKeys(factsByTarget) {
		target = name
		break
	}
	facts := factsByTarget[target]
	data := overlay.Section(facts, "dpu")
	gdrData := overlay.Section(facts, "gdr")
	devices := OffloadDevices(data["lspci_offload_devices"])
	modes := EswitchModes(data["eswitch_mode"])
	flags := MlxconfigFlags(data["mlxconfig_internal_cpu"])
	reps := RepresentorNames(data["representors"])
	gdr := GdrState(gdrData)
	offload := map[string]any{
		"ovs_present":     strings.TrimSpace(data["ovs"]) != "",
		"doca":            docaRe.MatchString(data["ovs"]),
		"offloaded_flows": firstInt(data["ovs_offloaded_flows"]),
		"tc_flower":       firstInt(data["tc_offload"]),
		"ipsec_hw":        firstInt(data["ipsec_offload"]),
		"sriov":           strings.TrimSpace(data["sriov"]),
		"devlink_ports":   strings.TrimSpace(data["devlink_ports"]),
	}
	switchdev := false
	for _, row := range modes {
		if row["mode"] == "switchdev" {
			switchdev = true
		}
	}
	census := map[string]any{}
	for k, v := range data {
		census[k] = strings.TrimSpace(v) != ""
	}
	for k, v := range gdrData {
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
		"devices": devices,
		"mode": map[string]any{
			"eswitch":            modes,
			"mlxconfig":          flags,
			"representors":       reps,
			"switchdev":          switchdev,
			"arm_side_reachable": strings.TrimSpace(data["arm_side_reachable"]),
			"rshim":              strings.TrimSpace(data["rshim"]),
			"services":           services(data["dpu_services"]),
			"roce_traffic_class": strings.TrimSpace(data["roce_traffic_class"]),
			"dpa":                strings.TrimSpace(data["dpa_app"]),
		},
		"offload": offload,
		"gdr":     gdr,
		"census":  census,
		"checks":  Checks(devices, modes, flags, reps, offload, gdr),
	}
}

// Summarize is a few lines for `fab dpu` and the report.
func Summarize(model map[string]any) string {
	devices, _ := model["devices"].([]map[string]any)
	_ = devices
	mode, _ := model["mode"].(map[string]any)
	offload, _ := model["offload"].(map[string]any)
	gdr, _ := model["gdr"].(map[string]any)
	if mode == nil {
		mode = map[string]any{}
	}
	if offload == nil {
		offload = map[string]any{}
	}
	if gdr == nil {
		gdr = map[string]any{}
	}
	devList := anyList(model["devices"])
	families := map[string]bool{}
	for _, row := range devList {
		if rm, ok := row.(map[string]any); ok {
			families[anyText(rm["family"])] = true
		}
	}
	famList := sortedBool(families)
	if len(famList) == 0 {
		famList = []string{"none"}
	}
	reps := anyList(mode["representors"])
	armSide := strings.TrimSpace(anyText(mode["arm_side_reachable"]))
	if armSide == "" {
		armSide = "not visible"
	}
	lines := []string{
		fmt.Sprintf("dpu: %d offload function(s), families=%s", len(devList), strings.Join(famList, ", ")),
		fmt.Sprintf("  eswitch: switchdev=%s representors=%d arm_side=%s",
			pyfmt.PyBoolStr(pyfmt.PyBool(mode["switchdev"])), len(reps), armSide),
		fmt.Sprintf("  offload: ovs=%s doca=%s offloaded_flows=%s tc_flower=%s",
			pyfmt.PyBoolStr(pyfmt.PyBool(offload["ovs_present"])), pyfmt.PyBoolStr(pyfmt.PyBool(offload["doca"])),
			pyfmt.PyStr(offload["offloaded_flows"]), pyfmt.PyStr(offload["tc_flower"])),
		fmt.Sprintf("  gdr: peermem=%s gds=%s nvme-fabrics=%s mig=%s mps=%s",
			pyfmt.PyBoolStr(pyfmt.PyBool(gdr["peermem_loaded"])), gdsOrAbsent(gdr["gds_version"]),
			pyfmt.PyBoolStr(pyfmt.PyBool(gdr["nvme_fabrics"])), pyfmt.PyBoolStr(pyfmt.PyBool(gdr["gpu_mig_enabled"])),
			pyfmt.PyBoolStr(pyfmt.PyBool(gdr["gpu_mps_running"]))),
	}
	for _, c := range anyList(model["checks"]) {
		if cm, ok := c.(map[string]any); ok && cm["verdict"] != "pass" {
			lines = append(lines, fmt.Sprintf("  %s: %s — %s", pyfmt.PyStr(cm["verdict"]), pyfmt.PyStr(cm["id"]), pyfmt.PyStr(cm["detail"])))
		}
	}
	return strings.Join(lines, "\n")
}

func gdsOrAbsent(v any) string {
	s := anyText(v)
	if s == "" {
		return "absent"
	}
	return s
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

func anyText(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return pyfmt.PyStr(v)
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func sortedKeys[V any](m map[string]V) []string {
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
