package state_test

// adr: 20261114182830

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

// TestSnapshotCapturePrefix: every object of an immutable capture maps to the
// capture's prefix; legacy mutable keys and other prefixes map to nothing, so
// the node cache sweep never touches them.
func TestSnapshotCapturePrefix(t *testing.T) {
	const capture = "snap/dep/captures/0b6e6c7a-9a51-4d3c-8f6e-2b1f6f7c9d10/v2/"
	for key, want := range map[string]string{
		capture + "mem":                            capture,
		capture + "vmstate":                        capture,
		capture + "drive":                          capture,
		capture + "backing":                        capture,
		"snap/dep/warm/captures/c/v2/mem":          "snap/dep/warm/captures/c/v2/",
		"snap/dep/mem":                             "",
		"snap/dep/vmstate":                         "",
		"apps/a/layer.ext4":                        "",
		"base/releases/runner-node22-amd64-x.ext4": "",
	} {
		if got := state.SnapshotCapturePrefix(key); got != want {
			t.Errorf("SnapshotCapturePrefix(%q) = %q, want %q", key, got, want)
		}
	}
}

// TestMemStoreNodeCacheRetention: a non-stale snapshot's capture is live, a
// stale one's is stale, and an unknown capture is absent.
func TestMemStoreNodeCacheRetention(t *testing.T) {
	ctx := context.Background()
	m := state.NewMemStore()
	const (
		livePrefix  = "snap/dep-a/captures/c-live/v2/"
		stalePrefix = "snap/dep-b/captures/c-stale/v2/"
	)
	for _, s := range []state.Snapshot{
		{DeploymentID: "dep-a", StorageKey: livePrefix + "mem"},
		{DeploymentID: "dep-b", StorageKey: stalePrefix + "mem", Stale: true},
	} {
		if _, err := m.CreateSnapshot(ctx, s); err != nil {
			t.Fatalf("create snapshot %s: %v", s.StorageKey, err)
		}
	}
	got, err := m.NodeCacheRetention(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]state.CaptureUse{livePrefix: state.CaptureLive, stalePrefix: state.CaptureStale}
	if len(got.Captures) != len(want) {
		t.Fatalf("captures = %v, want %v", got.Captures, want)
	}
	for prefix, use := range want {
		if got.Captures[prefix] != use {
			t.Errorf("captures[%s] = %v, want %v", prefix, got.Captures[prefix], use)
		}
	}
}

// TestMemStoreNodeCacheRetentionLiveLayers: a deployment with a non-stale
// snapshot keeps its layer (its rootfs key, or layers/<id>.ext4 when it has
// none) in LiveLayers; a deployment whose only snapshot is stale does not.
func TestMemStoreNodeCacheRetentionLiveLayers(t *testing.T) {
	ctx := context.Background()
	m := state.NewMemStore()
	a, err := m.CreateAccount(ctx, "layers@retention.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := m.CreateApp(ctx, state.App{AccountID: a.ID, Slug: "layers", Type: state.AppTypeApp, RAMMB: 128, MaxConcurrency: 1})
	if err != nil {
		t.Fatal(err)
	}
	mk := func(rootfsKey string, stale bool) state.Deployment {
		d, err := m.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:" + strings.Repeat("a", 64), Status: state.DeployLive, RootfsKey: rootfsKey})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := m.CreateSnapshot(ctx, state.Snapshot{DeploymentID: d.ID, StorageKey: "snap/" + d.ID + "/captures/c/v2/mem", Stale: stale}); err != nil {
			t.Fatal(err)
		}
		return d
	}
	keyed := mk("apps/layers/keyed.ext4", false)
	unkeyed := mk("", false)
	stale := mk("apps/layers/stale.ext4", true)
	got, err := m.NodeCacheRetention(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]bool{
		keyed.RootfsKey:                  true,
		"layers/" + unkeyed.ID + ".ext4": true,
		stale.RootfsKey:                  false,
	} {
		if got.LiveLayers[key] != want {
			t.Errorf("LiveLayers[%s] = %v, want %v", key, got.LiveLayers[key], want)
		}
	}
}

// adr: 20261128180407 amendment 4 — a warm sandbox snapshot lives only in its
// node's cache, so the sweep must see its row: live until schedd retires it.
func TestPgStoreNodeCacheRetentionWarmSandboxSnapshots(t *testing.T) {
	ctx := context.Background()
	pool := pgtest.OpenMigrated(t)
	if err := db.MigrateUp(ctx, pool); err != nil {
		t.Fatal(err)
	}
	want := map[string]state.CaptureUse{}
	for i, w := range []struct {
		state string
		use   state.CaptureUse
	}{{"capturing", state.CaptureLive}, {"ready", state.CaptureLive}, {"deleting", state.CaptureStale}} {
		id := strings.Repeat(string("abc"[i]), 32)
		prefix := "snap/sandbox-preset-n1/captures/" + id + "/v2/"
		if _, err := pool.Exec(ctx, `INSERT INTO sandbox_warm_snapshots (capture_id, slot_id, state, node_id, base_key, drive_id, drive_key,
			vcpu, ram_mb, cpu_millicores, network, browser, cpu_platform, storage_key, vmstate_storage_key, fc_version, mem_bytes)
			VALUES ($1, $1, $2, gen_random_uuid(), 'base/agent-base.ext4', 'preset', 'preset', 2, 1024, 2000, 'none', false, 'cpu', $3, $4, '1.17.0', 1)`,
			id, w.state, prefix+"mem", prefix+"vmstate"); err != nil {
			t.Fatal(err)
		}
		want[prefix] = w.use
	}
	got, err := state.NewPgStore(pool).NodeCacheRetention(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for prefix, use := range want {
		if got.Captures[prefix] != use {
			t.Errorf("captures[%s] = %v, want %v", prefix, got.Captures[prefix], use)
		}
	}
}

// adr: 20261122132055 §2 — a paused sandbox's capture stays on its node, so
// a resume needs no download. A consumed one stays only while this node may
// still read it; the sweep takes the rest by age.
func TestPgStoreNodeCacheRetentionSandboxSessionCaptures(t *testing.T) {
	ctx := context.Background()
	pool := pgtest.OpenMigrated(t)
	if err := db.MigrateUp(ctx, pool); err != nil {
		t.Fatal(err)
	}
	store := state.NewPgStore(pool)
	acct, err := store.CreateAccount(ctx, "paused@retention.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	session := func(st, forkCapture string) string {
		t.Helper()
		var id string
		if err := pool.QueryRow(ctx, `INSERT INTO sandbox_sessions (account_id, preset, ram_mb, idle_timeout_sec, expires_at, kind, state, paused_at, fork_capture_id)
			VALUES ($1, 'codex', 1024, 60, now()+interval '1 hour', 'persistent', $2::text, CASE WHEN $2::text = 'paused' THEN now() END, NULLIF($3::text, '')::uuid)
			RETURNING id::text`, acct.ID, st, forkCapture).Scan(&id); err != nil {
			t.Fatalf("%s session: %v", st, err)
		}
		return id
	}
	type capture struct {
		session, purpose, state, fc, base string
		depth, age                        int
		uploaded                          bool
	}
	kept, swept := map[string]string{}, map[string]string{}
	add := func(want map[string]string, why string, c capture) string {
		t.Helper()
		var id, key string
		if err := pool.QueryRow(ctx, `INSERT INTO sandbox_session_captures (id, session_id, account_id, node_id, storage_key,
			vmstate_storage_key, fc_version, mem_bytes, purpose, state, consumed_at, delta_base, delta_depth, created_at, uploaded_at)
			SELECT id, $1::uuid, $2::uuid, 'node-1', prefix || 'mem', prefix || 'vmstate', $3::text, 1, $4::text, $5::text,
			  CASE WHEN $5::text = 'consumed' THEN now() END, NULLIF($6::text, '')::uuid, $7::int,
			  now() - $8::int * interval '1 hour', CASE WHEN $9::bool THEN now() END
			  FROM (SELECT id, 'snap/sandbox-session-' || $2::text || '/captures/' || id || '/v2/' AS prefix
			          FROM (SELECT gen_random_uuid() AS id OFFSET 0) ids) keys
			RETURNING id::text, storage_key`, c.session, acct.ID, c.fc, c.purpose, c.state, c.base, c.depth, c.age, c.uploaded).Scan(&id, &key); err != nil {
			t.Fatalf("%s: %v", why, err)
		}
		want[state.SnapshotCapturePrefix(key)] = why
		return id
	}

	paused := session("paused", "")
	oldest := add(swept, "an older base of an uploaded delta", capture{session: paused, purpose: "pause", state: "consumed", fc: "1.17.0", age: 9})
	base := add(kept, "the base of a delta not uploaded yet", capture{session: paused, purpose: "pause", state: "consumed", fc: "1.17.0", base: oldest, depth: 1, age: 8, uploaded: true})
	add(kept, "a paused session's capture", capture{session: paused, purpose: "pause", state: "live", fc: "1.17.0", base: base, depth: 2, age: 7})
	add(kept, "a fork's capture", capture{session: paused, purpose: "fork", state: "live", fc: "1.17.0", age: 7})
	add(swept, "a spent fork's capture", capture{session: paused, purpose: "fork", state: "consumed", fc: "1.17.0", age: 7})

	uploaded := session("paused", "")
	remoteBase := add(swept, "the base of an uploaded delta", capture{session: uploaded, purpose: "pause", state: "consumed", fc: "1.17.0", age: 8})
	add(kept, "an uploaded pause", capture{session: uploaded, purpose: "pause", state: "live", fc: "1.17.0", base: remoteBase, depth: 1, age: 7, uploaded: true})

	running := session("ready", "")
	add(swept, "a running session's older pause", capture{session: running, purpose: "pause", state: "consumed", fc: "1.17.0", age: 9})
	add(kept, "the pause a running session came from", capture{session: running, purpose: "pause", state: "consumed", fc: "1.17.0", age: 8})
	add(swept, "an abandoned pause", capture{session: running, purpose: "pause", state: "consumed", age: 7})

	closing := session("resuming", "")
	session("queued", add(kept, "a capture a queued fork restores", capture{session: closing, purpose: "pause", state: "consumed", fc: "1.17.0", age: 8}))

	got, err := store.NodeCacheRetention(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for prefix, why := range kept {
		if got.Captures[prefix] != state.CaptureOther {
			t.Errorf("%s: use %v, want kept", why, got.Captures[prefix])
		}
	}
	for prefix, why := range swept {
		if use, ok := got.Captures[prefix]; ok {
			t.Errorf("%s: use %v, want left to the sweep", why, use)
		}
	}
}

// TestRetiredLayerArtifactKeys: both stores return only layers whose deletion
// completed before the given time. The sweep removes the last copy of what
// this returns, so a retained, half-deleted or unknown layer must never be in
// it.
func TestRetiredLayerArtifactKeys(t *testing.T) {
	type store interface {
		state.RetiredLayerReader
		state.LayerArtifactRetentionStore
	}
	const (
		deleted  = "apps/web/dep-deleted.ext4"
		deleting = "apps/web/dep-deleting.ext4"
		unknown  = "apps/web/dep-unknown.ext4"
		unasked  = "apps/web/dep-unasked.ext4"
	)
	check := func(t *testing.T, s store, extra ...string) {
		ctx := context.Background()
		for _, key := range []string{deleted, deleting, unasked} {
			claim, eligible, err := s.ClaimLayerArtifactDeletion(ctx, key)
			if err != nil || !eligible {
				t.Fatalf("claim %s: %t %v", key, eligible, err)
			}
			if key == deleting {
				continue
			}
			if err := s.CompleteLayerArtifactDeletion(ctx, claim); err != nil {
				t.Fatalf("complete %s: %v", key, err)
			}
		}
		keys := append([]string{unknown, deleting, deleted}, extra...)
		for _, tc := range []struct {
			name   string
			keys   []string
			before time.Time
			want   string
		}{
			{"past the grace", keys, time.Now().Add(time.Hour), deleted},
			{"inside the grace", keys, time.Now().Add(-time.Hour), ""},
			{"no keys", nil, time.Now().Add(time.Hour), ""},
		} {
			got, err := s.RetiredLayerArtifactKeys(ctx, tc.keys, tc.before)
			if err != nil || strings.Join(got, ",") != tc.want {
				t.Errorf("%s: retired = %v %v, want [%s]", tc.name, got, err, tc.want)
			}
		}
	}
	t.Run("MemStore", func(t *testing.T) { check(t, state.NewMemStore()) })
	t.Run("PgStore", func(t *testing.T) {
		pool := pgtest.OpenMigrated(t)
		if err := db.MigrateUp(context.Background(), pool); err != nil {
			t.Fatal(err)
		}
		const retained = "apps/web/dep-retained.ext4"
		if _, err := pool.Exec(context.Background(), `INSERT INTO layer_artifact_retention (storage_key) VALUES ($1)`, retained); err != nil {
			t.Fatal(err)
		}
		check(t, state.NewPgStore(pool), retained)
	})
}
