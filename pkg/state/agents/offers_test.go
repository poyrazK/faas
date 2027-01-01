package agents_test

// adr: 20261222164500 — a seller offers an agent at a price per run; a
// tenant's run records the offer revision it was admitted under and waits
// for its charge.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

// adr: 20261230092924 — a version keeps its offer as JSON. One from before the
// choice about failed checks still follows ChargeFailedRuns, and keeps its
// digest: a redeploy of an unchanged agent would otherwise make a new version.
func TestStoredOfferWithoutFailedChecks(t *testing.T) {
	for _, runs := range []bool{false, true} {
		var old agents.OfferSpec
		if err := json.Unmarshal(fmt.Appendf(nil, `{"PricingModel":"usage","ChargeFailedRuns":%t}`, runs), &old); err != nil || old.ChargesFailedChecks() != runs {
			t.Errorf("failed runs %t: charges failed checks %t, %v", runs, old.ChargesFailedChecks(), err)
		}
		raw, err := json.Marshal(agents.VersionSpec{Offer: &old})
		if err != nil || strings.Contains(string(raw), "FailedChecks") {
			t.Errorf("the version's content changed: %s, %v", raw, err)
		}
		old.FailedChecks = agents.FailedChecksFree
		if raw, err = json.Marshal(old); err != nil || !strings.Contains(string(raw), `"FailedChecks":"free"`) || old.ChargesFailedChecks() {
			t.Errorf("an explicit choice was lost: %s, %v", raw, err)
		}
	}
}

func offer(price int64) agents.OfferSpec {
	return agents.OfferSpec{Title: "Triage", PricingModel: api.AgentPricingPerRun, PriceMillicents: price}
}

func offered(t *testing.T) (*agents.Store, *pgxpool.Pool) {
	t.Helper()
	pool := open(t)
	s := agents.New(pool)
	for _, name := range []string{"triage", "report"} {
		if _, _, err := s.CreateAgent(context.Background(), account, name, "", spec(), 5); err != nil {
			t.Fatal(err)
		}
	}
	return s, pool
}

func TestAgentOfferRevisions(t *testing.T) {
	s, _ := offered(t)
	ctx := context.Background()
	if _, err := s.Offer(ctx, account, "triage"); !errors.Is(err, agents.ErrOfferNotFound) {
		t.Fatalf("no offer yet: %v", err)
	}
	first, version, err := s.PutOffer(ctx, account, "triage", offer(500), 1)
	if err != nil || first.Revision != 1 || first.AgentName != "triage" || version.Version != 1 {
		t.Fatalf("first offer = %+v %d, %v", first, version.Version, err)
	}
	if same, _, err := s.PutOffer(ctx, account, "triage", offer(500), 1); err != nil || same.Revision != 1 {
		t.Fatalf("an unchanged offer = %+v, %v; want revision 1", same, err)
	}
	if next, _, err := s.PutOffer(ctx, account, "triage", offer(700), 1); err != nil || next.Revision != 2 || next.PriceMillicents != 700 {
		t.Fatalf("revised offer = %+v, %v", next, err)
	}
	var limit *agents.LimitError
	if _, _, err := s.PutOffer(ctx, account, "report", offer(1), 1); !errors.As(err, &limit) || limit.Limit != "AgentOffersPerAccount" {
		t.Fatalf("offer limit: %v", err)
	}
	missing := offer(1)
	missing.Version = 9
	if _, _, err := s.PutOffer(ctx, account, "triage", missing, 5); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("offer of a version that does not exist: %v", err)
	}
	if _, _, err := s.PutOffer(ctx, other, "triage", offer(1), 5); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("offer of another account's agent: %v", err)
	}
	if list, err := s.Offers(ctx, account); err != nil || len(list) != 1 || list[0].Revision != 2 {
		t.Fatalf("offers = %+v, %v", list, err)
	}
	if err := s.WithdrawOffer(ctx, account, "triage"); err != nil {
		t.Fatal(err)
	}
	if err := s.WithdrawOffer(ctx, account, "triage"); !errors.Is(err, agents.ErrOfferNotFound) {
		t.Fatalf("second withdrawal: %v", err)
	}
	if list, err := s.Offers(ctx, account); err != nil || len(list) != 0 {
		t.Fatalf("offers after withdrawal = %+v, %v", list, err)
	}
	// Offering it again continues the revisions, even at the last price.
	if again, _, err := s.PutOffer(ctx, account, "triage", offer(700), 1); err != nil || again.Revision != 3 {
		t.Fatalf("offered again = %+v, %v", again, err)
	}
}

func TestClaudeCodeAgentsAreNotOfferable(t *testing.T) {
	s, _ := offered(t)
	ctx := context.Background()
	claude := spec()
	claude.Harness.Preset = api.AgentPresetClaudeCode
	if _, _, err := s.PutOffer(ctx, account, "triage", offer(500), 5); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AddVersion(ctx, account, "triage", claude, 5); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.PutOffer(ctx, account, "triage", offer(600), 5); !errors.Is(err, agents.ErrPresetNotOfferable) {
		t.Fatalf("offer of a claude-code agent: %v", err)
	}
	// The offer follows the latest version, which now cannot be sold.
	run := agents.Admission{AccountID: account, Agent: "triage", TenantID: tenant, Trigger: "api", Limits: roomy}
	if _, _, err := s.AdmitRun(ctx, run); !errors.Is(err, agents.ErrPresetNotOfferable) {
		t.Fatalf("tenant run on claude-code: %v", err)
	}
	pinned := offer(600)
	pinned.Version = 1
	if _, _, err := s.PutOffer(ctx, account, "triage", pinned, 5); err != nil {
		t.Fatal(err)
	}
	if got := admit(t, s, agents.Admission{TenantID: tenant}); got.AgentVersion != 1 {
		t.Fatalf("tenant run uses version %d, want the offer's 1", got.AgentVersion)
	}
	// The seller's own run is not under the offer.
	if got := admit(t, s, agents.Admission{}); got.AgentVersion != 2 {
		t.Fatalf("own run uses version %d, want the latest", got.AgentVersion)
	}
}

func TestOfferedRunsWaitForTheirCharge(t *testing.T) {
	s, pool := offered(t)
	ctx := context.Background()
	admission := func(id string) (revision *int, queued bool) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT offer_revision, EXISTS (SELECT 1 FROM agent_run_charge_queue q WHERE q.run_id = r.id)
			FROM agent_runs r WHERE id = $1`, id).Scan(&revision, &queued); err != nil {
			t.Fatal(err)
		}
		return revision, queued
	}
	if rev, queued := admission(admit(t, s, agents.Admission{TenantID: tenant}).ID); rev != nil || queued {
		t.Fatalf("run before the offer: revision %v, queued %v", rev, queued)
	}
	for _, price := range []int64{500, 700} {
		if _, _, err := s.PutOffer(ctx, account, "triage", offer(price), 5); err != nil {
			t.Fatal(err)
		}
	}
	if rev, queued := admission(admit(t, s, agents.Admission{TenantID: tenant}).ID); rev == nil || *rev != 2 || !queued {
		t.Fatalf("tenant run: revision %v, queued %v", rev, queued)
	}
	if rev, queued := admission(admit(t, s, agents.Admission{}).ID); rev != nil || queued {
		t.Fatalf("the seller's own run: revision %v, queued %v", rev, queued)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO platform_tenant_rate_cards (account_id, platform_tenant_id, currency, effective_from)
		VALUES ($1, $2, 'EUR', now() - interval '1 hour')`, account, tenant); err != nil {
		t.Fatal(err)
	}
	run := agents.Admission{AccountID: account, Agent: "triage", TenantID: tenant, Trigger: "api", Limits: roomy}
	if _, _, err := s.AdmitRun(ctx, run); !errors.Is(err, agents.ErrTenantCurrency) {
		t.Fatalf("run of a tenant billed in EUR: %v", err)
	}
	if err := s.WithdrawOffer(ctx, account, "triage"); err != nil {
		t.Fatal(err)
	}
	if rev, queued := admission(admit(t, s, agents.Admission{TenantID: tenant}).ID); rev != nil || queued {
		t.Fatalf("run after withdrawal: revision %v, queued %v", rev, queued)
	}
}

func TestPlanAgents(t *testing.T) {
	s, pool := offered(t)
	ctx := context.Background()
	const usd, eur = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa", "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
	if _, err := pool.Exec(ctx, `INSERT INTO platform_tenant_plans (id, account_id, currency) VALUES ($1, $3, 'USD'), ($2, $3, 'EUR')`, usd, eur, account); err != nil {
		t.Fatal(err)
	}
	for _, included := range []int64{10, 25} {
		if err := s.PutPlanAgent(ctx, account, usd, "triage", agents.PlanAgentSpec{IncludedRunsPerMonth: included}); err != nil {
			t.Fatal(err)
		}
	}
	if list, err := s.PlanAgents(ctx, account, usd); err != nil || len(list) != 1 || list[0].AgentName != "triage" || list[0].IncludedRunsPerMonth != 25 {
		t.Fatalf("plan agents = %+v, %v", list, err)
	}
	for name, tc := range map[string]struct {
		account, plan, agent string
		want                 error
	}{
		"plan in EUR":       {account, eur, "triage", agents.ErrTenantCurrency},
		"another account's": {other, usd, "triage", agents.ErrPlanNotFound},
		"not an id":         {account, "gold", "triage", agents.ErrPlanNotFound},
		"unknown agent":     {account, usd, "nobody", agents.ErrNotFound},
	} {
		if err := s.PutPlanAgent(ctx, tc.account, tc.plan, tc.agent, agents.PlanAgentSpec{IncludedRunsPerMonth: 1}); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", name, err, tc.want)
		}
	}
	if err := s.DeletePlanAgent(ctx, account, usd, "triage"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeletePlanAgent(ctx, account, usd, "triage"); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("second delete: %v", err)
	}
}
