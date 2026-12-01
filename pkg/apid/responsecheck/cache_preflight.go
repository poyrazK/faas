package responsecheck

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/deploymentcheck"
	"github.com/onebox-faas/faas/pkg/state"
)

// CheckCachePreflight delegates one bounded request to the private
// gateway. Only typed verdicts are returned to the dashboard.
func CheckCachePreflight(ctx context.Context, gatewayURL, slug, deployment string, target deploymentcheck.CachePreflightTarget) ([]api.DeploymentCachePreflightRoute, error) {
	evidence, err := readCachePreflight(ctx, gatewayURL, slug, deployment, "cache-preflight", target)
	return evidence.Routes, err
}

func PrepareCachePreflight(ctx context.Context, gatewayURL, slug, deployment string, target deploymentcheck.CachePreflightTarget) (deploymentcheck.CachePreflightEvidence, error) {
	return readCachePreflight(ctx, gatewayURL, slug, deployment, "cache-preflight/prepare", target)
}

func readCachePreflight(ctx context.Context, gatewayURL, slug, deployment, action string, target deploymentcheck.CachePreflightTarget) (deploymentcheck.CachePreflightEvidence, error) {
	res, err := postCachePreflight(ctx, gatewayURL, slug, deployment, action, target, api.CachePreflightTimeout)
	if err != nil {
		return deploymentcheck.CachePreflightEvidence{}, err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode == http.StatusConflict {
		var problem api.Problem
		data, err := io.ReadAll(io.LimitReader(res.Body, api.CachePreflightMaxWireBytes+1))
		if err == nil && len(data) <= api.CachePreflightMaxWireBytes && json.Unmarshal(data, &problem) == nil && problem.Code == api.CodeCachePreflightPlanChanged {
			return deploymentcheck.CachePreflightEvidence{}, deploymentcheck.ErrCachePreflightPlanChanged
		}
		return deploymentcheck.CachePreflightEvidence{}, state.ErrConflict
	}
	if res.StatusCode != http.StatusOK {
		return deploymentcheck.CachePreflightEvidence{}, errCachePreflightUnavailable
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, api.CachePreflightMaxWireBytes+1))
	var result deploymentcheck.CachePreflightEvidence
	if err != nil || len(data) > api.CachePreflightMaxWireBytes || json.Unmarshal(data, &result) != nil || !result.Matches(target, deployment) {
		return deploymentcheck.CachePreflightEvidence{}, errCachePreflightUnavailable
	}
	return result, nil
}

// StartCachePreflightCandidate delegates the explicit start to the same trusted listener.
func StartCachePreflightCandidate(ctx context.Context, gatewayURL, slug, deployment string, target deploymentcheck.CachePreflightTarget) error {
	_, err := StartCachePreflightCandidateWithOutcome(ctx, gatewayURL, slug, deployment, target)
	return err
}

func StartCachePreflightCandidateWithOutcome(ctx context.Context, gatewayURL, slug, deployment string, target deploymentcheck.CachePreflightTarget) (string, error) {
	res, err := postCachePreflight(ctx, gatewayURL, slug, deployment, "cache-preflight/start", target, api.CachePreflightStartTimeout)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return "", api.CacheCandidateStartProblem(api.CodeCacheCandidateStartTimeout)
		}
		return "", api.CacheCandidateStartProblem(api.CodeCacheCandidateStartFailed)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode == http.StatusNoContent {
		outcome := res.Header.Get(deploymentcheck.CacheCandidateStartHeader)
		if target.ScheduleID == "" || outcome == api.ScheduledCacheCandidateAlreadyRunning || outcome == api.ScheduledCacheCandidateStarted {
			return outcome, nil
		}
		return "", api.CacheCandidateStartProblem(api.CodeCacheCandidateStartFailed)
	}
	var private api.Problem
	data, err := io.ReadAll(io.LimitReader(res.Body, api.CachePreflightMaxWireBytes+1))
	if err == nil && len(data) <= api.CachePreflightMaxWireBytes && json.Unmarshal(data, &private) == nil {
		if res.StatusCode == http.StatusConflict && private.Code == api.CodeCachePreflightPlanChanged {
			return "", deploymentcheck.ErrCachePreflightPlanChanged
		}
		if problem := api.CacheCandidateStartProblem(private.Code); problem != nil && problem.Status == res.StatusCode {
			return "", problem
		}
	}
	if res.StatusCode == http.StatusConflict {
		return "", state.ErrConflict
	}
	return "", api.CacheCandidateStartProblem(api.CodeCacheCandidateStartFailed)
}

var errCachePreflightUnavailable = errors.New("candidate cache check unavailable")

func postCachePreflight(ctx context.Context, gatewayURL, slug, deployment, action string, target deploymentcheck.CachePreflightTarget, timeout time.Duration) (*http.Response, error) {
	if gatewayURL == "" {
		return nil, errCachePreflightUnavailable
	}
	endpoint, err := url.JoinPath(gatewayURL, "v1", "internal", "apps", slug, action)
	if err != nil {
		return nil, errCachePreflightUnavailable
	}
	body, err := json.Marshal(target)
	if err != nil {
		return nil, errCachePreflightUnavailable
	}
	query := url.Values{"deployment_id": {deployment}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+"?"+query.Encode(), bytes.NewReader(body))
	if err != nil {
		return nil, errCachePreflightUnavailable
	}
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return client.Do(req)
}
