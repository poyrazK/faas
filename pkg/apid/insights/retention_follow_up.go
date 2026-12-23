package insights

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// RetentionAlertFollowUps adds comparable finalized results to the alert's own
// follow-ups. The store supplies cohorts scoped to the original saved report.
func RetentionAlertFollowUps(rows []state.SavedRetentionAlertFollowUp, alertID string) []api.RetentionAlertFollowUp {
	definitions := make([]*retentionFollowUpDefinition, len(rows))
	for i, row := range rows {
		definitions[i] = comparableFollowUp(row)
	}
	var followUps []api.RetentionAlertFollowUp
	for i, row := range rows {
		if row.AlertID != alertID {
			continue
		}
		current := row.RetentionAlertFollowUp
		if definition := definitions[i]; definition != nil {
			// The store orders by window end. Matching windows have equal
			// lengths, so reverse order offers the most recent baseline first.
			for j, other := range slices.Backward(rows) {
				match := definitions[j]
				if match == nil || other.AlertID == alertID || !definition.matches(match) {
					continue
				}
				point := api.RetentionFollowUpBaseline{CohortID: other.CohortID, Name: other.Name, Result: *other.Result}
				switch match.AlertAt.Compare(definition.AlertAt) {
				case -1:
					current.EarlierFollowUps = append(current.EarlierFollowUps, point)
				case 1:
					current.LaterFollowUps = append(current.LaterFollowUps, point)
				}
			}
			slices.Reverse(current.LaterFollowUps)
		}
		followUps = append(followUps, current)
	}
	return followUps
}

type retentionFollowUpDefinition struct {
	api.InsightRetentionFollowUpCohortSource
	namedValues []string
}

func comparableFollowUp(row state.SavedRetentionAlertFollowUp) *retentionFollowUpDefinition {
	result := row.Result
	if !result.HasFinalizedReturnRate() {
		return nil
	}
	var source api.InsightSavedAccountCohortSource
	if err := json.Unmarshal(row.Source, &source); err != nil || source.RetentionFollowUp == nil {
		return nil
	}
	followUp := source.RetentionFollowUp
	if followUp.FollowUpDays <= 0 || followUp.ReturnStep.Event == "" || !result.From.Equal(followUp.AlertAt) ||
		!result.Until.Equal(followUp.WindowEnd()) {
		return nil
	}
	definition := &retentionFollowUpDefinition{InsightRetentionFollowUpCohortSource: *followUp}
	if followUp.SegmentKind == segmentOtherKind {
		// Each alert pools values outside its named rows. The named values
		// must match before two pooled segments represent the same filter.
		var alert api.RetentionAlertSnapshot
		if err := json.Unmarshal(row.AlertSnapshot, &alert); err != nil || alert.Segments == nil {
			return nil
		}
		for _, segment := range alert.Segments.Rows {
			if segment.Kind == segmentValueKind && segment.Value != nil {
				definition.namedValues = append(definition.namedValues, *segment.Value)
			}
		}
		slices.Sort(definition.namedValues)
	}
	return definition
}

func (d *retentionFollowUpDefinition) matches(other *retentionFollowUpDefinition) bool {
	if d.SegmentProperty != other.SegmentProperty || d.SegmentKind != other.SegmentKind ||
		d.FollowUpDays != other.FollowUpDays || d.ReturnStep.Event != other.ReturnStep.Event ||
		!maps.Equal(d.ReturnStep.Where, other.ReturnStep.Where) {
		return false
	}
	switch d.SegmentKind {
	case segmentValueKind:
		return d.SegmentValue != nil && other.SegmentValue != nil && *d.SegmentValue == *other.SegmentValue
	case segmentMissingKind:
		return true
	case segmentOtherKind:
		return slices.Equal(d.namedValues, other.namedValues)
	default:
		return false
	}
}

func CaptureRetentionFollowUp(ctx context.Context, store state.SavedRetentionAlertStore, report state.SavedInsight, alert api.RetentionAlertSnapshot, segment, days, maxMembers int) (api.InsightSavedAccountCohortSource, []string, error) {
	var source api.InsightSavedAccountCohortSource
	if !hasSavedRetentionSegment(alert, segment) || alert.ReturnStep == nil || alert.ReturnStep.Event == "" {
		return source, nil, state.ErrNotFound
	}
	if days == 0 {
		days = api.RetentionFollowUpDefaultDays
	}
	if days < 1 || days > api.RetentionFollowUpMaxDays {
		return source, nil, invalid("follow_up_days is 1 to %d", api.RetentionFollowUpMaxDays)
	}
	if maxMembers <= 0 {
		return source, nil, invalid("this plan does not support saved account cohorts")
	}
	ids, total, err := store.ListSavedRetentionMissedAccounts(ctx, report.ID, alert.ID, segment, "", maxMembers+1)
	if err != nil {
		return source, nil, err
	}
	if total > int64(maxMembers) {
		return source, nil, invalid("the plan allows at most %d accounts per saved cohort", maxMembers)
	}
	if len(ids) == 0 {
		return source, nil, invalid("this segment has no available missed accounts")
	}
	row := alert.Segments.Rows[segment]
	// Keep the existing saved-cohort response readable by clients that only
	// know the older funnel source shape.
	source.Funnel.Steps = []api.InsightStepRequest{}
	source.RetentionFollowUp = &api.InsightRetentionFollowUpCohortSource{
		ReportKey: report.Key, ReportName: alert.ReportName, AlertID: alert.ID, AlertAt: alert.OccurredAt,
		SegmentIndex: segment, SegmentProperty: alert.Segments.Property, SegmentKind: row.Kind, SegmentValue: row.Value,
		ReturnStep: *alert.ReturnStep, FollowUpDays: days,
	}
	return source, ids, nil
}

func MeasureRetentionFollowUp(ctx context.Context, store state.SavedRetentionFollowUpStore, accountID string, cohort state.SavedAccountCohort, source api.InsightRetentionFollowUpCohortSource, retentionDays int, now time.Time) (api.RetentionFollowUpProgress, error) {
	from := source.AlertAt.UTC()
	until := source.WindowEnd()
	observed := now.UTC()
	status := "observing"
	if !observed.Before(until) {
		observed, status = until, "complete"
	}
	if observed.Before(from) {
		observed = from
	}
	progress := api.RetentionFollowUpProgress{From: from, Until: until, ObservedUntil: observed, Status: status,
		Accounts: cohort.Accounts, TargetReturnRateBPS: source.TargetReturnRateBPS}
	oldest := periodStart(now, false).AddDate(0, 0, -retentionDays)
	if retentionDays <= 0 || from.Before(oldest) || from.Before(api.AnalyticsHotStart(now)) {
		progress.Status = "unavailable"
		return progress, nil
	}
	counts, err := store.CountSavedRetentionFollowUpReturns(ctx, state.AnalyticsMatch{EnvironmentID: cohort.EnvironmentID,
		Name: source.ReturnStep.Event, Properties: source.ReturnStep.Where, From: from, Until: observed}, accountID, cohort.ID)
	if err != nil {
		return api.RetentionFollowUpProgress{}, err
	}
	progress.Available, progress.Returned = &counts.Available, &counts.Returned
	return progress, nil
}
