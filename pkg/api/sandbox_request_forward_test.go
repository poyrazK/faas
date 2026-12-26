// adr: 20261226014200 §5 — forward rules name an https endpoint and a secret,
// and the signature is the one the docs give.
package api_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestForwardRuleValidation(t *testing.T) {
	rule := func(url, group, key string) api.SandboxRequestRule {
		return api.SandboxRequestRule{Hosts: []string{"api.example.com"}, Action: api.SandboxRequestForward,
			Forward: &api.SandboxRequestForwardTo{URL: url, Secret: api.SandboxCredentialSecret{Group: group, Key: key}}}
	}
	for _, url := range []string{"https://hook.example.com", "https://hook.example.com:8443/in?team=a"} {
		if prob := api.ValidateSandboxRequestRules([]api.SandboxRequestRule{rule(url, "ci", "HOOK")}, 20); prob != nil {
			t.Errorf("%s: %s", url, prob.Detail)
		}
	}
	bad := map[string]api.SandboxRequestRule{
		"no endpoint":  {Hosts: []string{"api.example.com"}, Action: api.SandboxRequestForward},
		"wrong action": rule("https://hook.example.com", "ci", "HOOK"),
		"headers":      rule("https://hook.example.com", "ci", "HOOK"),
		"no secret":    rule("https://hook.example.com", "", ""),
	}
	r := bad["wrong action"]
	r.Action = api.SandboxRequestBlock
	bad["wrong action"] = r
	r = bad["headers"]
	r.SetHeaders = map[string]string{"X-A": "b"}
	bad["headers"] = r
	for _, url := range []string{"", "http://hook.example.com", "https://10.0.0.1/", "https://[::1]/", "https://localhost/", "https://u:p@hook.example.com/",
		"https://hook.example.com/#a", "https://*.example.com/", "https://hook.example.com:25/", "https://hook.example.com:99999/",
		"https://hook.example.com/a\nb", "https://hook.example.com/" + strings.Repeat("a", api.SandboxRequestForwardURLMaxBytes)} {
		bad["url "+url] = rule(url, "ci", "HOOK")
	}
	for name, r := range bad {
		if api.ValidateSandboxRequestRules([]api.SandboxRequestRule{r}, 20) == nil {
			t.Errorf("%.60s: accepted", name)
		}
	}
	var many []api.SandboxRequestRule
	for i := range api.SandboxRequestForwardKeysMax + 1 {
		many = append(many, rule("https://hook.example.com", "ci", fmt.Sprintf("K%d", i)))
	}
	if api.ValidateSandboxRequestRules(many[1:], 20) != nil || api.ValidateSandboxRequestRules(many, 20) == nil {
		t.Error("the cap on different secrets does not hold")
	}
}

func TestSandboxForwardSignature(t *testing.T) {
	// printf 'v1\nid-1\n1700000000\nsb-1\nPOST\nhttps://api.example.com/x?y=1' | openssl dgst -sha256 -hmac hook-secret-1
	got := api.SandboxForwardSignature("hook-secret-1", "id-1", "1700000000", "sb-1", "POST", "https://api.example.com/x?y=1")
	if got != "v1=834197cca75d686f27673f7506a6590e346bf19e7026c8e010c665355e5361f9" {
		t.Errorf("signature = %s", got)
	}
}
