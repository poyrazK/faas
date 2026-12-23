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
	"github.com/onebox-faas/faas/pkg/pki"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/secretd"
)

const a2aRemote = "55555555-5555-4555-8555-555555555555"

// adr: 20261218143724 amendment 14 — only apid's a2a-credentials leaf opens
// an organization's own group value for an outside agent; other identities,
// other accounts' envelopes and values a header cannot carry are refused,
// and the leaf may not call any other RPC.
func TestOpenA2ACredential(t *testing.T) {
	f := newFixture(t, 0)
	store := &sandboxCredentialStore{fakeStore: f.store, values: map[string][]byte{
		sandboxAccount + "/partners/ACME_KEY": f.seal(t, sandboxAccount, secretbox.Envelope{"ACME_KEY": "acme-secret"}),
		sandboxAccount + "/partners/STOLEN":   f.seal(t, otherAccount, secretbox.Envelope{"STOLEN": "x"}),
		sandboxAccount + "/partners/PEM":      f.seal(t, sandboxAccount, secretbox.Envelope{"PEM": "a\nb"}),
	}}
	server := secretd.NewServer(store, []*agekey.Identity{f.id}, 0, slog.New(slog.NewTextHandler(io.Discard, nil))).
		WithPeerNode(func(context.Context) (string, error) { return f.caller, nil })
	open := func(account, group, key, remote string) (string, codes.Code) {
		resp, err := server.OpenA2ACredential(f.ctx, &secretdpb.OpenA2ACredentialRequest{AccountId: account, Group: group, Key: key, RemoteId: remote})
		return string(resp.GetValue()), status.Code(err)
	}
	for _, caller := range []string{"owner-node", pki.ApidSandboxCredentialsClient, pki.ApidDeveloperExecClient} {
		f.caller = caller
		if _, code := open(sandboxAccount, "partners", "ACME_KEY", a2aRemote); code != codes.PermissionDenied {
			t.Fatalf("caller %s = %v, want PermissionDenied", caller, code)
		}
	}
	f.caller = pki.ApidA2ACredentialsClient
	if v, code := open(sandboxAccount, "partners", "ACME_KEY", a2aRemote); code != codes.OK || v != "acme-secret" {
		t.Fatalf("open = %q %v", v, code)
	}
	for name, tc := range map[string]struct {
		account, group, key, remote string
		want                        codes.Code
	}{
		"missing value":        {sandboxAccount, "partners", "NOPE", a2aRemote, codes.NotFound},
		"another account's":    {sandboxAccount, "partners", "STOLEN", a2aRemote, codes.FailedPrecondition},
		"a multi-line value":   {sandboxAccount, "partners", "PEM", a2aRemote, codes.FailedPrecondition},
		"other account's rows": {otherAccount, "partners", "ACME_KEY", a2aRemote, codes.NotFound},
		"malformed group":      {sandboxAccount, "P!", "ACME_KEY", a2aRemote, codes.InvalidArgument},
		"no remote":            {sandboxAccount, "partners", "ACME_KEY", "", codes.InvalidArgument},
	} {
		if _, code := open(tc.account, tc.group, tc.key, tc.remote); code != tc.want {
			t.Errorf("%s = %v, want %v", name, code, tc.want)
		}
	}
	if _, err := server.OpenAppSecrets(f.ctx, &secretdpb.OpenAppSecretsRequest{AppId: "app-a"}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("OpenAppSecrets from the a2a-credentials leaf = %v", err)
	}
	if _, err := server.SealSandboxCredential(f.ctx, &secretdpb.SealSandboxCredentialRequest{AccountId: sandboxAccount, Group: "partners",
		Key: "ACME_KEY", CredentialSet: credentialSet, CreatedBy: "key:k1"}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("SealSandboxCredential from the a2a-credentials leaf = %v", err)
	}
}
