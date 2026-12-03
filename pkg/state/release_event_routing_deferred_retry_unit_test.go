package state

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestRoutingRetryNextAttemptBacksOffOnUnexpectedFailures(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	interval := api.PostReleaseWatchCheckIntervalSeconds * time.Second
	failure := errors.New("corrupt recipient")
	for _, tc := range []struct {
		name      string
		failed    int32
		err       error
		wantAfter time.Duration
		wantCount int32
	}{
		{"success resets", 5, nil, interval, 0},
		{"first failure doubles", 0, failure, 2 * interval, 1},
		{"third failure", 2, failure, 8 * interval, 3},
		{"capped at an hour", 20, failure, routingRetryBackoffMax, 21},
	} {
		t.Run(tc.name, func(t *testing.T) {
			next, count := routingRetryNextAttempt(now, tc.failed, tc.err)
			if got := next.Sub(now); got != tc.wantAfter || count != tc.wantCount {
				t.Fatalf("routingRetryNextAttempt(%d, %v) = +%s, %d; want +%s, %d", tc.failed, tc.err, got, count, tc.wantAfter, tc.wantCount)
			}
		})
	}
}

func TestRoutingRecoveryRetryAuthorizationKeepsOrgKey(t *testing.T) {
	saved := RoutingRecoveryRetryAuthorization{
		AppOrgID: "org-1", Actor: OrgAccessFence{OrgID: "org-1", AccountID: "minter"},
		OrgKey: &OrgKeyPrincipal{KeyID: "key-1", OrgID: "org-1", AccountID: "minter", Role: OrgRoleDeveloper},
	}
	encoded, err := json.Marshal(saved)
	if err != nil {
		t.Fatal(err)
	}
	var decoded RoutingRecoveryRetryAuthorization
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.OrgKey == nil || *decoded.OrgKey != *saved.OrgKey {
		t.Fatalf("org key lost in %s: %+v", encoded, decoded.OrgKey)
	}

	// Authorizations saved before OrgKey existed decode without one.
	var legacy RoutingRecoveryRetryAuthorization
	if err := json.Unmarshal([]byte(`{"AppOrgID":"org-1","Actor":{"OrgID":"org-1","AccountID":"minter"}}`), &legacy); err != nil {
		t.Fatal(err)
	}
	if legacy.OrgKey != nil || legacy.Actor.AccountID != "minter" {
		t.Fatalf("legacy authorization decoded as %+v", legacy)
	}
}
