package oidc

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// DeployTargetLookup is the optional AccountLookup extension that resolves
// what a GitHub Actions identity may deploy (state.OIDCDeployTargetResolver).
type DeployTargetLookup interface {
	OIDCDeployTargetForSubject(ctx context.Context, accountID, issuerURL, subject, appSlug string) (state.OIDCDeployTarget, error)
}

type PreviewVerificationTargetLookup interface {
	OIDCPreviewVerificationTarget(ctx context.Context, accountID, issuerURL, subject, parentSlug, parentID string, pr int) (string, error)
}

func (h Handler) previewVerificationTarget(ctx context.Context, accountID, issuerURL, subject, app string, claims *Claims) (string, *api.Problem) {
	refuse := func(detail string) *api.Problem {
		return api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Preview verification unavailable for this workflow", detail)
	}
	number, prefix := strings.CutPrefix(claims.Ref, "refs/pull/")
	number, merge := strings.CutSuffix(number, "/merge")
	pr, err := strconv.Atoi(number)
	if claims.EventName != "pull_request" || !prefix || !merge || err != nil || pr <= 0 || strconv.Itoa(pr) != number {
		return "", refuse("preview-verify requires a GitHub pull_request workflow for the selected preview")
	}
	parent, problem := h.repositoryTarget(ctx, accountID, issuerURL, subject, app, refuse)
	if problem != nil {
		return "", problem
	}
	lookup, ok := h.deps.Lookups.(PreviewVerificationTargetLookup)
	if !ok {
		return "", api.ErrCapacity("preview verification targets cannot be resolved")
	}
	id, err := lookup.OIDCPreviewVerificationTarget(ctx, accountID, issuerURL, subject, strings.TrimSpace(app), parent.AppID, pr)
	if errors.Is(err, state.ErrNotFound) || err == nil && id == "" {
		return "", api.NewProblem(http.StatusNotFound, "preview_environment_not_found", "Preview environment not found", "wait for this pull request's recorded preview and retry the exchange")
	}
	if err != nil {
		return "", api.ErrCapacity("preview verification target lookup failed")
	}
	return id, nil
}

// releaseTagPrefix is the tag family the workflow `gregale github setup`
// writes deploys from (`push: tags: ["v*"]`).
const releaseTagPrefix = "refs/tags/v"

// deployTarget binds a deploy bearer minted under a trust policy Gregale
// created (ADR-20261101100000). Such a policy follows the account's
// repository binding to every workflow of the repository (ADR-360), so it
// must not hand out more than the GitHub App's push-to-deploy does: a pull
// request workflow, or a workflow on any other branch, ran code nobody merged.
// The bearer is issued only to a run on a branch Gregale deploys from (or a
// v* release tag), outside pull_request events, for one app bound to the
// token's repository, and it is bound to that app.
func (h Handler) deployTarget(ctx context.Context, accountID, issuerURL, subject, app string, claims *Claims) (string, *api.Problem) {
	refuse := func(detail string) *api.Problem {
		return api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Deploy not allowed from this workflow", detail)
	}
	switch claims.EventName {
	case "pull_request", "pull_request_target":
		return "", refuse("a pull request workflow cannot deploy: merge the change, or let its PR preview build it")
	}
	target, problem := h.repositoryTarget(ctx, accountID, issuerURL, subject, app, refuse)
	if problem != nil {
		return "", problem
	}
	if !deployRefAllowed(claims.Ref, target.Branches) {
		return "", refuse("this run is on " + claims.Ref + "; deploys come from the repository's deploy branches (" +
			strings.Join(target.Branches, ", ") + ") or v* release tags. Write the account's trust policy to allow another ref")
	}
	return target.AppID, nil
}

// boundRepositoryApp resolves the app a preview-read bearer is bound to: one
// bound to the token's repository (ADR-20261102203228).
func (h Handler) boundRepositoryApp(ctx context.Context, accountID, issuerURL, subject, app string) (string, *api.Problem) {
	refuse := func(detail string) *api.Problem {
		return api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Preview status not readable from this workflow", detail)
	}
	target, problem := h.repositoryTarget(ctx, accountID, issuerURL, subject, app, refuse)
	if problem != nil {
		return "", problem
	}
	return target.AppID, nil
}

// repositoryTarget resolves app among the apps bound to the token's
// repository.
func (h Handler) repositoryTarget(ctx context.Context, accountID, issuerURL, subject, app string, refuse func(string) *api.Problem) (state.OIDCDeployTarget, *api.Problem) {
	app = strings.TrimSpace(app)
	if app == "" {
		return state.OIDCDeployTarget{}, refuse("name the app (`app`): a token issued through the repository's GitHub connection acts on one app bound to that repository")
	}
	lookup, ok := h.deps.Lookups.(DeployTargetLookup)
	if !ok {
		return state.OIDCDeployTarget{}, api.ErrCapacity("deploy targets cannot be resolved")
	}
	target, err := lookup.OIDCDeployTargetForSubject(ctx, accountID, issuerURL, subject, app)
	if errors.Is(err, state.ErrNotFound) {
		return state.OIDCDeployTarget{}, refuse("the app " + app + " is not bound to this repository")
	}
	if err != nil {
		return state.OIDCDeployTarget{}, api.ErrCapacity("deploy target lookup failed")
	}
	return target, nil
}

func deployRefAllowed(ref string, branches []string) bool {
	if strings.HasPrefix(ref, releaseTagPrefix) {
		return true
	}
	for _, branch := range branches {
		if ref == "refs/heads/"+branch {
			return true
		}
	}
	return false
}

func grantsDeploy(scopes []string) bool {
	for _, scope := range scopes {
		if scope == api.ScopeDeployWrite {
			return true
		}
	}
	return false
}
