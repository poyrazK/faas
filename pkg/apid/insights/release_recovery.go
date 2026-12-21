package insights

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

const releaseRecoveryAccountsPageSize = 25

var ErrReleaseRecoveryFixChanged = errors.New("the recovery fix release changed")

type ReleaseRecoverySource struct {
	api.InsightDropOffCohortSource
	ReleaseRecovery *ReleaseRecoveryLink `json:"release_recovery,omitempty"`
}

type ReleaseRecoveryLink struct {
	ReviewID          string                                         `json:"review_id"`
	SegmentIndex      *int                                           `json:"segment_index,omitempty"`
	Fix               *api.ProjectReleaseActivation                  `json:"fix,omitempty"`
	OtherPath         []string                                       `json:"other_path,omitempty"`
	Validations       map[string]ReleaseRecoveryValidation           `json:"validations,omitempty"`
	ValidationTargets map[string]api.ReleaseRecoveryValidationTarget `json:"validation_targets,omitempty"`
	ValidationWindows map[string]int                                 `json:"validation_windows,omitempty"`
}

type ReleaseRecovery struct {
	ID                   string                               `json:"id"`
	ReviewID             string                               `json:"review_id"`
	Name                 string                               `json:"name"`
	CapturedAt           time.Time                            `json:"captured_at"`
	Accounts             int                                  `json:"accounts"`
	Path                 string                               `json:"path"`
	Step                 int                                  `json:"step"`
	RecoveryEvent        string                               `json:"recovery_event"`
	SegmentIndex         *int                                 `json:"segment_index,omitempty"`
	Fix                  *api.ProjectReleaseActivation        `json:"fix,omitempty"`
	Validation           *ReleaseRecoveryValidation           `json:"validation,omitempty"`
	ValidationTarget     *api.ReleaseRecoveryValidationTarget `json:"validation_target,omitempty"`
	ValidationAssessment *ReleaseRecoveryValidationAssessment `json:"validation_assessment,omitempty"`
	ValidationWindowDays int                                  `json:"validation_window_days,omitempty"`
	validationFunnel     api.InsightFunnelRequest
	validationSettings   *ReleaseRecoveryLink
	otherPath            []string
}

type ReleaseRecoveryDetail struct {
	ReleaseRecovery
	RetentionCaptures  []state.ReleaseRetentionCapture         `json:"retention_captures,omitempty"`
	Progress           *ReleaseRecoveryProgress                `json:"progress,omitempty"`
	ValidationSchedule *ReleaseRecoveryValidationSchedule      `json:"validation_schedule,omitempty"`
	ValidationSetup    *ReleaseRecoveryValidationSetup         `json:"validation_setup,omitempty"`
	ValidationHistory  []ReleaseRecoveryValidationHistoryEntry `json:"validation_history,omitempty"`
}

type ReleaseRecoveryProgress struct {
	From              time.Time              `json:"from"`
	Until             time.Time              `json:"until"`
	ObservedUntil     time.Time              `json:"observed_until"`
	Status            string                 `json:"status"`
	Counts            *ReleaseRecoveryCounts `json:"counts,omitempty"`
	FinalizedAt       *time.Time             `json:"finalized_at,omitempty"`
	RecoveryRate      *float64               `json:"recovery_rate,omitempty"`
	AccountsAvailable *bool                  `json:"accounts_available,omitempty"`
}

type ReleaseRecoveryCounts = state.ReleaseRecoveryCounts

type ReleaseRecoveryAccountsPage struct {
	From       time.Time                      `json:"from"`
	Until      time.Time                      `json:"until"`
	Total      int                            `json:"total"`
	Accounts   []state.ReleaseRecoveryAccount `json:"accounts"`
	NextCursor string                         `json:"next_cursor,omitempty"`
}

func ReadReleaseRecovery(cohort state.SavedAccountCohort, reviewID string) (ReleaseRecovery, api.InsightStepRequest, bool, error) {
	var source ReleaseRecoverySource
	if err := json.Unmarshal(cohort.Source, &source); err != nil {
		return ReleaseRecovery{}, api.InsightStepRequest{}, false, err
	}
	link := source.ReleaseRecovery
	if link == nil || link.ReviewID != reviewID {
		return ReleaseRecovery{}, api.InsightStepRequest{}, false, nil
	}
	if source.Step < 1 || source.Step >= len(source.Funnel.Steps) || source.Event == nil {
		return ReleaseRecovery{}, api.InsightStepRequest{}, false, invalid("the saved recovery cohort has no missed step or path")
	}
	next := source.Funnel.Steps[source.Step]
	var verification *ReleaseRecoveryValidation
	var target *api.ReleaseRecoveryValidationTarget
	var assessment *ReleaseRecoveryValidationAssessment
	var days int
	if link.Fix != nil {
		days = link.validationWindowDays(link.Fix.ID)
		if saved, ok := link.Validations[link.Fix.ID]; ok {
			verification = &saved
		}
		target, assessment = link.validationTargetFor(link.Fix.ID, verification)
	}
	return ReleaseRecovery{
		ID: cohort.ID, ReviewID: reviewID, Name: cohort.Name, CapturedAt: cohort.CapturedAt,
		Accounts: cohort.Accounts, Path: *source.Event, Step: source.Step, RecoveryEvent: next.Event,
		SegmentIndex: link.SegmentIndex, Fix: link.Fix, Validation: verification,
		ValidationTarget: target, ValidationAssessment: assessment,
		ValidationWindowDays: days, validationSettings: link,
		validationFunnel: source.Funnel, otherPath: link.OtherPath,
	}, next, true, nil
}

func (link *ReleaseRecoveryLink) validationWindowDays(fixID string) int {
	if days := link.ValidationWindows[fixID]; days != 0 {
		return days
	}
	return api.DefaultReleaseRecoveryValidationDays
}

func EvaluateReleaseRecovery(ctx context.Context, store state.ReleaseRecoveryStore, environmentID string, recovery ReleaseRecovery, next api.InsightStepRequest, retentionDays int, now time.Time) (*ReleaseRecoveryProgress, error) {
	progress := releaseRecoveryProgress(recovery, retentionDays, now)
	if progress == nil {
		return nil, nil
	}
	if !now.Before(progress.Until) {
		final, err := store.GetReleaseRecoveryCloseout(ctx, environmentID, recovery.ID, recovery.Fix.ID)
		if err != nil && !errors.Is(err, state.ErrNotFound) {
			return nil, err
		}
		if final.Counts != nil {
			available := progress.Status != "expired"
			progress.Status, progress.Counts, progress.FinalizedAt = "complete", final.Counts, &final.ClosedAt
			progress.AccountsAvailable, progress.RecoveryRate = &available, final.Counts.Rate()
			return progress, nil
		}
		if err == nil {
			progress.Status = "expired"
			return progress, nil
		}
	}
	if progress.Status == "expired" {
		return progress, nil
	}
	match := releaseRecoveryMatch(environmentID, next, progress.From, progress.ObservedUntil)
	available, recovered, err := store.CountReleaseRecovery(ctx, match, recovery.ReviewID, recovery.ID)
	if err != nil {
		return nil, err
	}
	progress.Counts = &ReleaseRecoveryCounts{
		Recovered: recovered, Remaining: available - recovered, Unavailable: recovery.Accounts - available,
	}
	return progress, nil
}

func releaseRecoveryProgress(recovery ReleaseRecovery, retentionDays int, now time.Time) *ReleaseRecoveryProgress {
	if recovery.Fix == nil {
		return nil
	}
	now = now.UTC().Truncate(time.Microsecond)
	start := recovery.Fix.RecordedAt.UTC()
	end := start.Add(state.ReleaseRecoveryWindow)
	progress := &ReleaseRecoveryProgress{From: start, Until: end, ObservedUntil: now, Status: "tracking"}
	if !now.Before(end) {
		progress.ObservedUntil, progress.Status = end, "complete"
	}
	if start.After(progress.ObservedUntil) {
		progress.ObservedUntil = start
	}
	if !ReleaseRecoveryWindowRetained(start, now, retentionDays) {
		progress.Status = "expired"
	}
	return progress
}

func ReleaseRecoveryWindowRetained(start, now time.Time, retentionDays int) bool {
	return retentionDays > 0 && !start.Before(now.UTC().AddDate(0, 0, -retentionDays)) && !start.Before(api.AnalyticsHotStart(now))
}

func releaseRecoveryMatch(environmentID string, next api.InsightStepRequest, from, until time.Time) state.AnalyticsMatch {
	return state.AnalyticsMatch{
		EnvironmentID: environmentID, Name: next.Event, Properties: next.Where, From: from, Until: until,
	}
}

type ReleaseRecoveryAccountsRequest struct {
	ActivationID  string
	ObservedUntil time.Time
	Outcome       string
	After         string
}

func ReleaseRecoveryAccounts(ctx context.Context, store state.ReleaseRecoveryStore, environmentID string, recovery ReleaseRecovery, next api.InsightStepRequest, req ReleaseRecoveryAccountsRequest, retentionDays int, now time.Time) (ReleaseRecoveryAccountsPage, error) {
	var page ReleaseRecoveryAccountsPage
	if req.Outcome != "recovered" && req.Outcome != "remaining" {
		return page, invalid("outcome must be recovered or remaining")
	}
	after, err := accountCursor(req.After)
	if err != nil {
		return page, err
	}
	progress := releaseRecoveryProgress(recovery, retentionDays, now)
	if progress == nil || recovery.Fix.ID != req.ActivationID {
		return page, ErrReleaseRecoveryFixChanged
	}
	if progress.Status == "expired" {
		return page, fmt.Errorf("%w: the full recovery window is no longer available in retained events", ErrArchived)
	}
	until := req.ObservedUntil.UTC().Truncate(time.Microsecond)
	if !until.After(progress.From) || until.After(progress.ObservedUntil) {
		return page, invalid("use the observed_until timestamp from the recovery report")
	}
	accounts, total, err := store.ListReleaseRecoveryAccounts(ctx, state.ReleaseRecoveryAccountQuery{
		Match: releaseRecoveryMatch(environmentID, next, progress.From, until), ReviewID: recovery.ReviewID,
		CohortID: recovery.ID, FixID: req.ActivationID, After: after, Recovered: req.Outcome == "recovered",
		Limit: releaseRecoveryAccountsPageSize + 1,
	})
	if errors.Is(err, state.ErrNotFound) {
		return page, ErrReleaseRecoveryFixChanged
	}
	if err != nil {
		return page, err
	}
	page = ReleaseRecoveryAccountsPage{
		From: progress.From, Until: until, Total: total,
		Accounts: make([]state.ReleaseRecoveryAccount, 0, min(len(accounts), releaseRecoveryAccountsPageSize)),
	}
	page.Accounts = append(page.Accounts, accounts[:min(len(accounts), releaseRecoveryAccountsPageSize)]...)
	if len(accounts) > releaseRecoveryAccountsPageSize {
		page.NextCursor = page.Accounts[len(page.Accounts)-1].CustomerID
	}
	return page, nil
}
