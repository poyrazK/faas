package releaserouting

import (
	"context"
	"log/slog"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/state"
)

// Run reconciles durable routing revisions. Notifications reduce detection
// latency and the periodic pass covers reconnects and worker restarts.
func Run(ctx context.Context, store state.ReleaseEventRoutingWatchStore, changes <-chan db.Notification, log *slog.Logger) {
	ticker := time.NewTicker(api.PostReleaseWatchCheckIntervalSeconds * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		sweep(ctx, store, log)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case _, ok := <-changes:
			if !ok {
				changes = nil
				continue
			}
			// Coalesce bursts of writes from separate transactions.
			debounce := time.NewTimer(time.Second)
			select {
			case <-ctx.Done():
				debounce.Stop()
				return
			case <-debounce.C:
			}
		}
	}
}

func sweep(ctx context.Context, store state.ReleaseEventRoutingWatchStore, log *slog.Logger) {
	bounded, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ids, err := store.DueReleaseEventRoutingWatches(bounded, api.PostReleaseWatchBatchSize)
	if err != nil {
		if bounded.Err() == nil {
			log.Warn("list release event routing watches", "err", err)
		}
		return
	}
	for _, id := range ids {
		if bounded.Err() != nil {
			return
		}
		sample, cancel := context.WithTimeout(bounded, 2*time.Second)
		err := store.SampleReleaseEventRoutingWatch(sample, id)
		cancel()
		if err != nil {
			log.Warn("sample release event routing watch", "window", id, "err", err)
		}
	}
}

// RunReceiptWatches reconciles persisted receipts on startup and each poll.
func RunReceiptWatches(ctx context.Context, store state.ReleaseEventRoutingReceiptWatchStore, log *slog.Logger) {
	ticker := time.NewTicker(api.PostReleaseWatchCheckIntervalSeconds * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		sweepReceiptWatches(ctx, store, log)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func sweepReceiptWatches(ctx context.Context, store state.ReleaseEventRoutingReceiptWatchStore, log *slog.Logger) {
	bounded, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ids, err := store.DueReleaseEventRoutingReceiptWatches(bounded, api.PostReleaseWatchBatchSize)
	if err != nil {
		if bounded.Err() == nil {
			log.Warn("list release routing receipt watches", "err", err)
		}
		return
	}
	for _, id := range ids {
		if bounded.Err() != nil {
			break
		}
		sample, cancel := context.WithTimeout(bounded, 2*time.Second)
		err := store.SampleReleaseEventRoutingReceiptWatch(sample, id)
		cancel()
		if err != nil && bounded.Err() == nil {
			log.Warn("sample release routing receipt watch", "watch", id, "err", err)
		}
	}
}

// RunReceiptRecoveryNotices drains saved recovery outcomes on startup and each poll.
func RunReceiptRecoveryNotices(ctx context.Context, store state.ReleaseEventRoutingRecoveryNoticeStore, log *slog.Logger) {
	ticker := time.NewTicker(api.PostReleaseWatchCheckIntervalSeconds * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		sweepReceiptRecoveryNotices(ctx, store, log)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func sweepReceiptRecoveryNotices(ctx context.Context, store state.ReleaseEventRoutingRecoveryNoticeStore, log *slog.Logger) {
	bounded, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for range api.PostReleaseWatchBatchSize {
		if bounded.Err() != nil {
			return
		}
		sample, cancel := context.WithTimeout(bounded, 2*time.Second)
		worked, err := store.ProcessNextReleaseEventRoutingRecoveryNotice(sample)
		cancel()
		if err != nil && bounded.Err() == nil {
			log.Warn("process release event routing recovery notice", "err", err)
		}
		if !worked {
			return
		}
	}
}

// RunDeferredRetries resumes capacity-blocked routing retries on startup and each poll.
func RunDeferredRetries(ctx context.Context, store state.ReleaseEventRoutingDeferredRetryStore, log *slog.Logger) {
	runRoutingRetries(ctx, store.ProcessNextReleaseEventRoutingDeferredRetry, nil, log, "process deferred release event routing retry")
}

func RunRetryBatches(ctx context.Context, store state.ReleaseEventRoutingRetryBatchWorkerStore, log *slog.Logger) {
	runRoutingRetries(ctx, store.ProcessNextReleaseEventRoutingRetryBatchItem, nil, log, "process release event routing retry batch item")
}

func RunRetryBatchNotices(ctx context.Context, store state.ReleaseEventRoutingRetryBatchNoticeStore, log *slog.Logger) {
	runRoutingRetries(ctx, store.ProcessNextReleaseEventRoutingRetryBatchNotice, nil, log, "process release event routing retry batch notice")
}

func RunRetryHandlerNotices(ctx context.Context, store state.ReleaseEventRoutingRetryHandlerNoticeStore, log *slog.Logger) {
	runRoutingRetries(ctx, store.ProcessNextReleaseEventRoutingRetryHandlerNotice, nil, log, "process release event routing retry handler notice")
}

func RunHandlerRetrySelections(ctx context.Context, store state.ReleaseEventRoutingHandlerRetrySelectionWorkerStore, ready <-chan db.Notification, log *slog.Logger) {
	// Keep the next turn across bounded sweeps so both kinds of claim make
	// progress even when all turns have work.
	priorities := [...]state.HandlerRetrySelectionPriority{
		state.HandlerRetryReconcileFirst,
		state.HandlerRetryWakeFirst,
		state.HandlerRetryScheduledFirst,
	}
	next := 0
	var wakes state.HandlerRetryWakeRotation
	runRoutingRetries(ctx, func(ctx context.Context, now time.Time) (bool, error) {
		priority := priorities[next]
		next = (next + 1) % len(priorities)
		return store.ProcessNextReleaseEventRoutingHandlerRetrySelectionWithPriority(ctx, now, priority, &wakes)
	}, ready, log, "process release event routing handler retry selection")
}

func RunHandlerRetrySelectionNotices(ctx context.Context, store state.ReleaseEventRoutingHandlerRetrySelectionNoticeStore, log *slog.Logger) {
	runRoutingRetries(ctx, store.ProcessNextReleaseEventRoutingHandlerRetrySelectionNotice, nil, log, "process release event routing handler retry selection notice")
}

func RunHandlerRetryProtectionWarnings(ctx context.Context, store state.ReleaseEventRoutingHandlerRetryProtectionWarningStore, log *slog.Logger) {
	runRoutingRetries(ctx, store.ProcessNextReleaseEventRoutingHandlerRetryProtectionWarning, nil, log, "process release event routing handler retry protection warning")
}

func runRoutingRetries(ctx context.Context, process func(context.Context, time.Time) (bool, error), ready <-chan db.Notification, log *slog.Logger, message string) {
	ticker := time.NewTicker(api.PostReleaseWatchCheckIntervalSeconds * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		sweepRoutingRetries(ctx, process, log, message)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case _, ok := <-ready:
			if !ok {
				ready = nil
			}
		}
	}
}

func sweepRoutingRetries(ctx context.Context, process func(context.Context, time.Time) (bool, error), log *slog.Logger, message string) {
	bounded, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for range api.PostReleaseWatchBatchSize {
		if bounded.Err() != nil {
			return
		}
		sample, stop := context.WithTimeout(bounded, api.EventReplayBackfillRequestTimeout)
		worked, err := process(sample, time.Now().UTC())
		stop()
		if err != nil && bounded.Err() == nil {
			log.Warn(message, "err", err)
		}
		if !worked {
			return
		}
	}
}
