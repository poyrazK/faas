package managedpostgres

import (
	"context"
	"errors"
	"testing"
	"time"
)

type switchHistoryProvider struct {
	fakeProvider
	history HistoryRetentionObservation
	err     error
}

func (p *switchHistoryProvider) ObserveHistoryRetention(ctx context.Context, _ string) (HistoryRetentionObservation, error) {
	if _, ok := ctx.Deadline(); !ok {
		panic("unbounded restore observation")
	}
	return p.history, p.err
}

func (*switchHistoryProvider) SetHistoryRetention(context.Context, string, int64) error {
	panic("preview must never update retention")
}

func TestSwitchRestorePreflightMatchesExecution(t *testing.T) {
	start := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	now := start.Add(72 * time.Hour)
	for _, tc := range []struct {
		name    string
		point   time.Time
		window  int64
		oldest  time.Time
		status  string
		blocked bool
	}{
		{"oldest inclusive", start, weekSeconds, start, "available", false},
		{"shorter history", start, weekSeconds, start.Add(time.Second), "limited", true},
		{"limited inside", now.Add(-time.Hour), historyLimitedSeconds, start, "limited", false},
		{"limited outside", start, historyLimitedSeconds, start, "limited", true},
		{"policy only outside", start, historyLimitedSeconds, time.Time{}, "unknown", true},
		{"policy only inside", start, weekSeconds, time.Time{}, "unknown", false},
		{"disabled", start, 0, start, "unavailable", true},
		{"before creation", start.Add(-time.Second), weekSeconds, start, "available", true},
		{"before creation without observation", start.Add(-time.Second), -1, time.Time{}, "", true},
		{"outside configuration", now.Add(-8 * 24 * time.Hour), weekSeconds, start, "", true},
		{"future", now, weekSeconds, start, "", true},
		{"observation failed", start, -1, start, "unknown", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &switchHistoryProvider{fakeProvider: fakeProvider{capabilities: testCapabilities(), provisionStatus: ProviderStatusReady},
				history: HistoryRetentionObservation{Scope: "private-provider", Seconds: tc.window, OldestRecoverableAt: tc.oldest}}
			if tc.window < 0 {
				p.err = errors.New("private failure")
			}
			s := testService(t, testRegistry(t, p, nil), NewMemoryStore())
			s.now = func() time.Time { return start }
			spec := testSpec()
			spec.RestoreWindowSeconds = weekSeconds
			source, err := s.Create(t.Context(), CreateRequest{AccountID: "account-a", Name: "orders", Spec: spec})
			if err != nil {
				t.Fatal(err)
			}
			s.now = func() time.Time { return now }
			preview, err := s.PreviewSwitchRestore(t.Context(), source.AccountID, source.ID, "copy", tc.point)
			if errors.Is(err, ErrInvalid) != tc.blocked || !tc.blocked && err != nil {
				t.Fatalf("preview: %+v, %v", preview, err)
			}
			if tc.status != "" && (preview.Readiness == nil || preview.Readiness.Status != tc.status) {
				t.Fatalf("readiness = %+v, want %s", preview.Readiness, tc.status)
			}
			if _, err := s.FindByName(t.Context(), source.AccountID, "copy"); !errors.Is(err, ErrNotFound) || p.restoreCalls != 0 {
				t.Fatalf("preview touched the target: %v, %d calls", err, p.restoreCalls)
			}
			_, created, err := s.RestoreWithResult(t.Context(), RestoreDatabaseRequest{
				AccountID: source.AccountID, SourceDatabaseID: source.ID, Name: "copy", WithinLimit: true, PointInTime: tc.point,
			})
			if created == tc.blocked || (err != nil) != tc.blocked || tc.blocked && p.restoreCalls != 0 {
				t.Fatalf("execution: created=%t calls=%d err=%v", created, p.restoreCalls, err)
			}
		})
	}
}

func TestSwitchRestorePreviewAdoption(t *testing.T) {
	f := newSlotFixture(t)
	source, copy := f.sourceAndCopy(t)
	preview := func(point time.Time) (SwitchRestorePlan, error) {
		return f.service.PreviewSwitchRestore(t.Context(), source.AccountID, source.ID, copy.Name, point)
	}
	if _, err := preview(copy.RestorePointInTime); !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("temporary target was eligible: %v", err)
	}
	*f.limit = 2
	if _, err := f.sweeper.Sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	*f.clock = f.clock.Add(10 * 24 * time.Hour)
	if _, err := preview(copy.RestorePointInTime.Add(-time.Second)); !errors.Is(err, ErrConflict) {
		t.Fatalf("name collision accepted: %v", err)
	}
	plan, err := preview(copy.RestorePointInTime)
	if err != nil || plan.ReusedDatabaseID != copy.ID || plan.Readiness != nil {
		t.Fatalf("permanent copy needs no new restore: %+v, %v", plan, err)
	}
	// A database ID can survive a change of the underlying data resource.
	f.store.mu.Lock()
	current := f.store.databases[source.ID]
	current.ProviderResourceID = "replacement"
	current.DataResourceID = ""
	f.store.databases[source.ID] = current
	f.store.mu.Unlock()
	if _, err := preview(copy.RestorePointInTime); !errors.Is(err, ErrConflict) {
		t.Fatalf("copy of a different source resource accepted: %v", err)
	}
}

func TestSwitchRestoreRequiresReadySourceForNewCopy(t *testing.T) {
	f := newSlotFixture(t)
	source, _ := f.sourceAndCopy(t)
	f.store.mu.Lock()
	source.State = StateUpdating
	f.store.databases[source.ID] = source
	f.store.mu.Unlock()
	plan, err := f.service.PreviewSwitchRestore(t.Context(), source.AccountID, source.ID, "another-copy", source.CreatedAt)
	if !errors.Is(err, ErrConflict) || plan.Source.ID != source.ID || plan.Source.State != StateUpdating || plan.Readiness != nil {
		t.Fatalf("unready source: %+v, %v", plan, err)
	}
	if _, err := f.service.FindByName(t.Context(), source.AccountID, "another-copy"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unexpected target lookup: %v", err)
	}
}
