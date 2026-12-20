package apidserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/state"
)

type releaseRecoveryList struct {
	Recoveries []insights.ReleaseRecovery `json:"recoveries"`
}

type createReleaseRecoveryRequest struct {
	insights.ReleaseFunnelDropOffRequest
	Name             string  `json:"name"`
	Event            *string `json:"event"`
	ExpectedAccounts int     `json:"expected_accounts"`
}

type setReleaseRecoveryFixRequest struct {
	ActivationID         string          `json:"activation_id"`
	ValidationTarget     json.RawMessage `json:"validation_target,omitempty"`
	ValidationWindowDays *int            `json:"validation_window_days,omitempty"`
}

func (s *server) releaseRecoveryScope(w http.ResponseWriter, r *http.Request, acct state.Account) (insightsScope, api.AnalyticsReleaseReview, state.ReleaseRecoveryStore, bool) {
	scope, _, store, ok := s.analyticsReleaseReviewScope(w, r, acct)
	if !ok || !analyticsPlanAllows(w, scope.acct) {
		return scope, api.AnalyticsReleaseReview{}, nil, false
	}
	review, ok := readAnalyticsReleaseReview(w, r, scope.env.ID, store)
	if !ok {
		return scope, review, nil, false
	}
	if !isReleaseRecoveryReview(review) {
		api.WriteProblem(w, api.ErrValidation("choose a saved account-based funnel release comparison"))
		return scope, review, nil, false
	}
	recoveries, ok := s.store.(state.ReleaseRecoveryStore)
	if !ok {
		api.WriteProblem(w, api.ErrInternal("release recovery tracking is unavailable"))
	}
	return scope, review, recoveries, ok
}

func isReleaseRecoveryReview(review api.AnalyticsReleaseReview) bool {
	return review.Kind == api.AnalyticsReviewFunnelReleaseComparison && review.Query != nil && review.ReleaseComparison != nil &&
		review.ReleaseComparison.Comparison.Current.Unit == "customer"
}

func (s *server) listReleaseRecoveries(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope, review, store, ok := s.releaseRecoveryScope(w, r, acct)
	if !ok {
		return
	}
	rows, err := store.ListSavedAccountCohorts(r.Context(), scope.env.ID)
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	out := releaseRecoveryList{Recoveries: make([]insights.ReleaseRecovery, 0)}
	for _, row := range rows {
		recovery, _, found, err := insights.ReadReleaseRecovery(row, review.ID)
		if err != nil {
			writeInsightsError(w, err)
			return
		}
		if found {
			out.Recoveries = append(out.Recoveries, recovery)
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}

func (s *server) createReleaseRecovery(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope, review, store, ok := s.releaseRecoveryScope(w, r, acct)
	if !ok {
		return
	}
	analytics, ok := scope.store.(insights.FunnelDropOffStore)
	if !ok {
		api.WriteProblem(w, api.ErrInternal("funnel drop-off paths are unavailable"))
		return
	}
	var req createReleaseRecoveryRequest
	if !decodeJSONLimit(w, r, &req, 4<<10) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if len(req.Name) < 1 || len(req.Name) > 128 || strings.ContainsRune(req.Name, 0) || req.ExpectedAccounts < 1 {
		api.WriteProblem(w, api.ErrValidation("choose a cohort name of up to 128 bytes and a path with accounts"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.AnalyticsQueryTimeout)
	defer cancel()
	plan := api.Plan(scope.acct.Plan)
	now := time.Now().UTC().Truncate(time.Microsecond)
	capture, members, err := insights.CaptureReleaseRecoveryAccounts(ctx, analytics, scope.env.ID, review,
		req.ReleaseFunnelDropOffRequest, req.Event, plan.AnalyticsCohortMaxMembers(), plan.AnalyticsRetentionDays(), now)
	if err != nil {
		writeReleaseFunnelDropOffError(w, err)
		return
	}
	if len(members) != req.ExpectedAccounts {
		writeRecoveryMembershipChanged(w)
		return
	}
	source, err := json.Marshal(capture)
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	row, err := store.CreateSavedAccountCohort(ctx, scope.acct.ID, state.SavedAccountCohort{
		EnvironmentID: scope.env.ID, Name: req.Name, Source: source, CapturedAt: now,
	}, members, api.AnalyticsCohortsMaxPerEnvironment)
	switch {
	case errors.Is(err, state.ErrSavedAccountCohortMembershipChanged):
		writeRecoveryMembershipChanged(w)
		return
	case errors.Is(err, state.ErrAnalyticsCohortLimit):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "analytics_cohort_limit", "Saved cohort limit reached",
			"this environment already holds the maximum number of saved account cohorts"))
		return
	case errors.Is(err, state.ErrConflict):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Cohort name already used",
			"choose a different name for this recovery cohort"))
		return
	case err != nil:
		writeInsightsError(w, err)
		return
	}
	s.audit.Emit(r.Context(), "insights.release_recovery_created", &acct.ID, map[string]any{
		"environment_id": scope.env.ID, "release_review": review.ID, "cohort_id": row.ID, "accounts": row.Accounts,
	})
	writeReleaseRecovery(w, http.StatusCreated, review.ID, row)
}

func writeRecoveryMembershipChanged(w http.ResponseWriter) {
	api.WriteProblem(w, api.NewProblem(http.StatusConflict, "release_recovery_membership_changed",
		"Drop-off path changed", "Refresh the matching accounts before capturing the recovery cohort."))
}

func writeReleaseRecovery(w http.ResponseWriter, status int, reviewID string, row state.SavedAccountCohort) {
	recovery, _, found, err := insights.ReadReleaseRecovery(row, reviewID)
	if err != nil || !found {
		writeInsightsError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, status, recovery)
}

func (s *server) getReleaseRecovery(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope, review, store, ok := s.releaseRecoveryScope(w, r, acct)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.AnalyticsQueryTimeout)
	defer cancel()
	recovery, step, ok := readReleaseRecovery(w, r.WithContext(ctx), scope.env.ID, review.ID, store)
	if !ok {
		return
	}
	retentionDays := api.Plan(scope.acct.Plan).AnalyticsRetentionDays()
	now := time.Now()
	if activation := r.URL.Query().Get("validation_activation_id"); activation != "" {
		fix, ok := s.releaseRecoveryFixActivation(w, ctx, scope, review, activation, now)
		if !ok {
			return
		}
		setup, err := recovery.PreviewValidation(fix, retentionDays, now)
		if err != nil {
			writeInsightsError(w, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, insights.ReleaseRecoveryDetail{ReleaseRecovery: recovery, ValidationSetup: &setup})
		return
	}
	var captures []state.ReleaseRetentionCapture
	if jobs, ok := store.(state.ReleaseRetentionCaptureStore); ok {
		var err error
		captures, err = jobs.ListReleaseRetentionCaptures(ctx, scope.env.ID, review.ID, recovery.ID)
		if err != nil {
			writeInsightsError(w, err)
			return
		}
		refreshed := false
		for i := range captures {
			capture := &captures[i]
			request := insights.ReleaseRecoveryValidationRetentionRequest{
				ActivationID: capture.ActivationID, SegmentIndex: capture.Segment, FollowUpDays: capture.Days,
			}
			snapshot, found := recovery.RetentionSnapshot(request)
			if !found && capture.Status == state.ReleaseRetentionReady && !refreshed {
				// The capture may have finished between the cohort and job reads.
				recovery, step, ok = readReleaseRecovery(w, r.WithContext(ctx), scope.env.ID, review.ID, store)
				if !ok {
					return
				}
				snapshot, found = recovery.RetentionSnapshot(request)
				refreshed = true
			}
			if found {
				capture.Status, capture.Reason, capture.Target = state.ReleaseRetentionReady, "", snapshot.Target
			}
		}
	}
	progress, err := insights.EvaluateReleaseRecovery(ctx, store, scope.env.ID, recovery, step, retentionDays, now)
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	validation, err := insights.RecoveryValidationSchedule(ctx, store, scope.env.ID, recovery)
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, insights.ReleaseRecoveryDetail{
		ReleaseRecovery: recovery, Progress: progress, ValidationSchedule: validation,
		RetentionCaptures: captures,
		ValidationHistory: s.previousRecoveryValidations(ctx, scope, recovery),
	})
}

func (s *server) previousRecoveryValidations(ctx context.Context, scope insightsScope, recovery insights.ReleaseRecovery) []insights.ReleaseRecoveryValidationHistoryEntry {
	history := recovery.PreviousValidations()
	activations, ok := s.store.(state.ProjectReleaseActivationEventStore)
	if !ok {
		return history
	}
	for i := range history {
		if history[i].Validation.ReleaseID != "" {
			continue
		}
		// Older snapshots may outlive the activation history they reference.
		fix, err := activations.ProjectReleaseActivationByID(ctx, scope.acct.ID, scope.project.ID, scope.env.Slug, history[i].ActivationID)
		if err == nil {
			history[i].Validation.ReleaseID = fix.ReleaseID
		}
	}
	return history
}

func readReleaseRecovery(w http.ResponseWriter, r *http.Request, environmentID, reviewID string, store state.ReleaseRecoveryStore) (insights.ReleaseRecovery, api.InsightStepRequest, bool) {
	id, err := uuid.Parse(r.PathValue("recovery"))
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("recovery must be a cohort UUID"))
		return insights.ReleaseRecovery{}, api.InsightStepRequest{}, false
	}
	recovery, step, err := findReleaseRecovery(r.Context(), store, environmentID, reviewID, id.String())
	if errors.Is(err, state.ErrNotFound) {
		writeReleaseRecoveryNotFound(w)
	} else if err != nil {
		writeInsightsError(w, err)
	}
	return recovery, step, err == nil
}

func findReleaseRecovery(ctx context.Context, store state.SavedAccountCohortStore, environmentID, reviewID, recoveryID string) (insights.ReleaseRecovery, api.InsightStepRequest, error) {
	var empty insights.ReleaseRecovery
	var emptyStep api.InsightStepRequest
	rows, err := store.ListSavedAccountCohorts(ctx, environmentID)
	if err != nil {
		return empty, emptyStep, err
	}
	for _, row := range rows {
		if row.ID != recoveryID {
			continue
		}
		recovery, step, found, err := insights.ReadReleaseRecovery(row, reviewID)
		if err != nil {
			return empty, emptyStep, err
		}
		if found {
			return recovery, step, nil
		}
		break
	}
	return empty, emptyStep, state.ErrNotFound
}

func (s *server) listReleaseRecoveryAccounts(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope, review, store, ok := s.releaseRecoveryScope(w, r, acct)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.AnalyticsQueryTimeout)
	defer cancel()
	recovery, step, ok := readReleaseRecovery(w, r.WithContext(ctx), scope.env.ID, review.ID, store)
	if !ok {
		return
	}
	query := r.URL.Query()
	activation, err := uuid.Parse(query.Get("activation_id"))
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("activation_id must be a release activation UUID"))
		return
	}
	until, err := time.Parse(time.RFC3339Nano, query.Get("observed_until"))
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("observed_until must be a recovery report timestamp"))
		return
	}
	page, err := insights.ReleaseRecoveryAccounts(ctx, store, scope.env.ID, recovery, step, insights.ReleaseRecoveryAccountsRequest{
		ActivationID: activation.String(), ObservedUntil: until, Outcome: query.Get("outcome"), After: query.Get("after"),
	}, api.Plan(scope.acct.Plan).AnalyticsRetentionDays(), time.Now())
	if errors.Is(err, insights.ErrReleaseRecoveryFixChanged) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "release_recovery_fix_changed", "Recovery fix changed",
			"Reopen accounts from the latest recovery report."))
		return
	}
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, page)
}

func (s *server) setReleaseRecoveryFix(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope, review, store, ok := s.releaseRecoveryScope(w, r, acct)
	if !ok {
		return
	}
	id, err := uuid.Parse(r.PathValue("recovery"))
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("recovery must be a cohort UUID"))
		return
	}
	var req setReleaseRecoveryFixRequest
	if !decodeJSONLimit(w, r, &req, 4<<10) {
		return
	}
	var settings state.ReleaseRecoveryFixSettings
	if req.ValidationTarget != nil {
		var target *api.ReleaseRecoveryValidationTarget
		decoder := json.NewDecoder(bytes.NewReader(req.ValidationTarget))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&target); err != nil {
			api.WriteProblem(w, api.ErrValidation("validation_target must contain a drop-off reduction and minimum account count"))
			return
		}
		if target != nil {
			if err := target.Validate(); err != nil {
				api.WriteProblem(w, api.ErrValidation(err.Error()))
				return
			}
		}
		settings.Target = &state.ReleaseRecoveryTargetChange{Target: target}
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.AnalyticsQueryTimeout)
	defer cancel()
	now := time.Now()
	fix, ok := s.releaseRecoveryFixActivation(w, ctx, scope, review, req.ActivationID, now)
	if !ok {
		return
	}
	if req.ValidationWindowDays != nil {
		days := *req.ValidationWindowDays
		if !api.ValidReleaseRecoveryValidationDays(days) {
			api.WriteProblem(w, api.ErrValidation("validation_window_days must be 1, 3, or 7"))
			return
		}
		recovery, _, ok := readReleaseRecovery(w, r.WithContext(ctx), scope.env.ID, review.ID, store)
		if !ok {
			return
		}
		setup, err := recovery.PreviewValidation(fix, api.Plan(scope.acct.Plan).AnalyticsRetentionDays(), now)
		if err != nil {
			writeInsightsError(w, err)
			return
		}
		if days != setup.WindowDays && !setup.Locked {
			for _, option := range setup.Options {
				if option.Days == days && !option.Available {
					api.WriteProblem(w, api.ErrValidation("retained event history does not cover the full comparison window"))
					return
				}
			}
		}
		settings.WindowDays = days
	}
	row, err := store.SetReleaseRecoveryFix(ctx, scope.env.ID, review.ID, id.String(), fix, &settings)
	if errors.Is(err, state.ErrNotFound) {
		writeReleaseRecoveryNotFound(w)
		return
	}
	if errors.Is(err, state.ErrReleaseRecoveryValidationTargetLocked) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "release_recovery_target_locked", "Success target locked",
			"The validation result for this fix has already been saved."))
		return
	}
	if errors.Is(err, state.ErrReleaseRecoveryValidationWindowLocked) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "release_recovery_window_locked", "Validation window locked",
			"The validation result for this fix has already been saved."))
		return
	}
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	s.audit.Emit(r.Context(), "insights.release_recovery_fix_selected", &acct.ID, map[string]any{
		"environment_id": scope.env.ID, "release_review": review.ID, "cohort_id": row.ID, "fix_activation": fix.ID,
	})
	writeReleaseRecovery(w, http.StatusOK, review.ID, row)
}

func (s *server) releaseRecoveryFixActivation(w http.ResponseWriter, ctx context.Context, scope insightsScope, review api.AnalyticsReleaseReview, raw string, now time.Time) (api.ProjectReleaseActivation, bool) {
	activation, err := uuid.Parse(raw)
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("choose a release activation UUID"))
		return api.ProjectReleaseActivation{}, false
	}
	history, ok := s.store.(state.ProjectReleaseActivationEventStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("project activation history is unavailable"))
		return api.ProjectReleaseActivation{}, false
	}
	fix, err := history.ProjectReleaseActivationByID(ctx, scope.acct.ID, scope.project.ID, scope.env.Slug, activation.String())
	if err != nil {
		s.writeProjectReleaseReadError(w, err)
		return api.ProjectReleaseActivation{}, false
	}
	if !fix.RecordedAt.After(review.ReleaseComparison.Activation.RecordedAt) || fix.RecordedAt.After(now) {
		api.WriteProblem(w, api.ErrValidation("choose an activation after the reviewed release"))
		return api.ProjectReleaseActivation{}, false
	}
	return fix, true
}

func writeReleaseRecoveryNotFound(w http.ResponseWriter) {
	api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Recovery report not found",
		"no recovery cohort has that ID for this release review"))
}
