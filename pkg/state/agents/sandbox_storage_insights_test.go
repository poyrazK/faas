package agents_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxStorageInsightsAndCleanup(t *testing.T) {
	ctx := t.Context()
	pool := open(t)
	s := agents.New(pool)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	exec := func(q string, args ...any) { t.Helper(); _, err := pool.Exec(ctx, q, args...); check(err) }
	const mb = 1 << 20
	origin := uuid.NewString()
	snapshot := func(owner, sandbox string, size int64) string {
		t.Helper()
		id := uuid.NewString()
		exec(`INSERT INTO sandbox_workspace_snapshots
			(id,account_id,sandbox_id,state,storage_key,reserved_bytes,bytes,sha256,expires_at,ready_at)
			VALUES ($1,$2,$3,'ready',$4,$5,$5,repeat('a',64),now()+interval '7 days',now())`, id, owner, sandbox, "internal/"+id, size)
		return id
	}
	read := func(policy *api.SandboxCachePolicy) api.SandboxStorageInsights {
		t.Helper()
		out, err := s.SandboxStorageInsights(ctx, account, 100*mb, policy)
		check(err)
		return out
	}
	job, err := s.CreateSandboxJob(ctx, sandboxAdmission(agents.SandboxAdmission{}), "report",
		agents.SandboxJobInput{CreateSandboxJobRequest: api.CreateSandboxJobRequest{Command: []string{"true"}}}, time.Now().Add(time.Hour))
	check(err)
	first, second := snapshot(account, job.SandboxID, mb), snapshot(account, job.SandboxID, 2*mb)
	exec(`UPDATE sandbox_jobs SET progress=jsonb_build_object('archive',jsonb_build_object('snapshot_id',$2::text),
		'artifacts',jsonb_build_array(jsonb_build_object('archive',jsonb_build_object('snapshot_id',$2::text)),
		jsonb_build_object('archive',jsonb_build_object('snapshot_id',$3::text)))) WHERE id=$1`, job.ID, first, second)
	snapshot(account, uuid.Nil.String(), 4*mb)
	snapshot(account, origin, 5*mb)
	snapshot(other, origin, 88*mb)
	exec(`INSERT INTO sandbox_workspace_snapshots(id,account_id,sandbox_id,storage_key,reserved_bytes,expires_at)
		VALUES ($1,$2,$3,'pending',$4,now()+interval '1 day')`, uuid.NewString(), account, origin, 6*mb)
	exec(`INSERT INTO sandbox_browser_profiles(account_id,name,bytes) VALUES($1,'saved',$2)`, account, 2*mb)
	exec(`INSERT INTO sandbox_browser_profile_saves(id,profile_id,account_id,sandbox_id,storage_key,reserved_bytes)
		VALUES ($1,$2,$3,$4,'saving',$5)`, uuid.NewString(), uuid.NewString(), account, origin, mb)
	deleting := snapshot(account, origin, mb)
	check(s.RequestSandboxSnapshotDelete(ctx, account, deleting))
	cache := func(n, age int, size int64) string {
		t.Helper()
		id := snapshot(account, origin, size)
		exec(`INSERT INTO sandbox_job_cache_entries(account_id,cache_key,snapshot_id,last_used_at)
			VALUES ($1,$2,$3,now()-make_interval(days=>$4))`, account, fmt.Sprintf("%064x", n), id, age)
		return id
	}
	idle := cache(1, 6, mb)
	lru := cache(2, 2, 2*mb)
	recent := cache(3, 1, mb)
	pin := cache(4, 9, mb)
	active := cache(5, 8, mb)
	restore := cache(6, 7, mb)
	planPin := cache(7, 8, mb)
	exec(`INSERT INTO sandbox_job_definitions(account_id,name,revision,spec)
		VALUES ($1,'build',1,jsonb_build_object('workflow',jsonb_build_object('snapshot_id',$2::text)))`, account, pin)
	exec(`UPDATE sandbox_sessions SET workspace_snapshot_id=$1 WHERE id=$2`, active, job.SandboxID)
	app, run := uuid.NewString(), uuid.NewString()
	exec(`INSERT INTO apps(id,account_id,slug) VALUES ($1,$2,'ci')`, app, account)
	exec(`INSERT INTO workflow_runs(id,app_id,workflow_name,status) VALUES ($1,$2,'ci','running')`, run, app)
	exec(`INSERT INTO sandbox_pipeline_plans(run_id,account_id,app_id,workflow_name,plan)
		VALUES ($1,$2,$3,'ci',jsonb_build_object('pins',jsonb_build_object('stage',jsonb_build_object('snapshot',jsonb_build_object('id',$4::text)))))`, run, account, app, planPin)
	hit, err := s.LookupSandboxJobCache(ctx, account, fmt.Sprintf("%064x", 6))
	check(err)
	if hit != restore {
		t.Fatal("cache miss")
	}
	out := read(nil)
	if out.UsedMB != 30 || out.QuotaMB != 100 || out.AvailableMB != 70 || out.ReclaimableMB != 4 || out.CacheEntries != 7 ||
		out.ProtectedEntries != 4 || out.ProtectedMB != 4 || out.ActivePolicy != nil || out.Cleanup != nil ||
		out.Breakdown != (api.SandboxStorageBreakdown{DependencyCacheMB: 8, ArtifactsMB: 3, SourceSnapshotsMB: 4, OtherSnapshotsMB: 5, BrowserProfilesMB: 3, PendingUploadsMB: 6, AwaitingSweepMB: 1}) {
		t.Fatalf("breakdown %+v", out)
	}
	limit, days := 5, 3
	policy := &api.SandboxCachePolicy{MaxCacheMB: &limit, CacheIdleDays: &days}
	preview := read(policy)
	if preview.ActivePolicy != nil || preview.Cleanup == nil || preview.Cleanup.WouldDeleteMB != 3 || preview.Cleanup.WouldDeleteEntries != 2 ||
		preview.Cleanup.IdleEntries != 1 || preview.Cleanup.OverBudgetEntries != 1 || preview.Cleanup.RemainingMB != 5 {
		t.Fatalf("plan %+v", preview.Cleanup)
	}
	raw, err := json.Marshal(preview)
	check(err)
	if strings.Contains(string(raw), idle) || strings.Contains(string(raw), "internal/") || strings.Contains(string(raw), fmt.Sprintf("%064x", 1)) {
		t.Fatal("exposed private cache identifiers")
	}
	check(s.PruneSandboxJobs(ctx))
	if read(nil).CacheEntries != 7 {
		t.Fatal("preview activated a policy")
	}
	check(s.SetSandboxCachePolicy(ctx, account, policy))
	foreign, err := s.SandboxStorageInsights(ctx, other, 10*mb, nil)
	check(err)
	if foreign.AvailableMB != 0 || foreign.UsedMB != 88 || foreign.ActivePolicy != nil {
		t.Fatalf("account isolation %+v", foreign)
	}
	check(s.PruneSandboxJobs(ctx))
	for _, id := range []string{idle, lru, recent, first, second, pin, active, restore, planPin} {
		snap, err := s.SandboxSnapshot(ctx, account, id)
		check(err)
		if (snap.DeleteRequestedAt != nil) != (id == idle || id == lru) {
			t.Fatalf("unexpected eviction for %s", id)
		}
	}
	after := read(nil)
	if after.CacheEntries != 5 || after.UsedMB != 30 || after.Breakdown.AwaitingSweepMB != 4 || after.ActivePolicy == nil ||
		after.Cleanup == nil || after.Cleanup.WouldDeleteMB != 0 {
		t.Fatalf("post cleanup %+v", after)
	}
	check(s.DeleteSandboxSnapshot(ctx, idle))
	check(s.DeleteSandboxSnapshot(ctx, lru))
	if read(nil).AvailableMB != 73 {
		t.Fatal("sweep did not release quota")
	}
	limit = 1
	check(s.SetSandboxCachePolicy(ctx, account, policy))
	if got := read(nil).Cleanup; got == nil || got.WouldDeleteMB != 1 || got.OverBudgetMB != 3 {
		t.Fatalf("protected budget %+v", got)
	}
	check(s.SetSandboxCachePolicy(ctx, account, nil))
	check(s.PruneSandboxJobs(ctx))
	if got := read(nil); got.CacheEntries != 5 || got.ActivePolicy != nil {
		t.Fatal("disabled policy evicted a cache")
	}
	// A staged workflow also needs its pinned source during trial runs.
	exec(`INSERT INTO sandbox_job_definition_drafts(account_id,name,revision,spec)
		VALUES ($1,'build',2,jsonb_build_object('workflow',jsonb_build_object('snapshot_id',$2::text)))`, account, recent)
	if got := read(policy); got.ProtectedEntries != 5 || got.Cleanup == nil || got.Cleanup.WouldDeleteMB != 0 {
		t.Fatalf("draft snapshot eligible for eviction %+v", got)
	}
}

func TestSandboxCachePolicyOnPublish(t *testing.T) {
	ctx := t.Context()
	s := agents.New(open(t))
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	limit := 1
	check(s.SetSandboxCachePolicy(ctx, account, &api.SandboxCachePolicy{MaxCacheMB: &limit}))
	req := agents.SandboxJobInput{CreateSandboxJobRequest: api.CreateSandboxJobRequest{Command: []string{"true"}}}
	var ids []string
	for i, size := range []int64{1 << 20, 1<<20 + 1, 1} {
		key := fmt.Sprintf("%064x", i+1)
		_, err := s.CreateSandboxJob(ctx, sandboxAdmission(agents.SandboxAdmission{}), key, req, time.Now().Add(time.Hour))
		check(err)
		job, err := s.ClaimSandboxJob(ctx)
		check(err)
		snap, err := s.ReserveSandboxSnapshot(ctx, agents.SnapshotReservation{AccountID: account, SandboxID: job.SandboxID, SnapshotID: uuid.NewString(), MaxBytes: size, QuotaBytes: 8 << 20, ExpiresAt: time.Now().Add(time.Hour)})
		check(err)
		ids = append(ids, snap.ID)
		check(s.CompleteSandboxSnapshot(ctx, snap.ID, size, key))
		job.Progress.Cache = []agents.SandboxJobCacheProgress{{Digest: key, SnapshotID: snap.ID, Attempted: true}}
		job.State = api.SandboxJobSucceeded
		_, err = s.CloseSandbox(ctx, account, job.SandboxID)
		check(err)
		if i == 2 {
			stale := job
			stale.Lease = "stale"
			if err = s.SaveSandboxJob(ctx, stale, 0, true); !errors.Is(err, agents.ErrSandboxJobLeaseLost) {
				t.Fatalf("stale publish: %v", err)
			}
			old, err := s.SandboxSnapshot(ctx, account, ids[0])
			check(err)
			if old.DeleteRequestedAt != nil {
				t.Fatal("oversized or stale publication discarded the prior cache")
			}
		}
		check(s.SaveSandboxJob(ctx, job, 0, true))
		got, err := s.SandboxJob(ctx, account, job.ID)
		check(err)
		if got.Progress.Cache[0].Result.Saved != (i != 1) {
			t.Fatalf("incorrect saved flag at %d", i)
		}
	}
	for i, id := range ids {
		snap, err := s.SandboxSnapshot(ctx, account, id)
		check(err)
		if (snap.DeleteRequestedAt != nil) != (i != 2) {
			t.Fatalf("wrong byte threshold at %d", i)
		}
	}
}
