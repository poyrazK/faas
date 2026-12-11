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
	// Customer360AppTraffic is each app's totals from every caller: the
	// denominator of the tenant's cost share and its health baseline.
	Customer360AppTraffic(ctx context.Context, accountID string, appIDs []string, since, until time.Time) (map[string]Customer360AppTraffic, error)
	// Customer360Issues lists the canonical issues whose events were
	// verified to the tenant in a window, or linked to it and open in the
	// window, most recent first.
	Customer360Issues(ctx context.Context, accountID, tenantID string, appIDs []string, since, until time.Time, limit int) ([]Customer360Issue, error)
	// Customer360AccountUsage is every tenant's usage per app, for the
	// ranked list.
	Customer360AccountUsage(ctx context.Context, accountID string, since, until time.Time) ([]Customer360TenantAppUsage, error)
	// Customer360AccountRevenue sums each tenant's current statement
	// revisions for exactly one period, per currency, ordered by tenant
	// and currency.
	Customer360AccountRevenue(ctx context.Context, accountID string, periodStart, periodEnd time.Time) ([]Customer360TenantRevenue, error)
	// Customer360AccountIssueCounts counts the canonical issues that
	// reached each tenant in a window.
	Customer360AccountIssueCounts(ctx context.Context, accountID string, appIDs []string, since, until time.Time) (map[string]Customer360IssueCount, error)
	// Customer360Activity lists the tenant's platform_tenant.* and
	// product.customer.* audit records in a window, newest first (slice 1c).
	Customer360Activity(ctx context.Context, accountID, tenantID string, since, until time.Time, limit int) ([]Customer360Activity, error)
	// Customer360SLOEpisodes lists the SLO burn alert episodes of the given
	// apps that opened or resolved in a window (slice 1c).
	Customer360SLOEpisodes(ctx context.Context, accountID string, appIDs []string, since, until time.Time, limit int) ([]Customer360SLOEpisode, error)
}

// Customer360Activity is one audit record about the tenant: its kind
// (platform_tenant.* or product.customer.*) and the app, plan or status it
// names, never its actor or other fields.
type Customer360Activity struct {
	ID     string
	Kind   string
	At     time.Time
	AppID  string
	Plan   string
	Status string
}

// Customer360SLOEpisode is one SLO burn alert episode of an app.
type Customer360SLOEpisode struct {
	ID         string
	AppID      string
	RuleName   string
	OpenedAt   time.Time
	ResolvedAt *time.Time
}

// Customer360SLOMetrics are the alert metrics that measure SLO burn: the
// app-wide burn rate and one customer SLO's budget burn (ADR-747).
var Customer360SLOMetrics = []string{"slo_burn_rate", "slo_budget_burn"}

// Customer360AppUsage is one tenant's usage of one app.
type Customer360AppUsage struct {
	AppID         string
	Requests      int64
	Errors        int64
	ComputeMS     int64
	ResponseBytes int64
}

// Customer360AppTraffic is one app's totals from every caller.
type Customer360AppTraffic struct {
	Requests      int64
	Errors        int64
	RequestTimeMS int64
}

// Customer360TenantAppUsage is one tenant's usage of one app.
type Customer360TenantAppUsage struct {
	TenantID string
	Customer360AppUsage
}

// Customer360TenantRevenue is one tenant's statement total in one currency.
type Customer360TenantRevenue struct {
	TenantID         string
	Currency         string
	AmountMillicents int64
}

// Customer360IssueCount counts the issues that reached one tenant.
type Customer360IssueCount struct {
	Issues     int64
	OpenIssues int64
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
	// Linked marks an issue the owner linked to the tenant (slice 4).
	Linked bool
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

func (s *PgStore) Customer360AppTraffic(ctx context.Context, accountID string, appIDs []string, since, until time.Time) (map[string]Customer360AppTraffic, error) {
	out := map[string]Customer360AppTraffic{}
	if len(appIDs) == 0 {
		return out, nil
	}
	if !until.After(since) {
		return nil, ErrInvalidArgument
	}
	rows, err := sqlc.New().Customer360AppTraffic(ctx, s.pool, sqlc.Customer360AppTrafficParams{
		AccountID: issueUUID(accountID), AppIds: customer360UUIDs(appIDs), Since: issueTime(since.UTC()), Until: issueTime(until.UTC())})
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[issueID(r.AppID)] = Customer360AppTraffic{Requests: r.Requests, Errors: r.Errors, RequestTimeMS: r.RequestTimeMs}
	}
	return out, nil
}

func (s *PgStore) Customer360Issues(ctx context.Context, accountID, tenantID string, appIDs []string, since, until time.Time, limit int) ([]Customer360Issue, error) {
	if len(appIDs) == 0 || limit <= 0 {
		return []Customer360Issue{}, nil
	}
	if !until.After(since) {
		return nil, ErrInvalidArgument
	}
	rows, err := sqlc.New().Customer360Issues(ctx, s.pool, sqlc.Customer360IssuesParams{
		AccountID: issueUUID(accountID), TenantID: issueUUID(tenantID), AppIds: customer360UUIDs(appIDs),
		Since: issueTime(since.UTC()), Until: issueTime(until.UTC()), RowLimit: int32(min(limit, 1000))}) //nolint:gosec // bounded above
	if err != nil {
		return nil, err
	}
	out := make([]Customer360Issue, 0, len(rows))
	for _, r := range rows {
		out = append(out, Customer360Issue{ID: issueID(r.ID), AppID: issueID(r.AppID), Environment: r.Environment,
			Title: r.Title, State: r.State, FirstSeenAt: r.FirstSeenAt.Time.UTC(), LastSeenAt: r.LastSeenAt.Time.UTC(),
			ResolvedAt: issueTimePtr(r.ResolvedAt), Events: r.Events, LastEventAt: r.LastEventAt.Time.UTC(), Linked: r.Linked})
	}
	return out, nil
}

func (s *PgStore) Customer360AccountUsage(ctx context.Context, accountID string, since, until time.Time) ([]Customer360TenantAppUsage, error) {
	if !until.After(since) {
		return nil, ErrInvalidArgument
	}
	rows, err := sqlc.New().Customer360AccountUsage(ctx, s.pool, sqlc.Customer360AccountUsageParams{
		AccountID: issueUUID(accountID), Since: issueTime(since.UTC()), Until: issueTime(until.UTC())})
	if err != nil {
		return nil, err
	}
	out := make([]Customer360TenantAppUsage, 0, len(rows))
	for _, r := range rows {
		out = append(out, Customer360TenantAppUsage{TenantID: issueID(r.PlatformTenantID), Customer360AppUsage: Customer360AppUsage{
			AppID: issueID(r.AppID), Requests: r.Requests, Errors: r.Errors, ComputeMS: r.ComputeMs}})
	}
	return out, nil
}

func (s *PgStore) Customer360AccountRevenue(ctx context.Context, accountID string, periodStart, periodEnd time.Time) ([]Customer360TenantRevenue, error) {
	rows, err := sqlc.New().Customer360AccountRevenue(ctx, s.pool, sqlc.Customer360AccountRevenueParams{
		AccountID: issueUUID(accountID), PeriodStart: issueTime(periodStart.UTC()), PeriodEnd: issueTime(periodEnd.UTC())})
	if err != nil {
		return nil, err
	}
	out := make([]Customer360TenantRevenue, 0, len(rows))
	for _, r := range rows {
		out = append(out, Customer360TenantRevenue{TenantID: issueID(r.PlatformTenantID), Currency: r.Currency, AmountMillicents: r.AmountMillicents})
	}
	return out, nil
}

func (s *PgStore) Customer360AccountIssueCounts(ctx context.Context, accountID string, appIDs []string, since, until time.Time) (map[string]Customer360IssueCount, error) {
	out := map[string]Customer360IssueCount{}
	if len(appIDs) == 0 {
		return out, nil
	}
	if !until.After(since) {
		return nil, ErrInvalidArgument
	}
	rows, err := sqlc.New().Customer360AccountIssueCounts(ctx, s.pool, sqlc.Customer360AccountIssueCountsParams{
		AccountID: issueUUID(accountID), AppIds: customer360UUIDs(appIDs), Since: issueTime(since.UTC()), Until: issueTime(until.UTC())})
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[issueID(r.PlatformTenantID)] = Customer360IssueCount{Issues: r.Issues, OpenIssues: r.OpenIssues}
	}
	return out, nil
}

func (s *PgStore) Customer360Activity(ctx context.Context, accountID, tenantID string, since, until time.Time, limit int) ([]Customer360Activity, error) {
	if limit <= 0 {
		return []Customer360Activity{}, nil
	}
	if !until.After(since) || !issueUUID(tenantID).Valid {
		return nil, ErrInvalidArgument
	}
	rows, err := sqlc.New().Customer360ActivityEvents(ctx, s.pool, sqlc.Customer360ActivityEventsParams{
		AccountID: issueUUID(accountID), TenantID: issueID(issueUUID(tenantID)), Since: issueTime(since.UTC()), Until: issueTime(until.UTC()),
		RowLimit: int32(min(limit, 1000))}) //nolint:gosec // bounded above
	if err != nil {
		return nil, err
	}
	out := make([]Customer360Activity, 0, len(rows))
	for _, r := range rows {
		out = append(out, Customer360Activity{ID: issueID(r.ID), Kind: r.Kind, At: r.ReceivedAt.Time.UTC(), AppID: r.AppID, Plan: r.Plan, Status: r.Status})
	}
	return out, nil
}

func (s *PgStore) Customer360SLOEpisodes(ctx context.Context, accountID string, appIDs []string, since, until time.Time, limit int) ([]Customer360SLOEpisode, error) {
	if len(appIDs) == 0 || limit <= 0 {
		return []Customer360SLOEpisode{}, nil
	}
	if !until.After(since) {
		return nil, ErrInvalidArgument
	}
	rows, err := sqlc.New().Customer360SLOEpisodes(ctx, s.pool, sqlc.Customer360SLOEpisodesParams{
		AccountID: issueUUID(accountID), AppIds: customer360UUIDs(appIDs), Metrics: Customer360SLOMetrics,
		Since: issueTime(since.UTC()), Until: issueTime(until.UTC()), RowLimit: int32(min(limit, 1000))}) //nolint:gosec // bounded above
	if err != nil {
		return nil, err
	}
	out := make([]Customer360SLOEpisode, 0, len(rows))
	for _, r := range rows {
		out = append(out, Customer360SLOEpisode{ID: issueID(r.ID), AppID: issueID(r.AppID), RuleName: r.RuleName,
			OpenedAt: r.OpenedAt.Time.UTC(), ResolvedAt: issueTimePtr(r.ResolvedAt)})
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
