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
		"a pipeline stage": {agentstore.SandboxJobInput{WorkflowStage: &agentstore.SandboxJobStageLink{}}, map[string]string{}},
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
