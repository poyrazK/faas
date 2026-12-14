// adr: 20261204214006 — SQL on a database no app is bound to runs as a
// database task.
package apidserver

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apptaskattach"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/reqbudget"
	"github.com/onebox-faas/faas/pkg/state"
)

// createPostgresDatabaseTaskMaxBody bounds the request: the script travels
// over the attach session, so the body holds only its digest and limits.
const createPostgresDatabaseTaskMaxBody = 4096

// postgresDatabaseTaskStores is the store database tasks need: the tasks
// and their console logins.
type postgresDatabaseTaskStores interface {
	state.PostgresDatabaseTaskStore
	state.PostgresDatabaseTaskLoginStore
}

// postgresDatabaseTaskStore returns the store when the request's account,
// plan and organization have database tasks (ADR-20261204214006).
func (s *server) postgresDatabaseTaskStore(r *http.Request, acct state.Account) (postgresDatabaseTaskStores, bool) {
	store, ok := s.store.(postgresDatabaseTaskStores)
	if !ok || !s.platformFlagFor(platformflags.PostgresDatabaseTasks, flagSubject(r, acct)) {
		return nil, false
	}
	return store, true
}

// createPostgresDatabaseTask admits a database task (ADR-20261204214006):
// the account has the feature, write mode carries postgres:manage and a
// verified email, the database is ready and has no binding, and no other task
// of it is in progress. It issues the task's console login and returns the
// one-time attach credential the script travels over; apid never sees the
// script, only its SHA-256 and size.
func (s *server) createPostgresDatabaseTask(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.postgresDatabaseTaskStore(r, acct)
	if !ok {
		s.notFound(w, "database tasks are not enabled for this account")
		return
	}
	if s.managedPostgres == nil || s.managedPostgresBindings == nil {
		managedPostgresNotConfiguredProblem(w)
		return
	}
	resolved, problem := s.decodePostgresDatabaseTask(w, r, acct)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	database, ok := s.postgresDatabaseTaskTarget(w, r, acct)
	if !ok {
		return
	}
	// A database task's attach session is gated by postgres_database_tasks
	// above, not by the boot-time interactive app-task gate.
	token, problem := apptaskattach.Mint(true)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	ctx, cancel := reqbudget.Detached(r.Context(), postgresDatabaseTaskAdmitTimeout)
	defer cancel()
	task, err := s.recordPostgresDatabaseTask(ctx, store, database, state.CreatePostgresDatabaseTaskParams{
		AccountID: acct.ID, DatabaseID: database.ID, Mode: resolved.Mode, ScriptSHA256: resolved.ScriptSHA256,
		ScriptBytes: resolved.ScriptBytes, MaxRows: resolved.MaxRows, TimeoutSeconds: resolved.TimeoutSeconds,
		AttachTokenSHA256: sha256.Sum256([]byte(token)),
	})
	if err != nil {
		s.postgresDatabaseTaskCreateProblem(w, r, acct, err)
		return
	}
	s.audit.Emit(r.Context(), api.PostgresDatabaseTaskAuditAction, &acct.ID, postgresDatabaseTaskAudit(task))
	resp := postgresDatabaseTaskView(task)
	resp.Attach = &api.AppTaskAttachInfo{Token: token, Path: api.PostgresDatabaseTaskAttachPath(database.ID, task.ID), Subprotocol: api.AppTaskAttachSubprotocol}
	// The token is shown once: never cache the response or replay it.
	w.Header().Set("Cache-Control", "no-store")
	httpkit.SkipIdempotentReplay(w)
	writeJSON(w, http.StatusCreated, resp)
}

// getPostgresDatabaseTask returns one database task, without its attach
// credential.
func (s *server) getPostgresDatabaseTask(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.postgresDatabaseTaskStore(r, acct)
	if !ok {
		s.notFound(w, "database tasks are not enabled for this account")
		return
	}
	if s.managedPostgres == nil {
		managedPostgresNotConfiguredProblem(w)
		return
	}
	database, err := s.managedPostgres.Get(r.Context(), acct.ID, r.PathValue("id"))
	if err != nil {
		managedPostgresProblem(w, err)
		return
	}
	task, err := store.PostgresDatabaseTaskByID(r.Context(), acct.ID, database.ID, r.PathValue("task_id"))
	switch {
	case errors.Is(err, state.ErrNotFound):
		httpkit.NotFound(w, "no such database task")
		return
	case err != nil:
		api.WriteProblem(w, api.ErrInternal("could not read the database task"))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, postgresDatabaseTaskView(task))
}

// decodePostgresDatabaseTask reads and resolves the request. Write mode can
// change the schema, so like the other managed Postgres writes it needs
// postgres:manage beyond the route's data:read, and a verified email.
func (s *server) decodePostgresDatabaseTask(w http.ResponseWriter, r *http.Request, acct state.Account) (api.ResolvedPostgresDatabaseTaskRequest, *api.Problem) {
	r.Body = http.MaxBytesReader(w, r.Body, createPostgresDatabaseTaskMaxBody)
	var req api.CreatePostgresDatabaseTaskRequest
	if err := decodeJSON(r, &req); err != nil {
		return api.ResolvedPostgresDatabaseTaskRequest{}, api.ErrValidation(err.Error())
	}
	resolved, problem := req.Resolve()
	if problem != nil {
		return resolved, problem
	}
	if resolved.Mode == api.PostgresTaskSQLWrite {
		if p, ok := principalFrom(r); !ok || !principalHasScope(p, api.ScopesManagedPostgresManageSurface) {
			return resolved, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Insufficient scope",
				"a write-mode database task can change the schema, so it requires the postgres:manage scope")
		}
		if !actorAccount(r, acct).EmailVerified() {
			return resolved, api.ErrEmailVerificationRequired()
		}
	}
	return resolved, nil
}

// postgresDatabaseTaskTarget loads the database a task would run on and
// refuses one that is not ready or that an app is bound to.
func (s *server) postgresDatabaseTaskTarget(w http.ResponseWriter, r *http.Request, acct state.Account) (managedpostgres.Database, bool) {
	database, err := s.managedPostgres.Get(r.Context(), acct.ID, r.PathValue("id"))
	if err != nil {
		managedPostgresProblem(w, err)
		return database, false
	}
	if database.State != managedpostgres.StateReady {
		api.WriteProblem(w, api.ErrPostgresDatabaseNotReady(string(database.State)))
		return database, false
	}
	if problem := s.refuseBoundDatabase(r, acct, database.ID); problem != nil {
		api.WriteProblem(w, problem)
		return database, false
	}
	return database, true
}

// refuseBoundDatabase refuses a database any app is bound to, in any scope:
// once an app depends on the schema, SQL goes through the app so its
// rollbacks see schema changes (ADR-20261204214006 §2). A binding that is
// provisioning, ready, retiring or deleting counts; a failed or deleted one
// does not.
func (s *server) refuseBoundDatabase(r *http.Request, acct state.Account, databaseID string) *api.Problem {
	bindings, err := s.managedPostgresBindings.List(r.Context(), acct.ID, databaseID)
	if err != nil {
		return api.ErrInternal("could not list the database's bindings")
	}
	var apps []string
	for _, binding := range bindings {
		if !bindingHoldsDatabase(binding.State) {
			continue
		}
		name := binding.AppID
		if app, err := s.store.AppByID(r.Context(), binding.AppID); err == nil && app.Slug != "" {
			name = app.Slug
		}
		if !slices.Contains(apps, name) {
			apps = append(apps, name)
		}
	}
	if len(apps) == 0 {
		return nil
	}
	slices.Sort(apps)
	return api.ErrPostgresDatabaseBound(strings.Join(apps, ", "))
}

func bindingHoldsDatabase(binding managedpostgres.BindingState) bool {
	switch binding {
	case managedpostgres.BindingStateProvisioning, managedpostgres.BindingStateReady,
		managedpostgres.BindingStateRetiring, managedpostgres.BindingStateDeleting:
		return true
	}
	return false
}

// postgresDatabaseTaskCreateProblem answers a refused insert. The PG store
// repeats the bound and ready checks under the database row lock, so a
// binding or a lifecycle change that raced the checks above lands here.
func (s *server) postgresDatabaseTaskCreateProblem(w http.ResponseWriter, r *http.Request, acct state.Account, err error) {
	var notReady state.PostgresDatabaseTaskNotReadyError
	var login postgresDatabaseTaskLoginError
	switch {
	case errors.As(err, &login):
		postgresDatabaseTaskLoginProblem(w, login.err)
	case errors.Is(err, state.ErrPostgresDatabaseTaskActive):
		api.WriteProblem(w, api.ErrPostgresDatabaseTaskActive())
	case errors.Is(err, state.ErrPostgresDatabaseTaskBound):
		// Name the apps when the binding list answers; the refusal stays a 409
		// whatever the list does.
		problem := s.refuseBoundDatabase(r, acct, r.PathValue("id"))
		if problem == nil || problem.Code != api.CodePostgresDatabaseBound {
			problem = api.ErrPostgresDatabaseBound("an app")
		}
		api.WriteProblem(w, problem)
	case errors.As(err, &notReady):
		api.WriteProblem(w, api.ErrPostgresDatabaseNotReady(notReady.State))
	case errors.Is(err, state.ErrNotFound):
		httpkit.NotFound(w, "no such database")
	default:
		api.WriteProblem(w, api.ErrInternal("could not record the database task"))
	}
}

func postgresDatabaseTaskView(task state.PostgresDatabaseTask) api.PostgresDatabaseTaskResponse {
	return api.PostgresDatabaseTaskResponse{
		ID: task.ID, DatabaseID: task.DatabaseID, Mode: task.Mode, ScriptSHA256: hex.EncodeToString(task.ScriptSHA256[:]),
		ScriptBytes: task.ScriptBytes, MaxRows: task.MaxRows, TimeoutSeconds: task.TimeoutSeconds, Status: string(task.Status),
		ExitCode: task.ExitCode, FailureCode: task.FailureCode, FailureMessage: task.FailureMessage,
		CancelRequestedAt: task.CancelRequestedAt, StartedAt: task.StartedAt, FinishedAt: task.FinishedAt, CreatedAt: task.CreatedAt,
	}
}

// postgresDatabaseTaskAudit records a task by its script's digest and size,
// never the script.
func postgresDatabaseTaskAudit(task state.PostgresDatabaseTask) map[string]any {
	return map[string]any{
		"database_id": task.DatabaseID, "task_id": task.ID, "mode": string(task.Mode),
		"script_sha256": hex.EncodeToString(task.ScriptSHA256[:]), "script_bytes": task.ScriptBytes,
		"max_rows": task.MaxRows, "timeout_seconds": task.TimeoutSeconds,
	}
}
