package state

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// OldTabReleaseStore lists the releases a browser tab opened before a deploy
// may still load from, newest first (ADR-20261225160000): the serving ones and
// the replaced ones inside their pin window. A release that was aborted or
// rolled back is not listed, so protection never keeps a bad release serving.
type OldTabReleaseStore interface {
	OldTabReleases(ctx context.Context, appID, scope string) ([]string, error)
}

var (
	_ OldTabReleaseStore = (*PgStore)(nil)
	_ OldTabReleaseStore = (*MemStore)(nil)
)

func (s *PgStore) OldTabReleases(ctx context.Context, appID, scope string) ([]string, error) {
	id, err := parsePgUUID(appID)
	if err != nil {
		return nil, ErrNotFound
	}
	rows, err := sqlc.New().ListOldTabReleases(ctx, s.pool, sqlc.ListOldTabReleasesParams{
		AppID: id, Scope: normalizedDeploymentScope(scope), RowLimit: api.OldTabMaxReleaseList})
	if err != nil {
		return nil, fmt.Errorf("state: list old tab releases: %w", err)
	}
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, pgUUIDString(row))
	}
	return out, nil
}

func (m *MemStore) OldTabReleases(_ context.Context, appID, scope string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	rolledBack := map[string]bool{}
	for _, r := range m.rollbackRecords {
		if r.AppID == appID && r.Status != RollbackStatusFailed {
			rolledBack[r.FromDeploymentID] = true
		}
	}
	var releases []Deployment
	for _, d := range m.deployments {
		if d.AppID != appID || d.Status != DeployLive || d.DeletedAt != nil ||
			normalizedDeploymentScope(d.Scope) != normalizedDeploymentScope(scope) {
			continue
		}
		if d.TrafficPercent > 0 || m.revisionPins[d.ID].After(now) && d.RolloutState != "aborted" && !rolledBack[d.ID] {
			releases = append(releases, d)
		}
	}
	slices.SortFunc(releases, func(a, b Deployment) int {
		return cmp.Or(b.CreatedAt.Compare(a.CreatedAt), cmp.Compare(b.ID, a.ID))
	})
	out := make([]string, 0, len(releases))
	for _, d := range releases[:min(len(releases), api.OldTabMaxReleaseList)] {
		out = append(out, d.ID)
	}
	return out, nil
}
