package state_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261209184217 — the mcp_error_spike preset is seeded over the MCP
// protocol error-rate metric, and the rule preset enabling builds from it
// (the metric's default traffic gate and sustain) passes alert_rules'
// MCP check, which a rule without them fails.
func TestPGMCPErrorSpikePreset(t *testing.T) {
	store, pool, ctx := pgStoreWithPool(t)
	preset, err := store.AlertPresetByName(ctx, "mcp_error_spike")
	if err != nil || preset.Metric != api.MetricMCPProtocolErrorRate || preset.Category != "reliability" || preset.Comparison != "gt" ||
		preset.Threshold != 5 || preset.WindowSpec != "15m" || !preset.EnabledInCatalog || preset.MinimumPlan != "hobby" {
		t.Fatalf("preset=%+v err=%v", preset, err)
	}
	acct, err := store.CreateAccount(ctx, "mcp-spike-"+uuid.NewString()+"@example.com", api.PlanHobby)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "spike-" + uuid.NewString()[:8], Type: state.AppTypeApp, Runtime: "node22", Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	const insert = `INSERT INTO alert_rules
		(account_id, app_id, name, metric, comparison, threshold, window_spec, webhook_url, webhook_secret_sealed, action, mcp_min_calls, mcp_for_minutes)
		VALUES ($1, $2, $3, $4, $5, $6, $7, 'https://example.com/hook', '\x00', 'webhook', $8, $9)`
	minCalls, forMinutes := api.MCPProtocolAlertDefaults(preset.Metric, nil, nil)
	if _, err := pool.Exec(ctx, insert, acct.ID, app.ID, "spike", preset.Metric, preset.Comparison, preset.Threshold, preset.WindowSpec, minCalls, forMinutes); err != nil {
		t.Fatalf("preset rule rejected: %v", err)
	}
	_, err = pool.Exec(ctx, insert, acct.ID, app.ID, "spike without gate", preset.Metric, preset.Comparison, preset.Threshold, preset.WindowSpec, 0, 0)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23514" {
		t.Fatalf("rule without the MCP gate: err=%v, want check violation", err)
	}
}
