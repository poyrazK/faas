package oidc

import (
	"context"
	"maps"
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

const logWindowGitHubIssuer = "https://token.actions.githubusercontent.com"

// This reserved policy setting is never treated as a signed JWT claim.
// It opts a configured account into logs only, without altering the deploy
// audience, equivalent subjects, repository binding checks or deploy scopes.
const logWindowWorkflowSetting = "gregale_log_window_workflow_ref"

func logWindowRefusal(detail string) *api.Problem {
	return api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Log window not allowed from this workflow", detail)
}

func logWindowVerificationPolicy(policy *OIDCTrustPolicy, req ExchangeRequest, issuer string, createPolicy bool) (*OIDCTrustPolicy, *api.Problem) {
	if issuer != logWindowGitHubIssuer {
		if req.Capability == CapabilityLogWindowRead {
			return nil, logWindowRefusal("only GitHub Actions can request log windows")
		}
		return policy, nil
	}
	pin, configured := policy.RequiredClaims[logWindowWorkflowSetting]
	if req.Capability != CapabilityLogWindowRead && !configured {
		return policy, nil
	}
	profile := *policy
	profile.RequiredClaims = maps.Clone(policy.RequiredClaims)
	delete(profile.RequiredClaims, logWindowWorkflowSetting)
	if req.Capability != CapabilityLogWindowRead {
		return &profile, nil
	}
	if req.Provider != "github" || req.Audience != LogWindowAudience || createPolicy || strings.TrimSpace(pin) == "" {
		return nil, logWindowRefusal("configure a log-only workflow pin and request the " + LogWindowAudience + " audience")
	}
	if required := profile.RequiredClaims["workflow_ref"]; required != "" && required != pin {
		return nil, logWindowRefusal("the log workflow must also satisfy the existing trust policy")
	}
	profile.RequiredClaims["workflow_ref"] = pin
	profile.Audience = []string{LogWindowAudience}
	return &profile, nil
}

func (h Handler) logWindowTarget(ctx context.Context, accountID, issuer, subject string, req ExchangeRequest,
	profile *OIDCTrustPolicy, claims *Claims) (string, *api.Problem) {
	refuse := logWindowRefusal
	if len(claims.Aud) != 1 || claims.Aud[0] != LogWindowAudience {
		return "", refuse("use a GitHub assertion issued exclusively for the " + LogWindowAudience + " audience")
	}
	if !strings.HasPrefix(claims.Ref, "refs/heads/") ||
		!strings.HasSuffix(profile.RequiredClaims["workflow_ref"], "@"+claims.Ref) {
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
