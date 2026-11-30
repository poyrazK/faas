package api

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

const (
	CachePreparedPromotionTimeout  = RequestBudgetMax
	CachePreparationMaxAge         = 2 * time.Minute
	CachePreflightTimeout          = 20 * time.Second
	CachePreflightStartTimeout     = 28 * time.Second
	CachePreflightStartWorkTimeout = 24 * time.Second
	CachePreflightRouteTimeout     = 3 * time.Second
	CachePreflightMaxWireBytes     = 16 << 10
)

type DeploymentCachePreflight struct {
	DeploymentID  string                          `json:"deployment_id"`
	PlanVersion   string                          `json:"plan_version"`
	Host          string                          `json:"host"`
	PreparedUntil *time.Time                      `json:"prepared_until,omitempty"`
	CheckedAt     time.Time                       `json:"checked_at"`
	Routes        []DeploymentCachePreflightRoute `json:"routes"`
}

type DeploymentCachePreflightRoute struct {
	Path       string `json:"path"`
	Result     string `json:"result"`
	Reason     string `json:"reason,omitempty"`
	HTTPStatus int    `json:"http_status,omitempty"`
}

const (
	CachePreflightEligible       = "eligible"
	CachePreflightNeedsAttention = "needs_attention"
	CachePreflightWaiting        = "waiting"
)

type StartDeploymentCacheCandidateRequest struct {
	PlanVersion string `json:"plan_version"`
}

func ValidCachePreflightPlanVersion(version string) bool {
	_, err := time.Parse(time.RFC3339Nano, version)
	return len(version) <= len("2006-01-02T15:04:05.999999999Z07:00") && err == nil
}

const (
	CodeCachePreflightPlanChanged   = "cache_preflight_plan_changed"
	CodeCacheCandidateStartCapacity = "cache_candidate_start_capacity"
	CodeCacheCandidateStartTimeout  = "cache_candidate_start_timeout"
	CodeCacheCandidateStartFailed   = "cache_candidate_start_failed"
)

// CacheCandidateStartProblem maps private start failures to customer-facing messages.
func CacheCandidateStartProblem(code string) *Problem {
	switch code {
	case CodeCacheCandidateStartCapacity:
		return NewProblem(http.StatusServiceUnavailable, CodeCacheCandidateStartCapacity, "Candidate start delayed", "No capacity was available for this candidate. Try starting it again later.")
	case CodeCacheCandidateStartTimeout:
		return NewProblem(http.StatusGatewayTimeout, CodeCacheCandidateStartTimeout, "Candidate start timed out", "Gregale could not confirm that the candidate was ready in time. Select Check again to see whether it is ready.")
	case CodeCacheCandidateStartFailed:
		return NewProblem(http.StatusServiceUnavailable, CodeCacheCandidateStartFailed, "Candidate could not start", "Review the candidate’s deployment logs before trying again.")
	default:
		return nil
	}
}

// CheckDeploymentCache checks the app's saved cache routes on an already-running release candidate.
func (c *Client) CheckDeploymentCache(ctx context.Context, slug, deploymentID string) (DeploymentCachePreflight, error) {
	return c.CheckDeploymentCacheForPlan(ctx, slug, deploymentID, "")
}

// CheckDeploymentCacheForPlan checks the specific saved version after an explicit candidate start.
func (c *Client) CheckDeploymentCacheForPlan(ctx context.Context, slug, deploymentID, planVersion string) (DeploymentCachePreflight, error) {
	path := deploymentCachePreflightPath(slug, deploymentID)
	if planVersion != "" {
		path += "?plan_version=" + url.QueryEscape(planVersion)
	}
	var out DeploymentCachePreflight
	return out, c.do(ctx, http.MethodPost, path, nil, &out)
}

// StartDeploymentCacheCandidate starts the selected zero-traffic candidate when necessary
// and waits for a ready instance. Supply a stable idempotency key when retrying a request.
func (c *Client) StartDeploymentCacheCandidate(ctx context.Context, slug, deploymentID string, request StartDeploymentCacheCandidateRequest, idempotencyKey string) error {
	return c.doWithIdempotencyKey(ctx, http.MethodPost, deploymentCachePreflightPath(slug, deploymentID)+"/start", request, nil, idempotencyKey)
}

// PrepareDeploymentCache captures the saved routes for this running candidate.
func (c *Client) PrepareDeploymentCache(ctx context.Context, slug, deploymentID string, request StartDeploymentCacheCandidateRequest, idempotencyKey string) (DeploymentCachePreflight, error) {
	var out DeploymentCachePreflight
	return out, c.doWithIdempotencyKey(ctx, http.MethodPost, deploymentCachePreflightPath(slug, deploymentID)+"/prepare", request, &out, idempotencyKey)
}

// PreparedCachePromotionRequest combines the normal traffic checks with a
// requirement to publish freshly prepared responses for the saved plan.
type PreparedCachePromotionRequest struct {
	CacheAttemptID string `json:"cache_attempt_id,omitempty"`
	BindingPromotionRequest
	CachePlanVersion string `json:"cache_plan_version"`
}

func (c *Client) PromoteDeploymentWithPreparedCache(ctx context.Context, id string, request PreparedCachePromotionRequest) (BindingPromotionResponse, error) {
	var out BindingPromotionResponse
	err := c.do(ctx, http.MethodPost, "/v1/deployments/"+url.PathEscape(id)+"/promote-with-prepared-cache", request, &out)
	return out, err
}

// CacheStagingProgress shows readiness for one prepared promotion attempt.
type CacheStagingProgress struct {
	Prepared        bool `json:"prepared"`
	ReadyGateways   int  `json:"ready_gateways"`
	ServingGateways int  `json:"serving_gateways"`
}

func (p CacheStagingProgress) AllReady() bool {
	return p.Prepared && p.ServingGateways > 0 && p.ReadyGateways == p.ServingGateways
}

func (c *Client) GetDeploymentCacheStaging(ctx context.Context, slug, deploymentID, attemptID string) (CacheStagingProgress, error) {
	var out CacheStagingProgress
	path := deploymentCachePreflightPath(slug, deploymentID) + "/edge-readiness?attempt_id=" + url.QueryEscape(attemptID)
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}

func deploymentCachePreflightPath(slug, deploymentID string) string {
	return "/v1/apps/" + url.PathEscape(slug) + "/deployments/" + url.PathEscape(deploymentID) + "/cache-preflight"
}
