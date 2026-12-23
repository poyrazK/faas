// adr: 20261208174206 §1–§2, §4–§7 — a create with credentials needs the
// switch and a web or registries network; each credential gets a fresh
// placeholder, the response and the store never hold a value, the sealed
// blob carries the values and a CA constrained to the credential hosts,
// group sources are sealed by secretd's sealer, and credential hosts join
// the session's allow list without widening the account's.
package sandboxes_test

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// openTestBlob undoes the test sealer: namespace|plain.
func openTestBlob(t *testing.T, blob []byte) (string, api.SandboxCredentialsSealed) {
	t.Helper()
	ns, plain, ok := strings.Cut(string(blob), "|")
	if !ok {
		t.Fatalf("blob %q", blob)
	}
	var out api.SandboxCredentialsSealed
	if err := json.Unmarshal([]byte(plain), &out); err != nil {
		t.Fatal(err)
	}
	return ns, out
}

func credentialFixture(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t)
	f.h.WebNetwork, f.h.EgressPolicy, f.h.Credentials = true, true, true
	f.h.SealCredentials = func(namespace string, plain []byte) ([]byte, error) {
		return append([]byte(namespace+"|"), plain...), nil
	}
	return f
}

func TestCreateWithInlineCredentials(t *testing.T) {
	f := credentialFixture(t)
	body := `{"preset":"codex","network":{"mode":"web"},"credentials":[
	  {"env":"GITHUB_TOKEN","hosts":["github.com","api.github.com"],"value":"ghp_secret123"},
	  {"env":"SVC_KEY","hosts":["*.svc.example.net"],"value":"svc-secret","headers":["X-Api-Key"],"query":["key"]}]}`
	var sb api.Sandbox
	raw := &json.RawMessage{}
	if code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", body, "", raw); code != http.StatusCreated {
		t.Fatalf("create = %d %s", code, *raw)
	}
	if strings.Contains(string(*raw), "ghp_secret123") || strings.Contains(string(*raw), "svc-secret") {
		t.Fatalf("the response carried a value: %s", *raw)
	}
	if err := json.Unmarshal(*raw, &sb); err != nil {
		t.Fatal(err)
	}
	if len(sb.Credentials) != 2 || sb.Credentials[0].Env != "GITHUB_TOKEN" || sb.Credentials[0].Source != api.SandboxCredentialSourceInline ||
		!api.ValidSandboxCredentialPlaceholder(sb.Credentials[0].Placeholder) || sb.Credentials[0].Placeholder == sb.Credentials[1].Placeholder {
		t.Fatalf("credentials = %+v", sb.Credentials)
	}
	a := f.store.admitted
	if a.CredentialsSet == "" || len(a.CredentialsSealed) == 0 {
		t.Fatalf("admission = %+v", a)
	}
	ns, sealed := openTestBlob(t, a.CredentialsSealed)
	if ns != api.SandboxCredentialsNamespace(a.CredentialsSet) {
		t.Fatalf("namespace = %q", ns)
	}
	if len(sealed.Credentials) != 2 || sealed.Credentials[0].Value != "ghp_secret123" ||
		sealed.Credentials[0].Placeholder != sb.Credentials[0].Placeholder || sealed.Credentials[1].Headers[0] != "X-Api-Key" {
		t.Fatalf("sealed = %+v", sealed.Credentials)
	}
	block, _ := pem.Decode([]byte(sealed.CACertPEM))
	ca, err := x509.ParseCertificate(block.Bytes)
	if err != nil || !ca.IsCA || !slices.Equal(ca.PermittedDNSDomains, []string{"api.github.com", "github.com", "svc.example.net"}) {
		t.Fatalf("CA = %v %v", ca.PermittedDNSDomains, err)
	}
	if !strings.Contains(sealed.CAKeyPEM, "PRIVATE KEY") {
		t.Fatal("the CA key is not sealed with the values")
	}
}

func TestCreateCredentialsRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		body string
		off  bool
	}{
		"switch off":            {off: true, body: `{"preset":"codex","network":{"mode":"web"},"credentials":[{"env":"T","hosts":["a.example.com"],"value":"value-0001"}]}`},
		"no network":            {body: `{"preset":"codex","network":{"mode":"none"},"credentials":[{"env":"T","hosts":["a.example.com"],"value":"value-0001"}]}`},
		"header injection":      {body: `{"preset":"codex","network":{"mode":"web"},"credentials":[{"env":"T","hosts":["a.example.com"],"value":"v\r\nX: 1"}]}`},
		"no hosts":              {body: `{"preset":"codex","network":{"mode":"web"},"credentials":[{"env":"T","hosts":[],"value":"value-0001"}]}`},
		"an address host":       {body: `{"preset":"codex","network":{"mode":"web"},"credentials":[{"env":"T","hosts":["10.0.0.1"],"value":"value-0001"}]}`},
		"both sources":          {body: `{"preset":"codex","network":{"mode":"web"},"credentials":[{"env":"T","hosts":["a.example.com"],"value":"value-0001","secret":{"group":"g","key":"K"}}]}`},
		"platform variable":     {body: `{"preset":"codex","network":{"mode":"web"},"credentials":[{"env":"NODE_EXTRA_CA_CERTS","hosts":["a.example.com"],"value":"value-0001"}]}`},
		"repeated variable":     {body: `{"preset":"codex","network":{"mode":"web"},"credentials":[{"env":"T","hosts":["a.example.com"],"value":"value-0001"},{"env":"T","hosts":["b.example.com"],"value":"value-0002"}]}`},
		"group without secretd": {body: `{"preset":"codex","network":{"mode":"web"},"credentials":[{"env":"T","hosts":["a.example.com"],"secret":{"group":"ci","key":"T"}}]}`},
	} {
		f := credentialFixture(t)
		f.h.Credentials = !tc.off
		if code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", tc.body, "", nil); code < 400 {
			t.Errorf("%s: create = %d", name, code)
		}
		if len(f.store.sessions) != 0 {
			t.Errorf("%s: a session was admitted", name)
		}
	}
}

func TestCreateWithGroupCredential(t *testing.T) {
	f := credentialFixture(t)
	var gotGroup, gotKey, gotSet string
	f.h.SealGroupCredential = func(_ context.Context, _ state.Account, group, key, set, by string) ([]byte, *api.Problem) {
		gotGroup, gotKey, gotSet = group, key, set
		if by == "" {
			t.Error("no creator for secretd's record")
		}
		return []byte("sealed-by-secretd"), nil
	}
	var sb api.Sandbox
	if code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes",
		`{"preset":"codex","network":{"mode":"registries"},"credentials":[{"env":"GITHUB_TOKEN","hosts":["github.com"],"secret":{"group":"ci","key":"GITHUB_TOKEN"}}]}`,
		"", &sb); code != http.StatusCreated {
		t.Fatalf("create = %d", code)
	}
	if sb.Credentials[0].Source != "ci/GITHUB_TOKEN" || gotGroup != "ci" || gotKey != "GITHUB_TOKEN" ||
		gotSet != f.store.admitted.CredentialsSet {
		t.Fatalf("source %q, sealer got %q %q %q", sb.Credentials[0].Source, gotGroup, gotKey, gotSet)
	}
	_, sealed := openTestBlob(t, f.store.admitted.CredentialsSealed)
	if sealed.Credentials[0].Value != "" || string(sealed.Credentials[0].ValueSealed) != "sealed-by-secretd" {
		t.Fatalf("sealed = %+v", sealed.Credentials[0])
	}
	f.h.SealGroupCredential = func(context.Context, state.Account, string, string, string, string) ([]byte, *api.Problem) {
		return nil, api.NewProblem(http.StatusNotFound, "secret_group_value_not_found", "Secret group value not found", "no such value")
	}
	if code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes",
		`{"preset":"codex","network":{"mode":"web"},"credentials":[{"env":"T","hosts":["github.com"],"secret":{"group":"ci","key":"NOPE"}}]}`,
		"", nil); code != http.StatusNotFound {
		t.Fatalf("a missing group value = %d", code)
	}
}

func TestCredentialHostsJoinTheAllowListWithoutWideningIt(t *testing.T) {
	f := credentialFixture(t)
	f.store.egress = agentstore.SandboxEgressPolicy{Allow: []string{"example.com"}, Deny: []string{"admin.example.com"}}
	var sb api.Sandbox
	if code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes",
		`{"preset":"codex","network":{"mode":"web","allow":["docs.example.com"]},"credentials":[{"env":"T","hosts":["api.example.com","*.svc.example.com"],"value":"value-0001"}]}`,
		"", &sb); code != http.StatusCreated {
		t.Fatalf("create = %d", code)
	}
	if want := []string{"api.example.com", "docs.example.com", "svc.example.com"}; !slices.Equal(sb.Network.Allow, want) {
		t.Fatalf("allow = %v, want %v", sb.Network.Allow, want)
	}
	for name, body := range map[string]string{
		"outside the account's allow": `{"preset":"codex","network":{"mode":"web"},"credentials":[{"env":"T","hosts":["api.github.com"],"value":"value-0001"}]}`,
		"denied host":                 `{"preset":"codex","network":{"mode":"web"},"credentials":[{"env":"T","hosts":["admin.example.com"],"value":"value-0001"}]}`,
	} {
		if code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", body, "", nil); code < 400 {
			t.Errorf("%s: create = %d", name, code)
		}
	}
}

var _ sandboxes.GroupCredentialSealer = nil

// adr: 20261208174206 §8 — gregale_sandbox's credentials are secret group
// values whose hosts an explicit account allow rule covers, and they imply
// network web.
func TestExecSessionCredentialsNeedAnAllowRule(t *testing.T) {
	f := credentialFixture(t)
	seals := 0
	f.h.SealGroupCredential = func(context.Context, state.Account, string, string, string, string) ([]byte, *api.Problem) {
		seals++
		return []byte("sealed-by-secretd"), nil
	}
	call := agentstore.SandboxTaskCall{EndpointID: "ep-1", ThreadID: "t-1", ToolCallID: "call_1", IssuedAt: f.now}
	group := api.SandboxCredential{Env: "T", Hosts: []string{"api.example.com"}, Secret: &api.SandboxCredentialSecret{Group: "ai", Key: "K"}}
	inline := api.SandboxCredential{Env: "T", Hosts: []string{"api.example.com"}, Value: "value-0001"}
	ctx := context.Background()
	if _, _, p := f.h.AdmitExecSession(ctx, pro(), agentstore.ExecOpen{Credentials: []api.SandboxCredential{group}}, call); p == nil {
		t.Fatal("an account without allow rules let an agent choose a credential host")
	}
	f.store.egress = agentstore.SandboxEgressPolicy{Allow: []string{"example.com"}}
	if _, _, p := f.h.AdmitExecSession(ctx, pro(), agentstore.ExecOpen{Credentials: []api.SandboxCredential{inline}}, call); p == nil {
		t.Fatal("an agent gave a value inline")
	}
	if len(f.store.sessions) != 0 {
		t.Fatalf("a refused open created %d sessions", len(f.store.sessions))
	}
	if _, _, p := f.h.AdmitExecSession(ctx, pro(), agentstore.ExecOpen{Credentials: []api.SandboxCredential{group}}, call); p != nil {
		t.Fatalf("open = %+v", p)
	}
	if a := f.store.admitted; a.NetworkMode != api.SandboxNetworkWeb || len(a.Credentials) != 1 || a.Credentials[0].Source != "ai/K" {
		t.Fatalf("admitted network %q, credentials %+v", a.NetworkMode, a.Credentials)
	}
	// A retried call finds its session; secretd seals nothing again.
	before := seals
	if _, existing, p := f.h.AdmitExecSession(ctx, pro(), agentstore.ExecOpen{Credentials: []api.SandboxCredential{group}}, call); p != nil || !existing {
		t.Fatalf("retried open = existing %v, %+v", existing, p)
	}
	if seals != before {
		t.Fatalf("a retried open sealed %d values again", seals-before)
	}
}

// adr: 20261208174206 §4 — a session's secret group credentials need what
// linking a group needs: a personal key with secrets:write (or admin), or a
// dashboard session. Organization and app keys are refused.
func TestGroupCredentialsNeedSecretsWrite(t *testing.T) {
	f := credentialFixture(t)
	f.h.SealGroupCredential = func(context.Context, state.Account, string, string, string, string) ([]byte, *api.Problem) {
		return []byte("sealed-by-secretd"), nil
	}
	owner, other := account, "another-account"
	f.h.Orgs = personalOrgs{"personal-mine": {ID: "personal-mine", Personal: true, PersonalOwnerAccountID: &owner},
		"personal-theirs": {ID: "personal-theirs", Personal: true, PersonalOwnerAccountID: &other},
		"org-1":           {ID: "org-1"}}
	body := `{"preset":"codex","network":{"mode":"web"},"credentials":[{"env":"T","hosts":["github.com"],"secret":{"group":"ci","key":"K"}}]}`
	inline := `{"preset":"codex","network":{"mode":"web"},"credentials":[{"env":"T","hosts":["github.com"],"value":"value-0001"}]}`
	for name, tc := range map[string]struct {
		key  *state.APIKey
		body string
		want int
	}{
		"dashboard session": {nil, body, http.StatusCreated},
		"secrets:write key": {&state.APIKey{ID: "k1", Scopes: []string{api.ScopeSecretsWrite}}, body, http.StatusCreated},
		"admin key":         {&state.APIKey{ID: "k2", Scopes: []string{api.ScopeAdmin}}, body, http.StatusCreated},
		"sandboxes key":     {&state.APIKey{ID: "k3", Scopes: []string{"sandboxes:write"}}, body, http.StatusForbidden},
		"organization key":  {&state.APIKey{ID: "k4", OrgID: "org-1", Scopes: []string{api.ScopeAdmin}}, body, http.StatusForbidden},
		// POST /v1/keys binds every key to the holder's personal organization.
		"personal organization key":         {&state.APIKey{ID: "k6", OrgID: "personal-mine", Scopes: []string{api.ScopeSecretsWrite}}, body, http.StatusCreated},
		"personal organization, no scope":   {&state.APIKey{ID: "k7", OrgID: "personal-mine", Scopes: []string{"sandboxes:write"}}, body, http.StatusForbidden},
		"another person's organization key": {&state.APIKey{ID: "k8", OrgID: "personal-theirs", Scopes: []string{api.ScopeAdmin}}, body, http.StatusForbidden},
		"unknown organization key":          {&state.APIKey{ID: "k9", OrgID: "org-gone", Scopes: []string{api.ScopeAdmin}}, body, http.StatusForbidden},
		// A store failure is retryable, not a permission refusal.
		"organization lookup fails": {&state.APIKey{ID: "k11", OrgID: orgLookupFails, Scopes: []string{api.ScopeSecretsWrite}}, body, http.StatusServiceUnavailable},
		"app key":                   {&state.APIKey{ID: "k10", AppID: "app-1", OrgID: "personal-mine", Scopes: []string{api.ScopeAdmin}}, body, http.StatusForbidden},
		"sandboxes key and inline":  {&state.APIKey{ID: "k5", Scopes: []string{"sandboxes:write"}}, inline, http.StatusCreated},
	} {
		r := httptest.NewRequest(http.MethodPost, "/v1/sandboxes", strings.NewReader(tc.body))
		r = r.WithContext(middleware.WithPrincipal(r.Context(), pro(), tc.key, nil))
		w := httptest.NewRecorder()
		f.h.Create(w, r, pro())
		if w.Code != tc.want {
			t.Errorf("%s: create = %d, want %d (%s)", name, w.Code, tc.want, w.Body.String())
		}
	}
}

// personalOrgs resolves organizations by ID for the key checks; the other
// lookups find nothing.
type personalOrgs map[string]state.Org

func (o personalOrgs) OrgByID(_ context.Context, id string) (state.Org, error) {
	if id == orgLookupFails {
		return state.Org{}, errors.New("pool exhausted")
	}
	org, ok := o[id]
	if !ok {
		return state.Org{}, state.ErrNotFound
	}
	return org, nil
}

// orgLookupFails is the organization ID whose lookup fails with a store error.
const orgLookupFails = "org-store-down"

func (personalOrgs) OrgBySlug(context.Context, string) (state.Org, error) {
	return state.Org{}, state.ErrNotFound
}

func (personalOrgs) OrgMemberByAccount(context.Context, string, string) (state.OrgMembership, error) {
	return state.OrgMembership{}, state.ErrNotFound
}

func (personalOrgs) OrgAccessSnapshot(context.Context, string, string) (state.OrgAccessSnapshot, error) {
	return state.OrgAccessSnapshot{}, state.ErrNotFound
}
