package billing_test

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/billing"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261122132055 §8 amendment 2
func TestSandboxStorageCharge(t *testing.T) {
	const gibMonth = int64(1<<30) * api.ObjectStorageBillingHoursPerMonth
	rate := api.SandboxStorageMillicentsPerGiBMonth
	for _, tc := range []struct {
		name                string
		byteHours, included int64
		rate, want          int64
		wantErr             bool
	}{
		{name: "under the allowance", byteHours: 5 * gibMonth, included: 10 * gibMonth, rate: rate, want: 0},
		{name: "one GiB-month over", byteHours: 11 * gibMonth, included: 10 * gibMonth, rate: rate, want: 3_000},
		{name: "a part rounds up", byteHours: 10*gibMonth + 1, included: 10 * gibMonth, rate: rate, want: 1},
		{name: "no allowance", byteHours: 100 * gibMonth, rate: rate, want: 300_000},
		{name: "zero rate", byteHours: 100 * gibMonth, rate: 0, want: 0},
		{name: "huge stays exact", byteHours: math.MaxInt64, rate: rate, want: 35_301_101_064},
		{name: "negative", byteHours: -1, rate: rate, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := billing.SandboxStorageCharge(tc.byteHours, tc.included, tc.rate)
			if tc.wantErr {
				if !errors.Is(err, billing.ErrSandboxStoragePricing) {
					t.Fatalf("err = %v, want ErrSandboxStoragePricing", err)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("charge = %d (%v), want %d", got, err, tc.want)
			}
		})
	}
}

// adr: 20261122132055 §8 amendment 2 — the allowance follows the month's plans.
func TestSandboxStorageMonthAllowance(t *testing.T) {
	month := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC) // 30 days
	mid := month.AddDate(0, 0, 15)
	end := month.AddDate(0, 1, 0)
	free := func(p api.Plan) int64 { return api.SandboxPausedBytesFreePerAccount[p.PlanIndex()] * 730 }
	for _, tc := range []struct {
		name  string
		spans []state.PlanSpan
		want  int64
	}{
		{name: "pro all month", spans: []state.PlanSpan{{Plan: api.PlanPro, Start: month, End: end}}, want: free(api.PlanPro)},
		{name: "free all month", spans: []state.PlanSpan{{Plan: api.PlanFree, Start: month, End: end}}, want: 0},
		{name: "hobby then scale", spans: []state.PlanSpan{{Plan: api.PlanHobby, Start: month, End: mid},
			{Plan: api.PlanScale, Start: mid, End: end}}, want: free(api.PlanHobby)/2 + free(api.PlanScale)/2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := billing.SandboxStorageMonthAllowance(tc.spans, month)
			if err != nil || got != tc.want {
				t.Fatalf("allowance = %d (%v), want %d", got, err, tc.want)
			}
		})
	}
	if _, err := billing.SandboxStorageMonthAllowance([]state.PlanSpan{{Plan: "enterprise-x", Start: month, End: end}}, month); err == nil {
		t.Fatal("unknown plan: want an error")
	}
}
