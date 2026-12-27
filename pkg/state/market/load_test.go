// adr: 20261224104108

package market_test

import (
	"fmt"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/market"
	marketstore "github.com/onebox-faas/faas/pkg/state/market"
)

// TestOneBuyerLoad measures a paid call's two transactions when every call
// is from one buyer, so all of them wait for the same two rows. It reports
// numbers and sets no bar, so it runs only on request:
//
//	FAAS_MARKET_LOAD=1 go test -v -run OneBuyerLoad ./pkg/state/market
func TestOneBuyerLoad(t *testing.T) {
	if os.Getenv("FAAS_MARKET_LOAD") == "" {
		t.Skip("set FAAS_MARKET_LOAD=1 to measure")
	}
	const calls = 3000
	for _, parallel := range []int{1, 16, 64} {
		t.Run(fmt.Sprintf("parallel=%d", parallel), func(t *testing.T) {
			s, _ := open(t)
			tm := shop(t, s, perCall(1), calls, calls)
			took := make([][]time.Duration, parallel)
			begin := time.Now()
			var wg sync.WaitGroup
			for worker := range parallel {
				wg.Go(func() {
					for range calls / parallel {
						id, start := uuid.NewString(), time.Now()
						if err := s.Reserve(t.Context(), id, tm, "", now, time.Hour); err != nil {
							t.Error(err)
							return
						}
						if _, err := s.Settle(t.Context(), id, marketstore.Result{Outcome: market.Succeeded}, now); err != nil {
							t.Error(err)
							return
						}
						took[worker] = append(took[worker], time.Since(start))
					}
				})
			}
			wg.Wait()
			elapsed, all := time.Since(begin), slices.Concat(took...)
			if len(all) == 0 {
				t.Fatal("no call finished")
			}
			slices.Sort(all)
			t.Logf("%d calls: %.0f/s, p50 %v, p95 %v", len(all), float64(len(all))/elapsed.Seconds(),
				all[len(all)/2].Round(10*time.Microsecond), all[len(all)*95/100].Round(10*time.Microsecond))
			wantBalance(t, s, int64(calls-len(all)), 0)
		})
	}
}
