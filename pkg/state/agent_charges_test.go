package state_test

// adr: 20261222164500 — a finished run of an offered agent is charged once:
// the offer's price when it did its work, nothing while the tenant's plan
// includes it, and nothing when it did not succeed.

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestPgAgentRunCharges(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	account, _ := seedPgAccountAndApp(t, s, ctx)
	tenant, _, err := s.CreatePlatformTenant(ctx, account.ID, "acme", "Acme", 250)
	if err != nil {
		t.Fatal(err)
	}
	store := agents.New(pool)
	if _, _, err := store.CreateAgent(ctx, account.ID, "triage", "", agents.VersionSpec{Harness: agents.Harness{Preset: "codex"},
		PromptTemplate: "go", TimeoutSec: 60}, 5); err != nil {
		t.Fatal(err)
	}
	put := func(price int64) {
		t.Helper()
		if _, _, err := store.PutOffer(ctx, account.ID, "triage", agents.OfferSpec{Title: "Triage", PricingModel: api.AgentPricingPerRun, PriceMillicents: price}, 5); err != nil {
			t.Fatal(err)
		}
	}
	put(500)
	month := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	plan, err := s.CreatePlatformTenantPlan(ctx, state.PlatformTenantPlan{AccountID: account.ID, Name: "gold", Currency: "USD"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.PutPlanAgent(ctx, account.ID, plan.ID, "triage", agents.PlanAgentSpec{IncludedRunsPerMonth: 2}); err != nil {
		t.Fatal(err)
	}
	card, err := s.CreatePlatformTenantRateCardVersion(ctx, state.PlatformTenantRateCardInput{AccountID: account.ID, TenantID: tenant.ID,
		Currency: "USD", EffectiveFrom: month})
	if err != nil {
		t.Fatal(err)
	}
	// The plan starts on the 10th: earlier runs are not included.
	if _, err := s.RecordPlatformTenantPlanAssignment(ctx, state.PlatformTenantPlanAssignment{AccountID: account.ID, TenantID: tenant.ID,
		PlanID: plan.ID, RateCardID: card.ID, EffectiveFrom: month.AddDate(0, 0, 9)}); err != nil {
		t.Fatal(err)
	}
	admit := func() string {
		t.Helper()
		run, _, err := store.AdmitRun(ctx, agents.Admission{AccountID: account.ID, Agent: "triage", TenantID: tenant.ID, Trigger: "api",
			Limits: agents.AdmitLimits{RunsPerDay: 100, QueuedMax: 100, TimeoutMaxSec: 3600, RAMMBMax: 4096}})
		if err != nil {
			t.Fatal(err)
		}
		return run.ID
	}
	finish := func(id, runState, outcome string, at time.Time) string {
		t.Helper()
		if _, err := pool.Exec(ctx, `UPDATE agent_runs SET state = $2, outcome_code = NULLIF($3, ''), finished_at = $4 WHERE id = $1`, id, runState, outcome, at); err != nil {
			t.Fatal(err)
		}
		return id
	}
	day := func(n int) time.Time { return month.AddDate(0, 0, n-1).Add(time.Hour) }
	running := admit()
	want := map[string]struct {
		amount int64
		reason string
	}{
		finish(admit(), "succeeded", "", day(2)):                         {500, "succeeded"},
		finish(admit(), "failed", "output_limit", day(11)):               {0, "not_succeeded"}, // uses no included run
		finish(admit(), "failed", "", day(11)):                           {0, "not_succeeded"}, // the harness exited with an error
		finish(admit(), "succeeded", "", day(12)):                        {0, "included"},
		finish(admit(), "failed", "delivery_failed", day(13)):            {0, "included"}, // it did its work
		finish(admit(), "failed", "delivery_outcome_unknown", day(14)):   {500, "succeeded"},
		finish(admit(), "succeeded", "", day(15)):                        {500, "succeeded"},
		finish(admit(), "cancelled", "", day(16)):                        {0, "not_succeeded"},
		finish(admit(), "succeeded", "", month.AddDate(0, 1, 0)):         {0, "included"}, // a new month
		finish(admit(), "timed_out", "", month.AddDate(0, 1, 0).Add(60)): {0, "not_succeeded"},
	}
	// A later price does not change runs already admitted.
	put(900)

	// Several meterd replicas together charge each run once.
	// A pass that finds another at work charges none, so they go on until all
	// runs are charged.
	var wg sync.WaitGroup
	var charged atomic.Int64
	deadline := time.Now().Add(time.Minute)
	for range 4 {
		wg.Go(func() {
			for charged.Load() < int64(len(want)) && time.Now().Before(deadline) {
				n, err := s.ChargeFinishedAgentRuns(ctx, 2)
				if err != nil {
					t.Error(err)
					return
				}
				charged.Add(int64(n))
			}
		})
	}
	wg.Wait()
	if n := charged.Load(); n != int64(len(want)) {
		t.Fatalf("charged %d runs, want %d", n, len(want))
	}
	if n, err := s.ChargeFinishedAgentRuns(ctx, 100); err != nil || n != 0 {
		t.Fatalf("charged again: %d, %v", n, err)
	}
	got, err := s.ListPlatformTenantAgentCharges(ctx, account.ID, tenant.ID, state.AgentRunChargeFilter{Since: month, Until: month.AddDate(0, 2, 0), Limit: 100})
	if err != nil || len(got) != len(want) {
		t.Fatalf("charges = %+v, %v; want %d", got, err, len(want))
	}
	for i, c := range got {
		if w := want[c.RunID]; c.AmountMillicents != w.amount || c.Reason != w.reason || c.OfferRevision != 1 || c.AgentName != "triage" {
			t.Errorf("charge of %s = %+v, want %+v", c.FinishedAt, c, w)
		}
		if i > 0 && c.FinishedAt.After(got[i-1].FinishedAt) {
			t.Errorf("charges are not newest first at %d", i)
		}
	}
	page, err := s.ListPlatformTenantAgentCharges(ctx, account.ID, tenant.ID, state.AgentRunChargeFilter{Since: month, Until: month.AddDate(0, 2, 0),
		BeforeRun: got[2].RunID, Limit: 2})
	if err != nil || len(page) != 2 || page[0].RunID != got[3].RunID || page[1].RunID != got[4].RunID {
		t.Fatalf("page after %s = %+v, %v", got[2].RunID, page, err)
	}

	// A spend cap's next check sees a new charge, and nothing without one.
	changed := func(from, since time.Time) bool {
		t.Helper()
		got, err := s.PlatformTenantUsageChangedSince(ctx, account.ID, tenant.ID, from, since)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if hour := time.Hour; !changed(month, time.Now().Add(-hour)) || changed(month, time.Now().Add(hour)) || changed(month.AddDate(0, 3, 0), time.Now().Add(-hour)) {
		t.Fatal("spend cap checks do not follow agent charges")
	}

	// The running run is charged, at its own revision's price, once it finishes.
	finish(running, "succeeded", "", day(20))
	if n, err := s.ChargeFinishedAgentRuns(ctx, 100); err != nil || n != 1 {
		t.Fatalf("late run charged %d, %v", n, err)
	}
	if _, _, err := s.WaiveAgentRunCharge(ctx, account.ID, tenant.ID, uuid.NewString(), "x"); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("waive of an unknown run: %v", err)
	}
	if _, _, err := s.WaiveAgentRunCharge(ctx, account.ID, uuid.NewString(), running, "x"); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("waive through another tenant: %v", err)
	}
	for id, w := range want {
		if w.amount == 0 {
			if _, _, err := s.WaiveAgentRunCharge(ctx, account.ID, tenant.ID, id, "x"); !errors.Is(err, state.ErrAgentRunChargeFree) {
				t.Fatalf("waive of a free run: %v", err)
			}
			break
		}
	}
	waived, created, err := s.WaiveAgentRunCharge(ctx, account.ID, tenant.ID, running, "bad answer")
	if err != nil || !created || waived.Waiver == nil || waived.Waiver.Reason != "bad answer" || waived.Waiver.CreditGrantID != "" || waived.AmountMillicents != 500 {
		t.Fatalf("waiver = %+v %v, %v", waived, created, err)
	}
	again, created, err := s.WaiveAgentRunCharge(ctx, account.ID, tenant.ID, running, "other")
	if err != nil || created || again.Waiver == nil || again.Waiver.Reason != "bad answer" {
		t.Fatalf("second waiver = %+v %v, %v", again, created, err)
	}

	// The month's statement would bill the three paid runs left.
	statement, err := s.PlanPlatformTenantStatement(ctx, account.ID, tenant.ID, month, month.AddDate(0, 1, 0))
	if err != nil || len(statement.AgentRunDelta) != 1 || statement.AgentRunDelta[0].Runs != 3 || statement.AgentRunDelta[0].PriceMillicents != 500 ||
		!statement.AgentRunDelta[0].WindowStart.Equal(day(2)) || !statement.AgentRunDelta[0].WindowEnd.Equal(day(15).Add(time.Minute)) {
		t.Fatalf("agent runs to bill = %+v, %v", statement.AgentRunDelta, err)
	}
	// Customer 360 counts what runs charged, waivers left out.
	runs, err := s.Customer360TenantAgentRuns(ctx, account.ID, tenant.ID, month, month.AddDate(0, 1, 0))
	if err != nil || len(runs) != 1 || runs[0].ChargedMillicents != 1500 {
		t.Fatalf("customer 360 agent runs = %+v, %v", runs, err)
	}
}

// A usage-priced run is charged what it used, never past the maximum it was
// admitted with, and nothing when Gregale ended it.
func TestPgAgentUsageCharges(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	account, _ := seedPgAccountAndApp(t, s, ctx)
	tenant, _, err := s.CreatePlatformTenant(ctx, account.ID, "acme", "Acme", 250)
	if err != nil {
		t.Fatal(err)
	}
	store := agents.New(pool)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	const gbHour, budget = 1024 * 3_600_000, 100_000
	if _, _, err := store.CreateAgent(ctx, account.ID, "triage", "", agents.VersionSpec{Harness: agents.Harness{Preset: "codex"},
		PromptTemplate: "go", TimeoutSec: 60, RAMMB: 1024, AIBudgetMillicents: budget}, 5); err != nil {
		t.Fatal(err)
	}
	offer := func(failed bool) agents.Offer {
		t.Helper()
		spec := agents.OfferSpec{Title: "Triage", PricingModel: api.AgentPricingUsage, ModelKey: api.AgentModelKeySeller,
			AIMarkupBasisPoints: 2_000, ComputeMillicentsPerGBHour: 60_000, ChargeFailedRuns: failed}
		out, _, err := store.PutOffer(ctx, account.ID, "triage", spec, 5)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	const most = budget*12/10 + 1_008 // 1,024 + 8 MB for 60 seconds, rounded
	month := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	type run struct {
		state, outcome string
		exited         bool
		ai, mbMs       int64
	}
	sell := func(r run) string {
		t.Helper()
		admitted, _, err := store.AdmitRun(ctx, agents.Admission{AccountID: account.ID, Agent: "triage", TenantID: tenant.ID, Trigger: "api",
			Limits: agents.AdmitLimits{RunsPerDay: 100, QueuedMax: 100, TimeoutMaxSec: 3600, RAMMBMax: 4096}})
		if err != nil {
			t.Fatal(err)
		}
		if r.ai > 0 {
			exec(`INSERT INTO agent_run_ai_spend (run_id, account_id, spent_millicents, calls) VALUES ($1, $2, $3, 1)`, admitted.ID, account.ID, r.ai)
		}
		if r.mbMs > 0 {
			exec(`INSERT INTO agent_run_usage (run_id, account_id, method, samples, expected_samples, measured_ms, paused_ms, private_mb_ms,
				unpaused_private_mb_ms, billable_mb_ms, peak_private_mb, cold_boot) VALUES ($1, $2, 1, 1, 1, 1, 0, 1, 1, $3, 1, true)`, admitted.ID, account.ID, r.mbMs)
		}
		var exit *int
		if r.exited {
			exit = new(int)
		}
		exec(`UPDATE agent_runs SET state = $2, outcome_code = NULLIF($3, ''), exit_code = $4, finished_at = $5 WHERE id = $1`,
			admitted.ID, r.state, r.outcome, exit, month.Add(time.Hour))
		return admitted.ID
	}
	type charge struct {
		amount int64
		reason string
		capped bool
	}
	want := map[string]charge{}
	first := offer(true)
	if first.MaxRunMillicents == nil || *first.MaxRunMillicents != most {
		t.Fatalf("maximum = %v, want %d", first.MaxRunMillicents, most)
	}
	const gb = gbHour / 60 // a GB for a minute: 1,000 millicents
	want[sell(run{"succeeded", "", true, 10_000, gb})] = charge{13_000, "succeeded", false}
	want[sell(run{"succeeded", "", true, 0, 0})] = charge{0, "succeeded", false} // no usage was recorded
	want[sell(run{"succeeded", "", true, budget + 100, gb})] = charge{most, "succeeded", true}
	want[sell(run{"failed", "delivery_failed", true, 10_000, 0})] = charge{12_000, "succeeded", false}
	want[sell(run{"failed", "", true, 10_000, gb})] = charge{13_000, "unsuccessful", false}
	want[sell(run{"timed_out", "", true, 10_000, 0})] = charge{12_000, "unsuccessful", false}
	want[sell(run{"cancelled", "cancelled", false, 0, 0})] = charge{0, "not_succeeded", false} // never started
	want[sell(run{"failed", "lease_lost", false, 10_000, gb})] = charge{0, "platform_fault", false}
	want[sell(run{"failed", "invalid_result", true, 10_000, 0})] = charge{12_000, "unsuccessful", false}
	want[sell(run{"failed", "invalid_result", false, 10_000, 0})] = charge{0, "platform_fault", false}
	offer(false)
	want[sell(run{"failed", "", true, 10_000, gb})] = charge{0, "not_succeeded", false}
	own := offer(true)
	want[sell(run{"succeeded", "", true, 10_000, gb})] = charge{1_000, "succeeded", false} // the customer paid its provider

	// A run waits while one of its model calls can still settle.
	waiting := sell(run{"succeeded", "", true, 10_000, 0})
	exec(`INSERT INTO agent_run_ai_reservations (lease_id, run_id, reserved_millicents, expires_at) VALUES ('l', $1, 5, now() + interval '1 hour')`, waiting)
	// The last offer is on the customer's own key; admitting such a run needs
	// a stored key and an integration, which charging does not read.
	exec(`UPDATE agent_offer_revisions SET model_key = 'customer', ai_markup_basis_points = 0 WHERE revision = $1`, own.Revision)
	if n, err := s.ChargeFinishedAgentRuns(ctx, 100); err != nil || n != len(want) {
		t.Fatalf("charged %d, %v; want %d", n, err, len(want))
	}
	exec(`UPDATE agent_run_ai_reservations SET expires_at = now() - interval '1 second'`)
	// adr: 20261223121730 — a call of a lost gateway host still settles from its lease.
	lease := uuid.NewString()
	exec(`INSERT INTO outbound_integrations (id, account_id, name, origin, token_hash, rate_per_second, burst, max_in_flight, request_timeout_ms)
		VALUES ($1, $2, 'llm', 'https://api.openai.com', sha256('t'), 1, 1, 1, 1000)`, lease, account.ID)
	exec(`INSERT INTO outbound_admission_leases (lease_id, integration_id, expires_at, ai_call) VALUES ($1, $1, now(), '{}')`, lease)
	exec(`UPDATE agent_run_ai_reservations SET lease_id = $1`, lease)
	if n, err := s.ChargeFinishedAgentRuns(ctx, 100); err != nil || n != 0 {
		t.Fatalf("charged %d before the lost call settled, %v", n, err)
	}
	exec(`DELETE FROM outbound_admission_leases`)
	if n, err := s.ChargeFinishedAgentRuns(ctx, 100); err != nil || n != 1 {
		t.Fatalf("charged %d once the call lapsed, %v", n, err)
	}
	want[waiting] = charge{0, "succeeded", false} // the last offer runs on the customer's key

	got, err := s.ListPlatformTenantAgentCharges(ctx, account.ID, tenant.ID, state.AgentRunChargeFilter{Since: month, Until: month.AddDate(0, 1, 0), Limit: 100})
	if err != nil || len(got) != len(want) {
		t.Fatalf("charges = %+v, %v; want %d", got, err, len(want))
	}
	totals := map[int]int64{}
	for _, c := range got {
		if w := want[c.RunID]; c.Usage == nil || (charge{c.AmountMillicents, c.Reason, c.Usage.Capped}) != w {
			t.Errorf("charge = %+v (usage %+v), want %+v", c, c.Usage, w)
		}
		totals[c.OfferRevision] += c.AmountMillicents
	}
	// One statement line per revision, at no unit price, for the total.
	plan, err := s.PlanPlatformTenantStatement(ctx, account.ID, tenant.ID, month, month.AddDate(0, 1, 0))
	if err != nil || len(plan.AgentRunDelta) != 2 {
		t.Fatalf("agent runs to bill = %+v, %v", plan.AgentRunDelta, err)
	}
	for _, line := range plan.AgentRunDelta {
		if line.PriceMillicents != 0 || line.AmountMillicents != totals[line.OfferRevision] {
			t.Errorf("statement line = %+v, want a total of %d", line, totals[line.OfferRevision])
		}
	}
}

// A free run is charged nothing when it would have been charged, gives its
// place back when it would not, and leaves the plan's included runs alone.
func TestPgAgentTrialCharges(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	account, _ := seedPgAccountAndApp(t, s, ctx)
	tenant, _, err := s.CreatePlatformTenant(ctx, account.ID, "acme", "Acme", 250)
	if err != nil {
		t.Fatal(err)
	}
	store := agents.New(pool)
	if _, _, err := store.CreateAgent(ctx, account.ID, "triage", "", agents.VersionSpec{Harness: agents.Harness{Preset: "codex"},
		PromptTemplate: "go", TimeoutSec: 60}, 5); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.PutOffer(ctx, account.ID, "triage", agents.OfferSpec{Title: "Triage", PricingModel: api.AgentPricingPerRun, PriceMillicents: 500, TrialRuns: 2}, 5); err != nil {
		t.Fatal(err)
	}
	month := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	plan, err := s.CreatePlatformTenantPlan(ctx, state.PlatformTenantPlan{AccountID: account.ID, Name: "gold", Currency: "USD"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.PutPlanAgent(ctx, account.ID, plan.ID, "triage", agents.PlanAgentSpec{IncludedRunsPerMonth: 1}); err != nil {
		t.Fatal(err)
	}
	card, err := s.CreatePlatformTenantRateCardVersion(ctx, state.PlatformTenantRateCardInput{AccountID: account.ID, TenantID: tenant.ID, Currency: "USD", EffectiveFrom: month})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecordPlatformTenantPlanAssignment(ctx, state.PlatformTenantPlanAssignment{AccountID: account.ID, TenantID: tenant.ID,
		PlanID: plan.ID, RateCardID: card.ID, EffectiveFrom: month}); err != nil {
		t.Fatal(err)
	}
	for i, step := range []struct {
		state, reason string
		amount        int64
	}{{"failed", "not_succeeded", 0}, {"succeeded", "trial", 0}, {"succeeded", "trial", 0}, {"succeeded", "included", 0}, {"succeeded", "succeeded", 500}} {
		run, _, err := store.AdmitRun(ctx, agents.Admission{AccountID: account.ID, Agent: "triage", TenantID: tenant.ID, Trigger: "api",
			Limits: agents.AdmitLimits{RunsPerDay: 100, QueuedMax: 100, TimeoutMaxSec: 3600, RAMMBMax: 4096}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `UPDATE agent_runs SET state = $2, finished_at = $3 WHERE id = $1`, run.ID, step.state, month.Add(time.Duration(i+1)*time.Hour)); err != nil {
			t.Fatal(err)
		}
		if n, err := s.ChargeFinishedAgentRuns(ctx, 10); err != nil || n != 1 {
			t.Fatalf("run %d: charged %d, %v", i+1, n, err)
		}
		got, err := s.ListPlatformTenantAgentCharges(ctx, account.ID, tenant.ID, state.AgentRunChargeFilter{Since: month, Until: month.AddDate(0, 1, 0), Limit: 1})
		if err != nil || len(got) != 1 || got[0].RunID != run.ID || got[0].Reason != step.reason || got[0].AmountMillicents != step.amount {
			t.Fatalf("run %d: charge = %+v, %v; want %s %d", i+1, got, err, step.reason, step.amount)
		}
	}
}

// Of a conversation that is charged once, the first message that succeeds
// pays, and an included run covers a whole conversation.
func TestPgConversationIsChargedOnce(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	owner, _ := seedPgAccountAndApp(t, s, ctx)
	account := owner.ID
	tenant, _, err := s.CreatePlatformTenant(ctx, account, "acme", "Acme", 250)
	if err != nil {
		t.Fatal(err)
	}
	store := agents.New(pool)
	if _, _, err := store.CreateAgent(ctx, account, "triage", "", agents.VersionSpec{Harness: agents.Harness{Preset: "codex"},
		PromptTemplate: "go", TimeoutSec: 60}, 5); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.PutOffer(ctx, account, "triage", agents.OfferSpec{Title: "Triage", PricingModel: api.AgentPricingPerRun, PriceMillicents: 500,
		InputSchema: `{"type":"object"}`, CustomerStart: true, Chat: true, ChatPricing: api.AgentChatPerConversation, ChatMessagesMax: 10}, 5); err != nil {
		t.Fatal(err)
	}
	limits := agents.ConversationPlanLimits(api.PlanPro)
	chat, _, err := store.StartConversation(ctx, agents.NewConversation{AccountID: account, Agent: "triage", TenantID: tenant.ID, Limits: limits})
	if err != nil {
		t.Fatal(err)
	}
	month := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	for i, step := range []struct {
		state, reason string
		amount        int64
	}{{"failed", "not_succeeded", 0}, {"succeeded", "succeeded", 500}, {"failed", "not_succeeded", 0}, {"succeeded", "conversation", 0}} {
		msg, _, err := store.SendMessage(ctx, account, chat.ID, agents.NewMessage{Content: "hi"}, limits)
		if err != nil || msg.RunID == "" {
			t.Fatalf("message %d = %+v, %v", i+1, msg, err)
		}
		if _, err := pool.Exec(ctx, `UPDATE agent_runs SET state = $2, finished_at = $3 WHERE id = $1`, msg.RunID, step.state, month.Add(time.Duration(i+1)*time.Hour)); err != nil {
			t.Fatal(err)
		}
		if n, err := s.ChargeFinishedAgentRuns(ctx, 10); err != nil || n != 1 {
			t.Fatalf("message %d: charged %d, %v", i+1, n, err)
		}
		got, err := s.ListPlatformTenantAgentCharges(ctx, account, tenant.ID, state.AgentRunChargeFilter{Since: month, Until: month.AddDate(0, 1, 0), Limit: 1})
		if err != nil || len(got) != 1 || got[0].RunID != msg.RunID || got[0].Reason != step.reason || got[0].AmountMillicents != step.amount {
			t.Fatalf("message %d: charge = %+v, %v; want %s %d", i+1, got, err, step.reason, step.amount)
		}
	}
}
