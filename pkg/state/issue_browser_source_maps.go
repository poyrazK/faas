// adr: 20261230093736
package state

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/issues"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// IssueBrowserSourceMap is one script's map, ready to store.
type IssueBrowserSourceMap = issues.PackedBrowserMap

// IssueBrowserSourceMapStore keeps the maps of the scripts a deployment serves.
type IssueBrowserSourceMapStore interface {
	// PublishIssueBrowserSourceMaps adds maps to a deployment, replacing those
	// of the same path. The oldest other releases lose theirs to make room.
	PublishIssueBrowserSourceMaps(ctx context.Context, accountID, appID, deploymentID string, maps []IssueBrowserSourceMap) error
	// CopyIssueBrowserSourceMaps gives a deployment the maps of another one of
	// the account's that has the same image, and returns how many.
	CopyIssueBrowserSourceMaps(ctx context.Context, accountID, appID, deploymentID, fromDeploymentID string) (int64, error)
	ListIssueBrowserSourceMaps(ctx context.Context, accountID, appID, deploymentID string) ([]api.IssueBrowserSourceMapInfo, error)
	DeleteIssueBrowserSourceMaps(ctx context.Context, accountID, appID, deploymentID string) error
	// FindIssueBrowserSourceMaps returns the digest of the map to use for each path.
	FindIssueBrowserSourceMaps(ctx context.Context, appID, deploymentID string, paths []string) (map[string]string, error)
	ReadIssueBrowserSourceMap(ctx context.Context, appID, mapSHA256 string) ([]byte, error)
}

func (s *PgStore) PublishIssueBrowserSourceMaps(ctx context.Context, accountID, appID, deploymentID string, maps []IssueBrowserSourceMap) error {
	return s.changeIssueBrowserMaps(ctx, accountID, appID, deploymentID, func(q *sqlc.Queries, tx pgx.Tx) error {
		for _, m := range maps {
			if err := q.IssueUpsertBrowserMapFile(ctx, tx, sqlc.IssueUpsertBrowserMapFileParams{AppID: issueUUID(appID), MapSha256: m.MapSHA256, Content: m.Content}); err != nil {
				return err
			}
			if err := q.IssueUpsertBrowserMap(ctx, tx, sqlc.IssueUpsertBrowserMapParams{AppID: issueUUID(appID), DeploymentID: issueUUID(deploymentID),
				Path: m.Path, BundleSha256: m.BundleSHA256, MapSha256: m.MapSHA256}); err != nil {
				return err
			}
		}
		return makeIssueBrowserMapRoom(ctx, q, tx, appID, deploymentID)
	})
}

func (s *PgStore) CopyIssueBrowserSourceMaps(ctx context.Context, accountID, appID, deploymentID, fromDeploymentID string) (int64, error) {
	var copied int64
	err := s.changeIssueBrowserMaps(ctx, accountID, appID, deploymentID, func(q *sqlc.Queries, tx pgx.Tx) error {
		if err := q.IssueCopyBrowserMapFiles(ctx, tx, sqlc.IssueCopyBrowserMapFilesParams{AppID: issueUUID(appID), AccountID: issueUUID(accountID), FromDeploymentID: issueUUID(fromDeploymentID)}); err != nil {
			return err
		}
		var err error
		if copied, err = q.IssueCopyBrowserMaps(ctx, tx, sqlc.IssueCopyBrowserMapsParams{AppID: issueUUID(appID), DeploymentID: issueUUID(deploymentID),
			AccountID: issueUUID(accountID), FromDeploymentID: issueUUID(fromDeploymentID)}); err != nil {
			return err
		}
		return makeIssueBrowserMapRoom(ctx, q, tx, appID, deploymentID)
	})
	return copied, err
}

// makeIssueBrowserMapRoom removes the maps of the oldest releases while the
// app is over a limit. Releases that serve no traffic go first.
func makeIssueBrowserMapRoom(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, appID, deploymentID string) error {
	for {
		if err := q.IssueDeleteUnusedBrowserMapFiles(ctx, tx, issueUUID(appID)); err != nil {
			return err
		}
		use, err := q.IssueBrowserMapUsage(ctx, tx, sqlc.IssueBrowserMapUsageParams{AppID: issueUUID(appID), DeploymentID: issueUUID(deploymentID)})
		if err != nil {
			return err
		}
		if use.DeploymentMaps > api.IssueBrowserSourceMapsPerDeployment {
			return &IssueLimitError{Resource: "browser_source_maps", Limit: api.IssueBrowserSourceMapsPerDeployment, Observed: use.DeploymentMaps}
		}
		if use.Deployments <= api.IssueBrowserSourceMapDeploymentsMax && use.StoredBytes <= api.IssueBrowserSourceMapsStoredMaxBytes {
			return nil
		}
		oldest, err := q.IssueOldestBrowserMapDeployment(ctx, tx, sqlc.IssueOldestBrowserMapDeploymentParams{AppID: issueUUID(appID), KeepDeploymentID: issueUUID(deploymentID)})
		if errors.Is(err, pgx.ErrNoRows) {
			return &IssueLimitError{Resource: "browser_source_map_bytes", Limit: api.IssueBrowserSourceMapsStoredMaxBytes, Observed: use.StoredBytes}
		}
		if err != nil {
			return err
		}
		if _, err := q.IssueDeleteBrowserMaps(ctx, tx, sqlc.IssueDeleteBrowserMapsParams{AppID: issueUUID(appID), DeploymentID: oldest}); err != nil {
			return err
		}
	}
}

func (s *PgStore) DeleteIssueBrowserSourceMaps(ctx context.Context, accountID, appID, deploymentID string) error {
	return s.changeIssueBrowserMaps(ctx, accountID, appID, deploymentID, func(q *sqlc.Queries, tx pgx.Tx) error {
		n, err := q.IssueDeleteBrowserMaps(ctx, tx, sqlc.IssueDeleteBrowserMapsParams{AppID: issueUUID(appID), DeploymentID: issueUUID(deploymentID)})
		if err == nil && n == 0 {
			err = ErrNotFound
		}
		if err != nil {
			return err
		}
		return q.IssueDeleteUnusedBrowserMapFiles(ctx, tx, issueUUID(appID))
	})
}

// changeIssueBrowserMaps runs change under the app lock, for the app's own
// deployment.
func (s *PgStore) changeIssueBrowserMaps(ctx context.Context, accountID, appID, deploymentID string, change func(*sqlc.Queries, pgx.Tx) error) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err = lockIssueResourcePolicy(ctx, tx, IssueCredential{AccountID: accountID, AppID: appID}); err != nil {
		return err
	}
	q := sqlc.New()
	if _, err = q.IssueSourceMapDeploymentOwner(ctx, tx, sqlc.IssueSourceMapDeploymentOwnerParams{AccountID: issueUUID(accountID), AppID: issueUUID(appID), DeploymentID: issueUUID(deploymentID)}); err != nil {
		return mapErr(err)
	}
	if err := change(q, tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *PgStore) ListIssueBrowserSourceMaps(ctx context.Context, accountID, appID, deploymentID string) ([]api.IssueBrowserSourceMapInfo, error) {
	q := sqlc.New()
	if _, err := q.IssueSourceMapDeploymentOwner(ctx, s.pool, sqlc.IssueSourceMapDeploymentOwnerParams{AccountID: issueUUID(accountID), AppID: issueUUID(appID), DeploymentID: issueUUID(deploymentID)}); err != nil {
		return nil, mapErr(err)
	}
	rows, err := q.IssueListBrowserMaps(ctx, s.pool, sqlc.IssueListBrowserMapsParams{AppID: issueUUID(appID), DeploymentID: issueUUID(deploymentID)})
	out := make([]api.IssueBrowserSourceMapInfo, 0, len(rows))
	for _, r := range rows {
		out = append(out, api.IssueBrowserSourceMapInfo{Path: r.Path, BundleSHA256: r.BundleSha256, SizeBytes: int64(r.SizeBytes), CreatedAt: r.CreatedAt.Time})
	}
	return out, err
}

func (s *PgStore) FindIssueBrowserSourceMaps(ctx context.Context, appID, deploymentID string, paths []string) (map[string]string, error) {
	rows, err := sqlc.New().IssueFindBrowserMaps(ctx, s.pool, sqlc.IssueFindBrowserMapsParams{AppID: issueUUID(appID), DeploymentID: issueUUID(deploymentID), Paths: paths})
	out := make(map[string]string, len(rows))
	for _, r := range rows {
		out[r.Path] = r.MapSha256
	}
	return out, err
}

func (s *PgStore) ReadIssueBrowserSourceMap(ctx context.Context, appID, mapSHA256 string) ([]byte, error) {
	content, err := sqlc.New().IssueReadBrowserMapFile(ctx, s.pool, sqlc.IssueReadBrowserMapFileParams{AppID: issueUUID(appID), MapSha256: mapSHA256})
	return content, mapErr(err)
}
