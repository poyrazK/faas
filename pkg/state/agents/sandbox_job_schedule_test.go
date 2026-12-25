// adr: 20261223224611
package agents_test

import (
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxJobSchedule(t *testing.T) {
	f := newPullRequestRuns(t, "ci")
	ctx, a, b := t.Context(), pullRequestSHA("a"), pullRequestSHA("b")
	now := time.Now().UTC().Truncate(time.Second)
	save := func(at time.Time) {
		t.Helper()
		f.ok(f.PutSandboxJobTrigger(ctx, account, "ci", triggerRepositoryID, api.SandboxJobTrigger{Repository: "acme/api", InstallationID: 7, SkipPullRequests: true,
			Schedule: &api.SandboxJobSchedule{Cron: "0 3 * * *", Timezone: "UTC", Branch: "main", NextRunAt: &at}}, 32))
	}
	claim := func() agents.SandboxJobDueSchedule {
		t.Helper()
		due, err := f.ClaimSandboxJobSchedule(ctx)
		f.ok(err)
		return due
	}
	none := func(what string) {
		t.Helper()
		if due, err := f.ClaimSandboxJobSchedule(ctx); !errors.Is(err, agents.ErrNotFound) {
			t.Fatalf("%s: claimed %+v %v", what, due, err)
		}
	}
	saved := func() api.SandboxJobSchedule {
		t.Helper()
		trigger, err := f.SandboxJobTrigger(ctx, account, "ci")
		f.ok(err)
		return *trigger.Schedule
	}

	save(now.Add(time.Hour))
	none("a slot in the future")
	save(now.Add(-time.Minute))
	due := claim()
	if due.AccountID != account || due.Definition != "ci" || due.RepositoryID != triggerRepositoryID || due.Schedule.Branch != "main" ||
		!due.Due.Equal(now.Add(-time.Minute)) || due.Late < time.Minute || due.Late > 5*time.Minute {
		t.Fatalf("claimed %+v", due)
	}
	none("a leased slot")

	// The slot stays until its run is recorded, and the reason can be read.
	f.ok(f.DelaySandboxJobSchedule(ctx, due, 0, agents.SandboxJobPullRequestGitHubUnavailable))
	if got := saved(); got.LastError != agents.SandboxJobPullRequestGitHubUnavailable || !got.NextRunAt.Equal(due.Due) {
		t.Fatalf("after a delay %+v", got)
	}
	due = claim()
	next := now.Add(-time.Second)
	f.ok(f.StartSandboxJobSchedule(ctx, due, a, next))
	if err := f.StartSandboxJobSchedule(ctx, due, a, next); !errors.Is(err, agents.ErrSandboxJobPullRequestRunLost) {
		t.Fatalf("the same slot started twice: %v", err)
	}
	if got := saved(); got.LastError != "" || !got.NextRunAt.Equal(next) || f.count() != 1 {
		t.Fatalf("after the start %+v, %d runs", got, f.count())
	}
	run := f.claim()
	if run.Event != agents.SandboxJobEventSchedule || run.Branch != "main" || run.HeadSHA != a || run.Number != 0 || run.Recheck {
		t.Fatalf("run %+v", run)
	}
	job := f.start(run)

	// The run is still going when the next slot is due, then its commit passes
	// and is tested again.
	f.ok(f.StartSandboxJobSchedule(ctx, claim(), a, next.Add(time.Millisecond)))
	if got := f.outcome("ci", a); got != "running/-//0" {
		t.Fatalf("a due slot changed the running run to %s", got)
	}
	f.endJob(job, api.SandboxJobSucceeded)
	f.ok(f.FinishSandboxJobPullRequestRun(ctx, f.claimAfter(run.RunID), agents.SandboxJobPullRequestSuccess, ""))
	f.ok(f.StartSandboxJobSchedule(ctx, claim(), a, next.Add(2*time.Millisecond)))
	if got := f.outcome("ci", a); got != "waiting/-//1" || f.count() != 1 {
		t.Fatalf("the same commit is %s, %d runs", got, f.count())
	}

	// A push of the branch is a run of its own.
	f.record(b, func(e *agents.SandboxJobPullRequestEvent) { e.Number, e.BaseBranch, e.PushBranch = 0, "", "main" })
	if f.count() != 1 {
		t.Fatal("a push started a schedule-only trigger")
	}

	// A trigger replaced after the claim keeps its own slot.
	due = claim()
	save(now.Add(time.Hour))
	if err := f.SkipSandboxJobSchedule(ctx, due, now, agents.SandboxJobScheduleMissed); !errors.Is(err, agents.ErrSandboxJobPullRequestRunLost) {
		t.Fatalf("an old claim moved a new schedule: %v", err)
	}
	save(now.Add(-time.Minute))
	f.ok(f.SkipSandboxJobSchedule(ctx, claim(), now.Add(time.Hour), agents.SandboxJobScheduleMissed))
	if got := saved(); got.LastError != agents.SandboxJobScheduleMissed || !got.NextRunAt.Equal(now.Add(time.Hour)) {
		t.Fatalf("after a skip %+v", got)
	}

	// Without a schedule nothing is due.
	f.ok(f.PutSandboxJobTrigger(ctx, account, "ci", triggerRepositoryID, api.SandboxJobTrigger{Repository: "acme/api", InstallationID: 7}, 32))
	trigger, err := f.SandboxJobTrigger(ctx, account, "ci")
	if f.ok(err); trigger.Schedule != nil {
		t.Fatalf("schedule %+v after its removal", trigger.Schedule)
	}
	none("no schedule")
}
