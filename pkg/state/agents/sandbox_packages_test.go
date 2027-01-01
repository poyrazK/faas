// adr: 20270101150000 — the account's package rules are kept whole, and a
// session's row shows the rules its sealed set holds: set at admission,
// changed only with the set, kept by a fork, and never stored without one.
package agents_test

import (
	"context"
	"reflect"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxPackageRules(t *testing.T) {
	_, s := agentdFixture(t)
	ctx := context.Background()
	if p, err := s.SandboxPackagePolicy(ctx, account); err != nil || !reflect.DeepEqual(p, api.SandboxPackages{}) {
		t.Fatalf("no policy = %+v, %v", p, err)
	}
	rules := api.SandboxPackages{Malware: "block", MinAgeDays: 3, AgeExempt: []string{"npm:a"}, Deny: []string{"pypi:b@1"}}
	for _, want := range []api.SandboxPackages{{Malware: "off"}, rules} {
		if err := s.PutSandboxPackagePolicy(ctx, account, want); err != nil {
			t.Fatal(err)
		}
		if p, err := s.SandboxPackagePolicy(ctx, account); err != nil || !reflect.DeepEqual(p, want) {
			t.Fatalf("policy = %+v, %v", p, err)
		}
	}

	const set = "44444444-4444-4444-4444-444444444444"
	if _, err := s.CreateSandbox(ctx, agents.SandboxAdmission{AccountID: account, NetworkMode: "web", Packages: &rules}); err == nil {
		t.Fatal("rules nobody would enforce were admitted")
	}
	plain := admitSandbox(t, s, agents.SandboxAdmission{NetworkMode: "web"})
	if got, err := s.Sandbox(ctx, account, plain.ID); err != nil || got.Packages != nil {
		t.Fatalf("session without rules = %+v, %v", got.Packages, err)
	}
	sb := admitSandbox(t, s, agents.SandboxAdmission{NetworkMode: "web", Packages: &rules, CredentialsSealed: []byte("sealed"), CredentialsSet: set,
		Credentials: []api.SandboxCredentialView{}})
	check := func(when string, want *api.SandboxPackages) {
		t.Helper()
		if got, err := s.Sandbox(ctx, account, sb.ID); err != nil || !reflect.DeepEqual(got.Packages, want) || len(got.Credentials) != 0 {
			t.Fatalf("%s: %+v, %v", when, got.Packages, err)
		}
	}
	check("admitted", &rules)
	if _, _, err := s.UpdateSandboxNetwork(ctx, account, sb.ID, agents.SandboxNetworkChange{EgressAllow: []string{"pypi.org"}}); err != nil {
		t.Fatal(err)
	}
	check("new domains", &rules)
	if _, _, err := s.UpdateSandboxNetwork(ctx, account, sb.ID, agents.SandboxNetworkChange{ExpectedRevision: 1, Packages: &rules}); err == nil {
		t.Fatal("rules were changed without their sealed set")
	}
	older := api.SandboxPackages{Malware: "off", MinAgeDays: 7}
	if _, _, err := s.UpdateSandboxNetwork(ctx, account, sb.ID, agents.SandboxNetworkChange{ExpectedRevision: 1, ReplaceCredentials: true,
		CredentialsSealed: []byte("sealed2"), CredentialsSet: set, Credentials: []api.SandboxCredentialView{}, Packages: &older}); err != nil {
		t.Fatal(err)
	}
	check("new rules", &older)
	if _, _, err := s.UpdateSandboxNetwork(ctx, account, sb.ID, agents.SandboxNetworkChange{ExpectedRevision: 2, ReplaceCredentials: true}); err != nil {
		t.Fatal(err)
	}
	check("cleared", nil)
}
