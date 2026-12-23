package secretd_test

import (
	"context"
	"io"
	"log/slog"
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
	sandboxAccount = "11111111-1111-4111-8111-111111111111"
	otherAccount   = "22222222-2222-4222-8222-222222222222"
	credentialSet  = "33333333-3333-4333-8333-333333333333"
)

// sandboxCredentialStore adds the sandbox credential surface to the shared
// fake: values by account/group/key.
type sandboxCredentialStore struct {
	*fakeStore
	values map[string][]byte
	audit  []string
}

func (s *sandboxCredentialStore) SecretGroupValueSealed(_ context.Context, accountID, group, key string) (string, []byte, error) {
	blob, ok := s.values[accountID+"/"+group+"/"+key]
	if !ok {
		return "", nil, secretd.ErrUnknownGroupValue
	}
	return "44444444-4444-4444-8444-444444444444", blob, nil
}

func (s *sandboxCredentialStore) RecordSandboxCredentialSeal(_ context.Context, accountID, _, key, set, by string) error {
	s.audit = append(s.audit, accountID+"/"+key+"/"+set+"/"+by)
	return nil
}

// adr: 20261208174206 §4 — only apid's sandbox-credentials leaf has secretd
// seal an account's own group value; the value comes back sealed to the
// fleet in the credential set's namespace, and every seal is recorded.
func TestSealSandboxCredential(t *testing.T) {
	f := newFixture(t, 0)
	fleet, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	store := &sandboxCredentialStore{fakeStore: f.store, values: map[string][]byte{
		sandboxAccount + "/ci/GITHUB_TOKEN": f.seal(t, sandboxAccount, secretbox.Envelope{"GITHUB_TOKEN": "ghp_secret"}),
		// A row whose envelope another account sealed.
		sandboxAccount + "/ci/STOLEN": f.seal(t, otherAccount, secretbox.Envelope{"STOLEN": "x"}),
		// A PEM: the proxy could not put it in a header, so it is refused
		// at admission, not at the session's boot.
		sandboxAccount + "/ci/PEM": f.seal(t, sandboxAccount, secretbox.Envelope{"PEM": "-----BEGIN KEY-----\nabc\n-----END KEY-----"}),
	}}
	server := secretd.NewServer(store, []*agekey.Identity{f.id}, 0, slog.New(slog.NewTextHandler(io.Discard, nil))).
		WithPeerNode(func(context.Context) (string, error) { return f.caller, nil }).
		WithSandboxCredentialRecipient(fleet.Recipient())
	seal := func(group, key string) ([]byte, codes.Code) {
		resp, err := server.SealSandboxCredential(f.ctx, &secretdpb.SealSandboxCredentialRequest{AccountId: sandboxAccount, Group: group,
			Key: key, CredentialSet: credentialSet, CreatedBy: "key:k1"})
		return resp.GetSealed(), status.Code(err)
	}

	for _, caller := range []string{"owner-node", pki.ApidDeveloperExecClient, pki.ApidRegistryCheckClient} {
		f.caller = caller
		if _, code := seal("ci", "GITHUB_TOKEN"); code != codes.PermissionDenied {
			t.Fatalf("caller %s = %v, want PermissionDenied", caller, code)
		}
	}
	f.caller = pki.ApidSandboxCredentialsClient
	blob, code := seal("ci", "GITHUB_TOKEN")
	if code != codes.OK {
		t.Fatalf("seal = %v", code)
	}
	ns, plain, err := secretbox.OpenBytesMulti([]*agekey.Identity{fleet}, blob)
	if err != nil || ns != api.SandboxCredentialsNamespace(credentialSet) || string(plain) != "ghp_secret" {
		t.Fatalf("opened %q %q %v", ns, plain, err)
	}
	if len(store.audit) != 1 || store.audit[0] != sandboxAccount+"/GITHUB_TOKEN/"+credentialSet+"/key:k1" {
		t.Fatalf("audit = %v", store.audit)
	}
	for name, tc := range map[string]struct {
		group, key string
		want       codes.Code
	}{
		"missing value":        {"ci", "NOPE", codes.NotFound},
		"another account's":    {"ci", "STOLEN", codes.FailedPrecondition},
		"a multi-line value":   {"ci", "PEM", codes.FailedPrecondition},
		"malformed group name": {"CI!", "GITHUB_TOKEN", codes.InvalidArgument},
	} {
		if _, code := seal(tc.group, tc.key); code != tc.want {
			t.Errorf("%s = %v, want %v", name, code, tc.want)
		}
	}
	if len(store.audit) != 1 {
		t.Fatalf("refused seals were recorded: %v", store.audit)
	}
	// The leaf is purpose-bound: it may not call the node RPCs.
	if _, err := server.OpenAppSecrets(f.ctx, &secretdpb.OpenAppSecretsRequest{AppId: "app-a"}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("OpenAppSecrets from the sandbox-credentials leaf = %v", err)
	}
	// Without the fleet recipient secretd refuses.
	off := secretd.NewServer(store, []*agekey.Identity{f.id}, 0, slog.New(slog.NewTextHandler(io.Discard, nil))).
		WithPeerNode(func(context.Context) (string, error) { return pki.ApidSandboxCredentialsClient, nil })
	if _, err := off.SealSandboxCredential(f.ctx, &secretdpb.SealSandboxCredentialRequest{AccountId: sandboxAccount, Group: "ci",
		Key: "GITHUB_TOKEN", CredentialSet: credentialSet, CreatedBy: "key:k1"}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("without a recipient = %v", err)
	}
}
