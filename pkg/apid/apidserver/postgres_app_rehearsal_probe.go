package apidserver

import (
	"errors"
	"net/http"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) getPostgresAppRehearsalProbe(w http.ResponseWriter, r *http.Request, acct state.Account) {
	parent, store, id, ok := s.postgresAppRehearsalAccess(w, r, acct)
	if !ok {
		return
	}
	q := r.URL.Query()
	scope, databaseID := recoveryScope(q.Get("scope")), q.Get("database_id")
	projectID, environmentID := q.Get("project_id"), q.Get("environment_id")
	if !api.ValidDeploymentResponseCheckID(databaseID) || !api.ValidPostgresAppRehearsalEnvironment(scope, projectID, environmentID) {
		api.WriteProblem(w, api.ErrValidation("select a bound database and its reviewed app environment"))
		return
	}
	if s.managedPostgresBindings == nil {
		api.WriteProblem(w, api.ErrCapacity("could not verify the selected PostgreSQL binding"))
		return
	}
	ctx := r.Context()
	source, bindings, review, ok := s.readPostgresRehearsalScope(w, ctx, store, parent, scope, databaseID)
	if !ok {
		return
	}
	const missing = "no reusable rehearsal for the selected app, database and environment"
	if review.ProjectID != projectID || review.EnvironmentID != environmentID || !slices.ContainsFunc(bindings, func(binding managedpostgres.Binding) bool {
		return binding.Access != managedpostgres.CredentialMigration
	}) {
		s.notFound(w, missing)
		return
	}
	copyApp, err := s.store.AppBySlugIncludingDeleted(ctx, apiSandboxSlug(id))
	if err == nil && !ownsPostgresAppRehearsal(parent, copyApp) {
		err = state.ErrNotFound
	}
	if errors.Is(err, state.ErrNotFound) {
		s.notFound(w, missing)
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read the rehearsal"))
		return
	}
	receipt, err := s.readScopedPostgresRehearsalEvidence(ctx, store, parent, copyApp, review, source.ID)
	if errors.Is(err, state.ErrNotFound) || errors.Is(err, state.ErrConflict) || receipt.SourceCode == "rehearsal_environment_changed" {
		s.notFound(w, missing)
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not verify the rehearsal receipt"))
		return
	}
	if receipt.SourceStatus == "unavailable" {
		api.WriteProblem(w, api.ErrCapacity("could not recheck the rehearsal environment"))
		return
	}
	original := copyApp.Manifest.APISandboxReplay.PostgresRehearsal.Request
	if !receipt.HTTPCheckPassed() || receipt.Cleanup != "complete" || receipt.FinishedAt == nil ||
		receipt.FinishedAt.IsZero() || !api.ValidPostgresAppRehearsalProbe(original.ProbePath, original.ExpectedSHA256) {
		api.WriteProblem(w, rehearsalConflict("rehearsal_probe_not_eligible", "Choose a rehearsal that passed its HTTP check and completed cleanup."))
		return
	}
	writeJSON(w, http.StatusOK, api.PostgresAppRehearsalProbe{
		RunID: receipt.ID, App: parent.Slug, AppID: parent.ID, Scope: review.Scope,
		ProjectID: review.ProjectID, EnvironmentID: review.EnvironmentID, SourceDatabaseID: source.ID,
		ProbePath: original.ProbePath, ExpectedSHA256: original.ExpectedSHA256,
	})
}
