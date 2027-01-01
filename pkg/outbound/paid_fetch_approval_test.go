// adr: 20261231203032

package outbound

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/purchase"
	"github.com/onebox-faas/faas/pkg/state/purchases/purchasestest"
)

// personStore keeps approvals in the test database. answer plays the person:
// it returns a decision, or "" to say nothing.
type personStore struct {
	fakeCapabilityStore
	f      *paidFixture
	until  time.Duration
	asked  []ToolApprovalRequest
	answer func(n int, approval uuid.UUID) string
}

func (s *personStore) RequestApproval(_ context.Context, run AgentRunIdentity, req ToolApprovalRequest) (ToolApproval, error) {
	s.asked = append(s.asked, req)
	until := time.Now().Add(s.until)
	id := purchasestest.Approval(s.f.T, s.f.pool, s.f.account, uuid.MustParse(run.RunID), until)
	return ToolApproval{ID: id.String(), ExpiresAt: until}, nil
}

func (s *personStore) ApprovalDecision(_ context.Context, _ AgentRunIdentity, id string) (string, error) {
	approval := uuid.MustParse(id)
	decision := s.answer(len(s.asked), approval)
	if decision != "" {
		purchasestest.Decide(s.f.T, s.f.pool, approval, s.f.account, decision)
	}
	return decision, nil
}

func (s *personStore) ReleaseApproval(ctx context.Context, _ AgentRunIdentity, id string) error {
	_, err := s.f.pool.Exec(ctx, `UPDATE agent_run_approvals SET released_at=now() WHERE id=$1`, id)
	return err
}

func says(decision string) func(int, uuid.UUID) string {
	return func(int, uuid.UUID) string { return decision }
}

// throughGateway calls paid_fetch as a run does, in the version's mode.
func (f *paidFixture) throughGateway(ctx context.Context, mode, args string, answer func(int, uuid.UUID) string) (string, bool, *personStore, error) {
	f.Helper()
	policy := &api.AgentCapabilityPolicy{Tools: []api.AgentCapabilityTool{{Name: api.AgentCapabilityPaidFetch, Mode: mode}}}
	store := &personStore{fakeCapabilityStore: fakeCapabilityStore{running: true, caps: AgentRunCapabilities{Policy: policy, Plan: api.PlanPro}},
		f: f, until: time.Hour, answer: answer}
	metrics, err := NewCapabilityMetrics(prometheus.NewRegistry())
	if err != nil {
		f.Fatal(err)
	}
	g, err := NewCapabilityGateway(store, []CapabilityTool{f.tool}, metrics)
	if err != nil {
		f.Fatal(err)
	}
	g.ApprovalPoll = time.Millisecond
	res, err := g.handler(capabilityRun{run: f.run, caps: store.caps}, f.tool)(ctx, callRequest(api.AgentCapabilityPaidFetch, args))
	if err != nil {
		return "", true, store, err
	}
	return res.Content[0].(*mcp.TextContent).Text, res.IsError, store, nil
}

func (f *paidFixture) gateway(mode string, answer func(int, uuid.UUID) string, isErr bool, asks int, parts ...string) *personStore {
	f.Helper()
	text, got, store, err := f.throughGateway(f.Context(), mode, weather, answer)
	if err != nil || got != isErr || len(store.asked) != asks {
		f.Fatalf("%q, error %v, asked %d times, %v; want error %v, %d times", text, got, len(store.asked), err, isErr, asks)
	}
	for _, part := range parts {
		if !strings.Contains(text, part) {
			f.Fatalf("%q does not say %q", text, part)
		}
	}
	return store
}

func asksAlways(p *purchase.Policy) { p.AskAbove = 0 }

// The call waits for the person, who reads what it costs and what is left,
// and then it buys.
func TestPaidFetchWaitsForAPerson(t *testing.T) {
	f := newPaidFixture(t, asksAlways)
	store := f.gateway(api.AgentCapabilityAllow, says("approve"), false, 1, "Paid $0.01 to example.com", "sunny")
	f.money(1, 0, 10_000)
	req := store.asked[0]
	if req.Reason != api.AgentRunApprovalReasonPurchase || req.Approver != api.AgentApproverSeller || !strings.Contains(req.ArgumentsSummary, "the user asked for the weather") {
		t.Fatalf("asked %+v", req)
	}
	for _, part := range []string{"Pay $0.01 to example.com on a test network", "ask above", "today for the organization", "this month for the organization"} {
		if !strings.Contains(req.Detail, part) {
			t.Errorf("the person reads %q, without %q", req.Detail, part)
		}
	}
	// The agent's words and the seller's stay out of what Gregale says.
	if strings.Contains(req.Detail, "weather") {
		t.Errorf("the detail quotes untrusted text: %q", req.Detail)
	}
	if store.calls != 1 {
		t.Errorf("%d calls counted", store.calls)
	}
	f.gateway(api.AgentCapabilityAllow, says("approve"), true, 0, "already bought")
}

// A version that approves every call asks once, with the price, although the
// purchase policy would allow it.
func TestPaidFetchApproveModeAsksOnceWithThePrice(t *testing.T) {
	f := newPaidFixture(t, nil)
	store := f.gateway(api.AgentCapabilityApprove, says("approve"), false, 1, "sunny")
	if !strings.Contains(store.asked[0].Detail, "$0.01") || !strings.Contains(store.asked[0].Detail, "agent policy") {
		t.Fatalf("the person reads %q", store.asked[0].Detail)
	}
	f.money(1, 0, 10_000)
}

func TestPaidFetchDeniedIsNotAskedAgain(t *testing.T) {
	f := newPaidFixture(t, asksAlways)
	f.gateway(api.AgentCapabilityAllow, says("deny"), true, 1, "a person said no", "nothing was paid")
	f.gateway(api.AgentCapabilityAllow, says("approve"), true, 0, "a person said no")
	f.money(0, 0, 0)
}

// The seller's price rises while the person decides: the yes was for the old
// one, so the person is asked about the new one.
func TestPaidFetchAsksAgainAboutANewPrice(t *testing.T) {
	f := newPaidFixture(t, asksAlways)
	raise := func(n int, _ uuid.UUID) string {
		if n == 1 {
			f.seller.mu.Lock()
			f.seller.price = "20000"
			f.seller.mu.Unlock()
		}
		return "approve"
	}
	store := f.gateway(api.AgentCapabilityAllow, raise, false, 2, "Paid $0.02")
	if !strings.Contains(store.asked[1].Detail, "$0.02") {
		t.Fatalf("the person reads %q", store.asked[1].Detail)
	}
	f.money(1, 0, 20_000)

	// One that never settles on a price sells nothing.
	g := newPaidFixture(t, asksAlways)
	prices := []string{"11000", "12000", "13000"}
	g.gateway(api.AgentCapabilityAllow, func(n int, _ uuid.UUID) string {
		g.seller.mu.Lock()
		g.seller.price = prices[n-1]
		g.seller.mu.Unlock()
		return "approve"
	}, true, 2, "keeps changing its offer")
	g.money(0, 0, 0)
}

// Outside content that the run read while the person decided drops the yes.
func TestPaidFetchOutsideContentDropsAnApproval(t *testing.T) {
	f := newPaidFixture(t, asksAlways)
	store := f.gateway(api.AgentCapabilityAllow, func(n int, _ uuid.UUID) string {
		if n == 1 {
			tainted(f)
			return "approve"
		}
		return "deny"
	}, true, 2, "a person said no")
	_ = store
	f.money(0, 0, 0)
}

// The process that asked is gone when the person says yes. The next call
// finds the answer and does not ask again.
func TestPaidFetchFindsAnAnswerThatCameLate(t *testing.T) {
	for decision, buys := range map[string]bool{"approve": true, "deny": false} {
		t.Run(decision, func(t *testing.T) {
			f := newPaidFixture(t, asksAlways)
			ctx, cancel := context.WithCancel(t.Context())
			var approval uuid.UUID
			_, _, _, err := f.throughGateway(ctx, api.AgentCapabilityAllow, weather, func(_ int, id uuid.UUID) string {
				approval = id
				cancel()
				return ""
			})
			if err == nil && approval == uuid.Nil {
				t.Fatal("the call did not wait")
			}
			purchasestest.Decide(t, f.pool, approval, f.account, decision)
			if buys {
				f.gateway(api.AgentCapabilityAllow, says("deny"), false, 0, "sunny")
				f.money(1, 0, 10_000)
				return
			}
			f.gateway(api.AgentCapabilityAllow, says("approve"), true, 0, "a person said no")
			f.money(0, 0, 0)
		})
	}
}

// A paused wallet or an ended run stops a purchase that was just approved.
func TestPaidFetchChecksAgainAfterTheYes(t *testing.T) {
	for name, stop := range map[string]string{
		"paused":    `UPDATE agent_payment_connections SET state='paused'`,
		"run ended": `UPDATE agent_runs SET state='succeeded'`,
		"no policy": `UPDATE agent_purchase_policies SET cleared_at=now()`,
	} {
		t.Run(name, func(t *testing.T) {
			f := newPaidFixture(t, asksAlways)
			f.gateway(api.AgentCapabilityAllow, func(int, uuid.UUID) string { f.exec(stop); return "approve" }, true, 1)
			f.money(0, 0, 0)
		})
	}
}
