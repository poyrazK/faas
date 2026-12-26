package agents_test

// ADR-20261224104108 slice 5, against migrated Postgres: a skill sold on the
// marketplace. The handoff is the paid call.
import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	marketstore "github.com/onebox-faas/faas/pkg/state/market"

	"github.com/onebox-faas/faas/pkg/market"
)

const reviewPrice = 250_000 // $2.50

// sellReview publishes the partner agent's "review" skill.
func sellReview(t *testing.T, f *eventFixture, s *marketstore.Store) string {
	t.Helper()
	ctx := t.Context()
	if _, err := s.CreatePublisher(ctx, partnerAccount, "partner-co", "Partner"); err != nil {
		t.Fatal(err)
	}
	p := marketstore.Publication{AccountID: partnerAccount, App: "partner", Name: "contract-review", Kind: market.KindAgent, Skill: "review",
		Content: []byte(`{"title":"Contract review","skill":"review"}`), Price: market.Price{Model: market.PerCall, Millicents: reviewPrice}, FeeBasisPoints: 1500}
	if _, err := s.Publish(ctx, p, f.now); !errors.Is(err, marketstore.ErrSkill) {
		t.Fatalf("sold a skill other accounts cannot reach: %v", err)
	}
	if _, err := f.store.CreateListing(ctx, agentstore.ListingIn{AccountID: partnerAccount, App: "partner", Public: true, MaxConcurrent: 8}); err != nil {
		t.Fatal(err)
	}
	missing := p
	missing.Skill = "translate"
	if _, err := s.Publish(ctx, missing, f.now); !errors.Is(err, marketstore.ErrSkill) {
		t.Fatalf("sold a skill the card does not have: %v", err)
	}
	listed, err := s.Publish(ctx, p, f.now)
	if err != nil {
		t.Fatal(err)
	}
	again := p
	again.Name = "contract-review-2"
	if _, err := s.Publish(ctx, again, f.now); !errors.Is(err, marketstore.ErrSkill) {
		t.Fatalf("two listings sell one skill: %v", err)
	}
	// Buyers enabled this agent's skill, so the listing keeps both.
	other := p
	other.Skill, other.Content = "deploy", []byte(`{"title":"Contract review","skill":"deploy"}`)
	if _, err := s.Publish(ctx, other, f.now); !errors.Is(err, marketstore.ErrSold) {
		t.Fatalf("a listing changed its skill: %v", err)
	}
	return listed.ListingID
}

// payer makes the calling account a member of the organization it pays for.
func payer(t *testing.T, f *eventFixture, org string) {
	t.Helper()
	f.sql(t, `INSERT INTO org_memberships (org_id, account_id, role) VALUES ($1, $2, 'admin')`, org, callbackAccount)
}

// Unpublishing a service does not give its skill away: the allowance of a
// buyer that still has it enabled opens nothing.
func TestUnpublishedSkillIsNotFree(t *testing.T) {
	f, org := newCrossAccountFixture(t)
	payer(t, f, org)
	ctx := t.Context()
	s := marketstore.New(f.pool)
	listing := sellReview(t, f, s)
	if _, err := s.Subscribe(ctx, listing, callbackAccount, org, "", 2*reviewPrice); err != nil {
		t.Fatal(err)
	}
	review := map[string]any{"agent": "partner", "task": "Review the NDA", "skill": "review"}
	refused := func(call string) {
		t.Helper()
		if text := f.call(t, "worker", "handoff", call, review); !strings.Contains(text, "sold on the marketplace") {
			t.Fatalf("%s: %s", call, text)
		}
	}
	if err := s.Unpublish(ctx, partnerAccount, "contract-review"); err != nil {
		t.Fatal(err)
	}
	refused("unpublished")
	if err := s.Suspend(ctx, listing, "review"); err != nil {
		t.Fatal(err)
	}
	if err := s.LiftSuspension(ctx, listing); err != nil {
		t.Fatal(err)
	}
	refused("suspension-lifted")
}

func (f *eventFixture) partnerCompletes(t *testing.T, hid string) {
	t.Helper()
	f.partnerCall(t, "handoff-"+hid, "accept_handoff", "accept-"+hid, map[string]string{"handoff_id": hid})
	handoffID(t, f.partnerCall(t, "handoff-"+hid, "complete_handoff", "done-"+hid, map[string]any{"handoff_id": hid, "result": "Fine."}), "completed")
}

func TestMarketHandoff(t *testing.T) {
	f, org := newCrossAccountFixture(t)
	payer(t, f, org)
	ctx := t.Context()
	s := marketstore.New(f.pool)
	listing := sellReview(t, f, s)
	review := map[string]any{"agent": "partner", "task": "Review the NDA", "skill": "review"}
	refused := func(call, want string, args map[string]any) {
		t.Helper()
		if text := f.call(t, "worker", "handoff", call, args); !strings.Contains(text, want) || strings.Contains(text, `"handoff_id"`) {
			t.Fatalf("%s: %s", call, text)
		}
	}
	balance := func(want marketstore.Balance) {
		t.Helper()
		if got, err := s.Balance(ctx, callbackAccount); err != nil || got != want {
			t.Fatalf("balance %+v, want %+v (%v)", got, want, err)
		}
		if drift, err := s.Drift(ctx, 10); err != nil || len(drift) > 0 {
			t.Fatalf("drift %+v (%v)", drift, err)
		}
	}

	// An allowance of the agent alone does not open a sold skill.
	own, err := f.store.CreateAllowance(ctx, callbackAccount, org, "partner", agentstore.ApprovalNever, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	refused("not-enabled", "sold on the marketplace", review)
	refused("no-skill", "name the skill", map[string]any{"agent": "partner", "task": "x"})
	if _, err := f.store.RevokeAllowance(ctx, org, own.ID, f.now); err != nil {
		t.Fatal(err)
	}

	subscription, err := s.Subscribe(ctx, listing, callbackAccount, org, "", 2*reviewPrice)
	if err != nil {
		t.Fatal(err)
	}
	refused("no-money", "balance", review)
	if _, err := s.GrantCredit(ctx, uuid.NewString(), callbackAccount, "", "test", 10*reviewPrice); err != nil {
		t.Fatal(err)
	}

	// Reserved with the handoff, without a second approval, and charged once.
	first := handoffID(t, f.call(t, "worker", "handoff", "first", review), "pending")
	handoffID(t, f.call(t, "worker", "handoff", "first", review), "pending") // a replay reserves nothing
	balance(marketstore.Balance{Balance: 10 * reviewPrice, Reserved: reviewPrice})
	f.partnerCompletes(t, first)
	for range 2 {
		if _, err := s.SettleJobs(ctx, f.now, 10); err != nil {
			t.Fatal(err)
		}
	}
	balance(marketstore.Balance{Balance: 9 * reviewPrice})
	if call, err := s.Call(ctx, org, first, f.now); err != nil || call.Outcome != "succeeded" || call.ChargedMillicents != reviewPrice {
		t.Fatalf("call %+v (%v)", call, err)
	}
	var charges int
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM agent_task_charges`).Scan(&charges); err != nil || charges != 0 {
		t.Fatalf("%d agent charges beside the marketplace's (%v)", charges, err)
	}

	// A declined handoff is free, and a parallel one stops at the limit.
	second := handoffID(t, f.call(t, "worker", "handoff", "second", review), "pending")
	refused("over-limit", "monthly limit", review)
	f.partnerCall(t, "handoff-"+second, "decline_handoff", "no", map[string]any{"handoff_id": second, "reason": "busy"})
	if call, err := s.Call(ctx, org, second, f.now); err != nil || call.Running || call.ChargedMillicents != 0 {
		t.Fatalf("declined call %+v (%v)", call, err)
	}
	balance(marketstore.Balance{Balance: 9 * reviewPrice})

	// The agent's other skill was never for sale.
	handoffID(t, f.call(t, "worker", "handoff", "free", map[string]any{"agent": "partner", "task": "Deploy", "skill": "deploy"}), "pending")
	balance(marketstore.Balance{Balance: 9 * reviewPrice})

	// Disabling the service ends what enabling it opened.
	third := handoffID(t, f.call(t, "worker", "handoff", "third", review), "pending")
	if err := s.Unsubscribe(ctx, org, subscription); err != nil {
		t.Fatal(err)
	}
	if text := f.call(t, "worker", "get_handoff", "ended", map[string]string{"handoff_id": third}); !strings.Contains(text, `"state":"cancelled"`) {
		t.Fatalf("after the service ended: %s", text)
	}
	if _, err := s.SettleJobs(ctx, f.now, 10); err != nil {
		t.Fatal(err)
	}
	balance(marketstore.Balance{Balance: 9 * reviewPrice})
	refused("after-end", "No such handoff", review)
}

// A mission's budget counts what its handoffs reserve and pay here.
func TestMarketHandoffMissionBudget(t *testing.T) {
	f, org := newCrossAccountFixture(t)
	payer(t, f, org)
	f.h.MissionsReleased = func(context.Context, state.Account, string) bool { return true }
	ctx := t.Context()
	s := marketstore.New(f.pool)
	if _, err := s.Subscribe(ctx, sellReview(t, f, s), callbackAccount, org, "", 10*reviewPrice); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GrantCredit(ctx, uuid.NewString(), callbackAccount, "", "test", 10*reviewPrice); err != nil {
		t.Fatal(err)
	}
	review := map[string]any{"agent": "partner", "task": "Review the NDA", "skill": "review"}
	mission(t, f.call(t, "root", "start_mission", "start", map[string]any{"title": "Audit", "budget_cents": 400}), "open")
	hid := handoffID(t, f.call(t, "root", "handoff", "one", review), "pending")
	f.partnerCompletes(t, hid)
	if _, err := s.SettleJobs(ctx, f.now.Add(time.Second), 10); err != nil {
		t.Fatal(err)
	}
	f.call(t, "root", "handoff", "two", review)
	if b, err := s.Balance(ctx, callbackAccount); err != nil || b != (marketstore.Balance{Balance: 9 * reviewPrice}) {
		t.Fatalf("a $2.50 handoff passed a $4.00 budget with $2.50 spent: %+v (%v)", b, err)
	}
}
