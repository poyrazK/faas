package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

const (
	CacheRefreshMaxRoutes         = 5
	CacheRefreshReleaseIDMaxBytes = 128
	CacheRefreshReleaseHeader     = "X-Content-Version"

	// CacheRefreshRecheckTimeout allows route validation, a gateway probe batch
	// and the ingress roster checks on both sides of the batch to finish.
	CacheRefreshRecheckTimeout = 60 * time.Second
)

// ValidCacheRefreshReleaseID uses visible ASCII and excludes the comma that
// HTTP intermediaries can use to fold more than one header field.
func ValidCacheRefreshReleaseID(id string) bool {
	if len(id) == 0 || len(id) > CacheRefreshReleaseIDMaxBytes {
		return false
	}
	for i := range len(id) {
		if id[i] < '!' || id[i] > '~' || id[i] == ',' {
			return false
		}
	}
	return true
}

type CacheRefreshRequest struct {
	UndoReceiptID     *string  `json:"undo_receipt_id,omitempty"`
	RetainPrevious    bool     `json:"retain_previous,omitempty"`
	ExpectedReleaseID string   `json:"expected_release_id,omitempty"`
	AdditionalRuleIDs []string `json:"additional_rule_ids,omitempty"`
	Host              string   `json:"host,omitempty"`
	AllowWake         bool     `json:"allow_wake,omitempty"`
}

// CacheCutoverActivity estimates eligible GET activity the gateways observed
// in the minute after the production cutover, using their sampled counters.
type CacheCutoverActivity struct {
	State        string `json:"state"`
	EligibleGETs int64  `json:"eligible_gets,omitempty"`
	FreshHits    int64  `json:"fresh_hits,omitempty"`
	AppWakes     int64  `json:"app_wakes,omitempty"`
}

type CacheRefreshReceipt struct {
	FirstMinute           *CacheCutoverActivity         `json:"first_minute,omitempty"`
	DeploymentID          string                        `json:"deployment_id,omitempty"`
	RuleID                string                        `json:"rule_id,omitempty"`
	Undo                  *CacheRefreshUndo             `json:"undo,omitempty"`
	RetryOfReceiptID      string                        `json:"retry_of_receipt_id,omitempty"`
	RetryAvailable        bool                          `json:"retry_available,omitempty"`
	RestoredFromReceiptID string                        `json:"restored_from_receipt_id,omitempty"`
	ExpectedReleaseID     string                        `json:"expected_release_id,omitempty"`
	ObservedReleaseID     string                        `json:"observed_release_id,omitempty"`
	ID                    string                        `json:"id"`
	Host                  string                        `json:"host"`
	Paths                 []string                      `json:"paths,omitempty"`
	FailedPath            string                        `json:"failed_path,omitempty"`
	Path                  string                        `json:"path"`
	State                 string                        `json:"state"`
	Reason                string                        `json:"reason,omitempty"`
	AllowWake             bool                          `json:"allow_wake"`
	WokeApp               bool                          `json:"woke_app"`
	CreatedAt             time.Time                     `json:"created_at"`
	PublishedAt           *time.Time                    `json:"published_at,omitempty"`
	PreparedAt            *time.Time                    `json:"prepared_at,omitempty"`
	CutoverAt             *time.Time                    `json:"cutover_at,omitempty"`
	ConfirmedAt           *time.Time                    `json:"confirmed_at,omitempty"`
	FreshUntil            *time.Time                    `json:"fresh_until,omitempty"`
	Revision              int64                         `json:"revision,omitempty"`
	GatewayProgress       *RuntimePolicyComponentStatus `json:"gateway_progress,omitempty"`
}

// CacheRefreshRecheckRequest selects one exact route from a confirmed receipt.
type CacheRefreshRecheckRequest struct {
	Path string `json:"path"`
}

// CacheRefreshRecheckResult compares the receipt's expected version with the
// cache metadata observed during this recheck.
type CacheRefreshRecheckResult struct {
	ReceiptID              string                         `json:"receipt_id"`
	Host                   string                         `json:"host"`
	Path                   string                         `json:"path"`
	ExpectedContentVersion string                         `json:"expected_content_version"`
	CheckedAt              time.Time                      `json:"checked_at"`
	Gateways               []CacheSavedCheckGatewayResult `json:"gateways"`
}

// CacheRefreshGroupRecheckResult is the observation of a grouped receipt.
type CacheRefreshGroupRecheckResult struct {
	ReceiptID              string                           `json:"receipt_id"`
	Host                   string                           `json:"host"`
	ExpectedContentVersion string                           `json:"expected_content_version"`
	CheckedAt              time.Time                        `json:"checked_at"`
	Routes                 []CacheRefreshRouteRecheckResult `json:"routes"`
}

// CacheRefreshRouteRecheckResult reports an individual route, including
// validation failures that leave other routes available to check.
type CacheRefreshRouteRecheckResult struct {
	Path      string                         `json:"path"`
	Gateways  []CacheSavedCheckGatewayResult `json:"gateways,omitempty"`
	Detail    string                         `json:"detail,omitempty"`
	Retryable bool                           `json:"retryable,omitempty"`
}

// CacheRefreshGatewayDiscoveryDetail identifies a gateway discovery failure
// in the grouped recheck's route detail.
const CacheRefreshGatewayDiscoveryDetail = "Gregale could not discover the serving gateways. Try again."

type CacheRefreshUndo struct {
	ReleaseID   string    `json:"release_id"`
	PublishedAt time.Time `json:"published_at"`
	ExpiresAt   time.Time `json:"expires_at"`
}

// CacheDeployPlan describes the optional group refreshed after a full
// production cutover. Disabling the plan removes the saved selection.
type CacheDeployPlan struct {
	Version                 string                             `json:"version,omitempty"`
	Enabled                 bool                               `json:"enabled"`
	Host                    string                             `json:"host,omitempty"`
	RuleIDs                 []string                           `json:"rule_ids,omitempty"`
	AllowWake               bool                               `json:"allow_wake,omitempty"`
	RetainPrevious          bool                               `json:"retain_previous,omitempty"`
	RefillAfterWake         bool                               `json:"refill_after_wake,omitempty"`
	NotificationChannelIDs  []string                           `json:"notification_channel_ids,omitempty"`
	CanaryPreparationPolicy string                             `json:"canary_preparation_policy,omitempty"`
	WakeRefillControls      map[string]CacheWakeRefillControl  `json:"wake_refill_controls,omitempty"`
	WakeRefillEvidence      map[string]CacheWakeRefillEvidence `json:"wake_refill_evidence,omitempty"`
	WakeRefillImpact        *CacheWakeRefillImpact             `json:"wake_refill_impact,omitempty"`
	WakeRefillEnabledAt     time.Time                          `json:"-"`
}

// CacheWakeRefillPause changes the after-wake setting for one saved rule.
type CacheWakeRefillPause struct {
	RuleID string `json:"rule_id"`
	Paused bool   `json:"paused"`
}

type CacheWakeRefillControl struct {
	Paused       bool       `json:"paused"`
	ChangedAt    time.Time  `json:"changed_at"`
	EnabledSince *time.Time `json:"enabled_since,omitempty"`
}

type CacheWakeRefillEvidence struct {
	Completed    int64 `json:"completed"`
	Used         int64 `json:"used"`
	SuggestPause bool  `json:"suggest_pause"`
}

type CacheWakeRefillImpact struct {
	State  string                 `json:"state"`
	Before *CacheWakeRefillWindow `json:"before,omitempty"`
	After  *CacheWakeRefillWindow `json:"after,omitempty"`
}

type CacheWakeRefillWindow struct {
	From            time.Time `json:"from"`
	Until           time.Time `json:"until"`
	EligibleGETs    int64     `json:"eligible_gets"`
	Wakes           int64     `json:"wakes"`
	ExtraOriginGETs int64     `json:"extra_origin_gets"`
}

// CacheRefreshImpact is the observed wake activity around a recorded change
// to a cache rule's refresh mode.
type CacheRefreshImpact struct {
	State  string                    `json:"state"`
	Change *CacheRefreshImpactChange `json:"change,omitempty"`
	Before *CacheRefreshImpactWindow `json:"before,omitempty"`
	After  *CacheRefreshImpactWindow `json:"after,omitempty"`
}

type CacheRefreshImpactChange struct {
	ChangedAt           time.Time `json:"changed_at"`
	BeforeOnlyWhenAwake bool      `json:"before_only_when_awake"`
	AfterOnlyWhenAwake  bool      `json:"after_only_when_awake"`
}

type CacheRefreshImpactWindow struct {
	From         time.Time `json:"from"`
	Until        time.Time `json:"until"`
	EligibleGETs int64     `json:"eligible_gets"`
	RefreshWakes int64     `json:"refresh_wakes"`
	RequestWakes int64     `json:"request_wakes"`
}

const (
	CanaryCachePolicyHold           = "hold"
	CanaryCachePolicyRegularRefresh = "regular_refresh"
	CodeCanaryCachePreparing        = "canary_cache_preparing"
	CodeCanaryCacheHeld             = "canary_cache_held"
	CodeCanaryCacheHoldChanged      = "canary_cache_hold_changed"
	CanaryCacheRecoveryRetry        = "retry"
	CanaryCacheRecoveryRefresh      = "regular_refresh"
)

// CanaryCacheRecovery selects an action for the exact failed preparation the caller saw.
type CanaryCacheRecovery struct {
	HoldID string `json:"hold_id"`
	Action string `json:"action"`
}

// CanaryCachePreparation describes cache preparation for the last canary promotion.
type CanaryCachePreparation struct {
	State          string     `json:"state"`
	Policy         string     `json:"policy"`
	Detail         string     `json:"detail,omitempty"`
	RequestedAt    time.Time  `json:"requested_at"`
	ChecksPassedAt *time.Time `json:"checks_passed_at,omitempty"`
	Prestaged      bool       `json:"prestaged,omitempty"`
	ReadyAt        *time.Time `json:"ready_at,omitempty"`
	CutoverAt      *time.Time `json:"cutover_at,omitempty"`
	FreshUntil     *time.Time `json:"fresh_until,omitempty"`
	HoldID         string     `json:"hold_id,omitempty"`
	HeldAt         *time.Time `json:"held_at,omitempty"`
	RecoveryAction string     `json:"recovery_action,omitempty"`
	RecoveryAt     *time.Time `json:"recovery_at,omitempty"`
	RecoveryActor  string     `json:"recovery_actor,omitempty"`
}

// CanaryCacheExpiryDetail explains the minimum freshness required at cutover.
func CanaryCacheExpiryDetail(expires, now time.Time) string {
	if !expires.After(now) {
		return fmt.Sprintf("The prepared responses expired at %s.", expires.UTC().Format(time.RFC3339))
	}
	return fmt.Sprintf("The prepared responses expire at %s. Cutover requires at least %d seconds of freshness.",
		expires.UTC().Format(time.RFC3339), int(CachePreparationMinRemaining.Seconds()))
}

// CreateCacheRefresh submits a cache publication or an undo. Supply a stable
// idempotency key to retry the same request across process restarts.
func (c *Client) CreateCacheRefresh(ctx context.Context, slug, id string, req CacheRefreshRequest, idempotencyKey string) (CacheRefreshReceipt, error) {
	var out CacheRefreshReceipt
	return out, c.doWithIdempotencyKey(ctx, http.MethodPost, cacheRefreshPath(slug, id), req, &out, idempotencyKey)
}

// GetCacheRefresh reads the specified receipt, or the latest receipt for
// the rule when receiptID is empty.
func (c *Client) GetCacheRefresh(ctx context.Context, slug, id, receiptID string) (CacheRefreshReceipt, error) {
	path := cacheRefreshPath(slug, id)
	if receiptID != "" {
		path += "?receipt_id=" + url.QueryEscape(receiptID)
	}
	var out CacheRefreshReceipt
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}

// RecheckCacheRefresh inspects cache metadata for one route on a confirmed receipt.
func (c *Client) RecheckCacheRefresh(ctx context.Context, slug, id, receiptID string, req CacheRefreshRecheckRequest) (CacheRefreshRecheckResult, error) {
	var out CacheRefreshRecheckResult
	path := cacheRefreshPath(slug, id) + "/" + url.PathEscape(receiptID) + "/recheck"
	return out, c.doCacheRefreshRecheck(ctx, path, req, &out)
}

// RecheckAllCacheRefreshRoutes inspects all routes on a confirmed grouped receipt.
func (c *Client) RecheckAllCacheRefreshRoutes(ctx context.Context, slug, id, receiptID string) (CacheRefreshGroupRecheckResult, error) {
	var out CacheRefreshGroupRecheckResult
	path := cacheRefreshPath(slug, id) + "/" + url.PathEscape(receiptID) + "/recheck-all"
	return out, c.doCacheRefreshRecheck(ctx, path, nil, &out)
}

type cacheRefreshRecheckKey struct{}

func (c *Client) doCacheRefreshRecheck(ctx context.Context, path string, in, out any) error {
	client := c.http
	if !c.requestTimeoutExplicit && client.Timeout == DefaultClientTimeout {
		ctx = context.WithValue(ctx, cacheRefreshRecheckKey{}, true)
		client = c.operationHTTP(CacheRefreshRecheckTimeout)
	}
	return c.doWithClientAndHeadersAndIdempotencyKeyPolicy(ctx, client, http.MethodPost, path, in, out, "", nil, false)
}

type CacheSavedCheckVersionConfirmation struct {
	CheckID                string  `json:"check_id"`
	ExpectedContentVersion *string `json:"expected_content_version"`
}

type CacheRefreshSaveCheckRequest struct {
	Path          string                              `json:"path"`
	ConfirmUpdate *CacheSavedCheckVersionConfirmation `json:"confirm_update,omitempty"`
}

type CacheRefreshSaveCheckResult struct {
	Check                CacheSavedCheck `json:"check"`
	ConfirmationRequired bool            `json:"confirmation_required"`
}

// SaveCacheRefreshCheck saves a route and expected version from a confirmed receipt.
func (c *Client) SaveCacheRefreshCheck(ctx context.Context, slug, id, receiptID string, req CacheRefreshSaveCheckRequest) (CacheRefreshSaveCheckResult, error) {
	var out CacheRefreshSaveCheckResult
	path := cacheRefreshPath(slug, id) + "/" + url.PathEscape(receiptID) + "/save-check"
	err := c.doWithoutIdempotencyKey(ctx, http.MethodPost, path, req, &out)
	return out, err
}

func cacheRefreshPath(slug, id string) string {
	return "/v1/apps/" + url.PathEscape(slug) + "/edge-rules/" + url.PathEscape(id) + "/cache-refresh"
}

// GetCacheDeployPlan reads the app's automatic cache refresh settings.
func (c *Client) GetCacheDeployPlan(ctx context.Context, slug string) (CacheDeployPlan, error) {
	var out CacheDeployPlan
	return out, c.do(ctx, http.MethodGet, "/v1/apps/"+url.PathEscape(slug)+"/cache-refresh-plan", nil, &out)
}

// SetCacheDeployPlan replaces the app's automatic cache refresh settings.
func (c *Client) SetCacheDeployPlan(ctx context.Context, slug string, plan CacheDeployPlan) (CacheDeployPlan, error) {
	var out CacheDeployPlan
	return out, c.do(ctx, http.MethodPut, "/v1/apps/"+url.PathEscape(slug)+"/cache-refresh-plan", plan, &out)
}

// SetCacheWakeRefillPause pauses or resumes after-wake refill for a planned route.
func (c *Client) SetCacheWakeRefillPause(ctx context.Context, slug string, change CacheWakeRefillPause) (CacheDeployPlan, error) {
	var out CacheDeployPlan
	return out, c.do(ctx, http.MethodPatch, "/v1/apps/"+url.PathEscape(slug)+"/cache-refresh-plan", change, &out)
}

// GetDeploymentCacheRefresh reads the latest publication or undo for a deployment.
func (c *Client) GetDeploymentCacheRefresh(ctx context.Context, slug, deployment string) (CacheRefreshReceipt, error) {
	return c.GetDeploymentCacheRefreshReceipt(ctx, slug, deployment, "")
}

// GetDeploymentCacheRefreshReceipt reads a particular automatic refresh attempt.
func (c *Client) GetDeploymentCacheRefreshReceipt(ctx context.Context, slug, deployment, receiptID string) (CacheRefreshReceipt, error) {
	var out CacheRefreshReceipt
	path := deploymentCacheRefreshPath(slug, deployment)
	if receiptID != "" {
		path += "?receipt_id=" + url.QueryEscape(receiptID)
	}
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}

type RetryDeploymentCacheRefreshRequest struct {
	ReceiptID string `json:"receipt_id"`
}

// RetryDeploymentCacheRefresh retries a failed production cache refresh.
func (c *Client) RetryDeploymentCacheRefresh(ctx context.Context, slug, deployment string, req RetryDeploymentCacheRefreshRequest, idempotencyKey string) (CacheRefreshReceipt, error) {
	var out CacheRefreshReceipt
	return out, c.doWithIdempotencyKey(ctx, http.MethodPost, deploymentCacheRefreshPath(slug, deployment), req, &out, idempotencyKey)
}

func deploymentCacheRefreshPath(slug, deployment string) string {
	return "/v1/apps/" + url.PathEscape(slug) + "/deployments/" + url.PathEscape(deployment) + "/cache-refresh"
}
