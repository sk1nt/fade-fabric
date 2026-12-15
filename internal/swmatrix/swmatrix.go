// Package swmatrix implements the software
// version matrix. It records what the census read and never infers a version from
// a model name or another target; `version: None` with `present: false` is a
// first-class answer, and the gates over it skip.
package swmatrix

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/sk1nt/fade-fabric/internal/collect"
	"github.com/sk1nt/fade-fabric/internal/pyfmt"
)

// Schema is the sw model's schema suffix.
const Schema = "fade-fabric.sw.v1"

// Components is the order they are printed.
var Components = []string{
	"kernel", "gpu_driver", "cuda", "rocm", "nccl", "nccl_tests", "mpi", "ofed",
	"nic_firmware", "peermem", "fabric_manager", "imex", "container_runtime", "gds",
	"linuxptp", "nos", "bios_ifwi", "gpu_vbios", "penso_nic_fw",
}

// Required is what `uniform` is about.
var Required = []string{
	"kernel", "gpu_driver", "nccl", "nccl_tests", "mpi", "ofed", "nic_firmware", "container_runtime",
}

// SWKeys is the contract file: the keys facts.sh must emit under sections.sw.data.
var SWKeys = []string{
	"kernel", "os_release", "gpu_driver", "cuda", "rocm", "nccl_lib", "nccl_header",
	"nccl_tests", "mpi", "ofed", "nic_firmware", "peermem", "fabric_manager", "imex",
	"container_runtime", "gds", "linuxptp", "python_torch", "bios_ifwi", "gpu_vbios", "penso_nic_fw",
}

var absentWords = map[string]bool{
	"": true, "0": true, "1": true, "n/a": true, "na": true, "none": true, "null": true,
	"unknown": true, "not applicable": true, "--": true, "-": true, "?": true,
}

const minComponents = 6

// StackComponents is the lockstep set a bring-up rotates together.
var StackComponents = []string{
	"kernel", "bios_ifwi", "gpu_vbios", "rocm", "nccl", "penso_nic_fw", "nos",
}

// StackSet is the named stack-set with its staged-rollout window.
func StackSet() map[string]any {
	targets := map[string]any{}
	for _, c := range StackComponents {
		targets[c] = ""
	}
	return map[string]any{"name": "instinct-pod-lockstep-v1", "allowed_skew": 2, "targets": targets}
}

var (
	ncclMajorRe = regexp.MustCompile(`(?im)#\s*define\s+NCCL_MAJOR\s+(\d+)`)
	ncclMinorRe = regexp.MustCompile(`(?im)#\s*define\s+NCCL_MINOR\s+(\d+)`)
	ncclPatchRe = regexp.MustCompile(`(?im)#\s*define\s+NCCL_PATCH\s+(\d+)`)
	sonameRe    = regexp.MustCompile(`lib(nccl|rccl)\.so\.(\d+)`)
	torchNcclRe = regexp.MustCompile(`(?im)"nccl":\s*\[?([0-9.,\s]+)\]?`)
	fwVerRe     = regexp.MustCompile(`firmware-version:\s*(\S+)`)
	fwVerLoose  = regexp.MustCompile(`fw_ver[^\n]*?\n?\s*(\S+)`)
	fwVerDot    = regexp.MustCompile(`([0-9]{2}\.[0-9]{2,3}\.[0-9]{4})`)
	peermemRe   = regexp.MustCompile(`(?m)^\s*nvidia_peermem|^\s*nv_peer_mem`)
	versionRe   = regexp.MustCompile(`(?im)version:\s*(\S+)`)
)

func first(text string) string {
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) != "" {
			return strings.TrimSpace(line)
		}
	}
	return ""
}

func pattern(re *regexp.Regexp, text string) (string, bool) {
	m := re.FindStringSubmatch(text)
	if m == nil {
		return "", false
	}
	return strings.TrimSpace(m[1]), true
}

func patternStr(text, pat string) (string, bool) {
	re := regexp.MustCompile(`(?im)` + pat)
	return pattern(re, text)
}

// NcclVersion is the NCCL/RCCL version: the header defines win, the soname is fallback.
func NcclVersion(headerText, libText string) (string, string) {
	major, hasMajor := pattern(ncclMajorRe, headerText)
	minor, hasMinor := pattern(ncclMinorRe, headerText)
	patch, _ := pattern(ncclPatchRe, headerText)
	if hasMajor && hasMinor {
		if patch == "" {
			patch = "0"
		}
		return major + "." + minor + "." + patch, "nccl.h MAJOR/MINOR/PATCH"
	}
	if m := sonameRe.FindStringSubmatch(libText); m != nil {
		return m[2] + ".x-soname", "ldconfig:lib" + m[1] + ".so." + m[2]
	}
	if strings.TrimSpace(libText) != "" {
		return "", "ldconfig"
	}
	return "", "not read"
}

// ComponentRows is one row per component: version, source, and whether found.
func ComponentRows(section map[string]any) map[string]any {
	text := map[string]string{}
	for _, key := range SWKeys {
		text[key] = anyText(section[key])
	}
	mkRow := func(value any, source string, present any) map[string]any {
		if s, ok := value.(string); ok && absentWords[strings.ToLower(strings.TrimSpace(s))] {
			value = nil
		}
		pres := pyfmt.PyBool(value)
		if present != nil {
			pres = pyfmt.PyBool(present)
		}
		return map[string]any{"version": value, "source": source, "present": pres}
	}

	nccl, ncclSource := NcclVersion(text["nccl_header"], text["nccl_lib"])
	if nccl == "" {
		if torch, ok := pattern(torchNcclRe, text["python_torch"]); ok && torch != "" {
			nccl, ncclSource = strings.ReplaceAll(torch, " ", ""), "torch.cuda.nccl.version()"
		}
	}

	var firmware []string
	if fw, ok := pattern(fwVerRe, text["nic_firmware"]); ok && fw != "" {
		firmware = append(firmware, fw)
	}
	for _, m := range fwVerLoose.FindAllStringSubmatch(text["nic_firmware"], -1) {
		if m[1] != "" {
			firmware = append(firmware, m[1])
		}
	}
	for _, line := range strings.Split(text["nic_firmware"], "\n") {
		if m := fwVerDot.FindStringSubmatch(line); m != nil && !slices.Contains(firmware, m[1]) {
			firmware = append(firmware, m[1])
		}
	}
	slices.Sort(firmware)
	firmware = slices.Compact(firmware)

	var tests []string
	for _, line := range strings.Split(text["nccl_tests"], "\n") {
		if strings.TrimSpace(line) != "" {
			tests = append(tests, strings.TrimSpace(line))
		}
	}

	rows := map[string]any{}
	rows["kernel"] = mkRow(nilIfEmpty(first(text["kernel"])), "uname -r", nil)
	gpuDrv := first(text["gpu_driver"])
	if gpuDrv == "" {
		gpuDrv, _ = patternStr(text["gpu_driver"], `version:\s*(\S+)`)
	}
	rows["gpu_driver"] = mkRow(nilIfEmpty(gpuDrv), "/sys/module + nvidia-smi/amdgpu", nil)
	cuda := ""
	if v, ok := patternStr(text["cuda"], `"version"\s*:\s*"([0-9.]+)"`); ok {
		cuda = v
	} else if v, ok := patternStr(text["cuda"], `release\s+([0-9.]+)`); ok {
		cuda = v
	} else {
		cuda = first(text["cuda"])
	}
	rows["cuda"] = mkRow(nilIfEmpty(cuda), "cuda/version.json | nvcc --version", nil)
	rocm, _ := patternStr(text["rocm"], `([0-9]+\.[0-9]+(?:\.[0-9]+)?)`)
	rows["rocm"] = mkRow(nilIfEmpty(rocm), "/opt/rocm/.info/version | rocm-smi", nil)
	rows["nccl"] = mkRow(nilIfEmpty(nccl), ncclSource, nil)
	ncclTestsVer := any(nil)
	ncclTestsSrc := "not found"
	ncclTestsPres := false
	if len(tests) > 0 {
		v, _ := patternStr(tests[0], `([0-9]+\.[0-9]+[0-9.]*)`)
		ncclTestsVer = nilIfEmpty(v)
		ncclTestsSrc = fmt.Sprintf("%d nccl-tests binaries", len(tests))
		ncclTestsPres = true
	}
	rows["nccl_tests"] = mkRow(ncclTestsVer, ncclTestsSrc, ncclTestsPres)
	mpi, _ := patternStr(text["mpi"], `(?:Open MPI|mpirun|mpiexec|MPICH|Hydra|Intel MPI)[^\n]*?([0-9]+\.[0-9]+[0-9.]*)`)
	rows["mpi"] = mkRow(nilIfEmpty(mpi), "mpirun --version", nil)
	ofed, _ := patternStr(text["ofed"], `(?:MLNX_OFED_LINUX|OFED)[-_ ]([0-9][0-9A-Za-z.-]*)`)
	rows["ofed"] = mkRow(nilIfEmpty(ofed), "ofed_info -s", nil)
	rows["nic_firmware"] = mkRow(nilIfEmpty(strings.Join(firmware, " / ")), "ethtool -i + /sys fw_ver", nil)
	peermem := ""
	if v, ok := pattern(versionRe, text["peermem"]); ok {
		peermem = v
	} else if peermemRe.MatchString(text["peermem"]) {
		peermem = "loaded"
	}
	rows["peermem"] = mkRow(nilIfEmpty(peermem), "lsmod + modinfo", nil)
	fm := ""
	if v, ok := pattern(versionRe, text["fabric_manager"]); ok {
		fm = v
	} else if v, ok := patternStr(text["fabric_manager"], `([0-9]{3}\.[0-9.]+)`); ok {
		fm = v
	} else if strings.Contains(text["fabric_manager"], "active") {
		fm = "active"
	}
	rows["fabric_manager"] = mkRow(nilIfEmpty(fm), "nv-fabricmanager --version + service state", nil)
	imex := ""
	if v, ok := patternStr(text["imex"], `([0-9]{3}\.[0-9.]+)`); ok {
		imex = v
	} else if strings.Contains(text["imex"], "active") {
		imex = "active"
	}
	rows["imex"] = mkRow(nilIfEmpty(imex), "nvidia-imex -v + service state", nil)
	cr, _ := patternStr(text["container_runtime"], `(?:Docker|podman|containerd|cri-o|nerdctl)[^\n]*?version[ :]+([0-9][0-9A-Za-z.+-]*)`)
	rows["container_runtime"] = mkRow(nilIfEmpty(cr), "docker|podman|containerd --version", nil)
	gds, _ := pattern(versionRe, text["gds"])
	rows["gds"] = mkRow(nilIfEmpty(gds), "modinfo nvidia-fs/gds, gdscheck", nil)
	ptp := ""
	if v, ok := patternStr(text["linuxptp"], `(?:ptp4l|pmc)[^\n]*?version\s+([0-9][0-9A-Za-z.+-]*)`); ok {
		ptp = v
	} else if v, ok := patternStr(text["linuxptp"], `^([0-9]+\.[0-9]+[0-9.]*)`); ok {
		ptp = v
	}
	rows["linuxptp"] = mkRow(nilIfEmpty(ptp), "ptp4l --version", nil)
	bios := ""
	if v, ok := patternStr(text["bios_ifwi"], `BIOS Version:\s*(\S+)`); ok {
		bios = v
	} else {
		bios = first(text["bios_ifwi"])
	}
	rows["bios_ifwi"] = mkRow(nilIfEmpty(bios), "dmidecode -s bios-version | /sys/class/dmi/id/bios_version", nil)
	rows["gpu_vbios"] = mkRow(nilIfEmpty(first(text["gpu_vbios"])), "nvidia-smi vbios_version | /sys/class/drm vbios_version", nil)
	penso, _ := pattern(fwVerRe, text["penso_nic_fw"])
	rows["penso_nic_fw"] = mkRow(nilIfEmpty(penso), "ethtool -i (pensando/ionic) firmware-version", nil)
	return rows
}

// NosVersion parses a switch NOS version out of whatever the vendor capture returned.
func NosVersion(nos map[string]any) string {
	commands, _ := nos["commands"].(map[string]any)
	var parts []string
	for _, key := range sortedStringKeys(commands) {
		row, _ := commands[key].(map[string]any)
		if row == nil {
			continue
		}
		parts = append(parts, anyText(orAny(row["output"], row["text"])))
	}
	blob := strings.Join(parts, "\n")
	if strings.TrimSpace(blob) == "" {
		return ""
	}
	patterns := []string{
		`SONiC-Version:\s*([0-9A-Za-z.+-]+)`,
		`Software Version\s*:\s*([0-9A-Za-z.()+-]+)`,
		`Arista Networks EOS version\s*([0-9][0-9A-Za-z.+-]*)`,
		`\(C\) [0-9]{4}[-0-9 ]*Arista Networks.*?version\s+([0-9]+\.[0-9]+\.[0-9]+[0-9A-Za-z.-]*)`,
		`cisco Nexus Operating System.*?Version\s*\(([0-9][0-9A-Za-z().+-]*)\)`,
		`Cisco IOS XR Software.*?Version\s*([0-9][0-9A-Za-z().+-]*)`,
		`Junos: Reportable\s*\n?\s*J/OS-([0-9][0-9A-Za-z.()-]*)`,
		`FRR Version.*?([0-9]+\.[0-9]+\.[0-9]+[0-9A-Za-z.-]*)`,
		`[Ee]pic[a-z ]*EOS.*?version\s+([0-9]+\.[0-9]+\.[0-9]+)`,
	}
	for _, p := range patterns {
		re := regexp.MustCompile(`(?s)` + p)
		if m := re.FindStringSubmatch(blob); m != nil {
			return strings.TrimSpace(m[1])
		}
	}
	return ""
}

func stateOf(rows map[string]any, component string) string {
	row, _ := rows[component].(map[string]any)
	if row == nil || !pyfmt.PyBool(row["present"]) {
		return "absent"
	}
	v := anyText(row["version"])
	if v == "" {
		return "present"
	}
	return v
}

// StacksetRows is the lockstep set as one row per component.
func StacksetRows(targets map[string]any, components []string, stackSet map[string]any) []map[string]any {
	var rows []map[string]any
	for _, component := range components {
		states := map[string][]string{}
		for _, name := range sortedStringKeys(targets) {
			tm, _ := targets[name].(map[string]any)
			if tm == nil {
				continue
			}
			var state string
			if component == "nos" {
				state = anyText(orAny(tm["nos_version"], "absent"))
				if state == "" {
					state = "absent"
				}
			} else {
				comp, _ := tm["components"].(map[string]any)
				if comp == nil {
					comp = map[string]any{}
				}
				state = stateOf(comp, component)
			}
			states[state] = append(states[state], name)
		}
		measured := 0
		for state := range states {
			if state != "absent" {
				measured++
			}
		}
		targetsMap, _ := stackSet["targets"].(map[string]any)
		targetVersion := ""
		if targetsMap != nil {
			targetVersion = anyText(targetsMap[component])
		}
		skew := measured
		window := toInt(orAny(stackSet["allowed_skew"], 1))
		converged := measured > 0 && skew <= 1 && (targetVersion == "" || containsState(states, targetVersion))
		versions := map[string]any{}
		for state, names := range states {
			slices.Sort(names)
			versions[state] = toAny(names)
		}
		rows = append(rows, map[string]any{
			"component": component,
			"versions":  versions,
			"target":    targetVersion,
			"skew":      skew,
			"in_window": skew <= window,
			"converged": converged,
			"measured":  measured > 0,
		})
	}
	return rows
}

func containsState(states map[string][]string, version string) bool {
	_, ok := states[version]
	return ok
}

// SkewRows is the components whose state is not the same on every target.
func SkewRows(targets map[string]any, components []string) []map[string]any {
	var rows []map[string]any
	for _, component := range components {
		states := map[string][]string{}
		for _, name := range sortedStringKeys(targets) {
			tm, _ := targets[name].(map[string]any)
			if tm == nil {
				continue
			}
			comp, _ := tm["components"].(map[string]any)
			if comp == nil {
				comp = map[string]any{}
			}
			state := stateOf(comp, component)
			states[state] = append(states[state], name)
		}
		if len(states) > 1 {
			versions := map[string]any{}
			for state, names := range states {
				slices.Sort(names)
				versions[state] = toAny(names)
			}
			rows = append(rows, map[string]any{"component": component, "versions": versions})
		}
	}
	return rows
}

// MissingRows is the components no target reported.
func MissingRows(targets map[string]any, components []string) []map[string]any {
	var rows []map[string]any
	for _, component := range components {
		var absent []string
		for _, name := range sortedStringKeys(targets) {
			tm, _ := targets[name].(map[string]any)
			if tm == nil {
				continue
			}
			comp, _ := tm["components"].(map[string]any)
			if comp == nil {
				comp = map[string]any{}
			}
			if stateOf(comp, component) == "absent" {
				absent = append(absent, name)
			}
		}
		if len(absent) > 0 && len(absent) == len(targets) {
			rows = append(rows, map[string]any{"component": component, "targets": toAny(absent)})
		}
	}
	return rows
}

// Checks is the software-matrix verdict set.
func Checks(targets map[string]any, skew []map[string]any, missing []map[string]any) []map[string]any {
	var rows []map[string]any
	add := func(id, verdict, detail string) {
		rows = append(rows, map[string]any{"id": id, "verdict": verdict, "detail": detail})
	}
	perComponent := func(component, checkID string, requireAll bool) {
		states := map[string]string{}
		for _, name := range sortedStringKeys(targets) {
			tm, _ := targets[name].(map[string]any)
			if tm == nil {
				continue
			}
			comp, _ := tm["components"].(map[string]any)
			if comp == nil {
				comp = map[string]any{}
			}
			states[name] = stateOf(comp, component)
		}
		present := map[string]string{}
		for name, state := range states {
			if state != "absent" {
				present[name] = state
			}
		}
		if len(present) == 0 {
			add(checkID, "skip", fmt.Sprintf("no target reported %s: nothing to compare", component))
			return
		}
		verSet := map[string][]string{}
		for name, state := range present {
			verSet[state] = append(verSet[state], name)
		}
		versions := sortedStringKeys(verSet)
		var missingNames []string
		for name := range states {
			if _, ok := present[name]; !ok {
				missingNames = append(missingNames, name)
			}
		}
		slices.Sort(missingNames)
		if len(versions) > 1 {
			var parts []string
			for _, v := range versions {
				names := slices.Clone(verSet[v])
				slices.Sort(names)
				parts = append(parts, fmt.Sprintf("%s=%s", v, strings.Join(names, ", ")))
			}
			add(checkID, "fail", fmt.Sprintf("%s at %d versions: %s", component, len(versions), strings.Join(parts, ", ")))
		} else if len(missingNames) > 0 && requireAll {
			presentNames := sortedStringKeys(present)
			add(checkID, "fail", fmt.Sprintf("%s %s on %s, absent on %s", component, versions[0], strings.Join(presentNames, ", "), strings.Join(missingNames, ", ")))
		} else {
			presentNames := sortedStringKeys(present)
			add(checkID, "pass", fmt.Sprintf("%s %s on %d target(s)", component, versions[0], len(presentNames)))
		}
	}
	perComponent("nccl", "sw.collective_library", true)
	perComponent("gpu_driver", "sw.driver_uniform", true)
	perComponent("nic_firmware", "sw.nic_firmware_uniform", true)
	perComponent("kernel", "sw.kernel_uniform", true)

	switches := map[string]string{}
	for _, name := range sortedStringKeys(targets) {
		tm, _ := targets[name].(map[string]any)
		if tm == nil || !pyfmt.PyBool(tm["is_switch"]) {
			continue
		}
		switches[name] = anyText(tm["nos_version"])
	}
	if len(switches) == 0 {
		add("sw.nos_uniform", "skip", "no switch targets in this run")
	} else {
		allSilent := true
		for _, v := range switches {
			if v != "" {
				allSilent = false
			}
		}
		if allSilent {
			add("sw.nos_uniform", "skip", "no switch capture stated a NOS version")
		} else {
			statedSet := map[string]bool{}
			for _, v := range switches {
				if v != "" {
					statedSet[v] = true
				}
			}
			stated := sortedBool(statedSet)
			var silent []string
			for name, v := range switches {
				if v == "" {
					silent = append(silent, name)
				}
			}
			slices.Sort(silent)
			if len(stated) > 1 {
				add("sw.nos_uniform", "fail", fmt.Sprintf("switch NOS at %d versions: %s", len(stated), strings.Join(stated, ", ")))
			} else if len(silent) > 0 {
				add("sw.nos_uniform", "fail", fmt.Sprintf("NOS %s, no version stated by %s", stated[0], strings.Join(silent, ", ")))
			} else {
				add("sw.nos_uniform", "pass", fmt.Sprintf("every switch runs NOS %s", stated[0]))
			}
		}
	}

	reported := 0
	for _, component := range Components {
		found := false
		for _, name := range sortedStringKeys(targets) {
			tm, _ := targets[name].(map[string]any)
			if tm == nil {
				continue
			}
			comp, _ := tm["components"].(map[string]any)
			if comp == nil {
				comp = map[string]any{}
			}
			if stateOf(comp, component) != "absent" {
				found = true
				break
			}
		}
		if found {
			reported++
		}
	}
	census := 0
	for _, name := range sortedStringKeys(targets) {
		tm, _ := targets[name].(map[string]any)
		if tm != nil && tm["sw_status"] == "ok" {
			census++
		}
	}
	if len(targets) == 0 {
		add("sw.capability_coverage", "skip", "no targets in the run")
	} else if census == 0 {
		var parts []string
		for _, name := range sortedStringKeys(targets) {
			tm, _ := targets[name].(map[string]any)
			parts = append(parts, fmt.Sprintf("%s=%s", name, anyText(orAny(tm["sw_status"], ""))))
		}
		add("sw.capability_coverage", "skip", "no target returned an sw census: "+strings.Join(parts, ", "))
	} else if reported >= minComponents {
		add("sw.capability_coverage", "pass", fmt.Sprintf("%d of %d components reported by at least one target", reported, len(Components)))
	} else {
		add("sw.capability_coverage", "fail", fmt.Sprintf("only %d of %d components reported: the census is not reading this box", reported, len(Components)))
	}
	return rows
}

// Build is the whole-run matrix: skew exists only relative to the other targets.
func Build(factsByTarget map[string]map[string]any, nosByTarget map[string]map[string]any) map[string]any {
	if nosByTarget == nil {
		nosByTarget = map[string]map[string]any{}
	}
	targets := map[string]any{}
	for _, name := range sortedStringKeys(factsByTarget) {
		facts := factsByTarget[name]
		sections, _ := facts["sections"].(map[string]any)
		section, _ := sections["sw"].(map[string]any)
		if section == nil {
			section = map[string]any{}
		}
		data, _ := section["data"].(map[string]any)
		if data == nil {
			data = map[string]any{}
		}
		nos := anyMap(nosByTarget[name])
		rows := ComponentRows(data)
		switch_ := facts["vendor"] != nil || nos["commands"] != nil
		nosVer := NosVersion(nos)
		rows["nos"] = map[string]any{
			"version": nilIfEmpty(nosVer),
			"source":  map[bool]string{true: "nos.json capture", false: "not a switch"}[switch_],
			"present": nosVer != "",
		}
		swStatus := anyText(section["status"])
		if swStatus == "" {
			if len(data) == 0 {
				swStatus = "skip"
			} else {
				swStatus = "ok"
			}
		}
		targets[name] = map[string]any{
			"host":        facts["host"],
			"components":  rows,
			"nos_version": nilIfEmpty(nosVer),
			"is_switch":   switch_,
			"sw_status":   swStatus,
			"sw_reason":   section["reason"],
		}
	}
	skew := SkewRows(targets, Components)
	missing := MissingRows(targets, Components)
	missingSet := map[string]bool{}
	for _, row := range missing {
		missingSet[anyText(row["component"])] = true
	}
	complete := true
	for _, req := range Required {
		if missingSet[req] {
			complete = false
		}
	}
	return map[string]any{
		"schema":       Schema,
		"generated_at": collect.UTCNow(),
		"targets":      targets,
		"components":   toAny(Components),
		"required":     toAny(Required),
		"skew":         skew,
		"missing":      missing,
		"uniform":      len(skew) == 0,
		"complete":     complete,
		"stackset":     StacksetRows(targets, StackComponents, StackSet()),
		"checks":       Checks(targets, skew, missing),
	}
}

// Summarize is the matrix as a table, plus the findings.
func Summarize(model map[string]any) string {
	targets := anyMap(model["targets"])
	components := textList(orAny(model["components"], nil))
	if len(components) == 0 {
		components = Components
	}
	lines := []string{fmt.Sprintf("software matrix: %d target(s), %d components, %d skew, %d not collected, uniform=%t complete=%t",
		len(targets), len(components), len(anyList(model["skew"])), len(anyList(model["missing"])),
		pyfmt.PyBool(model["uniform"]), pyfmt.PyBool(model["complete"]))}
	if len(targets) == 0 {
		lines = append(lines, "  no targets: nothing was captured, so nothing is asserted")
		return strings.Join(lines, "\n")
	}
	names := sortedStringKeys(targets)
	width := 0
	for _, c := range components {
		if len(c)+2 > width {
			width = len(c) + 2
		}
	}
	for _, component := range components {
		var states []string
		for _, name := range names {
			tm, _ := targets[name].(map[string]any)
			comp, _ := tm["components"].(map[string]any)
			if comp == nil {
				comp = map[string]any{}
			}
			states = append(states, stateOf(comp, component))
		}
		distinctSet := map[string]bool{}
		for _, s := range states {
			distinctSet[s] = true
		}
		distinct := sortedBool(distinctSet)
		marker := " "
		if len(distinct) > 1 {
			marker = "!"
		}
		if len(distinct) == 1 && distinct[0] == "absent" {
			lines = append(lines, fmt.Sprintf(" %s %-*s not collected on any target: the gate over it skips", marker, width, component))
			continue
		}
		shown := distinct[0]
		if len(distinct) > 1 {
			var parts []string
			for _, state := range distinct {
				count := 0
				for _, s := range states {
					if s == state {
						count++
					}
				}
				parts = append(parts, fmt.Sprintf("%s x%d", state, count))
			}
			shown = strings.Join(parts, " | ")
		}
		lines = append(lines, fmt.Sprintf(" %s %-*s %s", marker, width, component, shown))
	}
	for _, row := range anyList(model["skew"]) {
		rm, _ := row.(map[string]any)
		if rm == nil {
			continue
		}
		versions := anyMap(rm["versions"])
		var parts []string
		for _, v := range sortedStringKeys(versions) {
			parts = append(parts, fmt.Sprintf("%s=%s", v, strings.Join(textList(versions[v]), ", ")))
		}
		lines = append(lines, fmt.Sprintf(" skew %s: %s", pyfmt.PyStr(rm["component"]), strings.Join(parts, ", ")))
	}
	for _, row := range anyList(model["missing"]) {
		rm, _ := row.(map[string]any)
		if rm == nil {
			continue
		}
		lines = append(lines, fmt.Sprintf(" not collected %s: %s", pyfmt.PyStr(rm["component"]), strings.Join(textList(rm["targets"]), ", ")))
	}
	for _, row := range anyList(model["stackset"]) {
		rm, _ := row.(map[string]any)
		if rm == nil {
			continue
		}
		mark := " "
		if !pyfmt.PyBool(rm["converged"]) {
			mark = "!"
		}
		detail := "not measured"
		window := ""
		if pyfmt.PyBool(rm["measured"]) {
			versions := anyMap(rm["versions"])
			var parts []string
			for _, v := range sortedStringKeys(versions) {
				parts = append(parts, fmt.Sprintf("%s x%d", v, len(textList(versions[v]))))
			}
			detail = strings.Join(parts, ", ")
			window = fmt.Sprintf(" skew %d %s-window", toInt(rm["skew"]), map[bool]string{true: "in", false: "out"}[pyfmt.PyBool(rm["in_window"])])
		}
		lines = append(lines, fmt.Sprintf(" %s stackset %-14s %s%s", mark, pyfmt.PyStr(rm["component"]), detail, window))
	}
	for _, row := range anyList(model["checks"]) {
		rm, _ := row.(map[string]any)
		if rm == nil || rm["verdict"] == "pass" {
			continue
		}
		lines = append(lines, fmt.Sprintf(" %s %s: %s", pyfmt.PyStr(rm["verdict"]), pyfmt.PyStr(rm["id"]), pyfmt.PyStr(rm["detail"])))
	}
	lines = append(lines, " every row is what the census read; an `absent` component is not a pass, it is a skip")
	return strings.Join(lines, "\n")
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func anyMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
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
