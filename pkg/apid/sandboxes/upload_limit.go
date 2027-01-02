package sandboxes

// Limits on what web-mode sessions send to the internet, and when an account
// hears of refused connections (ADR-20270101090000).

import (
	"context"
	"fmt"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// validUploadLimit checks a limit given in field. 0 is none, which needs no
// switch, so a limit can be lifted once it is off.
func (h *Handler) validUploadLimit(field string, mb int) *api.Problem {
	switch {
	case mb == 0:
		return nil
	case mb < 0 || mb > api.SandboxUploadLimitMBMax:
		return api.ErrValidation(fmt.Sprintf("%s must be from 1 to %d MiB, or 0 for no limit; got %d", field, api.SandboxUploadLimitMBMax, mb)).
			WithLimit(int64(api.SandboxUploadLimitMBMax), int64(mb))
	case !h.UploadLimit:
		return api.ErrSandboxUnsupported(field, "upload limits are not on for this control plane yet")
	}
	return nil
}

// applyUploadLimit sets a new session's own limit and the one in force. It
// runs after applyEgress, which resolves the named policy.
func (h *Handler) applyUploadLimit(a *agentstore.SandboxAdmission, n *api.SandboxNetwork) *api.Problem {
	if n != nil {
		if n.Upload != nil {
			return api.ErrValidation("network.upload is part of the answer only")
		}
		if n.UploadLimitMB != 0 && a.NetworkMode != api.SandboxNetworkWeb {
			return api.ErrValidation("network.upload_limit_mb applies to network.mode web only")
		}
		if prob := h.validUploadLimit("network.upload_limit_mb", n.UploadLimitMB); prob != nil {
			return prob
		}
		a.OwnEgress.UploadLimitMB = n.UploadLimitMB
	}
	a.UploadLimitMB = uploadLimitInForce(a.NetworkPolicy, a.OwnEgress)
	return nil
}

// uploadLimitInForce is the lower of a session's own limit and its named
// policy's; 0 is none. A policy that only reports its rules limits too: what
// a session sends cannot be taken back.
func uploadLimitInForce(p *agentstore.NetworkPolicy, own agentstore.SandboxOwnEgress) int {
	limit := own.UploadLimitMB
	if p != nil && p.UploadLimitMB > 0 && (limit == 0 || p.UploadLimitMB < limit) {
		limit = p.UploadLimitMB
	}
	return limit
}

// NetworkAlertStore keeps when accounts hear of refused connections;
// *agentstore.Store implements it.
type NetworkAlertStore interface {
	SandboxNetworkAlerts(ctx context.Context, accountID string) (int, error)
	PutSandboxNetworkAlerts(ctx context.Context, accountID string, refusals int) error
}

func (h *Handler) networkAlerts(w http.ResponseWriter) (NetworkAlertStore, bool) {
	if !h.configured(w) {
		return nil, false
	}
	store, ok := h.Store.(NetworkAlertStore)
	switch {
	case !ok:
		api.WriteProblem(w, api.ErrCapacity("sandbox network alerts are unavailable on this control-plane host"))
	case !h.TrafficLog:
		api.WriteProblem(w, api.ErrSandboxUnsupported("network alerts", "sandbox traffic logs, which alerts are made from, are not on for this control plane yet"))
	default:
		return store, true
	}
	return nil, false
}

// GetNetworkAlerts handles GET /v1/sandbox-network-alerts.
func (h *Handler) GetNetworkAlerts(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.networkAlerts(w)
	if !ok {
		return
	}
	n, err := store.SandboxNetworkAlerts(r.Context(), acct.ID)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.network_alerts.get", err))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, api.SandboxNetworkAlerts{Refusals: n})
}

// PutNetworkAlerts handles PUT /v1/sandbox-network-alerts.
func (h *Handler) PutNetworkAlerts(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.networkAlerts(w)
	if !ok {
		return
	}
	var body struct {
		Refusals *int `json:"refusals"`
	}
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	if body.Refusals == nil || *body.Refusals < 0 || *body.Refusals > api.SandboxRefusalAlertMax {
		api.WriteProblem(w, api.ErrValidation(fmt.Sprintf("refusals must be from 1 to %d, or 0 to turn the event off", api.SandboxRefusalAlertMax)))
		return
	}
	if err := store.PutSandboxNetworkAlerts(r.Context(), acct.ID, *body.Refusals); err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.network_alerts.put", err))
		return
	}
	if h.Audit != nil {
		h.Audit(r.Context(), "sandbox.network_alerts.updated", acct.ID, map[string]any{"refusals": *body.Refusals, "by": sessionCreator(r, acct)})
	}
	httpkit.WriteJSON(w, http.StatusOK, api.SandboxNetworkAlerts{Refusals: *body.Refusals})
}
