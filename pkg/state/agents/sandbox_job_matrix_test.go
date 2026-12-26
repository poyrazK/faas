// adr: 20261223224611
package agents_test

import (
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxJobMatrixRuns(t *testing.T) {
	f := newPullRequestRuns(t, "ci")
	ctx, a, b := t.Context(), pullRequestSHA("a"), pullRequestSHA("b")
	matrix := api.SandboxJobMatrix{"NODE": {"20", "22"}}
	at := time.Now().Add(-time.Second).UTC()
	trigger := api.SandboxJobTrigger{Repository: "acme/api", InstallationID: 7, BaseBranches: []string{"main"}, Matrix: matrix,
		Schedule: &api.SandboxJobSchedule{Cron: "0 3 * * *", Timezone: "UTC", Branch: "main", NextRunAt: &at}}
	f.ok(f.PutSandboxJobTrigger(ctx, account, "ci", triggerRepositoryID, trigger, 32))
	if got, err := f.SandboxJobTrigger(ctx, account, "ci"); err != nil || !reflect.DeepEqual(got.Matrix, matrix) {
		t.Fatalf("read matrix %v %v", got.Matrix, err)
	}

	f.record(a, nil)
	f.record(a, nil)
	if n := f.count(); n != 2 {
		t.Fatalf("%d runs, want one per combination", n)
	}
	first, second := f.claim(), f.claim()
	seen := []string{first.Matrix, second.Matrix}
	if slices.Sort(seen); !reflect.DeepEqual(seen, matrix.Combinations()) || first.HeadSHA != second.HeadSHA {
		t.Fatalf("claimed %+v and %+v", first, second)
	}
	// Combinations of one commit run side by side.
	if live, err := f.ReplaceSandboxJobPullRequestRuns(ctx, first); err != nil || live != 0 {
		t.Fatalf("%d runs to wait for %v", live, err)
	}
	f.start(first)
	if live, err := f.ReplaceSandboxJobPullRequestRuns(ctx, second); err != nil || live != 0 {
		t.Fatalf("%d runs to wait for %v", live, err)
	}

	// A new commit replaces them all.
	f.record(b, nil)
	next := f.claim()
	for next.HeadSHA != b {
		f.ok(f.DelaySandboxJobPullRequestRun(ctx, next, time.Hour, ""))
		next = f.claim()
	}
	if live, err := f.ReplaceSandboxJobPullRequestRuns(ctx, next); err != nil || live != 2 {
		t.Fatalf("%d runs to wait for %v, want both of the old commit", live, err)
	}

	// A schedule starts every combination.
	due, err := f.ClaimSandboxJobSchedule(ctx)
	f.ok(err)
	f.ok(f.StartSandboxJobSchedule(ctx, due, a, at.Add(time.Hour)))
	var scheduled int
	f.ok(f.pool.QueryRow(ctx, `SELECT count(DISTINCT matrix) FROM sandbox_job_pull_request_runs WHERE event='schedule'`).Scan(&scheduled))
	if scheduled != 2 {
		t.Fatalf("%d scheduled combinations", scheduled)
	}

	trigger.Matrix, trigger.Schedule = nil, nil
	f.ok(f.PutSandboxJobTrigger(ctx, account, "ci", triggerRepositoryID, trigger, 32))
	if got, err := f.SandboxJobTrigger(ctx, account, "ci"); err != nil || got.Matrix != nil {
		t.Fatalf("matrix after its removal %v %v", got.Matrix, err)
	}
}

func TestSandboxJobSameRequestOfAPullRequestRerun(t *testing.T) {
	link := &agents.SandboxJobPullRequestLink{RunID: "run", Number: 5}
	rerun := agents.SandboxJob{Request: agents.SandboxJobInput{PullRequest: link, RerunOf: "parent"}}
	if !rerun.SameRequest(agents.SandboxJobInput{RerunOf: "parent"}) || rerun.SameRequest(agents.SandboxJobInput{RerunOf: "other"}) {
		t.Fatal("a repeated manual rerun of a pull request's job is not recognized by its parent")
	}
	if rerun.SameRequest(agents.SandboxJobInput{PullRequest: link}) {
		t.Fatal("a manual rerun stands for the run's own job")
	}
}
