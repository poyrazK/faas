package state

import (
	"context"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func (s *PgStore) AddPlatformTenantRefusals(ctx context.Context, rows []PlatformTenantRefusal) error {
	if len(rows) == 0 {
		return nil
	}
	var p sqlc.AddPlatformTenantRefusalsParams
	for _, r := range rows {
		tenant, account := issueUUID(r.TenantID), issueUUID(r.AccountID)
		if !tenant.Valid || !account.Valid || r.Refusals <= 0 {
			return ErrInvalidArgument
		}
		p.TenantIds = append(p.TenantIds, tenant)
		p.AccountIds = append(p.AccountIds, account)
		p.Days = append(p.Days, healthDate(&r.Day))
		p.Kinds = append(p.Kinds, r.Kind)
		p.Features = append(p.Features, r.Feature)
		p.Refusals = append(p.Refusals, r.Refusals)
		p.LastRefusedAts = append(p.LastRefusedAts, issueTime(r.LastRefusedAt.UTC()))
	}
	if err := sqlc.New().AddPlatformTenantRefusals(ctx, s.pool, p); err != nil {
		return fmt.Errorf("add platform tenant refusals: %w", err)
	}
	return nil
}

func (s *PgStore) AccountPlatformTenantRefusals(ctx context.Context, accountID string, since time.Time) (map[string][]PlatformTenantRefusal, error) {
	out := map[string][]PlatformTenantRefusal{}
	if !issueUUID(accountID).Valid {
		return out, nil
	}
	rows, err := sqlc.New().ListAccountPlatformTenantRefusals(ctx, s.pool, sqlc.ListAccountPlatformTenantRefusalsParams{
		AccountID: issueUUID(accountID), Since: healthDate(&since)})
	if err != nil {
		return nil, fmt.Errorf("account platform tenant refusals: %w", err)
	}
	for _, r := range rows {
		out[r.TenantID] = append(out[r.TenantID], PlatformTenantRefusal{AccountID: accountID, TenantID: r.TenantID,
			Day: healthDay(r.Day.Time), Kind: r.Kind, Feature: r.Feature, Refusals: r.Refusals, LastRefusedAt: r.LastRefusedAt.Time.UTC()})
	}
	return out, nil
}

func (s *PgStore) PrunePlatformTenantRefusals(ctx context.Context, before time.Time) (int64, error) {
	return sqlc.New().DeletePlatformTenantRefusalsBefore(ctx, s.pool, healthDate(&before))
}
