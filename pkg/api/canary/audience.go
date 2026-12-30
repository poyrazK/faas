package canary

import (
	"slices"
	"time"
)

// Audience is who a customer stage serves (ADR-20261224150000). A verified
// customer who matches any list is in it.
type Audience struct {
	// Customers are platform tenant IDs. A deploy request may also name
	// ref:EXTERNAL_REF; apid stores the tenant ID.
	Customers []string `json:"customers,omitempty"`
	// Plans are tenant plan names.
	Plans []string `json:"plans,omitempty"`
	// Cohorts are analytics cohort keys of the app's project environment.
	Cohorts []string `json:"cohorts,omitempty"`
}

// Empty reports whether the audience names nobody.
func (a Audience) Empty() bool {
	return len(a.Customers) == 0 && len(a.Plans) == 0 && len(a.Cohorts) == 0
}

// AudienceRequest is the audience a deploy asks for, with how long its stage
// runs at least ("" for the default).
type AudienceRequest struct {
	Audience
	Duration string `json:"duration,omitempty"`
}

// WithAudience puts a customer stage before preset's ladder. The result is a
// custom ladder, which is how the deployment row stores it.
func WithAudience(preset Preset, audience Audience, duration time.Duration) []CustomStage {
	stages := []CustomStage{{Percent: 0, Duration: duration.String(), Audience: &audience}}
	for _, s := range preset.Stages {
		stage := CustomStage{Percent: s.Percent, Duration: s.Duration.String(), MirrorClean: s.MirrorClean}
		if s.MinDuration > 0 {
			stage.MinDuration = s.MinDuration.String()
		}
		stages = append(stages, stage)
	}
	return stages
}

// ReservedStage reports whether a stage list sets a field only apid writes.
func ReservedStage(stages []CustomStage) bool {
	return slices.ContainsFunc(stages, func(s CustomStage) bool { return s.Audience != nil || s.MinDuration != "" })
}
