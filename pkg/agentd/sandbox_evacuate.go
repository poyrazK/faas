package agentd

// adr: 20261122132055 §7 — evacuation: schedd (a draining node) or vmmd (a
// stop) asks agentd to move a session off its node. A persistent session
// pauses and asks for its resume at once, which waits for the upload on a
// draining node and for the restart on a stopping vmmd; another session
// ends with node_evacuated. A live move (adr: 20270101161500) has another
// node ready to resume the session as soon as it pauses, so there every kind
// pauses and none ends.

import (
	"context"
	"time"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// ephemeral reports a session that ends rather than pauses, unless it moves.
func (ss *session) ephemeral() bool { return ss.claim.Kind != agentstore.SandboxPersistent }

// evacuate moves the session off its node (ADR-20261122132055 §7): a
// persistent one, or any with a live move ready, pauses at the next tick and
// resumes after; another ends.
func (s *Sandboxes) evacuate(ss *session, e *scheddpb.SandboxRunEvacuate, send func(*scheddpb.SandboxRunRequest) error) {
	reason := e.GetReason()
	if reason == "" {
		reason = "evacuate"
	}
	ss.mu.Lock()
	gone := ss.pausing || ss.paused
	ss.mu.Unlock()
	if ss.ephemeral() && !e.GetLiveMove() {
		if gone {
			return // Its capture is being taken or moved already.
		}
		if ss.decide(agentstore.SandboxFailed, sandboxOutcomeEvacuated, "the session's node stopped serving sessions ("+reason+")") {
			_ = send(&scheddpb.SandboxRunRequest{Frame: &scheddpb.SandboxRunRequest_Close{Close: &scheddpb.SandboxRunClose{}}})
		}
		return
	}
	ss.mu.Lock()
	first := ss.evacuate == ""
	ss.evacuate = reason
	ss.liveMove = ss.liveMove || e.GetLiveMove()
	// An evacuation is not refused for being early.
	ss.pauseRetryAt = time.Time{}
	ss.mu.Unlock()
	if first {
		s.log.Info("agentd: evacuating sandbox", "sandbox_id", ss.claim.ID, "reason", reason, "live_move", e.GetLiveMove())
	}
}

// moveTick pauses an ephemeral session that moves to another node, and gives
// up a pause vmmd does not answer. It reports whether the session is pausing:
// until then its lifetime and idle timeout hold as ever.
func (s *Sandboxes) moveTick(ctx context.Context, ss *session, now time.Time, pausing bool, send func(*scheddpb.SandboxRunRequest) error) bool {
	ss.mu.Lock()
	moving := ss.evacuate != ""
	due := moving && ss.ready && ss.end == nil && !ss.forking && !now.Before(ss.pauseRetryAt) && ss.lateCaptureID == "" && now.Before(ss.lease.ExpiresAt)
	stuck := ss.pausing && now.Sub(ss.pauseAsked) > s.pauseTimeout(ss)
	ss.mu.Unlock()
	switch {
	case !moving:
		return false
	case pausing && stuck:
		s.pauseTimedOut(ctx, ss)
		return true
	case pausing:
		return true
	case due:
		s.pause(ctx, ss, "move", send)
		return true
	}
	return false
}
