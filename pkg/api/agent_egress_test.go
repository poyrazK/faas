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

// adr: 20261226200000 §6 — an exposed secret opens no host, and a name with a
// port opens that port only.
func TestAgentEgressExposedAndPorts(t *testing.T) {
	e := &AgentEgress{Allow: []string{"db.example.com:5432", "docs.example.com"}, Secrets: []AgentSecret{
		{Env: "DATABASE_URL", From: SandboxCredentialSecret{Group: "pay", Key: "DB"}, Exposed: true},
		{Env: "API_KEY", From: SandboxCredentialSecret{Group: "pay", Key: "K"}, Hosts: []string{"api.example.com"}}}}
	if err := e.Validate(); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(e.AllowRules(), " "); got != "api.example.com db.example.com:5432 docs.example.com" {
		t.Errorf("rules = %s", got)
	}
	if x := e.Exposed(); len(x) != 1 || x[0].String() != "DATABASE_URL (pay/DB)" || len(e.Groups()) != 2 {
		t.Errorf("exposed %v, groups %v", x, e.Groups())
	}
	if web, ports := SandboxEgressNamePorts(e.AllowRules(), nil, "db.example.com"); web || !slices.Equal(ports, []uint16{5432}) {
		t.Errorf("the database's name opens web %t, ports %v", web, ports)
	}
	only := &AgentEgress{Secrets: e.Exposed()}
	if err := only.Validate(); err != nil || only.AllowRules() != nil {
		t.Errorf("exposed secrets alone: %v, rules %v", err, only.AllowRules())
	}
	for value, want := range map[string]bool{"short": false, "eightch8": true, "-----BEGIN KEY-----\nabc\n": true, "with\x00zero": false, "bad\xffutf-8": false,
		strings.Repeat("a", SandboxCredentialValueMaxBytes+1): false} {
		if ValidAgentExposedValue(value) != want {
			t.Errorf("value %.20q: want %t", value, want)
		}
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
		"needs no port":             {Allow: []string{"a.example.com:443"}},
		"cannot be opened":          {Allow: []string{"a.example.com:25"}},
		`"203.0.113.7:5432" must`:   {Allow: []string{"203.0.113.7:5432"}},
		"secrets.KEY is exposed":    {Secrets: []AgentSecret{{Env: "KEY", From: from, Exposed: true, Hosts: []string{"a.example.com"}}}},
		"secrets.GREGALE_X.env":     {Secrets: []AgentSecret{{Env: "GREGALE_X", From: from, Exposed: true}}},
		"repeats another secret":    {Secrets: []AgentSecret{{Env: "KEY", From: from, Exposed: true}, {Env: "KEY", From: from, Hosts: []string{"a.example.com"}}}},
		"secrets: the agent has 21": {Secrets: slices.Repeat([]AgentSecret{{Env: "KEY", From: from, Exposed: true}}, SandboxCredentialsMax+1)},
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
