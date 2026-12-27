// adr: 20261223224611
package agents_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

const triggerRepositoryID = 42

type pullRequestRuns struct {
	t    *testing.T
	pool *pgxpool.Pool
	*agents.Store
}

func newPullRequestRuns(t *testing.T, definitions ...string) *pullRequestRuns {
	t.Helper()
	pool := open(t)
	f := &pullRequestRuns{t: t, pool: pool, Store: agents.New(pool)}
	for _, name := range definitions {
		if _, err := f.PutSandboxJobDefinition(t.Context(), account, name, api.CreateSandboxJobRequest{Command: []string{"make", name}}); err != nil {
			t.Fatal(err)
		}
		trigger := api.SandboxJobTrigger{Repository: "acme/api", InstallationID: 7, BaseBranches: []string{"main"}}
		if err := f.PutSandboxJobTrigger(t.Context(), account, name, triggerRepositoryID, trigger, 32); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func pullRequestSHA(c string) string { return strings.Repeat(c, 40) }

func (f *pullRequestRuns) record(sha string, edit func(*agents.SandboxJobPullRequestEvent)) {
	f.t.Helper()
	e := agents.SandboxJobPullRequestEvent{Repository: "acme/api", RepositoryID: triggerRepositoryID, InstallationID: 7,
		Number: 5, HeadSHA: sha, BaseBranch: "main", Start: true}
	if edit != nil {
		edit(&e)
	}
	if err := f.RecordSandboxJobPullRequest(f.t.Context(), account, e); err != nil {
		f.t.Fatal(err)
	}
}

func (f *pullRequestRuns) claim() agents.SandboxJobPullRequestRun {
	f.t.Helper()
	run, err := f.ClaimSandboxJobPullRequestRun(f.t.Context())
	if err != nil {
		f.t.Fatalf("claim: %v", err)
	}
	return run
}

func (f *pullRequestRuns) idle(what string) {
	f.t.Helper()
	if run, err := f.ClaimSandboxJobPullRequestRun(f.t.Context()); !errors.Is(err, agents.ErrNotFound) {
		f.t.Fatalf("%s: claimed %+v %v, want nothing due", what, run, err)
	}
}

func (f *pullRequestRuns) ok(err error) {
	f.t.Helper()
	if err != nil {
		f.t.Fatal(err)
	}
}

// outcome reads one record as state/result/reason/generation.
func (f *pullRequestRuns) outcome(name, sha string) string {
	f.t.Helper()
	var out string
	err := f.pool.QueryRow(f.t.Context(), `SELECT concat_ws('/',state,COALESCE(result,'-'),reason,generation)
		FROM sandbox_job_pull_request_runs WHERE account_id=$1 AND name=$2 AND head_sha=$3`, account, name, sha).Scan(&out)
	if err != nil {
		f.t.Fatalf("read the run of %s at %.4s: %v", name, sha, err)
	}
	return out
}

func (f *pullRequestRuns) count() int {
	f.t.Helper()
	var n int
	f.ok(f.pool.QueryRow(f.t.Context(), `SELECT count(*) FROM sandbox_job_pull_request_runs`).Scan(&n))
	return n
}

func (f *pullRequestRuns) start(run agents.SandboxJobPullRequestRun) agents.SandboxJob {
	f.t.Helper()
	job, err := f.CreateSandboxJob(f.t.Context(), sandboxAdmission(agents.SandboxAdmission{}), run.Key(), agents.SandboxJobInput{
		CreateSandboxJobRequest: api.CreateSandboxJobRequest{Command: []string{"make"}},
		Definition:              &api.SandboxJobDefinitionRef{Name: run.Definition, Revision: 1}, PullRequest: &run.SandboxJobPullRequestLink,
	}, time.Now().Add(time.Hour))
	f.ok(err)
	f.ok(f.StartSandboxJobPullRequestRun(f.t.Context(), run, job))
	return job
}

func (f *pullRequestRuns) endJob(job agents.SandboxJob, state string) {
	f.t.Helper()
	_, err := f.pool.Exec(f.t.Context(), `UPDATE sandbox_jobs SET state=$2 WHERE id=$1`, job.ID, state)
	f.ok(err)
}

func TestSandboxJobPullRequestRecord(t *testing.T) {
	f := newPullRequestRuns(t, "ci", "lint")
	a := pullRequestSHA("a")
	f.record(a, func(e *agents.SandboxJobPullRequestEvent) { e.RepositoryID = 43 })
	f.record(a, func(e *agents.SandboxJobPullRequestEvent) { e.BaseBranch = "develop" })
	f.record(a, func(e *agents.SandboxJobPullRequestEvent) { e.Start = false })
	if n := f.count(); n != 0 {
		t.Fatalf("%d runs for events no trigger matches", n)
	}
	// A renamed repository keeps its trigger, and the run uses the new name.
	renamed := func(e *agents.SandboxJobPullRequestEvent) { e.Repository = "acme/backend" }
	f.record(a, renamed)
	f.record(a, renamed)
	if n := f.count(); n != 2 {
		t.Fatalf("%d runs after a redelivered event, want one per trigger", n)
	}
	if run := f.claim(); run.Repository != "acme/backend" || run.RepositoryID != triggerRepositoryID || run.Number != 5 || run.HeadSHA != a || !run.Recheck {
		t.Fatalf("claimed %+v", run)
	}

	fork := pullRequestSHA("f")
	f.record(fork, func(e *agents.SandboxJobPullRequestEvent) { e.Fork = true })
	if got := f.outcome("ci", fork); got != "done/action_required/fork/0" {
		t.Fatalf("fork run is %s", got)
	}
	if err := f.RecordSandboxJobPullRequest(t.Context(), other, agents.SandboxJobPullRequestEvent{Repository: "acme/api",
		RepositoryID: triggerRepositoryID, InstallationID: 8, Number: 5, HeadSHA: a, BaseBranch: "main", Start: true}); err != nil || f.count() != 4 {
		t.Fatalf("another account's event used this account's triggers: %v", err)
	}
}

func TestSandboxJobPullRequestRunLimit(t *testing.T) {
	f := newPullRequestRuns(t, "ci")
	_, err := f.pool.Exec(t.Context(), `INSERT INTO sandbox_job_pull_request_runs (account_id,name,repository,repository_id,installation_id,pull_number,head_sha)
		SELECT $1,'ci','acme/api',42,7,1000+n,repeat('c',40) FROM generate_series(1,$2::int) n`, account, api.SandboxJobPullRequestRunsWaitingMax)
	f.ok(err)
	a := pullRequestSHA("a")
	f.record(a, nil)
	if got := f.outcome("ci", a); got != "done/failure/SandboxJobPullRequestRunsWaitingMax/0" {
		t.Fatalf("run over the limit is %s", got)
	}
	_, err = f.pool.Exec(t.Context(), `DELETE FROM sandbox_job_pull_request_runs WHERE pull_number>1000`)
	f.ok(err)
	f.record(a, nil)
	if got := f.outcome("ci", a); got != "waiting/-//1" {
		t.Fatalf("reopened below the limit, the run is %s", got)
	}
}

func TestSandboxJobPullRequestRunLifecycle(t *testing.T) {
	f := newPullRequestRuns(t, "ci")
	ctx, a, b := t.Context(), pullRequestSHA("a"), pullRequestSHA("b")
	f.record(a, nil)
	run := f.claim()
	f.idle("while claimed")
	job := f.start(run)
	if err := f.FinishSandboxJobPullRequestRun(ctx, run, agents.SandboxJobPullRequestSuccess, ""); !errors.Is(err, agents.ErrSandboxJobPullRequestRunLost) {
		t.Fatalf("a used claim still writes: %v", err)
	}
	f.idle("while the job runs")

	// A push makes the old run due, and the new one replaces it.
	f.record(b, nil)
	var older, newer agents.SandboxJobPullRequestRun
	for range 2 {
		if run := f.claim(); run.HeadSHA == a {
			older = run
		} else {
			newer = run
		}
	}
	if !older.Recheck || older.JobID != job.ID || older.State != agents.SandboxJobPullRequestRunning {
		t.Fatalf("old run %+v", older)
	}
	older.Recheck = false
	f.ok(f.DelaySandboxJobPullRequestRun(ctx, older, time.Minute, ""))
	if live, err := f.ReplaceSandboxJobPullRequestRuns(ctx, newer); err != nil || live != 1 {
		t.Fatalf("replace: %d %v", live, err)
	}
	f.ok(f.DelaySandboxJobPullRequestRun(ctx, newer, time.Minute, ""))
	older = f.claim()
	if older.HeadSHA != a || older.StopReason != agents.SandboxJobPullRequestSuperseded {
		t.Fatalf("stopped run %+v", older)
	}
	f.endJob(job, api.SandboxJobCancelled)
	f.ok(f.FinishSandboxJobPullRequestRun(ctx, older, agents.SandboxJobPullRequestCancelled, older.StopReason))
	if got := f.outcome("ci", a); got != "done/cancelled/superseded/0" {
		t.Fatalf("replaced run is %s", got)
	}

	// Pushing the old commit again tests it under a new key.
	f.record(a, nil)
	if got := f.outcome("ci", a); got != "waiting/-//1" {
		t.Fatalf("restored commit is %s", got)
	}
}

func TestSandboxJobPullRequestVerdictStays(t *testing.T) {
	f := newPullRequestRuns(t, "ci")
	a := pullRequestSHA("a")
	f.record(a, nil)
	run := f.claim()
	f.endJob(f.start(run), api.SandboxJobFailed)
	run = f.claim()
	f.ok(f.FinishSandboxJobPullRequestRun(t.Context(), run, agents.SandboxJobPullRequestFailure, "command_exit"))
	f.record(a, nil)
	if got := f.outcome("ci", a); got != "done/failure/command_exit/0" {
		t.Fatalf("a repeated event changed a tested commit to %s", got)
	}
}

// Closing and reopening while the old job is still being torn down must test
// the commit again, although its record was live when the event arrived.
func TestSandboxJobPullRequestReopenedWhileStopping(t *testing.T) {
	f := newPullRequestRuns(t, "ci")
	ctx, a := t.Context(), pullRequestSHA("a")
	f.record(a, nil)
	job := f.start(f.claim())
	f.record(a, func(e *agents.SandboxJobPullRequestEvent) { e.Start = false })
	f.ok(f.StopSandboxJobPullRequestRun(ctx, f.claim(), agents.SandboxJobPullRequestClosed))
	f.record(a, nil)
	f.endJob(job, api.SandboxJobCancelled)
	run := f.claim()
	f.ok(f.FinishSandboxJobPullRequestRun(ctx, run, agents.SandboxJobPullRequestCancelled, run.StopReason))
	if got := f.outcome("ci", a); got != "waiting/-//1" {
		t.Fatalf("reopened run is %s", got)
	}
	if again := f.claim(); again.Key() == run.Key() || again.JobID != "" || again.StopReason != "" {
		t.Fatalf("reopened run %+v reuses the stopped job's key", again)
	}
}

func TestSandboxJobPullRequestRetryAndPrune(t *testing.T) {
	f := newPullRequestRuns(t, "ci")
	ctx, a := t.Context(), pullRequestSHA("a")
	f.record(a, nil)
	run := f.claim()
	f.ok(f.DelaySandboxJobPullRequestRun(ctx, run, 0, "AgentRunQueuedPerAccount"))
	run = f.claim()
	if run.Attempts != 1 || run.Reason != "AgentRunQueuedPerAccount" {
		t.Fatalf("delayed run %+v", run)
	}
	job := f.start(run)
	f.endJob(job, api.SandboxJobFailed)
	f.ok(f.RetrySandboxJobPullRequestRun(ctx, f.claim(), 0))
	retry := f.claim()
	if retry.State != agents.SandboxJobPullRequestWaiting || retry.InfrastructureRetry != 1 || retry.JobID != "" || retry.Key() == run.Key() {
		t.Fatalf("retried run %+v", retry)
	}
	second := f.start(retry)
	f.endJob(second, api.SandboxJobSucceeded)
	f.ok(f.FinishSandboxJobPullRequestRun(ctx, f.claim(), agents.SandboxJobPullRequestSuccess, ""))

	age := func() {
		_, err := f.pool.Exec(ctx, `UPDATE sandbox_job_pull_request_runs SET updated_at=now()-interval '8 days'`)
		f.ok(err)
		f.ok(f.PruneSandboxJobs(ctx))
	}
	if age(); f.count() != 1 {
		t.Fatal("pruned a run whose job still exists")
	}
	_, err := f.pool.Exec(ctx, `DELETE FROM sandbox_jobs WHERE id=$1`, second.ID)
	f.ok(err)
	if age(); f.count() != 0 {
		t.Fatal("kept a run whose job is gone")
	}
}

func (f *pullRequestRuns) rerun(want int, edit func(*agents.SandboxJobPullRequestRerun)) {
	f.t.Helper()
	e := agents.SandboxJobPullRequestRerun{Repository: "acme/api", RepositoryID: triggerRepositoryID, InstallationID: 7, HeadSHA: pullRequestSHA("a")}
	if edit != nil {
		edit(&e)
	}
	if n, err := f.RerunSandboxJobPullRequest(f.t.Context(), account, e); err != nil || n != want {
		f.t.Fatalf("started %d runs over: %v, want %d", n, err, want)
	}
}

func TestSandboxJobPullRequestRerun(t *testing.T) {
	f := newPullRequestRuns(t, "ci", "lint")
	ctx, a := t.Context(), pullRequestSHA("a")
	f.record(a, nil)
	run := f.claim()
	job := f.start(run)
	f.rerun(0, nil) // Both runs are live.
	f.endJob(job, api.SandboxJobSucceeded)
	for {
		ended := f.claim()
		if ended.RunID == run.RunID {
			f.ok(f.FinishSandboxJobPullRequestRun(ctx, ended, agents.SandboxJobPullRequestSuccess, ""))
			break
		}
	}
	live := "lint"
	if run.Definition == "lint" {
		live = "ci"
	}

	// The Check GitHub shows is number 1.
	check := func(number int) func(*agents.SandboxJobPullRequestRerun) {
		return func(e *agents.SandboxJobPullRequestRerun) { e.RunID, e.CheckNumber = run.RunID, number }
	}
	f.rerun(0, check(1)) // It has no Check yet.
	_, err := f.pool.Exec(ctx, `INSERT INTO sandbox_job_pull_request_checks (run_id,check_id,completed,settled,seen) VALUES ($1,71,true,true,'0/seen')`, run.RunID)
	f.ok(err)
	f.rerun(0, check(2))
	f.rerun(0, func(e *agents.SandboxJobPullRequestRerun) { check(1)(e); e.RepositoryID = 43 })
	f.rerun(0, func(e *agents.SandboxJobPullRequestRerun) { check(1)(e); e.HeadSHA = pullRequestSHA("b") })
	if n, err := f.RerunSandboxJobPullRequest(ctx, other, agents.SandboxJobPullRequestRerun{Repository: "acme/api",
		RepositoryID: triggerRepositoryID, InstallationID: 8, HeadSHA: a}); err != nil || n != 0 {
		t.Fatalf("another account started %d runs over: %v", n, err)
	}
	if got := f.outcome(run.Definition, a); got != "done/success//0" {
		t.Fatalf("the verdict became %s", got)
	}

	f.rerun(1, check(1))
	f.rerun(0, check(1)) // A repeated request.
	if got, other := f.outcome(run.Definition, a), f.outcome(live, a); got != "waiting/-//1" || other != "waiting/-//0" {
		t.Fatalf("after the re-run: %s, and the live run %s", got, other)
	}
}

func TestSandboxJobPullRequestRerunLimit(t *testing.T) {
	f := newPullRequestRuns(t, "ci", "lint")
	a := pullRequestSHA("a")
	f.record(a, nil)
	_, err := f.pool.Exec(t.Context(), `UPDATE sandbox_job_pull_request_runs SET state='done', result='success'`)
	f.ok(err)
	_, err = f.pool.Exec(t.Context(), `INSERT INTO sandbox_job_pull_request_runs (account_id,name,repository,repository_id,installation_id,pull_number,head_sha)
		SELECT $1,'ci','acme/api',42,7,1000+n,repeat('c',40) FROM generate_series(1,$2::int) n`, account, api.SandboxJobPullRequestRunsWaitingMax-1)
	f.ok(err)
	// One place is left. The other run says why it did not start.
	f.rerun(2, nil)
	if ci, lint := f.outcome("ci", a), f.outcome("lint", a); ci != "waiting/-//1" || lint != "done/failure/SandboxJobPullRequestRunsWaitingMax/1" {
		t.Fatalf("runs are %s and %s", ci, lint)
	}
}

func TestSandboxJobPushRuns(t *testing.T) {
	f := newPullRequestRuns(t, "ci", "lint")
	ctx, a, b, c := t.Context(), pullRequestSHA("a"), pullRequestSHA("b"), pullRequestSHA("c")
	trigger := api.SandboxJobTrigger{Repository: "acme/api", InstallationID: 7, PushBranches: []string{"main", "next"}, SkipPullRequests: true}
	f.ok(f.PutSandboxJobTrigger(ctx, account, "ci", triggerRepositoryID, trigger, 32))
	push := func(sha, branch string) {
		f.record(sha, func(e *agents.SandboxJobPullRequestEvent) { e.Number, e.BaseBranch, e.PushBranch = 0, "", branch })
	}
	push(a, "topic")
	if n := f.count(); n != 0 {
		t.Fatalf("%d runs for a branch no trigger names", n)
	}
	f.record(a, nil)
	if n := f.count(); n != 1 {
		t.Fatalf("a pull request made %d runs, want only lint's", n)
	}
	_, err := f.pool.Exec(ctx, `DELETE FROM sandbox_job_pull_request_runs`)
	f.ok(err)

	// One commit on two branches is two runs.
	push(a, "next")
	push(a, "main")
	push(a, "main")
	if n := f.count(); n != 2 {
		t.Fatalf("%d runs, want one per branch", n)
	}
	next, main := f.claim(), f.claim()
	if next.Branch != "next" {
		next, main = main, next
	}
	if main.Branch != "main" || main.Number != 0 || main.HeadSHA != a {
		t.Fatalf("claimed %+v", main)
	}
	job := f.start(main)

	// A newer push waits for the job, however long it takes, and replaces only
	// what has not started.
	push(b, "main")
	second := f.claim()
	push(c, "main")
	third := f.claim()
	_, err = f.pool.Exec(ctx, `UPDATE sandbox_job_pull_request_runs SET recorded_at=now()-interval '2 hours' WHERE id=$1`, third.RunID)
	f.ok(err)
	if live, err := f.ReplaceSandboxJobPullRequestRuns(ctx, third); err != nil || live != 2 {
		t.Fatalf("%d live runs %v, want the job and the older push", live, err)
	}
	f.ok(f.DelaySandboxJobPullRequestRun(ctx, second, time.Minute, ""))
	if stopped := f.claimAfter(second.RunID); stopped.StopReason != agents.SandboxJobPullRequestSuperseded {
		t.Fatalf("the older push is %+v", stopped)
	} else {
		f.ok(f.FinishSandboxJobPullRequestRun(ctx, stopped, agents.SandboxJobPullRequestCancelled, stopped.StopReason))
	}
	if live, err := f.ReplaceSandboxJobPullRequestRuns(ctx, third); err != nil || live != 1 {
		t.Fatalf("%d live runs %v, want the job", live, err)
	}
	f.ok(f.DelaySandboxJobPullRequestRun(ctx, third, 0, ""))
	if waited := f.claimAfter(third.RunID); waited.Age > time.Minute {
		t.Fatalf("waiting for the job counted %s against the run", waited.Age)
	}
	f.endJob(job, api.SandboxJobSucceeded)
	ended := f.claimAfter(main.RunID)
	if ended.StopReason != "" {
		t.Fatalf("a push stopped the running job: %+v", ended)
	}
	f.ok(f.FinishSandboxJobPullRequestRun(ctx, ended, agents.SandboxJobPullRequestSuccess, ""))

	// A commit pushed back while its run stops runs after all.
	d := pullRequestSHA("d")
	push(d, "main")
	fourth := f.claimNamed(d)
	if live, err := f.ReplaceSandboxJobPullRequestRuns(ctx, fourth); err != nil || live != 1 {
		t.Fatalf("%d live runs %v, want the waiting push", live, err)
	}
	push(c, "main")
	stopping := f.claimAfter(third.RunID)
	f.ok(f.FinishSandboxJobPullRequestRun(ctx, stopping, agents.SandboxJobPullRequestCancelled, stopping.StopReason))
	if got := f.outcome("ci", c); got != "waiting/-//1" {
		t.Fatalf("the commit pushed back is %s", got)
	}
}

// ADR-20261223224611 amendment 6: only a commit that a job passed, with the
// same definition, is what the next push is compared with.
func TestSandboxJobPushBaseline(t *testing.T) {
	f := newPullRequestRuns(t, "ci")
	ctx := t.Context()
	filter := &api.SandboxChanges{Include: []string{"web/**"}, Exclude: []string{"**/*.md"}}
	trigger := api.SandboxJobTrigger{Repository: "acme/api", InstallationID: 7, PushBranches: []string{"main"}, Changes: filter}
	f.ok(f.PutSandboxJobTrigger(ctx, account, "ci", triggerRepositoryID, trigger, 32))
	if got, err := f.SandboxJobTrigger(ctx, account, "ci"); err != nil || got.Changes == nil || got.Changes.Include[0] != "web/**" || got.Changes.Exclude[0] != "**/*.md" {
		t.Fatalf("read the trigger %+v %v", got, err)
	}
	push := func(sha string) agents.SandboxJobPullRequestRun {
		f.record(sha, func(e *agents.SandboxJobPullRequestEvent) { e.Number, e.BaseBranch, e.PushBranch = 0, "", "main" })
		run := f.claimNamed(sha)
		if run.Forced {
			t.Fatal("a push ignores the paths")
		}
		return run
	}
	want := func(run agents.SandboxJobPullRequestRun, revision int, sha string) {
		t.Helper()
		if got, err := f.SandboxJobPushBaseline(ctx, run, revision); err != nil || got != sha {
			t.Fatalf("baseline %q %v, want %q", got, err, sha)
		}
	}
	a, b, c, d := pullRequestSHA("a"), pullRequestSHA("b"), pullRequestSHA("c"), pullRequestSHA("d")
	first := push(a)
	want(first, 1, "")
	f.finish(first, api.SandboxJobSucceeded, agents.SandboxJobPullRequestSuccess)
	skipped := push(b)
	want(skipped, 1, a)
	want(skipped, 2, "") // The definition changed.
	f.ok(f.FinishSandboxJobPullRequestRun(ctx, skipped, agents.SandboxJobPullRequestSuccess, agents.SandboxJobPullRequestPathsUnchanged))
	failed := push(c)
	want(failed, 1, a)
	f.finish(failed, api.SandboxJobFailed, agents.SandboxJobPullRequestFailure)
	last := push(d)
	want(last, 1, a)
	f.finish(last, api.SandboxJobSucceeded, agents.SandboxJobPullRequestSuccess)

	// Re-run tests a skipped commit whatever it changed. Only the run itself is
	// forced: the same commit pushed again is not.
	f.rerun(1, func(e *agents.SandboxJobPullRequestRerun) { e.HeadSHA = b })
	again := f.claimNamed(b)
	if !again.Forced {
		t.Fatal("a re-run keeps to the paths")
	}
	want(again, 1, d)
	f.ok(f.FinishSandboxJobPullRequestRun(ctx, again, agents.SandboxJobPullRequestCancelled, agents.SandboxJobPullRequestSuperseded))
	push(b)
}

// finish ends a run's job and records the result.
func (f *pullRequestRuns) finish(run agents.SandboxJobPullRequestRun, state, result string) {
	f.t.Helper()
	f.endJob(f.start(run), state)
	f.ok(f.FinishSandboxJobPullRequestRun(f.t.Context(), f.claimAfter(run.RunID), result, ""))
}

// claimNamed claims the run of a commit now.
func (f *pullRequestRuns) claimNamed(sha string) agents.SandboxJobPullRequestRun {
	f.t.Helper()
	var id string
	f.ok(f.pool.QueryRow(f.t.Context(), `SELECT id FROM sandbox_job_pull_request_runs WHERE head_sha=$1`, sha).Scan(&id))
	return f.claimAfter(id)
}

// claimAfter claims one named run now.
func (f *pullRequestRuns) claimAfter(id string) agents.SandboxJobPullRequestRun {
	f.t.Helper()
	_, err := f.pool.Exec(f.t.Context(), `UPDATE sandbox_job_pull_request_runs SET next_at=CASE WHEN id=$1 THEN now() ELSE now()+interval '1 hour' END`, id)
	f.ok(err)
	run := f.claim()
	if run.RunID != id {
		f.t.Fatalf("claimed %s, want %s", run.RunID, id)
	}
	return run
}
