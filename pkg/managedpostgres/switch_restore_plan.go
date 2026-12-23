package managedpostgres

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type restorePlan struct {
	request          RestoreDatabaseRequest
	source, target   Database
	existing         *Database
	now              time.Time
	reservationLimit int
	observation      switchRestoreObservation
}

type switchRestoreObservation struct {
	readiness *api.ManagedPostgresRestoreReadiness
	blocked   bool
}

// A documented policy can rule out a point even when the provider cannot
// verify its oldest recoverable timestamp. Unknown bounds must stay unknown.
func (s *Service) observeSwitchRestore(ctx context.Context, source Database, point, now time.Time) switchRestoreObservation {
	r := s.ReadRestoreReadiness(ctx, source)
	earliest, latest, known := restoreReadinessBounds(r)
	if !known {
		earliest, latest, known = restorePolicyBounds(source, r, now)
	}
	return switchRestoreObservation{
		readiness: &r,
		blocked:   r.Status == "unavailable" || known && (point.Before(earliest) || !point.Before(latest)),
	}
}

// SwitchRestorePlan contains the source and evidence for a permanent copy.
// A compatible existing copy needs neither fresh history nor a new quota slot.
type SwitchRestorePlan struct {
	Source           Database
	ReusedDatabaseID string
	ReusedResourceID string
	Readiness        *api.ManagedPostgresRestoreReadiness
	CapacityMode     string
	Used             int64
	Limit            int
	GraceSeconds     int64
	plan             restorePlan
}

// PreviewSwitchRestore performs the worker's read-only admission checks.
// In particular it never reconciles an existing copy, even if it is pending.
func (s *Service) PreviewSwitchRestore(ctx context.Context, accountID, sourceID, name string, point time.Time) (SwitchRestorePlan, error) {
	p, err := s.prepareRestore(ctx, RestoreDatabaseRequest{
		AccountID: accountID, SourceDatabaseID: sourceID, Name: name, PointInTime: point, WithinLimit: true,
	}, nil)
	out := SwitchRestorePlan{Source: p.source, Readiness: p.observation.readiness, plan: p}
	if err != nil {
		return out, err
	}
	if p.existing != nil {
		if p.existing.State != StateReady || p.existing.ProviderResourceID == "" {
			return out, ErrConflict
		}
		if store, ok := s.store.(switchRecoveryStore); ok {
			if err := store.checkRecoveryTarget(ctx, p.existing.ID); err != nil {
				return out, err
			}
		}
		out.ReusedDatabaseID = p.existing.ID
		out.ReusedResourceID = databaseDataResource(*p.existing)
		out.CapacityMode = "reuse"
	}
	return out, nil
}
