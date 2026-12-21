package insights

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

var ErrReleaseRecoveryValidationAccountsChanged = errors.New("retained events no longer reproduce the saved segment count")

type ReleaseRecoveryValidationAccountsRequest struct {
	ActivationID string
	SegmentIndex int
	After        string
}

type releaseRecoveryValidationAccountSet struct {
	validation ReleaseRecoveryValidation
	filter     api.InsightFunnelSegmentFilter
	query      FunnelQuery
	sample     funnelDropOffSample
	matches    []*funnelUnit
}

type releaseRecoveryValidationReplay struct {
	validation ReleaseRecoveryValidation
	segment    ReleaseRecoveryValidationSegment
	query      FunnelQuery
	analysis   releaseFunnelDropOff
	other      []string
	path       string
	window     time.Duration
}

// ReleaseRecoveryValidationAccounts replays only the saved post-fix period.
// The selected saved comparison can be from any fix on this recovery report.
func ReleaseRecoveryValidationAccounts(ctx context.Context, store ReleaseRecoveryValidationStore, environmentID string, review api.AnalyticsReleaseReview, recovery ReleaseRecovery, req ReleaseRecoveryValidationAccountsRequest, retentionDays int, now time.Time) (FunnelAccountsPage, error) {
	var page FunnelAccountsPage
	after, err := accountCursor(req.After)
	if err != nil {
		return page, err
	}
	result, err := replayReleaseRecoveryValidationAccounts(ctx, store, environmentID, review, recovery, req.ActivationID, req.SegmentIndex, retentionDays, now)
	if err != nil {
		return page, err
	}
	matches := result.matches
	slices.SortFunc(matches, func(a, b *funnelUnit) int { return cmp.Compare(a.ref.CustomerID, b.ref.CustomerID) })
	page = FunnelAccountsPage{
		From: result.query.Range.From, Until: result.query.Range.Until, AsOf: result.validation.ObservationUntil,
		Total: len(matches), Accounts: make([]FunnelAccount, 0, min(len(matches), analyticsAccountsPageSize)),
	}
	for _, unit := range matches {
		if unit.ref.CustomerID <= after {
			continue
		}
		if len(page.Accounts) == analyticsAccountsPageSize {
			page.NextCursor = page.Accounts[len(page.Accounts)-1].CustomerID
			break
		}
		page.Accounts = append(page.Accounts, result.sample.followingAccount(unit, result.query.Request, ""))
	}
	return page, nil
}

// CaptureReleaseRecoveryValidationCohort takes every matching account from a
// single replay of the saved comparison, subject to the plan's cohort limit.
func CaptureReleaseRecoveryValidationCohort(ctx context.Context, store ReleaseRecoveryValidationStore, environmentID string, review api.AnalyticsReleaseReview, recovery ReleaseRecovery, activationID string, segmentIndex, maxMembers, retentionDays int, now time.Time) (api.InsightSavedAccountCohortSource, []string, error) {
	var source api.InsightSavedAccountCohortSource
	if maxMembers <= 0 {
		return source, nil, invalid("this plan does not support saved account cohorts")
	}
	result, err := replayReleaseRecoveryValidationAccounts(ctx, store, environmentID, review, recovery, activationID, segmentIndex, retentionDays, now)
	if err != nil {
		return source, nil, err
	}
	if len(result.matches) == 0 {
		return source, nil, invalid("choose a segment with affected accounts")
	}
	if len(result.matches) > maxMembers {
		return source, nil, invalid("the plan allows at most %d accounts per saved cohort", maxMembers)
	}
	ids := make([]string, 0, len(result.matches))
	for _, unit := range result.matches {
		ids = append(ids, unit.ref.CustomerID)
	}
	funnel := result.query.Request
	funnel.From, funnel.Until = &result.query.Range.From, &result.query.Range.Until
	source.InsightDropOffCohortSource = api.InsightDropOffCohortSource{
		Funnel: funnel, FunnelName: review.ReportName, Step: recovery.Step, Event: &recovery.Path,
	}
	source.FixValidation = &api.InsightFixValidationCohortSource{
		ReviewID: review.ID, RecoveryID: recovery.ID, ActivationID: activationID,
		ReleaseID: result.validation.ReleaseID, Segment: result.filter, ObservationUntil: result.validation.ObservationUntil,
	}
	return source, ids, nil
}

func replayReleaseRecoveryValidationAccounts(ctx context.Context, store ReleaseRecoveryValidationStore, environmentID string, review api.AnalyticsReleaseReview, recovery ReleaseRecovery, activationID string, segmentIndex, retentionDays int, now time.Time) (releaseRecoveryValidationAccountSet, error) {
	replay, err := prepareReleaseRecoveryValidationReplay(environmentID, review, recovery, activationID, segmentIndex)
	if err != nil {
		return releaseRecoveryValidationAccountSet{}, err
	}
	entry, expected, err := replay.postFixPeriod(retentionDays, now)
	if err != nil {
		return releaseRecoveryValidationAccountSet{}, err
	}
	if err := replay.resolveMembership(ctx, store, review, recovery, retentionDays, now); err != nil {
		return releaseRecoveryValidationAccountSet{}, err
	}
	return replay.accounts(ctx, store, entry, expected)
}

func prepareReleaseRecoveryValidationReplay(environmentID string, review api.AnalyticsReleaseReview, recovery ReleaseRecovery, activationID string, segmentIndex int) (releaseRecoveryValidationReplay, error) {
	var result releaseRecoveryValidationReplay
	if recovery.validationSettings == nil {
		return result, state.ErrNotFound
	}
	validation, ok := recovery.validationSettings.Validations[activationID]
	if !ok || validation.Segments == nil || segmentIndex < 0 || segmentIndex >= len(validation.Segments.Rows) {
		return result, state.ErrNotFound
	}
	row := validation.Segments.Rows[segmentIndex]
	matcher, err := funnelSegmentMatcher(row.Filter)
	if err != nil {
		return result, err
	}
	query, err := recovery.validationQuery(environmentID, review, row.Filter.Property)
	if err != nil {
		return result, err
	}
	window, err := funnelWindow(query.Request.Window)
	if err != nil {
		return result, err
	}
	return releaseRecoveryValidationReplay{
		validation: validation, segment: row, query: query, path: recovery.Path, window: window,
		analysis: releaseFunnelDropOff{step: recovery.Step, matchSegment: matcher},
	}, nil
}

func (replay *releaseRecoveryValidationReplay) resolveMembership(ctx context.Context, store ReleaseRecoveryValidationStore, review api.AnalyticsReleaseReview, recovery ReleaseRecovery, retentionDays int, now time.Time) error {
	environmentID := replay.query.EnvironmentID
	members, err := store.ListReleaseRecoveryMembers(ctx, environmentID, recovery.ReviewID, recovery.ID)
	if err != nil {
		return err
	}
	other, err := recovery.validationOtherPath(ctx, store, environmentID, review, members, retentionDays, now)
	if err != nil {
		return err
	}
	replay.analysis.exclude, replay.other = members, other
	return nil
}

func (replay releaseRecoveryValidationReplay) postFixPeriod(retentionDays int, now time.Time) (Range, int, error) {
	period, cutoff := replay.validation.After, replay.validation.ObservationUntil
	if !ReleaseRecoveryWindowRetained(period.From, now, retentionDays) {
		return Range{}, 0, fmt.Errorf("%w: the saved post-fix window is no longer available in retained events", ErrArchived)
	}
	if !period.From.Before(period.Until) || !period.Until.Add(replay.window).Equal(cutoff) || cutoff.After(now) {
		return Range{}, 0, ErrReleaseRecoveryValidationAccountsChanged
	}
	return Range{From: period.From, Until: period.Until}, replay.segment.After.HitPath, nil
}

func (replay releaseRecoveryValidationReplay) accounts(ctx context.Context, store ReleaseRecoveryValidationStore, entry Range, expected int) (releaseRecoveryValidationAccountSet, error) {
	result, err := replay.affectedAccounts(ctx, store, entry)
	if err != nil {
		return releaseRecoveryValidationAccountSet{}, err
	}
	if len(result.matches) != expected {
		return releaseRecoveryValidationAccountSet{}, ErrReleaseRecoveryValidationAccountsChanged
	}
	return result, nil
}

func (replay releaseRecoveryValidationReplay) affectedAccounts(ctx context.Context, store ReleaseRecoveryValidationStore, entry Range) (releaseRecoveryValidationAccountSet, error) {
	var result releaseRecoveryValidationAccountSet
	query := replay.query
	query.Range = entry
	sample, err := replay.analysis.sample(ctx, store, query)
	if err != nil {
		return result, err
	}
	if sample.run.report.Truncated || sample.openWindows > 0 {
		return result, ErrReleaseRecoveryValidationAccountsChanged
	}
	var matches []*funnelUnit
	for _, unit := range sample.dropped {
		if recoveryValidationPathMatches(replay.path, sample.events[unit.ref.CustomerID].Name, replay.other) {
			matches = append(matches, unit)
		}
	}
	return releaseRecoveryValidationAccountSet{validation: replay.validation, filter: replay.segment.Filter, query: query, sample: sample, matches: matches}, nil
}
