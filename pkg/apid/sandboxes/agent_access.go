package sandboxes

// What a session's coding agent is told about the session, and what the
// session may do to itself (ADR-20270101160500 §3, §5).

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/agentpresets"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/workloadidentity"
)

// SelfServiceStore reads what a session may do to itself.
type SelfServiceStore interface {
	LiveSandboxSelfService(ctx context.Context, c agentstore.SandboxMCPCaller) ([]string, bool, error)
}

// SandboxRelayVerifier reads the assertion vmmd signed for a session's relay
// connection; *workloadidentity.Verifier implements it.
type SandboxRelayVerifier interface {
	VerifySandboxRelay(token string, now time.Time) (workloadidentity.SandboxRelayClaims, error)
}

// agentAccess admits a session's briefing and self-service actions.
func (h *Handler) agentAccess(r *http.Request, in api.CreateSandboxRequest, a *agentstore.SandboxAdmission) *api.Problem {
	_, agentPreset := agentpresets.Lookup(a.Preset)
	switch {
	case in.Briefing == nil:
		a.Briefing = h.Briefing && agentPreset
	case !*in.Briefing:
	case !agentPreset:
		return api.ErrValidation("briefing: true needs a preset with a coding agent: " + strings.Join(agentpresets.Names(), ", "))
	case !h.Briefing:
		return api.ErrSandboxUnsupported("briefing", "agent briefings are not on for this installation yet")
	default:
		a.Briefing = true
	}
	actions, prob := api.NormalizeSandboxSelfService(in.SelfService)
	if prob != nil || len(actions) == 0 {
		return prob
	}
	if !h.SelfService {
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeSandboxSelfServiceDisabled, "Sandbox self-service is off",
			"self_service is not on for this installation yet")
	}
	if _, key, _ := middleware.AccountFromContext(r); key != nil {
		if key.AgentRunTokenID != "" {
			// The token ends with its run, and the session may not.
			return api.ErrValidation("self_service needs an account session or a stored API key, not a run's token")
		}
		a.SelfServiceIssuerKeyID = key.ID
	}
	a.SelfService = actions
	return nil
}

// SelfAction handles POST /v1/sandbox-self/actions: outboundd passes on what
// a process in a session asked for, with the assertion vmmd signed for that
// session. A caller without a valid one gets a bare 404.
func (h *Handler) SelfAction(w http.ResponseWriter, r *http.Request) {
	store, ok := h.Store.(SelfServiceStore)
	token, bearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || !bearer || !h.SelfService || h.RelayVerifier == nil || h.JobAccount == nil {
		http.NotFound(w, r)
		return
	}
	claims, err := h.RelayVerifier.VerifySandboxRelay(token, h.now())
	if err != nil {
		http.NotFound(w, r)
		return
	}
	var body api.SandboxSelfRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	if prob := body.Validate(); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	acct, sb, prob := h.selfSession(r.Context(), store, claims, body.Action)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	out, prob := h.selfAction(r.Context(), acct, sb, body)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// selfSession checks the grant now and returns the session and its account.
func (h *Handler) selfSession(ctx context.Context, store SelfServiceStore, c workloadidentity.SandboxRelayClaims, action string) (state.Account, agentstore.Sandbox, *api.Problem) {
	const operation = "sandbox.self"
	allowed, live, err := store.LiveSandboxSelfService(ctx, agentstore.SandboxMCPCaller{AccountID: c.AccountID, SandboxID: c.SandboxID, InstanceID: c.InstanceID})
	if err != nil {
		return state.Account{}, agentstore.Sandbox{}, h.problem(state.Account{ID: c.AccountID}, operation, err)
	}
	if !live || !containsAction(allowed, action) {
		return state.Account{}, agentstore.Sandbox{}, api.NewProblem(http.StatusForbidden, api.CodeSandboxSelfServiceNotAllowed, "Not allowed in this sandbox",
			"this sandbox was not created with self_service "+action+"; ask the person who runs it to do this from outside")
	}
	acct, err := h.JobAccount(ctx, c.AccountID)
	if err != nil {
		return state.Account{}, agentstore.Sandbox{}, h.problem(state.Account{ID: c.AccountID}, operation, err)
	}
	sb, err := h.Store.Sandbox(ctx, acct.ID, c.SandboxID)
	if err != nil {
		return state.Account{}, agentstore.Sandbox{}, h.problem(acct, operation, err)
	}
	return acct, sb, nil
}

func containsAction(allowed []string, action string) bool {
	for _, a := range allowed {
		if a == action {
			return true
		}
	}
	return false
}

func (h *Handler) selfAction(ctx context.Context, acct state.Account, sb agentstore.Sandbox, body api.SandboxSelfRequest) (api.SandboxSelfResult, *api.Problem) {
	switch body.Action {
	case api.SandboxSelfCheckpoint:
		return h.selfCheckpoint(ctx, acct, sb, body.Name)
	case api.SandboxSelfExtend:
		return h.selfExtend(ctx, acct, sb, body.ExtendSeconds)
	}
	return h.selfExpose(ctx, acct, sb, body.Port)
}

// selfCheckpoint is CreateCheckpoint for the session itself.
func (h *Handler) selfCheckpoint(ctx context.Context, acct state.Account, sb agentstore.Sandbox, name string) (api.SandboxSelfResult, *api.Problem) {
	store, ok := h.Store.(CheckpointStore)
	if !ok || !h.Persistent || !h.Checkpoints {
		return api.SandboxSelfResult{}, api.ErrSandboxUnsupported("checkpoint", "sandbox checkpoints are not available on this platform yet")
	}
	if prob := checkpointCreateProblem(acct, api.CreateSandboxCheckpointRequest{Name: name}); prob != nil {
		return api.SandboxSelfResult{}, prob
	}
	if prob := identityCopyProblem(sb, "checkpointed"); prob != nil {
		return api.SandboxSelfResult{}, prob
	}
	k, err := store.CreateSandboxCheckpoint(ctx, agentstore.SandboxCheckpointCreate{AccountID: acct.ID, SessionID: sb.ID, Name: name,
		Max: api.SandboxCheckpointsMax[acct.Plan.PlanIndex()]})
	if err != nil {
		return api.SandboxSelfResult{}, h.checkpointProblem(acct, "sandbox.checkpoint.create", name, err)
	}
	h.auditCheckpoint(ctx, "sandbox.checkpoint.created_from_inside", k)
	return api.SandboxSelfResult{Action: api.SandboxSelfCheckpoint, Checkpoint: k.Name, State: k.State}, nil
}

// selfExtend adds time to the session's lifetime, up to the plan's.
func (h *Handler) selfExtend(ctx context.Context, acct state.Account, sb agentstore.Sandbox, seconds int) (api.SandboxSelfResult, *api.Problem) {
	lifetime := sb.LifetimeSec
	if lifetime == 0 {
		lifetime = int(sb.ExpiresAt.Sub(sb.CreatedAt) / time.Second)
	}
	if limit := api.SandboxMaxLifetimeSec[acct.Plan.PlanIndex()]; seconds > limit-lifetime {
		return api.SandboxSelfResult{}, api.ErrAgentLimit(acct.Plan, "SandboxMaxLifetimeSec", limit, lifetime+min(seconds, limit))
	}
	lifetime += seconds
	idle, lifetime, expires, prob := h.timeouts(acct, sb, api.UpdateSandboxRequest{LifetimeS: &lifetime})
	if prob != nil {
		return api.SandboxSelfResult{}, prob
	}
	sb, err := h.Store.UpdateSandboxTimeouts(ctx, acct.ID, sb.ID, idle, lifetime, expires)
	if err != nil {
		return api.SandboxSelfResult{}, h.problem(acct, "sandbox.update", err)
	}
	h.auditSelf(ctx, "sandbox.extended_from_inside", acct, sb, map[string]any{"extend_s": seconds})
	return api.SandboxSelfResult{Action: api.SandboxSelfExtend, ExpiresAt: sb.ExpiresAt.UTC().Format(time.RFC3339)}, nil
}

// selfExpose gives a port a private URL. The answer carries no preview
// token: the session's creator gets one from outside. A port that already
// has an address keeps it, whatever its visibility, so the session cannot
// undo what its creator set.
func (h *Handler) selfExpose(ctx context.Context, acct state.Account, sb agentstore.Sandbox, port int) (api.SandboxSelfResult, *api.Problem) {
	if h.PreviewDomain == "" {
		return api.SandboxSelfResult{}, api.ErrSandboxPreviewsOff()
	}
	if prob := portRequestProblem(acct, api.ExposeSandboxPortRequest{Port: port, Visibility: api.SandboxPortPrivate}); prob != nil {
		return api.SandboxSelfResult{}, prob
	}
	if sandboxproto.ValidPreviewPort(port) != nil || sb.DesktopResolution != "" && api.IsSandboxDesktopControlPort(port) ||
		sb.Browser && api.IsSandboxBrowserControlPort(port) {
		return api.SandboxSelfResult{}, api.ErrValidation("the platform uses this port in the sandbox; serve on another one")
	}
	ports, err := h.Store.SandboxPorts(ctx, acct.ID, sb.ID)
	if err != nil {
		return api.SandboxSelfResult{}, h.problem(acct, "sandbox.port.list", err)
	}
	for _, p := range ports {
		if p.Port == port {
			return h.selfPort(sb, p), nil
		}
	}
	p, err := h.Store.ExposeSandboxPort(ctx, acct.ID, sb.ID, port, api.SandboxPortPrivate, nil, api.SandboxExposedPortsMax[acct.Plan.PlanIndex()], false)
	if err != nil {
		return api.SandboxSelfResult{}, h.exposeProblem(acct, err)
	}
	h.auditSelf(ctx, "sandbox.port.exposed_from_inside", acct, sb, map[string]any{"port": p.Port})
	return h.selfPort(sb, p), nil
}

func (h *Handler) selfPort(sb agentstore.Sandbox, p agentstore.SandboxPort) api.SandboxSelfResult {
	return api.SandboxSelfResult{Action: api.SandboxSelfPorts, Port: p.Port, URL: h.portView(sb.ID, p).URL}
}

func (h *Handler) auditSelf(ctx context.Context, action string, acct state.Account, sb agentstore.Sandbox, fields map[string]any) {
	if h.Audit != nil {
		fields["sandbox_id"] = sb.ID
		h.Audit(ctx, action, acct.ID, fields)
	}
}
