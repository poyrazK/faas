package vmmdgrpc

import (
	"strings"
	"testing"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestValidSandboxNetwork(t *testing.T) {
	many := make([]string, api.SandboxEgressRulesMax+1)
	for i := range many {
		many[i] = "example.com"
	}
	for _, tc := range []struct {
		name string
		n    *vmmdpb.RunSandboxNetwork
		want string
	}{
		{"empty", &vmmdpb.RunSandboxNetwork{Revision: 1}, ""},
		{"rules", &vmmdpb.RunSandboxNetwork{EgressAllow: []string{"github.com"}, EgressDeny: []string{"gist.github.com"}}, ""},
		{"credentials", &vmmdpb.RunSandboxNetwork{CredentialsSealed: []byte("x"), CredentialsSet: "set"}, ""},
		{"bad rule", &vmmdpb.RunSandboxNetwork{EgressAllow: []string{"*.github.com"}}, "not a domain rule"},
		{"too many", &vmmdpb.RunSandboxNetwork{EgressAllow: many}, "too many rules"},
		{"sealed without set", &vmmdpb.RunSandboxNetwork{CredentialsSealed: []byte("x")}, "credential set"},
		{"set without sealed", &vmmdpb.RunSandboxNetwork{CredentialsSet: "set"}, "credential set"},
	} {
		got := validSandboxNetwork(tc.n)
		if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
			t.Errorf("%s: validSandboxNetwork = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestSandboxActivityCredentialBroker(t *testing.T) {
	a := newSandboxActivity("s1", api.PlanPro)
	if !a.credentialBroker(true) || a.credentialBroker(false) {
		t.Fatal("before an update the start decides")
	}
	a.brokerLive.Store(false)
	a.networkUpdated.Store(true)
	if a.credentialBroker(true) {
		t.Fatal("credentials removed live still reported at reattach")
	}
	a.brokerLive.Store(true)
	if !a.credentialBroker(false) {
		t.Fatal("credentials added live not reported at reattach")
	}
}
