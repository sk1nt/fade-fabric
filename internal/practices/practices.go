// Package practices is the catalog of practices this fabric is expected to
// follow, and what can actually fail them. A best practice that nobody can
// fail is a slogan. The catalog in `config/best_practices.json` states each
// practice in the industry's own terms (rail-optimised, 1:1 bisection, RoCEv2
// with PFC/ECN, EVPN type-2 anycast gateway, VRF per tenant, 15% witness runs,
// kW per rack, Xid/throttle soak) and binds it to two things outside itself:
//
//   - the authority that states it - an id in `config/references.json`, so the
//     corpus and the catalog cannot drift apart;
//   - the internal process that can fail it - a gate in `config/gates.json`, a
//     bench, a probe, a doc, a runbook.
//
// Build joins both and reports a status per practice: `enforced` (a gate
// judges it), `bench-only` (only a measurement does), `documented` (prose
// only), `unenforced` (nothing does). A dangling authority, a renamed gate, a
// moved file, or a practice with no binding at all is a gap with a sentence
// naming what stopped existing: the failure mode of a best-practice document
// is that it keeps reading as compliance after the code stopped enforcing it.
//
// Pure: Build/Search/Describe/Summarize/RenderMarkdown are functions of data,
// with no network, no transport and no writes.
package practices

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

// Schema is the catalog file's schema string.
const Schema = "fade-fabric.practices.v1"

// Tiers are the maturity bands a practice sits in.
var Tiers = []string{"baseline", "recommended", "advanced"}

// EnforceKeys are the internal-process buckets a practice can bind to; each
// is a directory in the repo.
var EnforceKeys = []string{"gates", "benches", "probes", "docs", "runbooks"}

// Statuses are how strongly the repo can currently fail a practice, strongest
// first.
var Statuses = []string{"enforced", "bench-only", "documented", "unenforced"}

// MinPractices: a catalog with fewer entries than this is a list of
// favourites.
const MinPractices = 26

// Practice is one expected practice, as recorded by an operator.
type Practice struct {
	ID        string
	Area      string
	Tier      string
	Authority string
	Statement string
	Lingo     []string
	Enforce   map[string][]string
}

// AsDict is the practice as the model carries it.
func (p *Practice) AsDict() map[string]any {
	enforce := map[string]any{}
	for _, key := range EnforceKeys {
		enforce[key] = anySlice(p.Enforce[key])
	}
	return map[string]any{
		"id": p.ID, "area": p.Area, "tier": p.Tier,
		"authority": p.Authority, "statement": p.Statement,
		"lingo": anySlice(p.Lingo), "enforce": enforce,
	}
}

// Meta is the header of the catalog: schema, revision, declared areas.
func Meta(path string) (map[string]any, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, &spec.Error{Msg: fmt.Sprintf("missing file: %s", path)}
	}
	raw, err := artifact.Decode(readFile(path))
	if err != nil {
		return nil, &spec.Error{Msg: fmt.Sprintf("%s: %v", path, err)}
	}
	doc := anyMap(raw)
	schema := doc["schema"]
	if anyText(schema) != Schema {
		return nil, &spec.Error{Msg: fmt.Sprintf("%s: schema %s is not %q", path, pyfmt.PyRepr(schema), Schema)}
	}
	areas := doc["areas"]
	list, ok := areas.([]any)
	if !ok || len(list) == 0 {
		return nil, &spec.Error{Msg: fmt.Sprintf("%s: no declared areas", path)}
	}
	return map[string]any{
		"schema": schema, "revision": doc["revision"],
		"areas": toAny(stringList(list)),
	}, nil
}

// Load reads the catalog; refuse it when it would mislead a reader about what
// is enforced.
func Load(path string) ([]*Practice, error) {
	header, err := Meta(path)
	if err != nil {
		return nil, err
	}
	raw, err := artifact.Decode(readFile(path))
	if err != nil {
		return nil, &spec.Error{Msg: fmt.Sprintf("%s: %v", path, err)}
	}
	doc := anyMap(raw)
	rows, ok := doc["entries"].([]any)
	if !ok || len(rows) == 0 {
		return nil, &spec.Error{Msg: fmt.Sprintf("%s: no entries", path)}
	}
	declared := map[string]bool{}
	for _, name := range stringList(header["areas"]) {
		declared[name] = true
	}
	var entries []*Practice
	seen := map[string]bool{}
	for _, row := range rows {
		entry, err := entry(anyMap(row), declared)
		if err != nil {
			return nil, err
		}
		if seen[entry.ID] {
			return nil, &spec.Error{Msg: fmt.Sprintf("%s: practice id %s is used twice", path, pyfmt.PyRepr(entry.ID))}
		}
		seen[entry.ID] = true
		entries = append(entries, entry)
	}
	return entries, nil
}

// entry is one entry as data, with every way it can be wrong raised as a
// SpecError.
func entry(raw map[string]any, declared map[string]bool) (*Practice, error) {
	where := anyText(raw["id"])
	if where == "" {
		where = "?"
	}
	for _, key := range []string{"id", "area", "tier", "authority", "statement", "lingo", "enforce"} {
		if falsy(raw[key]) {
			return nil, &spec.Error{Msg: fmt.Sprintf("practice %q: missing %q", where, key)}
		}
	}
	area := anyText(raw["area"])
	if !declared[area] {
		names := make([]string, 0, len(declared))
		for name := range declared {
			names = append(names, name)
		}
		sort.Strings(names)
		return nil, &spec.Error{Msg: fmt.Sprintf("practice %q: area %q is not declared in the file's \"areas\" list (%s)", where, area, strings.Join(names, ", "))}
	}
	tier := anyText(raw["tier"])
	if !contains(Tiers, tier) {
		return nil, &spec.Error{Msg: fmt.Sprintf("practice %q: tier %q is not one of %s", where, tier, strings.Join(Tiers, ", "))}
	}
	lingo := stringList(raw["lingo"])
	if len(lingo) == 0 {
		return nil, &spec.Error{Msg: fmt.Sprintf("practice %q: no lingo, a practice must name its terms", where)}
	}
	enforceRaw := raw["enforce"]
	enforce, ok := enforceRaw.(map[string]any)
	if !ok {
		return nil, &spec.Error{Msg: fmt.Sprintf("practice %q: \"enforce\" must be an object of lists", where)}
	}
	bound := map[string][]string{}
	for _, key := range EnforceKeys {
		rows := enforce[key]
		if falsy(rows) {
			bound[key] = nil
			continue
		}
		list, ok := rows.([]any)
		if !ok {
			return nil, &spec.Error{Msg: fmt.Sprintf("practice %q: \"enforce.%s\" must be a list", where, key)}
		}
		bound[key] = stringList(list)
	}
	anyBound := false
	for _, key := range EnforceKeys {
		if len(bound[key]) > 0 {
			anyBound = true
		}
	}
	if !anyBound {
		return nil, &spec.Error{Msg: fmt.Sprintf("practice %q: binds no gate, bench, probe, doc or runbook", where)}
	}
	var unknown []string
	for key := range enforce {
		if !contains(EnforceKeys, key) {
			unknown = append(unknown, key)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return nil, &spec.Error{Msg: fmt.Sprintf("practice %q: \"enforce\" keys %s are not %s", where, strings.Join(unknown, ", "), strings.Join(EnforceKeys, ", "))}
	}
	return &Practice{
		ID: anyText(raw["id"]), Area: area, Tier: tier,
		Authority: anyText(raw["authority"]), Statement: anyText(raw["statement"]),
		Lingo: lingo, Enforce: bound,
	}, nil
}

// gateIDs is every gate id the gate file defines, as a join key.
func gateIDs(path string) (map[string]bool, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, &spec.Error{Msg: fmt.Sprintf("missing file: %s", path)}
	}
	raw, err := artifact.Decode(readFile(path))
	if err != nil {
		return nil, &spec.Error{Msg: fmt.Sprintf("%s: %v", path, err)}
	}
	doc := anyMap(raw)
	rows, ok := doc["gates"].([]any)
	if !ok {
		return nil, &spec.Error{Msg: fmt.Sprintf("%s: no gates", path)}
	}
	out := map[string]bool{}
	for _, row := range rows {
		id := anyText(anyMap(row)["id"])
		if id != "" {
			out[id] = true
		}
	}
	return out, nil
}

// Build joins every practice to its authority and to the process that can
// fail it.
func Build(entries []*Practice, referencesPath, gatesPath, root string) (map[string]any, error) {
	authorities, err := Authorities(referencesPath)
	if err != nil {
		return nil, err
	}
	gates, err := gateIDs(gatesPath)
	if err != nil {
		return nil, err
	}
	var rows []map[string]any
	var gaps []map[string]any
	for _, entry := range entries {
		var present, missing []string
		if authorities[entry.Authority] != nil {
			present = append(present, "authority:"+entry.Authority)
		} else {
			missing = append(missing, "authority:"+entry.Authority)
			gaps = append(gaps, map[string]any{
				"id": entry.ID, "area": entry.Area, "kind": "authority",
				"reason": fmt.Sprintf("authority %q is not in the reference corpus, so this practice has no citation", entry.Authority),
			})
		}
		resolved := map[string]map[string][]string{}
		for _, key := range EnforceKeys {
			hit, gone := resolve(key, entry.Enforce[key], gates, root)
			resolved[key] = map[string][]string{"present": hit, "missing": gone}
			present = append(present, prefixed(key, hit)...)
			missing = append(missing, prefixed(key, gone)...)
			for _, name := range gone {
				gaps = append(gaps, map[string]any{
					"id": entry.ID, "area": entry.Area, "kind": key,
					"reason": fmt.Sprintf("%s %s no longer exists, so this practice stopped being enforced by it", noun(key), pyfmt.PyRepr(name)),
				})
			}
		}
		status := statusOf(resolved)
		if status == "unenforced" {
			gaps = append(gaps, map[string]any{
				"id": entry.ID, "area": entry.Area, "kind": "none",
				"reason": "no gate, bench, probe, doc or runbook answers this practice: it cannot be failed",
			})
		}
		row := entry.AsDict()
		res := map[string]any{"present": toAny(present), "missing": toAny(missing)}
		for _, key := range EnforceKeys {
			res[key] = map[string]any{
				"present": toAny(resolved[key]["present"]),
				"missing": toAny(resolved[key]["missing"]),
			}
		}
		row["resolution"] = res
		row["status"] = status
		ref := authorities[entry.Authority]
		if ref != nil {
			row["authority_title"] = ref["title"]
			row["authority_url"] = ref["url"]
		} else {
			row["authority_title"] = nil
			row["authority_url"] = nil
		}
		rows = append(rows, row)
	}
	areas := areasOf(rows)
	checks := checksOf(rows, gates, authorities, gaps)
	totals := totalsOf(rows, areas, gaps)
	// The model boundary is untyped: the renderer, the search and the JSON
	// payload all read through anyMap/anyList, which see through
	// map[string]any and []any and nothing else.
	entriesAny := make([]any, len(rows))
	for i, row := range rows {
		entriesAny[i] = row
	}
	gapsAny := make([]any, len(gaps))
	for i, gap := range gaps {
		gapsAny[i] = gap
	}
	checksAny := make([]any, len(checks))
	for i, check := range checks {
		checksAny[i] = check
	}
	areasAny := make(map[string]any, len(areas))
	for name, view := range areas {
		areasAny[name] = view
	}
	return map[string]any{
		"schema": Schema, "entries": entriesAny, "areas": areasAny,
		"gaps": gapsAny, "checks": checksAny,
		"totals": totals,
	}, nil
}

// Authorities is the reference corpus, keyed by id - the join key for every
// practice.
func Authorities(path string) (map[string]map[string]any, error) {
	refs, err := references.Load(path)
	if err != nil {
		return nil, err
	}
	out := map[string]map[string]any{}
	for _, ref := range refs {
		out[ref.ID] = ref.AsDict()
	}
	return out, nil
}

// resolve splits the names a practice binds in one bucket into the ones that
// still exist and the ones that do not.
func resolve(key string, named []string, gates map[string]bool, root string) ([]string, []string) {
	var present, missing []string
	for _, name := range named {
		if key == "gates" {
			if gates[name] {
				present = append(present, name)
			} else {
				missing = append(missing, name)
			}
			continue
		}
		if _, err := os.Stat(filepath.Join(root, name)); err == nil {
			present = append(present, name)
		} else {
			missing = append(missing, name)
		}
	}
	return present, missing
}

// statusOf is how strongly the repo can currently fail this practice.
func statusOf(resolved map[string]map[string][]string) string {
	if len(resolved["gates"]["present"]) > 0 {
		return "enforced"
	}
	if len(resolved["benches"]["present"]) > 0 {
		return "bench-only"
	}
	if len(resolved["docs"]["present"]) > 0 || len(resolved["runbooks"]["present"]) > 0 {
		return "documented"
	}
	return "unenforced"
}

func noun(key string) string {
	return map[string]string{
		"gates": "gate", "benches": "bench", "probes": "probe",
		"docs": "doc", "runbooks": "runbook",
	}[key]
}

func prefixed(key string, names []string) []string {
	out := make([]string, 0, len(names))
	for _, name := range names {
		out = append(out, key+":"+name)
	}
	return out
}

// areasOf groups the rows by area, carrying the gate/bench/probe/doc/runbook
// names and the lingo each area is judged by.
func areasOf(rows []map[string]any) map[string]map[string]any {
	out := map[string]map[string]any{}
	for _, row := range rows {
		area := anyText(row["area"])
		view, ok := out[area]
		if !ok {
			view = map[string]any{
				"entries": []any{}, "gates": []any{}, "benches": []any{},
				"probes": []any{}, "docs": []any{}, "runbooks": []any{},
				"lingo": []any{},
			}
			out[area] = view
		}
		view["entries"] = append(anyList(view["entries"]), row["id"])
		res := anyMap(row["resolution"])
		for _, key := range EnforceKeys {
			for _, name := range textSlice(anyMap(res[key])["present"]) {
				if !containsStr(anyList(view[key]), name) {
					view[key] = append(anyList(view[key]), name)
				}
			}
		}
		for _, word := range textSlice(row["lingo"]) {
			if !containsStr(anyList(view["lingo"]), word) {
				view["lingo"] = append(anyList(view["lingo"]), word)
			}
		}
	}
	return out
}

// dangling is the ids of the gaps of the given kinds.
func dangling(gaps []map[string]any, kinds []string) []string {
	var out []string
	for _, gap := range gaps {
		if contains(kinds, anyText(gap["kind"])) {
			out = append(out, anyText(gap["id"]))
		}
	}
	return out
}

// checksOf is the catalog's own claim about itself.
func checksOf(rows []map[string]any, gates map[string]bool, authorities map[string]map[string]any, gaps []map[string]any) []map[string]any {
	cited := map[string]bool{}
	for _, row := range rows {
		cited[anyText(row["authority"])] = true
	}
	var uncited []string
	for id := range authorities {
		if !cited[id] {
			uncited = append(uncited, id)
		}
	}
	sort.Strings(uncited)
	tiers := map[string]bool{}
	for _, row := range rows {
		tiers[anyText(row["tier"])] = true
	}
	var unenforced []string
	for _, row := range rows {
		if anyText(row["status"]) == "unenforced" {
			unenforced = append(unenforced, anyText(row["id"]))
		}
	}
	areasUsed := map[string]bool{}
	for _, row := range rows {
		areasUsed[anyText(row["area"])] = true
	}
	paths := dangling(gaps, []string{"benches", "probes", "docs", "runbooks"})
	gateCount := 0
	for range gates {
		gateCount++
	}
	tierNames := make([]string, 0, len(tiers))
	for name := range tiers {
		tierNames = append(tierNames, name)
	}
	sort.Strings(tierNames)
	var sortedPaths []string
	for _, path := range paths {
		sortedPaths = append(sortedPaths, path)
	}
	sort.Strings(sortedPaths)
	uniquePaths := sortedPaths[:0]
	seen := map[string]bool{}
	for _, path := range sortedPaths {
		if !seen[path] {
			seen[path] = true
			uniquePaths = append(uniquePaths, path)
		}
	}
	return []map[string]any{
		{"id": "corpus.size", "ok": len(rows) >= MinPractices, "detail": fmt.Sprintf("%d practices (floor %d)", len(rows), MinPractices)},
		{"id": "join.authorities", "ok": len(dangling(gaps, []string{"authority"})) == 0, "detail": fmt.Sprintf("%d authorities resolve in the corpus", len(cited))},
		{"id": "join.gates", "ok": len(dangling(gaps, []string{"gates"})) == 0, "detail": fmt.Sprintf("%d gates in config/gates.json", gateCount)},
		{"id": "join.paths", "ok": len(paths) == 0, "detail": "every probe, bench, doc and runbook path exists" + joinSuffix("; missing: ", uniquePaths)},
		{"id": "enforcement.coverage", "ok": len(unenforced) == 0, "detail": fmt.Sprintf("%d unenforced practices", len(unenforced)) + joinSuffix(": ", unenforced)},
		{"id": "tier.mix", "ok": len(tiers) == len(Tiers), "detail": "tiers present: " + strings.Join(tierNames, ", ")},
		{"id": "areas.coverage", "ok": len(areasUsed) >= 8, "detail": fmt.Sprintf("%d areas carry practices", len(areasUsed))},
		{"id": "authority.coverage", "ok": true, "detail": fmt.Sprintf("%d of %d authorities cited", len(cited), len(authorities)) + joinSuffix("; uncited: ", uncited)},
	}
}

func joinSuffix(prefix string, names []string) string {
	if len(names) == 0 {
		return ""
	}
	return prefix + strings.Join(names, ", ")
}

// totalsOf is the count block the page and the terminal view quote.
func totalsOf(rows []map[string]any, areas map[string]map[string]any, gaps []map[string]any) map[string]any {
	byTier := map[string]any{}
	for _, tier := range Tiers {
		n := 0
		for _, row := range rows {
			if anyText(row["tier"]) == tier {
				n++
			}
		}
		byTier[tier] = n
	}
	byStatus := map[string]any{}
	for _, status := range Statuses {
		n := 0
		for _, row := range rows {
			if anyText(row["status"]) == status {
				n++
			}
		}
		byStatus[status] = n
	}
	gatesCited := map[string]bool{}
	benchesCited := map[string]bool{}
	for _, row := range rows {
		res := anyMap(row["resolution"])
		for _, name := range textSlice(anyMap(res["gates"])["present"]) {
			gatesCited[name] = true
		}
		for _, name := range textSlice(anyMap(res["benches"])["present"]) {
			benchesCited[name] = true
		}
	}
	return map[string]any{
		"practices": len(rows), "areas": len(areas),
		"gates_cited": len(gatesCited), "benches_cited": len(benchesCited),
		"gaps": len(gaps), "by_tier": byTier, "by_status": byStatus,
	}
}

// Search answers practices matching a subject, the industry term, the gate, or
// the authority.
func Search(model map[string]any, term string) []map[string]any {
	needle := strings.ToLower(term)
	var hits []map[string]any
	for _, row := range anyList(model["entries"]) {
		r := anyMap(row)
		res := anyMap(r["resolution"])
		hay := strings.ToLower(strings.Join([]string{
			anyText(r["id"]), anyText(r["area"]), anyText(r["tier"]),
			anyText(r["statement"]), anyText(r["authority"]),
			anyText(r["authority_title"]),
			strings.Join(textSlice(r["lingo"]), " "),
			strings.Join(textSlice(anyMap(res["gates"])["present"]), " "),
			strings.Join(textSlice(anyMap(res["benches"])["present"]), " "),
		}, " "))
		if strings.Contains(hay, needle) {
			hits = append(hits, r)
		}
	}
	return hits
}

// Summarize is the one-line coverage claim plus the first gaps.
func Summarize(model map[string]any) string {
	totals := anyMap(model["totals"])
	byStatus := anyMap(totals["by_status"])
	line := fmt.Sprintf("%d practices over %d areas; %d enforced by a gate, %d by a bench only, %d documented only, %d unenforced; %d gaps",
		toInt(totals["practices"]), toInt(totals["areas"]),
		toInt(byStatus["enforced"]), toInt(byStatus["bench-only"]),
		toInt(byStatus["documented"]), toInt(byStatus["unenforced"]),
		toInt(totals["gaps"]))
	gaps := anyList(model["gaps"])
	if len(gaps) > 6 {
		gaps = gaps[:6]
	}
	for _, gap := range gaps {
		g := anyMap(gap)
		line += fmt.Sprintf("\n  gap %s [%s]: %s", anyText(g["id"]), anyText(g["area"]), anyText(g["reason"]))
	}
	return line
}

// Describe is the terminal view: per area, each practice with what can fail
// it.
func Describe(model map[string]any) string {
	totals := anyMap(model["totals"])
	byTier := anyMap(totals["by_tier"])
	lines := []string{
		fmt.Sprintf("%d practices, %d areas, %d gaps (tiers: baseline %d, recommended %d, advanced %d)",
			toInt(totals["practices"]), toInt(totals["areas"]), toInt(totals["gaps"]),
			toInt(byTier["baseline"]), toInt(byTier["recommended"]), toInt(byTier["advanced"])),
	}
	areas := anyMap(model["areas"])
	names := make([]string, 0, len(areas))
	for name := range areas {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, area := range names {
		view := anyMap(areas[area])
		lines = append(lines, fmt.Sprintf("## %s  (%d)", area, len(anyList(view["entries"]))))
		for _, row := range anyList(model["entries"]) {
			r := anyMap(row)
			if anyText(r["area"]) != area {
				continue
			}
			lines = append(lines, fmt.Sprintf("  %s [%s/%s]: %s", anyText(r["id"]), anyText(r["tier"]), anyText(r["status"]), anyText(r["statement"])))
			lines = append(lines, "    judged by: "+strings.Join(textSlice(r["lingo"]), ", "))
			lines = append(lines, "    authority: "+anyText(r["authority"]))
			lines = append(lines, "    fails on: "+failsCell(r))
		}
	}
	for _, gap := range anyList(model["gaps"]) {
		g := anyMap(gap)
		lines = append(lines, fmt.Sprintf("gap %s [%s]: %s", anyText(g["id"]), anyText(g["area"]), anyText(g["reason"])))
	}
	return strings.Join(lines, "\n")
}

// failsCell is what can fail this practice, per bucket, in EnforceKeys order.
func failsCell(row map[string]any) string {
	var parts []string
	res := anyMap(row["resolution"])
	for _, key := range EnforceKeys {
		bucket := anyMap(res[key])
		present := textSlice(bucket["present"])
		missing := textSlice(bucket["missing"])
		if len(present) > 0 {
			sorted := append([]string(nil), present...)
			sort.Strings(sorted)
			parts = append(parts, noun(key)+": "+strings.Join(sorted, ", "))
		}
		if len(missing) > 0 {
			sorted := append([]string(nil), missing...)
			sort.Strings(sorted)
			parts = append(parts, "MISSING "+noun(key)+": "+strings.Join(sorted, ", "))
		}
	}
	if len(parts) == 0 {
		return "nothing"
	}
	return strings.Join(parts, "; ")
}

// RenderMarkdown is `docs/best-practices.md`: the catalog as the operator
// reads it.
func RenderMarkdown(model map[string]any) string {
	totals := anyMap(model["totals"])
	byStatus := anyMap(totals["by_status"])
	lines := []string{
		"# Best practices, and what can fail them",
		"",
		"Every practice below is stated in the industry's terms, cites an external",
		"authority (the corpus in [`config/references.json`](../config/references.json)),",
		"and names the internal process that can fail it: a gate in",
		"[`config/gates.json`](../config/gates.json), a bench, a probe, a doc, a runbook.",
		"",
		fmt.Sprintf("Catalog: **%d practices** over **%d areas**, **%d gates**, **%d** judged by a gate, **%d** by a bench only, **%d** documented only, **%d** unenforced, **%d gaps**. Regenerate with `make gen-docs`.",
			toInt(totals["practices"]), toInt(totals["areas"]), toInt(totals["gates_cited"]), toInt(byStatus["enforced"]),
			toInt(byStatus["bench-only"]), toInt(byStatus["documented"]), toInt(byStatus["unenforced"]), toInt(totals["gaps"])),
		"",
		"A practice is `enforced` when a gate can fail it, `bench-only` when only a",
		"measurement does, `documented` when prose is the only answer, `unenforced` when",
		"nothing does. A gap is a sentence naming the binding that stopped existing.",
		"",
	}
	areas := anyMap(model["areas"])
	names := make([]string, 0, len(areas))
	for name := range areas {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, area := range names {
		view := anyMap(areas[area])
		lines = append(lines,
			"## "+area,
			"",
			"Judged by: "+strings.Join(textSlice(view["lingo"]), ", ")+".",
			"",
			"| practice | tier | status | statement | authority | fails on |",
			"| --- | --- | --- | --- | --- | --- |",
		)
		for _, row := range anyList(model["entries"]) {
			r := anyMap(row)
			if anyText(r["area"]) != area {
				continue
			}
			authority := anyText(r["authority_title"])
			if authority == "" {
				authority = anyText(r["authority"])
			}
			cite := cell(authority)
			if url := anyText(r["authority_url"]); url != "" {
				cite = "[" + cell(authority) + "](" + url + ")"
			}
			lines = append(lines, fmt.Sprintf("| `%s` | %s | %s | %s | %s | %s |",
				anyText(r["id"]), anyText(r["tier"]), anyText(r["status"]),
				cell(anyText(r["statement"])), cite, cell(failsCell(r))))
		}
		lines = append(lines, "")
	}
	lines = append(lines, "## Gaps", "")
	if len(anyList(model["gaps"])) > 0 {
		for _, gap := range anyList(model["gaps"]) {
			g := anyMap(gap)
			lines = append(lines, fmt.Sprintf("- `%s` [%s]: %s", anyText(g["id"]), anyText(g["area"]), anyText(g["reason"])))
		}
	} else {
		lines = append(lines, "- none: every practice resolves to an authority and to a process that can fail it")
	}
	lines = append(lines, "", "## Checks", "", "| check | result |", "| --- | --- |")
	for _, check := range anyList(model["checks"]) {
		c := anyMap(check)
		mark := "ok"
		if !pyfmt.PyBool(c["ok"]) {
			mark = "FAIL"
		}
		lines = append(lines, fmt.Sprintf("| `%s` | %s: %s |", anyText(c["id"]), mark, cell(anyText(c["detail"]))))
	}
	lines = append(lines, "")
	return strings.Join(lines, "\n")
}

func cell(text string) string {
	return strings.ReplaceAll(text, "|", "/")
}

// --- helpers -------------------------------------------------------------------

func readFile(path string) []byte {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return data
}

func anyMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return map[string]any{}
}

func anyList(v any) []any {
	if l, ok := v.([]any); ok {
		return l
	}
	return nil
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

func stringList(v any) []string {
	out := []string{}
	for _, item := range anyList(v) {
		out = append(out, anyText(item))
	}
	return out
}

func textSlice(v any) []string {
	return stringList(v)
}

func toAny(strs []string) []any {
	if strs == nil {
		return []any{}
	}
	out := make([]any, len(strs))
	for i, s := range strs {
		out[i] = s
	}
	return out
}

func anySlice(strs []string) []any {
	return toAny(strs)
}

func toInt(v any) int {
	if n, ok := v.(json.Number); ok {
		i, _ := n.Int64()
		return int(i)
	}
	if f, ok := v.(float64); ok {
		return int(f)
	}
	if i, ok := v.(int); ok {
		return i
	}
	return 0
}

func contains(list []string, name string) bool {
	return containsStr(toAny(list), name)
}

func containsStr(list []any, name string) bool {
	for _, item := range list {
		if anyText(item) == name {
			return true
		}
	}
	return false
}

// falsy is Python's truth test for the values a catalog row can carry.
func falsy(v any) bool {
	switch t := v.(type) {
	case nil:
		return true
	case bool:
		return !t
	case string:
		return t == ""
	case []any:
		return len(t) == 0
	case map[string]any:
		return len(t) == 0
	case json.Number:
		f, err := t.Float64()
		return err != nil || f == 0
	}
	return false
}
