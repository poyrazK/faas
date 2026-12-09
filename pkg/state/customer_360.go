package state

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// Customer360Store reads what the owner's Customer 360 view
// (ADR-20261209093623) needs beyond the platform tenant stores. Every read
// is scoped to one account and a bounded window.
type Customer360Store interface {
	// Customer360TenantUsage sums the tenant's usage per app.
	Customer360TenantUsage(ctx context.Context, accountID, tenantID string, since, until time.Time) ([]Customer360AppUsage, error)
	// Customer360AppRequestTime is each app's total request time (all
	// callers), the denominator of the tenant's cost share.
	Customer360AppRequestTime(ctx context.Context, accountID string, appIDs []string, since, until time.Time) (map[string]int64, error)
	// Customer360Issues lists the canonical issues whose events were
	// verified to the tenant since the given time, most recent first.
	Customer360Issues(ctx context.Context, accountID, tenantID string, appIDs []string, since time.Time, limit int) ([]Customer360Issue, error)
}

// Customer360AppUsage is one tenant's usage of one app.
type Customer360AppUsage struct {
	AppID         string
	Requests      int64
	Errors        int64
	ComputeMS     int64
	ResponseBytes int64
}

// Customer360Issue is an issue that reached the tenant.
type Customer360Issue struct {
	ID          string
	AppID       string
	Environment string
	Title       string
	State       string
	FirstSeenAt time.Time
	LastSeenAt  time.Time
	ResolvedAt  *time.Time
	// Events and LastEventAt count only this tenant's events.
	Events      int64
	LastEventAt time.Time
}

var _ Customer360Store = (*PgStore)(nil)

func (s *PgStore) Customer360TenantUsage(ctx context.Context, accountID, tenantID string, since, until time.Time) ([]Customer360AppUsage, error) {
	if !until.After(since) {
		return nil, ErrInvalidArgument
	}
	rows, err := sqlc.New().Customer360TenantUsage(ctx, s.pool, sqlc.Customer360TenantUsageParams{
		AccountID: issueUUID(accountID), TenantID: issueUUID(tenantID), Since: issueTime(since.UTC()), Until: issueTime(until.UTC())})
	if err != nil {
		return nil, err
	}
	out := make([]Customer360AppUsage, 0, len(rows))
	for _, r := range rows {
		out = append(out, Customer360AppUsage{AppID: issueID(r.AppID), Requests: r.Requests, Errors: r.Errors,
			ComputeMS: r.ComputeMs, ResponseBytes: r.ResponseBytes})
	}
	return out, nil
}

func (s *PgStore) Customer360AppRequestTime(ctx context.Context, accountID string, appIDs []string, since, until time.Time) (map[string]int64, error) {
	out := map[string]int64{}
	if len(appIDs) == 0 {
		return out, nil
	}
	if !until.After(since) {
		return nil, ErrInvalidArgument
	}
	rows, err := sqlc.New().Customer360AppRequestTime(ctx, s.pool, sqlc.Customer360AppRequestTimeParams{
		AccountID: issueUUID(accountID), AppIds: customer360UUIDs(appIDs), Since: issueTime(since.UTC()), Until: issueTime(until.UTC())})
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[issueID(r.AppID)] = r.RequestTimeMs
	}
	return out, nil
}

func (s *PgStore) Customer360Issues(ctx context.Context, accountID, tenantID string, appIDs []string, since time.Time, limit int) ([]Customer360Issue, error) {
	if len(appIDs) == 0 || limit <= 0 {
		return []Customer360Issue{}, nil
	}
	rows, err := sqlc.New().Customer360Issues(ctx, s.pool, sqlc.Customer360IssuesParams{
		AccountID: issueUUID(accountID), TenantID: issueUUID(tenantID), AppIds: customer360UUIDs(appIDs),
		Since: issueTime(since.UTC()), RowLimit: int32(min(limit, 1000))}) //nolint:gosec // bounded above
	if err != nil {
		return nil, err
	}
	out := make([]Customer360Issue, 0, len(rows))
	for _, r := range rows {
		out = append(out, Customer360Issue{ID: issueID(r.ID), AppID: issueID(r.AppID), Environment: r.Environment,
			Title: r.Title, State: r.State, FirstSeenAt: r.FirstSeenAt.Time.UTC(), LastSeenAt: r.LastSeenAt.Time.UTC(),
			ResolvedAt: issueTimePtr(r.ResolvedAt), Events: r.Events, LastEventAt: r.LastEventAt.Time.UTC()})
	}
	return out, nil
}

func customer360UUIDs(ids []string) []pgtype.UUID {
	out := make([]pgtype.UUID, 0, len(ids))
	for _, id := range ids {
		if v := issueUUID(id); v.Valid {
			out = append(out, v)
		}
	}
	return out
}
