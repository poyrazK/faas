package insights

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type ReleaseRecoveryValidation struct {
	ReleaseID          string                                           `json:"release_id,omitempty"`
	Before             ReleaseRecoveryValidationPeriod                  `json:"before"`
	After              ReleaseRecoveryValidationPeriod                  `json:"after"`
	ObservationUntil   time.Time                                        `json:"observation_until"`
	SavedAt            time.Time                                        `json:"saved_at"`
	OverlappingRelease *api.ProjectReleaseActivation                    `json:"overlapping_release,omitempty"`
	Segments           *ReleaseRecoveryValidationSegments               `json:"segments,omitempty"`
	RetentionSnapshots map[int]map[int]ReleaseRecoveryRetentionSnapshot `json:"retention_snapshots,omitempty"`
}

type ReleaseRecoveryValidationHistoryEntry struct {
	ActivationID string                               `json:"activation_id"`
	WindowDays   int                                  `json:"window_days"`
	Validation   ReleaseRecoveryValidation            `json:"validation"`
	Target       *api.ReleaseRecoveryValidationTarget `json:"target,omitempty"`
	Assessment   *ReleaseRecoveryValidationAssessment `json:"assessment,omitempty"`
}

// PreviousValidations returns the saved comparisons for fixes other than the
// current one, newest first. The current comparison is part of ReleaseRecovery.
func (recovery ReleaseRecovery) PreviousValidations() []ReleaseRecoveryValidationHistoryEntry {
	link := recovery.validationSettings
	if link == nil {
		return nil
	}
	var history []ReleaseRecoveryValidationHistoryEntry
	for activationID, validation := range link.Validations {
		if recovery.Fix != nil && recovery.Fix.ID == activationID {
			continue
		}
		target, assessment := link.validationTargetFor(activationID, &validation)
		history = append(history, ReleaseRecoveryValidationHistoryEntry{
			ActivationID: activationID, WindowDays: link.validationWindowDays(activationID),
			Validation: validation, Target: target, Assessment: assessment,
		})
	}
	slices.SortFunc(history, func(a, b ReleaseRecoveryValidationHistoryEntry) int {
		if bySaved := b.Validation.SavedAt.Compare(a.Validation.SavedAt); bySaved != 0 {
			return bySaved
		}
		if byActivation := b.Validation.After.From.Compare(a.Validation.After.From); byActivation != 0 {
			return byActivation
		}
		return cmp.Compare(a.ActivationID, b.ActivationID)
	})
	return history
}

func (link *ReleaseRecoveryLink) validationTargetFor(activationID string, validation *ReleaseRecoveryValidation) (*api.ReleaseRecoveryValidationTarget, *ReleaseRecoveryValidationAssessment) {
	target, ok := link.ValidationTargets[activationID]
	if !ok {
		return nil, nil
	}
	if validation == nil {
		return &target, nil
	}
	assessment := AssessReleaseRecoveryValidation(*validation, target)
	return &target, &assessment
}

type ReleaseRecoveryValidationPeriod struct {
	From        time.Time `json:"from"`
	Until       time.Time `json:"until"`
	Entrants    int       `json:"entrants"`
	ReachedStep int       `json:"reached_step"`
	Completed   int       `json:"completed"`
	HitPath     int       `json:"hit_path"`
}

type ReleaseRecoveryValidationStore interface {
	FunnelDropOffStore
	FunnelReleaseHistory
	ListReleaseRecoveryMembers(context.Context, string, string, string) (map[string]struct{}, error)
	SaveReleaseRecoveryValidation(context.Context, string, string, string, string, int, json.RawMessage) (json.RawMessage, error)
}

type ReleaseRecoveryValidationSchedule struct {
	Status  string     `json:"status"`
	ReadyAt *time.Time `json:"ready_at,omitempty"`
	Reason  string     `json:"reason,omitempty"`
}

type ReleaseRecoveryValidationSetup struct {
	WindowDays int                                  `json:"window_days"`
	Locked     bool                                 `json:"locked"`
	Target     *api.ReleaseRecoveryValidationTarget `json:"target,omitempty"`
	Options    []ReleaseRecoveryValidationOption    `json:"options"`
}

type ReleaseRecoveryValidationOption struct {
	Days      int       `json:"days"`
	ReadyAt   time.Time `json:"ready_at"`
	Available bool      `json:"available"`
}

func (recovery ReleaseRecovery) PreviewValidation(fix api.ProjectReleaseActivation, retentionDays int, now time.Time) (ReleaseRecoveryValidationSetup, error) {
	var setup ReleaseRecoveryValidationSetup
	window, err := funnelWindow(recovery.validationFunnel.Window)
	if err != nil {
		return setup, err
	}
	settings := recovery.validationSettings
	setup.WindowDays = settings.validationWindowDays(fix.ID)
	_, setup.Locked = settings.Validations[fix.ID]
	if target, ok := settings.ValidationTargets[fix.ID]; ok {
		setup.Target = &target
	}
	for _, days := range [...]int{1, 3, 7} {
		readyAt := fix.RecordedAt.UTC().Add(api.ReleaseRecoveryValidationSpan(days) + window)
		asOf := now
		if readyAt.After(asOf) {
			// The ranges compare a microsecond-truncated clock, so round the
			// readiness instant up to keep a nanosecond activation available.
			asOf = readyAt.Truncate(time.Microsecond)
			if asOf.Before(readyAt) {
				asOf = asOf.Add(time.Microsecond)
			}
		}
		_, _, err := releaseRecoveryValidationRanges(fix.RecordedAt, window, days, retentionDays, asOf)
		setup.Options = append(setup.Options, ReleaseRecoveryValidationOption{Days: days, ReadyAt: readyAt, Available: err == nil})
	}
	return setup, nil
}

func (recovery ReleaseRecovery) ValidationReadyAt() (time.Time, error) {
	if recovery.Fix == nil {
		return time.Time{}, invalid("choose a fix for this recovery report")
	}
	window, err := funnelWindow(recovery.validationFunnel.Window)
	if err != nil {
		return time.Time{}, err
	}
	return recovery.Fix.RecordedAt.UTC().Add(api.ReleaseRecoveryValidationSpan(recovery.ValidationWindowDays) + window), nil
}

func RecoveryValidationSchedule(ctx context.Context, store state.ReleaseRecoveryStore, environmentID string, recovery ReleaseRecovery) (*ReleaseRecoveryValidationSchedule, error) {
	if recovery.Fix == nil {
		return nil, nil
	}
	if recovery.Validation != nil {
		return &ReleaseRecoveryValidationSchedule{Status: "ready"}, nil
	}
	reason, err := store.ReleaseRecoveryValidationUnavailable(ctx, environmentID, recovery.ID, recovery.Fix.ID)
	if err != nil {
		return nil, err
	}
	if reason != "" {
		return &ReleaseRecoveryValidationSchedule{Status: "unavailable", Reason: reason}, nil
	}
	// A funnel without a usable window is reported, not returned as an error.
	if readyAt, windowErr := recovery.ValidationReadyAt(); windowErr == nil {
		return &ReleaseRecoveryValidationSchedule{Status: "scheduled", ReadyAt: &readyAt}, nil
	}
	return &ReleaseRecoveryValidationSchedule{Status: "unavailable", Reason: "The saved funnel has no usable conversion window."}, nil
}

// SaveRecoveryFixValidation runs the same comparison for on-demand and scheduled requests.
func SaveRecoveryFixValidation(ctx context.Context, store ReleaseRecoveryValidationStore, env state.ProjectEnvironment, review api.AnalyticsReleaseReview, recovery ReleaseRecovery, retentionDays int, now time.Time) (json.RawMessage, error) {
	readyAt, err := recovery.ValidationReadyAt()
	if err != nil {
		return nil, err
	}
	if now.UTC().Truncate(time.Microsecond).Before(readyAt) {
		return nil, &FunnelReleaseNotReady{ReadyAt: readyAt}
	}
	members, err := store.ListReleaseRecoveryMembers(ctx, env.ID, review.ID, recovery.ID)
	if err != nil {
		return nil, err
	}
	result, err := CompareReleaseRecoveryFix(ctx, store, env.ID, review, recovery, members, retentionDays, now)
	if err != nil {
		return nil, err
	}
	result.OverlappingRelease, err = OverlappingFunnelRelease(ctx, store, env.AccountID, env.ProjectID, env.Slug,
		api.InsightFunnelReleaseComparison{
			Activation: *recovery.Fix, ObservationUntil: result.ObservationUntil,
			Comparison: api.InsightFunnelPeriodComparison{Previous: api.InsightFunnel{From: result.Before.From}},
		})
	if err != nil {
		return nil, err
	}
	snapshot, err := json.Marshal(result)
	if err != nil {
		return nil, err
	}
	return store.SaveReleaseRecoveryValidation(ctx, env.ID, review.ID, recovery.ID, recovery.Fix.ID, recovery.ValidationWindowDays, snapshot)
}

// CompareReleaseRecoveryFix uses the captured funnel and segment over equal
// entry periods. The fixed cohort belongs to the recovery measurement.
func CompareReleaseRecoveryFix(ctx context.Context, store FunnelDropOffStore, environmentID string, review api.AnalyticsReleaseReview, recovery ReleaseRecovery, members map[string]struct{}, retentionDays int, now time.Time) (ReleaseRecoveryValidation, error) {
	var result ReleaseRecoveryValidation
	if recovery.Fix == nil || review.ReleaseComparison == nil || recovery.ReviewID != review.ID {
		return result, invalid("choose a fix for this recovery report")
	}
	evidence := review.ReleaseComparison.Comparison
	property, matcher, err := releaseDropOffSegment(evidence.Segments, recovery.SegmentIndex)
	if err != nil {
		return result, err
	}
	var breakdownProperty string
	if recovery.SegmentIndex == nil && evidence.Segments != nil {
		breakdownProperty = evidence.Segments.Property
		property = breakdownProperty
	}
	query, err := recovery.validationQuery(environmentID, review, property)
	if err != nil {
		return result, err
	}
	window, err := funnelWindow(query.Request.Window)
	if err != nil {
		return result, err
	}
	before, after, err := releaseRecoveryValidationRanges(recovery.Fix.RecordedAt, window, recovery.ValidationWindowDays, retentionDays, now)
	if err != nil {
		return result, err
	}
	other, err := recovery.validationOtherPath(ctx, store, environmentID, review, members, retentionDays, now)
	if err != nil {
		return result, err
	}
	query.Range = before
	analysis := releaseFunnelDropOff{step: recovery.Step, matchSegment: matcher, exclude: members}
	prior, err := analysis.sample(ctx, store, query)
	if err != nil {
		return result, err
	}
	query.Range = after
	current, err := analysis.sample(ctx, store, query)
	if err != nil {
		return result, err
	}
	if prior.run.report.Truncated || current.run.report.Truncated {
		return result, invalid("fix validation requires complete account counts in both entry periods")
	}
	var groups map[string]string
	if breakdownProperty != "" {
		groups = recoveryValidationGroups(prior, current)
	}
	beforePeriod, beforeSegments := recoveryValidationPeriod(prior, recovery.Step, recovery.Path, other, groups)
	afterPeriod, afterSegments := recoveryValidationPeriod(current, recovery.Step, recovery.Path, other, groups)
	return ReleaseRecoveryValidation{
		ReleaseID:        recovery.Fix.ReleaseID,
		Before:           beforePeriod,
		After:            afterPeriod,
		Segments:         recoveryValidationSegments(breakdownProperty, groups, beforeSegments, afterSegments),
		ObservationUntil: after.Until.Add(window), SavedAt: now.UTC().Truncate(time.Microsecond),
	}, nil
}

func (recovery ReleaseRecovery) validationQuery(environmentID string, review api.AnalyticsReleaseReview, property string) (FunnelQuery, error) {
	if review.ReleaseComparison == nil || recovery.ReviewID != review.ID {
		return FunnelQuery{}, invalid("choose a saved funnel release review")
	}
	funnel := recovery.validationFunnel
	if _, err := validateFunnelDropOff(FunnelDropOffRequest{Funnel: funnel, Step: recovery.Step, AccountsFor: &recovery.Path}); err != nil {
		return FunnelQuery{}, err
	}
	funnel.Steps = funnel.Steps[:recovery.Step+1]
	query := FunnelQuery{EnvironmentID: environmentID, Request: funnel, fullConversionWindow: true, entryProperty: property}
	if funnel.Cohort != "" {
		cohort := review.ReleaseComparison.Comparison.Current.Cohort
		if cohort == nil || cohort.RefreshedAt.IsZero() {
			return FunnelQuery{}, ErrTrendCohortChanged
		}
		query.cohortRefreshedAt = &cohort.RefreshedAt
	}
	return query, nil
}

func (recovery ReleaseRecovery) validationOtherPath(ctx context.Context, store FunnelDropOffStore, environmentID string, review api.AnalyticsReleaseReview, members map[string]struct{}, retentionDays int, now time.Time) ([]string, error) {
	if recovery.Path == api.InsightsOther && len(recovery.otherPath) == 0 {
		return restoreRecoveryOtherPath(ctx, store, environmentID, review, recovery, members, retentionDays, now)
	}
	return recovery.otherPath, nil
}

func recoveryValidationPathMatches(path, event string, other []string) bool {
	return event == path || path == api.InsightsOther && !slices.Contains(other, event)
}

func releaseRecoveryValidationRanges(activation time.Time, window time.Duration, days, retentionDays int, now time.Time) (Range, Range, error) {
	readyAt := activation.UTC().Add(api.ReleaseRecoveryValidationSpan(days) + window)
	if now.UTC().Truncate(time.Microsecond).Before(readyAt) {
		return Range{}, Range{}, &FunnelReleaseNotReady{ReadyAt: readyAt}
	}
	before, after, availableDays, err := funnelReleaseEntryRanges(activation, activation, window, days, retentionDays, now)
	if err == nil && availableDays != days {
		err = invalid("retained event history does not cover the full %d-day comparison window", days)
	}
	return before, after, err
}

// Older recovery cohorts can recover the original Other definition while the
// source windows are retained and the captured membership still matches.
func restoreRecoveryOtherPath(ctx context.Context, store FunnelDropOffStore, environmentID string, review api.AnalyticsReleaseReview, recovery ReleaseRecovery, members map[string]struct{}, retentionDays int, now time.Time) ([]string, error) {
	analysis, err := prepareReleaseFunnelDropOff(environmentID, review, ReleaseFunnelDropOffRequest{
		Step: recovery.Step, SegmentIndex: recovery.SegmentIndex,
	}, retentionDays, now)
	if err != nil {
		return nil, err
	}
	before, after, buckets, err := analysis.compare(ctx, store)
	if err != nil {
		return nil, err
	}
	path := after.result(FunnelDropOffRequest{AccountsFor: &recovery.Path}, buckets, "", true)
	if before.run.report.Truncated || after.run.report.Truncated || len(members) == 0 || len(path.members) != len(members) {
		return nil, invalid("the original Other path changed since capture and cannot be reproduced")
	}
	for _, id := range path.members {
		if _, ok := members[id]; !ok {
			return nil, invalid("the original Other path changed since capture and cannot be reproduced")
		}
	}
	return explicitDropOffPaths(buckets), nil
}

func recoveryValidationPeriod(sample funnelDropOffSample, step int, path string, other []string, groups map[string]string) (ReleaseRecoveryValidationPeriod, map[string]ReleaseRecoveryValidationSegmentCounts) {
	result := ReleaseRecoveryValidationPeriod{From: sample.run.report.From, Until: sample.run.report.Until, Entrants: len(sample.run.traced)}
	var bySegment map[string]ReleaseRecoveryValidationSegmentCounts
	if groups != nil {
		bySegment = make(map[string]ReleaseRecoveryValidationSegmentCounts, api.AnalyticsMaxBreakdownValues+2)
	}
	for _, entrant := range sample.run.traced {
		reached := len(entrant.matches) >= step
		if reached {
			result.ReachedStep++
		}
		if len(entrant.matches) > step {
			result.Completed++
		}
		if bySegment != nil {
			key := groups[entrant.breakdown]
			segment := bySegment[key]
			if reached {
				segment.ReachedStep++
			}
			bySegment[key] = segment
		}
	}
	for _, entrant := range sample.dropped {
		event := sample.events[entrant.ref.CustomerID].Name
		if recoveryValidationPathMatches(path, event, other) {
			result.HitPath++
			if bySegment != nil {
				key := groups[entrant.breakdown]
				segment := bySegment[key]
				segment.HitPath++
				bySegment[key] = segment
			}
		}
	}
	return result, bySegment
}
