package agents_test

// adr: 20261222164500 — a customer starts runs of an agent its plan lists,
// within limits no race passes, and sees no other tenant's run.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

const (
	goldPlan = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	neighbor = "66666666-6666-6666-6666-666666666666" // a second tenant of the account
)

func startable(price int64) agents.OfferSpec {
	o := offer(price)
	o.InputSchema, o.CustomerStart = `{"type":"object"}`, true
	return o
}

// selling offers triage at the price to two tenants on one plan.
func selling(t *testing.T, price int64, plan agents.PlanAgentSpec) (*agents.Store, *pgxpool.Pool) {
	t.Helper()
	s, pool := offered(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO platform_tenants VALUES ('`+neighbor+`', '`+account+`', 'active');
		INSERT INTO platform_tenant_plans (id, account_id) VALUES ('`+goldPlan+`', '`+account+`');
		INSERT INTO platform_tenant_plan_assignments (tenant_id, plan_id, effective_from)
		SELECT id, '`+goldPlan+`', now() - interval '1 day' FROM platform_tenants WHERE account_id = '`+account+`'`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.PutOffer(ctx, account, "triage", startable(price), 5); err != nil {
		t.Fatal(err)
	}
	if err := s.PutPlanAgent(ctx, account, goldPlan, "triage", plan); err != nil {
		t.Fatal(err)
	}
	return s, pool
}

func valid(string) error { return nil }

func start(s *agents.Store, tenantID, dedupe string) (agents.CustomerRun, bool, error) {
	return s.AdmitCustomerRun(context.Background(), account, tenantID, agents.NewCustomerRun{Agent: "triage", DedupeKey: dedupe, Inputs: json.RawMessage(`{"n":1}`), CheckInputs: valid}, api.PlanPro)
}

func limitName(err error) string {
	var limit *agents.CustomerLimitError
	if errors.As(err, &limit) {
		return limit.Limit
	}
	return ""
}

func TestCustomerStart(t *testing.T) {
	s, pool := selling(t, 500, agents.PlanAgentSpec{})
	ctx := context.Background()
	run, existing, err := start(s, tenant, "ticket-1")
	if err != nil || existing || !run.CustomerStarted || run.DedupeKey != "ticket-1" || run.State != agents.StateQueued || !strings.Contains(string(run.Inputs), `"n"`) {
		t.Fatalf("start = %+v %v, %v", run, existing, err)
	}
	var untrusted, waiting bool
	if err := pool.QueryRow(ctx, `SELECT input_untrusted, EXISTS (SELECT 1 FROM agent_run_charge_queue q WHERE q.run_id = r.id) FROM agent_runs r WHERE id = $1`,
		run.ID).Scan(&untrusted, &waiting); err != nil || !untrusted || !waiting {
		t.Fatalf("untrusted %v, waits for its charge %v, %v", untrusted, waiting, err)
	}
	if again, existing, err := start(s, tenant, "ticket-1"); err != nil || !existing || again.ID != run.ID {
		t.Fatalf("same key = %+v %v, %v", again, existing, err)
	}
	// One customer's key returns neither another's run nor the seller's.
	if got, existing, err := start(s, neighbor, "ticket-1"); err != nil || existing || got.ID == run.ID {
		t.Fatalf("the neighbor's key = %+v %v, %v", got, existing, err)
	}
	seller := admit(t, s, agents.Admission{TenantID: tenant, DedupeKey: "ticket-1", Inputs: json.RawMessage(`{"secret":true}`)})
	if seller.ID == run.ID {
		t.Fatal("a customer took the seller's dedupe key")
	}
	seen, err := s.CustomerRun(ctx, account, tenant, seller.ID)
	if err != nil || seen.CustomerStarted || seen.Inputs != nil || seen.DedupeKey != "" {
		t.Fatalf("the seller's run as its tenant sees it = %+v, %v", seen, err)
	}
	if _, err := s.CancelCustomerRun(ctx, account, tenant, seller.ID); !errors.Is(err, agents.ErrCustomerRunNotOwn) {
		t.Fatalf("a customer cancelled the seller's run: %v", err)
	}
	if got, err := s.CancelCustomerRun(ctx, account, tenant, run.ID); err != nil || got.State != agents.StateCancelled {
		t.Fatalf("cancel = %+v, %v", got, err)
	}
}

func TestCustomerStartRefusals(t *testing.T) {
	bad := &agents.CustomerInputError{Reason: "no"}
	for name, tc := range map[string]struct {
		change string // SQL run before the start
		offer  func(*agents.OfferSpec)
		tenant string
		check  func(string) error
		want   error
	}{
		"not for customers": {offer: func(o *agents.OfferSpec) { o.CustomerStart = false }, want: agents.ErrCustomerStartOff},
		"withdrawn":         {change: `UPDATE agent_offers SET state = 'withdrawn'`, want: agents.ErrCustomerStartOff},
		"not in the plan":   {change: `DELETE FROM platform_tenant_plan_agents`, want: agents.ErrPlanExcludesAgent},
		"no plan":           {change: `DELETE FROM platform_tenant_plan_assignments`, want: agents.ErrPlanExcludesAgent},
		"plan of tomorrow":  {change: `UPDATE platform_tenant_plan_assignments SET effective_from = now() + interval '1 day'`, want: agents.ErrPlanExcludesAgent},
		"suspended":         {tenant: suspended, want: agents.ErrTenantInactive},
		"inputs":            {check: func(string) error { return bad }, want: bad},
		"overdue":           {change: `INSERT INTO platform_tenant_overdue_holds VALUES ('` + tenant + `')`, want: agents.ErrTenantSpendHeld},
		"capped":            {change: `INSERT INTO platform_tenant_spend_caps VALUES ('` + tenant + `', true, date_trunc('month', now(), 'UTC'))`, want: agents.ErrTenantSpendHeld},
		"capped last month": {change: `INSERT INTO platform_tenant_spend_caps VALUES ('` + tenant + `', true, date_trunc('month', now(), 'UTC') - interval '1 month')`},
	} {
		t.Run(name, func(t *testing.T) {
			s, pool := selling(t, 500, agents.PlanAgentSpec{})
			ctx := context.Background()
			if tc.offer != nil {
				o := startable(500)
				tc.offer(&o)
				if _, _, err := s.PutOffer(ctx, account, "triage", o, 5); err != nil {
					t.Fatal(err)
				}
			}
			if tc.change != "" {
				if _, err := pool.Exec(ctx, tc.change); err != nil {
					t.Fatal(err)
				}
			}
			if tc.tenant == "" {
				tc.tenant = tenant
			}
			if tc.check == nil {
				tc.check = valid
			}
			_, _, err := s.AdmitCustomerRun(ctx, account, tc.tenant, agents.NewCustomerRun{Agent: "triage", Inputs: json.RawMessage(`{}`), CheckInputs: tc.check}, api.PlanPro)
			if !errors.Is(err, tc.want) {
				t.Fatalf("start: %v, want %v", err, tc.want)
			}
		})
	}
}

func TestCustomerStartLimits(t *testing.T) {
	two, one := 2, 1
	for name, tc := range map[string]struct {
		plan  agents.PlanAgentSpec
		want  string
		after int // starts that succeed first
		done  bool
	}{
		"concurrent": {agents.PlanAgentSpec{MaxConcurrent: &one}, agents.CustomerLimitAgentConcurrent, 1, false},
		"daily":      {agents.PlanAgentSpec{MaxRunsPerDay: &two, MaxConcurrent: &one}, agents.CustomerLimitAgentPerDay, 2, true},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := selling(t, 0, tc.plan)
			for range tc.after {
				run, _, err := start(s, tenant, "")
				if err != nil {
					t.Fatal(err)
				}
				if tc.done { // a cancelled run still counts toward the day
					if _, err := s.CancelCustomerRun(context.Background(), account, tenant, run.ID); err != nil {
						t.Fatal(err)
					}
				}
			}
			if _, _, err := start(s, tenant, ""); limitName(err) != tc.want {
				t.Fatalf("start %d: %v, want %s", tc.after+1, err, tc.want)
			}
			// The seller's own runs and another customer are not limited by it.
			admit(t, s, agents.Admission{TenantID: tenant})
			if _, _, err := start(s, neighbor, ""); err != nil {
				t.Fatalf("the neighbor: %v", err)
			}
		})
	}
}

// Property: however starts race, the runs a customer started never cost it
// more than its monthly limit.
func TestCustomerStartsNeverPassTheMonthlyLimit(t *testing.T) {
	const price, limit, fits = 700, 5000, 7
	s, pool := selling(t, price, agents.PlanAgentSpec{})
	ctx := context.Background()
	monthly := int64(limit)
	if _, err := s.PutCustomerSettings(ctx, account, "", agents.CustomerSettings{MonthlySpendMillicents: &monthly}); err != nil {
		t.Fatal(err)
	}
	// The seller's own runs for the tenant do not use its limit up.
	admit(t, s, agents.Admission{TenantID: tenant})
	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for range cap(errs) {
		wg.Go(func() {
			_, _, err := start(s, tenant, "")
			errs <- err
		})
	}
	wg.Wait()
	close(errs)
	started := 0
	for err := range errs {
		switch {
		case err == nil:
			started++
		case limitName(err) != agents.CustomerLimitMonthlySpend:
			t.Fatal(err)
		}
	}
	if started != fits {
		t.Fatalf("%d runs of %d started under a limit of %d", started, price, limit)
	}
	usage, err := s.CustomerUsage(ctx, account, tenant)
	if err != nil || usage.StartedReservedMillicents != fits*price || usage.StartedLimitMillicents != limit {
		t.Fatalf("usage = %+v, %v", usage, err)
	}
	// A charge keeps its place, a charge of nothing or a waiver frees it.
	charge := func(amount int64, reason string) string {
		t.Helper()
		var id string
		if err := pool.QueryRow(ctx, `WITH run AS (SELECT r.* FROM agent_runs r JOIN agent_run_charge_queue q ON q.run_id = r.id WHERE r.customer_started LIMIT 1),
			gone AS (DELETE FROM agent_run_charge_queue WHERE run_id IN (SELECT id FROM run))
			INSERT INTO agent_run_charges (run_id, account_id, tenant_id, agent_id, offer_revision, pricing_model, amount_millicents, reason, finished_at)
			SELECT id, account_id, tenant_id, agent_id, offer_revision, 'per_run', $1, $2, now() FROM run RETURNING run_id::text`, amount, reason).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	charged := charge(price, "succeeded")
	if _, _, err := start(s, tenant, ""); limitName(err) != agents.CustomerLimitMonthlySpend {
		t.Fatalf("start after a paid run: %v", err)
	}
	charge(0, "not_succeeded")
	if _, _, err := start(s, tenant, ""); err != nil {
		t.Fatalf("start after a free run: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO agent_run_charge_waivers (run_id, account_id, reason) SELECT run_id, account_id, 'bad' FROM agent_run_charges WHERE run_id = $1`, charged); err != nil {
		t.Fatal(err)
	}
	if _, _, err := start(s, tenant, ""); err != nil {
		t.Fatalf("start after a waiver: %v", err)
	}
	// A customer's own limit beats the account's.
	nothing := int64(0)
	if _, err := s.PutCustomerSettings(ctx, account, neighbor, agents.CustomerSettings{MonthlySpendMillicents: &nothing}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := start(s, neighbor, ""); limitName(err) != agents.CustomerLimitMonthlySpend {
		t.Fatalf("start with a limit of 0: %v", err)
	}
}

func TestCustomerSettings(t *testing.T) {
	s, _ := selling(t, 500, agents.PlanAgentSpec{})
	ctx := context.Background()
	if set, err := s.EffectiveCustomerSettings(ctx, account, tenant); err != nil || set.StartsPaused ||
		set.MonthlySpendMillicents != api.AgentCustomerMonthlySpendDefaultCents*api.MillicentsPerCent {
		t.Fatalf("defaults = %+v, %v", set, err)
	}
	for _, id := range []string{tenant, ""} { // one customer's, then everyone's
		if _, err := s.PutCustomerSettings(ctx, account, id, agents.CustomerSettings{StartsPaused: true}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := start(s, tenant, ""); !errors.Is(err, agents.ErrCustomerStartsPaused) {
			t.Fatalf("paused for %q: %v", id, err)
		}
		if _, _, err := start(s, neighbor, ""); (id == "") != errors.Is(err, agents.ErrCustomerStartsPaused) {
			t.Fatalf("the neighbor, paused for %q: %v", id, err)
		}
		if list, err := s.CustomerAgents(ctx, account, tenant); err != nil || len(list) != 1 || list[0].CanStart {
			t.Fatalf("paused agents = %+v, %v", list, err)
		}
		if _, err := s.PutCustomerSettings(ctx, account, id, agents.CustomerSettings{}); err != nil {
			t.Fatal(err)
		}
	}
	if list, err := s.CustomerAgents(ctx, account, tenant); err != nil || len(list) != 1 || !list[0].CanStart || list[0].InputSchema != `{"type":"object"}` {
		t.Fatalf("agents = %+v, %v", list, err)
	}
}

// Property: no customer method returns another tenant's row.
func TestCustomersSeeOnlyTheirOwn(t *testing.T) {
	s, pool := selling(t, 500, agents.PlanAgentSpec{})
	ctx := context.Background()
	mine, theirs := map[string]bool{}, map[string]bool{}
	for i := range 7 {
		for id, set := range map[string]map[string]bool{tenant: mine, neighbor: theirs} {
			if i%2 == 0 {
				set[admit(t, s, agents.Admission{TenantID: id}).ID] = true
				continue
			}
			run, _, err := start(s, id, "")
			if err != nil {
				t.Fatal(err)
			}
			set[run.ID] = true
		}
	}
	own := admit(t, s, agents.Admission{}).ID // the seller's, for nobody
	if err := s.WithdrawOffer(ctx, account, "triage"); err != nil {
		t.Fatal(err)
	}
	unsold := admit(t, s, agents.Admission{TenantID: tenant}).ID // not sold when it started
	got := map[string]bool{}
	for before := ""; ; {
		page, err := s.CustomerRuns(ctx, account, tenant, "", before, 2)
		if err != nil {
			t.Fatal(err)
		}
		for _, run := range page {
			got[run.ID] = true
			before = run.ID
		}
		if len(page) < 2 {
			break
		}
	}
	if len(got) != len(mine) {
		t.Fatalf("listed %d runs, want %d", len(got), len(mine))
	}
	for id := range got {
		if !mine[id] {
			t.Fatalf("listed %s, which is not the tenant's", id)
		}
	}
	theirs[own], theirs[unsold], theirs["nope"], theirs[uuid.NewString()] = true, true, true, true
	for id := range theirs {
		_, runErr := s.CustomerRun(ctx, account, tenant, id)
		_, cancelErr := s.CancelCustomerRun(ctx, account, tenant, id)
		_, listErr := s.CustomerApprovals(ctx, account, tenant, id)
		_, decideErr := s.DecideCustomerApproval(ctx, account, tenant, id, uuid.NewString(), "approve", "")
		for name, err := range map[string]error{"read": runErr, "cancel": cancelErr, "approvals": listErr, "decide": decideErr} {
			if !errors.Is(err, agents.ErrNotFound) {
				t.Errorf("%s %s: %v", name, id, err)
			}
		}
		if _, err := s.CustomerRuns(ctx, account, tenant, "", id, 2); id != "nope" && !errors.Is(err, agents.ErrBeforeNotFound) {
			t.Errorf("list before %s: %v", id, err)
		}
	}
	var cancelled int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM agent_runs WHERE state = 'cancelled'`).Scan(&cancelled); err != nil || cancelled != 0 {
		t.Fatalf("%d runs cancelled, %v", cancelled, err)
	}
}

// Customers' runs take half of the account's concurrent runs at most, and
// the seller's own start past the ones that wait.
func TestCustomerRunsLeaveRoomForTheSeller(t *testing.T) {
	s, _ := selling(t, 0, agents.PlanAgentSpec{})
	ctx := context.Background()
	customers := map[string]bool{}
	for range 4 {
		run, _, err := start(s, tenant, "")
		if err != nil {
			t.Fatal(err)
		}
		customers[run.ID] = true
	}
	for range 3 {
		admit(t, s, agents.Admission{})
	}
	live := map[bool]int{}
	for {
		claim, found, err := s.ClaimRun(ctx, "agentd-1", uuid.NewString(), time.Minute, maxLive(4))
		if err != nil {
			t.Fatal(err)
		}
		if !found {
			break
		}
		live[customers[claim.RunID]]++
	}
	if live[true] != 2 || live[false] != 2 {
		t.Fatalf("live: %d of customers, %d of the seller; want 2 and 2", live[true], live[false])
	}
}

// The customers' share holds within the accounts' turns: a customer's waiting
// run past it neither takes its account's turn nor holds back the seller's
// own run behind it.
func TestCustomerShareWithinAccountTurns(t *testing.T) {
	s, pool := selling(t, 0, agents.PlanAgentSpec{})
	ctx := context.Background()
	other := secondAccount(t, pool, s)
	var customers []string
	for range 3 {
		run, _, err := start(s, tenant, "")
		if err != nil {
			t.Fatal(err)
		}
		customers = append(customers, run.ID)
	}
	own := admit(t, s, agents.Admission{}).ID
	theirs := admit(t, s, agents.Admission{AccountID: other}).ID
	for i, want := range []string{customers[0], theirs, customers[1], own} {
		claim, found, err := s.ClaimRun(ctx, "agentd-1", uuid.NewString(), time.Minute, maxLive(4))
		if err != nil || !found || claim.RunID != want {
			t.Fatalf("claim %d: %s %v %v, want %s", i, claim.RunID, found, err, want)
		}
	}
	if claim, found, err := s.ClaimRun(ctx, "agentd-1", uuid.NewString(), time.Minute, maxLive(4)); err != nil || found {
		t.Fatalf("claimed %s past the customers' share: %v", claim.RunID, err)
	}
}

func TestCustomerShareOfTheDay(t *testing.T) {
	s, pool := selling(t, 0, agents.PlanAgentSpec{})
	ctx := context.Background()
	if _, _, err := start(s, tenant, ""); err != nil {
		t.Fatal(err)
	}
	limits := agents.PlanLimits(api.PlanPro)
	if _, err := pool.Exec(ctx, `INSERT INTO agent_runs (account_id, agent_id, agent_version, tenant_id, trigger, state, ram_mb, timeout_sec, customer_started, offer_revision, finished_at, inputs)
		SELECT account_id, agent_id, agent_version, '`+neighbor+`', trigger, 'succeeded', ram_mb, timeout_sec, true, offer_revision, now(), inputs
		FROM agent_runs, generate_series(1, $1)`, api.AgentCustomerShare(limits.RunsPerDay)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := start(s, tenant, ""); !errors.Is(err, agents.ErrCustomerShareFull) {
		t.Fatalf("start past the customers' share: %v", err)
	}
	admit(t, s, agents.Admission{Limits: limits})
}

func TestCustomerApprovals(t *testing.T) {
	s, pool := selling(t, 0, agents.PlanAgentSpec{})
	ctx := context.Background()
	v := spec()
	v.CapabilityPolicy = &api.AgentCapabilityPolicy{Tools: []api.AgentCapabilityTool{
		{Name: "web_fetch", Mode: api.AgentCapabilityApprove, Approver: api.AgentApproverCustomer}, {Name: "gregale_sandbox", Mode: api.AgentCapabilityApprove}}}
	if _, _, err := s.AddVersion(ctx, account, "triage", v, 5); err != nil {
		t.Fatal(err)
	}
	run, _, err := start(s, tenant, "")
	if err != nil {
		t.Fatal(err)
	}
	lease := uuid.NewString()
	if _, found, err := s.ClaimRun(ctx, "agentd-1", lease, time.Minute, maxLive(5)); err != nil || !found {
		t.Fatalf("claim: %v %v", found, err)
	}
	if err := s.MarkRunning(ctx, run.ID, lease, "n", "agent-"+run.ID, 1000); err != nil {
		t.Fatal(err)
	}
	ask := func(tool string) (id string) {
		t.Helper()
		if err := pool.QueryRow(ctx, `INSERT INTO agent_run_approvals (run_id, account_id, tool, arguments_sha256, arguments_summary, expires_at)
			VALUES ($1, $2, $3, $4, '{}', now() + interval '1 hour') RETURNING id`, run.ID, account, tool, strings.Repeat("a", 64)).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	mine, sellers := ask("web_fetch"), ask("gregale_sandbox")
	if list, err := s.CustomerApprovals(ctx, account, tenant, run.ID); err != nil || len(list) != 1 || list[0].ID != mine {
		t.Fatalf("approvals = %+v, %v", list, err)
	}
	if _, err := s.DecideCustomerApproval(ctx, account, tenant, run.ID, sellers, "approve", ""); !errors.Is(err, agents.ErrApprovalNotFound) {
		t.Fatalf("a customer decided the seller's approval: %v", err)
	}
	if got, err := s.DecideCustomerApproval(ctx, account, tenant, run.ID, mine, "deny", "no"); err != nil || got.State(time.Now()) != api.AgentRunApprovalDenied {
		t.Fatalf("decision = %+v, %v", got, err)
	}
	if _, err := s.DecideCustomerApproval(ctx, account, tenant, run.ID, mine, "approve", ""); !errors.Is(err, agents.ErrApprovalClosed) {
		t.Fatalf("second decision: %v", err)
	}
	// The seller can still decide any of them.
	if _, err := s.DecideRunApproval(ctx, account, run.ID, sellers, "approve", "", "account"); err != nil {
		t.Fatal(err)
	}
}

func TestCustomersCannotStartGitHubDeliveries(t *testing.T) {
	s, _ := offered(t)
	ctx := context.Background()
	for _, delivery := range []string{api.AgentDeliveryGitHubComment, api.AgentDeliveryGitHubReview, api.AgentDeliveryGitHubCheck, api.AgentDeliveryGitHubPullRequest} {
		v := spec()
		v.Deliveries = []agents.Delivery{{Type: delivery}}
		if _, _, err := s.AddVersion(ctx, account, "triage", v, 10); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.PutOffer(ctx, account, "triage", startable(1), 5); !errors.Is(err, agents.ErrDeliveryTargetMissing) {
			t.Fatalf("offer with %s: %v", delivery, err)
		}
	}
}

// Usage pricing has no fixed price, so the most a run can charge counts
// against the customer's limit, also after the offer changes.
func TestUsagePricedStartsReserveTheirMaximum(t *testing.T) {
	s, pool := selling(t, 0, agents.PlanAgentSpec{})
	ctx := context.Background()
	usage := startable(0)
	usage.PricingModel, usage.AIMarkupBasisPoints = api.AgentPricingUsage, 5_000
	saved, version, err := s.PutOffer(ctx, account, "triage", usage, 5)
	if err != nil || saved.MaxRunMillicents == nil {
		t.Fatalf("usage offer = %+v, %v", saved, err)
	}
	most := *saved.MaxRunMillicents
	var plan string
	if err := pool.QueryRow(ctx, `SELECT plan FROM accounts WHERE id = $1`, account).Scan(&plan); err != nil {
		t.Fatal(err)
	}
	if want := agents.MaxRunMillicents(usage, version, api.Plan(plan)); most != want || most == 0 {
		t.Fatalf("maximum = %d, want %d", most, want)
	}
	list, err := s.CustomerAgents(ctx, account, tenant)
	if err != nil || len(list) != 1 || list[0].MaxRunMillicents == nil || *list[0].MaxRunMillicents != most {
		t.Fatalf("the customer's agents = %+v, %v", list, err)
	}
	limit := 2*most + most/2
	if _, err := s.PutCustomerSettings(ctx, account, "", agents.CustomerSettings{MonthlySpendMillicents: &limit}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, _, err := start(s, tenant, ""); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := start(s, tenant, ""); limitName(err) != agents.CustomerLimitMonthlySpend {
		t.Fatalf("a start past the limit: %v", err)
	}
	usage.AIMarkupBasisPoints = 0
	if _, _, err := s.PutOffer(ctx, account, "triage", usage, 5); err != nil {
		t.Fatal(err)
	}
	if got, err := s.CustomerUsage(ctx, account, tenant); err != nil || got.StartedReservedMillicents != 2*most {
		t.Fatalf("reserved = %+v, %v; want %d", got, err, 2*most)
	}
}

func TestMaxRunMillicents(t *testing.T) {
	version := agents.Version{VersionSpec: agents.VersionSpec{RAMMB: 1016, TimeoutSec: 3600, AIBudgetMillicents: 1_000}}
	usage := agents.OfferSpec{PricingModel: api.AgentPricingUsage, AIMarkupBasisPoints: 10_000, ComputeMillicentsPerGBHour: 700}
	for name, tc := range map[string]struct {
		change func(*agents.OfferSpec, *agents.Version)
		want   int64
	}{
		"budget and memory": {func(*agents.OfferSpec, *agents.Version) {}, 2_700},
		"customer's key":    {func(o *agents.OfferSpec, _ *agents.Version) { o.ModelKey = api.AgentModelKeyCustomer }, 700},
		"plan's budget": {func(_ *agents.OfferSpec, v *agents.Version) { v.AIBudgetMillicents = 0 },
			2*api.AgentRunAIBudgetDefaultMillicents[api.PlanPro.PlanIndex()] + 700},
		"platform ceiling": {func(_ *agents.OfferSpec, v *agents.Version) { v.AIBudgetMillicents = 1_000_000_000_000 }, api.AgentOfferPriceMaxMillicents},
		"per run": {func(o *agents.OfferSpec, _ *agents.Version) {
			o.PricingModel, o.PriceMillicents = api.AgentPricingPerRun, 5
		}, 5},
	} {
		o, v := usage, version
		tc.change(&o, &v)
		if got := agents.MaxRunMillicents(o, v, api.PlanPro); got != tc.want {
			t.Errorf("%s: %d, want %d", name, got, tc.want)
		}
	}
}
