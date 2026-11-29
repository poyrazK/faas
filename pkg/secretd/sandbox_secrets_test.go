// adr: 20261129120000 §1
package secretd_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"

	"filippo.io/age"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	secretdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/secretd/v1"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/secretd"
)

// sandboxStore adds sessions to the fake store.
type sandboxStore struct {
	*fakeStore
	sessions map[string]secretd.SandboxSecretsTarget
	opened   []string
}

func (s *sandboxStore) SandboxSecretsTarget(_ context.Context, id string) (secretd.SandboxSecretsTarget, error) {
	t, ok := s.sessions[id]
	if !ok {
		return secretd.SandboxSecretsTarget{}, secretd.ErrUnknownSandbox
	}
	return t, nil
}

func (s *sandboxStore) RecordSandboxSecretOpen(_ context.Context, nodeID, id string, _ int) error {
	if s.failRec {
		return errors.New("db down")
	}
	s.opened = append(s.opened, nodeID+"/"+id)
	return nil
}

func TestOpenSandboxSecretsOnlyForThePlacedNode(t *testing.T) {
	f := newFixture(t, 0)
	other, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := secretbox.SealBound([]*age.X25519Recipient{other.Recipient()}, secretbox.Binding{AccountID: "acct-a"}, secretbox.Envelope{"K": "v"})
	if err != nil {
		t.Fatal(err)
	}
	sealed := f.seal(t, "acct-a", secretbox.Envelope{"OPENAI_API_KEY": "sk-1", "DB_URL": "pg://x"})
	store := &sandboxStore{fakeStore: f.store, sessions: map[string]secretd.SandboxSecretsTarget{
		"sbx-placed":  {AccountID: "acct-a", PlacedNodeID: "n-owner", State: "starting", Sealed: sealed},
		"sbx-running": {AccountID: "acct-a", NodeID: "n-owner", PlacedNodeID: "n-owner", State: "ready", Sealed: sealed},
		"sbx-elsewhr": {AccountID: "acct-a", NodeID: "n-other", PlacedNodeID: "n-other", State: "ready", Sealed: sealed},
		"sbx-closed":  {AccountID: "acct-a", NodeID: "n-owner", State: "closed", Sealed: sealed},
		"sbx-paused":  {AccountID: "acct-a", NodeID: "n-owner", State: "paused", Sealed: sealed},
		"sbx-moved":   {AccountID: "acct-b", NodeID: "n-owner", State: "ready", Sealed: sealed},
		"sbx-none":    {AccountID: "acct-a", NodeID: "n-owner", State: "ready"},
		"sbx-foreign": {AccountID: "acct-a", NodeID: "n-owner", State: "ready", Sealed: foreign},
		"sbx-unbound": {AccountID: "acct-a", NodeID: "n-owner", State: "ready", Sealed: f.seal(t, "", secretbox.Envelope{"K": "v"})},
	}}
	server := secretd.NewServer(store, []*age.X25519Identity{f.id}, 0, slog.New(slog.NewTextHandler(io.Discard, nil))).
		WithPeerNode(func(context.Context) (string, error) { return f.caller, nil })
	open := func(id string) (map[string]string, codes.Code) {
		resp, err := server.OpenSandboxSecrets(f.ctx, &secretdpb.OpenSandboxSecretsRequest{SandboxId: id})
		if err != nil {
			return nil, status.Code(err)
		}
		return resp.GetValues(), codes.OK
	}
	for _, id := range []string{"sbx-placed", "sbx-running"} {
		if got, code := open(id); code != codes.OK || got["OPENAI_API_KEY"] != "sk-1" || got["DB_URL"] != "pg://x" {
			t.Fatalf("%s: open = %v %v", id, got, code)
		}
	}
	if len(store.opened) != 2 || store.opened[0] != "n-owner/sbx-placed" {
		t.Fatalf("audit = %v", store.opened)
	}
	for id, want := range map[string]codes.Code{
		"sbx-elsewhr": codes.PermissionDenied, "sbx-closed": codes.PermissionDenied, "sbx-paused": codes.PermissionDenied,
		"sbx-moved": codes.FailedPrecondition, "sbx-none": codes.NotFound, "sbx-foreign": codes.FailedPrecondition,
		"sbx-unbound": codes.FailedPrecondition, "sbx-missing": codes.NotFound, "": codes.InvalidArgument,
	} {
		if _, code := open(id); code != want {
			t.Errorf("%s: open = %v, want %v", id, code, want)
		}
	}
	f.caller = "unknown-node"
	if _, code := open("sbx-running"); code != codes.PermissionDenied {
		t.Fatalf("unknown caller = %v", code)
	}
	f.caller, f.store.failRec = "owner-node", true
	if got, code := open("sbx-running"); code != codes.Unavailable || got != nil {
		t.Fatalf("unrecorded open = %v %v", got, code)
	}
}
