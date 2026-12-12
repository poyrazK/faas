package apidserver

// Public deployment-attached app-task admission and lifecycle handlers
// (ADR-230). apid selects the current live deployment once; the state layer
// atomically copies its runtime artifact identity into the durable task row.

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apptaskattach"
	"github.com/onebox-faas/faas/pkg/apid/rehearsal"
	"github.com/onebox-faas/faas/pkg/state"
)

func appTaskAPIDisabledProblem() *api.Problem {
	return api.NewProblem(
		http.StatusNotImplemented,
		api.CodeNotImplemented,
		"App task API unavailable",
		"deployment-attached app tasks are not enabled on this control-plane host",
	)
}

func (s *server) requireAppTaskAPI(w http.ResponseWriter) bool {
	if s.appTaskAPIEnabled {
		return true
	}
	api.WriteProblem(w, appTaskAPIDisabledProblem())
	return false
}

func appTaskResponse(row state.AppTask) api.AppTaskResponse {
	resp := api.AppTaskResponse{
		WorkDecision:        row.WorkDecision,
		OutcomeCode:         row.OutcomeCode,
		ID:                  row.ID,
		AppID:               row.AppID,
		DeploymentID:        row.DeploymentID,
		DeploymentScope:     row.DeploymentScope,
		Kind:                api.AppTaskKind(row.Kind),
		Command:             append([]string(nil), row.Command...),
		CommandShell:        row.CommandShell,
		Status:              api.AppTaskStatus(row.Status),
		TimeoutSeconds:      row.TimeoutSeconds,
		MaxOutputBytes:      row.MaxOutputBytes,
		RetryMax:            row.RetryMax,
		RetryBackoffSeconds: row.RetryBackoffSeconds,
		AttemptCount:        row.AttemptCount,
		StdoutTail:          row.StdoutTail,
		StderrTail:          row.StderrTail,
		OutputTruncated:     row.OutputTruncated,
		CreatedAt:           row.CreatedAt.UTC().Format(time.RFC3339Nano),
		UpdatedAt:           row.UpdatedAt.UTC().Format(time.RFC3339Nano),
	}
	// Artifacts and inspection metadata have dedicated, scoped readers even
	// though the app-task transport carries their output.
	if api.IsDataAPIContractArtifactTask(row.Command, row.CommandShell) || api.IsDataAPIWriteInspectionCommand(row.Command, row.CommandShell) {
		resp.StdoutTail = ""
	}
	if api.IsDataAPIWriteInspectionCommand(row.Command, row.CommandShell) {
		resp.StderrTail = ""
	}
	if row.ExitCode != nil {
		value := *row.ExitCode
		resp.ExitCode = &value
	}
	if row.FailureCode != nil && row.FailureMessage != nil {
		resp.Failure = &api.AppTaskFailure{Code: *row.FailureCode, Message: *row.FailureMessage}
	}
	resp.CancelRequestedAt = appTaskTimeResponse(row.CancelRequested)
	resp.StartedAt = appTaskTimeResponse(row.StartedAt)
	resp.FinishedAt = appTaskTimeResponse(row.FinishedAt)
	resp.RetryAt = appTaskTimeResponse(row.RetryAt)
	return resp
}

func appTaskTimeResponse(value *time.Time) *string {
	if value == nil || value.IsZero() {
		return nil
	}
	formatted := value.UTC().Format(time.RFC3339Nano)
	return &formatted
}

func (s *server) createAppTask(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !s.requireAppTaskAPI(w) {
		return
	}
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}

	var request api.CreateAppTaskRequest
	if err := decodeJSONSized(r, &request, api.AppTaskRequestMaxBytes); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			api.WriteProblem(w, api.ErrRequestBodyTooLarge(api.AppTaskRequestMaxBytes, api.AppTaskRequestMaxBytes+1))
			return
		}
		api.WriteProblem(w, api.ErrValidation("invalid app task request body"))
		return
	}
	resolved, problem := request.Resolve()
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}

	if problem := rehearsal.ValidateTask(resolved, s.rehearsalCommandsEnabled); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	var attachToken string
	if resolved.Interactive {
		if attachToken, problem = apptaskattach.Mint(s.interactiveAppTasksEnabled); problem != nil {
			api.WriteProblem(w, problem)
			return
		}
	}
	row, problem := s.admitAppTaskWithAttach(r, acct, app, resolved, attachToken)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	resp := appTaskResponse(row)
	apptaskattach.Respond(w, &resp, app.Slug, attachToken)
	writeJSON(w, http.StatusAccepted, resp)
}

func (s *server) admitAppTask(r *http.Request, acct state.Account, app state.App, resolved api.ResolvedCreateAppTaskRequest) (state.AppTask, *api.Problem) {
	return s.admitAppTaskWithAttach(r, acct, app, resolved, "")
}

// admitAppTaskWithAttach admits an interactive session when attachToken is
// set; only the token's SHA-256 digest is persisted.
func (s *server) admitAppTaskWithAttach(r *http.Request, acct state.Account, app state.App, resolved api.ResolvedCreateAppTaskRequest, attachToken string) (state.AppTask, *api.Problem) {
	return s.admitAppTaskSession(r, acct, app, resolved, attachToken, false)
}

// admitAppTaskSession is admitAppTaskWithAttach for a session whose cache
// connections the service proxy holds to reads (`gregale redis connect
// --read-only`, ADR-20261116192126 amendment 6).
func (s *server) admitAppTaskSession(r *http.Request, acct state.Account, app state.App, resolved api.ResolvedCreateAppTaskRequest, attachToken string, redisReadOnly bool) (state.AppTask, *api.Problem) {
	interactive, err := apptaskattach.Session(resolved.Interactive, resolved.TTY, attachToken)
	if err != nil || redisReadOnly && interactive == nil {
		return state.AppTask{}, api.ErrInternal("interactive admission requires an attach token")
	}
	if interactive != nil {
		interactive.RedisReadOnly = redisReadOnly
	}
	if api.IsServiceBindingSmokeCommand(resolved.Command, resolved.CommandShell) && !declaresSmokeService(app, resolved.Command[1]) {
		return state.AppTask{}, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Service binding unavailable", "The selected service is not declared for this app.")
	}
	deployment, problem := s.selectAppTaskDeployment(r.Context(), app, resolved)
	if problem != nil {
		return state.AppTask{}, problem
	}
	if problem := functionAppTaskUnavailable(app, deployment); problem != nil {
		return state.AppTask{}, problem
	}
	kind, schemaBinding := state.AppTaskKindManual, schemaRunBinding{}
	if api.IsAppTaskSchemaCommand(resolved.Command) {
		if schemaBinding, problem = s.admitSchemaRun(r, acct, app, deployment, resolved.Command); problem != nil {
			return state.AppTask{}, problem
		}
		kind = state.AppTaskKindSchema
	}
	pin, pinErr := s.captureBindingVerificationPin(r, acct, app, deployment, resolved)
	if pinErr != nil {
		var problem *api.Problem
		if errors.As(pinErr, &problem) {
			return state.AppTask{}, problem
		}
		return state.AppTask{}, api.ErrInternal("could not capture binding verification metadata")
	}
	if (resolved.VerificationDeploymentID != "" || api.IsObjectStorageReadProbeCommand(resolved.Command, resolved.CommandShell) ||
		len(resolved.Command) > 0 && (resolved.Command[0] == api.AppTaskOutboundBindingProbeCommand || resolved.Command[0] == api.AppTaskObjectStorageWriteProbeCommand)) && pin == nil {
		return state.AppTask{}, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Binding verification unavailable", "The selected binding is not available for verification with this request.")
	}
	command, err := bindingVerificationTaskCommand(resolved.Command, pin)
	if err != nil {
		return state.AppTask{}, api.ErrInternal("could not encode outbound probe")
	}
	row, err := s.store.CreateAppTask(r.Context(), state.CreateAppTaskParams{
		RequireLiveDeployment: resolved.VerificationDeploymentID != "" || resolved.SmokeDeploymentID != "" || pin != nil && pin.ManagedService != nil,
		BindingVerification:   pin,
		AccountID:             acct.ID,
		AppID:                 app.ID,
		DeploymentID:          deployment.ID,
		Kind:                  kind,
		Command:               command,
		CommandShell:          resolved.CommandShell,
		TimeoutSeconds:        resolved.TimeoutSeconds,
		MaxOutputBytes:        resolved.MaxOutputBytes,
		Interactive:           interactive,
		CapActiveTasks:        kind == state.AppTaskKindManual,
		MaxActiveTasks:        s.appTaskConcurrency(acct.Plan),
		MaxQueuedTasks:        s.appTaskQueueDepth(acct.Plan),
		CreatedAt:             time.Now().UTC(),
	})
	var limitErr *state.AppTaskConcurrencyError
	if errors.As(err, &limitErr) {
		return state.AppTask{}, api.ErrPlanLimitAppTasks(acct.Plan, limitErr.Limit, limitErr.Active, limitErr.Session, app.Slug)
	}
	if errors.Is(err, state.ErrAppTaskDeploymentUnavailable) {
		return state.AppTask{}, appTaskDeploymentUnavailableProblem()
	}
	if errors.Is(err, state.ErrAppTaskInvalid) {
		return state.AppTask{}, api.ErrValidation("invalid app task request")
	}
	if err != nil {
		return state.AppTask{}, api.ErrInternal("could not persist app task admission")
	}
	if kind == state.AppTaskKindSchema {
		s.auditSchemaRun(r, acct, app, row, schemaBinding)
	}
	return row, nil
}

func declaresSmokeService(app state.App, service string) bool {
	for _, item := range serviceBindingInventory(app) {
		if item.Name == service {
			return true
		}
	}
	return false
}

// functionAppTaskUnavailable refuses an app task on a function release.
// prod 2026-11-20: `app exec` on a live function said it needed "a live
// deployment with a materialized runtime image". A function runs on the
// shared runner and its release has no image to start a task VM from, so
// app tasks, in-app binding verification (`app binding verify --all`) and
// queue canaries cannot run there; the same refusal, said plainly.
func functionAppTaskUnavailable(app state.App, deployment state.Deployment) *api.Problem {
	if app.Type != state.AppTypeFunction || deployment.ImageDigest != "" {
		return nil
	}
	return api.NewProblem(http.StatusConflict, api.CodeConflict, "App task deployment unavailable",
		"app exec, app tasks and in-app binding verification start a VM from the app's image, and a function's release has none; "+
			"verify bindings through an invocation instead (gregale invocation run "+app.Slug+")")
}

func writeAppTaskDeploymentUnavailable(w http.ResponseWriter) {
	api.WriteProblem(w, appTaskDeploymentUnavailableProblem())
}

func appTaskDeploymentUnavailableProblem() *api.Problem {
	return api.NewProblem(
		http.StatusConflict,
		api.CodeConflict,
		"App task deployment unavailable",
		"the app needs a live deployment with a materialized runtime image before it can run a task",
	)
}

func (s *server) listAppTasks(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !s.requireAppTaskAPI(w) {
		return
	}
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	limitProblem, limit := api.ParseLimit(r.URL.Query().Get("limit"), 50, 200, "app tasks")
	if limitProblem != nil {
		api.WriteProblem(w, limitProblem)
		return
	}
	offset := 0
	if raw := r.URL.Query().Get("offset"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 0 {
			api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
				"Bad offset", "offset must be a non-negative integer"))
			return
		}
		offset = parsed
	}

	rows, err := s.store.ListAppTasks(r.Context(), acct.ID, app.ID, limit, offset)
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not list app tasks"))
		return
	}
	tasks := make([]api.AppTaskResponse, 0, len(rows))
	for _, row := range rows {
		resp := appTaskResponse(row)
		redactRedisTaskForReader(r, &resp)
		tasks = append(tasks, resp)
	}
	nextOffset := -1
	if len(tasks) == limit {
		probe, probeErr := s.store.ListAppTasks(r.Context(), acct.ID, app.ID, 1, offset+limit)
		if probeErr != nil {
			api.WriteProblem(w, api.ErrInternal("could not list app tasks"))
			return
		}
		if len(probe) != 0 {
			nextOffset = offset + len(tasks)
		}
	}
	writeJSON(w, http.StatusOK, api.AppTaskListResponse{
		Tasks: tasks, Limit: limit, Offset: offset, NextOffset: nextOffset,
	})
}

func (s *server) getAppTask(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !s.requireAppTaskAPI(w) {
		return
	}
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	id := r.PathValue("id")
	if _, err := uuid.Parse(id); err != nil {
		s.notFound(w, "no such app task")
		return
	}
	row, err := s.store.AppTaskByID(r.Context(), acct.ID, app.ID, id)
	if errors.Is(err, state.ErrNotFound) {
		s.notFound(w, "no such app task")
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not load app task"))
		return
	}
	resp := appTaskResponse(row)
	redactRedisTaskForReader(r, &resp)
	writeJSON(w, http.StatusOK, resp)
}

func (s *server) cancelAppTask(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !s.requireAppTaskAPI(w) {
		return
	}
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	id := r.PathValue("id")
	if _, err := uuid.Parse(id); err != nil {
		s.notFound(w, "no such app task")
		return
	}
	row, err := s.store.RequestAppTaskCancellation(
		r.Context(), acct.ID, app.ID, id, time.Now().UTC(),
	)
	if errors.Is(err, state.ErrNotFound) {
		s.notFound(w, "no such app task")
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not cancel app task"))
		return
	}
	writeJSON(w, http.StatusAccepted, appTaskResponse(row))
}

// appTaskConcurrency is the account plan's cap on app tasks running at once,
// from the hot `app_task_concurrency` key; a stored value that no longer
// parses falls back to the built-in caps.
func (s *server) appTaskConcurrency(plan api.Plan) int {
	var overrides map[api.Plan]int
	if s.runtimeConfig != nil {
		if parsed, err := api.ParseAppTaskConcurrency(s.runtimeConfig.Value(runtimeConfigAppTaskConcurrency)); err == nil {
			overrides = parsed
		}
	}
	return api.AppTaskConcurrencyFor(plan, overrides)
}

// appTaskQueueDepth is how many more batch commands the account plan may have
// waiting past its cap, from the hot `app_task_queue_depth` key; a stored
// value that no longer parses falls back to the built-in depths.
func (s *server) appTaskQueueDepth(plan api.Plan) int {
	var overrides map[api.Plan]int
	if s.runtimeConfig != nil {
		if parsed, err := api.ParseAppTaskQueueDepth(s.runtimeConfig.Value(runtimeConfigAppTaskQueueDepth)); err == nil {
			overrides = parsed
		}
	}
	return api.AppTaskQueueDepthFor(plan, overrides)
}
