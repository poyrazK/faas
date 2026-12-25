package object

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261223170000 — after a first production release an app holds a
// keyless binding on one bucket in both production scopes.
func TestPreferScope(t *testing.T) {
	held := func(id, scope, bucket string) heldKeylessBucket {
		return heldKeylessBucket{binding: state.ObjectS3Credential{ID: id, ManagedScope: scope}, bucket: state.ObjectBucket{ID: bucket}}
	}
	old, current, other := held("old", "default", "assets"), held("current", "production", "assets"), held("other", "default", "logs")
	for _, tc := range []struct {
		name, scope string
		in          []heldKeylessBucket
		want        string
	}{
		{"release", "production", []heldKeylessBucket{old, current}, "current"},
		{"replaced deployment", "default", []heldKeylessBucket{old, current}, "old"},
		{"empty scope is default", "", []heldKeylessBucket{old, current}, "old"},
		{"only the other lane", "production", []heldKeylessBucket{old}, "old"},
		{"other buckets stay", "production", []heldKeylessBucket{old, current, other}, "current,other"},
	} {
		got := ""
		for i, h := range preferScope(tc.in, tc.scope) {
			if i > 0 {
				got += ","
			}
			got += h.binding.ID
		}
		if got != tc.want {
			t.Errorf("%s: kept %s, want %s", tc.name, got, tc.want)
		}
	}
}
