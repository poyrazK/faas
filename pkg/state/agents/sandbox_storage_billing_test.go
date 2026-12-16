// adr: 20261122132055 §8 amendment 2 — a month of metered sandbox storage
// sums to byte-hours per account and closes into one immutable record.
package agents_test

import (
	"context"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxStorageBillingPeriod(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	nov := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	dec := nov.AddDate(0, 1, 0)
	for _, h := range []struct {
		hour  time.Time
		bytes int64
	}{{nov, 100}, {nov.Add(time.Hour), 200}, {dec.Add(-time.Hour), 300}, {dec, 9999}} {
		if _, err := pool.Exec(ctx, `INSERT INTO sandbox_storage_hours (account_id, hour, paused_sessions, capture_bytes,
			volume_bytes, browser_profile_bytes, browser_recording_bytes) VALUES ($1, $2, 1, $3, 1, 1, 1)`, account, h.hour, h.bytes); err != nil {
			t.Fatal(err)
		}
	}
	ids, err := s.SandboxStorageBilledAccounts(ctx, nov, dec)
	if err != nil || len(ids) != 1 || ids[0] != account {
		t.Fatalf("billed accounts = %v (%v), want [%s]", ids, err, account)
	}
	byteHours, err := s.SandboxStorageByteHours(ctx, account, nov, dec)
	if want := int64(100 + 200 + 300 + 3*3); err != nil || byteHours != want {
		t.Fatalf("byte-hours = %d (%v), want %d (December's hour left out)", byteHours, err, want)
	}
	if _, ok, err := s.SandboxStorageBillingPeriod(ctx, account, nov); err != nil || ok {
		t.Fatalf("open month read as closed (%v)", err)
	}
	// November and December hold hours; only months before `before` count.
	if months, err := s.SandboxStorageUnclosedMonths(ctx, dec); err != nil || len(months) != 1 || !months[0].Equal(nov) {
		t.Fatalf("unclosed months before December = %v (%v), want [November]", months, err)
	}
	p := agents.SandboxStorageBillingPeriod{AccountID: account, PeriodStart: nov, PeriodEnd: dec,
		StoredByteHours: byteHours, IncludedByteHours: 10, MillicentsPerGiBMonth: 3000, StorageMillicents: 7}
	got, err := s.RecordSandboxStorageBillingPeriod(ctx, p)
	if err != nil || got.StorageMillicents != 7 || got.StoredByteHours != byteHours || got.FinalizedAt.IsZero() {
		t.Fatalf("recorded %+v (%v)", got, err)
	}
	if months, err := s.SandboxStorageUnclosedMonths(ctx, dec.AddDate(0, 1, 0)); err != nil || len(months) != 1 || !months[0].Equal(dec) {
		t.Fatalf("unclosed months after closing November = %v (%v), want [December]", months, err)
	}
	// The closed month is owed its month-close step until the ledger closes
	// it under that provider and mode.
	if owed, err := s.SandboxStorageUndeliveredPeriods(ctx, "polar", "live", nov); err != nil || len(owed) != 1 || owed[0].StorageMillicents != 7 {
		t.Fatalf("undelivered = %+v (%v), want November", owed, err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO sandbox_storage_billing_progress (provider, account_id, period_start, mode,
		delivered_millicents, pending_millicents, pending_fixed, closed_at, version) VALUES ('polar', $1, $2, 'live', 7, 0, false, now(), 1)`,
		account, nov); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		mode string
		from time.Time
		want int
	}{{"live", nov, 0}, {"shadow", nov, 1}, {"shadow", dec, 0}} {
		if owed, err := s.SandboxStorageUndeliveredPeriods(ctx, "polar", c.mode, c.from); err != nil || len(owed) != c.want {
			t.Fatalf("undelivered %s from %s = %+v (%v), want %d", c.mode, c.from.Format("2006-01"), owed, err, c.want)
		}
	}
	// A closed month is immutable: a second close keeps the first record.
	p.StorageMillicents = 99
	if again, err := s.RecordSandboxStorageBillingPeriod(ctx, p); err != nil || again.StorageMillicents != 7 {
		t.Fatalf("second close = %+v (%v), want the first record kept", again, err)
	}
	// The period must start on a UTC month.
	p.PeriodStart, p.PeriodEnd = nov.Add(time.Hour), dec.Add(time.Hour)
	if _, err := s.RecordSandboxStorageBillingPeriod(ctx, p); err == nil {
		t.Fatal("recorded a period not on a month boundary")
	}
}
