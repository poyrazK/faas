// adr: 20261223224611
package agents_test

import (
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func (f *pullRequestRuns) checkDue(start bool) agents.SandboxJobPullRequestCheck {
	f.t.Helper()
	// Skip the least time between two updates.
	_, err := f.pool.Exec(f.t.Context(), `UPDATE sandbox_job_pull_request_checks SET next_at=now() WHERE claim IS NULL`)
	f.ok(err)
	c, err := f.ClaimSandboxJobPullRequestCheck(f.t.Context(), start)
	if err != nil {
		f.t.Fatalf("claim a Check: %v", err)
	}
	return c
}

func (f *pullRequestRuns) noCheckDue(start bool, what string) {
	f.t.Helper()
	_, err := f.pool.Exec(f.t.Context(), `UPDATE sandbox_job_pull_request_checks SET next_at=now() WHERE claim IS NULL`)
	f.ok(err)
	if c, err := f.ClaimSandboxJobPullRequestCheck(f.t.Context(), start); !errors.Is(err, agents.ErrNotFound) {
		f.t.Fatalf("%s: claimed %+v %v, want none due", what, c, err)
	}
}

func TestSandboxJobPullRequestCheckLifecycle(t *testing.T) {
	f := newPullRequestRuns(t, "ci")
	ctx, sha := t.Context(), pullRequestSHA("a")
	f.record(sha, nil)
	f.noCheckDue(false, "switched off")

	c := f.checkDue(true)
	if c.Definition != "ci" || c.Repository != "acme/api" || c.InstallationID != 7 || c.HeadSHA != sha || c.AccountID != account ||
		c.State != agents.SandboxJobPullRequestWaiting || c.Number != 1 || c.ID != 0 {
		t.Fatalf("claimed %+v", c)
	}
	f.noCheckDue(true, "leased")
	c.ID, c.Delivered = 71, "queued"
	f.ok(f.SaveSandboxJobPullRequestCheck(ctx, c))
	if err := f.SaveSandboxJobPullRequestCheck(ctx, c); !errors.Is(err, agents.ErrSandboxJobPullRequestCheckLost) {
		t.Fatalf("saved without a lease: %v", err)
	}
	f.noCheckDue(true, "unchanged run")

	// Every saved step of the job is a change, also after the switch goes off.
	job := f.start(f.claim())
	c = f.checkDue(false)
	if c.State != agents.SandboxJobPullRequestRunning || c.JobID != job.ID || c.Revision != 1 || c.ID != 71 || c.Delivered != "queued" {
		t.Fatalf("running Check %+v", c)
	}
	f.ok(f.DelaySandboxJobPullRequestCheck(ctx, c, time.Minute))
	if c = f.checkDue(false); c.Attempts != 1 {
		t.Fatalf("%d attempts after a failure", c.Attempts)
	}
	f.ok(f.SaveSandboxJobPullRequestCheck(ctx, c))
	_, err := f.pool.Exec(ctx, `UPDATE sandbox_jobs SET updated_at=updated_at+interval '1 second' WHERE id=$1`, job.ID)
	f.ok(err)
	c = f.checkDue(false)
	if c.Attempts != 0 {
		t.Fatal("a delivery kept the failed attempts")
	}
	f.ok(f.SaveSandboxJobPullRequestCheck(ctx, c))

	// An open Check gets its result however long githubd was away.
	f.endJob(job, api.SandboxJobCancelled)
	f.ok(f.FinishSandboxJobPullRequestRun(ctx, f.claim(), agents.SandboxJobPullRequestCancelled, agents.SandboxJobPullRequestSuperseded))
	_, err = f.pool.Exec(ctx, `UPDATE sandbox_job_pull_request_runs SET updated_at=now()-interval '3 days'`)
	f.ok(err)
	c = f.checkDue(false)
	if c.State != agents.SandboxJobPullRequestDone || c.Result != agents.SandboxJobPullRequestCancelled || c.Reason != agents.SandboxJobPullRequestSuperseded || c.Restarted {
		t.Fatalf("ended Check %+v", c)
	}
	c.Completed, c.Delivered = true, "cancelled"
	f.ok(f.SaveSandboxJobPullRequestCheck(ctx, c))
	f.noCheckDue(true, "settled")

	// The same commit runs again under a new Check.
	f.record(sha, nil)
	c = f.checkDue(true)
	if !c.Completed || !c.Restarted || c.ID != 71 || c.State != agents.SandboxJobPullRequestWaiting {
		t.Fatalf("restarted Check %+v", c)
	}
	c, err = f.RenewSandboxJobPullRequestCheck(ctx, c)
	f.ok(err)
	f.ok(f.DelaySandboxJobPullRequestCheck(ctx, c, 0))
	if c = f.checkDue(true); c.Number != 2 || c.ID != 0 || c.Completed || c.Restarted || c.Delivered != "" {
		t.Fatalf("renewed Check %+v", c)
	}
}

func TestSandboxJobPullRequestCheckDiscovery(t *testing.T) {
	f := newPullRequestRuns(t, "ci")
	f.record(pullRequestSHA("f"), func(e *agents.SandboxJobPullRequestEvent) { e.Fork = true })
	_, err := f.pool.Exec(t.Context(), `UPDATE sandbox_job_pull_request_runs SET updated_at=now()-interval '3 days'`)
	f.ok(err)
	f.noCheckDue(true, "an old ended run without a Check")
	f.record(pullRequestSHA("e"), func(e *agents.SandboxJobPullRequestEvent) { e.Fork = true })
	if c := f.checkDue(true); c.Result != agents.SandboxJobPullRequestActionRequired || c.Reason != agents.SandboxJobPullRequestFork {
		t.Fatalf("fork Check %+v", c)
	}
}
