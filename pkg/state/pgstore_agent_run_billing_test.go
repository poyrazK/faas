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
// Amendment 3: apid's sweep meters each hosted agent run's recorded compute
// once, in whole MB-seconds, under the mode in effect, into the meter
// sandbox sessions use: off records the run as metered only, shadow adds it
// to the account's shadow month, live writes a usage_minutes row of
// meter_kind 'sandbox' keyed by the run. A run metered under one mode is
// never metered again under another.
func TestPgStoreAgentRunBilling(t *testing.T) {
	store, pool, ctx := pgStoreWithPool(t)
	account := pgExecutionAccount(t, store, ctx, "agent-run-billing")
	sb := agents.New(pool)
	var agentID string
	if err := pool.QueryRow(ctx, `INSERT INTO agents (account_id, name) VALUES ($1::uuid, 'triage') RETURNING id::text`, account.ID).Scan(&agentID); err != nil {
		t.Fatalf("insert agent: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO agent_versions (agent_id, version, account_id, harness_preset, prompt_template, timeout_sec)
		VALUES ($1::uuid, 1, $2::uuid, 'codex', 'triage', 300)`, agentID, account.ID); err != nil {
		t.Fatalf("insert agent version: %v", err)
	}
	// record inserts an ended run and its one usage record, as agentd does
	// when the run's VM ends, recorded age ago.
	runOf := agentID
	record := func(billableMBMs int64, age time.Duration) string {
		t.Helper()
		var runID string
		if err := pool.QueryRow(ctx, `INSERT INTO agent_runs (account_id, agent_id, agent_version, trigger, timeout_sec, state, finished_at)
			VALUES ($1::uuid, $2::uuid, 1, 'api', 300, 'succeeded', now()) RETURNING id::text`, account.ID, runOf).Scan(&runID); err != nil {
			t.Fatalf("insert run: %v", err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO agent_run_usage (run_id, account_id, method, samples, expected_samples,
			measured_ms, paused_ms, private_mb_ms, unpaused_private_mb_ms, billable_mb_ms, peak_private_mb, cold_boot, recorded_at)
			VALUES ($1::uuid, $2::uuid, 1, 1, 1, 1000, 0, $3, $3, $3, 512, false, now() - make_interval(secs => $4))`,
			runID, account.ID, billableMBMs, age.Seconds()); err != nil {
			t.Fatalf("record usage: %v", err)
		}
		return runID
	}
	meter := func(mode api.SandboxRunningBillingMode) agents.SandboxRunningMetered {
		t.Helper()
		got, err := sb.MeterAgentRunUse(ctx, mode, 100)
		if err != nil {
			t.Fatalf("meter %s: %v", mode, err)
		}
		return got
	}

	// Off: the run is recorded as metered, in whole MB-seconds, and nothing
	// is billed, then or under a later mode.
	off := record(512*60_000+700, 0)
	if got := meter(api.SandboxRunningBillingOff); got.Sessions != 1 || got.MeteredMBMs != 512*60_000 {
		t.Fatalf("off metered %+v, want 1 run, %d MB-ms", got, 512*60_000)
	}
	if got := meter(api.SandboxRunningBillingLive); got.Sessions != 0 {
		t.Fatalf("a run metered under off was metered again: %+v", got)
	}
	if n := agentRunUsageRows(t, pool, ctx, off); n != 0 {
		t.Fatalf("off wrote %d usage rows", n)
	}

	// Shadow: the shadow month only.
	shadowRun := record(512*30_000, 0)
	meter(api.SandboxRunningBillingShadow)
	var shadow int64
	if err := pool.QueryRow(ctx, `SELECT mb_seconds FROM sandbox_running_shadow_usage WHERE account_id=$1::uuid`, account.ID).Scan(&shadow); err != nil ||
		shadow != int64(512*30)*api.AgentUsedRAMConversion {
		t.Fatalf("shadow = %d, %v; want %d", shadow, err, 512*30)
	}
	if n := agentRunUsageRows(t, pool, ctx, shadowRun); n != 0 {
		t.Fatalf("shadow wrote %d usage rows", n)
	}

	// Live: one usage row per run at k = AgentUsedRAMConversion, dated by
	// when the usage was recorded, not by the sweep. A run under one
	// MB-second is metered and bills nothing.
	live := record(512*15_000, 0)
	late := record(512*1000, 48*time.Hour)
	tiny := record(900, 0)
	if got := meter(api.SandboxRunningBillingLive); got.Sessions != 3 || got.MeteredMBMs != 512*16_000 {
		t.Fatalf("live metered %+v, want 3 runs, %d MB-ms", got, 512*16_000)
	}
	for run, want := range map[string]int64{live: 512 * 15, late: 512, tiny: 0} {
		var rows int
		var mbSeconds int64
		if err := pool.QueryRow(ctx, `SELECT count(*), coalesce(sum(mb_seconds), 0) FROM usage_minutes
			WHERE sandbox_id=$1::uuid AND instance_id=$1::uuid AND meter_kind='sandbox' AND app_id IS NULL AND job_id IS NULL`,
			run).Scan(&rows, &mbSeconds); err != nil {
			t.Fatal(err)
		}
		if mbSeconds != want*api.AgentUsedRAMConversion || (want == 0) != (rows == 0) {
			t.Fatalf("run billed %d rows, %d MB-s; want %d MB-s", rows, mbSeconds, want)
		}
	}
	var lateMinute bool
	if err := pool.QueryRow(ctx, `SELECT m.minute = date_trunc('minute', u.recorded_at) FROM usage_minutes m
		JOIN agent_run_usage u ON u.run_id = m.sandbox_id WHERE m.sandbox_id=$1::uuid`, late).Scan(&lateMinute); err != nil || !lateMinute {
		t.Fatalf("the late run billed outside the minute it was recorded in: %v %v", lateMinute, err)
	}
	var mode string
	var metered, billed int64
	if err := pool.QueryRow(ctx, `SELECT mode, metered_mb_ms, billed_mb_ms FROM agent_run_billing WHERE run_id=$1::uuid`, live).Scan(&mode, &metered, &billed); err != nil ||
		mode != "live" || metered != 512*15_000 || billed != metered {
		t.Fatalf("cursor = %s metered %d billed %d, %v", mode, metered, billed, err)
	}
	// Nothing is metered twice.
	if got := meter(api.SandboxRunningBillingLive); got.Sessions != 0 {
		t.Fatalf("re-metered %+v", got)
	}

	// A record older than a week is left alone.
	old := record(512*1000, 8*24*time.Hour)
	if got := meter(api.SandboxRunningBillingLive); got.Sessions != 0 {
		t.Fatalf("metered a record older than a week: %+v", got)
	}
	if n := agentRunUsageRows(t, pool, ctx, old); n != 0 {
		t.Fatalf("an old record wrote %d usage rows", n)
	}

	// A run that has not ended is not metered yet: if its machine was lost,
	// the next attempt replaces the record (ADR-20261224110000).
	unended := record(512*1000, 0)
	for _, state := range []string{"running", "queued", "starting"} {
		if _, err := pool.Exec(ctx, `UPDATE agent_runs SET state=$2, finished_at=NULL WHERE id=$1::uuid`, unended, state); err != nil {
			t.Fatal(err)
		}
		if got := meter(api.SandboxRunningBillingLive); got.Sessions != 0 {
			t.Fatalf("metered a %s run: %+v", state, got)
		}
	}
	if _, err := pool.Exec(ctx, `UPDATE agent_runs SET state='failed', finished_at=now() WHERE id=$1::uuid`, unended); err != nil {
		t.Fatal(err)
	}
	if got := meter(api.SandboxRunningBillingLive); got.Sessions != 1 {
		t.Fatalf("an ended run was not metered: %+v", got)
	}

	// A dev, replay or test run belongs to a hidden agent and bills the same
	// (ADR-20261223120000 §5, §7, §10).
	if err := pool.QueryRow(ctx, `INSERT INTO agents (account_id, name, state) VALUES ($1::uuid, 'triage', 'dev') RETURNING id::text`, account.ID).Scan(&runOf); err != nil {
		t.Fatalf("insert the hidden agent: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO agent_versions (agent_id, version, account_id, harness_preset, prompt_template, timeout_sec)
		VALUES ($1::uuid, 1, $2::uuid, 'codex', 'triage', 300)`, runOf, account.ID); err != nil {
		t.Fatalf("insert the hidden agent's version: %v", err)
	}
	for _, trigger := range []string{"dev", "test"} {
		run := record(512*1000, 0)
		if _, err := pool.Exec(ctx, `UPDATE agent_runs SET trigger=$2 WHERE id=$1::uuid`, run, trigger); err != nil {
			t.Fatal(err)
		}
		if got := meter(api.SandboxRunningBillingLive); got.Sessions != 1 || agentRunUsageRows(t, pool, ctx, run) != 1 {
			t.Fatalf("a %s run metered %+v, want it billed", trigger, got)
		}
	}

	// The account's month usage counts the run with its sessions.
	month, err := sb.SandboxRunningMonth(ctx, account.ID, time.Now())
	if err != nil || month.BilledMBSeconds < int64(512*15)*api.AgentUsedRAMConversion {
		t.Fatalf("month = %+v, %v", month, err)
	}
}

func agentRunUsageRows(t *testing.T, pool *pgxpool.Pool, ctx context.Context, runID string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM usage_minutes WHERE sandbox_id=$1::uuid`, runID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}
