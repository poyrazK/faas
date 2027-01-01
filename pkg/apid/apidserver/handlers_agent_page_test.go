package apidserver_test

// adr: 20261222164500 — a seller's link opens one customer's agents page in
// one browser. The page reaches what the link's scopes allow, for that
// customer only, and another site's request does nothing.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

const agentPage = "/v1/customer-agents"

// agentPageURL is the page on Gregale's own host; it answers on no host that
// is neither that nor a seller's page domain.
const agentPageURL = "https://api.gregale.dev" + agentPage

// browser is one signed-in page.
type browser struct {
	cookie, csrf string
	scopes       []string
}

func TestCustomerAgentPageJourney(t *testing.T) {
	e := apidserver.SetupPGHandler(t, api.PlanPro)
	e.ConfigureAgentsForTest(t)
	ctx := t.Context()
	pool, account := (*e.Pool()), (*e.Acct()).ID
	store := state.NewPgStore(pool)
	if _, _, err := agents.New(pool).CreateAgent(ctx, account, "triage", "", agents.VersionSpec{Harness: agents.Harness{Preset: "codex"},
		PromptTemplate: "the seller's prompt", TimeoutSec: 60}, 5); err != nil {
		t.Fatal(err)
	}
	seller := func(method, path string, body any, want int) []byte {
		t.Helper()
		rec := e.Do(t, method, path, body, nil)
		if rec.Code != want {
			t.Fatalf("%s %s = %d %s", method, path, rec.Code, rec.Body)
		}
		return rec.Body.Bytes()
	}
	price := int64(50_000)
	seller(http.MethodPut, "/v1/agent-offers/triage", api.AgentOfferRequest{Title: "Triage", CustomerStart: true,
		InputSchema: json.RawMessage(`{"type":"object","properties":{"url":{"type":"string"}}}`),
		Pricing:     api.AgentOfferPricing{Model: api.AgentPricingPerRun, PriceMillicents: &price}}, http.StatusOK)
	plan, err := store.CreatePlatformTenantPlan(ctx, state.PlatformTenantPlan{AccountID: account, Name: "gold", Currency: "USD"})
	if err != nil {
		t.Fatal(err)
	}
	seller(http.MethodPut, "/v1/account/platform-tenant-plans/"+plan.ID+"/agents/triage", api.PlanAgentRequest{}, http.StatusOK)
	join := func(ref string) string {
		t.Helper()
		tenant, _, err := store.CreatePlatformTenant(ctx, account, ref, ref, 250)
		if err != nil {
			t.Fatal(err)
		}
		from := time.Now().UTC().Add(-time.Hour).Truncate(time.Minute)
		card, err := store.CreatePlatformTenantRateCardVersion(ctx, state.PlatformTenantRateCardInput{AccountID: account, TenantID: tenant.ID, Currency: "USD", EffectiveFrom: from})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.RecordPlatformTenantPlanAssignment(ctx, state.PlatformTenantPlanAssignment{AccountID: account, TenantID: tenant.ID,
			PlanID: plan.ID, RateCardID: card.ID, EffectiveFrom: from}); err != nil {
			t.Fatal(err)
		}
		return tenant.ID
	}
	acme, globex := join("acme"), join("globex")

	// anonymous sends no API key: the page has only its cookie.
	anonymous := func(method, path string, body any, headers map[string]string) *httptest.ResponseRecorder {
		h := map[string]string{"Authorization": ""}
		for k, v := range headers {
			h[k] = v
		}
		return e.Do(t, method, agentPageURL+path, body, h)
	}
	as := func(b browser, method, path string, body any) *httptest.ResponseRecorder {
		return anonymous(method, path, body, map[string]string{"Cookie": b.cookie, "X-Gregale-CSRF": b.csrf})
	}
	mint := func(tenant string, scopes ...string) string {
		t.Helper()
		var out api.AgentPageLink
		raw := seller(http.MethodPost, "/v1/account/platform-tenants/"+tenant+"/agents-link", api.AgentPageLinkRequest{SellerName: "Seller Inc", Scopes: scopes}, http.StatusCreated)
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		u, err := url.Parse(out.URL)
		if err != nil || u.Scheme != "https" || u.Path != agentPage || u.RawQuery != "" || !strings.HasPrefix(u.Fragment, "link=") {
			t.Fatalf("link = %q, %v; its secret belongs in the fragment", out.URL, err)
		}
		if left := time.Until(out.ExpiresAt); left <= 0 || left > api.AgentCustomerLinkTTLSec*time.Second+time.Minute {
			t.Fatalf("the link lasts %v", left)
		}
		return strings.TrimPrefix(u.Fragment, "link=")
	}
	open := func(link string) (browser, *httptest.ResponseRecorder) {
		t.Helper()
		rec := anonymous(http.MethodPost, "/session", api.OpenAgentPageRequest{Link: link}, nil)
		var out api.AgentPageSession
		if rec.Code != http.StatusCreated {
			return browser{}, rec
		}
		cookies := rec.Result().Cookies()
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || len(cookies) != 1 || out.SellerName != "Seller Inc" {
			t.Fatalf("session = %s, %v; cookies %v", rec.Body, err, cookies)
		}
		c := cookies[0]
		if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode || c.Path != "/" || c.MaxAge != api.AgentCustomerSessionTTLSec ||
			!strings.HasPrefix(c.Name, "__Host-") || strings.Contains(rec.Body.String(), c.Value) {
			t.Fatalf("cookie = %+v", c)
		}
		return browser{cookie: c.Name + "=" + c.Value, csrf: out.CSRFToken, scopes: out.Scopes}, rec
	}

	// A link reads only unless it says more, and opens once.
	link := mint(acme)
	reader, _ := open(link)
	if !slices.Equal(reader.scopes, []string{api.ScopePlatformTenantAgentsRead}) {
		t.Fatalf("default scopes = %v", reader.scopes)
	}
	for _, bad := range []string{link, "", "x", strings.Repeat("A", 43)} {
		if _, rec := open(bad); rec.Code != http.StatusUnauthorized || len(rec.Result().Cookies()) != 0 {
			t.Errorf("open %q = %d %s", bad, rec.Code, rec.Body)
		}
	}
	if rec := as(reader, http.MethodGet, "/self/agents", nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"agent":"triage"`) {
		t.Fatalf("agents = %d %s", rec.Code, rec.Body)
	}
	start := api.CreateCustomerAgentRunRequest{Inputs: json.RawMessage(`{"url":"https://example.com"}`)}
	for path, method := range map[string]string{"/self/agents/triage/runs": http.MethodPost, "/self/agent-model-keys": http.MethodGet,
		"/self/agent-runs/" + acme + "/approvals": http.MethodGet} {
		if rec := as(reader, method, path, start); rec.Code != http.StatusForbidden {
			t.Errorf("a reader's %s %s = %d %s", method, path, rec.Code, rec.Body)
		}
	}

	// With the scope a customer starts a run, but only from the page.
	runner, _ := open(mint(acme, api.ScopePlatformTenantAgentsRun, api.ScopePlatformTenantAgentKeysManage))
	forged := []map[string]string{
		{"Cookie": runner.cookie},
		{"Cookie": runner.cookie, "X-Gregale-CSRF": reader.csrf},
		{"Cookie": runner.cookie, "X-Gregale-CSRF": runner.csrf, "Sec-Fetch-Site": "cross-site"},
		{"Cookie": runner.cookie, "X-Gregale-CSRF": runner.csrf, "Sec-Fetch-Site": "same-site"},
	}
	for i, headers := range forged {
		if rec := anonymous(http.MethodPost, "/self/agents/triage/runs", start, headers); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), api.CodeAgentPageForgery) {
			t.Errorf("forged start %d = %d %s", i, rec.Code, rec.Body)
		}
	}
	started := as(runner, http.MethodPost, "/self/agents/triage/runs", start)
	var run api.CustomerAgentRun
	if started.Code != http.StatusAccepted || json.Unmarshal(started.Body.Bytes(), &run) != nil {
		t.Fatalf("start = %d %s", started.Code, started.Body)
	}
	for _, path := range []string{"", "/events"} {
		if rec := as(reader, http.MethodGet, "/self/agent-runs/"+run.ID+path, nil); rec.Code != http.StatusOK {
			t.Errorf("GET run%s = %d %s", path, rec.Code, rec.Body)
		}
	}
	stranger, _ := open(mint(globex, api.ScopePlatformTenantAgentsRun, api.ScopePlatformTenantAgentsApprove))
	for _, path := range []string{"", "/events", "/outputs", "/outputs/files/a.txt", "/approvals"} {
		if rec := as(stranger, http.MethodGet, "/self/agent-runs/"+run.ID+path, nil); rec.Code != http.StatusNotFound {
			t.Errorf("another customer's GET run%s = %d %s", path, rec.Code, rec.Body)
		}
	}
	if rec := as(stranger, http.MethodDelete, "/self/agent-runs/"+run.ID, nil); rec.Code != http.StatusNotFound {
		t.Errorf("another customer's cancel = %d %s", rec.Code, rec.Body)
	}
	if rec := as(runner, http.MethodDelete, "/self/agent-runs/"+run.ID, nil); rec.Code != http.StatusOK {
		t.Errorf("cancel = %d %s", rec.Code, rec.Body)
	}

	// The cookie opens nothing but the page, and the page's calls are only
	// the customer's.
	if rec := e.Do(t, http.MethodGet, "/v1/agent-offers", nil, map[string]string{"Authorization": "", "Cookie": runner.cookie}); rec.Code != http.StatusUnauthorized {
		t.Errorf("the page's cookie on a seller route = %d", rec.Code)
	}
	for _, path := range []string{"/self/plan", "/self/../../account", "/self/"} {
		if rec := as(runner, http.MethodGet, path, nil); rec.Code == http.StatusOK {
			t.Errorf("GET %s = %d %s", path, rec.Code, rec.Body)
		}
	}

	// Signing out, the seller, and suspension each end sessions.
	gone := func(what string, b browser) {
		t.Helper()
		if rec := as(b, http.MethodGet, "/session", nil); rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), api.CodeAgentPageSession) {
			t.Errorf("%s: session = %d %s", what, rec.Code, rec.Body)
		}
	}
	if rec := as(reader, http.MethodGet, "/session", nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), reader.csrf) {
		t.Fatalf("session = %d %s", rec.Code, rec.Body)
	}
	if rec := as(reader, http.MethodDelete, "/session", nil); rec.Code != http.StatusNoContent {
		t.Fatalf("sign out = %d %s", rec.Code, rec.Body)
	}
	gone("signed out", reader)
	unused := mint(acme)
	seller(http.MethodDelete, "/v1/account/platform-tenants/"+acme+"/agents-link", nil, http.StatusNoContent)
	gone("ended by the seller", runner)
	if _, rec := open(unused); rec.Code != http.StatusUnauthorized {
		t.Errorf("a link the seller ended = %d", rec.Code)
	}
	if _, err := pool.Exec(ctx, `UPDATE platform_tenants SET status = 'suspended' WHERE id = $1`, globex); err != nil {
		t.Fatal(err)
	}
	gone("suspended", stranger)
	seller(http.MethodPost, "/v1/account/platform-tenants/"+globex+"/agents-link", api.AgentPageLinkRequest{}, http.StatusConflict)
	seller(http.MethodPost, "/v1/account/platform-tenants/"+acme+"/agents-link", api.AgentPageLinkRequest{Scopes: []string{"admin"}}, http.StatusBadRequest)
}

// An agent writes what the page shows, so the page must never parse it as
// HTML: the policy refuses that, and the script has no way to ask for it.
func TestCustomerAgentPageRendersNoHTML(t *testing.T) {
	e := apidserver.SetupPGHandler(t, api.PlanPro)
	files := map[string]string{"": "text/html", ".js": "text/javascript", ".css": "text/css"}
	for suffix, contentType := range files {
		rec := e.Do(t, http.MethodGet, agentPageURL+suffix, nil, map[string]string{"Authorization": ""})
		h := rec.Header()
		if rec.Code != http.StatusOK || !strings.HasPrefix(h.Get("Content-Type"), contentType) || h.Get("X-Frame-Options") != "DENY" ||
			h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Referrer-Policy") != "no-referrer" {
			t.Fatalf("GET %s = %d %v", agentPage+suffix, rec.Code, h)
		}
		policy := h.Get("Content-Security-Policy")
		for _, want := range []string{"default-src 'none'", "script-src 'self'", "frame-ancestors 'none'", "require-trusted-types-for 'script'", "trusted-types 'none'"} {
			if !strings.Contains(policy, want) {
				t.Errorf("%s policy %q lacks %q", suffix, policy, want)
			}
		}
		if strings.Contains(policy, "unsafe") {
			t.Errorf("%s policy = %q", suffix, policy)
		}
		body := rec.Body.String()
		// A frame has no cookie, so the widget alone keeps its session's
		// secret in the browser (ADR-20261231165000 §2), and nothing else.
		for _, kept := range []string{"localStorage.setItem(tokenKey, secret)", "localStorage.removeItem(tokenKey)", "localStorage.getItem(tokenKey)"} {
			body = strings.ReplaceAll(body, kept, "")
		}
		for _, sink := range []string{"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write", "DOMParser", "eval(", "srcdoc", "localStorage", "sessionStorage"} {
			if strings.Contains(body, sink) {
				t.Errorf("%s uses %s", suffix, sink)
			}
		}
	}
}
