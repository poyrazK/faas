package main_test

// adr: 20261210094342 §1 — `sandbox session network` sends only what its
// flags name: rules replace the session's whole, credentials likewise, and
// clearing either sends an empty set; contradictory or empty asks are
// refused before any request.

import (
	"encoding/json"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxNetworkRequest(t *testing.T) {
	cred := []api.SandboxCredential{{Env: "T", Hosts: []string{"github.com"}, Value: "v"}}
	for _, tc := range []struct {
		name       string
		allow      []string
		deny       []string
		reportOnly bool
		clearRules bool
		creds      []api.SandboxCredential
		clearCreds bool
		want       string
		refused    bool
	}{
		{name: "rules only", allow: []string{"github.com"}, deny: []string{"gist.github.com"},
			want: `{"network":{"mode":"","allow":["github.com"],"deny":["gist.github.com"]}}`},
		{name: "clear rules", clearRules: true, want: `{"network":{"mode":""}}`},
		{name: "credentials only", creds: cred, want: `{"credentials":[{"env":"T","hosts":["github.com"],"value":"v"}]}`},
		{name: "clear credentials", clearCreds: true, want: `{"credentials":[]}`},
		{name: "report only", allow: []string{"github.com"}, reportOnly: true,
			want: `{"network":{"mode":"","allow":["github.com"],"enforcement":"report"}}`},
		{name: "report without rules", reportOnly: true, refused: true},
		{name: "nothing", refused: true},
		{name: "clear and allow", allow: []string{"a.example"}, clearRules: true, refused: true},
		{name: "clear and credential", creds: cred, clearCreds: true, refused: true},
	} {
		req, problem := main.SandboxNetworkRequest(tc.allow, tc.deny, tc.reportOnly, tc.clearRules, tc.creds, tc.clearCreds)
		if tc.refused {
			if problem == "" {
				t.Errorf("%s: accepted %+v", tc.name, req)
			}
			continue
		}
		b, _ := json.Marshal(req)
		if problem != "" || string(b) != tc.want {
			t.Errorf("%s: %s %q, want %s", tc.name, b, problem, tc.want)
		}
	}
}
