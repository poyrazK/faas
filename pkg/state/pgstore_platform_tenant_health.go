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
		ComputedAt: row.ComputedAt.Time.UTC(), BandEventDay: healthDatePtr(row.BandEventDay), DropEventDay: healthDatePtr(row.DropEventDay)}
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
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New()
		if err := q.UpsertPlatformTenantHealth(ctx, tx, sqlc.UpsertPlatformTenantHealthParams{
			TenantID: issueUUID(h.TenantID), AccountID: issueUUID(h.AccountID),
			Score: int32(h.Owner.Score), Band: h.Owner.Band, Reasons: owner, //nolint:gosec // 0..100
			TenantScore: int32(h.Tenant.Score), TenantBand: h.Tenant.Band, TenantReasons: tenant, //nolint:gosec // 0..100
			ComputedAt: issueTime(h.ComputedAt.UTC()), BandEventDay: healthDate(h.BandEventDay), DropEventDay: healthDate(h.DropEventDay),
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
