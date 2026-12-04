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
	limit := int32(api.RoutingRetryContentionLimit)
	for _, tc := range []struct {
		name      string
		prior     routingRetryAttempts
		err       error
		wantAfter time.Duration
		want      routingRetryAttempts
		wantErr   bool
	}{
		{"success resets", routingRetryAttempts{5, 2}, nil, interval, routingRetryAttempts{}, false},
		{"first failure doubles", routingRetryAttempts{}, failure, 2 * interval, routingRetryAttempts{1, 0}, true},
		{"third failure", routingRetryAttempts{2, 0}, failure, 8 * interval, routingRetryAttempts{3, 0}, true},
		{"capped at an hour", routingRetryAttempts{20, 0}, failure, api.RoutingRetryBackoffMax, routingRetryAttempts{21, 0}, true},
		{"failure ends a contention run", routingRetryAttempts{0, 2}, failure, 2 * interval, routingRetryAttempts{1, 0}, true},
		{"lock contention keeps the count", routingRetryAttempts{3, 0}, contended, interval, routingRetryAttempts{3, 1}, false},
		{"contention below the limit", routingRetryAttempts{0, limit - 2}, contended, interval, routingRetryAttempts{0, limit - 1}, false},
		{"contention at the limit fails", routingRetryAttempts{0, limit - 1}, contended, 2 * interval, routingRetryAttempts{1, limit}, true},
		{"contention past the limit backs off", routingRetryAttempts{1, limit}, contended, 4 * interval, routingRetryAttempts{2, limit + 1}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, retryErr := deferredRoutingRetryOutcome(tc.err)
			next, got, err := routingRetryNextAttempt(now, tc.prior, tc.err, retryErr)
			if after := next.Sub(now); after != tc.wantAfter || got != tc.want || (err != nil) != tc.wantErr {
				t.Fatalf("routingRetryNextAttempt(%+v, %v) = +%s, %+v, %v; want +%s, %+v, error %v",
					tc.prior, tc.err, after, got, err, tc.wantAfter, tc.want, tc.wantErr)
			}
		})
	}
}

func TestRoutingRetryLockContentionIsNotAFailure(t *testing.T) {
	contended := fmt.Errorf("lock job: %w", &pgconn.PgError{Code: pgerrcode.LockNotAvailable})
	if state, reason, retryErr := deferredRoutingRetryOutcome(contended); state != "waiting" || reason != "" || retryErr != nil {
		t.Fatalf("deferred outcome = %q %q %v, want waiting with no error", state, reason, retryErr)
	}
	if state, reason, retryErr := routingHandlerRetrySelectionOutcome(false, contended); state != "waiting" || reason != "lock_contended" || retryErr != nil {
		t.Fatalf("handler outcome = %q %q %v, want waiting lock_contended with no error", state, reason, retryErr)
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
	// Retries taken by requests may leave others due: the sweep goes on.
	calls := 0
	worked, err = processRoutingRetryClaims(t.Context(), func() (bool, error) { calls++; return false, errRoutingRetryTaken })
	if calls != api.RoutingRetryClaimAttempts || !worked || err != nil {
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
