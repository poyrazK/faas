package apidserver_test

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

// The in-progress budget of a branch copy runs from when the copy or binding
// was made, not from the branch's creation: prod 2026-11-28 a PR branch's
// empty database could not start for two hours (stale usage), and each check
// of the copy it finally started spent an attempt and waited 10 minutes.
func TestEnvironmentBranchDataInProgressBudgetStartsWithTheCopy(t *testing.T) {
	created := time.Date(2026, 11, 28, 8, 37, 44, 0, time.UTC)
	branch := state.ProjectEnvironmentBranch{CreatedAt: created}
	inProgress := fmt.Errorf("set up the empty database: %w", apidserver.ErrEnvironmentBranchDataInProgress)

	if got := apidserver.EnvironmentBranchDataInProgressFrom(branch, inProgress); !got.Equal(created) {
		t.Fatalf("budget without a copy time starts at %v; want the branch's creation %v", got, created)
	}
	copyAt := created.Add(110 * time.Minute)
	started := apidserver.CopyStarted(copyAt, inProgress)
	if got := apidserver.EnvironmentBranchDataInProgressFrom(branch, started); !got.Equal(copyAt) {
		t.Fatalf("budget starts at %v; want the copy's creation %v", got, copyAt)
	}
	if !apidserver.EnvironmentBranchDataInProgress(started) || !errors.Is(started, apidserver.ErrEnvironmentBranchDataInProgress) {
		t.Fatalf("the copy time hid the in-progress error: %v", started)
	}
	if started.Error() != inProgress.Error() {
		t.Fatalf("message = %q; want %q", started.Error(), inProgress.Error())
	}

	// A new binding of an older copy starts its own budget, whichever way the
	// times are wrapped.
	bindingAt := copyAt.Add(time.Minute)
	for name, err := range map[string]error{
		"binding inside":  apidserver.CopyStarted(copyAt, apidserver.CopyStarted(bindingAt, inProgress)),
		"binding outside": apidserver.CopyStarted(bindingAt, apidserver.CopyStarted(copyAt, inProgress)),
	} {
		if got := apidserver.EnvironmentBranchDataInProgressFrom(branch, err); !got.Equal(bindingAt) {
			t.Fatalf("%s: budget starts at %v; want the binding's creation %v", name, got, bindingAt)
		}
	}

	// A copy made before the branch (adopted across a reset) counts from the
	// branch, and nothing is recorded without a time or an error.
	if got := apidserver.EnvironmentBranchDataInProgressFrom(branch, apidserver.CopyStarted(created.Add(-time.Hour), inProgress)); !got.Equal(created) {
		t.Fatalf("an older copy's budget starts at %v; want the branch's creation %v", got, created)
	}
	if err := apidserver.CopyStarted(time.Time{}, inProgress); err != inProgress { //nolint:errorlint // asserts the very error comes back unwrapped
		t.Fatalf("CopyStarted without a time = %v; want the error unchanged", err)
	}
	if err := apidserver.CopyStarted(copyAt, nil); err != nil {
		t.Fatalf("CopyStarted(nil) = %v", err)
	}
}

// A branch reads its parent as of 2 s before its creation, a point the
// provider can restore at once (owner decision 2026-11-28). A database made
// inside those 2 s is copied as of its creation; one made after the branch
// is not copied (a restore before its creation would fail for good). A
// branch made before 2026-11-28 (point = creation) copies as before.
func TestEnvironmentBranchCopyPoint(t *testing.T) {
	if apidserver.EnvironmentBranchPointLag != managedpostgres.LatestRestoreLag {
		t.Fatalf("branch point lag = %s; want a latest restore's %s", apidserver.EnvironmentBranchPointLag, managedpostgres.LatestRestoreLag)
	}
	created := time.Date(2026, 11, 28, 15, 0, 0, 0, time.UTC)
	point := created.Add(-apidserver.EnvironmentBranchPointLag)
	branch := state.ProjectEnvironmentBranch{BranchPoint: point, CreatedAt: created}
	older := state.ProjectEnvironmentBranch{BranchPoint: created, CreatedAt: created}
	for _, tc := range []struct {
		name   string
		branch state.ProjectEnvironmentBranch
		source time.Time
		want   time.Time
		copied bool
	}{
		{"made before the branch point", branch, point.Add(-time.Hour), point, true},
		{"made inside the lag", branch, point.Add(time.Second), point.Add(time.Second), true},
		{"made inside the lag, rounded up to a microsecond", branch, point.Add(time.Second + 1500), point.Add(time.Second + 2*time.Microsecond), true},
		{"made with the branch", branch, created, created, true},
		{"made after the branch", branch, created.Add(time.Millisecond), time.Time{}, false},
		{"older branch, made before it", older, created.Add(-time.Second), created, true},
		{"older branch, made after it", older, created.Add(time.Second), time.Time{}, false},
	} {
		got, copied := apidserver.EnvironmentBranchCopyPoint(tc.branch, managedpostgres.Database{CreatedAt: tc.source})
		if copied != tc.copied || !got.Equal(tc.want) {
			t.Errorf("%s: copy point = %v, %v; want %v, %v", tc.name, got, copied, tc.want, tc.copied)
		}
	}
}
