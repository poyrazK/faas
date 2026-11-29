package state

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	publishdb "github.com/onebox-faas/faas/pkg/state/responsecachepublicationdb"
)

func activateRollbackCacheSnapshot(ctx context.Context, q *publishdb.Queries, tx pgx.Tx, p ResponseCachePublication, appID, deploymentID pgtype.UUID) error {
	// Admission already holds the publication ledger lock while retaining the
	// previous snapshot. A savepoint lets expiry fall back without a revision.
	snapshot, err := q.RollbackCacheSnapshot(ctx, tx, publishdb.RollbackCacheSnapshotParams{
		AppID: appID, DeploymentID: deploymentID, CutoverAt: pgtypeFromTime(p.CutoverAt),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	payload, expires, err := replayCachePublicationPayload(snapshot.Payload, len(p.Routes()), time.Now(), snapshot.FreshUntil.Time, &p)
	if errors.Is(err, ErrConflict) {
		return nil
	}
	if err != nil {
		return err
	}
	staged, err := tx.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = staged.Rollback(ctx) }()
	revision, err := q.AllocateCachePublicationRevision(ctx, staged, publishdb.AllocateCachePublicationRevisionParams{AppID: appID, PathGlob: p.Path})
	if err != nil {
		return err
	}
	id, _ := parsePgUUID(p.ID)
	rows, err := q.ActivateRollbackCacheSnapshot(ctx, staged, publishdb.ActivateRollbackCacheSnapshotParams{
		ID: id, Revision: revision, SourceID: snapshot.ID, Payload: payload, FreshUntil: pgtypeFromTime(expires),
	})
	if err != nil || rows == 0 {
		return err
	}
	if err := q.DropSupersededCachePublicationBodies(ctx, staged, publishdb.DropSupersededCachePublicationBodiesParams{
		AppID: appID, Host: p.Host, Revision: revision,
	}); err != nil {
		return err
	}
	return staged.Commit(ctx)
}

func rollbackCacheRecordMatches(member CachePublicationBatchMember, fields map[string]json.RawMessage, p ResponseCachePublication, routes map[string]ResponseCachePublicationRoute, group bool) bool {
	var record struct {
		Version int `json:"version"`
		Key     struct {
			AppID, DeploymentID, RuleID, Method, NormalizedPath string
			PublicationRevision                                 int64
		} `json:"key"`
		StatusCode         int    `json:"status_code"`
		ServedDeploymentID string `json:"served_deployment_id"`
	}
	if json.Unmarshal(member.Response, &record) != nil || record.Key.Method != http.MethodGet ||
		(record.Version != CachePublicationRecordVersion && record.Version != CachePublicationProductionRecordVersion) ||
		record.StatusCode != http.StatusOK || record.Key.PublicationRevision != 0 ||
		group && member.Path != record.Key.NormalizedPath {
		return false
	}
	route, ok := routes[record.Key.NormalizedPath]
	if !ok {
		return false
	}
	for _, pair := range [][2]string{
		{record.Key.AppID, p.AppID}, {record.Key.DeploymentID, p.TargetDeploymentID},
		{record.ServedDeploymentID, p.TargetDeploymentID}, {record.Key.RuleID, route.RuleID},
	} {
		got, err := parsePgUUID(pair[0])
		want, wantErr := parsePgUUID(pair[1])
		if err != nil || wantErr != nil || got != want {
			return false
		}
	}
	delete(routes, record.Key.NormalizedPath)
	fields["production_host"], _ = json.Marshal(p.Host)
	fields["version"], _ = json.Marshal(CachePublicationProductionRecordVersion)
	return true
}

func (s *PgStore) GetRollbackCachePublication(ctx context.Context, app, operation string) (ResponseCachePublication, bool, error) {
	appID, appErr := parsePgUUID(app)
	operationID, operationErr := parsePgUUID(operation)
	if appErr != nil || operationErr != nil {
		return ResponseCachePublication{}, false, ErrInvalidArgument
	}
	q := publishdb.New()
	p, err := stateCachePublication(q.GetRollbackCachePublication(ctx, s.pool, publishdb.GetRollbackCachePublicationParams{
		AppID: appID, RollbackOperationID: operationID,
	}))
	if !errors.Is(err, ErrNotFound) {
		return p, err == nil, err
	}
	applies, err := q.RollbackCachePlanApplies(ctx, s.pool, publishdb.RollbackCachePlanAppliesParams{AppID: appID, RollbackOperationID: operationID})
	return p, applies, err
}

func (s *PgStore) RollbackCacheOutcomes(ctx context.Context) (restored, refreshed, failed int64, err error) {
	row, err := publishdb.New().RollbackCacheOutcomes(ctx, s.pool)
	return row.Restored, row.Refreshed, row.Failed, err
}
