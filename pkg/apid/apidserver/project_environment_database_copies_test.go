// adr: 590
package apidserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

type environmentClonePostgresProvider struct {
	sourceRefManagedPostgresProvider
	restores  []managedpostgres.RestoreRequest
	onRestore func() error
	// pendingRestores answers that many restore passes as still
	// provisioning, as Neon does while it creates the branch.
	pendingRestores int
	inspects        int
	issueErr        error
}

func (p *environmentClonePostgresProvider) Capabilities() managedpostgres.Capabilities {
	c := p.sourceRefManagedPostgresProvider.Capabilities()
	c.PointInTimeRestore = true
	c.MaxRestoreWindowSeconds = 3600
	return c
}

func (p *environmentClonePostgresProvider) Restore(_ context.Context, request managedpostgres.RestoreRequest) (managedpostgres.ObservedDatabase, error) {
	p.restores = append(p.restores, request)
	if p.onRestore != nil {
		if err := p.onRestore(); err != nil {
			return managedpostgres.ObservedDatabase{}, err
		}
	}
	status := managedpostgres.ProviderStatusReady
	if len(p.restores) <= p.pendingRestores {
		status = managedpostgres.ProviderStatusPending
	}
	return managedpostgres.ObservedDatabase{ProviderResourceID: "restore-" + request.ResourceID, DataResourceID: "restore-" + request.ResourceID,
		Status: status, ComputeState: managedpostgres.ComputeStateActive, Spec: request.Spec,
		RestoreLineage: &managedpostgres.RestoreLineage{SourceResourceID: request.SourceResourceID, PointInTime: request.PointInTime}}, nil
}

func (p *environmentClonePostgresProvider) IssueCredentials(ctx context.Context, request managedpostgres.CredentialRequest) (managedpostgres.CredentialMaterial, error) {
	if p.issueErr != nil {
		return managedpostgres.CredentialMaterial{}, p.issueErr
	}
	return p.sourceRefManagedPostgresProvider.IssueCredentials(ctx, request)
}

// InspectRestore observes a copy on later passes, as Neon's provider does.
func (p *environmentClonePostgresProvider) InspectRestore(_ context.Context, resourceID string, request managedpostgres.RestoreRequest) (managedpostgres.ObservedDatabase, error) {
	p.inspects++
	return managedpostgres.ObservedDatabase{ProviderResourceID: resourceID, DataResourceID: resourceID,
		Status: managedpostgres.ProviderStatusReady, ComputeState: managedpostgres.ComputeStateActive, Spec: request.Spec,
		RestoreLineage: &managedpostgres.RestoreLineage{SourceResourceID: request.SourceResourceID, PointInTime: request.PointInTime}}, nil
}

// The provider's root datasets are immutable identities in this test backend.
func (p *environmentClonePostgresProvider) Provision(ctx context.Context, request managedpostgres.ProvisionRequest) (managedpostgres.ObservedDatabase, error) {
	observed, err := p.sourceRefManagedPostgresProvider.Provision(ctx, request)
	observed.DataResourceID = "data-" + observed.ProviderResourceID
	return observed, err
}

func TestProjectEnvironmentClonePreservesSharedDatabaseAndCleansItOnce(t *testing.T) {
	srv, store, acct, project, app := newProjectLifecycleFixture(t)
	ctx := context.Background()
	worker, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, ProjectID: project.ID, Slug: "shop-worker", WorkloadName: "worker", Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	provider := &environmentClonePostgresProvider{}
	registry, err := managedpostgres.NewRegistry(managedpostgres.Config{DefaultRegion: "eu", Defaults: map[string]string{"eu": "test"}, MaxDatabasesPerAccount: 3,
		Backends: []managedpostgres.BackendConfig{{ID: "test", Driver: "test", Region: "eu", Namespace: "environment-clone"}}},
		func(string) string { return "" }, map[string]managedpostgres.Factory{
			"test": func(managedpostgres.BackendConfig, func(string) string) (managedpostgres.Provider, error) {
				return provider, nil
			},
		})
	if err != nil {
		t.Fatal(err)
	}
	databaseStore := managedpostgres.NewMemoryStore()
	service, err := managedpostgres.NewService(registry, databaseStore, managedpostgres.ServiceOptions{ProvisioningEnabled: func() bool { return true }})
	if err != nil {
		t.Fatal(err)
	}
	identity, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	sink, err := newAppSecretCredentialSink(store, func() *agekey.Recipient { return identity.Recipient() }, func() []byte { return []byte("0123456789abcdef0123456789abcdef") })
	if err != nil {
		t.Fatal(err)
	}
	bindings, err := managedpostgres.NewBindingService(registry, databaseStore, databaseStore, sink, managedpostgres.BindingServiceOptions{ProvisioningEnabled: func() bool { return true }})
	if err != nil {
		t.Fatal(err)
	}
	srv.WithManagedPostgres(service, nil, bindings, nil, nil, nil)
	source, err := service.Create(ctx, managedpostgres.CreateRequest{AccountID: acct.ID, Name: "orders", Spec: managedpostgres.Spec{
		Region: "eu", PostgresMajor: 17, Class: managedpostgres.ClassDevelopment, Availability: managedpostgres.AvailabilitySingleZone,
		ScaleToZero: true, StorageLimitBytes: 1 << 30, RestoreWindowSeconds: 3600,
	}})
	if err != nil {
		t.Fatal(err)
	}
	for _, workload := range []state.App{app, worker} {
		if _, err := bindings.Create(ctx, managedpostgres.CreateBindingRequest{AccountID: acct.ID, DatabaseID: source.ID, AppID: workload.ID,
			Scope: "default", EnvironmentKey: "DATABASE_URL", Access: managedpostgres.CredentialReadWrite}); err != nil {
			t.Fatal(err)
		}
	}
	// The copy recovers to one second ago, and no recovery point may precede
	// the source database's creation.
	time.Sleep(1100 * time.Millisecond)
	req, rec := projectRequest(http.MethodPost, "/v1/projects/shop/environments", "shop", []byte(`{"slug":"staging","from_environment":"production"}`))
	srv.createProjectEnvironment(rec, req, acct)
	if rec.Code != http.StatusCreated {
		t.Fatalf("clone status=%d body=%s", rec.Code, rec.Body.String())
	}
	if len(provider.restores) != 1 || provider.restores[0].SourceResourceID != source.DataResourceID || provider.restores[0].PointInTime.Nanosecond()%1000 != 0 {
		t.Fatalf("shared database was not copied once at a durable recovery time: %+v", provider.restores)
	}
	var targetDatabaseID, firstBindingID string
	for _, workload := range []state.App{app, worker} {
		secret, err := store.GetAppSecretInScope(ctx, acct.ID, workload.ID, "staging", "DATABASE_URL")
		if err != nil {
			t.Fatal(err)
		}
		binding, err := bindings.Get(ctx, acct.ID, secret.ManagedPostgresBindingID)
		if err != nil || binding.DatabaseID == source.ID || binding.Scope != "staging" || binding.AppID != workload.ID || binding.State != managedpostgres.BindingStateReady {
			t.Fatalf("isolated workload binding: %+v, %v", binding, err)
		}
		if targetDatabaseID == "" {
			targetDatabaseID, firstBindingID = binding.DatabaseID, binding.ID
		} else if binding.DatabaseID != targetDatabaseID || binding.ID == firstBindingID {
			t.Fatalf("workloads lost shared data topology or share credentials: %+v", binding)
		}
	}
	apps, snapshot, err := srv.captureProjectEnvironmentValues(ctx, acct, project, "production")
	if err != nil {
		t.Fatal(err)
	}
	plans, err := srv.planProjectEnvironmentBindingClones(ctx, acct, apps, snapshot.ValueScopes, false)
	if err != nil {
		t.Fatal(err)
	}
	_, _, cleanup, err := srv.prepareIsolatedProjectEnvironmentBindings(req, acct, project, "staging", plans)
	if err != nil || len(cleanup) != 0 || len(provider.restores) != 1 {
		t.Fatalf("retry recreated resources or adopted deletion ownership: cleanup=%d restores=%d err=%v", len(cleanup), len(provider.restores), err)
	}
	// A source edit while provider restoration is underway rejects the clone
	// and compensates only its new copy and bindings, leaving staging intact.
	provider.onRestore = func() error {
		return store.UpsertAppEnvInScope(ctx, acct.ID, app.ID, "default", "MODE", "changed-during-restore")
	}
	changedReq, changedRec := projectRequest(http.MethodPost, "/v1/projects/shop/environments", "shop", []byte(`{"slug":"changing","from_environment":"production"}`))
	srv.createProjectEnvironment(changedRec, changedReq, acct)
	if changedRec.Code != http.StatusConflict {
		t.Fatalf("source edit during data copy accepted: status=%d body=%s", changedRec.Code, changedRec.Body.String())
	}
	if _, err := store.ProjectEnvironmentBySlug(ctx, acct.ID, project.ID, "changing"); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("rejected data copy left an environment: %v", err)
	}
	for _, workload := range []state.App{app, worker} {
		rows, err := store.ListAppSecretsInScope(ctx, acct.ID, workload.ID, "changing")
		if err != nil || len(rows) != 0 {
			t.Fatalf("rejected data copy leaked managed credentials: count=%d err=%v", len(rows), err)
		}
	}
	if len(provider.restores) != 2 {
		t.Fatalf("expected one new copy for rejected preparation: restores=%d", len(provider.restores))
	}
	failedCopy, err := service.Get(ctx, acct.ID, provider.restores[1].ResourceID)
	if err != nil || failedCopy.State != managedpostgres.StateDeleted {
		t.Fatalf("rejected data copy leaked its database: %+v, %v", failedCopy, err)
	}
	retained, err := service.Get(ctx, acct.ID, targetDatabaseID)
	if err != nil || retained.State != managedpostgres.StateReady {
		t.Fatalf("compensation changed the previously created stage: %+v, %v", retained, err)
	}
	cleanupPlan, err := srv.planProjectEnvironmentManagedResourceCleanup(ctx, acct, project, "staging")
	if err != nil || len(cleanupPlan.postgres) != 2 {
		t.Fatalf("cleanup shared stage data: %+v, %v", cleanupPlan, err)
	}
	for _, item := range cleanupPlan.postgres {
		if !item.deleteDatabase || item.database.ID != targetDatabaseID {
			t.Fatalf("shared clone database lost cleanup ownership: %+v", item)
		}
	}
	if err := srv.cleanupProjectEnvironmentManagedResourcePayload(ctx, acct, projectEnvironmentCleanupResources(cleanupPlan)); err != nil {
		t.Fatal(err)
	}
	deleted, err := service.Get(ctx, acct.ID, targetDatabaseID)
	if err != nil || deleted.State != managedpostgres.StateDeleted {
		t.Fatalf("target database leaked: %+v, %v", deleted, err)
	}
	unchanged, err := service.Get(ctx, acct.ID, source.ID)
	if err != nil || unchanged.State != managedpostgres.StateReady || unchanged.ProviderResourceID != source.ProviderResourceID {
		t.Fatalf("source database changed: %+v, %v", unchanged, err)
	}

	// A stage that unbound its copy before deletion still owns that copy:
	// the clone name identifies it once no scoped secret is left.
	provider.onRestore = nil
	reviewReq, reviewRec := projectRequest(http.MethodPost, "/v1/projects/shop/environments", "shop", []byte(`{"slug":"review","from_environment":"production"}`))
	srv.createProjectEnvironment(reviewRec, reviewReq, acct)
	if reviewRec.Code != http.StatusCreated {
		t.Fatalf("review clone status=%d body=%s", reviewRec.Code, reviewRec.Body.String())
	}
	var reviewDatabaseID string
	for _, workload := range []state.App{app, worker} {
		secret, err := store.GetAppSecretInScope(ctx, acct.ID, workload.ID, "review", "DATABASE_URL")
		if err != nil {
			t.Fatal(err)
		}
		binding, err := bindings.Get(ctx, acct.ID, secret.ManagedPostgresBindingID)
		if err != nil {
			t.Fatal(err)
		}
		reviewDatabaseID = binding.DatabaseID
		if _, err := bindings.Delete(ctx, acct.ID, binding.ID); err != nil {
			t.Fatal(err)
		}
	}
	// Something outside the stage still binds the copy, so it is kept.
	kept, err := bindings.Create(ctx, managedpostgres.CreateBindingRequest{AccountID: acct.ID, DatabaseID: reviewDatabaseID, AppID: app.ID,
		Scope: "default", EnvironmentKey: "REVIEW_DATABASE_URL", Access: managedpostgres.CredentialReadWrite})
	if err != nil {
		t.Fatal(err)
	}
	unboundPlan, err := srv.planProjectEnvironmentManagedResourceCleanup(ctx, acct, project, "review")
	if err != nil || len(unboundPlan.postgres) != 1 || !unboundPlan.postgres[0].deleteDatabase || unboundPlan.postgres[0].database.ID != reviewDatabaseID || unboundPlan.postgres[0].binding.ID != "" {
		t.Fatalf("unbound stage copy lost cleanup ownership: %+v, %v", unboundPlan, err)
	}
	unboundResources := projectEnvironmentCleanupResources(unboundPlan)
	if err := unboundResources.ValidateForEnvironment("review"); err != nil {
		t.Fatal(err)
	}
	if err := srv.cleanupProjectEnvironmentManagedResourcePayload(ctx, acct, unboundResources); err != nil {
		t.Fatal(err)
	}
	if rebound, err := service.Get(ctx, acct.ID, reviewDatabaseID); err != nil || rebound.State != managedpostgres.StateReady {
		t.Fatalf("cleanup deleted a copy that is still bound elsewhere: %+v, %v", rebound, err)
	}
	if _, err := bindings.Delete(ctx, acct.ID, kept.ID); err != nil {
		t.Fatal(err)
	}
	if err := srv.cleanupProjectEnvironmentManagedResourcePayload(ctx, acct, unboundResources); err != nil {
		t.Fatal(err)
	}
	if deleted, err := service.Get(ctx, acct.ID, reviewDatabaseID); err != nil || deleted.State != managedpostgres.StateDeleted {
		t.Fatalf("unbound stage copy leaked: %+v, %v", deleted, err)
	}
	if unchanged, err := service.Get(ctx, acct.ID, source.ID); err != nil || unchanged.State != managedpostgres.StateReady {
		t.Fatalf("source database changed by unbound cleanup: %+v, %v", unchanged, err)
	}
}

func TestProjectEnvironmentDatabaseCopyPointReusesCaptureAndRejectsMismatch(t *testing.T) {
	point := time.Now().UTC().Add(-time.Minute).Truncate(time.Microsecond)
	a := managedpostgres.Database{ID: "source-a", ProviderResourceID: "provider-a", DataResourceID: "provider-a/original-branch", BackendID: "test", BackendFingerprint: "fingerprint"}
	b := managedpostgres.Database{ID: "source-b", ProviderResourceID: "provider-b", BackendID: "test", BackendFingerprint: "fingerprint"}
	copies := map[string]projectEnvironmentDatabaseCopy{"source-a": {source: a, name: "copy-a"}, "source-b": {source: b, name: "copy-b"}}
	copyA := managedpostgres.Database{Name: "copy-a", RestoreSourceDatabaseID: a.ID, RestoreSourceResourceID: a.DataResourceID,
		BackendID: a.BackendID, BackendFingerprint: a.BackendFingerprint, RestorePointInTime: point, State: managedpostgres.StateReady}
	copyB := copyA
	copyB.Name, copyB.RestoreSourceDatabaseID, copyB.RestoreSourceResourceID = "copy-b", b.ID, b.ProviderResourceID
	for _, tc := range []struct {
		name string
		rows []managedpostgres.Database
		bad  bool
	}{
		{"partial retry", []managedpostgres.Database{copyA}, false},
		{"complete retry", []managedpostgres.Database{copyA, copyB}, false},
		{"different capture", []managedpostgres.Database{copyA, func() managedpostgres.Database { d := copyB; d.RestorePointInTime = point.Add(time.Second); return d }()}, true},
		{"mutable default selector", []managedpostgres.Database{func() managedpostgres.Database {
			d := copyA
			d.RestoreSourceResourceID = a.ProviderResourceID
			return d
		}()}, true},
		{"changed provider identity", []managedpostgres.Database{func() managedpostgres.Database { d := copyA; d.RestoreSourceResourceID = "different-source"; return d }()}, true},
		{"deleting target", []managedpostgres.Database{func() managedpostgres.Database { d := copyA; d.State = managedpostgres.StateDeleting; return d }()}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := projectEnvironmentDatabaseCopyPoint(copies, tc.rows, time.Now())
			if tc.bad {
				if !errors.Is(err, managedpostgres.ErrConflict) {
					t.Fatalf("mismatched copy adopted: %v", err)
				}
			} else if err != nil || !got.Equal(point) {
				t.Fatalf("retry changed capture point: %v, %v", got, err)
			}
		})
	}
}

func TestProjectEnvironmentDatabaseCopiesAdoptOneLegacyCopy(t *testing.T) {
	project := state.Project{ID: "project"}
	source := managedpostgres.Database{ID: "source"}
	appA, appB := state.App{ID: "app-a"}, state.App{ID: "app-b"}
	plans := []projectEnvironmentBindingClone{{kind: "managed_postgres", app: appA, database: source}, {kind: "managed_postgres", app: appB, database: source}}
	legacyA := legacyProjectEnvironmentDatabaseCloneName(project, "staging", appA, source.ID)
	legacyB := legacyProjectEnvironmentDatabaseCloneName(project, "staging", appB, source.ID)
	for _, tc := range []struct {
		name string
		rows []managedpostgres.Database
		bad  bool
	}{
		{"adopt shared copy", []managedpostgres.Database{{Name: legacyA}}, false},
		{"reject split topology", []managedpostgres.Database{{Name: legacyA}, {Name: legacyB}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			copies := map[string]projectEnvironmentDatabaseCopy{source.ID: {source: source, name: projectEnvironmentDatabaseCloneName(project, "staging", source.ID)}}
			err := adoptLegacyProjectEnvironmentDatabaseCopies(copies, tc.rows, plans, project, "staging")
			if tc.bad {
				if !errors.Is(err, managedpostgres.ErrConflict) {
					t.Fatalf("split legacy topology adopted: %v", err)
				}
			} else if err != nil || copies[source.ID].name != legacyA {
				t.Fatalf("legacy copy was not adopted: %+v, %v", copies, err)
			}
		})
	}
}

// cloneWaitFixture is a project whose production workload binds one managed
// PostgreSQL database served by provider.
func cloneWaitFixture(t *testing.T, provider *environmentClonePostgresProvider) (*server, state.Store, state.Account, state.App, *managedpostgres.Service) {
	t.Helper()
	srv, store, acct, _, app := newProjectLifecycleFixture(t)
	ctx := context.Background()
	registry, err := managedpostgres.NewRegistry(managedpostgres.Config{DefaultRegion: "eu", Defaults: map[string]string{"eu": "test"}, MaxDatabasesPerAccount: 3,
		Backends: []managedpostgres.BackendConfig{{ID: "test", Driver: "test", Region: "eu", Namespace: "environment-clone"}}},
		func(string) string { return "" }, map[string]managedpostgres.Factory{
			"test": func(managedpostgres.BackendConfig, func(string) string) (managedpostgres.Provider, error) {
				return provider, nil
			},
		})
	if err != nil {
		t.Fatal(err)
	}
	databaseStore := managedpostgres.NewMemoryStore()
	service, err := managedpostgres.NewService(registry, databaseStore, managedpostgres.ServiceOptions{ProvisioningEnabled: func() bool { return true }})
	if err != nil {
		t.Fatal(err)
	}
	identity, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	sink, err := newAppSecretCredentialSink(store, func() *agekey.Recipient { return identity.Recipient() }, func() []byte { return []byte("0123456789abcdef0123456789abcdef") })
	if err != nil {
		t.Fatal(err)
	}
	bindings, err := managedpostgres.NewBindingService(registry, databaseStore, databaseStore, sink, managedpostgres.BindingServiceOptions{ProvisioningEnabled: func() bool { return true }})
	if err != nil {
		t.Fatal(err)
	}
	srv.WithManagedPostgres(service, nil, bindings, nil, nil, nil)
	source, err := service.Create(ctx, managedpostgres.CreateRequest{AccountID: acct.ID, Name: "orders", Spec: managedpostgres.Spec{
		Region: "eu", PostgresMajor: 17, Class: managedpostgres.ClassDevelopment, Availability: managedpostgres.AvailabilitySingleZone,
		ScaleToZero: true, StorageLimitBytes: 1 << 30, RestoreWindowSeconds: 3600,
	}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bindings.Create(ctx, managedpostgres.CreateBindingRequest{AccountID: acct.ID, DatabaseID: source.ID, AppID: app.ID,
		Scope: "default", EnvironmentKey: "DATABASE_URL", Access: managedpostgres.CredentialReadWrite}); err != nil {
		t.Fatal(err)
	}
	// The copy recovers to one second ago, and no recovery point may precede
	// the source database's creation.
	time.Sleep(1100 * time.Millisecond)
	return srv, store, acct, app, service
}

func liveManagedPostgresDatabases(t *testing.T, service *managedpostgres.Service, accountID string) int {
	t.Helper()
	databases, err := service.List(context.Background(), accountID)
	if err != nil {
		t.Fatal(err)
	}
	live := 0
	for _, database := range databases {
		if database.DeletedAt == nil {
			live++
		}
	}
	return live
}

// environment create --from commits before it answers, so a copy whose first
// restore pass is still provisioning must be waited for, not rolled back as a
// conflict (prod 2026-12-04, Neon: "Managed PostgreSQL resource conflict").
func TestProjectEnvironmentCloneWaitsForCopyStillRestoring(t *testing.T) {
	provider := &environmentClonePostgresProvider{pendingRestores: 1}
	srv, store, acct, app, service := cloneWaitFixture(t, provider)
	req, rec := projectRequest(http.MethodPost, "/v1/projects/shop/environments", "shop", []byte(`{"slug":"staging","from_environment":"production"}`))
	srv.createProjectEnvironment(rec, req, acct)
	if rec.Code != http.StatusCreated {
		t.Fatalf("clone status=%d body=%s restores=%d", rec.Code, rec.Body.String(), len(provider.restores))
	}
	if len(provider.restores) != 1 || provider.inspects == 0 {
		t.Fatalf("clone should make one copy and wait on it: restores=%d inspects=%d", len(provider.restores), provider.inspects)
	}
	secret, err := store.GetAppSecretInScope(context.Background(), acct.ID, app.ID, "staging", "DATABASE_URL")
	if err != nil || secret.Key != "DATABASE_URL" {
		t.Fatalf("cloned environment lacks its copy's binding: %+v %v", secret, err)
	}
	if live := liveManagedPostgresDatabases(t, service, acct.ID); live != 2 {
		t.Fatalf("want the source and one copy, got %d live databases", live)
	}
}

// A copy created by the first pass while still restoring is adopted by the
// next pass with created=false; if the clone then fails, its rollback must
// still delete that copy instead of leaking it against the database quota.
func TestProjectEnvironmentCloneRollsBackCopyAdoptedWhileRestoring(t *testing.T) {
	provider := &environmentClonePostgresProvider{pendingRestores: 1}
	srv, _, acct, _, service := cloneWaitFixture(t, provider)
	provider.issueErr = managedpostgres.ErrUnavailable
	req, rec := projectRequest(http.MethodPost, "/v1/projects/shop/environments", "shop", []byte(`{"slug":"staging","from_environment":"production"}`))
	srv.createProjectEnvironment(rec, req, acct)
	if rec.Code < 400 {
		t.Fatalf("clone with a failing binding answered %d: %s", rec.Code, rec.Body.String())
	}
	if provider.inspects == 0 {
		t.Fatalf("copy was not waited on before the binding failed")
	}
	if live := liveManagedPostgresDatabases(t, service, acct.ID); live != 1 {
		t.Fatalf("failed clone left its copy: %d live databases, want only the source", live)
	}
}

// A failed clone must leave a log line naming what failed: on prod
// 2026-12-06 a clone answered "Clone cleanup incomplete" and apid logged
// nothing about it.
func TestProjectEnvironmentCloneFailureIsLogged(t *testing.T) {
	provider := &environmentClonePostgresProvider{}
	srv, _, acct, _, _ := cloneWaitFixture(t, provider)
	var logs bytes.Buffer
	srv.log = slog.New(slog.NewJSONHandler(&logs, nil))
	provider.issueErr = managedpostgres.Reasonf(managedpostgres.ErrUnavailable, "issue credentials step timed out")
	req, rec := projectRequest(http.MethodPost, "/v1/projects/shop/environments", "shop", []byte(`{"slug":"staging","from_environment":"production"}`))
	srv.createProjectEnvironment(rec, req, acct)
	if rec.Code < 400 {
		t.Fatalf("clone with a failing binding answered %d: %s", rec.Code, rec.Body.String())
	}
	var line map[string]any
	for _, raw := range bytes.Split(bytes.TrimSpace(logs.Bytes()), []byte("\n")) {
		var entry map[string]any
		if json.Unmarshal(raw, &entry) == nil && entry["msg"] == "project environment create failed" {
			line = entry
		}
	}
	if line == nil {
		t.Fatalf("no create-failure log line in:\n%s", logs.String())
	}
	if line["level"] != "ERROR" || line["environment"] != "staging" || line["from_environment"] != "production" {
		t.Fatalf("log line = %v", line)
	}
	if reason, _ := line["reason"].(string); !strings.Contains(reason, "issue credentials step timed out") {
		t.Fatalf("log reason = %q, want the provider's loggable reason", reason)
	}
	if msg, _ := line["err"].(string); msg == "" {
		t.Fatalf("log line has no error chain: %v", line)
	}
}

// A fresh copy point is the moment of preparation, not a second before it:
// writes committed just before the branch command belong in the copy.
func TestProjectEnvironmentDatabaseCopyPointIsPreparationTime(t *testing.T) {
	now := time.Date(2026, 12, 10, 20, 54, 46, 716000123, time.UTC)
	got, err := projectEnvironmentDatabaseCopyPoint(map[string]projectEnvironmentDatabaseCopy{}, nil, now)
	if err != nil || !got.Equal(now.Truncate(time.Microsecond)) {
		t.Fatalf("copy point = %v, %v; want %v", got, err, now.Truncate(time.Microsecond))
	}
}

func TestProjectEnvironmentDatabaseCopyPointSettlesBeforeUse(t *testing.T) {
	point := time.Now()
	if err := awaitProjectEnvironmentDatabaseCopyPoint(context.Background(), point); err != nil {
		t.Fatal(err)
	}
	if age := time.Since(point); age < environmentDatabaseCopyPointSettle {
		t.Fatalf("copy point used %v after capture; want at least %v", age, environmentDatabaseCopyPointSettle)
	}
	old := time.Now().Add(-time.Minute)
	started := time.Now()
	if err := awaitProjectEnvironmentDatabaseCopyPoint(context.Background(), old); err != nil || time.Since(started) > 100*time.Millisecond {
		t.Fatalf("an adopted older point waited %v: %v", time.Since(started), err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := awaitProjectEnvironmentDatabaseCopyPoint(ctx, time.Now()); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled wait = %v", err)
	}
}
