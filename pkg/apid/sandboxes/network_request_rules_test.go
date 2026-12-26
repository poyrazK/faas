// adr: 20261226014200 — apid admits request rules behind their switch and
// plan, seals them where only a vmmd that knows them finds them, and keeps
// them through a network update.
package sandboxes_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const twoRules = `[{"hosts":["api.example.com"],"methods":["GET"],"action":"allow","set_headers":{"X-Agent":"ci"}},{"hosts":["api.example.com"],"action":"block"}]`

const forwardRule = `[{"hosts":["api.example.com"],"action":"forward","forward":{"url":"https://hook.example.com/in","secret":{"group":"ci","key":"HOOK"}}}]`

func rulesFixture(t *testing.T) *fixture {
	t.Helper()
	f := credentialFixture(t)
	f.h.NetworkRequestRules, f.h.NetworkUpdate = true, true
	return f
}

func TestCreateWithRequestRules(t *testing.T) {
	f := rulesFixture(t)
	// Rules need no brokered credentials.
	f.h.Credentials = false
	f.store.egress = agentstore.SandboxEgressPolicy{Allow: []string{"example.com"}}
	var sb api.Sandbox
	if code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes",
		`{"preset":"codex","network":{"mode":"web","allow":["docs.example.com"],"request_rules":`+twoRules+`}}`, "", &sb); code != http.StatusCreated {
		t.Fatalf("create = %d", code)
	}
	if len(sb.Network.RequestRules) != 2 || sb.Network.RequestRules[0].SetHeaders["X-Agent"] != "ci" ||
		!slices.Equal(sb.Network.Allow, []string{"api.example.com", "docs.example.com"}) {
		t.Fatalf("network = %+v", sb.Network)
	}
	_, sealed := openTestBlob(t, f.store.admitted.CredentialsSealed)
	if len(sealed.Credentials)+len(sealed.RequestRules) != 0 || sealed.CACertPEM != "" || sealed.V2 == nil {
		t.Fatalf("a vmmd without rules would run the session: %+v", sealed)
	}
	if in := sealed.Unwrap(); len(in.RequestRules) != 2 || !strings.Contains(in.CAKeyPEM, "PRIVATE KEY") {
		t.Fatalf("sealed = %+v", in)
	}
}

func TestCreateRequestRulesRefusals(t *testing.T) {
	free := pro()
	free.Plan = api.PlanFree
	for name, tc := range map[string]struct {
		network string
		off     bool
	}{
		"switch off":                  {network: `{"mode":"web","request_rules":` + twoRules + `}`, off: true},
		"no network":                  {network: `{"mode":"none","request_rules":` + twoRules + `}`},
		"bad rule":                    {network: `{"mode":"web","request_rules":[{"hosts":["api.example.com"],"action":"ask"}]}`},
		"forward to nowhere":          {network: `{"mode":"web","request_rules":[{"hosts":["api.example.com"],"action":"forward"}]}`},
		"forward outside the account": {network: `{"mode":"web","request_rules":` + strings.Replace(forwardRule, "hook.example.com", "hook.other.com", 1) + `}`},
		"forward to a denied host":    {network: `{"mode":"web","request_rules":` + strings.Replace(forwardRule, "hook.example.com", "admin.example.com", 1) + `}`},
		"not a registry":              {network: `{"mode":"registries","request_rules":` + twoRules + `}`},
		"outside the account":         {network: `{"mode":"web","request_rules":[{"hosts":["api.other.com"],"action":"block"}]}`},
		"denied for the account":      {network: `{"mode":"web","request_rules":[{"hosts":["admin.example.com"],"action":"block"}]}`},
	} {
		f := rulesFixture(t)
		f.store.egress = agentstore.SandboxEgressPolicy{Allow: []string{"example.com"}, Deny: []string{"admin.example.com"}}
		f.h.NetworkRequestRules = !tc.off
		f.h.SealGroupCredential = func(context.Context, state.Account, string, string, string, string) ([]byte, *api.Problem) {
			return []byte("sealed"), nil
		}
		if code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", `{"preset":"codex","network":`+tc.network+`}`, "", nil); code < 400 || code >= 500 {
			t.Errorf("%s: create = %d", name, code)
		}
		if len(f.store.sessions) != 0 {
			t.Errorf("%s: a session was admitted", name)
		}
	}
	f := rulesFixture(t)
	if code := f.call(t, f.h.Create, free, http.MethodPost, "/v1/sandboxes", `{"preset":"codex","network":{"mode":"web","request_rules":`+twoRules+`}}`, "", nil); code < 400 {
		t.Errorf("Free plan = %d", code)
	}
}

func TestUpdateRequestRules(t *testing.T) {
	f := rulesFixture(t)
	sb := webSession(t, f)
	f.setState(t, sb.ID, agentstore.SandboxQueued, false)
	patch := func(body string) (api.UpdateSandboxNetworkResponse, int, string) {
		t.Helper()
		raw := json.RawMessage{}
		code := patchNetwork(t, f, sb.ID, body, &raw)
		var got api.UpdateSandboxNetworkResponse
		_ = json.Unmarshal(raw, &got)
		return got, code, string(raw)
	}
	inside := func() api.SandboxCredentialsSealed {
		t.Helper()
		_, s := openTestBlob(t, f.store.sealed)
		return s.Unwrap()
	}
	// Rules alone keep the domain rules, joined by their hosts.
	got, code, raw := patch(`{"network":{"request_rules":` + twoRules + `}}`)
	if code != http.StatusOK || len(got.Network.RequestRules) != 2 ||
		!slices.Equal(got.Network.Allow, []string{"api.example.com", "github.com", "pypi.org"}) || len(inside().RequestRules) != 2 {
		t.Fatalf("add rules = %d %s", code, raw)
	}
	// Domains alone keep the rules and their hosts.
	if got, code, raw = patch(`{"network":{"allow":["pypi.org"]}}`); code != http.StatusOK || len(got.Network.RequestRules) != 2 ||
		!slices.Equal(got.Network.Allow, []string{"api.example.com", "pypi.org"}) {
		t.Fatalf("domains = %d %s", code, raw)
	}
	// New credentials are sealed with the kept rules.
	if got, code, raw = patch(`{"credentials":[{"env":"T","hosts":["pypi.org"],"value":"secret-value"}]}`); code != http.StatusOK ||
		len(got.Network.RequestRules) != 2 || len(inside().RequestRules) != 2 || len(inside().Credentials) != 1 {
		t.Fatalf("credentials = %d %s", code, raw)
	}
	if _, code, raw = patch(`{"network":{"request_rules":[]}}`); code != http.StatusBadRequest || !strings.Contains(raw, "send credentials") {
		t.Fatalf("rules without the credentials = %d %s", code, raw)
	}
	if got, code, raw = patch(`{"network":{"allow":["pypi.org"]},"credentials":[]}`); code != http.StatusOK || len(got.Network.RequestRules) != 2 ||
		len(inside().Credentials) != 0 || len(inside().RequestRules) != 2 {
		t.Fatalf("remove credentials = %d %s", code, raw)
	}
	if got, code, raw = patch(`{"network":{"request_rules":[]}}`); code != http.StatusOK || len(got.Network.RequestRules) != 0 || len(f.store.sealed) != 0 {
		t.Fatalf("clear = %d %s", code, raw)
	}
	f.h.NetworkRequestRules = false
	if _, code, _ = patch(`{"network":{"request_rules":` + twoRules + `}}`); code < 400 {
		t.Fatalf("switch off = %d", code)
	}
}

func TestForwardRuleSecretIsSealed(t *testing.T) {
	f := rulesFixture(t)
	var asked []string
	f.h.SealGroupCredential = func(_ context.Context, _ state.Account, group, key, set, _ string) ([]byte, *api.Problem) {
		asked = append(asked, group+"/"+key)
		return []byte("sealed for " + set), nil
	}
	rules := strings.TrimSuffix(forwardRule, "]") + "," + strings.TrimPrefix(forwardRule, "[")
	var sb api.Sandbox
	if code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes",
		`{"preset":"codex","network":{"mode":"web","allow":["docs.example.com"],"request_rules":`+rules+`}}`, "", &sb); code != http.StatusCreated {
		t.Fatalf("create = %d", code)
	}
	// The endpoint does not become reachable for the VM itself.
	if !slices.Equal(sb.Network.Allow, []string{"api.example.com", "docs.example.com"}) || sb.Network.RequestRules[0].Forward.Secret.Key != "HOOK" {
		t.Fatalf("network = %+v", sb.Network)
	}
	_, blob := openTestBlob(t, f.store.admitted.CredentialsSealed)
	in := blob.Unwrap()
	if len(in.ForwardKeys) != 1 || in.ForwardKeys[0].Secret.Group != "ci" ||
		string(in.ForwardKeys[0].ValueSealed) != "sealed for "+f.store.admitted.CredentialsSet || !slices.Equal(asked, []string{"ci/HOOK"}) {
		t.Fatalf("sealed %+v, asked %v", in.ForwardKeys, asked)
	}
	f = rulesFixture(t)
	f.h.SealGroupCredential = nil
	if code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes",
		`{"preset":"codex","network":{"mode":"web","request_rules":`+forwardRule+`}}`, "", nil); code < 400 || len(f.store.sessions) != 0 {
		t.Fatalf("without secret groups = %d", code)
	}
}
