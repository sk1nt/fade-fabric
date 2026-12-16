// Package domains implements the failure domains of an
// AMD Instinct pod, derived from the census, with nothing invented.
//
// The byte contract is the one internal/artifact owns: this package builds
// map[string]any all the way down and the writer encodes it. The model is the
// same document, graded against the same fixture.
package domains

import (
	"fmt"
	"sort"
	"strings"

	"github.com/sk1nt/fade-fabric/internal/collect"
	"github.com/sk1nt/fade-fabric/internal/jsonx"
)

// Domain is one failure domain of the pod: who owns it, what dies when it fails, and
// what that means for admission.
type Domain struct {
	ID              string
	Role            string
	OwnerChecks     []string
	BlastRadius     string
	AdmissionImpact string
}

// Domains is the table, in the order an operator reads them.
var Domains = []Domain{
	{
		ID:              "dpu-salina",
		Role:            "server front-end: packet processing, host CPU offload, DPU-managed NVMe",
		OwnerChecks:     []string{"dpu.lspci_offload_devices", "dpu.eswitch_mode", "dpu.representors"},
		BlastRadius:     "front-end bandwidth and offload; storage/KV-cache path; not the scale-out fabric",
		AdmissionImpact: "degrade-node",
	},
	{
		ID:              "ainic-vulcano",
		Role:            "scale-out AI NICs: the rails that carry the collectives",
		OwnerChecks:     []string{"net.ip_json_link", "net.netdev_sysfs", "node.nic_min_speed_mbps"},
		BlastRadius:     "one rail per NIC; a NIC fault costs that rail's share of every collective",
		AdmissionImpact: "drain-rail",
	},
	{
		ID:              "ualoe-scaleup",
		Role:            "rack-scale scale-up domain: UALoE stations across trays, partitioned into vPods",
		OwnerChecks:     []string{"sw.fabric_manager", "topo.rail_wiring"},
		BlastRadius:     "the scale-up domain degrades to its surviving station count; a tray event is degraded, not dead",
		AdmissionImpact: "degrade-domain",
	},
	{
		ID:              "host-gpu",
		Role:            "EPYC hosts, Instinct GPUs, thermal and power",
		OwnerChecks:     []string{"gpu.count", "kernel.xid_clean", "burnin.temp", "burnin.throttle"},
		BlastRadius:     "the node's own compute; a throttling GPU slows every collective it joins",
		AdmissionImpact: "quarantine-node",
	},
	{
		ID:              "fabric-planes",
		Role:            "the scale-out planes: leaves and spines between the rails",
		OwnerChecks:     []string{"topo.oversubscription", "topo.link_discovery", "net.rx_counters_clean"},
		BlastRadius:     "a plane carries a fraction of every sprayed flow; losing one degrades, not kills",
		AdmissionImpact: "drain-plane",
	},
}

// section is the section wrapper: `status`, `reason`, `truncated` — not the probe data.
func section(facts map[string]any, name string) map[string]any {
	sections, _ := facts["sections"].(map[string]any)
	if sections == nil {
		return nil
	}
	sec, _ := sections[name].(map[string]any)
	return sec
}

// data is the probe data of an ok section: `sections.<name>.data`, nil when absent or
// skipped. The census stores probe keys inside `data` (probes/facts.sh contract);
// reading them off the wrapper would make every judge report `unmeasured`.
func data(facts map[string]any, name string) map[string]any {
	sec := section(facts, name)
	if sec == nil || jsonx.Str(sec, "status") != "ok" {
		return nil
	}
	d, _ := sec["data"].(map[string]any)
	return d
}

func salina(facts map[string]any) (string, string) {
	dpu := section(facts, "dpu")
	dpuData := data(facts, "dpu")
	devices := jsonx.Str(dpuData, "lspci_offload_devices")
	if jsonx.Str(dpu, "status") == "ok" && strings.TrimSpace(devices) != "" {
		eswitch := strings.TrimSpace(jsonx.Str(dpuData, "eswitch_mode"))
		reps := strings.TrimSpace(jsonx.Str(dpuData, "representors"))
		if eswitch == "" || reps == "" {
			return "degraded", "dpu present; eswitch_mode/representors not read: front-end offload unverified"
		}
		first := strings.TrimSpace(strings.SplitN(devices, "\n", 2)[0])
		return "ok", "dpu lspci: " + first
	}
	drivers := strings.ToLower(jsonx.Str(data(facts, "net"), "ethtool_driver"))
	if strings.Contains(drivers, "ionic") || strings.Contains(drivers, "pensando") {
		return "ok", "net ethtool: ionic/pensando driver bound"
	}
	if jsonx.Str(dpu, "status") == "skip" {
		reason := jsonx.Str(dpu, "reason")
		if reason == "" {
			reason = "no dpu census"
		}
		return "unmeasured", reason
	}
	return "unmeasured", "no offload device in the dpu census"
}

func vulcano(facts map[string]any) (string, string) {
	net := section(facts, "net")
	sysfs := jsonx.Str(data(facts, "net"), "netdev_sysfs")
	speeds := []int{}
	for _, line := range strings.Split(sysfs, "\n") {
		if !strings.HasPrefix(line, "speed=") {
			continue
		}
		// Parity with Python's isdigit(): a down or virtual NIC reads speed=-1, and a
		// negative "speed" is not a rail measurement at all.
		val := line[6:]
		if val == "" {
			continue
		}
		digits := true
		for _, r := range val {
			if r < '0' || r > '9' {
				digits = false
				break
			}
		}
		if !digits {
			continue
		}
		var n int
		if _, err := fmt.Sscanf(val, "%d", &n); err == nil {
			speeds = append(speeds, n)
		}
	}
	if len(speeds) == 0 {
		if jsonx.Str(net, "status") == "skip" {
			reason := jsonx.Str(net, "reason")
			if reason == "" {
				reason = "no net census"
			}
			return "unmeasured", reason
		}
		return "unmeasured", "no NIC speeds in the net census"
	}
	// Per-NIC, not per-max: one degraded 800G rail must not be masked by healthy peers.
	minSpeed := speeds[0]
	slow := 0
	for _, s := range speeds {
		if s < minSpeed {
			minSpeed = s
		}
		if s < 400000 {
			slow++
		}
	}
	if slow > 0 {
		return "degraded", fmt.Sprintf("%d of %d rail(s) below the 400G published shape (min %d Mbps)", slow, len(speeds), minSpeed)
	}
	return "ok", fmt.Sprintf("%d NIC(s), min %d Mbps", len(speeds), minSpeed)
}

func ualoe(facts map[string]any, swTarget map[string]any) (string, string) {
	components, _ := swTarget["components"].(map[string]any)
	fm, _ := components["fabric_manager"].(map[string]any)
	if present, _ := fm["present"].(bool); present {
		version := strings.TrimSpace(jsonx.Str(fm, "version"))
		if version == "" {
			return "degraded", "fabric_manager present, version unread: scale-up domain unverified"
		}
		return "ok", "fabric_manager " + version
	}
	if facts["vendor"] != nil {
		return "ok", "vendor capture present"
	}
	return "unmeasured", "no fabric_manager in the sw census: UALoE is documented, not modelled"
}

func hostGPU(facts map[string]any) (string, string) {
	gpu := section(facts, "gpu")
	if jsonx.Str(gpu, "status") != "ok" {
		reason := jsonx.Str(gpu, "reason")
		if reason == "" {
			reason = "no gpu census"
		}
		return "unmeasured", reason
	}
	dmesg := strings.ToLower(jsonx.Str(data(facts, "kernel"), "dmesg_errs"))
	if strings.Contains(dmesg, "throttl") || strings.Contains(dmesg, "xid") {
		return "degraded", "gpu census ok; dmesg shows throttle/Xid lines"
	}
	return "ok", "gpu census ok, dmesg clean of throttle/Xid"
}

func planes(facts map[string]any, swTarget map[string]any) (string, string) {
	if isSwitch, _ := swTarget["is_switch"].(bool); isSwitch {
		return "ok", "this target is a switch"
	}
	net := section(facts, "net")
	if jsonx.Str(net, "status") == "ok" {
		return "ok", "node hangs off the planes; plane health is judged at the switches"
	}
	return "unmeasured", "no net census: plane adjacency unknown"
}

// Build is the whole-run domain model: one row per domain per target, from the census.
func Build(factsByTarget map[string]map[string]any, swModel map[string]any) map[string]any {
	swTargets, _ := swModel["targets"].(map[string]any)
	targets := map[string]any{}
	names := make([]string, 0, len(factsByTarget))
	for name := range factsByTarget {
		names = append(names, name)
	}
	sort.Strings(names)
	degraded := 0
	for _, name := range names {
		facts := factsByTarget[name]
		swTarget, _ := swTargets[name].(map[string]any)
		if swTarget == nil {
			swTarget = map[string]any{}
		}
		domains := map[string]any{}
		for _, d := range Domains {
			var verdict, evidence string
			switch d.ID {
			case "dpu-salina":
				verdict, evidence = salina(facts)
			case "ainic-vulcano":
				verdict, evidence = vulcano(facts)
			case "ualoe-scaleup":
				verdict, evidence = ualoe(facts, swTarget)
			case "host-gpu":
				verdict, evidence = hostGPU(facts)
			case "fabric-planes":
				verdict, evidence = planes(facts, swTarget)
			}
			if verdict == "degraded" {
				degraded++
			}
			domains[d.ID] = map[string]any{
				"verdict":          verdict,
				"evidence":         evidence,
				"role":             d.Role,
				"owner_checks":     d.OwnerChecks,
				"blast_radius":     d.BlastRadius,
				"admission_impact": d.AdmissionImpact,
			}
		}
		targets[name] = map[string]any{"domains": domains}
	}
	ids := make([]string, 0, len(Domains))
	for _, d := range Domains {
		ids = append(ids, d.ID)
	}
	return map[string]any{
		"schema":         "fade-fabric.domains.v1",
		"generated_at":   collect.UTCNow(),
		"domains":        ids,
		"targets":        targets,
		"degraded_count": degraded,
	}
}

// Summarize is the domain map as an operator reads it: per target, per domain, verdict
// first. It is the same text the Python module prints.
func Summarize(model map[string]any) string {
	targets, _ := model["targets"].(map[string]any)
	names := make([]string, 0, len(targets))
	for name := range targets {
		names = append(names, name)
	}
	sort.Strings(names)
	// The domain list arrives as []any from JSON and as []string from a direct
	// Build() call; Summarize must read both or it prints "0 domains".
	var domainList []any
	switch v := model["domains"].(type) {
	case []any:
		domainList = v
	case []string:
		for _, id := range v {
			domainList = append(domainList, id)
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "failure domains: %d target(s), %d domains, %v degraded\n",
		len(targets), len(domainList), model["degraded_count"])
	for _, name := range names {
		target, _ := targets[name].(map[string]any)
		domains, _ := target["domains"].(map[string]any)
		fmt.Fprintf(&b, "--- %s\n", name)
		ids := make([]string, 0, len(domains))
		for id := range domains {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			row, _ := domains[id].(map[string]any)
			mark := " "
			switch row["verdict"] {
			case "degraded":
				mark = "!"
			case "unmeasured":
				mark = "."
			}
			fmt.Fprintf(&b, " %s %-16s %-10s %v  [admission: %v]\n",
				mark, id, row["verdict"], row["evidence"], row["admission_impact"])
		}
	}
	b.WriteString(" an `unmeasured` domain is a coverage gap, never a pass: the census did not read it\n")
	return b.String()
}
