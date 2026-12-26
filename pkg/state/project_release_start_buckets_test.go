package state_test

// adr: 20261223170000 — bucket bindings in a project's first production release.

import (
	"encoding/base32"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestMemProjectReleaseStartBuckets(t *testing.T) {
	projectReleaseStartBuckets(t, state.NewMemStore())
}

func (f releaseStartFixture) bucket(t *testing.T, name, scope string) state.ObjectBucket {
	t.Helper()
	ctx, buckets, id := t.Context(), f.store.(state.ObjectBucketStore), uuid.NewString()
	b, err := buckets.ReserveObjectBucket(ctx, state.ObjectBucket{ID: id, AccountID: f.acct.ID, OrgID: f.app.OrgID, AppID: f.app.ID, Name: name, Scope: scope, Region: "us-east-1",
		BackendID: "provider", BackendFingerprint: strings.Repeat("a", 64), PhysicalName: "gregale-" + strings.ReplaceAll(id, "-", "")}, 10)
	if err != nil {
		t.Fatal(err)
	}
	f.finishBucket(t, id, "provisioning", "ready")
	return b
}

func (f releaseStartFixture) finishBucket(t *testing.T, id, action, final string) {
	t.Helper()
	buckets := f.store.(state.ObjectBucketStore)
	if _, err := buckets.ClaimObjectBucket(t.Context(), f.acct.ID, f.app.ID, id, "lease-"+final, action); err != nil {
		t.Fatal(err)
	}
	if err := buckets.FinishObjectBucket(t.Context(), id, "lease-"+final, final); err != nil {
		t.Fatal(err)
	}
}

// bindBucket binds the bucket, read in bucketScope, to the app in scope.
func (f releaseStartFixture) bindBucket(t *testing.T, bucketID, bucketScope, scope, permission string) (string, error) {
	t.Helper()
	id, prefix := uuid.NewString(), "ASSETS"
	req := state.ObjectS3ComputeBindingCreateRequest{MaxCredentialsPerBucket: 10, MaxSecretsPerApp: 12, BucketScope: bucketScope, Credential: state.ObjectS3Credential{
		ID: id, AccountID: f.acct.ID, BucketID: bucketID, AccessKeyID: "GRGA" + base32.StdEncoding.EncodeToString([]byte(id[:10])),
		SecretSealed: []byte("sealed"), KID: "age1test", Label: "compute", Permission: permission,
		Status: state.ObjectS3CredentialStatusActive, ManagedAppID: f.app.ID, ManagedScope: scope, ManagedPrefix: prefix}}
	for _, suffix := range []string{"_ENDPOINT", "_REGION", "_BUCKET", "_ACCESS_KEY_ID", "_SECRET_ACCESS_KEY", "_ADDRESSING_STYLE"} {
		req.Secrets = append(req.Secrets, state.AppSecret{AccountID: f.acct.ID, AppID: f.app.ID, Scope: scope, Key: prefix + suffix, Ciphertext: []byte("sealed-" + id),
			Kid: "age1test", ValueHash: "0123456789abcdef", ManagedObjectStorageCredentialID: id})
	}
	_, err := f.store.(state.ObjectS3CredentialBindingStore).CreateObjectS3ComputeBinding(t.Context(), req)
	return id, err
}

func projectReleaseStartBuckets(t *testing.T, store state.Store) {
	t.Helper()
	ctx := t.Context()
	f := newReleaseStartFixture(t, store)
	bindings, buckets := store.(state.ObjectS3CredentialBindingStore), store.(state.ObjectBucketStore)
	assets := f.bucket(t, "assets", "default")
	mustBind := func(scope, permission string) string {
		t.Helper()
		id, err := f.bindBucket(t, assets.ID, "default", scope, permission)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	one := func() (state.ProjectReleaseStart, state.ProjectReleaseStartBucket) {
		t.Helper()
		plan := f.plan(t)
		if len(plan.Apps) != 1 || len(plan.Apps[0].Buckets) != 1 || len(plan.Apps[0].Connections) != 0 {
			t.Fatalf("plan = %+v", plan)
		}
		return plan, plan.Apps[0].Buckets[0]
	}
	source := mustBind("default", "read_write")
	if _, err := store.CreateSnapshot(ctx, state.Snapshot{DeploymentID: f.source.ID, FCVersion: "1.10.0", StorageKey: "snap/buckets", MemBytes: 1, DiskBytes: 1, Tier: state.SnapshotTierInit}); err != nil {
		t.Fatal(err)
	}
	fresh := func(when string) {
		t.Helper()
		if _, err := store.LatestSnapshotForTier(ctx, f.source.ID, state.SnapshotTierInit); err != nil {
			t.Fatalf("%s made the serving snapshot stale: %v", when, err)
		}
	}
	plan, got := one()
	if want := (state.ProjectReleaseStartBucket{SourceID: source, BucketID: assets.ID, BucketName: "assets", Prefix: "ASSETS", BucketKeys: 1}); got != want {
		t.Fatalf("planned binding = %+v, want %+v", got, want)
	}

	// A failed start revokes the production key and its variables.
	discarded := mustBind("production", "read_write")
	fresh("a production key")
	key := func(id string) state.ProjectReleaseStartCopy {
		return state.ProjectReleaseStartCopy{BucketKeys: []state.ProjectReleaseStartBucketKey{{BucketID: assets.ID, ID: id}}}
	}
	if err := f.starts.DiscardProjectReleaseStartValues(ctx, f.acct.ID, f.project.ID, key(discarded)); err != nil {
		t.Fatal(err)
	}
	fresh("revoking a production key")
	status := func(id string) string {
		t.Helper()
		c, err := bindings.GetObjectS3Credential(ctx, f.acct.ID, assets.ID, id)
		if err != nil {
			t.Fatal(err)
		}
		return c.Status
	}
	if status(discarded) != state.ObjectS3CredentialStatusRevoked || status(source) != state.ObjectS3CredentialStatusActive || len(f.values(t, "production")) != 0 {
		t.Fatalf("after a discard: production key %s, default key %s, values %v", status(discarded), status(source), f.values(t, "production"))
	}

	if _, err := f.starts.CopyProjectReleaseStartValues(ctx, f.acct.ID, f.project.ID, plan, false); err != nil {
		t.Fatal(err)
	}
	// The key is made before the copy of the deployment, as in a real start.
	different := mustBind("production", "read")
	if _, got := one(); got.Blocked != state.ReleaseStartBindingDiffers || got.ProductionID != different {
		t.Fatalf("production key with another permission = %+v", got)
	}
	candidate := f.deploy(t, "production", true)
	publish := func() error {
		_, err := f.starts.PublishFirstProjectRelease(ctx, f.acct.ID, f.project.ID, plan.Hash, 3600, []state.ProjectReleaseMember{{AppID: f.app.ID, DeploymentID: candidate.ID}})
		return err
	}
	refused := func(why string) {
		t.Helper()
		if err := publish(); !errors.Is(err, state.ErrConflict) {
			t.Fatalf("publish with %s = %v, want ErrConflict", why, err)
		}
	}
	refused("another production permission")
	if _, err := bindings.RevokeObjectS3ComputeBinding(ctx, f.acct.ID, assets.ID, different); err != nil {
		t.Fatal(err)
	}
	refused("no production key")
	production := mustBind("production", "read_write")
	current, got := one()
	if got.ProductionID != production || got.Blocked != "" || got.BucketKeys != 2 || current.Hash != plan.Hash {
		t.Fatalf("paired binding = %+v, same plan %v", got, current.Hash == plan.Hash)
	}
	// Two buckets of one name cannot share a scope.
	clash := f.bucket(t, "assets", "production")
	if got := f.plan(t).Apps[0].BucketClashes; !slices.Equal(got, []string{"assets"}) {
		t.Fatalf("clashes = %v", got)
	}
	refused("a production bucket of the same name")
	f.finishBucket(t, clash.ID, "deleting", "deleted")

	// A running clone of production recorded the buckets with their scope.
	clones := store.(state.ProjectEnvironmentCloneOperationStore)
	clone, err := clones.CreateProjectEnvironmentCloneOperation(ctx, state.ProjectEnvironmentCloneOperation{AccountID: f.acct.ID, ProjectID: f.project.ID,
		SourceEnvironment: "production", TargetEnvironment: "copy", IdempotencyKey: "clone-buckets", SourceRevisionHash: strings.Repeat("a", 64)})
	if err != nil {
		t.Fatal(err)
	}
	if got := f.plan(t); !got.Apps[0].BucketsCloning || got.Hash != plan.Hash {
		t.Fatalf("plan during a clone = %+v", got.Apps[0])
	}
	refused("a running clone")
	if _, err := clones.AdvanceProjectEnvironmentCloneOperation(ctx, f.acct.ID, f.project.ID, clone.ID, clone.Status, state.CloneOperationFailed, clone.Revision, nil, "copy_failed"); err != nil {
		t.Fatal(err)
	}
	if f.plan(t).Apps[0].BucketsCloning {
		t.Fatal("a failed clone without a write fence still stops the start")
	}

	if err := publish(); err != nil {
		t.Fatalf("publish: %v", err)
	}
	if b, err := buckets.GetObjectBucket(ctx, f.acct.ID, f.app.ID, assets.ID); err != nil || b.Scope != "production" || b.State != "ready" {
		t.Fatalf("bucket after the start = %+v %v", b, err)
	}
	if err := f.starts.DiscardProjectReleaseStartValues(ctx, f.acct.ID, f.project.ID, key(production)); !errors.Is(err, state.ErrConflict) || status(production) != state.ObjectS3CredentialStatusActive {
		t.Fatalf("discard after a release = %v, production key %s", err, status(production))
	}
	// A binding request that read the bucket before the switch is refused.
	if _, err := f.bindBucket(t, assets.ID, "default", "default", "read_write"); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("bind in the old scope = %v, want ErrConflict", err)
	}
}
