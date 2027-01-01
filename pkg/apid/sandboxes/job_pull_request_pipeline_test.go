// adr: 20261223224611
package sandboxes_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/ci"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const pipelineRun = "workflow-run"

// pipelineRunFixture adds the pipeline half of a pull request run's record.
type pipelineRunFixture struct {
	*pullRequestFixture
	found    string
	progress *agentstore.SandboxPipelineProgress
}

func (s *pipelineRunFixture) FindSandboxJobPullRequestWorkflow(context.Context, agentstore.SandboxJobPullRequestRun) (string, error) {
	if s.found == "" {
		return "", agentstore.ErrNotFound
	}
	return s.found, nil
}

func (s *pipelineRunFixture) StartSandboxJobPullRequestWorkflow(_ context.Context, _ agentstore.SandboxJobPullRequestRun, id string) error {
	s.did, s.run.State, s.run.WorkflowRunID = "start "+id, agentstore.SandboxJobPullRequestRunning, id
	return nil
}

func (s *pipelineRunFixture) SandboxPipelineProgress(context.Context, string, string) (agentstore.SandboxPipelineProgress, error) {
	if s.progress == nil {
		return agentstore.SandboxPipelineProgress{}, agentstore.ErrNotFound
	}
	return *s.progress, nil
}

// workflowRunsFixture is one app's live deployment and its workflow runs.
type workflowRunsFixture struct {
	workflows string
	created   *state.WorkflowRun
	key       string
	cancelled string
	quota     bool
}

func (s *workflowRunsFixture) LiveDeploymentForScope(context.Context, string, string) (state.Deployment, error) {
	return state.Deployment{ID: "deployment", Workflows: json.RawMessage(s.workflows)}, nil
}

func (s *workflowRunsFixture) GetWorkflowRunByIdempotencyKey(context.Context, string, string, string, []byte, ...string) (*state.WorkflowRun, error) {
	return nil, state.ErrWorkflowRunNotFound
}

func (s *workflowRunsFixture) CreateWorkflowRunAdmitted(context.Context, *state.WorkflowRun, int, int) (int, error) {
	return 0, errors.New("a pull request's pipeline needs its key")
}

func (s *workflowRunsFixture) CreateWorkflowRunAdmittedWithIdempotencyKey(_ context.Context, r *state.WorkflowRun, _, _ int, key string, _ []byte) (int, bool, error) {
	if s.quota {
		return 1, false, state.ErrWorkflowRunQuotaExceeded
	}
	r.ID = pipelineRun
	s.created, s.key = r, key
	return 1, false, nil
}

func (s *workflowRunsFixture) CancelWorkflowRun(_ context.Context, id, reason string) (*state.WorkflowRun, error) {
	s.cancelled = id + " " + reason
	return &state.WorkflowRun{ID: id}, nil
}

func newPipelineRunTest(t *testing.T) (*pullRequestTest, *pipelineRunFixture, *workflowRunsFixture) {
	t.Helper()
	f := newPullRequestTest(t)
	app := uuid.NewString()
	f.s.defs[0].Spec.Workflow = &api.SandboxJobWorkflowBinding{AppID: app, Repository: "acme/api", Ref: "main"}
	f.s.trigger.Workflow, f.s.run.Workflow = "release", "release"
	s := &pipelineRunFixture{pullRequestFixture: f.s}
	runs := &workflowRunsFixture{workflows: `[{"name":"release","steps":[{"name":"unit","sandbox":{"definition":"ci"}}]}]`}
	f.h.Jobs, f.h.JobWorkflows, f.h.JobPipelines, f.h.JobSteps = s, runs, true, true
	f.h.JobApp = func(_ context.Context, id string) (state.App, error) {
		if id != app {
			return state.App{}, state.ErrNotFound
		}
		return state.App{ID: app, AccountID: account}, nil
	}
	return f, s, runs
}

func TestPullRequestPipelineStarts(t *testing.T) {
	f, s, runs := newPipelineRunTest(t)
	f.step(t, "start "+pipelineRun)
	if runs.key != f.s.run.Key() || runs.created.WorkflowName != "release" || !strings.Contains(string(runs.created.Input), f.s.run.HeadSHA) {
		t.Fatalf("workflow run %+v with key %q", runs.created, runs.key)
	}
	if f.jobs.job.ID != "" {
		t.Fatal("the definition also started alone")
	}

	s.progress = &agentstore.SandboxPipelineProgress{Status: "awaiting_event"}
	f.step(t, "delay 2s ")
	f.pr.HeadSHA, f.s.run.Recheck = strings.Repeat("b", 40), true
	f.step(t, "stop superseded")
	f.step(t, "delay 2s ")
	if runs.cancelled != pipelineRun+" superseded" {
		t.Fatalf("cancelled %q", runs.cancelled)
	}
	s.progress = &agentstore.SandboxPipelineProgress{Status: "failed", Cancelled: true, Open: true}
	f.step(t, "delay 2s ")
	s.progress.Open = false
	f.step(t, "finish cancelled superseded")
}

func TestPullRequestPipelineDoesNotStart(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		edit       func(*pullRequestTest, *pipelineRunFixture, *workflowRunsFixture)
	}{
		{"calls an app", "finish failure " + api.CodeValidation, func(_ *pullRequestTest, _ *pipelineRunFixture, w *workflowRunsFixture) {
			w.workflows = `[{"name":"release","steps":[{"name":"call","path":"/x","method":"POST"}]}]`
		}},
		{"trigger names another workflow", "finish cancelled trigger_removed", func(f *pullRequestTest, _ *pipelineRunFixture, _ *workflowRunsFixture) {
			f.s.trigger.Workflow = "other"
		}},
		{"fork", "finish action_required fork", func(f *pullRequestTest, _ *pipelineRunFixture, _ *workflowRunsFixture) {
			f.pr.HeadRepositoryID = 99
		}},
		{"already started", "start earlier", func(_ *pullRequestTest, s *pipelineRunFixture, _ *workflowRunsFixture) {
			s.found = "earlier"
		}},
		{"run quota", "delay 5s " + api.CodePlanWorkflowsQuota, func(_ *pullRequestTest, _ *pipelineRunFixture, w *workflowRunsFixture) {
			w.quota = true
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, s, runs := newPipelineRunTest(t)
			tc.edit(f, s, runs)
			f.step(t, tc.want)
			if runs.created != nil {
				t.Fatal("created a workflow run")
			}
		})
	}
	f, _, runs := newPipelineRunTest(t)
	f.h.JobApp = func(context.Context, string) (state.App, error) { return state.App{AccountID: "other"}, nil }
	f.s.did = ""
	if err := f.h.ProcessPullRequestRun(t.Context()); err != nil || !strings.HasPrefix(f.s.did, "finish failure") || runs.created != nil {
		t.Fatalf("another account's app: %q %v", f.s.did, err)
	}
}

func TestPullRequestPipelineVerdict(t *testing.T) {
	ran := &api.WorkflowSandboxResult{JobID: "job", State: api.SandboxJobSucceeded}
	for _, tc := range []struct {
		want string
		p    agentstore.SandboxPipelineProgress
	}{
		{"finish success", agentstore.SandboxPipelineProgress{Status: "succeeded", Stages: []agentstore.SandboxPipelineProgressStage{{Status: "succeeded", Result: ran}}}},
		{"finish success stages_skipped", agentstore.SandboxPipelineProgress{Status: "succeeded", Stages: []agentstore.SandboxPipelineProgressStage{{Status: "skipped"}}}},
		{"finish cancelled job_cancelled", agentstore.SandboxPipelineProgress{Status: "failed", Cancelled: true}},
		{"finish failure stage_failed", agentstore.SandboxPipelineProgress{Status: "dead"}},
		{"finish failure command_exit", agentstore.SandboxPipelineProgress{Status: "failed", Stages: []agentstore.SandboxPipelineProgressStage{{Status: "succeeded", Result: ran}, {Status: "failed", Result: &api.WorkflowSandboxResult{ErrorCode: "command_exit"}}}}},
		{"finish timed_out " + api.SandboxJobFailureTimeBudget, agentstore.SandboxPipelineProgress{Status: "failed", Stages: []agentstore.SandboxPipelineProgressStage{{Status: "failed", Result: &api.WorkflowSandboxResult{ErrorCode: api.SandboxJobFailureTimeBudget}}}}},
	} {
		f, s, _ := newPipelineRunTest(t)
		f.s.run.State, f.s.run.WorkflowRunID, s.progress = agentstore.SandboxJobPullRequestRunning, pipelineRun, &tc.p
		f.step(t, tc.want)
	}
}

// sourcedPipelineFixture is a pipeline that GitHub started.
type sourcedPipelineFixture struct {
	*pipelineFixture
	source *agentstore.SandboxPipelineSource
	err    error
}

func (s *sourcedPipelineFixture) SandboxPipelineSource(context.Context, string, string) (*agentstore.SandboxPipelineSource, error) {
	return s.source, s.err
}

func newSourcedPipeline(t *testing.T) (*stepFixture, *sourcedPipelineFixture, *branchFixture) {
	t.Helper()
	f, p, b := setupBranchPipeline(t)
	s := &sourcedPipelineFixture{pipelineFixture: p, source: &agentstore.SandboxPipelineSource{
		SandboxJobPullRequestLink: agentstore.SandboxJobPullRequestLink{RunID: "run", Number: 5}, Event: agentstore.SandboxJobEventPullRequest,
		Repository: "acme/app", InstallationID: 17, HeadSHA: strings.Repeat("c", 40)}}
	p.def.Spec.Concurrency = &api.SandboxJobConcurrency{Group: "tests", Policy: api.SandboxJobCancelInProgress}
	f.h.Jobs = s
	f.h.JobPullRequest = func(context.Context, string, int64, string, int64) (ci.PullRequestState, error) {
		return ci.PullRequestState{BaseBranch: "main"}, nil
	}
	return f, s, b
}

func TestSandboxPipelineTestsThePullRequest(t *testing.T) {
	f, s, b := newSourcedPipeline(t)
	base := strings.Repeat("d", 40)
	compared := []string{}
	files := []ci.ChangedFile{{Path: "backend/api.go", Status: "modified"}}
	f.h.PipelineChanges = func(_ context.Context, _ ci.GitHubBinding, from, to string) (ci.ChangedFiles, error) {
		compared = append(compared, from[:1]+to[:1])
		return ci.ChangedFiles{BaseSHA: from, HeadSHA: to, MergeBaseSHA: base, Complete: true, Files: files}, nil
	}
	if err := f.h.ProcessWorkflowStage(t.Context()); err != nil {
		t.Fatal(err)
	}
	req := s.job.Request
	if req.Ref != s.source.HeadSHA || req.PullRequest == nil || req.PullRequest.Number != 5 || req.PullRequest.BaseBranch != "main" || req.Concurrency.Group != "tests pull/5" {
		t.Fatalf("stage job %+v", req)
	}
	// The filter compares with the merge base, not with the branch's head.
	if got := s.plan.Check.Stages[0].Decision; got.Skip || got.Reason == "changes_unavailable" || got.BaseSHA != base || strings.Join(compared, " ") != "ac dc" || b.calls != 1 {
		t.Fatalf("decision %+v compared %v with %d head reads", got, compared, b.calls)
	}
	if s.plan.Source == nil || s.plan.Source.Number != 5 {
		t.Fatalf("plan keeps source %+v", s.plan.Source)
	}

	s.plan, files = nil, []ci.ChangedFile{{Path: "README.md", Status: "modified"}}
	s.stage.RunID, s.event = uuid.NewString(), nil
	if err := f.h.ProcessWorkflowStage(t.Context()); err != nil || s.plan == nil || !s.plan.Check.Stages[0].Decision.Skip {
		t.Fatalf("an unrelated change ran the stage: %+v %v", s.plan, err)
	}
}

func TestSandboxPipelineSourceFailsClosed(t *testing.T) {
	for _, tc := range []struct {
		name, code string
		edit       func(*stepFixture, *sourcedPipelineFixture)
	}{
		{"run is gone", "sandbox_source_unavailable", func(_ *stepFixture, s *sourcedPipelineFixture) { s.err = agentstore.ErrSandboxPipelineSourceGone }},
		{"no stage of the repository", "sandbox_preflight_failed", func(_ *stepFixture, s *sourcedPipelineFixture) { s.source.Repository = "acme/other" }},
		{"registry credentials", "sandbox_preflight_failed", func(_ *stepFixture, s *sourcedPipelineFixture) {
			s.def.Spec.RegistryCredentials = &api.SandboxRegistryCredentials{}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, s, _ := newSourcedPipeline(t)
			tc.edit(f, s)
			if err := f.h.ProcessWorkflowStage(t.Context()); err != nil {
				t.Fatal(err)
			}
			var got api.WorkflowSandboxResult
			if s.event == nil || json.Unmarshal(s.event.Payload, &got) != nil || got.ErrorCode != tc.code || len(f.store.sessions) != 0 {
				t.Fatalf("stage ended %+v with %d sessions", got, len(f.store.sessions))
			}
		})
	}
	// An unreadable pull request is tried again.
	f, s, _ := newSourcedPipeline(t)
	f.h.JobPullRequest = func(context.Context, string, int64, string, int64) (ci.PullRequestState, error) {
		return ci.PullRequestState{}, ci.ErrGitHubUnavailable
	}
	if err := f.h.ProcessWorkflowStage(t.Context()); !errors.Is(err, ci.ErrGitHubUnavailable) || s.event != nil || s.plan != nil {
		t.Fatalf("GitHub's error gave %v, event %+v", err, s.event)
	}
}

func TestSandboxPipelineTestsAPushedBranch(t *testing.T) {
	f, s, _ := newSourcedPipeline(t)
	s.source.Number, s.source.Branch, s.source.Event = 0, "release", agentstore.SandboxJobEventPush
	if err := f.h.ProcessWorkflowStage(t.Context()); err != nil {
		t.Fatal(err)
	}
	if req := s.job.Request; req.Ref != s.source.HeadSHA || req.PullRequest == nil || req.PullRequest.Branch != "release" || s.plan.Check.Stages[0].Ref != "release" ||
		!strings.HasPrefix(req.Concurrency.Group, "tests push/") {
		t.Fatalf("stage job %+v", req)
	}
}

var _ sandboxes.JobWorkflowRuns = (*workflowRunsFixture)(nil)
