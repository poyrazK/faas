package githubpush

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidsource"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/state"
)

type ciWatchWorkflow func(context.Context, githubdgrpc.PushWorkflowTarget) (githubdgrpc.PushWorkflowRun, error)

func (f ciWatchWorkflow) GetPushWorkflowRun(ctx context.Context, target githubdgrpc.PushWorkflowTarget) (githubdgrpc.PushWorkflowRun, error) {
	return f(ctx, target)
}

type ciWatchStore struct {
	Store
	binding      state.GitHubBinding
	handoff      state.GitHubPushRunIdentity
	deployment   state.GitHubPushDeployment
	handoffReads int
}

func (s *ciWatchStore) GetGithubInstallBindingForApp(context.Context, string, string) (state.GitHubBinding, error) {
	return s.binding, nil
}

func (s *ciWatchStore) GitHubPushDeliveries(context.Context, state.GitHubPushReleaseTarget) ([]state.GitHubPushDelivery, error) {
	return nil, nil
}

func (s *ciWatchStore) GitHubPushDeployments(_ context.Context, _ state.GitHubPushReleaseTarget, ids []string) ([]state.GitHubPushDeployment, error) {
	if slices.Contains(ids, s.deployment.DeploymentID) {
		return []state.GitHubPushDeployment{s.deployment}, nil
	}
	return nil, nil
}

func (s *ciWatchStore) RecordGitHubCIReleaseHandoff(context.Context, string, string, state.GitHubPushRunIdentity) error {
	panic("unexpected handoff write")
}

func (s *ciWatchStore) GitHubCIReleaseHandoffs(_ context.Context, target state.GitHubPushReleaseTarget, ci, ciAttempt, deploy, deployAttempt int64) ([]state.GitHubPushRunIdentity, error) {
	s.handoffReads++
	h := s.handoff
	if h.Valid() && target.RepositoryID == h.RepositoryID && target.Commit == h.Commit && target.Branch == h.Branch &&
		h.CIRunID == ci && h.CIAttempt == ciAttempt && (deploy == 0 || h.RunID == deploy && h.Attempt == deployAttempt) {
		return []state.GitHubPushRunIdentity{h}, nil
	}
	return nil, nil
}

func TestReadCIGatedReleaseReopensRetainedHandoff(t *testing.T) {
	const appID = "11111111-1111-4111-8111-111111111111"
	commit := strings.Repeat("b", 40)
	gate := api.GitHubCIGate{Workflow: ".github/workflows/ci.yml", DeployWorkflow: ".github/workflows/gregale.yml"}
	app := state.App{ID: appID, AccountID: "fixture", Slug: "api", Type: state.AppTypeApp}
	handoff := state.GitHubPushRunIdentity{RepositoryID: 8, CIRunID: 42, CIAttempt: 2, RunID: 53, Attempt: 1, Commit: commit, Branch: "main"}
	id, build := apidsource.OperationIDs(handoff.OperationID(), appID)
	store := &ciWatchStore{
		binding: state.GitHubBinding{InstallID: 7, RepoID: 8, RepoFullName: "octo/shop", ProductionBranch: "main",
			ProductionTrigger: state.ProductionTriggerActions, CIGate: gate},
		handoff: handoff, deployment: state.GitHubPushDeployment{DeploymentID: id, BuildID: build, Status: state.DeployLive},
	}
	unavailable := ciWatchWorkflow(func(ctx context.Context, target githubdgrpc.PushWorkflowTarget) (githubdgrpc.PushWorkflowRun, error) {
		if store.handoffReads == 0 || target.RunID != 42 || target.Attempt != 2 {
			t.Errorf("metadata requested before selecting the handoff or for the wrong attempt: %+v", target)
		}
		if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 3*time.Second {
			t.Error("metadata lookup has no short deadline")
		}
		return githubdgrpc.PushWorkflowRun{}, api.ErrSourceRefUnavailable("GitHub Actions unavailable")
	})
	healthy := ciWatchWorkflow(func(context.Context, githubdgrpc.PushWorkflowTarget) (githubdgrpc.PushWorkflowRun, error) {
		return githubdgrpc.PushWorkflowRun{RunID: 42, Attempt: 2, Status: "completed", Conclusion: "success", Workflow: gate.Workflow}, nil
	})
	selection := api.GitHubPushRunSelection{RunID: "42", RunAttempt: "2", DeployRunID: "53", DeployRunAttempt: "1"}
	for _, tt := range []struct {
		name                       string
		workflow                   githubdgrpc.PushWorkflowService
		ciWorkflow, deployWorkflow string
	}{
		{name: "GitHub unavailable", workflow: unavailable},
		{name: "GitHub disconnected"},
		{name: "workflow metadata available", workflow: healthy, ciWorkflow: gate.Workflow, deployWorkflow: gate.DeployWorkflow},
	} {
		t.Run(tt.name, func(t *testing.T) {
			store.handoffReads = 0
			got, problem := Read(t.Context(), store, tt.workflow, app, commit, "main", id, selection)
			if problem != nil || got.DeploymentID != id || got.BuildID != build || got.Status != "live" || !got.Terminal ||
				!selection.Matches(got) || got.CIRun.Conclusion != "success" ||
				got.CIRun.Workflow != tt.ciWorkflow || got.ActionsRun.Workflow != tt.deployWorkflow || store.handoffReads != 1 {
				t.Fatalf("exact CI release = %+v, %v, %d handoff reads", got, problem, store.handoffReads)
			}
		})
	}

	store.deployment.BuildID = "22222222-2222-4222-8222-222222222222"
	if _, problem := Read(t.Context(), store, unavailable, app, commit, "main", id, selection); problem == nil || problem.Status != 404 {
		t.Fatalf("mismatched build must not be accepted: %v", problem)
	}
}

func TestReadCIGatedReleaseDistinguishesUnavailableDownstream(t *testing.T) {
	commit := strings.Repeat("b", 40)
	gate := api.GitHubCIGate{Workflow: ".github/workflows/ci.yml", DeployWorkflow: ".github/workflows/gregale.yml"}
	app := state.App{ID: "11111111-1111-4111-8111-111111111111", AccountID: "fixture", Slug: "api", Type: state.AppTypeApp}
	store := &ciWatchStore{binding: state.GitHubBinding{InstallID: 7, RepoID: 8, RepoFullName: "octo/shop", ProductionBranch: "main",
		ProductionTrigger: state.ProductionTriggerActions, CIGate: gate}}
	selection := api.GitHubPushRunSelection{RunID: "42", RunAttempt: "2"}
	read := func(unavailable bool, selection api.GitHubPushRunSelection) (api.GitHubPushRelease, *api.Problem) {
		workflow := ciWatchWorkflow(func(_ context.Context, target githubdgrpc.PushWorkflowTarget) (githubdgrpc.PushWorkflowRun, error) {
			if target.Workflow == gate.Workflow {
				return githubdgrpc.PushWorkflowRun{RunID: 42, Attempt: 2, Status: "completed", Conclusion: "success", Workflow: gate.Workflow}, nil
			}
			if unavailable {
				return githubdgrpc.PushWorkflowRun{}, api.ErrSourceRefUnavailable("GitHub Actions unavailable")
			}
			return githubdgrpc.PushWorkflowRun{Workflow: gate.DeployWorkflow, CITriggerTitle: target.CITriggerTitle}, nil
		})
		return Read(t.Context(), store, workflow, app, commit, "main", "", selection)
	}
	got, problem := read(false, selection)
	if problem != nil || got.Status != "awaiting_ci_deploy" || got.Terminal {
		t.Fatalf("healthy lookup without a downstream run = %+v, %v", got, problem)
	}
	got, problem = read(true, selection)
	if problem != nil || got.Status != "actions_unavailable" || got.Terminal ||
		!selection.Matches(got) || !strings.Contains(got.Message, gate.DeployWorkflow) {
		t.Fatalf("unavailable downstream lookup = %+v, %v", got, problem)
	}
	selection.DeployRunID, selection.DeployRunAttempt = "53", "1"
	if _, problem := read(true, selection); problem == nil || problem.Status != 503 {
		t.Fatalf("failure to read an exact downstream attempt should still return a problem: %v", problem)
	}
}
