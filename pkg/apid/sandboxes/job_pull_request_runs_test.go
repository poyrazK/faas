// adr: 20261223224611
package sandboxes_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/ci"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// pullRequestFixture hands the worker one run and notes what it did with it.
// The record's own rules are tested against Postgres in pkg/state/agents.
type pullRequestFixture struct {
	*triggerFixture
	run      agentstore.SandboxJobPullRequestRun
	live     int
	baseline string
	did      string
	recorded []agentstore.SandboxJobPullRequestEvent
	rerun    agentstore.SandboxJobPullRequestRerun
	admitErr error
}

func (s *pullRequestFixture) SandboxJobTriggerSource(ctx context.Context, owner, name string) (api.SandboxJobTrigger, int64, error) {
	trigger, err := s.SandboxJobTrigger(ctx, owner, name)
	return trigger, s.repositoryID, err
}

func (s *pullRequestFixture) RecordSandboxJobPullRequest(_ context.Context, _ string, e agentstore.SandboxJobPullRequestEvent) error {
	s.recorded = append(s.recorded, e)
	return nil
}

func (s *pullRequestFixture) RerunSandboxJobPullRequest(_ context.Context, _ string, e agentstore.SandboxJobPullRequestRerun) (int, error) {
	s.rerun = e
	return 1, nil
}

func (s *pullRequestFixture) ClaimSandboxJobPullRequestRun(context.Context) (agentstore.SandboxJobPullRequestRun, error) {
	return s.run, nil
}

func (s *pullRequestFixture) DelaySandboxJobPullRequestRun(_ context.Context, run agentstore.SandboxJobPullRequestRun, d time.Duration, reason string) error {
	s.did = "delay " + d.String() + " " + reason
	s.run.Recheck = run.Recheck
	return nil
}

func (s *pullRequestFixture) StartSandboxJobPullRequestRun(_ context.Context, _ agentstore.SandboxJobPullRequestRun, job agentstore.SandboxJob) error {
	s.did, s.run.State, s.run.JobID = "start", agentstore.SandboxJobPullRequestRunning, job.ID
	return nil
}

func (s *pullRequestFixture) StopSandboxJobPullRequestRun(_ context.Context, _ agentstore.SandboxJobPullRequestRun, reason string) error {
	s.did, s.run.StopReason = "stop "+reason, reason
	return nil
}

func (s *pullRequestFixture) ReplaceSandboxJobPullRequestRuns(context.Context, agentstore.SandboxJobPullRequestRun) (int, error) {
	return s.live, nil
}

func (s *pullRequestFixture) SandboxJobPushBaseline(_ context.Context, run agentstore.SandboxJobPullRequestRun, revision int) (string, error) {
	if run.RunID != s.run.RunID || revision != 1 {
		return "", fmt.Errorf("baseline of run %s, revision %d", run.RunID, revision)
	}
	return s.baseline, nil
}

func (s *pullRequestFixture) RetrySandboxJobPullRequestRun(context.Context, agentstore.SandboxJobPullRequestRun, time.Duration) error {
	s.did = "retry"
	return nil
}

func (s *pullRequestFixture) FinishSandboxJobPullRequestRun(_ context.Context, _ agentstore.SandboxJobPullRequestRun, result, reason string) error {
	s.did = strings.TrimSpace("finish " + result + " " + reason)
	return nil
}

func (s *pullRequestFixture) CreateSandboxJob(ctx context.Context, a agentstore.SandboxAdmission, key string, req agentstore.SandboxJobInput, expiry time.Time) (agentstore.SandboxJob, error) {
	if s.admitErr != nil {
		return agentstore.SandboxJob{}, s.admitErr
	}
	return s.triggerFixture.CreateSandboxJob(ctx, a, key, req, expiry)
}

type pullRequestTest struct {
	*stepFixture
	s     *pullRequestFixture
	pr    ci.PullRequestState
	prErr error
}

func newPullRequestTest(t *testing.T) *pullRequestTest {
	t.Helper()
	f := &pullRequestTest{stepFixture: newStepFixture(t)}
	head := strings.Repeat("a", 40)
	f.pr = ci.PullRequestState{Number: 5, State: "open", HeadSHA: head, BaseBranch: "main", HeadRepositoryID: 42, BaseRepositoryID: 42}
	f.s = &pullRequestFixture{triggerFixture: &triggerFixture{definitionFixture: &definitionFixture{sandboxJobFixtureStore: f.jobs},
		trigger: &api.SandboxJobTrigger{Repository: "acme/api", InstallationID: 7, BaseBranches: []string{"main"}}, repositoryID: 42}}
	f.s.run = agentstore.SandboxJobPullRequestRun{SandboxJobPullRequestLink: agentstore.SandboxJobPullRequestLink{RunID: "run", Number: 5},
		AccountID: account, Definition: "ci", Repository: "acme/api", RepositoryID: 42, InstallationID: 7, HeadSHA: head,
		State: agentstore.SandboxJobPullRequestWaiting, Recheck: true, Age: 2 * time.Minute}
	f.s.appendDefinition("ci", api.CreateSandboxJobRequest{Command: []string{"make", "test"},
		Concurrency: &api.SandboxJobConcurrency{Group: "tests", Policy: api.SandboxJobCancelInProgress}})
	f.h.Jobs, f.h.JobPullRequests = f.s, true
	f.h.JobAccount = func(context.Context, string) (state.Account, error) {
		acct := pro()
		acct.Status = state.AccountActive
		return acct, nil
	}
	f.h.OpenCheckout = func(context.Context, state.Account, api.SandboxCheckoutRequest, int64) (sandboxes.CheckoutArchive, *api.Problem) {
		return sandboxes.CheckoutArchive{}, nil
	}
	f.h.PublishCheckout = func(context.Context, string, string, string, io.Reader) error { return nil }
	f.h.JobPullRequest = func(_ context.Context, owner string, installation int64, repository string, number int64) (ci.PullRequestState, error) {
		if owner != account || installation != 7 || repository != "acme/api" || number != 5 {
			t.Errorf("read pull request %s %d %s %d", owner, installation, repository, number)
		}
		return f.pr, f.prErr
	}
	return f
}

func (f *pullRequestTest) step(t *testing.T, want string) {
	t.Helper()
	f.s.did = ""
	if err := f.h.ProcessPullRequestRun(t.Context()); err != nil || f.s.did != want {
		t.Fatalf("worker did %q %v, want %q", f.s.did, err, want)
	}
}

func TestPullRequestRunStartsTheHeadCommit(t *testing.T) {
	f := newPullRequestTest(t)
	f.step(t, "start")
	req := f.jobs.job.Request
	if req.Repository != "acme/api" || req.Ref != f.s.run.HeadSHA || req.InstallationID != 7 || req.Definition == nil || req.Definition.Name != "ci" ||
		req.PullRequest == nil || req.PullRequest.Number != 5 {
		t.Fatalf("job request %+v", req)
	}
	if req.Concurrency.Group != "tests pull/5" {
		t.Fatalf("group %q is shared between pull requests", req.Concurrency.Group)
	}
	if got := f.s.defs[0].Spec.Concurrency.Group; got != "tests" {
		t.Fatalf("the definition's own group became %q", got)
	}
	f.jobs.job.State = api.SandboxJobSucceeded
	f.step(t, "finish success")

	// A worker that lost its answer finds the admitted job by its key.
	f.s.run.State = agentstore.SandboxJobPullRequestWaiting
	f.step(t, "start")
	if len(f.jobs.history) != 0 {
		t.Fatal("the run admitted a second job")
	}
}

func TestPullRequestRunQueueGroupIsShared(t *testing.T) {
	f := newPullRequestTest(t)
	f.h.JobQueue = true
	f.s.defs[0].Spec.Concurrency = &api.SandboxJobConcurrency{Group: "staging-db", Policy: api.SandboxJobQueueFIFO}
	f.step(t, "start")
	if got := f.jobs.job.Request.Concurrency.Group; got != "staging-db" {
		t.Fatalf("queue group became %q", got)
	}
}

func TestPullRequestRunIsRefused(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*pullRequestTest)
		want string
	}{
		{"switched off", func(f *pullRequestTest) { f.h.JobPullRequests = false }, "finish cancelled disabled"},
		{"trigger removed", func(f *pullRequestTest) { f.s.trigger = nil }, "finish cancelled trigger_removed"},
		{"trigger moved", func(f *pullRequestTest) { f.s.repositoryID = 43 }, "finish cancelled trigger_removed"},
		{"fork", func(f *pullRequestTest) { f.pr.HeadRepositoryID = 43 }, "finish action_required fork"},
		{"closed", func(f *pullRequestTest) { f.pr.State = "closed" }, "finish cancelled pull_request_closed"},
		{"draft", func(f *pullRequestTest) { f.pr.Draft = true }, "finish cancelled pull_request_draft"},
		{"retargeted", func(f *pullRequestTest) { f.pr.BaseBranch = "develop" }, "finish cancelled base_branch"},
		{"older commit", func(f *pullRequestTest) { f.pr.HeadSHA = strings.Repeat("b", 40) }, "finish cancelled superseded"},
		{"GitHub still shows the previous head", func(f *pullRequestTest) {
			f.pr.HeadSHA, f.s.run.Age = strings.Repeat("b", 40), 5*time.Second
		}, "delay 10s "},
		{"GitHub unavailable", func(f *pullRequestTest) { f.prErr = errors.New("offline") }, "delay 5s github_unavailable"},
		{"merge conflict", func(f *pullRequestTest) { f.s.trigger.MergeResult, f.pr.Conflict = true, true }, "finish failure merge_conflict"},
		{"GitHub has not tried the merge", func(f *pullRequestTest) { f.s.trigger.MergeResult = true }, "delay 5s merge_unknown"},
		{"older run still ending", func(f *pullRequestTest) { f.s.live = 1 }, "delay 2s "},
		{"definition gained a secret", func(f *pullRequestTest) {
			f.s.defs[0].Spec.Secrets = []api.SandboxJobSecretRef{{Env: "TOKEN", Reference: "web/production/TOKEN"}}
		}, "finish action_required definition_secrets"},
		{"account suspended", func(f *pullRequestTest) {
			f.h.JobAccount = func(context.Context, string) (state.Account, error) { return pro(), nil }
		}, "finish failure account_inactive"},
		{"no free session", func(f *pullRequestTest) {
			f.s.run.Attempts, f.s.admitErr = 9, &agentstore.LimitError{Limit: "AgentRunQueuedPerAccount", Max: 1, Observed: 1}
		}, "delay 1m0s AgentRunQueuedPerAccount"},
		{"plan limit", func(f *pullRequestTest) { f.s.defs[0].Spec.TimeoutSeconds = 1 << 30 }, "finish failure " + api.CodeAgentLimit},
		{"waited an hour", func(f *pullRequestTest) {
			f.s.run.Age, f.s.run.Reason = time.Hour+time.Second, "AgentRunQueuedPerAccount"
		}, "finish failure AgentRunQueuedPerAccount"},
		{"stopped before it started", func(f *pullRequestTest) { f.s.run.StopReason = "superseded" }, "finish cancelled superseded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPullRequestTest(t)
			tc.edit(f)
			f.step(t, tc.want)
			if f.jobs.job.ID != "" {
				t.Fatal("a refused run started a job")
			}
		})
	}
}

func TestPullRequestRunTestsTheMergeResult(t *testing.T) {
	for _, merge := range []bool{false, true} {
		f := newPullRequestTest(t)
		f.pr.TestMergeSHA = strings.Repeat("e", 40)
		f.s.trigger.MergeResult = merge
		f.step(t, "start")
		want := f.pr.HeadSHA
		if merge {
			want = f.pr.TestMergeSHA
		}
		if got := f.jobs.job.Request.Ref; got != want {
			t.Errorf("merge result %t tests %s, want %s", merge, got, want)
		}
	}
	// A push has nothing to merge.
	f, _, _ := newPushTest(t)
	f.s.trigger.SkipPullRequests, f.s.trigger.MergeResult = false, true
	if f.step(t, "start"); f.jobs.job.Request.Ref != f.pr.HeadSHA {
		t.Fatalf("a push tests %s", f.jobs.job.Request.Ref)
	}
}

func TestPullRequestRunFollowsItsPullRequest(t *testing.T) {
	f := newPullRequestTest(t)
	f.step(t, "start")
	f.prErr = errors.New("offline")
	f.step(t, "delay 30s ")
	if !f.s.run.Recheck {
		t.Fatal("a failed read forgot to look again")
	}
	f.prErr = nil
	f.step(t, "delay 2s ")
	if f.s.run.Recheck {
		t.Fatal("the current pull request is read on every poll")
	}
	f.s.run.Recheck, f.pr.State = true, "closed"
	f.step(t, "stop pull_request_closed")
	// Stopping does not depend on the feature switch.
	f.h.JobPullRequests = false
	f.step(t, "delay 2s ")
	if !f.jobs.job.CancelRequested {
		t.Fatal("the job was not cancelled")
	}
	f.jobs.job.State = api.SandboxJobCancelled
	f.step(t, "finish cancelled pull_request_closed")
}

func TestPullRequestRunVerdict(t *testing.T) {
	failed := func(code string) func(*agentstore.SandboxJob) {
		return func(j *agentstore.SandboxJob) {
			j.State = api.SandboxJobFailed
			j.Progress.Failure = &api.SandboxJobFailure{Phase: api.SandboxJobPhaseCommand, Code: code}
		}
	}
	lost := func(j *agentstore.SandboxJob) {
		failed(api.SandboxJobFailureVMLost)(j)
		j.Progress.Failure.Phase = api.SandboxJobPhaseProvisioning
		j.Progress.Outcome = &api.SandboxJobOutcome{CommandStatus: api.SandboxJobCommandNotStarted}
	}
	for _, tc := range []struct {
		name string
		edit func(*agentstore.SandboxJob)
		want string
	}{
		{"command", failed(api.SandboxJobFailureCommandExit), "finish failure " + api.SandboxJobFailureCommandExit},
		{"timeout", failed(api.SandboxJobFailureTimeBudget), "finish timed_out " + api.SandboxJobFailureTimeBudget},
		{"cancelled by the customer", func(j *agentstore.SandboxJob) { j.State = api.SandboxJobCancelled }, "finish cancelled job_cancelled"},
		{"infrastructure", lost, "retry"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPullRequestTest(t)
			f.step(t, "start")
			tc.edit(&f.jobs.job)
			f.step(t, tc.want)
		})
	}
	t.Run("infrastructure twice", func(t *testing.T) {
		f := newPullRequestTest(t)
		f.s.run.InfrastructureRetry = 1
		f.step(t, "start")
		lost(&f.jobs.job)
		f.step(t, "finish failure "+api.SandboxJobFailureVMLost)
	})
	t.Run("job gone", func(t *testing.T) {
		f := newPullRequestTest(t)
		f.s.run.State = agentstore.SandboxJobPullRequestRunning
		f.step(t, "finish failure job_unavailable")
	})
}

func TestRecordPullRequest(t *testing.T) {
	f := newPullRequestTest(t)
	event := api.GitHubPullRequestEvent{Action: "opened", InstallationID: 7, Repository: api.GitHubEventRepository{ID: 42, FullName: "acme/api"},
		PullRequest: api.GitHubEventPullRequest{Number: 5, State: "open", Head: api.GitHubEventRef{SHA: f.pr.HeadSHA}, Base: api.GitHubEventRef{Ref: "main"}}}
	record := func(edit func(*api.GitHubPullRequestEvent)) []agentstore.SandboxJobPullRequestEvent {
		t.Helper()
		f.s.recorded = nil
		e := event
		if edit != nil {
			edit(&e)
		}
		if err := f.h.RecordPullRequest(t.Context(), pro(), e); err != nil {
			t.Fatal(err)
		}
		return f.s.recorded
	}
	want := agentstore.SandboxJobPullRequestEvent{Repository: "acme/api", RepositoryID: 42, InstallationID: 7, Number: 5, HeadSHA: f.pr.HeadSHA, BaseBranch: "main", Start: true}
	if got := record(nil); len(got) != 1 || got[0] != want {
		t.Fatalf("recorded %+v, want %+v", got, want)
	}
	// These end or outdate runs but start none.
	for name, edit := range map[string]func(*api.GitHubPullRequestEvent){
		"closed": func(e *api.GitHubPullRequestEvent) { e.Action, e.PullRequest.State = "closed", "closed" },
		"draft":  func(e *api.GitHubPullRequestEvent) { e.PullRequest.Draft = true },
	} {
		if got := record(edit); len(got) != 1 || got[0].Start {
			t.Fatalf("%s recorded %+v", name, got)
		}
	}
	if got := record(func(e *api.GitHubPullRequestEvent) { e.Repository.ID = 0 }); len(got) != 0 {
		t.Fatalf("an event without a repository ID recorded %+v", got)
	}
	f.h.JobPullRequests = false
	if got := record(nil); len(got) != 0 {
		t.Fatalf("switched off, recorded %+v", got)
	}
}

func TestPullRequestCacheBelongsToThePullRequest(t *testing.T) {
	digest := func(ref string, number int64) string {
		job := &agentstore.SandboxJob{AccountID: account}
		job.Request.Repository, job.Request.InstallationID, job.Request.Ref = "acme/api", 7, ref
		if number != 0 {
			job.Request.PullRequest = &agentstore.SandboxJobPullRequestLink{RunID: "run-" + ref, Number: number}
		}
		return sandboxes.JobCacheDigest(job, "deps", "node_modules", "")
	}
	first := digest(strings.Repeat("a", 40), 5)
	if digest(strings.Repeat("b", 40), 5) != first {
		t.Fatal("a second push misses the first one's cache")
	}
	for name, other := range map[string]string{
		"another pull request":     digest(strings.Repeat("a", 40), 6),
		"the same commit's branch": digest(strings.Repeat("a", 40), 0),
		"a branch named pull/5":    digest("pull/5", 0),
		"GitHub's own ref":         digest("refs/pull/5/head", 0),
	} {
		if other == first {
			t.Fatalf("%s shares the pull request's cache", name)
		}
	}
}

func TestRerunPullRequest(t *testing.T) {
	f := newPullRequestTest(t)
	event := api.GitHubCheckRerunEvent{InstallationID: 7, Repository: api.GitHubEventRepository{ID: 42, FullName: "acme/api"}, HeadSHA: f.pr.HeadSHA, RunID: "run", CheckNumber: 2}
	want := agentstore.SandboxJobPullRequestRerun{Repository: "acme/api", RepositoryID: 42, InstallationID: 7, HeadSHA: f.pr.HeadSHA, RunID: "run", CheckNumber: 2}
	if err := f.h.RerunPullRequest(t.Context(), pro(), event); err != nil || f.s.rerun != want {
		t.Fatalf("re-run %+v: %v", f.s.rerun, err)
	}
	f.s.rerun, f.h.JobPullRequests = agentstore.SandboxJobPullRequestRerun{}, false
	if err := f.h.RerunPullRequest(t.Context(), pro(), event); err != nil || f.s.rerun != (agentstore.SandboxJobPullRequestRerun{}) {
		t.Fatalf("switched off, re-ran %+v: %v", f.s.rerun, err)
	}
}

// The base branch comes from GitHub's answer when the job starts, not from
// the event that recorded the run.
func TestPullRequestJobKnowsItsBaseBranch(t *testing.T) {
	f := newPullRequestTest(t)
	f.step(t, "start")
	if link := f.jobs.job.Request.PullRequest; link == nil || link.BaseBranch != "main" {
		t.Fatalf("job link %+v", link)
	}
}

// cachesByDigest holds the snapshot of every saved cache.
type cachesByDigest struct {
	*sandboxJobFixtureStore
	ids map[string]string
}

func (s *cachesByDigest) LookupSandboxJobCache(_ context.Context, _, digest string) (string, error) {
	if id := s.ids[digest]; id != "" {
		return id, nil
	}
	return "", agentstore.ErrNotFound
}

func TestPullRequestReadsTheBaseBranchCache(t *testing.T) {
	for _, tc := range []struct {
		name, saved, status string
	}{
		{"base branch", "main", api.SandboxJobCacheHit},
		{"another branch", "dev", api.SandboxJobCacheMiss},
		{"own", "", api.SandboxJobCacheHit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newStepFixture(t)
			f.request.Cache = []api.SandboxJobCache{{Key: "deps", Paths: []string{"deps"}}}
			caches := &cachesByDigest{sandboxJobFixtureStore: f.jobs, ids: map[string]string{}}
			f.h.Jobs = caches
			f.submit(t)
			job := &f.jobs.job
			job.Request.PullRequest = &agentstore.SandboxJobPullRequestLink{RunID: "run", Number: 5, BaseBranch: "main"}
			own := sandboxes.JobCacheDigest(job, "deps", "deps", "")
			branch := *job
			branch.Request.PullRequest, branch.Request.Ref = nil, tc.saved
			digest := own
			if tc.saved != "" {
				digest = sandboxes.JobCacheDigest(&branch, "deps", "deps", "")
			}
			snap := agentstore.SandboxSnapshot{ID: uuid.NewString(), AccountID: account, SandboxID: uuid.NewString(), State: agentstore.SandboxSnapshotReady,
				Bytes: 7, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte("archive"))), ExpiresAt: f.now.Add(time.Hour)}
			snap.StorageKey = agentstore.SandboxSnapshotKey(account, snap.ID)
			f.store.snapshots = append(f.store.snapshots, snap)
			if err := f.h.Files.Put(t.Context(), snap.StorageKey, strings.NewReader("archive")); err != nil {
				t.Fatal(err)
			}
			caches.ids[digest] = snap.ID

			f.finish(t)
			entry := f.jobs.job.Progress.Cache[0]
			// Whatever the job read, it can only save its own cache.
			if entry.Result.Status != tc.status || entry.Digest != own || (entry.SnapshotID != "") != (tc.status == api.SandboxJobCacheMiss) {
				t.Fatalf("cache %+v, own digest %s", entry, own)
			}
		})
	}
}

func newPushTest(t *testing.T) (*pullRequestTest, *string, *error) {
	t.Helper()
	f := newPullRequestTest(t)
	f.s.trigger.PushBranches, f.s.trigger.SkipPullRequests = []string{"main"}, true
	f.s.run.Number, f.s.run.Branch, f.s.run.Event = 0, "main", agentstore.SandboxJobEventPush
	head, headErr := f.s.run.HeadSHA, error(nil)
	f.h.JobPullRequest = func(context.Context, string, int64, string, int64) (ci.PullRequestState, error) {
		t.Error("a push read a pull request")
		return ci.PullRequestState{}, nil
	}
	f.h.PipelineHead = func(_ context.Context, b ci.GitHubBinding, branch string) (string, bool, error) {
		if b.AccountID != account || b.InstallationID != 7 || b.Repository != "acme/api" || branch != "main" {
			t.Errorf("read branch %s of %+v", branch, b)
		}
		return head, head != "", headErr
	}
	return f, &head, &headErr
}

func TestPushRunStartsTheBranchHead(t *testing.T) {
	f, _, _ := newPushTest(t)
	f.step(t, "start")
	req := f.jobs.job.Request
	if req.Ref != f.pr.HeadSHA || req.PullRequest == nil || req.PullRequest.Branch != "main" || req.PullRequest.BaseBranch != "" ||
		!strings.HasPrefix(req.Concurrency.Group, "tests push/") {
		t.Fatalf("job request %+v, link %+v", req, req.PullRequest)
	}
	// It fills the cache that a run with --ref main and pull requests read.
	branch := f.jobs.job
	branch.Request.PullRequest, branch.Request.Ref = nil, "main"
	if sandboxes.JobCacheDigest(&f.jobs.job, "deps", "deps", "") != sandboxes.JobCacheDigest(&branch, "deps", "deps", "") {
		t.Fatal("a push has a cache of its own")
	}
	// A newer push does not stop the job.
	f.jobs.job.State = api.SandboxJobRunning
	f.s.run.Recheck = true
	f.step(t, "delay 2s ")
}

func TestPushRunRefusals(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		edit       func(f *pullRequestTest, head *string, headErr *error)
	}{
		{"newer push", "finish cancelled superseded", func(_ *pullRequestTest, head *string, _ *error) { *head = strings.Repeat("b", 40) }},
		{"GitHub shows the old head", "delay 10s ", func(f *pullRequestTest, head *string, _ *error) {
			*head, f.s.run.Age = strings.Repeat("b", 40), time.Second
		}},
		{"deleted branch", "finish cancelled branch_deleted", func(_ *pullRequestTest, head *string, _ *error) { *head = "" }},
		{"GitHub is away", "delay 5s github_unavailable", func(_ *pullRequestTest, _ *string, headErr *error) { *headErr = errors.New("down") }},
		{"branch left the trigger", "finish cancelled trigger_removed", func(f *pullRequestTest, _ *string, _ *error) { f.s.trigger.PushBranches = []string{"next"} }},
		{"job still running", "delay 2s ", func(f *pullRequestTest, _ *string, _ *error) { f.s.live = 1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, head, headErr := newPushTest(t)
			tc.edit(f, head, headErr)
			f.step(t, tc.want)
		})
	}
}

func TestRecordPush(t *testing.T) {
	f := newPullRequestTest(t)
	event := api.GitHubPushEvent{InstallationID: 7, Repository: api.GitHubEventRepository{ID: 42, FullName: "acme/api"}, Branch: "main", HeadSHA: f.pr.HeadSHA}
	want := agentstore.SandboxJobPullRequestEvent{Repository: "acme/api", RepositoryID: 42, InstallationID: 7, HeadSHA: f.pr.HeadSHA, PushBranch: "main", Start: true}
	if err := f.h.RecordPush(t.Context(), pro(), event); err != nil || len(f.s.recorded) != 1 || f.s.recorded[0] != want {
		t.Fatalf("recorded %+v: %v", f.s.recorded, err)
	}
	f.s.recorded, f.h.JobPullRequests = nil, false
	if err := f.h.RecordPush(t.Context(), pro(), event); err != nil || len(f.s.recorded) != 0 {
		t.Fatalf("switched off, recorded %+v: %v", f.s.recorded, err)
	}
}
