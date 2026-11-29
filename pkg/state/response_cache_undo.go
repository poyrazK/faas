package state

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	publishdb "github.com/onebox-faas/faas/pkg/state/responsecachepublicationdb"
)

func (s *PgStore) ResponseCachePublicationUndoInfo(ctx context.Context, publicationID string) (*api.CacheRefreshUndo, error) {
	id, err := parsePgUUID(publicationID)
	if err != nil {
		return nil, ErrInvalidArgument
	}
	row, err := publishdb.New().CachePublicationUndoInfo(ctx, s.pool, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &api.CacheRefreshUndo{ReleaseID: row.ExpectedReleaseID, PublishedAt: row.PublishedAt.Time, ExpiresAt: row.ExpiresAt.Time}, nil
}

func (s *PgStore) UndoResponseCachePublication(ctx context.Context, p ResponseCachePublication) (ResponseCachePublication, error) {
	id, idErr := parsePgUUID(p.ID)
	appID, appErr := parsePgUUID(p.AppID)
	ruleID, ruleErr := parsePgUUID(p.RuleID)
	if idErr != nil || appErr != nil || ruleErr != nil {
		return p, ErrInvalidArgument
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return p, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := publishdb.New()
	if err := q.LockCachePublicationApp(ctx, tx, p.AppID); err != nil {
		return p, err
	}
	if p.TargetDeploymentID != "" {
		if _, err := q.LockCacheDeployApp(ctx, tx, appID); err != nil {
			return p, mapErr(err)
		}
	}
	if err := q.LockCachePublicationLedger(ctx, tx); err != nil {
		return p, err
	}
	p, err = stateCachePublication(q.GetCachePublication(ctx, tx, publishdb.GetCachePublicationParams{
		AppID: appID, RuleID: ruleID, ReceiptID: id,
	}))
	if err != nil {
		return p, err
	}
	// The receipt ID is also a durable undo identity across API retries.
	previous, err := q.GetCachePublicationUndoReceipt(ctx, tx, id)
	if !errors.Is(err, pgx.ErrNoRows) {
		return stateCachePublication(previous, err)
	}
	snapshot, err := q.CachePublicationUndoPayload(ctx, tx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, ErrConflict
	}
	if err != nil {
		return p, err
	}
	routes := p.Routes()
	ids, paths := make([]pgtype.UUID, 0, len(routes)), make([]string, 0, len(routes))
	for _, route := range routes {
		ruleID, err := parsePgUUID(route.RuleID)
		if err != nil {
			return p, err
		}
		ids, paths = append(ids, ruleID), append(paths, route.Path)
	}
	recent, err := q.CachePublicationInProgress(ctx, tx, publishdb.CachePublicationInProgressParams{
		AppID: appID, RuleIds: ids, RequestPaths: paths, Host: p.Host, ExcludeID: id,
		IsDeploymentRefresh: p.TargetDeploymentID != "",
	})
	if err != nil {
		return p, err
	}
	if recent {
		return p, ErrConflict
	}
	ready, err := readCachePublicationFleetProgress(ctx, q, tx)
	if err != nil {
		return p, err
	}
	group := len(p.AdditionalRoutes) > 0
	if !ready.Ready || group && !ready.GroupReady {
		return p, ErrConflict
	}
	payload, expires, err := restoreCachePublicationPayload(snapshot.Payload, len(routes), time.Now(), snapshot.ExpiresAt.Time)
	if err != nil {
		return p, err
	}
	revision, err := q.AllocateCachePublicationRevision(ctx, tx, publishdb.AllocateCachePublicationRevisionParams{AppID: appID, PathGlob: p.Path})
	if err != nil {
		return p, err
	}
	restored, err := stateCachePublication(q.RestoreCachePublication(ctx, tx, publishdb.RestoreCachePublicationParams{
		PublicationID: id, SourceID: snapshot.SourceID, ExpectedReleaseID: snapshot.ExpectedReleaseID,
		Revision: pgtype.Int8{Int64: revision, Valid: true}, Payload: payload,
		FreshUntil: pgtypeFromTime(expires), RetainUntil: pgtypeFromTime(expires),
	}))
	if err != nil {
		return p, err
	}
	if err := q.DeleteCachePublicationUndo(ctx, tx, id); err != nil {
		return p, err
	}
	if err := q.DropSupersededCachePublicationBodies(ctx, tx, publishdb.DropSupersededCachePublicationBodiesParams{
		AppID: appID, Host: p.Host, Revision: revision,
	}); err != nil {
		return p, err
	}
	return restored, tx.Commit(ctx)
}

// The gateway owns the cache record format. Keep all opaque fields and adjust
// only the timestamps needed to replay the complete snapshot as a new revision.
func restoreCachePublicationPayload(payload []byte, routeCount int, now, deadline time.Time) ([]byte, time.Time, error) {
	return replayCachePublicationPayload(payload, routeCount, now, deadline, nil)
}

func replayCachePublicationPayload(payload []byte, routeCount int, now, deadline time.Time, rollback *ResponseCachePublication) ([]byte, time.Time, error) {
	group := routeCount > 1
	batch := CachePublicationBatch{Members: []CachePublicationBatchMember{{Response: payload}}}
	if group {
		if err := json.Unmarshal(payload, &batch); err != nil || len(batch.Members) != routeCount || batch.Recovery {
			return nil, time.Time{}, ErrConflict
		}
	}
	records := make([]map[string]json.RawMessage, len(batch.Members))
	var rollbackPaths map[string]ResponseCachePublicationRoute
	if rollback != nil {
		rollbackPaths = make(map[string]ResponseCachePublicationRoute, routeCount)
		for _, route := range rollback.Routes() {
			rollbackPaths[route.Path] = route
		}
	}
	for i, member := range batch.Members {
		var window struct {
			FreshUntil time.Time           `json:"fresh_until"`
			StoredAt   time.Time           `json:"stored_at"`
			RuleAction EdgeRuleCacheAction `json:"rule_action"`
		}
		if json.Unmarshal(member.Response, &records[i]) != nil || json.Unmarshal(member.Response, &window) != nil ||
			window.FreshUntil.IsZero() || window.RuleAction.MaxAgeSeconds <= 0 || window.RuleAction.MaxAgeSeconds > api.ResponseCacheMaxAgeMaxSeconds {
			return nil, time.Time{}, ErrConflict
		}
		if rollback != nil {
			if !rollbackCacheRecordMatches(member, records[i], *rollback, rollbackPaths, group) {
				return nil, time.Time{}, ErrConflict
			}
			deadline = minTime(deadline, window.FreshUntil)
		}
		ttl := time.Duration(window.RuleAction.MaxAgeSeconds) * time.Second
		deadline = minTime(deadline, now.Add(ttl))
		if window.StoredAt.IsZero() {
			stored, err := window.FreshUntil.Add(-ttl).MarshalJSON()
			if err != nil {
				return nil, time.Time{}, err
			}
			records[i]["stored_at"] = stored
		}
	}
	if !deadline.After(now) {
		return nil, time.Time{}, ErrConflict
	}
	expiry, err := deadline.MarshalJSON()
	if err != nil {
		return nil, time.Time{}, err
	}
	for i, fields := range records {
		fields["fresh_until"], fields["revalidate_until"], fields["error_until"] = expiry, expiry, expiry
		batch.Members[i].Response, err = json.Marshal(fields)
		if err != nil {
			return nil, time.Time{}, err
		}
	}
	restored, limit := []byte(batch.Members[0].Response), ResponseCachePublicationMaxPayloadBytes
	if group {
		restored, err = json.Marshal(batch)
		limit = CachePublicationBatchMaxPayloadBytes
	}
	if err == nil && len(restored) > limit {
		err = ErrConflict
	}
	return restored, deadline, err
}
