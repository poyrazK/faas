package api_test

// adr: 20261224200000 §3-§6 — rule shapes the broker can decide exactly, and
// each use taking its own fields only.

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestValidSandboxRulePath(t *testing.T) {
	for p, want := range map[string]bool{
		"/": true, "/repos/acme/*/pulls": true, "/repos/acme/**": true, "/a/": true, "/a%20b": true,
		"": false, "repos": false, "/a//b": false, "/a/../b": false, "/a/%2e%2e/b": false, "/a/**/b": false,
		"/a*": false, "/a?x=1": false, "/a#b": false, "/a%zz": false, "/a%0ab": false, `/a\b`: false,
		"/" + strings.Repeat("a", api.SandboxCredentialRulePathMaxBytes): false,
	} {
		if got := api.ValidSandboxRulePath(p); got != want {
			t.Errorf("%q: valid = %v, want %v", p, got, want)
		}
	}
}

func TestValidateSandboxCredentialRules(t *testing.T) {
	ok := []api.SandboxCredentialRule{{Methods: []string{"GET", "POST"}, Paths: []string{"/v1/**"},
		Query: map[string]string{"org": "acme"}, Headers: map[string]string{"X-Team": "search"}}}
	if p := api.ValidateSandboxCredentialRules("allow", ok); p != nil {
		t.Fatalf("refused: %v", p.Detail)
	}
	for name, r := range map[string]api.SandboxCredentialRule{
		"empty":        {},
		"lower method": {Methods: []string{"get"}},
		"connect":      {Methods: []string{"CONNECT"}},
		"bad path":     {Paths: []string{"v1"}},
		"no parameter": {Query: map[string]string{"": "x"}},
		"host header":  {Headers: map[string]string{"host": "a.example.com"}},
		"too many":     {Paths: make([]string, api.SandboxCredentialRuleItemsMax+1)},
	} {
		if api.ValidateSandboxCredentialRules("allow", []api.SandboxCredentialRule{r}) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if api.ValidateSandboxCredentialRules("allow", make([]api.SandboxCredentialRule, api.SandboxCredentialRulesMax+1)) == nil {
		t.Error("too many rules: accepted")
	}
}

func TestValidateSandboxCredentialUses(t *testing.T) {
	const integration = "6f1f7b52-7f0e-4d0b-9a3e-1b2c3d4e5f60"
	secret := &api.SandboxCredentialSecret{Group: "ci", Key: "K"}
	for name, tc := range map[string]struct {
		c  api.SandboxCredential
		ok bool
	}{
		"npm":                   {api.SandboxCredential{Use: "npm", Secret: secret}, true},
		"npm own registry":      {api.SandboxCredential{Use: "npm", Secret: secret, Hosts: []string{"npm.example.com"}}, true},
		"npm wildcard":          {api.SandboxCredential{Use: "npm", Secret: secret, Hosts: []string{"*.example.com"}}, false},
		"npm with env":          {api.SandboxCredential{Use: "npm", Secret: secret, Env: "T"}, false},
		"model":                 {api.SandboxCredential{Use: "model", Secret: secret, Integration: integration}, true},
		"model without id":      {api.SandboxCredential{Use: "model", Secret: secret}, false},
		"model provider key":    {api.SandboxCredential{Use: "model", Value: "sk-provider-key", Integration: integration}, false},
		"forward":               {api.SandboxCredential{Use: "forward", Secret: secret, Hosts: []string{"api.example.com"}, URL: "https://proxy.example.net/in"}, true},
		"forward plain http":    {api.SandboxCredential{Use: "forward", Secret: secret, Hosts: []string{"api.example.com"}, URL: "http://proxy.example.net"}, false},
		"forward to an address": {api.SandboxCredential{Use: "forward", Secret: secret, Hosts: []string{"api.example.com"}, URL: "https://10.0.0.1"}, false},
		"forward by header": {api.SandboxCredential{Use: "forward", Secret: secret, Hosts: []string{"api.example.com"}, URL: "https://proxy.example.net",
			Allow: []api.SandboxCredentialRule{{Headers: map[string]string{"X-A": "b"}}}}, false},
		"rules": {api.SandboxCredential{Use: "rules", Hosts: []string{"api.example.com"}, Allow: []api.SandboxCredentialRule{{Methods: []string{"GET"}}}}, true},
		"rules with a value": {api.SandboxCredential{Use: "rules", Value: "value-0001", Hosts: []string{"api.example.com"},
			Allow: []api.SandboxCredentialRule{{Methods: []string{"GET"}}}}, false},
		"rules with a secret": {api.SandboxCredential{Use: "rules", Secret: secret, Hosts: []string{"api.example.com"},
			Allow: []api.SandboxCredentialRule{{Methods: []string{"GET"}}}}, false},
		"rules without a rule": {api.SandboxCredential{Use: "rules", Hosts: []string{"api.example.com"}}, false},
		"rules without a host": {api.SandboxCredential{Use: "rules", Allow: []api.SandboxCredentialRule{{Methods: []string{"GET"}}}}, false},
		"url without forward":  {api.SandboxCredential{Env: "T", Secret: secret, Hosts: []string{"api.example.com"}, URL: "https://proxy.example.net"}, false},
	} {
		p := api.ValidateSandboxCredentials([]api.SandboxCredential{tc.c.WithDefaults()})
		if (p == nil) != tc.ok {
			t.Errorf("%s: problem = %v, want accepted %v", name, p, tc.ok)
		}
	}
}

// The docs show customers this computation: it must not change.
func TestSandboxForwardSignature(t *testing.T) {
	got := api.SandboxForwardSignature("forward-key-1", "id-1", "1766836800", "sb-1", "POST", "https://api.stripe.com/v1/refunds?x=1")
	if want := "v1=3fdc8b19cab37a989ae806ea4a6a0b2f99c996eebeea66549bdcf21345fb90af"; got != want {
		t.Errorf("signature = %s, want %s", got, want)
	}
}
