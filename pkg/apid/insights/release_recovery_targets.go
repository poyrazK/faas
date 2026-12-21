package insights

import "github.com/onebox-faas/faas/pkg/api"

const (
	ReleaseRecoveryTargetMet        = "target_met"
	ReleaseRecoveryTargetMissed     = "target_missed"
	ReleaseRecoveryInsufficientData = "insufficient_data"
)

type ReleaseRecoveryValidationAssessment struct {
	Status              string   `json:"status"`
	ObservedReductionPP *float64 `json:"observed_reduction_pp,omitempty"`
}

func AssessReleaseRecoveryValidation(validation ReleaseRecoveryValidation, target api.ReleaseRecoveryValidationTarget) ReleaseRecoveryValidationAssessment {
	before, after := validation.Before, validation.After
	result := ReleaseRecoveryValidationAssessment{Status: ReleaseRecoveryInsufficientData}
	if before.ReachedStep == 0 || after.ReachedStep == 0 {
		return result
	}
	// Compare the fractions directly so a result exactly on the target passes
	// regardless of how percentages are rounded for display.
	change, denominator := recoveryDropOffChange(before.HitPath, before.ReachedStep, after.HitPath, after.ReachedStep)
	difference := -change
	reduction := 100 * float64(difference) / float64(denominator)
	result.ObservedReductionPP = &reduction
	if before.ReachedStep < target.MinAccounts || after.ReachedStep < target.MinAccounts {
		return result
	}
	result.Status = ReleaseRecoveryTargetMissed
	if difference*10_000 >= int64(target.DropOffReductionBPS)*denominator {
		result.Status = ReleaseRecoveryTargetMet
	}
	return result
}

func recoveryDropOffChange(beforeHits, beforeReached, afterHits, afterReached int) (difference, denominator int64) {
	before, after := int64(beforeReached), int64(afterReached)
	return int64(afterHits)*before - int64(beforeHits)*after, before * after
}
