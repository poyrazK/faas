package postgresexport

import (
	"context"
	"time"
)

const (
	backupClaimLeaseSeconds = 90
	backupClaimRenewEvery   = 20 * time.Second
)

// runBackupClaim keeps the short claim live during a bounded operation. A lost
// renewal interrupts external work, and the caller's final write still has to
// present the live claim token. Join the renewer before the next claim.
func runBackupClaim(ctx context.Context, renew func(context.Context) (int64, error), work func(context.Context) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(backupClaimRenewEvery)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				renewCtx, stop := context.WithTimeout(ctx, 5*time.Second)
				count, err := renew(renewCtx)
				stop()
				if settleBackupLease(count, err) != nil {
					cancel()
					return
				}
			}
		}
	}()
	err := work(ctx)
	cancel()
	<-done
	return err
}
