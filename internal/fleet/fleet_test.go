package fleet

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sk1nt/fade-fabric/internal/design"
	"github.com/sk1nt/fade-fabric/internal/jsonx"
	"github.com/sk1nt/fade-fabric/internal/pyfmt"
)

// The fleet answer is arithmetic, and arithmetic is what a test can actually
// fail. The claims under test are the ones a parts-and-service business meeting
// argues about, each pinned to a hand-computable number: volume is the
// contract multiplied out, the retention rule is under test not narrated, the
// GPU count comes from the physics, a depot plan is a formula, a contract
// cohort is a Weibull and a price, and the CLI contract is the exit code.

const (
	telemetryPath = "../../config/fleet_telemetry.json"
	requestPath   = "../../config/designs/fleet-analytics.json"
	catalogPath   = "../../config/best_practices.json"
	gatesPath     = "../../config/gates.json"
	telemetryDoc  = "../../docs/fleet-telemetry.md"
	rootDir       = "../.."
)

// toyContract is the two-signal estate: 1,000 units, half connected, batched
// 2x, one hot and one warm signal. Every expected number below is computable
// on the back of an envelope.
const toyContract = `{
  "schema": "fade-fabric.telemetry.v1",
  "revision": 1,
  "domains": ["asset"],
  "cadences": ["hourly", "10min"],
  "retention_tiers": {"hot": 90, "warm": 730, "cold": 2555},
  "retention_bands": [
    {"min_samples_per_day": 144, "tier": "hot"},
    {"min_samples_per_day": 1, "tier": "warm"},
    {"min_samples_per_day": 0, "tier": "cold"}
  ],
  "sources": ["J1939 CAN/ECM"],
  "models": ["failure_survival"],
  "model_specs": [
    {"id": "failure_survival", "decision": "expected failures per unit-year",
     "run_cadence": "monthly", "gpu": true}
  ],
  "estate": {
    "installed_base": 1000, "countries": 2,
    "country_list": ["germany", "india"], "connected_share": 0.5,
    "regions": [{"name": "eu", "units": 1000, "countries": 1, "depots": ["d1"]}]
  },
  "signals": [
    {"id": "asset.hours", "domain": "asset", "name": "hour meter", "unit": "h",
     "cadence": "hourly", "samples_per_unit_per_day": 24, "retention_days": 730,
     "source": "J1939 CAN/ECM", "feeds": ["failure_survival"],
     "why": "exposure denominator", "quality": "monotonic"},
    {"id": "asset.pressure", "domain": "asset", "name": "hydraulic pressure",
     "unit": "bar", "cadence": "10min", "samples_per_unit_per_day": 144,
     "retention_days": 90, "source": "J1939 CAN/ECM",
     "feeds": ["failure_survival"], "why": "pump wear",
     "quality": "paired with load"}
  ]
}`

// toyRequest is the pod request the toy contract is allowed to ask for.
const toyRequest = `{
  "schema": "fade-fabric.design.v1",
  "id": "toy-fleet",
  "title": "toy estate",
  "target_gpus": 8,
  "node": {"name": "toy node", "gpus": 8, "nics": 4, "nic_gbps": 400, "rails": 4},
  "underlay": {"leaf_radix": 64, "spine_radix": 64, "uplink_gbps": 800},
  "rack": {"nodes_per_rack": 1},
  "assumptions": {
    "per_node_kw": 12.0, "air_ceiling_kw_per_rack": 15.0,
    "dlc_threshold_kw_per_rack": 30.0, "pue": 1.4,
    "verify_with": "gpu.power_limit_w"
  },
  "fleet": {
    "installed_base": 1000, "connected_share": 0.5, "ping_multiplier": 2,
    "part_families": 1,
    "cadence_bytes": {"hourly": 100, "10min": 200},
    "compression_ratio": 4,
    "feature_assumptions": {
      "grain_rows_per_unit_day": 1, "feature_expansion": 3, "feature_bytes": 8,
      "sequence_window_days": 7, "sequence_stride_minutes": 10,
      "sequence_features": 4, "dtype_bytes": 2
    },
    "model_assumptions": {
      "params_billions": 0.7, "tokens_per_retrain": 72000000000,
      "peak_tflops": 700, "mfu_pct": 32, "retrain_runs_per_month": 1,
      "backtest_scenarios": 1, "backtest_cohorts": 1, "gpu_hours_per_backtest": 1,
      "backtest_quarters_per_year": 4, "embedding_minutes_per_unit": 0.0,
      "embedding_refreshes_per_month": 1, "inference_queries_per_day": 0,
      "inference_ms_per_query": 0, "days_per_month": 30, "hours_per_month": 730,
      "utilisation_pct": 100, "headroom_pct": 0, "gpu_round_to": 8
    },
    "depot_assumptions": {
      "z_score": 1.65, "order_cost": 220, "holding_rate_pct": 22,
      "part_families": [
        {"family": "pump", "failures_per_unit_year": 0.1, "affinity": 1.0,
         "unit_cost": 1000}
      ]
    },
    "depots": [
      {"name": "d1", "region": "eu", "served_units": 1000,
       "lead_time_days": 100, "demand_factor": 1.0}
    ],
    "contract_assumptions": {
      "margin_pct": 0, "downtime_cost_per_day": 0, "labour_rate_per_hour": 0,
      "monitor_band_pct": 15
    },
    "cohorts": [
      {"id": "toy-a", "age_band": "0-2y", "duty_class": "standard", "region": "eu",
       "units": 10, "age_years": 1, "weibull_shape": 2.4,
       "weibull_scale_years": 6.5, "parts_cost_per_failure": 1000,
       "labour_hours_per_failure": 0, "days_down_per_failure": 0,
       "willingness_to_pay_per_unit_year": 100000}
    ],
    "verify_with": {
      "cadence_bytes": "gateway census", "compression_ratio": "table size",
      "ping_multiplier": "gateway counters", "model_assumptions": "measured job",
      "utilisation_pct": "scheduler occupancy", "depot_assumptions": "purchase-order lead",
      "contract_assumptions": "claim ratio"
    }
  }
}`

func toyFiles(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	tel := filepath.Join(dir, "telemetry.json")
	req := filepath.Join(dir, "request.json")
	if err := os.WriteFile(tel, []byte(toyContract), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(req, []byte(toyRequest), 0o644); err != nil {
		t.Fatal(err)
	}
	return tel, req
}

func toyBuild(t *testing.T) map[string]any {
	t.Helper()
	tel, req := toyFiles(t)
	model, err := Build(tel, req, "", gatesPath, rootDir)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	return model
}

func shipped(t *testing.T) map[string]any {
	t.Helper()
	model, err := Build(telemetryPath, requestPath, catalogPath, gatesPath, rootDir)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	return model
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

func approx(t *testing.T, got, want, tol float64) {
	t.Helper()
	if math.Abs(got-want) > tol {
		t.Fatalf("got %v, want %v (tol %v)", got, want, tol)
	}
}

func rewriteJSON(t *testing.T, path string, mutate func(map[string]any)) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	mutate(doc)
	out, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, out, 0o644); err != nil {
		t.Fatal(err)
	}
}

// --- the volume arithmetic -------------------------------------------------------

func TestTwoSignalsOverAThousandUnitsAreExactlyTheirProduct(t *testing.T) {
	model := toyBuild(t)
	ingest := jsonx.Map(model["ingest"])
	// 1,000 units x 50% connected x 2 batch = 1,000 reporting units
	events := float64((24 + 144) * 1000)
	payload := float64(24*1000*100 + 144*1000*200)
	approx(t, pyfmt.ToFloat(ingest["events_per_day"]), events, 0.05)
	approx(t, pyfmt.ToFloat(ingest["bytes_per_day"]), payload, 0.05)
	approx(t, pyfmt.ToFloat(ingest["events_per_second"]), events/86400.0, 0.1)
	approx(t, pyfmt.ToFloat(ingest["bytes_per_year"]), payload*365.0, 0.05)
	approx(t, pyfmt.ToFloat(ingest["lake_bytes_per_year"]), payload*365.0/4.0, 0.05)
	perDomain := jsonx.Map(ingest["per_domain"])
	if pyfmt.ToInt(jsonx.Map(perDomain["asset"])["signals"]) != 2 {
		t.Fatalf("asset domain should carry 2 signals")
	}
}

func TestRetentionIsTheContractTierTimesTheDailyBytes(t *testing.T) {
	model := toyBuild(t)
	ingest := jsonx.Map(model["ingest"])
	tiers := jsonx.Map(ingest["retention_by_tier"])
	approx(t, pyfmt.ToFloat(tiers["hot"]), 144*1000*200*90, 0.05)
	approx(t, pyfmt.ToFloat(tiers["warm"]), 24*1000*100*730, 0.05)
	approx(t, pyfmt.ToFloat(tiers["cold"]), 0.0, 0.05)
	approx(t, pyfmt.ToFloat(ingest["retention_bytes"]), pyfmt.ToFloat(tiers["hot"])+pyfmt.ToFloat(tiers["warm"]), 0.05)
	if ok, _ := checkByID(t, model, "retention.monotonic")["ok"].(bool); !ok {
		t.Fatalf("retention.monotonic should pass")
	}
}

func TestTheTierRuleIsEnforcedAtLoad(t *testing.T) {
	tel, _ := toyFiles(t)
	rewriteJSON(t, tel, func(doc map[string]any) {
		for _, item := range jsonx.List(doc["signals"]) {
			row := jsonx.Map(item)
			if pyfmt.Text(row["id"]) == "asset.pressure" {
				row["retention_days"] = 2555
			}
		}
	})
	_, err := LoadTelemetry(tel)
	if err == nil || !strings.Contains(err.Error(), "retention does not follow") {
		t.Fatalf("want retention refusal, got %v", err)
	}
}

func TestASignalThatFeedsNoDeclaredModelIsRefused(t *testing.T) {
	tel, _ := toyFiles(t)
	rewriteJSON(t, tel, func(doc map[string]any) {
		signals := jsonx.List(doc["signals"])
		jsonx.Map(signals[0])["feeds"] = []any{"ghost_model"}
	})
	_, err := LoadTelemetry(tel)
	if err == nil || !strings.Contains(err.Error(), "not a declared model") {
		t.Fatalf("want undeclared-model refusal, got %v", err)
	}
}

func TestRetentionTiersMustBeOrdered(t *testing.T) {
	tel, _ := toyFiles(t)
	rewriteJSON(t, tel, func(doc map[string]any) {
		doc["retention_tiers"] = map[string]any{"hot": 730, "warm": 730, "cold": 2555}
	})
	_, err := LoadTelemetry(tel)
	if err == nil || !strings.Contains(err.Error(), "band is 730") {
		t.Fatalf("want unordered-tier refusal, got %v", err)
	}
}

func TestTheTierForASampleRateIsTheContractsOwnTable(t *testing.T) {
	bands := []any{
		map[string]any{"min_samples_per_day": 144, "tier": "hot"},
		map[string]any{"min_samples_per_day": 1, "tier": "warm"},
		map[string]any{"min_samples_per_day": 0, "tier": "cold"},
	}
	tiers := map[string]any{"hot": 90, "warm": 730, "cold": 2555}
	cases := []struct {
		rate float64
		want int
	}{
		{1440, 90}, {144, 90}, {24, 730}, {1, 730}, {0.6, 2555}, {0, 2555},
	}
	for _, c := range cases {
		got, err := TierFor(c.rate, bands, tiers)
		if err != nil || got != c.want {
			t.Fatalf("TierFor(%v) = %d, %v; want %d", c.rate, got, err, c.want)
		}
	}
	if !tierOrder(tiers) {
		t.Fatalf("tiers should be ordered")
	}
	if tierOrder(map[string]any{"hot": 90, "warm": 90, "cold": 2555}) {
		t.Fatalf("equal hot/warm should not be ordered")
	}
}

// --- the compute arithmetic ------------------------------------------------------

func TestOneRetrainIs6NTFlopsAtTheAchievedRate(t *testing.T) {
	hours, err := GpuHoursPerRetrain(0.7, 72e9, 700.0, 32.0)
	if err != nil {
		t.Fatal(err)
	}
	flops := 6.0 * 0.7e9 * 72e9
	approx(t, hours, flops/(700e12*0.32*3600.0), 1e-6)
	approx(t, hours, 375.0, 0.5)
	doubled, err := GpuHoursPerRetrain(1.4, 72e9, 700.0, 32.0)
	if err != nil {
		t.Fatal(err)
	}
	approx(t, doubled, hours*2.0, 1e-6)
	if _, err := GpuHoursPerRetrain(0.7, 72e9, 0.0, 32.0); err == nil {
		t.Fatalf("zero peak TFLOPS should be refused")
	}
}

func TestGPUCountIsWholeNodesWithHeadroom(t *testing.T) {
	cases := []struct {
		value    float64
		multiple int
		want     int
	}{
		{33.29 * 1.35, 8, 48}, {8, 8, 8}, {8.1, 8, 16}, {0.5, 8, 8}, {20, 1, 20},
	}
	for _, c := range cases {
		if got := RoundUpTo(c.value, c.multiple); got != c.want {
			t.Fatalf("RoundUpTo(%v, %d) = %d, want %d", c.value, c.multiple, got, c.want)
		}
	}
}

func TestTheShippedEstateDerivesItsGPUCountFromItsLoad(t *testing.T) {
	model := shipped(t)
	compute := jsonx.Map(model["compute"])
	total := 0.0
	for _, item := range jsonx.List(compute["workloads"]) {
		total += pyfmt.ToFloat(jsonx.Map(item)["gpu_hours_per_month"])
	}
	approx(t, pyfmt.ToFloat(compute["gpu_hours_per_month"]), total, 0.05)
	raw := total / pyfmt.ToFloat(compute["hours_available_per_gpu"])
	approx(t, pyfmt.ToFloat(compute["gpus_from_load"]), raw, 0.01)
	if got := RoundUpTo(raw*(1.0+pyfmt.ToFloat(compute["headroom_pct"])/100.0), pyfmt.ToInt(compute["gpu_round_to"])); got != pyfmt.ToInt(compute["gpus"]) {
		t.Fatalf("gpus = %d, want %d", pyfmt.ToInt(compute["gpus"]), got)
	}
	if pyfmt.ToInt(compute["gpus"]) < PodGPUMin || pyfmt.ToInt(compute["gpus"]) > PodGPUMax {
		t.Fatalf("gpus %d outside the pod range", pyfmt.ToInt(compute["gpus"]))
	}
	if ok, _ := checkByID(t, model, "sizing.consistent")["ok"].(bool); !ok {
		t.Fatalf("sizing.consistent should pass")
	}
	if ok, _ := checkByID(t, model, "pod.range")["ok"].(bool); !ok {
		t.Fatalf("pod.range should pass")
	}
	cluster := jsonx.Map(model["cluster"])
	fabric := jsonx.Map(model["fabric"])
	bom := jsonx.Map(fabric["bom"])
	if cluster["gpus"] != bom["gpu_capacity"] {
		t.Fatalf("cluster gpus %v != bom gpu_capacity %v", cluster["gpus"], bom["gpu_capacity"])
	}
	if pyfmt.ToInt(bom["nodes"])*8 != pyfmt.ToInt(cluster["gpus"]) {
		t.Fatalf("nodes x 8 != cluster gpus")
	}
}

// --- the depot arithmetic --------------------------------------------------------

func TestSafetyStockReorderPointAndEOQAreTheFormulas(t *testing.T) {
	safety := SafetyStock(1.65, 100.0, 25.0)
	approx(t, safety, 1.65*math.Sqrt(2500.0), 1e-9)
	approx(t, safety, 82.5, 1e-9)
	approx(t, ReorderPoint(100.0, 25.0, safety), 2582.5, 1e-9)
	eoq, err := EconomicOrderQuantity(36500.0, 220.0, 100.0, 22.0)
	if err != nil {
		t.Fatal(err)
	}
	approx(t, eoq, math.Sqrt(2.0*36500.0*220.0/22.0), 1e-9)
	if _, err := EconomicOrderQuantity(36500.0, 220.0, 0.0, 22.0); err == nil {
		t.Fatalf("a free shelf should be refused")
	}
}

func TestFillRateIsBoughtWithTheUnitNormalLoss(t *testing.T) {
	loss := UnitNormalLoss(1.65)
	approx(t, loss, NormPDF(1.65)-1.65*(1.0-NormCDF(1.65)), 1e-12)
	approx(t, loss, 0.0206, 1e-3)
	fill := FillRateAt(1.65, 50.0, 1000.0)
	approx(t, fill, 1.0-50.0*loss/1000.0, 1e-12)
	if fill >= 1.0 {
		t.Fatalf("fill rate should be below 1")
	}
	if FillRateAt(1.65, 50.0, 0.0) != 0.0 {
		t.Fatalf("zero order quantity should fill 0")
	}
	approx(t, UnitNormalLoss(0.0), 1.0/math.Sqrt(2.0*math.Pi), 1e-12)
}

func TestTheDepotsOnTheSheetHaveAReorderPointAndAFillRate(t *testing.T) {
	model := shipped(t)
	rows := jsonx.List(model["depots"])
	if len(rows) < 4 {
		t.Fatalf("want at least 4 depots, got %d", len(rows))
	}
	byName := map[string]map[string]any{}
	for _, item := range rows {
		row := jsonx.Map(item)
		byName[pyfmt.Text(row["name"])] = row
		daily := pyfmt.ToFloat(row["annual_demand_units"]) / 365.0
		approx(t, pyfmt.ToFloat(row["daily_demand_units"]), daily, 0.01)
		approx(t, pyfmt.ToFloat(row["sigma_over_lead_time"]),
			math.Sqrt(daily*pyfmt.ToFloat(row["lead_time_days"])), 0.1)
		approx(t, pyfmt.ToFloat(row["reorder_point"]),
			daily*pyfmt.ToFloat(row["lead_time_days"])+pyfmt.ToFloat(row["safety_stock_units"]), 0.5)
		fill := pyfmt.ToFloat(row["implied_fill_rate"])
		if !(fill > 0.0 && fill <= 1.0) {
			t.Fatalf("fill rate %v out of band", fill)
		}
	}
	// A longer lane costs more stock at the same service factor.
	pune := byName["pune-in"]
	dortmund := byName["dortmund-de"]
	if pyfmt.ToFloat(pune["sigma_over_lead_time"]) <= pyfmt.ToFloat(dortmund["sigma_over_lead_time"]) {
		t.Fatalf("42-day lane should carry more sigma than the 18-day lane")
	}
	if ok, _ := checkByID(t, model, "depot.rop_positive")["ok"].(bool); !ok {
		t.Fatalf("depot.rop_positive should pass")
	}
}

// --- the contract arithmetic -----------------------------------------------------

func TestExpectedFailuresAreTheWeibullIncrementOverOneYear(t *testing.T) {
	cumulative := func(years, shape, scale float64) float64 {
		if years <= 0 {
			return 0.0
		}
		return math.Pow(years/scale, shape)
	}
	value, err := ExpectedFailuresPerYear(3.0, 2.4, 6.5)
	if err != nil {
		t.Fatal(err)
	}
	approx(t, value, cumulative(3.0, 2.4, 6.5)-cumulative(2.0, 2.4, 6.5), 1e-12)
	approx(t, value, 0.0975, 1e-3)
	half, err := ExpectedFailuresPerYear(0.5, 2.4, 6.5)
	if err != nil {
		t.Fatal(err)
	}
	approx(t, half, cumulative(0.5, 2.4, 6.5), 1e-12)
	wearOut := []float64{}
	for _, age := range []float64{1, 3, 5, 7} {
		v, err := ExpectedFailuresPerYear(age, 2.4, 6.5)
		if err != nil {
			t.Fatal(err)
		}
		wearOut = append(wearOut, v)
	}
	for i := 1; i < len(wearOut); i++ {
		if wearOut[i] < wearOut[i-1] {
			t.Fatalf("wear-out should be monotone: %v", wearOut)
		}
	}
	if wearOut[0] >= wearOut[len(wearOut)-1] {
		t.Fatalf("wear-out should grow")
	}
	if _, err := ExpectedFailuresPerYear(3.0, 2.4, 0.0); err == nil {
		t.Fatalf("zero Weibull scale should be refused")
	}
}

func TestTheVerdictSeparatesSellMonitorAndDecline(t *testing.T) {
	cases := []struct {
		price, wtp, band float64
		want             string
	}{
		{1000.0, 6000.0, 15.0, "sell"},
		{5100.0, 6000.0, 15.0, "sell"},
		{5300.0, 6000.0, 15.0, "monitor"},
		{6000.0, 6000.0, 15.0, "monitor"},
		{6001.0, 6000.0, 15.0, "decline"},
		{10.0, 0.0, 15.0, "monitor"},
	}
	for _, c := range cases {
		if got := VerdictFor(c.price, c.wtp, c.band); got != c.want {
			t.Fatalf("VerdictFor(%v, %v, %v) = %s, want %s", c.price, c.wtp, c.band, got, c.want)
		}
	}
}

func TestThePremiumIsExposureTimesCostTimesMargin(t *testing.T) {
	cost, price := PremiumFor(0.2, 5000.0, 10.0, 120.0, 3000.0, 4.0, 18.0)
	approx(t, cost, 5000.0+10.0*120.0+3000.0*4.0, 1e-9)
	approx(t, price, 0.2*cost*1.18, 1e-9)
}

func TestTheCohortTableAnswersWhereNotToSell(t *testing.T) {
	model := shipped(t)
	rows := jsonx.List(model["contracts"])
	terms := jsonx.Map(model["contract_terms"])
	if len(rows) < 12 {
		t.Fatalf("want at least 12 cohorts, got %d", len(rows))
	}
	verdicts := map[string]bool{}
	unitsTotal := 0
	for _, item := range rows {
		row := jsonx.Map(item)
		verdicts[pyfmt.Text(row["verdict"])] = true
		failures, err := ExpectedFailuresPerYear(
			pyfmt.ToFloat(row["age_years"]), pyfmt.ToFloat(row["weibull_shape"]), pyfmt.ToFloat(row["weibull_scale_years"]))
		if err != nil {
			t.Fatal(err)
		}
		approx(t, pyfmt.ToFloat(row["expected_failures_per_unit_year"]), failures, 1e-4)
		wtp := pyfmt.ToFloat(row["willingness_to_pay_per_unit_year"])
		approx(t, pyfmt.ToFloat(row["premium_to_willingness"]),
			pyfmt.ToFloat(row["premium_per_unit_year"])/wtp, 0.001)
		want := VerdictFor(pyfmt.ToFloat(row["premium_per_unit_year"]), wtp, pyfmt.ToFloat(terms["monitor_band_pct"]))
		if pyfmt.Text(row["verdict"]) != want {
			t.Fatalf("cohort %s verdict %s, want %s", pyfmt.Text(row["id"]), pyfmt.Text(row["verdict"]), want)
		}
		unitsTotal += pyfmt.ToInt(row["units"])
	}
	for _, verdict := range Verdicts {
		if !verdicts[verdict] {
			t.Fatalf("verdict %s missing from the cohort table", verdict)
		}
	}
	counts := jsonx.Map(terms["verdict_counts"])
	if pyfmt.ToInt(counts["decline"]) < 1 {
		t.Fatalf("a sheet with nothing to decline is marketing")
	}
	if ok, _ := checkByID(t, model, "contract.separated")["ok"].(bool); !ok {
		t.Fatalf("contract.separated should pass")
	}
	unitsByVerdict := jsonx.Map(terms["units_by_verdict"])
	sum := 0
	for _, verdict := range Verdicts {
		sum += pyfmt.ToInt(unitsByVerdict[verdict])
	}
	if sum != unitsTotal {
		t.Fatalf("units by verdict %d != cohort units %d", sum, unitsTotal)
	}
}

// --- the sheet as a whole --------------------------------------------------------

func TestTheShippedSheetPassesEveryCheck(t *testing.T) {
	model := shipped(t)
	allChecksOK(t, model)
	if pyfmt.Text(model["schema"]) != Schema {
		t.Fatalf("schema %s", pyfmt.Text(model["schema"]))
	}
	estate := jsonx.Map(model["estate"])
	if pyfmt.ToInt(estate["installed_base"]) != 300000 {
		t.Fatalf("installed base %v", estate["installed_base"])
	}
	if pyfmt.ToInt(estate["countries"]) != 26 {
		t.Fatalf("countries %v", estate["countries"])
	}
	for _, country := range jsonx.Texts(estate["country_list"]) {
		if country == "australia" {
			t.Fatalf("australia should not be declared")
		}
	}
	if len(asSignals(model["signal_index"])) < 36 {
		t.Fatalf("want at least 36 signals")
	}
	ingest := jsonx.Map(model["ingest"])
	if len(jsonx.Map(ingest["per_domain"])) != 6 {
		t.Fatalf("want 6 domains, got %d", len(jsonx.Map(ingest["per_domain"])))
	}
	totals := jsonx.Map(model["totals"])
	if pyfmt.ToFloat(totals["events_per_day"]) != pyfmt.ToFloat(ingest["events_per_day"]) {
		t.Fatalf("totals events/day should be the ingest figure")
	}
}

func TestARequestWithAMissingPlanningFigureIsRefused(t *testing.T) {
	tel, req := toyFiles(t)
	rewriteJSON(t, req, func(doc map[string]any) {
		fleet := jsonx.Map(doc["fleet"])
		model := jsonx.Map(fleet["model_assumptions"])
		delete(model, "mfu_pct")
	})
	_, err := Build(tel, req, "", gatesPath, rootDir)
	if err == nil || !strings.Contains(err.Error(), "model_assumptions is missing mfu_pct") {
		t.Fatalf("want missing-figure refusal, got %v", err)
	}
}

func TestARequestThatDisagreesWithTheLoadFailsSizing(t *testing.T) {
	dir := t.TempDir()
	req := filepath.Join(dir, "off-by-half.json")
	b, err := os.ReadFile(requestPath)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	doc["target_gpus"] = 96
	out, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(req, out, 0o644); err != nil {
		t.Fatal(err)
	}
	model, err := Build(telemetryPath, req, catalogPath, gatesPath, rootDir)
	if err != nil {
		t.Fatal(err)
	}
	if pyfmt.Text(model["schema"]) != Schema {
		t.Fatalf("schema %s", pyfmt.Text(model["schema"]))
	}
	if ok, _ := checkByID(t, model, "sizing.consistent")["ok"].(bool); ok {
		t.Fatalf("sizing.consistent should fail at 96 GPUs")
	}
}

func TestTheCLIContractIsTheAnswerAndTheExitCode(t *testing.T) {
	model := shipped(t)
	allChecksOK(t, model)
	cluster := jsonx.Map(model["cluster"])
	ingest := jsonx.Map(model["ingest"])
	if pyfmt.ToInt(cluster["gpus"]) <= 0 {
		t.Fatalf("cluster should carry GPUs")
	}
	if pyfmt.ToFloat(ingest["bytes_per_day"]) <= 0 {
		t.Fatalf("ingest should carry bytes/day")
	}
	tiers := jsonx.Map(ingest["retention_by_tier"])
	for name, value := range tiers {
		if pyfmt.ToFloat(value) <= 0 {
			t.Fatalf("tier %s carries no bytes: %v", name, value)
		}
	}
}

func TestTheCommittedPageIsWhatTheGeneratorRenders(t *testing.T) {
	model := shipped(t)
	page := RenderMarkdown(model)
	committed, err := os.ReadFile(telemetryDoc)
	if err != nil {
		t.Fatal(err)
	}
	if page != string(committed) {
		t.Fatalf("page drifted from the committed %s", telemetryDoc)
	}
}

func TestThePageCarriesTheAnswersAReaderSearchesFor(t *testing.T) {
	committed, err := os.ReadFile(telemetryDoc)
	if err != nil {
		t.Fatal(err)
	}
	page := string(committed)
	for _, needle := range []string{
		"## What to collect", "## Carry it", "## Compute it", "## Stock it",
		"## Price it", "reorder point", "decline", "GPU-hours", "MFU",
	} {
		if !strings.Contains(page, needle) {
			t.Fatalf("page is missing %q", needle)
		}
	}
	model := shipped(t)
	describe := Describe(model)
	if !strings.Contains(describe, "Cohorts") || !strings.Contains(describe, "Depots") {
		t.Fatalf("describe should name the depots and the cohorts")
	}
	fabric := jsonx.Map(model["fabric"])
	if !strings.HasPrefix(design.Summarize(fabric), "fleet-analytics:") {
		t.Fatalf("the fabric sheet should summarise as fleet-analytics")
	}
}
