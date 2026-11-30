package managedpostgres

import (
	"context"
	"time"
)

var _ RestoreVerificationStore = (*MemoryStore)(nil)

type memoryRestoreVerification struct {
	RestoreVerification
	verifiedAt time.Time
}

func (s *MemoryStore) RecordRestoreVerification(_ context.Context, database Database, v RestoreVerification) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.databases[database.ID]
	if !ok || d.AccountID != database.AccountID {
		return ErrNotFound
	}
	if err := v.Validate(d.ProviderResourceID, RestoreRequest{SourceResourceID: d.RestoreSourceResourceID, PointInTime: d.RestorePointInTime}); err != nil {
		return err
	}
	if database.LeaseToken == "" || d.LeaseToken != database.LeaseToken || d.State != StateProvisioning || d.DesiredGeneration != database.DesiredGeneration {
		return ErrConflict
	}
	if old, ok := s.restoreVerifications[d.ID]; ok {
		if !sameRestoreVerification(old.RestoreVerification, v) {
			return ErrConflict
		}
		return nil
	}
	for id, old := range s.restoreVerifications {
		if other := s.databases[id]; old.ProviderResourceID == v.ProviderResourceID && other.BackendID == d.BackendID {
			return ErrConflict
		}
	}
	s.restoreVerifications[d.ID] = memoryRestoreVerification{RestoreVerification: v, verifiedAt: time.Now().UTC()}
	return nil
}

func (s *MemoryStore) GetRestoreVerification(_ context.Context, accountID, databaseID string) (RestoreVerification, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.databases[databaseID]
	v, found := s.restoreVerifications[databaseID]
	if !ok || !found || d.AccountID != accountID {
		return RestoreVerification{}, ErrNotFound
	}
	return v.RestoreVerification, nil
}

func (s *MemoryStore) latestRestoreVerification(_ context.Context, source Database) (restoreVerificationSummary, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	current, ok := s.databases[source.ID]
	if !ok || current.AccountID != source.AccountID || current.OrgID != source.OrgID {
		return restoreVerificationSummary{}, ErrNotFound
	}
	var latest restoreVerificationSummary
	for id, v := range s.restoreVerifications {
		target := s.databases[id]
		if target.RestoreSourceDatabaseID != current.ID || target.AccountID != current.AccountID || target.OrgID != current.OrgID ||
			target.EnvironmentCloneOperationID != "" || isRestoreDrillDatabase(target) || target.BackendID != current.BackendID || target.BackendFingerprint != current.BackendFingerprint ||
			v.SourceResourceID != databaseDataResource(current) || v.SourceResourceID != target.RestoreSourceResourceID ||
			v.ProviderResourceID != target.ProviderResourceID || !v.PointInTime.Equal(target.RestorePointInTime) {
			continue
		}
		if v.verifiedAt.After(latest.verifiedAt) || v.verifiedAt.Equal(latest.verifiedAt) && id > latest.targetDatabaseID {
			latest = restoreVerificationSummary{targetDatabaseID: id, targetState: target.State, pointInTime: v.PointInTime, verifiedAt: v.verifiedAt}
		}
	}
	if latest.targetDatabaseID == "" {
		return restoreVerificationSummary{}, ErrNotFound
	}
	return latest, nil
}
