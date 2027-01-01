// adr: 20261223224611
package agents_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func (f *pullRequestRuns) changes(want int64) {
	f.t.Helper()
	if n, err := f.RecordSandboxJobBranchHealth(f.t.Context()); err != nil || n != want {
		f.t.Fatalf("%d branches changed %v, want %d", n, err, want)
	}
}

// notice claims the due email and checks it is of state for sha.
func (f *pullRequestRuns) notice(state, sha string) agents.SandboxJobBranchNotice {
	f.t.Helper()
	n, err := f.ClaimSandboxJobBranchNotice(f.t.Context())
	if err != nil || n.State != state || n.HeadSHA != sha || n.Definition != "ci" || n.Repository != "acme/api" || n.Skip {
		f.t.Fatalf("claimed %+v %v, want %s at %.4s", n, err, state, sha)
	}
	return n
}

func (f *pullRequestRuns) noNotice() {
	f.t.Helper()
	if n, err := f.ClaimSandboxJobBranchNotice(f.t.Context()); !errors.Is(err, agents.ErrNotFound) {
		f.t.Fatalf("claimed %+v %v, want nothing due", n, err)
	}
}

// settle records an ended run of a commit without a job.
func (f *pullRequestRuns) settle(sha, matrix, result, reason string) {
	f.t.Helper()
	_, err := f.pool.Exec(f.t.Context(), `INSERT INTO sandbox_job_pull_request_runs
		(account_id,name,repository,repository_id,installation_id,pull_number,event,branch,head_sha,matrix,state,result,reason)
		VALUES ($1,'ci','acme/api',$2,7,0,'push','main',$3,$4,'done',$5,$6)`, account, triggerRepositoryID, sha, matrix, result, reason)
	f.ok(err)
}

func TestSandboxJobBranchHealth(t *testing.T) {
	f := newPullRequestRuns(t, "ci")
	ctx := t.Context()
	trigger := api.SandboxJobTrigger{Repository: "acme/api", InstallationID: 7, PushBranches: []string{"main"}, SkipPullRequests: true}
	f.ok(f.PutSandboxJobTrigger(ctx, account, "ci", triggerRepositoryID, trigger, 32))
	success, failure, cancelled := agents.SandboxJobPullRequestSuccess, agents.SandboxJobPullRequestFailure, agents.SandboxJobPullRequestCancelled
	sha := func(c string) string { return pullRequestSHA(c) }

	f.settle(sha("1"), "", success, "")
	f.changes(0) // The first pass is no news.
	f.settle(sha("2"), "NODE=20", success, "")
	f.settle(sha("2"), "NODE=22", failure, api.SandboxJobFailureCommandExit)
	f.changes(1)
	f.changes(0)
	n := f.notice(agents.SandboxJobBranchFailing, sha("2"))
	f.noNotice()
	failures, err := f.SandboxJobBranchFailures(ctx, n)
	if err != nil || len(failures) != 1 || failures[0].Matrix != "NODE=22" || failures[0].Reason != api.SandboxJobFailureCommandExit {
		t.Fatalf("failures %+v %v", failures, err)
	}

	// While the email is being tried, a pass waits for its outcome.
	f.settle(sha("3"), "", success, "")
	f.changes(0)
	n.Subject, n.Body = "s", "b"
	f.ok(f.SaveSandboxJobBranchNotice(ctx, n))
	f.ok(f.FinishSandboxJobBranchNotice(ctx, n, agents.SandboxJobBranchNoticePending, 0))
	if err := f.FinishSandboxJobBranchNotice(ctx, n, agents.SandboxJobBranchNoticeSent, 0); err != nil {
		t.Fatalf("settle the same attempt: %v", err)
	}
	f.changes(1)
	passing := f.notice(agents.SandboxJobBranchPassing, sha("3"))
	if passing.Body != "" || passing.Attempts != 1 {
		t.Fatalf("a new change kept the old email: %+v", passing)
	}
	if err := f.FinishSandboxJobBranchNotice(ctx, n, agents.SandboxJobBranchNoticeSent, 0); !errors.Is(err, agents.ErrSandboxJobPullRequestRunLost) {
		t.Fatalf("an old attempt settled a new email: %v", err)
	}
	f.ok(f.FinishSandboxJobBranchNotice(ctx, passing, agents.SandboxJobBranchNoticeSent, 0))

	// A replaced, cancelled or skipped commit says nothing.
	f.settle(sha("4"), "", cancelled, agents.SandboxJobPullRequestSuperseded)
	f.settle(sha("5"), "", success, agents.SandboxJobPullRequestPathsUnchanged)
	f.changes(0)

	// The next failure waits for the spacing, and a pass before that drops it.
	f.settle(sha("6"), "", failure, "")
	f.changes(1)
	f.noNotice()
	f.settle(sha("7"), "", success, agents.SandboxJobPullRequestPathsUnchanged)
	f.changes(0)
	f.settle(sha("8"), "", success, "")
	f.changes(1)
	f.noNotice()
}

func TestSandboxJobBranchHealthTriggers(t *testing.T) {
	f := newPullRequestRuns(t, "ci")
	ctx := t.Context()
	next := time.Now().Add(time.Hour).Truncate(time.Second)
	trigger := api.SandboxJobTrigger{Repository: "acme/api", InstallationID: 7, PushBranches: []string{"main"}, SkipPullRequests: true, SkipFailureEmail: true,
		Schedule: &api.SandboxJobSchedule{Cron: "0 3 * * *", Timezone: "UTC", Branch: "main", NextRunAt: &next}}
	put := func() {
		t.Helper()
		f.ok(f.PutSandboxJobTrigger(ctx, account, "ci", triggerRepositoryID, trigger, 32))
	}
	put()
	f.settle(strings.Repeat("1", 40), "", agents.SandboxJobPullRequestFailure, "")
	f.changes(0) // Turned off.
	trigger.SkipFailureEmail, trigger.PushBranches = false, []string{"release"}
	put()
	f.changes(0) // No longer a branch of the trigger.

	// A slot that is tried again is not lost yet; one that was skipped is.
	set := func(reason, tryAt string) {
		t.Helper()
		_, err := f.pool.Exec(ctx, `UPDATE sandbox_job_pull_request_triggers SET schedule_error=$1, schedule_try_at=schedule_next_at+$2::interval`, reason, tryAt)
		f.ok(err)
	}
	set(agents.SandboxJobPullRequestGitHubUnavailable, "1 minute")
	f.changes(0)
	set("account_inactive", "0")
	f.changes(0)
	set(agents.SandboxJobPullRequestBranchDeleted, "0")
	f.changes(1)
	n := f.notice(agents.SandboxJobBranchFailing, "")
	if n.Event != agents.SandboxJobEventSchedule || n.ScheduleError != agents.SandboxJobPullRequestBranchDeleted {
		t.Fatalf("claimed %+v", n)
	}
	f.ok(f.DeleteSandboxJobTrigger(ctx, account, "ci"))
	if err := f.FinishSandboxJobBranchNotice(ctx, n, agents.SandboxJobBranchNoticeSent, 0); !errors.Is(err, agents.ErrSandboxJobPullRequestRunLost) {
		t.Fatalf("the email outlived its trigger: %v", err)
	}
}
