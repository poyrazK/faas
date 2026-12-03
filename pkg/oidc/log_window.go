package oidc

import (
	"context"
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

const logWindowGitHubIssuer = "https://token.actions.githubusercontent.com"

func (h Handler) logWindowTarget(ctx context.Context, accountID, issuer, subject string, req ExchangeRequest,
	policy *OIDCTrustPolicy, claims *Claims, createPolicy bool) (string, *api.Problem) {
	refuse := func(detail string) *api.Problem {
		return api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Log window not allowed from this workflow", detail)
	}
	if req.Provider != "github" || issuer != logWindowGitHubIssuer ||
		req.Audience != LogWindowAudience || len(claims.Aud) != 1 || claims.Aud[0] != LogWindowAudience {
		return "", refuse("use a GitHub assertion issued exclusively for the " + LogWindowAudience + " audience")
	}
	if createPolicy || policy.AuditLogin == autoPolicyLogin || !containsAudience(policy.Audience, LogWindowAudience) {
		return "", refuse("an explicitly configured trust policy must opt in to the log audience")
	}
	if !strings.HasPrefix(claims.Ref, "refs/heads/") ||
		!strings.HasSuffix(policy.RequiredClaims["workflow_ref"], "@"+claims.Ref) {
		return "", refuse("pin the signed workflow_ref to a workflow on the deploy branch in the trust policy")
	}
	switch claims.EventName {
	case "push", "workflow_dispatch", "schedule":
	default:
		return "", refuse("only push, manually triggered, or scheduled branch workflows can read log windows")
	}
	target, problem := h.repositoryTarget(ctx, accountID, issuer, subject, req.App, refuse)
	if problem != nil {
		return "", problem
	}
	if target.AppID == "" || !deployRefAllowed(claims.Ref, target.Branches) {
		return "", refuse("the app must belong to this repository and deploy from this branch")
	}
	return target.AppID, nil
}
