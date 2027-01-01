package imaged

// adr: 20261225133000

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/oci"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/rootfs"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

type countingImagePuller struct {
	*jobMaterializationPuller
	manifests atomic.Int32
	perRef    bool // each reference resolves to its own digest
}

func (p *countingImagePuller) PullDigest(ctx context.Context, ref string) (string, error) {
	if p.perRef {
		return fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(ref))), nil
	}
	return p.jobMaterializationPuller.PullDigest(ctx, ref)
}

func (p *countingImagePuller) PullDigestWithAuth(ctx context.Context, ref string, auth *oci.BasicAuth) (string, error) {
	p.rememberAuth(auth)
	return p.PullDigest(ctx, ref)
}

func (p *countingImagePuller) PullManifest(ctx context.Context, ref string) (oci.Manifest, error) {
	p.manifests.Add(1)
	return p.jobMaterializationPuller.PullManifest(ctx, ref)
}

func (p *countingImagePuller) PullManifestWithAuth(ctx context.Context, ref string, auth *oci.BasicAuth) (oci.Manifest, error) {
	p.manifests.Add(1)
	return p.jobMaterializationPuller.PullManifestWithAuth(ctx, ref, auth)
}

type sharedImageStore interface {
	CreateAccount(ctx context.Context, email string, plan api.Plan) (state.Account, error)
	JobEnsureImageRun(ctx context.Context, in state.ImageRunEnsure) (state.ImageRunEnsureResult, error)
	JobGetByID(ctx context.Context, id string) (state.Job, error)
	JobSoftDelete(ctx context.Context, id string) (bool, bool, error)
}

type sharedImageFixture struct {
	t       *testing.T
	store   sharedImageStore
	puller  *countingImagePuller
	builder *fakeBuilder
	h       *Handler
}

func newSharedImageFixture(t *testing.T, store state.Store) *sharedImageFixture {
	t.Helper()
	jobs, ok := store.(sharedImageStore)
	if !ok {
		t.Fatalf("%T has no image runs", store)
	}
	root := t.TempDir()
	guest := filepath.Join(root, "guest-init")
	if err := os.WriteFile(guest, []byte("guest-init v1"), 0o755); err != nil {
		t.Fatal(err)
	}
	f := &sharedImageFixture{t: t, store: jobs, builder: &fakeBuilder{bytesOut: 123},
		puller: &countingImagePuller{jobMaterializationPuller: &jobMaterializationPuller{
			digest:   "sha256:" + strings.Repeat("a", 64),
			manifest: oci.Manifest{Layers: []oci.Descriptor{{Digest: "sha256:" + strings.Repeat("b", 64)}}},
			config:   oci.ImageConfig{Entrypoint: []string{"/entry"}, Cmd: []string{"--serve"}},
			blob:     []byte("gzip-tar-placeholder"),
		}}}
	f.h = New(store, &fakeNotifier{}, f.puller, f.builder, guest, root, silentLogger()).
		WithStorage(mustLocalStorage(t, root)).
		WithSharedImagesRelease(func(platformflags.Subject) bool { return true })
	return f
}

// runner creates an account of plan with a runner job for ref.
func (f *sharedImageFixture) runner(plan api.Plan, ref string) state.Job {
	f.t.Helper()
	acct, err := f.store.CreateAccount(context.Background(), "shared-image-"+uuid.NewString()+"@example.com", plan)
	if err != nil {
		f.t.Fatal(err)
	}
	return f.runnerFor(acct.ID, ref)
}

func (f *sharedImageFixture) runnerFor(accountID, ref string) state.Job {
	f.t.Helper()
	out, err := f.store.JobEnsureImageRun(context.Background(), state.ImageRunEnsure{AccountID: accountID,
		Name: "ir-" + uuid.NewString()[:16], ImageRef: ref, RAMMB: 256, TaskTimeoutSec: 60, MaxCached: 3})
	if err != nil {
		f.t.Fatal(err)
	}
	return out.Job
}

// prepare materializes job and returns it.
func (f *sharedImageFixture) prepare(job state.Job) state.Job {
	f.t.Helper()
	if err := f.h.MaterializeJob(context.Background(), job.ID); err != nil {
		f.t.Fatalf("MaterializeJob: %v", err)
	}
	got, err := f.store.JobGetByID(context.Background(), job.ID)
	if err != nil {
		f.t.Fatal(err)
	}
	if got.ImageMaterializationStatus != "ready" || !got.ImageConfigRecorded ||
		strings.Join(got.ImageEntrypoint, " ") != "/entry" || strings.Join(got.ImageCmd, " ") != "--serve" {
		f.t.Fatalf("runner job = %+v, want ready with the image's ENTRYPOINT and CMD", got)
	}
	return got
}

const publicRef = "registry.example/team/tool:latest"

func TestSharedImageIsPreparedOnceForEveryAccount(t *testing.T) {
	f := newSharedImageFixture(t, state.NewMemStore())
	first, second := f.prepare(f.runner(api.PlanPro, publicRef)), f.prepare(f.runner(api.PlanPro, publicRef))
	if !storagekey.IsSharedImageLayer(first.ImageStorageKey) || second.ImageStorageKey != first.ImageStorageKey {
		t.Fatalf("keys = %q and %q, want one shared key", first.ImageStorageKey, second.ImageStorageKey)
	}
	if builds, pulls := len(f.builder.fullRootfsCalls), f.puller.manifests.Load(); builds != 1 || pulls != 1 {
		t.Fatalf("builds = %d, manifest pulls = %d, want one of each", builds, pulls)
	}

	// Deleting one account's runner leaves the copy the other boots.
	if _, _, err := f.store.JobSoftDelete(context.Background(), first.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.h.deleteJobArtifact(context.Background(), first.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.h.CollectSharedImages(context.Background()); err != nil {
		t.Fatal(err)
	}
	rc, err := f.h.storage.Get(context.Background(), second.ImageStorageKey)
	if err != nil {
		t.Fatalf("shared copy after another account's delete: %v", err)
	}
	_ = rc.Close()
}

func TestSharedImageKeepsDifferentImagesApart(t *testing.T) {
	f := newSharedImageFixture(t, state.NewMemStore())
	base := f.prepare(f.runner(api.PlanPro, publicRef))
	// The same digest claimed by another repository or registry is never
	// trusted to be the same image, and each plan has its own size limit.
	seen := map[string]bool{base.ImageStorageKey: true}
	for name, job := range map[string]state.Job{
		"another repository": f.runner(api.PlanPro, "registry.example/other/tool:latest"),
		"another registry":   f.runner(api.PlanPro, "evil.example/team/tool:latest"),
		"another plan":       f.runner(api.PlanScale, publicRef),
	} {
		got := f.prepare(job)
		if seen[got.ImageStorageKey] {
			t.Errorf("%s reused %q", name, got.ImageStorageKey)
		}
		seen[got.ImageStorageKey] = true
	}
	f.puller.digest = "sha256:" + strings.Repeat("c", 64)
	if got := f.prepare(f.runner(api.PlanPro, publicRef)); seen[got.ImageStorageKey] {
		t.Errorf("a moved tag reused %q", got.ImageStorageKey)
	}
}

func TestSharedImageExcludesPrivateImagesAndUnreleasedAccounts(t *testing.T) {
	ctx := context.Background()
	store := state.NewMemStore()
	f := newSharedImageFixture(t, store)
	f.prepare(f.runner(api.PlanPro, publicRef)) // a shared copy exists

	identity, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	f.h.WithSecretboxIdentity(identity)
	private := f.runner(api.PlanPro, publicRef)
	sealed, err := secretbox.SealBytes(identity.Recipient(), "registry_creds", []byte("job-secret"), 4096)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertJobRegistryCredential(ctx, private.AccountID, private.ID, "registry.example", "robot", sealed); err != nil {
		t.Fatal(err)
	}
	if got := f.prepare(private); !strings.HasPrefix(got.ImageStorageKey, "jobs/"+private.ID+"__") {
		t.Errorf("credentialed image key = %q, want the account's own", got.ImageStorageKey)
	}
	if len(f.puller.authSeen) == 0 {
		t.Fatal("the private image was pulled without its credential")
	}

	acct, err := store.CreateAccount(ctx, "shared-image-saved-job@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := store.JobCreate(ctx, acct.ID, "saved", "batch", publicRef, []string{"/bin/worker"}, 256, 60, 1, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.h.MaterializeJob(ctx, saved.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := store.JobGetByID(ctx, saved.ID); err != nil || !strings.HasPrefix(got.ImageStorageKey, "jobs/"+saved.ID+"__") {
		t.Errorf("saved Job key = %q (%v), want its own", got.ImageStorageKey, err)
	}

	off := f.runner(api.PlanPro, publicRef)
	f.h.WithSharedImagesRelease(func(s platformflags.Subject) bool { return s.AccountID != off.AccountID })
	if got := f.prepare(off); !strings.HasPrefix(got.ImageStorageKey, "jobs/"+off.ID+"__") {
		t.Errorf("unreleased account key = %q, want its own", got.ImageStorageKey)
	}
}

func TestSharedImageConcurrentAccountsWaitForOneBuild(t *testing.T) {
	f := newSharedImageFixture(t, state.NewMemStore())
	ready, release := make(chan string, 4), make(chan struct{})
	f.h.builder = &gatedJobMaterializationBuilder{fakeBuilder: f.builder, keyReady: ready, release: release, body: "rootfs"}
	const accounts = 4
	jobs := make([]state.Job, accounts)
	for i := range jobs {
		jobs[i] = f.runner(api.PlanPro, publicRef)
	}
	done := make(chan error, accounts)
	for _, job := range jobs {
		go func() { done <- f.h.MaterializeJob(context.Background(), job.ID) }()
	}
	key := <-ready
	select {
	case other := <-ready:
		t.Fatalf("a second build started under %q", other)
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	for range jobs {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	for _, job := range jobs {
		if got, err := f.store.JobGetByID(context.Background(), job.ID); err != nil || got.ImageStorageKey != key {
			t.Errorf("job key = %q (%v), want %q", got.ImageStorageKey, err, key)
		}
	}
	if len(ready) != 0 {
		t.Error("a later build started")
	}
}

// A copy storage lost must not be handed to every later account.
func TestSharedImageMissingFromStorageIsPreparedAgain(t *testing.T) {
	ctx := context.Background()
	f := newSharedImageFixture(t, state.NewMemStore())
	lost := f.prepare(f.runner(api.PlanPro, publicRef))
	if err := f.h.storage.Delete(ctx, lost.ImageStorageKey); err != nil {
		t.Fatal(err)
	}
	again := f.prepare(f.runner(api.PlanPro, publicRef))
	if again.ImageStorageKey == lost.ImageStorageKey || !storagekey.IsSharedImageLayer(again.ImageStorageKey) {
		t.Fatalf("key after the loss = %q, was %q", again.ImageStorageKey, lost.ImageStorageKey)
	}
	if next := f.prepare(f.runner(api.PlanPro, publicRef)); next.ImageStorageKey != again.ImageStorageKey {
		t.Fatalf("next key = %q, want %q", next.ImageStorageKey, again.ImageStorageKey)
	}
}

func TestSharedImageFailedBuildLeavesNothing(t *testing.T) {
	ctx := context.Background()
	store := state.NewMemStore()
	f := newSharedImageFixture(t, store)
	var key string
	f.h.builder = failingImageBuilder{fakeBuilder: f.builder, key: &key}
	job := f.runner(api.PlanPro, publicRef)
	if err := f.h.MaterializeJob(ctx, job.ID); err == nil {
		t.Fatal("MaterializeJob succeeded")
	}
	if !storagekey.IsSharedImageLayer(key) {
		t.Fatalf("built under %q", key)
	}
	if _, err := f.h.storage.Get(ctx, key); !storage.IsNotFound(err) {
		t.Errorf("artifact of the failed build = %v, want not found", err)
	}
	if err := store.SharedImageLayerPublish(ctx, state.SharedImageLayer{StorageKey: key}); !errors.Is(err, state.ErrNotFound) {
		t.Errorf("reservation of the failed build = %v, want gone", err)
	}
}

type failingImageBuilder struct {
	*fakeBuilder
	key *string
}

func (b failingImageBuilder) BuildFullRootfs(ctx context.Context, in rootfs.BuildFullRootfsInput) (rootfs.BuildResult, error) {
	*b.key = in.StorageKey
	if err := in.Storage.Put(ctx, in.StorageKey, strings.NewReader("half a rootfs")); err != nil {
		return rootfs.BuildResult{}, err
	}
	return rootfs.BuildResult{}, errors.New("mkfs failed")
}

func TestPopularImagesArePreparedOnePerPass(t *testing.T) {
	ctx := context.Background()
	f := newSharedImageFixture(t, state.NewMemStore())
	f.puller.perRef = true
	image := api.PopularSandboxImages[0]
	plans := len(image.Plans())
	failed := map[string]time.Time{}
	if err := f.h.PreparePopularImages(ctx, failed); err != nil {
		t.Fatal(err)
	}
	if builds, pulls := len(f.builder.fullRootfsCalls), f.puller.manifests.Load(); builds != plans || pulls != 1 {
		t.Fatalf("first pass built %d copies from %d manifest pulls, want %d from 1", builds, pulls, plans)
	}

	// The first customer of a prepared image downloads nothing.
	if got := f.prepare(f.runner(api.PlanPro, image.Ref)); !storagekey.IsSharedImageLayer(got.ImageStorageKey) {
		t.Fatalf("customer key = %q", got.ImageStorageKey)
	}
	if pulls := f.puller.manifests.Load(); pulls != 1 {
		t.Fatalf("a customer of a prepared image caused %d more pulls", pulls-1)
	}

	if err := f.h.PreparePopularImages(ctx, failed); err != nil {
		t.Fatal(err)
	}
	if pulls := f.puller.manifests.Load(); pulls != 2 {
		t.Fatalf("second pass made %d pulls, want 1", pulls-1)
	}
	for range api.PopularSandboxImages {
		if err := f.h.PreparePopularImages(ctx, failed); err != nil {
			t.Fatal(err)
		}
	}
	if pulls := int(f.puller.manifests.Load()); pulls != len(api.PopularSandboxImages) {
		t.Fatalf("pulls once everything is prepared = %d, want one per image", pulls)
	}
}

func TestPopularImageBuildFailureIsLeftAloneForADay(t *testing.T) {
	ctx := context.Background()
	f := newSharedImageFixture(t, state.NewMemStore())
	f.builder.buildErr = errors.New("image too large")
	var key string
	f.h.builder = failingImageBuilder{fakeBuilder: f.builder, key: &key}
	failed := map[string]time.Time{}
	if err := f.h.PreparePopularImages(ctx, failed); err == nil {
		t.Fatal("failed build not reported")
	}
	if pulls := f.puller.manifests.Load(); pulls != 1 || len(failed) != 1 {
		t.Fatalf("pulls = %d, failed = %v, want one image tried", pulls, failed)
	}
	f.h.builder = f.builder
	f.builder.buildErr = nil
	if err := f.h.PreparePopularImages(ctx, failed); err != nil {
		t.Fatal(err)
	}
	id, err := f.h.sharedImageIdentity(popularResolvedRef(t, api.PopularSandboxImages[0].Ref, f.puller.digest), api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.h.store.(state.SharedImageLayerStore).SharedImageLayerFind(ctx, id); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("failed image retried at once: %v", err)
	}
}

func popularResolvedRef(t *testing.T, image, digest string) string {
	t.Helper()
	ref, err := oci.ParseReference(image)
	if err != nil {
		t.Fatal(err)
	}
	return (oci.Reference{Registry: ref.Registry, Repository: ref.Repository, Digest: digest}).String()
}

// A platform release that changes guest-init must not make every customer wait
// for a rebuild; the popular pass refreshes its images in the background.
func TestSharedImageSurvivesAGuestInitChange(t *testing.T) {
	f := newSharedImageFixture(t, state.NewMemStore())
	image := api.PopularSandboxImages[0].Ref
	old := f.prepare(f.runner(api.PlanPro, image))
	if err := os.WriteFile(f.h.guestInitPath, []byte("guest-init v2"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := f.prepare(f.runner(api.PlanPro, image)); got.ImageStorageKey != old.ImageStorageKey {
		t.Fatalf("key after a guest-init change = %q, want the existing %q", got.ImageStorageKey, old.ImageStorageKey)
	}
	if err := f.h.PreparePopularImages(context.Background(), map[string]time.Time{}); err != nil {
		t.Fatal(err)
	}
	if got := f.prepare(f.runner(api.PlanPro, image)); got.ImageStorageKey == old.ImageStorageKey {
		t.Fatal("the popular pass did not refresh the copy")
	}
}

func TestPgCollectSharedImagesDeletesIdleCopies(t *testing.T) {
	ctx := context.Background()
	pool := pgtest.OpenMigrated(t)
	if err := db.MigrateUp(ctx, pool); err != nil {
		t.Fatal(err)
	}
	f := newSharedImageFixture(t, state.NewPgStore(pool))
	kept, idle := f.prepare(f.runner(api.PlanPro, publicRef)), f.prepare(f.runner(api.PlanPro, "registry.example/team/idle:latest"))
	if _, _, err := f.store.JobSoftDelete(ctx, idle.ID); err != nil {
		t.Fatal(err)
	}
	exists := func(key string) bool {
		rc, err := f.h.storage.Get(ctx, key)
		if err == nil {
			_, _ = io.Copy(io.Discard, rc)
			_ = rc.Close()
		} else if !storage.IsNotFound(err) {
			t.Fatal(err)
		}
		return err == nil
	}
	collect := func() {
		t.Helper()
		if err := f.h.CollectSharedImages(ctx); err != nil {
			t.Fatal(err)
		}
	}
	collect()
	if !exists(idle.ImageStorageKey) {
		t.Fatal("a copy used a moment ago was collected")
	}
	if _, err := pool.Exec(ctx, `update shared_image_layers set last_used_at = now() - interval '8 days'`); err != nil {
		t.Fatal(err)
	}
	collect()
	if exists(idle.ImageStorageKey) || !exists(kept.ImageStorageKey) {
		t.Fatalf("idle copy kept = %v, used copy kept = %v", exists(idle.ImageStorageKey), exists(kept.ImageStorageKey))
	}
	// The next account to ask gets a new copy, not the deleted one.
	if again := f.prepare(f.runner(api.PlanPro, "registry.example/team/idle:latest")); again.ImageStorageKey == idle.ImageStorageKey || !exists(again.ImageStorageKey) {
		t.Fatalf("copy after collection = %q", again.ImageStorageKey)
	}
}
