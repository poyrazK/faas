package state_test

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20270101090000 §5 — the metric counts what the account's sessions were
// refused in the window, and its rule takes only its own shape.
func TestPgSandboxRefusals(t *testing.T) {
	store, pool, ctx := pgStoreWithPool(t)
	account, err := store.CreateAccount(ctx, "sbx-refusals-"+uuid.NewString()[:8]+"@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "sbx-ref-" + uuid.NewString()[:8],
		Type: state.AppTypeApp, Status: state.AppActive, RAMMB: 128, MaxConcurrency: 1})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	refuse := func(sandbox uuid.UUID, host, reason string, ago time.Duration) {
		t.Helper()
		if _, err := pool.Exec(ctx, `INSERT INTO sandbox_traffic_refusals (sandbox_id, refused_at, host, port, protocol, reason, expires_at)
			VALUES ($1, $2, $3, 443, 'tcp', $4, now() + interval '1 day')`, sandbox, now.Add(-ago), host, reason); err != nil {
			t.Fatal(err)
		}
	}
	session := func(accountID, sessionState string, updated time.Time) uuid.UUID {
		t.Helper()
		id := uuid.New()
		if _, err := pool.Exec(ctx, `INSERT INTO sandbox_sessions (id, account_id, kind, preset, ram_mb, network_mode, state, idle_timeout_sec, expires_at, updated_at, closed_at)
			VALUES ($1, $2, 'ephemeral', 'codex', 1024, 'web', $3, 600, now() + interval '1 hour', $4, CASE WHEN $3 = 'closed' THEN now() END)`, id, accountID, sessionState, updated); err != nil {
			t.Fatal(err)
		}
		return id
	}
	other, err := store.CreateAccount(ctx, "sbx-refusals-other-"+uuid.NewString()[:8]+"@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	a, b := session(account.ID, "queued", now.Add(-5*time.Hour)), session(account.ID, "closed", now)
	refuse(a, "evil.example", "policy", time.Minute)
	refuse(b, "evil.example", "policy", time.Minute)
	refuse(b, "10.0.0.5", "platform", time.Minute)
	refuse(a, "evil.example", "policy", 2*time.Hour)
	refuse(a, "busy.example", "budget", time.Minute)
	refuse(session(other.ID, "queued", now), "evil.example", "policy", time.Minute)
	if _, err := pool.Exec(ctx, `INSERT INTO sandbox_traffic (sandbox_id, minute, host, port, protocol, result, connections, not_allowed, bytes_up, bytes_down, expires_at)
		VALUES ($1, $2, '', 0, 'tcp', 'refused', 9, 4, 0, 0, now() + interval '1 day')`, a, now.Truncate(time.Minute)); err != nil {
		t.Fatal(err)
	}
	since := now.Add(-time.Hour)
	if n, err := store.CountSandboxRefusals(ctx, account.ID, since); err != nil || n != 7 {
		t.Fatalf("count = %d, %v; want 3 listed and 4 past the cap", n, err)
	}
	list, err := store.ListSandboxRefusals(ctx, account.ID, since, 5)
	if err != nil || len(list) != 2 || list[0] != (state.SandboxRefusal{Host: "evil.example", Port: 443, Reason: "policy", Refusals: 2, Sandboxes: 2}) {
		t.Fatalf("list = %+v, %v", list, err)
	}

	rule := pgSampleAlertRule(account.ID, app.ID)
	rule.Metric, rule.Comparison, rule.Threshold, rule.WindowSpec = state.AlertMetricSandboxRefusedConnections, state.AlertGte, 100, state.AlertWindow1h
	if _, err := store.CreateAlertRule(ctx, rule); err != nil {
		t.Fatalf("rule refused: %v", err)
	}
	rule.WindowSpec = "7d"
	if _, err := store.CreateAlertRule(ctx, rule); err == nil {
		t.Fatal("a window longer than the shortest traffic log was accepted")
	}
}
