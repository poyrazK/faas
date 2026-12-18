// adr: 590
package apidserver_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

// A clone that stops on a binding it cannot capture records why, not the
// generic fence rejection (ADR-590 amendment 2026-12-15).
func TestCloneCoordinatorNamesBindingRefusals(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{&state.ProjectEnvironmentCloneBindingAccessError{EnvironmentKey: "DATA_API_URL", Access: "data_api"}, state.CloneBlockerPostgresAccessUnsupported},
		{fmt.Errorf("capture: %w", state.ErrProjectEnvironmentCloneBindingCapture), "binding_capture_refused"},
		{state.ErrProjectEnvironmentCloneRestoreWindowUnavailable, "binding_capture_refused"},
		{state.ErrConflict, "clone_fence_rejected"},
		{state.ErrProjectEnvironmentCloneBindingCapture, "binding_capture_refused"},
	} {
		if got := apidserver.CloneCoordinatorErrorCode(tc.err); got != tc.want {
			t.Errorf("code(%v) = %q, want %q", tc.err, got, tc.want)
		}
	}
}

// A target database restore the account or provider refused outright is
// named in the coordinator's log, and every named code is already a direct
// failure so a later release can record it (ADR-20261024224230 amendment
// 2026-12-16). Prod 2026-12-16: a clone at the
// account's database cap reported only target_database_failed.
func TestCloneNamesDatabaseRestoreRefusals(t *testing.T) {
	op := state.ProjectEnvironmentCloneOperation{CreatedAt: time.Now(), Resources: []state.ProjectEnvironmentCloneResource{{Kind: "managed_postgres", Name: "db"}}}
	for _, tc := range []struct {
		err  error
		want string
	}{
		{state.ErrQuotaExceeded, state.CloneFailureDatabaseQuota},
		{managedpostgres.ErrQuotaExceeded, state.CloneFailureDatabaseQuota},
		{managedpostgres.ErrProvisioningClosed, state.CloneFailureDatabaseProvisioning},
		{managedpostgres.ErrUnsupported, state.CloneFailureDatabaseUnsupported},
	} {
		err := fmt.Errorf("restore captured clone database: %w", apidserver.CloneDatabaseRefusal(tc.err))
		if got := apidserver.CloneCoordinatorErrorCode(err); got != tc.want {
			t.Errorf("coordinator code(%v) = %q, want %q", tc.err, got, tc.want)
		}
		// Recorded as target_database_failed until every apid recognises the
		// named codes (release N runs beside N-1).
		if got := apidserver.DirectCloneFailure(op, err, time.Now()); got != state.CloneFailureTargetDatabase {
			t.Errorf("direct failure(%v) = %q, want %q", tc.err, got, state.CloneFailureTargetDatabase)
		}
		failed := op
		failed.ErrorCode = tc.want
		if !state.ProjectEnvironmentCloneFailedDirectly(failed) {
			t.Errorf("%s is not a direct failure, so compensation would not remove the target", tc.want)
		}
	}
	// A transient error keeps retrying until the deadline.
	if got := apidserver.DirectCloneFailure(op, apidserver.CloneDatabaseRefusal(state.ErrConflict), time.Now()); got != "" {
		t.Errorf("transient failure = %q, want retry", got)
	}
}
