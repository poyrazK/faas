package apidserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// Product analytics (ADR 20261117084505 §3, §4), under
// /v1/projects/{slug}/environments/{environment}/insights. Every route is a
// bounded read.

// insightsDefaultDays is a query's range when the request sets none.
const insightsDefaultDays = 7

type insightsScope struct {
	acct    state.Account
	project state.Project
	env     state.ProjectEnvironment
	store   state.AnalyticsStore
}

func (s *server) insightsScope(w http.ResponseWriter, r *http.Request, acct state.Account) (insightsScope, bool) {
	if p, ok := principalFrom(r); ok && p.Key != nil && p.Key.AppID != "" {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Account key required", "product analytics require an account-scoped credential"))
		return insightsScope{}, false
	}
	if !s.platformFlagFor(platformflags.ProductAnalytics, flagSubject(r, acct)) {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Product analytics unavailable", "product analytics are not enabled for this account").
			WithHint("An operator releases product analytics account by account. Your credentials are not the cause."))
		return insightsScope{}, false
	}
	store, ok := s.store.(state.AnalyticsStore)
	if !ok {
		api.WriteProblem(w, api.ErrInternal("product analytics unavailable"))
		return insightsScope{}, false
	}
	project, ok := s.loadProject(w, r, acct)
	if !ok {
		return insightsScope{}, false
	}
	env, err := s.store.ProjectEnvironmentBySlug(r.Context(), acct.ID, project.ID, r.PathValue("environment"))
	if err != nil {
		writeFeatureFlagLookupError(w, err, fmt.Sprintf("environment %q not found in project %s", r.PathValue("environment"), project.Slug))
		return insightsScope{}, false
	}
	return insightsScope{acct: acct, project: project, env: env, store: store}, true
}

func writeInsightsError(w http.ResponseWriter, err error) {
	if errors.Is(err, insights.ErrTrendCohortChanged) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "analytics_cohort_changed", "Cohort membership changed",
			"rerun the report and open the accounts again"))
		return
	}
	if errors.Is(err, insights.ErrInvalid) {
		api.WriteProblem(w, api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation, "Invalid analytics query",
			strings.TrimPrefix(err.Error(), insights.ErrInvalid.Error()+": ")))
		return
	}
	if errors.Is(err, insights.ErrArchived) {
		api.WriteProblem(w, api.NewProblem(http.StatusUnprocessableEntity, "analytics_range_archived", "Analytics range archived",
			strings.TrimPrefix(err.Error(), insights.ErrArchived.Error()+": ")))
		return
	}
	if errors.Is(err, context.DeadlineExceeded) {
		api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, "insights_query_timeout", "Analytics query timed out",
			"narrow the range, add property filters, or drop the breakdown"))
		return
	}
	api.WriteProblem(w, api.ErrInternal("product analytics unavailable"))
}

func queryTime(r *http.Request, name string) (*time.Time, error) {
	raw := r.URL.Query().Get(name)
	if raw == "" {
		return nil, nil
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return nil, fmt.Errorf("%w: %s is an RFC 3339 time", insights.ErrInvalid, name)
	}
	return &t, nil
}

// queryWhere parses repeated where=KEY:VALUE parameters.
func queryWhere(r *http.Request) (map[string]string, error) {
	out := map[string]string{}
	for _, raw := range r.URL.Query()["where"] {
		k, v, ok := strings.Cut(raw, ":")
		if !ok {
			return nil, fmt.Errorf("%w: where is KEY:VALUE", insights.ErrInvalid)
		}
		out[k] = v
	}
	return out, nil
}

func (s *server) getInsightEventCatalog(w http.ResponseWriter, r *http.Request, acct state.Account) {
	sc, ok := s.insightsScope(w, r, acct)
	if !ok || !analyticsPlanAllows(w, acct) {
		return
	}
	rng, err := insights.ResolveRange(nil, nil, time.Now(), api.Plan(acct.Plan).AnalyticsRetentionDays(), insightsDefaultDays)
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.AnalyticsQueryTimeout)
	defer cancel()
	events, err := sc.store.AnalyticsEventCatalog(ctx, sc.env.ID, rng.From, rng.Until)
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, api.InsightEventCatalog{From: rng.From, Until: rng.Until, Events: events})
}

func (s *server) getInsightEvents(w http.ResponseWriter, r *http.Request, acct state.Account) {
	sc, ok := s.insightsScope(w, r, acct)
	if !ok {
		return
	}
	from, err := queryTime(r, "from")
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	until, err := queryTime(r, "until")
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	where, err := queryWhere(r)
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	now := time.Now()
	rng, err := insights.ResolveRange(from, until, now, api.Plan(acct.Plan).AnalyticsRetentionDays(), insightsDefaultDays)
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.AnalyticsQueryTimeout)
	defer cancel()
	q := r.URL.Query()
	sq := insights.SeriesQuery{EnvironmentID: sc.env.ID, Event: q.Get("event"), Where: where,
		Interval: q.Get("interval"), Align: q.Get("align"), Unit: q.Get("unit"), By: q.Get("by"), Range: rng,
		IncludeProperties: q.Get("include_properties") == "true", Property: q.Get("property"), PropertyValues: q["property_value"],
		Cohort: q.Get("cohort")}
	if s.analyticsColdTier() {
		// Without an archive bucket every day is still raw.
		sq.Now = now
		sq.Archive, _ = s.store.(insights.Archive)
	}
	out, err := insights.Series(ctx, sc.store, sq)
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}

func (s *server) postInsightTrendComparison(w http.ResponseWriter, r *http.Request, acct state.Account) {
	sc, ok := s.insightsScope(w, r, acct)
	if !ok {
		return
	}
	var req api.InsightTrendComparisonRequest
	if !decodeJSONLimit(w, r, &req, 32<<10) {
		return
	}
	now := time.Now()
	rng, err := insights.ResolveRange(req.From, req.Until, now, api.Plan(acct.Plan).AnalyticsRetentionDays(), insightsDefaultDays)
	if err == nil && s.analyticsColdTier() {
		err = insights.RequireHot(rng, now, "a trend cohort comparison")
	}
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.AnalyticsQueryTimeout)
	defer cancel()
	out, err := insights.CompareEventTrendCohorts(ctx, sc.store, sc.env.ID, req, rng)
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}

func (s *server) postInsightTrendEventPair(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope, ok := s.insightsScope(w, r, acct)
	if !ok {
		return
	}
	var req api.InsightTrendEventPairRequest
	if !decodeJSONLimit(w, r, &req, 32<<10) {
		return
	}
	now := time.Now()
	rng, err := insights.ResolveRange(req.From, req.Until, now, api.Plan(acct.Plan).AnalyticsRetentionDays(), insightsDefaultDays)
	if err == nil && s.analyticsColdTier() {
		err = insights.RequireHot(rng, now, "a two-event trend")
	}
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.AnalyticsQueryTimeout)
	defer cancel()
	out, err := insights.CompareTrendEvents(ctx, scope.store, scope.env.ID, req, rng)
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}

func (s *server) postInsightTrendPeriods(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope, ok := s.insightsScope(w, r, acct)
	if !ok {
		return
	}
	var req api.InsightTrendPeriodRequest
	if !decodeJSONLimit(w, r, &req, 32<<10) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.AnalyticsQueryTimeout)
	defer cancel()
	out, err := insights.CompareTrendPeriods(ctx, scope.store, scope.env.ID, req, api.Plan(acct.Plan).AnalyticsRetentionDays(), time.Now())
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}

func (s *server) postInsightTrendReleaseComparison(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope, ok := s.insightsScope(w, r, acct)
	if !ok {
		return
	}
	var req api.InsightTrendReleaseRequest
	if !decodeJSONLimit(w, r, &req, 32<<10) {
		return
	}
	id, err := uuid.Parse(req.Activation)
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("activation must be a UUID"))
		return
	}
	history, ok := s.store.(state.ProjectReleaseActivationEventStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("project activation history is unavailable"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.AnalyticsQueryTimeout)
	defer cancel()
	activation, err := history.ProjectReleaseActivationByID(ctx, scope.acct.ID, scope.project.ID, scope.env.Slug, id.String())
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			writeInsightsError(w, err)
		} else {
			s.writeProjectReleaseReadError(w, err)
		}
		return
	}
	out, err := insights.CompareTrendRelease(ctx, scope.store, scope.env.ID, activation, req, api.Plan(scope.acct.Plan).AnalyticsRetentionDays(), time.Now())
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}

func (s *server) postInsightEventAccounts(w http.ResponseWriter, r *http.Request, acct state.Account) {
	sc, ok := s.insightsScope(w, r, acct)
	if !ok {
		return
	}
	var req api.InsightEventAccountsRequest
	if !decodeJSONLimit(w, r, &req, 32<<10) {
		return
	}
	now := time.Now()
	rng, err := insights.EventAccountsRange(req, now, api.Plan(acct.Plan).AnalyticsRetentionDays())
	if err == nil && s.analyticsColdTier() {
		err = insights.RequireHot(rng, now, "an event account drill-down")
	}
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.AnalyticsQueryTimeout)
	defer cancel()
	out, err := insights.EventAccounts(ctx, sc.store, sc.env.ID, req, rng)
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	for i := range out.Accounts {
		row := &out.Accounts[i]
		tenant, err := s.insightAccountTenant(ctx, sc.acct.ID, row.CustomerID)
		if err != nil {
			writeInsightsError(w, err)
			return
		}
		row.Name, row.ExternalRef = tenant.Name, tenant.ExternalRef
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}

func (s *server) insightFunnelRange(req api.InsightFunnelRequest, acct state.Account, now time.Time) (insights.Range, error) {
	rng, err := insights.ResolveRange(req.From, req.Until, now, api.Plan(acct.Plan).AnalyticsRetentionDays(), insightsDefaultDays)
	if err == nil && s.analyticsColdTier() {
		err = insights.RequireHot(rng, now, "a funnel")
	}
	return rng, err
}

func (s *server) postInsightFunnel(w http.ResponseWriter, r *http.Request, acct state.Account) {
	sc, ok := s.insightsScope(w, r, acct)
	if !ok {
		return
	}
	var req api.InsightFunnelRequest
	if !decodeJSONLimit(w, r, &req, 32<<10) {
		return
	}
	rng, err := s.insightFunnelRange(req, acct, time.Now())
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.AnalyticsQueryTimeout)
	defer cancel()
	out, err := insights.Funnel(ctx, sc.store, insights.FunnelQuery{EnvironmentID: sc.env.ID, Request: req, Range: rng})
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}

func (s *server) postInsightFunnelPeriods(w http.ResponseWriter, r *http.Request, acct state.Account) {
	sc, ok := s.insightsScope(w, r, acct)
	if !ok {
		return
	}
	var req api.InsightFunnelPeriodRequest
	if !decodeJSONLimit(w, r, &req, 32<<10) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.AnalyticsQueryTimeout)
	defer cancel()
	out, err := insights.CompareFunnelPeriods(ctx, sc.store, sc.env.ID, req, api.Plan(sc.acct.Plan).AnalyticsRetentionDays(), time.Now())
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}

func (s *server) postInsightFunnelAccounts(w http.ResponseWriter, r *http.Request, acct state.Account) {
	sc, ok := s.insightsScope(w, r, acct)
	if !ok {
		return
	}
	var req insights.FunnelAccountsRequest
	// Leave room for the cursor and up to 20 escaped segment values in a full-sized funnel query.
	if !decodeJSONLimit(w, r, &req, 65<<10) {
		return
	}
	now := time.Now()
	rng, err := s.insightFunnelRange(req.Funnel, acct, now)
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.AnalyticsQueryTimeout)
	defer cancel()
	page, err := insights.FunnelAccounts(ctx, sc.store, sc.env.ID, req, rng, now)
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	if err := s.nameFunnelAccounts(ctx, sc.acct.ID, page.Accounts); err != nil {
		writeInsightsError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, page)
}

func (s *server) postInsightFunnelDropOff(w http.ResponseWriter, r *http.Request, acct state.Account) {
	sc, ok := s.insightsScope(w, r, acct)
	if !ok {
		return
	}
	store, ok := sc.store.(insights.FunnelDropOffStore)
	if !ok {
		api.WriteProblem(w, api.ErrInternal("funnel drop-off paths unavailable"))
		return
	}
	var req insights.FunnelDropOffRequest
	if !decodeJSONLimit(w, r, &req, 33<<10) {
		return
	}
	rng, err := s.insightFunnelRange(req.Funnel, acct, time.Now())
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.AnalyticsQueryTimeout)
	defer cancel()
	result, err := insights.FunnelDropOff(ctx, store, sc.env.ID, req, rng)
	if err == nil && result.AccountPage != nil {
		err = s.nameFunnelAccounts(ctx, sc.acct.ID, result.AccountPage.Accounts)
	}
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, result)
}

func (s *server) nameFunnelAccounts(ctx context.Context, accountID string, accounts []insights.FunnelAccount) error {
	for i := range accounts {
		row := &accounts[i]
		tenant, err := s.insightAccountTenant(ctx, accountID, row.CustomerID)
		if err != nil {
			return err
		}
		row.Name, row.ExternalRef = tenant.Name, tenant.ExternalRef
	}
	return nil
}

func (s *server) insightAccountTenant(ctx context.Context, accountID, customerID string) (state.PlatformTenant, error) {
	tenants, ok := s.store.(state.PlatformTenantStore)
	if !ok {
		return state.PlatformTenant{}, nil
	}
	tenant, err := tenants.GetPlatformTenant(ctx, accountID, customerID)
	if errors.Is(err, state.ErrNotFound) {
		// Historical analytics can outlive a directory entry.
		return state.PlatformTenant{}, nil
	}
	return tenant, err
}

func (s *server) insightRetentionRange(req api.InsightRetentionRequest, acct state.Account, now time.Time) (insights.Range, error) {
	rng, err := insights.ResolveRange(req.From, req.Until, now, api.Plan(acct.Plan).AnalyticsRetentionDays(), 4*insightsDefaultDays)
	if err == nil && s.analyticsColdTier() {
		err = insights.RequireHot(rng, now, "a retention query")
	}
	return rng, err
}

func (s *server) postInsightRetention(w http.ResponseWriter, r *http.Request, acct state.Account) {
	sc, ok := s.insightsScope(w, r, acct)
	if !ok {
		return
	}
	var req api.InsightRetentionRequest
	if !decodeJSONLimit(w, r, &req, 32<<10) {
		return
	}
	now := time.Now()
	rng, err := s.insightRetentionRange(req, acct, now)
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.AnalyticsQueryTimeout)
	defer cancel()
	out, err := insights.Retention(ctx, sc.store, insights.RetentionQuery{EnvironmentID: sc.env.ID, Request: req, Range: rng, Now: now})
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}

func (s *server) postInsightRetentionComparison(w http.ResponseWriter, r *http.Request, acct state.Account) {
	sc, ok := s.insightsScope(w, r, acct)
	if !ok {
		return
	}
	var req api.InsightRetentionComparisonRequest
	if !decodeJSONLimit(w, r, &req, 33<<10) {
		return
	}
	now := time.Now()
	rng, err := s.insightRetentionRange(req.Retention, acct, now)
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.AnalyticsQueryTimeout)
	defer cancel()
	out, err := insights.CompareRetention(ctx, sc.store, insights.RetentionQuery{
		EnvironmentID: sc.env.ID, Request: req.Retention, Range: rng, Now: now,
	}, req.BaselineCohortID)
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}

func (s *server) postInsightRetentionAccounts(w http.ResponseWriter, r *http.Request, acct state.Account) {
	sc, ok := s.insightsScope(w, r, acct)
	if !ok {
		return
	}
	var req insights.RetentionAccountsRequest
	if !decodeJSONLimit(w, r, &req, 33<<10) {
		return
	}
	now := time.Now()
	rng, err := s.insightRetentionRange(req.Retention, acct, now)
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.AnalyticsQueryTimeout)
	defer cancel()
	page, err := insights.RetentionAccounts(ctx, sc.store, sc.env.ID, req, rng, now)
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	s.writeRetentionAccounts(w, ctx, sc.acct.ID, page)
}

func (s *server) writeRetentionAccounts(w http.ResponseWriter, ctx context.Context, accountID string, page insights.RetentionAccountsPage) {
	for i := range page.Accounts {
		row := &page.Accounts[i]
		tenant, err := s.insightAccountTenant(ctx, accountID, row.CustomerID)
		if err != nil {
			writeInsightsError(w, err)
			return
		}
		row.Name, row.ExternalRef = tenant.Name, tenant.ExternalRef
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, page)
}

func (s *server) getInsightRequests(w http.ResponseWriter, r *http.Request, acct state.Account) {
	sc, ok := s.insightsScope(w, r, acct)
	if !ok {
		return
	}
	from, err := queryTime(r, "from")
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	until, err := queryTime(r, "until")
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	// Request telemetry keeps its own, shorter retention.
	rng, err := insights.ResolveRange(from, until, time.Now(), api.Plan(acct.Plan).DebugTelemetryRetentionDays(), 1)
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.AnalyticsQueryTimeout)
	defer cancel()
	out, err := insights.Requests(ctx, sc.store, insights.RequestsQuery{AccountID: acct.ID, ProjectID: sc.project.ID,
		EnvironmentSlug: sc.env.Slug, Flag: r.URL.Query().Get("flag"), Range: rng})
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}
