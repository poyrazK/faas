// Package githubpush reads the deployment caused by one authenticated GitHub push.
package githubpush

import (
	"context"
	"errors"
	"sort"
	"strings"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidsource"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/state"
)

type Store interface {
	GetGithubInstallBindingForApp(context.Context, string, string) (state.GitHubBinding, error)
	ProjectByID(context.Context, string) (state.Project, error)
	state.GitHubPushReleaseStore
}

func Read(ctx context.Context, store Store, workflow githubdgrpc.PushWorkflowService, app state.App, commit, branch, pin string, selection api.GitHubPushRunSelection) (api.GitHubPushRelease, *api.Problem) {
	if !api.ValidSourceConfigurationCommit(commit) || branch != "" && !api.ValidGitHubPushBranch(branch) ||
		pin != "" && !api.ValidDeploymentResponseCheckID(pin) || !selection.Valid() {
		return api.GitHubPushRelease{}, api.ErrValidation("supply a full lowercase commit SHA and optional branch, deployment ID, or GitHub run ID and attempt")
	}
	if pin != "" {
		pin = uuid.MustParse(pin).String()
	}
	if app.Type != state.AppTypeApp || app.PreviewOfSlug != "" {
		return api.GitHubPushRelease{}, api.ErrValidation("select the GitHub-connected production app")
	}
	target, problem := resolveTarget(ctx, store, app, commit, branch)
	if problem != nil {
		return api.GitHubPushRelease{}, problem
	}
	gated := target.Branch == target.ProductionBranch && target.CIGate.Valid() && target.RepositoryID > 0
	if selection.DeployRunID != "" && !gated {
		return api.GitHubPushRelease{}, api.ErrValidation("select a CI-gated production push to pin a deploy workflow attempt")
	}
	deliveries, err := store.GitHubPushDeliveries(ctx, target)
	if err != nil {
		return api.GitHubPushRelease{}, api.ErrCapacity("could not read GitHub push deliveries")
	}
	out, problem := observe(ctx, store, app.Slug, target, pin, selection.RunID != "", deliveries)
	if problem != nil || out.DeploymentID != "" || out.Status == "ambiguous" {
		return out, problem
	}
	if gated && (workflow != nil || selection.RunID != "") {
		handoffs, ok := store.(state.GitHubCIReleaseStore)
		if !ok {
			return api.GitHubPushRelease{}, api.ErrCapacity("GitHub CI release tracking is unavailable")
		}
		return observeCI(ctx, store, handoffs, workflow, target, out, pin, selection)
	}
	actions := target.Branch == target.ProductionBranch && (out.Status == "awaiting_actions" ||
		target.ActionsOwned && (out.Status == "waiting_for_delivery" || out.Status == "processing_delivery" || selection.RunID != ""))
	if actions && target.RepositoryID > 0 && (workflow != nil || selection.RunID != "") {
		return observeActions(ctx, store, workflow, target, out, pin, selection.RunID, selection.RunAttempt)
	}
	if pin != "" || selection.RunID != "" {
		return api.GitHubPushRelease{}, pushReleaseNotFound()
	}
	return out, nil
}

func resolveTarget(ctx context.Context, store Store, app state.App, commit, branch string) (state.GitHubPushReleaseTarget, *api.Problem) {
	var target state.GitHubPushReleaseTarget
	binding, err := store.GetGithubInstallBindingForApp(ctx, app.ID, app.AccountID)
	if errors.Is(err, state.ErrNotFound) && app.ProjectID != "" {
		project, projectErr := store.ProjectByID(ctx, app.ProjectID)
		err = projectErr
		if err == nil && project.AccountID == app.AccountID {
			binding.InstallID, binding.RepoFullName, binding.ProductionBranch = project.InstallID, project.RepoFullName, project.ProductionBranch
		}
	}
	switch {
	case errors.Is(err, state.ErrNotFound):
		return target, api.ErrValidation("connect this app to GitHub before following pushes")
	case err != nil:
		return target, api.ErrCapacity("could not read the app's GitHub connection")
	case binding.InstallID <= 0 || !api.ValidAgentRepository(binding.RepoFullName):
		return target, api.ErrValidation("connect this app to GitHub before following pushes")
	}
	productionBranch := binding.ProductionBranch
	if productionBranch == "" {
		productionBranch = "main"
	}
	if branch == "" {
		branch = productionBranch
	}
	if !api.ValidGitHubPushBranch(branch) {
		return target, api.ErrValidation("select a valid branch name")
	}
	actionsOwned, gate, err := state.EffectiveGitHubActionsPolicy(ctx, store, app, binding)
	if err != nil {
		return target, api.ErrCapacity("could not read the configured GitHub Actions policy")
	}
	return state.GitHubPushReleaseTarget{AppID: app.ID, AccountID: app.AccountID, Repository: binding.RepoFullName,
		InstallationID: binding.InstallID, RepositoryID: binding.RepoID, ProductionBranch: productionBranch,
		ActionsOwned: actionsOwned, CIGate: gate, Branch: branch, Commit: commit}, nil
}

func observe(ctx context.Context, store Store, app string, target state.GitHubPushReleaseTarget, pin string, actionsOnly bool, deliveries []state.GitHubPushDelivery) (api.GitHubPushRelease, *api.Problem) {
	out := api.GitHubPushRelease{App: app, AppID: target.AppID, Repository: target.Repository, CommitSHA: target.Commit, Branch: target.Branch}
	if actionsOnly {
		describeDelivery(&out, deliveries)
		return out, nil
	}
	ids := make([]string, 0, len(deliveries))
	type identity struct{ build, deliveryStatus string }
	identities := make(map[string]identity, len(deliveries))
	for _, delivery := range deliveries {
		id, build := apidsource.GitHubDeliveryIDs(delivery.ID, target.AppID)
		if pin == "" || pin == id {
			ids = append(ids, id)
			identities[id] = identity{build: build, deliveryStatus: delivery.Status}
		}
	}
	var matches []state.GitHubPushDeployment
	if len(ids) != 0 {
		deployments, err := store.GitHubPushDeployments(ctx, target, ids)
		if err != nil {
			return api.GitHubPushRelease{}, api.ErrCapacity("could not read deployments for this push")
		}
		for _, deployment := range deployments {
			if deployment.BuildID == identities[deployment.DeploymentID].build {
				matches = append(matches, deployment)
			}
		}
	}
	switch {
	case len(matches) > 1 || pin == "" && len(deliveries) > state.GitHubPushDeliveryLimit:
		out.Status, out.Terminal = "ambiguous", true
		out.Message = "More than one push can match this commit and branch. Select an exact deployment ID."
		for _, deployment := range matches {
			out.DeploymentIDs = append(out.DeploymentIDs, deployment.DeploymentID)
		}
		sort.Strings(out.DeploymentIDs)
	case len(matches) == 1:
		out.DeliveryStatus = identities[matches[0].DeploymentID].deliveryStatus
		describeDeployment(&out, matches[0])
	default:
		describeDelivery(&out, deliveries)
	}
	return out, nil
}

func describeDelivery(out *api.GitHubPushRelease, deliveries []state.GitHubPushDelivery) {
	for _, delivery := range deliveries {
		if !delivery.BranchRecorded {
			continue
		}
		out.DeliveryStatus, out.SkipReason = delivery.Status, delivery.SkipReason
		switch {
		case delivery.Status == "dead":
			out.Status, out.Terminal, out.Message = "delivery_failed", true, "GitHub delivered the push, but processing failed. Check the app's GitHub activity."
		case delivery.Status != "succeeded":
			out.Status, out.Message = "processing_delivery", "Gregale received the GitHub push and is processing it."
		case delivery.SkipReason == "actions_trigger":
			out.Status, out.Terminal, out.Message = "awaiting_actions", true, "GitHub Actions owns this deploy. Check the workflow run for this commit."
		case delivery.SkipReason != "":
			out.Status, out.Terminal, out.Message = "skipped", true, api.GitHubSkipReasonDescription(delivery.SkipReason)
			if out.Message == "" {
				out.Message = "Gregale recorded a skip for this GitHub push."
			}
		default:
			out.Status, out.Terminal, out.Message = "no_deployment", true, "Gregale processed the push without enqueuing a production deployment for this app."
		}
		return
	}
	out.Status, out.Message = "waiting_for_delivery", "Waiting for a GitHub push delivery for this commit and branch."
}

func describeDeployment(out *api.GitHubPushRelease, deployment state.GitHubPushDeployment) {
	out.DeploymentID, out.BuildID = deployment.DeploymentID, deployment.BuildID
	out.DeploymentStatus, out.BuildStatus = string(deployment.Status), string(deployment.BuildStatus)
	receipt, err := apihostingreceipt.Decode(deployment.HostingReceipt)
	smoke := receipt.Smoke
	if err == nil && receipt.AppID == out.AppID && receipt.DeploymentID == out.DeploymentID &&
		smoke.DeploymentID == out.DeploymentID && smoke.Status == apihostingreceipt.SmokeVerified &&
		smoke.Authentication == apihostingreceipt.AuthenticationPlatformChallenge &&
		(smoke.Verification == apihostingreceipt.VerificationHTTPHealth || smoke.Verification == "") &&
		smoke.StatusCode >= 200 && smoke.StatusCode < 300 && api.ValidDeploymentResponseCheckPath(smoke.Path) &&
		!strings.Contains(smoke.Path, "?") {
		out.HTTPCheck = &api.GitHubPushReleaseCheck{DeploymentID: out.DeploymentID, Path: smoke.Path, HTTPStatus: smoke.StatusCode}
	}
	switch {
	case deployment.Status.IsTerminal():
		out.Status, out.Terminal, out.Message = string(deployment.Status), true, "The deployment "+string(deployment.Status)+"."
	case deployment.Status == state.DeployLive && !api.DeploymentReadinessComplete(deployment.StageState):
		out.Status, out.Terminal, out.Message = "checking", false, "The exact deployment is finishing its readiness checks."
	case deployment.Status == state.DeployLive:
		out.Status, out.Terminal, out.Message = "live", true, "The exact deployment is ready. There is no recorded exact HTTP check."
		if out.HTTPCheck != nil {
			out.Status, out.Message = "verified", "The platform recorded a successful HTTP response from the exact deployment."
		}
	case deployment.BuildStatus == state.BuildFailed || deployment.BuildStatus == state.BuildCancelled:
		out.Status, out.Terminal, out.Message = string(deployment.BuildStatus), true, "The exact deployment's build "+string(deployment.BuildStatus)+"."
	case deployment.BuildStatus == state.BuildQueued:
		out.Status, out.Message = "queued", "The build for this GitHub push is queued."
	default:
		out.Status, out.Message = string(deployment.Status), "Gregale is preparing the release for this GitHub push."
	}
}
