package state

import (
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
)

type ReleaseRetentionTarget struct {
	ImprovementBPS int `json:"improvement_bps"`
	MinAccounts    int `json:"min_accounts"`
}

func (target ReleaseRetentionTarget) Validate() error {
	if target.ImprovementBPS < 1 || target.ImprovementBPS > 10_000 {
		return fmt.Errorf("return rate improvement must be between 0.01 and 100 percentage points")
	}
	if target.MinAccounts < 1 || target.MinAccounts > api.AnalyticsQueryMaxUnits {
		return fmt.Errorf("minimum eligible accounts per group must be between 1 and %d", api.AnalyticsQueryMaxUnits)
	}
	return nil
}

type ReleaseRetentionAssessment struct {
	Status                string   `json:"status"`
	ObservedImprovementPP *float64 `json:"observed_improvement_pp,omitempty"`
}

func (target ReleaseRetentionTarget) Assess(beforeReturned, beforeEligible, afterReturned, afterEligible int) ReleaseRetentionAssessment {
	assessment := ReleaseRetentionAssessment{Status: "insufficient_data"}
	if beforeEligible <= 0 || afterEligible <= 0 {
		return assessment
	}
	before, after := int64(beforeEligible), int64(afterEligible)
	difference := int64(afterReturned)*before - int64(beforeReturned)*after
	denominator := before * after
	observed := 100 * float64(difference) / float64(denominator)
	assessment.ObservedImprovementPP = &observed
	if beforeEligible < target.MinAccounts || afterEligible < target.MinAccounts {
		return assessment
	}
	assessment.Status = "target_missed"
	if difference*10_000 >= int64(target.ImprovementBPS)*denominator {
		assessment.Status = "target_met"
	}
	return assessment
}
