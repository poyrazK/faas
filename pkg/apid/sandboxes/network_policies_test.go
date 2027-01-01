// adr: 20261230143000 §1–§3 — a session on a named policy runs under what the
// account's policy, the named one and its own rules all open; an edit reaches
// running sessions, never opens more than the new rules, and leaves a session
// whose rules do not change alone.
package sandboxes_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func (f *fakeStore) policyInfo(p agentstore.NetworkPolicy) agentstore.NetworkPolicyInfo {
	info := agentstore.NetworkPolicyInfo{NetworkPolicy: p}
	for _, s := range f.sessions {
		if s.NetworkPolicy == p.Name && !agentstore.SandboxTerminal(s.State) {
			info.Active++
			if f.policyRevs[s.ID] < p.Revision {
				info.Pending++
			}
		}
	}
	return info
}

func (f *fakeStore) PutNetworkPolicy(_ context.Context, _ string, p agentstore.NetworkPolicy, max int) (agentstore.NetworkPolicyInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	old, ok := f.policies[p.Name]
	if !ok && len(f.policies) >= max {
		return agentstore.NetworkPolicyInfo{}, &agentstore.LimitError{Limit: "SandboxNetworkPoliciesMax", Max: max, Observed: len(f.policies)}
	}
	if f.policies == nil {
		f.policies = map[string]agentstore.NetworkPolicy{}
	}
	p.ID, p.Revision = "policy-"+p.Name, old.Revision+1
	f.policies[p.Name] = p
	return f.policyInfo(p), nil
}

func (f *fakeStore) NetworkPolicies(context.Context, string) ([]agentstore.NetworkPolicyInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []agentstore.NetworkPolicyInfo
	for _, p := range f.policies {
		out = append(out, f.policyInfo(p))
	}
	return out, nil
}

func (f *fakeStore) NetworkPolicyInfo(ctx context.Context, accountID, name string) (agentstore.NetworkPolicyInfo, error) {
	p, err := f.NetworkPolicy(ctx, accountID, name)
	if err != nil {
		return agentstore.NetworkPolicyInfo{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.policyInfo(p), nil
}

func (f *fakeStore) NetworkPolicy(_ context.Context, accountID, name string) (agentstore.NetworkPolicy, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok := f.policies[name]
	if !ok || accountID != account {
		return agentstore.NetworkPolicy{}, agentstore.ErrNotFound
	}
	return p, nil
}

func (f *fakeStore) DeleteNetworkPolicy(_ context.Context, _, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok := f.policies[name]
	switch {
	case !ok:
		return agentstore.ErrNotFound
	case f.policyInfo(p).Active > 0:
		return agentstore.ErrNetworkPolicyInUse
	}
	delete(f.policies, name)
	return nil
}

func (f *fakeStore) SandboxesBehindNetworkPolicy(_ context.Context, after string, max int) ([]agentstore.SandboxBehindPolicy, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []agentstore.SandboxBehindPolicy
	for _, s := range f.sessions {
		p, ok := f.policies[s.NetworkPolicy]
		if ok && s.ID > after && !agentstore.SandboxTerminal(s.State) && f.policyRevs[s.ID] < p.Revision {
			out = append(out, agentstore.SandboxBehindPolicy{ID: s.ID, AccountID: s.AccountID})
		}
	}
	slices.SortFunc(out, func(a, b agentstore.SandboxBehindPolicy) int { return strings.Compare(a.ID, b.ID) })
	return out[:min(len(out), max)], nil
}

func (f *fakeStore) MarkSandboxNetworkPolicy(_ context.Context, _, id string, revision int64, p agentstore.NetworkPolicy) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.netState(id).Revision != revision {
		return agentstore.ErrSandboxNetworkConflict
	}
	f.setPolicyRev(id, &p)
	return nil
}

// setPolicyRev records the policy revision a session's rules came from.
func (f *fakeStore) setPolicyRev(id string, p *agentstore.NetworkPolicy) {
	if f.policyRevs == nil {
		f.policyRevs = map[string]int64{}
	}
	f.policyRevs[id] = 0
	if p != nil {
		f.policyRevs[id] = p.Revision
	}
}

var _ sandboxes.NetworkPolicyStore = (*fakeStore)(nil)

func policyFixture(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t)
	f.h.WebNetwork, f.h.EgressPolicy, f.h.NetworkUpdate, f.h.NetworkPolicies, f.h.TrafficLog = true, true, true, true, true
	f.store.networkApplies = true
	return f
}

func onPlan(p api.Plan) state.Account { return state.Account{ID: account, Plan: p} }

func putPolicy(t *testing.T, f *fixture, acct state.Account, name, body string, out any) int {
	t.Helper()
	return policyCall(t, f.h.PutNetworkPolicy, acct, http.MethodPut, name, body, out)
}

func policyCall(t *testing.T, h func(http.ResponseWriter, *http.Request, state.Account), acct state.Account, method, name, body string, out any) int {
	t.Helper()
	r := httptest.NewRequest(method, "/v1/sandbox-network-policies/"+name, strings.NewReader(body))
	r.SetPathValue("name", name)
	w := httptest.NewRecorder()
	h(w, r, acct)
	if out != nil {
		_ = json.Unmarshal(w.Body.Bytes(), out)
	}
	return w.Code
}

func mustPut(t *testing.T, f *fixture, name, body string) api.SandboxNetworkPolicy {
	t.Helper()
	var p api.SandboxNetworkPolicy
	if code := putPolicy(t, f, pro(), name, body, &p); code != http.StatusOK {
		t.Fatalf("put %s = %d", name, code)
	}
	return p
}

func createOn(t *testing.T, f *fixture, network string) api.Sandbox {
	t.Helper()
	body := `{"preset":"codex","network":` + network + `}`
	sb, code := f.create(t, pro(), body)
	if code >= 300 {
		var prob api.Problem
		f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", body, "", &prob)
		t.Fatalf("create on %s = %d %s", network, code, prob.Detail)
	}
	return sb
}

func (f *fixture) session(t *testing.T, id string) agentstore.Sandbox {
	t.Helper()
	sb, err := f.store.Sandbox(context.Background(), account, id)
	if err != nil {
		t.Fatal(err)
	}
	return sb
}

func wantRules(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s = %v, want %v", what, got, want)
	}
}

func TestNetworkPolicyRoutes(t *testing.T) {
	f := policyFixture(t)
	p := mustPut(t, f, "ci", `{"allow":["pypi.org","github.com"],"deny":["gist.github.com"]}`)
	if p.Name != "ci" || p.Revision != 1 || p.Enforcement != api.SandboxEnforcementEnforce {
		t.Fatalf("policy = %+v", p)
	}
	wantRules(t, "allow", p.Allow, []string{"github.com", "pypi.org"})
	sb := createOn(t, f, `{"mode":"web","policy":"ci"}`)
	if sb.Network.Policy != "ci" {
		t.Fatalf("session network = %+v", sb.Network)
	}
	if code := policyCall(t, f.h.GetNetworkPolicy, pro(), http.MethodGet, "ci", "", &p); code != http.StatusOK || p.Sandboxes.Active != 1 {
		t.Fatalf("get = %d %+v", code, p)
	}
	var list api.SandboxNetworkPolicyList
	if code := policyCall(t, f.h.ListNetworkPolicies, pro(), http.MethodGet, "", "", &list); code != http.StatusOK || len(list.Items) != 1 {
		t.Fatalf("list = %d %+v", code, list)
	}
	var prob api.Problem
	if code := policyCall(t, f.h.DeleteNetworkPolicy, pro(), http.MethodDelete, "ci", "", &prob); code != http.StatusConflict ||
		prob.Code != api.CodeSandboxNetworkPolicyInUse {
		t.Fatalf("delete in use = %d %+v", code, prob)
	}
	f.setState(t, sb.ID, agentstore.SandboxClosed, false)
	if code := policyCall(t, f.h.DeleteNetworkPolicy, pro(), http.MethodDelete, "ci", "", nil); code != http.StatusNoContent {
		t.Fatalf("delete = %d", code)
	}
	if code := policyCall(t, f.h.GetNetworkPolicy, pro(), http.MethodGet, "ci", "", &prob); code != http.StatusNotFound {
		t.Fatalf("get deleted = %d", code)
	}
}

func TestNetworkPolicyRefusals(t *testing.T) {
	f := policyFixture(t)
	f.store.egress = agentstore.SandboxEgressPolicy{Allow: []string{"github.com", "pypi.org"}}
	many := `"d0.com"`
	for i := 1; i <= api.SandboxNetworkPolicyDenyRulesMax; i++ {
		many += `,"d` + strings.Repeat("x", i) + `.com"`
	}
	for name, tc := range map[string]struct{ policy, body string }{
		"no rules":             {"ci", `{}`},
		"reserved name":        {"none", `{"allow":["github.com"]}`},
		"bad name":             {"CI", `{"allow":["github.com"]}`},
		"bad rule":             {"ci", `{"allow":["localhost"]}`},
		"bad enforcement":      {"ci", `{"allow":["github.com"],"enforcement":"maybe"}`},
		"outside the account":  {"ci", `{"allow":["evil-example.com"]}`},
		"too many deny rules":  {"ci", `{"deny":[` + many + `]}`},
		"address rules closed": {"ci", `{"allow":["github.com:22"]}`},
	} {
		if code := putPolicy(t, f, pro(), tc.policy, tc.body, nil); code < 400 || code >= 500 {
			t.Errorf("%s = %d, want a 4xx", name, code)
		}
	}
	if len(f.store.policies) != 0 {
		t.Fatalf("a refused policy was saved: %v", f.store.policies)
	}
}

func TestNetworkPolicyLimitByPlan(t *testing.T) {
	f := policyFixture(t)
	free := onPlan(api.PlanFree)
	if code := putPolicy(t, f, free, "one", `{"allow":["github.com"]}`, nil); code != http.StatusOK {
		t.Fatalf("first on Free = %d", code)
	}
	if code := putPolicy(t, f, free, "two", `{"allow":["github.com"]}`, nil); code < 400 {
		t.Fatalf("second on Free = %d", code)
	}
	if code := putPolicy(t, f, free, "one", `{"allow":["pypi.org"]}`, nil); code != http.StatusOK {
		t.Fatalf("edit at the limit = %d", code)
	}
}

func TestNetworkPolicyOffByDefault(t *testing.T) {
	f := policyFixture(t)
	mustPut(t, f, "ci", `{"allow":["github.com"]}`)
	f.h.NetworkPolicies = false
	var p api.Problem
	if code := putPolicy(t, f, pro(), "ci", `{"allow":["pypi.org"]}`, &p); code < 400 || p.Code != api.CodeSandboxUnsupported {
		t.Errorf("put = %d %+v", code, p)
	}
	if code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes",
		`{"preset":"codex","network":{"mode":"web","policy":"ci"}}`, "", &p); code < 400 || p.Code != api.CodeSandboxUnsupported {
		t.Errorf("create = %d %+v", code, p)
	}
}

func TestSessionOnlyNarrowsItsNetworkPolicy(t *testing.T) {
	f := policyFixture(t)
	f.store.egress = agentstore.SandboxEgressPolicy{Deny: []string{"evil-example.com"}}
	mustPut(t, f, "ci", `{"allow":["github.com","pypi.org"],"deny":["gist.github.com"]}`)
	sb := createOn(t, f, `{"mode":"web","policy":"ci","allow":["api.github.com"],"deny":["pypi.org"]}`)
	wantRules(t, "allow", sb.Network.Allow, []string{"api.github.com"})
	wantRules(t, "deny", sb.Network.Deny, []string{"evil-example.com", "gist.github.com", "pypi.org"})
	for name, network := range map[string]string{
		"wider rule":     `{"mode":"web","policy":"ci","allow":["npmjs.org"]}`,
		"unknown policy": `{"mode":"web","policy":"nope"}`,
		"no web":         `{"mode":"registries","policy":"ci"}`,
	} {
		if code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", `{"preset":"codex","network":`+network+`}`, "", nil); code < 400 || code >= 500 {
			t.Errorf("%s = %d, want a 4xx", name, code)
		}
	}
}

func TestNetworkPolicyEditReachesRunningSessions(t *testing.T) {
	f := policyFixture(t)
	mustPut(t, f, "ci", `{"allow":["github.com","pypi.org"]}`)
	plain := createOn(t, f, `{"mode":"web","policy":"ci"}`)
	narrowed := createOn(t, f, `{"mode":"web","policy":"ci","allow":["pypi.org"]}`)
	wide := createOn(t, f, `{"mode":"web","policy":"ci","allow":["github.com"]}`)
	booting := createOn(t, f, `{"mode":"web","policy":"ci"}`)
	other := createOn(t, f, `{"mode":"web","allow":["example.com"]}`)
	for _, sb := range []api.Sandbox{plain, narrowed, wide, other} {
		f.setState(t, sb.ID, agentstore.SandboxReady, true)
	}
	f.setState(t, booting.ID, agentstore.SandboxStarting, false)

	if p := mustPut(t, f, "ci", `{"allow":["api.github.com"],"deny":["evil-example.com"]}`); p.Sandboxes.Pending != 4 {
		t.Fatalf("pending before the sweep = %+v", p.Sandboxes)
	}
	f.h.SweepNetworkPolicies(context.Background())
	wantRules(t, "plain session", f.session(t, plain.ID).EgressAllow, []string{"api.github.com"})
	wantRules(t, "plain session's deny", f.session(t, plain.ID).EgressDeny, []string{"evil-example.com"})
	wantRules(t, "own rules the policy no longer covers", f.session(t, narrowed.ID).EgressAllow, []string{api.SandboxEgressNothing})
	wantRules(t, "and what closes them", f.session(t, narrowed.ID).EgressDeny, []string{"evil-example.com", api.SandboxEgressNothing})
	wantRules(t, "own rules wider than the policy", f.session(t, wide.ID).EgressAllow, []string{"api.github.com"})
	wantRules(t, "a session on no policy", f.session(t, other.ID).EgressAllow, []string{"example.com"})
	wantRules(t, "a booting session, for now", f.session(t, booting.ID).EgressAllow, []string{"github.com", "pypi.org"})

	f.setState(t, booting.ID, agentstore.SandboxReady, true)
	f.h.SweepNetworkPolicies(context.Background())
	wantRules(t, "the booting session once ready", f.session(t, booting.ID).EgressAllow, []string{"api.github.com"})

	// Widening the policy gives a session back what its own rules ask for.
	mustPut(t, f, "ci", `{"allow":["github.com","pypi.org"]}`)
	f.h.SweepNetworkPolicies(context.Background())
	wantRules(t, "own rules covered again", f.session(t, narrowed.ID).EgressAllow, []string{"pypi.org"})
}

func TestNetworkPolicyEditLeavesUnchangedSessionsAlone(t *testing.T) {
	f := policyFixture(t)
	mustPut(t, f, "ci", `{"allow":["github.com","pypi.org"]}`)
	sb := createOn(t, f, `{"mode":"web","policy":"ci","allow":["pypi.org"]}`)
	f.setState(t, sb.ID, agentstore.SandboxReady, true)
	mustPut(t, f, "ci", `{"allow":["npmjs.org","pypi.org"]}`)
	f.h.SweepNetworkPolicies(context.Background())
	n, err := f.store.SandboxNetworkState(context.Background(), account, sb.ID)
	if err != nil || n.Revision != 0 {
		t.Fatalf("network revision = %+v, %v; want no update sent to the VM", n, err)
	}
	var p api.SandboxNetworkPolicy
	if policyCall(t, f.h.GetNetworkPolicy, pro(), http.MethodGet, "ci", "", &p); p.Sandboxes.Pending != 0 {
		t.Fatalf("still pending: %+v", p.Sandboxes)
	}
}

func TestUpdateNetworkKeepsMovesAndDropsThePolicy(t *testing.T) {
	f := policyFixture(t)
	mustPut(t, f, "ci", `{"allow":["github.com","pypi.org"]}`)
	mustPut(t, f, "docs", `{"allow":["docs-example.com"]}`)
	sb := createOn(t, f, `{"mode":"web","policy":"ci"}`)
	f.setState(t, sb.ID, agentstore.SandboxReady, true)
	var out api.UpdateSandboxNetworkResponse
	if code := patchNetwork(t, f, sb.ID, `{"network":{"allow":["pypi.org"]}}`, &out); code != http.StatusOK || out.Network.Policy != "ci" {
		t.Fatalf("own rules = %d %+v", code, out)
	}
	wantRules(t, "own rules", out.Network.Allow, []string{"pypi.org"})
	if code := patchNetwork(t, f, sb.ID, `{"network":{"allow":["docs-example.com"]}}`, nil); code < 400 || code >= 500 {
		t.Fatalf("rules past the kept policy = %d", code)
	}
	out = api.UpdateSandboxNetworkResponse{}
	if code := patchNetwork(t, f, sb.ID, `{"network":{"policy":"docs"}}`, &out); code != http.StatusOK || out.Network.Policy != "docs" {
		t.Fatalf("move = %d %+v", code, out)
	}
	wantRules(t, "after the move", out.Network.Allow, []string{"docs-example.com"})
	out = api.UpdateSandboxNetworkResponse{}
	if code := patchNetwork(t, f, sb.ID, `{"network":{"policy":"none"}}`, &out); code != http.StatusOK || out.Network.Policy != "" || len(out.Network.Allow) != 0 {
		t.Fatalf("drop = %d %+v", code, out)
	}
}

func TestReportOnlyNetworkPolicyRefusesNothing(t *testing.T) {
	f := policyFixture(t)
	mustPut(t, f, "learn", `{"allow":["github.com"],"enforcement":"report"}`)
	sb := createOn(t, f, `{"mode":"web","policy":"learn","deny":["evil-example.com"]}`)
	s := f.session(t, sb.ID)
	wantRules(t, "enforced allow", s.EgressAllow, nil)
	wantRules(t, "enforced deny", s.EgressDeny, []string{"evil-example.com"})
	wantRules(t, "reported allow", s.EgressReportAllow, []string{"github.com"})

	// Enforcing the learned policy is one edit.
	f.setState(t, sb.ID, agentstore.SandboxReady, true)
	mustPut(t, f, "learn", `{"allow":["github.com"]}`)
	f.h.SweepNetworkPolicies(context.Background())
	s = f.session(t, sb.ID)
	wantRules(t, "allow once enforced", s.EgressAllow, []string{"github.com"})
	wantRules(t, "reported once enforced", s.EgressReportAllow, nil)
}

func TestNetworkPolicyEditKeepsCredentialHostsInsideIt(t *testing.T) {
	account := agentstore.SandboxEgressPolicy{}
	creds := []api.SandboxCredentialView{{Env: "T", Hosts: []string{"api.github.com", "api.other-example.com"}}}
	own := agentstore.SandboxOwnEgress{Allow: []string{"pypi.org"}}
	p := agentstore.NetworkPolicy{Allow: []string{"github.com", "pypi.org", "db-example.com:5432"}}
	allow, _, _, _ := sandboxes.EffectiveEgress(account, p, own, creds, false)
	wantRules(t, "own rules and a credential host", allow, []string{"api.github.com", "pypi.org"})
	allow, _, _, _ = sandboxes.EffectiveEgress(account, p, agentstore.SandboxOwnEgress{}, nil, true)
	wantRules(t, "a proxied session", allow, []string{"github.com", "pypi.org"})
	p.Allow = []string{"db-example.com:5432"}
	allow, _, _, _ = sandboxes.EffectiveEgress(account, p, agentstore.SandboxOwnEgress{}, nil, true)
	wantRules(t, "a proxied session on port rules only", allow, []string{api.SandboxEgressNothing})
}

// adr: 20261230143000 §3 — a start from a checkpoint, and a fork, take the
// policy's rules of now, not those its source ended or got stuck with.
func TestStartsFromMemoryTakeThePolicysCurrentRules(t *testing.T) {
	k := readyCheckpoint()
	f, cs := checkpointFixture(t, k)
	f.h.WebNetwork, f.h.EgressPolicy, f.h.NetworkUpdate, f.h.NetworkPolicies = true, true, true, true
	mustPut(t, f, "ci", `{"allow":["evil-example.com","github.com"]}`)
	src := createOn(t, f, `{"mode":"web","policy":"ci"}`)
	cs.k.SourceID = src.ID
	stuck := createOn(t, f, `{"mode":"web","policy":"ci"}`)
	f.setState(t, src.ID, agentstore.SandboxClosed, false)
	f.setState(t, stuck.ID, agentstore.SandboxReady, false) // its node takes no live update
	mustPut(t, f, "ci", `{"allow":["github.com"]}`)
	f.h.SweepNetworkPolicies(context.Background())
	wantRules(t, "the ended source", f.session(t, src.ID).EgressAllow, []string{"evil-example.com", "github.com"})

	if _, code := f.create(t, pro(), `{"checkpoint":"warm"}`); code != http.StatusCreated {
		t.Fatalf("start = %d", code)
	}
	if cs.started.Rules == nil || cs.started.Rules.Policy.Revision != 2 {
		t.Fatalf("start's rules = %+v", cs.started.Rules)
	}
	wantRules(t, "the start", cs.started.Rules.EgressAllow, []string{"github.com"})

	if code := f.call(t, f.h.Fork, pro(), http.MethodPost, "/v1/sandboxes/"+stuck.ID+"/fork", `{}`, stuck.ID, nil); code != http.StatusAccepted {
		t.Fatalf("fork = %d", code)
	}
	if f.store.forkRules == nil {
		t.Fatal("the fork got no rules")
	}
	wantRules(t, "the fork", f.store.forkRules.EgressAllow, []string{"github.com"})
}

// adr: 20261230143000 §3 — closing a forward's service closes the hosts it
// forwards from, since the gateway reaches the service for the session.
func TestNetworkPolicyEditStopsAForwardToAClosedService(t *testing.T) {
	for name, tc := range map[string]struct {
		edit string
		want []string
	}{
		"left out of allow": {`{"allow":["github.com","pypi.org"]}`, []string{"github.com"}},
		"denied":            {`{"allow":["github.com","hooks-example.com"],"deny":["hooks-example.com"]}`, []string{"github.com", "hooks-example.com"}},
		"denied alone":      {`{"deny":["hooks-example.com"]}`, []string{"github.com", "hooks-example.com"}},
		"still open":        {`{"allow":["github.com","hooks-example.com","pypi.org"]}`, nil},
	} {
		t.Run(name, func(t *testing.T) {
			f := policyFixture(t)
			first := `{"allow":["github.com","hooks-example.com"]}`
			mustPut(t, f, "ci", first)
			sb := createOn(t, f, `{"mode":"web","policy":"ci"}`)
			f.setState(t, sb.ID, agentstore.SandboxReady, true)
			f.store.mu.Lock()
			for i := range f.store.sessions {
				f.store.sessions[i].Credentials = []api.SandboxCredentialView{{Use: api.SandboxCredentialUseForward, Hosts: []string{"github.com"},
					URL: "https://hooks-example.com/in"}}
			}
			f.store.mu.Unlock()
			mustPut(t, f, "ci", tc.edit)
			f.h.SweepNetworkPolicies(context.Background())
			wantRules(t, "deny after the edit", f.session(t, sb.ID).EgressDeny, tc.want)
			mustPut(t, f, "ci", first)
			f.h.SweepNetworkPolicies(context.Background())
			wantRules(t, "deny once open again", f.session(t, sb.ID).EgressDeny, nil)
		})
	}
}

// adr: 20261230143000 §4 — with the switch off a session still changes its
// network within the policy it has, and takes no other.
func TestSessionKeepsItsPolicyWithTheSwitchOff(t *testing.T) {
	f := policyFixture(t)
	mustPut(t, f, "ci", `{"allow":["github.com","pypi.org"]}`)
	mustPut(t, f, "docs", `{"allow":["docs-example.com"]}`)
	sb := createOn(t, f, `{"mode":"web","policy":"ci"}`)
	f.setState(t, sb.ID, agentstore.SandboxReady, true)
	f.h.NetworkPolicies = false
	for name, body := range map[string]string{
		"own rule":    `{"network":{"deny":["pypi.org"]}}`,
		"named again": `{"network":{"policy":"ci","deny":["pypi.org"]}}`,
		"credentials": `{"credentials":[]}`,
	} {
		var out api.UpdateSandboxNetworkResponse
		if code := patchNetwork(t, f, sb.ID, body, &out); code != http.StatusOK || out.Network.Policy != "ci" {
			t.Errorf("%s = %d %+v", name, code, out)
		}
	}
	var p api.Problem
	if code := patchNetwork(t, f, sb.ID, `{"network":{"policy":"docs"}}`, &p); code < 400 || p.Code != api.CodeSandboxUnsupported {
		t.Errorf("another policy = %d %+v", code, p)
	}
}

// adr: 20261230143000 §2 — a proxied session leaves its policy's port rules
// out, and can still change its own; a port rule of its own is refused.
func TestProxiedSessionChangesItsRulesOnAPolicyWithPorts(t *testing.T) {
	f := policyFixture(t)
	f.h.EgressAddressRules = true
	mustPut(t, f, "ci", `{"allow":["github.com"]}`)
	sb := createOn(t, f, `{"mode":"web","policy":"ci"}`)
	f.setState(t, sb.ID, agentstore.SandboxReady, true)
	f.store.mu.Lock()
	f.store.netState(sb.ID).EgressProxied = true
	f.store.mu.Unlock()
	mustPut(t, f, "ci", `{"allow":["db-example.com:5432","github.com"]}`)
	f.h.SweepNetworkPolicies(context.Background())
	var out api.UpdateSandboxNetworkResponse
	if code := patchNetwork(t, f, sb.ID, `{"network":{"deny":["gist.github.com"]}}`, &out); code != http.StatusOK {
		t.Fatalf("own deny rule = %d", code)
	}
	wantRules(t, "allow", out.Network.Allow, []string{"github.com"})
	var p api.Problem
	if code := patchNetwork(t, f, sb.ID, `{"network":{"allow":["db-example.com:5432"]}}`, &p); code != http.StatusBadRequest || !strings.Contains(p.Detail, "egress_proxy") {
		t.Fatalf("own port rule = %d %+v", code, p)
	}
}
