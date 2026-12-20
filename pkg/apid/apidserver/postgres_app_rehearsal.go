package apidserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/responsecheck"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

type appRehearsalStore interface {
	state.APISandboxRunStore
	state.APISandboxOperationStore
	state.ReleaseReviewStore
}

func (s *server) postgresAppRehearsalAccess(w http.ResponseWriter, r *http.Request, acct state.Account) (state.App, appRehearsalStore, string, bool) {
	w.Header().Set("Cache-Control", "no-store")
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return app, nil, "", false
	}
	run := apiSandboxPathID(r, "run")
	if run == "" {
		api.WriteProblem(w, api.ErrValidation("use a lowercase UUID for the rehearsal run"))
		return app, nil, "", false
	}
	store, ok := s.store.(appRehearsalStore)
	if !ok || s.managedPostgres == nil {
		api.WriteProblem(w, api.ErrCapacity("app recovery rehearsal history is unavailable"))
		return app, nil, "", false
	}
	return app, store, run, true
}

func (s *server) startPostgresAppRehearsal(w http.ResponseWriter, r *http.Request, acct state.Account) {
	parent, store, id, ok := s.postgresAppRehearsalAccess(w, r, acct)
	if !ok {
		return
	}
	var request api.StartPostgresAppRehearsalRequest
	if decodeJSONSized(r, &request, 4096) != nil || !request.Valid() {
		api.WriteProblem(w, api.ErrValidation("approve the reviewed app, release, binding, restore point and HTTP check"))
		return
	}
	if request.Scope == api.DefaultEnvScope {
		request.Scope = ""
	}
	request.PointInTime = request.PointInTime.UTC().Truncate(time.Microsecond)
	ctx := r.Context()
	if app, err := s.store.AppBySlugIncludingDeleted(ctx, apiSandboxSlug(id)); err == nil {
		s.writePostgresAppRehearsal(w, ctx, store, parent, app, id, &request, http.StatusOK)
		return
	} else if !errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.ErrCapacity("could not read the rehearsal"))
		return
	}
	if request.RuntimeConfigFingerprint == "" {
		api.WriteProblem(w, rehearsalConflict("rehearsal_configuration_changed", "The reviewed plan did not record the runtime configuration. Plan a new rehearsal."))
		return
	}
	inputs, problem := s.checkHostedPostgresRehearsal(ctx, store, acct, parent, request.Target())
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	source, database, binding := inputs.source, inputs.database, inputs.binding
	fingerprint, problem := s.postgresRecoveryRuntimeFingerprint(ctx, parent.AccountID, parent.ID, source.ID)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if fingerprint != request.RuntimeConfigFingerprint {
		api.WriteProblem(w, rehearsalConflict("rehearsal_configuration_changed", "The serving deployment's runtime configuration changed. Plan a new rehearsal."))
		return
	}
	scenario := productionReplayScenario(id, request.ProbePath, []byte("{}"))
	scenario.Name = "Postgres app recovery rehearsal"
	app, problem := s.buildProductionReplayApp(acct, inputs.runtimeApp, source, id, scenario, state.APISandboxReplayBinding{
		ParentAppID: parent.ID, ArtifactPin: state.APISandboxArtifactPin(source),
		PostgresRehearsal: &state.PostgresAppRehearsalPin{
			Request: request, DatabaseHash: managedpostgres.RestoreSwitchSourceHash(database, nil),
			BindingHash:              managedpostgres.RestoreSwitchSourceHash(database, []managedpostgres.Binding{binding}),
			RuntimeConfigFingerprint: fingerprint,
		},
	})
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	app.ID = uuid.NewSHA1(uuid.NameSpaceOID, []byte("gregale-postgres-app-rehearsal:"+parent.ID+":"+id)).String()
	app.Visibility = api.AppVisibilityInternal
	app.PublicAuthMode = api.AppPublicAuthModeInternalOnly
	expires := time.Now().UTC().Add(apiSandboxSetupTimeout)
	app.PreviewExpiresAt = &expires
	app, err := s.store.CreateAppIfUnderQuota(ctx, app, api.MustLimitsFor(acct.Plan))
	if errors.Is(err, state.ErrConflict) {
		if existing, readErr := s.store.AppBySlugIncludingDeleted(ctx, apiSandboxSlug(id)); readErr == nil {
			s.writePostgresAppRehearsal(w, ctx, store, parent, existing, id, &request, http.StatusOK)
			return
		}
	}
	if writeAPISandboxQuota(w, acct, err) {
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not reserve an isolated app recovery rehearsal"))
		return
	}
	s.audit.Emit(ctx, "postgres.app_rehearsal_started", &acct.ID, map[string]any{"app_id": parent.ID, "run_id": id})
	s.writePostgresAppRehearsal(w, ctx, store, parent, app, id, nil, http.StatusAccepted)
}

func rehearsalConflict(code, detail string) *api.Problem {
	return api.NewProblem(http.StatusConflict, code, "App recovery rehearsal blocked", detail)
}

func (s *server) checkPostgresAppRehearsal(ctx context.Context, store state.ReleaseReviewStore, app state.App, req api.PostgresAppRehearsalTarget) (state.Deployment, managedpostgres.Database, managedpostgres.Binding, *api.Problem) {
	var source state.Deployment
	var database managedpostgres.Database
	var binding managedpostgres.Binding
	changed := rehearsalConflict("rehearsal_target_changed", "Review the serving release and database binding again.")
	if app.ID != req.AppID || app.Status != state.AppActive || app.PreviewOfSlug != "" || app.Type != state.AppTypeApp ||
		(req.EnvironmentID == "" && !app.AcceptsRequestInvocations()) {
		return source, database, binding, changed
	}
	scope := req.SourceScope()
	review, problem := readPostgresRehearsalReview(ctx, store, req)
	if problem != nil {
		return source, database, binding, problem
	}
	source, err := s.store.DeploymentByID(ctx, review.ServingDeploymentIDs[0])
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		return source, database, binding, api.ErrCapacity("could not read the reviewed deployment")
	}
	if err != nil || source.AppID != app.ID || source.Status != state.DeployLive {
		return source, database, binding, changed
	}
	if !state.PostgresAppRehearsalSourceSupported(source, scope) {
		return source, database, binding, rehearsalConflict("rehearsal_release_unsupported", "Use a retained single-process HTTP release with no release command or dependent workloads.")
	}
	if problem := s.verifyRollbackTargetArtifact(ctx, source); problem != nil {
		return source, database, binding, problem
	}
	inventory, err := s.managedPostgresBindings.ListForApp(ctx, app.AccountID, app.ID, scope)
	if err != nil {
		return source, database, binding, api.ErrCapacity("could not verify app database bindings")
	}
	count := 0
	for _, member := range inventory {
		if member.Access == string(managedpostgres.CredentialMigration) {
			continue
		}
		if member.BindingID != req.SourceBindingID || member.EnvironmentKey != req.EnvironmentKey ||
			member.State != string(managedpostgres.BindingStateReady) || member.RotationPending {
			return source, database, binding, changed
		}
		count++
	}
	if count != 1 {
		return source, database, binding, changed
	}
	binding, err = s.managedPostgresBindings.Get(ctx, app.AccountID, req.SourceBindingID)
	if err != nil && !errors.Is(err, managedpostgres.ErrNotFound) {
		return source, database, binding, api.ErrCapacity("could not read the reviewed database binding")
	}
	if err != nil || binding.AccountID != app.AccountID || binding.AppID != app.ID || binding.DatabaseID != req.SourceDatabaseID ||
		binding.Scope != scope || binding.EnvironmentKey != req.EnvironmentKey || binding.State != managedpostgres.BindingStateReady ||
		binding.RotationPreviousGeneration != 0 {
		return source, database, binding, changed
	}
	switch binding.Access {
	case managedpostgres.CredentialReadOnly, managedpostgres.CredentialReadWrite, managedpostgres.CredentialSession:
	default:
		return source, database, binding, changed
	}
	database, err = s.managedPostgres.Get(ctx, app.AccountID, req.SourceDatabaseID)
	if err != nil && !errors.Is(err, managedpostgres.ErrNotFound) {
		return source, database, binding, api.ErrCapacity("could not read the reviewed source database")
	}
	if err != nil || database.AccountID != app.AccountID || database.OrgID != app.OrgID || database.State != managedpostgres.StateReady {
		return source, database, binding, changed
	}
	if err := s.managedPostgres.SupportsAppRehearsalCopy(database); err != nil {
		return source, database, binding, rehearsalConflict("rehearsal_backend_unsupported", "Use a native managed PostgreSQL database with read-only binding support.")
	}
	return source, database, binding, nil
}

// readPostgresRehearsalReview classifies drift without contacting the
// database provider or reading any runtime values.
func readPostgresRehearsalReview(ctx context.Context, store state.ReleaseReviewStore, req api.PostgresAppRehearsalTarget) (api.AppReleaseReview, *api.Problem) {
	review, err := store.ReadReleaseReview(ctx, req.AppID, req.SourceScope())
	if (req.EnvironmentID != "" && errors.Is(err, state.ErrNotFound)) || (err == nil && !req.MatchesSourceEnvironment(review)) {
		return review, rehearsalConflict("rehearsal_environment_changed", "The reviewed project environment was removed or replaced. Plan a new rehearsal.")
	}
	if err != nil {
		return review, api.ErrCapacity("could not verify the serving release")
	}
	if review.AppID != req.AppID || len(review.ServingDeploymentIDs) != 1 || !sameReleaseEvidenceID(review.ServingDeploymentIDs[0], req.DeploymentID) {
		return review, rehearsalConflict("rehearsal_release_changed", "The reviewed release is no longer the sole serving release. Plan a new rehearsal.")
	}
	if review.ConfigurationHash != req.ConfigurationHash {
		return review, rehearsalConflict("rehearsal_configuration_changed", "The reviewed app configuration changed. Plan a new rehearsal.")
	}
	return review, nil
}

func (s *server) postgresRecoveryRuntimeFingerprint(ctx context.Context, accountID, appID, deploymentID string) (string, *api.Problem) {
	snapshot, err := s.store.RuntimeAppValuesForDeployment(ctx, accountID, appID, deploymentID)
	if err != nil {
		return "", api.ErrCapacity("could not read the serving deployment's runtime configuration")
	}
	fence, err := state.NewRuntimeAppConfigFence(snapshot)
	if err != nil {
		return "", api.ErrCapacity("could not confirm the serving deployment's runtime configuration")
	}
	return fence.Fingerprint, nil
}

func (s *server) matchPostgresRehearsalRuntime(ctx context.Context, accountID, deploymentID string, pin *state.PostgresAppRehearsalPin) *api.Problem {
	if pin.RuntimeConfigFingerprint == "" {
		return rehearsalConflict("rehearsal_configuration_changed", "The rehearsal did not record the runtime configuration. Plan a new rehearsal.")
	}
	fingerprint, problem := s.postgresRecoveryRuntimeFingerprint(ctx, accountID, pin.Request.AppID, deploymentID)
	if problem != nil {
		return problem
	}
	if fingerprint != pin.RuntimeConfigFingerprint {
		return rehearsalConflict("rehearsal_configuration_changed", "The serving deployment's runtime configuration changed. Plan a new rehearsal.")
	}
	return nil
}

func appRehearsalCopy(app state.App) managedpostgres.AppRehearsalCopy {
	pin := app.Manifest.APISandboxReplay.PostgresRehearsal
	return managedpostgres.AppRehearsalCopy{
		AccountID: app.AccountID, AppID: app.ID, SourceID: pin.Request.SourceDatabaseID,
		SourceHash: pin.DatabaseHash, EnvironmentKey: pin.Request.EnvironmentKey, PointInTime: pin.Request.PointInTime,
	}
}

func (s *server) stagePostgresAppRehearsal(ctx context.Context, app state.App, op *state.APISandboxOperation) (bool, error) {
	replay := app.Manifest.APISandboxReplay
	pin := replay.PostgresRehearsal
	store, ok := s.store.(state.ReleaseReviewStore)
	if !ok || !pin.Request.Valid() || app.Visibility != api.AppVisibilityInternal || app.PublicAuthMode != api.AppPublicAuthModeInternalOnly ||
		app.AccountID == "" || !state.IsAPISandbox(app) {
		failAPISandboxOperation(op, "rehearsal_isolation_unavailable", "The private rehearsal environment could not be verified.")
		return false, nil
	}
	parent, err := s.store.AppByID(ctx, replay.ParentAppID)
	switch {
	case errors.Is(err, state.ErrNotFound):
		failAPISandboxOperation(op, "rehearsal_target_changed", "The parent app is no longer available in this workspace.")
		return false, nil
	case err != nil:
		return false, err
	case parent.AccountID != app.AccountID || parent.OrgID != app.OrgID:
		failAPISandboxOperation(op, "rehearsal_target_changed", "The parent app is no longer available in this workspace.")
		return false, nil
	}
	source, database, binding, problem := s.checkPostgresAppRehearsal(ctx, store, parent, pin.Request.Target())
	if problem != nil {
		if problem.Status >= 500 {
			return false, api.ErrCapacity("could not recheck the rehearsal inputs")
		}
		failAPISandboxOperation(op, problem.Code, problem.Detail)
		return false, nil
	}
	if source.ID != app.Manifest.APISandboxSourceDeploymentID || state.APISandboxArtifactPin(source) != replay.ArtifactPin ||
		managedpostgres.RestoreSwitchSourceHash(database, []managedpostgres.Binding{binding}) != pin.BindingHash {
		failAPISandboxOperation(op, "rehearsal_target_changed", "The reviewed release or database binding changed.")
		return false, nil
	}
	if problem := s.matchPostgresRehearsalRuntime(ctx, parent.AccountID, source.ID, pin); problem != nil {
		if problem.Status >= http.StatusInternalServerError {
			return false, problem
		}
		failAPISandboxOperation(op, problem.Code, problem.Detail)
		return false, nil
	}
	copy := appRehearsalCopy(app)
	row, err := s.managedPostgres.RestoreAppRehearsalCopy(ctx, copy)
	switch {
	case errors.Is(err, managedpostgres.ErrQuotaExceeded), errors.Is(err, managedpostgres.ErrNotInPlan):
		failAPISandboxOperation(op, "rehearsal_copy_quota", "A restore branch slot was unavailable.")
	case errors.Is(err, managedpostgres.ErrRestoreSwitchPlanChanged), errors.Is(err, managedpostgres.ErrInvalid):
		failAPISandboxOperation(op, "rehearsal_target_changed", "The reviewed database or restore point changed.")
	case row.State == managedpostgres.StateFailed:
		failAPISandboxOperation(op, "rehearsal_restore_failed", "The managed PostgreSQL copy could not be restored.")
	case errors.Is(err, managedpostgres.ErrConflict), errors.Is(err, managedpostgres.ErrUnavailable):
		return false, nil
	case err != nil:
		return false, err
	case row.State == managedpostgres.StateReady:
		credential, err := s.managedPostgresBindings.BindAppRehearsalCopy(ctx, copy)
		if credential.State == managedpostgres.BindingStateFailed {
			failAPISandboxOperation(op, "rehearsal_binding_failed", "The read-only rehearsal credential could not be issued.")
			return false, nil
		}
		if errors.Is(err, managedpostgres.ErrConflict) || errors.Is(err, managedpostgres.ErrUnavailable) {
			return false, nil
		}
		return credential.State == managedpostgres.BindingStateReady, err
	}
	return false, nil
}

func (s *server) runPostgresAppRehearsalCheck(ctx context.Context, store state.APISandboxRunStore, run *state.APISandboxRun, app state.App) error {
	pin := app.Manifest.APISandboxReplay.PostgresRehearsal
	if !pin.Request.Valid() || !state.APISandboxAcceptsRequests(app, time.Now()) ||
		app.Visibility != api.AppVisibilityInternal || app.PublicAuthMode != api.AppPublicAuthModeInternalOnly ||
		run.SandboxDeploymentID == run.SourceDeploymentID {
		run.Status, run.FailureCode = api.APISandboxRunFailed, "rehearsal_isolation_unavailable"
		return nil
	}
	if pin.Request.EnvironmentID != "" {
		reviews, ok := s.store.(state.ReleaseReviewStore)
		if !ok {
			run.Status, run.FailureCode = api.APISandboxRunFailed, "rehearsal_source_review_unavailable"
			return nil
		}
		if _, problem := readPostgresRehearsalReview(ctx, reviews, pin.Request.Target()); problem != nil {
			code := problem.Code
			if problem.Status >= http.StatusInternalServerError {
				code = "rehearsal_source_review_unavailable"
			}
			run.Status, run.FailureCode = api.APISandboxRunFailed, code
			return nil
		}
	}
	if problem := s.matchPostgresRehearsalRuntime(ctx, app.AccountID, run.SourceDeploymentID, pin); problem != nil {
		code := problem.Code
		if problem.Status >= http.StatusInternalServerError {
			code = "rehearsal_source_review_unavailable"
		}
		run.Status, run.FailureCode = api.APISandboxRunFailed, code
		return nil
	}
	probe := responsecheck.Service{Store: s.store, GatewayURL: s.gatewayControlURL(ctx)}
	result, problem := probe.Probe(ctx, app.Slug, run.SandboxDeploymentID, api.DeploymentResponseCheckRequest{
		AppID: app.ID, Scope: api.DefaultEnvScope, Method: http.MethodGet, Path: pin.Request.ProbePath,
	})
	if problem != nil {
		run.Status, run.FailureCode = api.APISandboxRunFailed, "rehearsal_http_check_unavailable"
		return nil //nolint:nilerr // Persist the terminal probe verdict and let the worker clean up.
	}
	now := time.Now().UTC()
	step := api.APISandboxRunStep{Index: 1, Kind: "postgres_rehearsal", Title: "Postgres rehearsal GET",
		Method: http.MethodGet, HTTPStatus: result.HTTPStatus, ObservedAt: &now,
		FailureCode: postgresRehearsalHTTPFailure(result, pin.Request.ExpectedSHA256),
	}
	if err := store.AppendAPISandboxRunStep(ctx, *run, step, now); err != nil {
		return err
	}
	run.Status = api.APISandboxRunPassed
	if step.FailureCode != "" {
		run.Status, run.FailureCode = api.APISandboxRunFailed, step.FailureCode
	}
	return nil
}

func postgresRehearsalHTTPFailure(result api.DeploymentResponseCheckResult, expected string) string {
	switch {
	case result.HTTPStatus < 200 || result.HTTPStatus >= 300:
		return "rehearsal_http_status"
	case result.BodyTruncated:
		return "rehearsal_http_body_truncated"
	}
	hash := sha256.Sum256([]byte(result.Body))
	if hex.EncodeToString(hash[:]) != expected {
		return "rehearsal_http_body_mismatch"
	}
	return ""
}

func (s *server) getPostgresAppRehearsal(w http.ResponseWriter, r *http.Request, acct state.Account) {
	parent, store, id, ok := s.postgresAppRehearsalAccess(w, r, acct)
	if !ok {
		return
	}
	app, err := s.store.AppBySlugIncludingDeleted(r.Context(), apiSandboxSlug(id))
	if errors.Is(err, state.ErrNotFound) {
		s.notFound(w, "no such app recovery rehearsal")
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read the rehearsal"))
		return
	}
	s.writePostgresAppRehearsal(w, r.Context(), store, parent, app, id, nil, http.StatusOK)
}

func (s *server) writePostgresAppRehearsal(w http.ResponseWriter, ctx context.Context, store appRehearsalStore, parent, app state.App, id string, submitted *api.StartPostgresAppRehearsalRequest, status int) {
	if !ownsPostgresAppRehearsal(parent, app) {
		s.notFound(w, "no such app recovery rehearsal")
		return
	}
	request := app.Manifest.APISandboxReplay.PostgresRehearsal.Request
	if submitted != nil && *submitted != request {
		api.WriteProblem(w, rehearsalConflict("rehearsal_run_id_conflict", "Retry with the original reviewed inputs or choose a new run ID."))
		return
	}
	out, err := s.readPostgresAppRehearsal(ctx, store, parent, app, id)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not verify the rehearsal receipt"))
		return
	}
	writeJSON(w, status, out)
}

func (s *server) readPostgresAppRehearsal(ctx context.Context, store appRehearsalStore, parent, app state.App, id string) (api.PostgresAppRehearsal, error) {
	run, err := store.GetAPISandboxRun(ctx, id)
	if err != nil {
		return api.PostgresAppRehearsal{}, err
	}
	if run.AppID != app.ID || run.SourceDeploymentID != app.Manifest.APISandboxSourceDeploymentID {
		return api.PostgresAppRehearsal{}, state.ErrConflict
	}
	pin := app.Manifest.APISandboxReplay.PostgresRehearsal
	request := pin.Request
	out := api.PostgresAppRehearsal{ID: id, App: parent.Slug, SourceDatabaseID: request.SourceDatabaseID,
		DeploymentID: request.DeploymentID, PointInTime: request.PointInTime, CreatedAt: run.CreatedAt,
		FinishedAt: run.FinishedAt, Status: run.Status, FailureCode: run.FailureCode, Cleanup: "pending",
	}
	if run.FinishedAt != nil {
		elapsed := run.FinishedAt.Sub(run.CreatedAt).Milliseconds()
		out.ElapsedMS = &elapsed
	}
	if op, err := store.GetAPISandboxOperation(ctx, app.ID); err == nil {
		out.Phase = op.Phase
	}
	if len(run.Steps) == 1 && run.Steps[0].Kind == "postgres_rehearsal" {
		out.HTTPStatus = run.Steps[0].HTTPStatus
		if run.Status == api.APISandboxRunPassed || run.Steps[0].FailureCode == "rehearsal_http_body_mismatch" {
			matched := run.Status == api.APISandboxRunPassed
			out.BodyMatched = &matched
		}
	}
	if lister, ok := s.store.(activeInstancesLister); ok && app.Status == state.AppDeleted {
		instances, err := lister.ListActiveInstancesForApp(ctx, app.ID, 1)
		if err == nil && len(instances) == 0 {
			purged, err := s.managedPostgres.AppRehearsalCopyPurged(ctx, appRehearsalCopy(app))
			if err == nil && purged {
				out.Cleanup = "complete"
			}
		}
	}
	out.FailurePhase, out.NextAction = postgresAppRehearsalNextAction(out)
	if request.EnvironmentID != "" {
		out.Scope, out.ProjectID, out.EnvironmentID = request.SourceScope(), request.ProjectID, request.EnvironmentID
		_, reviewProblem := readPostgresRehearsalReview(ctx, store, request.Target())
		if reviewProblem == nil {
			reviewProblem = s.matchPostgresRehearsalRuntime(ctx, parent.AccountID, run.SourceDeploymentID, pin)
		}
		switch {
		case reviewProblem != nil && reviewProblem.Status >= http.StatusInternalServerError:
			out.SourceStatus, out.SourceCode = "unavailable", "rehearsal_source_review_unavailable"
			if out.HTTPCheckPassed() && out.Cleanup == "complete" {
				out.NextAction = "retry_status"
			}
		case reviewProblem != nil:
			out.SourceStatus, out.SourceCode = "changed", reviewProblem.Code
			if out.Cleanup == "complete" {
				out.NextAction = "refresh_rehearsal_plan"
			}
		default:
			out.SourceStatus = "current"
		}
	}
	return out, nil
}

func postgresAppRehearsalNextAction(run api.PostgresAppRehearsal) (phase, action string) {
	if run.Cleanup != "complete" && (api.APISandboxRunReport{Status: run.Status}).Terminal() {
		action = "wait_for_cleanup"
	}
	if run.FailureCode == "" {
		if action != "" {
			return "", action
		}
		if run.HTTPCheckPassed() && run.Cleanup == "complete" {
			return "", "review_restore_switch"
		}
		return "", "wait_for_rehearsal"
	}
	switch run.FailureCode {
	case "rehearsal_target_changed", "rehearsal_environment_changed", "rehearsal_environment_review_changed",
		"rehearsal_release_changed", "rehearsal_configuration_changed", "rehearsal_release_unsupported", "rehearsal_source_review_unavailable", productionReplayArtifactUnavailable, "production_replay_unsupported":
		phase = "review"
	case "rehearsal_copy_quota", "rehearsal_restore_failed":
		phase = "restore"
	case "rehearsal_binding_failed":
		phase = "binding"
	case "setup_timeout", "sandbox_closed":
		phase = "setup"
	case "release_start_failed", "release_unavailable", "release_changed":
		phase = "startup"
	case "rehearsal_http_status", "rehearsal_http_body_truncated", "rehearsal_http_body_mismatch", "rehearsal_http_check_unavailable":
		phase = "probe"
	default:
		phase = "runner"
	}
	if action != "" {
		return phase, action
	}
	switch phase {
	case "restore":
		return phase, "review_restore_readiness"
	case "binding":
		return phase, "review_postgres_bindings"
	case "probe":
		return phase, "review_http_check"
	default:
		return phase, "refresh_rehearsal_plan"
	}
}
