package savedinsightnotify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/state"
)

const validationRetryWindow = 24 * time.Hour

type scheduledRecoveryValidationStore interface {
	insights.ReleaseRecoveryValidationStore
	GetFunnelReleaseReview(ctx context.Context, environmentID, reviewID string) (api.AnalyticsReleaseReview, error)
}

func (r *Runner) runReleaseRecoveryValidations(ctx context.Context, jobs state.ReleaseRecoveryCloseoutStore) error {
	store, ok := r.Store.(scheduledRecoveryValidationStore)
	if !ok {
		return nil
	}
	now := r.now().UTC().Truncate(time.Microsecond)
	lease := now.Add(releaseMonitorBatch*api.SavedInsightItemBudget + Interval)
	claims, err := jobs.ClaimReleaseRecoveryValidations(ctx, now, lease, releaseMonitorBatch)
	if err != nil {
		return fmt.Errorf("claim release recovery validations: %w", err)
	}
	for _, claim := range claims {
		if err := r.validateRecoveryFix(ctx, jobs, store, claim); err != nil && ctx.Err() == nil {
			r.log().Warn("release recovery validation: evaluate", "cohort", claim.Cohort.ID, "err", err)
		}
	}
	return nil
}

func (r *Runner) validateRecoveryFix(ctx context.Context, jobs state.ReleaseRecoveryCloseoutStore, store scheduledRecoveryValidationStore, claim state.ReleaseRecoveryCloseoutClaim) error {
	now := r.now().UTC().Truncate(time.Microsecond)
	if !now.Add(api.AnalyticsQueryTimeout).Before(claim.LeaseUntil) {
		return jobs.DeferReleaseRecoveryValidation(ctx, claim, now.Add(Interval))
	}
	unavailable := func(reason string) error {
		return jobs.MarkReleaseRecoveryValidationUnavailable(ctx, claim, r.now().UTC().Truncate(time.Microsecond), reason)
	}
	recovery, _, found, err := insights.ReadReleaseRecovery(claim.Cohort, claim.ReviewID)
	if err != nil || !found || recovery.Fix == nil || recovery.Fix.ID != claim.FixID {
		return errors.Join(err, unavailable("The saved recovery settings could not be used for this comparison."))
	}
	readyAt, err := recovery.ValidationReadyAt()
	if err != nil {
		return errors.Join(err, unavailable("The saved funnel has no usable conversion window."))
	}
	if now.Before(readyAt) {
		return jobs.DeferReleaseRecoveryValidation(ctx, claim, readyAt)
	}
	retryDeadline := readyAt.Add(validationRetryWindow)
	retry := func(cause error, delay time.Duration, reason string) error {
		if !now.Before(retryDeadline) {
			return errors.Join(cause, unavailable(reason))
		}
		next := now.Add(delay)
		if next.After(retryDeadline) {
			next = retryDeadline
		}
		return errors.Join(cause, jobs.DeferReleaseRecoveryValidation(ctx, claim, next))
	}
	report := state.SavedInsight{AccountID: claim.AccountID, EnvironmentID: claim.Cohort.EnvironmentID,
		ProjectID: claim.ProjectID, EnvironmentSlug: claim.EnvironmentSlug}
	if r.Released != nil && !r.Released(ctx, report) {
		return retry(nil, api.SavedInsightNotReleasedRetry, "Product analytics was unavailable during validation.")
	}
	queryCtx, cancel := context.WithTimeout(ctx, api.AnalyticsQueryTimeout)
	defer cancel()
	review, err := store.GetFunnelReleaseReview(queryCtx, claim.Cohort.EnvironmentID, claim.ReviewID)
	if errors.Is(err, state.ErrNotFound) {
		return unavailable("The original release review is unavailable.")
	}
	const failed = "The comparison could not finish during the validation retry window."
	if err != nil {
		return retry(err, Interval, failed)
	}
	env := state.ProjectEnvironment{ID: claim.Cohort.EnvironmentID, AccountID: claim.AccountID, ProjectID: claim.ProjectID, Slug: claim.EnvironmentSlug}
	_, err = insights.SaveRecoveryFixValidation(queryCtx, store, env, review, recovery, api.Plan(claim.Plan).AnalyticsRetentionDays(), now)
	switch {
	case err == nil || errors.Is(err, state.ErrNotFound):
		return nil
	case errors.Is(err, insights.ErrTrendCohortChanged):
		return unavailable("The saved funnel cohort changed before validation.")
	case errors.Is(err, insights.ErrInvalid), errors.Is(err, insights.ErrArchived):
		return unavailable("The saved funnel or retained events could not support a complete comparison.")
	default:
		return retry(err, Interval, failed)
	}
}

func recoveryValidationSummary(notice state.ReleaseRecoveryCloseoutNotification) string {
	if notice.ValidationUnavailable != "" {
		return " Fix validation was unavailable."
	}
	var result insights.ReleaseRecoveryValidation
	if len(notice.Validation) == 0 || json.Unmarshal(notice.Validation, &result) != nil {
		return ""
	}
	before, after := result.Before, result.After
	summary := fmt.Sprintf(" Fix validation observed %d funnel entrants before and %d after. Path rates require accounts to reach the measured step in both periods.", before.Entrants, after.Entrants)
	if before.ReachedStep > 0 && after.ReachedStep > 0 {
		rate := func(count, reached int) string { return formatPercent(float64(count) / float64(reached)) }
		summary = fmt.Sprintf(" Fix validation found the drop-off path in %d of %d accounts (%s) before and %d of %d (%s) after. Step completion changed from %s to %s.",
			before.HitPath, before.ReachedStep, rate(before.HitPath, before.ReachedStep), after.HitPath, after.ReachedStep, rate(after.HitPath, after.ReachedStep),
			rate(before.Completed, before.ReachedStep), rate(after.Completed, after.ReachedStep))
	}
	if days := int(after.Until.Sub(after.From) / (24 * time.Hour)); days > 1 {
		summary += fmt.Sprintf(" The comparison used %d entry days per period.", days)
	}
	if target := notice.ValidationTarget; target != nil {
		status := insights.AssessReleaseRecoveryValidation(result, *target).Status
		label := map[string]string{
			insights.ReleaseRecoveryTargetMet: "Target met.", insights.ReleaseRecoveryTargetMissed: "Target missed.",
			insights.ReleaseRecoveryInsufficientData: "Insufficient data to assess the target.",
		}[status]
		summary += fmt.Sprintf(" %s The target calls for a %g percentage-point drop-off reduction and at least %d accounts at the measured step in each period.",
			label, float64(target.DropOffReductionBPS)/100, target.MinAccounts)
	}
	if result.OverlappingRelease != nil {
		summary += " Another release overlapped the comparison."
	}
	return summary
}
