package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/state"
)

type createReleaseRecoveryValidationRequest struct {
	ActivationID string `json:"activation_id"`
}

type createReleaseRecoveryValidationCohortRequest struct {
	ActivationID string `json:"activation_id"`
	SegmentIndex *int   `json:"segment_index"`
	Name         string `json:"name"`
}

func (s *server) listReleaseRecoveryValidationAccounts(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope, review, store, ok := s.releaseRecoveryScope(w, r, acct)
	if !ok {
		return
	}
	query := r.URL.Query()
	activation, err := uuid.Parse(query.Get("activation_id"))
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("activation_id must be a release activation UUID"))
		return
	}
	segment, err := strconv.Atoi(query.Get("segment_index"))
	if err != nil || segment < 0 {
		api.WriteProblem(w, api.ErrValidation("segment_index must select a segment in the saved comparison"))
		return
	}
	analytics, ok := scope.store.(insights.ReleaseRecoveryValidationStore)
	if !ok {
		api.WriteProblem(w, api.ErrInternal("funnel drop-off accounts are unavailable"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.AnalyticsQueryTimeout)
	defer cancel()
	recovery, _, ok := readReleaseRecovery(w, r.WithContext(ctx), scope.env.ID, review.ID, store)
	if !ok {
		return
	}
	page, err := insights.ReleaseRecoveryValidationAccounts(ctx, analytics, scope.env.ID, review, recovery,
		insights.ReleaseRecoveryValidationAccountsRequest{ActivationID: activation.String(), SegmentIndex: segment, After: query.Get("after")},
		api.Plan(scope.acct.Plan).AnalyticsRetentionDays(), time.Now())
	if err != nil {
		writeReleaseRecoveryValidationAccountsError(w, err)
		return
	}
	if err := s.nameFunnelAccounts(ctx, scope.acct.ID, page.Accounts); err != nil {
		writeInsightsError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, page)
}

func (s *server) compareReleaseRecoveryValidationRetention(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope, review, store, ok := s.releaseRecoveryScope(w, r, acct)
	if !ok {
		return
	}
	request, ok := releaseRecoveryRetentionRequest(w, r)
	if !ok {
		return
	}
	request.After = r.URL.Query().Get("after")
	analytics, ok := scope.store.(insights.ReleaseRecoveryValidationStore)
	if !ok {
		api.WriteProblem(w, api.ErrInternal("fix retention comparison is unavailable"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.AnalyticsQueryTimeout)
	defer cancel()
	recovery, _, ok := readReleaseRecovery(w, r.WithContext(ctx), scope.env.ID, review.ID, store)
	if !ok {
		return
	}
	result, err := insights.CompareReleaseRecoveryValidationRetention(ctx, analytics, scope.env.ID, review, recovery,
		request, api.Plan(scope.acct.Plan).AnalyticsRetentionDays(), time.Now())
	if err != nil {
		writeReleaseRecoveryValidationAccountsError(w, err)
		return
	}
	for i := range result.OverlapAccounts {
		account := &result.OverlapAccounts[i]
		tenant, err := s.insightAccountTenant(ctx, scope.acct.ID, account.CustomerID)
		if err != nil {
			writeInsightsError(w, err)
			return
		}
		account.Name, account.ExternalRef = tenant.Name, tenant.ExternalRef
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, result)
}

func releaseRecoveryRetentionRequest(w http.ResponseWriter, r *http.Request) (insights.ReleaseRecoveryValidationRetentionRequest, bool) {
	var request insights.ReleaseRecoveryValidationRetentionRequest
	query := r.URL.Query()
	activation, err := uuid.Parse(query.Get("activation_id"))
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("activation_id must be a release activation UUID"))
		return request, false
	}
	segment, err := strconv.Atoi(query.Get("segment_index"))
	if err != nil || segment < 0 {
		api.WriteProblem(w, api.ErrValidation("segment_index must select a segment in the saved comparison"))
		return request, false
	}
	days, err := strconv.Atoi(query.Get("follow_up_days"))
	if err != nil || (days != 1 && days != 3 && days != 7) {
		api.WriteProblem(w, api.ErrValidation("follow_up_days must be 1, 3, or 7"))
		return request, false
	}
	return insights.ReleaseRecoveryValidationRetentionRequest{
		ActivationID: activation.String(), SegmentIndex: segment, FollowUpDays: days,
	}, true
}

func (s *server) releaseRecoveryRetentionSnapshot(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope, review, store, ok := s.releaseRecoveryScope(w, r, acct)
	if !ok {
		return
	}
	request, ok := releaseRecoveryRetentionRequest(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.AnalyticsQueryTimeout)
	defer cancel()
	recovery, _, ok := readReleaseRecovery(w, r.WithContext(ctx), scope.env.ID, review.ID, store)
	if !ok {
		return
	}
	if r.Method == http.MethodGet {
		snapshot, ok := recovery.RetentionSnapshot(request)
		if !ok {
			api.WriteProblem(w, api.NewProblem(http.StatusNotFound, "release_recovery_retention_snapshot_not_found", "Saved comparison unavailable",
				"Open a saved retention comparison from Fix Validation."))
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, snapshot)
		return
	}
	var body struct {
		AsOf     time.Time `json:"as_of"`
		SaveHash string    `json:"save_hash"`
	}
	if !decodeJSONLimit(w, r, &body, 4<<10) {
		return
	}
	analytics, ok := scope.store.(insights.ReleaseRecoveryRetentionStore)
	if !ok {
		api.WriteProblem(w, api.ErrInternal("saving fix retention comparisons is unavailable"))
		return
	}
	request.AsOf = body.AsOf
	snapshot, err := insights.SaveReleaseRecoveryValidationRetention(ctx, analytics, scope.env.ID, review, recovery,
		request, body.SaveHash, api.Plan(scope.acct.Plan).AnalyticsRetentionDays(), time.Now())
	if errors.Is(err, insights.ErrReleaseRecoveryRetentionChanged) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "release_recovery_retention_changed", "Retention comparison changed",
			"Refresh the comparison and save it once both groups finish follow-up."))
		return
	}
	if err != nil {
		writeReleaseRecoveryValidationAccountsError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, snapshot)
}

func (s *server) scheduleReleaseRecoveryRetention(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope, review, store, ok := s.releaseRecoveryScope(w, r, acct)
	if !ok {
		return
	}
	request, ok := releaseRecoveryRetentionRequest(w, r)
	if !ok {
		return
	}
	var body struct {
		Target *state.ReleaseRetentionTarget `json:"target"`
	}
	if r.Body != nil && r.Body != http.NoBody && r.ContentLength != 0 && !decodeJSONLimit(w, r, &body, 4<<10) {
		return
	}
	if body.Target != nil {
		if err := body.Target.Validate(); err != nil {
			api.WriteProblem(w, api.ErrValidation(err.Error()))
			return
		}
	}
	jobs, ok := store.(state.ReleaseRetentionCaptureStore)
	if !ok {
		api.WriteProblem(w, api.ErrInternal("scheduling fix retention comparisons is unavailable"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.AnalyticsQueryTimeout)
	defer cancel()
	recovery, _, ok := readReleaseRecovery(w, r.WithContext(ctx), scope.env.ID, review.ID, store)
	if !ok {
		return
	}
	capture := state.ReleaseRetentionCapture{
		ActivationID: request.ActivationID, Segment: request.SegmentIndex, Days: request.FollowUpDays,
		Target: body.Target,
	}
	w.Header().Set("Cache-Control", "no-store")
	if snapshot, ok := recovery.RetentionSnapshot(request); ok {
		capture.Status, capture.ReadyAt, capture.Target = state.ReleaseRetentionReady, snapshot.CapturedAt, snapshot.Target
		writeJSON(w, http.StatusOK, capture)
		return
	}
	existing, err := jobs.ListReleaseRetentionCaptures(ctx, scope.env.ID, review.ID, recovery.ID)
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	for _, job := range existing {
		if job.ActivationID == capture.ActivationID && job.Segment == capture.Segment && job.Days == capture.Days {
			writeJSON(w, http.StatusOK, job)
			return
		}
	}
	analytics, ok := scope.store.(insights.ReleaseRecoveryValidationStore)
	if !ok {
		api.WriteProblem(w, api.ErrInternal("fix retention comparison is unavailable"))
		return
	}
	retentionDays := api.Plan(scope.acct.Plan).AnalyticsRetentionDays()
	result, err := insights.CompareReleaseRecoveryValidationRetention(ctx, analytics, scope.env.ID, review, recovery,
		request, retentionDays, time.Now())
	if err != nil {
		writeReleaseRecoveryValidationAccountsError(w, err)
		return
	}
	if result.ReadyAt.IsZero() {
		api.WriteProblem(w, api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation, "No affected accounts",
			"Choose a segment with affected accounts to schedule retention capture."))
		return
	}
	if !insights.ReleaseRecoveryWindowRetained(result.Before.From, result.ReadyAt, retentionDays) {
		writeInsightsError(w, fmt.Errorf("%w: the fully pre-fix baseline will expire before all affected accounts finish follow-up", insights.ErrArchived))
		return
	}
	capture.ReadyAt = result.ReadyAt
	scheduled, err := jobs.ScheduleReleaseRetentionCapture(ctx, scope.env.ID, review.ID, recovery.ID, capture)
	if err != nil {
		writeReleaseRecoveryValidationAccountsError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, scheduled)
}

func (s *server) createReleaseRecoveryValidationCohort(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope, review, store, ok := s.releaseRecoveryScope(w, r, acct)
	if !ok {
		return
	}
	var body createReleaseRecoveryValidationCohortRequest
	if !decodeJSONLimit(w, r, &body, 4<<10) {
		return
	}
	activation, err := uuid.Parse(body.ActivationID)
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("activation_id must be a release activation UUID"))
		return
	}
	if body.SegmentIndex == nil || *body.SegmentIndex < 0 {
		api.WriteProblem(w, api.ErrValidation("segment_index must select a segment in the saved comparison"))
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" || len(name) > 128 || strings.ContainsRune(name, 0) {
		api.WriteProblem(w, api.ErrValidation("use a cohort name of 1 to 128 bytes"))
		return
	}
	analytics, ok := scope.store.(insights.ReleaseRecoveryValidationStore)
	if !ok {
		api.WriteProblem(w, api.ErrInternal("funnel drop-off accounts are unavailable"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.AnalyticsQueryTimeout)
	defer cancel()
	recovery, _, ok := readReleaseRecovery(w, r.WithContext(ctx), scope.env.ID, review.ID, store)
	if !ok {
		return
	}
	plan := api.Plan(scope.acct.Plan)
	now := time.Now().UTC()
	source, members, err := insights.CaptureReleaseRecoveryValidationCohort(ctx, analytics, scope.env.ID, review, recovery,
		activation.String(), *body.SegmentIndex, plan.AnalyticsCohortMaxMembers(), plan.AnalyticsRetentionDays(), now)
	if err != nil {
		writeReleaseRecoveryValidationAccountsError(w, err)
		return
	}
	raw, err := json.Marshal(source)
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	cohort, err := store.CreateSavedAccountCohort(ctx, scope.acct.ID, state.SavedAccountCohort{
		EnvironmentID: scope.env.ID, Name: name, Source: raw, CapturedAt: now,
	}, members, api.AnalyticsCohortsMaxPerEnvironment)
	s.writeSavedAccountCohortCreate(w, r, acct.ID, cohort, err, "Reopen the affected accounts before saving the cohort again.")
}

func writeReleaseRecoveryValidationAccountsError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, state.ErrNotFound):
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, "release_recovery_validation_segment_not_found", "Saved segment unavailable",
			"Open a segment from a saved fix comparison."))
	case errors.Is(err, insights.ErrReleaseRecoveryValidationAccountsChanged), errors.Is(err, insights.ErrTrendCohortChanged):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "release_recovery_validation_accounts_changed", "Account list unavailable",
			"Retained events no longer reproduce the saved segment count."))
	default:
		writeInsightsError(w, err)
	}
}

func (s *server) validateReleaseRecoveryFix(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope, review, store, ok := s.releaseRecoveryScope(w, r, acct)
	if !ok {
		return
	}
	var body createReleaseRecoveryValidationRequest
	if !decodeJSONLimit(w, r, &body, 4<<10) {
		return
	}
	activationID, err := uuid.Parse(body.ActivationID)
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("activation_id must be a release activation UUID"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.AnalyticsQueryTimeout)
	defer cancel()
	recovery, _, ok := readReleaseRecovery(w, r.WithContext(ctx), scope.env.ID, review.ID, store)
	if !ok {
		return
	}
	if recovery.Fix == nil || recovery.Fix.ID != activationID.String() {
		writeReleaseRecoveryValidationFixChanged(w)
		return
	}
	if recovery.Validation != nil {
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, recovery.Validation)
		return
	}
	analytics, ok := scope.store.(insights.ReleaseRecoveryValidationStore)
	if !ok {
		api.WriteProblem(w, api.ErrInternal("funnel drop-off paths are unavailable"))
		return
	}
	stored, err := insights.SaveRecoveryFixValidation(ctx, analytics, scope.env, review, recovery,
		api.Plan(scope.acct.Plan).AnalyticsRetentionDays(), time.Now())
	var pending *insights.FunnelReleaseNotReady
	if errors.As(err, &pending) {
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusAccepted, api.FunnelReleaseComparisonPending{ReadyAt: pending.ReadyAt})
		return
	}
	if errors.Is(err, state.ErrNotFound) {
		writeReleaseRecoveryValidationFixChanged(w)
		return
	}
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, stored)
}

func writeReleaseRecoveryValidationFixChanged(w http.ResponseWriter) {
	api.WriteProblem(w, api.NewProblem(http.StatusConflict, "release_recovery_fix_changed", "Recovery fix changed",
		"Open the latest recovery report to validate the selected fix and comparison window."))
}
