package apidserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/cursor"
	"github.com/onebox-faas/faas/pkg/debugger"
	"github.com/onebox-faas/faas/pkg/state"
)

const rolloutInvestigationTelemetryGrace = 30 * time.Second

func (s *server) runRolloutInvestigationWorker(ctx context.Context) {
	store, ok := s.store.(state.ComparisonRolloutInvestigationStore)
	if !ok {
		return
	}
	ticker := time.NewTicker(promotionCheckPoll)
	defer ticker.Stop()
	for ctx.Err() == nil {
		s.runRolloutInvestigationPass(ctx, store)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *server) runRolloutInvestigationPass(ctx context.Context, store state.ComparisonRolloutInvestigationStore) {
	claims, err := store.ClaimComparisonRolloutInvestigations(ctx, promotionCheckBatch)
	if err != nil {
		logCustomerFailure(s.log, "claim rollout investigations", err)
		return
	}
	for _, claim := range claims {
		if ctx.Err() != nil {
			return
		}
		checkCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		err := s.collectRolloutInvestigation(checkCtx, store, claim)
		cancel()
		if err != nil {
			logCustomerFailure(s.log, "collect rollout investigation", err)
		}
	}
}

func (s *server) collectRolloutInvestigation(ctx context.Context, store state.ComparisonRolloutInvestigationStore, claim state.ComparisonRolloutInvestigationClaim) error {
	status := api.ReleaseGitHubCheckFailed
	if claim.SavedPreview {
		status = api.ReleaseGitHubCheckAborted
	}
	rows, _, err := store.ListComparisonRolloutOutcomes(ctx, claim.AppID, status, claim.AttemptID, cursor.Key{}, 1)
	if err != nil {
		return err
	}
	evidence := api.RolloutInvestigationEvidence{Telemetry: &api.RolloutInvestigationTelemetry{Status: "unavailable"}}
	if len(rows) == 1 && rows[0].SavedPreview == claim.SavedPreview && rows[0].InvestigationFailure() != nil {
		row := rows[0]
		receipt, err := store.DeploymentPromotionReceipt(ctx, claim.AppID, claim.AttemptID)
		if err != nil && !errors.Is(err, state.ErrNotFound) {
			return err
		}
		if claim.SavedPreview && time.Now().Before(row.FinishedAt.Add(promotionCheckWindow+rolloutInvestigationTelemetryGrace)) {
			if saved := receipt.ServingVerification; saved == nil || saved.ComparisonCanary == nil ||
				saved.ComparisonCanary.Restoration == nil || saved.ComparisonCanary.Restoration.Status == api.PromotionServingPending {
				// Give the separately leased restoration check time to
				// settle before sending an immutable ready notification.
				return nil
			}
		}
		evidence.LastPassing = rolloutInvestigationPassing(row, receipt)
		evidence.Telemetry, err = s.rolloutInvestigationTelemetry(ctx, claim.AppID, row, row.InvestigationFailure())
		if err != nil {
			return err
		}
		// The actual request can arrive in the debugger after its receipt.
		if evidence.Telemetry.Status == "unavailable" && time.Since(claim.EnqueuedAt) < rolloutInvestigationTelemetryGrace {
			return nil
		}
	}
	_, err = store.CompleteComparisonRolloutInvestigation(ctx, claim, evidence)
	return err
}

func rolloutInvestigationPassing(row api.ProductionRolloutHistoryEntry, receipt api.DeploymentPromotionReceipt) *api.RolloutInvestigationPassing {
	if receipt.AppID == "" || receipt.AttemptID != row.PromotionAttemptID || receipt.Scope != api.DefaultEnvScope ||
		receipt.DeploymentID != row.DeploymentID || receipt.ExpectedServingDeploymentID != row.PredecessorDeploymentID ||
		receipt.ServingVerification == nil || receipt.ServingVerification.ComparisonCanary == nil {
		return nil
	}
	proof := receipt.ServingVerification.ComparisonCanary.Predecessor
	path := row.Path
	if row.SavedPreview {
		parsed, err := url.Parse(path)
		if err != nil {
			return nil
		}
		path = parsed.EscapedPath()
	}
	if proof == nil || proof.Status != api.PromotionServingVerified || !proof.VerifiesExpectedDeployment() ||
		!proof.MatchesExpectedDeployment(row.PredecessorDeploymentID) || proof.ProductionVerificationPath() != path ||
		proof.CheckedAt.Before(receipt.AcceptedAt) || proof.CheckedAt.After(row.FinishedAt) {
		return nil
	}
	return &api.RolloutInvestigationPassing{DeploymentID: row.PredecessorDeploymentID, CheckedAt: proof.CheckedAt, HTTPStatus: proof.HTTPStatus,
		DiffPath: fmt.Sprintf("/v1/deployments/%s/diff?against=%s", row.DeploymentID, row.PredecessorDeploymentID)}
}

func (s *server) rolloutInvestigationTelemetry(ctx context.Context, appID string, row api.ProductionRolloutHistoryEntry, proof *api.PromotionServingVerification) (*api.RolloutInvestigationTelemetry, error) {
	result := &api.RolloutInvestigationTelemetry{Status: "unavailable"}
	if !api.ValidPromotionServingRequestID(proof.RequestID) {
		result.Status = "not_captured"
		return result, nil
	}
	app, err := s.store.AppByID(ctx, appID)
	if err != nil {
		return result, err
	}
	account, err := state.AppResourceAccount(ctx, s.store, app)
	if err != nil {
		return result, err
	}
	limits := api.MustLimitsFor(account.Plan)
	if !limits.DebugTelemetryEnabled {
		result.Status = "not_retained"
		return result, nil
	}
	now := time.Now().UTC()
	retention := time.Duration(limits.DebugTelemetryRetentionDays) * 24 * time.Hour
	if !now.Before(proof.CheckedAt.Add(retention)) {
		result.Status = "expired"
		return result, nil
	}
	resolved, err := s.resolveDebugRequest(ctx, account.ID, appID, proof.RequestID, now.Add(-retention), now.Add(debugRequestJournalSkew), now)
	if err != nil {
		return nil, err
	}
	if !resolved.found {
		return result, nil
	}
	telemetry := resolved.row
	request := debugTelemetryGetRowToItem(telemetry)
	if row.SavedPreview {
		path, err := url.Parse(row.Path)
		matchesProbe := err == nil && proof.ProductionVerificationPath() == path.EscapedPath()
		if !matchesProbe {
			return result, nil
		}
		// The gateway binds the request ID to the exact probe path. It
		// retains the ordinary route label when the path exceeds that field.
		if escaped := path.EscapedPath(); len(escaped) <= api.RouteHealthMaxPathBytes &&
			strings.TrimPrefix(request.Route, http.MethodGet+" ") != escaped {
			return result, nil
		}
	}
	if request.DeploymentID != row.DeploymentID || request.Count != 1 || request.Status != proof.HTTPStatus ||
		request.Method != http.MethodGet ||
		s.attestedDebugRequestID(ctx, account.ID, appID, proof.RequestID, telemetry) != proof.RequestID {
		return result, nil
	}
	spans, _ := parseDebugEvidenceSpans(telemetry.SpansSummary)
	expires := telemetry.ReceivedAt.Time.UTC().Add(retention)
	if resolved.journaled && !resolved.journal.ExpiresAt.IsZero() {
		expires = minTime(expires, resolved.journal.ExpiresAt.UTC())
	}
	result.Status, result.SpanCount, result.ExpiresAt = "available", len(spans), &expires
	if request.TraceID != nil && *request.TraceID != "" {
		since, until, ok := debugEvidenceLogWindow(request)
		if ok {
			logs, _, err := s.store.ListLogEvents(ctx, state.LogEventFilter{
				AccountID: account.ID, AppID: appID, DeploymentID: row.DeploymentID, Source: state.LogEventSourceRuntime,
				TraceID: *request.TraceID, Since: since, Until: until, Limit: debugger.EvidenceLogMaxLines,
			})
			if err != nil {
				return nil, err
			}
			result.LogCount = len(evidenceLogLines(logs))
		}
	}
	return result, nil
}

func projectRolloutInvestigationLinks(row *api.ProductionRolloutHistoryEntry, slug string, now time.Time) {
	investigation := row.Investigation
	proof := row.InvestigationFailure()
	if investigation == nil || investigation.Telemetry == nil || investigation.Telemetry.Status != "available" || proof == nil {
		return
	}
	telemetry := investigation.Telemetry
	if telemetry.ExpiresAt != nil && !now.Before(*telemetry.ExpiresAt) {
		investigation.Status = "partial"
		telemetry.Status, telemetry.LogCount, telemetry.SpanCount = "expired", 0, 0
		telemetry.EvidencePath, telemetry.DashboardPath = "", ""
		return
	}
	requestID := proof.RequestID
	if !api.ValidPromotionServingRequestID(requestID) {
		return
	}
	telemetry.EvidencePath = "/v1/apps/" + url.PathEscape(slug) + "/debug/requests/" + requestID + "/evidence"
	// The dashboard caps this lookback to the current plan's retention.
	query := url.Values{"request_id": {requestID}, "since": {"8760h"}}
	telemetry.DashboardPath = "/dashboard/apps/" + url.PathEscape(slug) + "/debug?" + query.Encode()
}
