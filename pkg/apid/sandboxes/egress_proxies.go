package sandboxes

// Customer egress proxies (ADR-20261202083459 §1): a paid account registers
// its own HTTP(S) proxy, accepting the AUP addendum, and a web-mode session
// names it to leave through it. apid seals the URL, credentials and all, to
// the fleet recipient bound to the proxy's id; only vmmd opens it.

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/agentproxy"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// EgressProxyStore keeps accounts' egress proxies; *agentstore.Store
// implements it.
type EgressProxyStore interface {
	CreateEgressProxy(ctx context.Context, p agentstore.NewEgressProxy) (agentstore.EgressProxy, error)
	EgressProxies(ctx context.Context, accountID string) ([]agentstore.EgressProxy, error)
	EgressProxyRef(ctx context.Context, accountID, name string) (agentstore.EgressProxyRef, error)
	DeleteEgressProxy(ctx context.Context, accountID, name string) error
}

// errNoProxySealer is a control plane without the fleet recipient.
var errNoProxySealer = errors.New("sandboxes: no fleet recipient to seal egress proxies to")

func egressProxyProblem(err error, name string) *api.Problem {
	switch {
	case errors.Is(err, agentstore.ErrNotFound):
		return api.NewProblem(http.StatusNotFound, api.CodeSandboxEgressProxyNotFound, "Egress proxy not found",
			fmt.Sprintf("the account has no egress proxy named %q; list them with GET /v1/sandbox-egress-proxies", name))
	case errors.Is(err, agentstore.ErrEgressProxyExists):
		return api.NewProblem(http.StatusConflict, api.CodeSandboxEgressProxyExists, "Egress proxy exists",
			fmt.Sprintf("the account has an egress proxy named %q; delete it first or use another name", name))
	case errors.Is(err, agentstore.ErrEgressProxyInUse):
		return api.NewProblem(http.StatusConflict, api.CodeSandboxEgressProxyInUse, "Egress proxy in use",
			fmt.Sprintf("a session that has not ended uses the egress proxy %q; close it first", name))
	}
	return nil
}

// egressProxies answers the proxy store, or writes why there is none.
func (h *Handler) egressProxies(w http.ResponseWriter, acct state.Account, write bool) (EgressProxyStore, bool) {
	if !h.configured(w) {
		return nil, false
	}
	store, ok := h.Store.(EgressProxyStore)
	switch {
	case !ok:
		api.WriteProblem(w, api.ErrCapacity("egress proxies are unavailable on this control-plane host"))
	case !h.EgressProxies:
		api.WriteProblem(w, api.ErrSandboxUnsupported("egress proxy", "customer egress proxies are not on for this control plane yet"))
	case write && api.SandboxEgressProxiesMax[acct.Plan.PlanIndex()] == 0:
		api.WriteProblem(w, api.ErrAgentLimit(acct.Plan, "SandboxEgressProxiesMax", 0, 1))
	default:
		return store, true
	}
	return nil, false
}

// CreateEgressProxy handles POST /v1/sandbox-egress-proxies.
func (h *Handler) CreateEgressProxy(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.egressProxies(w, acct, true)
	if !ok {
		return
	}
	var body api.CreateSandboxEgressProxyRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	up, prob := validEgressProxy(body)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	id := uuid.NewString()
	sealed, err := h.sealEgressProxy(id, body.URL)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("egress proxies cannot be sealed on this control-plane host"))
		return
	}
	p, err := store.CreateEgressProxy(r.Context(), agentstore.NewEgressProxy{ID: id, AccountID: acct.ID, Name: body.Name,
		Host: up.Host, Port: int(up.Port), Scheme: up.Scheme, SealedURL: sealed, AUPAcceptedBy: acct.ID, Country: body.Country,
		Max: api.SandboxEgressProxiesMax[acct.Plan.PlanIndex()]})
	if err != nil {
		if prob := egressProxyProblem(err, body.Name); prob != nil {
			api.WriteProblem(w, prob)
			return
		}
		api.WriteProblem(w, h.problem(acct, "sandbox.egress_proxy.create", err))
		return
	}
	if h.Audit != nil {
		// Who accepted the AUP addendum: the API key, or the signed-in
		// account.
		acceptedBy := "account"
		if pr, ok := httpkit.PrincipalFrom(r); ok && pr.Key != nil {
			acceptedBy = "api_key:" + pr.Key.ID
		}
		h.Audit(r.Context(), "sandbox.egress_proxy.created", acct.ID, map[string]any{"name": p.Name, "host": p.Host,
			"port": p.Port, "scheme": p.Scheme, "aup_accepted": true, "aup_accepted_by": acceptedBy})
	}
	httpkit.WriteJSON(w, http.StatusCreated, egressProxyView(p))
}

// validEgressProxy checks a registration: a name, a URL the gateway will
// use, and the AUP addendum accepted.
func validEgressProxy(body api.CreateSandboxEgressProxyRequest) (*agentproxy.Upstream, *api.Problem) {
	if !api.ValidSandboxEgressProxyName(body.Name) {
		return nil, api.ErrValidation("name must be 1-63 lowercase letters, digits and dashes, starting with a letter or digit")
	}
	if !body.AcceptAUP {
		return nil, api.ErrValidation("accept_aup must be true: traffic through the proxy is the account's under the " +
			"acceptable use policy addendum for customer egress proxies")
	}
	if body.Country != "" && !api.ValidSandboxProxyCountry(body.Country) {
		return nil, api.ErrValidation(fmt.Sprintf("country %q is not an ISO 3166-1 code Gregale has locale defaults for "+
			"(uppercase, such as DE); leave it out and name locale and timezone on each session instead", body.Country))
	}
	up, err := agentproxy.ParseUpstream(body.URL)
	if err != nil {
		return nil, api.ErrValidation("url: " + err.Error())
	}
	return up, nil
}

func (h *Handler) sealEgressProxy(id, url string) ([]byte, error) {
	if h.SealEgressProxy == nil {
		return nil, errNoProxySealer
	}
	return h.SealEgressProxy(api.SandboxEgressProxyNamespace(id), []byte(url))
}

// ListEgressProxies handles GET /v1/sandbox-egress-proxies. URLs and
// credentials are never returned.
func (h *Handler) ListEgressProxies(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.egressProxies(w, acct, false)
	if !ok {
		return
	}
	ps, err := store.EgressProxies(r.Context(), acct.ID)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.egress_proxy.list", err))
		return
	}
	out := make([]api.SandboxEgressProxy, 0, len(ps))
	for _, p := range ps {
		out = append(out, egressProxyView(p))
	}
	httpkit.WriteJSON(w, http.StatusOK, map[string]any{"egress_proxies": out})
}

// DeleteEgressProxy handles DELETE /v1/sandbox-egress-proxies/{name}. A
// proxy a session not yet ended uses stays.
func (h *Handler) DeleteEgressProxy(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.egressProxies(w, acct, false)
	if !ok {
		return
	}
	name := r.PathValue("name")
	if err := store.DeleteEgressProxy(r.Context(), acct.ID, name); err != nil {
		if prob := egressProxyProblem(err, name); prob != nil {
			api.WriteProblem(w, prob)
			return
		}
		api.WriteProblem(w, h.problem(acct, "sandbox.egress_proxy.delete", err))
		return
	}
	if h.Audit != nil {
		h.Audit(r.Context(), "sandbox.egress_proxy.deleted", acct.ID, map[string]any{"name": name})
	}
	w.WriteHeader(http.StatusNoContent)
}

func egressProxyView(p agentstore.EgressProxy) api.SandboxEgressProxy {
	return api.SandboxEgressProxy{Name: p.Name, Scheme: p.Scheme, Host: p.Host, Port: p.Port,
		AUPAcceptedAt: p.AUPAcceptedAt, CreatedAt: p.CreatedAt, Country: p.Country}
}

// applyEgressProxy admits a web-mode session's named proxy as its id, and
// reports the country it exits in.
func (h *Handler) applyEgressProxy(ctx context.Context, acct state.Account, a *agentstore.SandboxAdmission, n *api.SandboxNetwork,
	country *string) *api.Problem {
	if n == nil || n.EgressProxy == "" {
		return nil
	}
	if a.NetworkMode != api.SandboxNetworkWeb {
		return api.ErrValidation("network.egress_proxy applies to network.mode web only")
	}
	store, ok := h.Store.(EgressProxyStore)
	if !ok || !h.EgressProxies {
		return api.ErrSandboxUnsupported("network.egress_proxy", "customer egress proxies are not on for this control plane yet")
	}
	if api.SandboxEgressProxiesMax[acct.Plan.PlanIndex()] == 0 {
		return api.ErrAgentLimit(acct.Plan, "SandboxEgressProxiesMax", 0, 1)
	}
	ref, err := store.EgressProxyRef(ctx, acct.ID, n.EgressProxy)
	if err != nil {
		if prob := egressProxyProblem(err, n.EgressProxy); prob != nil {
			prob.Status = http.StatusUnprocessableEntity
			return prob
		}
		return h.problem(acct, "sandbox.egress_proxy.find", err)
	}
	a.EgressProxyID, *country = ref.ID, ref.Country
	return nil
}
