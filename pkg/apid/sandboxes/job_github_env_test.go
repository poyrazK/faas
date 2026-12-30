// adr: 20261223224611
package sandboxes_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestJobCommandEnv(t *testing.T) {
	sha := strings.Repeat("a", 40)
	link := func(number int64, base, branch string) *agentstore.SandboxJobPullRequestLink {
		return &agentstore.SandboxJobPullRequestLink{Number: number, BaseBranch: base, Branch: branch}
	}
	for name, tc := range map[string]struct {
		request agentstore.SandboxJobInput
		want    map[string]string
	}{
		"merge result": {
			agentstore.SandboxJobInput{PullRequest: link(7, "main", ""), GitHubEvent: &agentstore.SandboxJobGitHubEvent{Name: "pull_request", Ref: "refs/pull/7/merge", BaseRef: "main"}},
			map[string]string{"GITHUB_EVENT_NAME": "pull_request", "GITHUB_REF": "refs/pull/7/merge", "GITHUB_REF_NAME": "7/merge", "GITHUB_BASE_REF": "main"},
		},
		"a pull request from before the event was kept": {
			agentstore.SandboxJobInput{PullRequest: link(7, "main", "")},
			map[string]string{"GITHUB_EVENT_NAME": "pull_request", "GITHUB_REF": "refs/pull/7/head", "GITHUB_REF_NAME": "7/head", "GITHUB_BASE_REF": "main"},
		},
		"push": {
			agentstore.SandboxJobInput{PullRequest: link(0, "", "release/1"), GitHubEvent: &agentstore.SandboxJobGitHubEvent{Name: "push", Ref: "refs/heads/release/1"}},
			map[string]string{"GITHUB_EVENT_NAME": "push", "GITHUB_REF": "refs/heads/release/1", "GITHUB_REF_NAME": "release/1"},
		},
		"a job from before the event was kept": {
			agentstore.SandboxJobInput{PullRequest: link(0, "", "main")},
			map[string]string{"GITHUB_REF": "refs/heads/main", "GITHUB_REF_NAME": "main"},
		},
		"by hand": {agentstore.SandboxJobInput{}, map[string]string{"GITHUB_EVENT_NAME": "workflow_dispatch"}},
		"by hand on a full ref": {
			agentstore.SandboxJobInput{CreateSandboxJobRequest: api.CreateSandboxJobRequest{SandboxCheckoutRequest: api.SandboxCheckoutRequest{Ref: "refs/tags/v1"}}},
			map[string]string{"GITHUB_EVENT_NAME": "workflow_dispatch", "GITHUB_REF": "refs/tags/v1", "GITHUB_REF_NAME": "v1"},
		},
		"a pipeline stage without the event": {agentstore.SandboxJobInput{WorkflowStage: &agentstore.SandboxJobStageLink{}, PullRequest: link(7, "main", "")}, map[string]string{}},
		"a pipeline stage": {
			agentstore.SandboxJobInput{WorkflowStage: &agentstore.SandboxJobStageLink{}, GitHubEvent: &agentstore.SandboxJobGitHubEvent{Name: "push", Ref: "refs/heads/main"}},
			map[string]string{"GITHUB_EVENT_NAME": "push", "GITHUB_REF": "refs/heads/main", "GITHUB_REF_NAME": "main"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			job := agentstore.SandboxJob{Request: tc.request, Progress: agentstore.SandboxJobProgress{
				Checkout: &api.SandboxCheckout{Repository: "acme/api", CommitSHA: sha, Workdir: "/workspace/x"}}}
			for key, value := range map[string]string{"GITHUB_SERVER_URL": "https://github.com", "GITHUB_REPOSITORY": "acme/api",
				"GITHUB_REPOSITORY_OWNER": "acme", "GITHUB_SHA": sha, "GITHUB_WORKSPACE": "/workspace/x"} {
				tc.want[key] = value
			}
			if got := sandboxes.JobCommandEnv(&job, nil); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("environment %v, want %v", got, tc.want)
			}
		})
	}

	job := agentstore.SandboxJob{Request: agentstore.SandboxJobInput{Matrix: "NODE=22"}}
	if got := sandboxes.JobCommandEnv(&job, map[string]string{"KEY": "x"}); !reflect.DeepEqual(got, map[string]string{"NODE": "22", "KEY": "x"}) {
		t.Errorf("without a checkout: %v", got)
	}
	job.Progress.Checkout = &api.SandboxCheckout{Repository: "acme/api", CommitSHA: sha}
	if got := sandboxes.JobCommandEnv(&job, map[string]string{"GITHUB_SHA": "mine"}); got["GITHUB_SHA"] != "mine" {
		t.Errorf("the platform replaced the job's own GITHUB_SHA: %v", got)
	}
}

func TestPipelineStagesKnowTheEvent(t *testing.T) {
	head := strings.Repeat("c", 40)
	pull := agentstore.SandboxJobGitHubEvent{Name: "pull_request", Ref: "refs/pull/5/head", BaseRef: "main", Repository: "acme/app", SHA: head}
	push := agentstore.SandboxJobGitHubEvent{Name: "push", Ref: "refs/heads/release", Repository: "acme/app", SHA: head}
	schedule := push
	schedule.Name = "schedule"
	branch := func(event string) func(*sourcedPipelineFixture) {
		return func(s *sourcedPipelineFixture) {
			s.source.Number, s.source.Branch, s.source.Event = 0, "release", event
		}
	}
	for name, tc := range map[string]struct {
		edit func(*sourcedPipelineFixture)
		want *agentstore.SandboxJobGitHubEvent
	}{
		"pull request":    {func(*sourcedPipelineFixture) {}, &pull},
		"push":            {branch(agentstore.SandboxJobEventPush), &push},
		"schedule":        {branch(agentstore.SandboxJobEventSchedule), &schedule},
		"started by hand": {func(s *sourcedPipelineFixture) { s.source = nil }, nil},
		"result that other runs may reuse": {func(s *sourcedPipelineFixture) {
			s.spec.Steps[0].Reuse = &api.SandboxPipelineReuse{Enabled: true, TTL: "24h"}
			s.def.Spec.Network = &api.SandboxNetwork{Mode: api.SandboxNetworkNone}
		}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			f, s, _ := newSourcedPipeline(t)
			tc.edit(s)
			if err := f.h.ProcessWorkflowStage(t.Context()); err != nil || s.event != nil || s.plan == nil {
				t.Fatalf("stage did not start: %v, %+v", err, s.event)
			}
			if got := s.job.Request.GitHubEvent; !reflect.DeepEqual(got, tc.want) {
				t.Errorf("event %+v, want %+v", got, tc.want)
			}
		})
	}
}

// A later stage has no checkout, so the event is all it knows of the commit.
// A stage with code of its own must not get another repository's branch.
func TestLaterPipelineStagesKnowTheEvent(t *testing.T) {
	head := strings.Repeat("c", 40)
	source := &agentstore.SandboxPipelineSource{SandboxJobPullRequestLink: agentstore.SandboxJobPullRequestLink{Branch: "main"},
		Event: agentstore.SandboxJobEventPush, Repository: "acme/app", HeadSHA: head}
	commit, dist := api.SandboxPipelineStage{Repository: "acme/app", CommitSHA: head}, api.SandboxPipelineStage{Artifact: "dist"}
	event := sandboxes.StageGitHubEvent(source, []api.SandboxPipelineStage{commit, dist, dist})
	job := agentstore.SandboxJob{Request: agentstore.SandboxJobInput{WorkflowStage: &agentstore.SandboxJobStageLink{}, GitHubEvent: event}}
	job.Request.SnapshotID = "files" // From the stage before.
	got := sandboxes.JobCommandEnv(&job, nil)
	for name, want := range map[string]string{"GITHUB_EVENT_NAME": "push", "GITHUB_REF": "refs/heads/main", "GITHUB_REF_NAME": "main",
		"GITHUB_REPOSITORY": "acme/app", "GITHUB_SHA": head, "GITHUB_WORKSPACE": "/workspace"} {
		if got[name] != want {
			t.Errorf("%s=%q, want %q", name, got[name], want)
		}
	}
	infra := api.SandboxPipelineStage{Repository: "acme/infra", CommitSHA: head}
	reused := dist
	reused.ReuseTTLSeconds = 60
	for name, stages := range map[string][]api.SandboxPipelineStage{
		"another repository":           {commit, infra},
		"another commit":               {commit, {Repository: "acme/app", CommitSHA: strings.Repeat("d", 40)}},
		"a saved snapshot":             {commit, {SnapshotID: "saved"}},
		"files of another repository":  {commit, infra, dist},
		"files of a saved snapshot":    {commit, {SnapshotID: "saved"}, dist},
		"a result that runs may reuse": {commit, reused},
	} {
		if event := sandboxes.StageGitHubEvent(source, stages); event != nil {
			t.Errorf("%s got the event %+v", name, event)
		}
	}
	commit.Repository = "Acme/App"
	if sandboxes.StageGitHubEvent(source, []api.SandboxPipelineStage{reused, commit}) == nil {
		t.Error("the case of the repository's name hides the event")
	}
}

func TestRerunsKeepTheEventAndCommit(t *testing.T) {
	sha := strings.Repeat("a", 40)
	original := agentstore.SandboxJob{
		Request: agentstore.SandboxJobInput{CreateSandboxJobRequest: api.CreateSandboxJobRequest{
			SandboxCheckoutRequest: api.SandboxCheckoutRequest{Repository: "acme/api", Ref: "refs/heads/main"}}},
		Progress: agentstore.SandboxJobProgress{Checkout: &api.SandboxCheckout{Repository: "acme/api", CommitSHA: sha, Workdir: "/workspace/x"}},
	}
	want := sandboxes.JobCommandEnv(&original, nil)
	rerun := original
	rerun.Request.Ref = sha
	for range 2 { // A rerun of a rerun too.
		rerun.Request.GitHubEvent = sandboxes.RerunGitHubEvent(&original)
		if got := sandboxes.JobCommandEnv(&rerun, nil); !reflect.DeepEqual(got, want) || got["GITHUB_REF"] != "refs/heads/main" {
			t.Errorf("rerun %v, want %v", got, want)
		}
		original = rerun
	}

	saved := agentstore.SandboxJob{Request: agentstore.SandboxJobInput{GitHubEvent: sandboxes.RerunGitHubEvent(&original)}}
	saved.Request.SnapshotID = "snapshot"
	want["GITHUB_WORKSPACE"] = "/workspace"
	for range 2 {
		if got := sandboxes.JobCommandEnv(&saved, nil); !reflect.DeepEqual(got, want) {
			t.Errorf("rerun from a workspace %v, want %v", got, want)
		}
		saved.Request.GitHubEvent = sandboxes.RerunGitHubEvent(&saved)
	}
	if event := sandboxes.RerunGitHubEvent(&agentstore.SandboxJob{}); event != nil {
		t.Errorf("a job without a commit got the event %+v", event)
	}
}

func TestTriggeredJobKeepsItsEvent(t *testing.T) {
	f := newPullRequestTest(t)
	f.s.run.Event = agentstore.SandboxJobEventPullRequest
	f.step(t, "start")
	event := f.jobs.job.Request.GitHubEvent
	if event == nil || event.Name != f.s.run.Event || event.Ref != "refs/pull/5/head" || event.BaseRef != "main" {
		t.Fatalf("event %+v, run %+v", event, f.s.run)
	}
}
