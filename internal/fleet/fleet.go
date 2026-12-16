// Package fleet is the fleet as one object: what to collect, what it costs to
// carry, what it takes to compute, and what the answer is worth.
//
// `fab design` answers "what do I buy for N GPUs". This answers the question
// that comes before the GPU count, for an installed base of 300,000 machines
// in 26 countries: the signal contract and its volume arithmetic, the feature
// tier, the GPU-hours from parameters x tokens x MFU, the depot stocking plan
// (safety stock, reorder point, EOQ, fill rate), and the contract cohort
// verdicts - sell, decline, monitor.
//
// Three rules, inherited from the rest of the tool: a planning figure is a
// planning figure (every assumption names the measurement that replaces it);
// absence is never zero; and every section can fail - the checks are the
// answer's contract with the reader.
//
// Pure: Build/Summarize/Describe/RenderMarkdown are functions of data, with no
// fabric, no inventory, no network.
package fleet

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/sk1nt/fade-fabric/internal/design"
	"github.com/sk1nt/fade-fabric/internal/jsonx"
	"github.com/sk1nt/fade-fabric/internal/pyfmt"
	"github.com/sk1nt/fade-fabric/internal/spec"
)

// Schema is the fleet model's schema string.
const Schema = "fade-fabric.fleet.v1"

// TelemetrySchema is the signal contract's schema string.
const TelemetrySchema = "fade-fabric.telemetry.v1"

// FleetKeys are the fleet block a request must carry, or the sheet invents a
// payload size.
var FleetKeys = []string{
	"installed_base", "connected_share", "ping_multiplier", "part_families",
	"cadence_bytes", "compression_ratio", "feature_assumptions", "model_assumptions",
	"depot_assumptions", "contract_assumptions",
}

// FeatureKeys are the feature tier's planning figures.
var FeatureKeys = []string{
	"grain_rows_per_unit_day", "feature_expansion", "feature_bytes",
	"sequence_window_days", "sequence_stride_minutes", "sequence_features", "dtype_bytes",
}

// ModelKeys are the compute model's planning figures.
var ModelKeys = []string{
	"params_billions", "tokens_per_retrain", "peak_tflops", "mfu_pct",
	"retrain_runs_per_month", "backtest_scenarios", "backtest_cohorts",
	"gpu_hours_per_backtest", "backtest_quarters_per_year", "embedding_minutes_per_unit",
	"embedding_refreshes_per_month", "inference_queries_per_day", "inference_ms_per_query",
	"days_per_month", "hours_per_month", "utilisation_pct", "headroom_pct", "gpu_round_to",
}

// PodGPUMin and PodGPUMax bound the pod this workload is allowed to ask for:
// an estate of 300k machines is not a 9,000-GPU training fabric.
const (
	PodGPUMin = 24
	PodGPUMax = 128
)

// DepotKeys and ContractKeys are the depot and contract planning figures.
var DepotKeys = []string{"z_score", "order_cost", "holding_rate_pct", "part_families"}
var ContractKeys = []string{
	"margin_pct", "downtime_cost_per_day", "labour_rate_per_hour", "monitor_band_pct",
}

// VerifyKeys are the assumption groups that must name their measurement.
var VerifyKeys = []string{
	"cadence_bytes", "compression_ratio", "ping_multiplier", "model_assumptions",
	"utilisation_pct", "depot_assumptions", "contract_assumptions",
}

// Verdicts are the contract verdicts, in the order the sheet reports them.
var Verdicts = []string{"sell", "decline", "monitor"}

// FieldDomains are the domains whose rows come off the machine, so the
// connected share applies.
var FieldDomains = []string{"asset", "condition", "operation"}

// Signal is one signal of the contract, with the arithmetic the volume model
// needs.
type Signal struct {
	ID                   string
	Domain               string
	Name                 string
	Unit                 string
	Cadence              string
	SamplesPerUnitPerDay float64
	RetentionDays        int
	Source               string
	Feeds                []string
	Why                  string
	Quality              string
}

// AsDict is the signal as the model carries it.
func (s Signal) AsDict() map[string]any {
	return map[string]any{
		"id":                       s.ID,
		"domain":                   s.Domain,
		"name":                     s.Name,
		"unit":                     s.Unit,
		"cadence":                  s.Cadence,
		"samples_per_unit_per_day": s.SamplesPerUnitPerDay,
		"retention_days":           s.RetentionDays,
		"source":                   s.Source,
		"feeds":                    s.Feeds,
		"why":                      s.Why,
		"quality":                  s.Quality,
	}
}

// revText is Python's str() on a contract revision: a JSON integer stays an
// integer, not a float.
func revText(v any) string {
	if n, ok := v.(json.Number); ok {
		return n.String()
	}
	if f, ok := v.(float64); ok && f == math.Trunc(f) {
		return strconv.FormatInt(int64(f), 10)
	}
	return pyfmt.Text(v)
}

func truthy(v any) bool {
	switch n := v.(type) {
	case nil:
		return false
	case bool:
		return n
	case string:
		return n != ""
	case int:
		return n != 0
	case int64:
		return n != 0
	case float64:
		return n != 0
	case json.Number:
		return true
	case []any:
		return len(n) > 0
	case map[string]any:
		return len(n) > 0
	}
	return true
}

// emptyVal is Python's `in (None, "", {}, [])`: the value is absent. Note 0
// is NOT absent here.
func emptyVal(v any) bool {
	switch n := v.(type) {
	case nil:
		return true
	case string:
		return n == ""
	case []any:
		return len(n) == 0
	case map[string]any:
		return len(n) == 0
	}
	return false
}

func num(value any, where, key string) (float64, error) {
	switch v := value.(type) {
	case nil:
	case bool:
	case int:
		return float64(v), nil
	case int64:
		return float64(v), nil
	case float64:
		return v, nil
	case json.Number:
		return v.Float64()
	}
	return 0, &spec.Error{Msg: fmt.Sprintf("%s: %s must be a number, got %s", where, key, pyfmt.PyRepr(value))}
}

// TierFor is the retention tier a sample rate belongs in, from the contract's
// own bands: the highest min_samples_per_day the rate clears wins.
func TierFor(samplesPerDay float64, bands []any, tiers map[string]any) (int, error) {
	ordered := make([]map[string]any, len(bands))
	for i, row := range bands {
		ordered[i] = jsonx.Map(row)
	}
	sort.SliceStable(ordered, func(i, j int) bool {
		return pyfmt.ToInt(ordered[i]["min_samples_per_day"]) > pyfmt.ToInt(ordered[j]["min_samples_per_day"])
	})
	for _, band := range ordered {
		if samplesPerDay >= pyfmt.ToFloat(band["min_samples_per_day"]) {
			tier := pyfmt.Text(band["tier"])
			if _, ok := tiers[tier]; !ok {
				return 0, &spec.Error{Msg: fmt.Sprintf("retention band names tier %s, which is not declared", pyfmt.PyRepr(tier))}
			}
			return pyfmt.ToInt(tiers[tier]), nil
		}
	}
	return 0, &spec.Error{Msg: fmt.Sprintf("no retention band covers %s samples/day", gFmt(samplesPerDay))}
}

// LoadTelemetry reads the signal contract; it refuses it when it would mislead
// the volume model.
func LoadTelemetry(path string) (map[string]any, error) {
	source := path
	b, err := os.ReadFile(source)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, &spec.Error{Msg: fmt.Sprintf("missing file: %s", source)}
		}
		return nil, &spec.Error{Msg: fmt.Sprintf("missing file: %s", source)}
	}
	raw := jsonx.Map(mustDecode(b))
	if pyfmt.Text(raw["schema"]) != TelemetrySchema {
		return nil, &spec.Error{Msg: fmt.Sprintf("%s: schema %s is not %s", source, pyfmt.PyRepr(raw["schema"]), pyfmt.PyRepr(TelemetrySchema))}
	}
	for _, key := range []string{"domains", "cadences", "retention_tiers", "retention_bands", "sources", "models"} {
		if !truthy(raw[key]) {
			return nil, &spec.Error{Msg: fmt.Sprintf("%s: missing %s", source, pyfmt.PyRepr(key))}
		}
	}
	domains := jsonx.Texts(raw["domains"])
	cadenceSet := map[string]bool{}
	for _, row := range jsonx.List(raw["cadences"]) {
		cadenceSet[pyfmt.Text(row)] = true
	}
	cadences := []string{}
	for name := range cadenceSet {
		cadences = append(cadences, name)
	}
	sort.Strings(cadences)
	sourceSet := map[string]bool{}
	for _, row := range jsonx.List(raw["sources"]) {
		sourceSet[pyfmt.Text(row)] = true
	}
	sources := []string{}
	for name := range sourceSet {
		sources = append(sources, name)
	}
	sort.Strings(sources)
	models := jsonx.Texts(raw["models"])
	tiers := map[string]any{}
	for k, v := range jsonx.Map(raw["retention_tiers"]) {
		tiers[k] = pyfmt.ToInt(v)
	}
	bands := jsonx.List(raw["retention_bands"])
	estate := jsonx.Map(raw["estate"])
	if estate == nil {
		estate = map[string]any{}
	}
	for _, key := range []string{"installed_base", "countries", "country_list", "connected_share", "regions"} {
		if !truthy(estate[key]) {
			return nil, &spec.Error{Msg: fmt.Sprintf("%s: estate is missing %s", source, pyfmt.PyRepr(key))}
		}
	}
	signals := []Signal{}
	for _, row := range jsonx.List(raw["signals"]) {
		rec := jsonx.Map(row)
		where := pyfmt.Text(rec["id"])
		if where == "" {
			where = "?"
		}
		for _, key := range []string{
			"id", "domain", "name", "unit", "cadence", "samples_per_unit_per_day",
			"retention_days", "source", "feeds", "why", "quality",
		} {
			if rec[key] == nil {
				return nil, &spec.Error{Msg: fmt.Sprintf("signal %s: missing %s", pyfmt.PyRepr(where), pyfmt.PyRepr(key))}
			}
		}
		if !contains(domains, pyfmt.Text(rec["domain"])) {
			return nil, &spec.Error{Msg: fmt.Sprintf("signal %s: domain %s is not a declared domain", pyfmt.PyRepr(where), pyfmt.PyRepr(pyfmt.Text(rec["domain"])))}
		}
		if !cadenceSet[pyfmt.Text(rec["cadence"])] {
			return nil, &spec.Error{Msg: fmt.Sprintf("signal %s: cadence %s is not declared", pyfmt.PyRepr(where), pyfmt.PyRepr(pyfmt.Text(rec["cadence"])))}
		}
		if !sourceSet[pyfmt.Text(rec["source"])] {
			return nil, &spec.Error{Msg: fmt.Sprintf("signal %s: source %s is not declared", pyfmt.PyRepr(where), pyfmt.PyRepr(pyfmt.Text(rec["source"])))}
		}
		feeds := jsonx.Texts(rec["feeds"])
		if len(feeds) == 0 {
			return nil, &spec.Error{Msg: fmt.Sprintf("signal %s: feeds no model, so it is not collected", pyfmt.PyRepr(where))}
		}
		declared := strings.Join(models, ", ")
		unknown := []string{}
		for _, name := range feeds {
			if !contains(models, name) {
				unknown = append(unknown, name)
			}
		}
		if len(unknown) > 0 {
			sort.Strings(unknown)
			return nil, &spec.Error{Msg: fmt.Sprintf("signal %s: feeds %s, which is not a declared model (%s)", pyfmt.PyRepr(where), strings.Join(unknown, ", "), declared)}
		}
		rate, err := num(rec["samples_per_unit_per_day"], fmt.Sprintf("signal %s", pyfmt.PyRepr(where)), "samples_per_day")
		if err != nil {
			return nil, err
		}
		expected, err := TierFor(rate, bands, tiers)
		if err != nil {
			return nil, err
		}
		recorded := pyfmt.ToInt(rec["retention_days"])
		if recorded != expected {
			return nil, &spec.Error{Msg: fmt.Sprintf("signal %s: retention_days %d at %s samples/day, whose band is %d: retention does not follow the contract's own rule", pyfmt.PyRepr(where), recorded, gFmt(rate), expected)}
		}
		if pyfmt.Text(rec["source"]) == "absent" && pyfmt.Text(rec["cadence"]) != "ondemand" {
			return nil, &spec.Error{Msg: fmt.Sprintf("signal %s: source \"absent\" must be cadence \"ondemand\": absence is declared, never implied by a rate", pyfmt.PyRepr(where))}
		}
		signals = append(signals, Signal{
			ID:                   pyfmt.Text(rec["id"]),
			Domain:               pyfmt.Text(rec["domain"]),
			Name:                 pyfmt.Text(rec["name"]),
			Unit:                 pyfmt.Text(rec["unit"]),
			Cadence:              pyfmt.Text(rec["cadence"]),
			SamplesPerUnitPerDay: rate,
			RetentionDays:        pyfmt.ToInt(rec["retention_days"]),
			Source:               pyfmt.Text(rec["source"]),
			Feeds:                feeds,
			Why:                  pyfmt.Text(rec["why"]),
			Quality:              pyfmt.Text(rec["quality"]),
		})
	}
	if len(signals) < len(domains)*2 {
		return nil, &spec.Error{Msg: fmt.Sprintf("%s: %d signals cannot cover %d domains", source, len(signals), len(domains))}
	}
	return map[string]any{
		"schema":          TelemetrySchema,
		"revision":        raw["revision"],
		"domains":         domains,
		"cadences":        cadences,
		"retention_tiers": tiers,
		"retention_bands": bands,
		"sources":         sources,
		"models":          models,
		"model_specs":     jsonx.List(raw["model_specs"]),
		"estate":          estate,
		"signals":         signals,
	}, nil
}

func mustDecode(b []byte) any {
	var v any
	json.Unmarshal(b, &v)
	return v
}

func contains(hay []string, needle string) bool {
	for _, s := range hay {
		if s == needle {
			return true
		}
	}
	return false
}

// LoadRequest is the pod request: a valid design.v1 sheet plus the fleet
// block. A missing payload size is not defaulted to a byte count.
func LoadRequest(path string) (map[string]any, error) {
	request, err := design.Load(path)
	if err != nil {
		return nil, err
	}
	fleet := jsonx.Map(request["fleet"])
	if fleet == nil {
		return nil, &spec.Error{Msg: fmt.Sprintf("%s: no 'fleet' block: the volume, model and depot arithmetic has no inputs", path)}
	}
	missing := []string{}
	for _, key := range FleetKeys {
		if emptyVal(fleet[key]) {
			missing = append(missing, key)
		}
	}
	if len(missing) > 0 {
		return nil, &spec.Error{Msg: fmt.Sprintf("%s: fleet block is missing %s - a request without these figures invents a payload size", path, strings.Join(missing, ", "))}
	}
	for _, group := range [][2]any{
		{"feature_assumptions", FeatureKeys},
		{"model_assumptions", ModelKeys},
		{"depot_assumptions", DepotKeys},
		{"contract_assumptions", ContractKeys},
	} {
		name := group[0].(string)
		keys := group[1].([]string)
		block := jsonx.Map(fleet[name])
		if block == nil {
			block = map[string]any{}
		}
		absent := []string{}
		for _, key := range keys {
			if emptyVal(block[key]) {
				absent = append(absent, key)
			}
		}
		if len(absent) > 0 {
			return nil, &spec.Error{Msg: fmt.Sprintf("%s: %s is missing %s: every planning figure has to be stated, because the sheet has to name the measurement that replaces it", path, name, strings.Join(absent, ", "))}
		}
	}
	verify := jsonx.Map(fleet["verify_with"])
	if verify == nil {
		verify = map[string]any{}
	}
	unlabelled := []string{}
	for _, key := range VerifyKeys {
		if !truthy(verify[key]) {
			unlabelled = append(unlabelled, key)
		}
	}
	if len(unlabelled) > 0 {
		return nil, &spec.Error{Msg: fmt.Sprintf("%s: verify_with has no measurement named for %s", path, strings.Join(unlabelled, ", "))}
	}
	for _, key := range []string{"depots", "cohorts"} {
		if !truthy(fleet[key]) {
			return nil, &spec.Error{Msg: fmt.Sprintf("%s: fleet block is missing '%s'", path, key)}
		}
	}
	return request, nil
}

// RoundUpTo is the smallest multiple of multiple at or above value (a purchase
// quantity).
func RoundUpTo(value float64, multiple int) int {
	step := multiple
	if step < 1 {
		step = 1
	}
	return step * int(math.Ceil(value/float64(step)))
}

// HumanBytes is bytes as a storage figure, binary units.
func HumanBytes(count float64) string {
	value := count
	for _, unit := range []string{"B", "KiB", "MiB", "GiB", "TiB", "PiB", "EiB"} {
		if math.Abs(value) < 1024.0 || unit == "EiB" {
			if unit == "B" {
				return commas(strconv.FormatFloat(value, 'f', 0, 64)) + " B"
			}
			return commas(strconv.FormatFloat(value, 'f', 1, 64)) + " " + unit
		}
		value /= 1024.0
	}
	return commas(strconv.FormatFloat(value, 'f', 1, 64)) + " EiB"
}

// NormPDF is the standard normal density.
func NormPDF(z float64) float64 {
	return math.Exp(-(z*z)/2.0) / math.Sqrt(2.0*math.Pi)
}

// NormCDF is the standard normal cumulative distribution.
func NormCDF(z float64) float64 {
	return 0.5 * (1.0 + math.Erf(z/math.Sqrt(2.0)))
}

// UnitNormalLoss is E[max(Z-z, 0)] for standard normal Z: the expected units
// short per replenishment cycle at a safety factor of z.
func UnitNormalLoss(z float64) float64 {
	return NormPDF(z) - z*(1.0-NormCDF(z))
}

// SafetyStock is z x sigma over the lead time, with demand over the lead time
// treated Poisson, so sigma = sqrt(daily x lead).
func SafetyStock(z, dailyDemand, leadTimeDays float64) float64 {
	return z * math.Sqrt(math.Max(dailyDemand*leadTimeDays, 0.0))
}

// ReorderPoint is cycle stock over the lead time plus the safety stock.
func ReorderPoint(dailyDemand, leadTimeDays, safety float64) float64 {
	return dailyDemand*leadTimeDays + safety
}

// EconomicOrderQuantity is EOQ = sqrt(2 D S / H), H = unit cost x holding rate.
func EconomicOrderQuantity(annualDemand, orderCost, unitCost, holdingRatePct float64) (float64, error) {
	holding := unitCost * holdingRatePct / 100.0
	if holding <= 0.0 {
		return 0, &spec.Error{Msg: "EOQ needs a positive holding cost: a free shelf is not a plan"}
	}
	return math.Sqrt(2.0 * annualDemand * orderCost / holding), nil
}

// FillRateAt is the cycle service level implied by a reorder point:
// 1 - (sigma x L(z)) / Q.
func FillRateAt(z, sigmaLead, orderQuantity float64) float64 {
	if orderQuantity <= 0.0 {
		return 0.0
	}
	shortage := sigmaLead * UnitNormalLoss(z)
	return math.Max(0.0, math.Min(1.0, 1.0-shortage/orderQuantity))
}

// ExpectedFailuresPerYear is N(t) - N(t-1) from a Weibull cumulative count
// N(t) = (t/eta)^beta.
func ExpectedFailuresPerYear(ageYears, shape, scaleYears float64) (float64, error) {
	eta := scaleYears
	beta := shape
	if eta <= 0.0 {
		return 0, &spec.Error{Msg: "the Weibull scale must be positive: a characteristic life of 0 is not a fit"}
	}
	cumulative := func(years float64) float64 {
		if years <= 0.0 {
			return 0.0
		}
		return math.Pow(years/eta, beta)
	}
	return math.Max(0.0, cumulative(ageYears)-cumulative(ageYears-1.0)), nil
}

// PremiumFor returns (cost of a failure, premium per unit-year).
func PremiumFor(expectedFailures, partsCost, labourHours, labourRate, downtimeCostPerDay, daysDown, marginPct float64) (float64, float64) {
	cost := partsCost + labourHours*labourRate + downtimeCostPerDay*daysDown
	price := expectedFailures * cost * (1.0 + marginPct/100.0)
	return cost, price
}

// VerdictFor is where to sell, where not to, and where to watch.
func VerdictFor(pricePerUnitYear, willingnessToPay, monitorBandPct float64) string {
	wtp := willingnessToPay
	if wtp <= 0.0 {
		return "monitor"
	}
	if pricePerUnitYear > wtp {
		return "decline"
	}
	if pricePerUnitYear > wtp*(1.0-monitorBandPct/100.0) {
		return "monitor"
	}
	return "sell"
}

// population is the population a signal's rows are counted over, named.
func population(signal Signal, estate, fleet map[string]any) (float64, string) {
	base := pyfmt.ToFloat(estate["installed_base"])
	if contains(FieldDomains, signal.Domain) {
		connected := base * pyfmt.ToFloat(estate["connected_share"]) * pyfmt.ToFloat(fleet["ping_multiplier"])
		return connected, "connected units x gateway batch factor"
	}
	if signal.Domain == "inventory" {
		positions := len(jsonx.List(fleet["depots"])) * pyfmt.ToInt(fleet["part_families"])
		return float64(positions), "depot x part-family positions"
	}
	return base, "installed base (back-office rows)"
}

// tierNames orders tier names by days ascending, which is the contract's file
// order for any valid contract (tiers are strictly ordered by days).
func tierNames(tiers map[string]any) []string {
	names := []string{}
	for name := range tiers {
		names = append(names, name)
	}
	sort.Slice(names, func(i, j int) bool { return pyfmt.ToInt(tiers[names[i]]) < pyfmt.ToInt(tiers[names[j]]) })
	return names
}

// Ingest is events and bytes per day, straight out of the contract: rate x
// payload x population.
func Ingest(telemetry, request map[string]any) map[string]any {
	estate := jsonx.Map(telemetry["estate"])
	fleet := jsonx.Map(request["fleet"])
	payload := map[string]float64{}
	for k, v := range jsonx.Map(fleet["cadence_bytes"]) {
		payload[k] = pyfmt.ToFloat(v)
	}
	tiers := map[string]any{}
	for k, v := range jsonx.Map(telemetry["retention_tiers"]) {
		tiers[k] = pyfmt.ToInt(v)
	}
	rows := []any{}
	perDomain := map[string]map[string]float64{}
	perDomainCount := map[string]int{}
	retention := map[string]float64{}
	for _, name := range tierNames(tiers) {
		retention[name] = 0.0
	}
	eventsPerDay := 0.0
	bytesPerDay := 0.0
	pairs := map[string]bool{}
	for _, item := range telemetry["signals"].([]Signal) {
		signal := item
		factor, pop := population(signal, estate, fleet)
		events := signal.SamplesPerUnitPerDay * factor
		bytesDay := events * payload[signal.Cadence]
		eventsPerDay += events
		bytesPerDay += bytesDay
		bucket, ok := perDomain[signal.Domain]
		if !ok {
			bucket = map[string]float64{"events_per_day": 0.0, "bytes_per_day": 0.0}
			perDomain[signal.Domain] = bucket
		}
		bucket["events_per_day"] += events
		bucket["bytes_per_day"] += bytesDay
		perDomainCount[signal.Domain]++
		stored := bytesDay * float64(signal.RetentionDays)
		for name, days := range tiers {
			if pyfmt.ToFloat(days) == float64(signal.RetentionDays) {
				retention[name] += stored
			}
		}
		pairs[signal.Domain+"|"+signal.Cadence] = true
		rows = append(rows, map[string]any{
			"id":              signal.ID,
			"domain":          signal.Domain,
			"cadence":         signal.Cadence,
			"population":      pop,
			"events_per_day":  pyfmt.PyRound(events, 1),
			"bytes_per_day":   pyfmt.PyRound(bytesDay, 1),
			"retention_days":  signal.RetentionDays,
			"retention_bytes": pyfmt.PyRound(stored, 1),
		})
	}
	objectsPerDay := len(pairs) * 24
	perDomainOut := map[string]any{}
	for _, name := range sortedKeys(perDomain) {
		bucket := perDomain[name]
		perDomainOut[name] = map[string]any{
			"signals":        perDomainCount[name],
			"events_per_day": pyfmt.PyRound(bucket["events_per_day"], 1),
			"bytes_per_day":  pyfmt.PyRound(bucket["bytes_per_day"], 1),
		}
	}
	retentionOut := map[string]any{}
	for _, name := range tierNames(tiers) {
		retentionOut[name] = pyfmt.PyRound(retention[name], 1)
	}
	retentionTotal := 0.0
	for _, v := range retention {
		retentionTotal += v
	}
	compression := pyfmt.ToFloat(fleet["compression_ratio"])
	return map[string]any{
		"signals":             rows,
		"per_domain":          perDomainOut,
		"events_per_day":      pyfmt.PyRound(eventsPerDay, 1),
		"events_per_second":   pyfmt.PyRound(eventsPerDay/86400.0, 1),
		"bytes_per_day":       pyfmt.PyRound(bytesPerDay, 1),
		"bytes_per_year":      pyfmt.PyRound(bytesPerDay*365.0, 1),
		"retention_by_tier":   retentionOut,
		"retention_bytes":     pyfmt.PyRound(retentionTotal, 1),
		"lake_bytes_per_year": pyfmt.PyRound(bytesPerDay*365.0/compression, 1),
		"lake_bytes_total_7y": pyfmt.PyRound(bytesPerDay*365.0*7.0/compression, 1),
		"objects_per_day":     objectsPerDay,
		"human": map[string]any{
			"bytes_per_day":       HumanBytes(bytesPerDay),
			"bytes_per_year":      HumanBytes(bytesPerDay * 365.0),
			"retention_bytes":     HumanBytes(retentionTotal),
			"lake_bytes_per_year": HumanBytes(bytesPerDay * 365.0 / compression),
		},
	}
}

func sortedKeys(m map[string]map[string]float64) []string {
	keys := []string{}
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// FeatureStore is the feature tier's own volume: the unit-day grain, the
// engineered expansion, and the sequence tensor the models actually read.
func FeatureStore(telemetry, request map[string]any) map[string]any {
	fleet := jsonx.Map(request["fleet"])
	feats := jsonx.Map(fleet["feature_assumptions"])
	estate := jsonx.Map(telemetry["estate"])
	units := pyfmt.ToInt(estate["installed_base"])
	signals := len(telemetry["signals"].([]Signal))
	features := signals * pyfmt.ToInt(feats["feature_expansion"])
	rowsPerDay := float64(units) * pyfmt.ToFloat(feats["grain_rows_per_unit_day"])
	bytesPerDay := rowsPerDay * float64(features) * pyfmt.ToFloat(feats["feature_bytes"])
	steps := 24.0 * 60.0 / pyfmt.ToFloat(feats["sequence_stride_minutes"]) * pyfmt.ToFloat(feats["sequence_window_days"])
	sequenceBytesPerUnit := steps * pyfmt.ToFloat(feats["sequence_features"]) * pyfmt.ToFloat(feats["dtype_bytes"])
	return map[string]any{
		"grain":                    "unit-day",
		"rows_per_day":             pyfmt.PyRound(rowsPerDay, 1),
		"rows_per_year":            pyfmt.PyRound(rowsPerDay*365.0, 1),
		"source_signals":           signals,
		"features":                 features,
		"feature_expansion":        pyfmt.ToInt(feats["feature_expansion"]),
		"bytes_per_day":            pyfmt.PyRound(bytesPerDay, 1),
		"bytes_per_year":           pyfmt.PyRound(bytesPerDay*365.0, 1),
		"sequence_steps":           int(steps),
		"sequence_features":        pyfmt.ToInt(feats["sequence_features"]),
		"sequence_bytes_per_unit":  pyfmt.PyRound(sequenceBytesPerUnit, 1),
		"sequence_bytes_all_units": pyfmt.PyRound(sequenceBytesPerUnit*float64(units), 1),
		"human": map[string]any{
			"bytes_per_day":            HumanBytes(bytesPerDay),
			"bytes_per_year":           HumanBytes(bytesPerDay * 365.0),
			"sequence_bytes_all_units": HumanBytes(sequenceBytesPerUnit * float64(units)),
		},
	}
}

// GpuHoursPerRetrain is GPU-hours for one training run from parameters, tokens
// and the fraction of peak the job actually achieves: 6 N T flops at
// peak x MFU.
func GpuHoursPerRetrain(paramsBillions, tokens, peakTflops, mfuPct float64) (float64, error) {
	params := paramsBillions * 1e9
	flops := 6.0 * params * tokens
	achieved := peakTflops * 1e12 * (mfuPct / 100.0)
	if achieved <= 0.0 {
		return 0, &spec.Error{Msg: "GPU-hours need a positive peak TFLOPS and MFU: a free training run is not a plan"}
	}
	return flops / (achieved * 3600.0), nil
}

// Compute is GPU-hours per month by workload, then the GPU count that carries
// them.
func Compute(telemetry, request map[string]any) (map[string]any, error) {
	fleet := jsonx.Map(request["fleet"])
	model := jsonx.Map(fleet["model_assumptions"])
	units := pyfmt.ToInt(fleet["installed_base"])
	retrainHours, err := GpuHoursPerRetrain(
		pyfmt.ToFloat(model["params_billions"]),
		pyfmt.ToFloat(model["tokens_per_retrain"]),
		pyfmt.ToFloat(model["peak_tflops"]),
		pyfmt.ToFloat(model["mfu_pct"]),
	)
	if err != nil {
		return nil, err
	}
	runs := pyfmt.ToFloat(model["retrain_runs_per_month"])
	backtestTotal := pyfmt.ToFloat(model["backtest_scenarios"]) * pyfmt.ToFloat(model["backtest_cohorts"]) * pyfmt.ToFloat(model["gpu_hours_per_backtest"])
	embeddingHours := float64(units) * pyfmt.ToFloat(model["embedding_minutes_per_unit"]) / 60.0 * pyfmt.ToFloat(model["embedding_refreshes_per_month"])
	inferenceHours := pyfmt.ToFloat(model["inference_queries_per_day"]) * pyfmt.ToFloat(model["inference_ms_per_query"]) / 1000.0 / 3600.0 * pyfmt.ToFloat(model["days_per_month"])
	workloads := []any{
		map[string]any{
			"id":                  "retrain",
			"driver":              fmt.Sprintf("%s retrains x %s GPU-h", gFmt(runs), commaF0(retrainHours)),
			"gpu_hours_per_month": pyfmt.PyRound(runs*retrainHours, 1),
		},
		map[string]any{
			"id": "quarterly_backtest",
			"driver": fmt.Sprintf("%s scenarios x %s cohorts x %s GPU-h, spread over %s quarters",
				pyfmt.Text(model["backtest_scenarios"]), pyfmt.Text(model["backtest_cohorts"]),
				pyfmt.Text(model["gpu_hours_per_backtest"]), pyfmt.Text(model["backtest_quarters_per_year"])),
			"gpu_hours_per_month": pyfmt.PyRound(backtestTotal*pyfmt.ToFloat(model["backtest_quarters_per_year"])/12.0, 1),
		},
		map[string]any{
			"id": "embedding_refresh",
			"driver": fmt.Sprintf("%s units x %s min x %s refreshes/month",
				commaInt(units), pyfmt.Text(model["embedding_minutes_per_unit"]), pyfmt.Text(model["embedding_refreshes_per_month"])),
			"gpu_hours_per_month": pyfmt.PyRound(embeddingHours, 1),
		},
		map[string]any{
			"id": "inference_scoring",
			"driver": fmt.Sprintf("%s queries/day x %s ms",
				commaInt(pyfmt.ToInt(model["inference_queries_per_day"])), pyfmt.Text(model["inference_ms_per_query"])),
			"gpu_hours_per_month": pyfmt.PyRound(inferenceHours, 1),
		},
	}
	total := 0.0
	for _, row := range workloads {
		total += pyfmt.ToFloat(jsonx.Map(row)["gpu_hours_per_month"])
	}
	available := pyfmt.ToFloat(model["hours_per_month"]) * pyfmt.ToFloat(model["utilisation_pct"]) / 100.0
	raw := total / available
	withHeadroom := raw * (1.0 + pyfmt.ToFloat(model["headroom_pct"])/100.0)
	gpus := RoundUpTo(withHeadroom, pyfmt.ToInt(model["gpu_round_to"]))
	return map[string]any{
		"model": map[string]any{
			"params_billions":          pyfmt.ToFloat(model["params_billions"]),
			"tokens_per_retrain":       pyfmt.ToFloat(model["tokens_per_retrain"]),
			"flops_per_retrain":        pyfmt.PyRound(6.0*pyfmt.ToFloat(model["params_billions"])*1e9*pyfmt.ToFloat(model["tokens_per_retrain"]), 0),
			"peak_tflops_per_gpu":      pyfmt.ToFloat(model["peak_tflops"]),
			"mfu_pct":                  pyfmt.ToFloat(model["mfu_pct"]),
			"gpu_hours_per_retrain":    pyfmt.PyRound(retrainHours, 1),
			"tokens_per_retrain_human": commas(strconv.FormatFloat(pyfmt.ToFloat(model["tokens_per_retrain"])/1e9, 'f', 0, 64)) + " B tokens",
		},
		"workloads":               workloads,
		"gpu_hours_per_month":     pyfmt.PyRound(total, 1),
		"gpu_hours_per_quarter":   pyfmt.PyRound(total*3.0, 1),
		"hours_available_per_gpu": pyfmt.PyRound(available, 1),
		"gpus_from_load":          pyfmt.PyRound(raw, 2),
		"gpus_with_headroom":      pyfmt.PyRound(withHeadroom, 2),
		"headroom_pct":            pyfmt.ToFloat(model["headroom_pct"]),
		"utilisation_pct":         pyfmt.ToFloat(model["utilisation_pct"]),
		"gpus":                    gpus,
		"nodes":                   RoundUpTo(float64(gpus)/8.0, 1),
		"gpu_round_to":            pyfmt.ToInt(model["gpu_round_to"]),
		"pod_range":               []int{PodGPUMin, PodGPUMax},
	}, nil
}

// rateRow is the fleet-wide annual demand rate for one part family, in units.
func rateRow(row map[string]any) float64 {
	return pyfmt.ToFloat(row["failures_per_unit_year"]) * pyfmt.ToFloat(row["affinity"])
}

// Depots is the stocking plan per depot: demand from the installed base, the
// variance the lead time carries, the reorder point that follows, and the fill
// rate it buys.
func Depots(request map[string]any) (map[string]any, error) {
	fleet := jsonx.Map(request["fleet"])
	plan := jsonx.Map(fleet["depot_assumptions"])
	z := pyfmt.ToFloat(plan["z_score"])
	families := jsonx.List(plan["part_families"])
	rate := 0.0
	exposure := 0.0
	for _, row := range families {
		r := jsonx.Map(row)
		rate += pyfmt.ToFloat(r["failures_per_unit_year"]) * pyfmt.ToFloat(r["affinity"])
		exposure += pyfmt.ToFloat(r["failures_per_unit_year"]) * pyfmt.ToFloat(r["affinity"]) * pyfmt.ToFloat(r["unit_cost"])
	}
	weightedCost := 0.0
	if rate != 0 {
		weightedCost = exposure / rate
	}
	base := pyfmt.ToInt(fleet["installed_base"])
	familyRows := []any{}
	for _, row := range families {
		r := jsonx.Map(row)
		familyRows = append(familyRows, map[string]any{
			"family":                 pyfmt.Text(r["family"]),
			"failures_per_unit_year": pyfmt.ToFloat(r["failures_per_unit_year"]),
			"affinity":               pyfmt.ToFloat(r["affinity"]),
			"unit_cost":              pyfmt.ToFloat(r["unit_cost"]),
			"annual_units_fleet":     pyfmt.PyRound(float64(base)*rateRow(r), 1),
		})
	}
	rows := []any{}
	for _, item := range jsonx.List(fleet["depots"]) {
		depot := jsonx.Map(item)
		served := pyfmt.ToInt(depot["served_units"])
		lead := pyfmt.ToFloat(depot["lead_time_days"])
		factor := pyfmt.ToFloat(orDefault(depot["demand_factor"], 1.0))
		annual := float64(served) * rate * factor
		daily := annual / 365.0
		sigma := math.Sqrt(math.Max(daily*lead, 0.0))
		safety := SafetyStock(z, daily, lead)
		point := ReorderPoint(daily, lead, safety)
		quantity, err := EconomicOrderQuantity(annual, pyfmt.ToFloat(plan["order_cost"]), weightedCost, pyfmt.ToFloat(plan["holding_rate_pct"]))
		if err != nil {
			return nil, err
		}
		rows = append(rows, map[string]any{
			"name":                 pyfmt.Text(depot["name"]),
			"region":               orText(depot["region"], "?"),
			"served_units":         served,
			"lead_time_days":       lead,
			"demand_factor":        factor,
			"annual_demand_units":  pyfmt.PyRound(annual, 1),
			"daily_demand_units":   pyfmt.PyRound(daily, 2),
			"sigma_over_lead_time": pyfmt.PyRound(sigma, 1),
			"safety_stock_units":   pyfmt.PyRound(safety, 1),
			"reorder_point":        pyfmt.PyRound(point, 1),
			"order_quantity_units": pyfmt.PyRound(quantity, 1),
			"implied_fill_rate":    pyfmt.PyRound(FillRateAt(z, sigma, quantity), 5),
			"z_score":              z,
		})
	}
	return map[string]any{
		"service_factor_z":          z,
		"demand_rate_per_unit_year": pyfmt.PyRound(rate, 4),
		"weighted_unit_cost":        pyfmt.PyRound(weightedCost, 2),
		"order_cost":                pyfmt.ToFloat(plan["order_cost"]),
		"holding_rate_pct":          pyfmt.ToFloat(plan["holding_rate_pct"]),
		"part_families":             familyRows,
		"rows":                      rows,
	}, nil
}

func orDefault(v any, def float64) any {
	if v == nil {
		return def
	}
	return v
}

func orText(v any, def string) string {
	if v == nil {
		return def
	}
	return pyfmt.Text(v)
}

// Contracts is the cohort table: expected failures, cost of a failure, the
// premium that clears it, and the verdict.
func Contracts(request map[string]any) (map[string]any, error) {
	fleet := jsonx.Map(request["fleet"])
	terms := jsonx.Map(fleet["contract_assumptions"])
	margin := pyfmt.ToFloat(terms["margin_pct"])
	band := pyfmt.ToFloat(terms["monitor_band_pct"])
	rows := []any{}
	for _, item := range jsonx.List(fleet["cohorts"]) {
		cohort := jsonx.Map(item)
		failures, err := ExpectedFailuresPerYear(
			pyfmt.ToFloat(cohort["age_years"]), pyfmt.ToFloat(cohort["weibull_shape"]), pyfmt.ToFloat(cohort["weibull_scale_years"]))
		if err != nil {
			return nil, err
		}
		labourRate := pyfmt.ToFloat(orDefault(cohort["labour_rate_per_hour"], pyfmt.ToFloat(terms["labour_rate_per_hour"])))
		downtime := pyfmt.ToFloat(orDefault(cohort["downtime_cost_per_day"], pyfmt.ToFloat(terms["downtime_cost_per_day"])))
		cost, price := PremiumFor(
			failures,
			pyfmt.ToFloat(cohort["parts_cost_per_failure"]),
			pyfmt.ToFloat(cohort["labour_hours_per_failure"]),
			labourRate,
			downtime,
			pyfmt.ToFloat(cohort["days_down_per_failure"]),
			margin,
		)
		wtp := pyfmt.ToFloat(cohort["willingness_to_pay_per_unit_year"])
		units := pyfmt.ToInt(orDefault(cohort["units"], 0))
		ratio := any(nil)
		if wtp != 0 {
			ratio = pyfmt.PyRound(price/wtp, 3)
		}
		rows = append(rows, map[string]any{
			"id":                               pyfmt.Text(cohort["id"]),
			"age_band":                         pyfmt.Text(cohort["age_band"]),
			"duty_class":                       pyfmt.Text(cohort["duty_class"]),
			"region":                           pyfmt.Text(cohort["region"]),
			"units":                            units,
			"age_years":                        pyfmt.ToFloat(cohort["age_years"]),
			"weibull_shape":                    pyfmt.ToFloat(cohort["weibull_shape"]),
			"weibull_scale_years":              pyfmt.ToFloat(cohort["weibull_scale_years"]),
			"expected_failures_per_unit_year":  pyfmt.PyRound(failures, 4),
			"cost_per_failure":                 pyfmt.PyRound(cost, 1),
			"premium_per_unit_year":            pyfmt.PyRound(price, 1),
			"willingness_to_pay_per_unit_year": wtp,
			"premium_to_willingness":           ratio,
			"annual_premium_at_full_attach":    pyfmt.PyRound(price*float64(units), 1),
			"verdict":                          VerdictFor(price, wtp, band),
		})
	}
	counts := map[string]any{}
	for _, verdict := range Verdicts {
		counts[verdict] = 0
	}
	for _, row := range rows {
		counts[pyfmt.Text(jsonx.Map(row)["verdict"])] = pyfmt.ToInt(counts[pyfmt.Text(jsonx.Map(row)["verdict"])]) + 1
	}
	unitsByVerdict := map[string]any{}
	for _, verdict := range Verdicts {
		total := 0
		for _, row := range rows {
			r := jsonx.Map(row)
			if pyfmt.Text(r["verdict"]) == verdict {
				total += pyfmt.ToInt(r["units"])
			}
		}
		unitsByVerdict[verdict] = total
	}
	return map[string]any{
		"margin_pct":            margin,
		"monitor_band_pct":      band,
		"downtime_cost_per_day": pyfmt.ToFloat(terms["downtime_cost_per_day"]),
		"labour_rate_per_hour":  pyfmt.ToFloat(terms["labour_rate_per_hour"]),
		"rows":                  rows,
		"verdict_counts":        counts,
		"units_by_verdict":      unitsByVerdict,
	}, nil
}

// tierOrder reports whether the declared tiers are strictly ordered by days:
// hot shortest, cold longest.
func tierOrder(tiers map[string]any) bool {
	days := []int{}
	for _, name := range []string{"hot", "warm", "cold"} {
		if v, ok := tiers[name]; ok {
			days = append(days, pyfmt.ToInt(v))
		}
	}
	if len(days) != 3 {
		return false
	}
	for i := range days[:len(days)-1] {
		if days[i] >= days[i+1] {
			return false
		}
	}
	return true
}

func checksOf(model map[string]any, signals []Signal) []any {
	estate := jsonx.Map(model["estate"])
	ingest := jsonx.Map(model["ingest"])
	compute := jsonx.Map(model["compute"])
	fabric := jsonx.Map(model["fabric"])
	depotRows := jsonx.List(model["depots"])
	contractRows := jsonx.List(model["contracts"])
	tiers := map[string]any{}
	for k, v := range jsonx.Map(model["retention_tiers"]) {
		tiers[k] = pyfmt.ToInt(v)
	}
	regionUnits := 0
	for _, row := range jsonx.List(estate["regions"]) {
		regionUnits += pyfmt.ToInt(jsonx.Map(row)["units"])
	}
	fabricFails := []string{}
	for _, row := range jsonx.List(fabric["checks"]) {
		r := jsonx.Map(row)
		if ok, _ := r["ok"].(bool); !ok {
			fabricFails = append(fabricFails, pyfmt.Text(r["id"]))
		}
	}
	sort.Strings(fabricFails)
	verdicts := map[string]bool{}
	for _, row := range contractRows {
		verdicts[pyfmt.Text(jsonx.Map(row)["verdict"])] = true
	}
	bands := jsonx.List(model["retention_bands"])
	perDomain := jsonx.Map(ingest["per_domain"])
	perDomainNames := []string{}
	for name := range perDomain {
		perDomainNames = append(perDomainNames, name)
	}
	sort.Strings(perDomainNames)
	domainDetail := []string{}
	domainsOK := true
	for _, name := range perDomainNames {
		row := jsonx.Map(perDomain[name])
		if pyfmt.ToInt(row["signals"]) < 2 {
			domainsOK = false
		}
		domainDetail = append(domainDetail, fmt.Sprintf("%s %d", name, pyfmt.ToInt(row["signals"])))
	}
	retentionOK := tierOrder(tiers)
	for _, signal := range signals {
		expected, err := TierFor(signal.SamplesPerUnitPerDay, bands, tiers)
		if err != nil || expected != signal.RetentionDays {
			retentionOK = false
		}
	}
	tierDetail := []string{}
	retentionByTier := jsonx.Map(ingest["retention_by_tier"])
	for _, name := range tierNames(tiers) {
		tierDetail = append(tierDetail, fmt.Sprintf("%s %s", name, HumanBytes(pyfmt.ToFloat(retentionByTier[name]))))
	}
	depotROPs := []float64{}
	fills := []float64{}
	for _, row := range depotRows {
		r := jsonx.Map(row)
		depotROPs = append(depotROPs, pyfmt.ToFloat(r["reorder_point"]))
		fills = append(fills, pyfmt.ToFloat(r["implied_fill_rate"]))
	}
	sort.Float64s(depotROPs)
	sort.Float64s(fills)
	contractTerms := jsonx.Map(model["contract_terms"])
	counts := jsonx.Map(contractTerms["verdict_counts"])
	verdictDetail := []string{}
	for _, verdict := range Verdicts {
		verdictDetail = append(verdictDetail, fmt.Sprintf("%s %d", verdict, pyfmt.ToInt(counts[verdict])))
	}
	assumptions := jsonx.Map(model["assumptions"])
	verify := jsonx.Map(assumptions["verify_with"])
	assumptionsOK := true
	for _, key := range VerifyKeys {
		if !truthy(verify[key]) {
			assumptionsOK = false
		}
	}
	stages := jsonx.List(fabric["stages"])
	bom := jsonx.Map(fabric["bom"])
	lastNodes := 0
	if len(stages) > 0 {
		lastNodes = pyfmt.ToInt(jsonx.Map(stages[len(stages)-1])["nodes"])
	}
	return []any{
		map[string]any{
			"id": "estate.units",
			"ok": regionUnits == pyfmt.ToInt(estate["installed_base"]),
			"detail": fmt.Sprintf("regions account for %s of %s units",
				commaInt(regionUnits), commaInt(pyfmt.ToInt(estate["installed_base"]))),
		},
		map[string]any{
			"id": "estate.countries",
			"ok": len(jsonx.List(estate["country_list"])) == pyfmt.ToInt(estate["countries"]),
			"detail": fmt.Sprintf("%d countries declared of %s",
				len(jsonx.List(estate["country_list"])), pyfmt.Text(estate["countries"])),
		},
		map[string]any{
			"id":     "signals.resolve",
			"ok":     allFeeds(signals),
			"detail": fmt.Sprintf("%d signals, every one feeding a declared model", len(signals)),
		},
		map[string]any{
			"id":     "signals.domains",
			"ok":     domainsOK && len(perDomain) >= 6,
			"detail": fmt.Sprintf("%d domains carry the volume: %s", len(perDomain), strings.Join(domainDetail, ", ")),
		},
		map[string]any{
			"id": "retention.monotonic",
			"ok": retentionOK,
			"detail": fmt.Sprintf("tiers %s strictly ordered, every signal in its band; bytes per tier: %s",
				pyDictRepr(tiers, tierNames(tiers)), strings.Join(tierDetail, ", ")),
		},
		map[string]any{
			"id": "ingest.positive",
			"ok": pyfmt.ToFloat(ingest["events_per_day"]) > 0 && pyfmt.ToFloat(ingest["bytes_per_day"]) > 0,
			"detail": fmt.Sprintf("%s events/day = %s/s, %s/day",
				commaF0(pyfmt.ToFloat(ingest["events_per_day"])), commaF0(pyfmt.ToFloat(ingest["events_per_second"])),
				pyfmt.Text(jsonx.Map(ingest["human"])["bytes_per_day"])),
		},
		map[string]any{
			"id": "compute.positive",
			"ok": pyfmt.ToFloat(compute["gpu_hours_per_month"]) > 0 && pyfmt.ToInt(compute["gpus"]) > 0,
			"detail": fmt.Sprintf("%s GPU-h/month -> %d GPUs",
				commaF0(pyfmt.ToFloat(compute["gpu_hours_per_month"])), pyfmt.ToInt(compute["gpus"])),
		},
		map[string]any{
			"id": "sizing.consistent",
			"ok": pyfmt.ToInt(compute["gpus"]) == pyfmt.ToInt(jsonx.Map(model["request"])["target_gpus"]),
			"detail": fmt.Sprintf("the load says %d GPUs and the request asks for %d",
				pyfmt.ToInt(compute["gpus"]), pyfmt.ToInt(jsonx.Map(model["request"])["target_gpus"])),
		},
		map[string]any{
			"id": "pod.range",
			"ok": pyfmt.ToInt(compute["gpus"]) >= PodGPUMin && pyfmt.ToInt(compute["gpus"]) <= PodGPUMax,
			"detail": fmt.Sprintf("%d GPUs against the %d-%d pod range a %s-machine telematics workload justifies",
				pyfmt.ToInt(compute["gpus"]), PodGPUMin, PodGPUMax, commaInt(pyfmt.ToInt(estate["installed_base"]))),
		},
		map[string]any{
			"id": "fabric.sheet",
			"ok": len(fabricFails) == 0,
			"detail": "the pod's fabric sheet passes every check" +
				orEmpty(len(fabricFails) > 0, fmt.Sprintf("; failed: %s", strings.Join(fabricFails, ", "))),
		},
		map[string]any{
			"id":     "stages.cover",
			"ok":     len(stages) > 0 && lastNodes == pyfmt.ToInt(bom["nodes"]),
			"detail": fmt.Sprintf("waves build %d of %d nodes", lastNodes, pyfmt.ToInt(bom["nodes"])),
		},
		map[string]any{
			"id": "depot.rop_positive",
			"ok": len(depotRows) > 0 && allPositiveROP(depotRows) && allFillInBand(fills),
			"detail": fmt.Sprintf("%d depots, reorder points %s-%s units, fill rate %.3f%%-%.3f%%",
				len(depotRows), commaF0(depotROPs[0]), commaF0(depotROPs[len(depotROPs)-1]),
				fills[0]*100, fills[len(fills)-1]*100),
		},
		map[string]any{
			"id":     "contract.verdicts_valid",
			"ok":     len(contractRows) > 0 && verdictsSubset(verdicts),
			"detail": fmt.Sprintf("%d cohorts, verdicts from %s", len(contractRows), strings.Join(Verdicts, ", ")),
		},
		map[string]any{
			"id":     "contract.separated",
			"ok":     len(verdicts) == len(Verdicts) && verdictsSubset(verdicts),
			"detail": "the cohort table separates into sell, decline and monitor: " + strings.Join(verdictDetail, ", "),
		},
		map[string]any{
			"id":     "assumptions.stated",
			"ok":     assumptionsOK,
			"detail": fmt.Sprintf("%d planning figures each name the measurement that replaces them", len(verify)),
		},
	}
}

func allFeeds(signals []Signal) bool {
	for _, signal := range signals {
		if len(signal.Feeds) == 0 {
			return false
		}
	}
	return true
}

func allPositiveROP(rows []any) bool {
	for _, row := range rows {
		if pyfmt.ToFloat(jsonx.Map(row)["reorder_point"]) <= 0 {
			return false
		}
	}
	return true
}

func allFillInBand(fills []float64) bool {
	for _, f := range fills {
		if !(f > 0.0 && f <= 1.0) {
			return false
		}
	}
	return true
}

func verdictsSubset(verdicts map[string]bool) bool {
	for verdict := range verdicts {
		if !contains(Verdicts, verdict) {
			return false
		}
	}
	return true
}

func orEmpty(cond bool, text string) string {
	if cond {
		return text
	}
	return ""
}

// pyDictRepr is Python's dict repr for the int-valued tier map, in the given
// key order.
func pyDictRepr(tiers map[string]any, order []string) string {
	parts := []string{}
	for _, name := range order {
		parts = append(parts, fmt.Sprintf("'%s': %d", name, pyfmt.ToInt(tiers[name])))
	}
	return "{" + strings.Join(parts, ", ") + "}"
}

// Build is the whole answer, as one object, from the contract and the request
// and nothing else.
func Build(telemetryPath, requestPath, practicesPath, gatesPath, root string) (map[string]any, error) {
	telemetry, err := LoadTelemetry(telemetryPath)
	if err != nil {
		return nil, err
	}
	request, err := LoadRequest(requestPath)
	if err != nil {
		return nil, err
	}
	estate := jsonx.Map(telemetry["estate"])
	fleet := jsonx.Map(request["fleet"])
	if pyfmt.ToInt(estate["installed_base"]) != pyfmt.ToInt(fleet["installed_base"]) {
		return nil, &spec.Error{Msg: fmt.Sprintf("the contract's installed base %s is not the request's %s: the volume model has two answers",
			pyfmt.Text(estate["installed_base"]), pyfmt.Text(fleet["installed_base"]))}
	}
	gpus := pyfmt.ToInt(request["target_gpus"])
	fabric, err := design.Build(gpus, request, practicesPath, gatesPath, root)
	if err != nil {
		return nil, err
	}
	depotPlan, err := Depots(request)
	if err != nil {
		return nil, err
	}
	cohortTerms, err := Contracts(request)
	if err != nil {
		return nil, err
	}
	ingest := Ingest(telemetry, request)
	store := FeatureStore(telemetry, request)
	compute, err := Compute(telemetry, request)
	if err != nil {
		return nil, err
	}
	fabricBOM := jsonx.Map(fabric["bom"])
	assumptions := jsonx.Map(fabric["assumptions"])
	signals := telemetry["signals"].([]Signal)
	model := map[string]any{
		"schema":             Schema,
		"id":                 pyfmt.Text(request["id"]),
		"title":              pyfmt.Text(request["title"]),
		"telemetry_revision": telemetry["revision"],
		"estate": map[string]any{
			"installed_base":  pyfmt.ToInt(estate["installed_base"]),
			"countries":       pyfmt.ToInt(estate["countries"]),
			"country_list":    jsonx.Texts(estate["country_list"]),
			"connected_share": pyfmt.ToFloat(estate["connected_share"]),
			"part_families":   pyfmt.ToInt(fleet["part_families"]),
			"depots":          depotNames(fleet),
			"regions":         jsonx.List(estate["regions"]),
		},
		"request": map[string]any{
			"id":          pyfmt.Text(request["id"]),
			"target_gpus": gpus,
			"path":        requestPath,
		},
		"signal_index":    signalDicts(signals),
		"retention_tiers": jsonx.Map(telemetry["retention_tiers"]),
		"retention_bands": jsonx.List(telemetry["retention_bands"]),
		"models":          jsonx.List(telemetry["models"]),
		"model_specs":     jsonx.List(telemetry["model_specs"]),
		"ingest":          ingest,
		"feature_store":   store,
		"compute":         compute,
		"cluster": map[string]any{
			"gpus":              fabricBOM["gpu_capacity"],
			"requested_gpus":    gpus,
			"nodes":             fabricBOM["nodes"],
			"accelerator_class": pyfmt.Text(jsonx.Map(request["node"])["name"]),
			"fabric":            fabricBOM,
		},
		"depots":         depotPlan["rows"],
		"depot_plan":     withoutKey(depotPlan, "rows"),
		"contracts":      cohortTerms["rows"],
		"contract_terms": withoutKey(cohortTerms, "rows"),
		"assumptions": map[string]any{
			"verify_with":       orMap(fleet["verify_with"]),
			"cadence_bytes":     jsonx.Map(fleet["cadence_bytes"]),
			"ping_multiplier":   pyfmt.ToFloat(fleet["ping_multiplier"]),
			"compression_ratio": pyfmt.ToFloat(fleet["compression_ratio"]),
			"fabric":            assumptions,
		},
		"fabric":     fabric,
		"operations": orEmptyMap(fabric["operations"]),
	}
	model["checks"] = checksOf(model, signals)
	model["totals"] = totalsOf(model, signals)
	return model, nil
}

func signalDicts(signals []Signal) []any {
	out := []any{}
	for _, signal := range signals {
		out = append(out, signal.AsDict())
	}
	return out
}

func asSignals(v any) []Signal {
	out := []Signal{}
	for _, item := range jsonx.List(v) {
		row := jsonx.Map(item)
		out = append(out, Signal{
			ID:                   pyfmt.Text(row["id"]),
			Domain:               pyfmt.Text(row["domain"]),
			Name:                 pyfmt.Text(row["name"]),
			Unit:                 pyfmt.Text(row["unit"]),
			Cadence:              pyfmt.Text(row["cadence"]),
			SamplesPerUnitPerDay: pyfmt.ToFloat(row["samples_per_unit_per_day"]),
			RetentionDays:        pyfmt.ToInt(row["retention_days"]),
			Source:               pyfmt.Text(row["source"]),
			Feeds:                jsonx.Texts(row["feeds"]),
			Why:                  pyfmt.Text(row["why"]),
			Quality:              pyfmt.Text(row["quality"]),
		})
	}
	return out
}

func depotNames(fleet map[string]any) []string {
	names := []string{}
	for _, row := range jsonx.List(fleet["depots"]) {
		names = append(names, pyfmt.Text(jsonx.Map(row)["name"]))
	}
	return names
}

func withoutKey(m map[string]any, key string) map[string]any {
	out := map[string]any{}
	for k, v := range m {
		if k != key {
			out[k] = v
		}
	}
	return out
}

func orMap(v any) map[string]any {
	if m := jsonx.Map(v); m != nil {
		return m
	}
	return map[string]any{}
}

func orEmptyMap(v any) map[string]any {
	if m := jsonx.Map(v); m != nil {
		return m
	}
	return map[string]any{}
}

func totalsOf(model map[string]any, signals []Signal) map[string]any {
	ingest := jsonx.Map(model["ingest"])
	compute := jsonx.Map(model["compute"])
	bom := jsonx.Map(jsonx.Map(model["fabric"])["bom"])
	contractTerms := jsonx.Map(model["contract_terms"])
	unitsByVerdict := jsonx.Map(contractTerms["units_by_verdict"])
	failed := []string{}
	for _, row := range jsonx.List(model["checks"]) {
		r := jsonx.Map(row)
		if ok, _ := r["ok"].(bool); !ok {
			failed = append(failed, pyfmt.Text(r["id"]))
		}
	}
	sort.Strings(failed)
	return map[string]any{
		"signals":                   len(signals),
		"domains":                   len(jsonx.Map(ingest["per_domain"])),
		"events_per_day":            ingest["events_per_day"],
		"bytes_per_day":             ingest["bytes_per_day"],
		"bytes_per_day_human":       jsonx.Map(ingest["human"])["bytes_per_day"],
		"retention_bytes_human":     jsonx.Map(ingest["human"])["retention_bytes"],
		"lake_bytes_per_year_human": jsonx.Map(ingest["human"])["lake_bytes_per_year"],
		"features":                  jsonx.Map(model["feature_store"])["features"],
		"gpu_hours_per_month":       compute["gpu_hours_per_month"],
		"gpus":                      jsonx.Map(model["cluster"])["gpus"],
		"nodes":                     bom["nodes"],
		"leaves":                    bom["leaves"],
		"spines":                    bom["spines"],
		"kw_it":                     bom["kw_it"],
		"depots":                    len(jsonx.List(model["depots"])),
		"cohorts":                   len(jsonx.List(model["contracts"])),
		"sell_units":                unitsByVerdict["sell"],
		"decline_units":             unitsByVerdict["decline"],
		"monitor_units":             unitsByVerdict["monitor"],
		"checks_failed":             failed,
	}
}

// Summarize is the one-line answer.
func Summarize(model map[string]any) string {
	totals := jsonx.Map(model["totals"])
	fails := strings.Join(jsonx.Texts(totals["checks_failed"]), ", ")
	if fails == "" {
		fails = "none"
	}
	return fmt.Sprintf("%s: %d signals over %d domains -> %s events/day, %s/day, %s retained; %s GPU-h/month -> %v GPUs / %v nodes (%v leaf, %v spine, %s kW IT); %d depots, %d cohorts (sell %s / decline %s / monitor %s units); checks failed: %s",
		pyfmt.Text(model["id"]), pyfmt.ToInt(totals["signals"]), pyfmt.ToInt(totals["domains"]),
		commaF0(pyfmt.ToFloat(totals["events_per_day"])), pyfmt.Text(totals["bytes_per_day_human"]),
		pyfmt.Text(totals["retention_bytes_human"]),
		commaF0(pyfmt.ToFloat(totals["gpu_hours_per_month"])), totals["gpus"], totals["nodes"],
		totals["leaves"], totals["spines"], commaF0(pyfmt.ToFloat(totals["kw_it"])),
		pyfmt.ToInt(totals["depots"]), pyfmt.ToInt(totals["cohorts"]),
		commaInt(pyfmt.ToInt(totals["sell_units"])), commaInt(pyfmt.ToInt(totals["decline_units"])),
		commaInt(pyfmt.ToInt(totals["monitor_units"])), fails)
}

func cell(text string) string {
	return strings.ReplaceAll(strings.ReplaceAll(text, "|", "/"), "\n", " ")
}

// Describe is the terminal view: the answer in the order the questions get
// asked.
func Describe(model map[string]any) string {
	totals := jsonx.Map(model["totals"])
	ingest := jsonx.Map(model["ingest"])
	compute := jsonx.Map(model["compute"])
	bom := jsonx.Map(jsonx.Map(model["fabric"])["bom"])
	estate := jsonx.Map(model["estate"])
	lines := []string{
		fmt.Sprintf("# %s  [%s]", pyfmt.Text(model["title"]), pyfmt.Text(model["id"])),
		Summarize(model),
		"",
		fmt.Sprintf("Estate            %s units, %d countries, %d depots",
			commaInt(pyfmt.ToInt(estate["installed_base"])), pyfmt.ToInt(estate["countries"]),
			len(jsonx.List(estate["depots"]))),
		fmt.Sprintf("Collect           %d signals over %d domains",
			pyfmt.ToInt(totals["signals"]), pyfmt.ToInt(totals["domains"])),
	}
	perDomain := jsonx.Map(ingest["per_domain"])
	names := []string{}
	for name := range perDomain {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		row := jsonx.Map(perDomain[name])
		lines = append(lines, fmt.Sprintf("  %-12s %3d signals  %15s events/day  %s/day",
			name, pyfmt.ToInt(row["signals"]), commaF0(pyfmt.ToFloat(row["events_per_day"])),
			HumanBytes(pyfmt.ToFloat(row["bytes_per_day"]))))
	}
	lines = append(lines,
		fmt.Sprintf("Carry             %s/day raw, %s retained, %s/yr in the lake",
			pyfmt.Text(jsonx.Map(ingest["human"])["bytes_per_day"]),
			pyfmt.Text(jsonx.Map(ingest["human"])["retention_bytes"]),
			pyfmt.Text(jsonx.Map(ingest["human"])["lake_bytes_per_year"])),
		fmt.Sprintf("Compute           %sB params, %s, MFU %s%% -> %s GPU-h per retrain",
			gFmt(pyfmt.ToFloat(jsonx.Map(compute["model"])["params_billions"])),
			pyfmt.Text(jsonx.Map(compute["model"])["tokens_per_retrain_human"]),
			gFmt(pyfmt.ToFloat(jsonx.Map(compute["model"])["mfu_pct"])),
			commaF0(pyfmt.ToFloat(jsonx.Map(compute["model"])["gpu_hours_per_retrain"]))),
	)
	for _, item := range jsonx.List(compute["workloads"]) {
		row := jsonx.Map(item)
		lines = append(lines, fmt.Sprintf("  %-18s %10s GPU-h/month   %s",
			pyfmt.Text(row["id"]), commaF0(pyfmt.ToFloat(row["gpu_hours_per_month"])), pyfmt.Text(row["driver"])))
	}
	lines = append(lines,
		fmt.Sprintf("                  %s GPU-h/month / %s h per GPU (utilisation %s%%, headroom %s%%) -> %d GPUs",
			commaF0(pyfmt.ToFloat(compute["gpu_hours_per_month"])),
			commaF0(pyfmt.ToFloat(compute["hours_available_per_gpu"])),
			gFmt(pyfmt.ToFloat(compute["utilisation_pct"])), gFmt(pyfmt.ToFloat(compute["headroom_pct"])),
			pyfmt.ToInt(compute["gpus"])),
		fmt.Sprintf("Pod               %v nodes x 8 GPUs, %v leaf / %v spine, %v racks at %s kW (%s), %s kW IT",
			bom["nodes"], bom["leaves"], bom["spines"], bom["racks"],
			gFmt(pyfmt.ToFloat(bom["kw_per_rack"])), pyfmt.Text(bom["cooling"]),
			commaF0(pyfmt.ToFloat(bom["kw_it"]))),
	)
	ropMin, ropMax := ropRange(model)
	lines = append(lines,
		fmt.Sprintf("Depots            %d: reorder points %s-%s units", pyfmt.ToInt(totals["depots"]), commaF0(ropMin), commaF0(ropMax)),
		fmt.Sprintf("Cohorts           %d: sell %s units, decline %s, monitor %s",
			pyfmt.ToInt(totals["cohorts"]), commaInt(pyfmt.ToInt(totals["sell_units"])),
			commaInt(pyfmt.ToInt(totals["decline_units"])), commaInt(pyfmt.ToInt(totals["monitor_units"]))),
		"",
	)
	for _, item := range jsonx.List(model["checks"]) {
		check := jsonx.Map(item)
		mark := "ok"
		if ok, _ := check["ok"].(bool); !ok {
			mark = "FAIL"
		}
		lines = append(lines, fmt.Sprintf("  [%s] %s: %s", mark, pyfmt.Text(check["id"]), pyfmt.Text(check["detail"])))
	}
	return strings.Join(lines, "\n")
}

func ropRange(model map[string]any) (float64, float64) {
	min, max := math.Inf(1), math.Inf(-1)
	for _, item := range jsonx.List(model["depots"]) {
		v := pyfmt.ToFloat(jsonx.Map(item)["reorder_point"])
		if v < min {
			min = v
		}
		if v > max {
			max = v
		}
	}
	return min, max
}

// RenderMarkdown is docs/fleet-telemetry.md: the estate, the contract, the
// arithmetic, the plan.
func RenderMarkdown(model map[string]any) string {
	estate := jsonx.Map(model["estate"])
	ingest := jsonx.Map(model["ingest"])
	store := jsonx.Map(model["feature_store"])
	compute := jsonx.Map(model["compute"])
	fabric := jsonx.Map(model["fabric"])
	bom := jsonx.Map(fabric["bom"])
	view := jsonx.Map(fabric["gate_view"])
	depots := jsonx.Map(model["depot_plan"])
	contracts := jsonx.Map(model["contract_terms"])
	assumptions := jsonx.Map(model["assumptions"])
	request := jsonx.Map(model["request"])
	signals := asSignals(model["signal_index"])
	lines := []string{
		fmt.Sprintf("# %s", pyfmt.Text(model["title"])),
		"",
		fmt.Sprintf("Fleet model id `%s`, telemetry contract revision %s. Generated by [`scripts/gen_docs.sh`](../scripts/gen_docs.sh) from [`config/fleet_telemetry.json`](../config/fleet_telemetry.json) and [`config/designs/%s.json`](../config/designs/%s.json); regenerate with `make gen-docs`, or read it live with `fab fleet`. **Nothing on this page is measured**: it is the arithmetic that turns 300,000 machines into a storage bill, a GPU count and a stocking plan, and every planning figure names the measurement that replaces it.",
			pyfmt.Text(model["id"]), revText(model["telemetry_revision"]), pyfmt.Text(request["id"]), pyfmt.Text(request["id"])),
		"",
		fmt.Sprintf("> %s", Summarize(model)),
		"",
		"## The estate, and the five questions",
		"",
		fmt.Sprintf("%s machines in %d countries (%s, and 20 more; no Australia), served by %d parts depots: %s. %s of the base reports over the gateway.",
			commaInt(pyfmt.ToInt(estate["installed_base"])), pyfmt.ToInt(estate["countries"]),
			strings.Join(firstN(jsonx.Texts(estate["country_list"]), 6), ", "),
			len(jsonx.List(estate["depots"])), strings.Join(jsonx.Texts(estate["depots"]), ", "),
			strconv.FormatFloat(pyfmt.ToFloat(estate["connected_share"])*100, 'f', 0, 64)+"%"),
		"",
		"| question | answered by | section |",
		"| --- | --- | --- |",
		"| what telemetry do we need, and what does it cost to carry | the signal contract and its volume arithmetic | [What to collect](#what-to-collect) |",
		"| what does the data platform look like | the feature tier and the pod BOM on this page | [Carry it](#carry-it) |",
		"| what size model and what size GPU cluster | GPU-hours from parameters, tokens and MFU | [Compute it](#compute-it) |",
		"| how should depots be stocked | reorder point, safety stock, order quantity, fill rate | [Stock it](#stock-it) |",
		"| where to sell contracts, where not, and at what price | the cohort table and its verdicts | [Price it](#price-it) |",
		"",
		"## What to collect",
		"",
		fmt.Sprintf("%d signals over %d domains. A signal exists because a declared model consumes it and a decision needs it: `feeds` names the model, `decision` names the choice the signal makes possible. A signal nobody consumes is not collected, and a machine that cannot report one contributes `None`, never a zero ([*Absence is never zero*](best-practices.md)).",
			len(signals), len(jsonx.Map(ingest["per_domain"]))),
		"",
		"| model | consumes it for | run cadence | on |",
		"| --- | --- | --- | --- |",
	}
	for _, item := range jsonx.List(model["model_specs"]) {
		spec := jsonx.Map(item)
		on := "CPU"
		if truthy(spec["gpu"]) {
			on = "GPU"
		}
		lines = append(lines, fmt.Sprintf("| `%s` | %s | %s | %s |",
			pyfmt.Text(spec["id"]), cell(pyfmt.Text(spec["decision"])), cell(pyfmt.Text(spec["run_cadence"])), on))
	}
	lines = append(lines, "", "### Signals by domain", "")
	perDomain := jsonx.Map(ingest["per_domain"])
	names := []string{}
	for name := range perDomain {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, domain := range names {
		row := jsonx.Map(perDomain[domain])
		lines = append(lines,
			fmt.Sprintf("**%s** - %d signals, %s events/day, %s/day.",
				domain, pyfmt.ToInt(row["signals"]), commaF0(pyfmt.ToFloat(row["events_per_day"])),
				HumanBytes(pyfmt.ToFloat(row["bytes_per_day"]))),
			"",
			"| signal | cadence | samples/unit-day | retention d | feeds | decision |",
			"| --- | --- | --- | --- | --- | --- |",
		)
		for _, signal := range signals {
			if signal.Domain != domain {
				continue
			}
			feeds := []string{}
			for _, name := range signal.Feeds {
				feeds = append(feeds, "`"+name+"`")
			}
			lines = append(lines, fmt.Sprintf("| `%s` | %s | %s | %d | %s | %s |",
				signal.ID, signal.Cadence, gFmt(signal.SamplesPerUnitPerDay),
				signal.RetentionDays, strings.Join(feeds, ", "), cell(signal.Why)))
		}
		lines = append(lines, "")
	}
	lines = append(lines,
		"## Carry it",
		"",
		"Volume is the contract multiplied out: rate x payload x population. The payload byte counts and the gateway batch factor are the assumptions, and the census that replaces them is named below; the populations differ per domain, because a work order exists for a machine that never phones home.",
		"",
		"| quantity | value | derived from |",
		"| --- | --- | --- |",
		fmt.Sprintf("| events/day | %s | rate x population |", commaF0(pyfmt.ToFloat(ingest["events_per_day"]))),
		fmt.Sprintf("| sustained events/s | %s | events/day / 86,400 |", commas(strconv.FormatFloat(pyfmt.ToFloat(ingest["events_per_second"]), 'f', 1, 64))),
		fmt.Sprintf("| raw bytes/day | %s | **assumption** payload per cadence |", pyfmt.Text(jsonx.Map(ingest["human"])["bytes_per_day"])),
		fmt.Sprintf("| raw bytes/year | %s | daily x 365 |", pyfmt.Text(jsonx.Map(ingest["human"])["bytes_per_year"])),
		fmt.Sprintf("| retained raw bytes | %s | rate x payload x retention tier |", pyfmt.Text(jsonx.Map(ingest["human"])["retention_bytes"])),
		fmt.Sprintf("| lake bytes/year | %s | **assumption** %sx compression |",
			pyfmt.Text(jsonx.Map(ingest["human"])["lake_bytes_per_year"]),
			gFmt(pyfmt.ToFloat(assumptions["compression_ratio"]))),
		fmt.Sprintf("| objects/day | %s | one per domain x cadence per hour |", commaInt(pyfmt.ToInt(ingest["objects_per_day"]))),
		"",
		"Retention by tier, from the contract's own rule (144+/day is hot, 1-143/day is warm, under 1/day is cold): "+
			strings.Join(tierDetailStrings(model), ", ")+".",
		"",
		"The feature tier, which is what the models read:",
		"",
		"| quantity | value |",
		"| --- | --- |",
		fmt.Sprintf("| grain | `%s` |", pyfmt.Text(store["grain"])),
		fmt.Sprintf("| rows/day | %s |", commaF0(pyfmt.ToFloat(store["rows_per_day"]))),
		fmt.Sprintf("| features | %d (%d signals x %d engineered expansions) |",
			pyfmt.ToInt(store["features"]), pyfmt.ToInt(store["source_signals"]), pyfmt.ToInt(store["feature_expansion"])),
		fmt.Sprintf("| feature bytes/day | %s |", pyfmt.Text(jsonx.Map(store["human"])["bytes_per_day"])),
		fmt.Sprintf("| sequence tensor | %d steps x %d channels |",
			pyfmt.ToInt(store["sequence_steps"]), pyfmt.ToInt(store["sequence_features"])),
		fmt.Sprintf("| sequence bytes, full fleet | %s |", pyfmt.Text(jsonx.Map(store["human"])["sequence_bytes_all_units"])),
		"",
		"This is a lakehouse-plus-feature-store workload, not a data-lake-for-reports workload: the open table format is chosen for time travel and schema evolution, the sequence tensor is what the survival and early-warning models read, and every feature is versioned so a backtest can be reproduced. Point-in-time correctness is the discipline that keeps the label from leaking into the feature: a backtest that reads a feature computed after the failure is not a backtest.",
		"",
		"## Compute it",
		"",
		"The GPU count is derived, not asserted. One training run costs `6 N T / (peak x MFU)` = **"+
			commaF0(pyfmt.ToFloat(jsonx.Map(compute["model"])["gpu_hours_per_retrain"]))+" GPU-hours** for "+
			gFmt(pyfmt.ToFloat(jsonx.Map(compute["model"])["params_billions"]))+"B parameters over "+
			pyfmt.Text(jsonx.Map(compute["model"])["tokens_per_retrain_human"])+" at "+
			gFmt(pyfmt.ToFloat(jsonx.Map(compute["model"])["mfu_pct"]))+"% of "+
			gFmt(pyfmt.ToFloat(jsonx.Map(compute["model"])["peak_tflops_per_gpu"]))+" TFLOP/s peak. The rest of the estate's demand for compute is retrains, quarterly backtests, sequence-embedding refresh and scoring:",
		"",
		"| workload | GPU-h/month | driver |",
		"| --- | --- | --- |",
	)
	for _, item := range jsonx.List(compute["workloads"]) {
		row := jsonx.Map(item)
		lines = append(lines, fmt.Sprintf("| `%s` | %s | %s |",
			pyfmt.Text(row["id"]), commaF0(pyfmt.ToFloat(row["gpu_hours_per_month"])), cell(pyfmt.Text(row["driver"]))))
	}
	lines = append(lines,
		fmt.Sprintf("| **total** | **%s** | %s GPU-h per quarter |",
			commaF0(pyfmt.ToFloat(compute["gpu_hours_per_month"])),
			commaF0(pyfmt.ToFloat(compute["gpu_hours_per_quarter"]))),
		"",
		fmt.Sprintf("%s GPU-h/month over %s usable hours per GPU per month (%s%% scheduler utilisation) is %s GPUs; with %s%% headroom, rounded to a node, **%d GPUs** (%d-%d is the pod range this workload justifies).",
			commaF0(pyfmt.ToFloat(compute["gpu_hours_per_month"])),
			commaF0(pyfmt.ToFloat(compute["hours_available_per_gpu"])),
			gFmt(pyfmt.ToFloat(compute["utilisation_pct"])),
			gFmt(pyfmt.ToFloat(compute["gpus_from_load"])),
			gFmt(pyfmt.ToFloat(compute["headroom_pct"])),
			pyfmt.ToInt(compute["gpus"]), PodGPUMin, PodGPUMax),
		"",
		fmt.Sprintf("**The honest answer to \"what size GPU cluster\": a pod, not a fabric.** The estate's models are sequence and survival models over telemetry, not frontier-scale pretraining; %s GPU-hours a month is what the estate consumes, and %d GPUs carries it with headroom. A 9,000-GPU fabric is a different business ([*9,000-GPU GPUaaS*](dc9k-9000.md)); buying one for telematics would be buying a training fabric for an inference workload. The pod's fabric is on [`docs/%s.md`](%s.md).",
			commaF0(pyfmt.ToFloat(compute["gpu_hours_per_month"])), pyfmt.ToInt(compute["gpus"]),
			pyfmt.Text(request["id"]), pyfmt.Text(request["id"])),
		"",
		"### The pod",
		"",
		"| layer | quantity | derived from |",
		"| --- | --- | --- |",
		fmt.Sprintf("| GPUs | %s | %v nodes x 8 |", commaInt(pyfmt.ToInt(bom["gpu_capacity"])), bom["nodes"]),
		fmt.Sprintf("| Leaf sets | %v | ceil(nodes / %v) |", bom["leafsets"], bom["nodes_per_leafset"]),
		fmt.Sprintf("| Leaf switches | %v | rails (%v) x leaf sets |", bom["leaves"], bom["rails"]),
		fmt.Sprintf("| Spine switches | %v | leaves x %v / radix %v |", bom["spines"], bom["uplinks_per_leaf"], jsonx.Map(fabric["underlay"])["spine_radix"]),
		fmt.Sprintf("| Transceivers | %s | two ends per link |", commaInt(pyfmt.ToInt(bom["transceivers"]))),
		fmt.Sprintf("| Racks | %v at %s kW | **assumption** %s kW per node, %s |",
			bom["racks"], gFmt(pyfmt.ToFloat(bom["kw_per_rack"])),
			gFmt(pyfmt.ToFloat(jsonx.Map(assumptions["fabric"])["per_node_kw"])), pyfmt.Text(bom["cooling"])),
		fmt.Sprintf("| IT / facility load | %s / %s kW | PUE (assumption) |",
			commaF0(pyfmt.ToFloat(bom["kw_it"])), commaF0(pyfmt.ToFloat(bom["kw_facility"]))),
		"",
		fmt.Sprintf("`radix.clos_plan` on the same node count reports tier %v with tier-2 capacity %s nodes: the pod is one hop, and the switch budget is not what constrains this build.",
			view["tiers_needed"], commaInt(pyfmt.ToInt(view["tier2_capacity"]))),
		"",
		"## Stock it",
		"",
		fmt.Sprintf("Demand per depot is the installed base it serves times the failure rate per part family times fitted-part affinity (**%s parts per unit-year** across %d families), so the survival model that prices a contract also sizes the shelf. Safety stock is `z x sqrt(daily x lead)` at service factor z = %s; the order quantity is the EOQ against a %s%% holding rate on a weighted unit cost of $%s.",
			gFmt(pyfmt.ToFloat(depots["demand_rate_per_unit_year"])), len(jsonx.List(depots["part_families"])),
			gFmt(pyfmt.ToFloat(depots["service_factor_z"])),
			gFmt(pyfmt.ToFloat(depots["holding_rate_pct"])),
			commaF0(pyfmt.ToFloat(depots["weighted_unit_cost"]))),
		"",
		"| depot | region | units served | lead d | demand units/yr | safety stock | reorder point | order qty | fill rate bought |",
		"| --- | --- | --- | --- | --- | --- | --- | --- | --- |",
	)
	for _, item := range jsonx.List(model["depots"]) {
		row := jsonx.Map(item)
		lines = append(lines, fmt.Sprintf("| `%s` | %s | %s | %s | %s | %s | **%s** | %s | %.3f%% |",
			pyfmt.Text(row["name"]), pyfmt.Text(row["region"]), commaInt(pyfmt.ToInt(row["served_units"])),
			gFmt(pyfmt.ToFloat(row["lead_time_days"])), commaF0(pyfmt.ToFloat(row["annual_demand_units"])),
			commaF0(pyfmt.ToFloat(row["safety_stock_units"])), commaF0(pyfmt.ToFloat(row["reorder_point"])),
			commaF0(pyfmt.ToFloat(row["order_quantity_units"])), pyfmt.ToFloat(row["implied_fill_rate"])*100))
	}
	lines = append(lines,
		"",
		"Fleet-wide demand per part family, which is what the supply plan is negotiated against:",
		"",
		"| part family | failures/unit-yr | affinity | unit cost | units/yr, fleet |",
		"| --- | --- | --- | --- | --- |",
	)
	for _, item := range jsonx.List(depots["part_families"]) {
		row := jsonx.Map(item)
		lines = append(lines, fmt.Sprintf("| %s | %s | %s | $%s | %s |",
			cell(pyfmt.Text(row["family"])), gFmt(pyfmt.ToFloat(row["failures_per_unit_year"])),
			gFmt(pyfmt.ToFloat(row["affinity"])), commaF0(pyfmt.ToFloat(row["unit_cost"])),
			commaF0(pyfmt.ToFloat(row["annual_units_fleet"]))))
	}
	lines = append(lines,
		"",
		"The long-lead depots (the 42-day lanes) are where a stocking decision is expensive: the same service factor costs more than twice the units, and that is the freight a remote contract has to carry in its premium.",
		"",
		"## Price it",
		"",
		fmt.Sprintf("Each cohort is priced on its own Weibull cumulative-count `N(t) = (t/eta)^beta`, taking the failures *in the year at its age*, at its own labour rate, parts cost and downtime. The premium is exposure x cost x (1 + %s%% margin), and the verdict compares that premium with what the market pays for the cover: above it is `decline` (the profitable premium is unsellable), inside the %s%% band is `monitor` (competitive, no room), below is `sell`.",
			gFmt(pyfmt.ToFloat(contracts["margin_pct"])), gFmt(pyfmt.ToFloat(contracts["monitor_band_pct"]))),
		"",
		"| cohort | age band | duty | region | units | failures/unit-yr | cost/failure | premium/unit-yr | willingness to pay | premium/WTP | verdict |",
		"| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |",
	)
	for _, item := range jsonx.List(model["contracts"]) {
		row := jsonx.Map(item)
		lines = append(lines, fmt.Sprintf("| `%s` | %s | %s | %s | %s | %s | $%s | **$%s** | $%s | %s | **%s** |",
			pyfmt.Text(row["id"]), pyfmt.Text(row["age_band"]), pyfmt.Text(row["duty_class"]),
			pyfmt.Text(row["region"]), commaInt(pyfmt.ToInt(row["units"])),
			gFmt(pyfmt.ToFloat(row["expected_failures_per_unit_year"])),
			commaF0(pyfmt.ToFloat(row["cost_per_failure"])), commaF0(pyfmt.ToFloat(row["premium_per_unit_year"])),
			commaF0(pyfmt.ToFloat(row["willingness_to_pay_per_unit_year"])),
			gFmt(pyfmt.ToFloat(row["premium_to_willingness"])), pyfmt.Text(row["verdict"])))
	}
	counts := jsonx.Map(contracts["verdict_counts"])
	units := jsonx.Map(contracts["units_by_verdict"])
	lines = append(lines,
		"",
		fmt.Sprintf("**Sell %d cohorts (%s units); decline %d (%s); monitor %d (%s).** `decline` is not a judgement about the customer: it says the premium that would make this cohort profitable is above what the cohort pays, so the offer there is a pay-per-visit agreement, a higher deductible, or a condition-based service sold on the early-warning score. `monitor` is where the loss ratio has no headroom: reprice, do not refuse.",
			pyfmt.ToInt(counts["sell"]), commaInt(pyfmt.ToInt(units["sell"])),
			pyfmt.ToInt(counts["decline"]), commaInt(pyfmt.ToInt(units["decline"])),
			pyfmt.ToInt(counts["monitor"]), commaInt(pyfmt.ToInt(units["monitor"]))),
		"",
		"The cohort rates are inputs, and the fleet measures them: the Weibull comes from `asset.in_service_date` + `cond.dtc_active` + `maint.work_order_open`, the cost side from `maint.labour_hours` + `maint.downtime_days`, and willingness to pay from the `comm.contract_premium` distribution. A premium built on an assumed loss ratio is the thing this page exists to replace.",
		"",
		"## Planning figures, and the measurement that replaces each one",
		"",
		"| assumption | value used | replaced by |",
		"| --- | --- | --- |",
	)
	for _, pair := range planningRows(model, compute, depots, contracts) {
		lines = append(lines, fmt.Sprintf("| %s | %s | %s |", cell(pair[0]), cell(pair[1]), cell(pair[2])))
	}
	lines = append(lines,
		"",
		"## Checks",
		"",
		"| check | result |",
		"| --- | --- |",
	)
	for _, item := range jsonx.List(model["checks"]) {
		check := jsonx.Map(item)
		mark := "ok"
		if ok, _ := check["ok"].(bool); !ok {
			mark = "FAIL"
		}
		lines = append(lines, fmt.Sprintf("| `%s` | %s: %s |", pyfmt.Text(check["id"]), mark, cell(pyfmt.Text(check["detail"]))))
	}
	lines = append(lines,
		"",
		"Generated pages are asserted equal to their generators by `go test ./internal/fleet`, so a",
		"page that drifts from the arithmetic fails the suite.",
		"",
	)
	return strings.Join(lines, "\n")
}

func tierDetailStrings(model map[string]any) []string {
	retentionByTier := jsonx.Map(jsonx.Map(model["ingest"])["retention_by_tier"])
	tiers := map[string]any{}
	for k, v := range jsonx.Map(model["retention_tiers"]) {
		tiers[k] = pyfmt.ToInt(v)
	}
	out := []string{}
	for _, name := range tierNames(tiers) {
		out = append(out, fmt.Sprintf("**%s** %s", name, HumanBytes(pyfmt.ToFloat(retentionByTier[name]))))
	}
	return out
}

func firstN(items []string, n int) []string {
	if len(items) < n {
		return items
	}
	return items[:n]
}

func planningRows(model, compute, depots, contracts map[string]any) [][3]string {
	assumptions := jsonx.Map(model["assumptions"])
	verify := jsonx.Map(assumptions["verify_with"])
	none := "None"
	verifyText := func(key string) string {
		if v := verify[key]; v == nil {
			return none
		}
		return pyfmt.Text(verify[key])
	}
	return [][3]string{
		{"cadence_bytes", jsonBytes(jsonx.Map(assumptions["cadence_bytes"])), verifyText("cadence_bytes")},
		{"ping_multiplier", gFmt(pyfmt.ToFloat(assumptions["ping_multiplier"])), verifyText("ping_multiplier")},
		{"compression_ratio", gFmt(pyfmt.ToFloat(assumptions["compression_ratio"])), verifyText("compression_ratio")},
		{"model_assumptions", fmt.Sprintf("%sB params, %s, MFU %s%%",
			gFmt(pyfmt.ToFloat(jsonx.Map(compute["model"])["params_billions"])),
			pyfmt.Text(jsonx.Map(compute["model"])["tokens_per_retrain_human"]),
			gFmt(pyfmt.ToFloat(jsonx.Map(compute["model"])["mfu_pct"]))), verifyText("model_assumptions")},
		{"utilisation_pct", gFmt(pyfmt.ToFloat(compute["utilisation_pct"])) + "%", verifyText("utilisation_pct")},
		{"depot_assumptions", fmt.Sprintf("z %s, $%s per order, %s%% holding",
			gFmt(pyfmt.ToFloat(depots["service_factor_z"])), commaF0(pyfmt.ToFloat(depots["order_cost"])),
			gFmt(pyfmt.ToFloat(depots["holding_rate_pct"]))), verifyText("depot_assumptions")},
		{"contract_assumptions", fmt.Sprintf("%s%% margin, $%s/day down, $%s/h labour",
			gFmt(pyfmt.ToFloat(contracts["margin_pct"])), commaF0(pyfmt.ToFloat(contracts["downtime_cost_per_day"])),
			gFmt(pyfmt.ToFloat(contracts["labour_rate_per_hour"]))), verifyText("contract_assumptions")},
		{"power (fabric)", fmt.Sprintf("%s kW per node, PUE %s",
			gFmt(pyfmt.ToFloat(jsonx.Map(assumptions["fabric"])["per_node_kw"])),
			gFmt(pyfmt.ToFloat(jsonx.Map(assumptions["fabric"])["pue"]))), verifyText("power (fabric)")},
	}
}

// JSONBytes is the payload assumption, in the shape a gateway engineer audits.
func JSONBytes(mapping map[string]any) string {
	keys := []string{}
	for k := range mapping {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := []string{}
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s %d B", k, pyfmt.ToInt(mapping[k])))
	}
	return strings.Join(parts, ", ")
}

func jsonBytes(mapping map[string]any) string { return JSONBytes(mapping) }

func commas(text string) string {
	neg := strings.HasPrefix(text, "-")
	if neg {
		text = text[1:]
	}
	dot := strings.Index(text, ".")
	intPart, fracPart := text, ""
	if dot >= 0 {
		intPart, fracPart = text[:dot], text[dot:]
	}
	var out []byte
	for i, c := range intPart {
		if i > 0 && (len(intPart)-i)%3 == 0 {
			out = append(out, ',')
		}
		out = append(out, byte(c))
	}
	if neg {
		return "-" + string(out) + fracPart
	}
	return string(out) + fracPart
}

func gFmt(v float64) string {
	return strconv.FormatFloat(v, 'g', 6, 64)
}

func commaF0(v float64) string {
	return commas(strconv.FormatFloat(v, 'f', 0, 64))
}

func commaInt(v int) string {
	return commas(strconv.Itoa(v))
}
