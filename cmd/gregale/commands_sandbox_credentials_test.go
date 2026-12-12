package main_test

// adr: 20261208174206 §8 — the CLI names group credentials as
// ENV=GROUP/KEY@HOSTS and reads inline values from the local environment,
// never argv; malformed flags and unset variables are refused. A job's
// --secret ENV=PROJECT/ENVIRONMENT/KEY@HOSTS brokers that secret.

import (
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
)

func TestSandboxCredentialFlags(t *testing.T) {
	env := map[string]string{"OPENAI_API_KEY": "sk-local"}
	getenv := func(k string) (string, bool) { v, ok := env[k]; return v, ok }
	creds, err := main.SandboxCredentialFlags([]string{"GITHUB_TOKEN=ci/GH_TOKEN@github.com,API.github.com"},
		[]string{"OPENAI_API_KEY@api.openai.com"}, getenv)
	if err != nil {
		t.Fatal(err)
	}
	if len(creds) != 2 || creds[0].Secret == nil || creds[0].Secret.Group != "ci" || creds[0].Secret.Key != "GH_TOKEN" ||
		len(creds[0].Hosts) != 2 || creds[0].Hosts[1] != "api.github.com" || creds[1].Value != "sk-local" || creds[1].Env != "OPENAI_API_KEY" {
		t.Fatalf("creds = %+v", creds)
	}
	for name, tc := range map[string][2][]string{
		"no hosts":       {{"T=ci/K"}, nil},
		"no key":         {{"T=ci@a.example.com"}, nil},
		"unset variable": {nil, {"MISSING@a.example.com"}},
		"value in argv":  {nil, {"T=secret@a.example.com"}},
		"address host":   {nil, {"OPENAI_API_KEY@10.0.0.1"}},
	} {
		if _, err := main.SandboxCredentialFlags(tc[0], tc[1], getenv); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestSandboxJobBrokeredSecretFlag(t *testing.T) {
	refs, err := main.SandboxJobSecretRefs([]string{"GITHUB_TOKEN=demo/test/GITHUB_TOKEN@API.github.com,uploads.github.com", "NPM_TOKEN=demo/test/NPM_TOKEN"})
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) != 2 || refs[0].Reference != "demo/test/GITHUB_TOKEN" || refs[0].Broker == nil ||
		len(refs[0].Broker.Hosts) != 2 || refs[0].Broker.Hosts[0] != "api.github.com" || refs[1].Broker != nil {
		t.Fatalf("refs = %+v", refs)
	}
	if _, err := main.SandboxJobSecretRefs([]string{"GITHUB_TOKEN=demo/test/GITHUB_TOKEN@"}); err == nil {
		t.Fatal("an empty host list was accepted")
	}
}

// adr: 20261124075005 amendment 27 — a desktop's typed credentials name a
// group value or a local variable, the sites they may be typed into, and
// :totp for a seed whose current code is typed.
func TestSandboxTypedCredentialFlags(t *testing.T) {
	env := map[string]string{"CRM_PASSWORD": "hunter2!", "CRM_TOTP": "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"}
	getenv := func(k string) (string, bool) { v, ok := env[k]; return v, ok }
	creds, err := main.SandboxAllCredentialFlags(nil, nil, []string{"crm-user=crm/USER@crm.example.com"},
		[]string{"crm-password=CRM_PASSWORD@crm.example.com,login.example.com", "crm-code=CRM_TOTP@crm.example.com:totp"}, getenv)
	if err != nil {
		t.Fatal(err)
	}
	if len(creds) != 3 {
		t.Fatalf("creds = %+v", creds)
	}
	if c := creds[0]; c.Use != "type" || c.Name != "crm-user" || c.Secret == nil || c.Secret.Group != "crm" || c.Secret.Key != "USER" || c.TOTP {
		t.Fatalf("group typed credential = %+v", c)
	}
	if c := creds[1]; c.Value != "hunter2!" || len(c.Hosts) != 2 || c.Hosts[1] != "login.example.com" || c.TOTP {
		t.Fatalf("inline typed credential = %+v", c)
	}
	if c := creds[2]; !c.TOTP || c.Hosts[0] != "crm.example.com" {
		t.Fatalf("totp credential = %+v", c)
	}
	for name, tc := range map[string]struct{ typed, inline []string }{
		"no sites":       {typed: []string{"crm=crm/USER"}},
		"no key":         {typed: []string{"crm=crm@crm.example.com"}},
		"unset variable": {inline: []string{"crm=MISSING@crm.example.com"}},
		"bad name":       {inline: []string{"CRM=CRM_PASSWORD@crm.example.com"}},
		"short seed":     {inline: []string{"crm=CRM_PASSWORD@crm.example.com:totp"}},
	} {
		if _, err := main.SandboxAllCredentialFlags(nil, nil, tc.typed, tc.inline, getenv); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
