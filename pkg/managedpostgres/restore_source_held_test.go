// adr: 1259 amendment 2026-12-17
package managedpostgres

import (
	"errors"
	"testing"
)

// A restore whose source compute is held can never wake an archived source
// branch, so the target fails at once with a named code instead of retrying
// until a clone or branch deadline.
func TestRestoreFailsAtOnceWhenItsSourceIsHeld(t *testing.T) {
	p := &fakeProvider{capabilities: testCapabilities(), provisionStatus: ProviderStatusReady, inspectStatus: ProviderStatusReady}
	store := NewMemoryStore()
	s := testService(t, testRegistry(t, p, nil), store)
	source, err := s.Create(t.Context(), CreateRequest{AccountID: "account", Name: "source", Spec: testSpec()})
	if err != nil {
		t.Fatal(err)
	}
	p.provisionErr = Reasonf(ErrRestoreSourceHeld, "historical point: source branch archived and its compute is disabled; it cannot be woken")
	if _, err := s.Restore(t.Context(), RestoreDatabaseRequest{AccountID: "account", SourceDatabaseID: source.ID, Name: "target", PointInTime: source.CreatedAt}); !errors.Is(err, ErrConflict) {
		t.Fatalf("restore from a held source = %v; want a conflict", err)
	}
	databases, err := store.ListCustomerDatabases(t.Context(), "account")
	if err != nil {
		t.Fatal(err)
	}
	for _, database := range databases {
		if database.Name != "target" {
			continue
		}
		if database.State != StateFailed || database.LastErrorCode != "restore_source_held" {
			t.Fatalf("target = %s/%q; want failed/restore_source_held", database.State, database.LastErrorCode)
		}
		return
	}
	t.Fatal("no restore target recorded")
}
