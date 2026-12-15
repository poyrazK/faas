package releaserouting

import (
	"context"
	"log/slog"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/onebox-faas/faas/pkg/state"
)

// HandlerRetryWakeHealthCollector reads a wake backlog on scrape,
// independently of the retry worker.
type HandlerRetryWakeHealthCollector struct {
	read   func(context.Context) (int64, float64, error)
	log    *slog.Logger
	count  *prometheus.Desc
	oldest *prometheus.Desc
}

func NewHandlerRetryWakeHealthCollector(store state.ReleaseEventRoutingHandlerRetryWakeHealthStore, log *slog.Logger) *HandlerRetryWakeHealthCollector {
	return &HandlerRetryWakeHealthCollector{
		read: func(ctx context.Context) (int64, float64, error) {
			health, err := store.ReadReleaseEventRoutingHandlerRetryWakeHealth(ctx)
			return health.ReadyWakes, health.OldestReadyWakeSeconds, err
		},
		log: log,
		count: prometheus.NewDesc("apid_event_handler_retry_ready_wakes",
			"Event-triggered capacity retries ready for a committed worker attempt.", nil, nil),
		oldest: prometheus.NewDesc("apid_event_handler_retry_oldest_ready_wake_seconds",
			"Time since the oldest event trigger made a capacity retry ready, or zero when empty.", nil, nil),
	}
}

func NewHandlerRetrySlotReleaseWakeHealthCollector(store state.ReleaseEventRoutingHandlerRetrySlotReleaseWakeHealthStore, log *slog.Logger) *HandlerRetryWakeHealthCollector {
	return newHandlerRetryReconciliationWakeHealthCollector(store.ReadReleaseEventRoutingHandlerRetrySlotReleaseWakeHealth, log,
		"slot-release", "apid_event_handler_retry_slot_release_wakes_awaiting_reconciliation",
		"apid_event_handler_retry_oldest_slot_release_wake_awaiting_reconciliation_seconds")
}

func NewHandlerRetryCapacityChangeWakeHealthCollectors(store state.ReleaseEventRoutingHandlerRetryCapacityChangeWakeHealthStore, log *slog.Logger) []prometheus.Collector {
	return []prometheus.Collector{
		newHandlerRetryReconciliationWakeHealthCollector(store.ReadReleaseEventRoutingHandlerRetryConsumerIncreaseWakeHealth, log,
			"consumer limit increase", "apid_event_handler_retry_consumer_limit_increase_wakes_awaiting_reconciliation",
			"apid_event_handler_retry_oldest_consumer_limit_increase_wake_awaiting_reconciliation_seconds"),
		newHandlerRetryReconciliationWakeHealthCollector(store.ReadReleaseEventRoutingHandlerRetryPlanWakeHealth, log,
			"account plan upgrade", "apid_event_handler_retry_account_plan_upgrade_wakes_awaiting_reconciliation",
			"apid_event_handler_retry_oldest_account_plan_upgrade_wake_awaiting_reconciliation_seconds"),
	}
}

func newHandlerRetryReconciliationWakeHealthCollector(read func(context.Context) (state.ReleaseEventRoutingHandlerRetryReconciliationWakeHealth, error),
	log *slog.Logger, source, countMetric, oldestMetric string) *HandlerRetryWakeHealthCollector {
	return &HandlerRetryWakeHealthCollector{
		read: func(ctx context.Context) (int64, float64, error) {
			health, err := read(ctx)
			return health.WakesAwaitingReconciliation, health.OldestWakeSeconds, err
		},
		log: log,
		count: prometheus.NewDesc(countMetric,
			"Unconsumed "+source+" wakeups with an eligible committed wait.", nil, nil),
		oldest: prometheus.NewDesc(oldestMetric,
			"Age of the oldest "+source+" wakeup with an eligible committed wait, or zero when empty.", nil, nil),
	}
}

func (c *HandlerRetryWakeHealthCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- c.count
	ch <- c.oldest
}

func (c *HandlerRetryWakeHealthCollector) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(state.WithBackgroundWork(context.Background()), 2*time.Second)
	defer cancel()
	count, oldest, err := c.read(ctx)
	if err != nil {
		if c.log != nil {
			c.log.Warn("read handler retry wake health", "err", err)
		}
		return
	}
	ch <- prometheus.MustNewConstMetric(c.count, prometheus.GaugeValue, float64(count))
	ch <- prometheus.MustNewConstMetric(c.oldest, prometheus.GaugeValue, oldest)
}
