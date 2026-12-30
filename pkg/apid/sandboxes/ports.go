package sandboxes

// Exposed ports (ADR-20261027090013 §11): expose a live session's guest port
// at https://<port>-<sandbox id>.<preview domain>, list, read and remove its
// ports. A private port's view carries a preview token, good for that port
// alone; a public port (SandboxPublicPreview) needs none. gatewayd-internal
// serves the preview hosts. tcp: true also gives the port a public TCP port
// at <FAAS_SANDBOX_TCP_HOST>:<50000-59999> (item 17), which
// gatewayd-public's sandbox tcpd serves.

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/sandboxtoken"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// ExposePort handles POST /v1/sandboxes/{id}/ports.
func (h *Handler) ExposePort(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.previewsConfigured(w) {
		return
	}
	var body api.ExposeSandboxPortRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	if body.Visibility == "" {
		body.Visibility = api.SandboxPortPrivate
	}
	if prob := portRequestProblem(acct, body); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if prob := h.tcpProblem(acct, body); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	var prob *api.Problem
	if body.AllowedIPs, prob = h.allowedIPs(acct, body.AllowedIPs); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if body.Hostname, prob = h.portHostname(acct, body.Hostname); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	sb, ok := h.executionSandbox(w, r, acct, "sandbox.port.expose")
	if !ok {
		return
	}
	if (sb.DesktopResolution != "" && api.IsSandboxDesktopControlPort(body.Port)) ||
		(sb.Browser && api.IsSandboxBrowserControlPort(body.Port)) {
		if body.Visibility == api.SandboxPortPublic || body.WantsTCP() {
			api.WriteProblem(w, privateControlPortProblem())
			return
		}
		// A private re-exposure also releases any legacy public TCP mapping.
		body.TCP = new(bool)
	}
	port, err := h.expose(r, acct, body)
	if err != nil {
		api.WriteProblem(w, h.exposeProblem(acct, err))
		return
	}
	if h.Audit != nil {
		h.Audit(r.Context(), "sandbox.port.exposed", acct.ID, map[string]any{"sandbox_id": r.PathValue("id"), "port": port.Port,
			"visibility": port.Visibility, "tcp_public_port": port.TCPPublicPort, "allowed_ips": len(port.AllowedIPs), "hostname": port.Hostname})
	}
	h.writePort(w, r, acct, sb, http.StatusCreated, port)
}

func (h *Handler) expose(r *http.Request, acct state.Account, body api.ExposeSandboxPortRequest) (agentstore.SandboxPort, error) {
	idx := acct.Plan.PlanIndex()
	if body.WantsTCP() {
		return h.Store.ExposeSandboxTCPPort(r.Context(), acct.ID, r.PathValue("id"), body.Port, body.Visibility, body.AllowedIPs,
			api.SandboxExposedPortsMax[idx], api.SandboxTCPPublicPortsMax[idx], agentstore.WithPortHostname(body.Hostname))
	}
	// tcp left out keeps a TCP port the port holds (the SDKs' expose
	// helpers send none); only tcp: false gives it up.
	return h.Store.ExposeSandboxPort(r.Context(), acct.ID, r.PathValue("id"), body.Port, body.Visibility, body.AllowedIPs, api.SandboxExposedPortsMax[idx],
		body.TCP != nil, agentstore.WithPortHostname(body.Hostname))
}

// tcpProblem refuses tcp: true where the operator serves no public TCP
// ports, or on a plan without them (ADR-20261027090013 item 17).
func (h *Handler) tcpProblem(acct state.Account, body api.ExposeSandboxPortRequest) *api.Problem {
	switch {
	case !body.WantsTCP():
		return nil
	case h.TCPHost == "":
		return api.ErrSandboxUnsupported("tcp", "public TCP ports are not available on this platform yet; use gregale sandbox session port-forward")
	case api.SandboxTCPPublicPortsMax[acct.Plan.PlanIndex()] == 0:
		return api.ErrAgentLimit(acct.Plan, "SandboxTCPPublicPortsMax", 0, 1)
	}
	return nil
}

// exposeProblem answers a full public TCP port range as a capacity problem,
// not the account's limit.
func (h *Handler) exposeProblem(acct state.Account, err error) *api.Problem {
	var limit *agentstore.LimitError
	if errors.As(err, &limit) && limit.Limit == "SandboxTCPPublicPortRange" {
		return api.ErrCapacity("every public sandbox TCP port is taken; retry later")
	}
	var taken *agentstore.PreviewNameTakenError
	if errors.As(err, &taken) {
		return api.NewProblem(http.StatusConflict, api.CodeSandboxPreviewHostnameTaken, "Preview hostname in use",
			fmt.Sprintf("port %d of sandbox %s has %s; release it there with hostname: \"\", or close that session", taken.Port, taken.SandboxID, taken.Hostname))
	}
	if errors.Is(err, agentstore.ErrPreviewDomainUnverified) {
		return api.ErrValidation("hostname must be one label under a verified preview domain of the account; see gregale sandbox preview domain list")
	}
	return h.problem(acct, "sandbox.port.expose", err)
}

func privateControlPortProblem() *api.Problem {
	return api.ErrValidation("sandbox control ports require a private preview")
}

func portRequestProblem(acct state.Account, body api.ExposeSandboxPortRequest) *api.Problem {
	if err := sandboxproto.ValidPreviewPort(body.Port); err != nil {
		return api.ErrValidation("port must be 1-65535 and not one the platform reserves in the guest")
	}
	if body.Port == api.SandboxBrowserLivePort {
		// The live view's mode comes from its token (ADR-20261128180713
		// §1): only POST …/live exposes it, and never in public.
		return api.ErrValidation(fmt.Sprintf("port %d is the browser's live view; open it with POST /v1/sandboxes/{id}/live", body.Port))
	}
	switch body.Visibility {
	case api.SandboxPortPrivate:
	case api.SandboxPortPublic:
		if !api.SandboxPublicPreview[acct.Plan.PlanIndex()] {
			return api.ErrSandboxPublicPreviewGated(acct.Plan)
		}
	default:
		return api.ErrValidation("visibility must be private or public")
	}
	return nil
}

// ListPorts handles GET /v1/sandboxes/{id}/ports. The list carries no
// preview tokens; read one port for its token.
func (h *Handler) ListPorts(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.previewsConfigured(w) {
		return
	}
	sb, err := h.Store.Sandbox(r.Context(), acct.ID, r.PathValue("id"))
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.port.list", err))
		return
	}
	ports, err := h.Store.SandboxPorts(r.Context(), acct.ID, sb.ID)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.port.list", err))
		return
	}
	out := api.SandboxPortList{Items: make([]api.SandboxPort, 0, len(ports))}
	custom := h.previewURLs(r.Context(), acct, sb.ID)
	for _, p := range ports {
		view := h.portView(sb.ID, p)
		view.CustomURLs = custom(p)
		out.Items = append(out.Items, view)
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// GetPort handles GET /v1/sandboxes/{id}/ports/{port}: the port with a
// fresh preview token while the session is live.
func (h *Handler) GetPort(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.previewsConfigured(w) {
		return
	}
	n, ok := pathPort(w, r)
	if !ok {
		return
	}
	sb, ok := h.executionSandbox(w, r, acct, "sandbox.port.get")
	if !ok {
		return
	}
	ports, err := h.Store.SandboxPorts(r.Context(), acct.ID, sb.ID)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.port.get", err))
		return
	}
	for _, p := range ports {
		if p.Port == n {
			h.writePort(w, r, acct, sb, http.StatusOK, p)
			return
		}
	}
	api.WriteProblem(w, portNotFound())
}

// UnexposePort handles DELETE /v1/sandboxes/{id}/ports/{port}. Gateways
// stop routing the port within their route cache's lifetime.
func (h *Handler) UnexposePort(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.previewsConfigured(w) {
		return
	}
	n, ok := pathPort(w, r)
	if !ok {
		return
	}
	if err := h.Store.UnexposeSandboxPort(r.Context(), acct.ID, r.PathValue("id"), n); err != nil {
		if errors.Is(err, agentstore.ErrNotFound) {
			api.WriteProblem(w, portNotFound())
			return
		}
		api.WriteProblem(w, h.problem(acct, "sandbox.port.unexpose", err))
		return
	}
	if h.Audit != nil {
		h.Audit(r.Context(), "sandbox.port.unexposed", acct.ID, map[string]any{"sandbox_id": r.PathValue("id"), "port": n})
	}
	w.WriteHeader(http.StatusNoContent)
}

func pathPort(w http.ResponseWriter, r *http.Request) (int, bool) {
	n, err := strconv.Atoi(r.PathValue("port"))
	if err != nil || n < 1 || n > 65535 {
		api.WriteProblem(w, portNotFound())
		return 0, false
	}
	return n, true
}

func portNotFound() *api.Problem {
	return api.NewProblem(http.StatusNotFound, api.CodeSandboxNotFound, "Port not found", "the sandbox session does not expose this port")
}

func (h *Handler) previewsConfigured(w http.ResponseWriter) bool {
	if !h.configured(w) {
		return false
	}
	if h.PreviewDomain == "" {
		api.WriteProblem(w, api.ErrSandboxPreviewsOff())
		return false
	}
	return true
}

func (h *Handler) portView(sandboxID string, p agentstore.SandboxPort) api.SandboxPort {
	out := api.SandboxPort{Port: p.Port, Visibility: p.Visibility, CreatedAt: p.CreatedAt, AllowedIPs: p.AllowedIPs, Hostname: p.Hostname,
		URL: "https://" + api.SandboxPreviewHost(p.Port, sandboxID, h.PreviewDomain)}
	if p.TCPPublicPort != 0 && h.TCPHost != "" {
		out.TCPPublicPort, out.TCPAddress = p.TCPPublicPort, net.JoinHostPort(h.TCPHost, strconv.Itoa(p.TCPPublicPort))
	}
	return out
}

// writePort writes a port with a preview token for a private port of a live
// session; the token ends with the session at the latest. The browser's
// live view port gets none: its token carries a view or control mode, and
// only POST …/live (flag, plan gate, audit) mints one (ADR-20261128180713 §1).
func (h *Handler) writePort(w http.ResponseWriter, r *http.Request, acct state.Account, sb agentstore.Sandbox, status int, p agentstore.SandboxPort) {
	out := h.portView(sb.ID, p)
	out.CustomURLs = h.previewURLs(r.Context(), acct, sb.ID)(p)
	if p.Visibility == api.SandboxPortPrivate && p.Port != api.SandboxBrowserLivePort &&
		!agentstore.SandboxTerminal(sb.State) && sb.CloseRequestedAt == nil {
		now := h.now().UTC()
		expires := now.Add(api.SandboxPreviewTokenTTLSec * time.Second)
		if sb.ExpiresAt.Before(expires) {
			expires = sb.ExpiresAt
		}
		token, err := h.Tokens.SignPreview(sandboxtoken.PreviewClaims{SandboxID: sb.ID, AccountID: sb.AccountID, Port: p.Port,
			IssuedAt: now, ExpiresAt: expires})
		if err != nil {
			api.WriteProblem(w, h.problem(acct, "sandbox.port.token", err))
			return
		}
		out.PreviewToken, out.PreviewTokenExpiresAt = token, &expires
	}
	httpkit.WriteJSON(w, status, out)
}
