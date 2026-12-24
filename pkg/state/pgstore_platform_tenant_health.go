package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func healthDate(t *time.Time) pgtype.Date {
	if t == nil {
		return pgtype.Date{}
	}
	return pgtype.Date{Time: healthDay(*t), Valid: true}
}

func healthDatePtr(d pgtype.Date) *time.Time {
	if !d.Valid {
		return nil
	}
	t := healthDay(d.Time)
	return &t
}

func healthReasonsJSON(rs []api.CustomerHealthReason) ([]byte, error) {
	if rs == nil {
		rs = []api.CustomerHealthReason{}
	}
	return json.Marshal(rs)
}

func (s *PgStore) PlatformTenantHealth(ctx context.Context, accountID, tenantID string) (PlatformTenantHealth, error) {
	if !issueUUID(accountID).Valid || !issueUUID(tenantID).Valid {
		return PlatformTenantHealth{}, ErrNotFound
	}
	row, err := sqlc.New().GetPlatformTenantHealth(ctx, s.pool, sqlc.GetPlatformTenantHealthParams{
		AccountID: issueUUID(accountID), TenantID: issueUUID(tenantID)})
	if errors.Is(err, pgx.ErrNoRows) {
		return PlatformTenantHealth{}, ErrNotFound
	}
	if err != nil {
		return PlatformTenantHealth{}, fmt.Errorf("platform tenant health: %w", err)
	}
	h := PlatformTenantHealth{AccountID: issueID(row.AccountID), TenantID: issueID(row.TenantID),
		Owner:      api.CustomerHealth{Score: int(row.Score), Band: row.Band},
		Tenant:     api.CustomerHealth{Score: int(row.TenantScore), Band: row.TenantBand},
		ComputedAt: row.ComputedAt.Time.UTC(), BandEventDay: healthDatePtr(row.BandEventDay), DropEventDay: healthDatePtr(row.DropEventDay),
		PublishedBand: row.PublishedBand.String}
	if err := json.Unmarshal(row.Reasons, &h.Owner.Reasons); err != nil {
		return PlatformTenantHealth{}, fmt.Errorf("platform tenant health reasons: %w", err)
	}
	if err := json.Unmarshal(row.TenantReasons, &h.Tenant.Reasons); err != nil {
		return PlatformTenantHealth{}, fmt.Errorf("platform tenant health reasons: %w", err)
	}
	return h, nil
}

func (s *PgStore) SavePlatformTenantHealth(ctx context.Context, h PlatformTenantHealth) error {
	if !issueUUID(h.AccountID).Valid || !issueUUID(h.TenantID).Valid {
		return ErrInvalidArgument
	}
	owner, err := healthReasonsJSON(h.Owner.Reasons)
	if err != nil {
		return err
	}
	tenant, err := healthReasonsJSON(h.Tenant.Reasons)
	if err != nil {
		return err
	}
	events := make([]sqlc.PublishCustomerHealthEventParams, 0, len(h.Events))
	for _, e := range h.Events {
		data, err := json.Marshal(e.Data)
		if err != nil {
			return fmt.Errorf("customer health event: %w", err)
		}
		events = append(events, sqlc.PublishCustomerHealthEventParams{AccountID: issueUUID(h.AccountID), EventType: e.Type, Data: data})
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New()
		if err := q.UpsertPlatformTenantHealth(ctx, tx, sqlc.UpsertPlatformTenantHealthParams{
			TenantID: issueUUID(h.TenantID), AccountID: issueUUID(h.AccountID),
			Score: int32(h.Owner.Score), Band: h.Owner.Band, Reasons: owner, //nolint:gosec // 0..100
			TenantScore: int32(h.Tenant.Score), TenantBand: h.Tenant.Band, TenantReasons: tenant, //nolint:gosec // 0..100
			ComputedAt: issueTime(h.ComputedAt.UTC()), BandEventDay: healthDate(h.BandEventDay), DropEventDay: healthDate(h.DropEventDay),
			PublishedBand: pgtype.Text{String: h.PublishedBand, Valid: h.PublishedBand != ""},
		}); err != nil {
			return fmt.Errorf("save platform tenant health: %w", err)
		}
		day := h.ComputedAt
		if err := q.UpsertPlatformTenantHealthDay(ctx, tx, sqlc.UpsertPlatformTenantHealthDayParams{
			TenantID: issueUUID(h.TenantID), Day: healthDate(&day), AccountID: issueUUID(h.AccountID),
			Score: int32(h.Owner.Score), Band: h.Owner.Band, //nolint:gosec // 0..100
		}); err != nil {
			return fmt.Errorf("save platform tenant health day: %w", err)
		}
		for _, e := range events {
			if err := q.PublishCustomerHealthEvent(ctx, tx, e); err != nil {
				return fmt.Errorf("publish customer health event: %w", err)
			}
		}
		return nil
	})
}

func (s *PgStore) PlatformTenantHealthDays(ctx context.Context, accountID, tenantID string, since time.Time) ([]PlatformTenantHealthDay, error) {
	if !issueUUID(accountID).Valid || !issueUUID(tenantID).Valid {
		return []PlatformTenantHealthDay{}, nil
	}
	rows, err := sqlc.New().ListPlatformTenantHealthDays(ctx, s.pool, sqlc.ListPlatformTenantHealthDaysParams{
		AccountID: issueUUID(accountID), TenantID: issueUUID(tenantID), Since: healthDate(&since)})
	if err != nil {
		return nil, fmt.Errorf("platform tenant health days: %w", err)
	}
	out := make([]PlatformTenantHealthDay, 0, len(rows))
	for _, r := range rows {
		out = append(out, PlatformTenantHealthDay{Day: healthDay(r.Day.Time), Score: int(r.Score), Band: r.Band})
	}
	return out, nil
}

func (s *PgStore) PrunePlatformTenantHealthDays(ctx context.Context, before time.Time) (int64, error) {
	return sqlc.New().DeletePlatformTenantHealthDaysBefore(ctx, s.pool, healthDate(&before))
}

func (s *PgStore) PlatformTenantHealthAccounts(ctx context.Context, after string, limit int) ([]string, error) {
	cursor := issueUUID(after)
	if !cursor.Valid {
		cursor = pgtype.UUID{Valid: true} // the nil UUID sorts first
	}
	ids, err := sqlc.New().ListPlatformTenantHealthAccounts(ctx, s.pool, sqlc.ListPlatformTenantHealthAccountsParams{
		After: cursor, RowLimit: int32(min(limit, 10_000))}) //nolint:gosec // bounded
	if err != nil {
		return nil, fmt.Errorf("platform tenant health accounts: %w", err)
	}
	return ids, nil
}

func (s *PgStore) AccountPlatformTenantHealth(ctx context.Context, accountID string) (map[string]PlatformTenantHealth, error) {
	out := map[string]PlatformTenantHealth{}
	if !issueUUID(accountID).Valid {
		return out, nil
	}
	rows, err := sqlc.New().ListAccountPlatformTenantHealth(ctx, s.pool, issueUUID(accountID))
	if err != nil {
		return nil, fmt.Errorf("account platform tenant health: %w", err)
	}
	for _, r := range rows {
		h := PlatformTenantHealth{AccountID: accountID, TenantID: r.TenantID,
			Owner:      api.CustomerHealth{Score: int(r.Score), Band: r.Band},
			ComputedAt: r.ComputedAt.Time.UTC(), BandEventDay: healthDatePtr(r.BandEventDay), DropEventDay: healthDatePtr(r.DropEventDay),
			PublishedBand: r.PublishedBand.String}
		if err := json.Unmarshal(r.Reasons, &h.Owner.Reasons); err != nil {
			return nil, fmt.Errorf("platform tenant health reasons: %w", err)
		}
		out[r.TenantID] = h
	}
	return out, nil
}

func (s *PgStore) AccountPlatformTenantHealthDays(ctx context.Context, accountID string, since time.Time) (map[string][]PlatformTenantHealthDay, error) {
	out := map[string][]PlatformTenantHealthDay{}
	if !issueUUID(accountID).Valid {
		return out, nil
	}
	rows, err := sqlc.New().ListAccountPlatformTenantHealthDays(ctx, s.pool, sqlc.ListAccountPlatformTenantHealthDaysParams{
		AccountID: issueUUID(accountID), Since: healthDate(&since)})
	if err != nil {
		return nil, fmt.Errorf("account platform tenant health days: %w", err)
	}
	for _, r := range rows {
		out[r.TenantID] = append(out[r.TenantID], PlatformTenantHealthDay{Day: healthDay(r.Day.Time), Score: int(r.Score), Band: r.Band})
	}
	return out, nil
}

func (s *PgStore) PlatformTenantHealthSignals(ctx context.Context, accountID string, now, since time.Time, ahead time.Duration) (PlatformTenantHealthSignals, error) {
	out := PlatformTenantHealthSignals{OverdueStatements: map[string]int{}, AILimitRefusals: map[string]int64{},
		BudgetRefusalDays: map[string]int64{}, TrialsEnding: map[string]PlatformTenantTrialEnding{}}
	account := issueUUID(accountID)
	if !account.Valid {
		return out, nil
	}
	q := sqlc.New()
	overdue, err := q.CountPlatformTenantOverdueStatements(ctx, s.pool, sqlc.CountPlatformTenantOverdueStatementsParams{
		AccountID: account, Now: issueTime(now.UTC()), FreshSince: issueTime(now.Add(-api.ConsumerOverdueStatusMaxAge).UTC())})
	if err != nil {
		return out, fmt.Errorf("platform tenant overdue statements: %w", err)
	}
	for _, r := range overdue {
		out.OverdueStatements[r.TenantID] = int(r.Overdue)
	}
	refusals, err := q.CountPlatformTenantAILimitRefusals(ctx, s.pool, sqlc.CountPlatformTenantAILimitRefusalsParams{
		AccountID: account, Since: healthDate(&since)})
	if err != nil {
		return out, fmt.Errorf("platform tenant AI limit refusals: %w", err)
	}
	for _, r := range refusals {
		out.AILimitRefusals[r.TenantID] = r.Refusals
	}
	budgets, err := q.CountPlatformTenantBudgetRefusalDays(ctx, s.pool, sqlc.CountPlatformTenantBudgetRefusalDaysParams{
		AccountID: account, Since: healthDate(&since)})
	if err != nil {
		return out, fmt.Errorf("platform tenant budget refusals: %w", err)
	}
	for _, r := range budgets {
		out.BudgetRefusalDays[r.TenantID] = r.Days
	}
	trials, err := q.ListPlatformTenantTrialsEnding(ctx, s.pool, sqlc.ListPlatformTenantTrialsEndingParams{
		AccountID: account, Now: issueTime(now.UTC()), Until: issueTime(now.Add(ahead).UTC())})
	if err != nil {
		return out, fmt.Errorf("platform tenant trials ending: %w", err)
	}
	for _, r := range trials {
		out.TrialsEnding[r.TenantID] = PlatformTenantTrialEnding{EndsAt: r.EndsAt.Time.UTC(), PlanAfter: r.PlanAfter}
	}
	return out, nil
}

func (s *PgStore) TryAcquireCustomerHealthLock(ctx context.Context) (func(context.Context), bool, error) {
	return s.tryAcquireSessionAdvisoryLock(ctx, sessionAdvisoryLock{
		what:      "customer health pass",
		tryLock:   `select pg_try_advisory_lock(hashtextextended($1, 0))`,
		unlock:    `select pg_advisory_unlock(hashtextextended($1, 0))`,
		keyArg:    "customer-health-pass",
		retryWait: 50 * time.Millisecond,
	})
}
