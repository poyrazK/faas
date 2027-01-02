// adr: 20261231203032

package outbound

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/onebox-faas/faas/pkg/api"
)

// testChain says what the seller took, as of a final block.
type testChain struct {
	seller *x402Seller
	at     time.Time
	err    error
}

func (c *testChain) Settled(_ context.Context, asset, payer, nonce string) (bool, time.Time, error) {
	if asset != testUSDC || payer != testWallet {
		return false, c.at, errors.New("wrong payment")
	}
	c.seller.mu.Lock()
	defer c.seller.mu.Unlock()
	return c.seller.nonces[nonce], c.at, c.err
}

// A payment that got no clear answer is settled by what its network says, and
// its price is given back only when it can never be taken.
func TestPurchaseWorkerSettlesUnknownPayments(t *testing.T) {
	for _, tc := range []struct {
		name, mode, outcome, state string
		blockAfter                 time.Duration
		err                        error
		reserved, spent            int64
		settled                    int
	}{
		{"taken", "lost", "paid", "paid", 0, nil, 0, 10_000, 1},
		{"not taken", "refuse", "not_paid", "not_paid", 2 * time.Minute, nil, 0, 0, 0},
		{"can still be taken", "refuse", "pending", "unknown", 30 * time.Second, nil, 10_000, 0, 0},
		{"network down", "refuse", "failed", "unknown", 2 * time.Minute, errors.New("down"), 10_000, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPaidFixture(t, nil)
			f.seller.set(tc.mode)
			f.want(weather, true, "stays counted")
			start := f.now
			settled, err := NewPurchaseSettlements(prometheus.NewRegistry())
			if err != nil {
				t.Fatal(err)
			}
			chain := &testChain{seller: f.seller, at: start.Add(tc.blockAfter), err: tc.err}
			now := start.Add(3 * time.Minute)
			w := &PurchaseWorker{Purchases: f.store, Networks: map[string]PaymentNetwork{testNetwork: chain}, Log: slog.New(slog.DiscardHandler),
				Now: func() time.Time { return now }, Settled: settled}
			for range 2 { // the second round finds nothing due
				if err := w.Round(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			f.money(tc.settled, tc.reserved, tc.spent)
			var state string
			if err := f.pool.QueryRow(t.Context(), `SELECT state FROM agent_purchases`).Scan(&state); err != nil || state != tc.state {
				t.Fatalf("state %s, %v; want %s", state, err, tc.state)
			}
			if n := testutil.ToFloat64(settled.WithLabelValues(tc.outcome)); n != 1 {
				t.Fatalf("%s counted %v times", tc.outcome, n)
			}
			if tc.state != "unknown" {
				return
			}
			// It is looked up again later.
			chain.at, chain.err, now = start.Add(time.Hour), nil, now.Add(api.AgentPurchaseRecheckAfter+time.Second)
			if err := w.Round(t.Context()); err != nil {
				t.Fatal(err)
			}
			f.money(0, 0, 0)
		})
	}
}

func TestPurchaseWorkerWithoutANetworkKeepsPricesHeld(t *testing.T) {
	f := newPaidFixture(t, nil)
	f.seller.set("refuse")
	f.want(weather, true, "stays counted")
	w := &PurchaseWorker{Purchases: f.store, Log: slog.New(slog.DiscardHandler), Now: func() time.Time { return f.now.Add(time.Hour) }}
	if err := w.Round(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.money(0, 10_000, 0)
}
