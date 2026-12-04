package state_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// ADR-045 amendment 2: alert_rules_cron_missed_runs_chk keeps the rule a
// production app webhook rule on gt/gte, cron_id may narrow it, and
// CronLastSuccesses finds each cron's newest successful HTTP or command run.
func TestPgCronMissedRuns(t *testing.T) {
	store, pool, ctx := pgStoreWithPool(t)
	suffix := uuid.NewString()[:8]
	account, err := store.CreateAccount(ctx, "cron-missed-"+suffix+"@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "cron-missed-" + suffix,
		Type: state.AppTypeApp, Status: state.AppActive, RAMMB: 128, MaxConcurrency: 1})
	if err != nil {
		t.Fatal(err)
	}
	httpCron, err := store.CreateCron(ctx, app.ID, "0 * * * *", "/bill", true)
	if err != nil {
		t.Fatal(err)
	}
	idle, err := store.CreateCron(ctx, app.ID, "0 * * * *", "/idle", true)
	if err != nil {
		t.Fatal(err)
	}

	rule := pgSampleAlertRule(account.ID, app.ID)
	rule.Metric, rule.Comparison, rule.Threshold, rule.CronID = state.AlertMetricCronMissedRuns, state.AlertGte, 3, httpCron.ID
	created, err := store.CreateAlertRule(ctx, rule)
	if err != nil || created.CronID != httpCron.ID {
		t.Fatalf("cron_missed_runs rule = %+v, %v", created, err)
	}
	for name, stmt := range map[string]string{
		"lt comparison":   `update alert_rules set comparison = 'lt' where id = $1::uuid`,
		"rollback action": `update alert_rules set action = 'rollback' where id = $1::uuid`,
		"no app":          `update alert_rules set app_id = null where id = $1::uuid`,
	} {
		_, err := pool.Exec(ctx, stmt, created.ID)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "23514" {
			t.Fatalf("%s: err = %v, want check violation", name, err)
		}
	}

	now := time.Now().UTC().Truncate(time.Second)
	insertRun := func(cronID, state string, due time.Time) {
		t.Helper()
		if _, err := pool.Exec(ctx, `insert into invocations (account_id, app_id, source, path, state, due_at, created_at, completed_at, deployment_scope, cron_id)
			values ($1::uuid, $2::uuid, 'cron', '/bill', $3, $4, $4, $4, '', $5::uuid)`, account.ID, app.ID, state, due, cronID); err != nil {
			t.Fatal(err)
		}
	}
	insertRun(httpCron.ID, "completed", now.Add(-3*time.Hour))
	insertRun(httpCron.ID, "completed", now.Add(-2*time.Hour))
	insertRun(httpCron.ID, "failed", now.Add(-time.Hour))

	// A command cron's success is its succeeded task's scheduled time.
	commandCron, err := store.CreateCron(ctx, app.ID, "30 * * * *", "/", true)
	if err != nil {
		t.Fatal(err)
	}
	deployment, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:cron"})
	if err != nil {
		t.Fatal(err)
	}
	scheduled := now.Add(-90 * time.Minute)
	if _, err := pool.Exec(ctx, `insert into app_tasks (account_id, app_id, deployment_id, kind, command, deployment_scope, artifact_key, image_digest,
			timeout_seconds, cron_id, scheduled_for, status, started_at, finished_at, created_at)
		values ($1::uuid, $2::uuid, $3::uuid, 'cron', ARRAY['bin/export'], 'default', 'cron.ext4', 'sha256:cron', 60, $4::uuid, $5, 'succeeded', $5, $5, $5)`,
		account.ID, app.ID, deployment.ID, commandCron.ID, scheduled); err != nil {
		t.Fatal(err)
	}

	got, err := store.CronLastSuccesses(ctx, app.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !got[httpCron.ID].Equal(now.Add(-2 * time.Hour)) {
		t.Fatalf("http cron last success %v, want the newest completed run's due time %v", got[httpCron.ID], now.Add(-2*time.Hour))
	}
	if !got[commandCron.ID].Equal(scheduled) {
		t.Fatalf("command cron last success %v, want %v", got[commandCron.ID], scheduled)
	}
	if _, ok := got[idle.ID]; ok {
		t.Fatalf("a cron without a success is listed: %v", got)
	}
}
