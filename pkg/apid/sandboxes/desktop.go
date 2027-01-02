package sandboxes

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// desktop admits preset desktop as a preset session that boots the desktop
// base agent-pool imaged stages (ADR-20261124075005 §1, amendment 2) and
// marks the body, so admission records the screen and exposes the views.
func (h *Handler) desktop(body *createBody) *api.Problem {
	if body.Preset != api.SandboxPresetDesktop {
		return nil
	}
	switch {
	case !h.DesktopBase:
		return api.ErrSandboxUnsupported("preset", "sandbox desktops are not available on this platform yet")
	case body.Image != "" || body.Template != "" || body.Pull != "" || body.RegistryAuth != nil || body.Browser:
		return api.ErrValidation("preset desktop takes no image, template, pull, registry_auth or browser")
	}
	body.desktop = true
	return nil
}

// DesktopStore creates gregale_desktop sessions; *agentstore.Store
// implements it.
type DesktopStore interface {
	CreateDesktopSession(ctx context.Context, a agentstore.SandboxAdmission, args agentstore.SandboxActionArgs,
		call agentstore.SandboxTaskCall) (agentstore.Sandbox, bool, error)
}

// AdmitDesktopSession admits a gregale_desktop session for an agent
// thread's tool call (ADR-20261124075005 amendment 4): a desktop in web
// mode at resolution, with the browser sessions' idle close and the plan's
// sandbox lifetime (ADR-20261201180101 §3),
// driven by its actions rather than a preview. Its first action, first,
// screenshots the desktop once it is ready.
func (h *Handler) AdmitDesktopSession(ctx context.Context, acct state.Account, resolution string, creds []api.SandboxCredential,
	first agentstore.SandboxActionArgs, call agentstore.SandboxTaskCall) (sb agentstore.Sandbox, existing bool, prob *api.Problem) {
	store, ok := h.Store.(DesktopStore)
	if !ok || h.Store == nil {
		return sb, false, api.ErrCapacity("desktop sessions are unavailable on this control-plane host")
	}
	a, prob := h.desktopAdmission(ctx, acct, resolution)
	if prob != nil {
		return sb, false, prob
	}
	// Typed credentials (ADR-20261124075005 amendment 27 §2) a model asked
	// for: secret group values only, each site under an account allow rule.
	if prob := h.credentials(ctx, acct, creds, credentialCaller{By: "account:" + acct.ID, ModelChosen: true}, &a); prob != nil {
		return sb, false, prob
	}
	sb, existing, err := store.CreateDesktopSession(ctx, a, first, call)
	if err != nil {
		return sb, false, h.problem(acct, "sandbox.desktop.create", err)
	}
	if !existing {
		h.audit(ctx, "sandbox.created", sb)
	}
	return sb, existing, nil
}

// desktopAdmission checks a tool's desktop session at resolution against
// the plan and builds its admission: a desktop in web mode that closes
// when idle and exposes no port.
func (h *Handler) desktopAdmission(ctx context.Context, acct state.Account, resolution string) (agentstore.SandboxAdmission, *api.Problem) {
	idx := acct.Plan.PlanIndex()
	idle, lifetime := api.SandboxBrowserIdleCloseSec[idx], api.SandboxMaxLifetimeSec[idx]
	if idle == 0 || lifetime == 0 {
		return agentstore.SandboxAdmission{}, api.ErrAgentLimit(acct.Plan, "SandboxBrowserIdleCloseSec", 0, 1)
	}
	body := createBody{CreateSandboxRequest: api.CreateSandboxRequest{Preset: api.SandboxPresetDesktop, Resolution: resolution,
		Network: &api.SandboxNetwork{Mode: api.SandboxNetworkWeb}, IdleTimeoutS: idle, LifetimeS: lifetime}}
	if prob := h.desktop(&body); prob != nil {
		return agentstore.SandboxAdmission{}, prob
	}
	a, prob := h.admission(ctx, acct, body)
	if prob != nil {
		return agentstore.SandboxAdmission{}, prob
	}
	a.Ports = nil
	return a, nil
}

// AdmitRunDesktopSession admits a gregale_desktop session for an agent
// run's open through the capability gateway (ADR-20261027090016 amendment
// 4): the same desktop under the same switches, plan limits and
// concurrency, linked to the run and its call, within the run's
// AgentRunToolSessionsMax. It takes no credentials: a run is handed no
// account secret to type. Its first action, first, screenshots the desktop
// once it is ready.
func (h *Handler) AdmitRunDesktopSession(ctx context.Context, acct state.Account, resolution string, first agentstore.SandboxActionArgs,
	call agentstore.RunToolCall) (sb agentstore.Sandbox, existing bool, prob *api.Problem) {
	store, ok := h.Store.(RunSessionStore)
	if !ok || h.Store == nil {
		return sb, false, api.ErrCapacity("desktop sessions are unavailable on this control-plane host")
	}
	a, prob := h.desktopAdmission(ctx, acct, resolution)
	if prob != nil {
		return sb, false, prob
	}
	if prob := h.credentials(ctx, acct, nil, credentialCaller{}, &a); prob != nil {
		return sb, false, prob
	}
	limit := api.AgentRunToolSessionsMax[acct.Plan.PlanIndex()]
	sb, existing, err := store.CreateRunActionSession(ctx, a, "desktop_screenshot", first, call, limit)
	if err != nil {
		return sb, false, h.runSessionOpenProblem(acct, limit, "sandbox.desktop.create", err)
	}
	if !existing {
		h.audit(ctx, "sandbox.created", sb)
	}
	return sb, existing, nil
}

// validDesktop admits a desktop on a plan that has them, with its screen
// and at least SandboxDesktopRAMMBMin, and exposes its two noVNC views
// privately when previews are on (ADR-20261124075005 §1, §5). It runs after
// validPreset and validPorts. A session that is not a desktop takes no
// resolution.
func validDesktop(acct state.Account, shape api.SandboxEphemeralShape, a *agentstore.SandboxAdmission, in api.CreateSandboxRequest, desktop bool, previews bool) *api.Problem {
	if !desktop {
		if in.Resolution != "" {
			return api.ErrValidation("resolution goes with preset desktop")
		}
		return nil
	}
	idx := acct.Plan.PlanIndex()
	if !api.SandboxDesktopEnabled[idx] {
		return api.ErrAgentLimit(acct.Plan, "SandboxDesktopEnabled", 0, 1)
	}
	resolution := in.Resolution
	if resolution == "" {
		resolution = api.SandboxDesktopDefaultResolution
	}
	if _, _, ok := parseResolution(resolution); !ok {
		return api.ErrValidation(fmt.Sprintf("resolution must be WIDTHxHEIGHT from %dx%d to %dx%d; got %q",
			api.SandboxDesktopWidthMin, api.SandboxDesktopHeightMin, api.SandboxDesktopWidthMax, api.SandboxDesktopHeightMax, in.Resolution))
	}
	if in.RAMMB == 0 {
		a.RAMMB = max(a.RAMMB, api.SandboxDesktopDefaultRAMMB)
		if limit, max := ramLimit(acct.Plan, shape, a.Kind); a.RAMMB > max {
			return api.ErrAgentLimit(acct.Plan, limit, max, a.RAMMB)
		}
	}
	if a.RAMMB < api.SandboxDesktopRAMMBMin {
		return api.ErrValidation(fmt.Sprintf("a desktop needs ram_mb of at least %d; got %d", api.SandboxDesktopRAMMBMin, a.RAMMB))
	}
	a.DesktopResolution = resolution
	if !previews {
		return nil
	}
	for _, p := range a.Ports {
		if api.IsSandboxDesktopControlPort(p.Port) && p.Visibility == api.SandboxPortPublic {
			return privateControlPortProblem()
		}
	}
	views := []int{api.SandboxDesktopViewPort, api.SandboxDesktopViewOnlyPort}
	for _, port := range views {
		if !hasPort(a.Ports, port) {
			a.Ports = append(a.Ports, agentstore.SandboxPort{Port: port, Visibility: api.SandboxPortPrivate})
		}
	}
	if max := api.SandboxExposedPortsMax[idx]; len(a.Ports) > max {
		return api.ErrAgentLimit(acct.Plan, "SandboxExposedPortsMax", max, len(a.Ports))
	}
	return nil
}

// parseResolution reads WIDTHxHEIGHT within the desktop's bounds.
func parseResolution(s string) (width, height int, ok bool) {
	w, h, found := strings.Cut(s, "x")
	if !found {
		return 0, 0, false
	}
	width, errW := strconv.Atoi(w)
	height, errH := strconv.Atoi(h)
	switch {
	case errW != nil || errH != nil || strconv.Itoa(width) != w || strconv.Itoa(height) != h:
		return 0, 0, false
	case width < api.SandboxDesktopWidthMin || width > api.SandboxDesktopWidthMax:
		return 0, 0, false
	case height < api.SandboxDesktopHeightMin || height > api.SandboxDesktopHeightMax:
		return 0, 0, false
	}
	return width, height, true
}

// ramLimit names the RAM cap that applies to a session of kind and its
// value on plan: an ephemeral session's is the operator's ephemeral shape
// (AgentRunRAMMBMax unless overridden), as validPreset checks.
func ramLimit(plan api.Plan, shape api.SandboxEphemeralShape, kind string) (string, int) {
	if kind == api.SandboxKindPersistent {
		return "SandboxPersistentRAMMBMax", api.SandboxPersistentRAMMBMax[plan.PlanIndex()]
	}
	return shape.RAMLimitName(), shape.RAMMBMax
}

func hasPort(ports []agentstore.SandboxPort, port int) bool {
	for _, p := range ports {
		if p.Port == port {
			return true
		}
	}
	return false
}
