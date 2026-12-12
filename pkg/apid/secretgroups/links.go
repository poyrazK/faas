package secretgroups

import (
	"errors"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

// Links lists where a group's keys reach.
func (s Service) Links(w http.ResponseWriter, r *http.Request, acct state.Account) {
	owner := ownerOf(r, acct)
	links, ok := s.linkStore(w)
	if !ok {
		return
	}
	name := r.PathValue("name")
	rows, err := links.ListSecretGroupLinks(r.Context(), owner.ID, name)
	if err != nil {
		writeStoreProblem(w, err, name, "")
		return
	}
	out := make([]api.SecretGroupLink, 0, len(rows))
	for _, row := range rows {
		out = append(out, linkToAPI(row))
	}
	httpkit.WriteJSON(w, http.StatusOK, api.SecretGroupLinksResponse{Group: name, Links: out, Limit: owner.Limits.SecretGroupLinkCountMax})
}

// Reach lists the app scopes a group reaches and how many of their booted
// instances still hold an older value (ADR-20261130214124 §6).
func (s Service) Reach(w http.ResponseWriter, r *http.Request, acct state.Account) {
	owner := ownerOf(r, acct)
	links, ok := s.linkStore(w)
	if !ok {
		return
	}
	name := r.PathValue("name")
	rows, err := links.SecretGroupReach(r.Context(), owner.ID, name)
	if err != nil {
		writeStoreProblem(w, err, name, "")
		return
	}
	out := make([]api.SecretGroupReachApp, 0, len(rows))
	for _, row := range rows {
		out = append(out, api.SecretGroupReachApp{App: row.AppSlug, Scope: row.Scope, Instances: row.Booted, StaleInstances: row.Stale, OverriddenKeys: row.OverriddenKeys})
	}
	httpkit.WriteJSON(w, http.StatusOK, api.SecretGroupReachResponse{Group: name, Apps: out})
}

// Link links a group to a project environment or an app scope in the
// owner's namespace (ADR-20261130214124 §3). Linking needs the right to
// manage the owner's groups, which on an organization only owners and admins
// hold, and they already manage every project's secrets. An existing link
// answers 200 with that link; a new one 201.
func (s Service) Link(w http.ResponseWriter, r *http.Request, acct state.Account) {
	owner := ownerOf(r, acct)
	var req api.CreateSecretGroupLinkRequest
	if !httpkit.DecodeJSONLimit(w, r, &req, maxBodyBytes) {
		return
	}
	links, ok := s.linkStore(w)
	if !ok {
		return
	}
	name := r.PathValue("name")
	target, problem := s.resolveTarget(r, owner, req)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	max := owner.Limits.SecretGroupLinkCountMax
	link, created, err := links.LinkSecretGroup(r.Context(), name, state.SecretGroupLink{AccountID: owner.ID, Target: target, CreatedBy: owner.ActorID}, max)
	if errors.Is(err, state.ErrSecretGroupLinkLimit) {
		observed := max
		if list, listErr := links.ListSecretGroupLinks(r.Context(), owner.ID, name); listErr == nil {
			observed = len(list)
		}
		api.WriteProblem(w, api.ErrPlanLimitSecretGroupLinks(owner.Limits, observed))
		return
	}
	if err != nil {
		writeLinkProblem(w, err, owner, name)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
		s.audit(r.Context(), "secret_group.linked", owner, name, linkAudit(link))
	}
	httpkit.WriteJSON(w, status, linkToAPI(link))
}

// Unlink removes one link by ID.
func (s Service) Unlink(w http.ResponseWriter, r *http.Request, acct state.Account) {
	owner := ownerOf(r, acct)
	links, ok := s.linkStore(w)
	if !ok {
		return
	}
	name, id := r.PathValue("name"), r.PathValue("link")
	rows, err := links.ListSecretGroupLinks(r.Context(), owner.ID, name)
	if err != nil {
		writeStoreProblem(w, err, name, "")
		return
	}
	for _, link := range rows {
		if link.ID != id {
			continue
		}
		if err := links.UnlinkSecretGroup(r.Context(), owner.ID, name, link.Target); err != nil && !errors.Is(err, state.ErrNotFound) {
			writeStoreProblem(w, err, name, "")
			return
		}
		s.audit(r.Context(), "secret_group.unlinked", owner, name, linkAudit(link))
		w.WriteHeader(http.StatusNoContent)
		return
	}
	api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Secret group link not found",
		"secret group "+name+" has no link "+id))
}

// resolveTarget turns slugs into a link target in the owner's namespace.
func (s Service) resolveTarget(r *http.Request, owner Owner, req api.CreateSecretGroupLinkRequest) (state.SecretGroupLinkTarget, *api.Problem) {
	switch {
	case req.App != "" && req.Project == "" && req.Environment == "":
		scope := req.Scope
		scope = state.SecretGroupAppScope(scope)
		if !state.ValidSecretGroupName(scope) {
			return state.SecretGroupLinkTarget{}, api.ErrValidation("scope must be 1-40 lower-case letters, digits or dashes")
		}
		app, err := s.Host.Store().AppBySlug(r.Context(), req.App)
		if err != nil || app.AccountID != owner.ID {
			return state.SecretGroupLinkTarget{}, targetNotFound(err, "no app named "+req.App+" belongs to this group's owner")
		}
		return state.SecretGroupLinkTarget{Kind: state.SecretGroupTargetApp, AppID: app.ID, Scope: scope}, nil
	case req.Project != "" && req.Environment != "" && req.App == "" && req.Scope == "":
		project, err := s.Host.Store().ProjectBySlug(r.Context(), owner.ID, req.Project)
		if err != nil {
			return state.SecretGroupLinkTarget{}, targetNotFound(err, "no project named "+req.Project+" belongs to this group's owner")
		}
		return state.SecretGroupLinkTarget{Kind: state.SecretGroupTargetEnvironment, ProjectID: project.ID, EnvironmentSlug: req.Environment}, nil
	}
	return state.SecretGroupLinkTarget{}, api.ErrValidation("link either project and environment, or app (with an optional scope)")
}

func targetNotFound(err error, detail string) *api.Problem {
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		return api.ErrCapacity("could not resolve the link target")
	}
	return api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Link target not found", detail)
}

func writeLinkProblem(w http.ResponseWriter, err error, owner Owner, name string) {
	var conflict *state.SecretGroupKeyConflict
	switch {
	case errors.As(err, &conflict):
		api.WriteProblem(w, api.ErrSecretGroupKeyConflict(conflict.Key, conflict.OtherGroup))
	case errors.Is(err, state.ErrInvalidArgument):
		api.WriteProblem(w, api.ErrValidation("environment must be a project environment slug"))
	case errors.Is(err, state.ErrNotFound):
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found",
			"no secret group named "+name+", or the target is not in this group's owner (a personal group links only personal projects and apps, an organization's group only that organization's)"))
	default:
		api.WriteProblem(w, api.ErrCapacity("could not link secret group"))
	}
}

func (s Service) linkStore(w http.ResponseWriter) (state.SecretGroupLinkStore, bool) {
	links, ok := s.Host.Store().(state.SecretGroupLinkStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("secret group links are unavailable"))
	}
	return links, ok
}

func linkToAPI(link state.SecretGroupLink) api.SecretGroupLink {
	return api.SecretGroupLink{
		ID: link.ID, Target: link.Target.Kind, Project: link.ProjectSlug, Environment: link.Target.EnvironmentSlug,
		App: link.AppSlug, Scope: link.Target.Scope, CreatedAt: link.CreatedAt.UTC().Format(time.RFC3339),
	}
}

func linkAudit(link state.SecretGroupLink) map[string]any {
	data := map[string]any{"link_id": link.ID, "target": link.Target.Kind}
	if link.Target.Kind == state.SecretGroupTargetEnvironment {
		data["project_id"], data["environment"] = link.Target.ProjectID, link.Target.EnvironmentSlug
	} else {
		data["app_id"], data["scope"] = link.Target.AppID, link.Target.Scope
	}
	return data
}
