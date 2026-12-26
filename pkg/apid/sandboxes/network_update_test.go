// adr: 20261210094342 §1–§2 — a session's network policy changes while it
// lives, inside the account's policy; a running VM must apply it before the
// answer, a queued or paused one takes it at its next start, and a session
// on a node without live updates is refused with nothing changed.
package sandboxes_test

import (
	"context"
	"net/http"
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func (f *fakeStore) netState(id string) *agentstore.SandboxNetworkState {
	if f.network == nil {
		f.network = map[string]*agentstore.SandboxNetworkState{}
	}
	n := f.network[id]
	if n == nil {
		n = &agentstore.SandboxNetworkState{}
		f.network[id] = n
	}
	return n
}

func (f *fakeStore) SandboxNetworkState(_ context.Context, accountID, id string) (agentstore.SandboxNetworkState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	i, err := f.find(accountID, id)
	if err != nil {
		return agentstore.SandboxNetworkState{}, err
	}
	n := *f.netState(id)
	n.State = f.sessions[i].State
	return n, nil
}

func (f *fakeStore) UpdateSandboxNetwork(_ context.Context, accountID, id string, c agentstore.SandboxNetworkChange) (int64, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	i, err := f.find(accountID, id)
	if err != nil {
		return 0, "", err
	}
	n := f.netState(id)
	sb := &f.sessions[i]
	if f.networkRace {
		// Another change lands between apid's read and its write.
		n.Revision++
	}
	if n.Revision != c.ExpectedRevision {
		return 0, "", agentstore.ErrSandboxNetworkConflict
	}
	if slices.Contains([]string{agentstore.SandboxStarting, agentstore.SandboxResuming, agentstore.SandboxReady, agentstore.SandboxFrozen,
		agentstore.SandboxPausing}, sb.State) && !n.LiveUpdate {
		return 0, "", agentstore.ErrSandboxNetworkRefused
	}
	sb.EgressAllow, sb.EgressDeny = c.EgressAllow, c.EgressDeny
	if c.ReplaceCredentials {
		sb.Credentials, sb.NetworkRules = c.Credentials, c.NetworkRules
		f.sealed = c.CredentialsSealed
	}
	n.Revision++
	if f.networkApplies {
		n.AppliedRevision = n.Revision
	}
	return n.Revision, sb.State, nil
}

func (f *fixture) setState(t *testing.T, id, state string, live bool) {
	t.Helper()
	f.store.mu.Lock()
	defer f.store.mu.Unlock()
	i, err := f.store.find(account, id)
	if err != nil {
		t.Fatal(err)
	}
	f.store.sessions[i].State = state
	f.store.netState(id).LiveUpdate = live
}

func webSession(t *testing.T, f *fixture) api.Sandbox {
	t.Helper()
	f.h.WebNetwork, f.h.EgressPolicy, f.h.NetworkUpdate = true, true, true
	var sb api.Sandbox
	if code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes",
		`{"preset":"codex","network":{"mode":"web","allow":["github.com","pypi.org"]}}`, "", &sb); code >= 300 {
		t.Fatalf("create = %d", code)
	}
	return sb
}

func patchNetwork(t *testing.T, f *fixture, id, body string, out any) int {
	t.Helper()
	return f.call(t, f.h.UpdateNetwork, pro(), http.MethodPatch, "/v1/sandboxes/"+id+"/network", body, id, out)
}

func TestUpdateNetworkOffByDefault(t *testing.T) {
	f := newFixture(t)
	sb := webSession(t, f)
	f.h.NetworkUpdate = false
	var p api.Problem
	if code := patchNetwork(t, f, sb.ID, `{"network":{"allow":["github.com"]}}`, &p); code < 400 || p.Code != api.CodeSandboxUnsupported {
		t.Fatalf("switch off = %d %+v", code, p)
	}
}

func TestUpdateNetworkQueuedAppliesAtNextStart(t *testing.T) {
	f := newFixture(t)
	sb := webSession(t, f)
	f.setState(t, sb.ID, agentstore.SandboxQueued, false)
	var got api.UpdateSandboxNetworkResponse
	if code := patchNetwork(t, f, sb.ID, `{"network":{"allow":["github.com"],"deny":["gist.github.com"]}}`, &got); code != http.StatusOK ||
		got.Applied != api.SandboxNetworkAppliedNextStart || got.Revision != 1 ||
		!slices.Equal(got.Network.Allow, []string{"github.com"}) || !slices.Equal(got.Network.Deny, []string{"gist.github.com"}) {
		t.Fatalf("queued = %d %+v", code, got)
	}
	if !slices.Contains(f.audits, "sandbox.network.updated") {
		t.Fatalf("no audit: %v", f.audits)
	}
}

func TestUpdateNetworkRunningWaitsForTheVM(t *testing.T) {
	f := newFixture(t)
	sb := webSession(t, f)
	f.setState(t, sb.ID, agentstore.SandboxReady, true)
	f.store.networkApplies = true
	var got api.UpdateSandboxNetworkResponse
	if code := patchNetwork(t, f, sb.ID, `{"network":{"allow":["pypi.org"]}}`, &got); code != http.StatusOK ||
		got.Applied != api.SandboxNetworkAppliedLive || !slices.Equal(got.Network.Allow, []string{"pypi.org"}) {
		t.Fatalf("ready = %d %+v", code, got)
	}
}

func TestUpdateNetworkWidensOnlyWithinTheAccount(t *testing.T) {
	f := newFixture(t)
	f.store.egress = agentstore.SandboxEgressPolicy{Allow: []string{"github.com", "pypi.org", "npmjs.org"}}
	sb := webSession(t, f)
	f.setState(t, sb.ID, agentstore.SandboxPaused, false)
	var got api.UpdateSandboxNetworkResponse
	if code := patchNetwork(t, f, sb.ID, `{"network":{"allow":["github.com","pypi.org","npmjs.org"]}}`, &got); code != http.StatusOK ||
		len(got.Network.Allow) != 3 {
		t.Fatalf("widen within account = %d %+v", code, got)
	}
	var p api.Problem
	if code := patchNetwork(t, f, sb.ID, `{"network":{"allow":["evil.com"]}}`, &p); code != http.StatusBadRequest {
		t.Fatalf("widen past account = %d %+v", code, p)
	}
}

func TestUpdateNetworkRefusesNodeWithoutLiveUpdates(t *testing.T) {
	f := newFixture(t)
	sb := webSession(t, f)
	f.setState(t, sb.ID, agentstore.SandboxReady, false)
	var p api.Problem
	if code := patchNetwork(t, f, sb.ID, `{"network":{"allow":["github.com"]}}`, &p); code != http.StatusConflict ||
		p.Code != api.CodeSandboxNetworkUpdateUnsupported {
		t.Fatalf("old node = %d %+v", code, p)
	}
	if f.store.netState(sb.ID).Revision != 0 {
		t.Fatal("a refused change was recorded")
	}
}

func TestUpdateNetworkRefusesEndedAndImmutableFields(t *testing.T) {
	f := newFixture(t)
	sb := webSession(t, f)
	f.setState(t, sb.ID, agentstore.SandboxQueued, false)
	for _, body := range []string{`{}`, `{"network":{"mode":"none"}}`, `{"network":{"egress_proxy":"p1"}}`} {
		if code := patchNetwork(t, f, sb.ID, body, nil); code != http.StatusBadRequest {
			t.Fatalf("%s = %d, want 400", body, code)
		}
	}
	f.setState(t, sb.ID, agentstore.SandboxClosed, false)
	var p api.Problem
	if code := patchNetwork(t, f, sb.ID, `{"network":{"allow":["github.com"]}}`, &p); code != http.StatusConflict {
		t.Fatalf("ended = %d %+v", code, p)
	}
}

func TestUpdateNetworkCredentialsNeedTheirSwitch(t *testing.T) {
	f := newFixture(t)
	sb := webSession(t, f)
	f.setState(t, sb.ID, agentstore.SandboxQueued, false)
	var p api.Problem
	if code := patchNetwork(t, f, sb.ID, `{"credentials":[{"env":"T","hosts":["github.com"],"value":"secret-value"}]}`, &p); code < 400 ||
		p.Code != api.CodeSandboxUnsupported {
		t.Fatalf("credentials without switch = %d %+v", code, p)
	}
	// Removing every credential needs no broker.
	var got api.UpdateSandboxNetworkResponse
	if code := patchNetwork(t, f, sb.ID, `{"credentials":[]}`, &got); code != http.StatusOK || len(got.Credentials) != 0 {
		t.Fatalf("remove all = %d %+v", code, got)
	}
}

func TestEgressShowsRevisions(t *testing.T) {
	f := newFixture(t)
	sb := webSession(t, f)
	f.setState(t, sb.ID, agentstore.SandboxQueued, false)
	if code := patchNetwork(t, f, sb.ID, `{"network":{"allow":["github.com"]}}`, nil); code != http.StatusOK {
		t.Fatalf("patch = %d", code)
	}
	var got api.SandboxEgress
	if code := f.call(t, f.h.GetEgress, pro(), http.MethodGet, "/v1/sandboxes/"+sb.ID+"/egress", "", sb.ID, &got); code != http.StatusOK ||
		got.Revision != 1 || got.AppliedRevision != 0 {
		t.Fatalf("egress = %d %+v", code, got)
	}
}
