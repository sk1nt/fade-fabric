// Package pyfmt reproduces the Python value semantics the band-B derivations
// depend on, so a Go-built model is byte-identical to a Python-built one.
//
// Three things are not Go's defaults and therefore live here:
//
//   - round(): CPython rounds to the nearest representable decimal with ties
//     to even, on the exact binary value. Go's math.Round is ties away from
//     zero and a float multiply first loses the exactness. pyRound scales
//     through big.Float so the tie decision is made on the exact value.
//   - str()/repr() of a value inside a reason string: the gate engine prints
//     observations with Python's own rendering ("True", "None", "'text'"), and
//     a reason string is part of the contract, not prose.
//   - truthiness: Python's bool() of any value, which the parsers lean on.
package pyfmt

import (
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"

	"github.com/sk1nt/fade-fabric/internal/artifact"
)

// PyRound is Python's round(x, n): nearest, ties to even, on the exact value.
func PyRound(x float64, n int) float64 {
	if math.IsInf(x, 0) || math.IsNaN(x) {
		return x
	}
	exact := new(big.Float).SetFloat64(x)
	scale := big.NewFloat(1)
	ten := big.NewFloat(10)
	abs := n
	if abs < 0 {
		abs = -abs
	}
	for i := 0; i < abs; i++ {
		scale.Mul(scale, ten)
	}
	scaled := new(big.Float).Mul(exact, scale)
	if n < 0 {
		// round() with a negative n rounds to the integer part, then scales up.
		scaled.Quo(scaled, scale)
		scale = big.NewFloat(1)
	}
	// Round scaled to the nearest integer, ties to even.
	trunc := new(big.Int)
	scaled.Int(trunc) // truncates toward zero
	rem := new(big.Float).Sub(scaled, new(big.Float).SetInt(trunc))
	cmp := rem.Cmp(big.NewFloat(0.5))
	switch {
	case cmp > 0:
		if trunc.Sign() >= 0 {
			trunc.Add(trunc, big.NewInt(1))
		} else {
			trunc.Sub(trunc, big.NewInt(1))
		}
	case cmp < 0:
		// keep trunc
	default:
		// exact tie: to even
		if new(big.Int).Mod(trunc, big.NewInt(2)).Sign() != 0 {
			if trunc.Sign() >= 0 {
				trunc.Add(trunc, big.NewInt(1))
			} else {
				trunc.Sub(trunc, big.NewInt(1))
			}
		}
	}
	out, _ := new(big.Float).Quo(new(big.Float).SetInt(trunc), scale).Float64()
	return out
}

// PyStr renders a value the way Python's str() does, for reason strings.
func PyStr(v any) string {
	switch t := v.(type) {
	case nil:
		return "None"
	case bool:
		if t {
			return "True"
		}
		return "False"
	case string:
		return t
	case int:
		return strconv.Itoa(t)
	case int64:
		return strconv.FormatInt(t, 10)
	case float64:
		return PyFloat(t)
	case json.Number:
		return t.String()
	default:
		return fmt.Sprint(v)
	}
}

// PyRepr renders a value the way Python's repr() does: strings in single
// quotes with the Python escapes, dicts as {k: v, ...}, lists as [...], and
// everything else as PyStr. Dict keys are sorted, which differs from CPython's
// insertion order but is deterministic; it is used only in human-facing detail
// strings, never in an artifact's numeric bytes.
func PyRepr(v any) string {
	switch t := v.(type) {
	case string:
		return "'" + pyQuote(t) + "'"
	case map[string]any:
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		parts := make([]string, 0, len(t))
		for _, k := range keys {
			parts = append(parts, PyRepr(k)+": "+PyRepr(t[k]))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	case []any:
		parts := make([]string, 0, len(t))
		for _, item := range t {
			parts = append(parts, PyRepr(item))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	default:
		return PyStr(v)
	}
}

func pyQuote(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '\'':
			b.WriteString(`\'`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// PyFloat is CPython's repr of a float, rendered by the artifact writer's own
// formatter so a reason string and an artifact agree on the digits.
func PyFloat(f float64) string {
	return artifact.PythonFloat(f)
}

// PyBool is Python's bool() of any value.
func PyBool(v any) bool {
	switch t := v.(type) {
	case nil:
		return false
	case bool:
		return t
	case string:
		return len(t) > 0
	case int:
		return t != 0
	case int64:
		return t != 0
	case float64:
		return t != 0
	case json.Number:
		f, err := t.Float64()
		return err == nil && f != 0
	default:
		return true
	}
}

// PyBoolStr is Python's str() of a bool: "True" / "False", for the detail strings
// that interpolate a boolean the way an f-string would.
func PyBoolStr(b bool) string {
	if b {
		return "True"
	}
	return "False"
}

// ToInt is the int() coercion every derivation applies to a parsed number:
// int, int64, float64 and json.Number all narrow to int; anything else is 0.
func ToInt(v any) int {
	switch t := v.(type) {
	case int:
		return t
	case int64:
		return int(t)
	case float64:
		return int(t)
	case json.Number:
		n, _ := t.Int64()
		return int(n)
	}
	return 0
}

// ToFloat is the float() coercion: the numeric types widen to float64,
// anything else is 0.
func ToFloat(v any) float64 {
	switch t := v.(type) {
	case int:
		return float64(t)
	case int64:
		return float64(t)
	case float64:
		return t
	case json.Number:
		f, _ := t.Float64()
		return f
	}
	return 0
}

// Text is the str() a reason string or an artifact detail needs: nil reads as
// the empty string (not "None"), a string passes through, anything else
// renders with PyStr.
func Text(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return PyStr(v)
}

// Clip is Python's s[:n], rune-safe: at most the first n runes.
func Clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// Tail is Python's s[-n:], rune-safe: at most the last n runes.
func Tail(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[len(r)-n:])
}

// IsInt reports whether v is a JSON integer (the isinstance(x, int) the gate
// engine and the EVPN parser test for).
func IsInt(v any) bool {
	switch t := v.(type) {
	case int:
		return true
	case int64:
		return true
	case json.Number:
		_, err := t.Int64()
		return err == nil
	default:
		return false
	}
}
