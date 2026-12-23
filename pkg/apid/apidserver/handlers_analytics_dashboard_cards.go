package apidserver

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/flags"
	"github.com/onebox-faas/faas/pkg/state"
)

// Colons are outside the saved-report key format. The tagged references use
// the same ordered storage and revision check as reports already on a board.
const dashboardFixRetentionPrefix = "fix-retention:"
const dashboardRetentionFollowUpPrefix = "retention-follow-up:"
const dashboardRetentionRecoveryTrendPrefix = "retention-recovery-trend:"

func dashboardCardKey(card api.AnalyticsDashboardCard) (string, error) {
	if trend := card.RetentionRecoveryTrend; trend != nil {
		alert, alertErr := uuid.Parse(trend.AlertID)
		cohort, cohortErr := uuid.Parse(trend.CohortID)
		if card.ReportKey != "" || card.FixRetention != nil || card.RetentionFollowUp != nil ||
			!flags.ValidKey(trend.ReportKey) || alertErr != nil || cohortErr != nil {
			return "", fmt.Errorf("%w: provide one retention alert and saved follow-up for the recovery trend", insights.ErrInvalid)
		}
		return dashboardRetentionRecoveryTrendPrefix + strings.Join([]string{trend.ReportKey, alert.String(), cohort.String()}, ":"), nil
	}
	if followUp := card.RetentionFollowUp; followUp != nil {
		alert, alertErr := uuid.Parse(followUp.AlertID)
		cohort, cohortErr := uuid.Parse(followUp.CohortID)
		baseline, baselineErr := uuid.Parse(followUp.BaselineCohortID)
		if card.ReportKey != "" || card.FixRetention != nil || !flags.ValidKey(followUp.ReportKey) ||
			alertErr != nil || cohortErr != nil || baselineErr != nil || cohort == baseline {
			return "", fmt.Errorf("%w: provide one retention alert and two distinct saved follow-ups", insights.ErrInvalid)
		}
		return dashboardRetentionFollowUpPrefix + strings.Join([]string{
			followUp.ReportKey, alert.String(), cohort.String(), baseline.String(),
		}, ":"), nil
	}
	if card.FixRetention == nil {
		if flags.ValidKey(card.ReportKey) {
			return card.ReportKey, nil
		}
		return "", fmt.Errorf("%w: provide a valid saved report key", insights.ErrInvalid)
	}
	fix := card.FixRetention
	if card.ReportKey != "" || fix.Segment == nil || *fix.Segment < 0 || (fix.FollowUpDays != 1 && fix.FollowUpDays != 3 && fix.FollowUpDays != 7) {
		return "", fmt.Errorf("%w: provide one saved fix retention comparison with a segment and follow-up duration", insights.ErrInvalid)
	}
	review, rerr := uuid.Parse(fix.Review)
	recovery, cerr := uuid.Parse(fix.Recovery)
	activation, aerr := uuid.Parse(fix.Activation)
	if rerr != nil || cerr != nil || aerr != nil {
		return "", fmt.Errorf("%w: review, recovery and activation must be UUIDs", insights.ErrInvalid)
	}
	return dashboardFixRetentionPrefix + strings.Join([]string{
		review.String(), recovery.String(), activation.String(), strconv.Itoa(*fix.Segment), strconv.Itoa(fix.FollowUpDays),
	}, ":"), nil
}

func dashboardFixRetention(key string) *api.AnalyticsDashboardFixRetention {
	value, ok := strings.CutPrefix(key, dashboardFixRetentionPrefix)
	if !ok {
		return nil
	}
	parts := strings.Split(value, ":")
	if len(parts) != 5 {
		return nil
	}
	segment, segmentErr := strconv.Atoi(parts[3])
	days, daysErr := strconv.Atoi(parts[4])
	if segmentErr != nil || daysErr != nil {
		return nil
	}
	return &api.AnalyticsDashboardFixRetention{
		Review: parts[0], Recovery: parts[1], Activation: parts[2], Segment: &segment, FollowUpDays: days,
	}
}

func dashboardRetentionFollowUp(key string) *api.AnalyticsDashboardRetentionFollowUp {
	value, ok := strings.CutPrefix(key, dashboardRetentionFollowUpPrefix)
	if !ok {
		return nil
	}
	parts := strings.Split(value, ":")
	if len(parts) != 4 {
		return nil
	}
	return &api.AnalyticsDashboardRetentionFollowUp{
		ReportKey: parts[0], AlertID: parts[1], CohortID: parts[2], BaselineCohortID: parts[3],
	}
}

func dashboardRetentionRecoveryTrend(key string) *api.AnalyticsDashboardRetentionRecoveryTrend {
	value, ok := strings.CutPrefix(key, dashboardRetentionRecoveryTrendPrefix)
	if !ok {
		return nil
	}
	parts := strings.Split(value, ":")
	if len(parts) != 3 {
		return nil
	}
	return &api.AnalyticsDashboardRetentionRecoveryTrend{ReportKey: parts[0], AlertID: parts[1], CohortID: parts[2]}
}

func dashboardKeysForUpdate(req api.AnalyticsDashboardUpdateRequest, existing []string) ([]string, error) {
	if (req.ReportKeys == nil) == (req.Cards == nil) {
		return nil, fmt.Errorf("%w: provide either report_keys or cards", insights.ErrInvalid)
	}
	var next []string
	if req.Cards != nil {
		next = make([]string, 0, len(*req.Cards))
		for _, card := range *req.Cards {
			key, err := dashboardCardKey(card)
			if err != nil {
				return nil, err
			}
			next = append(next, key)
		}
	} else {
		for _, key := range req.ReportKeys {
			if !flags.ValidKey(key) {
				return nil, fmt.Errorf("%w: report keys must be valid and distinct", insights.ErrInvalid)
			}
		}
		// Report-only callers can still edit their reports without discarding
		// comparisons added by a newer client.
		next = make([]string, 0, len(req.ReportKeys))
		reports := req.ReportKeys
		for _, key := range existing {
			if strings.HasPrefix(key, dashboardFixRetentionPrefix) || strings.HasPrefix(key, dashboardRetentionFollowUpPrefix) ||
				strings.HasPrefix(key, dashboardRetentionRecoveryTrendPrefix) {
				next = append(next, key)
			} else if len(reports) > 0 {
				next = append(next, reports[0])
				reports = reports[1:]
			}
		}
		next = append(next, reports...)
	}
	if len(next) > api.AnalyticsDashboardMaxReports {
		return nil, fmt.Errorf("%w: dashboard holds up to %d cards", insights.ErrInvalid, api.AnalyticsDashboardMaxReports)
	}
	for i, key := range next {
		if slices.Contains(next[:i], key) {
			return nil, fmt.Errorf("%w: dashboard cards must be distinct", insights.ErrInvalid)
		}
	}
	return next, nil
}

func (s *server) validateDashboardFixRetention(ctx context.Context, environmentID string, fix *api.AnalyticsDashboardFixRetention) error {
	store, ok := s.store.(interface {
		state.SavedAccountCohortStore
		state.AnalyticsReleaseReviewStore
	})
	if !ok {
		return errors.New("fix retention comparisons unavailable")
	}
	unavailable := fmt.Errorf("%w: choose a saved fix retention comparison in this environment", insights.ErrInvalid)
	review, err := store.GetFunnelReleaseReview(ctx, environmentID, fix.Review)
	if errors.Is(err, state.ErrNotFound) || (err == nil && !isReleaseRecoveryReview(review)) {
		return unavailable
	}
	if err != nil {
		return err
	}
	recovery, _, err := findReleaseRecovery(ctx, store, environmentID, fix.Review, fix.Recovery)
	if errors.Is(err, state.ErrNotFound) {
		return unavailable
	}
	if err != nil {
		return err
	}
	if _, found := recovery.RetentionSnapshot(insights.ReleaseRecoveryValidationRetentionRequest{
		ActivationID: fix.Activation, SegmentIndex: *fix.Segment, FollowUpDays: fix.FollowUpDays,
	}); !found {
		return unavailable
	}
	return nil
}

func (s *server) validateDashboardRetentionFollowUp(ctx context.Context, reports state.SavedInsightStore, environmentID string, ref *api.AnalyticsDashboardRetentionFollowUp) error {
	unavailable := fmt.Errorf("%w: choose two comparable finalized follow-ups from a retention report in this environment", insights.ErrInvalid)
	followUp, err := s.dashboardSavedRetentionFollowUp(ctx, reports, environmentID, ref.ReportKey, ref.AlertID, ref.CohortID)
	if errors.Is(err, state.ErrNotFound) {
		return unavailable
	}
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(followUp.EarlierFollowUps, func(baseline api.RetentionFollowUpBaseline) bool {
		return baseline.CohortID == ref.BaselineCohortID
	}) {
		return unavailable
	}
	return nil
}

func (s *server) validateDashboardRetentionRecoveryTrend(ctx context.Context, reports state.SavedInsightStore, environmentID string, ref *api.AnalyticsDashboardRetentionRecoveryTrend) error {
	followUp, err := s.dashboardSavedRetentionFollowUp(ctx, reports, environmentID, ref.ReportKey, ref.AlertID, ref.CohortID)
	if errors.Is(err, state.ErrNotFound) || (err == nil && !followUp.Result.HasFinalizedReturnRate()) {
		return fmt.Errorf("%w: choose a finalized follow-up from a retention report in this environment", insights.ErrInvalid)
	}
	return err
}

func (s *server) dashboardSavedRetentionFollowUp(ctx context.Context, reports state.SavedInsightStore, environmentID, reportKey, alertID, cohortID string) (api.RetentionAlertFollowUp, error) {
	alerts, ok := s.store.(state.SavedRetentionAlertStore)
	if !ok {
		return api.RetentionAlertFollowUp{}, errors.New("retention alert history unavailable")
	}
	report, err := reports.GetSavedInsight(ctx, environmentID, reportKey)
	if err != nil {
		return api.RetentionAlertFollowUp{}, err
	}
	alert, err := alerts.GetSavedRetentionAlert(ctx, report.ID, alertID)
	if err != nil {
		return api.RetentionAlertFollowUp{}, err
	}
	followUps, err := s.retentionAlertFollowUps(ctx, report, alert)
	if err != nil {
		return api.RetentionAlertFollowUp{}, err
	}
	for _, followUp := range followUps {
		if followUp.CohortID == cohortID {
			return followUp, nil
		}
	}
	return api.RetentionAlertFollowUp{}, state.ErrNotFound
}
