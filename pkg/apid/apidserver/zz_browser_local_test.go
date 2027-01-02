package apidserver

// Local only, never committed: serves the real pages to a real browser.

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestZZBrowser(t *testing.T) {
	out := os.Getenv("ZZ_BROWSER_OUT")
	if out == "" {
		t.Skip("local")
	}
	e := setupPGHandler(t, api.PlanPro)
	e.ConfigureAgentsForTest(t)
	e.s.EnablePlatformFlagForAll(platformflags.AgentConversationTurns)
	ctx := t.Context()
	pool, account := e.pool, e.acct.ID
	store, agentStore := state.NewPgStore(pool), agents.New(pool)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	_, _, err := agentStore.CreateAgent(ctx, account, "triage", "", agents.VersionSpec{Harness: agents.Harness{Preset: "codex"}, PromptTemplate: "go", TimeoutSec: 60}, 5)
	must(err)
	call := func(method, path string, body, into any) {
		t.Helper()
		rec := e.do(t, method, path, body, nil)
		if rec.Code >= 300 {
			t.Fatalf("%s %s = %d %s", method, path, rec.Code, rec.Body)
		}
		if into != nil {
			must(json.Unmarshal(rec.Body.Bytes(), into))
		}
	}
	price := int64(50_000)
	call("PUT", "/v1/agent-offers/triage", api.AgentOfferRequest{Title: "Triage", CustomerStart: true, Chat: true, ChatPerson: true, InputSchema: json.RawMessage(`{"type":"object"}`), Pricing: api.AgentOfferPricing{Model: api.AgentPricingPerRun, PriceMillicents: &price}}, nil)
	plan, err := store.CreatePlatformTenantPlan(ctx, state.PlatformTenantPlan{AccountID: account, Name: "starter", Currency: "USD"})
	must(err)
	call("PUT", "/v1/account/platform-tenant-plans/"+plan.ID+"/agents/triage", api.PlanAgentRequest{}, nil)
	call("PUT", "/v1/account/agent-page", api.AgentSellerPageRequest{SellerName: "Acme", AccentColor: "#1a73e8", Public: &api.AgentPublicPageSettings{Slug: "acme", SignupPlanID: plan.ID}}, nil)
	var widget api.AgentWidget
	call("PUT", "/v1/account/agent-widget", api.AgentWidgetRequest{Sites: []string{"https://shop.example:18444"}, VisitorMessages: 1}, &widget)
	call("PUT", "/v1/account/agent-inbox", api.AgentInboxRequest{People: []api.AgentInboxPerson{{Email: "ada@acme.example", Name: "Ada"}}}, nil)
	customer, _, err := store.CreatePlatformTenant(ctx, account, "cy", "Cy", 10)
	must(err)
	from := time.Now().UTC().Add(-time.Hour).Truncate(time.Minute)
	card, err := store.CreatePlatformTenantRateCardVersion(ctx, state.PlatformTenantRateCardInput{AccountID: account, TenantID: customer.ID, Currency: "USD", EffectiveFrom: from})
	must(err)
	_, err = store.RecordPlatformTenantPlanAssignment(ctx, state.PlatformTenantPlanAssignment{AccountID: account, TenantID: customer.ID, PlanID: plan.ID, RateCardID: card.ID, EffectiveFrom: from})
	must(err)
	var page api.AgentPageLink
	call("POST", "/v1/account/platform-tenants/"+customer.ID+"/agents-link", api.AgentPageLinkRequest{SellerName: "Acme", Scopes: []string{api.ScopePlatformTenantAgentsRun}}, &page)
	link := strings.Repeat("A", 43)
	must(agentStore.CreateInboxLink(ctx, account, "ada@acme.example", link, time.Hour))

	serve := func(addr string, h http.Handler) {
		l, err := net.Listen("tcp", addr)
		must(err)
		srv := httptest.NewUnstartedServer(h)
		_ = srv.Listener.Close()
		srv.Listener = l
		srv.StartTLS()
		t.Cleanup(srv.Close)
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Println(r.Method, r.Host, r.URL.Path)
		e.h.ServeHTTP(w, r)
	})
	serve("127.0.0.1:18443", handler)
	serve("127.0.0.1:18444", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = fmt.Fprintf(w, `<!DOCTYPE html><title>Shop</title><h1>The shop</h1>%s`, widget.Script)
	}))
	info, _ := json.Marshal(map[string]string{"page": page.URL, "inbox": "https://api.gregale.dev/v1/agent-inbox#link=" + link, "script": widget.Script})
	must(os.WriteFile(out, info, 0o600))
	for range 1200 {
		if _, err := os.Stat(out + ".stop"); err == nil {
			return
		}
		time.Sleep(500 * time.Millisecond)
	}
}
