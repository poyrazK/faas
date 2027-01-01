package state

// adr: 20261225133000

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
)

type sharedImageTestStore interface {
	SharedImageLayerStore
	CreateAccount(ctx context.Context, email string, plan api.Plan) (Account, error)
	JobEnsureImageRun(ctx context.Context, in ImageRunEnsure) (ImageRunEnsureResult, error)
	JobClaimImageMaterialization(ctx context.Context, id, owner string, lease time.Duration) (Job, error)
	JobSoftDelete(ctx context.Context, id string) (bool, bool, error)
	ClaimLayerArtifactDeletion(ctx context.Context, key string) (LayerArtifactDeletion, bool, error)
}

func sharedImageTestIdentity(repo string) SharedImageIdentity {
	return SharedImageIdentity{Repository: "registry.example/" + repo, Digest: "sha256:" + strings.Repeat("a", 64),
		Plan: api.PlanPro, Format: 1, GuestInitDigest: "sha256:v1"}
}

func publishSharedImage(t *testing.T, s SharedImageLayerStore, id SharedImageIdentity) SharedImageLayer {
	t.Helper()
	layer, err := s.SharedImageLayerReserve(context.Background(), id, "node-a")
	if err != nil {
		t.Fatal(err)
	}
	layer.Entrypoint, layer.Cmd = []string{"/entry"}, []string{"-v"}
	if err := s.SharedImageLayerPublish(context.Background(), layer); err != nil {
		t.Fatal(err)
	}
	return layer
}

func claimedImageRunner(t *testing.T, s sharedImageTestStore) Job {
	t.Helper()
	ctx := context.Background()
	acct, err := s.CreateAccount(ctx, "shared-image-"+uuid.NewString()+"@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	runner, err := s.JobEnsureImageRun(ctx, ImageRunEnsure{AccountID: acct.ID, Name: "ir-" + uuid.NewString()[:16],
		ImageRef: "registry.example/tool:1", RAMMB: 256, TaskTimeoutSec: 60, MaxCached: 3})
	if err != nil {
		t.Fatal(err)
	}
	job, err := s.JobClaimImageMaterialization(ctx, runner.Job.ID, "worker", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	return job
}

func TestMemSharedImageLayers(t *testing.T) { testSharedImageLayers(t, NewMemStore()) }
func TestPgSharedImageLayers(t *testing.T)  { testSharedImageLayers(t, newPgStore(t)) }

func testSharedImageLayers(t *testing.T, s sharedImageTestStore) {
	ctx := context.Background()
	id := sharedImageTestIdentity("tool")
	reserved, err := s.SharedImageLayerReserve(ctx, id, "node-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SharedImageLayerFind(ctx, id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a copy still being built was found: %v", err)
	}
	if err := s.SharedImageLayerTouch(ctx, reserved.StorageKey); !errors.Is(err, ErrNotFound) {
		t.Fatalf("touch of a copy being built = %v", err)
	}
	job := claimedImageRunner(t, s)
	if _, err := s.JobPublishSharedImage(ctx, job.ID, job.ImageRef, "worker", job.ImageMaterializationAttempts, reserved); !errors.Is(err, ErrLayerArtifactRetired) {
		t.Fatalf("job pointed at an unpublished copy: %v", err)
	}

	winner := publishSharedImage(t, s, id)
	if err := s.SharedImageLayerPublish(ctx, reserved); !errors.Is(err, ErrConflict) {
		t.Fatalf("second publication = %v, want conflict", err)
	}
	if err := s.SharedImageLayerDiscard(ctx, reserved.StorageKey); err != nil {
		t.Fatal(err)
	}
	if err := s.SharedImageLayerDiscard(ctx, winner.StorageKey); err != nil {
		t.Fatal(err)
	}
	found, err := s.SharedImageLayerFind(ctx, id)
	if err != nil || found.StorageKey != winner.StorageKey || strings.Join(append(found.Entrypoint, found.Cmd...), " ") != "/entry -v" {
		t.Fatalf("found = %+v, %v", found, err)
	}

	// Another guest-init is a fallback; its own copy is preferred.
	v2 := id
	v2.GuestInitDigest = "sha256:v2"
	if got, err := s.SharedImageLayerFind(ctx, v2); err != nil || got.StorageKey != winner.StorageKey {
		t.Fatalf("older guest-init = %+v, %v", got, err)
	}
	newer := publishSharedImage(t, s, v2)
	if got, err := s.SharedImageLayerFind(ctx, v2); err != nil || got.StorageKey != newer.StorageKey {
		t.Fatalf("own guest-init = %+v, %v", got, err)
	}
	if got, err := s.SharedImageLayerFind(ctx, id); err != nil || got.StorageKey != winner.StorageKey {
		t.Fatalf("own older guest-init = %+v, %v", got, err)
	}
	for name, change := range map[string]func(*SharedImageIdentity){
		"repository": func(i *SharedImageIdentity) { i.Repository = "evil.example/tool" },
		"digest":     func(i *SharedImageIdentity) { i.Digest = "sha256:" + strings.Repeat("b", 64) },
		"plan":       func(i *SharedImageIdentity) { i.Plan = api.PlanScale },
		"format":     func(i *SharedImageIdentity) { i.Format = 2 },
	} {
		other := id
		change(&other)
		if _, err := s.SharedImageLayerFind(ctx, other); !errors.Is(err, ErrNotFound) {
			t.Errorf("another %s was served the copy: %v", name, err)
		}
	}

	// Only the claim holder points the job at the copy.
	attempt := job.ImageMaterializationAttempts
	if _, err := s.JobPublishSharedImage(ctx, job.ID, job.ImageRef, "intruder", attempt, winner); !errors.Is(err, ErrConflict) {
		t.Fatalf("foreign owner = %v, want conflict", err)
	}
	got, err := s.JobPublishSharedImage(ctx, job.ID, job.ImageRef, "worker", attempt, winner)
	if err != nil || got.ImageStorageKey != winner.StorageKey || got.ImageResolvedDigest != id.Digest || got.ImageMaterializationStatus != "ready" {
		t.Fatalf("published job = %+v, %v", got, err)
	}
	// A used or recent copy is never deletable, whoever asks.
	if _, ok, err := s.ClaimLayerArtifactDeletion(ctx, winner.StorageKey); err != nil || ok {
		t.Fatalf("claimed the deletion of a used copy: %v, %v", ok, err)
	}
	// The discarded reservation is the only collectible one.
	if keys, err := s.UnusedSharedImageLayers(ctx, 10); err != nil || len(keys) != 1 || keys[0] != reserved.StorageKey {
		t.Fatalf("unused = %v, %v; want %s", keys, err, reserved.StorageKey)
	}
	if _, ok, err := s.ClaimLayerArtifactDeletion(ctx, reserved.StorageKey); err != nil || !ok {
		t.Fatalf("claim of a discarded reservation = %v, %v", ok, err)
	}
	if err := s.SharedImageLayerForget(ctx, newer.StorageKey); err != nil {
		t.Fatal(err)
	}
	if got, err := s.SharedImageLayerFind(ctx, v2); err != nil || got.StorageKey != winner.StorageKey {
		t.Fatalf("after forgetting the newer copy = %+v, %v", got, err)
	}
}

func TestPgSharedImageCollection(t *testing.T) {
	s := newPgStore(t)
	ctx := context.Background()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := s.pool.Pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	unused := func(key string) bool {
		t.Helper()
		keys, err := s.UnusedSharedImageLayers(ctx, 100)
		if err != nil {
			t.Fatal(err)
		}
		for _, k := range keys {
			if k == key {
				return true
			}
		}
		return false
	}
	layer := publishSharedImage(t, s, sharedImageTestIdentity("collect"))
	key := layer.StorageKey
	idle := func() {
		exec(`update shared_image_layers set last_used_at = now() - $2::float8 * interval '1 second' where storage_key = $1`,
			key, (api.SharedImageIdleRetention + time.Hour).Seconds())
	}
	job := claimedImageRunner(t, s)
	if _, err := s.JobPublishSharedImage(ctx, job.ID, job.ImageRef, "worker", job.ImageMaterializationAttempts, layer); err != nil {
		t.Fatal(err)
	}
	idle()
	if unused(key) {
		t.Fatal("a runner job's copy is listed")
	}

	// An unfinished run and an open sandbox outlive the runner job.
	one := 1
	run, _, err := s.JobRunCreate(ctx, job.ID, job.AccountID, "manual", &one, nil, nil, nil, 1, JobRunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	exec(`update jobs set status = 'deleted' where id = $1`, job.ID)
	if unused(key) {
		t.Fatal("an unfinished run's copy is listed")
	}
	exec(`update job_runs set aggregate_status = 'succeeded', finished_at = now() where id = $1`, run.ID)
	var session string
	if err := s.pool.Pool.QueryRow(ctx, `insert into sandbox_sessions (account_id, preset, ram_mb, idle_timeout_sec, expires_at, image_ref, image_job_id)
		values ($1, 'image', 1024, 60, now() + interval '1 hour', $2, $3) returning id::text`, job.AccountID, job.ImageRef, job.ID).Scan(&session); err != nil {
		t.Fatal(err)
	}
	if unused(key) {
		t.Fatal("an open sandbox's copy is listed")
	}
	exec(`update sandbox_sessions set state = 'closed', closed_at = now() where id = $1`, session)
	if !unused(key) {
		t.Fatal("an idle copy nothing names is not listed")
	}

	// A job that adopts the copy after it was listed wins over the collector.
	if err := s.SharedImageLayerTouch(ctx, key); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.ClaimLayerArtifactDeletion(ctx, key); err != nil || ok {
		t.Fatalf("claimed a copy used since it was listed: %v, %v", ok, err)
	}
	idle()
	if _, ok, err := s.ClaimLayerArtifactDeletion(ctx, key); err != nil || !ok {
		t.Fatalf("claim of an unused copy = %v, %v", ok, err)
	}
	// And one that comes after the claim is told to prepare its own.
	late := claimedImageRunner(t, s)
	if _, err := s.JobPublishSharedImage(ctx, late.ID, late.ImageRef, "worker", late.ImageMaterializationAttempts, layer); !errors.Is(err, ErrLayerArtifactRetired) {
		t.Fatalf("adopting a claimed copy = %v, want retired", err)
	}

	abandoned, err := s.SharedImageLayerReserve(ctx, sharedImageTestIdentity("abandoned"), "node-a")
	if err != nil {
		t.Fatal(err)
	}
	if unused(abandoned.StorageKey) {
		t.Fatal("a build in progress is listed")
	}
	exec(`update shared_image_layers set created_at = now() - $2::float8 * interval '1 second' where storage_key = $1`,
		abandoned.StorageKey, (api.SharedImageBuildTTL + time.Hour).Seconds())
	if !unused(abandoned.StorageKey) {
		t.Fatal("an abandoned build is not listed")
	}
}
