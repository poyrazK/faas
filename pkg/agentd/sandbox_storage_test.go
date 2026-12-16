// adr: 20261122132055 §8 — the sweep meters each account's paused sessions
// and the bytes they keep stored, once per UTC hour, and a session's view
// shows its stored bytes.
package agentd_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/agentd"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestPausedSandboxStorageIsMeteredHourly(t *testing.T) {
	pool, store := openStore(t)
	ctx := context.Background()
	id := queuePersistent(t, store, time.Hour)
	fake := &fakeSandboxSchedd{scripts: map[string]string{}}
	sbx := newSandboxes(t, store, fake, agentd.SandboxConfig{Workspaces: &memStore{blob: map[string][]byte{}}})
	done := holdSandbox(t, sbx)
	waitFor(t, "ready", func() bool { return sandboxState(t, store, id).State == agentstore.SandboxReady })
	// A running session is not metered.
	if err := sbx.SweepOnce(ctx); err != nil {
		t.Fatal(err)
	}
	var rows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM sandbox_storage_hours`).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("%d rows for a running session (%v)", rows, err)
	}
	if _, err := store.PauseSandbox(ctx, account, id); err != nil {
		t.Fatal(err)
	}
	<-done
	// The fake vmmd's capture is 2 GiB of memory and 40,000 bytes of vmstate.
	const captureBytes = 2<<30 + 40_000
	if sb := sandboxState(t, store, id); sb.StoredBytes != captureBytes {
		t.Fatalf("paused session stores %d bytes, want %d", sb.StoredBytes, captureBytes)
	}
	for range 2 {
		if err := sbx.SweepOnce(ctx); err != nil {
			t.Fatal(err)
		}
	}
	hours, err := store.SandboxStorageHours(ctx, account, time.Now().Add(-2*time.Hour), time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(hours) != 1 || hours[0].PausedSessions != 1 || hours[0].CaptureBytes != captureBytes || hours[0].VolumeBytes != 0 ||
		!hours[0].Hour.Equal(time.Now().UTC().Truncate(time.Hour)) {
		t.Fatalf("metered hours = %+v", hours)
	}
}

// pausedForMetering pauses one persistent session and returns the store, its
// pool, the sandboxes and the bytes the fake vmmd's capture stores.
func pausedForMetering(t *testing.T) (*pgxpool.Pool, *agentstore.Store, *agentd.Sandboxes, int64) {
	t.Helper()
	pool, store := openStore(t)
	ctx := context.Background()
	id := queuePersistent(t, store, time.Hour)
	fake := &fakeSandboxSchedd{scripts: map[string]string{}}
	sbx := newSandboxes(t, store, fake, agentd.SandboxConfig{Workspaces: &memStore{blob: map[string][]byte{}}})
	done := holdSandbox(t, sbx)
	waitFor(t, "ready", func() bool { return sandboxState(t, store, id).State == agentstore.SandboxReady })
	if _, err := store.PauseSandbox(ctx, account, id); err != nil {
		t.Fatal(err)
	}
	<-done
	return pool, store, sbx, 2<<30 + 40_000
}

// adr: 20261122132055 §8 amendment 1 — a session paused after the hour's
// first sweep counts, and a row keeps the hour's peak.
func TestSandboxStorageHourKeepsThePeak(t *testing.T) {
	pool, store, sbx, captureBytes := pausedForMetering(t)
	ctx := context.Background()
	hour := time.Now().UTC().Truncate(time.Hour)
	// An earlier sweep of this hour saw the account with nothing paused.
	if _, err := pool.Exec(ctx, `INSERT INTO sandbox_storage_hours (account_id, hour, paused_sessions, capture_bytes,
		volume_bytes) VALUES ($1, $2, 0, 0, 0)`, account, hour); err != nil {
		t.Fatal(err)
	}
	if err := sbx.SweepOnce(ctx); err != nil {
		t.Fatal(err)
	}
	hours, err := store.SandboxStorageHours(ctx, account, hour, hour.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(hours) != 1 || hours[0].PausedSessions != 1 || hours[0].CaptureBytes != captureBytes {
		t.Fatalf("hour after a later pause = %+v, want 1 session of %d bytes", hours, captureBytes)
	}
	// A larger value a sweep saw earlier in the hour stands.
	if _, err := pool.Exec(ctx, `UPDATE sandbox_storage_hours SET capture_bytes = $3 WHERE account_id=$1 AND hour=$2`,
		account, hour, captureBytes*3); err != nil {
		t.Fatal(err)
	}
	if err := sbx.SweepOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if hours, err = store.SandboxStorageHours(ctx, account, hour, hour.Add(time.Hour)); err != nil ||
		len(hours) != 1 || hours[0].CaptureBytes != captureBytes*3 {
		t.Fatalf("hour after a lower sweep = %+v (%v), want the peak %d kept", hours, err, captureBytes*3)
	}
}

// adr: 20261122132055 §8 amendment 1 — hours no sweep ran in are filled from
// what the next sweep sees, at most 24 of them.
func TestSandboxStorageFillsMissedHours(t *testing.T) {
	for _, tc := range []struct {
		name     string
		lastAgo  time.Duration
		wantRows int
	}{
		{name: "three hours down", lastAgo: 3 * time.Hour, wantRows: 3},
		{name: "two days down", lastAgo: 48 * time.Hour, wantRows: 25},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool, store, sbx, captureBytes := pausedForMetering(t)
			ctx := context.Background()
			hour := time.Now().UTC().Truncate(time.Hour)
			if _, err := pool.Exec(ctx, `INSERT INTO sandbox_storage_sweeps (hour) VALUES ($1)`, hour.Add(-tc.lastAgo)); err != nil {
				t.Fatal(err)
			}
			if err := sbx.SweepOnce(ctx); err != nil {
				t.Fatal(err)
			}
			hours, err := store.SandboxStorageHours(ctx, account, hour.Add(-72*time.Hour), hour.Add(time.Hour))
			if err != nil {
				t.Fatal(err)
			}
			if len(hours) != tc.wantRows {
				t.Fatalf("%d metered hours, want %d: %+v", len(hours), tc.wantRows, hours)
			}
			for i, h := range hours {
				want := hour.Add(time.Duration(i-tc.wantRows+1) * time.Hour)
				if !h.Hour.Equal(want) || h.PausedSessions != 1 || h.CaptureBytes != captureBytes {
					t.Fatalf("hour %d = %+v, want %s with 1 session of %d bytes", i, h, want, captureBytes)
				}
			}
			var last time.Time
			if err := pool.QueryRow(ctx, `SELECT max(hour) FROM sandbox_storage_sweeps`).Scan(&last); err != nil ||
				!last.Equal(hour) {
				t.Fatalf("last recorded sweep = %s (%v), want %s", last, err, hour)
			}
		})
	}
}
