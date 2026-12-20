package api

import (
	"fmt"
	"time"
)

const DefaultReleaseRecoveryValidationDays = 1

func ValidReleaseRecoveryValidationDays(days int) bool {
	return days == 1 || days == 3 || days == 7
}

func ReleaseRecoveryValidationSpan(days int) time.Duration {
	if days == 0 {
		days = DefaultReleaseRecoveryValidationDays
	}
	return time.Duration(days) * 24 * time.Hour
}

// ReleaseRecoveryValidationTarget is the success criterion for one fix.
// One basis point is one hundredth of a percentage point.
type ReleaseRecoveryValidationTarget struct {
	DropOffReductionBPS int `json:"drop_off_reduction_bps"`
	MinAccounts         int `json:"min_accounts"`
}

func (target ReleaseRecoveryValidationTarget) Validate() error {
	if target.DropOffReductionBPS < 1 || target.DropOffReductionBPS > 10_000 {
		return fmt.Errorf("drop-off reduction must be between 0.01 and 100 percentage points")
	}
	if target.MinAccounts < 1 || target.MinAccounts > AnalyticsQueryMaxUnits {
		return fmt.Errorf("minimum accounts per period must be between 1 and %d", AnalyticsQueryMaxUnits)
	}
	return nil
}
