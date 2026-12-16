package design

import (
	"strings"
	"testing"

	"github.com/sk1nt/fade-fabric/internal/artifact"
	"github.com/sk1nt/fade-fabric/internal/jsonx"
	"github.com/sk1nt/fade-fabric/internal/pyfmt"
)

// The versioned documents: HLD and LLD derived from the SSoT, a version
// header that names the inputs, byte-stable renders, and the refusal rule
// that a sheet with no assumptions does not become a page.

const (
	overlayPath    = "../../config/overlay_expectations.json"
	nosPath        = "../../config/nos_templates.json"
	referencesPath = "../../config/references.json"
)

func loadDoc(t *testing.T, path string) map[string]any {
	t.Helper()
	raw := readFile(path)
	if raw == nil {
		t.Fatalf("missing %s", path)
	}
	doc, err := artifact.Decode(raw)
	if err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
	return jsonx.Map(doc)
}

func buildHLDAt(t *testing.T, over map[string]any) (map[string]any, SSoT) {
	t.Helper()
	request, err := Load(designPath)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	for key, value := range over {
		request[key] = value
	}
	model, err := Build(9000, request, catalogPath, gatesPath, rootDir)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	s, err := LoadSSoT(referencesPath, overlayPath, nosPath, gatesPath, referencesPath)
	if err != nil {
		t.Fatalf("ssot: %v", err)
	}
	doc, err := BuildHLD(model, s, loadDoc(t, overlayPath), loadDoc(t, gatesPath), loadDoc(t, nosPath), loadDoc(t, referencesPath))
	if err != nil {
		t.Fatalf("hld: %v", err)
	}
	return doc, s
}

// buildHLDNoRefusal is buildHLDAt without the refusal check, for the
// missing-assumption table.
func buildHLDNoRefusal(t *testing.T, over map[string]any) (map[string]any, error) {
	t.Helper()
	request, err := Load(designPath)
	if err != nil {
		return nil, err
	}
	for key, value := range over {
		request[key] = value
	}
	model, err := Build(9000, request, catalogPath, gatesPath, rootDir)
	if err != nil {
		return nil, err
	}
	s, err := LoadSSoT(referencesPath, overlayPath, nosPath, gatesPath, referencesPath)
	if err != nil {
		return nil, err
	}
	return BuildHLD(model, s, loadDoc(t, overlayPath), loadDoc(t, gatesPath), loadDoc(t, nosPath), loadDoc(t, referencesPath))
}

func buildLLDAt(t *testing.T) (map[string]any, SSoT) {
	t.Helper()
	request, err := Load(designPath)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	model, err := Build(9000, request, catalogPath, gatesPath, rootDir)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	s, err := LoadSSoT(referencesPath, overlayPath, gatesPath, referencesPath)
	if err != nil {
		t.Fatalf("ssot: %v", err)
	}
	doc, err := BuildLLD(model, s, loadDoc(t, overlayPath), loadDoc(t, gatesPath))
	if err != nil {
		t.Fatalf("lld: %v", err)
	}
	return doc, s
}

func TestHLDRendersTheTopDownFabric(t *testing.T) {
	doc, _ := buildHLDAt(t, nil)
	page := RenderHLD(doc, "")
	for _, want := range []string{
		"# 9,000-GPU GPUaaS/PaaS fabric, top to bottom - high-level design",
		"| Nodes | 1,125 |",
		"| Rails | 8 |",
		"| Leaf switches | 288 |",
		"| Spine switches | 144 |",
		"Tiers needed (`radix.ClosPlan`) | 2 |",
		"Site `train-01`",
		"anycast MAC `00:00:5e:00:01:01`",
		"| `red` | `vrf-red` |",
		"Vendor templates: ",
		"## Gate profile summary",
		"| `gpu-node` |",
		"## Assumptions on this page",
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("HLD page missing %q", want)
		}
	}
	if strings.Contains(page, "generated ") {
		t.Fatal("HLD page carried a timestamp that was not asked for")
	}
}

func TestLLDRendersPlacementSnippetsAndGates(t *testing.T) {
	doc, _ := buildLLDAt(t)
	page := RenderLLD(doc, "")
	for _, want := range []string{
		"# 9,000-GPU GPUaaS/PaaS fabric, top to bottom - low-level design",
		"## Rack 0 placement",
		"| 0 | 0 | `0000:10:00.0` | 0 | 0 | `0000:14:00.1` | 0 |",
		"### red (`vrf-red`)",
		"vxlan vni 1010",
		"anycast-gw mac 00:00:5e:00:01:01",
		"## Bench and verify plan",
		"`fab bench --bench nccl`",
		"`gpu.count`",
		"`overlay.vni_count`",
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("LLD page missing %q", want)
		}
	}
}

func TestVersionHeaderNamesSchemaRevisionAndHash(t *testing.T) {
	cases := []struct {
		name   string
		schema string
		doc    func(t *testing.T) map[string]any
	}{
		{"hld", HLDSSchema, func(t *testing.T) map[string]any { doc, _ := buildHLDAt(t, nil); return doc }},
		{"lld", LLDSSchema, func(t *testing.T) map[string]any { doc, _ := buildLLDAt(t); return doc }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := tc.doc(t)
			if pyfmt.Text(doc["schema"]) != tc.schema {
				t.Fatalf("schema = %v, want %s", doc["schema"], tc.schema)
			}
			s := jsonx.Map(doc["ssot"])
			if pyfmt.ToInt(s["revision"]) != 5 {
				t.Fatalf("ssot revision = %v, want 5", s["revision"])
			}
			if len(pyfmt.Text(s["hash"])) != 64 {
				t.Fatalf("ssot hash = %q, want a sha256 hex", pyfmt.Text(s["hash"]))
			}
			page := RenderHLD(doc, "")
			if tc.name == "lld" {
				page = RenderLLD(doc, "")
			}
			header := strings.SplitN(page, "\n", 2)[0]
			for _, want := range []string{tc.schema, "ssot rev 5", "sha256 " + pyfmt.Text(s["hash"])} {
				if !strings.Contains(header, want) {
					t.Fatalf("header %q missing %q", header, want)
				}
			}
		})
	}
}

func TestRendersAreByteStableExceptTimestamp(t *testing.T) {
	docH, _ := buildHLDAt(t, nil)
	docL, _ := buildLLDAt(t)
	cases := []struct {
		name   string
		doc    map[string]any
		render func(map[string]any, string) string
	}{
		{"hld", docH, RenderHLD},
		{"lld", docL, RenderLLD},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plain := tc.render(tc.doc, "")
			if again := tc.render(tc.doc, ""); again != plain {
				t.Fatal("re-render of identical inputs is not byte-stable")
			}
			stamped := tc.render(tc.doc, "2026-12-16T00:00:00Z")
			if stamped == plain {
				t.Fatal("timestamp did not change the page")
			}
			// Only the header line may differ.
			plainLines, stampedLines := strings.Split(plain, "\n"), strings.Split(stamped, "\n")
			if len(plainLines) != len(stampedLines) {
				t.Fatalf("line count changed with the timestamp: %d vs %d", len(plainLines), len(stampedLines))
			}
			for i := range plainLines {
				if i == 0 {
					continue
				}
				if plainLines[i] != stampedLines[i] {
					t.Fatalf("line %d changed with the timestamp", i)
				}
			}
		})
	}
}

func TestHLDRefusesAMissingAssumption(t *testing.T) {
	cases := []struct {
		key  string
		want string
	}{
		{"per_node_kw", "per_node_kw"},
		{"air_ceiling_kw_per_rack", "air_ceiling_kw_per_rack"},
		{"dlc_threshold_kw_per_rack", "dlc_threshold_kw_per_rack"},
		{"pue", "pue"},
		{"verify_with", "verify_with"},
	}
	for _, tc := range cases {
		t.Run(tc.key, func(t *testing.T) {
			over := map[string]any{}
			request, err := Load(designPath)
			if err != nil {
				t.Fatalf("load: %v", err)
			}
			asm := jsonx.Map(request["assumptions"])
			delete(asm, tc.key)
			over["assumptions"] = asm
			_, err = buildHLDNoRefusal(t, over)
			if err == nil {
				t.Fatalf("HLD accepted a sheet missing %s", tc.key)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not name %s", err.Error(), tc.want)
			}
		})
	}
}
