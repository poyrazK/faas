package billing

import (
	"errors"
	"fmt"
	"math/big"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// ErrSandboxStoragePricing reports a sandbox storage charge that cannot be
// computed: a negative input, or a result past int64.
var ErrSandboxStoragePricing = errors.New("billing: invalid sandbox storage charge")

// SandboxStorageCharge prices a month of paused sandbox storage
// (ADR-20261122132055 §8 amendment 2) with the object-storage formula:
// ceil(max(byteHours − includedByteHours, 0) × rate ÷ (GiB × 730)) millicents.
func SandboxStorageCharge(byteHours, includedByteHours, millicentsPerGiBMonth int64) (int64, error) {
	if byteHours < 0 || includedByteHours < 0 || millicentsPerGiBMonth < 0 {
		return 0, ErrSandboxStoragePricing
	}
	over := max(byteHours-includedByteHours, 0)
	if over == 0 || millicentsPerGiBMonth == 0 {
		return 0, nil
	}
	divisor := big.NewInt(int64(1<<30) * api.ObjectStorageBillingHoursPerMonth)
	n := new(big.Int).Mul(big.NewInt(over), big.NewInt(millicentsPerGiBMonth))
	n.Add(n, new(big.Int).Sub(divisor, big.NewInt(1)))
	n.Quo(n, divisor)
	if !n.IsInt64() {
		return 0, ErrSandboxStoragePricing
	}
	return n.Int64(), nil
}

// SandboxStorageMonthAllowance is the month's free byte-hours: each plan's
// SandboxPausedBytesFreePerAccount × 730, weighted by the share of the month
// the plan was held, as object storage weighs its allowance
// (ADR-20261030093512). An unknown plan fails closed.
func SandboxStorageMonthAllowance(spans []state.PlanSpan, monthStart time.Time) (int64, error) {
	for _, span := range spans {
		if _, ok := api.LimitsFor(span.Plan); !ok {
			return 0, fmt.Errorf("billing: sandbox storage allowance: unknown plan %q", span.Plan)
		}
	}
	return state.WeightedMonthAllowance(spans, monthStart, func(plan api.Plan) int64 {
		return api.SandboxPausedBytesFreePerAccount[plan.PlanIndex()] * api.ObjectStorageBillingHoursPerMonth
	}), nil
}
