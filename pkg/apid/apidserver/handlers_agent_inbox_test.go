package apidserver_test

// adr: 20270101104445: a person without an account takes over a visitor's chat
// on the inbox page; what the visitor writes to them starts no run; and their
// session opens nothing else of the seller's.

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestPersonAnswersAVisitor(t *testing.T) {
	e := apidserver.SetupPGHandler(t, api.PlanPro)
	e.ConfigureAgentsForTest(t)
	(*e.S()).EnablePlatformFlagForAll(platformflags.AgentConversationTurns)
	ctx := t.Context()
	pool, account := (*e.Pool()), (*e.Acct()).ID
	store, agentStore := state.NewPgStore(pool), agents.New(pool)
	if _, _, err := agentStore.CreateAgent(ctx, account, "triage", "", agents.VersionSpec{Harness: agents.Harness{Preset: "codex"}, PromptTemplate: "go", TimeoutSec: 60}, 5); err != nil {
		t.Fatal(err)
	}
	const site, widget, inbox = "https://shop.example", agentPageURL + "/widget", "https://api.gregale.dev/v1/agent-inbox"
	call := func(who map[string]string, method, path string, body any, want int, out any) string {
		t.Helper()
		rec := e.Do(t, method, path, body, who)
		if rec.Code != want {
			t.Fatalf("%s %s = %d %s, want %d", method, path, rec.Code, rec.Body, want)
		}
		if out != nil {
			if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
		return rec.Body.String()
	}
	nobody := map[string]string{"Authorization": ""}
	price := int64(50_000)
	offer := api.AgentOfferRequest{Title: "Triage", CustomerStart: true, Chat: true, ChatPerson: true, InputSchema: json.RawMessage(`{"type":"object"}`), Pricing: api.AgentOfferPricing{Model: api.AgentPricingPerRun, PriceMillicents: &price}}
	call(nil, http.MethodPut, "/v1/agent-offers/triage", offer, http.StatusOK, nil)
	plan, err := store.CreatePlatformTenantPlan(ctx, state.PlatformTenantPlan{AccountID: account, Name: "starter", Currency: "USD"})
	if err != nil {
		t.Fatal(err)
	}
	call(nil, http.MethodPut, "/v1/account/platform-tenant-plans/"+plan.ID+"/agents/triage", api.PlanAgentRequest{}, http.StatusOK, nil)
	call(nil, http.MethodPut, "/v1/account/agent-page", api.AgentSellerPageRequest{SellerName: "Acme", Public: &api.AgentPublicPageSettings{Slug: "acme", SignupPlanID: plan.ID}}, http.StatusOK, nil)
	var saved api.AgentWidget
	call(nil, http.MethodPut, "/v1/account/agent-widget", api.AgentWidgetRequest{Sites: []string{site}, VisitorMessages: 1}, http.StatusOK, &saved)

	var visitor api.AgentPageSession
	call(nobody, http.MethodPost, widget+"/session", api.OpenAgentWidgetRequest{Key: saved.Key, Site: site, Visitor: true}, http.StatusCreated, &visitor)
	as := map[string]string{"Authorization": "", "X-Gregale-Widget": visitor.Token}
	var chat api.CustomerAgentConversation
	call(as, http.MethodPost, widget+"/self/agents/triage/conversations", map[string]any{"message": "where is my order?"}, http.StatusCreated, &chat)
	self := widget + "/self/agent-conversations/" + chat.ID
	if chat.CanAskPerson {
		t.Fatal("the chat offers a person, and nobody is in the inbox")
	}
	call(as, http.MethodPost, self+"/person", api.AskAgentPersonRequest{}, http.StatusConflict, nil)
	people := api.AgentInboxRequest{People: []api.AgentInboxPerson{{Email: "ada@acme.example", Name: "Ada"}}}
	call(nil, http.MethodPut, "/v1/account/agent-inbox", people, http.StatusOK, nil)
	if call(as, http.MethodPost, self+"/person", api.AskAgentPersonRequest{Reason: "late"}, http.StatusOK, &chat); chat.Person == nil || chat.Person.State != agents.TakeoverWaiting {
		t.Fatalf("asked: %+v", chat.Person)
	}

	// The person opens the link they were mailed, here handed over by the store.
	link := strings.Repeat("A", 43)
	if err := agentStore.CreateInboxLink(ctx, account, "ada@acme.example", link, time.Minute); err != nil {
		t.Fatal(err)
	}
	opened := e.Do(t, http.MethodPost, inbox+"/session", api.OpenAgentInboxRequest{Link: link}, nobody)
	var session api.AgentInboxSession
	if err := json.Unmarshal(opened.Body.Bytes(), &session); err != nil || opened.Code != http.StatusCreated || session.Name != "Ada" {
		t.Fatalf("open = %d %s, %v", opened.Code, opened.Body, err)
	}
	call(nobody, http.MethodPost, inbox+"/session", api.OpenAgentInboxRequest{Link: link}, http.StatusUnauthorized, nil)
	cookie := opened.Result().Cookies()[0]
	person := map[string]string{"Authorization": "", "Cookie": cookie.Name + "=" + cookie.Value, "X-Gregale-CSRF": session.CSRFToken}

	var chats api.AgentInboxChatList
	if call(person, http.MethodGet, inbox+"/chats", nil, http.StatusOK, &chats); len(chats.Items) != 1 || chats.Items[0].ID != chat.ID || !chats.Items[0].Visitor || chats.Items[0].Reason != "late" {
		t.Fatalf("chats = %+v", chats)
	}
	call(person, http.MethodPost, inbox+"/chats/"+chat.ID+"/join", nil, http.StatusOK, nil)
	call(nil, http.MethodPost, "/v1/account/agent-chats/"+chat.ID+"/join", api.JoinAgentChatRequest{Name: "Bob"}, http.StatusConflict, nil)

	// The visitor's one message was sent; to a person they may write on.
	runs := func() (n int) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM agent_runs`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := runs()
	call(as, http.MethodPost, self+"/messages", map[string]any{"message": "order 7"}, http.StatusAccepted, nil)
	call(as, http.MethodPost, self+"/messages", map[string]any{"message": "please"}, http.StatusAccepted, nil)
	if after := runs(); after != before {
		t.Fatalf("messages to a person started %d runs", after-before)
	}
	call(person, http.MethodPost, inbox+"/chats/"+chat.ID+"/messages", api.AgentInboxMessageRequest{Message: "it ships today"}, http.StatusAccepted, nil)
	if raw := call(as, http.MethodGet, self+"/messages", nil, http.StatusOK, nil); !strings.Contains(raw, `"role":"person","author":"Ada"`) || !strings.Contains(raw, "it ships today") || strings.Contains(raw, "ada@acme.example") {
		t.Fatalf("the visitor reads %s", raw)
	}

	// The session is for these chats alone.
	for _, path := range []string{"/v1/account/agent-chats", "/v1/agent-offers", "/v1/apps", agentPageURL + "/self/agent-runs"} {
		call(person, http.MethodGet, path, nil, http.StatusUnauthorized, nil)
	}
	call(as, http.MethodGet, inbox+"/chats", nil, http.StatusUnauthorized, nil)

	// Handed back, the visitor is at its limit of messages to the agent again.
	call(person, http.MethodPost, inbox+"/chats/"+chat.ID+"/leave", nil, http.StatusOK, nil)
	call(as, http.MethodPost, self+"/messages", map[string]any{"message": "and now?"}, http.StatusForbidden, nil)

	// Off the list means signed out.
	call(nil, http.MethodPut, "/v1/account/agent-inbox", api.AgentInboxRequest{People: []api.AgentInboxPerson{}}, http.StatusOK, nil)
	call(person, http.MethodGet, inbox+"/chats", nil, http.StatusUnauthorized, nil)
}
