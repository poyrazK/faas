package secretd_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	secretdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/secretd/v1"
	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/pki"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/secretd"
)

const (
	agentRunID  = "55555555-5555-4555-8555-555555555555"
	agentRunApp = "66666666-6666-4666-8666-666666666666"
)

type agentRunStore struct {
	*sandboxCredentialStore
	run    secretd.AgentRunEgress
	linked map[string]bool
}

func (s *agentRunStore) AgentRunEgress(_ context.Context, runID, lease string) (secretd.AgentRunEgress, error) {
	if runID != agentRunID || lease != "lease" {
		return secretd.AgentRunEgress{}, secretd.ErrNoAgentRunEgress
	}
	return s.run, nil
}

func (s *agentRunStore) LinkedSecretGroupValueSealed(ctx context.Context, accountID, appID, group, key string) (string, []byte, error) {
	if appID != agentRunApp || !s.linked[group] {
		return "", nil, secretd.ErrUnknownGroupValue
	}
	return s.SecretGroupValueSealed(ctx, accountID, group, key)
}

// adr: 20261226200000 §6 — secretd alone decides which values an agent run
// gets: the live ones only when the run serves customers, and only from groups
// linked to the agent's app. The answer opens only with the fleet's key.
func TestSealAgentRunCredentials(t *testing.T) {
	f := newFixture(t, 0)
	fleet, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	store := &agentRunStore{sandboxCredentialStore: &sandboxCredentialStore{fakeStore: f.store, values: map[string][]byte{
		sandboxAccount + "/payments/STRIPE_KEY":      f.seal(t, sandboxAccount, secretbox.Envelope{"STRIPE_KEY": "sk_live_1"}),
		sandboxAccount + "/payments-test/STRIPE_KEY": f.seal(t, sandboxAccount, secretbox.Envelope{"STRIPE_KEY": "sk_test_1"}),
		sandboxAccount + "/crm/TOKEN":                f.seal(t, sandboxAccount, secretbox.Envelope{"TOKEN": "crm_live"}),
	}}, linked: map[string]bool{"payments": true, "payments-test": true, "crm": true}}
	store.run = secretd.AgentRunEgress{AccountID: sandboxAccount, Egress: api.AgentEgress{AppID: agentRunApp, Secrets: []api.AgentSecret{
		{Env: "CRM_TOKEN", From: api.SandboxCredentialSecret{Group: "crm", Key: "TOKEN"}, Hosts: []string{"crm.example.com"}},
		{Env: "STRIPE_KEY", From: api.SandboxCredentialSecret{Group: "payments", Key: "STRIPE_KEY"},
			TestFrom: &api.SandboxCredentialSecret{Group: "payments-test", Key: "STRIPE_KEY"}, Hosts: []string{"api.stripe.com"}},
	}}}
	server := secretd.NewServer(store, []*agekey.Identity{f.id}, 0, slog.New(slog.NewTextHandler(io.Discard, nil))).
		WithPeerNode(func(context.Context) (string, error) { return f.caller, nil }).
		WithSandboxCredentialRecipient(fleet.Recipient())
	seal := func(run, lease string) (*secretdpb.SealAgentRunCredentialsResponse, codes.Code) {
		resp, err := server.SealAgentRunCredentials(f.ctx, &secretdpb.SealAgentRunCredentialsRequest{RunId: run, LeaseToken: lease})
		return resp, status.Code(err)
	}
	for _, caller := range []string{"owner-node", pki.ApidSandboxCredentialsClient} {
		f.caller = caller
		if _, code := seal(agentRunID, "lease"); code != codes.PermissionDenied {
			t.Fatalf("caller %s = %v, want PermissionDenied", caller, code)
		}
	}
	f.caller = pki.AgentdSecretdClient

	for _, tc := range []struct {
		name          string
		live          bool
		stripe, crm   string
		missing, keys []string
	}{
		{"a run for customers", true, "sk_live_1", "crm_live", nil, []string{"TOKEN", "STRIPE_KEY"}},
		{"any other run", false, "sk_test_1", api.AgentSecretMissingValue, []string{"CRM_TOKEN"}, []string{"STRIPE_KEY"}},
	} {
		store.run.Live, store.audit = tc.live, nil
		resp, code := seal(agentRunID, "lease")
		if code != codes.OK || !slices.Equal(resp.GetMissing(), tc.missing) {
			t.Fatalf("%s: %v, missing %v", tc.name, code, resp.GetMissing())
		}
		if len(store.audit) != len(tc.keys) {
			t.Fatalf("%s: audit = %v", tc.name, store.audit)
		}
		for i, key := range tc.keys {
			if want := sandboxAccount + "/" + key + "/" + resp.GetCredentialSet() + "/run:" + agentRunID; store.audit[i] != want {
				t.Errorf("%s: audit = %q, want %q", tc.name, store.audit[i], want)
			}
		}
		ns, plain, err := secretbox.OpenBytesMulti([]*agekey.Identity{fleet}, resp.GetSealed())
		if err != nil || ns != api.SandboxCredentialsNamespace(resp.GetCredentialSet()) {
			t.Fatalf("%s: opened %q %v", tc.name, ns, err)
		}
		var bundle api.SandboxCredentialsSealed
		if err := json.Unmarshal(plain, &bundle); err != nil {
			t.Fatal(err)
		}
		if len(bundle.Credentials) != 2 || bundle.Credentials[0].Value != tc.crm || bundle.Credentials[1].Value != tc.stripe {
			t.Fatalf("%s: credentials = %+v", tc.name, bundle.Credentials)
		}
		for _, c := range bundle.Credentials {
			if !strings.HasPrefix(c.Placeholder, api.SandboxCredentialPlaceholderPrefix) || len(c.Hosts) != 1 {
				t.Errorf("%s: credential = %+v", tc.name, c)
			}
		}
		if bundle.CACertPEM == "" || bundle.CAKeyPEM == "" || bundle.Credentials[0].Placeholder == bundle.Credentials[1].Placeholder {
			t.Errorf("%s: no broker CA, or a placeholder used twice", tc.name)
		}
	}

	// Exposed secrets need no broker, may hold line breaks, and are left out
	// of a run that may not have them.
	brokered := store.run.Egress.Secrets
	const pem = "-----BEGIN KEY-----\nabc\n-----END KEY-----\n"
	store.values[sandboxAccount+"/payments/SIGNING_KEY"] = f.seal(t, sandboxAccount, secretbox.Envelope{"SIGNING_KEY": pem})
	store.values[sandboxAccount+"/payments/SHORT"] = f.seal(t, sandboxAccount, secretbox.Envelope{"SHORT": "abc"})
	store.run.Egress.Secrets = []api.AgentSecret{{Env: "SIGNING_KEY", From: api.SandboxCredentialSecret{Group: "payments", Key: "SIGNING_KEY"}, Exposed: true}}
	store.run.Live, store.audit = true, nil
	resp, code := seal(agentRunID, "lease")
	if code != codes.OK || len(store.audit) != 1 {
		t.Fatalf("an exposed secret: %v, audit %v", code, store.audit)
	}
	_, plain, err := secretbox.OpenBytesMulti([]*agekey.Identity{fleet}, resp.GetSealed())
	if err != nil {
		t.Fatal(err)
	}
	var bundle api.SandboxCredentialsSealed
	if err := json.Unmarshal(plain, &bundle); err != nil || len(bundle.Exposed) != 1 || bundle.Exposed[0] != (api.SandboxExposedValue{Env: "SIGNING_KEY", Value: pem}) ||
		bundle.CAKeyPEM != "" || len(bundle.Credentials) != 0 {
		t.Fatalf("exposed bundle = %+v, %v", bundle, err)
	}
	store.run.Live, store.audit = false, nil
	if resp, code = seal(agentRunID, "lease"); code != codes.OK || len(resp.GetSealed()) != 0 || resp.GetCredentialSet() != "" ||
		!slices.Equal(resp.GetMissing(), []string{"SIGNING_KEY"}) || len(store.audit) != 0 {
		t.Fatalf("a test run of an exposed secret: %v %v, audit %v", code, resp, store.audit)
	}
	store.run.Live, store.run.Egress.Secrets[0].From.Key = true, "SHORT"
	if _, code = seal(agentRunID, "lease"); code != codes.FailedPrecondition {
		t.Fatalf("a value too short to mask = %v", code)
	}
	store.run.Egress.Secrets = brokered

	store.run.Live, store.audit = true, nil
	if _, code := seal(agentRunID, "stale"); code != codes.NotFound {
		t.Fatalf("a lost lease = %v", code)
	}
	if _, code := seal("not-a-run", "lease"); code != codes.InvalidArgument {
		t.Fatalf("a bad run id = %v", code)
	}
	// A group that is no longer linked stops the run, and the error names it.
	store.linked["payments"] = false
	_, err = server.SealAgentRunCredentials(f.ctx, &secretdpb.SealAgentRunCredentialsRequest{RunId: agentRunID, LeaseToken: "lease"})
	if status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), "payments/STRIPE_KEY") {
		t.Fatalf("an unlinked group = %v", err)
	}
	// The leaf is purpose-bound: it passes TLS, and no other RPC.
	if err := (secretd.PostgresClientVerifier{}).LookupCN(pki.AgentdSecretdClient); err != nil {
		t.Fatalf("agentd's leaf at TLS = %v", err)
	}
	if _, err := server.OpenAppSecrets(f.ctx, &secretdpb.OpenAppSecretsRequest{AppId: "app-a"}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("OpenAppSecrets from agentd's leaf = %v", err)
	}
}
