package design

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/sk1nt/fade-fabric/internal/artifact"
	"github.com/sk1nt/fade-fabric/internal/jsonx"
	"github.com/sk1nt/fade-fabric/internal/pyfmt"
)

// The build sheet: a GPU count inverts to boxes, and a planning number stays a
// planning number. The claims under test are the arithmetic a purchase meeting
// argues about: 9,000 GPUs = 1,125 nodes = 36 leaf sets = 288 leaf switches =
// 144 spines; the tier claim comes from radix.ClosPlan; watts are assumptions;
// and every check in the sheet can fail.

const (
	designPath  = "../../config/designs/dc9k-9000.json"
	ociPath     = "../../config/designs/oci-frontend.json"
	catalogPath = "../../config/best_practices.json"
	gatesPath   = "../../config/gates.json"
	docPath     = "../../docs/dc9k-9000.md"
	ociDocPath  = "../../docs/oci-frontend.md"
	rootDir     = "../.."
)

// modelAt is the shipped sheet for a request, with top-level request keys
// overridden.
func modelAt(t *testing.T, path string, over map[string]any) map[string]any {
	t.Helper()
	request, err := Load(path)
	if err != nil {
		t.Fatalf("load %s: %v", path, err)
	}
	for key, value := range over {
		request[key] = value
	}
	model, err := Build(9000, request, catalogPath, gatesPath, rootDir)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	return model
}

func shipped(t *testing.T) map[string]any {
	t.Helper()
	return modelAt(t, designPath, nil)
}

func ociShipped(t *testing.T) map[string]any {
	t.Helper()
	return modelAt(t, ociPath, nil)
}

func checkByID(t *testing.T, model map[string]any, id string) map[string]any {
	t.Helper()
	for _, check := range jsonx.List(model["checks"]) {
		row := jsonx.Map(check)
		if pyfmt.Text(row["id"]) == id {
			return row
		}
	}
	t.Fatalf("no check %q in the sheet", id)
	return nil
}

func allChecksOK(t *testing.T, model map[string]any) {
	t.Helper()
	for _, check := range jsonx.List(model["checks"]) {
		row := jsonx.Map(check)
		if ok, _ := row["ok"].(bool); !ok {
			t.Fatalf("check %s failed: %v", pyfmt.Text(row["id"]), row["detail"])
		}
	}
}

func writeRequest(t *testing.T, dir string, payload map[string]any) string {
	t.Helper()
	raw, err := artifact.Encode(payload)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	path := filepath.Join(dir, "request.json")
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	return path
}

// --- the arithmetic ---------------------------------------------------------

func Test9000GPUsInvertsToTheRailAwareBillOfMaterials(t *testing.T) {
	model := shipped(t)
	bom := jsonx.Map(model["bom"])
	if pyfmt.ToInt(model["nodes"]) != 1125 {
		t.Fatalf("nodes = %v, want 1125", model["nodes"])
	}
	if pyfmt.ToInt(bom["nodes_per_leafset"]) != 32 {
		t.Fatalf("half of a radix-64 leaf goes down, half up: %v", bom["nodes_per_leafset"])
	}
	if pyfmt.ToInt(bom["leafsets"]) != 36 || pyfmt.ToInt(bom["rails"]) != 8 || pyfmt.ToInt(bom["leaves"]) != 288 {
		t.Fatalf("leafsets/rails/leaves = %v/%v/%v, want 36/8/288", bom["leafsets"], bom["rails"], bom["leaves"])
	}
	if pyfmt.ToInt(bom["spines"]) != 144 || pyfmt.ToInt(bom["server_links"]) != 9000 || pyfmt.ToInt(bom["uplink_links"]) != 9216 {
		t.Fatalf("spines/links = %v/%v/%v, want 144/9000/9216", bom["spines"], bom["server_links"], bom["uplink_links"])
	}
	if pyfmt.ToInt(bom["transceivers"]) != 2*(9000+9216) {
		t.Fatalf("transceivers = %v", bom["transceivers"])
	}
	allChecksOK(t, model)
}

func TestTheGateViewCrossChecksAgainstClosPlan(t *testing.T) {
	model := shipped(t)
	view := jsonx.Map(model["gate_view"])
	if pyfmt.Text(view["status"]) != "ok" {
		t.Fatalf("status = %v", view["status"])
	}
	if pyfmt.ToInt(view["tiers_needed"]) != 2 {
		t.Fatalf("9,000 GPUs must not need a super-spine tier: %v", view["tiers_needed"])
	}
	if pyfmt.ToInt(view["leaves_needed"]) != 36 {
		t.Fatalf("clos_plan counts node-leaf relationships: %v", view["leaves_needed"])
	}
	if pyfmt.ToInt(view["tier2_capacity"]) != 2048 || pyfmt.ToInt(view["tier2_capacity"]) < pyfmt.ToInt(model["nodes"]) {
		t.Fatalf("tier2 capacity = %v against %v nodes", view["tier2_capacity"], model["nodes"])
	}
	if !strings.Contains(pyfmt.Text(view["note"]), "rails x leaf sets") {
		t.Fatalf("the note must say which number is which: %v", view["note"])
	}
}

func TestAlternativesReportTheRadixDecision(t *testing.T) {
	model := shipped(t)
	rows := map[int]map[string]any{}
	var ladder []int
	for _, row := range jsonx.List(model["alternatives"]) {
		alt := jsonx.Map(row)
		radix := pyfmt.ToInt(alt["radix"])
		rows[radix] = alt
		ladder = append(ladder, radix)
	}
	if strings.Join(ints(ladder), ",") != "32,64,128,144" {
		t.Fatalf("the standard ladder, narrow to wide: %v", ladder)
	}
	if pyfmt.Text(rows[64]["note"]) != "selected" {
		t.Fatalf("the ladder marks which rung the sheet builds")
	}
	if pyfmtBool(rows[32]["fits_at_tier2"]) || pyfmt.ToInt(rows[32]["tier2_gpu_capacity"]) != 4096 {
		t.Fatalf("radix 32 tops out at 4,096 GPUs: %v", rows[32])
	}
	if pyfmt.ToInt(rows[64]["tier2_gpu_capacity"]) != 16384 {
		t.Fatalf("radix 64 tier-2 GPU capacity: %v", rows[64]["tier2_gpu_capacity"])
	}
	if !pyfmtBool(rows[128]["fits_at_tier2"]) || pyfmt.ToInt(rows[128]["nodes_per_leafset"]) != 64 || pyfmt.ToInt(rows[128]["leaves"]) != 144 {
		t.Fatalf("radix 128: %v", rows[128])
	}
	if pyfmt.ToInt(rows[144]["nodes_per_leafset"]) != 72 || pyfmt.ToInt(rows[144]["tier2_gpu_capacity"]) != 82944 ||
		pyfmt.ToInt(rows[144]["leaves"]) != 128 || pyfmt.ToInt(rows[144]["spines"]) != 64 {
		t.Fatalf("radix 144: %v", rows[144])
	}
	for radix, row := range rows {
		if pyfmt.Text(row["platform"]) == "" {
			t.Fatalf("radix %d names no gear", radix)
		}
	}
}

func TestBisectionIsNonblockingAndTheSheetSaysSo(t *testing.T) {
	model := shipped(t)
	bis := jsonx.Map(model["bisection"])
	if !pyfmtBool(bis["nonblocking"]) {
		t.Fatalf("the sheet claims non-blocking")
	}
	if pyfmt.ToInt(bis["server_gbps"]) != 9000*400 || pyfmt.ToInt(bis["uplink_gbps"]) != 9216*800 {
		t.Fatalf("bisection = %v/%v", bis["server_gbps"], bis["uplink_gbps"])
	}
	if ok, _ := checkByID(t, model, "bisection.nonblocking")["ok"].(bool); !ok {
		t.Fatalf("bisection.nonblocking must pass")
	}
}

func TestTheSheetStatesTheMeshItActuallyBuilds(t *testing.T) {
	// A leaf-spine pair can carry many links, so pairs and links are never one
	// number; the arithmetic is pinned per shipped design.
	for _, path := range []string{designPath, ociPath} {
		request, err := Load(path)
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		model, err := Build(pyfmt.ToInt(request["target_gpus"]), request, catalogPath, gatesPath, rootDir)
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		where := pyfmt.Text(model["id"])
		mesh := Mesh(jsonx.Map(model["bom"]))
		if pyfmt.ToInt(mesh["reach"]) > pyfmt.ToInt(mesh["spines"]) {
			t.Fatalf("%s: reach %v over spines %v", where, mesh["reach"], mesh["spines"])
		}
		if pyfmt.ToInt(mesh["lit_pairs"]) > pyfmt.ToInt(mesh["possible_pairs"]) {
			t.Fatalf("%s: lit %v over possible %v", where, mesh["lit_pairs"], mesh["possible_pairs"])
		}
		pct := pyfmt.ToInt(mesh["mesh_pct"])
		if pct <= 0 || pct > 100 {
			t.Fatalf("%s: mesh_pct %d", where, pct)
		}
		page := RenderMarkdown(model)
		if !strings.Contains(page, itoa(pct)+"%") {
			t.Fatalf("%s: the page must show the computed percentage", where)
		}
		if pyfmt.ToInt(mesh["spines"]) <= pyfmt.ToInt(mesh["uplinks_per_leaf"]) {
			if pyfmt.ToInt(mesh["reach"]) != pyfmt.ToInt(mesh["spines"]) {
				t.Fatalf("%s: reach != spines inside budget", where)
			}
			if pyfmt.ToInt(mesh["links_per_pair"])*pyfmt.ToInt(mesh["spines"]) != pyfmt.ToInt(mesh["uplinks_per_leaf"]) {
				t.Fatalf("%s: links per pair x spines != uplinks", where)
			}
		} else {
			if pyfmt.ToInt(mesh["reach"]) != pyfmt.ToInt(mesh["uplinks_per_leaf"]) {
				t.Fatalf("%s: reach != uplink budget over budget", where)
			}
			if pyfmt.ToInt(mesh["links_per_pair"]) != 1 {
				t.Fatalf("%s: links per pair over budget", where)
			}
		}
	}
}

func TestABlockingFabricFailsTheSheet(t *testing.T) {
	request, err := Load(designPath)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	underlay := map[string]any{}
	for key, value := range jsonx.Map(request["underlay"]) {
		underlay[key] = value
	}
	underlay["uplink_gbps"] = 100
	request["underlay"] = underlay
	model, err := Build(9000, request, "", gatesPath, rootDir)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if ok, _ := checkByID(t, model, "bisection.nonblocking")["ok"].(bool); ok {
		t.Fatalf("a 100 Gb/s uplink must fail the bisection check")
	}
}

// --- assumptions stay assumptions ---------------------------------------------

func TestADesignWithoutAssumptionsIsRefused(t *testing.T) {
	dir := t.TempDir()
	request, err := Load(designPath)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	asm := map[string]any{}
	for key, value := range jsonx.Map(request["assumptions"]) {
		asm[key] = value
	}
	delete(asm, "per_node_kw")
	request["assumptions"] = asm
	path := writeRequest(t, dir, request)
	_, err = Load(path)
	if err == nil || !strings.Contains(err.Error(), "invents watts") {
		t.Fatalf("a design with no watts must be refused: %v", err)
	}
}

func TestLoadRefusesARequestItCannotSize(t *testing.T) {
	dir := t.TempDir()
	good, err := Load(designPath)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	refusals := []struct {
		payload map[string]any
		match   string
	}{
		{map[string]any{"schema": "fade-fabric.design.v0"}, "schema"},
		{map[string]any{"target_gpus": 0}, "positive"},
		{map[string]any{"target_gpus": nil}, "missing"},
	}
	for _, refusal := range refusals {
		payload := map[string]any{}
		for key, value := range good {
			payload[key] = value
		}
		for key, value := range refusal.payload {
			payload[key] = value
		}
		_, err := Load(writeRequest(t, dir, payload))
		if err == nil || !strings.Contains(err.Error(), refusal.match) {
			t.Fatalf("%v: want %q, got %v", refusal.payload, refusal.match, err)
		}
	}
	underlay := map[string]any{}
	for key, value := range jsonx.Map(good["underlay"]) {
		underlay[key] = value
	}
	delete(underlay, "leaf_radix")
	payload := map[string]any{}
	for key, value := range good {
		payload[key] = value
	}
	payload["underlay"] = underlay
	_, err = Load(writeRequest(t, dir, payload))
	if err == nil || !strings.Contains(err.Error(), "leaf_radix") {
		t.Fatalf("want leaf_radix refusal, got %v", err)
	}
	node := map[string]any{}
	for key, value := range jsonx.Map(good["node"]) {
		node[key] = value
	}
	delete(node, "gpus")
	payload["node"] = node
	_, err = Load(writeRequest(t, dir, payload))
	if err == nil || !strings.Contains(err.Error(), "gpus") {
		t.Fatalf("want gpus refusal, got %v", err)
	}
	if _, err := Build(0, good, "", "", rootDir); err == nil || !strings.Contains(err.Error(), "positive") {
		t.Fatalf("Build(0) must be refused: %v", err)
	}
}

func TestCoolingFollowsKWPerRackNotTheMarketingSlide(t *testing.T) {
	if pyfmt.Text(jsonx.Map(shipped(t)["bom"])["cooling"]) != "dlc" {
		t.Fatalf("4 nodes x 12 kW is not an air-cooled rack")
	}
	base, err := Load(designPath)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	rack := map[string]any{}
	for key, value := range jsonx.Map(base["rack"]) {
		rack[key] = value
	}
	rack["nodes_per_rack"] = 1
	air := modelAt(t, designPath, map[string]any{"rack": rack})
	if pyfmt.Text(jsonx.Map(air["bom"])["cooling"]) != "air" {
		t.Fatalf("1 node per rack must be air")
	}
	asm := map[string]any{}
	for key, value := range jsonx.Map(base["assumptions"]) {
		asm[key] = value
	}
	asm["per_node_kw"] = 6.0
	rack["nodes_per_rack"] = 3
	mixed := modelAt(t, designPath, map[string]any{"assumptions": asm, "rack": rack})
	if pyfmt.Text(jsonx.Map(mixed["bom"])["cooling"]) != "mixed" {
		t.Fatalf("3 x 6 kW must be mixed")
	}
	raw, err := json.Marshal(jsonx.Map(shipped(t)["assumptions"]))
	if err != nil || !strings.Contains(string(raw), "gpu.power_limit_w") {
		t.Fatalf("the assumption must name the census key: %v", raw)
	}
}

// --- tenants, services, stages, practices -------------------------------------

func TestTenantPlanIsArithmeticNotNegotiated(t *testing.T) {
	tenancy := jsonx.Map(shipped(t)["tenancy"])
	if pyfmt.ToInt(tenancy["tenants"]) != 24 || pyfmt.ToInt(tenancy["vni_total"]) != 48 {
		t.Fatalf("tenancy = %v/%v", tenancy["tenants"], tenancy["vni_total"])
	}
	if pyfmt.Text(tenancy["rt_range"]) != "65000-65023" {
		t.Fatalf("rt_range = %v", tenancy["rt_range"])
	}
	plan := jsonx.List(tenancy["vni_plan"])
	firstVNIs := []string{}
	for _, vni := range jsonx.List(jsonx.Map(plan[0])["vnis"]) {
		firstVNIs = append(firstVNIs, pyfmt.Text(vni))
	}
	if strings.Join(firstVNIs, ",") != "1010,1011" {
		t.Fatalf("first tenant VNIs: %v", plan[0])
	}
	if pyfmt.Text(jsonx.Map(plan[5])["vrf"]) != "vrf-t06" {
		t.Fatalf("sixth tenant VRF: %v", plan[5])
	}
	if ok, _ := checkByID(t, shipped(t), "tenants.plan")["ok"].(bool); !ok {
		t.Fatalf("tenants.plan must pass")
	}
}

func TestAServiceGateThatDoesNotExistFailsTheSheet(t *testing.T) {
	request, err := Load(designPath)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	services := []any{}
	for _, service := range jsonx.List(request["services"]) {
		row := map[string]any{}
		for key, value := range jsonx.Map(service) {
			row[key] = value
		}
		services = append(services, row)
	}
	jsonx.Map(services[0])["gates"] = []any{"gpu.not_a_gate"}
	request["services"] = services
	model, err := Build(9000, request, "", gatesPath, rootDir)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	check := checkByID(t, model, "services.gates")
	if ok, _ := check["ok"].(bool); ok || !strings.Contains(pyfmt.Text(check["detail"]), "gpu.not_a_gate") {
		t.Fatalf("services.gates: %v", check)
	}
}

func TestALayerCitingAPracticeThatDoesNotExistFailsTheSheet(t *testing.T) {
	request, err := Load(designPath)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	layers := []any{}
	for _, layer := range jsonx.List(request["layers"]) {
		row := map[string]any{}
		for key, value := range jsonx.Map(layer) {
			row[key] = value
		}
		layers = append(layers, row)
	}
	jsonx.Map(layers[0])["practices"] = []any{"not-a-practice"}
	request["layers"] = layers
	model, err := Build(9000, request, catalogPath, gatesPath, rootDir)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	missing := jsonx.Texts(jsonx.Map(jsonx.List(model["layers"])[0])["missing"])
	if strings.Join(missing, ",") != "not-a-practice" {
		t.Fatalf("missing = %v", missing)
	}
	if ok, _ := checkByID(t, model, "practices.resolve")["ok"].(bool); ok {
		t.Fatalf("practices.resolve must fail")
	}
}

func TestTheStagesHaveToAddUp(t *testing.T) {
	model := shipped(t)
	stages := jsonx.List(model["stages"])
	if pyfmt.ToInt(jsonx.Map(stages[len(stages)-1])["built"]) != 1125 {
		t.Fatalf("cumulative = %v", jsonx.Map(stages[len(stages)-1])["built"])
	}
	if ok, _ := checkByID(t, model, "stages.cover")["ok"].(bool); !ok {
		t.Fatalf("stages.cover must pass")
	}
	request, err := Load(designPath)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	short := []any{}
	for _, stage := range jsonx.List(request["stages"]) {
		row := map[string]any{}
		for key, value := range jsonx.Map(stage) {
			row[key] = value
		}
		short = append(short, row)
	}
	jsonx.Map(short[len(short)-1])["nodes"] = 10
	request["stages"] = short
	model, err = Build(9000, request, "", gatesPath, rootDir)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if ok, _ := checkByID(t, model, "stages.cover")["ok"].(bool); ok {
		t.Fatalf("a short stage plan must fail")
	}
}

// --- the page and the CLI -----------------------------------------------------

func TestPageIsDeterministicAndMatchesTheGenerator(t *testing.T) {
	model := shipped(t)
	page := RenderMarkdown(model)
	if page != RenderMarkdown(model) {
		t.Fatalf("the page is not deterministic")
	}
	committed, err := os.ReadFile(docPath)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if page != string(committed) {
		t.Fatalf("the committed page is not what the code renders")
	}
}

func TestPageReadsTopToBottomInIndustryTerms(t *testing.T) {
	committed, err := os.ReadFile(docPath)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	page := string(committed)
	order := []string{
		"## Bill of materials",
		"## Headroom and the radix choice",
		"## 1. Utility, power and cooling",
		"## 3. Node: PCIe and NVLink domain",
		"## 5. Leaf tier",
		"## 6. Spine tier",
		"## 7. Overlay: VXLAN/EVPN",
		"## 8. Tenant isolation and QoS",
		"## 9. Service layers: GPUaaS, PaaS, IaaS",
		"## Tenant model",
		"## Service layers",
		"## Staging",
		"## How this sheet gets proven",
		"## Assumptions on this page",
	}
	last := -1
	for _, title := range order {
		at := strings.Index(page, title)
		if at < 0 {
			t.Fatalf("missing section %q", title)
		}
		if at < last {
			t.Fatalf("the sheet must read top to bottom: %q", title)
		}
		last = at
	}
	for _, term := range []string{
		"rail-optimised", "1:1", "ECMP", "EVPN", "VRF", "GPUaaS", "PaaS", "MIG",
		"RoCEv2", "PMTU", "witness", "busbar", "DLC",
	} {
		if !strings.Contains(page, term) {
			t.Fatalf("%s is industry vocabulary the sheet must speak", term)
		}
	}
	if !strings.Contains(page, "**assumption**") {
		t.Fatalf("the sheet must label its watts as assumptions")
	}
}

// --- the OCI frontend fabric sheet --------------------------------------------

func TestTheOCIFrontendSheetSizesTheNorthSouthPlane(t *testing.T) {
	model := ociShipped(t)
	bom := jsonx.Map(model["bom"])
	if pyfmt.ToInt(bom["rails"]) != 2 {
		t.Fatalf("the frontend plane carries the shape's frontend NICs: %v", bom["rails"])
	}
	if pyfmt.ToInt(bom["leafsets"]) != 36 || pyfmt.ToInt(bom["leaves"]) != 72 || pyfmt.ToInt(bom["spines"]) != 36 {
		t.Fatalf("leafsets/leaves/spines = %v/%v/%v", bom["leafsets"], bom["leaves"], bom["spines"])
	}
	if pyfmt.ToInt(bom["server_links"]) != 2250 || pyfmt.ToInt(bom["uplink_links"]) != 2304 {
		t.Fatalf("links = %v/%v", bom["server_links"], bom["uplink_links"])
	}
	if pyfmt.ToInt(bom["transceivers"]) != 2*(2250+2304) {
		t.Fatalf("transceivers = %v", bom["transceivers"])
	}
	if pyfmt.ToInt(jsonx.Map(model["node"])["nic_gbps"]) != 100 {
		t.Fatalf("nic_gbps = %v", jsonx.Map(model["node"])["nic_gbps"])
	}
	if !pyfmtBool(jsonx.Map(model["bisection"])["nonblocking"]) {
		t.Fatalf("the frontend plane must be non-blocking")
	}
	allChecksOK(t, model)
}

func TestTheOCIPageSaysWhatItsNumbersAre(t *testing.T) {
	page := RenderMarkdown(ociShipped(t))
	for _, want := range []string{
		"8 GPUs, 2 NICs at 100 Gb/s",
		"one rail per NIC (the request's NIC count, not one per GPU)",
		"radix 144 buys 5.1x the headroom and costs 72 x 400G per switch",
		"| 144 | 144 x 800G leaf/spine on 400G optics, 115.2 Tbps chassis class " +
			"| 72 | 16 | 32 | 16 | 10,368 | 82,944 | yes |",
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("the page must say %q", want)
		}
	}
}

func TestTheOCIPageIsTheGeneratedPage(t *testing.T) {
	committed, err := os.ReadFile(ociDocPath)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if RenderMarkdown(ociShipped(t)) != string(committed) {
		t.Fatalf("the committed OCI page is not what the code renders")
	}
}

func TestTheOCIPageAnswersTheQuestionsTheRoleAsks(t *testing.T) {
	committed, err := os.ReadFile(ociDocPath)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	page := string(committed)
	order := []string{
		"## 1. Region, availability domain and fault domain",
		"## 4. Frontend underlay: eBGP, dual stack, 1:1",
		"## 5. EVPN/VXLAN: the tenant L2/L3 contract",
		"## 6. Cloud edges: VCN, subnets, DRG hub, private endpoints",
		"## 7. Hybrid edges: FastConnect and IPsec",
		"## 8. Separation of planes: frontend vs cluster",
		"## 9. Segmentation, rulebase hygiene, guardrails",
		"## 10. Telemetry, SLIs and SLOs",
		"## 11. Automation, canaries and change control",
		"## Tenant model",
		"## Service layers",
		"## Staging",
		"## How this sheet gets proven",
	}
	last := -1
	for _, title := range order {
		at := strings.Index(page, title)
		if at < 0 {
			t.Fatalf("missing section %q", title)
		}
		if at < last {
			t.Fatalf("the sheet must read top to bottom: %q", title)
		}
		last = at
	}
	for _, term := range []string{
		"availability domain", "fault domain", "EVPN", "dual stack", "DRG",
		"FastConnect", "IPsec", "NSG", "flow log", "canary", "Terraform", "SLO",
		"hub-and-spoke", "RoCEv2",
	} {
		if !strings.Contains(page, term) {
			t.Fatalf("%s is vocabulary the frontend sheet must speak", term)
		}
	}
}

// --- helpers -------------------------------------------------------------------

func pyfmtBool(v any) bool {
	ok, _ := v.(bool)
	return ok
}

func ints(values []int) []string {
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = itoa(v)
	}
	return out
}

func itoa(v int) string {
	return strconv.Itoa(v)
}
