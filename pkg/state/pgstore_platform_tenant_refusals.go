package state

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func (s *PgStore) AddPlatformTenantRefusals(ctx context.Context, rows []PlatformTenantRefusal) error {
	if len(rows) == 0 {
		return nil
	}
	var p sqlc.AddPlatformTenantRefusalsParams
	for _, r := range rows {
		tenant, account := issueUUID(r.TenantID), issueUUID(r.AccountID)
		if !tenant.Valid || !account.Valid || r.Refusals <= 0 || r.Limit < 0 {
			return ErrInvalidArgument
		}
		p.TenantIds = append(p.TenantIds, tenant)
		p.AccountIds = append(p.AccountIds, account)
		p.Days = append(p.Days, healthDate(&r.Day))
		p.Kinds = append(p.Kinds, r.Kind)
		p.Features = append(p.Features, strings.Join(r.Features, ","))
		p.Refusals = append(p.Refusals, r.Refusals)
		p.LimitValues = append(p.LimitValues, r.Limit)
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
			Day: healthDay(r.Day.Time), Kind: r.Kind, Features: r.Features, Refusals: r.Refusals, LastRefusedAt: r.LastRefusedAt.Time.UTC(),
			Limit: r.LimitValue})
	}
	return out, nil
}

func (s *PgStore) PrunePlatformTenantRefusals(ctx context.Context, before time.Time) (int64, error) {
	return sqlc.New().DeletePlatformTenantRefusalsBefore(ctx, s.pool, healthDate(&before))
}

func (s *PgStore) PlatformTenantUpgradeRefusals(ctx context.Context, accountID, tenantID string, since, now time.Time) (map[string][]PlatformTenantRefusal, error) {
	out := map[string][]PlatformTenantRefusal{}
	if !issueUUID(accountID).Valid || tenantID != "" && !issueUUID(tenantID).Valid {
		return out, nil
	}
	rows, err := sqlc.New().ListPlatformTenantUpgradeRefusals(ctx, s.pool, sqlc.ListPlatformTenantUpgradeRefusalsParams{
		AccountID: issueUUID(accountID), TenantID: issueUUID(tenantID), Since: healthDate(&since), Now: issueTime(now.UTC())})
	if err != nil {
		return nil, fmt.Errorf("platform tenant upgrade refusals: %w", err)
	}
	for _, r := range rows {
		out[r.TenantID] = append(out[r.TenantID], PlatformTenantRefusal{AccountID: accountID, TenantID: r.TenantID,
			Day: healthDay(r.Day.Time), Kind: r.Kind, Features: r.Features, Refusals: r.Refusals, LastRefusedAt: r.LastRefusedAt.Time.UTC(),
			Limit: r.LimitValue, OwnLimit: r.OwnLimit, DefaultLimit: r.DefaultLimit})
	}
	return out, nil
}

func (s *PgStore) PlatformTenantUpgradeSignals(ctx context.Context, accountID string) (map[string]PlatformTenantUpgradeMark, error) {
	out := map[string]PlatformTenantUpgradeMark{}
	if !issueUUID(accountID).Valid {
		return out, nil
	}
	rows, err := sqlc.New().ListPlatformTenantUpgradeSignals(ctx, s.pool, issueUUID(accountID))
	if err != nil {
		return nil, fmt.Errorf("platform tenant upgrade signals: %w", err)
	}
	for _, r := range rows {
		out[r.TenantID] = PlatformTenantUpgradeMark{PublishedAt: r.PublishedAt.Time.UTC(), RefusedThrough: r.RefusedThrough.Time.UTC()}
	}
	return out, nil
}

func (s *PgStore) PublishPlatformTenantUpgradeSignal(ctx context.Context, accountID string, mark PlatformTenantUpgradeMark, event api.CustomerUpgradeSignalEvent) error {
	account, tenant := issueUUID(accountID), issueUUID(event.TenantID)
	if !account.Valid || !tenant.Valid {
		return ErrInvalidArgument
	}
	data, err := json.Marshal(event)
	if err != nil {
		return fmt.Errorf("customer upgrade signal: %w", err)
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New()
		n, err := q.UpsertPlatformTenantUpgradeSignal(ctx, tx, sqlc.UpsertPlatformTenantUpgradeSignalParams{
			TenantID: tenant, AccountID: account, PublishedAt: issueTime(mark.PublishedAt.UTC()),
			RefusedThrough: issueTime(mark.RefusedThrough.UTC())})
		if err != nil {
			return fmt.Errorf("mark customer upgrade signal: %w", err)
		}
		if n == 0 {
			return ErrNotFound
		}
		if err := q.PublishCustomerHealthEvent(ctx, tx, sqlc.PublishCustomerHealthEventParams{
			AccountID: account, EventType: api.CustomerEventUpgradeSignal, Data: data}); err != nil {
			return fmt.Errorf("publish customer upgrade signal: %w", err)
		}
		return nil
	})
}
