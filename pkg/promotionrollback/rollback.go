// Package promotionrollback follows an exact checked rollback from a promotion receipt.
package promotionrollback

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/productionregression"
)

type Selection struct {
	App, AppID          string
	PromotionAttemptID  string
	RestoreLastPassing  bool
	IncidentID          string
	ComparisonID        string
	Path                string
	TargetID, CurrentID string
	Reason              string
}

func Resolve(ctx context.Context, client *api.Client, slug, attempt, reason string) (Selection, error) {
	if !api.ValidDeploymentAttemptID(attempt) {
		return Selection{}, errors.New("pass the 32-character promotion attempt ID")
	}
	if reason == "" {
		reason = "Restore the predecessor recorded by promotion " + attempt
	}
	if err := validateReason(reason); err != nil {
		return Selection{}, err
	}
	app, err := client.GetApp(ctx, slug)
	if err != nil {
		return Selection{}, err
	}
	if !app.SupportsProductionServingVerification() || app.Manifest.EffectiveExecutionMode() != api.ExecutionModeRequest {
		return Selection{}, errors.New("promotion receipt rollback requires a public HTTP request app")
	}
	receipt, err := client.GetDeploymentPromotionReceipt(ctx, slug, attempt)
	if err != nil {
		return Selection{}, err
	}
	target, targetErr := uuid.Parse(receipt.ExpectedServingDeploymentID)
	current, currentErr := uuid.Parse(receipt.DeploymentID)
	if receipt.AttemptID != attempt || receipt.AppID != app.ID || receipt.Scope != api.DefaultEnvScope ||
		receipt.EnvironmentID != "" || receipt.AcceptedAt.IsZero() ||
		targetErr != nil || currentErr != nil || target == uuid.Nil || current == uuid.Nil || target == current {
		return Selection{}, errors.New("promotion receipt does not identify a restorable predecessor of this app")
	}
	return Selection{App: slug, AppID: app.ID, PromotionAttemptID: attempt, Path: receipt.RollbackVerificationPath(),
		TargetID: target.String(), CurrentID: current.String(), Reason: reason}, nil
}

// ResolveComparison pins the failed repair, its accepted predecessor and the
// original GET. An accepted operation carries the reason needed to resume it.
func ResolveComparison(ctx context.Context, client *api.Client, slug, comparison, reason string) (Selection, error) {
	if !api.ValidProductionReplayComparisonID(comparison) {
		return Selection{}, errors.New("pass the comparison UUID from Gregale")
	}
	draft, err := client.GetProductionReplayDraft(ctx, slug, comparison)
	if err != nil {
		return Selection{}, err
	}
	release := draft.Production
	if draft.ComparisonID != comparison || release == nil || release.Target.FromComparison != comparison ||
		release.Status != string(api.PromotionServingFailed) || release.RollbackTargetDeploymentID == "" ||
		!api.ValidPreviewReviewPath(release.Path) {
		return Selection{}, errors.New("the comparison must record an attributed production GET failure and an exact predecessor")
	}
	if reason == "" {
		reason = api.ComparisonRollbackReason(comparison)
		if release.Rollback != nil {
			reason = release.Rollback.Reason
		}
	}
	s, err := Resolve(ctx, client, slug, release.PromotionAttemptID, reason)
	if err != nil {
		return Selection{}, err
	}
	if s.TargetID != release.RollbackTargetDeploymentID || s.CurrentID != release.DeploymentID {
		return Selection{}, errors.New("the comparison rollback pair changed")
	}
	s.ComparisonID, s.Path = comparison, release.Path
	return s, nil
}

func ResolveLastPassing(ctx context.Context, client *api.Client, slug, attempt, target, reason string) (Selection, error) {
	id, err := uuid.Parse(target)
	if err != nil || id == uuid.Nil {
		return Selection{}, errors.New("pass the exact last passing deployment ID")
	}
	if reason == "" {
		reason = "Restore the last passing release before promotion " + attempt
	}
	s, err := Resolve(ctx, client, slug, attempt, reason)
	if err != nil {
		return Selection{}, err
	}
	if s.Path == "" || s.CurrentID == id.String() {
		return Selection{}, errors.New("the promotion must record a failed GET and the rollback target must differ from the serving release")
	}
	s.TargetID, s.RestoreLastPassing = id.String(), true
	return s, nil
}

// ReviewLastPassing requires the exact suggested target to still be supported
// by the retained promotion history. Existing accepted operations can resume
// from their own receipts even after this history expires.
func (s Selection) ReviewLastPassing(ctx context.Context, client *api.Client) (*productionregression.Observation, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	receipt, err := client.GetDeploymentPromotionReceipt(ctx, s.App, s.PromotionAttemptID)
	if err != nil {
		return nil, err
	}
	proof, err := receipt.PromotionFailure(s.AppID, s.PromotionAttemptID)
	if err != nil {
		return nil, err
	}
	result := productionregression.Find(ctx, client, s.App, receipt, proof)
	target := result.RollbackTarget()
	if target == nil || target.DeploymentID != s.TargetID || !proof.MatchesExpectedDeployment(s.CurrentID) || result.CheckPath != s.Path {
		return nil, &api.APIError{Problem: *api.NewProblem(http.StatusConflict, api.CodeReleaseReviewChanged,
			"Last passing rollback unavailable", "The retained checks must confirm the selected target. Run release diagnosis again.")}
	}
	return target, nil
}

func ResolveIncident(ctx context.Context, client *api.Client, slug, incidentID, reason string) (Selection, error) {
	if _, ok := api.RegressionIncidentKey(incidentID); !ok {
		return Selection{}, errors.New("pass a production regression incident ID from Gregale")
	}
	if reason == "" {
		reason = "Restore the baseline of " + incidentID
	}
	if err := validateReason(reason); err != nil {
		return Selection{}, err
	}
	detail, err := client.GetIncident(ctx, incidentID)
	if err != nil {
		return Selection{}, err
	}
	r := detail.Regression
	if r == nil || detail.Incident.ID != incidentID || detail.Incident.Source != api.IncidentSourceRegression ||
		!api.ValidAppSlug(detail.Incident.App) || (slug != "" && detail.Incident.App != slug) ||
		!r.MatchesRollbackPair(detail.Incident.DeploymentID, r.BaselineDeploymentID) {
		return Selection{}, errors.New("incident does not identify this app and an exact rollback pair")
	}
	path := r.RollbackPath()
	if path == "" {
		return Selection{}, errors.New("rollback from an incident requires a literal GET route")
	}
	app, err := client.GetApp(ctx, detail.Incident.App)
	if err != nil {
		return Selection{}, err
	}
	if app.ID != r.AppID || app.Slug != detail.Incident.App || !app.SupportsProductionServingVerification() ||
		app.Manifest.EffectiveExecutionMode() != api.ExecutionModeRequest {
		return Selection{}, errors.New("incident rollback requires the original public HTTP request app")
	}
	return Selection{App: app.Slug, AppID: app.ID, IncidentID: incidentID, Path: path,
		TargetID: r.BaselineDeploymentID, CurrentID: r.DeploymentID, Reason: reason}, nil
}

func validateReason(reason string) error {
	if len(reason) > api.BindingReleasePolicyReasonMaxBytes || !utf8.ValidString(reason) ||
		strings.IndexFunc(reason, unicode.IsControl) >= 0 {
		return errors.New("rollback reason must be one line of at most 256 bytes")
	}
	return nil
}

func (s Selection) Request() api.RollbackRequest {
	request := api.RollbackRequest{TargetDeploymentID: &s.TargetID, ExpectedCurrentDeploymentID: &s.CurrentID,
		Reason: s.Reason, RestoreLastPassing: s.RestoreLastPassing, ComparisonID: s.ComparisonID}
	if s.Path != "" {
		request.PromotionAttemptID = s.PromotionAttemptID
	}
	return request
}

// AttemptID lets a CLI invocation recover the same operation from another process.
func (s Selection) AttemptID() string {
	if s.ComparisonID != "" {
		return api.ComparisonRollbackAttemptID(s.AppID, s.ComparisonID, s.PromotionAttemptID)
	}
	if s.IncidentID != "" {
		return api.RegressionRollbackAttemptID(s.IncidentID, s.AppID, s.Request())
	}
	request := s.Request()
	// Keep the original operation ID so a legacy accepted rollback remains
	// discoverable after upgrading the CLI.
	request.PromotionAttemptID = ""
	hash := sha256.Sum256([]byte("gregale/rollback-from-promotion/v1/" + s.PromotionAttemptID + "/" + api.RollbackRequestHash(s.AppID, request)))
	return hex.EncodeToString(hash[:16])
}

func (s Selection) Review(ctx context.Context, client *api.Client) ([]api.BindingCheckFinding, error) {
	return client.PreflightCheckedRollback(ctx, s.App, s.CurrentID, s.TargetID, false)
}

// Read returns a zero operation only when the server confirms it has no receipt.
func (s Selection) Read(ctx context.Context, client *api.Client, attempt string) (api.RollbackOperation, error) {
	id, err := uuid.Parse(attempt)
	if err != nil {
		return api.RollbackOperation{}, errors.New("invalid rollback attempt")
	}
	op, err := client.GetRollbackOperation(ctx, s.App, id.String())
	var problem *api.APIError
	if errors.As(err, &problem) && problem.Problem.Status == http.StatusNotFound {
		return api.RollbackOperation{}, nil
	}
	if err != nil {
		return api.RollbackOperation{}, err
	}
	expected := s.Request()
	if op.PromotionAttemptID == "" && !s.RestoreLastPassing && s.ComparisonID == "" {
		expected.PromotionAttemptID = ""
	}
	if op.ID != id.String() || op.AppID != s.AppID || op.Scope != api.DefaultEnvScope || op.Service ||
		op.Trigger != "" || op.CreatedAt.IsZero() ||
		api.RollbackRequestHash(op.AppID, op.CheckedRequest()) != api.RollbackRequestHash(s.AppID, expected) ||
		op.PromotionAttemptID != "" && op.VerificationPath != s.Path {
		return api.RollbackOperation{}, errors.New("rollback receipt does not match the reviewed release pair")
	}
	return op, nil
}

// Submit uses the immutable attempt even if the HTTP acknowledgement is lost.
func (s Selection) Submit(ctx context.Context, client *api.Client, attempt string) (api.RollbackOperation, error) {
	write := api.ContextWithRollbackAttempt(ctx, attempt)
	prefix := "promotion-rollback-"
	if s.IncidentID != "" {
		prefix = "regression-rollback-"
	}
	write = api.ContextWithIdempotencyKey(write, prefix+attempt)
	write = api.WithAgentReason(write, s.Reason)
	_, writeErr := client.CheckedRollback(write, s.App, s.Request())
	op, err := s.Read(ctx, client, attempt)
	if err == nil && op.ID != "" {
		return op, nil
	}
	if writeErr != nil {
		return api.RollbackOperation{}, writeErr
	}
	if err != nil {
		return api.RollbackOperation{}, err
	}
	return api.RollbackOperation{}, errors.New("rollback acceptance is pending; resume the same request")
}

func (s Selection) Verify(ctx context.Context, client *api.Client, op api.RollbackOperation) (api.PromotionServingVerification, error) {
	if op.Status != "complete" || op.CompletedAt == nil || op.AuditID == "" {
		return api.PromotionServingVerification{}, errors.New("rollback has no committed routing receipt")
	}
	probe, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var proof api.PromotionServingVerification
	var err error
	if op.PromotionAttemptID != "" {
		if op.PromotionAttemptID != s.PromotionAttemptID || op.ComparisonID != s.ComparisonID || op.VerificationPath != s.Path || op.ServingVerification == nil {
			return proof, errors.New("rollback verification does not match the reviewed promotion and GET path")
		}
		proof = *op.ServingVerification
	} else if s.IncidentID == "" {
		proof, err = client.VerifyDeploymentPromotion(probe, s.App, s.PromotionAttemptID, api.PromotionServingVerificationRequest{Predecessor: true})
	} else {
		proof, err = client.VerifyRegressionRollback(probe, s.App, op.ID, s.IncidentID)
	}
	if err != nil {
		return proof, err
	}
	if !proof.MatchesExpectedDeployment(s.TargetID) || proof.CheckedAt.Before(*op.CompletedAt) ||
		((op.PromotionAttemptID != "" || s.IncidentID != "") && proof.Status == api.PromotionServingVerified && proof.ProductionVerificationPath() != s.Path) ||
		proof.Status == api.PromotionServingVerified && !proof.VerifiesExpectedDeployment() {
		return api.PromotionServingVerification{}, errors.New("production verification does not identify a response after this rollback")
	}
	return proof, nil
}
