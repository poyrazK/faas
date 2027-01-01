// adr: 20261223123851 amendment 1
package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/onebox-faas/faas/pkg/aimodels"
)

type fakeAIModelWatcher struct {
	spend []aimodels.SupplierSpend
	err   error
}

func (f fakeAIModelWatcher) SupplierSpendToday(context.Context) ([]aimodels.SupplierSpend, error) {
	return f.spend, f.err
}

func (f fakeAIModelWatcher) UnmatchedPurchases(context.Context, time.Duration) (int64, error) {
	return 2, nil
}

func TestAIModelGauges(t *testing.T) {
	g := newAIModelGauges(prometheus.NewRegistry())
	one := []aimodels.SupplierSpend{{Supplier: "a", SpentMillicents: 80, DailyCostLimitMillicents: 100}}
	if err := g.refresh(t.Context(), fakeAIModelWatcher{spend: one}); err != nil {
		t.Fatal(err)
	}
	if err := g.refresh(t.Context(), fakeAIModelWatcher{err: errors.New("down")}); err == nil {
		t.Fatal("a failed read must be reported")
	}
	if got := testutil.ToFloat64(g.spend.WithLabelValues("a")); got != 0.8 {
		t.Errorf("a failed read must keep the last ratio, got %v", got)
	}
	if got := testutil.ToFloat64(g.unmatched); got != 2 {
		t.Errorf("unmatched = %v", got)
	}
	if err := g.refresh(t.Context(), fakeAIModelWatcher{}); err != nil || testutil.CollectAndCount(g.spend) != 0 {
		t.Errorf("a supplier turned off must leave the gauge: %v", err)
	}
}
