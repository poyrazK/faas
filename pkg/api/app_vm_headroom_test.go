package api_test

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20261116191801 amendment "headroom scales with RAM" — Linux skips
// memory.high delays under 10 ms, an overshoot of 1.25% of memory.high, so
// every size keeps well over that between memory.high and memory.max.
func TestAppVMHeadroomScalesWithRAM(t *testing.T) {
	for _, tc := range []struct{ ramMB, want int }{
		{128, 24}, {256, 24}, {512, 24}, {768, 24}, {1024, 32}, {1025, 33}, {2048, 64}, {4096, 128}, {8192, 256},
	} {
		if got := api.AppVMHeadroomMB(tc.ramMB); got != tc.want {
			t.Errorf("AppVMHeadroomMB(%d) = %d, want %d", tc.ramMB, got, tc.want)
		}
		if got, want := api.AppVMMemoryMaxMB(tc.ramMB), api.BillableRAMMB(tc.ramMB)+tc.want; got != want {
			t.Errorf("AppVMMemoryMaxMB(%d) = %d, want %d", tc.ramMB, got, want)
		}
		if gap, high := api.AppVMHeadroomMB(tc.ramMB), api.BillableRAMMB(tc.ramMB); gap*1000 < high*25 {
			t.Errorf("%d MB: headroom %d MB is under 2.5%% of memory.high %d MB: writes would not throttle", tc.ramMB, gap, high)
		}
	}
}
