// Package commission is the exec gate: a handoff package, and the
// verification that answers "it's done".
//
// Two roles, deliberately separated. The claimant builds the fabric and
// asserts it is complete: they fill the checklist, sign a claim, and point at
// the run directory that proves it. The verifier re-measures: verify does not
// trust a single number in the claim — it opens a fresh run against the live
// targets, re-evaluates every gate, re-runs the benchmark twice, compares both
// against the accepted baseline within tolerance, and requires every required
// checklist item to have evidence whose SHA-256 matches the claim.
//
// A claim is only accepted when the live fabric agrees with it. "Complete" is
// a measurement, not a sentence.
//
// Tamper evidence: a signed claim is an HMAC-SHA256 over its canonical JSON,
// keyed by FABRIC_SIGNING_KEY. Without the key a claim is recorded and
// reported as unsigned, and verify degrades its own confidence rather than
// pretending to authenticate it.
package commission

import (
	"archive/tar"
	"compress/gzip"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/sk1nt/fade-fabric/internal/artifact"
	"github.com/sk1nt/fade-fabric/internal/collect"
	"github.com/sk1nt/fade-fabric/internal/gates"
)

const (
	ScopeSchema     = "fade-fabric.scope.v1"
	ChecklistSchema = "fade-fabric.checklist.v1"
	AcceptSchema    = "fade-fabric.accept.v1"
	ClaimSchema     = "fade-fabric.claim.v1"
	VerifySchema    = "fade-fabric.verify.v1"
)

// PackageFiles is the exact set the bundle carries, in order.
var PackageFiles = []string{"scope.json", "checklist.json", "acceptance.json", "SCOPE.md", "HOWTO.md"}

// Verdicts is the closed set a verify may land on.
var Verdicts = []string{"accepted", "incomplete", "rejected"}

// ExitCodes maps a verdict to the process exit code the CLI contract names.
var ExitCodes = map[string]int{"accepted": 0, "incomplete": 1, "rejected": 2}

// Collector is the live re-measurement, injected so verify is testable
// without a fabric. It must write facts/overlay/topo/metrics for the scope's
// targets and return {"metrics": {target: {metric: value}}, "runs":
// {target: "day/runid"}}.
type Collector func(scope map[string]any, layout collect.Layout) (map[string]any, error)

// BenchRunner re-runs the witness benchmark for one target and returns the
// samples, each a dict keyed by the acceptance metric name.
type BenchRunner func(scope map[string]any, target string) []map[string]any

// SHA256File hashes a file the way the claim does: the whole file, in 64 KiB
// blocks, hex digest.
func SHA256File(path string) (string, error) {
	fh, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer fh.Close()
	digest := sha256.New()
	if _, err := io.Copy(digest, fh); err != nil {
		return "", err
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}

// Canonical is the byte form a claim is signed over:
// json.dumps(payload, sort_keys=True, separators=(",", ":")).
func Canonical(payload any) ([]byte, error) { return artifact.Compact(payload) }

// dumps is json.dumps(value, sort_keys=True) with the default separators.
func dumps(value any) (string, error) {
	b, err := artifact.Dumps(value)
	return string(b), err
}

// --------------------------------------------------------------------------- scope

// Scope is the package's declaration of what is being commissioned.
type Scope struct {
	Site          string         `json:"site"`
	Fabric        string         `json:"fabric"`
	Description   string         `json:"description"`
	Targets       []string       `json:"targets"`
	GatesProfile  string         `json:"gates_profile"`
	Pinned        map[string]any `json:"pinned"`
	Expected      map[string]any `json:"expected"`
	BurninMinutes int            `json:"burnin_minutes"`
	WitnessRuns   int            `json:"witness_runs"`
	BaselineRun   any            `json:"baseline_run"`
	CreatedAt     string         `json:"created_at"`
}

// ToDict is the scope.json payload: the schema plus every field.
func (s Scope) ToDict() map[string]any {
	targets := make([]any, 0, len(s.Targets))
	for _, name := range s.Targets {
		targets = append(targets, name)
	}
	pinned := s.Pinned
	if pinned == nil {
		pinned = map[string]any{}
	}
	expected := s.Expected
	if expected == nil {
		expected = map[string]any{}
	}
	return map[string]any{
		"schema":         ScopeSchema,
		"site":           s.Site,
		"fabric":         s.Fabric,
		"description":    s.Description,
		"targets":        targets,
		"gates_profile":  s.GatesProfile,
		"pinned":         pinned,
		"expected":       expected,
		"burnin_minutes": s.BurninMinutes,
		"witness_runs":   s.WitnessRuns,
		"baseline_run":   s.BaselineRun,
		"created_at":     s.CreatedAt,
	}
}

// LoadScope reads scope.json and refuses a package that is not one: the wrong
// schema, or a scope missing site, targets or gates_profile.
func LoadScope(packageDir string) (map[string]any, error) {
	raw, err := readJSON(filepath.Join(packageDir, "scope.json"))
	if err != nil {
		return nil, err
	}
	if anyText(raw["schema"]) != ScopeSchema {
		return nil, fmt.Errorf("%s: scope.json schema must be %s", packageDir, ScopeSchema)
	}
	for _, key := range []string{"site", "targets", "gates_profile"} {
		if !truthy(raw[key]) {
			return nil, fmt.Errorf("%s: scope.json needs %s", packageDir, key)
		}
	}
	return raw, nil
}

// RenderScopeMarkdown is the page a human reads, signs, and forwards.
func RenderScopeMarkdown(scope, checklist, accept map[string]any) (string, error) {
	items := anyList(checklist["items"])
	var required []map[string]any
	for _, item := range items {
		row := anyMap(item)
		if !rowHas(row, "required") || truthy(row["required"]) {
			required = append(required, row)
		}
	}
	pinnedText, err := dumps(orMap(scope["pinned"]))
	if err != nil {
		return "", err
	}
	lines := []string{
		fmt.Sprintf("# Commissioning: %s", anyText(scope["site"])),
		"",
		anyText(scope["description"]),
		"",
		fmt.Sprintf("- fabric: `%s`", anyText(scope["fabric"])),
		fmt.Sprintf("- targets in scope (%d): %s", len(anyList(scope["targets"])), strings.Join(textList(scope["targets"]), ", ")),
		fmt.Sprintf("- gate profile: `%s`  (%d gates must pass, %d must not skip)",
			anyText(scope["gates_profile"]), len(anyList(accept["must_pass"])), len(anyList(accept["must_not_skip"]))),
		fmt.Sprintf("- burn-in: %d min, %d witness runs", toInt(scope["burnin_minutes"]), toInt(scope["witness_runs"])),
		fmt.Sprintf("- baseline run: `%s`", orDefault(anyText(scope["baseline_run"]), "to be established by the first accepted verify")),
		fmt.Sprintf("- pinned provenance: %s", pinnedText),
		"",
		"## What is being claimed",
		"",
		fmt.Sprintf("%d required items. Each item names the evidence artifact that closes it and the", len(required)),
		"gates that must be green in the verifier's own fresh run.",
		"",
		"| # | item | phase | owner | evidence | gates |",
		"| - | ---- | ----- | ----- | -------- | ----- |",
	}
	for _, item := range items {
		row := anyMap(item)
		gateText := strings.Join(textList(row["gates"]), ", ")
		if gateText == "" {
			gateText = "-"
		}
		evidenceText := strings.Join(textList(row["evidence"]), ", ")
		if evidenceText == "" {
			evidenceText = "-"
		}
		owner := anyText(row["owner"])
		if owner == "" {
			owner = "-"
		}
		lines = append(lines, fmt.Sprintf("| %s | %s | %s | %s | %s | %s |",
			anyText(row["id"]), anyText(row["text"]), anyText(row["phase"]), owner, evidenceText, gateText))
	}
	lines = append(lines,
		"",
		"## Rules of this gate",
		"",
		"- `skip` never counts as done. Acceptance names the gates that must not skip.",
		"- The verifier re-measures; a number in a claim is an assertion, not evidence.",
		"- Benchmarks must reproduce within tolerance across the required witness runs.",
		"- Required items with no evidence artifact leave the verdict `incomplete`.",
		"- Burn-in must show zero throttle events and zero Xid errors in the soak window.",
		"- A signed claim without `FABRIC_SIGNING_KEY` is recorded as `unsigned` and reported as such.",
	)
	return strings.Join(lines, "\n") + "\n", nil
}

// RenderHowTo is the handoff's command sheet. The site names the package; the
// phases take --targets, so a --site on a phase line would be a command the
// CLI rejects at the first line.
func RenderHowTo(scope map[string]any) string {
	site := anyText(scope["site"])
	targets := strings.Join(textList(scope["targets"]), ",")
	if targets == "" {
		targets = "<targets>"
	}
	witness := toInt(scope["witness_runs"])
	if witness == 0 {
		witness = 2
	}
	burnin := toInt(scope["burnin_minutes"])
	if burnin == 0 {
		burnin = 30
	}
	return fmt.Sprintf(
		"# Commands for %s\n"+
			"\n"+
			"Claimant side:\n"+
			"\n"+
			"```sh\n"+
			"fab run --targets %s --to verify       # census, map, gate\n"+
			"fab bench --targets %s --collectives allreduce,allgather\n"+
			"fab burnin --targets %s --minutes %d\n"+
			"fab exec checklist --site %s --item <id> --done --owner <you> --note \"what you saw\"\n"+
			"FABRIC_SIGNING_KEY=... fab exec sign --site %s --claimant <you> --note \"all items closed\"\n"+
			"```\n"+
			"\n"+
			"Verifier side (run it yourself; do not accept a pasted transcript):\n"+
			"\n"+
			"```sh\n"+
			"FABRIC_SIGNING_KEY=... fab exec verify --site %s\n"+
			"echo $?   # 0 accepted, 1 incomplete, 2 rejected, 3 verification could not run\n"+
			"```\n"+
			"\n"+
			"The verifier opens a fresh run, re-evaluates gates, runs the benchmark\n"+
			"%d times, and diffs the metrics against the accepted baseline.\n",
		site, targets, targets, targets, burnin, site, site, site, witness)
}

// ----------------------------------------------------------------------- checklist

// NewChecklist validates every item carries id, text and phase.
func NewChecklist(items []map[string]any) (map[string]any, error) {
	for _, item := range items {
		for _, key := range []string{"id", "text", "phase"} {
			if _, ok := item[key]; !ok {
				return nil, fmt.Errorf("checklist item %v needs %s", item, key)
			}
		}
	}
	if items == nil {
		items = []map[string]any{}
	}
	generic := make([]any, len(items))
	for i, item := range items {
		generic[i] = item
	}
	return map[string]any{"schema": ChecklistSchema, "items": generic}, nil
}

// MarkItem closes or reopens one checklist item, recording owner, note and
// evidence. Evidence is deduplicated in the order it was first seen.
func MarkItem(checklist map[string]any, itemID string, done bool, owner, note string, evidence []string) (map[string]any, error) {
	items := anyList(checklist["items"])
	for _, raw := range items {
		item := anyMap(raw)
		if anyText(item["id"]) != itemID {
			continue
		}
		if done {
			item["status"] = "done"
		} else {
			item["status"] = "open"
		}
		if owner != "" {
			item["owner"] = owner
		}
		if note != "" {
			item["note"] = note
		}
		if len(evidence) > 0 {
			seen := map[string]bool{}
			var merged []string
			for _, name := range append(textList(item["evidence"]), evidence...) {
				if !seen[name] {
					seen[name] = true
					merged = append(merged, name)
				}
			}
			item["evidence"] = anyOf(merged)
		}
		item["changed_at"] = collect.UTCNow()
		return checklist, nil
	}
	return nil, fmt.Errorf("no checklist item %q", itemID)
}

// ChecklistProgress is the one-screen count of what is closed and what is not.
func ChecklistProgress(checklist map[string]any) map[string]any {
	items := anyList(checklist["items"])
	var required []map[string]any
	done, requiredDone := 0, 0
	var openRequired []string
	for _, raw := range items {
		item := anyMap(raw)
		isRequired := !rowHas(item, "required") || truthy(item["required"])
		if isRequired {
			required = append(required, item)
		}
		if anyText(item["status"]) == "done" {
			done++
			if isRequired {
				requiredDone++
			}
		} else if isRequired {
			openRequired = append(openRequired, anyText(item["id"]))
		}
	}
	if openRequired == nil {
		openRequired = []string{}
	}
	return map[string]any{
		"total":         len(items),
		"required":      len(required),
		"done":          done,
		"required_done": requiredDone,
		"open_required": anyOf(openRequired),
	}
}

// ----------------------------------------------------------------------- acceptance

// DefaultAcceptance is the contract: what "complete" means, in metric terms.
func DefaultAcceptance(gatesProfile string) map[string]any {
	if gatesProfile == "" {
		gatesProfile = "fabric"
	}
	return map[string]any{
		"schema":        AcceptSchema,
		"gates_profile": gatesProfile,
		"must_pass":     []string{},
		"must_not_skip": []string{},
		"overlay_checks_must_not_fail": []string{
			"overlay.anycast_gateway_mac",
			"overlay.tenant_vtep_membership",
			"overlay.rt_advertised",
			"overlay.vni_not_reserved",
			"overlay.dstport_uniform",
		},
		"bench": []map[string]any{
			{
				"id":            "collective_busbw",
				"metric":        "bench.min_busbw_gbps",
				"min_value":     0.0,
				"tolerance_pct": 15.0,
			},
		},
		"burnin": map[string]any{"minutes_min": 30, "max_gpu_temp_c": 90, "throttle_events_max": 0, "xid_max": 0},
		"drift":  map[string]any{"tolerance_pct": 10.0, "metrics": []string{}},
	}
}

// ----------------------------------------------------------------------------- claim

// Sign is the HMAC-SHA256 of the claim's canonical JSON. Without a key the
// claim is recorded as "unsigned", never as authenticated.
func Sign(payload map[string]any, key string) (string, error) {
	secret := key
	if secret == "" {
		secret = os.Getenv("FABRIC_SIGNING_KEY")
	}
	if secret == "" {
		return "unsigned", nil
	}
	body, err := Canonical(payload)
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil)), nil
}

// MakeClaim freezes the claimant's assertion: what they did, when, and which
// artifacts they say prove it — hashed, so the verifier can detect a
// post-hoc edit.
func MakeClaim(packageDir, claimant, note, run string, checklist, scope map[string]any, evidenceDir string) (map[string]any, error) {
	progress := ChecklistProgress(checklist)
	evidence := map[string]any{}
	root := evidenceDir
	if root == "" {
		root = packageDir
	}
	for _, raw := range anyList(checklist["items"]) {
		for _, name := range textList(anyMap(raw)["evidence"]) {
			path := filepath.Join(root, name)
			if fileExists(path) {
				digest, err := SHA256File(path)
				if err != nil {
					return nil, err
				}
				evidence[name] = digest
			}
		}
	}
	scopeSHA, err := SHA256File(filepath.Join(packageDir, "scope.json"))
	if err != nil {
		return nil, err
	}
	acceptSHA, err := SHA256File(filepath.Join(packageDir, "acceptance.json"))
	if err != nil {
		return nil, err
	}
	payload := map[string]any{
		"schema":             ClaimSchema,
		"site":               scope["site"],
		"claimant":           claimant,
		"note":               note,
		"run":                run,
		"claimed_at":         collect.UTCNow(),
		"checklist_progress": progress,
		"evidence_hashes":    evidence,
		"scope_sha256":       scopeSHA,
		"acceptance_sha256":  acceptSHA,
	}
	signature, err := Sign(payload, "")
	if err != nil {
		return nil, err
	}
	payload["signature"] = signature
	if err := collect.WriteJSON(filepath.Join(packageDir, "claim.json"), payload); err != nil {
		return nil, err
	}
	return payload, nil
}

// VerifyClaimSignature returns (verdict, reason): signed | unsigned |
// unverifiable | tampered.
func VerifyClaimSignature(claim map[string]any) (string, string) {
	signature := anyText(claim["signature"])
	if claim["signature"] == nil || signature == "unsigned" {
		return "unsigned", "no FABRIC_SIGNING_KEY at sign time; the claim is recorded, not authenticated"
	}
	body := map[string]any{}
	for key, value := range claim {
		if key != "signature" {
			body[key] = value
		}
	}
	envKey := os.Getenv("FABRIC_SIGNING_KEY")
	if envKey == "" {
		return "unverifiable", "no FABRIC_SIGNING_KEY at verify time; cannot check the signature"
	}
	expected, err := Sign(body, envKey)
	if err != nil {
		return "unverifiable", "no FABRIC_SIGNING_KEY at verify time; cannot check the signature"
	}
	if !hmac.Equal([]byte(expected), []byte(signature)) {
		return "tampered", "claim.json does not hash to its signature; treat the claim as void"
	}
	return "signed", "signature matches the canonical claim"
}

// CheckEvidenceHashes re-hashes every artifact the claimant hashed: each must
// still hash the same, or the claim is drift.
func CheckEvidenceHashes(claim map[string]any, evidenceDir string) []map[string]any {
	var out []map[string]any
	hashes := orMap(claim["evidence_hashes"])
	names := make([]string, 0, len(hashes))
	for name := range hashes {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		digest := anyText(hashes[name])
		path := filepath.Join(evidenceDir, name)
		if !fileExists(path) {
			out = append(out, map[string]any{
				"evidence": name,
				"verdict":  "fail",
				"reason":   "artifact missing from the run directory",
			})
			continue
		}
		actual, err := SHA256File(path)
		if err != nil {
			out = append(out, map[string]any{
				"evidence": name,
				"verdict":  "fail",
				"reason":   "artifact missing from the run directory",
			})
			continue
		}
		if actual == digest {
			out = append(out, map[string]any{"evidence": name, "verdict": "pass", "reason": "hash matches"})
		} else {
			out = append(out, map[string]any{
				"evidence": name,
				"verdict":  "fail",
				"reason":   fmt.Sprintf("hash drift: claimed %s… observed %s…", cut(digest, 12), cut(actual, 12)),
			})
		}
	}
	return out
}

// --------------------------------------------------------------------------- verify

// Verification accumulates the checks one verdict is made of.
type Verification struct {
	Scope     map[string]any
	Accept    map[string]any
	Checklist map[string]any
	Checks    []map[string]any
	Reasons   []string
}

// Add records one check. Dict-valued verdicts are normalized: a
// {"verdict": ...} dict (from the checklist verdict) and the first-key-style
// {"fail": "..."} dict (from the bench and burn-in verdicts) both reduce to a
// verdict string plus a detail.
func (v *Verification) Add(name string, verdict any, detail any) map[string]any {
	if m, ok := verdict.(map[string]any); ok {
		if s, ok := m["verdict"].(string); ok && (s == "pass" || s == "fail" || s == "incomplete" || s == "skip") {
			if detail == nil {
				rest := map[string]any{}
				for k, value := range m {
					if k != "verdict" {
						rest[k] = value
					}
				}
				detail = rest
			}
			verdict = s
		} else if len(m) == 1 {
			for key, value := range m {
				verdict = key
				if detail == nil {
					detail = value
				}
			}
		}
	}
	row := map[string]any{"check": name, "verdict": verdict, "detail": detail}
	v.Checks = append(v.Checks, row)
	if verdict == "fail" || verdict == "incomplete" {
		text, _ := Brief(detail, 160)
		v.Reasons = append(v.Reasons, name+": "+text)
	}
	return row
}

// Verdict is the gate's answer: rejected on any fail, incomplete on any
// incomplete, accepted otherwise.
func (v *Verification) Verdict() string {
	for _, check := range v.Checks {
		if check["verdict"] == "fail" {
			return "rejected"
		}
	}
	for _, check := range v.Checks {
		if check["verdict"] == "incomplete" {
			return "incomplete"
		}
	}
	return "accepted"
}

// ToDict is the verification.json payload.
func (v *Verification) ToDict() map[string]any {
	verifier := os.Getenv("USER")
	if verifier == "" {
		verifier = "unknown"
	}
	reasons := v.Reasons
	if reasons == nil {
		reasons = []string{}
	}
	checks := v.Checks
	if checks == nil {
		checks = []map[string]any{}
	}
	genericChecks := make([]any, len(checks))
	for i, check := range checks {
		genericChecks[i] = check
	}
	return map[string]any{
		"schema":       VerifySchema,
		"site":         v.Scope["site"],
		"verdict":      v.Verdict(),
		"verified_at":  collect.UTCNow(),
		"verifier":     verifier,
		"reasons":      anyOf(reasons),
		"checks":       genericChecks,
		"scope_sha256": v.Scope["_sha256"],
	}
}

// Lines is the terminal form of the verdict, one line per check.
func (v *Verification) Lines() []string {
	out := []string{fmt.Sprintf("verify[%s]: %s", anyText(v.Scope["site"]), strings.ToUpper(v.Verdict()))}
	for _, check := range v.Checks {
		text, _ := Brief(check["detail"], 160)
		out = append(out, fmt.Sprintf("  %-10s %s :: %s", strings.ToUpper(anyText(check["verdict"])), anyText(check["check"]), text))
	}
	return out
}

// Brief renders a detail the way a reason string does: json.dumps with sorted
// keys, truncated to limit with an ellipsis.
func Brief(detail any, limit int) (string, error) {
	text := ""
	if s, ok := detail.(string); ok {
		text = s
	} else {
		b, err := dumps(detail)
		if err != nil {
			return "", err
		}
		text = b
	}
	if len(text) <= limit {
		return text, nil
	}
	return text[:limit] + "…", nil
}

// VerifyOpts carries the injected components and the file roots verify reads.
type VerifyOpts struct {
	Collector       Collector
	BenchRunner     BenchRunner
	BaselineMetrics map[string]any
	GatesConfig     map[string]any
	ResultsRoot     string
}

// Verify is the verification component. Everything is re-measured; the claim
// is a hypothesis. Collector and BenchRunner are injected: in production they
// are the SSH fan-out and the NCCL/overlay benches; in tests they are fakes,
// which is why this whole path is covered without a fabric in CI.
func Verify(packageDir string, opts VerifyOpts) (map[string]any, error) {
	scope, err := LoadScope(packageDir)
	if err != nil {
		return nil, err
	}
	scopeSHA, err := SHA256File(filepath.Join(packageDir, "scope.json"))
	if err != nil {
		return nil, err
	}
	scope["_sha256"] = scopeSHA
	accept, err := readJSON(filepath.Join(packageDir, "acceptance.json"))
	if err != nil {
		return nil, err
	}
	checklist, err := readJSON(filepath.Join(packageDir, "checklist.json"))
	if err != nil {
		return nil, err
	}
	v := &Verification{Scope: scope, Accept: accept, Checklist: checklist}

	claimPath := filepath.Join(packageDir, "claim.json")
	if !fileExists(claimPath) {
		v.Add("claim.exists", "incomplete", "no claim.json: nothing has been asserted, so there is nothing to accept")
		return finish(v, packageDir)
	}
	claim, err := readJSON(claimPath)
	if err != nil {
		return nil, err
	}

	sigVerdict, sigReason := VerifyClaimSignature(claim)
	sigMap := map[string]string{
		"signed":       "pass",
		"unsigned":     "incomplete",
		"unverifiable": "incomplete",
		"tampered":     "fail",
	}
	v.Add("claim.signature", sigMap[sigVerdict], sigReason)
	if sigVerdict == "tampered" {
		return finish(v, packageDir)
	}

	acceptSHA, err := SHA256File(filepath.Join(packageDir, "acceptance.json"))
	if err != nil {
		return nil, err
	}
	for _, pair := range [][2]string{{"scope_sha256", scopeSHA}, {"acceptance_sha256", acceptSHA}} {
		name, expected := pair[0], pair[1]
		claimed := anyText(claim[name])
		if claimed == expected {
			v.Add("package."+name, "pass", "matches the claim")
		} else {
			v.Add("package."+name, "fail", fmt.Sprintf("claim was signed against a different %s", name))
		}
	}

	v.Add("checklist.required_closed", checklistVerdict(checklist), nil)

	evidenceRoot := EvidenceRoot(packageDir, claim, opts.ResultsRoot)
	var evidenceRows []map[string]any
	if evidenceRoot != "" {
		evidenceRows = CheckEvidenceHashes(claim, evidenceRoot)
	} else {
		evidenceRows = []map[string]any{{
			"evidence": "*",
			"verdict":  "incomplete",
			"reason":   "no run directory located for the claim",
		}}
	}
	for _, row := range evidenceRows {
		v.Add(fmt.Sprintf("evidence[%s]", anyText(row["evidence"])), row["verdict"], row["reason"])
	}

	if opts.Collector == nil {
		v.Add("gates.live", "incomplete", "no collector available: --offline verify cannot re-measure, so it cannot accept")
		return finish(v, packageDir)
	}

	resultsRoot := opts.ResultsRoot
	if resultsRoot == "" {
		resultsRoot = filepath.Join(packageDir, ".verify")
	}
	layout := collect.NewLayout(resultsRoot, "")
	collected, err := opts.Collector(scope, layout)
	if err != nil {
		return nil, err
	}
	metricsByTarget := orMap(collected["metrics"])
	if len(metricsByTarget) == 0 {
		v.Add("collect.live", "fail", "collector produced no metrics for any target in scope")
		return finish(v, packageDir)
	}

	gatesRaw := opts.GatesConfig
	if gatesRaw == nil {
		gatesRaw, err = gates.LoadGates(GatesConfigPath(packageDir))
		if err != nil {
			return nil, err
		}
	}
	profile := anyText(accept["gates_profile"])
	if profile == "" {
		profile = anyText(scope["gates_profile"])
	}
	gateList, err := gates.GatesFor(gatesRaw, profile)
	if err != nil {
		return nil, err
	}
	mustPass := textSet(accept["must_pass"])
	mustNotSkip := textSet(accept["must_not_skip"])
	for _, target := range sortedKeys(metricsByTarget) {
		metrics := orMap(metricsByTarget[target])
		report := gates.Evaluate(metrics, gateList, anyText(scope["gates_profile"]), true, target)
		byID := map[string]map[string]any{}
		for _, raw := range report.Gates {
			row := anyMap(raw)
			byID[anyText(row["id"])] = row
		}
		var failed, skipped []string
		for _, gate := range sortedText(mustPass) {
			if row := byID[gate]; row == nil || anyText(row["verdict"]) != "pass" {
				failed = append(failed, gate)
			}
		}
		for _, gate := range sortedText(mustNotSkip) {
			if row := byID[gate]; row != nil && anyText(row["verdict"]) == "skip" {
				skipped = append(skipped, gate)
			}
		}
		detail := map[string]any{
			"run":              orMap(collected["runs"])[target],
			"verdict":          report.Verdict(),
			"failed":           anyOf(failed),
			"skipped_required": anyOf(skipped),
			"summary":          report.Summary,
		}
		switch {
		case len(failed) > 0 || len(skipped) > 0:
			v.Add(fmt.Sprintf("gates[%s]", target), "fail", detail)
		case !report.Measured():
			// A target whose gates all skipped proves nothing; the acceptance
			// verdict is incomplete, never a silent pass over an empty measurement.
			detail["reason"] = "every gate skipped (verdict unmeasured) — nothing was measured on this " +
				"target, so acceptance cannot rest on it"
			v.Add(fmt.Sprintf("gates[%s]", target), "incomplete", detail)
		default:
			v.Add(fmt.Sprintf("gates[%s]", target), "pass", detail)
		}
	}

	overlayFails := orMap(collected["overlay_check_fails"])
	critical := textSet(accept["overlay_checks_must_not_fail"])
	for _, target := range sortedKeys(overlayFails) {
		names := textSet(overlayFails[target])
		var bad []string
		for name := range names {
			if critical[name] {
				bad = append(bad, name)
			}
		}
		sort.Strings(bad)
		detail := any(anyOf(bad))
		if len(bad) == 0 {
			detail = "no acceptance-critical overlay check failed"
		}
		if len(bad) > 0 {
			v.Add(fmt.Sprintf("overlay[%s]", target), "fail", detail)
		} else {
			v.Add(fmt.Sprintf("overlay[%s]", target), "pass", detail)
		}
	}

	benchAccept := anyList(accept["bench"])
	if len(benchAccept) > 0 && opts.BenchRunner != nil {
		runs := toInt(scope["witness_runs"])
		if runs == 0 {
			runs = 2
		}
		for _, target := range sortedKeys(metricsByTarget) {
			samples := opts.BenchRunner(scope, target)
			if samples == nil {
				samples = []map[string]any{}
			}
			v.Add(fmt.Sprintf("bench[%s]", target), benchVerdict(samples, benchAccept, runs, orMap(orMap(opts.BaselineMetrics)[target])), nil)
		}
	} else if len(benchAccept) > 0 {
		v.Add("bench", "incomplete", "no bench_runner: benchmarks are the acceptance claim; "+
			"refusing to accept unmeasured throughput")
	}

	drift := orMap(accept["drift"])
	if opts.BaselineMetrics != nil && truthy(drift["tolerance_pct"]) {
		tolerance := toFloat(drift["tolerance_pct"])
		driftWatched := textSet(drift["metrics"])
		for _, target := range sortedKeys(metricsByTarget) {
			metrics := orMap(metricsByTarget[target])
			prior := orMap(opts.BaselineMetrics[target])
			if len(prior) == 0 {
				v.Add(fmt.Sprintf("drift[%s]", target), "incomplete",
					"no baseline metrics for this target; the first accepted run establishes it")
				continue
			}
			rows := gates.CompareToBaseline(metrics, prior, tolerance)
			watched := driftWatched
			if len(watched) == 0 {
				watched = textSet(nil)
				for _, row := range rows {
					watched[anyText(row["metric"])] = true
				}
			}
			var bad []map[string]any
			for _, row := range rows {
				if watched[anyText(row["metric"])] {
					bad = append(bad, row)
				}
			}
			if len(bad) > 0 {
				if len(bad) > 8 {
					bad = bad[:8]
				}
				genericBad := make([]any, len(bad))
				for i, row := range bad {
					genericBad[i] = row
				}
				v.Add(fmt.Sprintf("drift[%s]", target), "fail", genericBad)
			} else {
				v.Add(fmt.Sprintf("drift[%s]", target), "pass", "within tolerance")
			}
		}
	}

	burnin := ClaimantSoak(evidenceRoot)
	if len(burnin) == 0 {
		burnin = orMap(collected["burnin"])
	}
	burninAccept := orMap(accept["burnin"])
	if len(burninAccept) > 0 {
		scopeMinutes := toInt(scope["burnin_minutes"])
		if scopeMinutes == 0 {
			scopeMinutes = 30
		}
		v.Add("burnin", burninVerdict(burnin, burninAccept, scopeMinutes), nil)
	}
	return finish(v, packageDir)
}

func checklistVerdict(checklist map[string]any) map[string]any {
	progress := ChecklistProgress(checklist)
	open := textList(progress["open_required"])
	if len(open) > 0 {
		return map[string]any{
			"verdict":       "incomplete",
			"open_required": progress["open_required"],
			"progress":      progress,
		}
	}
	return map[string]any{"verdict": "pass", "progress": progress}
}

func benchVerdict(samples []map[string]any, acceptRows []any, witnessRuns int, baseline map[string]any) map[string]any {
	need := witnessRuns
	if need < 1 {
		need = 1
	}
	if len(samples) < need {
		return map[string]any{"fail": fmt.Sprintf("accepted run needs %d witness runs, got %d", witnessRuns, len(samples))}
	}
	var problems []string
	for _, raw := range acceptRows {
		row := anyMap(raw)
		metric := anyText(row["metric"])
		var values []float64
		complete := true
		for _, sample := range samples {
			value, ok := sample[metric]
			if !ok || value == nil {
				complete = false
				continue
			}
			values = append(values, toFloat(value))
		}
		if !complete {
			problems = append(problems, metric+": not measured in every run")
			continue
		}
		minValue, maxValue := values[0], values[0]
		for _, value := range values {
			if value < minValue {
				minValue = value
			}
			if value > maxValue {
				maxValue = value
			}
		}
		if rowHas(row, "min_value") && minValue < toFloat(row["min_value"]) {
			problems = append(problems, fmt.Sprintf("%s: min observed %s < required %s",
				metric, artifact.PythonFloat(minValue), pyNumber(row["min_value"])))
		}
		spread := (maxValue - minValue) / max64(minValue, 1e-9) * 100.0
		tolerance := toFloat(row["tolerance_pct"])
		if !rowHas(row, "tolerance_pct") {
			tolerance = 15.0
		}
		if len(values) > 1 && spread > tolerance {
			problems = append(problems, fmt.Sprintf("%s: witness spread %.1f%% > %s%%",
				metric, spread, pyNumber(row["tolerance_pct"])))
		}
		if len(baseline) > 0 && baseline[metric] != nil {
			prior := toFloat(baseline[metric])
			worst := 0.0
			if prior != 0 {
				for _, value := range values {
					if d := abs64(value-prior) / prior * 100.0; d > worst {
						worst = d
					}
				}
			}
			if worst > tolerance {
				problems = append(problems, fmt.Sprintf("%s: %.1f%% off the accepted baseline %s",
					metric, worst, artifact.PythonFloat(prior)))
			}
		}
	}
	if len(problems) > 0 {
		return map[string]any{"fail": strings.Join(problems, "; ")}
	}
	return map[string]any{"pass": fmt.Sprintf("%d runs within tolerance of each other and of the baseline", len(samples))}
}

func burninVerdict(burnin, accept map[string]any, scopeMinutes int) map[string]any {
	if len(burnin) == 0 {
		return map[string]any{"incomplete": "no burn-in artifact: the soak is the acceptance claim on thermals"}
	}
	var problems []string
	minutes := toInt(accept["minutes_min"])
	if !rowHas(accept, "minutes_min") {
		minutes = scopeMinutes
	}
	if toFloat(burnin["duration_s"]) < float64(minutes)*60 {
		problems = append(problems, fmt.Sprintf("soak %s < %d min", pyNumber(orDefault(burnin["duration_s"], 0)), minutes))
	}
	if burnin["max_gpu_temp_c"] != nil && toFloat(burnin["max_gpu_temp_c"]) > toFloat(orDefault(accept["max_gpu_temp_c"], 90)) {
		problems = append(problems, fmt.Sprintf("max temp %s C > %s C",
			pyNumber(burnin["max_gpu_temp_c"]), pyNumber(orDefault(accept["max_gpu_temp_c"], 90))))
	}
	if toInt(burnin["throttle_events"]) > toInt(orDefault(accept["throttle_events_max"], 0)) {
		problems = append(problems, fmt.Sprintf("%d throttle events > %d",
			toInt(burnin["throttle_events"]), toInt(orDefault(accept["throttle_events_max"], 0))))
	}
	if toInt(burnin["xid_count"]) > toInt(orDefault(accept["xid_max"], 0)) {
		problems = append(problems, fmt.Sprintf("%d Xid errors during soak", toInt(burnin["xid_count"])))
	}
	if len(problems) > 0 {
		return map[string]any{"fail": strings.Join(problems, "; ")}
	}
	return map[string]any{"pass": fmt.Sprintf("soak %s clean", pyNumber(orDefault(burnin["duration_s"], 0)))}
}

// EvidenceRoot locates the run directory the claim points at: the results
// tree's day/run directory for the site, else the package's own evidence dir.
func EvidenceRoot(packageDir string, claim map[string]any, resultsRoot string) string {
	run := anyText(claim["run"])
	day, runID := "", ""
	if strings.Contains(run, "/") {
		parts := strings.SplitN(run, "/", 2)
		day = parts[0]
		if len(parts) > 1 {
			runID = parts[1]
		}
	}
	var roots []string
	if resultsRoot != "" {
		roots = append(roots, filepath.Join(resultsRoot, day, anyText(claim["site"])+"-"+runID))
	}
	roots = append(roots, filepath.Join(packageDir, "evidence"))
	for _, root := range roots {
		if dirExists(root) {
			return root
		}
	}
	return ""
}

// ClaimantSoak reads the soak the claimant ran: the one acceptance claim the
// verifier cannot re-run inside a fresh measurement window, because it is a
// timed window. It is checked by hash above and evaluated from the
// claimant's run directory here.
func ClaimantSoak(evidenceRoot string) map[string]any {
	if evidenceRoot == "" {
		return nil
	}
	path := filepath.Join(evidenceRoot, "burnin", "soak.json")
	if !fileExists(path) {
		return nil
	}
	raw, err := readJSON(path)
	if err != nil {
		return nil
	}
	return orMap(raw)
}

// GatesConfigPath is the package's own gates.json if it carries one, else the
// repo's.
func GatesConfigPath(packageDir string) string {
	local := filepath.Join(packageDir, "gates.json")
	if fileExists(local) {
		return local
	}
	return filepath.Join("config", "gates.json")
}

func finish(v *Verification, packageDir string) (map[string]any, error) {
	payload := v.ToDict()
	if err := collect.WriteJSON(filepath.Join(packageDir, "verification.json"), payload); err != nil {
		return nil, err
	}
	markdown, err := verificationMarkdown(payload)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(packageDir, "VERIFICATION.md"), []byte(markdown), 0o644); err != nil {
		return nil, err
	}
	return payload, nil
}

func verificationMarkdown(payload map[string]any) (string, error) {
	lines := []string{
		fmt.Sprintf("# Verification: %s - %s", anyText(payload["site"]), strings.ToUpper(anyText(payload["verdict"]))),
		"",
		fmt.Sprintf("- verified at %s by `%s`", anyText(payload["verified_at"]), anyText(payload["verifier"])),
		fmt.Sprintf("- scope `scope.json` sha256 `%s…`", cut(anyText(payload["scope_sha256"]), 16)),
		"",
		"| verdict | check | detail |",
		"| ------- | ----- | ------ |",
	}
	for _, raw := range anyList(payload["checks"]) {
		check := anyMap(raw)
		detail, err := Brief(check["detail"], 220)
		if err != nil {
			return "", err
		}
		lines = append(lines, fmt.Sprintf("| %s | %s | %s |", anyText(check["verdict"]), anyText(check["check"]), detail))
	}
	if reasons := textList(payload["reasons"]); len(reasons) > 0 {
		lines = append(lines, "", "## Blocking", "")
		for _, reason := range reasons {
			lines = append(lines, "- "+reason)
		}
	}
	lines = append(lines, "", "This file is generated by `fab exec verify`. Do not edit it; re-run verify.")
	return strings.Join(lines, "\n") + "\n", nil
}

// ---------------------------------------------------------------------- bundle

// Bundle is a single file to hand to someone: the package, plus how to verify
// it, plus a manifest of the exact bytes inside.
func Bundle(packageDir, outDir string) (string, error) {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return "", err
	}
	scope, err := LoadScope(packageDir)
	if err != nil {
		return "", err
	}
	site := anyText(scope["site"])
	target := filepath.Join(outDir, site+"-commission.tar.gz")
	fh, err := os.Create(target)
	if err != nil {
		return "", err
	}
	defer fh.Close()
	gz := gzip.NewWriter(fh)
	tw := tar.NewWriter(gz)
	files := map[string]any{}
	for _, name := range PackageFiles {
		path := filepath.Join(packageDir, name)
		if !fileExists(path) {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return "", err
		}
		if err := tw.WriteHeader(&tar.Header{Name: site + "/" + name, Mode: 0o644, Size: int64(len(raw))}); err != nil {
			return "", err
		}
		if _, err := tw.Write(raw); err != nil {
			return "", err
		}
		digest, err := SHA256File(path)
		if err != nil {
			return "", err
		}
		files[name] = digest
	}
	manifest := map[string]any{
		"site":           site,
		"files":          files,
		"verify_command": fmt.Sprintf("fab exec import %s && fab exec verify --site %s", target, site),
	}
	manifestBytes, err := artifact.Encode(manifest)
	if err != nil {
		return "", err
	}
	// json.dump writes no trailing newline; Encode adds one, so strip it.
	manifestBytes = manifestBytes[:len(manifestBytes)-1]
	if err := tw.WriteHeader(&tar.Header{Name: site + "/manifest.json", Mode: 0o644, Size: int64(len(manifestBytes))}); err != nil {
		return "", err
	}
	if _, err := tw.Write(manifestBytes); err != nil {
		return "", err
	}
	if err := tw.Close(); err != nil {
		return "", err
	}
	if err := gz.Close(); err != nil {
		return "", err
	}
	return target, nil
}

// ImportBundle unpacks a handed package into into/<site>.
func ImportBundle(tarPath, into string) (string, error) {
	fh, err := os.Open(tarPath)
	if err != nil {
		return "", err
	}
	defer fh.Close()
	gz, err := gzip.NewReader(fh)
	if err != nil {
		return "", err
	}
	tr := tar.NewReader(gz)
	type member struct {
		name string
		data []byte
	}
	var members []member
	names := map[string]bool{}
	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
		if header.Typeflag != tar.TypeReg {
			continue
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			return "", err
		}
		members = append(members, member{name: header.Name, data: data})
		names[filepath.Base(header.Name)] = true
	}
	if !names["scope.json"] {
		return "", fmt.Errorf("%s: not a commissioning package (no scope.json)", tarPath)
	}
	site := strings.SplitN(members[0].name, "/", 2)[0]
	destination := filepath.Join(into, site)
	if err := os.MkdirAll(destination, 0o755); err != nil {
		return "", err
	}
	for _, m := range members {
		if err := os.WriteFile(filepath.Join(destination, filepath.Base(m.name)), m.data, 0o644); err != nil {
			return "", err
		}
	}
	return destination, nil
}

// Status is one screen for a non-specialist: what is claimed, what is proven,
// what is left.
func Status(packageDir string) (map[string]any, error) {
	scope, err := LoadScope(packageDir)
	if err != nil {
		return nil, err
	}
	checklist, err := readJSON(filepath.Join(packageDir, "checklist.json"))
	if err != nil {
		return nil, err
	}
	progress := ChecklistProgress(checklist)
	var claim any
	if fileExists(filepath.Join(packageDir, "claim.json")) {
		raw, err := readJSON(filepath.Join(packageDir, "claim.json"))
		if err != nil {
			return nil, err
		}
		claim = map[string]any{
			"claimant":   raw["claimant"],
			"claimed_at": raw["claimed_at"],
			"signature":  raw["signature"],
			"run":        raw["run"],
		}
	}
	var verification any
	if fileExists(filepath.Join(packageDir, "verification.json")) {
		raw, err := readJSON(filepath.Join(packageDir, "verification.json"))
		if err != nil {
			return nil, err
		}
		verification = map[string]any{
			"verdict":     raw["verdict"],
			"verified_at": raw["verified_at"],
			"reasons":     raw["reasons"],
		}
	}
	return map[string]any{
		"site":          scope["site"],
		"targets":       scope["targets"],
		"gates_profile": scope["gates_profile"],
		"progress":      progress,
		"claim":         claim,
		"verification":  verification,
	}, nil
}

// ------------------------------------------------------------------- plumbing

func readJSON(path string) (map[string]any, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	v, err := artifact.Decode(raw)
	if err != nil {
		return nil, err
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s: not a JSON object", path)
	}
	return m, nil
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func anyMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return map[string]any{}
}

func orMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	if m == nil {
		return map[string]any{}
	}
	return m
}

func anyList(v any) []any {
	l, _ := v.([]any)
	return l
}

func anyOf(items []string) []any {
	out := make([]any, len(items))
	for i, item := range items {
		out[i] = item
	}
	return out
}

func textList(v any) []string {
	var out []string
	for _, item := range anyList(v) {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func textSet(v any) map[string]bool {
	out := map[string]bool{}
	for _, s := range textList(v) {
		out[s] = true
	}
	return out
}

func rowHas(row map[string]any, key string) bool {
	_, ok := row[key]
	return ok
}

func truthy(v any) bool {
	switch t := v.(type) {
	case nil:
		return false
	case bool:
		return t
	case string:
		return t != ""
	case float64:
		return t != 0
	case int:
		return t != 0
	case []any:
		return len(t) > 0
	case map[string]any:
		return len(t) > 0
	}
	return true
}

func orDefault(v any, fallback any) any {
	if truthy(v) {
		return v
	}
	return fallback
}

func anyText(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case bool:
		if t {
			return "True"
		}
		return "False"
	case float64:
		return artifact.PythonFloat(t)
	case int:
		return fmt.Sprintf("%d", t)
	}
	return fmt.Sprint(v)
}

func toInt(v any) int {
	switch t := v.(type) {
	case float64:
		return int(t)
	case int:
		return t
	case string:
		n, _ := strconv.Atoi(t)
		return n
	}
	return 0
}

func toFloat(v any) float64 {
	switch t := v.(type) {
	case float64:
		return t
	case int:
		return float64(t)
	case string:
		f, _ := strconv.ParseFloat(t, 64)
		return f
	}
	return 0
}

// pyNumber renders a number the way an f-string does: ints as ints, floats by
// repr.
func pyNumber(v any) string {
	switch t := v.(type) {
	case nil:
		return "None"
	case float64:
		return artifact.PythonFloat(t)
	case int:
		return fmt.Sprintf("%d", t)
	}
	return anyText(v)
}

func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

func max64(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

func abs64(f float64) float64 {
	if f < 0 {
		return -f
	}
	return f
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func sortedText(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
