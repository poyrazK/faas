//go:build !no_pg

package state_test

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/events"
	"github.com/onebox-faas/faas/pkg/state"
)

// TestPg_PlatformEventTriggersPublish drives every branch of the platform
// event triggers (ADR-20261207230000) whose producers have no compact store
// fixture. Each runs on a constraint-free temporary copy of its table, with
// the table's name so TG_TABLE_NAME matches, carrying the real trigger
// function; PL/pgSQL resolves column references only when a branch runs, so
// this is what proves them.
func TestPg_PlatformEventTriggersPublish(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	acct, err := s.CreateAccount(ctx, "platform-triggers@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := s.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "platform-triggers", Type: state.AppTypeApp, RAMMB: 512, MaxConcurrency: 1, IdleTimeoutS: 60})
	if err != nil {
		t.Fatal(err)
	}
	subs := state.Store(s).(state.EventSubscriptionStore)
	for _, sub := range [][2]string{{api.IssueEventSource, "issue.*"}, {api.JobEventSource, "job.*"},
		{api.AlertEventSource, "alert.*"}, {api.BudgetEventSource, "budget.*"}, {api.PostgresEventSource, "postgres.*"},
		{api.ProductEventSource, "product.*"}, {api.AppEventSource, "app.*"}} {
		if _, _, err := subs.UpsertEventSubscription(ctx, acct.ID, app.ID, sub[0], sub[1], json.RawMessage(`{}`)); err != nil {
			t.Fatal(err)
		}
	}
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := conn.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	shadow := func(table, trigger string) {
		t.Helper()
		exec(`CREATE TEMP TABLE ` + table + ` AS SELECT * FROM public.` + table + ` WITH NO DATA`)
		exec(trigger)
	}
	shadow("app_issues", `CREATE TRIGGER t AFTER INSERT OR UPDATE OF state, regression_count, assignee_account_id, assignee_team_id
		ON pg_temp.app_issues FOR EACH ROW EXECUTE FUNCTION publish_issue_platform_events()`)
	shadow("job_runs", `CREATE TRIGGER t AFTER UPDATE OF aggregate_status ON pg_temp.job_runs FOR EACH ROW EXECUTE FUNCTION publish_job_run_platform_events()`)
	shadow("alert_episodes", `CREATE TRIGGER t AFTER INSERT OR UPDATE OF resolved_at ON pg_temp.alert_episodes FOR EACH ROW EXECUTE FUNCTION publish_alert_episode_platform_events()`)
	shadow("financial_budget_alerts", `CREATE TRIGGER t AFTER INSERT ON pg_temp.financial_budget_alerts FOR EACH ROW EXECUTE FUNCTION publish_budget_platform_events()`)
	shadow("financial_budget_stops", `CREATE TRIGGER t AFTER INSERT ON pg_temp.financial_budget_stops FOR EACH ROW EXECUTE FUNCTION publish_budget_platform_events()`)
	shadow("managed_postgres_databases", `CREATE TRIGGER t AFTER UPDATE OF state ON pg_temp.managed_postgres_databases FOR EACH ROW EXECUTE FUNCTION publish_managed_postgres_platform_events()`)
	shadow("product_control_overdue_holds", `CREATE TRIGGER t AFTER INSERT OR DELETE ON pg_temp.product_control_overdue_holds FOR EACH ROW EXECUTE FUNCTION publish_product_overdue_platform_events()`)
	shadow("product_control_customers", `CREATE TRIGGER t AFTER INSERT OR UPDATE OF plan, revision, suspended, payment_method_at, trial_resolved_at
		ON pg_temp.product_control_customers FOR EACH ROW EXECUTE FUNCTION publish_product_customer_platform_events()`)
	exec(`CREATE TEMP TABLE alert_rules AS SELECT * FROM public.alert_rules WITH NO DATA`)
	exec(`CREATE TEMP TABLE issue_group_links AS SELECT * FROM public.issue_group_links WITH NO DATA`)
	shadow("app_wake_transitions", `CREATE TRIGGER t AFTER UPDATE OF completed_at ON pg_temp.app_wake_transitions FOR EACH ROW EXECUTE FUNCTION publish_app_transition_platform_events('app.woken')`)

	issue, job, run, rule, policy, db, tenant := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	exec(`INSERT INTO pg_temp.app_issues (id, account_id, app_id, environment, state, regression_count, title) VALUES ($1, $2, $3, 'production', 'open', 0, 'secret title')`, issue, acct.ID, app.ID)
	exec(`UPDATE pg_temp.app_issues SET regression_count = 1 WHERE id = $1`, issue)
	exec(`UPDATE pg_temp.app_issues SET state = 'resolved', fixed_deployment_id = gen_random_uuid() WHERE id = $1`, issue)
	exec(`UPDATE pg_temp.app_issues SET state = 'ignored' WHERE id = $1`, issue)
	exec(`UPDATE pg_temp.app_issues SET state = 'open' WHERE id = $1`, issue)
	exec(`UPDATE pg_temp.app_issues SET assignee_account_id = $2 WHERE id = $1`, issue, acct.ID)
	// A merged member follows its canonical issue and publishes nothing.
	member := uuid.New()
	exec(`INSERT INTO pg_temp.issue_group_links (issue_id, canonical_issue_id, app_id, environment) VALUES ($1, $2, $3, 'production')`, member, issue, app.ID)
	exec(`INSERT INTO pg_temp.app_issues (id, account_id, app_id, environment, state, regression_count) VALUES ($1, $2, $3, 'production', 'open', 0)`, member, acct.ID, app.ID)
	exec(`UPDATE pg_temp.app_issues SET state = 'resolved' WHERE id = $1`, member)
	// An occurrence that changes nothing publishes nothing.
	exec(`UPDATE pg_temp.app_issues SET state = state, regression_count = regression_count WHERE id = $1`, issue)

	exec(`INSERT INTO pg_temp.job_runs (id, job_id, account_id, aggregate_status, tasks_succeeded, tasks_failed, tasks_cancelled) VALUES ($1, $2, $3, 'running', 0, 0, 0)`, run, job, acct.ID)
	exec(`UPDATE pg_temp.job_runs SET aggregate_status = 'succeeded', tasks_succeeded = 3 WHERE id = $1`, run)
	exec(`UPDATE pg_temp.job_runs SET aggregate_status = 'failed' WHERE id = $1`, run) // already terminal

	// A live rule's episode carries only the rule; the event takes the
	// rule's app and metric.
	exec(`INSERT INTO pg_temp.alert_rules (id, account_id, app_id, name, metric) VALUES ($1, $2, $3, 'secret rule', 'error_rate')`, rule, acct.ID, app.ID)
	exec(`INSERT INTO pg_temp.alert_episodes (id, rule_id, account_id, opened_at) VALUES (gen_random_uuid(), $1, $2, now())`, rule, acct.ID)
	exec(`UPDATE pg_temp.alert_episodes SET resolved_at = now() WHERE rule_id = $1`, rule)

	exec(`INSERT INTO pg_temp.financial_budget_alerts (id, account_id, policy_id, revision, period_start, threshold_millicents) VALUES (gen_random_uuid(), $1, $2, 1, date_trunc('month', now()), 500000)`, acct.ID, policy)
	exec(`INSERT INTO pg_temp.financial_budget_stops (id, account_id, policy_id, revision, period_start, period_end, resume_rule) VALUES (gen_random_uuid(), $1, $2, 1, date_trunc('month', now()), date_trunc('month', now()) + interval '1 month', 'manual')`, acct.ID, policy)

	exec(`INSERT INTO pg_temp.managed_postgres_databases (id, account_id, state) VALUES ($1, $2, 'provisioning')`, db, acct.ID)
	exec(`UPDATE pg_temp.managed_postgres_databases SET state = 'ready' WHERE id = $1`, db)
	exec(`UPDATE pg_temp.managed_postgres_databases SET state = 'failed', last_error_code = 'disk_full' WHERE id = $1`, db)
	exec(`UPDATE pg_temp.managed_postgres_databases SET state = 'deleted' WHERE id = $1`, db)

	exec(`INSERT INTO pg_temp.product_control_overdue_holds (app_id, tenant_id, account_id, document_id, due_at) VALUES ($1, $2, $3, gen_random_uuid(), now())`, app.ID, tenant, acct.ID)
	exec(`DELETE FROM pg_temp.product_control_overdue_holds WHERE tenant_id = $1`, tenant)
	// A hold removed with its app (a cascade) is no payment.
	exec(`INSERT INTO pg_temp.product_control_overdue_holds (app_id, tenant_id, account_id, document_id, due_at) VALUES (gen_random_uuid(), $1, $2, gen_random_uuid(), now())`, tenant, acct.ID)
	exec(`DELETE FROM pg_temp.product_control_overdue_holds WHERE tenant_id = $1`, tenant)

	exec(`INSERT INTO pg_temp.product_control_customers (account_id, app_id, tenant_id, revision, plan, suspended, trial_ends_at) VALUES ($1, $2, $3, 'r1', 'pro', false, now())`, acct.ID, app.ID, tenant)
	exec(`UPDATE pg_temp.product_control_customers SET trial_resolved_at = now(), plan = 'free' WHERE tenant_id = $1`, tenant)
	other := uuid.New()
	exec(`INSERT INTO pg_temp.product_control_customers (account_id, app_id, tenant_id, revision, plan, suspended, trial_ends_at) VALUES ($1, $2, $3, 'r1', 'pro', false, now())`, acct.ID, app.ID, other)
	exec(`UPDATE pg_temp.product_control_customers SET trial_resolved_at = now(), payment_method_at = now() WHERE tenant_id = $1`, other)

	exec(`INSERT INTO pg_temp.app_wake_transitions (id, app_id) VALUES (gen_random_uuid(), $1)`, app.ID)
	exec(`UPDATE pg_temp.app_wake_transitions SET completed_at = now() WHERE app_id = $1`, app.ID)

	works := state.Store(s).(state.PublishedEventWorkStore)
	var types []string
	for {
		work, err := works.ClaimDuePublishedEvent(ctx, time.Now().Add(24*time.Hour))
		if errors.Is(err, state.ErrNotFound) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		var envelope events.Envelope
		if err = json.Unmarshal(work.Payload, &envelope); err != nil {
			t.Fatal(err)
		}
		if err = envelope.Validate(); err != nil {
			t.Fatalf("invalid envelope %s: %v", work.Payload, err)
		}
		if strings.Contains(string(work.Payload), "secret") {
			t.Fatalf("free text in a platform event: %s", work.Payload)
		}
		if err = works.FinishPublishedEvent(ctx, work.ID, work.ClaimToken, nil); err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(envelope.Type, "alert.") {
			var data map[string]any
			_ = json.Unmarshal(envelope.Data, &data)
			if data["app_id"] != app.ID || data["metric"] != "error_rate" || envelope.Producer != "app:"+app.ID {
				t.Fatalf("alert event lacks the rule's app and metric: %s", work.Payload)
			}
		}
		types = append(types, envelope.Type)
	}
	sort.Strings(types)
	want := []string{
		"alert.opened", "alert.resolved", "app.woken",
		"budget.stopped", "budget.threshold_crossed",
		"issue.assigned", "issue.created", "issue.ignored", "issue.regressed", "issue.reopened", "issue.resolved",
		"job.run_finished",
		"postgres.deleted", "postgres.failed", "postgres.ready",
		"product.customer.created", "product.customer.created",
		// The second block is the cascade case's hold; its removal publishes nothing.
		"product.customer.overdue_blocked", "product.customer.overdue_blocked", "product.customer.overdue_unblocked",
		"product.customer.payment_method_saved", "product.customer.trial_converted", "product.customer.trial_fell_back",
	}
	if strings.Join(types, ",") != strings.Join(want, ",") {
		t.Fatalf("platform events =\n%s\nwant\n%s", strings.Join(types, ","), strings.Join(want, ","))
	}
}
