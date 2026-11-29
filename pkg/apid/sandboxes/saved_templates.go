package sandboxes

// Saved templates (ADR-20261129160000): a running ephemeral session saved
// as a named template. agentd captures the session, memory and disk, as a
// fork capture; every session started from the template restores it. The
// template has its source's shape, so a create that names one takes no
// preset, image, size or network of its own.

import (
	"context"
	"errors"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// SavedTemplateStore saves templates from running sessions.
type SavedTemplateStore interface {
	SaveSandboxTemplate(ctx context.Context, a agentstore.SandboxTemplateSave) (agentstore.SandboxTemplate, error)
}

// SaveTemplate handles POST /v1/sandboxes/{id}/template: it records the
// template, saving, and agentd captures the session. The template is ready
// once the shared store holds the capture; read it to see.
func (h *Handler) SaveTemplate(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.configured(w) {
		return
	}
	store, ok := h.Store.(SavedTemplateStore)
	if !ok || !h.Persistent {
		api.WriteProblem(w, api.ErrSandboxUnsupported("template", "saving a session as a template is not available on this platform yet"))
		return
	}
	var body api.SaveSandboxTemplateRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	if !api.ValidSandboxTemplateName(body.Name) {
		api.WriteProblem(w, api.ErrValidation("name must be 1-63 lowercase letters, digits and inner hyphens"))
		return
	}
	idx := acct.Plan.PlanIndex()
	if api.SandboxSavedTemplatesMax[idx] == 0 {
		api.WriteProblem(w, api.ErrAgentLimit(acct.Plan, "SandboxSavedTemplatesMax", 0, 1))
		return
	}
	t, err := store.SaveSandboxTemplate(r.Context(), agentstore.SandboxTemplateSave{AccountID: acct.ID, SessionID: r.PathValue("id"),
		Name: body.Name, Max: api.SandboxSavedTemplatesMax[idx]})
	if errors.Is(err, agentstore.ErrTemplateExists) {
		api.WriteProblem(w, api.ErrSandboxTemplateExists(body.Name))
		return
	}
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.template.save", err))
		return
	}
	h.auditTemplate(r.Context(), "sandbox.template.saved", t)
	httpkit.WriteJSON(w, http.StatusAccepted, templateView(t))
}

// savedTemplate starts the session from a saved template: the template's
// shape replaces the request's, which may name none of its own.
func (h *Handler) savedTemplate(acct state.Account, body createBody, t agentstore.SandboxTemplate, a *agentstore.SandboxAdmission) *api.Problem {
	saved := t.Saved
	in := body.CreateSandboxRequest
	switch {
	case !t.Ready():
		return api.ErrSandboxSavedTemplateNotReady(t.Name, saved.State)
	case a.Kind == api.SandboxKindPersistent:
		return api.ErrValidation("a session from a saved template is ephemeral")
	case a.WorkspaceSnapshotID != "":
		return api.ErrValidation("a session from a saved template takes no snapshot_id; the template holds its files")
	case in.RAMMB != 0 && in.RAMMB != saved.RAMMB, in.VCPU != 0 && in.VCPU != saved.VCPU:
		return api.ErrValidation("a session from a saved template has the template's ram_mb and vcpu")
	case in.Browser && !saved.Browser:
		return api.ErrValidation("a session from a saved template runs the browser only if its source did")
	case in.Network != nil && in.Network.Mode != "" && in.Network.Mode != saved.NetworkMode:
		return api.ErrValidation("a session from a saved template has the template's network mode, " + saved.NetworkMode)
	case saved.Browser && !h.Browser:
		return api.ErrSandboxUnsupported("browser", "the sandbox browser is not available on this platform yet")
	}
	if max := api.AgentRunRAMMBMax[acct.Plan.PlanIndex()]; saved.RAMMB > max {
		return api.ErrAgentLimit(acct.Plan, "AgentRunRAMMBMax", max, saved.RAMMB)
	}
	a.Preset, a.RAMMB, a.VCPU, a.NetworkMode, a.Browser = saved.Preset, saved.RAMMB, saved.VCPU, saved.NetworkMode, saved.Browser
	a.EgressAllow, a.EgressDeny = saved.EgressAllow, saved.EgressDeny
	a.ImageRef, a.ImageJobID, a.TemplateID, a.SavedTemplateID = saved.ImageRef, saved.ImageJobID, saved.BaseTemplateID, t.ID
	return nil
}

func savedTemplateView(t agentstore.SandboxTemplate) *api.SavedSandboxTemplate {
	s := t.Saved
	out := &api.SavedSandboxTemplate{State: s.State, SourceSandboxID: s.SourceID, StoredBytes: s.CaptureBytes, Preset: s.Preset,
		RAMMB: s.RAMMB, VCPU: s.VCPU, NetworkMode: s.NetworkMode, Browser: s.Browser}
	if s.OutcomeCode != "" {
		out.Error = &api.SandboxTemplateSaveError{Code: s.OutcomeCode, Message: s.OutcomeMessage}
	}
	return out
}
