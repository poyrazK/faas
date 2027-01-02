package object

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

// cloneTargetFixture reserves an unfinished environment clone's target for a
// ready source bucket on the named backend.
func cloneTargetFixture(t *testing.T, st *state.MemStore, svc *Service, backendID string) (state.App, state.ObjectBucket, state.ObjectBucket) {
	t.Helper()
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	acct, err := st.CreateAccount(ctx, "clone-"+uuid.NewString()+"@example.test", api.PlanPro)
	must(err)
	project, err := st.CreateProject(ctx, state.Project{AccountID: acct.ID, Slug: "clone"})
	must(err)
	app, err := st.CreateApp(ctx, state.App{AccountID: acct.ID, ProjectID: project.ID, Slug: "clone-api", Type: state.AppTypeApp, RAMMB: 512, MaxConcurrency: 1})
	must(err)
	d, err := st.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: "production", Kind: state.DeploymentKindImage, ImageDigest: "sha256:clone"})
	must(err)
	must(st.SetDeploymentRootfs(ctx, d.ID, "/clone.ext4", "layers/clone-"+d.ID, 4096))
	must(st.MarkDeploymentLive(ctx, d.ID))
	source, err := svc.reserveBucket(ctx, st, acct.ID, app.ID, CreateBucketRequest{Name: "assets", Scope: "production", Versioning: backendID == "ovh-versioned"})
	must(err)
	if source.BackendID != backendID {
		t.Fatalf("source on %s, want %s", source.BackendID, backendID)
	}
	source, err = svc.ProvisionBucket(ctx, st, source)
	must(err)
	op, err := st.CreateProjectEnvironmentCloneOperation(ctx, state.ProjectEnvironmentCloneOperation{AccountID: acct.ID, ProjectID: project.ID,
		SourceEnvironment: "production", TargetEnvironment: "stage", IdempotencyKey: "versioning", SourceRevisionHash: testRevisionHash})
	must(err)
	_, err = st.AdvanceProjectEnvironmentCloneOperation(ctx, acct.ID, project.ID, op.ID, op.Status, state.CloneOperationCapturing, op.Revision, nil, "")
	must(err)
	lease, err := st.ClaimNextProjectEnvironmentClone(ctx, uuid.NewString(), time.Minute)
	must(err)
	_, err = st.CaptureProjectEnvironmentCloneWorkloads(ctx, acct.ID, project.ID, lease.Operation.ID, lease.Operation.Revision)
	must(err)
	target, _, err := st.ReserveProjectEnvironmentCloneObjectBucket(ctx, lease, app.ID, source.ID, 10)
	must(err)
	return app, source, target
}

const testRevisionHash = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func cloneVersioningService(t *testing.T, defaultVersioning string) (*state.MemStore, *Service, *versioningStub) {
	t.Helper()
	stub := &versioningStub{status: map[string]string{}}
	server := httptest.NewServer(stub)
	t.Cleanup(server.Close)
	st := state.NewMemStore()
	return st, &Service{Host: versionedProvisionHost{receiptRecoveryHost{store: st, registry: provisionRegistry(t, server.URL, defaultVersioning)}}}, stub
}

// dueVersioning reports whether the sweep still has the bucket to do.
func dueVersioning(t *testing.T, st *state.MemStore, id string) (state.ObjectBucketVersioning, bool) {
	t.Helper()
	rows, err := st.DueObjectBucketVersioning(t.Context(), api.ObjectBucketVersioningBatch)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.BucketID == id {
			return row, true
		}
	}
	return state.ObjectBucketVersioning{}, false
}

// adr: 20261103160000
func TestCloneTargetIsVersionedBeforeReady(t *testing.T) {
	st, svc, stub := cloneVersioningService(t, objectstorage.BackendVersioningUnsupported)
	ctx := t.Context()
	app, _, target := cloneTargetFixture(t, st, svc, "ovh-versioned")
	target, err := svc.ProvisionBucket(ctx, st, target)
	if err != nil || target.State != "ready" {
		t.Fatalf("clone target = %+v, %v", target, err)
	}
	if got := stub.status[target.PhysicalName]; got != "Enabled" {
		t.Fatalf("provider versioning = %q", got)
	}
	// The target's own journal is already at Enabled: asking again changes
	// nothing, and the sweep has nothing to do.
	v, err := st.RequestObjectBucketVersioning(ctx, target.AccountID, app.ID, target.ID, "Enabled")
	if err != nil || v.State != "ready" || v.ObservedStatus != "Enabled" || v.Revision != 1 || v.PropagationUntil == nil || v.PropagationUntil.After(time.Now()) {
		t.Fatalf("clone target versioning = %+v, %v", v, err)
	}
}

// adr: 20261103160000
func TestVersioningSweepHandlesCloneTargetAndOtherBuckets(t *testing.T) {
	st, svc, stub := cloneVersioningService(t, "")
	ctx := t.Context()
	app, source, target := cloneTargetFixture(t, st, svc, "ovh")
	target, err := svc.ProvisionBucket(ctx, st, target)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{target.ID, source.ID} {
		if _, err = st.RequestObjectBucketVersioning(ctx, source.AccountID, app.ID, id, "Enabled"); err != nil {
			t.Fatal(err)
		}
		if _, due := dueVersioning(t, st, id); !due {
			t.Fatalf("bucket %s is not due", id)
		}
	}
	if err = svc.ReconcileObjectBucketVersioning(ctx, nil); err != nil {
		t.Fatalf("an unfinished clone stopped the sweep: %v", err)
	}
	for _, b := range []state.ObjectBucket{target, source} {
		if got := stub.status[b.PhysicalName]; got != "Enabled" {
			t.Fatalf("bucket %s provider versioning = %q after the sweep", b.Name, got)
		}
	}
}

// A versioned target's storage count is refreshed by the capacity sweep. If
// the sweep could not read an unfinished clone's bucket, the count would go
// stale during a long clone and hold up the whole account's uploads.
//
// adr: 20261103160000
func TestCapacitySweepCountsCloneTarget(t *testing.T) {
	st, svc, stub := cloneVersioningService(t, objectstorage.BackendVersioningUnsupported)
	ctx := t.Context()
	app, _, target := cloneTargetFixture(t, st, svc, "ovh-versioned")
	target, err := svc.ProvisionBucket(ctx, st, target)
	if err != nil {
		t.Fatal(err)
	}
	job, err := st.RequestObjectCapacityReconciliation(ctx, target.AccountID, app.ID, target.ID)
	if err != nil {
		t.Fatal(err)
	}
	outcomes := []string{}
	if err = svc.ReconcileObjectCapacity(ctx, func(_, outcome string) { outcomes = append(outcomes, outcome) }); err != nil {
		t.Fatal(err)
	}
	done, err := st.GetObjectCapacityReconciliation(ctx, target.AccountID, target.ID, job.ID)
	if err != nil || done.State != "completed" || stub.lists != 1 {
		t.Fatalf("capacity job = %+v, %v after %d listings, outcomes %v", done, err, stub.lists, outcomes)
	}
}
