package api_test

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestCanaryStepOf(t *testing.T) {
	for _, tc := range []struct {
		step, total int
		want        string
	}{
		{0, 4, "1 of 4"},
		{2, 4, "3 of 4"},
		{3, 4, "4 of 4"},
		{4, 4, "4 of 4"},  // past the last stage while completing
		{-1, 4, "1 of 4"}, // defensive
	} {
		if got := api.CanaryStepOf(tc.step, tc.total); got != tc.want {
			t.Errorf("CanaryStepOf(%d, %d) = %q, want %q", tc.step, tc.total, got, tc.want)
		}
	}
}
