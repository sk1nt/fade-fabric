package references

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/sk1nt/fade-fabric/internal/artifact"
	"github.com/sk1nt/fade-fabric/internal/jsonx"
	"github.com/sk1nt/fade-fabric/internal/pyfmt"
	"testing"
)

// The reference ledger: a citation is a join, and freshness has four honest
// verdicts.

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func corpusPath(t *testing.T) string { return filepath.Join(repoRoot(t), "config", "references.json") }
func gatesPath(t *testing.T) string  { return filepath.Join(repoRoot(t), "config", "gates.json") }
func docsPath(t *testing.T) string   { return filepath.Join(repoRoot(t), "docs", "references.md") }

func entryRow(t *testing.T, over map[string]any) map[string]any {
	t.Helper()
	row := map[string]any{
		"id":           "acme-widget",
		"title":        "ACME Widget Specification",
		"publisher":    "ACME",
		"url":          "https://example.com/widget",
		"kind":         "manual",
		"claim":        "A widget needs a groove; the groove is measurable.",
		"version_seen": nil,
		"checked_on":   nil,
		"subsystems":   []any{"accelerators"},
		"keywords":     []any{"widget", "groove"},
		"internal": map[string]any{
			"probes":   []any{"probes/facts.sh"},
			"gates":    []any{"gpu.count"},
			"benches":  []any{},
			"docs":     []any{"docs/hardware-matrix.md"},
			"runbooks": []any{},
		},
	}
	for k, v := range over {
		row[k] = v
	}
	return row
}

func corpus(t *testing.T, entries []map[string]any, subsystems []string, revision any) string {
	t.Helper()
	header := map[string]any{
		"schema":     Schema,
		"subsystems": subsystems,
		"entries":    entries,
	}
	if revision != nil {
		header["revision"] = revision
	}
	b, err := json.Marshal(header)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func write(t *testing.T, dir, text string) string {
	t.Helper()
	path := filepath.Join(dir, "references.json")
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func buildModel(t *testing.T, corpusText string, dir string, gates any) map[string]any {
	t.Helper()
	entries, err := Load(write(t, dir, corpusText))
	if err != nil {
		t.Fatal(err)
	}
	if gates == nil {
		gates = map[string]any{"gates": []any{}}
	}
	rev := 1
	return Build(entries, gates, repoRoot(t), &rev)
}

func verdictOf(model map[string]any, id string) string {
	for _, row := range jsonx.List(model["checks"]) {
		check := jsonx.Map(row)
		if pyfmt.Text(check["id"]) == id {
			return pyfmt.Text(check["verdict"])
		}
	}
	return ""
}

// ---------------------------------------------------------------------------- the join

func TestTheShippedCorpusIsAJoin(t *testing.T) {
	entries, err := Load(corpusPath(t))
	if err != nil {
		t.Fatal(err)
	}
	gates := artifact.ReadOrNil(gatesPath(t))
	model := Build(entries, gates, repoRoot(t), nil)
	if len(jsonx.Texts(model["gaps"])) != 0 {
		t.Fatalf("gaps: %v", model["gaps"])
	}
	if verdictOf(model, "join.gates") != "pass" {
		t.Errorf("join.gates = %s", verdictOf(model, "join.gates"))
	}
	if verdictOf(model, "coverage.gates") != "pass" {
		t.Errorf("coverage.gates = %s", verdictOf(model, "coverage.gates"))
	}
	totals := jsonx.Map(model["totals"])
	if pyfmt.ToInt(totals["gates_cited"]) < 40 {
		t.Errorf("gates_cited = %d, want >= 40", pyfmt.ToInt(totals["gates_cited"]))
	}
	for _, row := range jsonx.List(model["entries"]) {
		entry := jsonx.Map(row)
		resolution := jsonx.Map(entry["resolution"])
		if len(jsonx.Texts(jsonx.Map(resolution["missing"]))) != 0 {
			t.Errorf("%s missing: %v", pyfmt.Text(entry["id"]), resolution["missing"])
		}
		if len(jsonx.Texts(jsonx.Map(resolution["present"])["gates"])) == 0 {
			t.Errorf("%s enforces nothing", pyfmt.Text(entry["id"]))
		}
	}
}

func TestEveryDeclaredSubsystemHasAGate(t *testing.T) {
	raw := jsonx.Map(artifact.ReadOrNil(corpusPath(t)))
	declared := map[string]bool{}
	for _, name := range jsonx.Texts(raw["subsystems"]) {
		declared[name] = true
	}
	entries, err := Load(corpusPath(t))
	if err != nil {
		t.Fatal(err)
	}
	model := Build(entries, artifact.ReadOrNil(gatesPath(t)), repoRoot(t), nil)
	coverage := jsonx.Map(model["coverage"])
	if len(coverage) != len(declared) {
		t.Fatalf("coverage %d != declared %d", len(coverage), len(declared))
	}
	for subsystem, row := range coverage {
		r := jsonx.Map(row)
		if len(jsonx.Texts(r["gates"])) == 0 {
			t.Errorf("%s is cited and judged by nothing", subsystem)
		}
		if len(jsonx.Texts(r["probes"])) == 0 && len(jsonx.Texts(r["benches"])) == 0 {
			t.Errorf("%s is cited and read by nothing", subsystem)
		}
	}
}

func TestARenamedGateBecomesAGap(t *testing.T) {
	entryRow := entryRow(t, map[string]any{"internal": map[string]any{"gates": []any{"gpu.width_used_to_be"}}})
	model := buildModel(t, corpus(t, []map[string]any{entryRow}, []string{"accelerators"}, 1), t.TempDir(),
		map[string]any{"gates": []any{map[string]any{"id": "gpu.count"}}})
	found := false
	for _, gap := range jsonx.Texts(model["gaps"]) {
		if strings.Contains(gap, "gpu.width_used_to_be") {
			found = true
		}
	}
	if !found {
		t.Fatalf("no gap for renamed gate: %v", model["gaps"])
	}
	if verdictOf(model, "join.gates") != "fail" {
		t.Errorf("join.gates = %s", verdictOf(model, "join.gates"))
	}
	if pyfmt.ToInt(jsonx.Map(model["totals"])["gaps"]) < 1 {
		t.Errorf("totals.gaps = %d", pyfmt.ToInt(jsonx.Map(model["totals"])["gaps"]))
	}
}

func TestASubsystemWithNoGateIsAGap(t *testing.T) {
	entryRow := entryRow(t, map[string]any{
		"subsystems": []any{"timing"},
		"internal":   map[string]any{"docs": []any{"docs/software-matrix.md"}},
	})
	model := buildModel(t, corpus(t, []map[string]any{entryRow}, []string{"accelerators", "timing"}, 1), t.TempDir(), nil)
	want := "timing: 1 authority describes it and no gate judges it"
	found := false
	for _, gap := range jsonx.Texts(model["gaps"]) {
		if gap == want {
			found = true
		}
	}
	if !found {
		t.Fatalf("want gap %q, got %v", want, model["gaps"])
	}
	if verdictOf(model, "coverage.gates") != "fail" {
		t.Errorf("coverage.gates = %s", verdictOf(model, "coverage.gates"))
	}
}

func TestADeletedPathBecomesAGap(t *testing.T) {
	entryRow := entryRow(t, map[string]any{"internal": map[string]any{
		"probes": []any{"probes/renamed-away.sh"},
		"gates":  []any{"gpu.count"},
	}})
	model := buildModel(t, corpus(t, []map[string]any{entryRow}, []string{"accelerators"}, 1), t.TempDir(),
		map[string]any{"gates": []any{map[string]any{"id": "gpu.count"}}})
	found := false
	for _, gap := range jsonx.Texts(model["gaps"]) {
		if strings.Contains(gap, "probes/renamed-away.sh") {
			found = true
		}
	}
	if !found {
		t.Fatalf("no gap for deleted path: %v", model["gaps"])
	}
	rows := jsonx.List(model["entries"])
	missing := jsonx.Map(jsonx.Map(jsonx.Map(rows[0])["resolution"])["missing"])
	if strings.Join(jsonx.Texts(missing["probes"]), ",") != "probes/renamed-away.sh" {
		t.Errorf("missing probes = %v", missing["probes"])
	}
}

func TestTheCorpusShowsWhichGatesNoAuthorityCites(t *testing.T) {
	entries, err := Load(corpusPath(t))
	if err != nil {
		t.Fatal(err)
	}
	model := Build(entries, artifact.ReadOrNil(gatesPath(t)), repoRoot(t), nil)
	uncited := jsonx.Texts(model["uncited_gates"])
	if len(uncited) == 0 {
		t.Fatal("expected uncited gates")
	}
	cited := map[string]bool{}
	for _, row := range jsonx.List(model["entries"]) {
		for _, gate := range jsonx.Texts(jsonx.Map(jsonx.Map(row)["internal"])["gates"]) {
			cited[gate] = true
		}
	}
	for _, name := range uncited {
		if cited[name] {
			t.Errorf("%s is both uncited and cited", name)
		}
	}
}

// ---------------------------------------------------------------------- refusals at load

func TestLoadRefusesAnEntryThatCannotBeJudged(t *testing.T) {
	cases := []struct {
		field   string
		value   any
		message string
	}{
		{"url", "http://example.com/widget", "https"},
		{"kind", "blog-post", "kind"},
		{"claim", "", "missing"},
	}
	for _, c := range cases {
		dir := t.TempDir()
		path := write(t, dir, corpus(t, []map[string]any{entryRow(t, map[string]any{c.field: c.value})}, []string{"accelerators"}, 1))
		_, err := Load(path)
		if err == nil || !strings.Contains(err.Error(), c.message) {
			t.Errorf("%s=%v: err = %v, want %q", c.field, c.value, err, c.message)
		}
	}
}

func TestLoadRefusesADuplicatedID(t *testing.T) {
	path := write(t, t.TempDir(), corpus(t, []map[string]any{
		entryRow(t, nil),
		entryRow(t, map[string]any{"url": "https://example.com/other"}),
	}, []string{"accelerators"}, 1))
	_, err := Load(path)
	if err == nil || !strings.Contains(err.Error(), "used twice") {
		t.Errorf("err = %v, want 'used twice'", err)
	}
}

func TestLoadRefusesAnUndeclaredSubsystem(t *testing.T) {
	path := write(t, t.TempDir(), corpus(t, []map[string]any{
		entryRow(t, map[string]any{"subsystems": []any{"quantum"}}),
	}, []string{"accelerators"}, 1))
	_, err := Load(path)
	if err == nil || !strings.Contains(err.Error(), "not declared") {
		t.Errorf("err = %v, want 'not declared'", err)
	}
}

func TestLoadRefusesACitationBoundToNothing(t *testing.T) {
	path := write(t, t.TempDir(), corpus(t, []map[string]any{
		entryRow(t, map[string]any{"internal": map[string]any{"docs": []any{}}}),
	}, []string{"accelerators"}, 1))
	_, err := Load(path)
	if err == nil || !strings.Contains(err.Error(), "binds no") {
		t.Errorf("err = %v, want 'binds no'", err)
	}
}

func TestLoadRefusesAnUnknownInternalBucket(t *testing.T) {
	entryRow := entryRow(t, map[string]any{"internal": map[string]any{
		"gates":      []any{"gpu.count"},
		"dashboards": []any{"https://grafana.example"},
	}})
	path := write(t, t.TempDir(), corpus(t, []map[string]any{entryRow}, []string{"accelerators"}, 1))
	_, err := Load(path)
	if err == nil || !strings.Contains(err.Error(), "dashboards") {
		t.Errorf("err = %v, want 'dashboards'", err)
	}
}

func TestLoadRefusesAForeignSchema(t *testing.T) {
	dir := t.TempDir()
	text := corpus(t, []map[string]any{entryRow(t, nil)}, []string{"accelerators"}, 1)
	doc := jsonx.Map(decodeString(text))
	doc["schema"] = "fade-fabric.references.v0"
	b, _ := json.Marshal(doc)
	_, err := Load(write(t, dir, string(b)))
	if err == nil || !strings.Contains(err.Error(), "schema") {
		t.Errorf("err = %v, want 'schema'", err)
	}
}

// ------------------------------------------------------------------- freshness verdicts

func fetcher(versions map[string]string, dead []string) Fetcher {
	return func(url string, _ int) map[string]any {
		for _, d := range dead {
			if url == d {
				return map[string]any{"ok": false, "url": url, "status": 404, "reason": "HTTP 404"}
			}
		}
		var version any
		if v, ok := versions[url]; ok {
			version = v
		}
		return map[string]any{
			"ok": true, "url": url, "status": 200, "version": version,
			"title": nil, "etag": nil, "last_modified": nil, "bytes": 32, "reason": nil,
		}
	}
}

func pinnedCorpus(t *testing.T) string {
	return corpus(t, []map[string]any{
		entryRow(t, map[string]any{"id": "a-current", "url": "https://example.com/a", "version_seen": "1.2.3"}),
		entryRow(t, map[string]any{"id": "b-stale", "url": "https://example.com/b", "version_seen": "1.0"}),
		entryRow(t, map[string]any{"id": "c-unpinned", "url": "https://example.com/c", "version_seen": nil}),
		entryRow(t, map[string]any{"id": "d-dead", "url": "https://example.com/d", "version_seen": "1.0"}),
	}, []string{"accelerators"}, 1)
}

func TestTheVerdictTable(t *testing.T) {
	cases := []struct {
		pinned   any
		observed map[string]any
		expected string
	}{
		{nil, nil, "unknown"},
		{"1.0", nil, "unknown"},
		{nil, map[string]any{"ok": true, "version": "9.9"}, "unpinned"},
		{nil, map[string]any{"ok": true, "version": nil}, "unpinned"},
		{"2.32.6", map[string]any{"ok": false, "reason": "HTTP 404"}, "unknown"},
		{"1.0", map[string]any{"ok": true, "version": nil}, "unknown"},
		{"1.2.3", map[string]any{"ok": true, "version": "1.2.3"}, "current"},
		{"RFC 7348 (May 2014)", map[string]any{"ok": true, "version": "RFC 7348"}, "current"},
		{"2.29.7", map[string]any{"ok": true, "version": "2.32.6"}, "stale"},
	}
	for _, c := range cases {
		verdict, detail := Compare(c.pinned, c.observed)
		if verdict != c.expected {
			t.Errorf("compare(%v, %v) = %s, want %s", c.pinned, c.observed, verdict, c.expected)
		}
		if detail == "" {
			t.Errorf("verdict without a reason: %s", verdict)
		}
		if !contains(Verdicts, verdict) {
			t.Errorf("verdict %s not in VERDICTS", verdict)
		}
	}
}

func TestNothingFetchedIsUnknownNeverCurrent(t *testing.T) {
	entries, err := Load(corpusPath(t))
	if err != nil {
		t.Fatal(err)
	}
	model := Build(entries, artifact.ReadOrNil(gatesPath(t)), repoRoot(t), nil)
	for _, row := range jsonx.List(model["entries"]) {
		if pyfmt.Text(jsonx.Map(row)["verdict"]) != "unknown" {
			t.Fatalf("verdict = %s", jsonx.Map(row)["verdict"])
		}
	}
	verdicts := jsonx.Map(jsonx.Map(model["totals"])["verdicts"])
	for _, v := range Verdicts {
		if pyfmt.ToInt(verdicts[v]) != 0 {
			t.Errorf("verdicts[%s] = %d", v, pyfmt.ToInt(verdicts[v]))
		}
	}
	if !strings.Contains(Summarize(model), "nothing fetched") {
		t.Errorf("summarize lacks 'nothing fetched': %s", Summarize(model))
	}
}

func TestAFetchSeparatesCurrentStaleUnpinnedAndUnknown(t *testing.T) {
	model := buildModel(t, pinnedCorpus(t), t.TempDir(), map[string]any{"gates": []any{map[string]any{"id": "gpu.count"}}})
	checked := Check(model, fetcher(
		map[string]string{
			"https://example.com/a": "1.2.3",
			"https://example.com/b": "2.0",
			"https://example.com/c": "9.9",
		},
		[]string{"https://example.com/d"},
	), 30, false)
	want := map[string]string{
		"a-current": "current", "b-stale": "stale", "c-unpinned": "unpinned", "d-dead": "unknown",
	}
	for _, row := range jsonx.List(checked["entries"]) {
		entry := jsonx.Map(row)
		if pyfmt.Text(entry["verdict"]) != want[pyfmt.Text(entry["id"])] {
			t.Errorf("%s = %s, want %s", pyfmt.Text(entry["id"]), entry["verdict"], want[pyfmt.Text(entry["id"])])
		}
	}
	verdicts := jsonx.Map(jsonx.Map(checked["totals"])["verdicts"])
	for k, v := range map[string]int{"current": 1, "stale": 1, "unknown": 1, "unpinned": 1} {
		if pyfmt.ToInt(verdicts[k]) != v {
			t.Errorf("verdicts[%s] = %d, want %d", k, pyfmt.ToInt(verdicts[k]), v)
		}
	}
	for _, row := range jsonx.List(checked["checks"]) {
		check := jsonx.Map(row)
		if pyfmt.Text(check["id"]) == "fetch.status" {
			if pyfmt.Text(check["verdict"]) != "pass" {
				t.Errorf("fetch.status = %s", check["verdict"])
			}
			if !strings.Contains(pyfmt.Text(check["detail"]), "4 source(s) fetched") {
				t.Errorf("detail = %s", check["detail"])
			}
		}
	}
}

func TestCheckNeverMutatesTheModelItWasGiven(t *testing.T) {
	model := buildModel(t, pinnedCorpus(t), t.TempDir(), map[string]any{"gates": []any{map[string]any{"id": "gpu.count"}}})
	Check(model, fetcher(map[string]string{"https://example.com/a": "1.2.3"}, nil), 30, false)
	for _, row := range jsonx.List(model["entries"]) {
		if pyfmt.Text(jsonx.Map(row)["verdict"]) != "unknown" {
			t.Fatalf("mutated: %s", jsonx.Map(row)["verdict"])
		}
	}
	verdicts := jsonx.Map(jsonx.Map(model["totals"])["verdicts"])
	for _, v := range Verdicts {
		if pyfmt.ToInt(verdicts[v]) != 0 {
			t.Errorf("mutated verdicts[%s] = %d", v, pyfmt.ToInt(verdicts[v]))
		}
	}
}

func TestOfflineReportsEverySourceUnknown(t *testing.T) {
	entries, err := Load(corpusPath(t))
	if err != nil {
		t.Fatal(err)
	}
	model := Build(entries, artifact.ReadOrNil(gatesPath(t)), repoRoot(t), nil)
	checked := Check(model, nil, 30, true)
	for _, row := range jsonx.List(checked["entries"]) {
		if pyfmt.Text(jsonx.Map(row)["verdict"]) != "unknown" {
			t.Fatalf("verdict = %s", jsonx.Map(row)["verdict"])
		}
	}
	verdicts := jsonx.Map(jsonx.Map(checked["totals"])["verdicts"])
	if pyfmt.ToInt(verdicts["current"]) != 0 {
		t.Errorf("current = %d", pyfmt.ToInt(verdicts["current"]))
	}
	if pyfmt.ToInt(verdicts["unknown"]) != pyfmt.ToInt(jsonx.Map(checked["totals"])["entries"]) {
		t.Errorf("unknown != entries")
	}
}

func TestFetchRefusesASourceThatIsNotHTTPS(t *testing.T) {
	row := Fetch("http://example.com/widget", 30)
	if truthy(row["ok"]) {
		t.Fatal("ok = true")
	}
	if !strings.Contains(pyfmt.Text(row["reason"]), "https") {
		t.Errorf("reason = %s", row["reason"])
	}
}

func TestVersionHintReadsWhatADocumentStates(t *testing.T) {
	cases := []struct {
		page     string
		expected string
		nilOk    bool
	}{
		{"<title>RFC 7348 - VXLAN</title>", "RFC 7348", false},
		{"<p>Version: 2.32.6-1</p>", "2.32.6-1", false},
		{"<p>Release 2024-11-02 of the guide</p>", "2024-11-02", false},
		{"<p>NCCL 2.29.7 documentation</p>", "2.29.7", false},
		{"<title>NVIDIA NCCL User Guide</title>", "NVIDIA NCCL User Guide", false},
		{"", "", true},
	}
	for _, c := range cases {
		got := VersionHint(c.page, nil, nil)
		if c.nilOk {
			if got != nil {
				t.Errorf("version_hint(%q) = %v, want nil", c.page, got)
			}
			continue
		}
		if got == nil || *got != c.expected {
			t.Errorf("version_hint(%q) = %v, want %q", c.page, got, c.expected)
		}
	}
}

// ------------------------------------------------------------------------------- search

func TestSearchFindsTheSubjectNotOnlyTheTitle(t *testing.T) {
	entries, err := Load(corpusPath(t))
	if err != nil {
		t.Fatal(err)
	}
	model := Build(entries, artifact.ReadOrNil(gatesPath(t)), repoRoot(t), nil)
	hits := map[string]bool{}
	for _, row := range Search(model, "vxlan") {
		hits[pyfmt.Text(row["id"])] = true
	}
	if !hits["rfc-7348-vxlan"] || !hits["rfc-8365-evpn-vxlan"] {
		t.Errorf("missing vxlan hits: %v", hits)
	}
	if hits["nvidia-doca"] {
		t.Errorf("nvidia-doca matched")
	}
}

func TestSearchMatchesEveryWordAndTheGateItEnforces(t *testing.T) {
	entries, err := Load(corpusPath(t))
	if err != nil {
		t.Fatal(err)
	}
	model := Build(entries, artifact.ReadOrNil(gatesPath(t)), repoRoot(t), nil)
	ids := map[string]bool{}
	for _, row := range Search(model, "tenant shaping") {
		ids[pyfmt.Text(row["id"])] = true
	}
	if !ids["linux-htb-shaping"] {
		t.Errorf("linux-htb-shaping missing")
	}
	gateHits := map[string]bool{}
	for _, row := range Search(model, "tenancy.egress_shape") {
		gateHits[pyfmt.Text(row["id"])] = true
	}
	if len(gateHits) != 2 || !gateHits["linux-htb-shaping"] || !gateHits["k8s-resource-quotas"] {
		t.Errorf("gate hits = %v", gateHits)
	}
	if len(Search(model, "quantum tunnelling")) != 0 {
		t.Errorf("quantum tunnelling matched")
	}
	if len(Search(model, "  ")) != len(jsonx.List(model["entries"])) {
		t.Errorf("blank term did not return everything")
	}
}

// ------------------------------------------------------------------------------- the page

func TestTheCommittedPageIsWhatTheCodeRenders(t *testing.T) {
	entries, err := Load(corpusPath(t))
	if err != nil {
		t.Fatal(err)
	}
	header, err := Meta(corpusPath(t))
	if err != nil {
		t.Fatal(err)
	}
	rev, _ := header["revision"].(int)
	model := Build(entries, artifact.ReadOrNil(gatesPath(t)), repoRoot(t), &rev)
	page, err := os.ReadFile(docsPath(t))
	if err != nil {
		t.Fatal(err)
	}
	if string(page) != RenderMarkdown(model) {
		t.Fatal("committed page is not what the code renders")
	}
	if RenderMarkdown(model) != RenderMarkdown(model) {
		t.Fatal("render is not deterministic")
	}
}

func TestThePageReportsTheVerdictWordsItMeans(t *testing.T) {
	entries, err := Load(corpusPath(t))
	if err != nil {
		t.Fatal(err)
	}
	model := Build(entries, artifact.ReadOrNil(gatesPath(t)), repoRoot(t), nil)
	page := RenderMarkdown(model)
	for subsystem := range jsonx.Map(model["coverage"]) {
		if !strings.Contains(page, "## "+subsystem) {
			t.Errorf("missing section for %s", subsystem)
		}
	}
	for _, verdict := range Verdicts {
		if !strings.Contains(page, "`"+verdict+"`") {
			t.Errorf("missing verdict word %s", verdict)
		}
	}
	if strings.Contains(page, "**current**") {
		t.Errorf("a committed page claiming `current` asserts a fetch it did not do")
	}
	if !strings.Contains(page, "None. Every authority is bound to a gate") {
		t.Errorf("missing gaps-none sentence")
	}
	if !strings.Contains(page, "## Gates with no external authority") {
		t.Errorf("missing uncited-gates section")
	}
	for _, gate := range jsonx.Texts(model["uncited_gates"]) {
		if !strings.Contains(page, "- `"+gate+"`") {
			t.Errorf("missing uncited gate %s", gate)
		}
	}
}

// ---------------------------------------------------------------------- change control

func TestTheCorpusIsUnderChangeControl(t *testing.T) {
	header, err := Meta(corpusPath(t))
	if err != nil {
		t.Fatal(err)
	}
	if pyfmt.Text(header["schema"]) != Schema {
		t.Errorf("schema = %s", header["schema"])
	}
	rev, _ := header["revision"].(int)
	if rev < 1 {
		t.Errorf("revision = %d", rev)
	}
	entries, err := Load(corpusPath(t))
	if err != nil {
		t.Fatal(err)
	}
	model := Build(entries, artifact.ReadOrNil(gatesPath(t)), repoRoot(t), &rev)
	if verdictOf(model, "corpus.revision") != "pass" {
		t.Errorf("corpus.revision = %s", verdictOf(model, "corpus.revision"))
	}
	if pyfmt.ToInt(model["revision"]) != rev {
		t.Errorf("model revision = %v", model["revision"])
	}
}

func TestACorpusWithoutARevisionIsRefused(t *testing.T) {
	path := write(t, t.TempDir(), corpus(t, []map[string]any{entryRow(t, nil)}, []string{"accelerators"}, nil))
	_, err := Load(path)
	if err == nil || !strings.Contains(err.Error(), "revision") {
		t.Errorf("err = %v, want 'revision'", err)
	}
}

func TestANonIntegerRevisionIsRefused(t *testing.T) {
	dir := t.TempDir()
	text := corpus(t, []map[string]any{entryRow(t, nil)}, []string{"accelerators"}, "one")
	_, err := Load(write(t, dir, text))
	if err == nil || !strings.Contains(err.Error(), "revision") {
		t.Errorf("err = %v, want 'revision'", err)
	}
}

func TestAPinMoveRecordsWhenAndWhy(t *testing.T) {
	entryRow := entryRow(t, map[string]any{
		"version_seen": "2.29.7",
		"history": []any{map[string]any{
			"date": "2026-11-16", "version_seen": "2.29.7",
			"note": "accepted from the fetch; 2.32.6 is not installed anywhere",
		}},
	})
	loaded, err := Load(write(t, t.TempDir(), corpus(t, []map[string]any{entryRow}, []string{"accelerators"}, 1)))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(pyfmt.Text(loaded[0].History[0]["note"]), "accepted from the fetch") {
		t.Errorf("note = %v", loaded[0].History[0]["note"])
	}
}

func TestAHistoryRecordWithoutADatedStampIsRefused(t *testing.T) {
	entryRow := entryRow(t, map[string]any{"history": []any{map[string]any{"version_seen": "2.29.7", "note": "undated"}}})
	_, err := Load(write(t, t.TempDir(), corpus(t, []map[string]any{entryRow}, []string{"accelerators"}, 1)))
	if err == nil || !strings.Contains(err.Error(), "YYYY-MM-DD") {
		t.Errorf("err = %v, want 'YYYY-MM-DD'", err)
	}
}

func TestAHistoryRecordWithAStrayKeyIsRefused(t *testing.T) {
	entryRow := entryRow(t, map[string]any{"history": []any{map[string]any{"date": "2026-11-16", "author": "maintainer"}}})
	_, err := Load(write(t, t.TempDir(), corpus(t, []map[string]any{entryRow}, []string{"accelerators"}, 1)))
	if err == nil || !strings.Contains(err.Error(), "author") {
		t.Errorf("err = %v, want 'author'", err)
	}
}

func TestEveryPinnedAuthorityCarriesAHistory(t *testing.T) {
	loaded, err := Load(corpusPath(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range loaded {
		if truthy(entry.VersionSeen) {
			if len(entry.History) == 0 {
				t.Errorf("%s is pinned with no history", entry.ID)
			}
			for _, row := range entry.History {
				if pyfmt.Text(row["date"]) == "" || pyfmt.Text(row["note"]) == "" {
					t.Errorf("%s history row missing date or note", entry.ID)
				}
			}
		}
	}
}

func TestThePageShowsTheRevisionAndThePinHistory(t *testing.T) {
	header, err := Meta(corpusPath(t))
	if err != nil {
		t.Fatal(err)
	}
	rev, _ := header["revision"].(int)
	entries, err := Load(corpusPath(t))
	if err != nil {
		t.Fatal(err)
	}
	model := Build(entries, artifact.ReadOrNil(gatesPath(t)), repoRoot(t), &rev)
	page := RenderMarkdown(model)
	if !strings.Contains(page, "## Corpus revision and change log") {
		t.Errorf("missing change-log section")
	}
	if !strings.Contains(page, "revision "+strconv.Itoa(rev)+"**") {
		t.Errorf("missing revision number")
	}
	if !strings.Contains(page, "CHANGELOG.md") {
		t.Errorf("missing CHANGELOG mention")
	}
	for _, entry := range entries {
		for _, row := range entry.History {
			if !strings.Contains(page, pyfmt.Text(row["date"])) {
				t.Errorf("missing history date %s", row["date"])
			}
		}
	}
}

func TestAVersionIsReadFromTheTitleNotFromACitation(t *testing.T) {
	page := "<p>See RFC 5741 for the status of this work.</p><title>RFC 7348 - VXLAN</title>"
	title := "RFC 7348 - VXLAN"
	if got := VersionHint(page, &title, nil); got == nil || *got != "RFC 7348" {
		t.Errorf("with title = %v", got)
	}
	if got := VersionHint(page, nil, nil); got == nil || *got != "RFC 7348" {
		t.Errorf("from title element = %v", got)
	}
	if got := VersionHint("<p>See RFC 5741 for status.</p>", nil, nil); got == nil || *got != "RFC 5741" {
		t.Errorf("from body = %v", got)
	}
}

func TestTheCanonicalLocatorNamesAnRFCThatShowsNoTitle(t *testing.T) {
	page := "<p>This document references RFC 5741 and RFC 2026.</p>"
	url := "https://www.rfc-editor.org/rfc/rfc7348.html"
	if got := VersionHint(page, nil, &url); got == nil || *got != "RFC 7348" {
		t.Errorf("locator = %v", got)
	}
	verdict, _ := Compare("RFC 7348 (May 2014)", map[string]any{"ok": true, "version": "RFC 7348"})
	if verdict != "current" {
		t.Errorf("verdict = %s", verdict)
	}
}

func decodeString(text string) any {
	v, err := artifact.Decode([]byte(text))
	if err != nil {
		panic(err)
	}
	return v
}
