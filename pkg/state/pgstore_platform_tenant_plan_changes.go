package state

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

const platformTenantPlanChangeCols = `id, account_id, tenant_id, plan_id, kind, via, status, effective_at,
	claimed_at, resolved_at, created_at`

func scanPlatformTenantPlanChange(row pgx.Row) (PlatformTenantPlanChange, error) {
	var c PlatformTenantPlanChange
	err := row.Scan(&c.ID, &c.AccountID, &c.TenantID, &c.PlanID, &c.Kind, &c.Via, &c.Status, &c.EffectiveAt,
		&c.ClaimedAt, &c.ResolvedAt, &c.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return PlatformTenantPlanChange{}, ErrNotFound
	}
	if err != nil {
		return PlatformTenantPlanChange{}, err
	}
	c.EffectiveAt, c.CreatedAt = c.EffectiveAt.UTC(), c.CreatedAt.UTC()
	if c.ClaimedAt != nil {
		t := c.ClaimedAt.UTC()
		c.ClaimedAt = &t
	}
	if c.ResolvedAt != nil {
		t := c.ResolvedAt.UTC()
		c.ResolvedAt = &t
	}
	return c, nil
}

func (s *PgStore) CountPlatformTenantPlanChangesSince(ctx context.Context, accountID, tenantID string, since time.Time) (int, error) {
	var n int
	if err := s.pool.QueryRow(ctx, `select count(*) from platform_tenant_plan_changes
		where account_id = $1::uuid and tenant_id = $2::uuid and created_at >= $3`, accountID, tenantID, since.UTC()).Scan(&n); err != nil {
		return 0, fmt.Errorf("count tenant plan changes: %w", err)
	}
	return n, nil
}

// RecordPlatformTenantPlanChange cancels the pending change and inserts c
// in one transaction; the pending unique index keeps one per tenant.
func (s *PgStore) RecordPlatformTenantPlanChange(ctx context.Context, c PlatformTenantPlanChange) (PlatformTenantPlanChange, error) {
	if err := validatePlatformTenantPlanChange(c); err != nil {
		return PlatformTenantPlanChange{}, err
	}
	status := PlatformTenantPlanChangeApplied
	if c.Kind == PlatformTenantPlanChangeDowngrade {
		status = PlatformTenantPlanChangePending
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return PlatformTenantPlanChange{}, fmt.Errorf("begin tenant plan change: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `update platform_tenant_plan_changes set status = 'cancelled', resolved_at = now()
		where account_id = $1::uuid and tenant_id = $2::uuid and status = 'pending'`, c.AccountID, c.TenantID); err != nil {
		return PlatformTenantPlanChange{}, fmt.Errorf("cancel pending tenant plan change: %w", err)
	}
	out, err := scanPlatformTenantPlanChange(tx.QueryRow(ctx, `insert into platform_tenant_plan_changes
			(account_id, tenant_id, plan_id, kind, via, status, effective_at, resolved_at)
		select t.account_id, t.id, p.id, $4, $5, $6, $7, case when $6 = 'pending' then null else now() end
		  from platform_tenants t join platform_tenant_plans p on p.account_id = t.account_id and p.id = $3::uuid
		 where t.account_id = $1::uuid and t.id = $2::uuid
		returning `+platformTenantPlanChangeCols, c.AccountID, c.TenantID, c.PlanID, c.Kind, c.Via, status, c.EffectiveAt.UTC()))
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return PlatformTenantPlanChange{}, err
		}
		return PlatformTenantPlanChange{}, fmt.Errorf("insert tenant plan change: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return PlatformTenantPlanChange{}, fmt.Errorf("commit tenant plan change: %w", err)
	}
	return out, nil
}

func (s *PgStore) PendingPlatformTenantPlanChange(ctx context.Context, accountID, tenantID string) (PlatformTenantPlanChange, error) {
	c, err := scanPlatformTenantPlanChange(s.pool.QueryRow(ctx, `select `+platformTenantPlanChangeCols+`
		from platform_tenant_plan_changes where account_id = $1::uuid and tenant_id = $2::uuid and status = 'pending'`,
		accountID, tenantID))
	if err != nil && !errors.Is(err, ErrNotFound) {
		return PlatformTenantPlanChange{}, fmt.Errorf("get pending tenant plan change: %w", err)
	}
	return c, err
}

func (s *PgStore) CancelPendingPlatformTenantPlanChange(ctx context.Context, accountID, tenantID string) error {
	if _, err := s.pool.Exec(ctx, `update platform_tenant_plan_changes set status = 'cancelled', resolved_at = now()
		where account_id = $1::uuid and tenant_id = $2::uuid and status = 'pending'`, accountID, tenantID); err != nil {
		return fmt.Errorf("cancel pending tenant plan change: %w", err)
	}
	return nil
}

// ClaimDuePlatformTenantPlanChange leases the oldest due change; SKIP
// LOCKED lets apid replicas claim different ones.
func (s *PgStore) ClaimDuePlatformTenantPlanChange(ctx context.Context, now time.Time, lease time.Duration) (PlatformTenantPlanChange, error) {
	c, err := scanPlatformTenantPlanChange(s.pool.QueryRow(ctx, `update platform_tenant_plan_changes set claimed_at = $1
		where id = (select id from platform_tenant_plan_changes
		             where status = 'pending' and effective_at <= $1 and (claimed_at is null or claimed_at < $2)
		             order by effective_at limit 1 for update skip locked)
		returning `+platformTenantPlanChangeCols, now.UTC(), now.UTC().Add(-lease)))
	if err != nil && !errors.Is(err, ErrNotFound) {
		return PlatformTenantPlanChange{}, fmt.Errorf("claim due tenant plan change: %w", err)
	}
	return c, err
}

func (s *PgStore) ResolvePlatformTenantPlanChange(ctx context.Context, id, status string) error {
	if status != PlatformTenantPlanChangeApplied && status != PlatformTenantPlanChangeCancelled {
		return errors.New("state: a plan change resolves to applied or cancelled")
	}
	tag, err := s.pool.Exec(ctx, `update platform_tenant_plan_changes set status = $2, resolved_at = now()
		where id = $1::uuid and status = 'pending'`, id, status)
	if err != nil {
		return fmt.Errorf("resolve tenant plan change: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
