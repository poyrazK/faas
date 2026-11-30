package sandboxes

// Implicit resume (ADR-20261122132055 §1): a data-plane call to a paused
// persistent session resumes it. The gateway holds no database credentials
// and mints nothing, so it asks apid, which writes the resume request as
// POST /resume does and, once the session runs again, signs a fresh token
// naming its new node and instance.

import (
	"context"
	"errors"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

var (
	// ErrCallGone: the session ended, is closing, or is not the account's.
	ErrCallGone = errors.New("sandboxes: the session no longer takes calls")
	// ErrResumeOff: persistent sessions are off on this platform.
	ErrResumeOff = errors.New("sandboxes: persistent sessions are off")
	// ErrResumePlan: the account's plan has no persistent sessions (a
	// downgrade); the session stays paused until an upgrade.
	ErrResumePlan = errors.New("sandboxes: the account's plan has no persistent sessions")
)

// CallState is where a session stands for a data-plane call. Token and the
// placement are set once it runs on a VM.
type CallState struct {
	State          string
	Token          string
	TokenExpiresAt time.Time
	NodeID         string
	InstanceID     string
}

// ResumeForCall asks a paused (or pausing) session to resume for a
// data-plane call, and answers a fresh token once the session runs. A
// session still resuming or starting answers its state without one.
func (h *Handler) ResumeForCall(ctx context.Context, acct state.Account, sandboxID string) (CallState, error) {
	return h.resumeFor(ctx, acct, sandboxID, true)
}

// ResumeForPlacement resumes as ResumeForCall does but answers the
// session's placement alone, signing no token: what a private preview or a
// file link needs.
func (h *Handler) ResumeForPlacement(ctx context.Context, acct state.Account, sandboxID string) (CallState, error) {
	return h.resumeFor(ctx, acct, sandboxID, false)
}

func (h *Handler) resumeFor(ctx context.Context, acct state.Account, sandboxID string, sign bool) (CallState, error) {
	if h.Store == nil || h.Tokens == nil {
		return CallState{}, errors.New("sandboxes: sandbox sessions are not configured")
	}
	sb, err := h.Store.Sandbox(ctx, acct.ID, sandboxID)
	if errors.Is(err, agentstore.ErrNotFound) {
		return CallState{}, ErrCallGone
	}
	if err != nil {
		return CallState{}, err
	}
	if agentstore.SandboxTerminal(sb.State) || sb.CloseRequestedAt != nil {
		return CallState{}, ErrCallGone
	}
	switch sb.State {
	case agentstore.SandboxPaused, agentstore.SandboxPausing:
		if !h.Persistent {
			return CallState{}, ErrResumeOff
		}
		resumed, err := h.Store.ResumeSandbox(ctx, acct.ID, sandboxID)
		if errors.Is(err, agentstore.ErrSandboxNotPausable) {
			// Another call's resume, or agentd, moved the session on
			// since it was read: answer where it stands now.
			return h.callStateAfterRace(ctx, acct, sandboxID, sign)
		}
		if errors.Is(err, agentstore.ErrNotFound) {
			return CallState{}, ErrCallGone
		}
		if errors.Is(err, agentstore.ErrSandboxPlanNoPersistent) {
			return CallState{}, ErrResumePlan
		}
		if err != nil {
			return CallState{}, err
		}
		if sb.ResumeRequestedAt == nil && h.Audit != nil {
			h.Audit(ctx, "sandbox.resume_requested", sb.AccountID, map[string]any{"sandbox_id": sb.ID, "tenant_id": sb.TenantID,
				"preset": sb.Preset, "implicit": true})
		}
		return CallState{State: resumed.State}, nil
	}
	return h.runningCallState(acct, sb, sign)
}

// callStateAfterRace reads a session whose resume found it no longer
// paused. Only an ended, closing or vanished one takes no calls; one
// resuming or running again answers its state, so the gateway keeps waiting
// instead of telling its caller the session is gone.
func (h *Handler) callStateAfterRace(ctx context.Context, acct state.Account, sandboxID string, sign bool) (CallState, error) {
	sb, err := h.Store.Sandbox(ctx, acct.ID, sandboxID)
	if errors.Is(err, agentstore.ErrNotFound) {
		return CallState{}, ErrCallGone
	}
	if err != nil {
		return CallState{}, err
	}
	if agentstore.SandboxTerminal(sb.State) || sb.CloseRequestedAt != nil {
		return CallState{}, ErrCallGone
	}
	return h.runningCallState(acct, sb, sign)
}

// runningCallState answers a session on a VM's placement and, when sign, a
// fresh token; its state alone otherwise.
func (h *Handler) runningCallState(acct state.Account, sb agentstore.Sandbox, sign bool) (CallState, error) {
	if (sb.State != agentstore.SandboxReady && sb.State != agentstore.SandboxFrozen) || sb.NodeID == "" || sb.InstanceID == "" {
		return CallState{State: sb.State}, nil
	}
	if !sign {
		return CallState{State: sb.State, NodeID: sb.NodeID, InstanceID: sb.InstanceID}, nil
	}
	v := h.view(acct, sb, true)
	if v.Token == "" || v.TokenExpiresAt == nil {
		return CallState{}, errors.New("sandboxes: sign a session token")
	}
	return CallState{State: sb.State, Token: v.Token, TokenExpiresAt: *v.TokenExpiresAt, NodeID: sb.NodeID, InstanceID: sb.InstanceID}, nil
}
