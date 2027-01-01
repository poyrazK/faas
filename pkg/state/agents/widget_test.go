package agents_test

// adr: 20261231165000: a widget session works on its site only, and a visitor
// who has not signed in reaches one conversation, for as many messages as the
// seller allows, and costs nobody but the seller.

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

const (
	visitorsTenant = "00000000-0000-0000-0000-0000000051c0"
	widgetKey      = "wgt_aaaaaaaaaaaaaaaaaaaaaaaa"
	shop           = "https://shop.example"
)

// widget opens the seller's page and a widget on its shop.
func widget(t *testing.T, messages, perDay int) (*agents.Store, *pgxpool.Pool) {
	t.Helper()
	s, pool := public(t, 50)
	addTenant(t, pool, visitorsTenant)
	if _, err := s.PutWidget(context.Background(), agents.Widget{AccountID: account, Key: widgetKey, Sites: []string{shop}, VisitorMessages: messages,
		VisitorMessagesPerDay: perDay, VisitorTenantID: visitorsTenant}); err != nil {
		t.Fatal(err)
	}
	return s, pool
}

func visit(t *testing.T, s *agents.Store, secret string) agents.PageSession {
	t.Helper()
	got, err := s.StartVisitorSession(context.Background(), agents.VisitorSession{AccountID: account, Secret: secret, Site: shop,
		Scopes: []string{api.ScopePlatformTenantAgentsRead, api.ScopePlatformTenantAgentsRun}, TTL: time.Hour})
	if err != nil || !got.Visitor || got.TenantID != visitorsTenant || got.Site != shop || got.ConversationID != "" {
		t.Fatalf("visitor session = %+v, %v", got, err)
	}
	return got
}

func ask(s *agents.Store, session agents.PageSession, message string) (agents.Conversation, error) {
	c, _, err := s.StartCustomerConversation(context.Background(), account, session.TenantID, agents.NewConversation{Agent: "triage", DedupeKey: "visitor:" + session.ID,
		Inputs: json.RawMessage(`{}`), Message: &agents.NewMessage{Content: message}, Limits: agents.ConversationPlanLimits(api.PlanPro),
		Customer: &agents.CustomerChat{VisitorSession: session.ID, CheckInputs: func(string) error { return nil }}})
	return c, err
}

func say(s *agents.Store, c agents.Conversation, message string) error {
	_, _, err := s.SendMessage(context.Background(), account, c.ID, agents.NewMessage{Content: message, TenantID: c.TenantID}, agents.ConversationPlanLimits(api.PlanPro))
	return err
}

func offerChat(t *testing.T, s *agents.Store) {
	t.Helper()
	offer, err := s.Offer(context.Background(), account, "triage")
	if err != nil {
		t.Fatal(err)
	}
	offer.Chat, offer.CustomerStart, offer.InputSchema = true, true, `{"type":"object"}`
	if _, _, err := s.PutOffer(context.Background(), account, "triage", offer.OfferSpec, 10); err != nil {
		t.Fatal(err)
	}
}

func TestWidgetSessionsStayOnTheirSite(t *testing.T) {
	s, _ := widget(t, 0, 100)
	ctx := context.Background()
	if _, err := s.CreatePageLink(ctx, account, tenant, agents.PageLink{Secret: "link", Scopes: []string{api.ScopePlatformTenantAgentsRead}, TTL: time.Minute}); err != nil {
		t.Fatal(err)
	}
	got, err := s.OpenPageLink(ctx, "link", "frame", account, shop, time.Hour)
	if err != nil || got.Site != shop || got.Visitor || got.TenantID != tenant {
		t.Fatalf("widget session = %+v, %v", got, err)
	}
	if _, err := s.StartVisitorSession(ctx, agents.VisitorSession{AccountID: account, Secret: "v", Site: shop, Scopes: got.Scopes, TTL: time.Hour}); !errors.Is(err, agents.ErrVisitorSignIn) {
		t.Fatalf("a visitor where none may write: %v", err)
	}
	// Taking the site off the list ends its sessions, and the key stays.
	w, err := s.PutWidget(ctx, agents.Widget{AccountID: account, Key: "wgt_bbbbbbbbbbbbbbbbbbbbbbbb", Sites: []string{"https://other.example"}, VisitorMessagesPerDay: 100})
	if err != nil || w.Key != widgetKey {
		t.Fatalf("widget = %+v, %v", w, err)
	}
	if _, err := s.PageSession(ctx, "frame"); !errors.Is(err, agents.ErrPageSession) {
		t.Fatalf("a session of a site that went: %v", err)
	}
	if err := s.CloseWidget(ctx, account); err != nil {
		t.Fatal(err)
	}
	if _, err := s.WidgetByKey(ctx, widgetKey); !errors.Is(err, agents.ErrWidgetNotFound) {
		t.Fatalf("a closed widget: %v", err)
	}
}

func TestVisitorSendsItsMessages(t *testing.T) {
	s, pool := widget(t, 2, 100)
	offerChat(t, s)
	ctx := context.Background()
	ada, bob := visit(t, s, "ada"), visit(t, s, "bob")
	c, err := ask(s, ada, "hello")
	if err != nil {
		t.Fatal(err)
	}
	if left := time.Until(c.ExpiresAt); left > 25*time.Hour {
		t.Fatalf("a visitor's conversation is kept for %v", left)
	}
	if got, err := s.PageSession(ctx, "ada"); err != nil || got.ConversationID != c.ID || got.VisitorMessages != 2 {
		t.Fatalf("session = %+v, %v", got, err)
	}
	other, err := ask(s, bob, "hi")
	if err != nil || other.ID == c.ID {
		t.Fatalf("two visitors in one conversation: %v, %v", other.ID, err)
	}
	// Asking again is the same conversation, not another.
	if again, err := ask(s, ada, "hello?"); err != nil || again.ID != c.ID {
		t.Fatalf("again = %v, %v", again.ID, err)
	}
	if err := say(s, c, "more"); err != nil {
		t.Fatal(err)
	}
	if err := say(s, c, "and more"); !errors.Is(err, agents.ErrVisitorSignIn) {
		t.Fatalf("a third message: %v", err)
	}
	// Free, whatever the offer costs, and not a run without a conversation.
	var trials, runs int
	if err := pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE q.trial AND q.max_millicents=0), count(*) FROM agent_run_charge_queue q JOIN agent_runs r ON r.id=q.run_id WHERE r.tenant_id=$1`,
		visitorsTenant).Scan(&trials, &runs); err != nil || runs != 2 || trials != runs {
		t.Fatalf("%d of %d visitor runs are free, %v", trials, runs, err)
	}
	if _, _, err := s.AdmitCustomerRun(ctx, account, visitorsTenant, agents.NewCustomerRun{Agent: "triage", Inputs: json.RawMessage(`{}`)}, api.PlanPro); !errors.Is(err, agents.ErrVisitorSignIn) {
		t.Fatalf("a visitor's run: %v", err)
	}
	// Closing sign-ups stops visitors.
	if err := s.ClosePublicPage(ctx, account); err != nil {
		t.Fatal(err)
	}
	if err := say(s, other, "more"); !errors.Is(err, agents.ErrVisitorSignIn) {
		t.Fatalf("a message while sign-ups are closed: %v", err)
	}
}

func TestVisitorsShareADay(t *testing.T) {
	s, _ := widget(t, 3, 1)
	offerChat(t, s)
	if _, err := ask(s, visit(t, s, "ada"), "hello"); err != nil {
		t.Fatal(err)
	}
	var limit *agents.CustomerLimitError
	if _, err := ask(s, visit(t, s, "bob"), "hello"); !errors.As(err, &limit) || limit.Max != 1 {
		t.Fatalf("past the day's messages: %v", err)
	}
	if got, err := s.PageSession(context.Background(), "bob"); err != nil || got.ConversationID != "" {
		t.Fatalf("a refused message left a conversation: %+v, %v", got, err)
	}
}

func TestVisitorAgentsRememberNothing(t *testing.T) {
	s, _ := widget(t, 3, 100)
	ctx := context.Background()
	names := func() int {
		t.Helper()
		got, err := s.VisitorAgents(ctx, account, goldPlan)
		if err != nil {
			t.Fatal(err)
		}
		return len(got)
	}
	if n := names(); n != 0 {
		t.Fatalf("%d agents without conversations answer visitors", n)
	}
	offerChat(t, s)
	if n := names(); n != 1 {
		t.Fatalf("%d agents answer visitors, want triage", n)
	}
	version, err := s.Version(ctx, account, "triage", 1)
	if err != nil {
		t.Fatal(err)
	}
	version.VersionSpec.Memory = &api.AgentMemory{}
	if _, _, err := s.AddVersion(ctx, account, "triage", version.VersionSpec, 10); err != nil {
		t.Fatal(err)
	}
	if n := names(); n != 0 {
		t.Fatal("an agent with a memory all visitors would share answers them")
	}
	if _, err := ask(s, visit(t, s, "ada"), "hello"); !errors.Is(err, agents.ErrVisitorSignIn) {
		t.Fatalf("a visitor of an agent with a memory: %v", err)
	}
}

// A plan's limits are for one customer, and visitors share a tenant; they take
// no conversation a customer could open, and leave customers half of their day.
func TestVisitorsLeaveRoomForCustomers(t *testing.T) {
	s, _ := widget(t, 3, 100)
	offerChat(t, s)
	ctx := context.Background()
	one := 1
	if err := s.PutPlanAgent(ctx, account, goldPlan, "triage", agents.PlanAgentSpec{MaxConcurrent: &one, MaxRunsPerDay: &one}); err != nil {
		t.Fatal(err)
	}
	limits := agents.ConversationPlanLimits(api.PlanPro)
	limits.Open, limits.Runs.RunsPerDay = 2, 8 // customers may have 1 conversation and start 4 runs, visitors 2
	start := func(tenantID string, chat *agents.CustomerChat) error {
		chat.CheckInputs = func(string) error { return nil }
		_, _, err := s.StartCustomerConversation(ctx, account, tenantID, agents.NewConversation{Agent: "triage", DedupeKey: tenantID + chat.VisitorSession,
			Inputs: json.RawMessage(`{}`), Message: &agents.NewMessage{Content: "hello"}, Limits: limits, Customer: chat})
		return err
	}
	for _, who := range []string{"ada", "bob"} {
		if err := start(visitorsTenant, &agents.CustomerChat{VisitorSession: visit(t, s, who).ID}); err != nil {
			t.Fatalf("visitor %s: %v", who, err)
		}
	}
	if err := start(visitorsTenant, &agents.CustomerChat{VisitorSession: visit(t, s, "eve").ID}); !errors.Is(err, agents.ErrVisitorSignIn) {
		t.Fatalf("visitors past their part of the day: %v", err)
	}
	if err := start(tenant, &agents.CustomerChat{}); err != nil {
		t.Fatalf("a customer after the visitors: %v", err)
	}
}

func TestSuspendedVisitorsStop(t *testing.T) {
	s, pool := widget(t, 2, 100)
	ctx := context.Background()
	visit(t, s, "ada")
	if _, err := pool.Exec(ctx, `UPDATE platform_tenants SET status='suspended' WHERE id=$1`, visitorsTenant); err != nil {
		t.Fatal(err)
	}
	w, err := s.Widget(ctx, account)
	if err != nil || !w.VisitorsSuspended {
		t.Fatalf("widget = %+v, %v", w, err)
	}
	// The seller can still change the rest.
	w.Sites = append(w.Sites, "https://www.shop.example")
	if w, err = s.PutWidget(ctx, w); err != nil || len(w.Sites) != 2 || !w.VisitorsSuspended {
		t.Fatalf("saved = %+v, %v", w, err)
	}
	if _, err := s.PageSession(ctx, "ada"); !errors.Is(err, agents.ErrPageSession) {
		t.Fatalf("a suspended visitor's session: %v", err)
	}
	if _, err := s.StartVisitorSession(ctx, agents.VisitorSession{AccountID: account, Secret: "bob", Site: shop, TTL: time.Hour,
		Scopes: []string{api.ScopePlatformTenantAgentsRead}}); !errors.Is(err, agents.ErrPageSession) {
		t.Fatalf("a new visitor while they are suspended: %v", err)
	}
}
