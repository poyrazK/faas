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

const sandboxProject = "55555555-5555-4555-8555-555555555555"

// sandboxRegistryStore adds the registry seal audit to the shared fake.
type sandboxRegistryStore struct {
	*fakeStore
	audit []string
}

func (s *sandboxRegistryStore) RecordSandboxRegistryCredentialSeal(_ context.Context, accountID, projectID, registry, set, by string) error {
	s.audit = append(s.audit, accountID+"/"+projectID+"/"+registry+"/"+set+"/"+by)
	return nil
}

// adr: 20261207161113 §12 — only apid's sandbox-credentials leaf has secretd
// seal a project's registry password for a Docker session; it comes back
// sealed to the fleet in the credential set's namespace with the username,
// and every seal is recorded.
func TestSealSandboxRegistryCredential(t *testing.T) {
	f := newFixture(t, 0)
	fleet, build := mustIdentity(t), mustIdentity(t)
	sealRegistry := func(ns, password string) []byte {
		blob, err := secretbox.SealBytes(build.Recipient(), ns, []byte(password), 0)
		if err != nil {
			t.Fatal(err)
		}
		return blob
	}
	f.store.registries = map[[2]string]fakeRegistryCredential{
		{"project:" + sandboxProject, "ghcr.io"}:         {username: "octo", sealed: sealRegistry(secretd.RegistryCredentialNamespace, "ghp_registry_secret")},
		{"project:" + sandboxProject, "quay.io"}:         {username: "q", sealed: sealRegistry("other_namespace", "quay_secret_1")},
		{"project:" + sandboxProject, "registry.a.io"}:   {username: "a", sealed: sealRegistry(secretd.RegistryCredentialNamespace, "line\nbreak")},
		{"project:" + sandboxProject, "registry.b.io"}:   {username: "org:robot", sealed: sealRegistry(secretd.RegistryCredentialNamespace, "robot_secret_1")},
		{"project:" + sandboxProject, "index.docker.io"}: {username: "hubuser", sealed: sealRegistry(secretd.RegistryCredentialNamespace, "dckr_pat_hub")},
	}
	store := &sandboxRegistryStore{fakeStore: f.store}
	server := secretd.NewServer(store, []*agekey.Identity{f.id}, 0, slog.New(slog.NewTextHandler(io.Discard, nil))).
		WithPeerNode(func(context.Context) (string, error) { return f.caller, nil }).
		WithSandboxCredentialRecipient(fleet.Recipient()).
		WithBuildIdentities([]*agekey.Identity{build})
	seal := func(project, registry string) (*secretdpb.SealSandboxRegistryCredentialResponse, codes.Code) {
		resp, err := server.SealSandboxRegistryCredential(f.ctx, &secretdpb.SealSandboxRegistryCredentialRequest{AccountId: sandboxAccount,
			ProjectId: project, Registry: registry, CredentialSet: credentialSet, CreatedBy: "key:k1"})
		return resp, status.Code(err)
	}

	for _, caller := range []string{"owner-node", pki.ApidDeveloperExecClient, pki.ApidRegistryCheckClient} {
		f.caller = caller
		if _, code := seal(sandboxProject, "ghcr.io"); code != codes.PermissionDenied {
			t.Fatalf("caller %s = %v, want PermissionDenied", caller, code)
		}
	}
	f.caller = pki.ApidSandboxCredentialsClient
	resp, code := seal(sandboxProject, "ghcr.io")
	if code != codes.OK {
		t.Fatalf("seal = %v", code)
	}
	ns, plain, err := secretbox.OpenBytesMulti([]*agekey.Identity{fleet}, resp.GetSealed())
	if err != nil || ns != api.SandboxCredentialsNamespace(credentialSet) || string(plain) != "ghp_registry_secret" || resp.GetUsername() != "octo" {
		t.Fatalf("opened %q %q %q %v", ns, plain, resp.GetUsername(), err)
	}
	if len(store.audit) != 1 || store.audit[0] != sandboxAccount+"/"+sandboxProject+"/ghcr.io/"+credentialSet+"/key:k1" {
		t.Fatalf("audit = %v", store.audit)
	}
	for name, tc := range map[string]struct {
		project, registry string
		want              codes.Code
	}{
		"no credential for the host":   {sandboxProject, "gcr.io", codes.NotFound},
		"another namespace's envelope": {sandboxProject, "quay.io", codes.FailedPrecondition},
		"a password with a line break": {sandboxProject, "registry.a.io", codes.FailedPrecondition},
		"a username with a colon":      {sandboxProject, "registry.b.io", codes.FailedPrecondition},
		"malformed project id":         {"shop", "ghcr.io", codes.InvalidArgument},
		"a registry with a path":       {sandboxProject, "ghcr.io/octo", codes.InvalidArgument},
		"an upper-case registry":       {sandboxProject, "GHCR.io", codes.InvalidArgument},
	} {
		if _, code := seal(tc.project, tc.registry); code != tc.want {
			t.Errorf("%s = %v, want %v", name, code, tc.want)
		}
	}
	if len(store.audit) != 1 {
		t.Fatalf("refused seals were recorded: %v", store.audit)
	}
	// Docker Hub's credential is found under whichever of its names it was
	// stored by.
	if resp, code := seal(sandboxProject, "docker.io"); code != codes.OK || resp.GetUsername() != "hubuser" {
		t.Fatalf("docker hub alias = %v %q", code, resp.GetUsername())
	}
	// Without the build identities secretd cannot open the password.
	off := secretd.NewServer(store, []*agekey.Identity{f.id}, 0, slog.New(slog.NewTextHandler(io.Discard, nil))).
		WithPeerNode(func(context.Context) (string, error) { return pki.ApidSandboxCredentialsClient, nil }).
		WithSandboxCredentialRecipient(fleet.Recipient())
	if _, err := off.SealSandboxRegistryCredential(f.ctx, &secretdpb.SealSandboxRegistryCredentialRequest{AccountId: sandboxAccount,
		ProjectId: sandboxProject, Registry: "ghcr.io", CredentialSet: credentialSet, CreatedBy: "key:k1"}); status.Code(err) != codes.Unimplemented {
		t.Fatalf("without build identities = %v, want Unimplemented (apid answers sandbox_unsupported)", err)
	}
}

func mustIdentity(t *testing.T) *agekey.Identity {
	t.Helper()
	id, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	return id
}
