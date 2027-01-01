package sandboxes

// Implicit resume (ADR-20261122132055 §1): a data-plane call to a paused
// persistent session resumes it. The gateway holds no database credentials
// and mints nothing, so it asks apid, which writes the resume request as
// POST /resume does and, once the session runs again, signs a fresh token
// naming its new node and instance.

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"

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
//
// notAfter is the expiry of the token the call presented: the fresh token
// expires no later, so implicit resume moves a token to the session's new
// VM but never extends it. A caller whose token runs out reads the session
// again with its API key; a leaked token is not renewed forever.
func (h *Handler) ResumeForCall(ctx context.Context, acct state.Account, sandboxID string, notAfter time.Time) (CallState, error) {
	if notAfter.IsZero() {
		return CallState{}, errors.New("sandboxes: a call's token expiry is required")
	}
	return h.resumeFor(ctx, acct, sandboxID, notAfter)
}

// ResumeForPlacement resumes as ResumeForCall does but answers the
// session's placement alone, signing no token: what a private preview or a
// file link needs.
func (h *Handler) ResumeForPlacement(ctx context.Context, acct state.Account, sandboxID string) (CallState, error) {
	return h.resumeFor(ctx, acct, sandboxID, time.Time{})
}

// resumeFor resumes for a call; a non-zero notAfter signs a token that
// expires by then, a zero one answers the placement alone.
func (h *Handler) resumeFor(ctx context.Context, acct state.Account, sandboxID string, notAfter time.Time) (CallState, error) {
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
		if sb.Kind != api.SandboxKindPersistent {
			// It moves to another node and resumes there without being asked
			// (ADR-20270101161500).
			return CallState{State: sb.State}, nil
		}
		if !h.Persistent {
			return CallState{}, ErrResumeOff
		}
		// A plan without persistent sessions is refused on every ask, ahead
		// of the throttle, so each waiting call learns why at once.
		if !acct.Plan.Valid() || api.SandboxPersistentMax[acct.Plan.PlanIndex()] == 0 {
			return CallState{}, ErrResumePlan
		}
		// The gateway asks every 500 ms while a call waits. A request
		// already pending is left to agentd, and a session asked for within
		// implicitResumeEvery and still paused from before that ask had its
		// resume refused: neither is asked again, so a refusal is not
		// retried in a loop nor audited per poll. One that resumed and
		// paused again since is asked at once. Only a request written counts
		// as asked, so a failed write is tried again on the next poll.
		if sb.ResumeRequestedAt != nil || h.implicitResumes.refused(sb.ID, sb.PausedAt, h.now()) {
			return CallState{State: sb.State}, nil
		}
		if h.atSpendCap(ctx, acct) {
			// ADR-20261214155209 amendment 4: an account at its spend cap
			// resumes nothing, so the session stays paused and is not asked
			// again within implicitResumeEvery. An explicit resume answers
			// the 402 that says why.
			h.implicitResumes.record(sb.ID, h.now())
			return CallState{State: sb.State}, nil
		}
		resumed, err := h.Store.ResumeSandbox(ctx, acct.ID, sandboxID)
		if errors.Is(err, agentstore.ErrSandboxNotPausable) {
			// Another call's resume, or agentd, moved the session on
			// since it was read: answer where it stands now.
			return h.callStateAfterRace(ctx, acct, sandboxID, notAfter)
		}
		if errors.Is(err, agentstore.ErrNotFound) {
			return CallState{}, ErrCallGone
		}
		if errors.Is(err, agentstore.ErrSandboxPlanNoPersistent) {
			return CallState{}, ErrResumePlan
		}
		if errors.Is(err, agentstore.ErrSandboxVolumeVersionBehind) {
			// A named volume's newer copy went with a lost node: only the
			// owner accepts the older one (ADR-20261209094558 amendment 1),
			// so the session stays paused with the refusal as its outcome and
			// is not asked again within implicitResumeEvery.
			h.implicitResumes.record(sb.ID, h.now())
			return CallState{State: sb.State}, nil
		}
		if err != nil {
			return CallState{}, err
		}
		if resumed.State != agentstore.SandboxPaused && resumed.State != agentstore.SandboxPausing {
			// The session moved on between the read and the write (another
			// call resumed it): no request was written, so nothing is
			// audited or throttled, and it answers where it stands.
			if agentstore.SandboxTerminal(resumed.State) || resumed.CloseRequestedAt != nil {
				return CallState{}, ErrCallGone
			}
			return h.runningCallState(acct, resumed, notAfter)
		}
		askedAt := h.now()
		if resumed.ResumeRequestedAt != nil {
			// The database's clock, which also stamps paused_at.
			askedAt = *resumed.ResumeRequestedAt
		}
		h.implicitResumes.record(sb.ID, askedAt)
		if sb.ResumeRequestedAt == nil && h.Audit != nil {
			h.Audit(ctx, "sandbox.resume_requested", sb.AccountID, map[string]any{"sandbox_id": sb.ID, "tenant_id": sb.TenantID,
				"preset": sb.Preset, "implicit": true})
		}
		return CallState{State: resumed.State}, nil
	}
	return h.runningCallState(acct, sb, notAfter)
}

// callStateAfterRace reads a session whose resume found it no longer
// paused. Only an ended, closing or vanished one takes no calls; one
// resuming or running again answers its state, so the gateway keeps waiting
// instead of telling its caller the session is gone.
func (h *Handler) callStateAfterRace(ctx context.Context, acct state.Account, sandboxID string, notAfter time.Time) (CallState, error) {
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
	return h.runningCallState(acct, sb, notAfter)
}

// runningCallState answers a session on a VM's placement and, for a
// non-zero notAfter, a fresh token expiring by then; its state alone
// otherwise.
func (h *Handler) runningCallState(acct state.Account, sb agentstore.Sandbox, notAfter time.Time) (CallState, error) {
	if (sb.State != agentstore.SandboxReady && sb.State != agentstore.SandboxFrozen) || sb.NodeID == "" || sb.InstanceID == "" {
		return CallState{State: sb.State}, nil
	}
	if notAfter.IsZero() {
		return CallState{State: sb.State, NodeID: sb.NodeID, InstanceID: sb.InstanceID}, nil
	}
	v := h.viewUntil(acct, sb, true, notAfter)
	if v.Token == "" || v.TokenExpiresAt == nil {
		return CallState{}, errors.New("sandboxes: sign a session token")
	}
	return CallState{State: sb.State, Token: v.Token, TokenExpiresAt: *v.TokenExpiresAt, NodeID: sb.NodeID, InstanceID: sb.InstanceID}, nil
}

// implicitResumeEvery is how often implicit resume may request one
// session's resume: once per gateway wait (SandboxResumeWaitSec).
var implicitResumeEvery = time.Duration(api.SandboxResumeWaitSec) * time.Second

// resumeThrottle remembers when implicit resume last requested each
// session's resume. It is per apid process; a second apid may ask once more.
type resumeThrottle struct {
	mu    sync.Mutex
	asked map[string]time.Time
}

// throttlePruneAt bounds the map; past it, entries older than the window go.
const throttlePruneAt = 4096

// refused reports whether id's resume was requested within the window and
// the session has stayed paused since before that request (pausedAt is
// when it last paused): its resume was refused. A session that paused again
// after the request resumed in between, and may be asked again.
func (t *resumeThrottle) refused(id string, pausedAt *time.Time, now time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	at, ok := t.asked[id]
	if !ok || now.Sub(at) >= implicitResumeEvery {
		return false
	}
	return pausedAt != nil && !pausedAt.After(at)
}

// record notes a resume request written for id at now.
func (t *resumeThrottle) record(id string, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.asked == nil {
		t.asked = map[string]time.Time{}
	}
	if len(t.asked) >= throttlePruneAt {
		for k, at := range t.asked {
			if now.Sub(at) >= implicitResumeEvery {
				delete(t.asked, k)
			}
		}
	}
	t.asked[id] = now
}

// atSpendCap reports whether the account's month reached its spend cap, as
// SpendCapReached answers it.
func (h *Handler) atSpendCap(ctx context.Context, acct state.Account) bool {
	return h.SpendCapReached != nil && h.SpendCapReached(ctx, acct) != nil
}
