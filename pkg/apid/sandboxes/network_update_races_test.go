// adr: 20261210094342 §1–§2 — a change waits for a starting session's VM
// instead of ending it; of two changes at once the one built from a stale
// policy is refused, never written over the other; removing credentials
// drops the hosts they joined to the allow list.
package sandboxes_test

import (
	"net/http"
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestUpdateNetworkWaitsForAStartingSession(t *testing.T) {
	f := newFixture(t)
	sb := webSession(t, f)
	for _, st := range []string{agentstore.SandboxStarting, agentstore.SandboxResuming} {
		f.setState(t, sb.ID, st, false)
		var p api.Problem
		if code := patchNetwork(t, f, sb.ID, `{"network":{"allow":["github.com"]}}`, &p); code != http.StatusConflict || p.Code != api.CodeConflict {
			t.Fatalf("%s = %d %+v", st, code, p)
		}
	}
	if f.store.netState(sb.ID).Revision != 0 {
		t.Fatal("a refused change was recorded")
	}
}

func TestUpdateNetworkConcurrentChangeConflicts(t *testing.T) {
	f := newFixture(t)
	sb := webSession(t, f)
	f.setState(t, sb.ID, agentstore.SandboxQueued, false)
	f.store.networkRace = true
	var p api.Problem
	if code := patchNetwork(t, f, sb.ID, `{"network":{"allow":["github.com"]}}`, &p); code != http.StatusConflict || p.Code != api.CodeConflict {
		t.Fatalf("racing change = %d %+v", code, p)
	}
}

func TestUpdateNetworkCredentialsTakeTheirHostsAlong(t *testing.T) {
	f := newFixture(t)
	sb := webSession(t, f)
	f.setState(t, sb.ID, agentstore.SandboxQueued, false)
	set := func(allow []string) {
		f.store.mu.Lock()
		defer f.store.mu.Unlock()
		i, _ := f.store.find(account, sb.ID)
		f.store.sessions[i].EgressAllow = allow
		f.store.sessions[i].Credentials = []api.SandboxCredentialView{{Env: "T", Hosts: []string{"api.openai.com"}, Source: "value"}}
	}
	set([]string{"api.openai.com", "github.com"})
	var got api.UpdateSandboxNetworkResponse
	if code := patchNetwork(t, f, sb.ID, `{"credentials":[]}`, &got); code != http.StatusOK || !slices.Equal(got.Network.Allow, []string{"github.com"}) {
		t.Fatalf("clear credentials = %d %+v", code, got)
	}
	// Only the credential's host was allowed: dropping it would allow every
	// domain, so the change must name the new rules.
	set([]string{"api.openai.com"})
	var p api.Problem
	if code := patchNetwork(t, f, sb.ID, `{"credentials":[]}`, &p); code != http.StatusBadRequest {
		t.Fatalf("clear the only allowed host = %d %+v", code, p)
	}
}
