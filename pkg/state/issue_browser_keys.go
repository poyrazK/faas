// adr: 20261230093736
package state

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// IssueBrowserStore keeps the public keys pages report errors with.
type IssueBrowserStore interface {
	CreateIssueBrowserKey(ctx context.Context, accountID, appID, key string, in api.CreateIssueBrowserKeyRequest) (api.IssueBrowserKey, error)
	ListIssueBrowserKeys(ctx context.Context, appID string) ([]api.IssueBrowserKey, error)
	RevokeIssueBrowserKey(ctx context.Context, appID, id string) error
	// FindIssueBrowserKey returns an active key and its app, or ErrNotFound.
	FindIssueBrowserKey(ctx context.Context, key string) (api.IssueBrowserKey, string, error)
	TouchIssueBrowserKey(ctx context.Context, id string, now time.Time) error
}

func issueBrowserKeyRow(r sqlc.IssueBrowserKey) api.IssueBrowserKey {
	return api.IssueBrowserKey{ID: issueID(r.ID), Name: r.Name, Environment: r.Environment, Key: r.PublicKey,
		AllowedOrigins: r.AllowedOrigins, CreatedAt: r.CreatedAt.Time, LastUsedAt: issueTimePtr(r.LastUsedAt)}
}

func (s *PgStore) CreateIssueBrowserKey(ctx context.Context, accountID, appID, key string, in api.CreateIssueBrowserKeyRequest) (api.IssueBrowserKey, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return api.IssueBrowserKey{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := sqlc.New()
	// The app lock makes the count and the insert one step.
	if _, err = lockIssueResourcePolicy(ctx, tx, IssueCredential{AccountID: accountID, AppID: appID}); err != nil {
		return api.IssueBrowserKey{}, err
	}
	n, err := q.IssueCountBrowserKeys(ctx, tx, issueUUID(appID))
	if err != nil {
		return api.IssueBrowserKey{}, err
	}
	if n >= api.IssueBrowserKeysPerApp {
		return api.IssueBrowserKey{}, &IssueLimitError{Resource: "browser_keys", Limit: api.IssueBrowserKeysPerApp, Observed: n + 1}
	}
	r, err := q.IssueInsertBrowserKey(ctx, tx, sqlc.IssueInsertBrowserKeyParams{AppID: issueUUID(appID), Environment: in.Environment, Name: in.Name, PublicKey: key, AllowedOrigins: in.AllowedOrigins})
	if err != nil {
		return api.IssueBrowserKey{}, err
	}
	return issueBrowserKeyRow(r), tx.Commit(ctx)
}

func (s *PgStore) ListIssueBrowserKeys(ctx context.Context, appID string) ([]api.IssueBrowserKey, error) {
	rows, err := sqlc.New().IssueListBrowserKeys(ctx, s.pool, issueUUID(appID))
	out := make([]api.IssueBrowserKey, 0, len(rows))
	for _, r := range rows {
		out = append(out, issueBrowserKeyRow(r))
	}
	return out, err
}

func (s *PgStore) RevokeIssueBrowserKey(ctx context.Context, appID, id string) error {
	n, err := sqlc.New().IssueRevokeBrowserKey(ctx, s.pool, sqlc.IssueRevokeBrowserKeyParams{AppID: issueUUID(appID), ID: issueUUID(id)})
	if err == nil && n == 0 {
		return ErrNotFound
	}
	return err
}

func (s *PgStore) FindIssueBrowserKey(ctx context.Context, key string) (api.IssueBrowserKey, string, error) {
	r, err := sqlc.New().IssueFindBrowserKey(ctx, s.pool, key)
	if err != nil {
		return api.IssueBrowserKey{}, "", mapErr(err)
	}
	return issueBrowserKeyRow(r), issueID(r.AppID), nil
}

func (s *PgStore) TouchIssueBrowserKey(ctx context.Context, id string, now time.Time) error {
	return sqlc.New().IssueTouchBrowserKey(ctx, s.pool, sqlc.IssueTouchBrowserKeyParams{ID: issueUUID(id), Now: issueTime(now)})
}

// issueMakeBrowserEventRoom keeps browser events within their share: over the
// rate they are refused, and at the retained share the oldest browser events
// make room. It never removes an event the server side reported, and returns
// how many events it removed.
func issueMakeBrowserEventRoom(ctx context.Context, q *sqlc.Queries, tx sqlc.DBTX, app pgtype.UUID, retained int64, in RecordIssueParams) (int64, error) {
	share := in.Limits.BrowserShare()
	recent, err := q.IssueCountRecentBrowserEvents(ctx, tx, sqlc.IssueCountRecentBrowserEventsParams{AppID: app, Since: issueTime(in.Now.Add(-time.Minute))})
	if err != nil {
		return 0, err
	}
	if recent >= int64(share.EventsPerMinute) {
		return 0, &IssueLimitError{Resource: "browser_events_per_minute", Limit: int64(share.EventsPerMinute), Observed: recent + 1, Rate: true}
	}
	if retained < int64(share.EventsPerApp) {
		return 0, nil
	}
	evict := min(retained-int64(share.EventsPerApp)+1, api.IssueIngestPurgeBatch)
	deleted, err := q.IssueEvictOldestBrowserEvents(ctx, tx, sqlc.IssueEvictOldestBrowserEventsParams{AppID: app, BatchLimit: int32(evict)})
	if err != nil {
		return 0, err
	}
	if deleted == 0 {
		return 0, &IssueLimitError{Resource: "browser_events", Limit: int64(share.EventsPerApp), Observed: retained + 1, Rate: true}
	}
	return deleted, nil
}

func issueCheckBrowserGroupRoom(ctx context.Context, q *sqlc.Queries, tx sqlc.DBTX, app pgtype.UUID, limits api.IssueLimits) error {
	share := int64(limits.BrowserShare().IssuesPerApp)
	active, err := q.IssueCountActiveBrowser(ctx, tx, app)
	if err != nil {
		return err
	}
	if active >= share {
		return &IssueLimitError{Resource: "browser_issues", Limit: share, Observed: active + 1}
	}
	return nil
}
