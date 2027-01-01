package outbound

// adr: 20261223121730 — calls of a gateway host that died settle from their
// leases, once, and a host that was only slow keeps its calls.

import (
	"context"
	"errors"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/aitasks"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

// setLostCallGrace replaces the sweep's grace for a test.
func setLostCallGrace(t *testing.T, grace time.Duration) {
	t.Helper()
	old := aiLostCallGrace
	aiLostCallGrace = grace
	t.Cleanup(func() { aiLostCallGrace = old })
}

func TestLostAICallReservation(t *testing.T) {
	ctx := context.Background()
	reserve := aiReservation{tokens: 10, cost: 5, estimate: AIUsage{InputTokens: 4, OutputTokens: 6}}
	if (*aiLostCall)(nil).reserving(reserve, "gpt-4o") != nil {
		t.Fatal("a call that is not billed got a lost call")
	}
	call := newAILostCall(ctx, Integration{}, "", "", "")
	if call.reserving(aiReservation{}, "gpt-4o") != nil {
		t.Fatal("a call that reserves nothing got a lost call")
	}
	if call.Caller != AIUsageCallerRuns {
		t.Fatalf("caller = %q", call.Caller)
	}
	first, second := call.reserving(reserve, "gpt-4o"), call.reserving(reserve, "")
	if first.Usage.Model != "gpt-4o" || first.Usage.BudgetTokens() != 10 || second.Usage.Model != "unknown" || call.Usage.Model != "" {
		t.Fatalf("first %+v second %+v call %+v", first, second, call)
	}
	if got := newAILostCall(withInternalPrincipal(ctx, internalPrincipal{caller: AIUsageCallerEvaluation}), Integration{}, "app", "", ""); got.Caller != AIUsageCallerEvaluation {
		t.Fatalf("internal caller = %q", got.Caller)
	}
}

// flakyRelease fails its first releases, as a short Postgres outage does.
type flakyRelease struct {
	Backend
	failures atomic.Int64
	released chan string
}

func (b *flakyRelease) Release(_ context.Context, _, leaseID string) error {
	if b.failures.Add(-1) >= 0 {
		return errors.New("postgres is away")
	}
	b.released <- leaseID
	return nil
}

func TestReleaseLeaseIsRetried(t *testing.T) {
	backend := &flakyRelease{released: make(chan string, 1)}
	backend.failures.Store(2)
	ctx, cancel := context.WithCancel(t.Context())
	cancel() // the caller is gone
	(&Handler{Backend: backend}).releaseLease(ctx, "integration", "lease", false)
	select {
	case got := <-backend.released:
		if got != "lease" {
			t.Fatalf("released %q", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the release was not retried")
	}
}

func TestPostgresLostAICalls(t *testing.T) {
	if os.Getenv("DATABASE_URL") == "" {
		t.Skip("DATABASE_URL unset")
	}
	setLostCallGrace(t, 0)
	limit := int64(150)
	f := newAIPreviewFixture(t, soakProvider, state.OutboundAIPolicy{DailyTokenLimit: &limit})
	ctx := t.Context()
	backend, err := NewPostgresBackend(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	worker := &AILostCallWorker{Backend: backend}
	reserve := aiReservation{tokens: 100, cost: 40, estimate: AIUsage{InputTokens: 30, OutputTokens: 70}}
	spec := AdmissionSpec{IntegrationID: f.offer.ID, RatePerSecond: 100, Burst: 20, MaxInFlight: 1, LeaseTTL: time.Minute,
		BindingAppID: f.app.ID, DailyAITokenLimit: &limit, AIReservedTokens: reserve.tokens, AIReservedCostMillicents: reserve.cost,
		AIEndUser: "user-1", AITags: []string{"team=a"}}
	spec.lost = newAILostCall(ctx, Integration{}, f.app.ID, "", "").reserving(reserve, "gpt-4o")
	admit := func(spec AdmissionSpec) Decision {
		t.Helper()
		decision, err := backend.Admit(ctx, spec)
		if err != nil {
			t.Fatal(err)
		}
		return decision
	}
	expire := func(lease string) {
		t.Helper()
		if _, err := f.pool.Exec(ctx, `UPDATE outbound_admission_leases SET expires_at=now()-interval '1 second' WHERE lease_id=$1`, lease); err != nil {
			t.Fatal(err)
		}
	}
	sweep := func(want int64) {
		t.Helper()
		if got, _, err := worker.Sweep(ctx); err != nil || got != want {
			t.Fatalf("settled %d, %v; want %d", got, err, want)
		}
	}
	usage := func(requests, tokens int64) {
		t.Helper()
		if gotRequests, gotTokens := f.settledCalls(); gotRequests != requests || gotTokens != tokens {
			t.Fatalf("settled %d requests, %d tokens; want %d, %d", gotRequests, gotTokens, requests, tokens)
		}
	}

	lost := admit(spec)
	if !lost.Granted {
		t.Fatalf("admission: %+v", lost)
	}
	sweep(0) // its host is alive

	// A host that lost Postgres for a while renews its call's lease.
	expire(lost.LeaseID)
	if err := backend.RenewLease(ctx, f.offer.ID, lost.LeaseID, time.Minute); err != nil {
		t.Fatal(err)
	}
	sweep(0)
	expire(lost.LeaseID)

	// The slot is free, but the reservation counts until the call settles.
	if got := admit(spec); got.Granted || got.Reason == ReasonConcurrency {
		t.Fatalf("admission over a lost call's reservation: %+v", got)
	}
	sweep(1)
	usage(1, 100)
	sweep(0)
	var cost, users, tags int64
	if err := f.pool.QueryRow(ctx, `SELECT
		(SELECT sum(cost_millicents) FROM outbound_ai_usage_daily WHERE integration_id=$1 AND model='gpt-4o'),
		(SELECT count(*) FROM outbound_ai_user_usage_daily WHERE integration_id=$1 AND end_user='user-1'),
		(SELECT count(*) FROM outbound_ai_tag_usage_daily WHERE integration_id=$1 AND tag='team=a')`, f.offer.ID).Scan(&cost, &users, &tags); err != nil {
		t.Fatal(err)
	}
	if cost != 40 || users != 1 || tags != 1 {
		t.Fatalf("cost %d, users %d, tags %d", cost, users, tags)
	}
	// The host was only slow: its own settlement changes nothing.
	if err := backend.RecordAIUsage(ctx, AIUsageRecord{IntegrationID: f.offer.ID, Caller: f.app.ID, Outcome: AIUsageOutcomeKnown,
		Usage: AIUsage{Model: "gpt-4o", Known: true, InputTokens: 1}, LeaseID: lost.LeaseID}); err != nil {
		t.Fatal(err)
	}
	usage(1, 100)

	// A response of a realtime session lives as long as the session.
	small := spec
	small.MaxInFlight, small.AIReservedTokens = 10, 10
	session := small
	session.AIReservedTokens, session.AIReservedCostMillicents, session.lost = 0, 0, nil
	upgrade := admit(session)
	small.lost = spec.lost.reserving(aiReservation{tokens: 10, estimate: AIUsage{InputTokens: 10}}, "gpt-4o")
	small.lost.Session = upgrade.LeaseID
	response := admit(small)
	expire(response.LeaseID)
	// Another admission deletes the session's expired lease; the session
	// still renews its response.
	expire(upgrade.LeaseID)
	if err := backend.Release(ctx, f.offer.ID, admit(session).LeaseID); err != nil {
		t.Fatal(err)
	}
	if err := backend.RenewLease(ctx, f.offer.ID, upgrade.LeaseID, time.Minute); err != nil {
		t.Fatal(err)
	}
	sweep(0)
	expire(response.LeaseID)
	sweep(1)
	usage(2, 110)

	// A lease that says nothing about its call is dropped as before.
	expire(admit(session).LeaseID)
	admit(session)
	var expired int
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM outbound_admission_leases WHERE integration_id=$1 AND expires_at<now()`, f.offer.ID).Scan(&expired); err != nil || expired != 0 {
		t.Fatalf("%d expired leases left, %v", expired, err)
	}

	// One that can never settle stops holding the budget after a while.
	small.lost = &aiLostCall{Caller: "not an app"}
	broken := admit(small)
	expire(broken.LeaseID)
	if settled, _, err := worker.Sweep(ctx); err == nil || settled != 0 {
		t.Fatalf("settled %d, %v", settled, err)
	}
	if _, err := f.pool.Exec(ctx, `UPDATE outbound_admission_leases SET expires_at=now()-make_interval(secs=>$2) WHERE lease_id=$1`,
		broken.LeaseID, float64(api.OutboundAILostCallGiveUpSeconds+1)); err != nil {
		t.Fatal(err)
	}
	_, _, _ = worker.Sweep(ctx)
	sweep(0)
	usage(2, 110)
}

// agentRun admits an agent run of the fixture's account.
func (f *aiPreviewFixture) agentRun() (*PostgresAgentRuns, string) {
	f.t.Helper()
	ctx, store := f.t.Context(), agents.New(f.pool)
	if _, _, err := store.CreateAgent(ctx, f.account.ID, "triage", "", agents.VersionSpec{Harness: agents.Harness{Preset: "codex"},
		PromptTemplate: "go", TimeoutSec: 300, Integrations: map[string]string{"openai": f.offer.ID}}, 10); err != nil {
		f.t.Fatal(err)
	}
	run, _, err := store.AdmitRun(ctx, agents.Admission{AccountID: f.account.ID, Agent: "triage", Trigger: "api",
		Limits: agents.AdmitLimits{RunsPerDay: 10, QueuedMax: 10, TimeoutMaxSec: 3600, RAMMBMax: 4096}})
	if err != nil {
		f.t.Fatal(err)
	}
	runs, err := NewPostgresAgentRuns(f.pool)
	if err != nil {
		f.t.Fatal(err)
	}
	return runs, run.ID
}

func TestPostgresLostAgentRunSpend(t *testing.T) {
	if os.Getenv("DATABASE_URL") == "" {
		t.Skip("DATABASE_URL unset")
	}
	setLostCallGrace(t, 0)
	f := newAIPreviewFixture(t, soakProvider, state.OutboundAIPolicy{})
	ctx := t.Context()
	backend, err := NewPostgresBackend(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	runs, run := f.agentRun()
	reserve := aiReservation{tokens: 100, cost: 400, estimate: AIUsage{InputTokens: 100}}
	call := newAILostCall(ctx, Integration{}, "", "", "").reserving(reserve, "gpt-4o")
	call.AgentRun = true
	lease, err := backend.Admit(ctx, AdmissionSpec{IntegrationID: f.offer.ID, RatePerSecond: 100, Burst: 20, MaxInFlight: 10,
		LeaseTTL: time.Minute, AgentRun: true, AIReservedTokens: reserve.tokens, AIReservedCostMillicents: reserve.cost, lost: call})
	if err != nil || !lease.Granted {
		t.Fatalf("%+v %v", lease, err)
	}
	hold := func(lease string, cost int64, until time.Time) AgentRunSpendDecision {
		t.Helper()
		decision, err := runs.ReserveAgentRunSpend(ctx, run, f.account.ID, lease, 1000, cost, until)
		if err != nil {
			t.Fatal(err)
		}
		return decision
	}
	past := time.Now().Add(-time.Second)
	if !hold(lease.LeaseID, 400, past).Granted {
		t.Fatal("the run's first call was refused")
	}
	if got := hold(uuid.NewString(), 700, time.Now().Add(time.Minute)); got.Granted || got.HeldMillicents != 400 {
		t.Fatalf("a lost call's reservation stopped counting before it settled: %+v", got)
	}
	if _, err := f.pool.Exec(ctx, `UPDATE outbound_admission_leases SET expires_at=$2 WHERE lease_id=$1`, lease.LeaseID, past); err != nil {
		t.Fatal(err)
	}
	// The run's cap lowered the call after its admission.
	lowered := aiReservation{tokens: 60, cost: 250, estimate: AIUsage{InputTokens: 60}}
	(&Handler{Backend: backend}).lowerLostReservation(ctx, admittedAgentRunCall{lost: call, leaseID: lease.LeaseID,
		integration: Integration{ID: f.offer.ID}, plan: &aiCallPlan{reserve: lowered, facts: aiCallFacts{model: "gpt-4o"}}})
	lost, err := backend.lostAICalls(ctx)
	if err != nil || len(lost) != 1 || lost[0].record.CostMillicents != 250 || lost[0].record.Usage.BudgetTokens() != 60 || !lost[0].record.AgentRun {
		t.Fatalf("lost calls %+v, %v", lost, err)
	}
	// The host was only slow, and settles the run's spend while the sweep
	// has settled the call but not committed: the run is charged once.
	tx, err := f.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	integrationID, leaseID := uuid.MustParse(f.offer.ID), uuid.MustParse(lease.LeaseID)
	opened, err := openAISettlement(ctx, tx, integrationID, leaseID, lost[0].record)
	if err != nil || opened.settled {
		t.Fatalf("claim %+v, %v", opened, err)
	}
	if _, err := backend.settleAIUsageRows(ctx, tx, integrationID, leaseID, lost[0].record, opened); err != nil {
		t.Fatal(err)
	}
	settled := make(chan error, 1)
	go func() { settled <- runs.SettleAgentRunSpend(ctx, run, lease.LeaseID, 90) }()
	select {
	case err := <-settled:
		t.Fatalf("the slow host did not wait for the sweep: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-settled; err != nil {
		t.Fatal(err)
	}
	var spent, calls int64
	if err := f.pool.QueryRow(ctx, `SELECT spent_millicents, calls FROM agent_run_ai_spend WHERE run_id=$1`, run).Scan(&spent, &calls); err != nil {
		t.Fatal(err)
	}
	if spent != 400 || calls != 1 {
		t.Fatalf("spent %d in %d calls", spent, calls)
	}
}

func TestPostgresLostCanaryCalls(t *testing.T) {
	if os.Getenv("DATABASE_URL") == "" {
		t.Skip("DATABASE_URL unset")
	}
	f := newAIPreviewFixture(t, soakProvider, state.OutboundAIPolicy{})
	ctx := t.Context()
	canary, instance := f.seedCanary()
	store := aitasks.New(f.pool)
	scope := aitasks.Scope{Account: f.account.ID, App: f.app.ID, ID: canary, Instance: instance}
	begin := func() aitasks.Dispatch {
		t.Helper()
		task := uuid.NewString()
		if _, err := store.Enroll(ctx, scope, task); err != nil {
			t.Fatal(err)
		}
		if _, err := f.pool.Exec(ctx, `UPDATE outbound_ai_rollout_tasks SET arm='candidate' WHERE rollout_id=$1`, canary); err != nil {
			t.Fatal(err)
		}
		call, err := store.BeginCall(ctx, scope, task)
		if err != nil {
			t.Fatal(err)
		}
		return call
	}
	status := func(call aitasks.Dispatch) (status int) {
		t.Helper()
		if err := f.pool.QueryRow(ctx, `SELECT COALESCE(status,0) FROM outbound_ai_rollout_calls WHERE id=$1`, call.ID).Scan(&status); err != nil {
			t.Fatal(err)
		}
		return status
	}
	lost, running := []aitasks.Dispatch{begin(), begin(), begin()}, begin()
	if closed, err := store.CloseLostCalls(ctx, time.Minute); err != nil || closed != 0 {
		t.Fatalf("closed %d calls inside the grace, %v", closed, err)
	}
	if _, err := f.pool.Exec(ctx, `INSERT INTO outbound_admission_leases(lease_id,integration_id,expires_at,ai_call)
		VALUES(gen_random_uuid(),$1,now()+interval '1 minute',jsonb_build_object('rollout',jsonb_build_object('call',$2::text)))`, f.offer.ID, running.ID); err != nil {
		t.Fatal(err)
	}
	if closed, err := store.CloseLostCalls(ctx, 0); err != nil || closed != 3 || status(running) != 0 {
		t.Fatalf("closed %d calls, the running one is %d, %v", closed, status(running), err)
	}
	review, err := store.Review(ctx, scope)
	if err != nil || review.OpenCalls != 1 {
		t.Fatalf("%d open calls, %v", review.OpenCalls, err)
	}
	// An earlier attempt whose cost is known does not make the lost one's known.
	if _, err := f.pool.Exec(ctx, `INSERT INTO outbound_ai_rollout_charges(lease_id,call_id,target_position,integration_id,model,cost_millicents,attempts,failed,uncertain)
		VALUES(gen_random_uuid(),$1,1,$2,'gpt-4o',5,1,true,false)`, lost[1].ID, f.offer.ID); err != nil {
		t.Fatal(err)
	}
	var task string
	if err := f.pool.QueryRow(ctx, `SELECT task_id::text FROM outbound_ai_rollout_calls WHERE id=$1`, lost[1].ID).Scan(&task); err != nil {
		t.Fatal(err)
	}
	if receipt, err := store.Receipt(ctx, scope, task); err != nil || !receipt.Uncertain || receipt.Open != 0 {
		t.Fatalf("receipt %+v, %v", receipt, err)
	}
	// The slow host finishes one after all, and lost calls stop no canary.
	if err := store.FinishCall(ctx, scope, lost[0], 200, 0); err != nil || status(lost[0]) != 200 {
		t.Fatalf("status %d, %v", status(lost[0]), err)
	}
	if err := store.FinishCall(ctx, scope, running, 200, 0); err != nil {
		t.Fatal(err)
	}
	if review, err = store.Review(ctx, scope); err != nil || review.OpenCalls != 0 || review.Rollout.State != "running" {
		t.Fatalf("%d open calls, canary %s, %v", review.OpenCalls, review.Rollout.State, err)
	}
}
