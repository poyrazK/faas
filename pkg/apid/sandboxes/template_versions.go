package sandboxes

// Template versions (ADR-20270102090000 §1): every build of a template can be
// started by its id while it is kept, tags name builds, and a tagged build is
// kept until the tag moves.

import (
	"context"
	"errors"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// TemplateVersionStore reads a template's builds and moves its tags.
type TemplateVersionStore interface {
	SandboxTemplateBuilds(ctx context.Context, accountID, name string, max int) ([]agentstore.SandboxTemplateBuild, error)
	SandboxTemplateBuild(ctx context.Context, accountID, name, version string) (agentstore.SandboxTemplateBuild, error)
	SetSandboxTemplateTag(ctx context.Context, accountID, name, tag, buildID string, max int) error
	DeleteSandboxTemplateTag(ctx context.Context, accountID, name, tag string) error
}

// templateVersion is t as the sessions of one of its versions boot it.
func (h *Handler) templateVersion(ctx context.Context, acct state.Account, t agentstore.SandboxTemplate, version string) (agentstore.SandboxTemplate, *api.Problem) {
	store, ok := h.Store.(TemplateVersionStore)
	if !ok {
		return t, api.ErrSandboxUnsupported("template", "sandbox template versions are unavailable on this control-plane host")
	}
	b, err := store.SandboxTemplateBuild(ctx, acct.ID, t.Name, version)
	switch {
	case err != nil:
		return t, h.templateVersionProblem(acct, "sandbox.template.version", t.Name, version, err)
	case !b.Available:
		return t, api.ErrSandboxTemplateBuildUnavailable(t.Name, b.ID)
	}
	return t.AtVersion(b), nil
}

// ListTemplateBuilds handles GET /v1/sandbox-templates/{name}/builds.
func (h *Handler) ListTemplateBuilds(w http.ResponseWriter, r *http.Request, acct state.Account) {
	t, store, ok := h.readTemplate(w, r, acct)
	if !ok {
		return
	}
	builds, err := store.SandboxTemplateBuilds(r.Context(), acct.ID, t.Name, api.SandboxTemplateBuildsListMax)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.template.builds", err))
		return
	}
	out := api.SandboxTemplateVersionList{Items: make([]api.SandboxTemplateVersion, 0, len(builds))}
	for _, b := range builds {
		out.Items = append(out.Items, api.SandboxTemplateVersion{ID: b.ID, Status: b.Status, Error: b.Error, CreatedAt: b.CreatedAt,
			Available: b.Available, Tags: b.Tags, StartCmd: b.StartCmd, ReadyCmd: b.ReadyCmd})
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// PutTemplateTag handles PUT /v1/sandbox-templates/{name}/tags/{tag}.
func (h *Handler) PutTemplateTag(w http.ResponseWriter, r *http.Request, acct state.Account) {
	t, store, ok := h.readTemplate(w, r, acct)
	if !ok {
		return
	}
	var body api.SandboxTemplateTagRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	tag := r.PathValue("tag")
	if !api.ValidSandboxTemplateTag(tag) {
		api.WriteProblem(w, api.ErrValidation("a tag is 1-128 letters, digits, dots, underscores and hyphens, starts with a letter, a digit or an underscore, and is not a build's id"))
		return
	}
	switch {
	case body.BuildID != "" && !api.IsSandboxTemplateBuildID(body.BuildID):
		api.WriteProblem(w, api.ErrValidation("build_id must be a build's id; list them with GET /v1/sandbox-templates/"+t.Name+"/builds"))
		return
	case body.BuildID == "" && !t.Ready():
		api.WriteProblem(w, api.ErrSandboxTemplateNotReady(t.Name))
		return
	case body.BuildID == "":
		body.BuildID = t.LiveDeploymentID
	}
	limit := api.SandboxTemplateTagsMax[acct.Plan.PlanIndex()]
	err := store.SetSandboxTemplateTag(r.Context(), acct.ID, t.Name, tag, body.BuildID, limit)
	switch {
	case errors.Is(err, agentstore.ErrTemplateTagLimit):
		api.WriteProblem(w, api.ErrAgentLimit(acct.Plan, "SandboxTemplateTagsMax", limit, limit+1))
		return
	case errors.Is(err, agentstore.ErrSandboxTemplateBuildUnavailable):
		api.WriteProblem(w, api.ErrSandboxTemplateBuildUnavailable(t.Name, body.BuildID))
		return
	case err != nil:
		api.WriteProblem(w, h.templateVersionProblem(acct, "sandbox.template.tag", t.Name, body.BuildID, err))
		return
	}
	h.auditTemplateTag(r.Context(), "sandbox.template.tagged", t, tag, body.BuildID)
	h.answerTemplateTag(w, r, acct, store, t.Name, tag)
}

// answerTemplateTag writes the tag as it is stored now.
func (h *Handler) answerTemplateTag(w http.ResponseWriter, r *http.Request, acct state.Account, store TemplateStore, name, tag string) {
	t, err := store.SandboxTemplate(r.Context(), acct.ID, name)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.template.read", err))
		return
	}
	for _, g := range t.Tags {
		if g.Tag == tag {
			httpkit.WriteJSON(w, http.StatusOK, templateTagView(g))
			return
		}
	}
	api.WriteProblem(w, api.ErrSandboxTemplateVersionNotFound(name, tag))
}

// DeleteTemplateTag handles DELETE /v1/sandbox-templates/{name}/tags/{tag}.
// Without its default tag a template starts its newest build again.
func (h *Handler) DeleteTemplateTag(w http.ResponseWriter, r *http.Request, acct state.Account) {
	t, store, ok := h.readTemplate(w, r, acct)
	if !ok {
		return
	}
	tag := r.PathValue("tag")
	if err := store.DeleteSandboxTemplateTag(r.Context(), acct.ID, t.Name, tag); err != nil {
		api.WriteProblem(w, h.templateVersionProblem(acct, "sandbox.template.untag", t.Name, tag, err))
		return
	}
	h.auditTemplateTag(r.Context(), "sandbox.template.untagged", t, tag, t.Tag(tag))
	w.WriteHeader(http.StatusNoContent)
}

// readTemplate reads the template a request names, or writes why it cannot.
func (h *Handler) readTemplate(w http.ResponseWriter, r *http.Request, acct state.Account) (agentstore.SandboxTemplate, TemplateStore, bool) {
	store, ok := h.templates(w)
	if !ok {
		return agentstore.SandboxTemplate{}, nil, false
	}
	name := r.PathValue("name")
	t, err := store.SandboxTemplate(r.Context(), acct.ID, name)
	if err != nil {
		api.WriteProblem(w, h.templateVersionProblem(acct, "sandbox.template.read", name, "", err))
		return t, nil, false
	}
	return t, store, true
}

func (h *Handler) templateVersionProblem(acct state.Account, operation, name, version string, err error) *api.Problem {
	switch {
	case errors.Is(err, agentstore.ErrNotFound):
		return api.ErrSandboxTemplateNotFound(name)
	case errors.Is(err, agentstore.ErrTemplateVersionNotFound):
		return api.ErrSandboxTemplateVersionNotFound(name, version)
	}
	return h.problem(acct, operation, err)
}

func templateTagView(g agentstore.SandboxTemplateTag) api.SandboxTemplateTag {
	return api.SandboxTemplateTag{Tag: g.Tag, BuildID: g.BuildID, UpdatedAt: g.UpdatedAt}
}

func (h *Handler) auditTemplateTag(ctx context.Context, action string, t agentstore.SandboxTemplate, tag, buildID string) {
	if h.Audit != nil {
		h.Audit(ctx, action, t.AccountID, map[string]any{"template": t.Name, "app_id": t.AppID, "tag": tag, "build_id": buildID})
	}
}
