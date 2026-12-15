package apidserver

import (
	"context"

	"github.com/onebox-faas/faas/pkg/apid/releaserouting"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) runReleaseEventRoutingWatchWorker(ctx context.Context) {
	store, ok := s.store.(state.ReleaseEventRoutingWatchStore)
	if !ok {
		return
	}
	var changes <-chan db.Notification
	if s.notif != nil {
		notifications, cancel, err := s.notif.Subscribe(ctx, []string{db.NotifyReleaseEventRoutingChanged})
		if err != nil {
			s.log.Warn("subscribe to release event routing changes", "err", err)
		} else {
			defer cancel()
			changes = notifications
		}
	}
	releaserouting.Run(ctx, store, changes, s.log)
}

func (s *server) runReleaseEventRoutingReceiptWatchWorker(ctx context.Context) {
	if store, ok := s.store.(state.ReleaseEventRoutingReceiptWatchStore); ok {
		releaserouting.RunReceiptWatches(ctx, store, s.log)
	}
}

func (s *server) runReleaseEventRoutingRecoveryNoticeWorker(ctx context.Context) {
	if store, ok := s.store.(state.ReleaseEventRoutingRecoveryNoticeStore); ok {
		releaserouting.RunReceiptRecoveryNotices(ctx, store, s.log)
	}
}

func (s *server) runReleaseEventRoutingDeferredRetryWorker(ctx context.Context) {
	if store, ok := s.store.(state.ReleaseEventRoutingDeferredRetryStore); ok {
		releaserouting.RunDeferredRetries(ctx, store, s.log)
	}
}

func (s *server) runReleaseEventRoutingRetryBatchWorker(ctx context.Context) {
	if store, ok := s.store.(state.ReleaseEventRoutingRetryBatchWorkerStore); ok {
		releaserouting.RunRetryBatches(ctx, store, s.log)
	}
}

func (s *server) runReleaseEventRoutingRetryBatchNoticeWorker(ctx context.Context) {
	if store, ok := s.store.(state.ReleaseEventRoutingRetryBatchNoticeStore); ok {
		releaserouting.RunRetryBatchNotices(ctx, store, s.log)
	}
}

func (s *server) runReleaseEventRoutingRetryHandlerNoticeWorker(ctx context.Context) {
	if store, ok := s.store.(state.ReleaseEventRoutingRetryHandlerNoticeStore); ok {
		releaserouting.RunRetryHandlerNotices(ctx, store, s.log)
	}
}

func (s *server) runReleaseEventRoutingHandlerRetrySelectionWorker(ctx context.Context) {
	store, ok := s.store.(state.ReleaseEventRoutingHandlerRetrySelectionWorkerStore)
	if !ok {
		return
	}
	if pg, ok := store.(*state.PgStore); ok && s.ops != nil {
		store = pg.WithHandlerRetryCapacityObserver(s.ops.ObserveEventHandlerRetryCapacityAttempt)
	}
	var ready <-chan db.Notification
	if s.notif != nil {
		notifications, cancel, err := s.notif.Subscribe(ctx, []string{db.NotifyReleaseEventRoutingHandlerRetryReady})
		if err != nil {
			s.log.Warn("subscribe to ready release event routing handler retries", "err", err)
		} else {
			defer cancel()
			ready = notifications
		}
	}
	releaserouting.RunHandlerRetrySelections(ctx, store, ready, s.log)
}

func (s *server) runReleaseEventRoutingHandlerRetrySelectionNoticeWorker(ctx context.Context) {
	if store, ok := s.store.(state.ReleaseEventRoutingHandlerRetrySelectionNoticeStore); ok {
		releaserouting.RunHandlerRetrySelectionNotices(ctx, store, s.log)
	}
}

func (s *server) runReleaseEventRoutingHandlerRetryProtectionWarningWorker(ctx context.Context) {
	if store, ok := s.store.(state.ReleaseEventRoutingHandlerRetryProtectionWarningStore); ok {
		releaserouting.RunHandlerRetryProtectionWarnings(ctx, store, s.log)
	}
}
