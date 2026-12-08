package githubpush

import (
	"context"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidsource"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/state"
)

type projectActionsWatchStore struct {
	*ciWatchStore
	state.GitHubDeployPolicyStore
	trigger state.ProductionTrigger
}

func (s *projectActionsWatchStore) GetGitHubDeployPolicy(_ context.Context, project, account string) (state.GitHubDeployPolicy, error) {
	return state.GitHubDeployPolicy{ProjectID: project, AccountID: account, ProductionTrigger: s.trigger}, nil
}

func TestReadProjectActionsReleaseWithoutWebhook(t *testing.T) {
	const appID = "11111111-1111-4111-8111-111111111111"
	commit := strings.Repeat("a", 40)
	app := state.App{ID: appID, AccountID: "fixture", Slug: "api", ProjectID: "project", Type: state.AppTypeApp}
	run := state.GitHubPushRunIdentity{RepositoryID: 8, RunID: 42, Attempt: 2, Branch: "main", Commit: commit}
	id, build := apidsource.OperationIDs(run.OperationID(), appID)
	store := &projectActionsWatchStore{trigger: state.ProductionTriggerActions, ciWatchStore: &ciWatchStore{
		binding: state.GitHubBinding{InstallID: 7, RepoID: 8, RepoFullName: "octo/shop", ProductionBranch: "main",
			ProductionTrigger: state.ProductionTriggerWebhook},
		deployment: state.GitHubPushDeployment{DeploymentID: id, BuildID: build, Status: state.DeployLive},
	}}
	var targets []githubdgrpc.PushWorkflowTarget
	workflow := ciWatchWorkflow(func(_ context.Context, target githubdgrpc.PushWorkflowTarget) (githubdgrpc.PushWorkflowRun, error) {
		targets = append(targets, target)
		return githubdgrpc.PushWorkflowRun{RunID: run.RunID, Attempt: run.Attempt, Status: "completed", Conclusion: "success"}, nil
	})
	pinned := api.GitHubPushRunSelection{RunID: "42", RunAttempt: "2"}
	for _, test := range []struct {
		name      string
		pin       string
		selection api.GitHubPushRunSelection
		run       int64
		attempt   int64
	}{
		{name: "discover from push"},
		{name: "resume the exact attempt", pin: id, selection: pinned, run: 42, attempt: 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			targets = nil
			got, problem := Read(t.Context(), store, workflow, app, commit, "", test.pin, test.selection)
			if problem != nil || got.Status != "live" || got.DeploymentID != id || got.BuildID != build || !pinned.Matches(got) {
				t.Fatalf("project Actions release = %+v, %v", got, problem)
			}
			if len(targets) != 1 || targets[0].RunID != test.run || targets[0].Attempt != test.attempt || targets[0].RepositoryID != run.RepositoryID {
				t.Fatalf("unexpected workflow selection: %+v", targets)
			}
		})
	}

	targets = nil
	store.trigger = state.ProductionTriggerWebhook
	got, problem := Read(t.Context(), store, workflow, app, commit, "", "", api.GitHubPushRunSelection{})
	if problem != nil || got.Status != "waiting_for_delivery" || len(targets) != 0 {
		t.Fatalf("webhook policy should wait for a delivery: %+v, %v, workflow reads %+v", got, problem, targets)
	}
}
