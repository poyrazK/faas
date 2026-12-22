// adr: 20261222125255 — a developer session's database can start as a copy of
// a managed database whose previews setting allows copies; the copy survives
// renewals and goes with the session or its source.
package apidserver_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/platformflags"
)

// copyingProvider restores a database to a point in time and reports each
// restored database's lineage back.
type copyingProvider struct {
	restorableProvider
	mu       *sync.Mutex
	restored map[string]managedpostgres.ObservedDatabase
}

func (p copyingProvider) Capabilities() managedpostgres.Capabilities {
	c := p.restorableProvider.Capabilities()
	c.RestoreUsageIsolated = true
	return c
}

func (p copyingProvider) Restore(_ context.Context, request managedpostgres.RestoreRequest) (managedpostgres.ObservedDatabase, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	observed := managedpostgres.ObservedDatabase{
		ProviderResourceID: "copy-" + request.ResourceID, Status: managedpostgres.ProviderStatusReady, ComputeState: managedpostgres.ComputeStateActive, Spec: request.Spec,
		RestoreLineage: &managedpostgres.RestoreLineage{SourceResourceID: request.SourceResourceID, PointInTime: request.PointInTime},
	}
	p.restored[observed.ProviderResourceID] = observed
	return observed, nil
}

func (p copyingProvider) Inspect(ctx context.Context, resourceID string) (managedpostgres.ObservedDatabase, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if observed, ok := p.restored[resourceID]; ok {
		return observed, nil
	}
	return p.restorableProvider.Inspect(ctx, resourceID)
}

type devCopyFixture struct {
	e        apidserver.TestEnv
	service  *managedpostgres.Service
	bindings *managedpostgres.BindingService
	orders   managedpostgres.Database
	ledger   managedpostgres.Database
}

// newDevCopyFixture creates orders and ledger an hour ago, both with a restore
// window and previews off.
func newDevCopyFixture(t *testing.T) devCopyFixture {
	t.Helper()
	e := apidserver.Setup(t, api.PlanPro)
	provider := copyingProvider{mu: &sync.Mutex{}, restored: map[string]managedpostgres.ObservedDatabase{}}
	registry, err := managedpostgres.NewRegistry(managedpostgres.Config{
		DefaultRegion: "eu", Defaults: map[string]string{"eu": "test"}, MaxDatabasesPerAccount: 5, ProvisioningEnabled: true,
		Backends: []managedpostgres.BackendConfig{{ID: "test", Driver: "test", Region: "eu", Namespace: "dev-copies"}},
	}, func(string) string { return "" }, map[string]managedpostgres.Factory{
		"test": func(managedpostgres.BackendConfig, func(string) string) (managedpostgres.Provider, error) {
			return provider, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	offset := -30 * time.Minute
	now := func() time.Time { return time.Now().Add(offset) }
	enabled := func() bool { return true }
	store := managedpostgres.NewMemoryStore()
	service, err := managedpostgres.NewService(registry, store, managedpostgres.ServiceOptions{ProvisioningEnabled: enabled, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	bindings, err := managedpostgres.NewBindingService(registry, store, store, previewDatabaseSink{}, managedpostgres.BindingServiceOptions{ProvisioningEnabled: enabled, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	(*e.S()).WithManagedPostgres(service, nil, bindings, nil, nil, nil)
	f := devCopyFixture{e: e, service: service, bindings: bindings}
	for name, database := range map[string]*managedpostgres.Database{"orders": &f.orders, "ledger": &f.ledger} {
		if *database, err = service.Create(t.Context(), managedpostgres.CreateRequest{AccountID: e.Acct().ID, Name: name, Spec: managedpostgres.Spec{
			Region: "eu", PostgresMajor: 17, Class: managedpostgres.ClassDevelopment, Availability: managedpostgres.AvailabilitySingleZone,
			ScaleToZero: true, StorageLimitBytes: 1 << 30, RestoreWindowSeconds: 3600}}); err != nil {
			t.Fatal(err)
		}
	}
	offset = 0
	return f
}

func (f devCopyFixture) setPreviews(t *testing.T, databaseID, mode string) {
	t.Helper()
	if rec := f.e.Do(t, http.MethodPut, "/v1/postgres/databases/"+databaseID+"/previews", api.SetManagedPostgresPreviewsRequest{Previews: mode}, nil); rec.Code != http.StatusOK {
		t.Fatalf("set previews %s: %d %s", mode, rec.Code, rec.Body)
	}
}

func (f devCopyFixture) upsert(t *testing.T, project string, postgres *api.DevPostgresRequest) api.DevSessionResponse {
	t.Helper()
	rec := f.e.Do(t, http.MethodPut, "/v1/dev/sessions/"+project, api.UpsertDevSessionRequest{WorkspaceID: devFindingsWorkspace, Postgres: postgres}, nil)
	var session api.DevSessionResponse
	if rec.Code != http.StatusOK && rec.Code != http.StatusCreated || json.Unmarshal(rec.Body.Bytes(), &session) != nil {
		t.Fatalf("developer session = %d %s", rec.Code, rec.Body)
	}
	return session
}

func (f devCopyFixture) refused(t *testing.T, project string, postgres *api.DevPostgresRequest, code string) {
	t.Helper()
	rec := f.e.Do(t, http.MethodPut, "/v1/dev/sessions/"+project, api.UpsertDevSessionRequest{WorkspaceID: devFindingsWorkspace, Postgres: postgres}, nil)
	if rec.Code < 400 || rec.Code >= 500 || !strings.Contains(rec.Body.String(), code) {
		t.Fatalf("developer session = %d %s, want a refusal with %s", rec.Code, rec.Body, code)
	}
}

// copies counts the databases that are copies of orders.
func (f devCopyFixture) copies(t *testing.T) int {
	t.Helper()
	databases, err := f.service.List(t.Context(), f.e.Acct().ID)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, database := range databases {
		if database.Preview.SourceDatabaseID == f.orders.ID && database.State != managedpostgres.StateDeleted {
			count++
		}
	}
	return count
}

func TestDevPostgresCopies(t *testing.T) {
	f := newDevCopyFixture(t)
	from := func(id string) *api.DevPostgresRequest { return &api.DevPostgresRequest{SourceDatabaseID: id} }

	// Only a source whose owner chose copies may be copied.
	f.refused(t, "shop", from(f.orders.ID), api.CodeDevPostgresCopyNotAllowed)
	f.setPreviews(t, f.orders.ID, "empty")
	f.refused(t, "shop", from(f.orders.ID), api.CodeDevPostgresCopyNotAllowed)
	f.setPreviews(t, f.orders.ID, "copy")
	f.setPreviews(t, f.ledger.ID, "copy")

	made := f.upsert(t, "shop", from(f.orders.ID)).Postgres
	if made == nil || made.SourceDatabaseID != f.orders.ID || made.CopiedAt == nil || made.BindingState != "ready" ||
		made.EnvironmentKey != "DATABASE_URL" || made.MigrationEnvironmentKey != "MIGRATION_DATABASE_URL" {
		t.Fatalf("copy receipt = %+v", made)
	}
	bound, err := f.bindings.List(t.Context(), f.e.Acct().ID, made.DatabaseID)
	if err != nil || len(bound) != 2 {
		t.Fatalf("copy bindings = %+v, %v", bound, err)
	}

	// Renewals, with or without the source, keep the copy even after the
	// source stops allowing new ones; another source is refused.
	f.setPreviews(t, f.orders.ID, "off")
	for _, request := range []*api.DevPostgresRequest{from(f.orders.ID), {}} {
		if kept := f.upsert(t, "shop", request).Postgres; kept == nil || kept.DatabaseID != made.DatabaseID || !kept.CopiedAt.Equal(*made.CopiedAt) {
			t.Fatalf("renewal's database = %+v, want %s", kept, made.DatabaseID)
		}
	}
	f.refused(t, "shop", from(f.ledger.ID), api.CodeDevPostgresSourceConflict)
	f.setPreviews(t, f.orders.ID, "copy")

	rec := f.e.Do(t, http.MethodGet, "/v1/postgres/databases/"+made.DatabaseID, nil, nil)
	var view api.ManagedPostgresDatabase
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &view) != nil || view.Preview == nil || view.Preview.DeveloperAppID == "" || view.Preview.PRNumber != 0 {
		t.Fatalf("copy's database view: %d %s", rec.Code, rec.Body)
	}

	// Stopping the session purges the copy and leaves the source alone.
	if rec := f.e.Do(t, http.MethodDelete, "/v1/dev/sessions/shop?workspace_id="+devFindingsWorkspace, nil, nil); rec.Code >= 300 {
		t.Fatalf("stop: %d %s", rec.Code, rec.Body)
	}
	if left := f.copies(t); left != 0 {
		t.Fatalf("copies after the stop = %d", left)
	}
	if source, err := f.service.Get(t.Context(), f.e.Acct().ID, f.orders.ID); err != nil || source.State != managedpostgres.StateReady {
		t.Fatalf("source after the stop = %+v, %v", source, err)
	}
}

// A session that already has an empty database is never switched to a copy.
func TestDevPostgresCopyRefusesAnEmptyDatabasesSession(t *testing.T) {
	f := newDevCopyFixture(t)
	f.setPreviews(t, f.orders.ID, "copy")
	empty := f.upsert(t, "blank", &api.DevPostgresRequest{}).Postgres
	if empty == nil || empty.SourceDatabaseID != "" || empty.CopiedAt != nil {
		t.Fatalf("empty database receipt = %+v", empty)
	}
	f.refused(t, "blank", &api.DevPostgresRequest{SourceDatabaseID: f.orders.ID}, api.CodeDevPostgresSourceConflict)
	if left := f.copies(t); left != 0 {
		t.Fatalf("copies = %d, want none", left)
	}
}

// Deleting the source purges the copies made from it.
func TestDevPostgresCopyGoesWithItsSource(t *testing.T) {
	f := newDevCopyFixture(t)
	f.setPreviews(t, f.orders.ID, "copy")
	f.upsert(t, "shop", &api.DevPostgresRequest{SourceDatabaseID: f.orders.ID})
	if rec := f.e.Do(t, http.MethodDelete, "/v1/postgres/databases/"+f.orders.ID, nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("delete the source: %d %s", rec.Code, rec.Body)
	}
	if left := f.copies(t); left != 0 {
		t.Fatalf("copies after the source's delete = %d", left)
	}
}

// The capability gates new copies only: a session keeps the one it has.
func TestDevPostgresCopyNeedsItsCapability(t *testing.T) {
	f := newDevCopyFixture(t)
	f.setPreviews(t, f.orders.ID, "copy")
	request := &api.DevPostgresRequest{SourceDatabaseID: f.orders.ID}
	made := f.upsert(t, "shop", request).Postgres
	if err := (*f.e.S()).InstallCapabilityGate(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { (*f.e.S()).WithCapabilityGate(nil) })
	// Developer environments are a preview themselves: release those only.
	(*f.e.S()).SeedPlatformFlag(capabilityFlag(t, "developer-environments"), platformflags.FromAccountList(true, false, []string{(*f.e.Acct()).ID}))
	if kept := f.upsert(t, "shop", request).Postgres; kept == nil || kept.DatabaseID != made.DatabaseID {
		t.Fatalf("renewal with the capability off = %+v", kept)
	}
	f.refused(t, "other", request, api.CodeDevPostgresCopyNotAllowed)
}
