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
	idx := acct.Plan.PlanIndex()
	idle, lifetime := api.SandboxExecIdleCloseSec[idx], api.SandboxMaxLifetimeSec[idx]
	for _, l := range []struct {
		name  string
		value int
	}{{"SandboxMaxLifetimeSec", lifetime}, {"SandboxExecIdleCloseSec", idle}, {"SandboxExecActionTimeoutSec", api.SandboxExecActionTimeoutSec[idx]}} {
		if l.value == 0 {
			// The plan's own zero is the limit that refuses it.
			return sb, false, api.ErrAgentLimit(acct.Plan, l.name, 0, 1)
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
		return sb, false, api.ErrValidation("name one of preset, image or template")
	case open.Preset == api.SandboxPresetDesktop:
		return sb, false, api.ErrValidation("the desktop preset is gregale_desktop's; open it there")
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
	a, prob := h.admission(ctx, acct, createBody{CreateSandboxRequest: req})
	if prob != nil {
		return sb, false, prob
	}
	if finder, ok := h.Store.(ExecSessionFinder); ok && len(open.Credentials) > 0 {
		// A retry: its first try sealed the credentials already.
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
	// The session is driven by its actions, not over a preview.
	a.Ports = nil
	a.WorkspaceFork = open.WorkspaceFork
	sb, existing, err := store.CreateExecSession(ctx, a, call)
	if err != nil {
		return sb, false, h.problem(acct, "sandbox.exec.create", err)
	}
	if !existing {
		h.audit(ctx, "sandbox.created", sb)
	}
	return sb, existing, nil
}
