package apidserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/flags"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) analyticsReleaseReviewScope(w http.ResponseWriter, r *http.Request, acct state.Account) (insightsScope, state.SavedInsightStore, state.AnalyticsReleaseReviewStore, bool) {
	sc, saved, ok := s.savedInsightScope(w, r, acct)
	if !ok {
		return sc, nil, nil, false
	}
	store, ok := s.store.(state.AnalyticsReleaseReviewStore)
	if !ok {
		api.WriteProblem(w, api.ErrInternal("release reviews unavailable"))
	}
	return sc, saved, store, ok
}

func (s *server) listAnalyticsReleaseReviews(w http.ResponseWriter, r *http.Request, acct state.Account) {
	sc, _, store, ok := s.analyticsReleaseReviewScope(w, r, acct)
	if !ok {
		return
	}
	pending, _ := middleware.MFAPendingFrom(r)
	items, err := store.ListFunnelReleaseReviews(r.Context(), sc.env.ID, !pending)
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, api.AnalyticsReleaseReviewList{Reviews: items})
}

func (s *server) getAnalyticsReleaseReview(w http.ResponseWriter, r *http.Request, acct state.Account) {
	sc, _, store, ok := s.analyticsReleaseReviewScope(w, r, acct)
	if !ok {
		return
	}
	review, ok := readAnalyticsReleaseReview(w, r, sc.env.ID, store)
	if !ok {
		return
	}
	send := func(w http.ResponseWriter, _ *http.Request, _ state.Account) {
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, review)
	}
	if review.Kind == api.AnalyticsReviewFunnelReleaseComparison {
		s.requireMFA(send)(w, r, acct)
		return
	}
	send(w, r, acct)
}

func readAnalyticsReleaseReview(w http.ResponseWriter, r *http.Request, environment string, store state.AnalyticsReleaseReviewStore) (api.AnalyticsReleaseReview, bool) {
	id, err := uuid.Parse(r.PathValue("review"))
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("review must be a UUID"))
		return api.AnalyticsReleaseReview{}, false
	}
	review, err := store.GetFunnelReleaseReview(r.Context(), environment, id.String())
	if errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Release review not found", "no release review has that ID in this environment"))
		return api.AnalyticsReleaseReview{}, false
	}
	if err != nil {
		writeInsightsError(w, err)
		return api.AnalyticsReleaseReview{}, false
	}
	return review, true
}

func (s *server) createAnalyticsReleaseReview(w http.ResponseWriter, r *http.Request, acct state.Account) {
	sc, saved, store, ok := s.analyticsReleaseReviewScope(w, r, acct)
	if !ok || !analyticsPlanAllows(w, acct) {
		return
	}
	var req api.AnalyticsReleaseReviewRequest
	if !decodeJSONLimit(w, r, &req, 4<<10) {
		return
	}
	if req.ConfigVersion < 1 || !flags.ValidKey(req.Flag) || !flags.ValidKey(req.ReportKey) {
		api.WriteProblem(w, api.ErrValidation("flag, config_version and report_key must identify a published flag and saved report"))
		return
	}
	kind := req.Kind
	if kind == "" {
		kind = api.SavedInsightKindFunnel
	}
	if kind != api.SavedInsightKindFunnel && kind != api.SavedInsightKindRetention {
		api.WriteProblem(w, api.ErrValidation("kind must be funnel or retention"))
		return
	}
	scope, config, ok := s.featureFlagScope(w, r, acct)
	if !ok {
		return
	}
	// Fix the end before reading the current publication. A concurrent
	// publication cannot contribute later request telemetry to this review.
	now := time.Now().UTC().Truncate(time.Microsecond)
	ctx, cancel := context.WithTimeout(r.Context(), api.AnalyticsQueryTimeout)
	defer cancel()
	version, err := config.GetFeatureFlags(ctx, scope, 0)
	if err != nil {
		writeFeatureFlagError(w, err)
		return
	}
	if req.ConfigVersion > version.Version || (kind == api.SavedInsightKindFunnel && req.ConfigVersion != version.Version) {
		writeFeatureFlagError(w, state.ErrConflict)
		return
	}
	entryUntil := now
	if req.ConfigVersion < version.Version {
		// Versions are consecutive. A later publication closes enrollment,
		// but accounts can still return after it.
		next, err := config.GetFeatureFlags(ctx, scope, req.ConfigVersion+1)
		if err != nil {
			writeFeatureFlagError(w, err)
			return
		}
		if next.CreatedAt.Before(entryUntil) {
			entryUntil = next.CreatedAt
		}
		version, err = config.GetFeatureFlags(ctx, scope, req.ConfigVersion)
		if err != nil {
			writeFeatureFlagError(w, err)
			return
		}
	}
	if !slices.ContainsFunc(version.Flags, func(f flags.Flag) bool { return f.Key == req.Flag }) {
		api.WriteProblem(w, api.ErrValidation("the selected flag is absent from the published configuration"))
		return
	}
	report, err := saved.GetSavedInsight(ctx, sc.env.ID, req.ReportKey)
	if err != nil {
		writeSavedInsightError(w, err)
		return
	}
	if report.Kind != kind {
		api.WriteProblem(w, api.ErrValidation("the selected report does not match the review kind"))
		return
	}
	definition := insights.SavedRequest(report)
	requestedFrom := entryUntil.AddDate(0, 0, -definition.RangeDays)
	from := requestedFrom
	if version.CreatedAt.After(from) {
		from = version.CreatedAt
	}
	review := api.AnalyticsReleaseReview{
		AnalyticsReleaseReviewSummary: api.AnalyticsReleaseReviewSummary{
			ID: uuid.NewString(), Flag: req.Flag, ConfigVersion: version.Version, ReportName: report.Name, CreatedAt: now,
			Kind: req.Kind,
		},
		ReportKey: report.Key, RequestedFrom: requestedFrom,
	}
	if kind == api.SavedInsightKindRetention {
		err = s.captureRetentionReleaseEvidence(ctx, sc, definition, from, entryUntil, &review)
	} else {
		err = captureFunnelReleaseEvidence(ctx, sc, definition, from, &review)
	}
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	if err := store.SaveFunnelReleaseReview(ctx, sc.env.ID, review); err != nil {
		writeInsightsError(w, err)
		return
	}
	s.audit.Emit(r.Context(), "insights."+kind+"_release_review_created", &acct.ID, map[string]any{
		"environment_id": sc.env.ID, "release_review": review.ID, "flag": review.Flag,
		"config_version": review.ConfigVersion, "insight": report.Key,
	})
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, review)
}

func captureFunnelReleaseEvidence(ctx context.Context, sc insightsScope, definition api.SavedInsightRequest, from time.Time, review *api.AnalyticsReleaseReview) error {
	plan := api.Plan(sc.acct.Plan)
	retainedDays := min(plan.DebugTelemetryRetentionDays(), plan.AnalyticsRetentionDays())
	window, err := insights.ResolveRange(&from, &review.CreatedAt, review.CreatedAt, retainedDays, definition.RangeDays)
	if err != nil {
		return err
	}
	query := *definition.Funnel
	query.By = "flag:" + review.Flag
	query.From, query.Until = &window.From, &window.Until
	funnel, err := insights.Funnel(ctx, sc.store, insights.FunnelQuery{EnvironmentID: sc.env.ID, Request: query, Range: window})
	if err != nil {
		return err
	}
	// The gateway stamps collapsed telemetry with the start of its minute, so
	// the publication's own minute counts too; the configuration version keeps
	// requests from before it out.
	telemetry := window
	telemetry.From = telemetry.From.Truncate(time.Minute)
	requests, err := insights.Requests(ctx, sc.store, insights.RequestsQuery{
		AccountID: sc.acct.ID, ProjectID: sc.project.ID, EnvironmentSlug: sc.env.Slug,
		Flag: review.Flag, ConfigVersion: review.ConfigVersion, Range: telemetry,
	})
	if err != nil {
		return err
	}
	requests.From = window.From
	review.Query, review.Funnel, review.Requests = &query, &funnel, &requests
	return nil
}

func (s *server) captureRetentionReleaseEvidence(ctx context.Context, sc insightsScope, definition api.SavedInsightRequest, from, until time.Time, review *api.AnalyticsReleaseReview) error {
	query := *definition.Retention
	if query.Unit != "" && query.Unit != "customer" {
		return fmt.Errorf("%w: retention release reviews require a saved account retention report", insights.ErrInvalid)
	}
	query.Unit, query.Period, query.Periods = "customer", "week", 1
	query.By = "flag:" + review.Flag
	if hotStart := api.AnalyticsHotStart(review.CreatedAt); s.analyticsColdTier() && hotStart.After(from) {
		from = hotStart
	}
	query.From, query.Until = &from, &until
	window, err := s.insightRetentionRange(query, sc.acct, review.CreatedAt)
	if err != nil {
		return err
	}
	query.From, query.Until = &window.From, &window.Until
	result, err := insights.Retention(ctx, sc.store, insights.RetentionQuery{
		EnvironmentID: sc.env.ID, Request: query, Range: window, Now: review.CreatedAt, FlagAtEntry: true,
	})
	if err != nil {
		return err
	}
	review.Retention = &api.RetentionReleaseEvidence{Query: query, Result: result}
	return nil
}

func (s *server) postRetentionReleaseAccounts(w http.ResponseWriter, r *http.Request, acct state.Account) {
	sc, _, store, ok := s.analyticsReleaseReviewScope(w, r, acct)
	if !ok {
		return
	}
	review, ok := readAnalyticsReleaseReview(w, r, sc.env.ID, store)
	if !ok {
		return
	}
	var req api.RetentionReleaseAccountsRequest
	if !decodeJSONLimit(w, r, &req, 4<<10) {
		return
	}
	if review.Retention == nil || !slices.ContainsFunc(review.Retention.Result.Breakdowns, func(row api.InsightRetentionRow) bool {
		return row.Value == req.Breakdown && len(row.Eligible) > 0
	}) {
		api.WriteProblem(w, api.ErrValidation("select a variant with eligible accounts in this retention review"))
		return
	}
	query := review.Retention.Query
	window, err := s.insightRetentionRange(query, sc.acct, time.Now())
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	if !window.From.Equal(review.Retention.Result.From) {
		api.WriteProblem(w, api.ErrValidation("the review's cohort window is no longer fully retained"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.AnalyticsQueryTimeout)
	defer cancel()
	page, err := insights.RetentionAccountsForQuery(ctx, sc.store, insights.RetentionAccountsRequest{
		Period: 1, Breakdown: &req.Breakdown, Outcome: req.Outcome, After: req.After,
	}, insights.RetentionQuery{
		EnvironmentID: sc.env.ID, Request: query, Range: window, Now: review.CreatedAt, FlagAtEntry: true,
	})
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	s.writeRetentionAccounts(w, ctx, sc.acct.ID, page)
}
