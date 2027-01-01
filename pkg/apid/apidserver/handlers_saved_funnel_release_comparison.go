package apidserver

import (
	"context"
	"net/http"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) savedFunnelRelease(w http.ResponseWriter, r *http.Request, acct state.Account) (funnelReleaseScope, bool) {
	scope, store, ok := s.savedInsightScope(w, r, acct)
	if !ok {
		return funnelReleaseScope{}, false
	}
	activationID, err := uuid.Parse(r.PathValue("activation"))
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("activation must be a UUID"))
		return funnelReleaseScope{}, false
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.AnalyticsQueryTimeout)
	defer cancel()
	reportID, saved, ok := savedFunnelForComparison(ctx, w, store, scope.env.ID, r.PathValue("key"))
	if !ok {
		return funnelReleaseScope{}, false
	}
	history, ok := s.store.(state.ProjectReleaseActivationEventStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("project activation history is unavailable"))
		return funnelReleaseScope{}, false
	}
	activation, err := history.ProjectReleaseActivationByID(ctx, scope.acct.ID, scope.project.ID, scope.env.Slug, activationID.String())
	if err != nil {
		s.writeProjectReleaseReadError(w, err)
		return funnelReleaseScope{}, false
	}
	funnel := *saved.Funnel
	return funnelReleaseScope{
		insightsScope: scope, reportID: reportID, activation: activation,
		report: insights.FunnelReleaseCaptureReport{Name: saved.Name, Query: funnel},
		query:  api.InsightFunnelPeriodRequest{Funnel: funnel, RangeDays: saved.RangeDays},
	}, true
}

// savedFunnelForComparison loads a saved funnel as a period comparison reads
// it: with a single cohort and no breakdown.
func savedFunnelForComparison(ctx context.Context, w http.ResponseWriter, store state.SavedInsightStore, environmentID, key string) (string, api.SavedInsightRequest, bool) {
	report, err := store.GetSavedInsight(ctx, environmentID, key)
	if err != nil {
		writeSavedInsightError(w, err)
		return "", api.SavedInsightRequest{}, false
	}
	saved := insights.SavedRequest(report)
	if saved.Funnel == nil {
		writeSavedInsightError(w, state.ErrNotFound)
		return "", api.SavedInsightRequest{}, false
	}
	funnel := *saved.Funnel
	funnel.By, funnel.ComparisonCohort = "", ""
	saved.Funnel = &funnel
	return report.ID, saved, true
}

func (s *server) getSavedFunnelReleaseComparison(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope, ok := s.savedFunnelRelease(w, r, acct)
	if !ok || !s.advancedAnalyticsAllows(w, scope.acct) {
		return
	}
	if property := r.URL.Query().Get("segment_property"); property != "" {
		if !insights.ValidPropertyKey(property) {
			api.WriteProblem(w, api.ErrValidation("segment_property must be a valid event property key"))
			return
		}
		scope.query.SegmentProperty = property
	}
	s.previewFunnelReleaseComparison(w, r, scope)
}

func (s *server) saveSavedFunnelReleaseComparison(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope, ok := s.savedFunnelRelease(w, r, acct)
	if ok {
		s.saveFunnelReleaseComparison(w, r, acct, scope)
	}
}
