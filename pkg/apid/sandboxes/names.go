package sandboxes

// adr: 20261224200000 §1 — named sandboxes. A name finds the account's open
// session of that name; get_or_create answers with it, or creates one.

import (
	"errors"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func validName(in api.CreateSandboxRequest) *api.Problem {
	switch {
	case in.Name == "" && in.GetOrCreate:
		return api.ErrValidation("get_or_create needs a name")
	}
	return api.ValidateSandboxNames(in.Name, 1)
}

// answerNamed answers a get_or_create with the open session of the name, as
// GET /v1/sandboxes/{id} does, and reports whether it answered. The answer
// carries the session's token, so the caller must be allowed to enter it. A
// tenant's session is never handed to a request for another tenant (tenant is
// the request's, or its checkpoint's source's), nor one
// with another identity, or none, to a request that names an identity.
func (h *Handler) answerNamed(w http.ResponseWriter, r *http.Request, acct state.Account, body createBody, tenant string) bool {
	sb, err := h.Store.OpenSandboxNamed(r.Context(), acct.ID, body.Name)
	switch {
	case errors.Is(err, agentstore.ErrNotFound):
		return false
	case err != nil:
		api.WriteProblem(w, h.problem(acct, "sandbox.named", err))
	case RepairSession(sb), sb.TenantID != tenant, body.Identity != "" && body.Identity != sb.Identity:
		api.WriteProblem(w, api.ErrSandboxNameTaken(body.Name))
	default:
		if prob := sessionAccess(r, acct, sb); prob != nil {
			api.WriteProblem(w, prob)
			return true
		}
		out := h.view(acct, sb, true)
		out.Reused = true
		if out.Volumes, err = h.sessionVolumes(r.Context(), sb.ID); err != nil {
			api.WriteProblem(w, h.problem(acct, "sandbox.named", err))
			return true
		}
		httpkit.WriteJSON(w, http.StatusOK, out)
	}
	return true
}

// listNamed is GET /v1/sandboxes?name=: the open session of the name, or an
// empty page.
func (h *Handler) listNamed(w http.ResponseWriter, r *http.Request, acct state.Account, name string) {
	out := api.SandboxList{Items: []api.Sandbox{}}
	sb, err := h.Store.OpenSandboxNamed(r.Context(), acct.ID, name)
	if err != nil && !errors.Is(err, agentstore.ErrNotFound) {
		api.WriteProblem(w, h.problem(acct, "sandbox.list", err))
		return
	}
	if err == nil && !RepairSession(sb) {
		item := h.view(acct, sb, false)
		if sb.RequiresAppRead && !CanAccessLinkedApp(r, acct) {
			// The caller may know the session is there, not what it reaches.
			item.Private, item.MCP = nil, nil
		}
		if !CanReadStorage(r, acct) {
			item.Buckets = nil
		}
		out.Items = append(out.Items, item)
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}
