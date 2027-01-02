package outbound

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/purchases"
)

// PurchaseWorker moves on purchases that no call will (ADR-20261231203032
// §4): a step that ran out, and a payment of which nobody knows whether the
// seller took it.
type PurchaseWorker struct {
	Purchases PurchaseSettlementStore
	// Networks can say what became of a payment, by network. A payment on
	// another one stays unknown, and its price stays held.
	Networks map[string]PaymentNetwork
	Log      *slog.Logger
	Now      func() time.Time
	// Settled counts payments by what the worker found.
	Settled *prometheus.CounterVec
}

// PurchaseSettlementStore is what the worker needs of purchases.Store.
type PurchaseSettlementStore interface {
	Sweep(ctx context.Context, now time.Time, limit int) (int, error)
	ClaimUnsettled(ctx context.Context, networks []string, now time.Time, limit int) ([]purchases.Unsettled, error)
	RecordTaken(ctx context.Context, id uuid.UUID, now time.Time) (purchases.Purchase, error)
	RecordNotPaid(ctx context.Context, id uuid.UUID, now time.Time) (purchases.Purchase, error)
}

// PaymentNetwork reports whether a payment was settled, as of a final moment.
type PaymentNetwork interface {
	Settled(ctx context.Context, asset, payer, nonce string) (used bool, at time.Time, err error)
}

// NewPurchaseSettlements registers the worker's counter on reg.
func NewPurchaseSettlements(reg prometheus.Registerer) (*prometheus.CounterVec, error) {
	c := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "agent_purchase_settlements_total",
		Help: "Agent purchases whose payment was unknown, by what its network said: paid, not_paid, pending or failed (ADR-20261231203032)."}, []string{"outcome"})
	if err := reg.Register(c); err != nil {
		return nil, fmt.Errorf("register purchase metrics: %w", err)
	}
	return c, nil
}

const purchaseLookupTimeout = 10 * time.Second

// Run works until ctx ends.
func (w *PurchaseWorker) Run(ctx context.Context) {
	ticker := time.NewTicker(api.AgentPurchaseSweepInterval)
	defer ticker.Stop()
	for {
		if err := w.Round(ctx); err != nil && ctx.Err() == nil {
			w.Log.ErrorContext(ctx, "agent purchases: round failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Round handles what is due now.
func (w *PurchaseWorker) Round(ctx context.Context) error {
	_, err := w.Purchases.Sweep(ctx, w.now(), api.AgentPurchaseSweepMax)
	if len(w.Networks) == 0 {
		return err
	}
	due, claimErr := w.Purchases.ClaimUnsettled(ctx, slices.Sorted(maps.Keys(w.Networks)), w.now(), api.AgentPurchaseSweepMax)
	for _, p := range due {
		outcome, err := w.settle(ctx, p)
		if err != nil {
			w.Log.WarnContext(ctx, "agent purchases: payment not looked up", "purchase_id", p.ID, "network", p.Network, "error", err)
		}
		if w.Settled != nil {
			w.Settled.WithLabelValues(outcome).Inc()
		}
	}
	return errors.Join(err, claimErr)
}

func (w *PurchaseWorker) settle(ctx context.Context, p purchases.Unsettled) (string, error) {
	look, cancel := context.WithTimeout(ctx, purchaseLookupTimeout)
	defer cancel()
	used, at, err := w.Networks[p.Network].Settled(look, p.Asset, p.WalletAddress, p.Nonce.String)
	switch {
	case err != nil:
		return "failed", err
	case used:
		_, err = w.Purchases.RecordTaken(ctx, p.ID, w.now())
		return outcomeOf("paid", err)
	case !at.After(p.ExpiresAt):
		// The network has not reached the end of the payment's validity.
		return "pending", nil
	}
	_, err = w.Purchases.RecordNotPaid(ctx, p.ID, w.now())
	return outcomeOf("not_paid", err)
}

func outcomeOf(outcome string, err error) (string, error) {
	if err != nil {
		return "failed", fmt.Errorf("record %s purchase: %w", outcome, err)
	}
	return outcome, nil
}

func (w *PurchaseWorker) now() time.Time {
	if w.Now != nil {
		return w.Now()
	}
	return time.Now()
}
