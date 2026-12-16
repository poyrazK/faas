//go:build !no_pg

package state_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

// adr: 20261214155209
// Amendment 1: apid's sweep meters each running session's billable use once,
// in whole MB-seconds, under the mode in effect. Off only advances the
// cursor; shadow adds it to the account's shadow month; live writes a
// usage_minutes row of meter_kind 'sandbox' keyed by the session, which the
// month totals keep under the session. Use metered under one mode is never
// metered again under another.
func TestPgStoreSandboxRunningBilling(t *testing.T) {
	store, pool, ctx := pgStoreWithPool(t)
	account := pgExecutionAccount(t, store, ctx, "sandbox-billing")
	sb := agents.New(pool)
	var sessionID string
	if err := pool.QueryRow(ctx, `INSERT INTO sandbox_sessions (account_id, preset, ram_mb, idle_timeout_sec, expires_at)
		VALUES ($1::uuid, 'codex', 1024, 600, now() + interval '1 hour') RETURNING id::text`, account.ID).Scan(&sessionID); err != nil {
		t.Fatalf("insert session: %v", err)
	}
	// setUse sets the session's cumulative billable use, as vmmd's frames do.
	setUse := func(billableMBMs int64) {
		t.Helper()
		if _, err := pool.Exec(ctx, `INSERT INTO sandbox_session_usage (sandbox_id, account_id, method, samples, expected_samples,
			measured_ms, paused_ms, frozen_ms, private_mb_ms, unpaused_private_mb_ms, billable_mb_ms, peak_private_mb, cold_boot)
			VALUES ($1::uuid, $2::uuid, 1, 1, 1, 1000, 0, 0, $3, $3, $3, 512, false)
			ON CONFLICT (sandbox_id) DO UPDATE SET private_mb_ms=$3, unpaused_private_mb_ms=$3, billable_mb_ms=$3, updated_at=now()`,
			sessionID, account.ID, billableMBMs); err != nil {
			t.Fatalf("set use: %v", err)
		}
	}
	meter := func(mode api.SandboxRunningBillingMode) agents.SandboxRunningMetered {
		t.Helper()
		got, err := sb.MeterSandboxRunningUse(ctx, mode, 100)
		if err != nil {
			t.Fatalf("meter %s: %v", mode, err)
		}
		return got
	}

	// Off: 60 s at 512 MB plus 700 MB-ms is metered as 30,720 whole
	// MB-seconds; the 700 MB-ms wait. Nothing is billed.
	setUse(512*60_000 + 700)
	if got := meter(api.SandboxRunningBillingOff); got.Sessions != 1 || got.MeteredMBMs != 512*60_000 {
		t.Fatalf("off metered %+v, want 1 session, %d MB-ms", got, 512*60_000)
	}
	if n := sandboxUsageRows(t, pool, ctx, sessionID); n != 0 {
		t.Fatalf("off wrote %d usage rows", n)
	}
	// The remainder waits; nothing new is metered twice.
	if got := meter(api.SandboxRunningBillingOff); got.Sessions != 0 {
		t.Fatalf("re-metered %+v", got)
	}

	// Shadow: 30 s more goes to the shadow month only.
	setUse(512*90_000 + 700)
	meter(api.SandboxRunningBillingShadow)
	var shadow int64
	if err := pool.QueryRow(ctx, `SELECT mb_seconds FROM sandbox_running_shadow_usage WHERE account_id=$1::uuid`, account.ID).Scan(&shadow); err != nil || shadow != 512*30 {
		t.Fatalf("shadow = %d, %v; want %d", shadow, err, 512*30)
	}
	if n := sandboxUsageRows(t, pool, ctx, sessionID); n != 0 {
		t.Fatalf("shadow wrote %d usage rows", n)
	}

	// Live: 10 s more, then 5 s more in the same minute, bill into one row
	// at k = AgentUsedRAMConversion. The use metered under off and shadow is
	// not billed.
	setUse(512*100_000 + 700)
	meter(api.SandboxRunningBillingLive)
	setUse(512*105_000 + 700)
	meter(api.SandboxRunningBillingLive)
	var rows int
	var mbSeconds int64
	if err := pool.QueryRow(ctx, `SELECT count(*), coalesce(sum(mb_seconds), 0) FROM usage_minutes
		WHERE sandbox_id=$1::uuid AND instance_id=$1::uuid AND meter_kind='sandbox' AND app_id IS NULL AND job_id IS NULL`,
		sessionID).Scan(&rows, &mbSeconds); err != nil {
		t.Fatal(err)
	}
	if want := int64(512*15) * api.AgentUsedRAMConversion; rows < 1 || mbSeconds != want {
		t.Fatalf("billed %d rows, %d MB-s; want %d MB-s", rows, mbSeconds, want)
	}
	var metered, shadowed, billed int64
	if err := pool.QueryRow(ctx, `SELECT metered_mb_ms, shadow_mb_ms, billed_mb_ms FROM sandbox_session_billing WHERE sandbox_id=$1::uuid`,
		sessionID).Scan(&metered, &shadowed, &billed); err != nil {
		t.Fatal(err)
	}
	if metered != 512*105_000 || shadowed != 512*30_000 || billed != 512*15_000 {
		t.Fatalf("cursor metered %d, shadow %d, billed %d", metered, shadowed, billed)
	}

	// Use is dated by the frame that reported it, not by the sweep: a frame
	// from two days ago bills into its own minute.
	if _, err := pool.Exec(ctx, `UPDATE sandbox_session_usage SET billable_mb_ms=billable_mb_ms+$2, updated_at=now() - interval '2 days'
		WHERE sandbox_id=$1::uuid`, sessionID, 512*1000); err != nil {
		t.Fatal(err)
	}
	meter(api.SandboxRunningBillingLive)
	var late int64
	if err := pool.QueryRow(ctx, `SELECT coalesce(sum(mb_seconds), 0) FROM usage_minutes
		WHERE sandbox_id=$1::uuid AND minute = (SELECT date_trunc('minute', updated_at) FROM sandbox_session_usage WHERE sandbox_id=$1::uuid)`,
		sessionID).Scan(&late); err != nil || late != 512 {
		t.Fatalf("late frame billed %d MB-s in its minute, %v; want 512", late, err)
	}

	// The account's month usage counts the session under its own subject.
	usage, err := store.UsageByMonth(ctx, account.ID, time.Now().UTC())
	if err != nil {
		t.Fatalf("UsageByMonth: %v", err)
	}
	var found bool
	for _, u := range usage {
		if u.AppID == sessionID && u.MBSeconds >= 512*15 {
			found = true
		}
	}
	if !found {
		t.Fatalf("month usage %+v lacks the session's %d+ MB-s", usage, 512*15)
	}
}

func sandboxUsageRows(t *testing.T, pool *pgxpool.Pool, ctx context.Context, sessionID string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM usage_minutes WHERE sandbox_id=$1::uuid`, sessionID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}
