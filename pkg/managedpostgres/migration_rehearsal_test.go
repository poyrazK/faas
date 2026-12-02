package managedpostgres

import (
	"errors"
	"testing"

	"github.com/google/uuid"
)

func TestMigrationRehearsalDatabaseUsesAnEmptyReservation(t *testing.T) {
	capabilities := testCapabilities()
	capabilities.CredentialAccess = append(capabilities.CredentialAccess, CredentialMigration)
	provider := &fakeProvider{capabilities: capabilities, provisionStatus: ProviderStatusReady, inspectStatus: ProviderStatusReady, deleteDone: true}
	service := testService(t, testRegistry(t, provider, func(c *Config) { c.MaxDatabasesPerAccount = 3 }), NewMemoryStore())
	ctx := t.Context()
	source, err := service.Create(ctx, CreateRequest{AccountID: "account-a", Name: "orders", Spec: testSpec()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.SetPreviews(ctx, "account-a", source.ID, PreviewsCopy); err != nil {
		t.Fatal(err)
	}
	firstID := uuid.NewSHA1(uuid.NameSpaceOID, []byte("first-attempt")).String()
	secondID := uuid.NewSHA1(uuid.NameSpaceOID, []byte("second-attempt")).String()
	create := func(id string) Database {
		t.Helper()
		target, err := service.CreateMigrationRehearsalDatabase(ctx, "account-a", source.ID, id, 1<<30)
		if err != nil || target.ID != id || target.State != StateReady {
			t.Fatalf("create %s = %+v, %v", id, target, err)
		}
		return target
	}
	first, repeated, second := create(firstID), create(firstID), create(secondID)
	if first.ID != repeated.ID || first.ID == second.ID || provider.provisionCalls != 3 || provider.restoreCalls != 0 {
		t.Fatal("rehearsal did not preserve attempt isolation")
	}
	if first.BackendID != source.BackendID || first.Spec.Region != source.Spec.Region || first.Spec.PostgresMajor != source.Spec.PostgresMajor ||
		first.Spec.RestoreWindowSeconds != 0 || first.ProviderResourceID == source.ProviderResourceID {
		t.Fatalf("unexpected rehearsal target: %+v", first)
	}
	if _, err := service.Get(ctx, "account-a", first.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("rehearsal database accessible as a customer database: %v", err)
	}
	visible, err := service.List(ctx, "account-a")
	if err != nil || len(visible) != 1 || visible[0].ID != source.ID {
		t.Fatalf("unexpected customer databases: %+v, %v", visible, err)
	}
	if _, err := service.DeleteMigrationRehearsalDatabase(ctx, "account-a", source.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("rehearsal cleanup accepted a source database: %v", err)
	}
	if done, err := service.DeleteMigrationRehearsalDatabase(ctx, "account-a", first.ID); err != nil || !done {
		t.Fatalf("cleanup = %t, %v", done, err)
	}
}
