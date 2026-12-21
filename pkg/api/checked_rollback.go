package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// RollbackOperation describes durable intent and progress, never a reusable grant.
type RollbackOperation struct {
	Progressive              bool                          `json:"progressive,omitempty"`
	GuardRegressions         bool                          `json:"guard_regressions,omitempty"`
	TrafficWindowSeconds     int32                         `json:"traffic_window_seconds,omitempty"`
	Stages                   []RollbackStage               `json:"stages,omitempty"`
	Restoration              *RollbackRouting              `json:"restoration,omitempty"`
	Routing                  *RollbackRouting              `json:"routing,omitempty"`
	LiveTraffic              *RollbackLiveTraffic          `json:"live_traffic,omitempty"`
	UndoOnLiveTrafficFailure bool                          `json:"undo_on_live_traffic_failure,omitempty"`
	UndoOnLatencyFailure     bool                          `json:"undo_on_latency_failure,omitempty"`
	UndoOnHealthFailure      bool                          `json:"undo_on_health_failure,omitempty"`
	AutoUndoStatus           string                        `json:"auto_undo_status,omitempty"`
	AutoUndoCode             string                        `json:"auto_undo_code,omitempty"`
	AutoUndoNextCheckAt      *time.Time                    `json:"auto_undo_next_check_at,omitempty"`
	AutoUndoDeadline         *time.Time                    `json:"auto_undo_deadline,omitempty"`
	CutoverDeadline          *time.Time                    `json:"cutover_deadline,omitempty"`
	StoppedAt                *time.Time                    `json:"stopped_at,omitempty"`
	CancelledBy              string                        `json:"cancelled_by,omitempty"`
	UndoOf                   string                        `json:"undo_of,omitempty"`
	UndoOperationID          string                        `json:"undo_operation_id,omitempty"`
	UndoUntil                *time.Time                    `json:"undo_until,omitempty"`
	PreCutoverHealth         *RollbackPreCutoverHealth     `json:"pre_cutover_health,omitempty"`
	Verification             *DatabaseSwitchVerification   `json:"verification,omitempty"`
	VerificationPaths        []string                      `json:"verification_paths,omitempty"`
	ID                       string                        `json:"id"`
	AppID                    string                        `json:"app_id"`
	Scope                    string                        `json:"scope"`
	TargetDeploymentID       string                        `json:"target_deployment_id"`
	CurrentDeploymentID      string                        `json:"current_deployment_id"`
	Status                   string                        `json:"status"`
	Reason                   string                        `json:"reason,omitempty"`
	Code                     string                        `json:"code,omitempty"`
	Blockers                 []BindingCheckFinding         `json:"blockers,omitempty"`
	Service                  bool                          `json:"service"`
	CreatedAt                time.Time                     `json:"created_at"`
	UpdatedAt                time.Time                     `json:"updated_at"`
	CompletedAt              *time.Time                    `json:"completed_at,omitempty"`
	AuditID                  string                        `json:"audit_id,omitempty"`
	ProjectRollbackID        string                        `json:"project_rollback_id,omitempty"`
	PromotionAttemptID       string                        `json:"promotion_attempt_id,omitempty"`
	ComparisonID             string                        `json:"comparison_id,omitempty"`
	RestoreLastPassing       bool                          `json:"restore_last_passing,omitempty"`
	VerificationPath         string                        `json:"verification_path,omitempty"`
	ServingVerification      *PromotionServingVerification `json:"serving_verification,omitempty"`
	// Plain rollbacks (ADR-1446) also report what started them
	// (manual, auto_5xx, alert), the measured time from request to serving,
	// and a failure detail. Event-watch checked rollbacks also report their trigger.
	Trigger    string               `json:"trigger,omitempty"`
	RecoveryMS *int64               `json:"recovery_ms,omitempty"`
	Error      string               `json:"error,omitempty"`
	Cache      *RollbackCacheStatus `json:"cache,omitempty"`
}

// RollbackCacheStatus tracks background cache work for this production cutover.
type RollbackCacheStatus struct {
	Status          string `json:"status"`
	ReceiptID       string `json:"receipt_id,omitempty"`
	FirstFreshHitMS *int64 `json:"first_fresh_hit_ms,omitempty"`
	FirstHitState   string `json:"first_hit_state,omitempty"`
}

// CheckedRequest reconstructs the request bound to an exact checked rollback.
func (r RollbackOperation) CheckedRequest() RollbackRequest {
	req := RollbackRequest{TargetDeploymentID: &r.TargetDeploymentID, ExpectedCurrentDeploymentID: &r.CurrentDeploymentID,
		Reason: r.Reason, PromotionAttemptID: r.PromotionAttemptID, RestoreLastPassing: r.RestoreLastPassing, ComparisonID: r.ComparisonID}
	if r.CutoverDeadline != nil {
		seconds := int32(r.CutoverDeadline.Sub(r.CreatedAt) / time.Second)
		req.CutoverWithinSeconds = &seconds
	}
	if r.Verification != nil {
		req.Verify, req.HealthPolicy = true, &r.Verification.Policy
		req.VerifyBeforeCutover = r.PreCutoverHealth != nil
		req.UndoOnHealthFailure = r.UndoOnHealthFailure
		req.VerifyLiveTraffic = r.LiveTraffic != nil
		req.VerifyLatency = r.LiveTraffic != nil && r.LiveTraffic.VerifyLatency
		req.Progressive = r.Progressive
		req.GuardRegressions = r.GuardRegressions
		req.TrafficWindowSeconds = r.TrafficWindowSeconds
		req.UndoOnLiveTrafficFailure = r.UndoOnLiveTrafficFailure
		req.UndoOnLatencyFailure = r.UndoOnLatencyFailure
	}
	return req
}

// RollbackVerificationPath selects a GET from an attributed, retained failure.
func (r DeploymentPromotionReceipt) RollbackVerificationPath() string {
	if r.ServingVerification == nil || r.ServingVerification.Production == nil {
		return ""
	}
	return r.rollbackFailurePath(*r.ServingVerification.Production)
}

// ComparisonRollbackVerificationPath selects the original GET of an attributed
// failure for the comparison repair accepted by this promotion.
func (r DeploymentPromotionReceipt) ComparisonRollbackVerificationPath(comparison string) string {
	if r.ServingVerification == nil || !ValidProductionReplayComparisonID(comparison) {
		return ""
	}
	key := (ProductionRepairVerificationTarget{FromComparison: comparison}).ProofKey()
	path := r.rollbackFailurePath(r.ServingVerification.Repairs[key])
	if !ValidPreviewReviewPath(path) {
		return ""
	}
	return path
}

func (r DeploymentPromotionReceipt) rollbackFailurePath(proof PromotionServingVerification) string {
	if r.AcceptedAt.IsZero() || r.Scope != DefaultEnvScope || proof.Status != PromotionServingFailed || !proof.MatchesExpectedDeployment(r.DeploymentID) ||
		!proof.MatchesExpectedDeployment(proof.ObservedDeploymentID) || proof.CheckedAt.Before(r.AcceptedAt) ||
		proof.HTTPStatus < 300 || proof.HTTPStatus > 599 {
		return ""
	}
	path := proof.ProductionVerificationPath()
	if !ValidProbePath(path) {
		return ""
	}
	return path
}

func (c *Client) CheckedRollback(ctx context.Context, slug string, request RollbackRequest) (DeploymentResponse, error) {
	var out DeploymentResponse
	err := c.doWithClientAndHeadersAndIdempotencyKey(ctx, c.rollbackHTTP(), http.MethodPost, "/v1/apps/"+url.PathEscape(slug)+"/rollback", request, &out, "", rollbackAttemptHeaders(ctx))
	return out, err
}
func (c *Client) GetRollbackOperation(ctx context.Context, slug, id string) (RollbackOperation, error) {
	var out RollbackOperation
	err := c.doWithoutIdempotencyKey(ctx, http.MethodGet, "/v1/apps/"+url.PathEscape(slug)+"/rollbacks/"+url.PathEscape(id), nil, &out)
	return out, err
}

// PreflightCheckedRollback reads admission checks for an exact rollback pair.
func (c *Client) PreflightCheckedRollback(ctx context.Context, slug, current, target string, ack bool) ([]BindingCheckFinding, error) {
	query := url.Values{
		"expected_current_deployment_id": {current},
		"target_deployment_id":           {target},
		"acknowledge_releases":           {strconv.FormatBool(ack)},
	}
	var warnings []BindingCheckFinding
	if err := c.do(ctx, http.MethodGet, "/v1/apps/"+url.PathEscape(slug)+"/rollbacks/preflight?"+query.Encode(), nil, &warnings); err != nil {
		return nil, err
	}
	if warnings == nil {
		return nil, errors.New("server returned no rollback preflight result")
	}
	return warnings, nil
}
