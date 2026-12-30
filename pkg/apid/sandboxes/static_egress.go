package sandboxes

import (
	"context"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// applyStaticEgress admits network.static_egress (ADR-20261220090000 §1):
// "shared", the published pool, on paid plans once an operator has put a
// node in it; "dedicated", the account's own address, on paid plans while
// FAAS_SANDBOX_DEDICATED_EGRESS is on and the account holds one. It needs a
// network mode that leaves the VM and no customer egress proxy, whose
// address the traffic would carry instead.
func (h *Handler) applyStaticEgress(ctx context.Context, acct state.Account, a *agentstore.SandboxAdmission, n *api.SandboxNetwork) *api.Problem {
	if n == nil || n.StaticEgress == "" {
		return nil
	}
	idx := acct.Plan.PlanIndex()
	kind := state.StaticEgressKindSandboxPool
	switch n.StaticEgress {
	case api.SandboxStaticEgressSharedMode:
		if !api.SandboxStaticEgressShared[idx] {
			return api.ErrAgentLimit(acct.Plan, "SandboxStaticEgressShared", 0, 1)
		}
	case api.SandboxStaticEgressDedicatedMode:
		if !h.DedicatedEgress {
			return api.ErrSandboxUnsupported("network.static_egress", "dedicated egress addresses are not offered yet; use shared")
		}
		if !api.SandboxStaticEgressDedicated[idx] {
			return api.ErrAgentLimit(acct.Plan, "SandboxStaticEgressDedicated", 0, 1)
		}
		kind = state.StaticEgressKindSandboxDedicated
	default:
		return api.ErrValidation("network.static_egress must be shared or dedicated")
	}
	if a.NetworkMode == api.SandboxNetworkNone {
		return api.ErrValidation("network.static_egress needs network.mode web or registries: mode none sends nothing out")
	}
	if a.EgressProxyID != "" {
		return api.ErrValidation("network.static_egress and network.egress_proxy exclude each other: a proxied session leaves from the proxy's address")
	}
	addrs, prob := h.staticEgressAddresses(ctx, acct)
	if prob != nil {
		return prob
	}
	for _, addr := range addrs {
		// Only IPv4 rows place a session (schedd's placeStaticEgress).
		if addr.Kind == kind && addr.IP.Is4() {
			a.StaticEgress = n.StaticEgress
			return nil
		}
	}
	if kind == state.StaticEgressKindSandboxDedicated {
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeSandboxUnsupported, "No dedicated egress address",
			"network.static_egress: this account holds no dedicated sandbox egress address")
	}
	return api.ErrSandboxUnsupported("network.static_egress", "the shared egress pool has no address on this control plane yet")
}

// staticEgressAddresses reads the pool and the account's dedicated
// addresses; without an inventory the feature is off.
func (h *Handler) staticEgressAddresses(ctx context.Context, acct state.Account) ([]state.StaticEgressAddress, *api.Problem) {
	if h.StaticEgress == nil {
		return nil, api.ErrSandboxUnsupported("network.static_egress", "static egress addresses are not on for this control plane")
	}
	addrs, err := h.StaticEgress.SandboxStaticEgressAddresses(ctx, acct.ID)
	if err != nil {
		return nil, h.problem(acct, "sandbox.static_egress", err)
	}
	return addrs, nil
}

// GetEgressAddresses handles GET /v1/sandbox-egress-addresses
// (ADR-20261220090000 §2): the addresses sessions with static egress leave
// from, for a customer's allowlist.
func (h *Handler) GetEgressAddresses(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.configured(w) {
		return
	}
	out := api.SandboxEgressAddresses{Shared: []string{}, Dedicated: []string{}}
	if h.StaticEgress != nil {
		addrs, prob := h.staticEgressAddresses(r.Context(), acct)
		if prob != nil {
			api.WriteProblem(w, prob)
			return
		}
		for _, a := range addrs {
			switch a.Kind {
			case state.StaticEgressKindSandboxPool:
				if a.IP.Is4() {
					out.Shared = append(out.Shared, a.IP.String())
				} else {
					out.Shared6 = append(out.Shared6, a.IP.String())
				}
			case state.StaticEgressKindSandboxDedicated:
				if h.DedicatedEgress {
					out.Dedicated = append(out.Dedicated, a.IP.String())
				}
			}
		}
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}
