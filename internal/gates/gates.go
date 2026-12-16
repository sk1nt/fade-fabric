// Package gates implements the gate evaluator: thresholds are data,
// and absence is skip. Four report verdicts — pass, fail, warn, unmeasured — and
// a per-gate skip that is first-class: a profile of 12 pass / 38 skip is not a
// healthy fabric, it is a fabric barely measured.
package gates

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"slices"
	"strings"

	"github.com/sk1nt/fade-fabric/internal/artifact"
	"github.com/sk1nt/fade-fabric/internal/pyfmt"
)

// normalizeJSON turns the json.Number values artifact.Decode produces back into
// int / float64, the way json.load distinguishes 1 from 1.0: integral without a
// decimal point or exponent is an int, anything else a float64.
func normalizeJSON(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			t[k] = normalizeJSON(val)
		}
		return t
	case []any:
		for i, val := range t {
			t[i] = normalizeJSON(val)
		}
		return t
	case json.Number:
		f, err := t.Float64()
		if err != nil {
			return t.String()
		}
		s := t.String()
		if !strings.ContainsAny(s, ".eE") {
			return int(f)
		}
		return f
	default:
		return v
	}
}

// Severities is the ordered severity set a gate may carry.
var Severities = []string{"block", "degrade", "warn", "info"}

// valueOps are the ops that compare a value and therefore need a threshold.
var valueOps = []string{"min", "max", "eq", "ne", "in", "not_in"}

// Gate is one threshold, read from config/gates.json.
type Gate struct {
	ID       string
	Metric   string
	Op       string
	Value    any
	Requires []string
	Severity string
	Why      string
	Context  []string
}

// FromDict reads a gate row, applying the same defaults the Python dataclass does.
func FromDict(raw map[string]any) Gate {
	g := Gate{
		ID:       anyText(raw["id"]),
		Metric:   anyText(raw["metric"]),
		Op:       "min",
		Value:    raw["value"],
		Severity: "degrade",
	}
	if op, ok := raw["op"].(string); ok && op != "" {
		g.Op = op
	}
	if sev, ok := raw["severity"].(string); ok && sev != "" {
		g.Severity = sev
	}
	g.Why = anyText(raw["why"])
	g.Requires = textList(raw["requires"])
	g.Context = textList(raw["context"])
	return g
}

// GateReport is the verdict set for one profile over one metric document.
type GateReport struct {
	Profile string
	Gates   []map[string]any
	Summary map[string]any
	Target  string
}

// Measured is true when at least one gate judged an observed number.
func (r *GateReport) Measured() bool {
	for _, key := range []string{"pass", "fail", "warn"} {
		if toInt(r.Summary[key]) != 0 {
			return true
		}
	}
	return false
}

// Verdict is the report's verdict: fail, warn, unmeasured, or pass.
func (r *GateReport) Verdict() string {
	if toInt(r.Summary["fail"]) != 0 {
		return "fail"
	}
	if toInt(r.Summary["warn"]) != 0 {
		return "warn"
	}
	if !r.Measured() {
		return "unmeasured"
	}
	return "pass"
}

// Blocking is the fail rows at block severity.
func (r *GateReport) Blocking() []map[string]any {
	var out []map[string]any
	for _, row := range r.Gates {
		if row["verdict"] == "fail" && row["severity"] == "block" {
			out = append(out, row)
		}
	}
	return out
}

// UnmeasuredNote says why an unmeasured report is unmeasured.
func (r *GateReport) UnmeasuredNote() string {
	total := toInt(r.Summary["total"])
	notCollected := toInt(r.Summary["skip_not_collected"])
	noSubstrate := toInt(r.Summary["skip_no_substrate"])
	who := r.Target
	if who == "" {
		who = "this target"
	}
	if total != 0 && notCollected == total {
		return fmt.Sprintf("UNMEASURED: no metrics document for %s, so nothing here was measured (probe it first: fab probe --targets %s)", who, who)
	}
	if total != 0 && noSubstrate == total {
		return fmt.Sprintf("UNMEASURED: every gate needs a substrate %s reports it does not have — a profile/role mismatch, not a healthy fabric", who)
	}
	return "UNMEASURED: every gate skipped; nothing on this target was measured (`--explain-skips` prints the command that measures each one)"
}

// ToDict is the gates.json payload.
func (r *GateReport) ToDict() map[string]any {
	return map[string]any{
		"schema":  "fade-fabric.gates.v1",
		"profile": r.Profile,
		"target":  nilIfEmpty(r.Target),
		"verdict": r.Verdict(),
		"summary": r.Summary,
		"gates":   r.Gates,
	}
}

// Lines is the human report.
func (r *GateReport) Lines() []string {
	s := r.Summary
	out := []string{fmt.Sprintf("gates[%s]: %s pass=%d fail=%d warn=%d skip=%d (not-collected=%d no-substrate=%d)",
		r.Profile, strings.ToUpper(r.Verdict()), toInt(s["pass"]), toInt(s["fail"]), toInt(s["warn"]),
		toInt(s["skip"]), toInt(s["skip_not_collected"]), toInt(s["skip_no_substrate"]))}
	if !r.Measured() {
		out = append(out, "  "+r.UnmeasuredNote())
	}
	for _, row := range r.Gates {
		verdict := anyText(row["verdict"])
		if verdict == "fail" || verdict == "warn" {
			out = append(out, fmt.Sprintf("  %-4s %s (%s) observed=%s %s %s :: %s",
				strings.ToUpper(verdict), anyText(row["id"]), anyText(row["severity"]),
				pyStrAny(row["observed"]), anyText(row["op"]), pyStrAny(row["threshold"]), anyText(row["reason"])))
		} else if verdict == "skip" && row["severity"] == "block" {
			out = append(out, fmt.Sprintf("  SKIP %s (blocking) :: %s", anyText(row["id"]), anyText(row["reason"])))
		}
	}
	return out
}

// LoadGates reads and validates a gates file.
func LoadGates(path string) (map[string]any, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	decoded, err := artifact.Decode(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	doc, _ := normalizeJSON(decoded).(map[string]any)
	if doc == nil {
		return nil, fmt.Errorf("%s: not a JSON object", path)
	}
	if doc["schema"] != "fade-fabric.gates.v1" {
		return nil, fmt.Errorf("%s: schema must be 'fade-fabric.gates.v1'", path)
	}
	for _, g := range anyList(doc["gates"]) {
		gm, _ := g.(map[string]any)
		if gm == nil {
			continue
		}
		for _, key := range []string{"id", "metric", "op"} {
			if _, ok := gm[key]; !ok {
				return nil, fmt.Errorf("%s: gate %s missing %q", path, anyText(gm["id"]), key)
			}
		}
		op := anyText(gm["op"])
		if slices.Contains(valueOps, op) {
			if _, ok := gm["value"]; !ok {
				return nil, fmt.Errorf("%s: gate %s op %q needs a 'value'", path, anyText(gm["id"]), op)
			}
		}
		sev := "degrade"
		if s, ok := gm["severity"].(string); ok && s != "" {
			sev = s
		}
		if !slices.Contains(Severities, sev) {
			return nil, fmt.Errorf("%s: gate %s: severity must be one of %v", path, anyText(gm["id"]), Severities)
		}
	}
	return doc, nil
}

// GatesFor resolves a profile to its allowlist of gates.
func GatesFor(raw map[string]any, profile string) ([]Gate, error) {
	profiles, _ := raw["profiles"].(map[string]any)
	names := profiles[profile]
	if names == nil {
		known := []string{}
		for k := range profiles {
			known = append(known, k)
		}
		slices.Sort(known)
		return nil, fmt.Errorf("no gate profile %q; known: %v", profile, known)
	}
	var gates []Gate
	for _, row := range anyList(raw["gates"]) {
		gm, _ := row.(map[string]any)
		if gm != nil {
			gates = append(gates, FromDict(gm))
		}
	}
	if names == "*" {
		return gates, nil
	}
	wanted := map[string]bool{}
	for _, n := range textList(names) {
		wanted[n] = true
	}
	ids := map[string]bool{}
	for _, g := range gates {
		ids[g.ID] = true
	}
	var missing []string
	for n := range wanted {
		if !ids[n] {
			missing = append(missing, n)
		}
	}
	if len(missing) > 0 {
		slices.Sort(missing)
		return nil, fmt.Errorf("profile %q names unknown gates %v", profile, missing)
	}
	var out []Gate
	for _, g := range gates {
		if wanted[g.ID] {
			out = append(out, g)
		}
	}
	return out, nil
}

// Compare compares and describes the observation in words that stay true when
// the gate fails.
func Compare(op string, observed, threshold any) (bool, string) {
	os := pyStrAny(observed)
	switch op {
	case "min":
		ok := toFloat(observed) >= toFloat(threshold)
		return ok, fmt.Sprintf("observed %s %s %s", os, map[bool]string{true: ">=", false: "<"}[ok], pyStrAny(threshold))
	case "max":
		ok := toFloat(observed) <= toFloat(threshold)
		return ok, fmt.Sprintf("observed %s %s %s", os, map[bool]string{true: "<=", false: ">"}[ok], pyStrAny(threshold))
	case "eq":
		ok := equalJSON(observed, threshold)
		return ok, fmt.Sprintf("observed %s %s %s", os, map[bool]string{true: "==", false: "!="}[ok], pyStrAny(threshold))
	case "ne":
		ok := !equalJSON(observed, threshold)
		return ok, fmt.Sprintf("observed %s %s %s", os, map[bool]string{true: "!=", false: "=="}[ok], pyStrAny(threshold))
	case "truthy", "falsy":
		want := op == "truthy"
		ok := pyfmt.PyBool(observed) == want
		return ok, fmt.Sprintf("observed %s is %s%s", pyfmt.PyRepr(observed), map[bool]string{true: "", false: "not "}[ok], op)
	case "in":
		ok := contains(threshold, observed)
		return ok, fmt.Sprintf("observed %s %s %s", os, map[bool]string{true: "is", false: "is not in"}[ok], pyStrAny(threshold))
	case "not_in":
		ok := !contains(threshold, observed)
		return ok, fmt.Sprintf("observed %s %s %s", os, map[bool]string{true: "is not in", false: "is in"}[ok], pyStrAny(threshold))
	}
	return false, fmt.Sprintf("unknown op %q", op)
}

func equalJSON(a, b any) bool {
	// Python's == says 1 == 1.0: two numbers of the same value are equal
	// whatever their Go type, so a threshold read as an int and an
	// observation computed as a float64 (or vice versa) must not split an
	// eq/ne/in comparison.
	if a != nil && b != nil && pyType(a) == "num" && pyType(b) == "num" {
		return toFloat(a) == toFloat(b)
	}
	return pyfmt.PyStr(a) == pyfmt.PyStr(b) && pyType(a) == pyType(b)
}

func pyType(v any) string {
	switch v.(type) {
	case bool:
		return "bool"
	case string:
		return "str"
	default:
		return "num"
	}
}

func contains(threshold, observed any) bool {
	for _, item := range anyList(threshold) {
		if equalJSON(item, observed) {
			return true
		}
	}
	return false
}

func numeric(observed any) bool {
	switch observed.(type) {
	case bool:
		return false
	case int, int64, float64, json.Number:
		return true
	}
	return false
}

// Evaluate gates a metric set. collected=false means no metrics document exists.
func Evaluate(metrics map[string]any, gates []Gate, profile string, collected bool, target string) *GateReport {
	report := &GateReport{Profile: profile, Target: target}
	substrate := map[string]any{}
	if collected {
		if s, ok := metrics["_substrate"].(map[string]any); ok {
			substrate = s
		}
	}
	counts := map[string]int{"pass": 0, "fail": 0, "warn": 0, "skip": 0}
	classes := map[string]int{"not_collected": 0, "no_substrate": 0}
	skip := func(g Gate, reason, kind string) {
		counts["skip"]++
		classes[kind]++
		report.Gates = append(report.Gates, row(g, "skip", nil, reason))
	}
	for _, gate := range gates {
		if !collected {
			skip(gate, fmt.Sprintf("no metrics document for %s", nilOrTarget(target)), "not_collected")
			continue
		}
		var missing []string
		for _, name := range gate.Requires {
			if !pyfmt.PyBool(substrate[name]) {
				missing = append(missing, name)
			}
		}
		if len(missing) > 0 {
			skip(gate, "substrate absent: "+strings.Join(missing, ", "), "no_substrate")
			continue
		}
		observed := metrics[gate.Metric]
		if observed == nil {
			skip(gate, fmt.Sprintf("metric %s not collected", gate.Metric), "not_collected")
			continue
		}
		needsNumber := gate.Op == "min" || gate.Op == "max"
		if needsNumber && !numeric(observed) {
			// A non-numeric observation fails the gate like any other
			// measured failure, so severity governs the verdict here too:
			// a warn/info gate must never count as a fail.
			reason := fmt.Sprintf("metric %s is not numeric: %s", gate.Metric, pyfmt.PyRepr(observed))
			if gate.Severity == "warn" || gate.Severity == "info" {
				counts["warn"]++
				report.Gates = append(report.Gates, row(gate, "warn", observed, reason))
			} else {
				counts["fail"]++
				report.Gates = append(report.Gates, row(gate, "fail", observed, reason))
			}
			continue
		}
		ok, reason := Compare(gate.Op, observed, gate.Value)
		switch {
		case ok:
			counts["pass"]++
			report.Gates = append(report.Gates, row(gate, "pass", observed, reason))
		case gate.Severity == "warn" || gate.Severity == "info":
			counts["warn"]++
			report.Gates = append(report.Gates, row(gate, "warn", observed, reason))
		default:
			counts["fail"]++
			report.Gates = append(report.Gates, row(gate, "fail", observed, reason))
		}
	}
	report.Summary = map[string]any{
		"pass": counts["pass"], "fail": counts["fail"], "warn": counts["warn"], "skip": counts["skip"],
		"total": len(gates), "profile": profile,
		"skip_not_collected": classes["not_collected"], "skip_no_substrate": classes["no_substrate"],
	}
	return report
}

func nilOrTarget(target string) string {
	if target == "" {
		return "this target"
	}
	return target
}

func row(g Gate, verdict string, observed any, reason string) map[string]any {
	return map[string]any{
		"id": g.ID, "metric": g.Metric, "verdict": verdict, "severity": g.Severity,
		"op": g.Op, "threshold": g.Value, "observed": observed, "reason": reason, "why": g.Why,
	}
}

// CompareToBaseline is the drift report: metrics that moved, worst first.
func CompareToBaseline(metrics, baseline map[string]any, tolerancePct float64) []map[string]any {
	var out []map[string]any
	keys := make([]string, 0, len(metrics))
	for k := range metrics {
		if !strings.HasPrefix(k, "_") {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	for _, key := range keys {
		value := metrics[key]
		prior := baseline[key]
		if prior == nil || !numeric(prior) || !numeric(value) {
			continue
		}
		pf, vf := toFloat(prior), toFloat(value)
		if pf == 0 && vf == 0 {
			continue
		}
		delta := vf - pf
		pct := pf * 100.0
		if pf != 0 {
			pct = delta / pf * 100.0
		} else {
			pct = mathInf()
		}
		if abs(pct) >= tolerancePct {
			out = append(out, map[string]any{
				"metric": key, "prior": prior, "observed": value,
				"delta": pyfmt.PyRound(delta, 3), "pct": pyfmt.PyRound(pct, 1),
			})
		}
	}
	slices.SortStableFunc(out, func(a, b map[string]any) int {
		av, bv := toFloat(a["pct"]), toFloat(b["pct"])
		if abs(av) > abs(bv) {
			return -1
		}
		if abs(av) < abs(bv) {
			return 1
		}
		return 0
	})
	return out
}

func mathInf() float64 { return math.Inf(1) }

func abs(f float64) float64 {
	if f < 0 {
		return -f
	}
	return f
}

// ExplainSkips is how to turn a skip into a measurement.
func ExplainSkips(report *GateReport) []string {
	var out []string
	for _, row := range report.Gates {
		if row["verdict"] == "skip" {
			out = append(out, fmt.Sprintf("%s: %s", anyText(row["id"]), anyText(row["reason"])))
		}
	}
	return out
}

func pyStrAny(v any) string {
	if l, ok := v.([]any); ok {
		return pyfmt.PyRepr(l)
	}
	return pyfmt.PyStr(v)
}

func toFloat(v any) float64 {
	switch t := v.(type) {
	case int:
		return float64(t)
	case float64:
		return t
	case json.Number:
		f, _ := t.Float64()
		return f
	default:
		return 0
	}
}

func toInt(v any) int {
	switch t := v.(type) {
	case int:
		return t
	case float64:
		return int(t)
	case json.Number:
		n, _ := t.Int64()
		return int(n)
	default:
		return 0
	}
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

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}
