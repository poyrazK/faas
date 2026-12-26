// adr: 20261210094342 §3–§4 — agentd sends a running session's VM each
// newer network revision, one at a time, records what the VM runs, and ends
// the session when the VM cannot apply one.
package agentd

import (
	"context"
	"log/slog"
	"sync"
	"testing"
	"time"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type networkFakeStore struct {
	SandboxStore
	mu      sync.Mutex
	policy  agentstore.SandboxNetworkPolicy
	applied []int64
	live    []bool
	ipv6    []bool
	ready   []networkReadyWrite
}

type networkReadyWrite struct {
	node, instance string
	boot           agentstore.SandboxNetworkBoot
	revision       int64
}

func (f *networkFakeStore) MarkSandboxReadyWithNetwork(_ context.Context, _, _, nodeID, instanceID string, boot agentstore.SandboxNetworkBoot, revision int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ready = append(f.ready, networkReadyWrite{nodeID, instanceID, boot, revision})
	return nil
}

func (f *networkFakeStore) SandboxNetworkPolicy(context.Context, string, string) (agentstore.SandboxNetworkPolicy, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.policy, nil
}

func (f *networkFakeStore) MarkSandboxNetworkApplied(_ context.Context, _, _ string, rev int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.applied = append(f.applied, rev)
	return nil
}

func (f *networkFakeStore) SetSandboxNetworkLive(_ context.Context, _, _ string, boot agentstore.SandboxNetworkBoot) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.live = append(f.live, boot.Live)
	f.ipv6 = append(f.ipv6, boot.IPv6)
	return nil
}

type networkHarness struct {
	s      *Sandboxes
	store  *networkFakeStore
	ss     *session
	sent   []*scheddpb.SandboxRunRequest
	closed int
	now    time.Time
}

func newNetworkHarness(claim agentstore.SandboxClaim) *networkHarness {
	h := &networkHarness{store: &networkFakeStore{}, now: time.Unix(1_700_000_000, 0)}
	h.s = &Sandboxes{store: h.store, log: slog.Default(), now: func() time.Time { return h.now }}
	h.ss = &session{claim: claim}
	return h
}

func (h *networkHarness) send(r *scheddpb.SandboxRunRequest) error {
	h.sent = append(h.sent, r)
	return nil
}

func (h *networkHarness) closeVM() { h.closed++ }

func (h *networkHarness) boot(live bool) {
	h.s.networkBooted(context.Background(), h.ss, agentstore.SandboxNetworkBoot{Live: live, Credentials: live})
	h.ss.mu.Lock()
	h.ss.ready = true
	h.ss.mu.Unlock()
}

func (h *networkHarness) want(rev int64) {
	h.ss.mu.Lock()
	h.ss.lease.NetworkRevision = rev
	h.ss.mu.Unlock()
}

func (h *networkHarness) tick() { h.s.syncNetwork(context.Background(), h.ss, h.send, h.closeVM) }

func TestNetworkBootedRecordsClaimRevision(t *testing.T) {
	claim := agentstore.SandboxClaim{ID: "s1", LeaseToken: "t"}
	claim.NetworkRevision = 3
	h := newNetworkHarness(claim)
	h.boot(true)
	if h.ss.network.applied != 3 || len(h.store.applied) != 1 || h.store.applied[0] != 3 || h.store.live[0] != true {
		t.Fatalf("network = %+v, store applied %v live %v", h.ss.network, h.store.applied, h.store.live)
	}
}

func TestNetworkBootedRecordsIPv6(t *testing.T) {
	h := newNetworkHarness(agentstore.SandboxClaim{ID: "s1", LeaseToken: "t"})
	h.s.networkBooted(context.Background(), h.ss, agentstore.SandboxNetworkBoot{Live: true, IPv6: true})
	if len(h.store.ipv6) != 1 || !h.store.ipv6[0] {
		t.Fatalf("store ipv6 = %v", h.store.ipv6)
	}
}

func TestNetworkBootedReattachKeepsAppliedRevision(t *testing.T) {
	claim := agentstore.SandboxClaim{ID: "s1", LeaseToken: "t", NetworkAppliedRevision: 2, Reattach: &agentstore.SandboxPlacement{}}
	claim.NetworkRevision = 5
	h := newNetworkHarness(claim)
	h.boot(true)
	if h.ss.network.applied != 2 || len(h.store.applied) != 0 {
		t.Fatalf("reattach: network = %+v, store applied %v", h.ss.network, h.store.applied)
	}
	h.want(5)
	h.store.policy = agentstore.SandboxNetworkPolicy{Revision: 5}
	h.tick()
	if len(h.sent) != 1 || h.sent[0].GetNetwork().GetRevision() != 5 {
		t.Fatalf("reattached VM was not caught up: %v", h.sent)
	}
}

func TestSyncNetworkSendsNewerRevisionOnceAndRecordsAnswer(t *testing.T) {
	h := newNetworkHarness(agentstore.SandboxClaim{ID: "s1", LeaseToken: "t"})
	h.boot(true)
	h.tick()
	if len(h.sent) != 0 {
		t.Fatalf("sent with nothing new: %v", h.sent)
	}
	h.want(1)
	h.store.policy = agentstore.SandboxNetworkPolicy{Revision: 1, EgressAllow: []string{"github.com"}, CredentialsSealed: []byte("x"),
		CredentialsSet: "set"}
	h.tick()
	h.tick()
	if len(h.sent) != 1 {
		t.Fatalf("sent %d frames, want one in flight", len(h.sent))
	}
	n := h.sent[0].GetNetwork()
	if n.GetRevision() != 1 || n.GetEgressAllow()[0] != "github.com" || string(n.GetCredentialsSealed()) != "x" || n.GetCredentialsSet() != "set" {
		t.Fatalf("frame = %v", n)
	}
	h.s.networkApplied(context.Background(), h.ss, &scheddpb.SandboxRunNetworkApplied{Revision: 1}, h.send)
	if h.ss.network.applied != 1 || h.ss.network.sending != 0 || h.store.applied[len(h.store.applied)-1] != 1 {
		t.Fatalf("answer not recorded: %+v %v", h.ss.network, h.store.applied)
	}
	if h.ss.decided() != nil {
		t.Fatalf("session ended: %+v", h.ss.decided())
	}
}

func TestSyncNetworkEndsSessionWhenNodeCannotUpdate(t *testing.T) {
	h := newNetworkHarness(agentstore.SandboxClaim{ID: "s1", LeaseToken: "t"})
	h.boot(false)
	h.want(1)
	h.tick()
	if end := h.ss.decided(); end == nil || end.code != sandboxOutcomeNetworkUpdate || h.closed != 1 || len(h.sent) != 0 {
		t.Fatalf("end = %+v closed %d sent %v", end, h.closed, h.sent)
	}
}

func TestSyncNetworkEndsSessionOnErrorAnswer(t *testing.T) {
	h := newNetworkHarness(agentstore.SandboxClaim{ID: "s1", LeaseToken: "t"})
	h.boot(true)
	h.want(1)
	h.store.policy = agentstore.SandboxNetworkPolicy{Revision: 1}
	h.tick()
	h.s.networkApplied(context.Background(), h.ss, &scheddpb.SandboxRunNetworkApplied{Revision: 1, Error: "nft failed"}, h.send)
	end := h.ss.decided()
	if end == nil || end.code != sandboxOutcomeNetworkUpdate || end.state != agentstore.SandboxFailed {
		t.Fatalf("end = %+v", end)
	}
	if last := h.sent[len(h.sent)-1]; last.GetClose() == nil {
		t.Fatalf("no close sent: %v", h.sent)
	}
}

func TestSyncNetworkPausingAnswerKeepsSession(t *testing.T) {
	h := newNetworkHarness(agentstore.SandboxClaim{ID: "s1", LeaseToken: "t"})
	h.boot(true)
	h.want(1)
	h.store.policy = agentstore.SandboxNetworkPolicy{Revision: 1}
	h.tick()
	h.s.networkApplied(context.Background(), h.ss, &scheddpb.SandboxRunNetworkApplied{Revision: 1, Error: api.SandboxNetworkUpdatePausing}, h.send)
	if h.ss.decided() != nil || h.ss.network.applied != 0 || h.ss.network.sending != 0 {
		t.Fatalf("pausing answer: end %+v network %+v", h.ss.decided(), h.ss.network)
	}
}

func TestSyncNetworkTimesOut(t *testing.T) {
	h := newNetworkHarness(agentstore.SandboxClaim{ID: "s1", LeaseToken: "t"})
	h.boot(true)
	h.want(1)
	h.store.policy = agentstore.SandboxNetworkPolicy{Revision: 1}
	h.tick()
	h.now = h.now.Add(time.Duration(api.SandboxNetworkApplyTimeoutSec)*time.Second + time.Second)
	h.tick()
	if end := h.ss.decided(); end == nil || end.code != sandboxOutcomeNetworkUpdate || h.closed != 1 {
		t.Fatalf("no answer did not end the session: %+v closed %d", end, h.closed)
	}
}

func TestSyncNetworkWaitsWhilePausing(t *testing.T) {
	h := newNetworkHarness(agentstore.SandboxClaim{ID: "s1", LeaseToken: "t"})
	h.boot(true)
	h.want(1)
	h.ss.pausing = true
	h.tick()
	if len(h.sent) != 0 || h.ss.decided() != nil {
		t.Fatalf("sent while pausing: %v %+v", h.sent, h.ss.decided())
	}
}

func TestNetworkAppliedIgnoresStaleRevision(t *testing.T) {
	h := newNetworkHarness(agentstore.SandboxClaim{ID: "s1", LeaseToken: "t"})
	h.boot(true)
	h.s.networkApplied(context.Background(), h.ss, &scheddpb.SandboxRunNetworkApplied{Revision: 7, Error: "boom"}, h.send)
	if h.ss.decided() != nil {
		t.Fatal("an answer to nothing sent ended the session")
	}
}

// A new start commits once: the ready state and the VM's network flags land
// in the same write, not in three.
func TestMarkReadyRecordsNetworkInOneWrite(t *testing.T) {
	claim := agentstore.SandboxClaim{ID: "s1", LeaseToken: "t"}
	claim.NetworkRevision = 3
	h := newNetworkHarness(claim)
	boot := agentstore.SandboxNetworkBoot{Live: true, Credentials: true, IPv6: true}
	if err := h.s.markReady(t.Context(), h.ss, "node", "vm", boot); err != nil {
		t.Fatal(err)
	}
	if len(h.store.ready) != 1 || h.store.ready[0] != (networkReadyWrite{"node", "vm", boot, 3}) {
		t.Fatalf("ready writes = %+v", h.store.ready)
	}
	if len(h.store.live) != 0 || len(h.store.applied) != 0 {
		t.Fatalf("separate network writes: live %v applied %v", h.store.live, h.store.applied)
	}
	if h.ss.network.applied != 3 || !h.ss.network.live {
		t.Fatalf("held network = %+v", h.ss.network)
	}
}
