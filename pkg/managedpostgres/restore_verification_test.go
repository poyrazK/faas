// adr: 1259
package managedpostgres

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/managedpostgres/pgerrors"
)

// verifyingRestoreProvider resolves a restore's lineage like Neon: the first
// inspections cannot prove it, a later one verifies it, and every inspection
// after that must receive the recorded verification instead of remapping.
type verifyingRestoreProvider struct {
	fakeProvider
	unproven      int
	foreign       bool
	inspections   int
	confirmations int
	// proofPending makes a proving inspection report pending whatever the
	// target's state, as Neon's adapter does.
	proofPending bool
	// confirmOther makes a confirmation report a different record.
	confirmOther bool
}

func (p *verifyingRestoreProvider) InspectRestore(ctx context.Context, id string, request RestoreRequest) (ObservedDatabase, error) {
	p.inspections++
	observed, err := p.fakeProvider.Inspect(ctx, id)
	if err != nil {
		return ObservedDatabase{}, err
	}
	if request.Verification != nil {
		if request.Verification.Evidence != "branch|parent|0/2" || request.Verification.Validate(id, request) != nil {
			return ObservedDatabase{}, ErrConflict
		}
		p.confirmations++
		verification := *request.Verification
		if p.confirmOther {
			verification.Evidence = "branch|parent|0/3"
		}
		observed.RestoreVerification = &verification
		return observed, nil
	}
	if p.unproven > 0 {
		p.unproven--
		return ObservedDatabase{}, Reasonf(ErrLineageUnproven, "restore branch parent LSN 0/2 does not match the requested point's LSN 0/3")
	}
	point := request.PointInTime
	if p.foreign {
		point = point.Add(-time.Second)
	}
	observed.RestoreVerification = &RestoreVerification{ProviderResourceID: id, SourceResourceID: request.SourceResourceID, PointInTime: point, Evidence: "branch|parent|0/2"}
	if p.proofPending {
		observed.Status = ProviderStatusPending
	}
	return observed, nil
}

func TestRestoreVerificationIsRecordedOnceThenConfirmed(t *testing.T) {
	for _, foreign := range []bool{false, true} {
		t.Run(map[bool]string{false: "recorded", true: "foreign_record"}[foreign], func(t *testing.T) {
			p := &verifyingRestoreProvider{fakeProvider: fakeProvider{capabilities: testCapabilities(), provisionStatus: ProviderStatusReady, inspectStatus: ProviderStatusPending}, unproven: 1, foreign: foreign}
			store := NewMemoryStore()
			s := testService(t, testRegistry(t, p, nil), store)
			source, err := s.Create(t.Context(), CreateRequest{AccountID: "account", Name: "source", Spec: testSpec()})
			if err != nil {
				t.Fatal(err)
			}
			p.provisionStatus = ProviderStatusPending
			target, err := s.Restore(t.Context(), RestoreDatabaseRequest{AccountID: "account", SourceDatabaseID: source.ID, Name: "target", PointInTime: source.CreatedAt})
			if err != nil || target.State != StateProvisioning || target.ProviderResourceID == "" {
				t.Fatalf("restore: %+v %v", target, err)
			}
			reconcile := func() (Database, error) {
				t.Helper()
				held, _ := store.Get(t.Context(), target.AccountID, target.ID)
				now := held.RetryAt.Add(time.Second)
				s.now = func() time.Time { return now }
				return s.Reconcile(t.Context(), target.AccountID, target.ID)
			}

			// A mismatch before any record is "not proven yet": its own code
			// and a poll-interval retry, not a conflict with backoff.
			_, err = reconcile()
			held, _ := store.Get(t.Context(), target.AccountID, target.ID)
			if !errors.Is(err, ErrUnavailable) || errors.Is(err, ErrConflict) || held.LastErrorCode != "restore_lineage_unavailable" || !held.RetryAt.Equal(s.now().Add(time.Second)) {
				t.Fatalf("unproven lineage: %v code=%q retry=%s now=%s", err, held.LastErrorCode, held.RetryAt, s.now())
			}
			if LoggableReason(err) == "" {
				t.Fatal("unproven lineage lost its reason")
			}

			_, err = reconcile()
			recorded, getErr := store.GetRestoreVerification(t.Context(), target.AccountID, target.ID)
			if foreign {
				if !errors.Is(err, ErrConflict) || !errors.Is(getErr, ErrNotFound) {
					t.Fatalf("foreign verification: %v, record %+v %v", err, recorded, getErr)
				}
				return
			}
			if err != nil || getErr != nil || recorded.Evidence != "branch|parent|0/2" || recorded.ProviderResourceID != target.ProviderResourceID {
				t.Fatalf("verification not recorded: %v, %+v %v", err, recorded, getErr)
			}
			// The recording pass confirmed its new record once, under its
			// lease; the target was still pending, so it stays pending.
			if held, _ := store.Get(t.Context(), target.AccountID, target.ID); held.State != StateProvisioning || p.confirmations != 1 || p.inspections != 3 {
				t.Fatalf("after recording: state=%s confirmations=%d inspections=%d", held.State, p.confirmations, p.inspections)
			}

			p.inspectStatus = ProviderStatusReady
			result, err := reconcile()
			if err != nil || result.State != StateReady || p.confirmations != 2 || p.inspections != 4 {
				t.Fatalf("confirmed restore: %+v %v confirmations=%d inspections=%d", result, err, p.confirmations, p.inspections)
			}
		})
	}
}

func TestMemoryRestoreVerificationIsAppendOnceUnderTheLease(t *testing.T) {
	store := NewMemoryStore()
	point := time.Date(2026, 10, 14, 12, 15, 0, 0, time.UTC)
	database := Database{ID: "target", AccountID: "account", BackendID: "primary", State: StateProvisioning, LeaseToken: "worker",
		DesiredGeneration: 1, ProviderResourceID: "project/br-target", RestoreSourceResourceID: "project/br-source", RestorePointInTime: point}
	store.databases[database.ID] = database
	v := RestoreVerification{ProviderResourceID: "project/br-target", SourceResourceID: "project/br-source", PointInTime: point, Evidence: "neon-branch-v1|project|br-target"}
	if err := store.RecordRestoreVerification(t.Context(), database, v); err != nil {
		t.Fatal(err)
	}
	if err := store.RecordRestoreVerification(t.Context(), database, v); err != nil {
		t.Fatalf("replay: %v", err)
	}
	for _, fault := range []string{"evidence", "point", "target", "lease", "state"} {
		t.Run(fault, func(t *testing.T) {
			changed, holder := v, database
			switch fault {
			case "evidence":
				changed.Evidence = "neon-branch-v1|project|br-other"
			case "point":
				changed.PointInTime = point.Add(time.Second)
			case "target":
				changed.ProviderResourceID = "project/br-other"
			case "lease":
				holder.LeaseToken = "stale-worker"
			case "state":
				store.mu.Lock()
				ready := store.databases[database.ID]
				ready.State = StateReady
				store.databases[database.ID] = ready
				store.mu.Unlock()
				defer func() {
					store.mu.Lock()
					store.databases[database.ID] = database
					store.mu.Unlock()
				}()
			}
			if err := store.RecordRestoreVerification(t.Context(), holder, changed); err == nil {
				t.Fatal("changed verification accepted")
			}
			got, err := store.GetRestoreVerification(t.Context(), database.AccountID, database.ID)
			if err != nil || !sameRestoreVerification(got, v) {
				t.Fatalf("verification replaced: %+v %v", got, err)
			}
		})
	}
	if _, err := store.GetRestoreVerification(t.Context(), "other-account", database.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-account read: %v", err)
	}
}

func TestLineageRetryPollsBeforeBackingOff(t *testing.T) {
	for _, tc := range []struct {
		attempt int32
		want    time.Duration
	}{{1, 15 * time.Second}, {20, 15 * time.Second}, {21, 30 * time.Second}, {22, time.Minute}, {60, 15 * time.Minute}} {
		if got := lineageRetryDelay(15*time.Second, tc.attempt); got != tc.want {
			t.Errorf("attempt %d: delay %s, want %s", tc.attempt, got, tc.want)
		}
	}
}

// Prod 2026-12-01: a branch copy proven when its target had already settled
// still waited a quick poll and a second claim before it was ready. The pass
// that records a new verification now confirms it at once.
func TestRestoreProvenOnASettledTargetIsReadyInTheSamePass(t *testing.T) {
	p := &verifyingRestoreProvider{fakeProvider: fakeProvider{capabilities: testCapabilities(), provisionStatus: ProviderStatusReady, inspectStatus: ProviderStatusReady}, proofPending: true}
	store := NewMemoryStore()
	s := testService(t, testRegistry(t, p, nil), store)
	source, err := s.Create(t.Context(), CreateRequest{AccountID: "account", Name: "source", Spec: testSpec()})
	if err != nil {
		t.Fatal(err)
	}
	p.provisionStatus = ProviderStatusPending
	target, err := s.Restore(t.Context(), RestoreDatabaseRequest{AccountID: "account", SourceDatabaseID: source.ID, Name: "target", PointInTime: source.CreatedAt})
	if err != nil || target.State != StateProvisioning || target.ProviderResourceID == "" {
		t.Fatalf("restore: %+v %v", target, err)
	}
	held, _ := store.Get(t.Context(), target.AccountID, target.ID)
	now := held.RetryAt.Add(time.Second)
	s.now = func() time.Time { return now }
	result, err := s.Reconcile(t.Context(), target.AccountID, target.ID)
	if err != nil || result.State != StateReady || p.inspections != 2 || p.confirmations != 1 {
		t.Fatalf("proving pass: %+v %v inspections=%d confirmations=%d", result, err, p.inspections, p.confirmations)
	}
	if recorded, err := store.GetRestoreVerification(t.Context(), target.AccountID, target.ID); err != nil || recorded.Evidence != "branch|parent|0/2" {
		t.Fatalf("verification not recorded before readiness: %+v %v", recorded, err)
	}
}

// A confirmation in the proving pass that reports a record other than the
// one just stored is not a confirmation: the copy stays pending, and the next
// pass's recordRestoreVerification raises the conflict, as before.
func TestRestoreConfirmedAsADifferentRecordStaysPendingInTheProvingPass(t *testing.T) {
	p := &verifyingRestoreProvider{fakeProvider: fakeProvider{capabilities: testCapabilities(), provisionStatus: ProviderStatusReady, inspectStatus: ProviderStatusReady}, proofPending: true, confirmOther: true}
	store := NewMemoryStore()
	s := testService(t, testRegistry(t, p, nil), store)
	source, err := s.Create(t.Context(), CreateRequest{AccountID: "account", Name: "source", Spec: testSpec()})
	if err != nil {
		t.Fatal(err)
	}
	p.provisionStatus = ProviderStatusPending
	target, err := s.Restore(t.Context(), RestoreDatabaseRequest{AccountID: "account", SourceDatabaseID: source.ID, Name: "target", PointInTime: source.CreatedAt})
	if err != nil || target.State != StateProvisioning || target.ProviderResourceID == "" {
		t.Fatalf("restore: %+v %v", target, err)
	}
	held, _ := store.Get(t.Context(), target.AccountID, target.ID)
	now := held.RetryAt.Add(time.Second)
	s.now = func() time.Time { return now }
	result, err := s.Reconcile(t.Context(), target.AccountID, target.ID)
	if err != nil || result.State != StateProvisioning || p.confirmations != 1 {
		t.Fatalf("proving pass: %+v %v confirmations=%d", result, err, p.confirmations)
	}
}

// Prod hunt r179: a copy whose inherited login cannot be disabled showed
// "provisioning" for ever. It now stops with a code of its own.
func TestRestoreStopsWhenAnInheritedLoginIsLocked(t *testing.T) {
	p := &fakeProvider{capabilities: testCapabilities(), provisionStatus: ProviderStatusReady}
	store := NewMemoryStore()
	s := testService(t, testRegistry(t, p, nil), store)
	source, err := s.Create(t.Context(), CreateRequest{AccountID: "account", Name: "source", Spec: testSpec()})
	if err != nil {
		t.Fatal(err)
	}
	p.provisionErr = pgerrors.ErrInheritedLoginLocked
	if _, err := s.Restore(t.Context(), RestoreDatabaseRequest{AccountID: "account", SourceDatabaseID: source.ID, Name: "target", PointInTime: source.CreatedAt}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("restore = %v", err)
	}
	for attempt := 1; attempt <= inheritedLoginLockedAttempts; attempt++ {
		held, err := store.FindByName(t.Context(), "account", "target")
		if err != nil || held.LastErrorCode != inheritedLoginLockedCode {
			t.Fatalf("attempt %d: %+v %v", attempt, held, err)
		}
		if want := attempt == inheritedLoginLockedAttempts; (held.State == StateFailed) != want {
			t.Fatalf("after attempt %d state = %s", attempt, held.State)
		}
		now := held.RetryAt.Add(time.Second)
		s.now = func() time.Time { return now }
		if attempt < inheritedLoginLockedAttempts {
			_, _ = s.Reconcile(t.Context(), held.AccountID, held.ID)
		}
	}
}
