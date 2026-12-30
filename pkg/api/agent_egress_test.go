package api

import (
	"slices"
	"strings"
	"testing"
)

// adr: 20261226200000 §6 — an agent reaches the names it lists and the hosts
// of its secrets, and nothing else.
func TestAgentEgressRules(t *testing.T) {
	e := &AgentEgress{Allow: []string{"b.example.com", "a.example.com", "a.example.com"}, Secrets: []AgentSecret{
		{Env: "Z_KEY", From: SandboxCredentialSecret{Group: "pay", Key: "Z"}, Hosts: []string{"*.z.example.com"}},
		{Env: "A_KEY", From: SandboxCredentialSecret{Group: "pay", Key: "A"}, TestFrom: &SandboxCredentialSecret{Group: "pay-test", Key: "A"}, Hosts: []string{"a.example.com"}}}}
	if err := e.Validate(); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(e.AllowRules(), " "); got != "a.example.com b.example.com z.example.com" {
		t.Errorf("rules = %s", got)
	}
	if e.Secrets[0].Env != "A_KEY" || len(e.Groups()) != 3 {
		t.Errorf("secrets %+v, groups %v", e.Secrets, e.Groups())
	}
	var none *AgentEgress
	if none.AllowRules() != nil || none.Groups() != nil {
		t.Error("an agent without settings has a network")
	}
}

func TestAgentEgressRefuses(t *testing.T) {
	from := SandboxCredentialSecret{Group: "pay", Key: "K"}
	for want, e := range map[string]AgentEgress{
		"network.allow":             {Allow: []string{"10.0.0.1"}},
		`"localhost" must be`:       {Allow: []string{"localhost"}},
		"network.allow has":         {Allow: slices.Repeat([]string{"a.example.com"}, AgentNetworkAllowMax+1)},
		"secrets.KEY.hosts takes":   {Secrets: []AgentSecret{{Env: "KEY", From: from}}},
		"secrets.PATH.env":          {Secrets: []AgentSecret{{Env: "PATH", From: from, Hosts: []string{"a.example.com"}}}},
		"secrets.KEY.headers":       {Secrets: []AgentSecret{{Env: "KEY", From: from, Hosts: []string{"a.example.com"}, Headers: []string{"Host"}}}},
		"is not a public domain":    {Secrets: []AgentSecret{{Env: "KEY", From: from, Hosts: []string{"metadata.google.internal"}}}},
		"env repeats another crede": {Secrets: []AgentSecret{{Env: "KEY", From: from, Hosts: []string{"a.example.com"}}, {Env: "KEY", From: from, Hosts: []string{"a.example.com"}}}},
	} {
		if err := e.Validate(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", want, err)
		}
	}
	for _, ref := range []string{"", "KEY", "/KEY", "pay/", "pay/a-b"} {
		if _, err := ParseAgentSecretRef(ref); err == nil {
			t.Errorf("%q was read as a secret", ref)
		}
	}
}
