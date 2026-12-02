// adr: 20261202210153
package state

import (
	"context"
	"fmt"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var _ WAFEmergencyExclusionStore = (*PgStore)(nil)

func (s *PgStore) ListAppWAFEmergencyExclusions(ctx context.Context, appID string) ([]AppWAFEmergencyExclusion, error) {
	app, err := parsePgUUID(appID)
	if err != nil {
		return nil, ErrNotFound
	}
	rows, err := sqlc.New().ListAppWAFEmergencyExclusions(ctx, s.pool, app)
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]AppWAFEmergencyExclusion, 0, len(rows))
	for _, r := range rows {
		out = append(out, AppWAFEmergencyExclusion{AppID: pgUUIDString(r.AppID), RuleID: r.RuleID,
			CreatedBy: pgUUIDString(r.CreatedBy), CreatedAt: r.CreatedAt.Time.UTC()})
	}
	return out, nil
}

// AddAppWAFEmergencyExclusion takes the app's exclusion lock so concurrent
// adds cannot pass the limit together.
func (s *PgStore) AddAppWAFEmergencyExclusion(ctx context.Context, appID, ruleID, createdBy string, max int) (bool, error) {
	app, err := parsePgUUID(appID)
	if err != nil || ruleID == "" || max < 1 {
		return false, ErrInvalidArgument
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("state: begin waf emergency exclusion: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	q := sqlc.New()
	if err := q.LockAppWAFEmergencyExclusions(ctx, tx, app); err != nil {
		return false, mapErr(err)
	}
	if exists, err := q.AppExistsForWAFEmergencyExclusion(ctx, tx, app); err != nil {
		return false, mapErr(err)
	} else if !exists {
		return false, ErrNotFound
	}
	if exists, err := q.AppWAFEmergencyExclusionExists(ctx, tx, sqlc.AppWAFEmergencyExclusionExistsParams{AppID: app, RuleID: ruleID}); err != nil {
		return false, mapErr(err)
	} else if exists {
		return false, nil
	}
	count, err := q.CountAppWAFEmergencyExclusions(ctx, tx, app)
	if err != nil {
		return false, mapErr(err)
	}
	if count >= int64(max) {
		return false, ErrWAFEmergencyExclusionLimit
	}
	if _, err := q.InsertAppWAFEmergencyExclusion(ctx, tx, sqlc.InsertAppWAFEmergencyExclusionParams{
		AppID: app, RuleID: ruleID, CreatedBy: pgUUIDOrNull(createdBy),
	}); err != nil {
		return false, mapErr(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("state: commit waf emergency exclusion: %w", err)
	}
	return true, nil
}

func (s *PgStore) RemoveAppWAFEmergencyExclusion(ctx context.Context, appID, ruleID string) (bool, error) {
	app, err := parsePgUUID(appID)
	if err != nil {
		return false, nil //nolint:nilerr // a malformed id names no app, so there is nothing to remove.
	}
	n, err := sqlc.New().DeleteAppWAFEmergencyExclusion(ctx, s.pool, sqlc.DeleteAppWAFEmergencyExclusionParams{AppID: app, RuleID: ruleID})
	if err != nil {
		return false, mapErr(err)
	}
	return n > 0, nil
}
