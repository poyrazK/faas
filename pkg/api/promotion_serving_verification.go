package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	PromotionServingPending     = "pending"
	PromotionServingVerified    = "verified"
	PromotionServingFailed      = "failed"
	PromotionServingUnavailable = "unavailable"
	PromotionServingSuperseded  = "superseded"
)

type PromotionServingVerification struct {
	Status               string    `json:"status"`
	ExpectedDeploymentID string    `json:"expected_deployment_id"`
	ObservedDeploymentID string    `json:"observed_deployment_id,omitempty"`
	RequestID            string    `json:"request_id,omitempty"`
	URL                  string    `json:"url,omitempty"`
	HTTPStatus           int       `json:"http_status,omitempty"`
	CheckedAt            time.Time `json:"checked_at"`
}

type PromotionServingVerifications struct {
	StagedPreviewComparisonURL string                                  `json:"staged_preview_comparison_url,omitempty"`
	StagedPreviewCheckID       string                                  `json:"staged_preview_check_id,omitempty"`
	ComparisonAdvances         []ComparisonCanaryAdvanceReceipt        `json:"comparison_advances,omitempty"`
	Production                 *PromotionServingVerification           `json:"production,omitempty"`
	Predecessor                *PromotionServingVerification           `json:"predecessor,omitempty"`
	ComparisonAbort            *ComparisonCanaryAbortReceipt           `json:"comparison_abort,omitempty"`
	ComparisonCanary           *ComparisonCanaryVerification           `json:"comparison_canary,omitempty"`
	Repairs                    map[string]PromotionServingVerification `json:"repairs,omitempty"`
}

// ComparisonCanaryVerification retains the original GET results at 1% and
// the exact production response after an abort restores the predecessor.
type ComparisonCanaryVerification struct {
	Status      string                        `json:"status"`
	Candidate   *PromotionServingVerification `json:"candidate,omitempty"`
	Predecessor *PromotionServingVerification `json:"predecessor,omitempty"`
	Restoration *PromotionServingVerification `json:"restoration,omitempty"`
}

func (v PromotionServingVerification) MatchesExpectedDeployment(id string) bool {
	expected, expectedErr := uuid.Parse(v.ExpectedDeploymentID)
	observed, observedErr := uuid.Parse(id)
	return expectedErr == nil && observedErr == nil && expected != uuid.Nil && observed == expected
}

func (v PromotionServingVerification) VerifiesExpectedDeployment() bool {
	return v.HTTPStatus >= 200 && v.HTTPStatus < 300 && v.MatchesExpectedDeployment(v.ObservedDeploymentID)
}

type PromotionServingVerificationRequest struct {
	Predecessor bool                                `json:"predecessor,omitempty"`
	Repair      *ProductionRepairVerificationTarget `json:"repair,omitempty"`
}

// ProductionRepairVerificationTarget binds the check to the merge of an exact
// repair PR and derives its path from an earlier attributed production failure.
type ProductionRepairVerificationTarget struct {
	FromPromotion       string `json:"from_promotion,omitempty"`
	FromIncident        string `json:"from_incident,omitempty"`
	FromComparison      string `json:"from_comparison,omitempty"`
	Rollout             string `json:"rollout,omitempty"`
	PreviewDeploymentID string `json:"preview_deployment_id,omitempty"`
	PRNumber            int    `json:"pr_number"`
	FixCommitSHA        string `json:"fix_commit_sha"`
}

func (t ProductionRepairVerificationTarget) Valid() bool {
	return (t.Rollout == "" || t.Rollout == ReleaseAutomationBalanced && t.FromComparison != "") &&
		t.ProofKey() != "" && t.PRNumber > 0 && t.PRNumber <= math.MaxInt32 && ValidSourceConfigurationCommit(t.FixCommitSHA) &&
		(t.PreviewDeploymentID == "" && t.FromComparison == "" ||
			(t.FromComparison != "" || t.FromPromotion != "") && ValidDeploymentResponseCheckID(t.PreviewDeploymentID))
}

// ProofKey identifies the originating failure on the accepted promotion receipt.
func (t ProductionRepairVerificationTarget) ProofKey() string {
	if t.FromComparison != "" {
		if t.FromIncident == "" && t.FromPromotion == "" && ValidProductionReplayComparisonID(t.FromComparison) {
			return t.FromComparison
		}
		return ""
	}
	if t.FromIncident == "" && ValidDeploymentAttemptID(t.FromPromotion) {
		return t.FromPromotion
	}
	if _, ok := RegressionIncidentKey(t.FromIncident); ok && t.FromPromotion == "" {
		return strings.ToLower(t.FromIncident)
	}
	return ""
}

// QueuesVerification reports whether acceptance can schedule this repair check.
func (t ProductionRepairVerificationTarget) QueuesVerification() bool {
	return t.FromIncident != "" || t.FromComparison != "" || t.FromPromotion != "" && t.PreviewDeploymentID != ""
}

// ProductionVerificationPath accepts a canonical, app-relative GET path
// from a server-issued production serving observation.
func (v PromotionServingVerification) ProductionVerificationPath() string {
	u, err := url.Parse(v.URL)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" ||
		u.ForceQuery || !ValidPreviewReviewPath(u.EscapedPath()) {
		return ""
	}
	return u.EscapedPath()
}

func (a AppResponse) SupportsProductionServingVerification() bool {
	mode := a.Manifest.EffectiveExecutionMode()
	return a.PreviewOfSlug == "" && NormalizeAppVisibility(AppVisibility(a.Visibility)) == AppVisibilityPublic && a.AppProtocol != AppProtocolGRPC &&
		a.WorkloadClass != "worker" && a.WorkloadClass != "job" && mode != ExecutionModeWorker && mode != ExecutionModeJob
}

func NewDeploymentPromotionAttemptID() (string, error) {
	var raw [16]byte
	_, err := rand.Read(raw[:])
	return hex.EncodeToString(raw[:]), err
}

func (c *Client) VerifyDeploymentPromotion(ctx context.Context, slug, attemptID string, request PromotionServingVerificationRequest) (PromotionServingVerification, error) {
	var out PromotionServingVerification
	path := "/v1/apps/" + url.PathEscape(slug) + "/deployment-promotions/" + url.PathEscape(attemptID) + "/verify"
	err := c.doWithoutIdempotencyKey(ctx, http.MethodPost, path, request, &out)
	return out, err
}
