// adr: 20261227171500 — a session's own paused retention over its plan's: at
// every way into paused, on a change while paused, in forks, and capped once
// its account pays for no storage.
package agents_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

const day = 24 * time.Hour

// endsIn fails unless sb ends want from now, give or take a minute.
func endsIn(t *testing.T, what string, sb agents.Sandbox, want time.Duration) {
	t.Helper()
	if left := time.Until(sb.ExpiresAt); left < want-time.Minute || left > want+time.Minute {
		t.Fatalf("%s ends in %s, want %s", what, left, want)
	}
}

func TestPausedRetention(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	set := func(id string, seconds int64) agents.Sandbox {
		t.Helper()
		sb, err := s.SetSandboxPausedRetention(ctx, account, id, seconds, 30*day)
		if err != nil {
			t.Fatal(err)
		}
		return sb
	}
	id := liveWithVolume(t, pool, s, "tok-own", true, true)
	before, err := s.Sandbox(ctx, account, id)
	if err != nil {
		t.Fatal(err)
	}
	// Running: the setting is kept and the next automatic pause stays put.
	if got := set(id, int64(180*day/time.Second)); got.PausedRetentionSec != int64(180*day/time.Second) || !got.ExpiresAt.Equal(before.ExpiresAt) {
		t.Fatalf("a running session's retention = %+v, want its expires_at %s kept", got, before.ExpiresAt)
	}
	if err := s.BeginSandboxPause(ctx, id, "tok-own", false); err != nil {
		t.Fatal(err)
	}
	const captureID = "55555555-5555-5555-5555-555555555555"
	prefix := "snap/sandbox-session-" + account + "/captures/" + captureID + "/v2/"
	if err := s.MarkSandboxPaused(ctx, id, "tok-own", agents.SandboxCapture{ID: captureID, NodeID: "node-a", StorageKey: prefix + "mem",
		VMStateStorageKey: prefix + "vmstate", FCVersion: "1.10.0", MemBytes: 1 << 30}, 30*day, false); err != nil {
		t.Fatal(err)
	}
	paused, err := s.Sandbox(ctx, account, id)
	if err != nil || paused.State != agents.SandboxPaused {
		t.Fatalf("paused = %+v %v", paused, err)
	}
	endsIn(t, "a pause", paused, 180*day)

	// Paused: the clock starts again from the change, 100 years fits, and 0
	// goes back to the plan's.
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET expires_at=now()+interval '1 minute' WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
	endsIn(t, "the shortest", set(id, api.SandboxPausedRetentionMinSec), time.Hour)
	endsIn(t, "the longest", set(id, api.SandboxPausedRetentionMaxSec), time.Duration(api.SandboxPausedRetentionMaxSec)*time.Second)
	if got := set(id, 0); got.PausedRetentionSec != 0 {
		t.Fatalf("retention = %d, want the plan's", got.PausedRetentionSec)
	} else {
		endsIn(t, "the plan's", got, 30*day)
	}

	// A persistent fork keeps it, an ephemeral one has none.
	set(id, int64(60*day/time.Second))
	for kind, want := range map[string]int64{agents.SandboxPersistent: int64(60 * day / time.Second), api.SandboxKindEphemeral: 0} {
		forks, err := s.ForkSandbox(ctx, agents.SandboxForkAdmission{AccountID: account, SourceID: id, Count: 1, Kind: kind,
			ExpiresAt: time.Now().Add(time.Hour), QueuedMax: 100, PersistentMax: 10})
		if err != nil {
			t.Fatal(err)
		}
		if forks[0].PausedRetentionSec != want {
			t.Errorf("a %s fork's retention = %d, want %d", kind, forks[0].PausedRetentionSec, want)
		}
	}

	// A closing session changes nothing.
	if _, err := s.CloseSandbox(ctx, account, id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetSandboxPausedRetention(ctx, account, id, 7200, 30*day); !errors.Is(err, agents.ErrFinished) {
		t.Fatalf("a closing session's change = %v, want ErrFinished", err)
	}
	if _, err := s.SetSandboxPausedRetention(ctx, other, id, 7200, 30*day); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("another account's change = %v, want ErrNotFound", err)
	}
}

// A session agentd did not pause itself keeps its own retention too.
func TestPausedRetentionOfLostSessions(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	held, lapsed := liveWithVolume(t, pool, s, "tok-held", true, true), liveWithVolume(t, pool, s, "tok-lapsed", true, true)
	for _, id := range []string{held, lapsed} {
		if _, err := s.SetSandboxPausedRetention(ctx, account, id, int64(200*day/time.Second), 30*day); err != nil {
			t.Fatal(err)
		}
	}
	if ok, err := s.PauseLostSandbox(ctx, held, "tok-held", 30*day); err != nil || !ok {
		t.Fatalf("pause lost = %v %v", ok, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET lease_expires_at=now()-interval '1 hour' WHERE id=$1`, lapsed); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.ExpireSandboxLeases(ctx); err != nil {
		t.Fatal(err)
	}
	for name, id := range map[string]string{"a lost VM": held, "a lapsed lease": lapsed} {
		got, err := s.Sandbox(ctx, account, id)
		if err != nil || got.State != agents.SandboxPaused {
			t.Fatalf("%s = %+v %v", name, got, err)
		}
		endsIn(t, name, got, 200*day)
	}
}

// An account that pays for no storage does not keep it for years.
func TestUnpaidPausedRetentionIsCapped(t *testing.T) {
	limit := time.Duration(api.SandboxUnpaidPausedRetentionDays) * day
	for name, tc := range map[string]struct {
		update string
		capped bool
	}{
		"paid":                   {`UPDATE accounts SET plan='pro' WHERE id=$1`, false},
		"past due":               {`UPDATE accounts SET status='past_due' WHERE id=$1`, false},
		"free":                   {`UPDATE accounts SET plan='free' WHERE id=$1`, true},
		"suspended":              {`UPDATE accounts SET status='suspended' WHERE id=$1`, true},
		"held":                   {`UPDATE accounts SET abuse_hold_at=now() WHERE id=$1`, true},
		"held organization":      {`INSERT INTO orgs (id, abuse_hold_at) VALUES ($1, now())`, true},
		"suspended organization": {`INSERT INTO orgs (id, status) VALUES ($1, 'suspended')`, true},
	} {
		t.Run(name, func(t *testing.T) {
			pool, s := agentdFixture(t)
			ctx := context.Background()
			long, short := liveWithVolume(t, pool, s, "tok-long", true, true), liveWithVolume(t, pool, s, "tok-short", true, true)
			for id, token := range map[string]string{long: "tok-long", short: "tok-short"} {
				if ok, err := s.PauseLostSandbox(ctx, id, token, 10*day); err != nil || !ok {
					t.Fatalf("pause = %v %v", ok, err)
				}
			}
			if _, err := s.SetSandboxPausedRetention(ctx, account, long, api.SandboxPausedRetentionMaxSec, 30*day); err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(ctx, tc.update, account); err != nil {
				t.Fatal(err)
			}
			sweep := func() agents.Sandbox {
				t.Helper()
				if _, _, _, err := s.ExpireSandboxLeases(ctx); err != nil {
					t.Fatal(err)
				}
				sb, err := s.Sandbox(ctx, account, long)
				if err != nil || sb.State != agents.SandboxPaused {
					t.Fatalf("after the sweep = %+v %v", sb, err)
				}
				return sb
			}
			want := time.Duration(api.SandboxPausedRetentionMaxSec) * time.Second
			if tc.capped {
				want = limit
			}
			first := sweep()
			endsIn(t, "the long session", first, want)
			// A later sweep does not move the end again.
			if second := sweep(); !second.ExpiresAt.Equal(first.ExpiresAt) {
				t.Fatalf("the end moved from %s to %s", first.ExpiresAt, second.ExpiresAt)
			}
			if sb, err := s.Sandbox(ctx, account, short); err != nil {
				t.Fatal(err)
			} else {
				endsIn(t, "the short session", sb, 10*day)
			}
		})
	}
}

// A paused session resumes from its image after the account's other images
// evicted its runner job: the sweep pinned the prepared layer while it ran.
func TestPersistentSessionKeepsItsImage(t *testing.T) {
	const ref = "ghcr.io/acme/tools:1"
	pool, s := agentdFixture(t)
	ctx := context.Background()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	image := func(id, layer string) (job, key string) {
		t.Helper()
		if err := pool.QueryRow(ctx, `INSERT INTO jobs (account_id) VALUES ($1) RETURNING id::text`, account).Scan(&job); err != nil {
			t.Fatal(err)
		}
		key = "jobs/" + job + layer + ".ext4"
		exec(`UPDATE jobs SET image_ref=$2, image_materialization_status='ready', image_storage_key=$3 WHERE id=$1`, job, ref, key)
		exec(`UPDATE sandbox_sessions SET preset='image', image_ref=$2, image_job_id=$3 WHERE id=$1`, id, ref, job)
		return job, key
	}
	pinned := func(id string) (key string) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT coalesce(pinned_registry_rootfs_key, '') FROM sandbox_sessions WHERE id=$1`, id).Scan(&key); err != nil {
			t.Fatal(err)
		}
		return key
	}
	id := liveWithVolume(t, pool, s, "tok-image", true, true)
	job, key := image(id, "__0b6c1a52-6d0c-4f7e-9d59-0d1f3f1f8a11")
	// Neither an ephemeral session nor a layer that can be overwritten is pinned.
	ephemeral := liveWithVolume(t, pool, s, "tok-ephemeral", false, false)
	image(ephemeral, "__0b6c1a52-6d0c-4f7e-9d59-0d1f3f1f8a12")
	unversioned := liveWithVolume(t, pool, s, "tok-unversioned", true, true)
	image(unversioned, "")
	if _, _, _, err := s.ExpireSandboxLeases(ctx); err != nil {
		t.Fatal(err)
	}
	if got := pinned(id); got != key {
		t.Fatalf("pinned %q, want %q", got, key)
	}
	if a, b := pinned(ephemeral), pinned(unversioned); a != "" || b != "" {
		t.Fatalf("pinned an ephemeral session's %q and an unversioned %q", a, b)
	}

	if ok, err := s.PauseLostSandbox(ctx, id, "tok-image", 10*day); err != nil || !ok {
		t.Fatalf("pause = %v %v", ok, err)
	}
	exec(`UPDATE jobs SET status='deleted' WHERE id=$1`, job)
	if _, _, _, err := s.ExpireSandboxLeases(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResumeSandbox(ctx, account, id); err != nil {
		t.Fatal(err)
	}
	claim, found, err := s.ClaimSandbox(ctx, "agentd", "tok-resume", ttl, maxLive(5))
	if err != nil || !found || claim.ID != id || claim.ImageMissing || claim.ImageKey != key {
		t.Fatalf("resume claim = %+v %v %v", claim, found, err)
	}
}
