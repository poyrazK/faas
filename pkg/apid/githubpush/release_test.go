package githubpush

import (
	"context"
	"strings"
	"testing"
	"time"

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

func TestReadRetainedDirectActionsRelease(t *testing.T) {
	const appID = "11111111-1111-4111-8111-111111111111"
	commit := strings.Repeat("a", 40)
	app := state.App{ID: appID, AccountID: "fixture", Slug: "api", Type: state.AppTypeApp}
	attempt := state.GitHubPushRunIdentity{RepositoryID: 8, RunID: 42, Attempt: 2, Branch: "main", Commit: commit}
	id, build := apidsource.OperationIDs(attempt.OperationID(), app.ID)
	store := &ciWatchStore{
		binding: state.GitHubBinding{InstallID: 7, RepoID: 8, RepoFullName: "octo/shop", ProductionBranch: "main",
			ProductionTrigger: state.ProductionTriggerActions},
		deployment: state.GitHubPushDeployment{DeploymentID: id, BuildID: build, Status: state.DeployLive},
	}
	selection := api.GitHubPushRunSelection{RunID: "42", RunAttempt: "2"}

	for _, tt := range []struct {
		name     string
		metadata githubdgrpc.PushWorkflowRun
		err      error
	}{
		{name: "GitHub unavailable", err: api.ErrSourceRefUnavailable("GitHub Actions unavailable")},
		{name: "attempt deleted"},
		{name: "different attempt", metadata: githubdgrpc.PushWorkflowRun{RunID: 42, Attempt: 1, Status: "completed"}},
		{name: "metadata available", metadata: githubdgrpc.PushWorkflowRun{RunID: 42, Attempt: 2, Status: "completed",
			Conclusion: "success", Workflow: ".github/workflows/deploy.yml"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			workflow := ciWatchWorkflow(func(ctx context.Context, lookup githubdgrpc.PushWorkflowTarget) (githubdgrpc.PushWorkflowRun, error) {
				if lookup.RunID != attempt.RunID || lookup.Attempt != attempt.Attempt || lookup.RepositoryID != attempt.RepositoryID {
					t.Errorf("unexpected workflow metadata lookup: %+v", lookup)
				}
				if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 3*time.Second {
					t.Error("optional workflow metadata has no short deadline")
				}
				return tt.metadata, tt.err
			})
			got, problem := Read(t.Context(), store, workflow, app, commit, "main", id, selection)
			if problem != nil || got.Status != "live" || !got.Terminal || got.DeploymentID != id ||
				got.BuildID != build || !selection.Matches(got) {
				t.Fatalf("exact direct Actions release = %+v, %v", got, problem)
			}
			wantStatus := "submitted"
			if tt.metadata.Attempt == attempt.Attempt {
				wantStatus = tt.metadata.Status
			}
			if got.ActionsRun.Status != wantStatus || got.ActionsRun.Workflow != tt.metadata.Workflow ||
				got.ActionsRun.Conclusion != tt.metadata.Conclusion {
				t.Fatalf("Actions attempt metadata = %+v", got.ActionsRun)
			}
		})
	}

	got, problem := Read(t.Context(), store, nil, app, commit, "main", "", selection)
	if problem != nil || got.DeploymentID != id || got.BuildID != build || !selection.Matches(got) {
		t.Fatalf("run-only selection without GitHub = %+v, %v", got, problem)
	}
	got, problem = Read(t.Context(), store, nil, app, commit, "main", "33333333-3333-4333-8333-333333333333", selection)
	if problem == nil || problem.Status != 404 || got.DeploymentID != "" {
		t.Fatalf("mismatched deployment was accepted: %+v, %v", got, problem)
	}
	store.deployment.BuildID = "22222222-2222-4222-8222-222222222222"
	got, problem = Read(t.Context(), store, nil, app, commit, "main", id, selection)
	if problem == nil || problem.Status != 404 || got.DeploymentID != "" {
		t.Fatalf("mismatched build was accepted: %+v, %v", got, problem)
	}
}
