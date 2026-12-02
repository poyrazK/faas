package managedpostgres

import (
	"context"
	"errors"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type restoreVerificationSummary struct {
	targetDatabaseID string
	targetState      State
	pointInTime      time.Time
	verifiedAt       time.Time
}

type latestRestoreVerificationReader interface {
	latestRestoreVerification(context.Context, Database) (restoreVerificationSummary, error)
}

// ReadLatestRestoreVerification reads recorded provider lineage for an
// authorized source database using the catalog alone.
func (s *Service) ReadLatestRestoreVerification(ctx context.Context, source Database) api.ManagedPostgresRestoreVerification {
	out := api.UnknownManagedPostgresRestoreVerification()
	reader, ok := s.store.(latestRestoreVerificationReader)
	if !ok || !inOwnershipScope(ctx, source, source.AccountID) || databaseDataResource(source) == "" {
		return out
	}
	readCtx, cancel := context.WithTimeout(ctx, defaultStoreTimeout)
	defer cancel()
	latest, err := reader.latestRestoreVerification(readCtx, source)
	switch {
	case readCtx.Err() != nil:
		return out
	case errors.Is(err, ErrNotFound):
		return api.ManagedPostgresRestoreVerification{
			Status: "no_evidence", Code: "restore_verification_not_found",
			Detail: "No restore lineage verification is recorded for this source.",
		}
	case err != nil:
		return out
	}
	return api.ManagedPostgresRestoreVerification{
		Status: "verified", Code: "restore_lineage_verified",
		Detail:      "Provider lineage was verified for a restored copy.",
		PointInTime: latest.pointInTime.UTC().Format(time.RFC3339Nano), VerifiedAt: latest.verifiedAt.UTC().Format(time.RFC3339Nano),
		TargetDatabaseID: latest.targetDatabaseID, TargetState: string(latest.targetState),
	}
}
