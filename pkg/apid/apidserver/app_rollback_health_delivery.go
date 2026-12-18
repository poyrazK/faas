package apidserver

import (
	"context"
	"errors"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) runAppRollbackHealthDelivery(ctx context.Context) {
	store, ok := s.store.(state.AppRollbackHealthDeliveryStore)
	if !ok {
		return
	}
	ticker := time.NewTicker(api.DatabaseSwitchCheckInterval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		for range api.DatabaseSwitchBatch {
			work, cancel := context.WithTimeout(ctx, api.DatabaseSwitchCheckInterval)
			err := deliverAppRollbackHealth(work, store, time.Now().UTC())
			cancel()
			if err != nil {
				if ctx.Err() == nil && !errors.Is(err, state.ErrNotFound) {
					logCustomerFailure(s.log, "deliver rollback health observation", err)
				}
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func deliverAppRollbackHealth(ctx context.Context, store state.AppRollbackHealthDeliveryStore, now time.Time) error {
	d, err := store.ClaimAppRollbackHealth(ctx, now)
	if err != nil {
		return err
	}
	err = store.ApplyAppRollbackHealthDelivery(ctx, d)
	if err != nil && !errors.Is(err, state.ErrNotFound) && !errors.Is(err, state.ErrCheckedRollbackChanged) &&
		!errors.Is(err, state.ErrInvalidArgument) && !errors.Is(err, state.ErrLayerArtifactRetired) {
		// The lease provides the delay before retrying this observation.
		return err
	}
	return store.AcknowledgeAppRollbackHealth(ctx, d)
}
