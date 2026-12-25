//go:build !no_pg

package state_test

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/meter"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

// adr: 20261214155209
// Amendment 5: schedd records a session VM's cumulative transmit counter,
// and what the session sent survives a counter reset (a resume, another
// node) and ignores a late reading. apid meters it once, less the bytes sent
// to Gregale's own addresses: live adds it to the session's usage_minutes
// row, where the account's monthly egress counts it; off only moves the
// cursor.
func TestPgStoreSandboxEgress(t *testing.T) {
	store, pool, ctx := pgStoreWithPool(t)
	account := pgExecutionAccount(t, store, ctx, "sandbox-egress")
	sb := agents.New(pool)
	var sessionID string
	if err := pool.QueryRow(ctx, `INSERT INTO sandbox_sessions (account_id, preset, ram_mb, idle_timeout_sec, expires_at)
		VALUES ($1::uuid, 'codex', 1024, 600, now() + interval '1 hour') RETURNING id::text`, account.ID).Scan(&sessionID); err != nil {
		t.Fatalf("insert session: %v", err)
	}
	at := time.Now().UTC().Truncate(time.Minute).Add(-5 * time.Minute)
	record := func(node string, tx, internal int64, after time.Duration, want bool) {
		t.Helper()
		ok, err := sb.RecordSandboxEgress(ctx, agents.SandboxEgressReading{SandboxID: sessionID, NodeID: node, TxBytes: tx,
			InternalTxBytes: internal, ObservedAt: at.Add(after)})
		if err != nil || ok != want {
			t.Fatalf("record %d on %s after %s = %v, %v; want %v", tx, node, after, ok, err, want)
		}
	}
	sent := func() (tx, internal, metered int64) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT tx_bytes, internal_tx_bytes, metered_tx_bytes FROM sandbox_session_egress
			WHERE sandbox_id=$1::uuid`, sessionID).Scan(&tx, &internal, &metered); err != nil {
			t.Fatalf("read egress: %v", err)
		}
		return tx, internal, metered
	}
	usage := func() (rows int, bytes, mbSeconds int64) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT count(*), coalesce(sum(net_tx_bytes),0), coalesce(sum(mb_seconds),0) FROM usage_minutes
			WHERE sandbox_id=$1::uuid AND meter_kind='sandbox' AND account_id=$2::uuid`, sessionID, account.ID).Scan(&rows, &bytes, &mbSeconds); err != nil {
			t.Fatalf("read usage: %v", err)
		}
		return rows, bytes, mbSeconds
	}
	meterEgress := func(mode api.SandboxRunningBillingMode) agents.SandboxEgressMetered {
		t.Helper()
		got, err := sb.MeterSandboxEgress(ctx, mode, 100)
		if err != nil {
			t.Fatalf("meter %s: %v", mode, err)
		}
		return got
	}

	// A session that does not exist records nothing.
	if ok, err := sb.RecordSandboxEgress(ctx, agents.SandboxEgressReading{SandboxID: "00000000-0000-4000-8000-00000000dead",
		NodeID: "node-a", TxBytes: 5, ObservedAt: at}); err != nil || ok {
		t.Fatalf("recorded a missing session: %v, %v", ok, err)
	}

	// The first reading counts whole; the counter's growth adds to it.
	record("node-a", 1000, 100, 0, true)
	record("node-a", 4000, 300, 30*time.Second, true)
	if tx, internal, _ := sent(); tx != 4000 || internal != 300 {
		t.Fatalf("sent = %d (%d internal), want 4000 (300)", tx, internal)
	}
	// A late reading, older than the stored one, is not a reset.
	record("node-a", 2000, 100, 10*time.Second, false)
	if tx, _, _ := sent(); tx != 4000 {
		t.Fatalf("a late reading changed the total to %d", tx)
	}

	// Off moves the cursor past the 3,700 external bytes and bills nothing.
	if got := meterEgress(api.SandboxRunningBillingOff); got.Sessions != 1 || got.MeteredBytes != 3700 {
		t.Fatalf("off metered %+v, want 1 session, 3700 bytes", got)
	}
	if rows, _, _ := usage(); rows != 0 {
		t.Fatalf("off wrote %d usage rows", rows)
	}
	if got := meterEgress(api.SandboxRunningBillingLive); got.Sessions != 0 {
		t.Fatalf("bytes metered under off were metered again: %+v", got)
	}

	// The session resumes: its new VM's counter starts over and counts
	// whole. The same holds on another node, whatever its counter.
	record("node-a", 500, 0, 60*time.Second, true)
	record("node-b", 9000, 1000, 90*time.Second, true)
	if tx, internal, metered := sent(); tx != 13500 || internal != 1300 || metered != 3700 {
		t.Fatalf("sent = %d (%d internal, %d metered), want 13500 (1300, 3700)", tx, internal, metered)
	}

	// Live bills the 8,500 new external bytes into the session's row for the
	// minute they were observed, with no compute in it.
	if got := meterEgress(api.SandboxRunningBillingLive); got.Sessions != 1 || got.MeteredBytes != 8500 {
		t.Fatalf("live metered %+v, want 1 session, 8500 bytes", got)
	}
	if rows, bytes, mbSeconds := usage(); rows != 1 || bytes != 8500 || mbSeconds != 0 {
		t.Fatalf("usage = %d rows, %d bytes, %d MB-s; want 1, 8500, 0", rows, bytes, mbSeconds)
	}
	var minute time.Time
	if err := pool.QueryRow(ctx, `SELECT minute FROM usage_minutes WHERE sandbox_id=$1::uuid`, sessionID).Scan(&minute); err != nil ||
		!minute.Equal(at.Add(time.Minute)) {
		t.Fatalf("usage minute = %s, %v; want %s", minute, err, at.Add(time.Minute))
	}
	// More bytes in the same minute add to that row, and nothing is metered twice.
	record("node-b", 9400, 1000, 100*time.Second, true)
	meterEgress(api.SandboxRunningBillingLive)
	if got := meterEgress(api.SandboxRunningBillingLive); got.Sessions != 0 {
		t.Fatalf("re-metered %+v", got)
	}
	if rows, bytes, _ := usage(); rows != 1 || bytes != 8900 {
		t.Fatalf("usage = %d rows, %d bytes; want 1, 8900", rows, bytes)
	}

	// The account's monthly egress, which the plan's allowance is checked
	// against, includes the session's bytes.
	month, err := store.UsageByMonth(ctx, account.ID, at)
	if err != nil {
		t.Fatalf("usage by month: %v", err)
	}
	if got := meter.MonthlyEgressBytes(month); got != 8900 {
		t.Fatalf("monthly egress = %d, want 8900", got)
	}
}
