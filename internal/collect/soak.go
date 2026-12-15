package collect

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/sk1nt/fade-fabric/internal/spec"
	"github.com/sk1nt/fade-fabric/internal/transports"
)

// BurninSchema is the soak artifact's contract suffix.
const BurninSchema = "fade-fabric.burnin.v1"

// SoakQuery is the read-only census every soak sample takes: one line per GPU
// with its identity, thermal, throttle reason, util, power and clock.
const SoakQuery = "nvidia-smi --query-gpu=uuid,temperature.gpu,clocks_throttle_reasons.active," +
	"utilization.gpu,power.draw,clocks.sm --format=csv,noheader"

// Soak is burn-in: read-only sampling of thermals, throttle reasons and Xids
// for a window. The load comes from benchName if given; the soak itself never
// mutates state, and it reports what it saw rather than deciding fitness — the
// acceptance contract in the commissioning package decides that. A box that
// answers no telemetry is a skip with a reason, never a fabricated zero.
func Soak(t spec.Target, minutes, sampleS int, benchName, ctlDir string, dcgmDiag bool) map[string]any {
	started := time.Now()
	samples := []map[string]any{}
	transport, err := transports.Open(t, ctlDir, "none", "", 60)
	if err != nil {
		return map[string]any{
			"schema":     BurninSchema,
			"status":     "skip",
			"reason":     fmt.Sprintf("no GPU telemetry: %v", err),
			"duration_s": 0,
			"samples":    0,
		}
	}
	defer transport.Close()
	// A window of zero minutes still takes one sample: the loop must never
	// step an empty slice, and "never measured" is a skip, not a silence.
	for {
		if minutes > 0 && time.Since(started) >= time.Duration(minutes)*time.Minute {
			break
		}
		row := transport.Run("soak-sample", SoakQuery, transports.RunOpts{})
		if !row.Ok() {
			reason := strings.TrimSpace(row.Text)
			if reason == "" {
				reason = fmt.Sprintf("rc=%d", row.RC)
			}
			return map[string]any{
				"schema":     BurninSchema,
				"status":     "skip",
				"reason":     fmt.Sprintf("no GPU telemetry: %s", clip(reason, 160)),
				"duration_s": int(time.Since(started).Seconds()),
				"samples":    0,
			}
		}
		for _, line := range strings.Split(strings.TrimSpace(row.Text), "\n") {
			cells := strings.Split(line, ",")
			for i := range cells {
				cells[i] = strings.TrimSpace(cells[i])
			}
			if len(cells) < 3 {
				continue
			}
			samples = append(samples, map[string]any{
				"t_s":       math.Round(time.Since(started).Seconds()*10) / 10,
				"uuid":      cells[0],
				"temp_c":    soakFloat(cells[1]),
				"throttle":  cells[2],
				"util_pct":  soakCellFloat(cells, 3),
				"power_w":   soakCellFloat(cells, 4),
				"clock_mhz": soakCellFloat(cells, 5),
			})
		}
		if minutes <= 0 {
			break
		}
		time.Sleep(time.Duration(max(1, sampleS)) * time.Second)
	}
	if len(samples) == 0 {
		return map[string]any{
			"schema":     BurninSchema,
			"status":     "skip",
			"reason":     "no GPU telemetry: nvidia-smi returned no sample rows",
			"duration_s": int(time.Since(started).Seconds()),
			"samples":    0,
		}
	}
	temps := []float64{}
	throttleEvents := 0
	for _, sample := range samples {
		if temp, ok := sample["temp_c"].(float64); ok {
			temps = append(temps, temp)
		}
		if soakThrottled(anyText(sample["throttle"])) {
			throttleEvents++
		}
	}
	var maxTemp any = nil
	if len(temps) > 0 {
		maxVal := temps[0]
		for _, temp := range temps {
			if temp > maxVal {
				maxVal = temp
			}
		}
		maxTemp = maxVal
	}
	xid := soakXidCount(t, ctlDir)
	diagPass := any(nil)
	diagText := ""
	if dcgmDiag {
		if diag := soakDcgmiDiag(t, ctlDir); diag != nil {
			diagPass = diag["pass"]
			diagText = tailClip(anyText(diag["text"]), 2000)
		}
	}
	var bench any
	if benchName != "" {
		bench = benchName
	}
	step := len(samples) / 200
	if step < 1 {
		step = 1
	}
	series := []map[string]any{}
	for i := 0; i < len(samples); i += step {
		series = append(series, samples[i])
	}
	return map[string]any{
		"schema":          BurninSchema,
		"status":          "ok",
		"duration_s":      int(time.Since(started).Seconds()),
		"samples":         len(samples),
		"max_gpu_temp_c":  maxTemp,
		"throttle_events": throttleEvents,
		"xid_count":       xid,
		"dcgmi_diag_pass": diagPass,
		"dcgmi_diag":      diagText,
		"bench":           bench,
		"series":          series,
	}
}

// soakFloat is Python's `_float`: the first whitespace-separated token as a
// float, or nil when the cell is not a number. Absence stays nil, never zero.
func soakFloat(text string) any {
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return nil
	}
	v, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return nil
	}
	return v
}

// soakCellFloat reads one optional column of a sample line.
func soakCellFloat(cells []string, i int) any {
	if i >= len(cells) {
		return nil
	}
	return soakFloat(cells[i])
}

// soakThrottled is Python's `_throttled`: a hex reason is throttled when
// nonzero; a textual one is throttled when it says active and not "not active".
func soakThrottled(reason string) bool {
	text := strings.ToLower(strings.TrimSpace(reason))
	if text == "" {
		return false
	}
	if strings.HasPrefix(text, "0x") {
		v, err := strconv.ParseInt(text[2:], 16, 64)
		if err != nil {
			return false
		}
		return v != 0
	}
	return !strings.Contains(text, "not active") && strings.Contains(text, "active")
}

// soakXidCount is the GPU's own fault report. Reading dmesg needs privilege;
// an unreadable log is reported as unknown, never as zero.
func soakXidCount(t spec.Target, ctlDir string) any {
	transport, err := transports.Open(t, ctlDir, "none", "", 30)
	if err != nil {
		return nil
	}
	defer transport.Close()
	row := transport.Run(
		"xid-count",
		"if dmesg >/dev/null 2>&1; then dmesg | grep -c Xid || true; "+
			"elif journalctl -k --no-pager >/dev/null 2>&1; then journalctl -k --no-pager | "+
			"grep -c Xid || true; else echo -1; fi",
		transports.RunOpts{},
	)
	lines := strings.Split(strings.TrimSpace(row.Text), "\n")
	if len(lines) == 0 {
		return nil
	}
	v := soakFloat(lines[len(lines)-1])
	if v == nil {
		return nil
	}
	f := v.(float64)
	if f < 0 {
		return nil
	}
	return int(f)
}

// soakDcgmiDiag runs one dcgmi diagnostic round when dcgmi exists.
func soakDcgmiDiag(t spec.Target, ctlDir string) map[string]any {
	transport, err := transports.Open(t, ctlDir, "none", "", 600)
	if err != nil {
		return nil
	}
	defer transport.Close()
	row := transport.Run(
		"dcgmi-diag",
		"if ! command -v dcgmi >/dev/null 2>&1; then echo 'dcgmi absent'; exit 127; fi; "+
			"dcgmi diag -r 1 2>&1 | tail -20",
		transports.RunOpts{},
	)
	if row.RC == 127 || strings.Contains(row.Text, "dcgmi absent") {
		return nil
	}
	passed := strings.Contains(row.Text, "Pass") && !strings.Contains(row.Text, "Fail")
	return map[string]any{"pass": passed, "text": row.Text}
}

// tailClip bounds an excerpt from the end, in characters, the way Python's
// `text[-n:]` does.
func tailClip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[len(r)-n:])
}
