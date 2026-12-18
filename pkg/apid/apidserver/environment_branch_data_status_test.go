package apidserver_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
)

func TestEnvironmentBranchDataStatusQuietsEarlyTransientErrors(t *testing.T) {
	unavailable := fmt.Errorf("restore: %w", managedpostgres.ErrUnavailable)
	conflict := errors.New("managed postgres resource conflict")
	quota := fmt.Errorf("restore: %w", managedpostgres.ErrQuotaExceeded)
	limit := apidserver.ErrEnvironmentBranchPreviewDatabaseLimitForTest
	tests := []struct {
		name     string
		err      error
		attempts int
		failed   bool
		want     string
	}{
		{name: "first unavailable is quiet", err: unavailable, attempts: 1},
		{name: "third conflict is quiet", err: conflict, attempts: 3},
		{name: "fourth unavailable shows", err: unavailable, attempts: 4, want: "managed PostgreSQL is unavailable; retrying"},
		{name: "fourth conflict shows", err: conflict, attempts: 4, want: "copying the parent's database did not finish; retrying"},
		{name: "a final failure shows at once", err: unavailable, attempts: 1, failed: true, want: "managed PostgreSQL is unavailable; retrying"},
		{name: "a quota refusal shows at once", err: quota, attempts: 1, failed: true, want: "the plan has no room for a copy of the parent's database; a branch that lives 7 days or less takes a place in the plan's PostgreSQL branch allowance, a longer one a free database slot, and either needs point-in-time restore"},
		{name: "the preview database limit shows at once", err: limit, attempts: 1, want: limit.Error()},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := apidserver.EnvironmentBranchDataStatusForTest(tc.err, tc.attempts, tc.failed); got != tc.want {
				t.Fatalf("status = %q, want %q", got, tc.want)
			}
		})
	}
}
