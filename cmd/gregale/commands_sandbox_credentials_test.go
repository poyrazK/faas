package main

// adr: 20261208174206 §8 — the CLI names group credentials as
// ENV=GROUP/KEY@HOSTS and reads inline values from the local environment,
// never argv; malformed flags and unset variables are refused.

import (
	"testing"
)

func TestSandboxCredentialFlags(t *testing.T) {
	env := map[string]string{"OPENAI_API_KEY": "sk-local"}
	getenv := func(k string) (string, bool) { v, ok := env[k]; return v, ok }
	creds, err := sandboxCredentialFlags([]string{"GITHUB_TOKEN=ci/GH_TOKEN@github.com,API.github.com"},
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
		if _, err := sandboxCredentialFlags(tc[0], tc[1], getenv); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
