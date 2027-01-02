package apidserver_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

func wafReviewRuleParams(accountID, appID string) state.CreateEdgeRuleParams {
	return state.CreateEdgeRuleParams{
		AccountID: accountID, AppID: appID, MatchHost: "api.example.com", MatchPath: "/*", Priority: 10, Enabled: true,
		Name: "waf", Kind: state.EdgeRuleKindWAF,
		Action: state.EdgeRuleAction{Kind: state.EdgeRuleKindWAF, WAF: &state.EdgeRuleWAFAction{
			Mode: api.EdgeWAFModeObserve, ParanoiaLevel: 1, AnomalyThreshold: api.EdgeWAFDefaultAnomalyThreshold,
			InspectBodyBytes: api.EdgeWAFDefaultInspectBodyBytes, ExcludeRuleIDs: []int{920350}}},
	}
}

// graphqlDetections are GraphQL queries from three clients on three
// networks over three hours: the evidence a documented false positive needs
// before the review calls it likely (ADR-831 amendment 25).
func graphqlDetections(ruleID, appID string) []state.EdgeRuleEvent {
	var out []state.EdgeRuleEvent
	for i, ip := range []string{"198.51.100.1", "203.0.113.2", "192.0.2.3"} {
		out = append(out, state.EdgeRuleEvent{RuleID: ruleID, AppID: appID, OccurredAt: time.Now().UTC().Add(-time.Duration(i) * 90 * time.Minute),
			Outcome: state.EdgeRuleEventDetected, Method: "GET", Host: "api.example.com", Path: "/graphql",
			ClientIP: ip, RequestID: fmt.Sprintf("req-%d", i), WAFRuleIDs: []int{942190}, WAFScore: 5})
	}
	return out
}

// adr: 831 — amendment 13 over HTTP: the review groups an app's WAF
// detections and assesses them; waf-exclusions adds a CRS rule, keeps the
// rest of the action, and the next review shows the group excluded.
func TestEdgeWAFReviewAndExclusionsAPI(t *testing.T) {
	ctx := context.Background()
	e := apidserver.Setup(t, api.PlanPro)
	slug := apidserver.MustSeedEdgeRuleApp(t, e, "wafreview")
	store := *e.Store()
	app, err := store.AppBySlug(ctx, slug)
	if err != nil {
		t.Fatal(err)
	}
	rule, err := store.CreateEdgeRule(ctx, wafReviewRuleParams(app.AccountID, app.ID))
	if err != nil {
		t.Fatal(err)
	}
	var events state.EdgeRuleEventStore = store
	if err := events.RecordEdgeRuleEvents(ctx, graphqlDetections(rule.ID, app.ID)); err != nil {
		t.Fatal(err)
	}

	review := func() api.EdgeWAFReviewGroup {
		t.Helper()
		rec := e.Do(t, "GET", "/v1/apps/"+slug+"/edge-rules/waf-review", nil, nil)
		var out api.EdgeWAFReviewResponse
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil || len(out.Groups) != 1 || out.Scanned != 3 {
			t.Fatalf("review: %d %s", rec.Code, rec.Body.String())
		}
		return out.Groups[0]
	}
	if g := review(); g.CRSRuleID != 942190 || g.Path != "/graphql" || g.Clients != 3 || g.Assessment != api.EdgeWAFReviewLikelyFalsePositive || g.RuleName != "waf" {
		t.Fatalf("group = %+v", g)
	}
	if rec := e.Do(t, "GET", "/v1/apps/"+slug+"/edge-rules/waf-review?rule=nope", nil, nil); rec.Code != http.StatusBadRequest && rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("malformed rule filter: %d", rec.Code)
	}

	rec := e.Do(t, "POST", "/v1/edge-rules/"+rule.ID+"/waf-exclusions", api.EdgeWAFExclusionsRequest{Add: []int{942190}}, nil)
	var updated api.EdgeRuleResponse
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &updated) != nil {
		t.Fatalf("exclusions: %d %s", rec.Code, rec.Body.String())
	}
	var stored struct {
		WAF api.EdgeRuleWAFAction `json:"waf"`
	}
	if json.Unmarshal(updated.Action, &stored) != nil || stored.WAF.Mode != api.EdgeWAFModeObserve || !slices.Equal(stored.WAF.ExcludeRuleIDs, []int{920350, 942190}) {
		t.Fatalf("action = %s", updated.Action)
	}
	if g := review(); g.Assessment != api.EdgeWAFReviewExcluded || !g.Excluded {
		t.Fatalf("after the exclusion: %+v", g)
	}
	if rec := e.Do(t, "POST", "/v1/edge-rules/"+rule.ID+"/waf-exclusions", api.EdgeWAFExclusionsRequest{}, nil); rec.Code < 400 || rec.Code >= 500 {
		t.Fatalf("empty exclusions request: %d", rec.Code)
	}
}

// adr: 831 — amendment 13 on the dashboard: the WAF review shows only for
// apps with a kind=waf rule, lists each group with an exclude button, and
// the button adds the CRS rule behind the page's CSRF token.
func TestDashboardEdgeWAFReview(t *testing.T) {
	ctx := context.Background()
	h, cookie, store, sessions := apidserver.NewAuthedDashboardServerFull(t)
	acct, err := store.AccountByEmail(ctx, "alice@example.com")
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "edge-waf", Type: state.AppTypeApp, Runtime: "node22", Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	get := func() string {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/dashboard/apps/edge-waf/edge-rules", nil)
		req.AddCookie(cookie)
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET = %d\n%s", rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	if strings.Contains(get(), `id="waf-review"`) {
		t.Fatal("WAF review shown for an app without a kind=waf rule")
	}
	rule, err := store.CreateEdgeRule(ctx, wafReviewRuleParams(acct.ID, app.ID))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.RecordEdgeRuleEvents(ctx, graphqlDetections(rule.ID, app.ID)); err != nil {
		t.Fatal(err)
	}
	body := get()
	for _, want := range []string{`id="waf-review"`, "likely false positive", "942190", "/graphql", "Exclude 942190", "3 detections since"} {
		if !strings.Contains(body, want) {
			t.Errorf("page missing %q", want)
		}
	}
	// ADR-831 amendment 25: one client sending SQL injection to one endpoint
	// trips a catalog signature (942100) but is no false positive: the group
	// is shown for review, with no Exclude button.
	attack := state.EdgeRuleEvent{RuleID: rule.ID, AppID: app.ID, OccurredAt: time.Now().UTC(), Outcome: state.EdgeRuleEventDetected,
		Method: "GET", Host: "api.example.com", Path: "/search", ClientIP: "203.0.113.77", RequestID: "req-attack", WAFRuleIDs: []int{942100}, WAFScore: 5}
	if err := store.RecordEdgeRuleEvents(ctx, []state.EdgeRuleEvent{attack}); err != nil {
		t.Fatal(err)
	}
	if body := get(); !strings.Contains(body, "942100") || strings.Contains(body, "Exclude 942100") {
		t.Error("a lone client's catalog signature was offered for exclusion, or not shown")
	}

	path := "/dashboard/apps/edge-waf/edge-rules/" + rule.ID + "/waf-exclusions"
	if rec := apidserver.DashboardPOST(t, h, cookie, path, map[string]string{"crs_rule_id": "942190"}); rec.Code == http.StatusSeeOther {
		t.Fatal("exclude without a CSRF token must be refused")
	}
	token, err := middleware.IssueForAuthenticatedNamed(sessions, apidserver.DashboardEdgeRulesAction, acct.ID, apidserver.DashboardEdgeRulesCSRFCookie)
	if err != nil {
		t.Fatal(err)
	}
	rec := apidserver.DashboardPOST(t, h, cookie, path, map[string]string{middleware.FormFieldName: token, "crs_rule_id": "942190"},
		&http.Cookie{Name: apidserver.DashboardEdgeRulesCSRFCookie, Value: token})
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "action=waf_excluded") {
		t.Fatalf("exclude = %d %q\n%s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	updated, err := store.GetEdgeRuleByID(ctx, rule.ID)
	if err != nil || updated.Action.WAF == nil || !slices.Contains(updated.Action.WAF.ExcludeRuleIDs, 942190) {
		t.Fatalf("rule after exclude = %+v, %v", updated.Action.WAF, err)
	}
}

// adr: 20261020105000 — amendment 2 on the dashboard: "Switch to block"
// re-reads the WAF rule and changes only its mode, at paranoia level 1,
// keeping the exclusions it has.
func TestDashboardEdgeWAFSwitchToBlock(t *testing.T) {
	ctx := context.Background()
	_, cookie, store, sessions := apidserver.NewAuthedDashboardServerFull(t)
	srv := apidserver.NewServerWithDeps(store, apidserver.DiscardLogger(), "gregale.dev", apidserver.NoopNotifier{}, "", apidserver.NoopMailer{}, apidserver.StubGithubdClient{}, sessions, nil, 15*time.Minute, "")
	h := srv.Handler()
	acct, err := store.AccountByEmail(ctx, "alice@example.com")
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "edge-waf-block", Type: state.AppTypeApp, Runtime: "node22", Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	params := wafReviewRuleParams(acct.ID, app.ID)
	params.Action.WAF.ParanoiaLevel = 2
	rule, err := store.CreateEdgeRule(ctx, params)
	if err != nil {
		t.Fatal(err)
	}
	path := "/dashboard/apps/edge-waf-block/edge-rules/" + rule.ID + "/waf-block"
	if rec := apidserver.DashboardPOST(t, h, cookie, path, map[string]string{}); rec.Code == http.StatusSeeOther {
		t.Fatal("switch to block without a CSRF token must be refused")
	}
	token, err := middleware.IssueForAuthenticatedNamed(sessions, apidserver.DashboardEdgeRulesAction, acct.ID, apidserver.DashboardEdgeRulesCSRFCookie)
	if err != nil {
		t.Fatal(err)
	}
	post := func() *httptest.ResponseRecorder {
		return apidserver.DashboardPOST(t, h, cookie, path, map[string]string{middleware.FormFieldName: token},
			&http.Cookie{Name: apidserver.DashboardEdgeRulesCSRFCookie, Value: token})
	}
	// The API's release gate holds: block is refused until edge_waf_blocking
	// is released to the account.
	if rec := post(); rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "edge_feature_unavailable") {
		t.Fatalf("unreleased switch to block = %d %s", rec.Code, rec.Body.String())
	}
	srv.SeedPlatformFlag(platformflags.EdgeWAFBlocking, platformflags.Definition{Enabled: true, Default: true})
	rec := post()
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "action=waf_blocking") {
		t.Fatalf("switch to block = %d %q\n%s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	updated, err := store.GetEdgeRuleByID(ctx, rule.ID)
	if err != nil || updated.Action.WAF == nil {
		t.Fatalf("rule after switch: %v", err)
	}
	if w := updated.Action.WAF; w.Mode != api.EdgeWAFModeBlock || w.ParanoiaLevel != 1 || !slices.Equal(w.ExcludeRuleIDs, []int{920350}) {
		t.Fatalf("waf action after switch = %+v, want block at level 1 with the exclusion kept", w)
	}

	// A log-mode rule was never scored, so nothing vouches for blocking it.
	logParams := wafReviewRuleParams(acct.ID, app.ID)
	logParams.Mode = state.EdgeRuleModeLog
	logRule, err := store.CreateEdgeRule(ctx, logParams)
	if err != nil {
		t.Fatal(err)
	}
	rec = apidserver.DashboardPOST(t, h, cookie, "/dashboard/apps/edge-waf-block/edge-rules/"+logRule.ID+"/waf-block",
		map[string]string{middleware.FormFieldName: token}, &http.Cookie{Name: apidserver.DashboardEdgeRulesCSRFCookie, Value: token})
	if rec.Code < 400 || rec.Code >= 500 {
		t.Fatalf("switch a log-mode rule to block = %d %s", rec.Code, rec.Body.String())
	}
	if got, err := store.GetEdgeRuleByID(ctx, logRule.ID); err != nil || got.Action.WAF.Mode != api.EdgeWAFModeObserve {
		t.Fatalf("log-mode rule after refused switch = %+v, %v", got.Action.WAF, err)
	}
}

// adr: 831 — amendment 30 on the dashboard: when every detection matched one
// field, the button excludes the CRS rule for that field and path only.
func TestDashboardEdgeWAFExcludeField(t *testing.T) {
	ctx := context.Background()
	h, cookie, store, sessions := apidserver.NewAuthedDashboardServerFull(t)
	acct, err := store.AccountByEmail(ctx, "alice@example.com")
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "edge-waf-field", Type: state.AppTypeApp, Runtime: "node22", Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	rule, err := store.CreateEdgeRule(ctx, wafReviewRuleParams(acct.ID, app.ID))
	if err != nil {
		t.Fatal(err)
	}
	events := graphqlDetections(rule.ID, app.ID)
	for i := range events {
		events[i].WAFLocations = []string{"ARGS:query"}
	}
	if err := store.RecordEdgeRuleEvents(ctx, events); err != nil {
		t.Fatal(err)
	}
	page := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/dashboard/apps/edge-waf-field/edge-rules", nil)
	req.AddCookie(cookie)
	h.ServeHTTP(page, req)
	for _, want := range []string{"Exclude 942190 for this field", `name="field" value="ARGS:query"`, `name="path" value="/graphql"`} {
		if !strings.Contains(page.Body.String(), want) {
			t.Errorf("page missing %q", want)
		}
	}
	token, err := middleware.IssueForAuthenticatedNamed(sessions, apidserver.DashboardEdgeRulesAction, acct.ID, apidserver.DashboardEdgeRulesCSRFCookie)
	if err != nil {
		t.Fatal(err)
	}
	rec := apidserver.DashboardPOST(t, h, cookie, "/dashboard/apps/edge-waf-field/edge-rules/"+rule.ID+"/waf-exclusions",
		map[string]string{middleware.FormFieldName: token, "crs_rule_id": "942190", "field": "ARGS:query", "path": "/graphql"},
		&http.Cookie{Name: apidserver.DashboardEdgeRulesCSRFCookie, Value: token})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("exclude = %d\n%s", rec.Code, rec.Body.String())
	}
	updated, err := store.GetEdgeRuleByID(ctx, rule.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := []api.EdgeWAFFieldExclusion{{RuleID: 942190, Field: "ARGS:query", Path: "/graphql"}}
	if waf := updated.Action.WAF; !slices.Equal(waf.ExcludeFields, want) || slices.Contains(waf.ExcludeRuleIDs, 942190) {
		t.Fatalf("rule after exclude = %+v", waf)
	}
}

// adr: 831 amendment 31 — a level 2 rule kept through a downgrade still takes
// exclusions and edits; raising a level 1 rule is refused.
func TestEdgeWAFLevelTwoRuleAfterDowngrade(t *testing.T) {
	ctx := context.Background()
	e := apidserver.Setup(t, api.PlanHobby)
	slug := apidserver.MustSeedEdgeRuleApp(t, e, "wafdowngrade")
	store := *e.Store()
	app, err := store.AppBySlug(ctx, slug)
	if err != nil {
		t.Fatal(err)
	}
	create := func(level int) string {
		t.Helper()
		params := wafReviewRuleParams(app.AccountID, app.ID)
		params.Action.WAF.ParanoiaLevel = level
		rule, err := store.CreateEdgeRule(ctx, params)
		if err != nil {
			t.Fatal(err)
		}
		return rule.ID
	}
	kept, levelOne := create(2), create(1)
	levelTwo := map[string]any{"action": map[string]any{"mode": "observe", "paranoia_level": 2, "anomaly_threshold": 7}}
	if rec := e.Do(t, "POST", "/v1/edge-rules/"+kept+"/waf-exclusions", api.EdgeWAFExclusionsRequest{Add: []int{942100}}, nil); rec.Code != http.StatusOK {
		t.Errorf("exclusion on the kept rule: %d %s", rec.Code, rec.Body.String())
	}
	if rec := e.Do(t, "PATCH", "/v1/edge-rules/"+kept, levelTwo, nil); rec.Code != http.StatusOK {
		t.Errorf("edit of the kept rule: %d %s", rec.Code, rec.Body.String())
	}
	if rec := e.Do(t, "PATCH", "/v1/edge-rules/"+levelOne, levelTwo, nil); rec.Code == http.StatusOK {
		t.Errorf("a level 1 rule was raised to level 2 on Hobby: %s", rec.Body.String())
	}
}
