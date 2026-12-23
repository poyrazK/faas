// adr: 581 amendment 2026-12-17 — a restore through a provider that defers
// accounting owes nothing for passes that fail before the provider could
// create or adopt its target.
package managedpostgres

import (
	"context"
	"errors"
	"testing"
	"time"
)

type deferredRestoreProvider struct {
	receiptRestoreProvider
	mutate   bool // reach the create (and commit the obligation) on this pass
	hookRuns int
}

func (p *deferredRestoreProvider) RestoreWithDeferredAccounting(ctx context.Context, r RestoreRequest, expected *CreationAcknowledgement, record CreationRecorder, begin AccountingHook) (ObservedDatabase, error) {
	if !p.mutate {
		// Read-only steps failed, e.g. the point mapping (prod 2026-12-16).
		return ObservedDatabase{}, Reasonf(ErrUnavailable, "historical point: source not ready")
	}
	p.hookRuns++
	if err := begin(ctx); err != nil {
		return ObservedDatabase{}, err
	}
	return p.RestoreWithCreationReceipt(ctx, r, expected, record)
}

func TestDeferredRestoreAccountingOwesNothingBeforeTheCreate(t *testing.T) {
	p := &deferredRestoreProvider{receiptRestoreProvider: receiptRestoreProvider{fakeProvider: fakeProvider{capabilities: testCapabilities(), provisionStatus: ProviderStatusReady}}}
	store := NewMemoryStore()
	s, err := NewService(testRegistry(t, p, nil), store, ServiceOptions{ProvisioningEnabled: func() bool { return true }})
	if err != nil {
		t.Fatal(err)
	}
	source, err := s.Create(t.Context(), CreateRequest{AccountID: "account", Name: "source", Spec: testSpec()})
	if err != nil {
		t.Fatal(err)
	}
	point := source.CreatedAt.UTC().Truncate(time.Microsecond).Add(time.Microsecond)
	time.Sleep(2 * time.Millisecond)
	if _, err := s.Restore(t.Context(), RestoreDatabaseRequest{AccountID: source.AccountID, SourceDatabaseID: source.ID, Name: "target", PointInTime: point}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("restore: %v", err)
	}
	target, err := store.FindByName(t.Context(), source.AccountID, "target")
	if err != nil {
		t.Fatal(err)
	}
	if target.AccountingRequired || target.ProviderResourceID != "" || p.hookRuns != 0 || p.creates != 0 {
		t.Fatalf("a pass that never reached the create committed an obligation: %+v hook=%d creates=%d", target, p.hookRuns, p.creates)
	}
	// It is not an accounting obligation, so admission has no unresolved
	// identity to wait for (the source alone is in the snapshot).
	snapshot, err := store.UsageSnapshot(t.Context(), source.AccountID, monthStart(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	for _, progress := range snapshot.Databases {
		if progress.Unresolved {
			t.Fatalf("the failed restore left an unresolved obligation: %+v", snapshot)
		}
	}
	// Deleting it needs no provider call (ADR-581: a reservation that never
	// began provider I/O retires without one).
	s.provisioningEnabled = func() bool { return false }
	deleted, err := s.Delete(t.Context(), source.AccountID, target.ID)
	if err != nil || deleted.State != StateDeleted || p.deleteCalls != 0 || p.ownedDeletes != 0 {
		t.Fatalf("delete: %+v %v generic=%d owned=%d", deleted, err, p.deleteCalls, p.ownedDeletes)
	}

	// A pass that reaches the create commits the obligation first, exactly as
	// before: the receipt journal and owned cleanup keep working.
	p.mutate = true
	point = time.Now().UTC().Truncate(time.Microsecond).Add(-time.Millisecond)
	if _, err := s.Restore(t.Context(), RestoreDatabaseRequest{AccountID: source.AccountID, SourceDatabaseID: source.ID, Name: "target-2", PointInTime: point}); !errors.Is(err, ErrConflict) {
		t.Fatalf("second restore: %v", err)
	}
	second, err := store.FindByName(t.Context(), source.AccountID, "target-2")
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := store.GetCreationReceipt(t.Context(), "restore", second.BackendID, second.ID)
	if err != nil || !second.AccountingRequired || p.hookRuns != 1 || receipt.Acknowledgement.ProviderResourceID != "created-target" {
		t.Fatalf("created target not accountable: %+v receipt=%+v err=%v hook=%d", second, receipt, err, p.hookRuns)
	}
}
