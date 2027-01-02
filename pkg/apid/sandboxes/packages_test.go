// adr: 20270101150000 §5–§6 — package rules: a session gets the account's
// with its own on top, which can only be stricter; they are sealed with a CA
// for the registries and a marker an older node refuses, with or without
// credentials, on every plan; a live update keeps them.
package sandboxes_test

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/packagefirewall"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func (f *fakeStore) SandboxPackagePolicy(context.Context, string) (api.SandboxPackages, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.packages, nil
}

func (f *fakeStore) PutSandboxPackagePolicy(_ context.Context, _ string, p api.SandboxPackages) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.packages = p
	return nil
}

func packageFixture(t *testing.T) *fixture {
	t.Helper()
	f := credentialFixture(t)
	f.h.PackageRules, f.h.NetworkUpdate = true, true
	return f
}

func (f *fixture) createPackages(t *testing.T, acct state.Account, body string, out any) int {
	t.Helper()
	return f.call(t, f.h.Create, acct, http.MethodPost, "/v1/sandboxes", body, "", out)
}

// sealedRules are the rules in blob, and its CA's hosts.
func sealedRules(t *testing.T, blob []byte) (*api.SandboxPackages, api.SandboxCredentialsSealed, []string) {
	t.Helper()
	_, sealed := openTestBlob(t, blob)
	block, _ := pem.Decode([]byte(sealed.CACertPEM))
	if block == nil {
		t.Fatal("no CA")
	}
	ca, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	return sealed.Packages, sealed, ca.PermittedDNSDomains
}

func TestPackageRulesWithoutCredentials(t *testing.T) {
	f := packageFixture(t)
	f.h.Credentials = false // Package rules need neither the switch nor a paid plan.
	f.store.packages = api.SandboxPackages{Malware: "report", MinAgeDays: 3, AgeExempt: []string{"npm:@acme/ui"}, Deny: []string{"npm:left-pad"}}
	var sb api.Sandbox
	if code := f.createPackages(t, free(), `{"preset":"codex","packages":{"malware":"block","min_age_days":7,"deny":["pypi:Example_Pkg@1.2","npm:left-pad"]}}`, &sb); code != http.StatusCreated {
		t.Fatalf("create = %d", code)
	}
	want := &api.SandboxPackages{Malware: "block", MinAgeDays: 7, AgeExempt: []string{"npm:@acme/ui"}, Deny: []string{"npm:left-pad", "pypi:example-pkg@1.2"}}
	if !reflect.DeepEqual(sb.Packages, want) || len(sb.Credentials) != 0 {
		t.Fatalf("session = %+v %+v", sb.Packages, sb.Credentials)
	}
	rules, sealed, hosts := sealedRules(t, f.store.admitted.CredentialsSealed)
	if !reflect.DeepEqual(rules, want) || !slices.Equal(hosts, packagefirewall.Hosts()) {
		t.Fatalf("sealed = %+v for %v", rules, hosts)
	}
	if c := sealed.Credentials; len(c) != 1 || c[0].Requires != api.SandboxPackageRulesFeature {
		t.Fatalf("an older node would take the set: %+v", c)
	}
}

func TestPackageRulesBesideCredentials(t *testing.T) {
	f := packageFixture(t)
	f.h.CredentialRules = true
	body := `{"preset":"codex","network":{"mode":"web"},"packages":{"malware":"block"},"credentials":[
	  {"env":"T","hosts":["api.example.com"],"value":"value-0001","allow":[{"methods":["GET"]}]}]}`
	if code := f.createPackages(t, pro(), body, nil); code != http.StatusCreated {
		t.Fatalf("create = %d", code)
	}
	_, sealed, hosts := sealedRules(t, f.store.admitted.CredentialsSealed)
	if !slices.Contains(hosts, "api.example.com") || !slices.Contains(hosts, "registry.npmjs.org") {
		t.Fatalf("CA hosts = %v", hosts)
	}
	c := sealed.Credentials
	if len(c) != 3 || c[0].Requires != api.SandboxPackageRulesFeature || c[1].Requires != api.SandboxRequestRulesFeature || c[2].Env != "T" {
		t.Fatalf("sealed = %+v", c)
	}
}

func TestPackageRulesOnlyGetStricter(t *testing.T) {
	account := api.SandboxPackages{Malware: "block", MinAgeDays: 3, AgeExempt: []string{"npm:a"}}
	for name, tc := range map[string]struct {
		account  api.SandboxPackages
		fallback string
		body     string
		want     *api.SandboxPackages // nil refuses
	}{
		"the account's alone":         {account: account, body: `{}`, want: &account},
		"weaker malware":              {account: account, body: `{"malware":"report"}`},
		"younger":                     {account: account, body: `{"min_age_days":2}`},
		"another exemption":           {account: account, body: `{"age_exempt":["npm:b"]}`},
		"exempt without an age rule":  {body: `{"malware":"block","age_exempt":["npm:b"]}`},
		"a bad package":               {body: `{"deny":["left-pad"]}`},
		"a bad mode":                  {body: `{"malware":"on"}`},
		"too old":                     {body: `{"min_age_days":91}`},
		"own age and exemption":       {body: `{"min_age_days":3,"age_exempt":["npm:b"]}`, want: &api.SandboxPackages{Malware: "off", MinAgeDays: 3, AgeExempt: []string{"npm:b"}}},
		"the platform default":        {fallback: "report", body: `{}`, want: &api.SandboxPackages{Malware: "report"}},
		"below the platform default":  {fallback: "block", body: `{"malware":"off","min_age_days":1}`, want: &api.SandboxPackages{Malware: "off", MinAgeDays: 1}},
		"the account opted out":       {fallback: "block", account: api.SandboxPackages{Malware: "off", MinAgeDays: 2}, body: `{}`, want: &api.SandboxPackages{Malware: "off", MinAgeDays: 2}},
		"stricter than an opt-out":    {account: api.SandboxPackages{Malware: "off"}, body: `{"malware":"block"}`, want: &api.SandboxPackages{Malware: "block"}},
		"a Python name is normalized": {body: `{"deny":["pypi:A_b","pypi:a-b"]}`, want: &api.SandboxPackages{Malware: "off", Deny: []string{"pypi:a-b"}}},
	} {
		f := packageFixture(t)
		f.store.packages, f.h.PackageMalwareDefault = tc.account, tc.fallback
		var sb api.Sandbox
		code := f.createPackages(t, pro(), `{"preset":"codex","network":{"mode":"web"},"packages":`+tc.body+`}`, &sb)
		if (code == http.StatusCreated) != (tc.want != nil) || tc.want == nil && len(f.store.sessions) != 0 {
			t.Errorf("%s: create = %d", name, code)
		}
		if tc.want != nil && (sb.Packages == nil || sb.Packages.Malware != tc.want.Malware || sb.Packages.MinAgeDays != tc.want.MinAgeDays ||
			!slices.Equal(sb.Packages.AgeExempt, tc.want.AgeExempt) || !slices.Equal(sb.Packages.Deny, tc.want.Deny)) {
			t.Errorf("%s: %+v, want %+v", name, sb.Packages, tc.want)
		}
	}
}

func TestPackageRulesLeaveOtherSessionsAlone(t *testing.T) {
	for name, tc := range map[string]struct {
		set  func(f *fixture)
		body string
		code int
	}{
		"no rules anywhere":              {body: `{"preset":"codex","network":{"mode":"web"}}`, code: http.StatusCreated},
		"no network":                     {set: func(f *fixture) { f.store.packages.Malware = "block" }, body: `{"preset":"codex","network":{"mode":"none"}}`, code: http.StatusCreated},
		"rules without a network":        {body: `{"preset":"codex","network":{"mode":"none"},"packages":{"malware":"block"}}`, code: http.StatusUnprocessableEntity},
		"the switch is off":              {set: func(f *fixture) { f.h.PackageRules, f.store.packages.Malware = false, "block" }, body: `{"preset":"codex"}`, code: http.StatusCreated},
		"asked with the switch off":      {set: func(f *fixture) { f.h.PackageRules = false }, body: `{"preset":"codex","packages":{"malware":"block"}}`, code: http.StatusUnprocessableEntity},
		"the default skips Docker hosts": {set: func(f *fixture) { f.h.PackageMalwareDefault, f.h.Docker = "block", true }, body: `{"preset":"codex","network":{"mode":"web"},"docker":true,"ram_mb":2048}`, code: http.StatusCreated},
	} {
		f := packageFixture(t)
		if tc.set != nil {
			tc.set(f)
		}
		var raw struct {
			Packages *api.SandboxPackages `json:"packages"`
			Detail   string               `json:"detail"`
		}
		code := f.createPackages(t, pro(), tc.body, &raw)
		if code != tc.code && (tc.code < 400 || code < 400) {
			t.Errorf("%s: create = %d %s", name, code, raw.Detail)
		}
		if raw.Packages != nil || len(f.store.admitted.CredentialsSealed) != 0 {
			t.Errorf("%s: the session has rules %+v", name, raw.Packages)
		}
	}
}

// An agent's own sandbox takes the account's rules too: nobody watches what
// it installs.
func TestPackageRulesReachAgentSessions(t *testing.T) {
	f := packageFixture(t)
	f.store.packages.Malware = "block"
	_, _, prob := f.h.AdmitExecSession(context.Background(), pro(), agentstore.ExecOpen{Network: "web"}, agentstore.SandboxTaskCall{})
	if prob != nil {
		t.Fatal(prob)
	}
	if p, _, _ := sealedRules(t, f.store.admitted.CredentialsSealed); p == nil || p.Malware != "block" {
		t.Fatalf("rules = %+v", p)
	}
}

func TestPackageRulesLiveUpdate(t *testing.T) {
	f := packageFixture(t)
	var sb api.Sandbox
	if code := f.createPackages(t, pro(), `{"preset":"codex","network":{"mode":"web"},"packages":{"malware":"block"}}`, &sb); code != http.StatusCreated {
		t.Fatalf("create = %d", code)
	}
	f.setState(t, sb.ID, agentstore.SandboxQueued, false)
	update := func(body string) (int, api.UpdateSandboxNetworkResponse) {
		t.Helper()
		f.store.change = agentstore.SandboxNetworkChange{}
		var out api.UpdateSandboxNetworkResponse
		code := patchNetwork(t, f, sb.ID, body, &out)
		return code, out
	}
	// New credentials are a new set, which must not lose the rules.
	code, out := update(`{"credentials":[{"env":"T","hosts":["api.example.com"],"value":"value-0001"}]}`)
	if p, _, _ := sealedRules(t, f.store.change.CredentialsSealed); code != http.StatusOK || p == nil || p.Malware != "block" || out.Packages == nil {
		t.Fatalf("credentials = %d, rules %+v, answer %+v", code, p, out.Packages)
	}
	// Rules alone would drop the credentials, whose values apid cannot read.
	if code, _ = update(`{"packages":{"min_age_days":3}}`); code != http.StatusBadRequest {
		t.Fatalf("rules without the credentials = %d", code)
	}
	// Without credentials the rules stay.
	if code, _ = update(`{"credentials":[]}`); code != http.StatusOK {
		t.Fatalf("clear = %d", code)
	}
	if p, _, _ := sealedRules(t, f.store.change.CredentialsSealed); p == nil || p.Malware != "block" {
		t.Fatalf("rules after the clear = %+v", p)
	}
	code, out = update(`{"packages":{"min_age_days":3}}`)
	if code != http.StatusOK || out.Packages == nil || out.Packages.MinAgeDays != 3 || out.Packages.Malware != "off" {
		t.Fatalf("new rules = %d %+v", code, out.Packages)
	}
	// A change of the domain rules leaves the set alone.
	if code, out = update(`{"network":{"allow":["pypi.org"]}}`); code != http.StatusOK || f.store.change.ReplaceCredentials || out.Packages == nil {
		t.Fatalf("domains = %d %+v", code, out.Packages)
	}
	if code, out = update(`{"packages":{}}`); code != http.StatusOK || out.Packages != nil || len(f.store.change.CredentialsSealed) != 0 {
		t.Fatalf("no rules = %d %+v", code, out.Packages)
	}
}

// A change of a Docker session's rules leaves out the platform's default, as
// its create did: the containers do not trust the session's CA.
func TestPackageRulesUpdateOfADockerSession(t *testing.T) {
	f := packageFixture(t)
	f.h.PackageMalwareDefault, f.h.Docker = "block", true
	var sb api.Sandbox
	if code := f.createPackages(t, pro(), `{"preset":"codex","network":{"mode":"web"},"docker":true,"ram_mb":2048}`, &sb); code != http.StatusCreated || sb.Packages != nil {
		t.Fatalf("create = %d %+v", code, sb.Packages)
	}
	f.setState(t, sb.ID, agentstore.SandboxQueued, false)
	for body, want := range map[string]string{`{"packages":{}}`: "", `{"packages":{"min_age_days":3}}`: "off"} {
		var out api.UpdateSandboxNetworkResponse
		code := patchNetwork(t, f, sb.ID, body, &out)
		if code != http.StatusOK || (out.Packages == nil) != (want == "") || out.Packages != nil && out.Packages.Malware != want {
			t.Errorf("%s = %d %+v", body, code, out.Packages)
		}
	}
}

func TestPackagePolicy(t *testing.T) {
	f := packageFixture(t)
	f.h.PackageMalwareDefault = "report"
	put := func(body string, out any) int {
		return f.call(t, f.h.PutPackagePolicy, free(), http.MethodPut, "/v1/sandbox-package-policy", body, "", out)
	}
	var got api.SandboxPackagePolicy
	if code := put(`{"min_age_days":3,"age_exempt":["pypi:B_c","npm:a"]}`, &got); code != http.StatusOK || got.Malware != "" ||
		got.Effective.Malware != "report" || !slices.Equal(got.AgeExempt, []string{"npm:a", "pypi:b-c"}) {
		t.Fatalf("put = %d %+v", code, got)
	}
	if !slices.Contains(f.audits, "sandbox.package_policy.updated") {
		t.Fatalf("audits = %v", f.audits)
	}
	for _, body := range []string{`{"age_exempt":["npm:a"]}`, `{"malware":"on"}`, `{"min_age_days":-1}`, `{"deny":["a"]}`, `{"other":1}`} {
		if code := put(body, nil); code < 400 {
			t.Errorf("%s = %d", body, code)
		}
	}
	got = api.SandboxPackagePolicy{}
	if code := f.call(t, f.h.GetPackagePolicy, free(), http.MethodGet, "/v1/sandbox-package-policy", "", "", &got); code != http.StatusOK || got.MinAgeDays != 3 {
		t.Fatalf("get = %d %+v", code, got)
	}
	f.h.PackageRules = false
	var p api.Problem
	if code := put(`{"malware":"block"}`, &p); code < 400 || !strings.Contains(p.Detail, "not on") {
		t.Fatalf("switch off = %d %+v", code, p)
	}
}
