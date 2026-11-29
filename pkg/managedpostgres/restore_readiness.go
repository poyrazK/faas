package managedpostgres

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const restoreRetentionReadTimeout = 2 * time.Second

func restoreReadinessBounds(readiness api.ManagedPostgresRestoreReadiness) (earliest, latest time.Time, ok bool) {
	if readiness.Range == nil {
		return time.Time{}, time.Time{}, false
	}
	earliest, firstErr := time.Parse(time.RFC3339Nano, readiness.Range.Earliest)
	latest, lastErr := time.Parse(time.RFC3339Nano, readiness.Range.Latest)
	return earliest, latest, firstErr == nil && lastErr == nil && earliest.Before(latest)
}

func restorePolicyBounds(source Database, readiness api.ManagedPostgresRestoreReadiness, now time.Time) (earliest, latest time.Time, ok bool) {
	if readiness.EffectiveWindowSeconds == nil {
		return time.Time{}, time.Time{}, false
	}
	source.Spec.RestoreWindowSeconds = *readiness.EffectiveWindowSeconds
	return source.RestoreRange(now)
}

// ReadRestoreReadiness reads provider retention metadata for a database
// already resolved in the caller's account or organization. Its observation
// must not open a SQL connection or start the database.
func (s *Service) ReadRestoreReadiness(ctx context.Context, database Database) api.ManagedPostgresRestoreReadiness {
	out := api.UnknownManagedPostgresRestoreReadiness(database.Spec.RestoreWindowSeconds)
	switch {
	case !database.Preview.IsZero():
		out.Status, out.Code, out.Detail = "unavailable", "restore_preview_unsupported", "Preview databases cannot be used as a restore source."
		return out
	case database.Spec.RestoreWindowSeconds <= 0:
		out.Status, out.Code, out.Detail = "unavailable", "restore_window_disabled", "Point-in-time restore is disabled in the database configuration."
		return out
	case database.State != StateReady:
		out.Status, out.Code, out.Detail = "unavailable", "restore_source_not_ready", "A new restore requires a ready source database."
		return out
	case database.ProviderResourceID == "":
		return out
	}

	backend, err := s.registry.Resolve(database.BackendID, database.BackendFingerprint)
	if err != nil {
		return out
	}
	if !backend.Capabilities.PointInTimeRestore {
		out.Status, out.Code, out.Detail = "unavailable", "restore_backend_unsupported", "This backend does not support point-in-time restore."
		return out
	}
	provider, ok := backend.Provider.(HistoryRetentionProvider)
	if !ok {
		return out
	}
	readCtx, cancel := context.WithTimeout(ctx, min(restoreRetentionReadTimeout, s.providerTimeout))
	defer cancel()
	observed, err := provider.ObserveHistoryRetention(readCtx, database.ProviderResourceID)
	if err != nil || readCtx.Err() != nil || observed.Scope == "" || observed.Seconds < 0 {
		return out
	}
	now := s.now().UTC()
	out.ObservedAt = now.Format(time.RFC3339Nano)
	if observed.Seconds == 0 {
		out.Status, out.Code, out.Detail = "unavailable", "restore_history_disabled", "The provider reports that point-in-time restore history is disabled."
		out.EffectiveWindowSeconds = &observed.Seconds
		return out
	}

	window := min(out.ConfiguredWindowSeconds, observed.Seconds)
	out.EffectiveWindowSeconds = &window
	earliest, latest, ok := restorePolicyBounds(database, out, now)
	if !ok {
		return out
	}
	if observed.OldestRecoverableAt.IsZero() || !observed.OldestRecoverableAt.Before(latest) {
		out.Code = "restore_history_bounds_unverified"
		out.Detail = "The provider reports a retention policy. The oldest recoverable point is unknown."
		return out
	}
	historyShorterThanPolicy := observed.OldestRecoverableAt.After(earliest)
	if historyShorterThanPolicy {
		earliest = observed.OldestRecoverableAt
	}
	out.Range = &api.ManagedPostgresRestoreRange{
		Earliest: earliest.UTC().Format(time.RFC3339Nano),
		Latest:   latest.Format(time.RFC3339Nano),
	}
	switch {
	case historyShorterThanPolicy:
		out.Status, out.Code, out.Detail = "limited", "restore_history_shorter_than_policy", "Recoverable history begins after the start of the configured retention window."
	case window == out.ConfiguredWindowSeconds:
		out.Status, out.Code, out.Detail = "available", "restore_window_available", "Provider retention settings support the configured restore window."
	case window == historyLimitedSeconds:
		out.Status, out.Code, out.Detail = "limited", "restore_history_limited", "The provider reports the 24-hour restore history window."
	default:
		out.Status, out.Code, out.Detail = "limited", "restore_history_shorter_than_configured", "The provider reports a shorter restore window than configured."
	}
	return out
}
