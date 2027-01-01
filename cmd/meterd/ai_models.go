package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/onebox-faas/faas/pkg/aimodelnotify"
	"github.com/onebox-faas/faas/pkg/aimodels"
	"github.com/onebox-faas/faas/pkg/mail"
)

// startAIModelBalanceNotices emails accounts whose allowance and credit for
// Gregale-supplied AI models run low (ADR-20261223123851 amendment 1).
// Without a mail transport nobody is warned: the API and CLI still show the
// balance.
func startAIModelBalanceNotices(ctx context.Context, notices aimodelnotify.Notices, store any, m mail.Sender,
	reg prometheus.Registerer, log *slog.Logger) {
	accounts, ok := store.(aimodelnotify.Accounts)
	if !ok || m == nil {
		log.Info("meterd: AI model balance notices off", "store", ok, "mail", m != nil)
		return
	}
	c := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "meterd_ai_model_balance_notices_total",
		Help: "Low-balance emails for Gregale-supplied AI models by outcome: sent, skipped (no verified email) or failed (tried again within minutes). ADR-20261223123851.",
	}, []string{"outcome"})
	for _, o := range []string{aimodelnotify.OutcomeSent, aimodelnotify.OutcomeSkipped, aimodelnotify.OutcomeFailed} {
		c.WithLabelValues(o).Add(0)
	}
	if reg != nil {
		reg.MustRegister(c)
	}
	n := &aimodelnotify.Notifier{Notices: notices, Accounts: accounts, Mail: meterdChannelMailer{m}, Log: log,
		Outcome: func(outcome string) { c.WithLabelValues(outcome).Inc() }}
	go n.Run(ctx)
}

const (
	aiModelWatchInterval = time.Minute
	// unmatchedPurchaseWindow keeps the alert up for a day after a paid
	// credit pack matched no account.
	unmatchedPurchaseWindow = 24 * time.Hour
)

// aiModelWatcher is what the operator gauges read; *aimodels.Store
// implements it.
type aiModelWatcher interface {
	SupplierSpendToday(ctx context.Context) ([]aimodels.SupplierSpend, error)
	UnmatchedPurchases(ctx context.Context, window time.Duration) (int64, error)
}

// aiModelGauges are the operator signals only the database has: a supplier's
// cost today against its daily limit, and paid credit no account got.
type aiModelGauges struct {
	spend     *prometheus.GaugeVec
	unmatched prometheus.Gauge
}

func newAIModelGauges(reg prometheus.Registerer) *aiModelGauges {
	g := &aiModelGauges{
		spend: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "meterd_ai_model_supplier_daily_spend_ratio",
			Help: "An enabled AI model supplier's settled cost this UTC day as a share of its daily limit; at 1 its models are paused. ADR-20261223123851.",
		}, []string{"supplier"}),
		unmatched: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "meterd_ai_model_unmatched_purchases",
			Help: "Paid AI credit packs of the last 24 hours that matched no account and need a refund. ADR-20261223123851.",
		}),
	}
	if reg != nil {
		reg.MustRegister(g.spend, g.unmatched)
	}
	return g
}

// refresh reads the gauges. A failed read keeps the last values.
func (g *aiModelGauges) refresh(ctx context.Context, w aiModelWatcher) error {
	suppliers, err := w.SupplierSpendToday(ctx)
	if err != nil {
		return err
	}
	unmatched, err := w.UnmatchedPurchases(ctx, unmatchedPurchaseWindow)
	if err != nil {
		return err
	}
	g.spend.Reset()
	for _, s := range suppliers {
		g.spend.WithLabelValues(s.Supplier).Set(float64(s.SpentMillicents) / float64(s.DailyCostLimitMillicents))
	}
	g.unmatched.Set(float64(unmatched))
	return nil
}

// watchAIModelSuppliers refreshes the gauges until ctx ends.
func watchAIModelSuppliers(ctx context.Context, w aiModelWatcher, g *aiModelGauges, log *slog.Logger) {
	ticker := time.NewTicker(aiModelWatchInterval)
	defer ticker.Stop()
	for {
		if err := g.refresh(ctx, w); err != nil && ctx.Err() == nil {
			log.Warn("meterd: AI model supplier check failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
