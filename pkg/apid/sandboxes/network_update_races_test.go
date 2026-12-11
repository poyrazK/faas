// adr: 20261210094342 §1–§2 — a change waits for a starting session's VM
// instead of ending it; of two changes at once the one built from a stale
// policy is refused, never written over the other; replacing credentials
// alone never silently keeps or drops an allow rule for a replaced host;
// credentials go only to a running VM that can broker them.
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

func setCredentials(f *fixture, id string, allow []string, hosts ...string) {
	f.store.mu.Lock()
	defer f.store.mu.Unlock()
	i, _ := f.store.find(account, id)
	f.store.sessions[i].EgressAllow = allow
	f.store.sessions[i].Credentials = []api.SandboxCredentialView{{Env: "T", Hosts: hosts, Source: "value"}}
}

func TestUpdateNetworkCredentialHostRulesAreTheCallersToDrop(t *testing.T) {
	f := credentialFixture(t)
	sb := webSession(t, f)
	f.setState(t, sb.ID, agentstore.SandboxQueued, false)
	setCredentials(f, sb.ID, []string{"api.openai.com", "github.com"}, "api.openai.com")
	var p api.Problem
	if code := patchNetwork(t, f, sb.ID, `{"credentials":[]}`, &p); code != http.StatusBadRequest {
		t.Fatalf("clear credentials with their host allowed = %d %+v", code, p)
	}
	if f.store.netState(sb.ID).Revision != 0 {
		t.Fatal("a refused change was recorded")
	}
	var got api.UpdateSandboxNetworkResponse
	if code := patchNetwork(t, f, sb.ID, `{"credentials":[],"network":{"allow":["github.com"]}}`, &got); code != http.StatusOK ||
		!slices.Equal(got.Network.Allow, []string{"github.com"}) {
		t.Fatalf("clear credentials with network.allow = %d %+v", code, got)
	}
	// New credentials for the same host keep its rule.
	setCredentials(f, sb.ID, []string{"api.openai.com", "github.com"}, "api.openai.com")
	got = api.UpdateSandboxNetworkResponse{}
	if code := patchNetwork(t, f, sb.ID, `{"credentials":[{"env":"T","hosts":["api.openai.com"],"value":"value-0002"}]}`, &got); code != http.StatusOK ||
		!slices.Contains(got.Network.Allow, "api.openai.com") {
		t.Fatalf("replace credentials for the same host = %d %+v", code, got)
	}
}

func TestUpdateNetworkCredentialsNeedABrokeringVM(t *testing.T) {
	f := credentialFixture(t)
	sb := webSession(t, f)
	f.setState(t, sb.ID, agentstore.SandboxReady, true)
	body := `{"credentials":[{"env":"T","hosts":["github.com"],"value":"value-0001"}]}`
	var p api.Problem
	if code := patchNetwork(t, f, sb.ID, body, &p); code != http.StatusConflict || p.Code != api.CodeSandboxNetworkUpdateUnsupported {
		t.Fatalf("credentials to a VM without the gateway = %d %+v", code, p)
	}
	if f.store.netState(sb.ID).Revision != 0 {
		t.Fatal("a refused change was recorded")
	}
	f.store.mu.Lock()
	f.store.netState(sb.ID).CredentialsUpdate = true
	f.store.networkApplies = true
	f.store.mu.Unlock()
	var got api.UpdateSandboxNetworkResponse
	if code := patchNetwork(t, f, sb.ID, body, &got); code != http.StatusOK || len(got.Credentials) != 1 {
		t.Fatalf("credentials to a brokering VM = %d %+v", code, got)
	}
}

func TestUpdateNetworkPausingSessionWithoutLiveUpdatesIsRefused(t *testing.T) {
	f := newFixture(t)
	sb := webSession(t, f)
	// A refused pause leaves the VM running on its old policy.
	f.setState(t, sb.ID, agentstore.SandboxPausing, false)
	var p api.Problem
	if code := patchNetwork(t, f, sb.ID, `{"network":{"allow":["github.com"]}}`, &p); code != http.StatusConflict ||
		p.Code != api.CodeSandboxNetworkUpdateUnsupported {
		t.Fatalf("pausing without live updates = %d %+v", code, p)
	}
	if f.store.netState(sb.ID).Revision != 0 {
		t.Fatal("a refused change was recorded")
	}
}
