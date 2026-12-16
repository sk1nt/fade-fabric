// Package equipment is the equipment census of a cloud frontend fabric, and
// what public record backs each row. `fab references` answers "what does the
// public record say"; `fab practices` answers "what must we do"; `fab design`
// answers "what do we build". This answers the question asked in the room
// after those: "with what, exactly, and how do we know?"
//
// Every row is one piece of the environment — a switch role, a GPU shape's NIC
// split, a customer-edge box, a control plane, a network plane, a UALoE
// scale-up tray — and carries a confidence (`stated` when the publisher states
// it, `inferred` when this repo derived it) and one or more source ids in
// `config/references.json`, so a row cannot outlive the citation that
// justifies it. The joins are the point: a switch row naming a vendor with no
// capture recipe collects nothing, a plane naming a renamed gate commissions a
// site against a threshold that no longer exists, an improvement proposing a
// metric no probe supplies is a wish, and one colliding with a gate id is an
// alias for a number that means something else.
//
// Pure: Build/Search/Describe/Summarize/RenderMarkdown are functions of data,
// with no network, no transport and no writes.
package equipment

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/sk1nt/fade-fabric/internal/artifact"
	"github.com/sk1nt/fade-fabric/internal/pyfmt"
	"github.com/sk1nt/fade-fabric/internal/references"
	"github.com/sk1nt/fade-fabric/internal/spec"
)

// Schema is the census file's schema string.
const Schema = "fade-fabric.equipment.v1"

// Confidence is the pair a row must choose: a row is `stated` when the
// publisher states it, `inferred` when this repo derived it.
var Confidence = []string{"stated", "inferred"}

// Families are the families the census is allowed to carry, in the order the
// page prints them. `uael` is the UALoE scale-up switching of a Helios
// rack: the internal fabric the 18 CPU nodes with 4 GPUs each communicate over.
var Families = []string{"switches", "gpu_skus", "cpe", "controllers", "planes", "uael"}

// Fabrics are the fabrics a GPU shape's cluster NICs attach to.
var Fabrics = []string{"roce", "infiniband", "ethernet", "none"}

// Required is the family each row must name for its own row shape to mean
// anything.
var Required = map[string][]string{
	"switches":    {"role", "model", "speed"},
	"gpu_skus":    {"shape", "gpu", "gpus", "fabric"},
	"cpe":         {"vendor", "model", "os"},
	"controllers": {"kind", "role", "protocol"},
	"planes":      {"name", "function", "gates"},
	"uael":        {"role", "model", "speed"},
}

const (
	// MinRows: a census with fewer rows than this is a list of favourites.
	MinRows = 20
	// MinStated: a census with fewer `stated` rows than this is a guess with
	// citations.
	MinStated = 4
)

// commonKeys are the keys a row carries as data; everything else is fields.
var commonKeys = map[string]bool{
	"id": true, "family": true, "role": true, "model": true,
	"confidence": true, "source": true, "statement": true,
}

// Row is one census row: a thing in the environment, and the record behind it.
type Row struct {
	ID         string
	Family     string
	Role       string
	Model      string
	Confidence string
	Source     []string
	Statement  string
	Fields     map[string]any
}

// AsDict is the row as the model carries it.
func (r *Row) AsDict() map[string]any {
	return map[string]any{
		"id": r.ID, "family": r.Family, "role": r.Role, "model": r.Model,
		"confidence": r.Confidence, "source": anySlice(r.Source),
		"statement": r.Statement, "fields": r.Fields,
	}
}

// Improvement is one gap in this repo's own instrumentation, with the public
// evidence behind it.
type Improvement struct {
	ID        string
	Area      string
	Statement string
	Authority string
	Gate      string
	NewMetric string
	Files     []string
	Effect    string
}

// AsDict is the improvement as the model carries it.
func (i *Improvement) AsDict() map[string]any {
	return map[string]any{
		"id": i.ID, "area": i.Area, "statement": i.Statement,
		"authority": i.Authority, "gate": i.Gate, "new_metric": i.NewMetric,
		"files": anySlice(i.Files), "effect": i.Effect,
	}
}

// Census is the census file: header, rows, improvements and the metrics it
// declares.
type Census struct {
	Revision        int
	Families        []string
	Areas           []string
	DeclaredMetrics []string
	Rows            []*Row
	Improvements    []*Improvement
}

// Meta is the header of the census: schema, revision, declared families, areas
// and metrics.
func Meta(path string) (map[string]any, error) {
	raw, err := readFile(path)
	if err != nil {
		return nil, err
	}
	doc := anyMap(decode(raw, path))
	schema := doc["schema"]
	if pyfmt.PyStr(schema) != Schema {
		return nil, &spec.Error{Msg: fmt.Sprintf("%s: schema %s is not %s", path, pyfmt.PyRepr(schema), pyfmt.PyRepr(Schema))}
	}
	families, ok := doc["families"].([]any)
	if !ok || len(families) == 0 {
		return nil, &spec.Error{Msg: fmt.Sprintf("%s: no declared families", path)}
	}
	known := map[string]bool{}
	for _, name := range Families {
		known[name] = true
	}
	var unknown []string
	seen := map[string]bool{}
	for _, name := range families {
		if !known[pyfmt.PyStr(name)] && !seen[pyfmt.PyStr(name)] {
			seen[pyfmt.PyStr(name)] = true
			unknown = append(unknown, pyfmt.PyStr(name))
		}
	}
	sort.Strings(unknown)
	if len(unknown) > 0 {
		return nil, &spec.Error{Msg: fmt.Sprintf("%s: families %s are not one of %s",
			path, strings.Join(unknown, ", "), strings.Join(Families, ", "))}
	}
	areas := stringList(doc["areas"])
	if len(areas) == 0 {
		return nil, &spec.Error{Msg: fmt.Sprintf("%s: no declared areas: an improvement must land in one", path)}
	}
	metrics := stringList(doc["declared_metrics"])
	for _, key := range metrics {
		if !strings.Contains(key, ".") {
			return nil, &spec.Error{Msg: fmt.Sprintf("%s: declared metric %s is not a namespace.key", path, pyfmt.PyRepr(key))}
		}
	}
	return map[string]any{
		"schema": schema, "revision": doc["revision"],
		"families": stringList(families), "areas": areas,
		"declared_metrics": metrics,
	}, nil
}

// Load reads the census; refuse it when a row would be an unattributed claim.
func Load(path string) (*Census, error) {
	header, err := Meta(path)
	if err != nil {
		return nil, err
	}
	raw, err := readFile(path)
	if err != nil {
		return nil, err
	}
	doc := anyMap(decode(raw, path))
	var rows []*Row
	for _, family := range stringList(header["families"]) {
		entries, ok := doc[family].([]any)
		if !ok || len(entries) == 0 {
			return nil, &spec.Error{Msg: fmt.Sprintf("%s: family %q is declared and carries no rows", path, family)}
		}
		for _, entry := range entries {
			row, err := rowOf(anyMap(entry), family, path)
			if err != nil {
				return nil, err
			}
			rows = append(rows, row)
		}
	}
	improvements, ok := doc["improvements"].([]any)
	if !ok || len(improvements) == 0 {
		return nil, &spec.Error{Msg: fmt.Sprintf("%s: no improvements: a census that changes nothing is a photo", path)}
	}
	rowsSeen := map[string]bool{}
	for _, row := range rows {
		if rowsSeen[row.ID] {
			return nil, &spec.Error{Msg: fmt.Sprintf("%s: row id %q is used twice", path, row.ID)}
		}
		rowsSeen[row.ID] = true
	}
	seen := map[string]bool{}
	for id := range rowsSeen {
		seen[id] = true
	}
	var entries []*Improvement
	for _, entry := range improvements {
		item, err := improvementOf(anyMap(entry), stringList(header["areas"]), path)
		if err != nil {
			return nil, err
		}
		if seen[item.ID] {
			return nil, &spec.Error{Msg: fmt.Sprintf("%s: improvement id %q is used twice", path, item.ID)}
		}
		seen[item.ID] = true
		entries = append(entries, item)
	}
	declared := stringList(header["declared_metrics"])
	dupe := map[string]bool{}
	for _, key := range declared {
		if dupe[key] {
			return nil, &spec.Error{Msg: fmt.Sprintf("%s: a declared metric is listed twice", path)}
		}
		dupe[key] = true
	}
	return &Census{
		Revision:        pyfmt.ToInt(header["revision"]),
		Families:        stringList(header["families"]),
		Areas:           stringList(header["areas"]),
		DeclaredMetrics: declared,
		Rows:            rows,
		Improvements:    entries,
	}, nil
}

// rowOf is one census row as data, with every way it can be wrong raised.
func rowOf(raw map[string]any, family, path string) (*Row, error) {
	where := orStr(raw["id"], "?")
	for _, key := range []string{"id", "statement", "confidence", "source"} {
		if !truthy(raw[key]) {
			return nil, &spec.Error{Msg: fmt.Sprintf("row %q: missing %q", where, key)}
		}
	}
	confidence := pyfmt.PyStr(raw["confidence"])
	if !contains(Confidence, confidence) {
		return nil, &spec.Error{Msg: fmt.Sprintf(
			"row %q: confidence %q is not one of %s - a row that does not say how it is known is a claim, not a census",
			where, confidence, strings.Join(Confidence, ", "))}
	}
	source := stringList(raw["source"])
	if len(source) == 0 {
		return nil, &spec.Error{Msg: fmt.Sprintf("row %q: cites no authority id in config/references.json", where)}
	}
	for _, key := range Required[family] {
		v := raw[key]
		empty := v == nil || v == ""
		if list, ok := v.([]any); ok && len(list) == 0 {
			empty = true
		}
		if empty {
			return nil, &spec.Error{Msg: fmt.Sprintf("row %q: a %s row must carry %s", where, family, pyfmt.PyRepr(key))}
		}
	}
	if family == "gpu_skus" {
		fabric := pyfmt.PyStr(raw["fabric"])
		if !contains(Fabrics, fabric) {
			return nil, &spec.Error{Msg: fmt.Sprintf("row %q: fabric %q is not one of %s",
				where, fabric, strings.Join(Fabrics, ", "))}
		}
		n, ok := intOf(raw["gpus"])
		if !pyfmt.IsInt(raw["gpus"]) || !ok || n <= 0 {
			return nil, &spec.Error{Msg: fmt.Sprintf("row %q: gpus must be a positive integer", where)}
		}
	}
	if family == "planes" {
		gates, ok := raw["gates"].([]any)
		if !ok || len(gates) == 0 {
			return nil, &spec.Error{Msg: fmt.Sprintf(
				"row %q: a plane must name the gates that can fail it, or it is not an operable object", where)}
		}
	}
	fields := map[string]any{}
	for key, value := range raw {
		if !commonKeys[key] {
			fields[key] = value
		}
	}
	role := firstTruthy(raw, "role", "name", "kind", "shape")
	model := firstTruthy(raw, "model", "gpu", "name", "kind")
	return &Row{
		ID: pyfmt.PyStr(raw["id"]), Family: family, Role: role, Model: model,
		Confidence: confidence, Source: source, Statement: pyfmt.PyStr(raw["statement"]),
		Fields: fields,
	}, nil
}

// improvementOf is one self-improvement row: the evidence, the joinable
// target, the files.
func improvementOf(raw map[string]any, areas []string, path string) (*Improvement, error) {
	where := orStr(raw["id"], "?")
	for _, key := range []string{"id", "area", "statement", "authority", "files", "effect"} {
		if !truthy(raw[key]) {
			return nil, &spec.Error{Msg: fmt.Sprintf("improvement %q: missing %q", where, key)}
		}
	}
	area := pyfmt.PyStr(raw["area"])
	if !contains(areas, area) {
		sorted := append([]string(nil), areas...)
		sort.Strings(sorted)
		return nil, &spec.Error{Msg: fmt.Sprintf("improvement %q: area %q is not declared in \"areas\" (%s)",
			where, area, strings.Join(sorted, ", "))}
	}
	gate := orStr(raw["gate"], "")
	newMetric := orStr(raw["new_metric"], "")
	if gate == "" && newMetric == "" {
		return nil, &spec.Error{Msg: fmt.Sprintf(
			"improvement %q: names neither a gate nor a new metric, so nothing this repo does can change because of it", where)}
	}
	files := stringList(raw["files"])
	if len(files) == 0 {
		return nil, &spec.Error{Msg: fmt.Sprintf("improvement %q: names no file to change", where)}
	}
	return &Improvement{
		ID: where, Area: area, Statement: pyfmt.PyStr(raw["statement"]),
		Authority: pyfmt.PyStr(raw["authority"]), Gate: gate, NewMetric: newMetric,
		Files: files, Effect: pyfmt.PyStr(raw["effect"]),
	}, nil
}

// Build joins the census to the corpus, the gate file, the capture recipes and
// the tree. The second result is the family order the page prints in: the
// declared order, which a Go map would otherwise lose.
func Build(c *Census, referencesPath, gatesPath, vendorsPath, root string) (map[string]any, []string, error) {
	base := root
	authorities, err := authoritiesOf(referencesPath)
	if err != nil {
		return nil, nil, err
	}
	gates, err := gateIDs(gatesPath)
	if err != nil {
		return nil, nil, err
	}
	templates, err := templateVendors(vendorsPath)
	if err != nil {
		return nil, nil, err
	}
	var rows []map[string]any
	var gaps []map[string]any
	for _, row := range c.Rows {
		var cited []string
		for _, name := range row.Source {
			if _, ok := authorities[name]; ok {
				cited = append(cited, name)
			} else {
				gaps = append(gaps, map[string]any{
					"id": row.ID, "family": row.Family, "kind": "source",
					"reason": fmt.Sprintf("authority %q is not in the reference corpus, so this row has no public record behind it", name),
				})
			}
		}
		resolved := map[string]any{"source": anySlice(cited), "missing": []any{}}
		collectable := true
		if v, ok := row.Fields["collectable"]; ok {
			collectable = v != false
		}
		// a switch is collected by its NOS vendor; a CPE by the recipe its
		// family maps to
		vendorKey := "template"
		if row.Family == "switches" {
			vendorKey = "vendor"
		}
		named := orStr(row.Fields[vendorKey], "")
		if collectable && named != "" {
			if templates[named] {
				resolved["vendor"] = []any{named}
			} else {
				resolved["vendor"] = []any{}
				miss(resolved, "vendor:"+named)
				gaps = append(gaps, map[string]any{
					"id": row.ID, "family": row.Family, "kind": "vendor",
					"reason": fmt.Sprintf("no capture recipe for %q in %s, so this box is in the design and in no collected artifact", named, vendorsPath),
				})
			}
		} else if row.Family == "cpe" && named == "" {
			resolved["vendor"] = []any{}
		}
		gatesNamed := stringList(row.Fields["gates"])
		var resolvedGates []string
		for _, name := range gatesNamed {
			if gates[name] {
				resolvedGates = append(resolvedGates, name)
			} else {
				miss(resolved, "gate:"+name)
				gaps = append(gaps, map[string]any{
					"id": row.ID, "family": row.Family, "kind": "gate",
					"reason": fmt.Sprintf("gate %q no longer exists, so this row commissions against a threshold that is gone", name),
				})
			}
		}
		resolved["gates"] = anySlice(resolvedGates)
		data := row.AsDict()
		data["resolution"] = resolved
		titles := map[string]any{}
		for _, name := range cited {
			titles[name] = authorities[name]["title"]
		}
		data["authority_titles"] = titles
		rows = append(rows, data)
	}
	var improvements []map[string]any
	for _, item := range c.Improvements {
		resolved := map[string]any{
			"authority":  []any{},
			"gate":       []any{},
			"new_metric": []any{},
			"files":      []any{},
			"missing":    []any{},
		}
		if _, ok := authorities[item.Authority]; ok {
			resolved["authority"] = []any{item.Authority}
		} else {
			miss(resolved, "authority:"+item.Authority)
			gaps = append(gaps, map[string]any{
				"id": item.ID, "family": "improvements", "kind": "source",
				"reason": fmt.Sprintf("authority %q is not in the reference corpus", item.Authority),
			})
		}
		if item.Gate != "" && gates[item.Gate] {
			resolved["gate"] = []any{item.Gate}
		} else if item.Gate != "" {
			miss(resolved, "gate:"+item.Gate)
			gaps = append(gaps, map[string]any{
				"id": item.ID, "family": "improvements", "kind": "gate",
				"reason": fmt.Sprintf("gate %q no longer exists, so this improvement targets a threshold that is gone", item.Gate),
			})
		}
		if item.NewMetric != "" {
			if !contains(c.DeclaredMetrics, item.NewMetric) {
				miss(resolved, "metric:"+item.NewMetric)
				gaps = append(gaps, map[string]any{
					"id": item.ID, "family": "improvements", "kind": "metric",
					"reason": fmt.Sprintf("metric %q is not in the census's \"declared_metrics\", so no probe is expected to supply it", item.NewMetric),
				})
			} else if gates[item.NewMetric] {
				miss(resolved, "metric:"+item.NewMetric)
				gaps = append(gaps, map[string]any{
					"id": item.ID, "family": "improvements", "kind": "metric",
					"reason": fmt.Sprintf("%s is already a gate id: a proposal that reuses it is an alias for a number that means something else", item.NewMetric),
				})
			} else {
				resolved["new_metric"] = []any{item.NewMetric}
			}
		}
		var files []string
		for _, name := range item.Files {
			if fileExists(filepath.Join(base, name)) {
				files = append(files, name)
			} else {
				miss(resolved, "file:"+name)
				gaps = append(gaps, map[string]any{
					"id": item.ID, "family": "improvements", "kind": "file",
					"reason": fmt.Sprintf("%s does not exist, so this improvement has no file to change", name),
				})
			}
		}
		resolved["files"] = anySlice(files)
		data := item.AsDict()
		data["resolution"] = resolved
		data["authority_title"] = authorities[item.Authority]["title"]
		actionable := (len(anyList(resolved["gate"])) > 0 || len(anyList(resolved["new_metric"])) > 0) && len(files) > 0
		data["actionable"] = actionable
		improvements = append(improvements, data)
		if !actionable {
			gaps = append(gaps, map[string]any{
				"id": item.ID, "family": "improvements", "kind": "none",
				"reason": "no existing gate and no declared metric, with a file to change: this improvement cannot be landed",
			})
		}
	}
	families := familiesOf(rows, c.Families)
	checks := checksOf(c, rows, improvements, families, templates, gaps)
	order := append([]string(nil), c.Families...)
	famOut := map[string]any{}
	for name, view := range families {
		famOut[name] = view
	}
	return map[string]any{
		"schema": Schema, "revision": c.Revision, "families": famOut,
		"rows": anySlice(rows), "improvements": anySlice(improvements),
		"declared_metrics": anySlice(c.DeclaredMetrics), "areas": anySlice(c.Areas),
		"gaps": anySlice(gaps), "checks": anySlice(checks),
		"totals": totalsOf(c, rows, improvements, families, gaps, checks, order),
	}, order, nil
}

// authoritiesOf is the reference corpus, keyed by id — the join key for every
// census row.
func authoritiesOf(path string) (map[string]map[string]any, error) {
	entries, err := references.Load(path)
	if err != nil {
		return nil, err
	}
	out := map[string]map[string]any{}
	for _, ref := range entries {
		out[ref.ID] = ref.AsDict()
	}
	return out, nil
}

// gateIDs is the set of gate ids the gate file defines.
func gateIDs(path string) (map[string]bool, error) {
	raw, err := readFile(path)
	if err != nil {
		return nil, err
	}
	doc := anyMap(decode(raw, path))
	rows, ok := doc["gates"].([]any)
	if !ok {
		return nil, &spec.Error{Msg: fmt.Sprintf("%s: no gates", path)}
	}
	out := map[string]bool{}
	for _, row := range rows {
		if id := pyfmt.PyStr(anyMap(row)["id"]); id != "" {
			out[id] = true
		}
	}
	return out, nil
}

// templateVendors is the vendor keys that have a capture recipe, so a census
// row can be collected.
func templateVendors(path string) (map[string]bool, error) {
	raw, err := readFile(path)
	if err != nil {
		return nil, err
	}
	doc := anyMap(decode(raw, path))
	vendors, ok := doc["vendors"].(map[string]any)
	if !ok || len(vendors) == 0 {
		return nil, &spec.Error{Msg: fmt.Sprintf("%s: no vendors", path)}
	}
	out := map[string]bool{}
	for key := range vendors {
		out[key] = true
	}
	return out, nil
}

// familiesOf groups the resolved rows per declared family, in declared order.
func familiesOf(rows []map[string]any, declared []string) map[string]map[string]any {
	out := map[string]map[string]any{}
	for _, name := range declared {
		out[name] = map[string]any{"rows": []any{}, "sources": []any{}, "gates": []any{}, "vendors": []any{}}
	}
	for _, row := range rows {
		family := pyfmt.PyStr(row["family"])
		view, ok := out[family]
		if !ok {
			view = map[string]any{"rows": []any{}, "sources": []any{}, "gates": []any{}, "vendors": []any{}}
			out[family] = view
		}
		view["rows"] = append(anyList(view["rows"]), row["id"])
		resolution := anyMap(row["resolution"])
		for _, name := range anyList(resolution["source"]) {
			if !containsStr(anyList(view["sources"]), pyfmt.PyStr(name)) {
				view["sources"] = append(anyList(view["sources"]), name)
			}
		}
		for _, name := range anyList(resolution["gates"]) {
			if !containsStr(anyList(view["gates"]), pyfmt.PyStr(name)) {
				view["gates"] = append(anyList(view["gates"]), name)
			}
		}
		vendor := orStr(anyMap(row["fields"])["vendor"], "")
		if vendor != "" && !containsStr(anyList(view["vendors"]), vendor) {
			view["vendors"] = append(anyList(view["vendors"]), vendor)
		}
	}
	return out
}

// checksOf is the census's own integrity claims; every one that fails is a
// `checks failed` line.
func checksOf(c *Census, rows, improvements []map[string]any, families map[string]map[string]any, templates map[string]bool, gaps []map[string]any) []map[string]any {
	var empty []string
	for _, name := range sortedKeys(families) {
		if len(anyList(families[name]["rows"])) == 0 {
			empty = append(empty, name)
		}
	}
	stated := 0
	for _, row := range rows {
		if row["confidence"] == "stated" {
			stated++
		}
	}
	sources := map[string]bool{}
	gatesNamed := map[string]bool{}
	var shapes []string
	for _, row := range rows {
		resolution := anyMap(row["resolution"])
		for _, name := range anyList(resolution["source"]) {
			sources[pyfmt.PyStr(name)] = true
		}
		for _, name := range anyList(resolution["gates"]) {
			gatesNamed[pyfmt.PyStr(name)] = true
		}
		if row["family"] == "gpu_skus" {
			fabric := anyMap(row["fields"])["fabric"]
			hasPage := false
			for _, name := range anyList(resolution["source"]) {
				if strings.HasPrefix(pyfmt.PyStr(name), "oci-gpu-quickstart") {
					hasPage = true
				}
			}
			if (fabric == nil || fabric != "none") && !hasPage {
				shapes = append(shapes, pyfmt.PyStr(row["id"]))
			}
		}
	}
	var landed []string
	for _, item := range improvements {
		if item["actionable"] != true {
			landed = append(landed, pyfmt.PyStr(item["id"]))
		}
	}
	kinds := kindsOf(gaps)
	var cpeRows []map[string]any
	for _, row := range rows {
		if row["family"] == "cpe" {
			cpeRows = append(cpeRows, row)
		}
	}
	cpeRecipes := 0
	for _, row := range cpeRows {
		if len(anyList(anyMap(row["resolution"])["vendor"])) > 0 {
			cpeRecipes++
		}
	}
	check := func(id string, ok bool, detail string) map[string]any {
		return map[string]any{"id": id, "ok": ok, "detail": detail}
	}
	return []map[string]any{
		check("census.size", len(rows) >= MinRows,
			fmt.Sprintf("%d rows over %d families (floor %d)", len(rows), len(families), MinRows)),
		check("census.families", len(empty) == 0,
			fmt.Sprintf("%d declared families carry rows", len(families))+opt(empty != nil, "; empty: "+strings.Join(empty, ", "))),
		check("join.sources", len(kinds["source"]) == 0,
			fmt.Sprintf("%d authority ids resolve in the corpus", len(sources))+opt(len(kinds["source"]) > 0, fmt.Sprintf("; %d rows dangling", len(kinds["source"])))),
		check("join.vendors", len(kinds["vendor"]) == 0,
			fmt.Sprintf("%d capture recipes in config/nos_templates.json", len(templates))+
				opt(len(kinds["vendor"]) > 0, "; rows with no recipe: "+strings.Join(sortedSet(kinds["vendor"]), ", "))),
		check("coverage.cpe_recipes", len(cpeRows) > 0 && cpeRecipes >= 1,
			fmt.Sprintf("%d of %d verified CPE families have a capture recipe in config/nos_templates.json", cpeRecipes, len(cpeRows))),
		check("join.gates", len(kinds["gate"]) == 0,
			fmt.Sprintf("%d gates named by planes and improvements resolve", len(gatesNamed))+
				opt(len(kinds["gate"]) > 0, "; dangling: "+strings.Join(sortedSet(kinds["gate"]), ", "))),
		check("join.paths", len(kinds["file"]) == 0,
			"every file an improvement names exists"+opt(len(kinds["file"]) > 0, "; missing: "+strings.Join(sortedSet(kinds["file"]), ", "))),
		check("provenance.confidence", stated >= MinStated,
			fmt.Sprintf("%d rows stated by the publisher, %d inferred by us (floor %d)", stated, len(rows)-stated, MinStated)),
		check("provenance.shape_pages", len(shapes) == 0,
			"every GPU shape with a cluster fabric cites its published shape page"+opt(len(shapes) > 0, "; without one: "+strings.Join(shapes, ", "))),
		check("metrics.declared", len(kinds["metric"]) == 0,
			fmt.Sprintf("%d metrics declared, none colliding with a gate id", len(c.DeclaredMetrics))+
				opt(len(kinds["metric"]) > 0, "; problems: "+strings.Join(sortedSet(kinds["metric"]), ", "))),
		check("improvements.actionable", len(landed) == 0,
			fmt.Sprintf("%d improvements land on a gate or a declared metric with a file to change", len(improvements))+
				opt(len(landed) > 0, "; unlandable: "+strings.Join(landed, ", "))),
		check("census.coverage", len(sources) >= 10,
			fmt.Sprintf("%d of the corpus's authorities carry census rows", len(sources))),
	}
}

// kindsOf groups the gaps by kind, in the order the checks read them.
func kindsOf(gaps []map[string]any) map[string][]string {
	out := map[string][]string{}
	for _, kind := range []string{"source", "vendor", "gate", "file", "metric", "none"} {
		out[kind] = []string{}
	}
	for _, gap := range gaps {
		kind := pyfmt.PyStr(gap["kind"])
		if _, ok := out[kind]; !ok {
			out[kind] = []string{}
		}
		out[kind] = append(out[kind], pyfmt.PyStr(gap["id"]))
	}
	return out
}

// totalsOf is the census's arithmetic: rows, families, confidences, joins and
// the claims that failed.
func totalsOf(c *Census, rows, improvements []map[string]any, families map[string]map[string]any, gaps []map[string]any, checks []map[string]any, order []string) map[string]any {
	var failed []string
	for _, check := range checks {
		if check["ok"] != true {
			failed = append(failed, pyfmt.PyStr(check["id"]))
		}
	}
	byFamily := map[string]any{}
	for _, name := range order {
		byFamily[name] = len(anyList(families[name]["rows"]))
	}
	byConfidence := map[string]any{}
	for _, name := range Confidence {
		n := 0
		for _, row := range rows {
			if row["confidence"] == name {
				n++
			}
		}
		byConfidence[name] = n
	}
	sources := map[string]bool{}
	gates := map[string]bool{}
	for _, row := range rows {
		resolution := anyMap(row["resolution"])
		for _, name := range anyList(resolution["source"]) {
			sources[pyfmt.PyStr(name)] = true
		}
		for _, name := range anyList(resolution["gates"]) {
			gates[pyfmt.PyStr(name)] = true
		}
	}
	newMetrics := 0
	for _, item := range improvements {
		if len(anyList(anyMap(item["resolution"])["new_metric"])) > 0 {
			newMetrics++
		}
	}
	return map[string]any{
		"rows": len(rows), "families": len(families),
		"by_family": byFamily, "by_confidence": byConfidence,
		"improvements": len(improvements), "new_metrics": newMetrics,
		"declared_metrics": len(c.DeclaredMetrics),
		"sources_cited":    len(sources), "gates_cited": len(gates),
		"gaps": len(gaps), "checks_failed": len(failed),
		"failed_ids": anySlice(failed),
	}
}

// Search is rows and improvements matching a subject, a model name, a vendor,
// a gate, a source.
func Search(model map[string]any, term string) []map[string]any {
	needle := strings.ToLower(term)
	var hits []map[string]any
	for _, row := range anyList(model["rows"]) {
		rowMap := anyMap(row)
		hay := strings.ToLower(strings.Join(append([]string{
			pyfmt.PyStr(rowMap["id"]), pyfmt.PyStr(rowMap["family"]), pyfmt.PyStr(rowMap["role"]),
			pyfmt.PyStr(rowMap["model"]), pyfmt.PyStr(rowMap["statement"]),
		}, stringList(rowMap["source"])...), " "))
		if strings.Contains(hay, needle) {
			hits = append(hits, rowMap)
		}
	}
	for _, item := range anyList(model["improvements"]) {
		itemMap := anyMap(item)
		hay := strings.ToLower(strings.Join([]string{
			pyfmt.PyStr(itemMap["id"]), pyfmt.PyStr(itemMap["area"]), pyfmt.PyStr(itemMap["statement"]),
			pyfmt.PyStr(itemMap["authority"]), pyfmt.PyStr(itemMap["effect"]),
		}, " "))
		if strings.Contains(hay, needle) {
			hits = append(hits, itemMap)
		}
	}
	return hits
}

// Summarize is one line: the census totals and the number of its own claims
// that failed.
func Summarize(model map[string]any, order []string) string {
	totals := anyMap(model["totals"])
	byFamily := anyMap(totals["by_family"])
	var parts []string
	for _, name := range order {
		parts = append(parts, fmt.Sprintf("%s %d", name, pyfmt.ToInt(byFamily[name])))
	}
	byConfidence := anyMap(totals["by_confidence"])
	line := fmt.Sprintf(
		"census revision %d: %d rows over %d families (%s); %d stated, %d inferred; %d authorities, %d gates; %d improvements (%d need a new census key, %d keys declared); %d gap(s)",
		pyfmt.ToInt(model["revision"]), pyfmt.ToInt(totals["rows"]), pyfmt.ToInt(totals["families"]),
		strings.Join(parts, ", "),
		pyfmt.ToInt(byConfidence["stated"]), pyfmt.ToInt(byConfidence["inferred"]),
		pyfmt.ToInt(totals["sources_cited"]), pyfmt.ToInt(totals["gates_cited"]),
		pyfmt.ToInt(totals["improvements"]), pyfmt.ToInt(totals["new_metrics"]), pyfmt.ToInt(totals["declared_metrics"]),
		pyfmt.ToInt(totals["gaps"]))
	gaps := anyList(model["gaps"])
	for i, gap := range gaps {
		if i >= 6 {
			break
		}
		gapMap := anyMap(gap)
		line += fmt.Sprintf("\n  gap %s [%s]: %s", pyfmt.PyStr(gapMap["id"]), pyfmt.PyStr(gapMap["family"]), pyfmt.PyStr(gapMap["reason"]))
	}
	failed := strings.Join(stringList(totals["failed_ids"]), ", ")
	if failed != "" {
		line += "\nchecks failed: " + failed
	} else {
		line += "\nchecks failed: none"
	}
	return line
}

// Describe is the terminal view: per family, each row with its confidence and
// its record.
func Describe(model map[string]any, order []string) string {
	lines := []string{Summarize(model, order), ""}
	families := anyMap(model["families"])
	byID := map[string]map[string]any{}
	for _, row := range anyList(model["rows"]) {
		rowMap := anyMap(row)
		byID[pyfmt.PyStr(rowMap["id"])] = rowMap
	}
	for _, name := range order {
		view := anyMap(families[name])
		rowIDs := anyList(view["rows"])
		if len(rowIDs) == 0 {
			continue
		}
		lines = append(lines, fmt.Sprintf("## %s  (%d)", name, len(rowIDs)))
		for _, rowID := range rowIDs {
			row := byID[pyfmt.PyStr(rowID)]
			lines = append(lines, fmt.Sprintf("  %s [%s]: %s - %s", pyfmt.PyStr(row["id"]), pyfmt.PyStr(row["confidence"]), pyfmt.PyStr(row["role"]), pyfmt.PyStr(row["model"])))
			lines = append(lines, "    "+pyfmt.PyStr(row["statement"]))
			resolution := anyMap(row["resolution"])
			lines = append(lines, "    record: "+strings.Join(stringList(resolution["source"]), ", "))
			if gates := stringList(resolution["gates"]); len(gates) > 0 {
				lines = append(lines, "    judged by gates: "+strings.Join(gates, ", "))
			}
			if missing := stringList(resolution["missing"]); len(missing) > 0 {
				lines = append(lines, "    MISSING: "+strings.Join(missing, ", "))
			}
		}
		lines = append(lines, "")
	}
	lines = append(lines, "## improvements")
	for _, item := range anyList(model["improvements"]) {
		itemMap := anyMap(item)
		lines = append(lines, fmt.Sprintf("  %s [%s]: %s", pyfmt.PyStr(itemMap["id"]), pyfmt.PyStr(itemMap["area"]), pyfmt.PyStr(itemMap["statement"])))
		target := orStr(itemMap["gate"], pyfmt.PyStr(itemMap["new_metric"]))
		lines = append(lines, fmt.Sprintf("    evidence: %s  ->  %s (%s)", pyfmt.PyStr(itemMap["authority"]), target, pyfmt.PyStr(itemMap["effect"])))
		lines = append(lines, "    files: "+strings.Join(stringList(itemMap["files"]), ", "))
	}
	lines = append(lines, "", "## checks")
	for _, check := range anyList(model["checks"]) {
		checkMap := anyMap(check)
		mark := "pass"
		if checkMap["ok"] != true {
			mark = "FAIL"
		}
		lines = append(lines, fmt.Sprintf("  %s  %s: %s", mark, pyfmt.PyStr(checkMap["id"]), pyfmt.PyStr(checkMap["detail"])))
	}
	return strings.Join(lines, "\n")
}

// RenderMarkdown is `docs/oci-equipment.md`: the census as an operator reads
// it.
func RenderMarkdown(model map[string]any, order []string) string {
	totals := anyMap(model["totals"])
	byConfidence := anyMap(totals["by_confidence"])
	lines := []string{
		"# The OCI frontend fabric: an equipment census",
		"",
		"Every row is one piece of the environment, and every row says **how it is known**:  ",
		"`stated` (the publisher states it) or `inferred` (this repo derived it, and the row",
		"names what from). Each cites the authority ids in",
		"[`config/references.json`](../config/references.json) behind it, and a switch, CPE",
		"or controller row is only collectable when its `vendor` has a capture recipe in",
		"[`config/nos_templates.json`](../config/nos_templates.json). Regenerate with",
		"`make gen-docs`; `fab equipment` prints the same joins and exits non-zero",
		"when one stops resolving.",
		"",
		fmt.Sprintf("Census revision **%d**: **%d rows** over **%d families**, **%d stated** and **%d inferred**, carried by **%d authorities** and **%d gates**; **%d improvements** of this repo's own instrumentation (**%d** of them needing a new census key), **%d gaps**, **%d checks failed**.",
			pyfmt.ToInt(model["revision"]), pyfmt.ToInt(totals["rows"]), pyfmt.ToInt(totals["families"]),
			pyfmt.ToInt(byConfidence["stated"]), pyfmt.ToInt(byConfidence["inferred"]),
			pyfmt.ToInt(totals["sources_cited"]), pyfmt.ToInt(totals["gates_cited"]),
			pyfmt.ToInt(totals["improvements"]), pyfmt.ToInt(totals["new_metrics"]),
			pyfmt.ToInt(totals["gaps"]), pyfmt.ToInt(totals["checks_failed"])),
		"",
		"A census is not a bill of materials: nothing here is measured, and an inferred row is",
		"a design risk with a verification owed, not a fact.",
		"",
	}
	families := anyMap(model["families"])
	byID := map[string]map[string]any{}
	for _, row := range anyList(model["rows"]) {
		rowMap := anyMap(row)
		byID[pyfmt.PyStr(rowMap["id"])] = rowMap
	}
	for _, name := range order {
		view := anyMap(families[name])
		rowIDs := anyList(view["rows"])
		if len(rowIDs) == 0 {
			continue
		}
		lines = append(lines,
			fmt.Sprintf("## %s", name),
			"",
			"| row | role | model | confidence | statement | record | judged by |",
			"| --- | --- | --- | --- | --- | --- | --- |",
		)
		for _, rowID := range rowIDs {
			row := byID[pyfmt.PyStr(rowID)]
			var record []string
			for _, src := range stringList(anyMap(row["resolution"])["source"]) {
				record = append(record, "`"+src+"`")
			}
			var judged []string
			for _, gate := range stringList(anyMap(row["resolution"])["gates"]) {
				judged = append(judged, "`"+gate+"`")
			}
			judgedStr := "-"
			if len(judged) > 0 {
				judgedStr = strings.Join(judged, ", ")
			}
			lines = append(lines, fmt.Sprintf("| `%s` | %s | %s | %s | %s | %s | %s |",
				pyfmt.PyStr(row["id"]), cell(pyfmt.PyStr(row["role"])), cell(pyfmt.PyStr(row["model"])),
				pyfmt.PyStr(row["confidence"]), cell(pyfmt.PyStr(row["statement"])),
				strings.Join(record, ", "), judgedStr))
		}
		lines = append(lines, "")
	}
	lines = append(lines,
		"## Improvements to this repo, in priority order",
		"",
		"Each row is evidence the corpus already carries, a target this repo can join to (an",
		"existing gate, or a metric declared in `declared_metrics` that no probe supplies yet),",
		"and the file that changes.",
		"",
		"| improvement | area | evidence | target | files | effect |",
		"| --- | --- | --- | --- | --- | --- |",
	)
	for _, item := range anyList(model["improvements"]) {
		itemMap := anyMap(item)
		target := fmt.Sprintf("`%s`", pyfmt.PyStr(itemMap["gate"]))
		if pyfmt.PyStr(itemMap["gate"]) == "" {
			target = fmt.Sprintf("metric `%s`", pyfmt.PyStr(itemMap["new_metric"]))
		}
		var files []string
		for _, name := range stringList(itemMap["files"]) {
			files = append(files, "`"+name+"`")
		}
		lines = append(lines, fmt.Sprintf("| `%s` | %s | `%s` | %s | %s | %s |",
			pyfmt.PyStr(itemMap["id"]), pyfmt.PyStr(itemMap["area"]), pyfmt.PyStr(itemMap["authority"]),
			target, strings.Join(files, ", "), cell(pyfmt.PyStr(itemMap["effect"]))))
	}
	lines = append(lines,
		"",
		"## Declared metrics",
		"",
		"Census keys a probe is expected to supply, that no gate reads today. A key here with",
		"no probe behind it is an open item; a key not here cannot be proposed by an improvement.",
		"",
	)
	for _, key := range stringList(model["declared_metrics"]) {
		lines = append(lines, "- `"+key+"`")
	}
	lines = append(lines, "", "## Gaps", "")
	if gaps := anyList(model["gaps"]); len(gaps) > 0 {
		for _, gap := range gaps {
			gapMap := anyMap(gap)
			lines = append(lines, fmt.Sprintf("- `%s` [%s]: %s", pyfmt.PyStr(gapMap["id"]), pyfmt.PyStr(gapMap["family"]), pyfmt.PyStr(gapMap["reason"])))
		}
	} else {
		lines = append(lines, "- none: every row resolves to a public record, a collectable vendor, and a gate that exists")
	}
	lines = append(lines, "", "## Checks", "", "| check | result |", "| --- | --- |")
	for _, check := range anyList(model["checks"]) {
		checkMap := anyMap(check)
		mark := "ok"
		if checkMap["ok"] != true {
			mark = "FAIL"
		}
		lines = append(lines, fmt.Sprintf("| `%s` | %s: %s |", pyfmt.PyStr(checkMap["id"]), mark, cell(pyfmt.PyStr(checkMap["detail"]))))
	}
	lines = append(lines, "")
	return strings.Join(lines, "\n")
}

// cell is the table-cell escape: a pipe inside a cell would end the column.
func cell(text string) string {
	return strings.ReplaceAll(text, "|", "/")
}

// --- helpers ---------------------------------------------------------------------

func miss(resolved map[string]any, name string) {
	resolved["missing"] = append(anyList(resolved["missing"]), name)
}

func opt(cond bool, text string) string {
	if cond {
		return text
	}
	return ""
}

func sortedSet(list []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, name := range list {
		if !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

func sortedKeys(m map[string]map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func contains(list []string, want string) bool {
	for _, name := range list {
		if name == want {
			return true
		}
	}
	return false
}

func containsStr(list []any, want string) bool {
	for _, v := range list {
		if pyfmt.PyStr(v) == want {
			return true
		}
	}
	return false
}

func firstTruthy(raw map[string]any, keys ...string) string {
	for _, key := range keys {
		if truthy(raw[key]) {
			return pyfmt.PyStr(raw[key])
		}
	}
	return ""
}

func anySlice[T any](list []T) []any {
	out := make([]any, 0, len(list))
	for _, v := range list {
		out = append(out, v)
	}
	return out
}

func orStr(v any, def string) string {
	if truthy(v) {
		return pyfmt.PyStr(v)
	}
	return def
}

func intOf(v any) (int, bool) {
	switch t := v.(type) {
	case int:
		return t, true
	case float64:
		if t == float64(int64(t)) {
			return int(t), true
		}
		return 0, false
	case json.Number:
		n, err := t.Int64()
		if err != nil {
			f, ferr := t.Float64()
			if ferr != nil || f != float64(int64(f)) {
				return 0, false
			}
			return int(f), true
		}
		return int(n), true
	default:
		return 0, false
	}
}

func truthy(v any) bool {
	switch t := v.(type) {
	case nil:
		return false
	case bool:
		return t
	case string:
		return t != ""
	case int:
		return t != 0
	case float64:
		return t != 0
	case []any:
		return len(t) > 0
	case map[string]any:
		return len(t) > 0
	default:
		return true
	}
}

func anyMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func anyList(v any) []any {
	l, _ := v.([]any)
	return l
}

func stringList(v any) []string {
	switch t := v.(type) {
	case []any:
		out := make([]string, 0, len(t))
		for _, item := range t {
			out = append(out, pyfmt.PyStr(item))
		}
		return out
	case []string:
		return t
	default:
		return nil
	}
}

func readFile(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, &spec.Error{Msg: fmt.Sprintf("missing file: %s", path)}
	}
	return data, nil
}

func decode(raw []byte, path string) any {
	v, err := artifact.Decode(raw)
	if err != nil {
		panic(&spec.Error{Msg: fmt.Sprintf("%s: %v", path, err)})
	}
	return v
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
