// adr: 20270101090000 §3 — a live limit goes to the VM in the network frame,
// and a node that cannot hold it loses the session.
package agentd

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSyncNetworkSendsTheUploadLimit(t *testing.T) {
	for _, upload := range []bool{true, false} {
		claim := agentstore.SandboxClaim{ID: "s1", LeaseToken: "t"}
		claim.Network = api.SandboxNetworkWeb
		h := newNetworkHarness(claim)
		h.s.networkBooted(t.Context(), h.ss, agentstore.SandboxNetworkBoot{Live: true, Credentials: true, UploadLimit: upload})
		h.ss.mu.Lock()
		h.ss.ready = true
		h.ss.mu.Unlock()
		h.want(1)
		h.store.policy = agentstore.SandboxNetworkPolicy{Revision: 1, UploadLimitMB: 3}
		h.tick()
		if !upload {
			for _, r := range h.sent {
				if r.GetNetwork() != nil {
					t.Fatalf("a node without the limit got %v", r)
				}
			}
			if h.closed == 0 && len(h.sent) == 0 {
				t.Fatal("the session runs on without its limit")
			}
			continue
		}
		if len(h.sent) != 1 || !h.sent[0].GetNetwork().GetUploadReport() || h.sent[0].GetNetwork().GetUploadLimitBytes() != 3<<20 {
			t.Fatalf("sent %v", h.sent)
		}
	}
}
