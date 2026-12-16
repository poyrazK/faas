package meter

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// tenantUserRetentionBatchSQL deletes platform tenant user minutes older
// than api.PlatformTenantUserRetention (ADR-20261209093623 slice 3). The
// tenant's usage minutes carry no user and keep their own retention.
const tenantUserRetentionBatchSQL = `DELETE FROM public.platform_tenant_user_minutes
WHERE ctid IN (
    SELECT ctid FROM public.platform_tenant_user_minutes
    WHERE window_start < $2
    LIMIT $1
)`

// RetentionOnceTenantUsers deletes expired user minutes in bounded batches.
func RetentionOnceTenantUsers(ctx context.Context, db retentionExecer, now time.Time) (int64, error) {
	cutoff := now.UTC().Add(-api.PlatformTenantUserRetention)
	var total int64
	for i := 0; i < MaxRetentionBatches; i++ {
		count, err := db.Exec(ctx, tenantUserRetentionBatchSQL, RetentionBatchSize, cutoff)
		if err != nil {
			return total, fmt.Errorf("tenant user retention batch %d: %w", i, err)
		}
		total += count
		if count < RetentionBatchSize {
			return total, nil
		}
	}
	return total, ErrRetentionBatchCap
}

// RetentionLoopTenantUsers runs RetentionOnceTenantUsers every interval.
func RetentionLoopTenantUsers(ctx context.Context, db retentionExecer, interval time.Duration, log *slog.Logger) {
	if interval <= 0 {
		interval = time.Hour
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			rows, err := RetentionOnceTenantUsers(ctx, db, now)
			if log == nil {
				continue
			}
			switch {
			case err == nil:
				log.Info("tenant user retention tick ok", "rows_deleted", rows)
			case errors.Is(err, ErrRetentionBatchCap):
				log.Warn("tenant user retention batch cap", "rows_deleted", rows, "err", err)
			default:
				log.Error("tenant user retention tick failed", "err", err)
			}
		}
	}
}
