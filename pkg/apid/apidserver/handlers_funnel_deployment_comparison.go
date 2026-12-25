package apidserver

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// Before-and-after funnels around an ordinary deploy (ADR-20261225220000).

type funnelDeploymentScope struct {
	insightsScope
	saved   state.SavedInsightStore
	changes state.DeploymentTrafficChangeStore
}

func (s *server) funnelDeploymentScope(w http.ResponseWriter, r *http.Request, acct state.Account) (funnelDeploymentScope, bool) {
	sc, saved, ok := s.savedInsightScope(w, r, acct)
	if !ok {
		return funnelDeploymentScope{}, false
	}
	if !s.platformFlagFor(platformflags.FunnelDeploymentComparison, flagSubject(r, acct)) {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Deploy comparisons unavailable",
			"comparing a funnel around a deploy is not enabled for this account").
			WithHint("An operator releases it account by account. Your credentials are not the cause."))
		return funnelDeploymentScope{}, false
	}
	changes, ok := s.store.(state.DeploymentTrafficChangeStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("deploy history is unavailable"))
		return funnelDeploymentScope{}, false
	}
	return funnelDeploymentScope{insightsScope: sc, saved: saved, changes: changes}, true
}

func (s *server) listDeploymentTrafficChanges(w http.ResponseWriter, r *http.Request, acct state.Account) {
	sc, ok := s.funnelDeploymentScope(w, r, acct)
	if !ok || !analyticsPlanAllows(w, sc.acct) {
		return
	}
	filter := state.DeploymentTrafficChangeFilter{
		App: r.URL.Query().Get("app"), DeploymentID: r.URL.Query().Get("deployment"), Limit: api.DeploymentTrafficChangesMax,
	}
	if filter.DeploymentID != "" {
		id, err := uuid.Parse(filter.DeploymentID)
		if err != nil {
			api.WriteProblem(w, api.ErrValidation("deployment must be a UUID"))
			return
		}
		filter.DeploymentID = id.String()
	}
	// An older deploy has no raw events left to compare.
	now := time.Now().UTC()
	filter.Since = now.AddDate(0, 0, -api.Plan(sc.acct.Plan).AnalyticsRetentionDays())
	if hot := api.AnalyticsHotStart(now); filter.Since.Before(hot) {
		filter.Since = hot
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.AnalyticsQueryTimeout)
	defer cancel()
	changes, err := sc.changes.ListDeploymentTrafficChanges(ctx, sc.acct.ID, sc.project.ID, sc.env.Slug, filter)
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, api.DeploymentTrafficChangeList{Changes: changes})
}

func deploymentChangeID(w http.ResponseWriter, r *http.Request) (string, bool) {
	id, err := uuid.Parse(r.PathValue("change"))
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("change must be a UUID from the deployment-changes list"))
		return "", false
	}
	return id.String(), true
}

func (s *server) getFunnelDeploymentComparison(w http.ResponseWriter, r *http.Request, acct state.Account) {
	sc, ok := s.funnelDeploymentScope(w, r, acct)
	if !ok || !analyticsPlanAllows(w, sc.acct) {
		return
	}
	changeID, ok := deploymentChangeID(w, r)
	if !ok {
		return
	}
	property := r.URL.Query().Get("segment_property")
	if property != "" && !insights.ValidPropertyKey(property) {
		api.WriteProblem(w, api.ErrValidation("segment_property must be a valid event property key"))
		return
	}
	releases, ok := s.store.(state.ProjectReleaseActivationEventStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("project activation history is unavailable"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.AnalyticsQueryTimeout)
	defer cancel()
	reportID, saved, ok := savedFunnelForComparison(ctx, w, sc.saved, sc.env.ID, r.PathValue("key"))
	if !ok {
		return
	}
	found, err := sc.changes.ListDeploymentTrafficChanges(ctx, sc.acct.ID, sc.project.ID, sc.env.Slug,
		state.DeploymentTrafficChangeFilter{ID: changeID, Limit: 1})
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	if len(found) == 0 {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Deploy not found",
			"no deploy in this environment has that ID; list them with GET insights/deployment-changes"))
		return
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	out, err := insights.CompareFunnelDeployment(ctx, sc.store, sc.env.ID, found[0],
		api.InsightFunnelPeriodRequest{Funnel: *saved.Funnel, RangeDays: saved.RangeDays, SegmentProperty: property},
		api.Plan(sc.acct.Plan).AnalyticsRetentionDays(), now)
	if pending := (*insights.FunnelReleaseNotReady)(nil); errors.As(err, &pending) {
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusAccepted, api.FunnelReleaseComparisonPending{ReadyAt: pending.ReadyAt})
		return
	}
	if err == nil {
		err = insights.AddFunnelDeploymentOverlaps(ctx, sc.changes, releases, sc.acct.ID, sc.project.ID, sc.env.Slug, &out)
	}
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	evidence := api.FunnelDeploymentComparisonEvidence{InsightFunnelDeploymentComparison: out, EvaluatedAt: now}
	token, err := insights.SignFunnelDeploymentCapture(s.sessions.BindingKey(), sc.env.ID, reportID, insights.FunnelDeploymentCapture{
		FunnelDeploymentComparisonEvidence: evidence,
		Report:                             insights.FunnelReleaseCaptureReport{Name: saved.Name, Query: *saved.Funnel},
	})
	if err != nil {
		s.log.Warn("funnel deployment comparison could not be signed", "err", err)
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, api.FunnelDeploymentComparisonPreview{
		FunnelDeploymentComparisonEvidence: evidence, Funnel: *saved.Funnel, SaveToken: token,
	})
}

func (s *server) saveFunnelDeploymentComparison(w http.ResponseWriter, r *http.Request, acct state.Account) {
	sc, ok := s.funnelDeploymentScope(w, r, acct)
	if !ok {
		return
	}
	changeID, ok := deploymentChangeID(w, r)
	if !ok {
		return
	}
	var req api.SaveFunnelReleaseComparisonRequest
	if !decodeJSONLimit(w, r, &req, 256<<10) {
		return
	}
	reportID, _, ok := savedFunnelForComparison(r.Context(), w, sc.saved, sc.env.ID, r.PathValue("key"))
	if !ok {
		return
	}
	capture, ok := insights.VerifyFunnelDeploymentCapture(s.sessions.BindingKey(), sc.env.ID, reportID, changeID, req.SaveToken)
	if !ok {
		api.WriteProblem(w, api.ErrValidation("open the deploy comparison again to get a valid save token"))
		return
	}
	evidence := capture.FunnelDeploymentComparisonEvidence
	s.storeFunnelComparison(w, r, acct, sc.env.ID, req.SaveToken, api.AnalyticsReleaseReview{
		AnalyticsReleaseReviewSummary: api.AnalyticsReleaseReviewSummary{
			ReportName: capture.Report.Name, Kind: api.AnalyticsReviewFunnelDeploymentComparison,
			App: evidence.Change.App, ChangeID: changeID,
		},
		ReportKey: r.PathValue("key"), RequestedFrom: evidence.Comparison.Previous.From,
		Query: &capture.Report.Query, DeploymentComparison: &evidence,
	}, map[string]any{"deployment_change": changeID})
}
