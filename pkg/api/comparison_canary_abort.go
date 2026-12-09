package api

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
)

// ComparisonCanaryStage pins an exact in-flight comparison and traffic stage.
type ComparisonCanaryStage struct {
	ComparisonID       string `json:"comparison_id"`
	PromotionAttemptID string `json:"promotion_attempt_id"`
	Step               int    `json:"step"`
	TrafficPercent     int    `json:"traffic_percent"`
}

type ComparisonCanaryAbortGuard = ComparisonCanaryStage

func (g ComparisonCanaryStage) Valid() bool {
	return ValidProductionReplayComparisonID(g.ComparisonID) && ValidDeploymentAttemptID(g.PromotionAttemptID) &&
		g.Step >= 0 && g.TrafficPercent > 0 && g.TrafficPercent < 100
}

func ValidComparisonCanaryAbortRequest(req RecoverRolloutRequest) bool {
	return req.Action == "abort" && req.ComparisonAbort != nil && req.ComparisonAbort.Valid() &&
		req.ExpectedReview == nil && req.ExpectedStep == nil &&
		ValidDeploymentResponseCheckID(req.DeploymentID) && ValidDeploymentResponseCheckID(req.ExpectedPredecessorDeploymentID) &&
		!ComparisonAbortSameDeployment(req.DeploymentID, req.ExpectedPredecessorDeploymentID) && validComparisonCanaryReason(req.Reason)
}

func validComparisonCanaryReason(reason string) bool {
	return reason != "" && utf8.ValidString(reason) && len(reason) <= AuditReasonMaxBytes &&
		strings.IndexFunc(reason, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) < 0
}

func ComparisonAbortSameDeployment(a, b string) bool {
	first, firstErr := uuid.Parse(a)
	second, secondErr := uuid.Parse(b)
	return firstErr == nil && secondErr == nil && first != uuid.Nil && first == second
}

func ComparisonCanaryAbortChanged() *Problem {
	return NewProblem(http.StatusConflict, CodeReleaseReviewChanged, "Comparison canary review changed",
		"The reviewed comparison canary or its traffic changed. Read the comparison status before reviewing a new abort.")
}

// ComparisonCanaryAbortReceipt records a committed traffic change. The
// restored predecessor's GET is retained separately in the rollout check.
type ComparisonCanaryAbortReceipt struct {
	ComparisonCanaryAbortGuard
	AppID                   string    `json:"app_id"`
	DeploymentID            string    `json:"deployment_id"`
	PredecessorDeploymentID string    `json:"predecessor_deployment_id"`
	Reason                  string    `json:"reason,omitempty"`
	AuditID                 string    `json:"audit_id"`
	CommittedAt             time.Time `json:"committed_at"`
	RestoredTrafficPercent  int       `json:"restored_traffic_percent"`
}

func (r ComparisonCanaryAbortReceipt) MatchesRequest(appID string, req RecoverRolloutRequest) bool {
	targetID, targetErr := uuid.Parse(req.DeploymentID)
	predecessorID, predecessorErr := uuid.Parse(req.ExpectedPredecessorDeploymentID)
	return ValidComparisonCanaryAbortRequest(req) && r.ComparisonCanaryAbortGuard == *req.ComparisonAbort &&
		r.AppID == appID && r.Reason == req.Reason && targetErr == nil && predecessorErr == nil &&
		r.DeploymentID == targetID.String() && r.PredecessorDeploymentID == predecessorID.String() &&
		r.RestoredTrafficPercent == 100 && r.AuditID != "" && !r.CommittedAt.IsZero()
}

func (c *Client) AbortComparisonCanary(ctx context.Context, slug string, req RecoverRolloutRequest) error {
	return c.do(ctx, http.MethodPost, "/v1/apps/"+url.PathEscape(slug)+"/rollouts/recover", req, nil)
}
