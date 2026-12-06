// adr: 20261205155648 — listing and deciding changes held in a protected
// project environment.
package apidserver

import (
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/envapproval"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// loadChangeEnvironment loads the project environment a held-change route
// addresses. With the flag off for the project's organization, the routes
// answer 404.
func (s *server) loadChangeEnvironment(w http.ResponseWriter, r *http.Request, acct state.Account) (state.Project, state.ProjectEnvironment, state.EnvironmentChangeStore, bool) {
	project, ok := s.loadProject(w, r, acct)
	if !ok {
		return state.Project{}, state.ProjectEnvironment{}, nil, false
	}
	store, ok := s.environmentChanges()
	if !ok || !s.platformFlagFor(platformflags.ProtectedEnvironmentApprovals,
		platformflags.Subject{AccountID: project.AccountID, OrgID: project.OrgID}) {
		api.WriteProblem(w, api.ErrEnvironmentChangeNotFound(""))
		return state.Project{}, state.ProjectEnvironment{}, nil, false
	}
	env, err := s.store.ProjectEnvironmentBySlug(r.Context(), acct.ID, project.ID, r.PathValue("environment"))
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			api.WriteProblem(w, projectEnvironmentNotFound(project.Slug, r.PathValue("environment")))
		} else {
			api.WriteProblem(w, api.ErrCapacity("could not load project environment"))
		}
		return state.Project{}, state.ProjectEnvironment{}, nil, false
	}
	return project, env, store, true
}

// loadEnvironmentChange loads the held change {id} of the addressed
// environment.
func (s *server) loadEnvironmentChange(w http.ResponseWriter, r *http.Request, acct state.Account) (state.EnvironmentChange, state.EnvironmentChangeStore, bool) {
	_, env, store, ok := s.loadChangeEnvironment(w, r, acct)
	if !ok {
		return state.EnvironmentChange{}, nil, false
	}
	id := strings.ToLower(strings.TrimSpace(r.PathValue("id")))
	c, err := store.EnvironmentChange(r.Context(), id)
	if errors.Is(err, state.ErrNotFound) || err == nil && c.EnvironmentID != env.ID {
		api.WriteProblem(w, api.ErrEnvironmentChangeNotFound(id))
		return state.EnvironmentChange{}, nil, false
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read the held change"))
		return state.EnvironmentChange{}, nil, false
	}
	return c, store, true
}

// listEnvironmentChanges serves GET
// /v1/projects/{slug}/environments/{environment}/changes.
func (s *server) listEnvironmentChanges(w http.ResponseWriter, r *http.Request, acct state.Account) {
	project, env, store, ok := s.loadChangeEnvironment(w, r, acct)
	if !ok {
		return
	}
	limit := api.ProtectedChangeListMax
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > api.ProtectedChangeListMax {
			api.WriteProblem(w, api.ErrValidation("limit must be between 1 and "+strconv.Itoa(api.ProtectedChangeListMax)))
			return
		}
		limit = n
	}
	changes, err := store.ListEnvironmentChanges(r.Context(), env.ID, limit)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not list held changes"))
		return
	}
	out := api.ListEnvironmentChangesResponse{Changes: make([]api.EnvironmentChange, 0, len(changes))}
	base := strings.TrimRight(s.cliAuthURLBase, "/")
	appSlugs := map[string]string{}
	now := time.Now()
	for _, c := range changes {
		slug, seen := appSlugs[c.AppID]
		if !seen {
			slug = s.changeAppSlug(r, c)
			appSlugs[c.AppID] = slug
		}
		out.Changes = append(out.Changes, envapproval.View(c, envapproval.Names{
			Project: project.Slug, Environment: env.Slug, App: slug, BaseURL: base,
		}, now))
	}
	writeJSON(w, http.StatusOK, out)
}

// getEnvironmentChange serves GET
// /v1/projects/{slug}/environments/{environment}/changes/{id}.
func (s *server) getEnvironmentChange(w http.ResponseWriter, r *http.Request, acct state.Account) {
	c, _, ok := s.loadEnvironmentChange(w, r, acct)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, s.environmentChangeView(r.Context(), c, s.changeAppSlug(r, c)))
}

func (s *server) changeAppSlug(r *http.Request, c state.EnvironmentChange) string {
	if c.AppID == "" {
		return ""
	}
	app, err := s.store.AppByID(r.Context(), c.AppID)
	if err != nil {
		return ""
	}
	return app.Slug
}

// approveEnvironmentChange serves POST
// /v1/projects/{slug}/environments/{environment}/changes/{id}/approve.
func (s *server) approveEnvironmentChange(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s.decideEnvironmentChange(w, r, acct, true)
}

// rejectEnvironmentChange serves POST
// /v1/projects/{slug}/environments/{environment}/changes/{id}/reject.
func (s *server) rejectEnvironmentChange(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s.decideEnvironmentChange(w, r, acct, false)
}

// decideEnvironmentChange records an owner's or admin's decision; the route
// table reserves it for the approve action. Approving a held deploy unlocks
// its staged release: the caller starts it through promote.
func (s *server) decideEnvironmentChange(w http.ResponseWriter, r *http.Request, acct state.Account, approve bool) {
	var req api.DecideEnvironmentChangeRequest
	if err := decodeJSON(r, &req); err != nil && !errors.Is(err, io.EOF) {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	c, store, ok := s.loadEnvironmentChange(w, r, acct)
	if !ok {
		return
	}
	now := time.Now().UTC()
	decider := actorAccount(r, acct)
	p, _ := principalFrom(r)
	orgKey := p.Key != nil && !s.keyActsAsHolder(r.Context(), p.Key, decider.ID)
	if prob := envapproval.DecisionProblem(c, envapproval.Decider{AccountID: decider.ID, OrgKey: orgKey}, approve, req.Comment, now); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	decided, err := store.DecideEnvironmentChange(r.Context(), state.EnvironmentChangeDecision{
		ID: c.ID, Approve: approve, DecidedByAccountID: decider.ID,
		DecidedByPrincipal: releaseApprovalActorLabel(r, acct), Comment: strings.TrimSpace(req.Comment), Now: now,
	})
	if errors.Is(err, state.ErrEnvironmentChangeNotPending) {
		api.WriteProblem(w, api.ErrEnvironmentChangeNotPending(c.ID, "no longer pending"))
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not record the decision"))
		return
	}
	event := "environment.change_rejected"
	if approve {
		event = "environment.change_approved"
	}
	if s.audit != nil {
		s.audit.Emit(r.Context(), event, &acct.ID, map[string]any{
			"change": decided.ID, "deployment": decided.DeploymentID, "environment_id": decided.EnvironmentID,
			"requested_by": decided.RequestedByPrincipal, "actor": decided.DecidedByPrincipal,
		})
	}
	writeJSON(w, http.StatusOK, api.DecideEnvironmentChangeResponse{Change: s.environmentChangeView(r.Context(), decided, s.changeAppSlug(r, decided))})
}
