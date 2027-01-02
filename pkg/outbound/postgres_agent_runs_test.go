package outbound

// adr: 20261027090010 — the agent run authorizer follows agentd's live lease, and the
// spend ledger is a hard cap over settled spend and live reservations.

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/migrations"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

// agentRunsPool applies the agent migrations over minimal accounts, tenants
// and integrations tables, as pkg/state/agents' tests do.
func agentRunsPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := pgtest.Open(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `CREATE TABLE accounts (id uuid PRIMARY KEY, plan text NOT NULL DEFAULT 'pro',
			status text NOT NULL DEFAULT 'active', abuse_hold_at timestamptz, overage_cap_cents bigint);
		-- ADR-20261214155209 amendment 4: admitting a run reads the owner's spend cap hold.
		CREATE TABLE account_spend_cap_holds (account_id uuid PRIMARY KEY, month date NOT NULL, cap_cents bigint NOT NULL,
			observed_cents bigint NOT NULL, reached_at timestamptz NOT NULL DEFAULT now());
		-- ADR-20261224160500: claiming a run reads whether its owner is blocked.
		CREATE TABLE orgs (id uuid PRIMARY KEY, personal_org boolean NOT NULL DEFAULT false, status text NOT NULL DEFAULT 'active',
			deleted_pending boolean NOT NULL DEFAULT false, abuse_hold_at timestamptz, plan text NOT NULL DEFAULT 'pro',
			overage_cap_cents bigint);
		CREATE TABLE platform_tenants (id uuid PRIMARY KEY, account_id uuid NOT NULL REFERENCES accounts(id), status text NOT NULL,
			UNIQUE (account_id, id));
		CREATE TABLE platform_tenant_plans (id uuid PRIMARY KEY, account_id uuid NOT NULL, currency text NOT NULL DEFAULT 'USD');
		CREATE TABLE platform_tenant_rate_cards (id uuid PRIMARY KEY DEFAULT gen_random_uuid(), account_id uuid NOT NULL, platform_tenant_id uuid NOT NULL,
			currency text NOT NULL, unit text NOT NULL DEFAULT 'request', effective_from timestamptz NOT NULL, created_at timestamptz NOT NULL DEFAULT now());
		CREATE TABLE platform_tenant_statements (id uuid PRIMARY KEY);
		CREATE TABLE platform_tenant_credit_grants (id uuid PRIMARY KEY);
		CREATE TABLE outbound_integrations (id uuid PRIMARY KEY, account_id uuid NOT NULL REFERENCES accounts(id),
			enabled boolean NOT NULL DEFAULT true, owner_kind text NOT NULL DEFAULT 'operator', ai_provider text, origin text NOT NULL DEFAULT 'https://api.openai.com');
		CREATE TABLE agent_contexts (id uuid PRIMARY KEY DEFAULT gen_random_uuid(), account_id uuid NOT NULL, name text NOT NULL, deleted_at timestamptz);
		CREATE TABLE agent_run_contexts (run_id uuid PRIMARY KEY, account_id uuid NOT NULL, context_id uuid NOT NULL,
			requested_version integer, version_id uuid, pinned_at timestamptz, created_at timestamptz NOT NULL DEFAULT now());
		CREATE TABLE github_installations (account_id uuid NOT NULL, installation_id bigint NOT NULL,
			sealed_at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY (account_id, installation_id));
		CREATE TABLE app_webhooks (id uuid PRIMARY KEY, account_id uuid NOT NULL, scope text NOT NULL DEFAULT 'app',
			enabled boolean NOT NULL DEFAULT true, event_filter text[] NOT NULL DEFAULT '{}', platform_tenant_id uuid,
			CONSTRAINT app_webhooks_scope_chk CHECK (true OR (cardinality(event_filter) <= 8) OR event_filter <@ ARRAY['agent_run.finished'::text] OR event_filter <@ ARRAY['platform_tenant.statement.finalized'::text]));
		CREATE TABLE dead_letter_events (source text NOT NULL, source_id uuid NOT NULL, event_payload jsonb NOT NULL);
		CREATE TABLE app_webhook_deliveries (id uuid PRIMARY KEY DEFAULT gen_random_uuid(), webhook_id uuid NOT NULL, app_id uuid,
			account_id uuid NOT NULL, event text NOT NULL, payload jsonb NOT NULL, source_event_id uuid);
		-- ADR-20261027090013: claiming a run counts the account's live
		-- sandbox sessions beside its runs.
		CREATE TABLE sandbox_sessions (id uuid PRIMARY KEY DEFAULT gen_random_uuid(), account_id uuid NOT NULL, state text NOT NULL, ram_mb integer NOT NULL DEFAULT 1024);
		CREATE TABLE apps (id uuid PRIMARY KEY, account_id uuid NOT NULL, slug text NOT NULL, status text NOT NULL);
		CREATE TABLE deployments (id uuid PRIMARY KEY, app_id uuid NOT NULL, scope text NOT NULL, status text NOT NULL,
			traffic_percent integer NOT NULL, rollout_state text NOT NULL, created_at timestamptz NOT NULL, deleted_at timestamptz,
			rootfs_key text NOT NULL DEFAULT '');
		-- ADR-20261223121730 amendment 2: a lost call's reservation is held until it settles.
		CREATE TABLE outbound_admission_leases (lease_id uuid PRIMARY KEY, ai_call jsonb);
		CREATE TABLE outbound_ai_settlements (lease_id uuid PRIMARY KEY);
		CREATE TABLE app_issues (id uuid PRIMARY KEY, app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE);
		CREATE TABLE agent_missions (id uuid PRIMARY KEY);
		CREATE TABLE layer_artifact_retention (storage_key text PRIMARY KEY, state text NOT NULL DEFAULT 'retained');`); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"20261029093503390_agent_runs.sql", "20261029093510563_agent_run_execution.sql",
		"20261029093517736_agent_run_model_access.sql", "20261029093524909_agent_run_checkout.sql", "20261029093538256_agent_deliveries.sql", "20261029093545429_agent_delivery_destinations.sql", "20261029093606948_agent_run_workflow_steps.sql",
		"20261030205907043_agent_version_pause_during_model_calls.sql",
		"20261031122245453_agent_run_usage.sql", "20261119124526531_agent_capability_policy.sql",
		"20261119125548984_agent_run_capability_ledger.sql", "20261119171603970_agent_run_approvals.sql",
		"20261120021243382_agent_run_approval_deadline_credit.sql",
		"20261222084955100_agent_run_taint.sql", "20261222163611100_agent_run_timeline.sql",
		"20261223201003100_agent_run_content.sql", "20261223201003300_agent_run_workspaces.sql", "20261225155208100_agent_conversations.sql",
		"20261228043124100_agent_conversation_questions.sql", "20261229073511100_agent_conversation_files.sql",
		"20261225193535100_agent_run_restarts.sql",
		"20261226230600100_agent_run_memories.sql", "20261226230600200_agent_run_memory_jobs.sql",
		"20261227122333100_agent_run_checkpoints.sql", "20270101095547100_agent_run_saved_checkouts.sql",
		// ADR-20261223120000: agents released with an app.
		// §11: gradual rollouts. Not at the end, where every branch adds its own.
		"20261226012107100_agent_rollouts.sql", "20261226012107300_agent_runs_version_fixed.sql",
		"20261223202430200_agents_as_code.sql", "20261223202430500_agent_dev_runs.sql",
		"20261223202430600_agent_release_tests.sql", "20261223202430800_agent_images.sql", "20261224200337200_agent_context_agent_bindings.sql",
		"20261224201203200_agent_offers.sql", "20261224201203300_platform_tenant_model_keys.sql", "20261224201203600_agent_customer_starts.sql",
		// ADR-20261222164500 amendment 8: admitting a run reads its offer's free runs.
		"20261224201203800_agent_page_sessions.sql", "20261226074231100_agent_offer_trials_connections.sql", "20261226074231200_agent_offer_trials_connections_validate.sql",
		"20261226074231400_agent_customer_schedules.sql",
		"20261225144905100_agent_run_results.sql", "20261227213909714_agent_run_mission_refusal.sql", "20270102102524100_agent_run_model_error.sql",
		// ADR-20261225073835: a run's claim reads the mission task it works on.
		"20261227143718200_agent_mission_task_records.sql", "20261228200232100_agent_mission_files.sql", "20261230115026100_agent_team_versions.sql", "20261230115026200_agent_mission_teams.sql",
		// ADR-20261223090000: reading a run looks up its issue.
		"20261223135145100_agent_run_issues.sql", "20261223135145200_agent_run_issue_erasure.sql",
		"20261227145927100_agent_offer_files_chat.sql", "20261227145927300_agent_customer_webhooks.sql",
		"20261227200529100_agent_run_issue_fixes.sql",
		"20261228001103100_agent_run_fanouts.sql", "20261228010000100_agent_public_page.sql",
		// ADR-20261227160000.
		"20261228052600100_agent_long_runs.sql", "20261228052600200_agent_long_runs_validate.sql", "20261228052600300_agent_run_caller_calls.sql", "20261228052600600_agent_prompt_fixes.sql",
		// ADR-20261228090000.
		"20261229101647100_agent_tool_rules.sql", "20261229101647200_agent_tool_rules_validate.sql",
		// ADR-20261222121500 amendment 5: claims, versions and grants read the loops.
		"20261229130249100_agent_run_loops.sql", "20261229130249200_agent_run_loops_validate.sql", "20261229130249400_agent_run_callers.sql", "20261229130249500_agent_run_scores.sql", "20261229130249600_agent_external_traces.sql",
		// ADR-20261226200000 §3: reading a version looks up its code.
		"20270101092000100_agent_code_versions.sql", "20270101092000200_agent_version_egress.sql",
		// ADR-20261225110748: a run counts as live while it is verified.
		"20261230081624100_agent_outcome_checks.sql", "20261230100526100_agent_run_fanout_chosen.sql", "20261231090000100_agent_outcome_check_kinds.sql",
		"20261231120408100_agent_offer_failed_checks.sql", "20261231120408200_agent_charge_disputes.sql",
		// ADR-20261222121500 amendment 8: automatic scores and score rules.
		"20261231194239100_agent_run_scoring.sql", "20261231194239200_agent_rollout_scores.sql",
		"20270101090500100_agent_widgets.sql", "20270101090500300_agent_conversation_visitors.sql"} {
		raw, err := migrations.FS.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := pgtest.ExecMigration(ctx, t, pool, string(raw), true); err != nil {
			t.Fatalf("apply %s: %v", name, err)
		}
	}
	return pool
}

func TestPostgresAgentRunsAuthorizeAndCap(t *testing.T) {
	pool := agentRunsPool(t)
	ctx := context.Background()
	account, tenant, integration, unnamed := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO accounts (id) VALUES ($1)`, account); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO platform_tenants VALUES ($1, $2, 'active')`, tenant, account); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO outbound_integrations (id, account_id, enabled, owner_kind, ai_provider)
		VALUES ($1, $3, true, 'customer', 'openai'), ($2, $3, true, 'customer', 'anthropic')`, integration, unnamed, account); err != nil {
		t.Fatal(err)
	}
	store := agents.New(pool)
	agent, _, err := store.CreateAgent(ctx, account, "triage", "", agents.VersionSpec{Harness: agents.Harness{Preset: "codex"},
		PromptTemplate: "go", TimeoutSec: 300, Integrations: map[string]string{"openai": integration}}, 10)
	if err != nil {
		t.Fatal(err)
	}
	run, _, err := store.AdmitRun(ctx, agents.Admission{AccountID: account, Agent: "triage", TenantID: tenant, Trigger: "api",
		Limits: agents.AdmitLimits{RunsPerDay: 10, QueuedMax: 10, TimeoutMaxSec: 3600, RAMMBMax: 4096}})
	if err != nil {
		t.Fatal(err)
	}
	lease := uuid.NewString()
	if _, found, err := store.ClaimRun(ctx, "agentd-1", lease, time.Minute, func(string) int { return 5 }); err != nil || !found {
		t.Fatalf("claim %v %v", found, err)
	}
	a, err := NewPostgresAgentRuns(pool)
	if err != nil {
		t.Fatal(err)
	}
	identity := AgentRunIdentity{AccountID: account, RunID: run.ID, LeaseToken: lease, TenantID: tenant, AgentID: agent.ID, AgentVersion: 1}
	if _, ok, err := a.AuthorizeAgentRun(ctx, identity, integration); err != nil || ok {
		t.Fatalf("a starting run was authorized: %v %v", ok, err)
	}
	if err := store.MarkRunning(ctx, run.ID, lease, "agents-1", "agent-"+run.ID, 1000); err != nil {
		t.Fatal(err)
	}
	grant, ok, err := a.AuthorizeAgentRun(ctx, identity, integration)
	if err != nil || !ok || grant.TenantID != tenant || grant.AIBudgetMillicents != 1000 || grant.Context != nil {
		t.Fatalf("grant %+v %v %v", grant, ok, err)
	}
	// ADR-20261218233807 amendment 10: the agent's context package.
	if _, err := pool.Exec(ctx, `INSERT INTO agent_context_agent_bindings (agent_id, account_id, package, version) VALUES ($1, $2, 'reviews', 2)`, agent.ID, account); err != nil {
		t.Fatal(err)
	}
	if grant, ok, err = a.AuthorizeAgentRun(ctx, identity, integration); err != nil || !ok || grant.Context == nil || *grant.Context != (BindingContext{Package: "reviews", Version: 2}) {
		t.Fatalf("bound grant %+v %v %v", grant, ok, err)
	}
	// A suite trial keeps its arm's package apart from the agent's own.
	for name, bound := range map[string]bool{"shop": true, "suite-6f1f-live": false} {
		contextID := uuid.NewString()
		if _, err := pool.Exec(ctx, `INSERT INTO agent_contexts (id, account_id, name) VALUES ($1, $2, $3)`, contextID, account, name); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO agent_run_contexts (run_id, account_id, context_id) VALUES ($1, $2, $3) ON CONFLICT (run_id) DO UPDATE SET context_id = excluded.context_id`, run.ID, account, contextID); err != nil {
			t.Fatal(err)
		}
		if grant, ok, err = a.AuthorizeAgentRun(ctx, identity, integration); err != nil || !ok || (grant.Context != nil) != bound {
			t.Fatalf("run with context %s: %+v %v %v", name, grant, ok, err)
		}
	}
	refused := map[string]struct {
		mutate      func(*AgentRunIdentity)
		integration string
	}{
		"another lease":       {func(i *AgentRunIdentity) { i.LeaseToken = uuid.NewString() }, integration},
		"another tenant":      {func(i *AgentRunIdentity) { i.TenantID = "" }, integration},
		"another version":     {func(i *AgentRunIdentity) { i.AgentVersion = 2 }, integration},
		"an unnamed provider": {func(*AgentRunIdentity) {}, unnamed},
	}
	for name, tc := range refused {
		i := identity
		tc.mutate(&i)
		if _, ok, err := a.AuthorizeAgentRun(ctx, i, tc.integration); err != nil || ok {
			t.Errorf("%s was authorized: %v %v", name, ok, err)
		}
	}

	// adr: 20261222121500 amendment 5 — a loop is new once per tool, stops the
	// run once, and the grant then says so.
	for _, tc := range []struct {
		tool    string
		repeats int
		stop    bool
		want    AgentRunLoopNote
	}{{"Bash", 5, false, AgentRunLoopNote{First: true}}, {"Bash", 6, false, AgentRunLoopNote{}}, {"Edit", 5, false, AgentRunLoopNote{First: true}},
		{"Bash", 7, true, AgentRunLoopNote{Stopped: true}}, {"Bash", 5, true, AgentRunLoopNote{}}} {
		if note, err := a.NoteAgentRunLoop(ctx, identity, tc.tool, tc.repeats, 1, tc.stop); err != nil || note != tc.want {
			t.Fatalf("%+v: note %+v %v", tc, note, err)
		}
	}
	var repeats int
	if err := pool.QueryRow(ctx, `SELECT repeats FROM agent_run_loops WHERE run_id = $1 AND tool = 'Bash'`, run.ID).Scan(&repeats); err != nil || repeats != 7 {
		t.Fatalf("longest loop %d %v", repeats, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE agent_versions SET loop_limit = 7 WHERE agent_id = $1`, agent.ID); err != nil {
		t.Fatal(err)
	}
	if grant, ok, err = a.AuthorizeAgentRun(ctx, identity, integration); err != nil || !ok || !grant.LoopStopped || grant.LoopLimit != 7 {
		t.Fatalf("stopped grant %+v %v %v", grant, ok, err)
	}

	// adr: 20261222164500 — suspending the tenant stops its run's next call.
	setTenant := func(status string) {
		t.Helper()
		if _, err := pool.Exec(ctx, `UPDATE platform_tenants SET status = $2 WHERE id = $1`, tenant, status); err != nil {
			t.Fatal(err)
		}
	}
	setTenant("suspended")
	if _, ok, err := a.AuthorizeAgentRun(ctx, identity, integration); err != nil || ok {
		t.Fatalf("a suspended tenant's run was authorized: %v %v", ok, err)
	}
	setTenant("active")
	if _, ok, err := a.AuthorizeAgentRun(ctx, identity, integration); err != nil || !ok {
		t.Fatalf("a reactivated tenant's run was refused: %v %v", ok, err)
	}

	// adr: 20261222164500 — the revision the run was admitted under decides
	// whose key it uses, whatever the offer says now.
	setKey := func(key string) {
		t.Helper()
		if _, err := pool.Exec(ctx, `INSERT INTO agent_offers (agent_id, account_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, agent.ID, account); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO agent_offer_revisions (agent_id, revision, title, pricing_model, price_millicents, model_key)
			VALUES ($1, 1, 'T', 'per_run', 1, $2) ON CONFLICT (agent_id, revision) DO UPDATE SET model_key = $2`, agent.ID, key); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `UPDATE agent_runs SET offer_revision = 1 WHERE id = $1`, run.ID); err != nil {
			t.Fatal(err)
		}
	}
	for _, key := range []string{api.AgentModelKeyCustomer, api.AgentModelKeySeller} {
		setKey(key)
		if grant, ok, err := a.AuthorizeAgentRun(ctx, identity, integration); err != nil || !ok || grant.CustomerKey != (key == api.AgentModelKeyCustomer) {
			t.Fatalf("grant under model_key %s = %+v %v %v", key, grant, ok, err)
		}
	}

	expires := time.Now().Add(time.Minute)
	var refusal AgentRunSpendDecision
	reserve := func(lease string, cost int64, until time.Time) bool {
		t.Helper()
		decision, err := a.ReserveAgentRunSpend(ctx, run.ID, account, lease, 1000, cost, until)
		if err != nil {
			t.Fatal(err)
		}
		refusal = decision
		return decision.Granted
	}
	refusedLast := func() bool {
		t.Helper()
		var set bool
		if err := pool.QueryRow(ctx, `SELECT refused_at IS NOT NULL FROM agent_run_ai_spend WHERE run_id = $1`, run.ID).Scan(&set); err != nil {
			t.Fatal(err)
		}
		return set
	}
	if !reserve("lease-a", 600, expires) || refusedLast() || reserve("lease-b", 600, expires) {
		t.Fatal("two reservations passed the cap together")
	}
	if refusal.LeftMillicents != 1000 || refusal.HeldMillicents != 600 {
		t.Fatalf("refusal with 600 of 1000 held = %+v", refusal)
	}
	// adr: 20261224190100 — the latest call's refusal is kept, until one fits.
	if !refusedLast() {
		t.Fatal("the refusal was not recorded")
	}
	if err := a.SettleAgentRunSpend(ctx, run.ID, "lease-a", 300); err != nil {
		t.Fatal(err)
	}
	if !reserve("lease-c", 600, expires) || reserve("lease-d", 200, expires) {
		t.Fatal("settled spend plus reservations was not the cap")
	}
	if refusal.LeftMillicents != 700 || refusal.HeldMillicents != 600 {
		t.Fatalf("refusal with 300 spent and 600 held = %+v", refusal)
	}
	if err := a.ReleaseAgentRunSpend(ctx, "lease-c"); err != nil {
		t.Fatal(err)
	}
	if !reserve("lease-e", 600, time.Now().Add(-time.Second)) || !reserve("lease-f", 700, expires) {
		t.Fatal("a lapsed reservation still held the cap")
	}
	if refusedLast() {
		t.Fatal("a call that fits did not clear the refusal")
	}
	// Amendment 1: so is why the latest call failed, until one is admitted.
	failure := func() (got string) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT coalesce(model_error_outcome || ' ' || model_error_message, '') FROM agent_run_ai_spend WHERE run_id = $1`, run.ID).Scan(&got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	note := func(run AgentRunIdentity, took time.Duration) {
		t.Helper()
		if err := a.NoteAgentRunModelError(ctx, run, took, api.AgentOutcomeModelRefused, "why"); err != nil {
			t.Fatal(err)
		}
	}
	if reserve("lease-h", 1000, expires) {
		t.Fatal("a call passed the cap")
	}
	if note(identity, time.Minute); !refusedLast() || failure() != "" {
		t.Fatalf("a call that began before the refusal: refused %v, %q", refusedLast(), failure())
	}
	if note(identity, 0); refusedLast() || failure() != "model_refused why" {
		t.Fatalf("after a failed call: refused %v, %q", refusedLast(), failure())
	}
	if !reserve("lease-i", 0, expires) || failure() == "" {
		t.Fatal("a free call cleared the failure")
	}
	if err := a.ForgetAgentRunModelError(ctx, identity); err != nil || failure() != "" {
		t.Fatalf("an answered call kept %q %v", failure(), err)
	}
	lost := identity
	lost.LeaseToken = uuid.NewString()
	if note(lost, 0); failure() != "" {
		t.Fatalf("a lost attempt's call left %q", failure())
	}
	if note(identity, 0); a.ReleaseAgentRunSpend(ctx, "lease-f") != nil || !reserve("lease-f", 700, expires) || failure() != "" {
		t.Fatalf("an admitted call kept %q", failure())
	}
	if err := a.SettleAgentRunSpend(ctx, run.ID, "lease-f", 700); err != nil {
		t.Fatal(err)
	}
	if reserve("lease-g", 0, expires) {
		t.Fatal("a run at its cap reserved another call")
	}
	var spent, calls int64
	if err := pool.QueryRow(ctx, `SELECT spent_millicents, calls FROM agent_run_ai_spend WHERE run_id = $1`, run.ID).Scan(&spent, &calls); err != nil ||
		spent != 1000 || calls != 2 {
		t.Fatalf("spend %d calls %d %v", spent, calls, err)
	}

	if _, err := store.CancelRun(ctx, account, run.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := a.AuthorizeAgentRun(ctx, identity, integration); err != nil || ok {
		t.Fatalf("a run with a cancel request was authorized: %v %v", ok, err)
	}
}

// adr: 20261222121500 — amendment 6: a host is the account's own by a live
// app's name or a verified custom domain.
func TestAppHostsOwns(t *testing.T) {
	pool := agentRunsPool(t)
	ctx := context.Background()
	mine, theirs := uuid.NewString(), uuid.NewString()
	if _, err := pool.Exec(ctx, `CREATE EXTENSION IF NOT EXISTS citext;
		CREATE TABLE custom_domains (domain citext PRIMARY KEY, app_id uuid NOT NULL, verified_at timestamptz)`); err != nil {
		t.Fatal(err)
	}
	for _, app := range []struct{ id, account, slug, status string }{
		{uuid.NewString(), mine, "shop", "active"}, {uuid.NewString(), mine, "old", "deleted"}, {uuid.NewString(), theirs, "theirs", "active"},
	} {
		if _, err := pool.Exec(ctx, `INSERT INTO apps (id, account_id, slug, status) VALUES ($1, $2, $3, $4)`, app.id, app.account, app.slug, app.status); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO custom_domains VALUES ($1, $2, now()), ($3, $2, NULL)`, app.slug+".example.com", app.id, "new."+app.slug+".example.com"); err != nil {
			t.Fatal(err)
		}
	}
	runs, err := NewPostgresAgentRuns(pool)
	if err != nil {
		t.Fatal(err)
	}
	hosts := &AppHosts{Runs: runs, Domain: "gregale.dev"}
	for host, want := range map[string]bool{
		"shop.gregale.dev": true, "SHOP.gregale.dev.": true, "shop.example.com": true, "Shop.Example.com": true,
		"new.shop.example.com": false, "old.gregale.dev": false, "old.example.com": false, "theirs.gregale.dev": false, "theirs.example.com": false,
		"shop.gregale.dev.evil.test": false, "shop.evil.test": false, "gregale.dev": false, "shop": false, "": false,
	} {
		if got, err := hosts.Owns(ctx, mine, host); err != nil || got != want {
			t.Errorf("%q: %v %v, want %v", host, got, err, want)
		}
	}
	hosts.Domain = ""
	if got, err := hosts.Owns(ctx, mine, "shop.gregale.dev"); err != nil || got {
		t.Errorf("without an apps domain only custom domains are found: %v %v", got, err)
	}
}
