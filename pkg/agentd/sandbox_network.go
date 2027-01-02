package agentd

// Live network updates (ADR-20261210094342 §3–§4): apid bumps a session's
// network_revision; agentd, which holds the session, sends its VM the new
// policy on the session's stream, one revision at a time, records the
// revision the VM runs, and ends the session when the VM cannot apply one
// (fails closed: a session never runs on wider access than its row says).

import (
	"context"
	"time"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// sandboxOutcomeNetworkUpdate: the session's VM could not apply a change to
// its network policy, so the session ended rather than run on the old one.
const sandboxOutcomeNetworkUpdate = "network_update_failed"

// SandboxNetworkStore is the network surface agentd reads and writes;
// *agentstore.Store implements it. A store without it never sends updates.
type SandboxNetworkStore interface {
	SandboxNetworkPolicy(ctx context.Context, id, token string) (agentstore.SandboxNetworkPolicy, error)
	MarkSandboxNetworkApplied(ctx context.Context, id, token string, revision int64) error
	SetSandboxNetworkLive(ctx context.Context, id, token string, boot agentstore.SandboxNetworkBoot) error
	// MarkSandboxReadyWithNetwork moves a started session to ready and
	// records both in one write.
	MarkSandboxReadyWithNetwork(ctx context.Context, id, token, nodeID, instanceID string, boot agentstore.SandboxNetworkBoot, revision int64) error
}

// sessionNetwork is a held session's network revisions: the one its VM
// runs, the one in flight and when it was sent, and whether the VM's node
// applies updates at all.
type sessionNetwork struct {
	applied int64
	sending int64
	sentAt  time.Time
	live    bool
	// upload: the VM's node limits what it sends to the internet.
	upload bool
}

func (s *Sandboxes) networkStore() SandboxNetworkStore {
	st, _ := s.store.(SandboxNetworkStore)
	return st
}

// networkHeld notes in memory what a booted, resumed or reattached VM runs,
// and returns its revision: a new VM booted from the row as it was claimed, a
// reattached one what it last applied. A later revision is sent on the next
// tick.
func (ss *session) networkHeld(live, upload bool) int64 {
	applied := ss.claim.NetworkRevision
	if ss.claim.Reattach != nil {
		applied = ss.claim.NetworkAppliedRevision
	}
	ss.mu.Lock()
	ss.network = sessionNetwork{applied: applied, live: live, upload: upload}
	ss.mu.Unlock()
	return applied
}

// markReady moves a started session to ready with its VM's network flags, in
// one write: a start waits for it.
func (s *Sandboxes) markReady(ctx context.Context, ss *session, nodeID, instanceID string, boot agentstore.SandboxNetworkBoot) error {
	revision := ss.networkHeld(boot.Live, boot.UploadLimit)
	if st := s.networkStore(); st != nil {
		return st.MarkSandboxReadyWithNetwork(ctx, ss.claim.ID, ss.claim.LeaseToken, nodeID, instanceID, boot, revision)
	}
	return s.store.MarkSandboxReady(ctx, ss.claim.ID, ss.claim.LeaseToken, nodeID, instanceID)
}

// networkBooted records what a resumed or reattached VM runs; markReady does
// for a started one.
func (s *Sandboxes) networkBooted(ctx context.Context, ss *session, boot agentstore.SandboxNetworkBoot) {
	applied := ss.networkHeld(boot.Live, boot.UploadLimit)
	st := s.networkStore()
	if st == nil {
		return
	}
	if err := st.SetSandboxNetworkLive(ctx, ss.claim.ID, ss.claim.LeaseToken, boot); err != nil {
		s.log.Warn("agentd: record sandbox network live updates failed", "sandbox_id", ss.claim.ID, "err", err)
	}
	if ss.claim.Reattach == nil {
		if err := st.MarkSandboxNetworkApplied(ctx, ss.claim.ID, ss.claim.LeaseToken, applied); err != nil {
			s.log.Warn("agentd: record sandbox network revision failed", "sandbox_id", ss.claim.ID, "err", err)
		}
	}
}

// syncNetwork runs each session tick: it sends the VM a revision newer than
// the one it runs, once nothing else is in flight, and ends a session whose
// VM cannot take it or never answers.
func (s *Sandboxes) syncNetwork(ctx context.Context, ss *session, send func(*scheddpb.SandboxRunRequest) error, closeVM func()) {
	st := s.networkStore()
	if st == nil {
		return
	}
	now := s.now()
	ss.mu.Lock()
	want := ss.lease.NetworkRevision
	n := ss.network
	idle := ss.ready && ss.end == nil && !ss.pausing && !ss.paused
	ss.mu.Unlock()
	if !idle {
		return
	}
	if n.sending != 0 {
		if now.Sub(n.sentAt) > time.Duration(api.SandboxNetworkApplyTimeoutSec)*time.Second {
			s.failNetwork(ss, "the session's node did not apply its network change in time", send, closeVM)
		}
		return
	}
	if want <= n.applied {
		return
	}
	if !n.live {
		s.failNetwork(ss, "the session's node cannot apply a network change to a running session", send, closeVM)
		return
	}
	policy, err := st.SandboxNetworkPolicy(ctx, ss.claim.ID, ss.claim.LeaseToken)
	if err != nil {
		s.log.Warn("agentd: read sandbox network policy failed", "sandbox_id", ss.claim.ID, "err", err)
		return
	}
	if policy.Revision <= n.applied {
		return
	}
	if policy.UploadLimitMB > 0 && !n.upload {
		s.failNetwork(ss, "the session's node cannot limit what it sends to the internet", send, closeVM)
		return
	}
	ss.mu.Lock()
	ss.network.sending, ss.network.sentAt = policy.Revision, now
	ss.mu.Unlock()
	frame := &scheddpb.SandboxRunNetwork{Revision: policy.Revision, EgressAllow: policy.EgressAllow, EgressDeny: policy.EgressDeny,
		CredentialsSealed: policy.CredentialsSealed, CredentialsSet: policy.CredentialsSet,
		UploadReport: s.reportsUpload(ss.claim.Network, policy.UploadLimitMB), UploadLimitBytes: uploadLimitBytes(policy.UploadLimitMB)}
	if err := send(&scheddpb.SandboxRunRequest{Frame: &scheddpb.SandboxRunRequest_Network{Network: frame}}); err != nil {
		ss.mu.Lock()
		ss.network.sending = 0
		ss.mu.Unlock()
		return
	}
	s.log.Info("agentd: sandbox network update sent", "sandbox_id", ss.claim.ID, "revision", policy.Revision)
}

// networkApplied records vmmd's answer to a network frame.
func (s *Sandboxes) networkApplied(ctx context.Context, ss *session, a *scheddpb.SandboxRunNetworkApplied,
	send func(*scheddpb.SandboxRunRequest) error) {
	ss.mu.Lock()
	if a.GetRevision() != ss.network.sending {
		ss.mu.Unlock()
		return
	}
	ss.network.sending = 0
	ss.mu.Unlock()
	switch a.GetError() {
	case "":
	case api.SandboxNetworkUpdatePausing:
		// The capture took the VM first; the resume boots from the row.
		return
	default:
		s.failNetwork(ss, "the session's network change could not be applied: "+a.GetError(), send, nil)
		return
	}
	if st := s.networkStore(); st != nil {
		if err := st.MarkSandboxNetworkApplied(ctx, ss.claim.ID, ss.claim.LeaseToken, a.GetRevision()); err != nil {
			s.log.Warn("agentd: record sandbox network revision failed", "sandbox_id", ss.claim.ID, "err", err)
		}
	}
	ss.mu.Lock()
	if a.GetRevision() > ss.network.applied {
		ss.network.applied = a.GetRevision()
	}
	ss.mu.Unlock()
	s.log.Info("agentd: sandbox network update applied", "sandbox_id", ss.claim.ID, "revision", a.GetRevision())
}

// failNetwork ends the session: its VM may run a policy its row no longer
// allows.
func (s *Sandboxes) failNetwork(ss *session, message string, send func(*scheddpb.SandboxRunRequest) error, closeVM func()) {
	if !ss.decide(agentstore.SandboxFailed, sandboxOutcomeNetworkUpdate, message) {
		return
	}
	s.log.Warn("agentd: sandbox network update failed; closing the session", "sandbox_id", ss.claim.ID, "reason", message)
	if closeVM != nil {
		closeVM()
		return
	}
	_ = send(&scheddpb.SandboxRunRequest{Frame: &scheddpb.SandboxRunRequest_Close{Close: &scheddpb.SandboxRunClose{}}})
}
