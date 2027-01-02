package vmmdgrpc

// Live network updates (ADR-20261210094342 §3–§4): agentd sends a running
// session's new domain policy and credentials as a network frame; vmmd
// applies it and answers network_applied, with an error when it could not,
// after which agentd ends the session.

import (
	"context"
	"time"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
)

// sandboxNetworkUpdater applies a live network update; *fcvm.Manager
// implements it.
type sandboxNetworkUpdater interface {
	UpdateSandboxNetwork(ctx context.Context, instance string, u fcvm.SandboxNetworkUpdate) error
}

// sandboxNetworkTimeout bounds one update on vmmd's side, inside agentd's
// SandboxNetworkApplyTimeoutSec.
var sandboxNetworkTimeout = time.Duration(api.SandboxNetworkApplyTimeoutSec-5) * time.Second

// networkUpdates reports whether this vmmd applies network frames.
func (s *Server) networkUpdates() bool {
	_, ok := s.vmm.(sandboxNetworkUpdater)
	return ok
}

// sandboxCredentialUpdater reports whether a live update can give a
// running session brokered credentials; *fcvm.Manager implements it.
type sandboxCredentialUpdater interface {
	SandboxCredentialUpdates(instance string) bool
}

// sandboxIPv6Reporter reports whether a running session has IPv6 egress;
// *fcvm.Manager implements it.
type sandboxIPv6Reporter interface {
	SandboxIPv6(instance string) bool
}

// sandboxIPv6 reports whether the session on instance has IPv6 egress
// (ADR-20261213134629 §7), for its booted frame.
func (s *Server) sandboxIPv6(instance string) bool {
	r, ok := s.vmm.(sandboxIPv6Reporter)
	return ok && r.SandboxIPv6(instance)
}

// credentialUpdates reports whether a network frame can give the session on
// instance brokered credentials.
func (s *Server) credentialUpdates(instance string) bool {
	c, ok := s.vmm.(sandboxCredentialUpdater)
	return ok && s.networkUpdates() && c.SandboxCredentialUpdates(instance)
}

// credentialBroker is whether the VM holds brokered credentials: as its
// start had them, until a network update changed them.
func (a *sandboxActivity) credentialBroker(atStart bool) bool {
	if a.networkUpdated.Load() {
		return a.brokerLive.Load()
	}
	return atStart
}

// validSandboxNetwork checks a network frame's rules as a start frame's are
// checked (sandboxEgressPolicy); the mode is fcvm's to check.
func validSandboxNetwork(n *vmmdpb.RunSandboxNetwork) string {
	allow, deny := n.GetEgressAllow(), n.GetEgressDeny()
	if why := fcvm.ValidSandboxEgressRules(allow, deny); why != "" {
		return why
	}
	if (len(n.GetCredentialsSealed()) > 0) != (n.GetCredentialsSet() != "") {
		return "sealed credentials need their credential set"
	}
	return ""
}

func networkApplied(revision int64, problem string) *vmmdpb.RunSandboxEvent {
	return &vmmdpb.RunSandboxEvent{Frame: &vmmdpb.RunSandboxEvent_NetworkApplied{NetworkApplied: &vmmdpb.RunSandboxNetworkApplied{
		Revision: revision, Error: problem}}}
}

// runSandboxNetwork applies one network frame and puts its answer on the
// session's stream. It is a call: a frozen VM is thawed first, since new
// credentials reach the guest, and the VM does not freeze or pause under it.
func (s *Server) runSandboxNetwork(ctx context.Context, instance string, act *sandboxActivity, n *vmmdpb.RunSandboxNetwork) {
	ev := s.sandboxNetworkEnd(ctx, instance, act, n)
	select {
	case act.outbox <- ev:
	case <-act.done:
	case <-ctx.Done():
	}
}

func (s *Server) sandboxNetworkEnd(ctx context.Context, instance string, act *sandboxActivity, n *vmmdpb.RunSandboxNetwork) *vmmdpb.RunSandboxEvent {
	rev := n.GetRevision()
	updater, ok := s.vmm.(sandboxNetworkUpdater)
	if !ok {
		return networkApplied(rev, "this node cannot update a running session's network")
	}
	if problem := validSandboxNetwork(n); problem != "" {
		return networkApplied(rev, problem)
	}
	if !act.tryBegin() {
		// The capture takes the VM; the row's policy applies at resume.
		return networkApplied(rev, api.SandboxNetworkUpdatePausing)
	}
	defer func() { act.end(time.Now()) }()
	s.beginActivity(instance)
	defer s.endActivity(instance)
	callCtx, cancel := context.WithTimeout(ctx, sandboxNetworkTimeout)
	defer cancel()
	if err := s.thawSandbox(callCtx, instance, act); err != nil {
		return networkApplied(rev, "the session could not be thawed: "+err.Error())
	}
	if err := s.prepareGuest(callCtx, instance); err != nil {
		return networkApplied(rev, "the session is resuming: "+err.Error())
	}
	// The update outlives its stream: one cut short would leave the VM
	// between two policies, and a reattached stream resends the revision,
	// which fcvm then answers from the finished run.
	updateCtx, cancelUpdate := context.WithTimeout(context.WithoutCancel(ctx), sandboxNetworkTimeout)
	defer cancelUpdate()
	err := updater.UpdateSandboxNetwork(updateCtx, instance, fcvm.SandboxNetworkUpdate{Revision: rev,
		EgressAllow: n.GetEgressAllow(), EgressDeny: n.GetEgressDeny(),
		CredentialsSealed: n.GetCredentialsSealed(), CredentialsSet: n.GetCredentialsSet(),
		CountUpload: n.GetUploadReport(), UploadLimitBytes: n.GetUploadLimitBytes()})
	if err != nil {
		if s.log != nil {
			s.log.Warn("vmmd: sandbox network update failed", "instance", instance, "revision", rev, "err", err)
		}
		return networkApplied(rev, err.Error())
	}
	act.brokerLive.Store(len(n.GetCredentialsSealed()) > 0)
	act.networkUpdated.Store(true)
	if n.GetUploadReport() {
		act.upload.wanted.Store(true)
	}
	act.upload.again.Store(true)
	return networkApplied(rev, "")
}
