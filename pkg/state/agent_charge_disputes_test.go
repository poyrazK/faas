package state_test

// adr: 20261230092924: what a run costs whose outcome checks failed, and a
// customer's dispute of a charge.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

// soldRuns sells runs of one agent to one tenant.
type soldRuns struct {
	t               *testing.T
	ctx             context.Context
	s               *state.PgStore
	pool            *pgxpool.Pool
	store           *agents.Store
	account, tenant string
}

func newSoldRuns(t *testing.T) soldRuns {
	t.Helper()
	s, pool, ctx := pgStoreWithPool(t)
	account, _ := seedPgAccountAndApp(t, s, ctx)
	tenant, _, err := s.CreatePlatformTenant(ctx, account.ID, "acme", "Acme", 250)
	if err != nil {
		t.Fatal(err)
	}
	r := soldRuns{t: t, ctx: ctx, s: s, pool: pool, store: agents.New(pool), account: account.ID, tenant: tenant.ID}
	if _, _, err := r.store.CreateAgent(ctx, account.ID, "triage", "", agents.VersionSpec{Harness: agents.Harness{Preset: "codex"},
		PromptTemplate: "go", TimeoutSec: 60, RAMMB: 1024, AIBudgetMillicents: 100_000}, 5); err != nil {
		t.Fatal(err)
	}
	return r
}

func (r soldRuns) exec(sql string, args ...any) {
	r.t.Helper()
	if _, err := r.pool.Exec(r.ctx, sql, args...); err != nil {
		r.t.Fatal(err)
	}
}

func (r soldRuns) offer(spec agents.OfferSpec) {
	r.t.Helper()
	spec.Title, spec.ModelKey = "Triage", api.AgentModelKeySeller
	saved, _, err := r.store.PutOffer(r.ctx, r.account, "triage", spec, 5)
	if err != nil || saved.FailedChecks != spec.FailedChecks {
		r.t.Fatalf("offer = %+v, %v; want failed checks %q", saved, err, spec.FailedChecks)
	}
}

// sell finishes a run that spent ai millicents on models.
func (r soldRuns) sell(runState, outcome string, ai int64, finished time.Time) string {
	r.t.Helper()
	run, _, err := r.store.AdmitRun(r.ctx, agents.Admission{AccountID: r.account, Agent: "triage", TenantID: r.tenant, Trigger: "api",
		Limits: agents.AdmitLimits{RunsPerDay: 100, QueuedMax: 100, TimeoutMaxSec: 3600, RAMMBMax: 4096}})
	if err != nil {
		r.t.Fatal(err)
	}
	if ai > 0 {
		r.exec(`INSERT INTO agent_run_ai_spend (run_id, account_id, spent_millicents, calls) VALUES ($1, $2, $3, 1)`, run.ID, r.account, ai)
	}
	r.exec(`UPDATE agent_runs SET state = $2, outcome_code = NULLIF($3, ''), exit_code = 0, finished_at = $4 WHERE id = $1`, run.ID, runState, outcome, finished)
	return run.ID
}

func (r soldRuns) charge(want int) {
	r.t.Helper()
	if n, err := r.s.ChargeFinishedAgentRuns(r.ctx, 100); err != nil || n != want {
		r.t.Fatalf("charged %d, %v; want %d", n, err, want)
	}
}

func TestPgAgentFailedCheckCharges(t *testing.T) {
	r := newSoldRuns(t)
	const failed, unavailable = api.AgentOutcomeCheckFailedCode, api.AgentOutcomeCheckUnavailableCode
	month := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	at := month.Add(time.Hour)
	usage := func(runs, checks bool) agents.OfferSpec {
		said := agents.FailedChecksFree
		if checks {
			said = agents.FailedChecksCharged
		}
		return agents.OfferSpec{PricingModel: api.AgentPricingUsage, AIMarkupBasisPoints: 2_000, ChargeFailedRuns: runs, FailedChecks: said}
	}
	type charge struct {
		amount int64
		reason string
		usage  bool
		capped bool
	}
	want := map[string]charge{}
	sell := func(runState, outcome string, ai int64, w charge) string {
		id := r.sell(runState, outcome, ai, at)
		want[id] = w
		return id
	}

	r.offer(agents.OfferSpec{PricingModel: api.AgentPricingPerRun, PriceMillicents: 15_000})
	sell("failed", failed, 10_000, charge{0, "not_succeeded", false, false})
	r.offer(agents.OfferSpec{PricingModel: api.AgentPricingPerRun, PriceMillicents: 15_000, AIMarkupBasisPoints: 2_000, FailedChecks: agents.FailedChecksCharged})
	sell("succeeded", "", 10_000, charge{15_000, "succeeded", false, false})
	sell("failed", failed, 10_000, charge{12_000, "unsuccessful", true, false})
	sell("failed", failed, 5_000, charge{6_000, "unsuccessful", true, false})
	sell("failed", failed, 50_000, charge{15_000, "unsuccessful", true, true}) // never more than a success
	sell("failed", failed, 0, charge{0, "not_succeeded", false, false})
	sell("failed", "", 10_000, charge{0, "not_succeeded", false, false}) // the choice is about checks only
	sell("failed", unavailable, 10_000, charge{0, "platform_fault", false, false})
	perRunWaits := sell("failed", failed, 10_000, charge{12_000, "unsuccessful", true, false})
	r.offer(usage(true, false))
	sell("failed", failed, 10_000, charge{0, "not_succeeded", true, false})
	sell("failed", "", 10_000, charge{12_000, "unsuccessful", true, false})
	r.offer(usage(false, true))
	sell("failed", failed, 10_000, charge{12_000, "unsuccessful", true, false})
	sell("failed", "", 10_000, charge{0, "not_succeeded", true, false})
	// Unsaid, as in an offer from before the choice, follows charge_failed_runs.
	r.offer(agents.OfferSpec{PricingModel: api.AgentPricingUsage, AIMarkupBasisPoints: 2_000, ChargeFailedRuns: true})
	sell("failed", failed, 10_000, charge{12_000, "unsuccessful", true, false})

	// A call that can still settle changes only what usage is charged.
	r.exec(`INSERT INTO agent_run_ai_reservations (lease_id, run_id, reserved_millicents, expires_at)
		SELECT id::text, id, 5, now() + interval '1 hour' FROM agent_runs WHERE id = $1 OR (state = 'succeeded' AND offer_revision = 2)`, perRunWaits)
	r.charge(len(want) - 1)
	r.exec(`UPDATE agent_run_ai_reservations SET expires_at = now() - interval '1 second'`)
	r.charge(1)

	got, err := r.s.ListPlatformTenantAgentCharges(r.ctx, r.account, r.tenant, state.AgentRunChargeFilter{Since: month, Until: month.AddDate(0, 1, 0), Limit: 100})
	if err != nil || len(got) != len(want) {
		t.Fatalf("charges = %+v, %v; want %d", got, err, len(want))
	}
	totals := map[int]map[int64]int64{}
	for _, c := range got {
		w := want[c.RunID]
		if g := (charge{c.AmountMillicents, c.Reason, c.Usage != nil, c.Usage != nil && c.Usage.Capped}); g != w {
			t.Errorf("revision %d: charge = %+v, want %+v", c.OfferRevision, g, w)
		}
		if c.AmountMillicents == 0 {
			continue
		}
		var price int64
		if c.Reason == state.AgentRunChargeSucceeded {
			price = 15_000
		}
		if totals[c.OfferRevision] == nil {
			totals[c.OfferRevision] = map[int64]int64{}
		}
		totals[c.OfferRevision][price] += c.AmountMillicents
	}
	// The per-run revision has a line for its successes at their price and one
	// for what its failures used, and the drafted statement agrees.
	plan, err := r.s.PlanPlatformTenantStatement(r.ctx, r.account, r.tenant, month, month.AddDate(0, 1, 0))
	if err != nil || len(plan.AgentRunDelta) != 5 {
		t.Fatalf("agent runs to bill = %+v, %v", plan.AgentRunDelta, err)
	}
	for _, line := range plan.AgentRunDelta {
		if line.AmountMillicents != totals[line.OfferRevision][line.PriceMillicents] {
			t.Errorf("statement line = %+v, want a total of %v", line, totals[line.OfferRevision])
		}
	}
}

func TestPgAgentChargeDisputes(t *testing.T) {
	r := newSoldRuns(t)
	r.offer(agents.OfferSpec{PricingModel: api.AgentPricingPerRun, PriceMillicents: 500})
	for scope, event := range map[string]string{"account": api.AgentChargeDisputedWebhookEvent, "platform_tenant": api.CustomerAgentChargeDisputeDecidedWebhookEvent} {
		r.exec(`INSERT INTO app_webhooks (id, account_id, scope, platform_tenant_id, target_url, secret_sealed, event_filter)
			VALUES ($1, $2, $3, CASE WHEN $3 = 'platform_tenant' THEN $4::uuid END, 'https://h.example/' || $3, 'x', ARRAY[$5])`, uuid.NewString(), r.account, scope, r.tenant, event)
	}
	now := time.Now().UTC()
	accepted, rejected, waived := r.sell("succeeded", "", 0, now), r.sell("succeeded", "", 0, now), r.sell("succeeded", "", 0, now)
	free, late := r.sell("failed", "", 0, now), r.sell("succeeded", "", 0, now.AddDate(0, 0, -api.AgentChargeDisputeDays-1))
	taken := r.sell("succeeded", "", 0, now)
	pending := r.sell("succeeded", "", 0, now)
	r.exec(`UPDATE agent_runs SET finished_at = NULL, state = 'running' WHERE id = $1`, pending)
	r.charge(6)
	if _, _, err := r.s.WaiveAgentRunCharge(r.ctx, r.account, r.tenant, taken, "sorry"); err != nil {
		t.Fatal(err)
	}

	for name, tc := range map[string]struct {
		tenant, run string
		want        error
	}{
		"free":             {r.tenant, free, state.ErrAgentRunChargeFree},
		"late":             {r.tenant, late, state.ErrAgentChargeDisputeLate},
		"waived":           {r.tenant, taken, state.ErrAgentChargeWaived},
		"not charged yet":  {r.tenant, pending, state.ErrNotFound},
		"another tenant's": {uuid.NewString(), accepted, state.ErrNotFound},
		"no run":           {r.tenant, "x", state.ErrNotFound},
	} {
		if _, err := r.s.OpenAgentChargeDispute(r.ctx, r.account, tc.tenant, tc.run, "bad"); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", name, err, tc.want)
		}
	}
	for _, run := range []string{accepted, rejected, waived} {
		got, err := r.s.OpenAgentChargeDispute(r.ctx, r.account, r.tenant, run, "wrong file")
		if err != nil || got.Dispute == nil || got.Dispute.State != state.AgentChargeDisputeOpen || got.Dispute.Reason != "wrong file" || got.Waiver != nil {
			t.Fatalf("disputed = %+v, %v", got.Dispute, err)
		}
	}
	if _, err := r.s.OpenAgentChargeDispute(r.ctx, r.account, r.tenant, accepted, "again"); !errors.Is(err, state.ErrAgentChargeDisputed) {
		t.Errorf("a second dispute: %v", err)
	}
	first, err := r.s.ListAgentChargeDisputes(r.ctx, r.account, state.AgentChargeDisputeOpen, "", 2)
	if err != nil || len(first) != 2 || first[0].TenantName != "Acme" || first[0].AmountMillicents != 500 || first[0].AgentName != "triage" {
		t.Fatalf("open disputes = %+v, %v", first, err)
	}
	if rest, err := r.s.ListAgentChargeDisputes(r.ctx, r.account, state.AgentChargeDisputeOpen, first[1].RunID, 2); err != nil || len(rest) != 1 {
		t.Fatalf("the next page = %+v, %v", rest, err)
	}
	if other, err := r.s.ListAgentChargeDisputes(r.ctx, uuid.NewString(), state.AgentChargeDisputeOpen, "", 9); err != nil || len(other) != 0 {
		t.Fatalf("another account reads %+v, %v", other, err)
	}

	decide := func(run string, accept bool, reply string) (state.AgentRunCharge, bool, error) {
		return r.s.DecideAgentChargeDispute(r.ctx, r.account, r.tenant, run, accept, reply)
	}
	if _, _, err := decide(late, true, ""); !errors.Is(err, state.ErrAgentChargeNotDisputed) {
		t.Errorf("accepting nothing: %v", err)
	}
	got, decided, err := decide(accepted, true, "")
	if err != nil || !decided || got.Waiver == nil || got.Waiver.Reason == "" || got.Dispute.State != state.AgentChargeDisputeAccepted || got.Dispute.DecidedAt == nil {
		t.Fatalf("accepted = %+v %+v %v, %v", got.Waiver, got.Dispute, decided, err)
	}
	got, decided, err = decide(rejected, false, "it is the right file")
	if err != nil || !decided || got.Waiver != nil || got.Dispute.State != state.AgentChargeDisputeRejected || got.Dispute.Reply != "it is the right file" {
		t.Fatalf("rejected = %+v %+v %v, %v", got.Waiver, got.Dispute, decided, err)
	}
	if _, decided, err := decide(rejected, false, "other"); err != nil || decided {
		t.Errorf("rejecting again = %v, %v", decided, err)
	}
	if _, _, err := decide(rejected, true, ""); !errors.Is(err, state.ErrAgentChargeDisputed) {
		t.Errorf("changing the decision: %v", err)
	}
	// Waiving a disputed charge accepts the dispute; a rejected one can still
	// be waived and stays rejected.
	if got, _, err = r.s.WaiveAgentRunCharge(r.ctx, r.account, r.tenant, waived, "sorry"); err != nil || got.Dispute.State != state.AgentChargeDisputeAccepted {
		t.Fatalf("waived = %+v, %v", got.Dispute, err)
	}
	if got, _, err = r.s.WaiveAgentRunCharge(r.ctx, r.account, r.tenant, rejected, "after all"); err != nil || got.Waiver == nil || got.Dispute.State != state.AgentChargeDisputeRejected {
		t.Fatalf("waived after rejecting = %+v, %v", got, err)
	}

	run, err := r.store.CustomerRun(r.ctx, r.account, r.tenant, rejected)
	if err != nil || run.Charge == nil || run.Charge.Dispute == nil || run.Charge.Dispute.Reply != "it is the right file" || !run.Charge.Waived {
		t.Fatalf("the customer reads %+v, %v", run.Charge, err)
	}
	r.wantDeliveries(map[string]int{api.AgentChargeDisputedWebhookEvent: 3, api.CustomerAgentChargeDisputeDecidedWebhookEvent: 3})
}

func (r soldRuns) wantDeliveries(want map[string]int) {
	r.t.Helper()
	rows, err := r.pool.Query(r.ctx, `SELECT event, payload FROM app_webhook_deliveries WHERE account_id = $1`, r.account)
	if err != nil {
		r.t.Fatal(err)
	}
	defer rows.Close()
	got := map[string]int{}
	for rows.Next() {
		var event string
		var payload json.RawMessage
		if err := rows.Scan(&event, &payload); err != nil {
			r.t.Fatal(err)
		}
		got[event]++
		if strings.Contains(string(payload), r.tenant) != (event == api.AgentChargeDisputedWebhookEvent) {
			r.t.Errorf("%s names the wrong side: %s", event, payload)
		}
	}
	if err := rows.Err(); err != nil {
		r.t.Fatal(err)
	}
	for event, n := range want {
		if got[event] != n {
			r.t.Errorf("%d deliveries of %s, want %d", got[event], event, n)
		}
	}
}
