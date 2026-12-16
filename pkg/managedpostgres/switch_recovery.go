package managedpostgres

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Switch ID is also the reservation ID. Only activation and release are
// mutable. The resource IDs never leave the catalog through the API.
type switchRecovery struct {
	ID, Subject, SourceID, ProviderID, ResourceID, TargetID, TargetResourceID string
	Point                                                                     time.Time
	Hash, Mode                                                                string
	Grace                                                                     int64
	Activated, Released                                                       time.Time
}

type switchRecoveryStore interface {
	recoverySlotHeld(context.Context, string) (bool, error)
	checkRecoveryTarget(context.Context, string) error
	reserveRecovery(context.Context, pgx.Tx, switchRecovery, Database, Database, int) error
	switchRecovery(context.Context, string) (switchRecovery, error)
	releaseRecovery(context.Context, string, time.Time) error
}

func (r switchRecovery) pending() bool { return r.Activated.IsZero() && r.Released.IsZero() }

func (r switchRecovery) sourceMatches(d Database) bool {
	return d.ID == r.SourceID && d.State == StateReady && d.ProviderResourceID == r.ProviderID &&
		databaseDataResource(d) == r.ResourceID && d.Preview.IsZero()
}

func (r switchRecovery) targetMatches(d Database) bool {
	return d.ID == r.TargetID && d.RestoreSourceDatabaseID == r.SourceID &&
		d.RestoreSourceResourceID == r.ResourceID && d.RestorePointInTime.Equal(r.Point) &&
		d.RestoreSlotUntil.IsZero() && d.ExpiresAt.IsZero() && !d.IsMaskedBranch() && !d.RestoreFromRecovery &&
		(r.Mode != "reuse" || d.State == StateReady && databaseDataResource(d) == r.TargetResourceID)
}

func (r switchRecovery) capacity(used int64, limit int, held bool) error {
	if limit < 1 || used < 0 || used > int64(limit) || used == int64(limit) && (held || r.Mode != "replacement") {
		return ErrQuotaExceeded
	}
	if (used == int64(limit)) != (r.Mode == "replacement") {
		return ErrConflict
	}
	return nil
}

// CheckSwitchCapacity is advisory. Admission repeats the count under the
// same owner lock as normal creates. Nothing is held by a read-only check.
func (s *Service) CheckSwitchCapacity(ctx context.Context, p *SwitchRestorePlan, grace time.Duration) error {
	store, ok := s.store.(switchRecoveryStore)
	if !ok {
		return ErrUnsupported
	}
	if p.ReusedDatabaseID != "" {
		return nil
	}
	used, limit, err := s.DatabaseRoom(ctx, p.Source.AccountID)
	if err != nil {
		return err
	}
	p.Used, p.Limit, p.CapacityMode, p.GraceSeconds = used, limit, "plan", 0
	if limit != p.plan.reservationLimit {
		return ErrConflict
	}
	if used < int64(limit) {
		return nil
	}
	if used > int64(limit) || grace < time.Second || grace > 30*24*time.Hour || !p.Source.RestoreSlotUntil.IsZero() || !p.Source.ExpiresAt.IsZero() {
		return ErrQuotaExceeded
	}
	held, err := store.recoverySlotHeld(ctx, PolicySubject(ctx, p.Source.AccountID))
	if err != nil {
		return err
	}
	if held {
		return ErrQuotaExceeded
	}
	p.CapacityMode, p.GraceSeconds = "replacement", int64(grace/time.Second)
	return nil
}

// ReserveSwitch persists the reviewed intent, including a specific target ID,
// and reserves the database row atomically. Provider work runs after commit.
func (s *Service) ReserveSwitch(ctx context.Context, switches state.DatabaseSwitchStore, sw state.DatabaseSwitch, p SwitchRestorePlan, hash, reviewHash string) (state.DatabaseSwitch, error) {
	store, ok := s.store.(switchRecoveryStore)
	writer, canReserve := switches.(state.ReservedDatabaseSwitchStore)
	if !ok || !canReserve {
		return state.DatabaseSwitch{}, ErrUnsupported
	}
	source, request := p.plan.source, p.plan.request
	if !api.ValidRollbackPlanHash(hash) || !api.ValidRollbackPlanHash(reviewHash) || source.ID != sw.SourceDatabaseID || source.AccountID != sw.AccountID || request.Name != sw.TargetName ||
		!request.PointInTime.Equal(sw.RestorePoint) || !request.WithinLimit || !inOwnershipScope(ctx, source, sw.AccountID) || source.State != StateReady ||
		source.ProviderResourceID == "" || sw.TargetDatabaseID != "" || sw.ID != "" {
		return state.DatabaseSwitch{}, ErrInvalid
	}
	sw.ID = uuid.NewString()
	r := switchRecovery{ID: sw.ID, Subject: PolicySubject(ctx, sw.AccountID), SourceID: source.ID, ProviderID: source.ProviderResourceID,
		ResourceID: databaseDataResource(source), Point: sw.RestorePoint, Hash: hash, Mode: p.CapacityMode, Grace: p.GraceSeconds}
	target := p.plan.target
	if existing := p.plan.existing; existing != nil {
		if p.CapacityMode != "reuse" || p.ReusedDatabaseID != existing.ID {
			return state.DatabaseSwitch{}, ErrConflict
		}
		r.TargetResourceID = databaseDataResource(*existing)
		target = *existing
	} else {
		if p.CapacityMode != "plan" && p.CapacityMode != "replacement" || p.Limit != p.plan.reservationLimit || p.Limit <= 0 || (p.CapacityMode == "replacement") != (p.GraceSeconds > 0) {
			return state.DatabaseSwitch{}, ErrInvalid
		}
		now := s.now().UTC()
		target = Database{ID: s.newID(), AccountID: sw.AccountID, OrgID: source.OrgID, Name: sw.TargetName, Spec: target.Spec,
			BackendID: target.BackendID, BackendFingerprint: target.BackendFingerprint, RestoreSourceDatabaseID: source.ID,
			RestoreSourceResourceID: r.ResourceID, RestorePointInTime: r.Point, State: StateProvisioning, DesiredGeneration: 1, CreatedAt: now, UpdatedAt: now, RetryAt: now}
		if err := validateReservation(target, p.Limit); err != nil {
			return state.DatabaseSwitch{}, err
		}
	}
	sw.TargetDatabaseID, r.TargetID = target.ID, target.ID
	return writer.CreateReservedDatabaseSwitch(ctx, sw, reviewHash, func(tx pgx.Tx) error {
		return store.reserveRecovery(ctx, tx, r, source, target, p.Limit)
	})
}

// CheckSwitchRecovery also handles legacy switches already in flight when
// reservations were introduced. A reserved rollback never resolves by name.
func (s *Service) CheckSwitchRecovery(ctx context.Context, sw state.DatabaseSwitch) error {
	store, ok := s.store.(switchRecoveryStore)
	if !ok {
		return nil
	}
	r, err := store.switchRecovery(ctx, sw.ID)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if !r.pending() || r.TargetID != sw.TargetDatabaseID || r.SourceID != sw.SourceDatabaseID || !r.Point.Equal(sw.RestorePoint) || r.Subject != PolicySubject(ctx, sw.AccountID) {
		return ErrConflict
	}
	src, err := s.Get(ctx, sw.AccountID, r.SourceID)
	if err != nil {
		return err
	}
	target, err := s.Get(ctx, sw.AccountID, r.TargetID)
	if err != nil {
		return err
	}
	if !r.sourceMatches(src) || !r.targetMatches(target) || target.Name != sw.TargetName || target.OrgID != src.OrgID {
		return ErrConflict
	}
	if sw.Phase == state.DatabaseSwitchRestoring && target.State == StateProvisioning && r.Mode != "reuse" {
		_, err = s.Reconcile(ctx, sw.AccountID, target.ID)
		// Another reconciler may already own this reservation.
		if errors.Is(err, ErrConflict) {
			return nil
		}
		return err
	}
	return nil
}

// ReleaseSwitchRecovery runs only after pre-activation compensation. Never
// remove an adopted copy. The normal delete claim also refuses bound or
// cutover-pinned databases and resumes interrupted provider cleanup.
func (s *Service) ReleaseSwitchRecovery(ctx context.Context, sw state.DatabaseSwitch) error {
	store, ok := s.store.(switchRecoveryStore)
	if !ok {
		return nil
	}
	r, err := store.switchRecovery(ctx, sw.ID)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if !r.Released.IsZero() {
		return nil
	}
	if sw.Phase != state.DatabaseSwitchAborting || !r.pending() || r.TargetID != sw.TargetDatabaseID || r.SourceID != sw.SourceDatabaseID ||
		r.TargetID == r.SourceID || r.Subject != PolicySubject(ctx, sw.AccountID) {
		return ErrConflict
	}
	if r.Mode != "reuse" {
		d, err := s.store.Get(ctx, sw.AccountID, r.TargetID)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		if err == nil && d.State != StateDeleted && d.State != StateDeleting {
			if !r.targetMatches(d) || d.Name != sw.TargetName || !inOwnershipScope(ctx, d, sw.AccountID) {
				return ErrConflict
			}
			if _, err = s.delete(ctx, d); err != nil {
				return err
			}
		}
	}
	return store.releaseRecovery(ctx, r.ID, s.now())
}
