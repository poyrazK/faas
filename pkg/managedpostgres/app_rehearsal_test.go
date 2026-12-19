package managedpostgres

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestAppRehearsalCopyLifecycle(t *testing.T) {
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Microsecond)
	provider := &bindingProvider{
		fakeProvider: fakeProvider{capabilities: testCapabilities(), provisionStatus: ProviderStatusReady, inspectStatus: ProviderStatusReady, deleteDone: true},
		material:     bindingTestMaterial(),
	}
	registry := testRegistry(t, provider, nil)
	backend := registry.backends["primary-a"]
	backend.Driver = "firecracker"
	registry.backends["primary-a"] = backend
	store := NewMemoryStore()
	service, err := NewService(registry, store, ServiceOptions{
		ProvisioningEnabled:   func() bool { return true },
		MaxBranchesPerAccount: func(context.Context, string) (int, error) { return 1, nil },
		Now:                   func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	sink := newBindingCredentialSink()
	bindings, err := NewBindingService(registry, store, store, sink, BindingServiceOptions{
		ProvisioningEnabled: func() bool { return true },
		Now:                 service.now,
	})
	if err != nil {
		t.Fatal(err)
	}
	source, err := service.CreateWithID(ctx, CreateRequest{AccountID: "account", Name: "orders", Spec: testSpec()}, uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	copy := AppRehearsalCopy{
		AccountID: source.AccountID, AppID: uuid.NewSHA1(uuid.NameSpaceOID, []byte(t.Name())).String(),
		SourceID: source.ID, SourceHash: RestoreSwitchSourceHash(source, nil), EnvironmentKey: "DATABASE_URL", PointInTime: source.CreatedAt,
	}
	badPin := copy
	badPin.SourceHash = RestoreSwitchSourceHash(Database{}, nil)
	if _, err := service.RestoreAppRehearsalCopy(ctx, badPin); !errors.Is(err, ErrRestoreSwitchPlanChanged) || provider.restoreCalls != 0 {
		t.Fatalf("stale source admitted: %v (%d restores)", err, provider.restoreCalls)
	}
	for range 2 {
		row, err := service.RestoreAppRehearsalCopy(ctx, copy)
		if err != nil || row.State != StateReady || row.ID != copy.AppID || row.RestoreSourceDatabaseID != source.ID {
			t.Fatalf("restore = %+v, %v", row, err)
		}
	}
	if provider.restoreCalls != 1 {
		t.Fatalf("same run restored %d times", provider.restoreCalls)
	}
	if _, err := service.Get(ctx, copy.AccountID, copy.AppID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("rehearsal copy visible to customer API: %v", err)
	}
	if _, err := bindings.Create(ctx, CreateBindingRequest{AccountID: copy.AccountID, DatabaseID: copy.AppID,
		AppID: uuid.NewString(), EnvironmentKey: copy.EnvironmentKey, Scope: api.DefaultEnvScope, Access: CredentialReadWrite}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("public binding accepted: %v", err)
	}
	for range 2 {
		binding, err := bindings.BindAppRehearsalCopy(ctx, copy)
		if err != nil || binding.State != BindingStateReady || binding.DatabaseID != copy.AppID || binding.AppID != copy.AppID ||
			binding.EnvironmentKey != "DATABASE_URL" || binding.Access != CredentialReadOnly {
			t.Fatalf("binding = %+v, %v", binding, err)
		}
	}
	if provider.issueCalls != 1 || provider.lastIssueRequest.Access != CredentialReadOnly || sink.putCalls != 1 {
		t.Fatalf("unexpected credentials: issued %d (%s), stored %d", provider.issueCalls, provider.lastIssueRequest.Access, sink.putCalls)
	}
	wrongTarget := copy
	wrongTarget.PointInTime = copy.PointInTime.Add(time.Second)
	if err := service.PurgeAppRehearsalCopy(ctx, wrongTarget, bindings); !errors.Is(err, ErrConflict) || provider.deleteCalls != 0 {
		t.Fatalf("wrong copy purged: %v", err)
	}
	// A provider failure must leave the copy intact until credential cleanup retries.
	provider.revokeErr = ErrUnavailable
	if err := service.PurgeAppRehearsalCopy(ctx, copy, bindings); err == nil || provider.deleteCalls != 0 {
		t.Fatalf("delete escaped an incomplete revoke: %v", err)
	}
	provider.revokeErr = nil
	now = now.Add(time.Hour)
	if err := service.PurgeAppRehearsalCopy(ctx, copy, bindings); err != nil {
		t.Fatal(err)
	}
	purged, err := service.AppRehearsalCopyPurged(ctx, copy)
	if err != nil || !purged || sink.deleteCalls != 1 || provider.deleteCalls != 1 || provider.lastDelete.ResourceID != copy.AppID {
		t.Fatalf("cleanup = %t, %v (%d credential removals, %d deletes)", purged, err, sink.deleteCalls, provider.deleteCalls)
	}
	if current, err := service.Get(ctx, source.AccountID, source.ID); err != nil || current.State != StateReady {
		t.Fatalf("source changed during cleanup: %+v, %v", current, err)
	}
}

func TestPostgresAppRehearsalBindingOnlyAdmitsItsPrivateOwner(t *testing.T) {
	store, pool, ctx, account := postgresStoreFixture(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	source := postgresReadyDatabase(t, store, account, "rehearsal-source", now.Add(-time.Minute))
	copy := AppRehearsalCopy{
		AccountID: account, AppID: uuid.NewSHA1(uuid.NameSpaceOID, []byte(t.Name())).String(),
		SourceID: source.ID, SourceHash: RestoreSwitchSourceHash(source, nil), EnvironmentKey: "DATABASE_URL",
		PointInTime: now.Add(-30 * time.Second),
	}
	copyRow := postgresTestDatabase(account, restoreDrillCopyName(copy.AppID), now)
	copyRow.ID, copyRow.ExpiresAt = copy.AppID, now.Add(restoreDrillCopyTTL)
	copyRow.RestorePointInTime, copyRow.RestoreSourceDatabaseID = copy.PointInTime, source.ID
	copyRow.RestoreSourceResourceID = databaseDataResource(source)
	if _, created, err := store.Reserve(reserveAsBranch(ctx, 1), copyRow, 3); err != nil || !created {
		t.Fatalf("reserve hidden restore copy: %t (%v)", created, err)
	}
	claimed, err := store.Claim(ctx, account, copy.AppID, uuid.NewString(), StateProvisioning, now, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.RecordProviderResource(ctx, copy.AppID, claimed.LeaseToken, "restored-"+copy.AppID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.FinishProvision(ctx, copy.AppID, claimed.LeaseToken, now); err != nil {
		t.Fatal(err)
	}
	apps := state.NewPgStore(pool)
	expires := now.Add(20 * time.Minute)
	app, err := apps.CreateAppIfUnderQuota(ctx, state.App{
		ID: copy.AppID, AccountID: account, Slug: api.APISandboxSlugPrefix + strings.ReplaceAll(copy.AppID, "-", ""),
		Type: state.AppTypeApp, Status: state.AppActive, RAMMB: 256, PreviewOfSlug: state.APISandboxPreviewParent("checkout"),
		PreviewPrState: state.PreviewPrStateOpen, PreviewExpiresAt: &expires, Visibility: api.AppVisibilityInternal,
		PublicAuthMode: api.AppPublicAuthModeInternalOnly,
		Manifest: state.AppManifest{APISandboxRun: true, APISandboxSourceDeploymentID: uuid.NewString(),
			APISandboxReplay: &state.APISandboxReplayBinding{PostgresRehearsal: &state.PostgresAppRehearsalPin{
				DatabaseHash: copy.SourceHash, Request: api.StartPostgresAppRehearsalRequest{
					SourceDatabaseID: copy.SourceID, EnvironmentKey: copy.EnvironmentKey},
			}}},
	}, api.MustLimitsFor(api.PlanPro))
	if err != nil || app.ID != copy.AppID {
		t.Fatalf("create private rehearsal app: %v (app %s)", err, app.ID)
	}
	binding := testBinding(account, copy.AppID, app.ID, uuid.NewString(), now)
	binding.Scope, binding.Access, binding.DatabaseAccountID = api.DefaultEnvScope, CredentialReadOnly, account
	if _, _, err := store.ReserveBinding(ctx, binding); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ordinary reservation reached hidden copy: %v", err)
	}
	binding.rehearsalCopy = &copy
	otherKey := binding
	otherKey.EnvironmentKey = "OTHER_DATABASE_URL"
	if _, _, err := store.ReserveBinding(ctx, otherKey); !errors.Is(err, ErrConflict) {
		t.Fatalf("private reservation accepted another key: %v", err)
	}
	if row, created, err := store.ReserveBinding(ctx, binding); err != nil || !created || row.DatabaseID != copy.AppID {
		t.Fatalf("owned private reservation = %+v, %t (%v)", row, created, err)
	}
	if _, err := apps.SetPreviewPrState(ctx, app.ID, state.PreviewPrStateTearingDown); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.ReserveBinding(ctx, binding); !errors.Is(err, ErrNotFound) {
		t.Fatalf("private reservation accepted a closing app: %v", err)
	}
}
