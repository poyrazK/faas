package apidserver

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/state"
)

type funnelReleaseScope struct {
	insightsScope
	reportID   string
	report     insights.FunnelReleaseCaptureReport
	query      api.InsightFunnelPeriodRequest
	alert      *api.FunnelAlertSnapshot
	activation api.ProjectReleaseActivation
}

type savedFunnelReleasePreview struct {
	api.FunnelReleaseComparisonPreview
	Funnel api.InsightFunnelRequest `json:"funnel"`
}

func (sc funnelReleaseScope) captureScope() insights.FunnelReleaseCaptureScope {
	scope := insights.FunnelReleaseCaptureScope{
		EnvironmentID: sc.env.ID, ReportID: sc.reportID, ActivationID: sc.activation.ID,
	}
	if sc.alert != nil {
		scope.AlertID = sc.alert.ID
	}
	return scope
}

func (s *server) savedFunnelAlertRelease(w http.ResponseWriter, r *http.Request, acct state.Account) (funnelReleaseScope, bool) {
	scope, store, reportID := s.savedFunnelAlertScope(w, r, acct)
	if store == nil {
		return funnelReleaseScope{}, false
	}
	id, err := uuid.Parse(r.PathValue("activation"))
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("activation must be a UUID"))
		return funnelReleaseScope{}, false
	}
	alert, ok := readSavedFunnelAlert(w, r, store, reportID)
	if !ok {
		return funnelReleaseScope{}, false
	}
	var activations []api.ProjectReleaseActivation
	if alert.ReleaseTimeline != nil {
		activations = alert.ReleaseTimeline.Activations
	}
	activationID := id.String()
	index := slices.IndexFunc(activations, func(activation api.ProjectReleaseActivation) bool {
		return activation.ID == activationID
	})
	if index < 0 {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound,
			"Release activation not found", "select a release activation captured in this funnel alert"))
		return funnelReleaseScope{}, false
	}
	return funnelReleaseScope{
		insightsScope: scope, reportID: reportID, alert: &alert, activation: activations[index],
		report: insights.FunnelReleaseCaptureReport{Name: alert.ReportName, Query: alert.Funnel},
	}, true
}

func (s *server) getFunnelAlertReleaseComparison(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope, ok := s.savedFunnelAlertRelease(w, r, acct)
	if ok {
		s.previewFunnelReleaseComparison(w, r, scope)
	}
}

func (s *server) previewFunnelReleaseComparison(w http.ResponseWriter, r *http.Request, scope funnelReleaseScope) {
	history, ok := s.store.(state.ProjectReleaseActivationEventStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("project activation history is unavailable"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.AnalyticsQueryTimeout)
	defer cancel()
	now := time.Now().UTC().Truncate(time.Microsecond)
	retentionDays := api.Plan(scope.acct.Plan).AnalyticsRetentionDays()
	var out api.InsightFunnelReleaseComparison
	var err error
	if scope.alert != nil {
		out, err = insights.CompareFunnelRelease(ctx, scope.store, scope.env.ID, scope.activation, *scope.alert, retentionDays, now)
	} else {
		out, err = insights.CompareSavedFunnelRelease(ctx, scope.store, scope.env.ID, scope.activation, scope.query, retentionDays, now)
		var pending *insights.FunnelReleaseNotReady
		if errors.As(err, &pending) {
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, http.StatusAccepted, api.FunnelReleaseComparisonPending{ReadyAt: pending.ReadyAt})
			return
		}
	}
	if scope.alert != nil && errors.Is(err, insights.ErrTrendCohortChanged) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "analytics_cohort_changed", "Saved cohort membership changed",
			"The cohort membership has changed since this alert was saved."))
		return
	}
	if err != nil {
		writeInsightsError(w, err)
		return
	}

	out.OverlappingRelease, err = insights.OverlappingFunnelRelease(ctx, history, scope.acct.ID, scope.project.ID, scope.env.Slug, out)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			writeInsightsError(w, err)
		} else {
			s.writeProjectReleaseReadError(w, err)
		}
		return
	}
	evidence := api.FunnelReleaseComparisonEvidence{InsightFunnelReleaseComparison: out, EvaluatedAt: now}
	capture := insights.FunnelReleaseCapture{FunnelReleaseComparisonEvidence: evidence}
	if scope.alert == nil {
		capture.Report = &scope.report
	}
	token, err := insights.SignFunnelReleaseCapture(s.sessions.BindingKey(), scope.captureScope(), capture)
	if err != nil {
		s.log.Warn("funnel release comparison could not be signed", "err", err)
	}
	w.Header().Set("Cache-Control", "no-store")
	preview := api.FunnelReleaseComparisonPreview{FunnelReleaseComparisonEvidence: evidence, SaveToken: token}
	if scope.alert == nil {
		writeJSON(w, http.StatusOK, savedFunnelReleasePreview{
			FunnelReleaseComparisonPreview: preview, Funnel: scope.report.Query,
		})
		return
	}
	writeJSON(w, http.StatusOK, preview)
}

func (s *server) saveFunnelAlertReleaseComparison(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope, ok := s.savedFunnelAlertRelease(w, r, acct)
	if ok {
		s.saveFunnelReleaseComparison(w, r, acct, scope)
	}
}

func (s *server) saveFunnelReleaseComparison(w http.ResponseWriter, r *http.Request, acct state.Account, scope funnelReleaseScope) {
	var req api.SaveFunnelReleaseComparisonRequest
	if !decodeJSONLimit(w, r, &req, 256<<10) {
		return
	}
	capture, ok := insights.VerifyFunnelReleaseCapture(s.sessions.BindingKey(), scope.captureScope(), req.SaveToken)
	if !ok || (scope.alert == nil && capture.Report == nil) {
		api.WriteProblem(w, api.ErrValidation("open the release comparison again to get a valid save token"))
		return
	}
	report := scope.report
	if capture.Report != nil {
		report = *capture.Report
	}
	evidence := capture.FunnelReleaseComparisonEvidence
	review := api.AnalyticsReleaseReview{
		AnalyticsReleaseReviewSummary: api.AnalyticsReleaseReviewSummary{
			ReportName: report.Name, Kind: api.AnalyticsReviewFunnelReleaseComparison, ReleaseID: scope.activation.ReleaseID,
		},
		ReportKey: r.PathValue("key"), RequestedFrom: evidence.Comparison.Previous.From,
		Query: &report.Query, ReleaseComparison: &evidence,
	}
	fields := map[string]any{"activation": scope.activation.ID}
	if scope.alert != nil {
		fields["funnel_alert"] = scope.alert.ID
	}
	s.storeFunnelComparison(w, r, acct, scope.env.ID, req.SaveToken, review, fields)
}

// storeFunnelComparison saves a signed comparison once: its ID comes from the
// capture, so a retry returns the original saved review.
func (s *server) storeFunnelComparison(w http.ResponseWriter, r *http.Request, acct state.Account, environmentID, token string, review api.AnalyticsReleaseReview, fields map[string]any) {
	store, ok := s.store.(state.AnalyticsReleaseReviewStore)
	if !ok {
		api.WriteProblem(w, api.ErrInternal("release reviews unavailable"))
		return
	}
	id := uuid.NewSHA1(uuid.NameSpaceOID, []byte(token)).String()
	review.ID, review.CreatedAt = id, time.Now().UTC().Truncate(time.Microsecond)
	ctx := r.Context()
	status := http.StatusCreated
	err := store.SaveFunnelReleaseReview(ctx, environmentID, review)
	if errors.Is(err, state.ErrConflict) {
		review, err = store.GetFunnelReleaseReview(ctx, environmentID, id)
		status = http.StatusOK
	}
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	if status == http.StatusCreated {
		fields["environment_id"], fields["release_review"] = environmentID, review.ID
		s.audit.Emit(ctx, "insights."+review.Kind+"_saved", &acct.ID, fields)
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, status, review)
}
