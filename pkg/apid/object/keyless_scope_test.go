package object

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261223170000 — a first production release gives an app a second
// keyless binding on the bucket. Once it serves, only the caller's scope counts.
func TestPreferScope(t *testing.T) {
	held := func(id, scope, bucket string) heldKeylessBucket {
		return heldKeylessBucket{binding: state.ObjectS3Credential{ID: id, ManagedScope: scope}, bucket: state.ObjectBucket{ID: bucket}}
	}
	old, current, other := held("old", "default", "assets"), held("current", "production", "assets"), held("other", "default", "logs")
	for _, tc := range []struct {
		name, scope string
		released    bool
		in          []heldKeylessBucket
		want        string
	}{
		{"release", "production", true, []heldKeylessBucket{old, current}, "current"},
		{"replaced deployment", "default", true, []heldKeylessBucket{old, current}, "old"},
		{"empty scope is default", "", true, []heldKeylessBucket{old, current}, "old"},
		{"revoked production binding", "production", true, []heldKeylessBucket{old, other}, ""},
		{"while starting", "production", false, []heldKeylessBucket{old, current}, "current"},
		{"only the other lane", "production", false, []heldKeylessBucket{old}, "old"},
		{"other buckets stay", "production", false, []heldKeylessBucket{old, current, other}, "current,other"},
	} {
		got := ""
		for i, h := range preferScope(tc.in, tc.scope, tc.released) {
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
