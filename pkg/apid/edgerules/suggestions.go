package edgerules

// ADR-20261020105000: suggested protections — recipes (ADR-986) recommended from the
// app's own request telemetry over the last week, or the plan's telemetry
// retention when shorter. Read-only.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// Bounds on the telemetry rows a suggestion pass reads.
const (
	recipeSuggestionUARows    = 32
	recipeSuggestionRouteRows = 100
)

// GetEdgeRuleSuggestions serves GET /v1/apps/{slug}/edge-rules/suggestions.
func (s *Service) GetEdgeRuleSuggestions(w http.ResponseWriter, r *http.Request, acct state.Account) {
	days := api.EdgeRuleRecipeSuggestionDays(acct.Plan)
	if days == 0 {
		api.WriteProblem(w, api.ErrPlanFeatureGated("analytics", acct.Plan))
		return
	}
	app, ok := s.Host.LoadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	out, err := s.RecipeSuggestions(r.Context(), acct, app, days)
	if err != nil {
		s.Host.Logger().Warn("edge-rule suggestions", "app_id", app.ID, "err", err)
		api.WriteProblem(w, api.ErrCapacity("could not read request telemetry for suggestions"))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// RecipeSuggestions ranks protection recipes for app from the last days of
// request telemetry and its current rules. A challenge alternative is
// offered only once challenge rules are released to acct
// (ADR-20261023113721). An app the public edge does not serve gets no recipes
// (ADR-20261020105000 amendment 3): service-to-service calls skip edge rules,
// so a rule could not match its traffic. Its host-pattern rules also apply to
// the account's public apps, so one is offered block once such an app's
// traffic has tripped it; without a detection nothing shows it was ever
// evaluated.
func (s *Service) RecipeSuggestions(ctx context.Context, acct state.Account, app state.App, days int) (api.EdgeRuleRecipeSuggestionsResponse, error) {
	until := time.Now().UTC()
	since := until.AddDate(0, 0, -days)
	public, err := s.publiclyServed(ctx, app)
	if err != nil {
		return api.EdgeRuleRecipeSuggestionsResponse{}, fmt.Errorf("app visibility: %w", err)
	}
	store := s.Host.Store()
	rules, err := store.ListEdgeRulesForApp(ctx, app.ID)
	if err != nil {
		return api.EdgeRuleRecipeSuggestionsResponse{}, fmt.Errorf("rules: %w", err)
	}
	if !public {
		reaching := slices.DeleteFunc(slices.Clone(rules), func(r state.EdgeRule) bool { return api.IsEdgeRuleAppHosts(r.MatchHost) })
		return api.EdgeRuleRecipeSuggestionsResponse{Window: fmt.Sprintf("%dd", days), Since: since, Suggestions: []api.EdgeRuleRecipeSuggestion{},
			WAFPromotions: s.wafPromotions(ctx, acct, app, reaching, until, true)}, nil
	}
	appID, accountID := pgUUID(app.ID), pgUUID(app.AccountID)
	from, to := pgtype.Timestamptz{Time: since, Valid: true}, pgtype.Timestamptz{Time: until, Valid: true}

	signals := api.EdgeRuleRecipeSuggestionSignals{Days: days}
	families, err := store.RequestTelemetryAnalyticsByDimension(ctx, sqlc.RequestTelemetryAnalyticsByDimensionParams{
		AppID: appID, AccountID: accountID, ReceivedAt: from, ReceivedAt_2: to, GroupBy: "ua_family", Limit: recipeSuggestionUARows,
	})
	if err != nil {
		return api.EdgeRuleRecipeSuggestionsResponse{}, fmt.Errorf("user-agent families: %w", err)
	}
	for _, row := range families {
		signals.TotalRequests += row.Requests
		if dimensionString(row.Dimension) == "bot" {
			signals.BotRequests += row.Requests
		}
	}
	routes, err := store.RequestTelemetryAnalyticsByRoute(ctx, sqlc.RequestTelemetryAnalyticsByRouteParams{
		AppID: appID, AccountID: accountID, ReceivedAt: from, ReceivedAt_2: to, Limit: recipeSuggestionRouteRows,
	})
	if err != nil {
		return api.EdgeRuleRecipeSuggestionsResponse{}, fmt.Errorf("routes: %w", err)
	}
	for _, row := range routes {
		method, path := api.SplitEdgeRuleRecipeSuggestionRoute(row.Route)
		if method == "" {
			method = row.Method
		}
		signals.Routes = append(signals.Routes, api.EdgeRuleRecipeSuggestionRoute{Method: method, Path: path, Requests: row.Requests, ErrorRequests: row.ErrorRequests})
	}
	for _, rule := range rules {
		signals.Rules = append(signals.Rules, api.EdgeRuleRecipeSuggestionRule{Kind: string(rule.Kind), MatchPath: rule.MatchPath, Description: rule.Description, Enabled: rule.Enabled})
	}
	signals.WAFAllowed = api.MustLimitsFor(acct.Plan).EdgeRulesWAFPerApp > 0
	suggestions := api.SuggestEdgeRuleRecipes(signals)
	if suggestions == nil {
		suggestions = []api.EdgeRuleRecipeSuggestion{}
	}
	if !s.FeatureReleased(acct, api.EdgeFeatureChallenge) {
		for i := range suggestions {
			if alt := suggestions[i].Alternative; alt != nil && alt.Recipe == api.EdgeRuleRecipeChallengePath {
				suggestions[i].Alternative = nil
			}
		}
	}
	return api.EdgeRuleRecipeSuggestionsResponse{Window: fmt.Sprintf("%dd", days), Since: since, Suggestions: suggestions,
		WAFPromotions: s.wafPromotions(ctx, acct, app, rules, until, false)}, nil
}

// publiclyServed reports whether the public edge serves app anywhere. The
// gateway takes a project app's visibility from the settings each live
// deployment was built with, not from the app row, so an app edited to
// internal keeps serving a stage that was deployed public. Other apps, and a
// project app with nothing live, follow the row.
func (s *Service) publiclyServed(ctx context.Context, app state.App) (bool, error) {
	rowPublic := api.NormalizeAppVisibility(app.Visibility) != api.AppVisibilityInternal
	if app.ProjectID == "" {
		return rowPublic, nil
	}
	store := s.Host.Store()
	deployments, err := store.LiveDeployments(ctx, app.ID)
	if err != nil {
		return false, fmt.Errorf("live deployments: %w", err)
	}
	if len(deployments) == 0 {
		return rowPublic, nil
	}
	for _, deployment := range deployments {
		resolved, err := state.ResolveAppForDeployment(ctx, store, app, deployment)
		if errors.Is(err, state.ErrConflict) {
			continue // retired or inconsistent: the gateway does not serve it
		}
		if err != nil {
			return false, fmt.Errorf("deployment %s: %w", deployment.ID, err)
		}
		if api.NormalizeAppVisibility(resolved.Visibility) != api.AppVisibilityInternal {
			return true, nil
		}
	}
	return false, nil
}

// wafPromotions offers block for WAF rules whose false-positive review over
// the plan's event window is clean (ADR-20261020105000 amendment 2). Without
// WAF blocking released to acct, or when the detections cannot be read, it
// offers nothing rather than failing the suggestions. needDetection leaves
// out rules without a detection in the window.
func (s *Service) wafPromotions(ctx context.Context, acct state.Account, app state.App, rules []state.EdgeRule, now time.Time, needDetection bool) []api.EdgeWAFPromotion {
	q := DefaultWAFReviewQuery(acct.Plan, app.ID, now)
	// Lower plans read fewer days of events, but switching to block needs
	// the same week of evidence on every plan (ADR-831 amendment 31).
	q.Since = now.Add(-state.EdgeRuleEventRetention)
	var candidates []api.EdgeWAFPromotionRule
	for _, rule := range rules {
		if rule.Kind != state.EdgeRuleKindWAF || rule.Action.WAF == nil {
			continue
		}
		candidate := api.EdgeWAFPromotionRule{ID: rule.ID, Name: rule.Name, Enabled: rule.Enabled, RuleMode: rule.Mode,
			Action:    api.EdgeRuleWAFAction{Mode: rule.Action.WAF.Mode, ParanoiaLevel: rule.Action.WAF.ParanoiaLevel},
			CreatedAt: rule.CreatedAt, UpdatedAt: rule.UpdatedAt}
		// A rule that cannot be offered must not fill the read's bound: one
		// in block mode under a scan would hide the other rules' offers.
		if candidate.Eligible(q.Since, now) {
			candidates = append(candidates, candidate)
		}
	}
	if len(candidates) == 0 || !s.FeatureReleased(acct, api.EdgeFeatureWAFBlocking) {
		return nil
	}
	store, ok := s.Host.Store().(state.EdgeRuleEventByRuleReader)
	if !ok {
		return nil
	}
	events, truncated, err := wafPromotionEvents(ctx, store, q, candidates)
	if err != nil {
		s.Host.Logger().Warn("edge-rule suggestions: waf review", "app_id", app.ID, "err", err)
		return nil
	}
	// The offer reads every group, not the review's capped list: a small
	// likely false positive must still hold a rule back. A request is one
	// event however many CRS rules it tripped.
	detections := map[string]int{}
	for _, e := range events {
		detections[e.RuleID]++
	}
	if needDetection {
		candidates = slices.DeleteFunc(candidates, func(c api.EdgeWAFPromotionRule) bool { return detections[c.ID] == 0 })
	}
	return api.SuggestEdgeWAFPromotions(candidates, wafReviewPerApp(q.Since, events, rules, truncated), detections, now)
}

// wafReviewPerApp reviews each serving app's detections on their own and
// joins the groups. Pooled, a client flagged on two paths in each of three
// apps would look like a scanner, and one app's scanner traffic would hide
// another's false positives on the same path.
func wafReviewPerApp(since time.Time, events []state.EdgeRuleEvent, rules []state.EdgeRule, truncated bool) api.EdgeWAFReviewResponse {
	byApp := map[string][]state.EdgeRuleEvent{}
	for _, e := range events {
		byApp[e.AppID] = append(byApp[e.AppID], e)
	}
	out := api.EdgeWAFReviewResponse{Since: since, Scanned: len(events), Truncated: truncated}
	for _, appEvents := range byApp {
		out.Groups = append(out.Groups, wafReviewAllGroups(since, appEvents, rules, truncated).Groups...)
	}
	return out
}

// wafPromotionEvents reads the detections of the candidate rules only, in
// one pass (three queries): the app's other events, WAF emergency rule
// matches above all (ADR-20261202210153), must neither fill the review's
// bound nor hold back an offer. A truncated read holds every offer back.
// It reads them from every app the rules apply to, not only the owner: a
// detection is stored under the app that served the request, and block would
// refuse that app's traffic too (ADR-20261020105000 amendment 4).
func wafPromotionEvents(ctx context.Context, store state.EdgeRuleEventByRuleReader, q state.EdgeRuleEventQuery, candidates []api.EdgeWAFPromotionRule) ([]state.EdgeRuleEvent, bool, error) {
	q.RuleIDs = make([]string, 0, len(candidates))
	for _, c := range candidates {
		q.RuleIDs = append(q.RuleIDs, c.ID)
	}
	return wafDetectionsByOutcome(ctx, store.ListEdgeRuleEventsForRules, q)
}

func pgUUID(id string) pgtype.UUID {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return pgtype.UUID{}
	}
	return pgtype.UUID{Bytes: parsed, Valid: true}
}

func dimensionString(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case []byte:
		return string(v)
	default:
		return fmt.Sprint(v)
	}
}
