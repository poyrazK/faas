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
	case in.Name == "":
		return nil
	case !api.ValidSandboxName(in.Name):
		return api.ErrValidation("name must be 1-63 lowercase letters, digits and inner hyphens")
	case in.Checkpoint != "":
		return api.ErrValidation("a session from a checkpoint takes no name yet; keep its id, or create a named session without checkpoint")
	}
	return nil
}

// answerNamed answers a get_or_create with the open session of the name, as
// GET /v1/sandboxes/{id} does, and reports whether it answered. A tenant's
// session is never handed to a request for another tenant.
func (h *Handler) answerNamed(w http.ResponseWriter, r *http.Request, acct state.Account, body createBody) bool {
	sb, err := h.Store.OpenSandboxNamed(r.Context(), acct.ID, body.Name)
	switch {
	case errors.Is(err, agentstore.ErrNotFound):
		return false
	case err != nil:
		api.WriteProblem(w, h.problem(acct, "sandbox.named", err))
	case RepairSession(sb), sb.TenantID != body.Tenant:
		api.WriteProblem(w, api.ErrSandboxNameTaken(body.Name))
	case sb.RequiresAppRead && !CanAccessLinkedApp(r, acct):
		api.WriteProblem(w, linkedAppAccessDenied())
	default:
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
		out.Items = append(out.Items, h.view(acct, sb, false))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}
