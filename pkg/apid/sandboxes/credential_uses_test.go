// adr: 20261224200000 §3-§7 — rules, npm, model and forward credentials need
// their switch, seal behind the marker an older node refuses, and never show
// a value; a model credential names one of the account's AI integrations.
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

const testIntegration = "5f0c8a52-6a8e-4f2e-9a43-1d2c3b4a5f60"

func credentialRulesFixture(t *testing.T) *fixture {
	t.Helper()
	f := credentialFixture(t)
	f.h.CredentialRules = true
	f.h.ModelIntegration = func(_ context.Context, _ state.Account, id string) (string, *api.Problem) {
		if id != testIntegration {
			return "", api.ErrValidation("no such integration")
		}
		return api.OutboundAIProviderAnthropic, nil
	}
	return f
}

const allUses = `{"preset":"codex","network":{"mode":"web"},"credentials":[
  {"env":"GITHUB_TOKEN","hosts":["api.github.com"],"value":"ghp_secret123","allow":[{"methods":["GET"],"paths":["/repos/acme/**"]}]},
  {"use":"npm","value":"npm_secret123"},
  {"use":"model","integration":"` + testIntegration + `","value":"ggai_secret123"},
  {"use":"forward","hosts":["api.stripe.com"],"url":"https://approve.example.com/sandbox","value":"fwd_secret123","allow":[{"methods":["POST"]}]}]}`

func TestCreateWithCredentialUses(t *testing.T) {
	f := credentialRulesFixture(t)
	var raw json.RawMessage
	if code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", allUses, "", &raw); code != http.StatusCreated {
		t.Fatalf("create = %d %s", code, raw)
	}
	if strings.Contains(string(raw), "secret123") {
		t.Fatalf("the response carried a value: %s", raw)
	}
	var sb api.Sandbox
	if err := json.Unmarshal(raw, &sb); err != nil {
		t.Fatal(err)
	}
	v := sb.Credentials
	if len(v) != 4 || v[0].Use != "" || len(v[0].Allow) != 1 || v[1].Use != "npm" || v[1].Placeholder != "" || v[1].Hosts[0] != api.SandboxNPMRegistryHost ||
		v[2].Use != "model" || v[2].Env != "ANTHROPIC_API_KEY" || v[2].Integration != testIntegration || v[2].Placeholder == "" ||
		v[3].Use != "forward" || v[3].URL != "https://approve.example.com/sandbox" || v[3].Placeholder != "" {
		t.Fatalf("credentials = %+v", v)
	}
	_, sealed := openTestBlob(t, f.store.admitted.CredentialsSealed)
	c := sealed.Credentials
	if len(c) != 5 || c[0].Requires != api.SandboxRequestRulesFeature || c[0].Placeholder != "" {
		t.Fatalf("no marker first: %+v", c)
	}
	model := c[3]
	if model.Use != "" || model.Vars["ANTHROPIC_BASE_URL"] != "https://ai.gregale.dev/i/"+testIntegration ||
		model.Allow[0].Paths[0] != "/i/"+testIntegration+"/**" || !slices.Equal(model.Hosts, []string{api.SandboxModelHost}) {
		t.Errorf("model = %+v", model)
	}
	if c[2].Use != "npm" || c[2].Value != "npm_secret123" || c[4].Use != "forward" || c[4].URL == "" {
		t.Errorf("npm, forward = %+v %+v", c[2], c[4])
	}
}

func TestCredentialUsesRefusals(t *testing.T) {
	web := func(cred string) string {
		return `{"preset":"codex","network":{"mode":"web"},"credentials":[` + cred + `]}`
	}
	for name, tc := range map[string]struct {
		body string
		set  func(*fixture)
	}{
		"switch off":                    {body: allUses, set: func(f *fixture) { f.h.CredentialRules = false }},
		"npm with rules":                {body: web(`{"use":"npm","value":"npm_secret123","allow":[{"methods":["GET"]}]}`)},
		"npm with env":                  {body: web(`{"use":"npm","env":"T","value":"npm_secret123"}`)},
		"another account's integration": {body: web(`{"use":"model","integration":"6f0c8a52-6a8e-4f2e-9a43-1d2c3b4a5f60","value":"ggai_secret123"}`)},
		"a provider key as the token":   {body: web(`{"use":"model","integration":"` + testIntegration + `","value":"sk-ant-secret123"}`)},
		"a variable the model sets": {body: web(`{"env":"ANTHROPIC_API_KEY","hosts":["api.anthropic.com"],"value":"sk-ant-secret123"},` +
			`{"use":"model","integration":"` + testIntegration + `","value":"ggai_secret123"}`)},
		"a forward over http":     {body: web(`{"use":"forward","hosts":["a.example.com"],"url":"http://b.example.com","value":"fwd_secret123"}`)},
		"a forward to an address": {body: web(`{"use":"forward","hosts":["a.example.com"],"url":"https://10.0.0.1/","value":"fwd_secret123"}`)},
		"a forward by header":     {body: web(`{"use":"forward","hosts":["a.example.com"],"url":"https://b.example.com","value":"fwd_secret123","allow":[{"headers":{"X-A":"1"}}]}`)},
		"a denied forward host": {body: web(`{"use":"forward","hosts":["a.example.com"],"url":"https://b.example.com","value":"fwd_secret123"}`),
			set: func(f *fixture) { f.store.egress = agentstore.SandboxEgressPolicy{Deny: []string{"b.example.com"}} }},
		"an empty rule":        {body: web(`{"env":"T","hosts":["a.example.com"],"value":"value-0001","allow":[{}]}`)},
		"a dotted path":        {body: web(`{"env":"T","hosts":["a.example.com"],"value":"value-0001","allow":[{"paths":["/a/../b"]}]}`)},
		"a part wildcard":      {body: web(`{"env":"T","hosts":["a.example.com"],"value":"value-0001","allow":[{"paths":["/a*"]}]}`)},
		"rules with a value":   {body: web(`{"use":"rules","hosts":["a.example.com"],"value":"value-0001","allow":[{"methods":["GET"]}]}`)},
		"rules without a rule": {body: web(`{"use":"rules","hosts":["a.example.com"]}`)},
		"a stray url":          {body: web(`{"env":"T","hosts":["a.example.com"],"value":"value-0001","url":"https://b.example.com"}`)},
	} {
		f := credentialRulesFixture(t)
		if tc.set != nil {
			tc.set(f)
		}
		if code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", tc.body, "", nil); code/100 != 4 {
			t.Errorf("%s: create = %d, want a 4xx", name, code)
		}
		if len(f.store.sessions) != 0 {
			t.Errorf("%s: a session was admitted", name)
		}
	}
}

// Rules alone need no secret: the session gets a CA for the host and the
// proxy its rules, and nothing has a value or a placeholder to show.
func TestCreateWithHostRules(t *testing.T) {
	f := credentialRulesFixture(t)
	var sb api.Sandbox
	if code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", `{"preset":"codex","network":{"mode":"web","allow":["pypi.org","api.github.com"]},
	  "credentials":[{"use":"rules","hosts":["api.github.com"],"allow":[{"methods":["GET"]}]}]}`, "", &sb); code != http.StatusCreated {
		t.Fatalf("create = %d", code)
	}
	if v := sb.Credentials; len(v) != 1 || v[0].Use != "rules" || v[0].Placeholder != "" || v[0].Source != "" || len(v[0].Allow) != 1 {
		t.Fatalf("credentials = %+v", v)
	}
	_, sealed := openTestBlob(t, f.store.admitted.CredentialsSealed)
	if c := sealed.Credentials; len(c) != 2 || c[0].Requires != api.SandboxRequestRulesFeature || c[1].Use != "rules" ||
		c[1].Value != "" || len(c[1].ValueSealed) != 0 || sealed.CACertPEM == "" {
		t.Fatalf("sealed = %+v", c)
	}
	if got := f.store.admitted.EgressAllow; !slices.Equal(got, []string{"pypi.org", "api.github.com"}) && !slices.Equal(got, []string{"api.github.com", "pypi.org"}) {
		t.Errorf("allow = %v, want it unchanged", got)
	}
}

// Rules narrow a session, so they never open their host: a rule on the
// allow list would open every name below it too, which they do not guard.
func TestHostRulesNeverWidenTheAllowList(t *testing.T) {
	const rules = `{"use":"rules","hosts":["api.github.com"],"allow":[{"methods":["GET"]}]}`
	for name, tc := range map[string]struct {
		network, creds string
		ok             bool
	}{
		"not on the list":        {`"allow":["pypi.org"]`, rules, false},
		"only a name below":      {`"allow":["v1.api.github.com"]`, rules, false},
		"another port":           {`"allow":["api.github.com:22"]`, rules, false},
		"denied":                 {`"deny":["github.com"]`, rules, false},
		"under a parent":         {`"allow":["github.com"]`, rules, true},
		"no list":                {`"allow":[]`, rules, true},
		"wildcard, one below":    {`"allow":["a.github.com"]`, `{"use":"rules","hosts":["*.github.com"],"allow":[{"methods":["GET"]}]}`, true},
		"opened by a credential": {`"allow":["pypi.org"]`, rules + `,{"env":"T","hosts":["api.github.com"],"value":"secret-value"}`, true},
	} {
		t.Run(name, func(t *testing.T) {
			f := credentialRulesFixture(t)
			f.h.EgressPolicy, f.h.EgressAddressRules = true, true
			var raw json.RawMessage
			code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes",
				`{"preset":"codex","network":{"mode":"web",`+tc.network+`},"credentials":[`+tc.creds+`]}`, "", &raw)
			if ok := code == http.StatusCreated; ok != tc.ok {
				t.Fatalf("create = %d %s", code, raw)
			}
			if !tc.ok && !strings.Contains(string(raw), "request rules could never apply") {
				t.Errorf("refused for another reason: %s", raw)
			}
		})
	}
}

// A new allow list that leaves a ruled host out closes it.
func TestUpdateNetworkDoesNotReopenARuledHost(t *testing.T) {
	f := credentialRulesFixture(t)
	f.h.NetworkUpdate, f.h.EgressPolicy = true, true
	var sb api.Sandbox
	if code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", `{"preset":"codex","network":{"mode":"web","allow":["pypi.org","api.github.com"]},
	  "credentials":[{"use":"rules","hosts":["api.github.com"],"allow":[{"methods":["GET"]}]}]}`, "", &sb); code != http.StatusCreated {
		t.Fatalf("create = %d", code)
	}
	f.setState(t, sb.ID, agentstore.SandboxQueued, false)
	var got api.UpdateSandboxNetworkResponse
	if code := patchNetwork(t, f, sb.ID, `{"network":{"allow":["pypi.org"]}}`, &got); code != http.StatusOK || !slices.Equal(got.Network.Allow, []string{"pypi.org"}) {
		t.Fatalf("narrow = %d %+v", code, got)
	}
	if code := patchNetwork(t, f, sb.ID, `{"network":{"allow":["pypi.org","api.github.com"]}}`, &got); code != http.StatusOK {
		t.Fatalf("widen = %d %+v", code, got)
	}
	// Dropping the rules alone asks nothing: the list is the caller's own.
	if code := patchNetwork(t, f, sb.ID, `{"credentials":[]}`, &got); code != http.StatusOK || len(got.Credentials) != 0 {
		t.Fatalf("drop the rules = %d %+v", code, got)
	}
}
