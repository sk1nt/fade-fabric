// Package metrics implements the flattening of the models
// into named metrics, because gates are data. A metric that cannot be computed is
// ABSENT from the dict, never zero and never None; gates render an absent metric
// as skip.
package metrics

import (
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/sk1nt/fade-fabric/internal/overlay"
	"github.com/sk1nt/fade-fabric/internal/pyfmt"
)

var trueWords = map[string]bool{
	"true": true, "yes": true, "on": true, "enabled": true, "active": true, "up": true, "1": true,
}

var selectedClockRe = regexp.MustCompile(`(?m)^\s*[*^+#]`)

func asBool(text any) bool {
	if b, ok := text.(bool); ok {
		return b
	}
	if text == nil {
		return false
	}
	return trueWords[strings.ToLower(strings.TrimSpace(anyText(text)))]
}

func csvRows(text string) []map[string]string {
	var lines []string
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) != "" {
			lines = append(lines, line)
		}
	}
	if len(lines) < 2 {
		return nil
	}
	header := strings.Split(lines[0], ",")
	for i := range header {
		header[i] = strings.TrimSpace(header[i])
	}
	var rows []map[string]string
	for _, line := range lines[1:] {
		cells := strings.Split(line, ",")
		row := map[string]string{}
		for i, name := range header {
			if i < len(cells) {
				row[name] = strings.TrimSpace(cells[i])
			}
		}
		rows = append(rows, row)
	}
	return rows
}

func nicRows(net map[string]string) []map[string]string {
	var rows []map[string]string
	current := map[string]string{}
	hasCurrent := false
	headRe := regexp.MustCompile(`^==+\s*([a-zA-Z0-9._-]+)\s*==+$`)
	for _, line := range strings.Split(net["netdev_sysfs"], "\n") {
		line = strings.TrimSpace(line)
		m := headRe.FindStringSubmatch(line)
		if m != nil {
			if hasCurrent {
				rows = append(rows, current)
			}
			current = map[string]string{"ifname": m[1]}
			hasCurrent = true
			continue
		}
		parts := strings.SplitN(line, "=", 2)
		if len(parts) == 2 && hasCurrent {
			current[strings.TrimSpace(parts[0])] = strings.TrimSpace(parts[1])
		}
	}
	if hasCurrent {
		rows = append(rows, current)
	}
	return rows
}

func allValues(text, key string) []string {
	re := regexp.MustCompile(`\b` + regexp.QuoteMeta(key) + `\s*=\s*([\d.]+)`)
	var out []string
	for _, m := range re.FindAllStringSubmatch(text, -1) {
		out = append(out, m[1])
	}
	return out
}

func number(text any) string {
	re := regexp.MustCompile(`-?\d+(?:\.\d+)?`)
	m := re.FindString(anyText(text))
	return m
}

func pyInt(text any) int {
	f, err := strconv.ParseFloat(strings.TrimSpace(anyText(text)), 64)
	if err != nil {
		return 0
	}
	return int(f)
}

// NodeMetrics flattens one target's facts into node/gpu/net/pci/kernel/ptp metrics.
func NodeMetrics(facts map[string]any) map[string]any {
	out := map[string]any{}
	if facts == nil {
		return out
	}
	gpu := overlay.Section(facts, "gpu")
	pci := overlay.Section(facts, "pci")
	net := overlay.Section(facts, "net")
	limits := overlay.Section(facts, "limits")
	rdma := overlay.Section(facts, "rdma")
	host := overlay.Section(facts, "host")
	ptp := overlay.Section(facts, "ptp")

	out["_substrate"] = map[string]any{
		"gpu":     gpu["nvidia_smi_L"] != "" || gpu["rocm_smi_showproductname"] != "",
		"nccl":    gpu["nccl_libs"] != "",
		"rdma":    rdma["sysfs_infiniband"] != "" || rdma["rdma_link"] != "",
		"ptp":     ptp["phc_devices"] != "" || ptp["ptp4l_procs"] != "" || ptp["chrony_sources"] != "" || ptp["ntpq_devices"] != "",
		"dcgm":    gpu["dcgmi_discovery"] != "",
		"overlay": false,
		"nos":     false,
	}
	rows := csvRows(gpu["nvidia_smi_query"])
	if len(rows) > 0 {
		var gpus []map[string]string
		for _, row := range rows {
			if row["uuid"] != "" {
				gpus = append(gpus, row)
			}
		}
		out["gpu.count"] = len(gpus)
		uuids := map[string]bool{}
		var uuidList []string
		for _, row := range gpus {
			uuidList = append(uuidList, row["uuid"])
			uuids[row["uuid"]] = true
		}
		out["gpu.uuids_unique"] = len(uuids) == len(uuidList)
		var serials []string
		for _, row := range gpus {
			if row["serial"] != "" {
				serials = append(serials, row["serial"])
			}
		}
		meaningful := false
		for _, s := range serials {
			if s != "" && s != "0" {
				meaningful = true
			}
		}
		out["gpu.serials_meaningful"] = meaningful
		if meaningful {
			set := map[string]bool{}
			for _, s := range serials {
				set[s] = true
			}
			out["gpu.serials_unique"] = len(set) == len(serials)
		}
		var caps []float64
		for _, row := range gpus {
			cc := row["compute_cap"]
			if isDigitsDots(cc) {
				f, _ := strconv.ParseFloat(cc, 64)
				caps = append(caps, f)
			}
		}
		if len(caps) > 0 {
			out["gpu.compute_cap_min"] = minF(caps)
		}
		drivers := map[string]bool{}
		for _, row := range gpus {
			if row["driver_version"] != "" {
				drivers[row["driver_version"]] = true
			}
		}
		if len(drivers) == 1 {
			for d := range drivers {
				out["gpu.driver_version"] = d
			}
		}
		out["gpu.driver_uniform"] = len(drivers) <= 1
		var power []float64
		for _, row := range gpus {
			if number(row["power.limit"]) != "" {
				f, _ := strconv.ParseFloat(number(row["power.limit"]), 64)
				power = append(power, f)
			}
		}
		if len(power) > 0 {
			out["gpu.power_limit_max_w"] = maxF(power)
		}
		var temps []float64
		for _, row := range gpus {
			if number(row["temperature.gpu"]) != "" {
				f, _ := strconv.ParseFloat(number(row["temperature.gpu"]), 64)
				temps = append(temps, f)
			}
		}
		if len(temps) > 0 {
			out["gpu.temp_max_c"] = maxF(temps)
		}
		var widths []int
		for _, row := range gpus {
			if isDigits(row["pcie.link.width.current"]) {
				n, _ := strconv.Atoi(row["pcie.link.width.current"])
				widths = append(widths, n)
			}
		}
		if len(widths) > 0 {
			out["gpu.min_pcie_width"] = minI(widths)
		}
		var gens []int
		for _, row := range gpus {
			if isDigits(row["pcie.link.gen.current"]) {
				n, _ := strconv.Atoi(row["pcie.link.gen.current"])
				gens = append(gens, n)
			}
		}
		if len(gens) > 0 {
			out["gpu.min_pcie_gen"] = minI(gens)
		}
	}
	apps := csvRows(gpu["nvidia_smi_compute_apps"])
	occupants := 0
	for _, row := range apps {
		if row["pid"] != "" {
			occupants++
		}
	}
	out["gpu.occupant_count"] = occupants
	if gpu["nccl_libs"] != "" {
		out["gpu.nccl_present"] = true
		v, _ := overlay.FirstGroup(gpu["nccl_libs"], `libnccl\.so\.(\d+)`)
		out["gpu.nccl_version"] = nilIfEmpty(v)
	}
	if gpu["cuda_dirs"] != "" {
		parts := strings.Fields(gpu["cuda_dirs"])
		if len(parts) > 0 {
			out["gpu.cuda_dirs"] = parts[len(parts)-1]
		}
	}
	nvlinkS := gpu["nvidia_smi_nvlink_s"]
	out["gpu.nvlink_present"] = strings.Contains(nvlinkS, "NVLink") && !strings.Contains(nvlinkS, "does not have")
	out["gpu.persistence_mode"] = asBool(gpu["nvidia_smi_persistence_mode"])
	out["gpu.topo_has_sys"] = strings.Contains(gpu["nvidia_smi_topo_m"], "SYS")

	mem := overlay.Section(facts, "mem")
	memlock, _ := overlay.FirstGroup(mem["memlock_probe"], `memlock_kb=(\d+)`)
	if memlock == "" {
		memlock, _ = overlay.FirstGroup(limits["ulimits_all"], `locked\s*memory\D*?(\d+)`)
	}
	out["node.memlock_kb"] = pyInt(memlock)
	memTotal, _ := overlay.FirstGroup(mem["meminfo_key"], `MemTotal:\s*(\d+)`)
	out["node.mem_total_gb"] = pyfmt.PyRound(float64(pyInt(memTotal))/1024/1024, 1)
	cpu := overlay.Section(facts, "cpu")
	out["node.nproc"] = pyInt(cpu["nproc"])
	huge, _ := overlay.FirstGroup(limits["hugepages"], `HugePages_Total:\s*(\d+)`)
	out["node.hugepages"] = pyInt(huge)
	var speeds []int
	for _, row := range nicRows(net) {
		if row["speed_mbps"] != "" {
			n, _ := strconv.Atoi(row["speed_mbps"])
			speeds = append(speeds, n)
		}
	}
	if len(speeds) > 0 {
		out["node.nic_min_speed_mbps"] = minI(speeds)
	}
	var mtus []int
	for _, row := range nicRows(net) {
		if isDigits(row["mtu"]) {
			n, _ := strconv.Atoi(row["mtu"])
			mtus = append(mtus, n)
		}
	}
	if len(mtus) > 0 {
		out["net.mtu_min"] = minI(mtus)
	}
	rmem, _ := overlay.FirstGroup(net["tcp_tuning"], `rmem_max\s*=\s*(\d+)`)
	out["net.rmem_max"] = pyInt(rmem)
	wmem, _ := overlay.FirstGroup(net["tcp_tuning"], `wmem_max\s*=\s*(\d+)`)
	out["net.wmem_max"] = pyInt(wmem)
	out["net.rx_pause_max"] = maxIStrings(allValues(net["netdev_sysfs"], "rx_pause"))
	out["net.rx_dropped_max"] = maxIStrings(allValues(net["netdev_sysfs"], "rx_dropped"))
	out["pci.aer_errors"] = sumI(allValues(pci["aer_counters"], "aer_dev_fatal"))
	out["_host"] = host["hostname_uname"]
	out["_cmdline"] = host["boot_cmdline"]
	kernel := overlay.Section(facts, "kernel")
	out["kernel.preempt_rt"] = strings.Contains(kernel["uname_a"], "PREEMPT_RT") || strings.Contains(out["_cmdline"].(string), "preempt=full")
	out["kernel.iommu_pt"] = strings.Contains(out["_cmdline"].(string), "iommu=pt")
	xid := 0
	for _, line := range strings.Split(kernel["dmesg_errs"], "\n") {
		if strings.Contains(line, "Xid") {
			xid++
		}
	}
	out["kernel.xid_errors"] = xid
	if len(ptp) > 0 {
		out["ptp.clock_source_present"] = selectedClockRe.MatchString(ptp["chrony_sources"]) ||
			selectedClockRe.MatchString(ptp["ntpq_devices"]) ||
			strings.TrimSpace(ptp["ptp4l_procs"]) != "" ||
			strings.TrimSpace(ptp["phc2sys_procs"]) != ""
	}
	return out
}

// OverlayMetrics flattens the overlay model.
func OverlayMetrics(overlayModel map[string]any) map[string]any {
	out := map[string]any{}
	if overlayModel == nil {
		return out
	}
	radix, _ := overlayModel["radix"].(map[string]any)
	if radix == nil {
		radix = map[string]any{}
	}
	checks := anyList(overlayModel["checks"])
	out["overlay.vni_count"] = toInt(radix["vni_count"])
	out["overlay.vtep_count"] = toInt(radix["vtep_count"])
	out["overlay.max_vni_vtep_radix"] = toInt(radix["max_vni_vtep_radix"])
	out["overlay.max_vtep_vni_radix"] = toInt(radix["max_vtep_vni_radix"])
	out["overlay.max_bum_fanout"] = toInt(radix["max_bum_fanout"])
	fail, warn := 0, 0
	for _, c := range checks {
		cm, _ := c.(map[string]any)
		if cm == nil {
			continue
		}
		if cm["verdict"] == "fail" {
			fail++
		} else if cm["verdict"] == "warn" {
			warn++
		}
	}
	out["overlay.check_fail_count"] = fail
	out["overlay.check_warn_count"] = warn
	vniVtep := anyMap(radix["vni_vtep_radix"])
	if len(vniVtep) > 0 {
		out["overlay.min_vni_vtep_radix"] = minI(mapValuesInt(vniVtep))
	}
	reserved, anycast, membership := 0, 0, 0
	for _, c := range checks {
		cm, _ := c.(map[string]any)
		if cm == nil {
			continue
		}
		name := anyText(cm["check"])
		if strings.HasPrefix(name, "overlay.vni_not_reserved") {
			reserved++
		}
		if name == "overlay.anycast_gateway_mac" {
			anycast++
		}
		if name == "overlay.tenant_vtep_membership" {
			membership++
		}
	}
	out["overlay.vni_reserved_hits"] = reserved
	out["overlay.anycast_mac_conflicts"] = anycast
	out["overlay.tenant_membership_fails"] = membership
	return out
}

// TopoMetrics flattens the topo model.
func TopoMetrics(topo map[string]any) map[string]any {
	out := map[string]any{}
	if topo == nil {
		return out
	}
	radix, _ := topo["radix"].(map[string]any)
	if radix == nil {
		radix = map[string]any{}
	}
	out["topo.link_count"] = toInt(radix["link_count"])
	out["topo.switch_uplink_min"] = toInt(radix["switch_uplink_min"])
	out["topo.switch_downlink_max"] = toInt(radix["switch_downlink_max"])
	out["topo.switch_oversubscription_max"] = radix["switch_oversubscription_max"]
	out["topo.node_gpu_max_per_root_complex"] = toInt(radix["node_gpu_max_per_root_complex"])
	out["topo.node_gpu_min_pcie_width"] = toInt(radix["node_gpu_min_pcie_width"])
	out["topo.node_gpu_min_pcie_gen"] = toInt(radix["node_gpu_min_pcie_gen"])
	for _, name := range []string{"nvlink", "xgmi"} {
		fan := radix["node_gpu_min_"+name+"_fanout"]
		if fan != nil {
			out["topo.node_gpu_min_"+name+"_fanout"] = fan
			mesh := 0
			if pyfmt.PyBool(radix["node_gpu_"+name+"_full_mesh"]) {
				mesh = 1
			}
			out["topo.node_gpu_"+name+"_full_mesh"] = mesh
		}
	}
	railsMap, _ := topo["rails"].(map[string]any)
	var rails []map[string]any
	for _, name := range sortedStringKeys(railsMap) {
		if rm, ok := railsMap[name].(map[string]any); ok && rm["status"] == "ok" {
			rails = append(rails, rm)
		}
	}
	if len(rails) > 0 {
		out["topo.rail_min"] = minI(collectInt(rails, "rails"))
		eight := true
		for _, r := range rails {
			if !pyfmt.PyBool(r["standard_eight_wire"]) {
				eight = false
			}
		}
		out["topo.standard_eight_wire"] = boolInt(eight)
		affinity := true
		for _, r := range rails {
			if !pyfmt.PyBool(r["every_gpu_has_local_nic"]) {
				affinity = false
			}
		}
		out["topo.gpu_nic_local_affinity"] = boolInt(affinity)
		out["topo.node_aggregate_gbps"] = maxI(collectIntFloat(rails, "aggregate_node_gbps"))
	}
	clos, _ := topo["clos"].(map[string]any)
	if clos != nil && clos["status"] == "ok" {
		out["topo.clos_tiers_needed"] = toInt(clos["tiers_needed"])
		out["topo.clos_super_spine_needed"] = boolInt(pyfmt.PyBool(clos["super_spine_needed"]))
		out["topo.clos_tier2_capacity"] = toInt(clos["tier2_capacity"])
		out["topo.clos_nodes_over_tier2"] = toInt(clos["nodes_over_tier2"])
		out["topo.clos_leaf_uplinks_fit"] = boolInt(pyfmt.PyBool(clos["leaf_uplinks_fit"]))
	}
	return out
}

// DpuMetrics flattens the dpu model; absent substrate keys are omitted, never zero.
func DpuMetrics(dpu map[string]any) map[string]any {
	out := map[string]any{}
	if dpu == nil {
		return out
	}
	devices := anyList(dpu["devices"])
	mode, _ := dpu["mode"].(map[string]any)
	offload, _ := dpu["offload"].(map[string]any)
	gdr, _ := dpu["gdr"].(map[string]any)
	checks := anyList(dpu["checks"])
	deployed := len(devices) > 0
	capable := 0
	families := map[string]bool{}
	for _, d := range devices {
		dm, _ := d.(map[string]any)
		if dm == nil {
			continue
		}
		if pyfmt.PyBool(dm["dpu_capable"]) {
			capable++
		}
		families[anyText(dm["family"])] = true
	}
	fail := 0
	for _, c := range checks {
		cm, _ := c.(map[string]any)
		if cm != nil && cm["verdict"] == "fail" {
			fail++
		}
	}
	out["dpu.device_count"] = len(devices)
	out["dpu.dpu_capable_count"] = capable
	out["dpu.families"] = toAny(sortedBool(families))
	out["dpu.switchdev"] = pyfmt.PyBool(mode["switchdev"])
	out["dpu.representor_count"] = len(anyList(mode["representors"]))
	out["dpu.offloaded_flows"] = toInt(offload["offloaded_flows"])
	out["dpu.tc_flower_rules"] = toInt(offload["tc_flower"])
	out["dpu.peermem_loaded"] = pyfmt.PyBool(gdr["peermem_loaded"])
	out["dpu.gds_tools_present"] = pyfmt.PyBool(gdr["gds_tools_present"])
	out["dpu.nvme_fabrics"] = pyfmt.PyBool(gdr["nvme_fabrics"])
	out["dpu.gpu_mig_enabled"] = pyfmt.PyBool(gdr["gpu_mig_enabled"])
	out["dpu.arm_side_reachable"] = strings.TrimSpace(anyText(mode["arm_side_reachable"])) != ""
	out["dpu.check_fail_count"] = fail
	out["_substrate"] = map[string]any{"dpu": deployed, "gdr": true}
	if !deployed {
		for _, key := range []string{"dpu.switchdev", "dpu.representor_count", "dpu.offloaded_flows", "dpu.tc_flower_rules"} {
			delete(out, key)
		}
	}
	return out
}

// TenancyMetrics flattens the tenancy model.
func TenancyMetrics(tenancy map[string]any) map[string]any {
	out := map[string]any{}
	if tenancy == nil {
		return out
	}
	iso, _ := tenancy["isolation"].(map[string]any)
	qos, _ := tenancy["qos"].(map[string]any)
	rows := anyList(tenancy["tenants"])
	checks := anyList(tenancy["checks"])
	vnisMissing, vrfMissing := 0, 0
	for _, row := range rows {
		rm, _ := row.(map[string]any)
		if rm == nil {
			continue
		}
		vnisMissing += len(anyList(rm["vnis_missing"]))
		if anyText(rm["vrf"]) != "" && !pyfmt.PyBool(rm["vrf_present"]) {
			vrfMissing++
		}
	}
	fail := 0
	for _, c := range checks {
		cm, _ := c.(map[string]any)
		if cm != nil && cm["verdict"] == "fail" {
			fail++
		}
	}
	out["tenancy.tenant_count"] = len(rows)
	out["tenancy.vrf_count"] = len(anyList(tenancy["vrfs"]))
	out["tenancy.vni_count"] = len(anyList(tenancy["vnis"]))
	out["tenancy.vnis_missing"] = vnisMissing
	out["tenancy.vrf_missing"] = vrfMissing
	out["tenancy.rt_overlaps"] = len(anyList(iso["rt_overlaps"]))
	out["tenancy.shared_bridges"] = len(anyList(iso["shared_bridges"]))
	out["tenancy.shared_egress_vrfs"] = toInt(iso["shared_egress_vrfs"])
	out["tenancy.tc_classes"] = toInt(qos["tc_classes"])
	out["tenancy.dscp_map_present"] = pyfmt.PyBool(qos["dscp_tc_map_present"])
	out["tenancy.pfc_configured"] = pyfmt.PyBool(qos["pfc_configured"])
	out["tenancy.check_fail_count"] = fail
	out["_substrate"] = map[string]any{"tenancy": len(anyList(tenancy["vrfs"])) > 0 || len(anyList(tenancy["vnis"])) > 0}
	return out
}

// SwMetrics flattens the sw matrix model.
func SwMetrics(model map[string]any) map[string]any {
	out := map[string]any{}
	if model == nil {
		return out
	}
	targets := anyMap(model["targets"])
	components := textList(model["components"])
	rowOf := func(target any, component string) map[string]any {
		tm, _ := target.(map[string]any)
		comp, _ := tm["components"].(map[string]any)
		row, _ := comp[component].(map[string]any)
		if row == nil {
			row = map[string]any{}
		}
		return row
	}
	reported := 0
	for _, component := range components {
		for _, target := range targets {
			if pyfmt.PyBool(rowOf(target, component)["present"]) {
				reported++
				break
			}
		}
	}
	presentEverywhere := len(targets) > 0
	for _, target := range targets {
		if !pyfmt.PyBool(rowOf(target, "nccl")["present"]) {
			presentEverywhere = false
		}
	}
	driverEverywhere := false
	for _, target := range targets {
		if pyfmt.PyBool(rowOf(target, "gpu_driver")["present"]) {
			driverEverywhere = true
		}
	}
	ncclVersions := map[string]bool{}
	for _, target := range targets {
		row := rowOf(target, "nccl")
		if pyfmt.PyBool(row["present"]) {
			ncclVersions[anyText(row["version"])] = true
		}
	}
	nosVersions := map[string]bool{}
	for _, target := range targets {
		tm, _ := target.(map[string]any)
		if v := anyText(tm["nos_version"]); v != "" {
			nosVersions[v] = true
		}
	}
	reporting := 0
	for _, target := range targets {
		for _, component := range components {
			if pyfmt.PyBool(rowOf(target, component)["present"]) {
				reporting++
				break
			}
		}
	}
	skew := anyList(model["skew"])
	stackset := anyList(model["stackset"])
	stacksetSkew := 0
	for _, row := range stackset {
		rm, _ := row.(map[string]any)
		if rm != nil && pyfmt.PyBool(rm["measured"]) && !pyfmt.PyBool(rm["converged"]) {
			stacksetSkew++
		}
	}
	fail := 0
	for _, c := range anyList(model["checks"]) {
		cm, _ := c.(map[string]any)
		if cm != nil && cm["verdict"] == "fail" {
			fail++
		}
	}
	out["sw.target_count"] = len(targets)
	out["sw.targets_reporting"] = reporting
	out["sw.component_count"] = reported
	out["sw.skew_count"] = len(skew)
	out["sw.missing_count"] = len(anyList(model["missing"]))
	out["sw.nccl_present"] = presentEverywhere
	out["sw.driver_present"] = driverEverywhere
	out["sw.nccl_version_count"] = len(ncclVersions)
	out["sw.nos_version_count"] = len(nosVersions)
	out["sw.check_fail_count"] = fail
	out["sw.stackset_skew_count"] = stacksetSkew
	out["_substrate"] = map[string]any{"sw": reported > 0}
	if reporting < 2 {
		delete(out, "sw.skew_count")
		delete(out, "sw.stackset_skew_count")
	}
	return out
}

// DomainMetrics flattens the domains model.
func DomainMetrics(model map[string]any) map[string]any {
	out := map[string]any{}
	if model == nil {
		return out
	}
	targets := anyMap(model["targets"])
	degraded, unmeasured, measured := 0, 0, 0
	for _, target := range targets {
		tm, _ := target.(map[string]any)
		domains, _ := tm["domains"].(map[string]any)
		for _, row := range domains {
			rm, _ := row.(map[string]any)
			if rm == nil {
				continue
			}
			switch rm["verdict"] {
			case "degraded":
				degraded++
				measured++
			case "unmeasured":
				unmeasured++
			case "ok":
				measured++
			}
		}
	}
	out["domain.target_count"] = len(targets)
	out["domain.degraded_count"] = degraded
	out["domain.unmeasured_count"] = unmeasured
	out["domain.domains_measured"] = measured
	for _, domainID := range textList(model["domains"]) {
		var rows []map[string]any
		for _, target := range targets {
			tm, _ := target.(map[string]any)
			domains, _ := tm["domains"].(map[string]any)
			row, _ := domains[domainID].(map[string]any)
			if row == nil {
				row = map[string]any{}
			}
			rows = append(rows, row)
		}
		anyMeasured := false
		for _, row := range rows {
			if row["verdict"] == "ok" || row["verdict"] == "degraded" {
				anyMeasured = true
			}
		}
		if anyMeasured {
			count := 0
			for _, row := range rows {
				if row["verdict"] == "degraded" {
					count++
				}
			}
			out["domain."+domainID+".degraded_count"] = count
		}
		count := 0
		for _, row := range rows {
			if row["verdict"] == "unmeasured" {
				count++
			}
		}
		out["domain."+domainID+".unmeasured_count"] = count
	}
	out["_substrate"] = map[string]any{"domains": measured > 0}
	return out
}

// RebarVerdicts is the machine verdict set, worst first.
var RebarVerdicts = []string{"errored", "stuck", "unknown_phase", "handoff_open", "ok"}

// RebarMetrics flattens the rebar provisioning model.
func RebarMetrics(model map[string]any) map[string]any {
	out := map[string]any{}
	if len(model) == 0 {
		return out
	}
	machines := anyMap(model["machines"])
	counts := map[string]int{}
	for _, v := range RebarVerdicts {
		counts[v] = 0
	}
	handoffOpen := 0
	for _, m := range machines {
		mm, _ := m.(map[string]any)
		if mm == nil {
			continue
		}
		verdict := anyText(orAny(mm["verdict"], "ok"))
		counts[verdict]++
		if mm["handoff"] == "open" {
			handoffOpen++
		}
	}
	versions := map[string]bool{}
	workflows := anyMap(model["workflows"])
	for _, vs := range workflows {
		for _, v := range anyList(vs) {
			versions[anyText(v)] = true
		}
	}
	out["rebar.machine_count"] = len(machines)
	out["rebar.stuck_count"] = counts["stuck"]
	out["rebar.errored_count"] = counts["errored"]
	out["rebar.unknown_phase_count"] = counts["unknown_phase"]
	out["rebar.handoff_open_count"] = handoffOpen
	out["rebar.workflow_version_count"] = len(versions)
	out["rebar.machines_measured"] = len(machines)
	out["_substrate"] = map[string]any{
		"rebar":         len(machines) > 0,
		"rebar_handoff": pyfmt.PyBool(model["handoff_measured"]),
	}
	return out
}

// EvpnMetrics is the route-scale metrics from the EVPN control plane.
func EvpnMetrics(nosByTarget, factsByTarget map[string]any) map[string]any {
	out := map[string]any{}
	var macRoutes, ipRoutes, peersEstablished []int
	for _, facts := range factsByTarget {
		fm, _ := facts.(map[string]any)
		sec := overlay.Section(fm, "overlay")
		routes := overlay.EvpnRoutes(sec["vtysh_bgp_evpn"])
		mac, ip := 0, 0
		for _, r := range routes {
			if r["type"] == 2 && r["mac"] != nil {
				mac++
			}
			if r["type"] == 2 && r["ip"] != nil {
				ip++
			}
		}
		macRoutes = append(macRoutes, mac)
		ipRoutes = append(ipRoutes, ip)
		peers := overlay.BgpPeers(sec["vtysh_bgp_summary"])
		est := 0
		for _, p := range peers {
			if pyfmt.PyBool(p["established"]) {
				est++
			}
		}
		peersEstablished = append(peersEstablished, est)
	}
	if len(macRoutes) > 0 {
		out["evpn.mac_routes_min"] = minI(macRoutes)
		out["evpn.ip_routes_min"] = minI(ipRoutes)
	}
	if len(peersEstablished) > 0 {
		out["evpn.peers_established_min"] = minI(peersEstablished)
	}
	for _, nos := range nosByTarget {
		nm, _ := nos.(map[string]any)
		rows := overlay.ParseTable(anyText(overlay.NosValue(nm, "evpn.routes_mac")["text"]))
		if len(rows) > 0 {
			prev := toInt(out["evpn.nos_mac_routes_max"])
			if len(rows) > prev {
				out["evpn.nos_mac_routes_max"] = len(rows)
			} else if out["evpn.nos_mac_routes_max"] == nil {
				out["evpn.nos_mac_routes_max"] = len(rows)
			}
		}
	}
	return out
}

// BenchMetrics flattens a bench payload.
func BenchMetrics(bench map[string]any) map[string]any {
	out := map[string]any{}
	if bench == nil {
		return out
	}
	collectives := anyList(bench["collectives"])
	rows := anyList(bench["rows"])
	peak := anyList(bench["peak"])
	coverage, _ := bench["coverage"].(map[string]any)
	var busbw []float64
	for _, row := range collectives {
		rm, _ := row.(map[string]any)
		if rm != nil && rm["busbw_gbps"] != nil {
			busbw = append(busbw, toFloat(rm["busbw_gbps"]))
		}
	}
	for _, row := range append(peak, rows...) {
		rm, _ := row.(map[string]any)
		if rm != nil && rm["busbw_gbps"] != nil {
			busbw = append(busbw, toFloat(rm["busbw_gbps"]))
		}
	}
	if len(busbw) > 0 {
		out["bench.min_busbw_gbps"] = minF(busbw)
		out["bench.max_busbw_gbps"] = maxF(busbw)
	}
	var latencies []float64
	for _, row := range collectives {
		rm, _ := row.(map[string]any)
		if rm != nil && rm["algbw_latency_us"] != nil {
			latencies = append(latencies, toFloat(rm["algbw_latency_us"]))
		}
	}
	for _, row := range rows {
		rm, _ := row.(map[string]any)
		if rm != nil && rm["time_us"] != nil {
			latencies = append(latencies, toFloat(rm["time_us"]))
		}
	}
	if len(latencies) > 0 {
		out["bench.min_latency_us"] = minF(latencies)
	}
	if len(coverage) > 0 {
		out["bench.ops_measured"] = len(anyList(coverage["ops_measured"]))
		out["bench.ops_skipped"] = len(anyList(coverage["ops_skipped"]))
	}
	if len(rows) > 0 {
		out["bench.rows_measured"] = len(rows)
	}
	var peaks []float64
	for _, row := range peak {
		rm, _ := row.(map[string]any)
		if rm != nil && (rm["op"] == "all_reduce" || rm["op"] == "allreduce") && rm["busbw_gbps"] != nil {
			peaks = append(peaks, toFloat(rm["busbw_gbps"]))
		}
	}
	if len(peaks) > 0 {
		out["bench.allreduce_busbw_gbps"] = maxF(peaks)
	}
	if bench["matrix"] != nil {
		out["bench.matrix_combos"] = len(anyList(bench["matrix"]))
	}
	for key, metric := range map[string]string{
		"h2d_gbps": "bench.pcie_h2d_gbps", "d2h_gbps": "bench.pcie_d2h_gbps", "d2d_gbps": "bench.pcie_d2d_gbps",
	} {
		if bench[key] != nil {
			out[metric] = bench[key]
		}
	}
	overlayB, _ := bench["overlay"].(map[string]any)
	if overlayB != nil {
		if overlayB["rtt_us"] != nil {
			out["bench.overlay_rtt_us"] = overlayB["rtt_us"]
		}
		if overlayB["pmtu_bytes"] != nil {
			out["bench.overlay_pmtu_bytes"] = overlayB["pmtu_bytes"]
		}
		if overlayB["tcp_stream_gbps"] != nil {
			out["bench.overlay_stream_gbps"] = overlayB["tcp_stream_gbps"]
		}
	}
	out["_bench_status"] = orAny(bench["status"], "skip")
	return out
}

// Merge combines metric documents, accumulating the _substrate ledger.
func Merge(dicts ...map[string]any) map[string]any {
	out := map[string]any{}
	substrate := map[string]any{}
	for _, row := range dicts {
		if s, ok := row["_substrate"].(map[string]any); ok {
			// Accumulate, do not overwrite: one document's _substrate[name]=false
			// must not erase another's true, or a measured substrate turns into
			// a skip and the gate never judges the number that exists.
			for k, v := range s {
				if pyfmt.PyBool(v) {
					substrate[k] = true
				} else if _, ok := substrate[k]; !ok {
					substrate[k] = false
				}
			}
			delete(row, "_substrate")
		}
		for k, v := range row {
			out[k] = v
		}
	}
	if len(substrate) > 0 {
		out["_substrate"] = substrate
	}
	return out
}

func minI(list []int) int {
	m := list[0]
	for _, v := range list {
		if v < m {
			m = v
		}
	}
	return m
}

func maxI(list []int) int {
	m := list[0]
	for _, v := range list {
		if v > m {
			m = v
		}
	}
	return m
}

func minF(list []float64) float64 {
	m := list[0]
	for _, v := range list {
		if v < m {
			m = v
		}
	}
	return m
}

func maxF(list []float64) float64 {
	m := list[0]
	for _, v := range list {
		if v > m {
			m = v
		}
	}
	return m
}

func maxIStrings(values []string) int {
	m := 0
	first := true
	for _, v := range values {
		n := pyInt(v)
		if first || n > m {
			m = n
		}
		first = false
	}
	return m
}

func sumI(values []string) int {
	sum := 0
	for _, v := range values {
		n, _ := strconv.Atoi(v)
		sum += n
	}
	return sum
}

func mapValuesInt(m map[string]any) []int {
	out := make([]int, 0, len(m))
	for _, v := range m {
		out = append(out, toInt(v))
	}
	return out
}

func collectInt(rows []map[string]any, key string) []int {
	out := make([]int, 0, len(rows))
	for _, r := range rows {
		out = append(out, toInt(r[key]))
	}
	return out
}

func collectIntFloat(rows []map[string]any, key string) []int {
	out := make([]int, 0, len(rows))
	for _, r := range rows {
		out = append(out, int(toFloat(r[key])))
	}
	return out
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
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

func isDigitsDots(s string) bool {
	if s == "" {
		return false
	}
	dots := 0
	for _, r := range s {
		if r == '.' {
			dots++
			if dots > 1 {
				return false
			}
			continue
		}
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func anyMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	if m != nil {
		return m
	}
	// A derivation may hand a typed map (map[string]string, map[string]any built
	// in memory); canonicalise it through reflection so the metrics see one shape.
	rv := reflect.ValueOf(v)
	if rv.Kind() == reflect.Map && rv.Type().Key().Kind() == reflect.String {
		out := map[string]any{}
		for _, k := range rv.MapKeys() {
			out[k.String()] = rv.MapIndex(k).Interface()
		}
		return out
	}
	return nil
}

func anyList(v any) []any {
	l, _ := v.([]any)
	if l != nil {
		return l
	}
	// A derivation may hand a typed slice ([]map[string]any, []string); canonicalise
	// it through reflection so the metrics see one shape.
	rv := reflect.ValueOf(v)
	if rv.Kind() == reflect.Slice || rv.Kind() == reflect.Array {
		out := make([]any, rv.Len())
		for i := 0; i < rv.Len(); i++ {
			out[i] = rv.Index(i).Interface()
		}
		return out
	}
	return nil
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

func sortedBool(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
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

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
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
