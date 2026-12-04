package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestRoutingRetryNextAttemptBacksOffOnUnexpectedFailures(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	interval := api.PostReleaseWatchCheckIntervalSeconds * time.Second
	failure := errors.New("corrupt recipient")
	contended := fmt.Errorf("lock grant: %w", &pgconn.PgError{Code: pgerrcode.LockNotAvailable})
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
		{"capped at an hour", 20, failure, api.RoutingRetryBackoffMax, 21},
		{"lock contention keeps the count", 3, contended, interval, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, retryErr := deferredRoutingRetryOutcome(tc.err)
			next, count := routingRetryNextAttempt(now, tc.failed, tc.err, retryErr)
			if got := next.Sub(now); got != tc.wantAfter || count != tc.wantCount {
				t.Fatalf("routingRetryNextAttempt(%d, %v) = +%s, %d; want +%s, %d", tc.failed, tc.err, got, count, tc.wantAfter, tc.wantCount)
			}
		})
	}
}

func TestRoutingRetryLockContentionIsNotAFailure(t *testing.T) {
	contended := fmt.Errorf("lock job: %w", &pgconn.PgError{Code: pgerrcode.LockNotAvailable})
	if state, reason, retryErr := deferredRoutingRetryOutcome(contended); state != "waiting" || reason != "" || retryErr != nil {
		t.Fatalf("deferred outcome = %q %q %v, want waiting with no error", state, reason, retryErr)
	}
	if state, reason, retryErr := routingHandlerRetrySelectionOutcome(false, contended); state != "waiting" || reason != "retry_backoff" || retryErr != nil {
		t.Fatalf("handler outcome = %q %q %v, want waiting retry_backoff with no error", state, reason, retryErr)
	}
	if err := lockRoutingRetryItem(contended); !errors.Is(err, errRoutingRetryTaken) {
		t.Fatalf("contended item lock = %v, want taken", err)
	}
}

func TestRoutingRetryAttemptFitsTheSweepDeadline(t *testing.T) {
	// About a dozen bounded lock waits must fit one attempt's budget, and the
	// budget must fit the deadline the sweep gives each call.
	if 12*api.RoutingRetryWorkerLockTimeout >= api.RoutingRetryAttemptBudget {
		t.Fatalf("lock timeout %s does not fit attempt budget %s", api.RoutingRetryWorkerLockTimeout, api.RoutingRetryAttemptBudget)
	}
	if api.RoutingRetryAttemptBudget >= api.EventReplayBackfillRequestTimeout {
		t.Fatalf("attempt budget %s does not fit the sweep deadline %s", api.RoutingRetryAttemptBudget, api.EventReplayBackfillRequestTimeout)
	}
}

func TestProcessRoutingRetryClaimsNeedsAttemptBudget(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), api.RoutingRetryAttemptBudget/2)
	defer cancel()
	ran := false
	worked, err := processRoutingRetryClaims(ctx, func() (bool, error) { ran = true; return true, nil })
	if ran || worked || err != nil {
		t.Fatalf("attempt with too little time left: ran=%v worked=%v err=%v", ran, worked, err)
	}
	calls := 0
	worked, err = processRoutingRetryClaims(t.Context(), func() (bool, error) { calls++; return false, errRoutingRetryTaken })
	if calls != api.RoutingRetryClaimAttempts || worked || err != nil {
		t.Fatalf("taken retries: calls=%d worked=%v err=%v", calls, worked, err)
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
