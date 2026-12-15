// Package artifact owns the byte contract of every fade-fabric payload.
//
// The Python writer is one line — `json.dumps(payload, indent=2, sort_keys=True)
// + "\n"` — and every committed artifact is its output. A Go that writes JSON
// its own way forks the artifact contract, and the artifact *is* the interface
// between the collector and the analyser. So this package is the only writer on
// the Go side, and the committed golden tree in tests/fixtures is its test.
//
// The shape it must reproduce, from the Python defaults it inherits:
//
//   - keys sorted by code point (`sort_keys=True`), which for UTF-8 bytes is
//     byte order, so `slices.Sort` on the key list is the same order;
//   - two-space indent, `": "` after each key, `",\n"` between members,
//     `{}` for an empty object and `[]` for an empty array, never `{\n\n}`;
//   - `ensure_ascii=True`: every code point above 0x7e leaves as \uXXXX, with
//     surrogate pairs above 0xFFFF, and 0x7f itself is escaped;
//   - no HTML escaping: Go escapes `<`, `>` and `&` by default, which would
//     rewrite a switch banner that Python leaves alone;
//   - a trailing newline.
//
// Numbers are the whole risk. Decode keeps every number token verbatim
// (json.Number), so a re-write reproduces the bytes it read and no float
// representation is ever computed on the parity path. Floats this program
// *creates* go through pythonFloat, which reproduces CPython's repr: the
// shortest round-tripping digits, fixed notation while the decimal point sits
// in (-4, 16], exponential with a signed exponent of at least two digits.
// Go's `%v` writes `1e+16` as `1e+16` but `1e16`'s neighbour `10000000000000000`
// as `1e+16` too, and `0.0001` as `0.0001` while Python writes `0.0001` — the
// divergence is in the exponent form and the trailing `.0`, and it is a byte
// difference in an artifact, so it is not left to the formatter's taste.
package artifact

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
)

// Decode reads a payload keeping every number token verbatim, and refuses a
// document with content after the value, the way json.loads does.
//
// One recorded divergence, in the safe direction: Python's json.loads accepts
// the bare literals NaN / Infinity / -Infinity, Go's decoder rejects them. A
// probe that prints one therefore fails closed on the Go side, and the golden
// tree contains none.
func Decode(raw []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, fmt.Errorf("artifact: decode: %w", err)
	}
	if dec.More() {
		return nil, errors.New("artifact: decode: trailing content after the JSON value")
	}
	return v, nil
}

// Encode writes the canonical bytes: sorted keys, two-space indent, `": "`
// separators, a trailing newline. Callers that want the file use Write.
func Encode(v any) ([]byte, error) {
	var b strings.Builder
	if err := write(&b, v, 0); err != nil {
		return nil, err
	}
	b.WriteByte('\n')
	return []byte(b.String()), nil
}

// RoundTrip is the parity primitive: bytes in, bytes out. It is what the
// writer-parity gate runs against every committed artifact.
func RoundTrip(raw []byte) ([]byte, error) {
	v, err := Decode(raw)
	if err != nil {
		return nil, err
	}
	return Encode(v)
}

func write(b *strings.Builder, v any, depth int) error {
	switch t := v.(type) {
	case nil:
		b.WriteString("null")
	case bool:
		if t {
			b.WriteString("true")
		} else {
			b.WriteString("false")
		}
	case string:
		writeString(b, t)
	case json.Number:
		if !isFiniteToken(t.String()) {
			return fmt.Errorf("artifact: refused non-finite number %q", t.String())
		}
		b.WriteString(t.String())
	case float64:
		if math.IsInf(t, 0) || math.IsNaN(t) {
			// Absence is never zero, and it is never a float this program prints.
			return fmt.Errorf("artifact: refused non-finite float %v", t)
		}
		b.WriteString(PythonFloat(t))
	case float32:
		return write(b, float64(t), depth)
	case int:
		b.WriteString(strconv.Itoa(t))
	case int64:
		b.WriteString(strconv.FormatInt(t, 10))
	case uint64:
		b.WriteString(strconv.FormatUint(t, 10))
	case []any:
		if len(t) == 0 {
			b.WriteString("[]")
			return nil
		}
		b.WriteString("[\n")
		for i, item := range t {
			writeIndent(b, depth+1)
			if err := write(b, item, depth+1); err != nil {
				return err
			}
			if i < len(t)-1 {
				b.WriteByte(',')
			}
			b.WriteByte('\n')
		}
		writeIndent(b, depth)
		b.WriteByte(']')
	case map[string]int:
		// A census of counts is a payload the CLI builds; Python writes any dict, so the
		// map of counts is canonicalised through the same sorted-key path.
		generic := map[string]any{}
		for k, v := range t {
			generic[k] = v
		}
		return write(b, generic, depth)
	case map[string]any:
		if len(t) == 0 {
			b.WriteString("{}")
			return nil
		}
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		b.WriteString("{\n")
		for i, k := range keys {
			writeIndent(b, depth+1)
			writeString(b, k)
			b.WriteString(": ")
			if err := write(b, t[k], depth+1); err != nil {
				return err
			}
			if i < len(keys)-1 {
				b.WriteByte(',')
			}
			b.WriteByte('\n')
		}
		writeIndent(b, depth)
		b.WriteByte('}')
	case []map[string]any:
		// A list of records is the shape the derivations build; Python writes any
		// list, so it is canonicalised through the same []any path.
		generic := make([]any, len(t))
		for i, item := range t {
			generic[i] = item
		}
		return write(b, generic, depth)
	case []string:
		generic := make([]any, len(t))
		for i, item := range t {
			generic[i] = item
		}
		return write(b, generic, depth)
	case []int:
		generic := make([]any, len(t))
		for i, item := range t {
			generic[i] = item
		}
		return write(b, generic, depth)
	default:
		// Any other slice or string-keyed map is canonicalised through the same
		// sorted-key / []any path, so a derivation may build any JSON shape.
		rv := reflect.ValueOf(v)
		switch rv.Kind() {
		case reflect.Slice, reflect.Array:
			generic := make([]any, rv.Len())
			for i := 0; i < rv.Len(); i++ {
				generic[i] = rv.Index(i).Interface()
			}
			return write(b, generic, depth)
		case reflect.Map:
			if rv.Type().Key().Kind() == reflect.String {
				generic := map[string]any{}
				for _, k := range rv.MapKeys() {
					generic[k.String()] = rv.MapIndex(k).Interface()
				}
				return write(b, generic, depth)
			}
		}
		return fmt.Errorf("artifact: cannot write a %T", v)
	}
	return nil
}

func writeIndent(b *strings.Builder, depth int) {
	b.WriteString(strings.Repeat("  ", depth))
}

// writeString escapes the way Python's ensure_ascii=True does: the quote, the
// backslash, and every code point outside printable ASCII. 0x7f is escaped,
// five control characters get their short form, the rest of the plane below
// 0x20 and everything at or above 0x7f become \uXXXX, and anything above
// 0xFFFF becomes a surrogate pair. HTML characters are never escaped.
func writeString(b *strings.Builder, s string) {
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"':
			b.WriteString(`\"`)
		case r == '\\':
			b.WriteString(`\\`)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case r == '\b':
			b.WriteString(`\b`)
		case r == '\f':
			b.WriteString(`\f`)
		case r >= 0x20 && r <= 0x7e:
			b.WriteRune(r)
		case r <= 0xffff:
			fmt.Fprintf(b, `\u%04x`, r)
		default:
			hi, lo := utf16.EncodeRune(r)
			fmt.Fprintf(b, `\u%04x\u%04x`, hi, lo)
		}
	}
	b.WriteByte('"')
}

// isFiniteToken is the non-finite refusal for a token already in hand: JSON has
// no NaN literal, so this only fires on a hand-built value.
func isFiniteToken(token string) bool {
	f, err := strconv.ParseFloat(token, 64)
	if err != nil {
		return false
	}
	return !math.IsInf(f, 0) && !math.IsNaN(f)
}

// PythonFloat renders a float64 the way CPython's repr does: the shortest
// round-tripping digits, fixed notation while the decimal point sits in
// (-4, 16], exponential with a signed exponent of at least two digits. It is
// exported because the band-B derivations print floats in reason strings and
// must render them the way the writer does.
func PythonFloat(f float64) string {
	sign := ""
	if math.Signbit(f) {
		sign = "-"
		f = -f
	}
	// Shortest round-tripping digits, in exponential form: "d.dddde±dd".
	e := strconv.FormatFloat(f, 'e', -1, 64)
	mantissa, expText, _ := strings.Cut(e, "e")
	exponent, _ := strconv.Atoi(expText)
	digits := strings.Replace(mantissa, ".", "", 1)
	// decpt is where the decimal point sits relative to the digit string.
	decpt := exponent + 1
	trimmed := strings.TrimRight(digits, "0")
	if trimmed == "" {
		trimmed = "0"
	}
	switch {
	case decpt <= -4 || decpt > 16:
		out := trimmed[:1]
		if len(trimmed) > 1 {
			out += "." + trimmed[1:]
		}
		exp := decpt - 1
		// CPython prints at least two exponent digits, always signed.
		return fmt.Sprintf("%s%se%+03d", sign, out, exp)
	case decpt <= 0:
		return sign + "0." + strings.Repeat("0", -decpt) + trimmed
	default:
		if decpt >= len(trimmed) {
			return sign + trimmed + strings.Repeat("0", decpt-len(trimmed)) + ".0"
		}
		return sign + trimmed[:decpt] + "." + trimmed[decpt:]
	}
}

// Compact writes the canonical compact bytes: sorted keys, `","` and `":"`
// separators, no indent and no trailing newline — the exact bytes of
// `json.dumps(payload, sort_keys=True, separators=(",", ":"))`. This is the
// form a signed claim is hashed over, so it must agree with the Python
// canonical form byte for byte, escaping included.
func Compact(v any) ([]byte, error) {
	var b strings.Builder
	if err := writeCompact(&b, v, ":", ","); err != nil {
		return nil, err
	}
	return []byte(b.String()), nil
}

// Dumps writes the bytes of `json.dumps(payload, sort_keys=True)` with the
// default separators: `", "` between items and `": "` after each key, no
// indent and no trailing newline. This is the form a reason string renders a
// detail in, so it must agree with the Python form byte for byte.
func Dumps(v any) ([]byte, error) {
	var b strings.Builder
	if err := writeCompact(&b, v, ": ", ", "); err != nil {
		return nil, err
	}
	return []byte(b.String()), nil
}

func writeCompact(b *strings.Builder, v any, kvSep, itemSep string) error {
	switch t := v.(type) {
	case nil:
		b.WriteString("null")
	case bool:
		if t {
			b.WriteString("true")
		} else {
			b.WriteString("false")
		}
	case string:
		writeString(b, t)
	case json.Number:
		if !isFiniteToken(t.String()) {
			return fmt.Errorf("artifact: refused non-finite number %q", t.String())
		}
		b.WriteString(t.String())
	case float64:
		if math.IsInf(t, 0) || math.IsNaN(t) {
			return fmt.Errorf("artifact: refused non-finite float %v", t)
		}
		b.WriteString(PythonFloat(t))
	case float32:
		return writeCompact(b, float64(t), kvSep, itemSep)
	case int:
		b.WriteString(strconv.Itoa(t))
	case int64:
		b.WriteString(strconv.FormatInt(t, 10))
	case uint64:
		b.WriteString(strconv.FormatUint(t, 10))
	case []any:
		if len(t) == 0 {
			b.WriteString("[]")
			return nil
		}
		b.WriteString("[")
		for i, item := range t {
			if err := writeCompact(b, item, kvSep, itemSep); err != nil {
				return err
			}
			if i < len(t)-1 {
				b.WriteString(itemSep)
			}
		}
		b.WriteString("]")
	case map[string]any:
		if len(t) == 0 {
			b.WriteString("{}")
			return nil
		}
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		b.WriteString("{")
		for i, k := range keys {
			writeString(b, k)
			b.WriteString(kvSep)
			if err := writeCompact(b, t[k], kvSep, itemSep); err != nil {
				return err
			}
			if i < len(keys)-1 {
				b.WriteString(itemSep)
			}
		}
		b.WriteString("}")
	default:
		rv := reflect.ValueOf(v)
		switch rv.Kind() {
		case reflect.Slice, reflect.Array:
			generic := make([]any, rv.Len())
			for i := 0; i < rv.Len(); i++ {
				generic[i] = rv.Index(i).Interface()
			}
			return writeCompact(b, generic, kvSep, itemSep)
		case reflect.Map:
			if rv.Type().Key().Kind() == reflect.String {
				generic := map[string]any{}
				for _, k := range rv.MapKeys() {
					generic[k.String()] = rv.MapIndex(k).Interface()
				}
				return writeCompact(b, generic, kvSep, itemSep)
			}
		}
		return fmt.Errorf("artifact: cannot write a %T", v)
	}
	return nil
}
