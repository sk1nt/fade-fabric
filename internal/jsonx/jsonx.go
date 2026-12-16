// Package jsonx holds the nil-safe accessors every derivation applies to a
// decoded artifact: the map and slice type assertions, the list-of-strings and
// string-list mappers, and the map lookup that reads a string field. They
// existed as a byte-identical local copy in fifteen packages; one home keeps
// the reflection canonicalisation in one place.
package jsonx

import (
	"reflect"

	"github.com/sk1nt/fade-fabric/internal/pyfmt"
)

// Map asserts v is a map with string keys. A plain map[string]any passes
// through; a typed map (map[string]string, or one built in memory) is
// canonicalised through reflection so every derivation sees one shape.
// Anything else is nil — absence is never an empty map.
func Map(v any) map[string]any {
	m, _ := v.(map[string]any)
	if m != nil {
		return m
	}
	rv := reflect.ValueOf(v)
	if rv.Kind() == reflect.Map && rv.Type().Key().Kind() == reflect.String {
		out := map[string]any{}
		for _, k := range rv.MapKeys() {
			out[k.String()] = rv.MapIndex(k).Interface()
		}
		return out
	}
	return nil
}

// List is Map's slice counterpart: []any passes through, typed slices and
// arrays ([]map[string]any, []string) are canonicalised through reflection,
// anything else is nil.
func List(v any) []any {
	l, _ := v.([]any)
	if l != nil {
		return l
	}
	rv := reflect.ValueOf(v)
	if rv.Kind() == reflect.Slice || rv.Kind() == reflect.Array {
		out := make([]any, rv.Len())
		for i := range rv.Len() {
			out[i] = rv.Index(i).Interface()
		}
		return out
	}
	return nil
}

// Texts renders a decoded list as strings the way pyfmt.Text does. An absent
// or empty list is nil, which marshals as null — the artifact contract.
func Texts(v any) []string {
	var out []string
	for _, item := range List(v) {
		out = append(out, pyfmt.Text(item))
	}
	return out
}

// ToAny is the []string -> []any mapper artifacts need to embed a string list
// as a JSON array; a nil list is an empty array, never null.
func ToAny(strs []string) []any {
	out := make([]any, len(strs))
	for i, s := range strs {
		out[i] = s
	}
	return out
}

// Str reads a string field out of a decoded map; a missing map or key is "".
func Str(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	s, _ := m[key].(string)
	return s
}

// MapOr asserts v as a map, returning an empty map when nil: the "read a
// section that may be absent" accessor.
func MapOr(v any) map[string]any {
	m, _ := v.(map[string]any)
	if m == nil {
		return map[string]any{}
	}
	return m
}
