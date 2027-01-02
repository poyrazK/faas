package sandboxes

import (
	"context"

	"github.com/onebox-faas/faas/pkg/agentpresets"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// ExecStore creates gregale_sandbox sessions; *agentstore.Store implements
// it.
type ExecStore interface {
	CreateExecSession(ctx context.Context, a agentstore.SandboxAdmission, call agentstore.SandboxTaskCall) (agentstore.Sandbox, bool, error)
}

// ExecSessionFinder finds the session a tool call already opened, so a
// retried open with credentials does not seal them again; *agentstore.Store
// implements it.
type ExecSessionFinder interface {
	ExecSessionForCall(ctx context.Context, accountID string, call agentstore.SandboxTaskCall) (agentstore.Sandbox, bool, error)
}

// AdmitExecSession admits a gregale_sandbox session for an agent thread's
// tool call (ADR-20261207200000 §1): an ephemeral session admitted like
// POST /v1/sandboxes, so the same switches, plan limits and concurrency
// apply, that closes after SandboxExecIdleCloseSec without an action and is
// driven by its actions rather than a preview. Its first action lists the
// workspace once the session is ready.
func (h *Handler) AdmitExecSession(ctx context.Context, acct state.Account, open agentstore.ExecOpen,
	call agentstore.SandboxTaskCall) (sb agentstore.Sandbox, existing bool, prob *api.Problem) {
	store, ok := h.Store.(ExecStore)
	if !ok || h.Store == nil {
		return sb, false, api.ErrCapacity("exec sessions are unavailable on this control-plane host")
	}
	a, image, prob := h.execAdmission(ctx, acct, open)
	if prob != nil {
		return sb, false, prob
	}
	if finder, ok := h.Store.(ExecSessionFinder); ok && (len(open.Credentials) > 0 || image != "") {
		// A retry: its first try sealed the credentials and cached the image
		// already.
		found, ok, err := finder.ExecSessionForCall(ctx, acct.ID, call)
		if err != nil {
			return sb, false, h.problem(acct, "sandbox.exec.find", err)
		}
		if ok {
			return found, true, nil
		}
	}
	if prob := h.credentials(ctx, acct, open.Credentials, credentialCaller{By: "account:" + acct.ID, ModelChosen: true}, &a); prob != nil {
		return sb, false, prob
	}
	if prob := h.execImage(ctx, acct, image, open.Image != "", &a); prob != nil {
		return sb, false, prob
	}
	sb, existing, err := store.CreateExecSession(ctx, a, call)
	if err != nil {
		return sb, false, h.problem(acct, "sandbox.exec.create", err)
	}
	if !existing {
		h.audit(ctx, "sandbox.created", sb)
	}
	return sb, existing, nil
}

// AdmitRunExecSession admits a gregale_sandbox session for an agent run's
// open through the capability gateway (ADR-20261027090016 amendment 4): the
// same session under the same switches, plan limits and concurrency, linked
// to the run and its call, within the run's AgentRunToolSessionsMax. It
// takes no credentials: a run does not attach the account's secrets to a
// session it drives.
func (h *Handler) AdmitRunExecSession(ctx context.Context, acct state.Account, open agentstore.ExecOpen,
	call agentstore.RunToolCall) (sb agentstore.Sandbox, existing bool, prob *api.Problem) {
	store, ok := h.Store.(RunSessionStore)
	if !ok || h.Store == nil {
		return sb, false, api.ErrCapacity("exec sessions are unavailable on this control-plane host")
	}
	if len(open.Credentials) > 0 {
		return sb, false, api.ErrValidation("an agent run's sandbox takes no credentials")
	}
	a, image, prob := h.execAdmission(ctx, acct, open)
	if prob != nil {
		return sb, false, prob
	}
	if prob := h.credentials(ctx, acct, nil, credentialCaller{}, &a); prob != nil {
		return sb, false, prob
	}
	limit := api.AgentRunToolSessionsMax[acct.Plan.PlanIndex()]
	if room, ok := h.Store.(RunSessionRoom); ok && image != "" {
		// Before the image: caching one may evict another.
		if err := room.RunToolSessionRoom(ctx, acct.ID, call, limit); err != nil {
			return sb, false, h.runSessionOpenProblem(acct, limit, "sandbox.exec.room", err)
		}
	}
	if prob := h.execImage(ctx, acct, image, open.Image != "", &a); prob != nil {
		return sb, false, prob
	}
	sb, existing, err := store.CreateRunActionSession(ctx, a, api.SandboxExecActionFileList,
		agentstore.SandboxActionArgs{Exec: &api.SandboxExecAction{}}, call, limit)
	if err != nil {
		return sb, false, h.runSessionOpenProblem(acct, limit, "sandbox.exec.create", err)
	}
	if !existing {
		h.audit(ctx, "sandbox.created", sb)
	}
	return sb, existing, nil
}

// execAdmission checks an exec session's open against the plan and builds
// its admission: an ephemeral session that closes after
// SandboxExecIdleCloseSec without an action and exposes no port. image is
// the one the session boots, for execImage after the caller's own checks.
func (h *Handler) execAdmission(ctx context.Context, acct state.Account, open agentstore.ExecOpen) (a agentstore.SandboxAdmission, image string, prob *api.Problem) {
	idx := acct.Plan.PlanIndex()
	idle, lifetime := api.SandboxExecIdleCloseSec[idx], api.SandboxMaxLifetimeSec[idx]
	for _, l := range []struct {
		name  string
		value int
	}{{"SandboxMaxLifetimeSec", lifetime}, {"SandboxExecIdleCloseSec", idle}, {"SandboxExecActionTimeoutSec", api.SandboxExecActionTimeoutSec[idx]}} {
		if l.value == 0 {
			// The plan's own zero is the limit that refuses it.
			return a, "", api.ErrAgentLimit(acct.Plan, l.name, 0, 1)
		}
	}
	if open.LifetimeS != 0 {
		// admission checks it against the plan.
		lifetime = open.LifetimeS
	}
	set := 0
	for _, v := range []string{open.Preset, open.Image, open.Template} {
		if v != "" {
			set++
		}
	}
	switch {
	case set > 1:
		return a, "", api.ErrValidation("name one of preset, image or template")
	case open.Preset == api.SandboxPresetDesktop:
		return a, "", api.ErrValidation("the desktop preset is gregale_desktop's; open it there")
	case set == 0:
		open.Preset = agentpresets.Names()[0]
	}
	req := api.CreateSandboxRequest{Preset: open.Preset, Image: open.Image, Template: open.Template, RAMMB: open.RAMMB,
		IdleTimeoutS: idle, LifetimeS: lifetime, SnapshotID: open.CheckpointID}
	if open.Network == "" && len(open.Credentials) > 0 {
		// The gateway brokers only traffic it sees (ADR-20261208174206 §6).
		open.Network = api.SandboxNetworkWeb
	}
	if open.Network != "" {
		req.Network = &api.SandboxNetwork{Mode: open.Network}
	}
	body := createBody{CreateSandboxRequest: req}
	// The same switches and account flags as POST /v1/sandboxes for ubuntu
	// (ADR-20261128180407 amendment 8) and code-interpreter. A tool call has
	// no request, so a flag rule on the organization does not match here.
	if prob := h.platformImage(nil, acct, &body); prob != nil {
		return a, "", prob
	}
	a, prob = h.admission(ctx, acct, body)
	if prob == nil && body.Template != "" {
		prob = h.template(ctx, acct, body.Template, &a)
	}
	if prob != nil {
		return a, "", prob
	}
	// The session is driven by its actions, not over a preview.
	a.Ports = nil
	a.WorkspaceFork = open.WorkspaceFork
	return a, body.Image, nil
}

// RunSessionRoom reports whether an agent run may open another session;
// *agentstore.Store implements it.
type RunSessionRoom interface {
	RunToolSessionRoom(ctx context.Context, accountID string, call agentstore.RunToolCall, maxSessions int) error
}

var _ RunSessionRoom = (*agentstore.Store)(nil)

// execImage caches the image the session boots, if it names one. It comes
// last, as in createAdmission: caching one may evict another. An image the
// agent chose is a public one: the account's private images are in the same
// cache, and the agent has no credential for them.
func (h *Handler) execImage(ctx context.Context, acct state.Account, image string, chosen bool, a *agentstore.SandboxAdmission) *api.Problem {
	if image == "" {
		return nil
	}
	return h.image(ctx, acct, api.SandboxImageSource{Image: image, PublicOnly: chosen}, a)
}
