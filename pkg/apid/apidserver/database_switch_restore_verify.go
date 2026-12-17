package apidserver

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/responsecheck"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) loadRestoreSwitchVerification(w http.ResponseWriter, r *http.Request, acct state.Account) (state.App, state.DatabaseSwitch, state.DatabaseSwitchVerificationStore, bool) {
	w.Header().Set("Cache-Control", "no-store")
	if !api.ValidDeploymentResponseCheckID(r.PathValue("id")) || r.ContentLength != 0 {
		api.WriteProblem(w, api.ErrValidation("select a restore switch UUID without a request body"))
		return state.App{}, state.DatabaseSwitch{}, nil, false
	}
	if p, ok := principalFrom(r); !ok || !principalHasScope(p, api.ScopesManagedPostgresReadSurface) {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Insufficient scope",
			"Restore switch verification requires postgres:read."))
		return state.App{}, state.DatabaseSwitch{}, nil, false
	}
	app, sw, ok := s.loadDatabaseSwitch(w, r, acct, false)
	if !ok {
		return state.App{}, state.DatabaseSwitch{}, nil, false
	}
	receipts, ok := s.store.(state.DatabaseSwitchVerificationStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("restore switch verification receipts are unavailable"))
		return state.App{}, state.DatabaseSwitch{}, nil, false
	}
	return app, sw, receipts, true
}

func (s *server) getPostgresRestoreSwitchStatus(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	var maxAge time.Duration
	var requireCurrent bool
	if r.URL.RawQuery != "" {
		q, queryErr := url.ParseQuery(r.URL.RawQuery)
		if values, present := q["require_current"]; present {
			if len(values) != 1 || values[0] != "true" && values[0] != "false" {
				api.WriteProblem(w, api.ErrValidation("require_current must be true or false"))
				return
			}
			requireCurrent = values[0] == "true"
			delete(q, "require_current")
		}
		age, ageErr := api.ParseManagedPostgresRestoreDrillMaxAge(q.Get("max_age"))
		if queryErr != nil || ageErr != nil || len(q) != 1 || len(q["max_age"]) != 1 {
			api.WriteProblem(w, api.ErrValidation("supply a single positive max_age to check switch verification"))
			return
		}
		maxAge = age
	}
	app, sw, store, ok := s.loadRestoreSwitchVerification(w, r, acct)
	if !ok {
		return
	}
	receipts, err := store.DatabaseSwitchVerificationReceipts(r.Context(), sw.AccountID, sw.ID)
	if errors.Is(err, state.ErrNotFound) {
		s.notFound(w, "no such database switch")
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read the restore switch verification receipts"))
		return
	}
	view := s.databaseSwitchView(r.Context(), sw)
	// Named environment receipts are compared to the registry's creation
	// timestamp. Preserve precision when both were created in one second.
	view.CreatedAt = sw.CreatedAt.UTC().Format(time.RFC3339Nano)
	out := api.PostgresRestoreSwitchStatus{
		App: app.Slug, Switch: view,
		LatestAttempt: receipts.LatestAttempt, LastPass: receipts.LastPass,
	}
	if maxAge > 0 {
		var confirm func(*api.PostgresRestoreSwitchCheck)
		if requireCurrent {
			confirm = func(check *api.PostgresRestoreSwitchCheck) {
				s.requireCurrentRestoreSwitchTarget(r.Context(), app, sw, out.LatestAttempt, check)
			}
		}
		check := evaluateRestoreSwitchVerification(out, maxAge, time.Now, confirm)
		out.Check = &check
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) verifyPostgresRestoreSwitch(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if r.URL.RawQuery != "" {
		w.Header().Set("Cache-Control", "no-store")
		api.WriteProblem(w, api.ErrValidation("switch verification accepts no query parameters"))
		return
	}
	app, sw, store, ok := s.loadRestoreSwitchVerification(w, r, acct)
	if !ok {
		return
	}
	attemptedAt := time.Now().UTC().Truncate(time.Microsecond)
	out := api.PostgresRestoreSwitchVerification{
		SwitchID: sw.ID, SwitchPhase: sw.Phase, App: app.Slug, AppID: app.ID, Scope: sw.Scope,
		DeploymentID: sw.TargetDeploymentID, TargetDatabaseID: sw.TargetDatabaseID, RehearsalRunID: sw.RehearsalRunID,
		AttemptID: uuid.NewString(), AttemptedAt: &attemptedAt,
	}
	ctx := r.Context()
	outcome := func(ctx context.Context, status, code, detail, next string) {
		out.Verification.Status, out.Verification.Code = status, code
		out.Verification.Detail, out.Verification.NextAction = detail, next
		// An operator can recover the completed result if their connection
		// closes after the decision but before they receive the response.
		persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := store.RecordDatabaseSwitchVerification(persistCtx, sw.AccountID, out); err != nil {
			api.WriteProblem(w, api.ErrCapacity("could not save the verification receipt; read switch status or retry verification"))
			return
		}
		writeJSON(w, http.StatusOK, out)
	}
	if sw.Phase != state.DatabaseSwitchCompleted {
		if state.DatabaseSwitchTerminal(sw.Phase) {
			outcome(ctx, api.RestoreSwitchVerificationUnavailable, "restore_switch_incomplete",
				"The switch ended before the restored database took over.", "inspect_switch")
		} else {
			outcome(ctx, api.RestoreSwitchVerificationPending, "restore_switch_pending",
				"Wait for the restore switch to complete before verifying the app.", "wait_for_switch")
		}
		return
	}
	replay, rehearsalProblem := s.loadRestoreSwitchRehearsal(ctx, app, sw)
	if rehearsalProblem != nil {
		switch rehearsalProblem.Status {
		case http.StatusNotFound:
			outcome(ctx, api.RestoreSwitchVerificationUnavailable, rehearsalProblem.Code, rehearsalProblem.Detail, "inspect_switch")
		case http.StatusConflict:
			outcome(ctx, api.RestoreSwitchVerificationStale, rehearsalProblem.Code, rehearsalProblem.Detail, "inspect_switch")
		default:
			api.WriteProblem(w, rehearsalProblem)
		}
		return
	}
	pin := replay.PostgresRehearsal.Request
	observe := func(ctx context.Context) (restoreSwitchVerificationTarget, bool) {
		target, problem := s.observeRestoreSwitchVerificationTarget(ctx, app, sw, pin, replay.ArtifactPin)
		if problem == nil {
			return target, true
		}
		if problem.Status == http.StatusConflict {
			outcome(ctx, api.RestoreSwitchVerificationStale, problem.Code, problem.Detail, "inspect_switch_target")
		} else {
			api.WriteProblem(w, problem)
		}
		return target, false
	}
	before, ok := observe(ctx)
	if !ok {
		return
	}
	probe := responsecheck.Service{Store: s.store, GatewayURL: s.gatewayControlURL(ctx)}
	result, problem := probe.Probe(ctx, app.Slug, before.DeploymentID, api.DeploymentResponseCheckRequest{
		AppID: app.ID, Scope: sw.Scope, ProjectID: pin.ProjectID, EnvironmentID: pin.EnvironmentID, Path: pin.ProbePath,
	})
	after, ok := observe(ctx)
	if !ok {
		return
	}
	if before != after {
		outcome(ctx, api.RestoreSwitchVerificationStale, "restore_switch_target_changed",
			"The release configuration or restored binding changed during verification.", "inspect_switch_target")
		return
	}
	if problem != nil {
		if problem.Status == http.StatusConflict {
			outcome(ctx, api.RestoreSwitchVerificationStale, "restore_switch_release_changed",
				"The deployment or environment changed while the probe was running.", "inspect_switch_target")
		} else {
			outcome(ctx, api.RestoreSwitchVerificationUnavailable, "restore_switch_probe_unavailable",
				"The live deployment could not run the verification probe. Retry this switch verification.", "retry_verification")
		}
		return
	}
	evidence := api.EvaluateDeploymentResponseSHA256(result, pin.ExpectedSHA256)
	at := time.Now().UTC()
	out.Verification.CheckedAt, out.Verification.HTTPStatus = &at, result.HTTPStatus
	out.Verification.EnvironmentKey, out.Verification.ContentCheck = before.Binding.EnvironmentKey, evidence.ContentCheck
	out.Verification.TargetFingerprint = before.fingerprint()
	if !evidence.Verified {
		outcome(ctx, api.RestoreSwitchVerificationFailed, "restore_switch_probe_"+evidence.Code,
			"The serving app did not return the rehearsed response on the restored binding.", "inspect_probe")
		return
	}
	outcome(ctx, api.RestoreSwitchVerificationPassed, "restore_switch_probe_matched",
		"The serving app returned the rehearsed response on the restored binding.", "")
}

func (s *server) loadRestoreSwitchRehearsal(ctx context.Context, app state.App, sw state.DatabaseSwitch) (*state.APISandboxReplayBinding, *api.Problem) {
	if !sw.KeepsRelease() || sw.RehearsalRunID == "" {
		return nil, api.NewProblem(http.StatusNotFound, "restore_switch_probe_missing", "Restore switch probe missing",
			"This switch has no saved rehearsal probe.")
	}
	copyApp, err := s.store.AppBySlugIncludingDeleted(ctx, apiSandboxSlug(sw.RehearsalRunID))
	if errors.Is(err, state.ErrNotFound) || err == nil && !ownsPostgresAppRehearsal(app, copyApp) {
		return nil, api.NewProblem(http.StatusNotFound, "restore_switch_probe_missing", "Restore switch probe missing",
			"The rehearsal probe for this switch is no longer available.")
	}
	if err != nil {
		return nil, api.ErrCapacity("could not read the rehearsal for the restore switch")
	}
	replay := copyApp.Manifest.APISandboxReplay
	pin := replay.PostgresRehearsal.Request
	if !pin.Valid() || pin.SourceScope() != sw.Scope || pin.SourceDatabaseID != sw.SourceDatabaseID ||
		!pin.PointInTime.Equal(sw.RestorePoint) || !sameReleaseEvidenceID(pin.DeploymentID, sw.TargetDeploymentID) {
		return nil, rehearsalConflict("restore_switch_rehearsal_changed", "The retained rehearsal no longer matches this restore switch.")
	}
	return replay, nil
}

// Evaluate freshness through the current-target reads before publishing a pass.
func evaluateRestoreSwitchVerification(status api.PostgresRestoreSwitchStatus, maxAge time.Duration, now func() time.Time, confirm func(*api.PostgresRestoreSwitchCheck)) api.PostgresRestoreSwitchCheck {
	check := status.EvaluateVerification(now(), maxAge)
	if confirm == nil {
		return check
	}
	confirm(&check)
	if !check.Passed {
		return check
	}
	final := status.EvaluateVerification(now(), maxAge)
	final.RequireCurrent, final.CurrentTarget = true, api.RestoreSwitchCurrentTargetNotChecked
	if final.Passed {
		final.CurrentTarget, final.Detail = check.CurrentTarget, check.Detail
	}
	return final
}

func (s *server) requireCurrentRestoreSwitchTarget(ctx context.Context, app state.App, sw state.DatabaseSwitch, receipt *api.PostgresRestoreSwitchVerification, check *api.PostgresRestoreSwitchCheck) {
	check.RequireCurrent, check.CurrentTarget = true, api.RestoreSwitchCurrentTargetNotChecked
	if !check.Passed {
		return
	}
	replay, problem := s.loadRestoreSwitchRehearsal(ctx, app, sw)
	if problem == nil {
		pin := replay.PostgresRehearsal.Request
		if !sameReleaseEvidenceID(receipt.RehearsalRunID, sw.RehearsalRunID) || receipt.Verification.EnvironmentKey != pin.EnvironmentKey {
			problem = rehearsalConflict("restore_switch_rehearsal_changed", "The verification receipt no longer matches the switch's rehearsal target.")
		} else {
			var target restoreSwitchVerificationTarget
			target, problem = s.observeRestoreSwitchVerificationTarget(ctx, app, sw, pin, replay.ArtifactPin)
			if problem == nil && receipt.Verification.TargetFingerprint == "" {
				problem = api.NewProblem(http.StatusNotFound, "restore_switch_target_evidence_missing", "Target evidence missing", "Verify the switch again to record its serving configuration and binding.")
			}
			if problem == nil && receipt.Verification.TargetFingerprint != target.fingerprint() {
				problem = rehearsalConflict("restore_switch_target_changed", "The serving configuration or restored binding changed after verification.")
			}
		}
	}
	if problem == nil {
		check.CurrentTarget = api.RestoreSwitchCurrentTargetMatched
		check.Detail = "The latest probe is fresh and the serving release and restored database binding still match."
		return
	}
	check.Passed, check.EvidenceAttemptID, check.Detail = false, "", problem.Detail
	switch problem.Status {
	case http.StatusConflict:
		check.Status, check.Code, check.NextAction = "stale", problem.Code, "inspect_switch_target"
		check.CurrentTarget = api.RestoreSwitchCurrentTargetChanged
	case http.StatusNotFound:
		check.Status, check.Code, check.NextAction = "unavailable", problem.Code, "inspect_switch"
		check.CurrentTarget = api.RestoreSwitchCurrentTargetUnavailable
	default:
		check.Status, check.Code, check.NextAction = "unavailable", "restore_switch_current_target_unavailable", "retry_switch_check"
		check.CurrentTarget = api.RestoreSwitchCurrentTargetUnavailable
	}
}

type restoreSwitchVerificationTarget struct {
	DeploymentID, ConfigurationHash, WorkloadConfigHash string
	RuntimeConfigFingerprint                            string
	WorkloadRevision                                    int64
	Binding                                             managedpostgres.AppBindingInventory
}

func (t restoreSwitchVerificationTarget) fingerprint() string {
	// All fields are catalog metadata, with no credentials or runtime values.
	raw, _ := json.Marshal(t)
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

func (s *server) observeRestoreSwitchVerificationTarget(ctx context.Context, app state.App, sw state.DatabaseSwitch, pin api.StartPostgresAppRehearsalRequest, artifactPin string) (restoreSwitchVerificationTarget, *api.Problem) {
	var out restoreSwitchVerificationTarget
	switches, ok := s.databaseSwitchStore()
	if !ok || s.managedPostgresBindings == nil {
		return out, api.ErrCapacity("could not inspect the restore switch target")
	}
	busy, _, err := switches.DatabaseSwitchAdmission(ctx, sw.AccountID, sw.AppID)
	if err != nil {
		return out, api.ErrCapacity("could not check for another switch")
	}
	if busy {
		return out, rehearsalConflict("restore_switch_target_busy", "Another database switch is active for this app.")
	}
	reviewStore, ok := s.store.(state.ReleaseReviewStore)
	if !ok {
		return out, api.ErrCapacity("could not inspect the app's release review")
	}
	review, err := reviewStore.ReadReleaseReview(ctx, app.ID, sw.Scope)
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		return out, api.ErrCapacity("could not inspect the app's release review")
	}
	if err != nil || review.AppID != app.ID || !pin.MatchesSourceEnvironment(review) {
		return out, rehearsalConflict("restore_switch_environment_changed", "The environment from the rehearsal has changed or been removed.")
	}
	if len(review.ServingDeploymentIDs) != 1 || !sameReleaseEvidenceID(review.ServingDeploymentIDs[0], sw.TargetDeploymentID) {
		return out, rehearsalConflict("restore_switch_release_changed", "The switched deployment is no longer the sole serving release.")
	}
	dep, err := s.store.DeploymentByID(ctx, review.ServingDeploymentIDs[0])
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		return out, api.ErrCapacity("could not read the switched deployment")
	}
	if err != nil || dep.AppID != app.ID || dep.Status != state.DeployLive || recoveryScope(dep.Scope) != sw.Scope ||
		artifactPin == "" || state.APISandboxArtifactPin(dep) != artifactPin {
		return out, rehearsalConflict("restore_switch_release_changed", "The serving deployment no longer matches the rehearsal artifact.")
	}
	if review.ConfigurationHash == "" {
		return out, api.ErrCapacity("could not pin the serving configuration")
	}

	inventory, err := s.managedPostgresBindings.ListForApp(ctx, sw.AccountID, app.ID, sw.Scope)
	if err != nil {
		return out, api.ErrCapacity("could not inspect the restored PostgreSQL binding")
	}
	bindingChanged := rehearsalConflict("restore_switch_binding_changed", "The app no longer has the single ready runtime binding expected by the rehearsal.")
	var runtime managedpostgres.AppBindingInventory
	for _, binding := range inventory {
		if binding.Access == string(managedpostgres.CredentialMigration) {
			continue
		}
		if runtime.BindingID != "" || binding.BindingID == "" || binding.EnvironmentKey != pin.EnvironmentKey ||
			binding.Scope != sw.Scope || binding.State != string(managedpostgres.BindingStateReady) || binding.RotationPending {
			return out, bindingChanged
		}
		runtime = binding
	}
	if runtime.BindingID == "" {
		return out, bindingChanged
	}
	bound, err := s.managedPostgresBindings.Get(ctx, sw.AccountID, runtime.BindingID)
	if err != nil && !errors.Is(err, managedpostgres.ErrNotFound) {
		return out, api.ErrCapacity("could not confirm the restored database identity")
	}
	if err != nil || !sameReleaseEvidenceID(bound.DatabaseID, sw.TargetDatabaseID) || bound.AppID != app.ID || bound.AccountID != sw.AccountID ||
		bound.Scope != sw.Scope || bound.EnvironmentKey != pin.EnvironmentKey || bound.State != managedpostgres.BindingStateReady ||
		bound.CredentialGeneration != runtime.CredentialGeneration || bound.RotationPreviousGeneration != 0 ||
		string(bound.Access) != runtime.Access {
		return out, bindingChanged
	}
	snapshot, err := s.store.RuntimeAppValuesForDeployment(ctx, sw.AccountID, app.ID, dep.ID)
	if err != nil {
		return out, api.ErrCapacity("could not read the serving deployment's runtime configuration")
	}
	fence, err := state.NewRuntimeAppConfigFence(snapshot)
	if err != nil {
		return out, api.ErrCapacity("could not confirm the serving deployment's runtime configuration")
	}
	return restoreSwitchVerificationTarget{
		DeploymentID: dep.ID, ConfigurationHash: review.ConfigurationHash, WorkloadConfigHash: review.WorkloadConfigHash,
		RuntimeConfigFingerprint: fence.Fingerprint, WorkloadRevision: review.WorkloadRevision, Binding: runtime,
	}, nil
}
