package apidserver

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) checkPostgresAppRehearsalEvidence(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	parent, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	q := r.URL.Query()
	scope, databaseID := recoveryScope(q.Get("scope")), q.Get("database_id")
	maxAge, err := api.ParseManagedPostgresRestoreDrillMaxAge(q.Get("max_age"))
	if err != nil || !api.ValidDeploymentResponseCheckID(databaseID) || (scope != api.DefaultEnvScope && !api.ValidProjectEnvironmentSlug(scope)) {
		api.WriteProblem(w, api.ErrValidation("select a bound database, a valid scope and a positive max_age"))
		return
	}
	store, storeOK := s.store.(appRehearsalStore)
	history, historyOK := s.store.(state.PostgresAppRehearsalEvidenceStore)
	if !storeOK || !historyOK || s.managedPostgres == nil || s.managedPostgresBindings == nil {
		api.WriteProblem(w, api.ErrCapacity("could not read app recovery rehearsal evidence"))
		return
	}
	ctx := r.Context()
	source, scoped, review, ok := s.readPostgresRehearsalScope(w, ctx, store, parent, scope, databaseID)
	if !ok {
		return
	}
	out := api.PostgresAppRehearsalCheck{
		App: parent.Slug, AppID: parent.ID, Scope: scope, ProjectID: review.ProjectID, EnvironmentID: review.EnvironmentID,
		SourceDatabaseID: source.ID, MaxAgeSeconds: maxAge.Seconds(), EvaluatedAt: time.Now().UTC(),
	}
	copies, err := history.PostgresAppRehearsalEvidence(ctx, parent, source.ID, review)
	if err != nil {
		writeUnknownPostgresRehearsalCheck(w, out, "rehearsal_evidence_unavailable", "Gregale could not read the recorded rehearsal attempts.")
		return
	}
	for i, copyApp := range copies {
		receipt, err := s.readScopedPostgresRehearsalEvidence(ctx, store, parent, copyApp, review, source.ID)
		if err != nil {
			if i == 0 {
				writeUnknownPostgresRehearsalCheck(w, out, "rehearsal_receipt_unavailable", "Gregale could not verify the newest rehearsal receipt.")
				return
			}
			break
		}
		if i == 0 {
			out.LatestAttempt = &receipt
		}
		if receipt.HTTPCheckPassed() && receipt.Cleanup == "complete" && receipt.FinishedAt != nil && !receipt.FinishedAt.IsZero() {
			out.LastSuccess = &receipt
			break
		}
	}
	out.EvaluatedAt = time.Now().UTC()
	evaluatePostgresAppRehearsalCheck(&out, maxAge, time.Now, func() *api.Problem {
		current, err := s.managedPostgres.Get(ctx, parent.AccountID, source.ID)
		if errors.Is(err, managedpostgres.ErrNotFound) || (err == nil && current.OrgID != parent.OrgID) {
			return rehearsalConflict("rehearsal_source_changed", "The rehearsed database is no longer available in this workspace.")
		}
		if err != nil {
			return api.ErrCapacity("could not recheck the source database")
		}
		return s.matchPostgresAppRehearsalSource(ctx, store, parent, copies[0].Manifest.APISandboxReplay, current, scoped)
	})
	writeJSON(w, http.StatusOK, out)
}

// readPostgresRehearsalScope authorizes the database binding in the current
// app and environment before opening any private rehearsal history.
func (s *server) readPostgresRehearsalScope(w http.ResponseWriter, ctx context.Context, store state.ReleaseReviewStore, parent state.App, scope, databaseID string) (managedpostgres.Database, []managedpostgres.Binding, api.AppReleaseReview, bool) {
	bindings, err := s.managedPostgresBindings.List(ctx, parent.AccountID, databaseID)
	if errors.Is(err, managedpostgres.ErrNotFound) {
		s.notFound(w, "no database binding for the selected app and environment")
		return managedpostgres.Database{}, nil, api.AppReleaseReview{}, false
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not verify the selected PostgreSQL binding"))
		return managedpostgres.Database{}, nil, api.AppReleaseReview{}, false
	}
	var scoped []managedpostgres.Binding
	for _, b := range bindings {
		if b.AppID == parent.ID && recoveryScope(b.Scope) == scope && b.State != managedpostgres.BindingStateDeleted {
			scoped = append(scoped, b)
		}
	}
	if len(scoped) == 0 {
		s.notFound(w, "no database binding for the selected app and environment")
		return managedpostgres.Database{}, nil, api.AppReleaseReview{}, false
	}
	source, err := s.managedPostgres.Get(ctx, parent.AccountID, databaseID)
	if errors.Is(err, managedpostgres.ErrNotFound) || (err == nil && source.OrgID != parent.OrgID) {
		s.notFound(w, "no database binding for the selected app and environment")
		return managedpostgres.Database{}, nil, api.AppReleaseReview{}, false
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not verify the selected PostgreSQL database"))
		return managedpostgres.Database{}, nil, api.AppReleaseReview{}, false
	}
	review, err := store.ReadReleaseReview(ctx, parent.ID, scope)
	if errors.Is(err, state.ErrNotFound) {
		s.notFound(w, "no such project environment for the selected app")
		return managedpostgres.Database{}, nil, api.AppReleaseReview{}, false
	}
	if err != nil || review.AppID != parent.ID || review.Scope != scope ||
		!api.ValidPostgresAppRehearsalEnvironment(scope, review.ProjectID, review.EnvironmentID) {
		api.WriteProblem(w, api.ErrCapacity("could not verify the selected app environment"))
		return managedpostgres.Database{}, nil, api.AppReleaseReview{}, false
	}
	return source, scoped, review, true
}

func writeUnknownPostgresRehearsalCheck(w http.ResponseWriter, out api.PostgresAppRehearsalCheck, code, detail string) {
	out.Status, out.Code, out.Detail, out.NextAction = "unknown", code, detail, "retry_rehearsal_check"
	writeJSON(w, http.StatusOK, out)
}

func (s *server) readScopedPostgresRehearsalEvidence(ctx context.Context, store appRehearsalStore, parent, copyApp state.App, review api.AppReleaseReview, databaseID string) (api.PostgresAppRehearsal, error) {
	if !ownsPostgresAppRehearsal(parent, copyApp) {
		return api.PostgresAppRehearsal{}, state.ErrConflict
	}
	req := copyApp.Manifest.APISandboxReplay.PostgresRehearsal.Request
	if req.SourceDatabaseID != databaseID || !req.MatchesSourceEnvironment(review) {
		return api.PostgresAppRehearsal{}, state.ErrConflict
	}
	id, err := uuid.Parse(strings.TrimPrefix(copyApp.Slug, api.APISandboxSlugPrefix))
	if err != nil || copyApp.Slug != apiSandboxSlug(id.String()) {
		return api.PostgresAppRehearsal{}, state.ErrConflict
	}
	return s.readPostgresAppRehearsal(ctx, store, parent, copyApp, id.String())
}
