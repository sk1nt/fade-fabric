package artifact

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// Read decodes a file's bytes into a value.
func Read(path string) (any, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Decode(raw)
}

// ReadMap decodes a file that must be a JSON object.
func ReadMap(path string) (map[string]any, error) {
	v, err := Read(path)
	if err != nil {
		return nil, err
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s: not a JSON object", path)
	}
	return m, nil
}

// ReadMapOrNil is the tolerant read every derivation that treats a missing or
// malformed artifact as "no data" uses: absent, unreadable or not an object is
// nil.
func ReadMapOrNil(path string) map[string]any {
	m, err := ReadMap(path)
	if err != nil {
		return nil
	}
	return m
}

// ReadOrNil decodes a file, returning nil when absent or unreadable.
func ReadOrNil(path string) any {
	v, err := Read(path)
	if err != nil {
		return nil
	}
	return v
}

// Normalize turns the json.Number values Decode produces back into the int /
// float64 the derivation packages expect, the way json.load distinguishes 1
// from 1.0: integral without a decimal point or exponent is an int, anything
// else a float64, an unparseable number its string. It is the exact inverse of
// Decode's json.Number choice, so it lives beside it.
func Normalize(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			t[k] = Normalize(val)
		}
		return t
	case []any:
		for i, val := range t {
			t[i] = Normalize(val)
		}
		return t
	case json.Number:
		f, err := t.Float64()
		if err != nil {
			return t.String()
		}
		if !strings.ContainsAny(t.String(), ".eE") {
			return int(f)
		}
		return f
	default:
		return v
	}
}
