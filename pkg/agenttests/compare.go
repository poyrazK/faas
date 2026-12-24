package agenttests

import (
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/verifycontract"
)

// Change is a value of result.json that differs between two runs, by its
// JSON pointer. Before or After is nil where that run has no such value.
type Change struct {
	Pointer string          `json:"pointer"`
	Before  json.RawMessage `json:"before,omitempty"`
	After   json.RawMessage `json:"after,omitempty"`
}

// Compare lists what changed between two results, in the order of their
// pointers. Arrays of different lengths differ as a whole: which of their
// items moved cannot be told.
func Compare(before, after json.RawMessage) []Change {
	a, errA := decode(before)
	b, errB := decode(after)
	switch {
	case errA != nil && errB != nil:
		return nil
	case errA != nil:
		return []Change{{After: after}}
	case errB != nil:
		return []Change{{Before: before}}
	}
	return compare(nil, "", a, b)
}

func compare(out []Change, pointer string, a, b any) []Change {
	if verifycontract.JSONEqual(a, b) {
		return out
	}
	switch a := a.(type) {
	case map[string]any:
		b, ok := b.(map[string]any)
		if !ok {
			break
		}
		keys := maps.Clone(a)
		maps.Copy(keys, b)
		for _, key := range slices.Sorted(maps.Keys(keys)) {
			at := pointer + "/" + strings.NewReplacer("~", "~0", "/", "~1").Replace(key)
			x, inA := a[key]
			y, inB := b[key]
			switch {
			case !inA:
				out = append(out, Change{Pointer: at, After: encode(y)})
			case !inB:
				out = append(out, Change{Pointer: at, Before: encode(x)})
			default:
				out = compare(out, at, x, y)
			}
		}
		return out
	case []any:
		b, ok := b.([]any)
		if !ok || len(a) != len(b) {
			break
		}
		for i := range a {
			out = compare(out, pointer+"/"+strconv.Itoa(i), a[i], b[i])
		}
		return out
	}
	return append(out, Change{Pointer: pointer, Before: encode(a), After: encode(b)})
}

func encode(v any) json.RawMessage {
	raw, _ := json.Marshal(v) // v was decoded from JSON
	return raw
}
