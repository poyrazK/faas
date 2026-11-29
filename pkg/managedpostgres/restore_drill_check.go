package managedpostgres

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// CheckRestoreDrill assesses recorded evidence for an authorized database.
// The catalog reads finish before the clock sample used for the verdict.
func (s *Service) CheckRestoreDrill(ctx context.Context, accountID, sourceID string, maxAge time.Duration) (api.ManagedPostgresRestoreDrillCheck, error) {
	if maxAge <= 0 {
		return api.ManagedPostgresRestoreDrillCheck{}, ErrInvalid
	}
	source, err := customerDatabase(ctx, s.store, accountID, sourceID)
	if err != nil {
		return api.ManagedPostgresRestoreDrillCheck{}, err
	}
	attempt, success, err := s.readRestoreDrillSummary(ctx, source)
	return assessRestoreDrillCheck(source.ID, s.now().UTC(), maxAge, attempt, success, err), nil
}

func assessRestoreDrillCheck(sourceID string, at time.Time, maxAge time.Duration, attempt, success *api.ManagedPostgresRestoreDrillRun, err error) api.ManagedPostgresRestoreDrillCheck {
	out := api.ManagedPostgresRestoreDrillCheck{SourceDatabaseID: sourceID, EvaluatedAt: at, MaxAgeSeconds: maxAge.Seconds()}
	out.Status, out.Code, out.Detail = "unavailable", "restore_drill_evidence_unavailable", "Gregale could not confirm restore drill evidence for the current source data."
	if err != nil {
		return out
	}
	out.LatestAttempt, out.LastSuccess = attempt, success
	if success != nil {
		if age, ok := restoreDrillCheckAge(*success, out.EvaluatedAt); ok {
			seconds := age.Seconds()
			out.LastSuccessAgeSeconds = &seconds
		}
	}
	if attempt == nil {
		if success == nil {
			out.Status, out.Code, out.Detail = "missing", "restore_drill_evidence_missing", "Run a restore drill for the current source data."
		}
		return out
	}
	switch attempt.Status {
	case "running":
		out.Status, out.Code, out.Detail = "pending", "restore_drill_pending", "The latest restore drill is still running."
	case "failed":
		out.Status, out.Code, out.Detail = "failed", "restore_drill_failed", "The latest restore drill failed. Read its run status for the reason."
	case "passed":
		age, ok := restoreDrillCheckAge(*attempt, out.EvaluatedAt)
		if !ok {
			return out
		}
		seconds := age.Seconds()
		out.CheckAgeSeconds = &seconds
		if age > maxAge {
			out.Status, out.Code, out.Detail = "stale", "restore_drill_evidence_stale", "The latest attempt's SQL check is older than the requested limit. Run a fresh drill."
			return out
		}
		out.Passed = true
		out.Status, out.Code, out.Detail = "passed", "restore_drill_fresh", "The latest restore drill passed its SQL check within the requested age limit."
	}
	return out
}

func restoreDrillCheckAge(run api.ManagedPostgresRestoreDrillRun, at time.Time) (time.Duration, bool) {
	if run.Status != "passed" || run.CheckedAt == nil || run.CheckedAt.IsZero() || run.CheckedAt.After(at) {
		return 0, false
	}
	return at.Sub(*run.CheckedAt), true
}
