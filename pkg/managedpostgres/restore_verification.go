package managedpostgres

import (
	"context"
	"errors"
	"log/slog"
)

// restoreVerification returns the target's recorded verification, if the
// store keeps them and one exists (ADR-1259).
func (s *Service) restoreVerification(ctx context.Context, database Database) (*RestoreVerification, error) {
	store, ok := s.store.(RestoreVerificationStore)
	if !ok || database.RestoreSourceResourceID == "" || database.ProviderResourceID == "" {
		return nil, nil
	}
	recorded, err := store.GetRestoreVerification(ctx, database.AccountID, database.ID)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &recorded, nil
}

// recordRestoreVerification persists the first independent verification of a
// restore target before readiness can be published, so later observations
// confirm it instead of remapping the requested time (ADR-1259). Replaying
// the same record is a no-op; a different one is a conflict.
func (s *Service) recordRestoreVerification(ctx context.Context, database Database, observed ObservedDatabase) error {
	store, ok := s.store.(RestoreVerificationStore)
	if !ok || observed.RestoreVerification == nil || database.RestoreSourceResourceID == "" {
		return nil
	}
	verification := *observed.RestoreVerification
	if err := verification.Validate(database.ProviderResourceID, RestoreRequest{SourceResourceID: database.RestoreSourceResourceID, PointInTime: database.RestorePointInTime}); err != nil {
		return Reasonf(err, "observed restore verification does not describe this restore")
	}
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultStoreTimeout)
	defer cancel()
	return store.RecordRestoreVerification(writeCtx, database, verification)
}

// confirmNewRestoreVerification runs, under the same lease, the inspection the
// next pass would make once a pass has recorded a new verification of a
// still-pending restore: the provider confirms the record (ADR-1259 decision
// 3) and reports the target's readiness. A restore proven when its target
// was already settled becomes ready in the pass that proved it instead of
// after a quick-poll wait and another claim (prod 2026-12-01: ~0.8 s of a
// branch copy). Anything but a confirmed ready observation of the same
// target keeps the pending one, and the next pass proceeds as before.
//
// It confirms the stored record, as the next pass would, and accepts only a
// confirmation that reports that same record: a different one is the
// conflict recordRestoreVerification would raise on the next pass. Masked
// branches carry no restore source resource, so they never come here and
// their copy validation keeps the pass's whole provider deadline.
func (s *Service) confirmNewRestoreVerification(ctx context.Context, backend Backend, database Database, observed ObservedDatabase) ObservedDatabase {
	inspector, ok := backend.Provider.(RestoreInspector)
	if !ok || observed.Status != ProviderStatusPending || observed.RestoreVerification == nil ||
		database.RestoreSourceResourceID == "" || database.ProviderResourceID == "" {
		return observed
	}
	recorded, err := s.restoreVerification(ctx, database)
	if err != nil || recorded == nil {
		return observed
	}
	confirmed, err := inspector.InspectRestore(ctx, database.ProviderResourceID, RestoreRequest{
		ResourceID: database.ID, SourceResourceID: database.RestoreSourceResourceID,
		Spec: database.Spec, PointInTime: database.RestorePointInTime, IdempotencyKey: "restore-" + database.ID,
		Verification: recorded,
	})
	if err != nil {
		level := slog.LevelDebug
		if errors.Is(err, ErrConflict) {
			level = slog.LevelWarn
		}
		slog.Log(ctx, level, "managed postgres restore not confirmed in its proving pass", "database_id", database.ID, "error", err)
		return observed
	}
	if confirmed.Status != ProviderStatusReady || confirmed.ProviderResourceID != database.ProviderResourceID ||
		confirmed.RestoreVerification == nil || !sameRestoreVerification(*confirmed.RestoreVerification, *recorded) {
		return observed
	}
	confirmed.Spec = SpecForObservation(database.Spec, confirmed.Spec)
	if validateCloneRestoreObservation(database, confirmed) != nil {
		return observed
	}
	return confirmed
}

func sameRestoreVerification(a, b RestoreVerification) bool {
	return a.ProviderResourceID == b.ProviderResourceID && a.SourceResourceID == b.SourceResourceID &&
		a.PointInTime.Equal(b.PointInTime) && a.Evidence == b.Evidence
}
