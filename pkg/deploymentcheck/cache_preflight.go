package deploymentcheck

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

var ErrCachePreflightPlanChanged = errors.New("the saved refresh plan changed")

type CachePreflightTarget struct {
	CanaryStep    *int                  `json:"canary_step,omitempty"`
	ScheduleID    string                `json:"schedule_id,omitempty"`
	StageID       string                `json:"stage_id,omitempty"`
	AttemptID     string                `json:"attempt_id,omitempty"`
	PromotionOnly bool                  `json:"promotion_only,omitempty"`
	PlanVersion   string                `json:"plan_version,omitempty"`
	AppID         string                `json:"app_id"`
	Host          string                `json:"host"`
	Routes        []CachePreflightRoute `json:"routes"`
}

type CachePreflightRoute struct {
	RuleID string `json:"rule_id"`
	Path   string `json:"path"`
}

// CachePreflightEvidence is returned only on the private gateway listener.
type CachePreflightEvidence struct {
	AppID         string                              `json:"app_id"`
	DeploymentID  string                              `json:"deployment_id"`
	PreparedUntil *time.Time                          `json:"prepared_until,omitempty"`
	Routes        []api.DeploymentCachePreflightRoute `json:"routes"`
}

const CacheCandidateStartHeader = "X-Gregale-Cache-Candidate-Start"

func (t CachePreflightTarget) Valid() bool {
	host, err := url.Parse("https://" + t.Host)
	if err != nil || len(t.Host) > 253 || host.Hostname() == "" || host.Hostname() != t.Host ||
		host.Host != t.Host || host.Path != "" || host.RawQuery != "" || host.Fragment != "" || host.User != nil ||
		strings.ContainsAny(t.Host, "*?#") || !api.ValidDeploymentResponseCheckID(t.AppID) ||
		!t.validAttempt() ||
		len(t.Routes) < 1 || len(t.Routes) > api.CacheRefreshMaxRoutes ||
		t.PlanVersion != "" && !api.ValidCachePreflightPlanVersion(t.PlanVersion) {
		return false
	}
	paths := make(map[string]bool, len(t.Routes))
	for _, route := range t.Routes {
		if !api.ValidDeploymentResponseCheckID(route.RuleID) || paths[route.Path] || !api.ValidDeploymentResponseCheckPath(route.Path) ||
			len(route.Path) > api.CachePurgeGlobMaxBytes || strings.ContainsAny(route.Path, "*?[]#%") ||
			api.NormalizeEdgeRequestPath(route.Path) != route.Path {
			return false
		}
		paths[route.Path] = true
	}
	return true
}

func (t CachePreflightTarget) validAttempt() bool {
	if t.CanaryStep != nil {
		if *t.CanaryStep < 0 || t.ScheduleID != "" || t.PlanVersion == "" {
			return false
		}
		if !t.PromotionOnly {
			return t.StageID == "" && t.AttemptID == ""
		}
		return api.ValidDeploymentResponseCheckID(t.StageID) && api.ValidDeploymentResponseCheckID(t.AttemptID)
	}
	if t.ScheduleID != "" {
		if t.PlanVersion == "" || !api.ValidDeploymentResponseCheckID(t.ScheduleID) ||
			!api.ValidDeploymentResponseCheckID(t.AttemptID) {
			return false
		}
		if !t.PromotionOnly {
			return t.StageID == ""
		}
	}
	if t.StageID == "" && t.AttemptID == "" {
		return true
	}
	return t.PromotionOnly && api.ValidDeploymentResponseCheckID(t.StageID) && api.ValidDeploymentResponseCheckID(t.AttemptID)
}

func (e CachePreflightEvidence) Matches(target CachePreflightTarget, deployment string) bool {
	if e.AppID != target.AppID || e.DeploymentID != deployment || len(e.Routes) != len(target.Routes) {
		return false
	}
	for i, row := range e.Routes {
		if row.Path != target.Routes[i].Path || row.HTTPStatus != 0 && (row.HTTPStatus < 200 || row.HTTPStatus > 599) {
			return false
		}
		if e.PreparedUntil != nil && (e.PreparedUntil.IsZero() || row.Result != api.CachePreflightEligible) {
			return false
		}
		switch row.Result {
		case api.CachePreflightEligible:
			if row.HTTPStatus != 200 || row.Reason != "" {
				return false
			}
		case api.CachePreflightWaiting:
			if row.Reason != "candidate_not_running" || row.HTTPStatus != 0 {
				return false
			}
		case api.CachePreflightNeedsAttention:
			switch row.Reason {
			case "rule_changed", "response_unavailable", "unexpected_status", "response_too_large",
				"incomplete_response", "sets_cookie", "cache_control", "unsupported_vary", "invalid_cache_tags":
			default:
				return false
			}
		default:
			return false
		}
	}
	return true
}

// CacheCandidate selects a ready-for-promotion production deployment with zero assigned traffic.
func CacheCandidate(ctx context.Context, store Store, app state.App, deploymentID string) (state.Deployment, error) {
	return CacheCandidateForPreparation(ctx, store, app, deploymentID, nil)
}

// CacheCandidateForPreparation also admits an explicitly pinned last canary step.
func CacheCandidateForPreparation(ctx context.Context, store Store, app state.App, deploymentID string, canaryStep *int) (state.Deployment, error) {
	if canaryStep != nil {
		dep, err := ActiveCacheCanary(ctx, store, app, deploymentID, *canaryStep)
		if err == nil && dep.CanaryStep != dep.CanaryTotalSteps-2 {
			err = state.ErrConflict
		}
		return dep, err
	}
	dep, err := cacheCandidateDeployment(ctx, store, app, deploymentID)
	if err == nil && dep.TrafficPercent != 0 {
		err = state.ErrConflict
	}
	return dep, err
}

// ActiveCacheCanary pins a diagnostic to a running production canary stage.
func ActiveCacheCanary(ctx context.Context, store Store, app state.App, deploymentID string, step int) (state.Deployment, error) {
	dep, err := cacheCandidateDeployment(ctx, store, app, deploymentID)
	if err == nil && (step < 0 || dep.CanaryStep != step || dep.CanaryTotalSteps <= step+1 ||
		dep.TrafficPercent < 1 || dep.TrafficPercent >= 100 ||
		(dep.RolloutState != "pending" && dep.RolloutState != "rolling_out")) {
		err = state.ErrConflict
	}
	return dep, err
}

func cacheCandidateDeployment(ctx context.Context, store Store, app state.App, deploymentID string) (state.Deployment, error) {
	if app.Status == state.AppDeleted || app.Visibility == api.AppVisibilityInternal ||
		app.PreviewOfSlug != "" || !app.AcceptsRequestInvocations() {
		return state.Deployment{}, state.ErrNotFound
	}
	dep, err := store.DeploymentByID(ctx, deploymentID)
	if err != nil {
		return dep, err
	}
	if dep.AppID != app.ID || dep.DeletedAt != nil || !state.IsProductionRoutingScope(dep.Scope) {
		return dep, state.ErrNotFound
	}
	if dep.Status != state.DeployLive {
		return dep, state.ErrConflict
	}
	return dep, nil
}
