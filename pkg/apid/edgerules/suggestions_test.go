package edgerules

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/promql"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
	"github.com/onebox-faas/faas/pkg/state/statetest"
)

// suggestionHost is the slice of apid the suggestions handler uses.
type suggestionHost struct {
	store state.Store
	app   state.App
}

func (h suggestionHost) LoadApp(w http.ResponseWriter, _ *http.Request, _ state.Account, slug string) (state.App, bool) {
	if slug != h.app.Slug {
		w.WriteHeader(http.StatusNotFound)
		return state.App{}, false
	}
	return h.app, true
}
func (h suggestionHost) Store() state.Store                                         { return h.store }
func (h suggestionHost) Logger() *slog.Logger                                       { return slog.New(slog.DiscardHandler) }
func (h suggestionHost) EmitAudit(context.Context, string, *string, map[string]any) {}
func (h suggestionHost) Notifier() Notifier                                         { return nil }
func (h suggestionHost) PromQL() *promql.Client                                     { return nil }
func (h suggestionHost) PlatformFlagEnabled(string, state.Account) bool             { return true }

// telemetryStore serves canned request telemetry and records the window read.
type telemetryStore struct {
	MemStore *state.MemStore
	families []sqlc.RequestTelemetryAnalyticsByDimensionRow
	routes   []sqlc.RequestTelemetryAnalyticsByRouteRow
	err      error
	dim      sqlc.RequestTelemetryAnalyticsByDimensionParams
	calls    int
}

func (s *telemetryStore) RequestTelemetryAnalyticsByDimension(_ context.Context, p sqlc.RequestTelemetryAnalyticsByDimensionParams) ([]sqlc.RequestTelemetryAnalyticsByDimensionRow, error) {
	s.dim = p
	s.calls++
	return s.families, s.err
}

func (s *telemetryStore) RequestTelemetryAnalyticsByRoute(_ context.Context, _ sqlc.RequestTelemetryAnalyticsByRouteParams) ([]sqlc.RequestTelemetryAnalyticsByRouteRow, error) {
	s.calls++
	return s.routes, s.err
}

// adr: 20261020105000 — the suggestions route reads the plan's telemetry window
// (gated on plans without request telemetry), turns bot share and route
// counts into recipe suggestions, and skips paths existing rules cover.
func TestGetEdgeRuleSuggestions(t *testing.T) {
	mem := state.NewMemStore()
	app := state.App{ID: "0b8f6a52-3f4e-4f39-9a51-5d1c0f6f8a11", AccountID: "5a0c2b8e-1d7f-4c3a-8e6b-2f9d4a7c1e33", Slug: "shop"}
	fake := &telemetryStore{
		MemStore: mem,
		families: []sqlc.RequestTelemetryAnalyticsByDimensionRow{
			{Dimension: "browser", Requests: 6000}, {Dimension: []byte("bot"), Requests: 1500}, {Dimension: "other", Requests: 500},
		},
		routes: []sqlc.RequestTelemetryAnalyticsByRouteRow{
			{Route: "POST /login", Method: "POST", Requests: 900, ErrorRequests: 400},
			{Route: "POST /api/session", Method: "POST", Requests: 700},
			{Route: "GET /admin/users", Method: "GET", Requests: 40},
			{Route: "__route_other__", Method: "GET", Requests: 5000},
		},
	}
	svc := &Service{Host: suggestionHost{store: statetest.NewMem(fake), app: app}}
	get := func(plan api.Plan) (*httptest.ResponseRecorder, api.EdgeRuleRecipeSuggestionsResponse) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/v1/apps/shop/edge-rules/suggestions", nil)
		req.SetPathValue("slug", "shop")
		rec := httptest.NewRecorder()
		svc.GetEdgeRuleSuggestions(rec, req, state.Account{ID: app.AccountID, Plan: plan})
		var out api.EdgeRuleRecipeSuggestionsResponse
		if rec.Code == http.StatusOK {
			if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
				t.Fatalf("decode: %v", err)
			}
		}
		return rec, out
	}

	if rec, _ := get(api.PlanFree); rec.Code != http.StatusPaymentRequired || fake.calls != 0 {
		t.Fatalf("free: status %d after %d telemetry reads, want 402 before any", rec.Code, fake.calls)
	}

	rec, out := get(api.PlanPro)
	if rec.Code != http.StatusOK || out.Window != "7d" || time.Since(out.Since) < 7*24*time.Hour-time.Minute {
		t.Fatalf("pro: status %d window %q since %v", rec.Code, out.Window, out.Since)
	}
	if !fake.dim.AppID.Valid || !fake.dim.AccountID.Valid || fake.dim.GroupBy != "ua_family" {
		t.Fatalf("dimension query = %+v", fake.dim)
	}
	got := map[string]string{}
	for _, sg := range out.Suggestions {
		got[sg.Recipe+":"+sg.Params["path"]] = sg.Reason
	}
	// Pro includes WAF rules, so the 1600 writes also suggest the WAF
	// (amendment 2).
	for _, want := range []string{"block-unverified-bots:", "inspect-attacks:", "rate-limit-path:/login", "rate-limit-path:/api/session", "allow-ips-only:/admin/**"} {
		if got[want] == "" {
			t.Errorf("pro: missing suggestion %s in %v", want, got)
		}
	}
	if len(got) != 5 {
		t.Errorf("pro: suggestions = %v, want exactly 5", got)
	}

	if _, err := mem.CreateEdgeRule(t.Context(), state.CreateEdgeRuleParams{
		AccountID: app.AccountID, AppID: app.ID, MatchHost: api.EdgeRuleAppHosts, MatchPath: "/api/**", Enabled: true, Kind: state.EdgeRuleKindThrottle,
	}); err != nil {
		t.Fatalf("CreateEdgeRule: %v", err)
	}
	rec, out = get(api.PlanHobby)
	if rec.Code != http.StatusOK || out.Window != "3d" {
		t.Fatalf("hobby: status %d window %q", rec.Code, out.Window)
	}
	for _, sg := range out.Suggestions {
		if sg.Params["path"] == "/api/session" {
			t.Fatalf("hobby: suggested a path the throttle rule covers: %+v", sg)
		}
		if sg.Recipe == api.EdgeRuleRecipeInspectAttacks {
			t.Fatalf("hobby: suggested the WAF, which the plan does not include: %+v", sg)
		}
	}

	fake.err = errors.New("telemetry down")
	if rec, _ := get(api.PlanPro); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("store error: status %d, want 503", rec.Code)
	}
}

// adr: 20261020105000 — an internal app is suggested nothing, whatever its
// traffic: the public edge never serves it, so no edge rule would match.
func TestGetEdgeRuleSuggestionsVisibility(t *testing.T) {
	for _, tc := range []struct {
		visibility api.AppVisibility
		want       int
	}{
		{visibility: "", want: 1},
		{visibility: api.AppVisibilityPublic, want: 1},
		{visibility: api.AppVisibilityInternal, want: 0},
	} {
		t.Run("visibility="+string(tc.visibility), func(t *testing.T) {
			app := state.App{ID: "0b8f6a52-3f4e-4f39-9a51-5d1c0f6f8a11", AccountID: "5a0c2b8e-1d7f-4c3a-8e6b-2f9d4a7c1e33", Slug: "cart", Visibility: tc.visibility}
			fake := &telemetryStore{
				MemStore: state.NewMemStore(),
				routes:   []sqlc.RequestTelemetryAnalyticsByRouteRow{{Route: "POST /items", Method: "POST", Requests: 5000}},
			}
			svc := &Service{Host: suggestionHost{store: statetest.NewMem(fake), app: app}}
			req := httptest.NewRequest(http.MethodGet, "/v1/apps/cart/edge-rules/suggestions", nil)
			req.SetPathValue("slug", "cart")
			rec := httptest.NewRecorder()
			svc.GetEdgeRuleSuggestions(rec, req, state.Account{ID: app.AccountID, Plan: api.PlanPro})
			var out api.EdgeRuleRecipeSuggestionsResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != http.StatusOK {
				t.Fatalf("status %d, decode: %v", rec.Code, err)
			}
			if out.Suggestions == nil || len(out.Suggestions) != tc.want || out.Window != "7d" {
				t.Fatalf("suggestions = %+v window %q, want %d", out.Suggestions, out.Window, tc.want)
			}
		})
	}
}

// adr: 20261020105000 — amendment 3: a project app's visibility is that of its
// live deployments, as the gateway resolves it, not that of the edited row.
func TestRecipeSuggestionsProjectAppVisibility(t *testing.T) {
	const public, internal = api.AppVisibilityPublic, api.AppVisibilityInternal
	for _, tc := range []struct {
		name     string
		row      api.AppVisibility
		deployed []api.AppVisibility // one live deployment per environment
		want     int
	}{
		{name: "row internal, stage deployed public", row: internal, deployed: []api.AppVisibility{public}, want: 1},
		{name: "row internal, one of two public", row: internal, deployed: []api.AppVisibility{internal, public}, want: 1},
		{name: "row public, deployed internal", row: public, deployed: []api.AppVisibility{internal}, want: 0},
		{name: "row internal, nothing live", row: internal, want: 0},
		{name: "row public, nothing live", row: public, want: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			mem := state.NewMemStore()
			acct, err := mem.CreateAccount(ctx, "suggestion-visibility@example.test", api.PlanPro)
			if err != nil {
				t.Fatal(err)
			}
			project, err := mem.CreateProject(ctx, state.Project{AccountID: acct.ID, Slug: "shop"})
			if err != nil {
				t.Fatal(err)
			}
			app, err := mem.CreateApp(ctx, state.App{AccountID: acct.ID, ProjectID: project.ID, Slug: "cart", RAMMB: 256, Status: state.AppActive, Visibility: tc.row})
			if err != nil {
				t.Fatal(err)
			}
			for i, visibility := range tc.deployed {
				env := []string{"staging", "qa"}[i]
				if _, err := mem.CreateProjectEnvironment(ctx, state.ProjectEnvironment{AccountID: acct.ID, ProjectID: project.ID, Slug: env}); err != nil {
					t.Fatal(err)
				}
				settings, err := state.WorkloadSettingsFromApp(app)
				if err != nil {
					t.Fatal(err)
				}
				settings.Visibility = visibility
				if _, err := mem.PutProjectEnvironmentWorkloadSpec(ctx, acct.ID, project.ID, env, app.ID, 0, settings); err != nil {
					t.Fatal(err)
				}
				if _, err := mem.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: env, Status: state.DeployLive}); err != nil {
					t.Fatal(err)
				}
			}
			fake := &telemetryStore{MemStore: mem, routes: []sqlc.RequestTelemetryAnalyticsByRouteRow{{Route: "POST /items", Method: "POST", Requests: 5000}}}
			svc := &Service{Host: suggestionHost{store: statetest.NewMem(fake), app: app}}
			out, err := svc.RecipeSuggestions(ctx, acct, app, 7)
			if err != nil {
				t.Fatal(err)
			}
			if len(out.Suggestions) != tc.want {
				t.Fatalf("suggestions = %+v, want %d", out.Suggestions, tc.want)
			}
		})
	}
}
