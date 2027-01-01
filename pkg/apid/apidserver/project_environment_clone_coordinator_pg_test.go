//go:build !no_pg

// adr: 590
package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/flags"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/statetest"
)

type cloneCoordinatorFailureStore struct {
	PgStore                *state.PgStore
	loseMaterializationAck bool
	loseCaptureAck         bool
}

func (s *cloneCoordinatorFailureStore) AdvanceProjectEnvironmentCloneOperation(ctx context.Context, accountID, projectID, operationID, expected, next string, revision int64, resources []state.ProjectEnvironmentCloneResource, code string) (state.ProjectEnvironmentCloneOperation, error) {
	op, err := s.PgStore.AdvanceProjectEnvironmentCloneOperation(ctx, accountID, projectID, operationID, expected, next, revision, resources, code)
	if err == nil && next == state.CloneOperationCapturing && s.loseCaptureAck {
		s.loseCaptureAck = false
		return state.ProjectEnvironmentCloneOperation{}, errors.New("capture acknowledgement lost")
	}
	return op, err
}

func (s *cloneCoordinatorFailureStore) MaterializeProjectEnvironmentCloneForLease(ctx context.Context, lease state.ProjectEnvironmentCloneLease, ids []string, count int, limits api.Limits, transform state.ProjectEnvironmentCloneValueTransform) (state.ProjectEnvironment, error) {
	env, err := s.PgStore.MaterializeProjectEnvironmentCloneForLease(ctx, lease, ids, count, limits, transform)
	if err == nil && s.loseMaterializationAck {
		s.loseMaterializationAck = false
		return state.ProjectEnvironment{}, errors.New("materialization acknowledgement lost")
	}
	return env, err
}

type cloneCoordinatorFixture struct {
	srv      *server
	store    *statetest.Pg
	faults   *cloneCoordinatorFailureStore
	pool     *pgxpool.Pool
	lease    state.ProjectEnvironmentCloneLease
	notifier *capturingNotifier
	database *cloneDatabaseDeadlineProvider
	objects  *capturedObjectWorkerProvider
	apps     []state.App
	postgres *managedpostgres.Service
	account  state.Account
	project  state.Project
	point    time.Time
}

func newCloneCoordinatorFixture(t *testing.T, withData bool) cloneCoordinatorFixture {
	t.Helper()
	f := newCloneSourceFixture(t, cloneSourceData{postgres: withData, objects: withData}, true)
	ctx, srv, store, account, project, point := t.Context(), f.srv, f.store, f.account, f.project, f.point
	op, err := store.CreateCapturedProjectEnvironmentCloneOperation(ctx, state.ProjectEnvironmentCloneCaptureRequest{AccountID: account.ID, ProjectID: project.ID,
		SourceEnvironment: "production", TargetEnvironment: "stage", IdempotencyKey: "coordinator"})
	if err != nil {
		t.Fatal(err)
	}
	lease, err := store.ClaimNextProjectEnvironmentClone(ctx, uuid.NewString(), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	views, err := store.ProjectEnvironmentCloneWorkloads(ctx, account.ID, project.ID, op.ID)
	if err != nil {
		t.Fatal(err)
	}
	resources := []state.ProjectEnvironmentCloneResource{{Kind: "source_revision", Name: "production", SourceVersion: op.SourceRevisionHash, Status: "ready"},
		{Kind: "project_config", Name: "production", SourceVersion: views[0].SourceProjectConfigHash, Status: "captured"}}
	for _, view := range views {
		resources = append(resources, state.ProjectEnvironmentCloneResource{Kind: "workload", Name: view.WorkloadSlug, SourceID: view.SourceDeploymentID, SourceVersion: view.SourceHash, Status: "captured"})
		for _, kind := range []string{"variables", "secrets"} {
			resources = append(resources, state.ProjectEnvironmentCloneResource{Kind: kind, Name: view.WorkloadSlug, SourceID: view.AppID, TargetID: view.AppID, SourceVersion: view.SourceValuesHash, Status: "captured"})
		}
	}
	if withData {
		plans, err := srv.capturedProjectEnvironmentDatabasePlans(ctx, op)
		if err != nil {
			t.Fatal(err)
		}
		dbResources, err := capturedProjectEnvironmentDatabaseResources(plans, point)
		if err != nil {
			t.Fatal(err)
		}
		objectPlans, err := srv.capturedProjectEnvironmentObjectPlans(ctx, op)
		if err != nil {
			t.Fatal(err)
		}
		objectResources, err := capturedProjectEnvironmentObjectResources(objectPlans, point)
		if err != nil {
			t.Fatal(err)
		}
		resources = append(resources, dbResources...)
		resources = append(resources, objectResources...)
	}
	lease.Operation, err = store.AdvanceProjectEnvironmentCloneOperation(ctx, account.ID, project.ID, op.ID, op.Status, state.CloneOperationCapturing, lease.Operation.Revision, resources, "")
	if err != nil {
		t.Fatal(err)
	}
	if withData {
		lease, err = srv.captureProjectEnvironmentCloneObjects(ctx, lease)
		if err != nil {
			t.Fatal(err)
		}
	}
	lease.Operation, err = store.AdvanceProjectEnvironmentCloneOperation(ctx, account.ID, project.ID, op.ID, state.CloneOperationCapturing, state.CloneOperationCopying, lease.Operation.Revision, lease.Operation.Resources, "")
	if err != nil {
		t.Fatal(err)
	}
	f.lease = lease
	return f
}

// cloneSourceData selects the managed data a clone source fixture binds: a
// point-in-time-restorable database bound to every workload, and a bucket
// bound to the first.
type cloneSourceData struct{ postgres, objects, keylessBinding bool }

// newCloneSourceFixture builds a project with two live production workloads,
// and optionally managed data, without creating a clone operation.
func newCloneSourceFixture(t *testing.T, data cloneSourceData, fences bool) cloneCoordinatorFixture {
	t.Helper()
	ctx := t.Context()
	_, cleanup := withTestIdentities(t)
	t.Cleanup(cleanup)
	pool := pgtest.OpenMigrated(t)
	if err := db.MigrateUp(ctx, pool); err != nil {
		t.Fatal(err)
	}
	// Data-bearing clones run with the configuration write fence on; migrations
	// leave it off, and data-less clones never take it (ADR-20261023091049,
	// ADR-20261024123122).
	if fences {
		if _, err := pool.Exec(ctx, `SELECT set_full_clone_configuration_fences(true)`); err != nil {
			t.Fatal(err)
		}
	}
	faults := &cloneCoordinatorFailureStore{PgStore: state.NewPgStore(pool)}
	store := statetest.NewPg(faults)
	account, err := store.CreateAccount(ctx, uuid.NewString()+"@coordinator.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	project, err := store.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: "coordinator", ProductionBranch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	notifier := &capturingNotifier{}
	srv := newServer(store, slog.New(slog.NewTextHandler(io.Discard, nil)), "gregale.dev", notifier)
	// The fixture's data point is already past; restore without the settle.
	srv.cloneDataPointSettle = 0
	f := cloneCoordinatorFixture{srv: srv, store: store, faults: faults, pool: pool, notifier: notifier}
	point := time.Now().UTC().Add(-time.Second).Truncate(time.Microsecond)
	for _, slug := range []string{"coordinator-api", "coordinator-jobs"} {
		app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, ProjectID: project.ID, Slug: slug, WorkloadName: slug,
			Type: state.AppTypeApp, Status: state.AppActive, RAMMB: 256, MaxConcurrency: 1, Manifest: state.AppManifest{RevisionPinTTLSeconds: 3600}})
		if err != nil {
			t.Fatal(err)
		}
		f.apps = append(f.apps, app)
		if err := store.UpsertAppEnvInScope(ctx, account.ID, app.ID, "production", "CAPTURED", "original"); err != nil {
			t.Fatal(err)
		}
		deployment, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: "production", Kind: state.DeploymentKindImage, ImageDigest: "sha256:captured"})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.SetDeploymentRootfs(ctx, deployment.ID, "/captured.ext4", "layers/"+deployment.ID, 4096); err != nil {
			t.Fatal(err)
		}
		if err := store.MarkDeploymentLive(ctx, deployment.ID); err != nil {
			t.Fatal(err)
		}
	}
	if data.postgres {
		f.database = &cloneDatabaseDeadlineProvider{}
		registry, err := managedpostgres.NewRegistry(managedpostgres.Config{DefaultRegion: "eu", Defaults: map[string]string{"eu": "test"}, MaxDatabasesPerAccount: 3,
			Backends: []managedpostgres.BackendConfig{{ID: "test", Driver: "test", Region: "eu", Namespace: "coordinator"}}}, func(string) string { return "" },
			map[string]managedpostgres.Factory{"test": func(managedpostgres.BackendConfig, func(string) string) (managedpostgres.Provider, error) {
				return f.database, nil
			}})
		if err != nil {
			t.Fatal(err)
		}
		databases, err := managedpostgres.NewPostgresStore(pool)
		if err != nil {
			t.Fatal(err)
		}
		service, err := managedpostgres.NewService(registry, databases, managedpostgres.ServiceOptions{ProvisioningEnabled: func() bool { return true }})
		if err != nil {
			t.Fatal(err)
		}
		sink, err := newAppSecretCredentialSink(store, setSecretRecipient, hostHMACKey)
		if err != nil {
			t.Fatal(err)
		}
		bindings, err := managedpostgres.NewBindingService(registry, databases, databases, sink, managedpostgres.BindingServiceOptions{ProvisioningEnabled: func() bool { return true }})
		if err != nil {
			t.Fatal(err)
		}
		srv.WithManagedPostgres(service, nil, bindings, nil, nil, nil)
		source, err := service.Create(ctx, managedpostgres.CreateRequest{AccountID: account.ID, Name: "orders", Spec: managedpostgres.Spec{Region: "eu", PostgresMajor: 17,
			Class: managedpostgres.ClassDevelopment, Availability: managedpostgres.AvailabilitySingleZone, ScaleToZero: true, StorageLimitBytes: 1 << 30, RestoreWindowSeconds: 3600}})
		if err != nil {
			t.Fatal(err)
		}
		for _, app := range f.apps {
			if _, err := bindings.Create(ctx, managedpostgres.CreateBindingRequest{AccountID: account.ID, DatabaseID: source.ID, AppID: app.ID, Scope: "production", EnvironmentKey: "DATABASE_URL", Access: managedpostgres.CredentialReadWrite}); err != nil {
				t.Fatal(err)
			}
		}
		f.postgres = service
	}
	if data.objects {
		f.objects = &capturedObjectWorkerProvider{environmentSnapshotProvider: &environmentSnapshotProvider{
			versions: []objectstorage.ObjectVersion{{Key: "data.json", VersionID: "v1", Size: 3, LastModified: point.Add(-time.Second)}, {Key: "data.json", VersionID: "v2", Size: 3, LastModified: point.Add(time.Second)}},
			bodies:   map[string]string{"v1": "old", "v2": "new"}}}
		config := objectstorage.BackendConfig{ID: "storage", Driver: "fixture", Region: "us-east-1", Namespace: "coordinator", Endpoint: "https://storage.example.test", S3Region: "us-east-1"}
		objects, err := objectstorage.NewRegistry(objectstorage.Config{DefaultRegion: config.Region, Defaults: map[string]string{config.Region: config.ID}, Backends: []objectstorage.BackendConfig{config}}, func(string) string { return "" },
			map[string]objectstorage.Factory{"fixture": func(objectstorage.BackendConfig, func(string) string) (objectstorage.Provider, error) {
				return f.objects, nil
			}})
		if err != nil {
			t.Fatal(err)
		}
		srv.WithObjectStorage(objects)
		if err := srv.runtimeConfig.apply(runtimeConfigS3, json.RawMessage("true")); err != nil {
			t.Fatal(err)
		}
		backend, err := objects.Default(config.Region)
		if err != nil {
			t.Fatal(err)
		}
		bucket, err := store.ReserveObjectBucket(ctx, state.ObjectBucket{ID: uuid.NewString(), AccountID: account.ID, AppID: f.apps[0].ID, Name: "assets", Scope: "production",
			Region: config.Region, BackendID: backend.ID, BackendFingerprint: backend.Fingerprint, PhysicalName: "gregale-" + strings.ReplaceAll(uuid.NewString(), "-", "")}, objects.MaxBucketsPerApp)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.ClaimObjectBucket(ctx, account.ID, f.apps[0].ID, bucket.ID, "source", "provisioning"); err != nil {
			t.Fatal(err)
		}
		if err := store.FinishObjectBucket(ctx, bucket.ID, "source", "ready"); err != nil {
			t.Fatal(err)
		}
		if data.keylessBinding {
			capturedCloneKeylessSourceBinding(t, srv, store, account, f.apps[0], bucket)
			// Admission sizes the source buckets against the account's
			// storage limits, which needs a policy, a finished bucket
			// inventory and a fresh usage report (object_storage_usage_stale).
			// The current-objects inventory finishes only before versioning
			// is required, so it runs first.
			srv.objectStorage.Accounting = api.ObjectStoragePolicy{MaxAccountBytes: 1 << 30, MaxBucketBytes: 1 << 29, MaxAccountKeys: 100000,
				MaxMonthlyCostMillicents: 1 << 30, MaxMonthlyRequests: 1 << 30, MaxMonthlyEgressBytes: 1 << 30, MaxMonthlyAuthorizations: 1 << 30, MaxReportAgeSeconds: 3600}
			if err := store.ClaimObjectInventory(ctx, bucket.ID, "fixture"); err != nil {
				t.Fatal("claim inventory: ", err)
			}
			if err := store.FinishObjectInventory(ctx, bucket.ID, "fixture", 0, 0); err != nil {
				t.Fatal("finish inventory: ", err)
			}
			// Full-clone admission copies only versioned buckets
			// (object_versioning_required). Versioning is ready only after
			// a verified all-versions inventory that started once the
			// configuration had propagated, as the cutover trigger demands.
			inventory := uuid.NewString()
			if _, err := pool.Exec(ctx, `INSERT INTO object_storage_capacity_reconciliations (id, bucket_id, state, deadline_at, created_at, finished_at, inventory_scope, inventory_verified)
				VALUES ($1, $2, 'completed', now() + interval '1 hour', now() - interval '30 seconds', now(), 'all_versions', true)`, inventory, bucket.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(ctx, `INSERT INTO object_bucket_versioning (bucket_id, desired_status, observed_status, state, versions_required, propagation_until, capacity_job_id)
				VALUES ($1, 'Enabled', 'Enabled', 'ready', true, now() - interval '1 minute', $2)`, bucket.ID, inventory); err != nil {
				t.Fatal(err)
			}
			if err := store.RecordObjectUsageReport(ctx, api.ObjectStorageUsageReport{AccountID: account.ID, BackendID: backend.ID, BackendFingerprint: backend.Fingerprint,
				Source: "fixture", PeriodStart: state.ObjectStoragePeriod(time.Now()), ObservedAt: time.Now().Add(-time.Second)}); err != nil {
				t.Fatal(err)
			}
		} else {
			capturedCloneObjectWorkerSourceCredentials(t, srv, store, account, f.apps[0], []state.ObjectBucket{bucket})
		}
		// The bucket versioning job is not under test here.
		srv.cloneTargetVersioning = func(context.Context, state.ObjectBucket) (bool, error) { return true, nil }
	}
	f.account, f.project, f.point = account, project, point
	return f
}

func (f cloneCoordinatorFixture) makeRunnable(t *testing.T) {
	t.Helper()
	if err := f.store.ReleaseProjectEnvironmentCloneLease(t.Context(), f.lease, 0); err != nil {
		t.Fatal(err)
	}
}

func (f cloneCoordinatorFixture) retryNow(t *testing.T) {
	t.Helper()
	if _, err := f.pool.Exec(t.Context(), "update project_environment_clone_operations set next_attempt_at=clock_timestamp() where id=$1 and lease_token is null", f.lease.Operation.ID); err != nil {
		t.Fatal(err)
	}
}

func (f cloneCoordinatorFixture) targets(t *testing.T) []state.ProjectEnvironmentCloneWorkload {
	t.Helper()
	op := f.lease.Operation
	views, err := f.store.ProjectEnvironmentCloneWorkloads(t.Context(), op.AccountID, op.ProjectID, op.ID)
	if err != nil {
		t.Fatal(err)
	}
	return views
}

// finish runs the coordinator until the clone is ready.
func (f cloneCoordinatorFixture) finish(t *testing.T) state.ProjectEnvironmentCloneOperation {
	t.Helper()
	op := f.lease.Operation
	for range 5 {
		f.retryNow(t)
		if err := f.srv.processNextProjectEnvironmentClone(t.Context(), f.store); err != nil {
			t.Fatal(err)
		}
		current, err := f.store.ProjectEnvironmentCloneOperationByID(t.Context(), op.AccountID, op.ProjectID, op.ID)
		if err != nil {
			t.Fatal(err)
		}
		if current.Status == state.CloneOperationReady && current.TargetReleaseSetID != "" {
			return current
		}
	}
	t.Fatal("the clone did not become ready")
	return state.ProjectEnvironmentCloneOperation{}
}

// ADR-20261103160000 amendment 2026-12-30: a stage bucket is published only
// with its full verified copy and the credentials the clone prepared for it.
func TestPGClonePublicationRequiresBucketCopyProof(t *testing.T) {
	for fault, statement := range map[string]string{
		"object_not_copied":  `update project_environment_clone_object_entries set copied_at=null, target_etag='', verified_sha256='' where operation_id=$1`,
		"object_unconfirmed": `update project_environment_clone_object_entries set target_etag='' where operation_id=$1`,
		"object_missing":     `delete from project_environment_clone_object_entries where operation_id=$1`,
		"bucket_made_public": `update object_buckets set public_read=true where environment_clone_operation_id=$1`,
		"bucket_not_ready":   `update object_buckets set state='deleting' where environment_clone_operation_id=$1`,
		"foreign_bucket":     `update object_buckets set environment_clone_operation_id=null where environment_clone_operation_id=$1`,
	} {
		t.Run(fault, func(t *testing.T) {
			f := newCloneCoordinatorFixture(t, true)
			lease, ready, err := f.srv.prepareProjectEnvironmentCloneDatabases(t.Context(), f.lease)
			if err != nil || !ready {
				t.Fatalf("database preparation = %v, %v", ready, err)
			}
			if lease, ready, err = f.srv.prepareProjectEnvironmentCloneObjects(t.Context(), lease); err != nil || !ready {
				t.Fatalf("bucket preparation = %v, %v", ready, err)
			}
			if tag, err := f.pool.Exec(t.Context(), statement, lease.Operation.ID); err != nil || tag.RowsAffected() != 1 {
				t.Fatalf("could not stage the fault: %d rows, %v", tag.RowsAffected(), err)
			}
			f.lease = lease
			f.makeRunnable(t)
			for range 3 {
				f.retryNow(t)
				if err = f.srv.processNextProjectEnvironmentClone(t.Context(), f.store); err != nil {
					break
				}
			}
			op, readErr := f.store.ProjectEnvironmentCloneOperationByID(t.Context(), lease.Operation.AccountID, lease.Operation.ProjectID, lease.Operation.ID)
			if readErr != nil || err == nil || op.Status == state.CloneOperationReady || op.TargetReleaseSetID != "" {
				t.Fatalf("published a bucket without its copy: %v, %+v, %v", err, op, readErr)
			}
		})
	}
}

func TestPGCloneCoordinatorResumesPreparationAcrossCommitFailure(t *testing.T) {
	f := newCloneCoordinatorFixture(t, true)
	f.makeRunnable(t)
	f.faults.loseMaterializationAck = true
	if err := f.srv.processNextProjectEnvironmentClone(t.Context(), f.store); err == nil {
		t.Fatal("missing committed materialization acknowledgement failure")
	}
	op := f.lease.Operation
	env, err := f.store.ProjectEnvironmentBySlug(t.Context(), op.AccountID, op.ProjectID, op.TargetEnvironment)
	if err != nil {
		t.Fatal(err)
	}
	for _, view := range f.targets(t) {
		if view.TargetDeploymentID != "" {
			t.Fatal("deployment prepared before configuration acknowledgement")
		}
	}
	// The next passes prepare what is left, make every workload live, prove the
	// copied database and bucket, and publish (ADR-20261103160000 amendment
	// 2026-12-30).
	finished := f.finish(t)
	after, err := f.store.ProjectEnvironmentBySlug(t.Context(), op.AccountID, op.ProjectID, op.TargetEnvironment)
	if err != nil || after.ID != env.ID {
		t.Fatalf("retry changed target lifetime: %v", err)
	}
	for _, view := range f.targets(t) {
		if view.TargetDeploymentID == "" {
			t.Fatal("coordinator omitted workload")
		}
		if d, err := f.store.DeploymentByID(t.Context(), view.TargetDeploymentID); err != nil || d.Status != state.DeployLive {
			t.Fatalf("clone workload not live: %+v, %v", d, err)
		}
	}
	if len(f.notifier.emitted) != 0 {
		t.Fatalf("clone workloads were handed to a prime: %+v", f.notifier.emitted)
	}
	for _, resource := range finished.Resources {
		if resource.Status != "ready" || (resource.Kind == "managed_postgres" || resource.Kind == "object_storage" || resource.Kind == "workload") && resource.SourceID == resource.TargetID {
			t.Fatalf("resource was omitted or shared: %+v", resource)
		}
	}
	if len(f.database.restores) != 1 || f.objects.copyCalls != 1 || f.objects.lastCopiedVersion != "v1" || len(f.objects.created) != 1 || !f.database.deadlineObserved {
		t.Fatal("retry recreated resources, recopied data, or lost provider deadline")
	}
	for _, app := range f.apps {
		deployments, err := f.store.ListDeploymentsForApp(t.Context(), app.ID, 0, 0)
		if err != nil || len(deployments) != 2 {
			t.Fatalf("retry duplicated deployment: %v", err)
		}
		values, err := f.store.ListAppEnvInScope(t.Context(), op.AccountID, app.ID, "stage")
		if err != nil || len(values) != 1 || values[0].Value != "original" {
			t.Fatalf("materialization omitted frozen values: %v", err)
		}
	}
	if _, err := f.store.MaterializeProjectEnvironmentCloneForLease(t.Context(), f.lease, nil, 0, api.MustLimitsFor(api.PlanPro), nil); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("previous worker adopted current preparation: %v", err)
	}
}

func TestPGCloneCredentialPreparationRequiresDurableRestoreReceipt(t *testing.T) {
	for _, fault := range []string{"missing_receipt", "changed_spec", "changed_provider_identity", "changed_data_identity"} {
		t.Run(fault, func(t *testing.T) {
			f := newCloneCoordinatorFixture(t, true)
			lease, ready, err := f.srv.prepareProjectEnvironmentCloneDatabases(t.Context(), f.lease)
			if err != nil || !ready {
				t.Fatalf("database preparation = %v, %v", ready, err)
			}
			var databaseID string
			for _, resource := range lease.Operation.Resources {
				if resource.Kind == "managed_postgres" {
					databaseID = resource.TargetID
				}
			}
			if databaseID == "" {
				t.Fatal("database preparation omitted physical target")
			}
			statement := map[string]string{
				"missing_receipt":           `delete from managed_postgres_restore_proofs where database_id=$1`,
				"changed_spec":              `update managed_postgres_databases set storage_limit_bytes=storage_limit_bytes+1 where id=$1`,
				"changed_provider_identity": `update managed_postgres_databases set provider_resource_id='changed-private-resource' where id=$1`,
				"changed_data_identity":     `update managed_postgres_databases set data_resource_id='changed-private-data' where id=$1`,
			}[fault]
			if _, err := f.pool.Exec(t.Context(), statement, databaseID); err != nil {
				t.Fatal(err)
			}
			issuedBefore := len(f.database.issued)
			if _, _, _, err := f.srv.prepareProjectEnvironmentClonePostgresBindings(t.Context(), lease); !errors.Is(err, state.ErrConflict) {
				t.Fatalf("unproved restore created credentials: %v", err)
			}
			if len(f.database.issued) != issuedBefore || len(f.database.restores) != 1 {
				t.Fatal("failed restore receipt issued credentials or repeated the physical copy")
			}
			op := lease.Operation
			if _, err := f.store.ProjectEnvironmentBySlug(t.Context(), op.AccountID, op.ProjectID, op.TargetEnvironment); !errors.Is(err, state.ErrNotFound) {
				t.Fatal("unproved restore materialized a target environment")
			}
		})
	}
}

// The source has no work policies, producer bindings or queue bindings; its
// explicitly empty catalogues publish once every workload is live
// (ADR-20261024123122). Preparation makes every workload live dark itself
// (ADR-590 amendment 2026-12-09).
func TestPGCloneCoordinatorPublishesEmptyWorkCataloguesOnceWorkloadsAreLive(t *testing.T) {
	f := newCloneCoordinatorFixture(t, false)
	f.makeRunnable(t)
	if err := f.srv.processNextProjectEnvironmentClone(t.Context(), f.store); err != nil {
		t.Fatal(err)
	}
	views := f.targets(t)
	if len(views) != 2 {
		t.Fatalf("targets = %+v", views)
	}
	for _, view := range views {
		if d, err := f.store.DeploymentByID(t.Context(), view.TargetDeploymentID); err != nil || d.Status != state.DeployLive {
			t.Fatalf("workload %s not live: %+v, %v", view.WorkloadSlug, d, err)
		}
	}
	op := f.lease.Operation
	var current state.ProjectEnvironmentCloneOperation
	var err error
	for range 3 {
		f.retryNow(t)
		if err := f.srv.processNextProjectEnvironmentClone(t.Context(), f.store); err != nil {
			t.Fatal(err)
		}
		if current, err = f.store.ProjectEnvironmentCloneOperationByID(t.Context(), op.AccountID, op.ProjectID, op.ID); err != nil || current.Status == state.CloneOperationReady {
			break
		}
	}
	if err != nil || current.Status != state.CloneOperationReady || current.TargetReleaseSetID == "" {
		t.Fatalf("an empty work catalogue must publish: %+v, %v", current, err)
	}
}

func TestPGCloneMaterializationRejectsEditedHeadsAndRecreatedEnvironment(t *testing.T) {
	f := newCloneCoordinatorFixture(t, false)
	ctx := t.Context()
	env, err := f.store.MaterializeProjectEnvironmentCloneForLease(ctx, f.lease, nil, 0, api.MustLimitsFor(api.PlanPro), nil)
	if err != nil {
		t.Fatal(err)
	}
	op := f.lease.Operation
	app := f.apps[0]
	spec, err := f.store.ProjectEnvironmentWorkloadSpec(ctx, op.AccountID, op.ProjectID, "stage", app.ID)
	if err != nil {
		t.Fatal(err)
	}
	changed := spec.Settings
	changed.MaxConcurrency++
	if _, err := f.store.PutProjectEnvironmentWorkloadSpec(ctx, op.AccountID, op.ProjectID, "stage", app.ID, spec.Revision, changed); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.MaterializeProjectEnvironmentCloneForLease(ctx, f.lease, nil, 0, api.MustLimitsFor(api.PlanPro), nil); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("edited target overwritten or adopted: %v", err)
	}
	if current, err := f.store.ProjectEnvironmentWorkloadSpec(ctx, op.AccountID, op.ProjectID, "stage", app.ID); err != nil || current.Settings.MaxConcurrency != changed.MaxConcurrency {
		t.Fatalf("retry overwrote developer edit: %v", err)
	}
	// Emulate lifecycle deletion/recreation beneath the worker. The receipt has
	// no environment FK, so neither cascade nor slug reuse can erase lineage.
	if _, err := f.pool.Exec(ctx, "delete from project_environments where id=$1", env.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(ctx, "insert into project_environments(account_id,project_id,slug) values($1,$2,'stage')", op.AccountID, op.ProjectID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.MaterializeProjectEnvironmentCloneForLease(ctx, f.lease, nil, 0, api.MustLimitsFor(api.PlanPro), nil); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("recreated target adopted old capture: %v", err)
	}
}

func TestPGCloneMaterializationPreservesFlagEditsWhenReplayConflicts(t *testing.T) {
	f := newCloneCoordinatorFixture(t, false)
	ctx := t.Context()
	op := f.lease.Operation
	env, err := f.store.MaterializeProjectEnvironmentCloneForLease(ctx, f.lease, nil, 0, api.MustLimitsFor(api.PlanPro), nil)
	if err != nil {
		t.Fatal(err)
	}
	scope := state.FeatureFlagScope{AccountID: op.AccountID, ProjectID: op.ProjectID, EnvironmentID: env.ID}
	initial, err := f.store.GetFeatureFlags(ctx, scope, 0)
	if err != nil || initial.Version != 1 {
		t.Fatalf("initial flag copy: %v", err)
	}
	edited, err := f.store.UpdateFeatureFlags(ctx, state.FeatureFlagUpdate{Scope: scope, ExpectedVersion: initial.Version,
		Config: flags.Config{Flags: []flags.Flag{{Key: "stage_edit", Enabled: true, Default: true}}}, Actor: "developer"})
	if err != nil {
		t.Fatal(err)
	}
	replayed, err := f.store.MaterializeProjectEnvironmentCloneForLease(ctx, f.lease, nil, 0, api.MustLimitsFor(api.PlanPro), nil)
	// The original ownership receipt includes feature flags. Replay must
	// reject changed configuration while preserving the developer's edit.
	if !errors.Is(err, state.ErrConflict) || replayed.ID != "" {
		t.Fatalf("edited flags adopted by materialization replay: %v", err)
	}
	current, err := f.store.GetFeatureFlags(ctx, scope, 0)
	if err != nil || current.Version != edited.Version || len(current.Flags) != 1 || current.Flags[0].Key != "stage_edit" {
		t.Fatalf("replay overwrote stage flags: %v", err)
	}
}

// A source with a database and a bucket is captured at one data point: the
// pass records the point, pins the bucket's versions as of it and moves to
// copying, without materializing the target (ADR-20261103160000).
func TestPGCloneCoordinatorCapturesBucketsAtTheDatabasePoint(t *testing.T) {
	f := newCloneCoordinatorFixture(t, true)
	ctx := t.Context()
	op := f.lease.Operation
	if err := f.store.ReleaseProjectEnvironmentCloneLease(ctx, f.lease, time.Hour); err != nil {
		t.Fatal(err)
	}
	pending, err := f.store.CreateCapturedProjectEnvironmentCloneOperation(ctx, state.ProjectEnvironmentCloneCaptureRequest{
		AccountID: op.AccountID, ProjectID: op.ProjectID, SourceEnvironment: "production", TargetEnvironment: "checkpoint", IdempotencyKey: "checkpoint"})
	if err != nil {
		t.Fatal(err)
	}
	// Without fresh object usage the pinned copy cannot be sized against the
	// account's limits: the clone keeps its manifests and waits.
	if err := f.srv.processNextProjectEnvironmentClone(ctx, f.store); !errors.Is(err, state.ErrObjectUsageStale) {
		t.Fatalf("capture without fresh usage: %v", err)
	}
	waiting, err := f.store.ProjectEnvironmentCloneOperationByID(ctx, op.AccountID, op.ProjectID, pending.ID)
	if err != nil || waiting.Status != state.CloneOperationCapturing {
		t.Fatalf("clone left capturing without a capacity check: %+v, %v", waiting, err)
	}
	lists := f.objects.listCalls
	var sized int64
	f.srv.cloneObjectCapacity = func(_ context.Context, _ state.Account, bytes, keys int64) error {
		sized = bytes
		return nil
	}
	if _, err := f.pool.Exec(ctx, "update project_environment_clone_operations set next_attempt_at=clock_timestamp() where id=$1", pending.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.srv.processNextProjectEnvironmentClone(ctx, f.store); err != nil {
		t.Fatalf("capture with a bucket: %v", err)
	}
	if f.objects.listCalls != lists || sized != 3 {
		t.Fatalf("retry relisted (%d -> %d lists) or sized %d bytes", lists, f.objects.listCalls, sized)
	}
	current, err := f.store.ProjectEnvironmentCloneOperationByID(ctx, op.AccountID, op.ProjectID, pending.ID)
	if err != nil || current.Status != state.CloneOperationCopying {
		t.Fatalf("capture did not reach copying: %+v, %v", current, err)
	}
	var point string
	objects := 0
	for _, resource := range current.Resources {
		switch resource.Kind {
		case "managed_postgres", "object_storage":
			if point == "" {
				point = resource.CapturePoint
			}
			if resource.CapturePoint != point {
				t.Fatalf("data points differ: %+v", current.Resources)
			}
		}
		if resource.Kind == "object_storage" {
			objects++
			if resource.Status != "captured" || resource.TargetID == "" || resource.SourceVersion == "" {
				t.Fatalf("bucket not pinned: %+v", resource)
			}
			manifest, err := f.store.ProjectEnvironmentCloneObjectManifest(ctx, op.AccountID, op.ProjectID, pending.ID, resource.SourceID)
			if err != nil || len(manifest.Objects) != 1 || manifest.Objects[0].Source.VersionID != "v2" || manifest.CapturedAt.Format(time.RFC3339Nano) != point {
				t.Fatalf("manifest not as of the point: %+v, %v", manifest, err)
			}
		}
	}
	if objects != 1 || point == "" {
		t.Fatalf("capture lost the bucket or database: %+v", current.Resources)
	}
	if _, err := f.store.ProjectEnvironmentBySlug(ctx, op.AccountID, op.ProjectID, pending.TargetEnvironment); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("target materialized during capture: %v", err)
	}
	if f.objects.copyCalls != 0 || len(f.database.restores) != 0 {
		t.Fatal("capture copied data")
	}
}

func TestPGCloneCoordinatorRejectsMixedDataPointsBeforeProviderCopy(t *testing.T) {
	f := newCloneCoordinatorFixture(t, true)
	ctx := t.Context()
	resources := append([]state.ProjectEnvironmentCloneResource(nil), f.lease.Operation.Resources...)
	for i := range resources {
		if resources[i].Kind == "object_storage" {
			point, err := time.Parse(time.RFC3339Nano, resources[i].CapturePoint)
			if err != nil {
				t.Fatal(err)
			}
			resources[i].CapturePoint = point.Add(-time.Second).Format(time.RFC3339Nano)
		}
	}
	raw, err := json.Marshal(resources)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(ctx, "update project_environment_clone_operations set resources=$2 where id=$1", f.lease.Operation.ID, raw); err != nil {
		t.Fatal(err)
	}
	if _, err := f.srv.processProjectEnvironmentCloneLease(ctx, f.store, f.lease); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("mixed data points accepted: %v", err)
	}
	if len(f.database.restores) != 0 || f.objects.copyCalls != 0 {
		t.Fatal("mixed checkpoint reached provider copying")
	}
}

// A clone that fails after pinning its buckets deletes the buckets it copied
// into, leaves the source bucket alone, and ends compensated only once the
// targets are gone (ADR-20261103160000).
func TestPGCloneDirectCompensationDeletesTargetBuckets(t *testing.T) {
	f := newCloneCoordinatorFixture(t, true)
	ctx := t.Context()
	op := f.lease.Operation
	var target state.ProjectEnvironmentCloneResource
	for _, resource := range op.Resources {
		if resource.Kind == "object_storage" {
			target = resource
		}
	}
	if target.TargetID == "" {
		t.Fatalf("fixture pinned no bucket: %+v", op.Resources)
	}
	lease, err := failDirectProjectEnvironmentClone(ctx, f.store, f.lease, state.CloneFailureSourceChanged)
	if err != nil || lease.Operation.Status != state.CloneOperationCompensating {
		t.Fatalf("fail clone: %+v, %v", lease.Operation, err)
	}
	lease, err = f.srv.processProjectEnvironmentCloneLease(ctx, f.store, lease)
	if err != nil || lease.Operation.Status != state.CloneOperationCompensated {
		t.Fatalf("compensation: %+v, %v", lease.Operation, err)
	}
	var targetState, physical, sourceState string
	if err := f.pool.QueryRow(ctx, `SELECT state, physical_name FROM object_buckets WHERE id = $1`, target.TargetID).Scan(&targetState, &physical); err != nil {
		t.Fatal(err)
	}
	if err := f.pool.QueryRow(ctx, `SELECT state FROM object_buckets WHERE id = $1`, target.SourceID).Scan(&sourceState); err != nil {
		t.Fatal(err)
	}
	if targetState != "deleted" || sourceState != "ready" || len(f.objects.deleted) != 1 || f.objects.deleted[0] != physical {
		t.Fatalf("target %s, source %s, provider deletions %v", targetState, sourceState, f.objects.deleted)
	}
	if code := cloneCoordinatorErrorCode(errCloneTargetBucketsDeleting); code != "clone_target_buckets_deleting" {
		t.Fatalf("pending deletion diagnostic: %q", code)
	}
}
