package audit

import (
	"bytes"
	"encoding/json"
	"reflect"
)

// normalize round-trips v through JSON so the same data compares equal
// whatever Go type it came from: a struct field and a map value, an int and
// a float64, a time.Time and its string. UseNumber keeps numbers as
// json.Number, so int64 values above 2^53 don't lose precision; json.Number
// marshals back to a plain JSON number, so storage is unaffected.
func normalize(v any) any {
	b, err := json.Marshal(v)
	if err != nil {
		return v
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var out any
	if err := d.Decode(&out); err != nil {
		return v
	}
	return out
}

// toMap normalizes any struct/map into map[string]any; nil for anything
// that isn't a JSON object.
func toMap(v any) map[string]any {
	if v == nil {
		return nil
	}
	m, _ := normalize(v).(map[string]any)
	return m
}

// diffMaps returns only the keys whose values differ between before and after.
// ponytail: a changed nested object/array is stored whole, not diffed inside —
// upgrade to a recursive diff if those values get large enough to matter.
func diffMaps(before, after map[string]any) (map[string]any, map[string]any) {
	diffBefore := map[string]any{}
	diffAfter := map[string]any{}

	keys := map[string]struct{}{}
	for k := range before {
		keys[k] = struct{}{}
	}
	for k := range after {
		keys[k] = struct{}{}
	}

	for k := range keys {
		bv, av := before[k], after[k]
		if !reflect.DeepEqual(bv, av) {
			diffBefore[k] = bv
			diffAfter[k] = av
		}
	}
	return diffBefore, diffAfter
}
