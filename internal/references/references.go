// Package references implements the
// external authorities, and the internal process that answers each one.
//
// A gate threshold is an assertion about how silicon and protocols behave, and
// those assertions come from somewhere. `config/references.json` records the
// corpus; this package resolves every citation against the tree (the join is a
// join, not prose), stamps freshness verdicts, and renders the committed page.
// Two rules are inherited whole: a citation whose gate was renamed becomes a
// gap, and absence is never current — every authority is `unknown` until
// something fetched it.
//
// The module is pure: Build/Compare/Search/RenderMarkdown are functions of
// data. The only I/O is Fetch, which is an injectable argument so the test
// suite never dials out.
package references

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/sk1nt/fade-fabric/internal/artifact"
	"github.com/sk1nt/fade-fabric/internal/pyfmt"
	"github.com/sk1nt/fade-fabric/internal/spec"
)

// Schema is the corpus payload suffix.
const Schema = "fade-fabric.references.v1"

// Kinds are the closed set of authority kinds.
var Kinds = []string{"whitepaper", "rfc", "spec", "manual"}

// InternalKeys are the internal-process buckets a citation can bind to; each
// is a directory in the repo.
var InternalKeys = []string{"probes", "gates", "benches", "docs", "runbooks"}

// Verdicts are the freshness verdicts; `unknown` and `unpinned` are both "not
// confirmed"; neither may read as `current`.
var Verdicts = []string{"current", "stale", "unknown", "unpinned"}

// FetchCapBytes and UserAgent are the bounded read's contract.
const (
	FetchCapBytes = 65536
	UserAgent     = "fade-fabric/references (read-only version check)"
)

// Fetcher is the injectable network: one url, one timeout, one report.
type Fetcher func(url string, timeout int) map[string]any

// Reference is one external authority, as recorded by an operator.
type Reference struct {
	ID          string
	Title       string
	Publisher   string
	URL         string
	Kind        string
	Claim       string
	VersionSeen any
	CheckedOn   any
	Subsystems  []string
	Keywords    []string
	Internal    map[string][]string
	History     []map[string]any
}

// AsDict is the entry as the model carries it.
func (r *Reference) AsDict() map[string]any {
	internal := map[string]any{}
	for _, key := range InternalKeys {
		internal[key] = toAny(r.Internal[key])
	}
	history := make([]any, 0, len(r.History))
	for _, row := range r.History {
		history = append(history, deepCopy(row))
	}
	return map[string]any{
		"id":           r.ID,
		"title":        r.Title,
		"publisher":    r.Publisher,
		"url":          r.URL,
		"kind":         r.Kind,
		"claim":        r.Claim,
		"version_seen": r.VersionSeen,
		"checked_on":   r.CheckedOn,
		"subsystems":   toAny(r.Subsystems),
		"keywords":     toAny(r.Keywords),
		"internal":     internal,
		"history":      history,
	}
}

// entry is one entry as data, with every way it can be wrong raised.
func entry(raw map[string]any, declared map[string]bool) (*Reference, error) {
	where := anyText(raw["id"])
	if where == "" {
		where = "?"
	}
	for _, key := range []string{"id", "title", "publisher", "url", "kind", "claim", "subsystems", "internal"} {
		if !truthy(raw[key]) {
			return nil, &spec.Error{Msg: fmt.Sprintf("reference %q: missing %q", where, key)}
		}
	}
	url := anyText(raw["url"])
	if !strings.HasPrefix(url, "https://") {
		return nil, &spec.Error{Msg: fmt.Sprintf("reference %q: url must be https, got %q", where, url)}
	}
	kind := anyText(raw["kind"])
	if !contains(Kinds, kind) {
		return nil, &spec.Error{Msg: fmt.Sprintf("reference %q: kind %q is not one of %s", where, kind, strings.Join(Kinds, ", "))}
	}
	named := stringList(raw["subsystems"])
	for _, name := range named {
		if !declared[name] {
			return nil, &spec.Error{Msg: fmt.Sprintf("reference %q: subsystem %q is not declared in the file's \"subsystems\" list (%s)",
				where, name, strings.Join(sortedStrings(declared), ", "))}
		}
	}
	internal := anyMap(raw["internal"])
	if internal == nil {
		return nil, &spec.Error{Msg: fmt.Sprintf("reference %q: \"internal\" must be an object of lists", where)}
	}
	bound := map[string][]string{}
	for _, key := range InternalKeys {
		rows := internal[key]
		if !truthy(rows) {
			rows = []any{}
		}
		list, ok := rows.([]any)
		if !ok {
			return nil, &spec.Error{Msg: fmt.Sprintf("reference %q: \"internal.%s\" must be a list", where, key)}
		}
		bound[key] = stringList(list)
	}
	anyBound := false
	for _, key := range InternalKeys {
		if len(bound[key]) > 0 {
			anyBound = true
		}
	}
	if !anyBound {
		return nil, &spec.Error{Msg: fmt.Sprintf("reference %q: binds no probe, gate, bench, doc or runbook", where)}
	}
	var unknown []string
	for key := range internal {
		if !contains(InternalKeys, key) {
			unknown = append(unknown, key)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return nil, &spec.Error{Msg: fmt.Sprintf("reference %q: \"internal\" keys %s are not %s",
			where, strings.Join(unknown, ", "), strings.Join(InternalKeys, ", "))}
	}
	history, err := historyOf(raw["history"], where)
	if err != nil {
		return nil, err
	}
	keywords := []string{}
	if truthy(raw["keywords"]) {
		keywords = stringList(raw["keywords"])
	}
	return &Reference{
		ID:          anyText(raw["id"]),
		Title:       anyText(raw["title"]),
		Publisher:   anyText(raw["publisher"]),
		URL:         url,
		Kind:        kind,
		Claim:       anyText(raw["claim"]),
		VersionSeen: raw["version_seen"],
		CheckedOn:   raw["checked_on"],
		Subsystems:  named,
		Keywords:    keywords,
		History:     history,
		Internal:    bound,
	}, nil
}

// Load reads the corpus; refuse it when it would mislead a reader about what
// is enforced.
func Load(path string) ([]*Reference, error) {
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
	for _, name := range stringList(header["subsystems"]) {
		declared[name] = true
	}
	var entries []*Reference
	seen := map[string]string{}
	for _, row := range rows {
		e, err := entry(anyMap(row), declared)
		if err != nil {
			return nil, err
		}
		if _, ok := seen[e.ID]; ok {
			return nil, &spec.Error{Msg: fmt.Sprintf("%s: reference id %q is used twice", path, e.ID)}
		}
		seen[e.ID] = e.URL
		entries = append(entries, e)
	}
	return entries, nil
}

var historyDateRE = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// historyOf is the audit trail of a pin: the date it was read, the version
// recorded, why it moved.
func historyOf(raw any, where string) ([]map[string]any, error) {
	if raw == nil || !truthy(raw) {
		return nil, nil
	}
	rows, ok := raw.([]any)
	if !ok {
		return nil, &spec.Error{Msg: fmt.Sprintf("reference %q: \"history\" must be a list of records", where)}
	}
	out := []map[string]any{}
	for _, row := range rows {
		rm := anyMap(row)
		if rm == nil || !historyDateRE.MatchString(anyText(rm["date"])) {
			return nil, &spec.Error{Msg: fmt.Sprintf("reference %q: a history record needs \"date\" as YYYY-MM-DD", where)}
		}
		var unknown []string
		for key := range rm {
			if key != "date" && key != "version_seen" && key != "note" {
				unknown = append(unknown, key)
			}
		}
		if len(unknown) > 0 {
			sort.Strings(unknown)
			return nil, &spec.Error{Msg: fmt.Sprintf("reference %q: history keys %s are not date, version_seen, note",
				where, strings.Join(unknown, ", "))}
		}
		out = append(out, map[string]any{
			"date":         anyText(rm["date"]),
			"version_seen": rm["version_seen"],
			"note":         anyText(rm["note"]),
		})
	}
	sort.SliceStable(out, func(i, j int) bool { return anyText(out[i]["date"]) < anyText(out[j]["date"]) })
	return out, nil
}

// Meta is the corpus header: schema, revision, declared subsystems. `revision`
// is the change-control knob.
func Meta(path string) (map[string]any, error) {
	raw, err := artifact.Decode(readFile(path))
	if err != nil {
		return nil, &spec.Error{Msg: fmt.Sprintf("%s: %v", path, err)}
	}
	doc := anyMap(raw)
	if anyText(doc["schema"]) != Schema {
		return nil, &spec.Error{Msg: fmt.Sprintf("%s: schema %s is not %q", path, pyfmt.PyRepr(doc["schema"]), Schema)}
	}
	revision, ok := pyInt(doc["revision"])
	if !ok || revision < 1 {
		return nil, &spec.Error{Msg: fmt.Sprintf("%s: \"revision\" must be an integer at least 1", path)}
	}
	declared := stringList(doc["subsystems"])
	if len(declared) == 0 {
		return nil, &spec.Error{Msg: fmt.Sprintf("%s: no \"subsystems\" list to validate the entries against", path)}
	}
	return map[string]any{"schema": Schema, "revision": revision, "subsystems": toAny(declared)}, nil
}

// gateIDs is every gate id the gate file defines, as a join key.
func gateIDs(gates any) map[string]bool {
	payload := anyMap(gates)
	if payload == nil {
		payload = anyMap(decodeFile(anyText(gates)))
	}
	out := map[string]bool{}
	for _, row := range anyList(payload["gates"]) {
		if id := anyText(anyMap(row)["id"]); id != "" {
			out[id] = true
		}
	}
	return out
}

func plural(count int, singular, plural string) string {
	if count == 1 {
		return fmt.Sprintf("%d %s", count, singular)
	}
	return fmt.Sprintf("%d %s", count, plural)
}

var singulars = map[string]string{
	"probes": "probe", "gates": "gate", "benches": "bench", "docs": "doc", "runbooks": "runbook",
}

// singular is `probes` -> `probe`, `benches` -> `bench`: the word a reader
// expects.
func singular(key string) string {
	if s, ok := singulars[key]; ok {
		return s
	}
	if strings.HasSuffix(key, "s") {
		return key[:len(key)-1]
	}
	return key
}

// brief is a list a terminal can show: the first `limit` names, then the count
// of the rest.
func brief(names []string, limit int) string {
	shown := strings.Join(names[:min(limit, len(names))], ", ")
	if len(names) > limit {
		return fmt.Sprintf("%s, +%d more", shown, len(names)-limit)
	}
	return shown
}

// Build resolves every citation against the tree, and names what stopped being
// enforced. A gap is an enforcement hole, in one of two directions.
func Build(entries []*Reference, gates any, root string, revision *int) map[string]any {
	base := root
	if base == "" {
		base = "."
	}
	gateSet := gateIDs(gates)
	resolved := []map[string]any{}
	var gaps []string
	bound := map[string][]string{}
	for _, e := range entries {
		present := map[string]any{}
		missing := map[string]any{}
		for _, key := range InternalKeys {
			names := e.Internal[key]
			var hits, absent []string
			for _, name := range names {
				if key == "gates" {
					if gateSet[name] {
						hits = append(hits, name)
					} else {
						absent = append(absent, name)
					}
				} else if fileExists(joinPath(base, name)) {
					hits = append(hits, name)
				} else {
					absent = append(absent, name)
				}
			}
			if len(hits) > 0 {
				present[key] = toAny(hits)
				bound[key] = append(bound[key], hits...)
			}
			if len(absent) > 0 {
				missing[key] = toAny(absent)
				for _, name := range absent {
					gaps = append(gaps, fmt.Sprintf("%s: %s %q is cited as the enforcement point and does not exist",
						e.ID, singular(key), name))
				}
			}
		}
		row := e.AsDict()
		row["resolution"] = map[string]any{"present": present, "missing": missing}
		row["verdict"] = "unknown"
		row["verdict_detail"] = "not fetched; `fab references --check` reads the source"
		row["fetched"] = nil
		resolved = append(resolved, row)
	}

	coverage := map[string]any{}
	subsystems := sortedUnique(subsystemSet(entries))
	for _, subsystem := range subsystems {
		var members []*Reference
		for _, e := range entries {
			if contains(e.Subsystems, subsystem) {
				members = append(members, e)
			}
		}
		ids := []string{}
		for _, e := range members {
			ids = append(ids, e.ID)
		}
		rows := map[string]any{"entries": toAny(ids)}
		for _, key := range InternalKeys {
			nameSet := map[string]bool{}
			for _, e := range members {
				for _, name := range e.Internal[key] {
					nameSet[name] = true
				}
			}
			live := []string{}
			for name := range nameSet {
				if key == "gates" {
					if gateSet[name] {
						live = append(live, name)
					}
				} else if contains(bound[key], name) {
					live = append(live, name)
				}
			}
			sort.Strings(live)
			rows[key] = toAny(live)
		}
		coverage[subsystem] = rows
		if len(anyList(rows["gates"])) == 0 {
			n := len(members)
			authority, verb := "authority", "describes"
			if n > 1 {
				authority, verb = "authorities", "describe"
			}
			gaps = append(gaps, fmt.Sprintf("%s: %d %s %s it and no gate judges it", subsystem, n, authority, verb))
		}
	}

	cited := map[string]bool{}
	for _, e := range entries {
		for _, name := range e.Internal["gates"] {
			cited[name] = true
		}
	}
	var uncited []string
	for name := range gateSet {
		if !cited[name] {
			uncited = append(uncited, name)
		}
	}
	sort.Strings(uncited)
	pinned := []string{}
	for _, e := range entries {
		if truthy(e.VersionSeen) {
			pinned = append(pinned, e.ID)
		}
	}
	sort.Strings(pinned)
	unchecked := []string{}
	for _, e := range entries {
		if !truthy(e.VersionSeen) {
			unchecked = append(unchecked, e.ID)
		}
	}
	sort.Strings(unchecked)

	publishers := map[string]bool{}
	for _, e := range entries {
		publishers[e.Publisher] = true
	}
	gatesCited := 0
	for name := range cited {
		if gateSet[name] {
			gatesCited++
		}
	}
	checks := append(checksFor(entries, coverage, gaps, pinned, len(gateSet)), revisionCheck(revision))
	verdicts := map[string]any{}
	for _, v := range Verdicts {
		verdicts[v] = 0
	}
	return map[string]any{
		"schema":        Schema,
		"revision":      revisionAny(revision),
		"root":          base,
		"entries":       toAny(resolved),
		"coverage":      coverage,
		"gaps":          toAny(gaps),
		"checks":        toAny(checks),
		"pinned":        toAny(pinned),
		"unchecked":     toAny(unchecked),
		"uncited_gates": toAny(uncited),
		"totals": map[string]any{
			"entries":       len(entries),
			"subsystems":    len(coverage),
			"publishers":    len(publishers),
			"gates_defined": len(gateSet),
			"gates_cited":   gatesCited,
			"uncited_gates": len(uncited),
			"gaps":          len(gaps),
			"pinned":        len(pinned),
			"verdicts":      verdicts,
		},
	}
}

// checksFor is the corpus's own gate report: same verdict words as `fab verify`.
func checksFor(entries []*Reference, coverage map[string]any, gaps []string, pinned []string, gateCount int) []map[string]any {
	subsystemGaps := 0
	for _, gap := range gaps {
		head := strings.SplitN(gap, ":", 2)[0]
		if _, ok := coverage[head]; ok && strings.Contains(gap, "no gate judges it") {
			subsystemGaps++
		}
	}
	dangling := len(gaps) - subsystemGaps
	unenforced := subsystemGaps
	publishers := map[string]bool{}
	for _, e := range entries {
		publishers[e.Publisher] = true
	}
	sizeVerdict := "warn"
	if len(entries) >= 12 {
		sizeVerdict = "pass"
	}
	pinsVerdict := "warn"
	if len(pinned) > 0 {
		pinsVerdict = "pass"
	}
	joinVerdict := "pass"
	if dangling > 0 {
		joinVerdict = "fail"
	}
	covVerdict := "pass"
	if unenforced > 0 {
		covVerdict = "fail"
	}
	return []map[string]any{
		{
			"id":      "corpus.size",
			"verdict": sizeVerdict,
			"detail": fmt.Sprintf("%d authorities across %d subsystems, %d publishers",
				len(entries), len(coverage), len(publishers)),
		},
		{
			"id":      "join.gates",
			"verdict": joinVerdict,
			"detail":  fmt.Sprintf("%d cited enforcement point(s) missing, of %d gates defined", dangling, gateCount),
		},
		{
			"id":      "coverage.gates",
			"verdict": covVerdict,
			"detail":  fmt.Sprintf("%d subsystem(s) cited with no gate behind them", unenforced),
		},
		{
			"id":      "pins.versions",
			"verdict": pinsVerdict,
			"detail": fmt.Sprintf("%d of %d authorities have a version an operator read; the rest are `unpinned`",
				len(pinned), len(entries)),
		},
		{
			"id":      "fetch.status",
			"verdict": "info",
			"detail":  "nothing fetched: every verdict is `unknown` until `--check` runs",
		},
	}
}

// revisionCheck is change control as a gate: a corpus nobody can number cannot
// be reviewed.
// revisionAny is the *int as the model carries it: the int, or nil.
func revisionAny(revision *int) any {
	if revision == nil {
		return nil
	}
	return *revision
}

func revisionCheck(revision *int) map[string]any {
	if revision == nil || *revision == 0 {
		return map[string]any{
			"id":      "corpus.revision",
			"verdict": "warn",
			"detail":  "no `revision` in the corpus: an edit is indistinguishable from a typo",
		}
	}
	return map[string]any{
		"id":      "corpus.revision",
		"verdict": "pass",
		"detail":  fmt.Sprintf("revision %d: edits are numbered, and the reason goes in CHANGELOG.md", *revision),
	}
}

// ---------------------------------------------------------------- fetch

var titleRE = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)

// versionMarkers are ordered by how specific the marker is: an RFC number is a
// version, a bare 4-digit year is not.
var versionMarkers = []*regexp.Regexp{
	regexp.MustCompile(`\bRFC\s*(\d{4})\b`),
	regexp.MustCompile(`(?i)\bversion[:\s]+([A-Za-z0-9][A-Za-z0-9._+\-]{1,32})`),
	regexp.MustCompile(`(?i)\brelease[:\s]+(\d{4}-\d{2}-\d{2})`),
	regexp.MustCompile(`(?i)\b((?:v?\d+)\.\d+(?:\.\d+){1,2})\b`),
}

var entities = []struct{ token, char string }{
	{"&amp;", "&"}, {"&lt;", "<"}, {"&gt;", ">"}, {"&#39;", "'"}, {"&quot;", "\""}, {"&nbsp;", " "},
}

func clean(text string) string {
	out := text
	for _, e := range entities {
		out = strings.ReplaceAll(out, e.token, e.char)
	}
	return strings.Join(strings.Fields(out), " ")
}

var urlRFCRE = regexp.MustCompile(`(?i)/rfc[-_]?(\d{4})\b`)

// VersionHint is the version a document states about itself, or nil when it
// states none. Three sources, in order of how well each can name *this*
// document: the title, the canonical locator, then the body.
func VersionHint(text string, title *string, url *string) *string {
	element := title
	if element == nil {
		element = titleOf(text)
	}
	for _, source := range []*string{element, url} {
		if source == nil {
			continue
		}
		if found := marker(*source); found != nil {
			return found
		}
	}
	if url != nil {
		if locator := urlRFCRE.FindStringSubmatch(*url); locator != nil {
			hint := "RFC " + locator[1]
			return &hint
		}
	}
	if found := marker(text); found != nil {
		return found
	}
	if element != nil && *element != "" {
		runes := []rune(*element)
		if len(runes) > 120 {
			runes = runes[:120]
		}
		out := string(runes)
		return &out
	}
	return nil
}

// titleOf is the `<title>` element of a page, entity-cleaned and
// whitespace-collapsed.
func titleOf(text string) *string {
	found := titleRE.FindStringSubmatch(text)
	if found == nil {
		return nil
	}
	out := clean(found[1])
	return &out
}

// marker is the first version marker in one string, normalized (`7348` ->
// `RFC 7348`).
func marker(source string) *string {
	if source == "" {
		return nil
	}
	for index, pattern := range versionMarkers {
		match := pattern.FindStringSubmatch(source)
		if match != nil {
			found := strings.TrimSpace(match[1])
			if index == 0 {
				found = "RFC " + found
			}
			return &found
		}
	}
	return nil
}

// Fetch reads one authority over https and reports what it says about itself:
// one GET, a bounded read, no writes, no cookies.
func Fetch(url string, timeout int) map[string]any {
	if !strings.HasPrefix(url, "https://") {
		return map[string]any{"ok": false, "url": url, "reason": fmt.Sprintf("refusing a non-https url: %s", url)}
	}
	client := &http.Client{Timeout: time.Duration(timeout) * time.Second}
	request, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return map[string]any{"ok": false, "url": url, "reason": err.Error()}
	}
	request.Header.Set("User-Agent", UserAgent)
	request.Header.Set("Accept", "*/*")
	response, err := client.Do(request)
	if err != nil {
		reason := err.Error()
		if os.IsTimeout(err) {
			reason = "TimeoutError: " + err.Error()
		}
		return map[string]any{"ok": false, "url": url, "reason": reason}
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(response.Body, FetchCapBytes))
	text := string(body)
	status := response.StatusCode
	if status >= 400 {
		return map[string]any{"ok": false, "url": url, "status": status, "reason": fmt.Sprintf("HTTP %d", status)}
	}
	var foundTitle *string
	if title := titleRE.FindStringSubmatch(text); title != nil {
		cleaned := clean(title[1])
		runes := []rune(cleaned)
		if len(runes) > 120 {
			runes = runes[:120]
		}
		short := string(runes)
		foundTitle = &short
	}
	final := url
	if response.Request != nil && response.Request.URL != nil {
		final = response.Request.URL.String()
	}
	etag := response.Header.Get("ETag")
	lastModified := response.Header.Get("Last-Modified")
	var etagAny, lmAny any
	if etag != "" {
		etagAny = etag
	}
	if lastModified != "" {
		lmAny = lastModified
	}
	var version any
	if hint := VersionHint(text, foundTitle, &final); hint != nil {
		version = *hint
	}
	return map[string]any{
		"ok":            true,
		"url":           final,
		"status":        status,
		"version":       version,
		"title":         derefStr(foundTitle),
		"etag":          etagAny,
		"last_modified": lmAny,
		"bytes":         len(body),
		"reason":        nil,
	}
}

// sameVersion: `RFC 7348` == `rfc 7348`; `7348 (May 2014)` contains `7348`.
func sameVersion(found, pinned string) bool {
	left := strings.Join(strings.Fields(strings.ToLower(found)), " ")
	right := strings.Join(strings.Fields(strings.ToLower(pinned)), " ")
	return left == right || strings.Contains(right, left) || strings.Contains(left, right)
}

// Compare is one entry's freshness verdict, and the sentence that explains it.
func Compare(versionSeen any, observed map[string]any) (string, string) {
	if observed == nil {
		return "unknown", "not fetched; run `fab references --check` to read the source"
	}
	if !truthy(observed["ok"]) {
		reason := anyText(observed["reason"])
		if reason == "" {
			reason = "the fetch failed"
		}
		return "unknown", fmt.Sprintf("not fetched: %s", reason)
	}
	found := anyText(observed["version"])
	if !truthy(versionSeen) {
		states := found
		if states == "" {
			states = "no version string"
		}
		return "unpinned", fmt.Sprintf("the source states %s; nothing is recorded to compare", states)
	}
	if found == "" {
		return "unknown", fmt.Sprintf("the source states no version string; the pin says %s", anyText(versionSeen))
	}
	if sameVersion(found, anyText(versionSeen)) {
		return "current", fmt.Sprintf("the source states %s, matching the pin", found)
	}
	return "stale", fmt.Sprintf("the source states %s; this repo is written against %s", found, anyText(versionSeen))
}

func offline(url string, _ int) map[string]any {
	return map[string]any{"ok": false, "url": url, "reason": "--offline: no network was asked for"}
}

// Check stamps every entry with a freshness verdict; the input model is not
// mutated.
func Check(model map[string]any, fetcher Fetcher, timeout int, offlineFlag bool) map[string]any {
	gather := Fetch
	if offlineFlag {
		gather = offline
	} else if fetcher != nil {
		gather = fetcher
	}
	out := deepCopy(model).(map[string]any)
	tally := map[string]int{}
	for _, row := range anyList(out["entries"]) {
		entry := anyMap(row)
		url := anyText(entry["url"])
		observed := gather(url, timeout)
		if _, ok := observed["url"]; !ok {
			observed["url"] = url
		}
		verdict, detail := Compare(entry["version_seen"], observed)
		entry["verdict"] = verdict
		entry["verdict_detail"] = detail
		entry["fetched"] = observed
		tally[verdict]++
	}
	verdicts := map[string]any{}
	for _, v := range Verdicts {
		verdicts[v] = tally[v]
	}
	anyMap(out["totals"])["verdicts"] = verdicts
	fetched := 0
	for _, n := range tally {
		fetched += n
	}
	parts := []string{}
	for _, v := range Verdicts {
		parts = append(parts, fmt.Sprintf("%s %d", v, tally[v]))
	}
	statusVerdict := "warn"
	if tally["current"] > 0 {
		statusVerdict = "pass"
	}
	for _, row := range anyList(out["checks"]) {
		check := anyMap(row)
		if anyText(check["id"]) != "fetch.status" {
			continue
		}
		check["verdict"] = statusVerdict
		check["detail"] = fmt.Sprintf("%d source(s) fetched: %s", fetched, strings.Join(parts, ", "))
	}
	return out
}

// Search is the authorities whose subject matches every word of `term`.
func Search(model map[string]any, term string) []map[string]any {
	words := strings.Fields(strings.ToLower(term))
	entries := anyList(model["entries"])
	if len(words) == 0 {
		out := make([]map[string]any, 0, len(entries))
		for _, row := range entries {
			out = append(out, anyMap(row))
		}
		return out
	}
	rows := []map[string]any{}
	for _, row := range entries {
		entry := anyMap(row)
		haystackParts := []string{
			anyText(entry["id"]), anyText(entry["title"]), anyText(entry["publisher"]),
			anyText(entry["kind"]), anyText(entry["claim"]),
		}
		haystackParts = append(haystackParts, stringList(entry["subsystems"])...)
		haystackParts = append(haystackParts, stringList(entry["keywords"])...)
		resolution := anyMap(entry["resolution"])
		if resolution != nil {
			haystackParts = append(haystackParts, stringList(anyMap(resolution["present"])["gates"])...)
		}
		haystack := strings.ToLower(strings.Join(haystackParts, " "))
		match := true
		for _, word := range words {
			if !strings.Contains(haystack, word) {
				match = false
				break
			}
		}
		if match {
			rows = append(rows, entry)
		}
	}
	return rows
}

// Summarize is one line, the way `fab model` and `fab sw` open their reports.
func Summarize(model map[string]any) string {
	totals := anyMap(model["totals"])
	verdicts := anyMap(totals["verdicts"])
	var parts []string
	for _, key := range Verdicts {
		if toInt(verdicts[key]) != 0 {
			parts = append(parts, fmt.Sprintf("%s %d", key, toInt(verdicts[key])))
		}
	}
	tail := "verdicts: none, nothing fetched"
	if len(parts) > 0 {
		tail = "verdicts: " + strings.Join(parts, ", ")
	}
	return fmt.Sprintf("%d authorities over %d subsystems; %d/%d gates cited, %d with no authority; %d gap(s); %s",
		toInt(totals["entries"]), toInt(totals["subsystems"]), toInt(totals["gates_cited"]),
		toInt(totals["gates_defined"]), toInt(totals["uncited_gates"]), toInt(totals["gaps"]), tail)
}

// Describe is the terminal view: the checks, the per-subsystem coverage, and
// the gaps.
func Describe(model map[string]any) string {
	lines := []string{Summarize(model)}
	for _, row := range anyList(model["checks"]) {
		check := anyMap(row)
		lines = append(lines, fmt.Sprintf("  %-5s %s: %s", anyText(check["verdict"]), anyText(check["id"]), anyText(check["detail"])))
	}
	for _, subsystem := range sortedStringKeys(anyMap(model["coverage"])) {
		row := anyMap(anyMap(model["coverage"])[subsystem])
		var channels []string
		for _, key := range InternalKeys {
			names := stringList(row[key])
			if len(names) == 0 {
				continue
			}
			channels = append(channels, fmt.Sprintf("%s[%s]", plural(len(names), singular(key), key), brief(names, 8)))
		}
		lines = append(lines, fmt.Sprintf("  %-14s %3d authorities  %3d gates  %s",
			subsystem, len(stringList(row["entries"])), len(stringList(row["gates"])), strings.Join(channels, ", ")))
	}
	for _, gap := range stringList(model["gaps"]) {
		lines = append(lines, fmt.Sprintf("  gap   %s", gap))
	}
	return strings.Join(lines, "\n")
}

// cell is a markdown table cell: no pipes, no newlines.
func cell(text string) string {
	return strings.ReplaceAll(strings.Join(strings.Fields(text), " "), "|", `\|`)
}

// internalCell is the internal process behind one authority, with anything
// missing shouted.
func internalCell(row map[string]any) string {
	resolution := anyMap(row["resolution"])
	present := anyMap(resolution["present"])
	missing := anyMap(resolution["missing"])
	var parts []string
	for _, key := range InternalKeys {
		names := stringList(present[key])
		if len(names) == 0 {
			continue
		}
		shown := make([]string, 0, min(4, len(names)))
		for _, name := range names[:min(4, len(names))] {
			shown = append(shown, fmt.Sprintf("`%s`", cell(name)))
		}
		more := ""
		if len(names) > 4 {
			more = fmt.Sprintf(" +%d", len(names)-4)
		}
		parts = append(parts, fmt.Sprintf("%s: %s%s", singular(key), strings.Join(shown, ", "), more))
	}
	for _, key := range InternalKeys {
		names := stringList(missing[key])
		if len(names) == 0 {
			continue
		}
		cells := make([]string, 0, len(names))
		for _, name := range names {
			cells = append(cells, fmt.Sprintf("`%s`", cell(name)))
		}
		parts = append(parts, "**missing "+strings.Join(cells, ", ")+"**")
	}
	return strings.Join(parts, "<br>")
}

// RenderMarkdown is the committed page: `fab references --out
// docs/references.md` writes exactly this.
func RenderMarkdown(model map[string]any) string {
	totals := anyMap(model["totals"])
	verdicts := anyMap(totals["verdicts"])
	lines := []string{
		"# Reference architectures, and where this tool enforces them",
		"",
		"Every threshold in `config/gates.json` is an assertion about how silicon and",
		"protocols behave, and those assertions come from somewhere: a vendor reference",
		"architecture, an RFC, a driver's documentation. This page is the ledger of that",
		"debt — each authority, the version this repo was written against, and the probe,",
		"gate, bench, doc and runbook that implement it.",
		"",
		fmt.Sprintf("%d authorities from %d publishers over %d subsystems. %d of %d gates are cited by at least one authority.",
			toInt(totals["entries"]), toInt(totals["publishers"]), toInt(totals["subsystems"]),
			toInt(totals["gates_cited"]), toInt(totals["gates_defined"])),
		"",
		"This page is a generated artifact: `fab references --out docs/references.md` writes it from `config/references.json` plus the tree, and the test suite fails when the committed copy is not what the code produces. The corpus is the file, not this page.",
		"",
		"## The four freshness verdicts",
		"",
		"| verdict | meaning |",
		"|---|---|",
		"| `current` | the fetched source states the version this repo was written against |",
		"| `stale` | the fetched source states a different version: the threshold may be folklore |",
		"| `unknown` | nothing was fetched, or the source states no version — this is the default, and it is never `current` |",
		"| `unpinned` | the source was read, and no `version_seen` has been recorded to compare it with |",
		"",
		fmt.Sprintf("Last tally: current %d, stale %d, unknown %d, unpinned %d.",
			toInt(verdicts["current"]), toInt(verdicts["stale"]), toInt(verdicts["unknown"]), toInt(verdicts["unpinned"])),
		"",
		"## Refreshing the ledger",
		"",
		"```sh",
		"fab references                       # coverage and gaps, no network",
		"fab references --search vxlan        # the authorities on one subject",
		"fab references --check               # fetch every source, print a verdict per entry",
		"fab references --check --offline     # what a machine with no egress reports: all unknown",
		"fab references --json                # the model payload",
		"fab references --out docs/references.md   # regenerate this page",
		"```",
		"",
		"`--check` reads only: one GET per source, `--timeout` seconds each, https only, and nothing is written. A newer source is not an outage; it is a review item. When you have read it, record what it says in `version_seen` and `checked_on` in `config/references.json` — the tool deliberately does not edit its own corpus.",
		"",
	}

	revisionLine := fmt.Sprintf("The corpus is under change control: `schema: %s`, **revision %v**.", Schema, model["revision"])
	if !truthy(model["revision"]) {
		revisionLine = fmt.Sprintf("The corpus records no `revision` (`schema: %s`): change control is off, and nobody can tell an edit from a typo.", Schema)
	}
	lines = append(lines,
		"## Corpus revision and change log",
		"",
		revisionLine,
		"",
		"Bump `revision` in the same commit as any edit to `config/references.json`, and put the reason in `CHANGELOG.md`: a corpus edited twenty times that is still revision 1 is a corpus nobody can review, and a threshold nobody can attribute is folklore.",
		"",
		"A pin's audit trail is the entry's `history`: the date the source was read, the version recorded, and why it moved. `--check` prints the fetch; the corpus records what was accepted.",
		"",
		"| authority | pinned | first recorded | the history |",
		"|---|---|---|---|",
	)
	tracked := []map[string]any{}
	for _, row := range anyList(model["entries"]) {
		entry := anyMap(row)
		if len(stringList(entry["history"])) > 0 {
			tracked = append(tracked, entry)
		}
	}
	for _, entry := range tracked {
		pinned := "_unpinned_"
		if truthy(entry["version_seen"]) {
			pinned = fmt.Sprintf("`%s`", cell(anyText(entry["version_seen"])))
		}
		var trail []string
		for _, h := range anyList(entry["history"]) {
			row := anyMap(h)
			version := anyText(row["version_seen"])
			if version == "" {
				version = "unpinned"
			}
			trail = append(trail, fmt.Sprintf("%s: `%s` — %s", anyText(row["date"]), cell(version), cell(anyText(row["note"]))))
		}
		lines = append(lines, fmt.Sprintf("| `%s` | %s | %s | %s |",
			cell(anyText(entry["id"])), pinned, anyText(anyMap(anyList(entry["history"])[0])["date"]), strings.Join(trail, "<br>")))
	}
	if len(tracked) == 0 {
		lines = append(lines, "| — | — | — | _no pin recorded yet: every authority is `unpinned`_ |")
	}
	lines = append(lines,
		"",
		fmt.Sprintf("%d of %d authorities carry a pin history; the other %d have never been read, so a fetch has nothing to compare against.",
			len(tracked), toInt(totals["entries"]), toInt(totals["entries"])-len(tracked)),
		"",
		"## Gaps: cited authority, no enforcement",
		"",
	)
	if len(stringList(model["gaps"])) > 0 {
		for _, gap := range stringList(model["gaps"]) {
			lines = append(lines, "- "+gap)
		}
	} else {
		lines = append(lines,
			"None. Every authority is bound to a gate that exists in `config/gates.json`, every bound path exists in the tree, and every subsystem cited is judged by at least one gate.")
	}
	lines = append(lines,
		"",
		"A gap is a rename or a deletion the corpus has not followed: the citation kept looking authoritative after the code stopped enforcing it. `fab references` exits non-zero for one, and `ci/run_local.sh` runs it for exactly that reason.",
		"",
	)
	byID := map[string]map[string]any{}
	for _, row := range anyList(model["entries"]) {
		entry := anyMap(row)
		byID[anyText(entry["id"])] = entry
	}
	for _, subsystem := range sortedStringKeys(anyMap(model["coverage"])) {
		row := anyMap(anyMap(model["coverage"])[subsystem])
		lines = append(lines,
			fmt.Sprintf("## %s", subsystem),
			"",
			fmt.Sprintf("%s; %s, %s, %s, %s, %s.",
				plural(len(stringList(row["entries"])), "authority", "authorities"),
				plural(len(stringList(row["gates"])), "gate", "gates"),
				plural(len(stringList(row["probes"])), "probe", "probes"),
				plural(len(stringList(row["benches"])), "bench", "benches"),
				plural(len(stringList(row["docs"])), "doc", "docs"),
				plural(len(stringList(row["runbooks"])), "runbook", "runbooks")),
			"",
			"| authority | kind | pinned | fetch | the claim it makes | enforced by |",
			"|---|---|---|---|---|---|",
		)
		for _, name := range stringList(row["entries"]) {
			entry := byID[name]
			pinned := "_unpinned_"
			if truthy(entry["version_seen"]) {
				pinned = fmt.Sprintf("`%s`", cell(anyText(entry["version_seen"])))
			}
			lines = append(lines, fmt.Sprintf(
				"| [`%s` — %s](%s) | %s | %s | **%s** — %s | %s | %s |",
				cell(anyText(entry["id"])), cell(anyText(entry["title"])), anyText(entry["url"]),
				anyText(entry["kind"]), pinned, anyText(entry["verdict"]), cell(anyText(entry["verdict_detail"])),
				cell(anyText(entry["claim"])), internalCell(entry)))
		}
		lines = append(lines, "")
	}
	lines = append(lines, "## Gates with no external authority", "")
	if len(stringList(model["uncited_gates"])) > 0 {
		lines = append(lines,
			fmt.Sprintf("%d gate(s) judge a measurement no authority on this page cites. They are not wrong; they are unfalsifiable by a document, which is the kind of threshold that quietly becomes taste:",
				len(stringList(model["uncited_gates"]))),
			"")
		for _, name := range stringList(model["uncited_gates"]) {
			lines = append(lines, fmt.Sprintf("- `%s`", name))
		}
	} else {
		lines = append(lines, "None: every gate in `config/gates.json` is cited by at least one authority.")
	}
	lines = append(lines, "", "## Pinned by an operator", "")
	if len(stringList(model["pinned"])) > 0 {
		names := make([]string, 0, len(stringList(model["pinned"])))
		for _, name := range stringList(model["pinned"]) {
			names = append(names, fmt.Sprintf("`%s`", name))
		}
		lines = append(lines,
			fmt.Sprintf("%d of %d authorities carry a version a human read (`version_seen`, `checked_on`): %s.",
				len(stringList(model["pinned"])), toInt(totals["entries"]), strings.Join(names, ", ")),
			"",
			fmt.Sprintf("The other %d are `unpinned`: `--check` reports what the source says, and a human decides whether the repo agrees.",
				len(stringList(model["unchecked"]))))
	} else {
		lines = append(lines, fmt.Sprintf("No authority is pinned yet: all %d report `unpinned` after a fetch. Read `fab references --check`, then record the versions you agree with.",
			toInt(totals["entries"])))
	}
	lines = append(lines, "")
	return strings.Join(lines, "\n")
}

// ---------------------------------------------------------------- helpers

func readFile(path string) []byte {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return raw
}

func decodeFile(path string) any {
	raw := readFile(path)
	if raw == nil {
		return nil
	}
	v, err := artifact.Decode(raw)
	if err != nil {
		return nil
	}
	return v
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func joinPath(base, name string) string {
	if base == "." || base == "" {
		return name
	}
	return base + "/" + name
}

func anyText(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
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
	out := []string{}
	for _, item := range anyList(v) {
		out = append(out, anyText(item))
	}
	return out
}

func toAny[V any](strs []V) []any {
	out := make([]any, 0, len(strs))
	for _, s := range strs {
		out = append(out, s)
	}
	return out
}

func toInt(v any) int {
	switch t := v.(type) {
	case int:
		return t
	case int64:
		return int(t)
	case float64:
		return int(t)
	case string:
		n, _ := strconv.Atoi(t)
		return n
	}
	return 0
}

// pyInt is Python's isinstance(x, int) and not isinstance(x, bool), for a
// decoded payload where integers are json.Number.
func pyInt(v any) (int, bool) {
	switch t := v.(type) {
	case int:
		return t, true
	case int64:
		return int(t), true
	default:
		s := anyText(v)
		if s == "" || strings.ContainsAny(s, ".eE") {
			return 0, false
		}
		n, err := strconv.Atoi(s)
		return n, err == nil
	}
}

// truthy is Python's bool() of a decoded value: nil, "", 0, [] and {} are
// false.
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
	case int64:
		return t != 0
	case float64:
		return t != 0
	case []any:
		return len(t) > 0
	case []string:
		return len(t) > 0
	case map[string]any:
		return len(t) > 0
	default:
		return true
	}
}

func contains(list []string, v string) bool {
	for _, item := range list {
		if item == v {
			return true
		}
	}
	return false
}

func derefStr(s *string) any {
	if s == nil {
		return nil
	}
	return *s
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func deepCopy(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			out[k] = deepCopy(val)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, val := range t {
			out[i] = deepCopy(val)
		}
		return out
	case []map[string]any:
		out := make([]map[string]any, len(t))
		for i, val := range t {
			out[i] = deepCopy(val).(map[string]any)
		}
		return out
	case []string:
		out := make([]string, len(t))
		copy(out, t)
		return out
	default:
		return v
	}
}

func subsystemSet(entries []*Reference) []string {
	set := map[string]bool{}
	for _, e := range entries {
		for _, name := range e.Subsystems {
			set[name] = true
		}
	}
	return sortedStrings(set)
}

func sortedStrings(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sortedUnique(list []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, item := range list {
		if !seen[item] {
			seen[item] = true
			out = append(out, item)
		}
	}
	return out
}

func sortedStringKeys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
