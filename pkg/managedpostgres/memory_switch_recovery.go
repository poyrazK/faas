package managedpostgres

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/db"
)

func (s *MemoryStore) recoverySlotHeld(_ context.Context, subject string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.slotHeldLocked(subject), nil
}

func (s *MemoryStore) slotHeldLocked(subject string) bool {
	for _, d := range s.databases {
		if s.billingSubject(d) == subject && d.State != StateDeleted && !d.RestoreSlotUntil.IsZero() {
			return true
		}
	}
	return false
}

func (s *MemoryStore) checkRecoveryTarget(_ context.Context, target string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.reservedForOtherSwitch(target, "") {
		return ErrConflict
	}
	return nil
}

func (s *MemoryStore) reservedForOtherSwitch(targetID, switchID string) bool {
	for _, r := range s.switchRecoveries {
		if r.pending() && r.TargetID == targetID && r.ID != switchID {
			return true
		}
	}
	return false
}

func (s *MemoryStore) reserveRecovery(ctx context.Context, tx pgx.Tx, r switchRecovery, source, target Database, limit int) error {
	if tx != nil {
		return ErrUnsupported
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	unlock, err := db.LockMemoryIntent(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	current := s.databases[source.ID]
	if !r.sourceMatches(current) || current.AccountID != source.AccountID || current.OrgID != source.OrgID || s.billingSubject(current) != r.Subject ||
		s.databaseCutoverPinned(source.ID) || s.databaseCutoverPinned(target.ID) || s.reservedForOtherSwitch(target.ID, r.ID) {
		return ErrConflict
	}
	key := databaseNameKey(target)
	if _, ok := s.switchRecoveries[r.ID]; ok {
		return ErrConflict
	}
	if r.Mode == "reuse" {
		if d := s.databases[target.ID]; !r.targetMatches(d) || s.names[key] != target.ID || d.AccountID != source.AccountID || d.OrgID != source.OrgID {
			return ErrConflict
		}
		for _, b := range s.bindings {
			if b.DatabaseID == target.ID && b.State != BindingStateDeleted {
				return ErrConflict
			}
		}
	} else {
		if _, exists := s.databases[target.ID]; exists || s.names[key] != "" {
			return ErrConflict
		}
		var used int64
		for _, d := range s.databases {
			if s.sameQuotaOwner(ctx, d, target) && d.countsTowardDatabaseLimit() {
				used++
			}
		}
		if err := r.capacity(used, limit, s.slotHeldLocked(r.Subject)); err != nil {
			return err
		}
		s.insertReservationLocked(ctx, target)
	}
	if s.switchRecoveries == nil {
		s.switchRecoveries = make(map[string]switchRecovery)
	}
	s.switchRecoveries[r.ID] = r
	return nil
}

func (s *MemoryStore) switchRecovery(_ context.Context, id string) (switchRecovery, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.switchRecoveries[id]
	if !ok {
		return r, ErrNotFound
	}
	return r, nil
}

func (s *MemoryStore) releaseRecovery(_ context.Context, id string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.switchRecoveries[id]
	if !ok || !r.Activated.IsZero() {
		return ErrConflict
	}
	r.Released = now
	s.switchRecoveries[id] = r
	return nil
}
