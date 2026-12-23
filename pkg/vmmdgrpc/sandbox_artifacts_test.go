// adr: 20261214153100. Exercise the actual guest protocol and local storage.
package vmmdgrpc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/agentartifacts"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/storage"
)

func TestAgentArtifactGuestRoundTrip(t *testing.T) {
	ctx := t.Context()
	store, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{sandboxStorage: store}
	account, id := uuid.NewString(), uuid.NewString()
	source := bytes.Repeat([]byte{0, 0xff, 0x01, 0xf0}, 65536)
	var dest bytes.Buffer
	guest := func(_ context.Context, r sandboxproto.Request, c *sandboxproto.Call) (any, error) {
		switch r.Op {
		case sandboxproto.OpFileRead:
			if r.Path != "data.bin" {
				return nil, errors.New("unexpected guest path")
			}
			_, err := c.Data().Write(source)
			return sandboxproto.TransferResult{Bytes: int64(len(source))}, err
		case sandboxproto.OpFileWrite:
			if r.Path != "other/target.bin" || r.Mode != 0o600 || !r.Parents {
				return nil, errors.New("bad destination")
			}
			n, err := c.ReadUpload(&dest, r.MaxBytes)
			return sandboxproto.TransferResult{Bytes: n}, err
		}
		return nil, errors.New("unexpected guest operation")
	}
	save := &vmmdpb.RunSandboxAction{ActionId: id, Kind: api.SandboxExecActionArtifactSave, Exec: &vmmdpb.RunSandboxExecAction{Path: "/workspace/data.bin"}}
	raw, err := s.transferAgentArtifact(ctx, execGuest(t, guest), account, save)
	var receipt api.AgentArtifactReceipt
	if err != nil || json.Unmarshal(raw, &receipt) != nil || receipt.Bytes != int64(len(source)) || receipt.SHA256 != agentartifacts.Digest(source) || len(raw) > 200 {
		t.Fatalf("save: %s %v", raw, err)
	}
	get := &vmmdpb.RunSandboxAction{ActionId: uuid.NewString(), Kind: api.SandboxExecActionArtifactImport, Exec: &vmmdpb.RunSandboxExecAction{Path: "other/target.bin"}, Key: id, Text: receipt.SHA256}
	if _, err := s.transferAgentArtifact(ctx, execGuest(t, guest), uuid.NewString(), get); err == nil || dest.Len() != 0 {
		t.Fatal("cross-account import")
	}
	get.Text = agentartifacts.Digest([]byte("modified"))
	if _, err := s.transferAgentArtifact(ctx, execGuest(t, guest), account, get); err == nil || dest.Len() != 0 {
		t.Fatal("corrupt import wrote data")
	}
	get.Text = receipt.SHA256
	if _, err := s.transferAgentArtifact(ctx, execGuest(t, guest), account, get); err != nil || !bytes.Equal(dest.Bytes(), source) {
		t.Fatalf("binary import: %v, size %d", err, dest.Len())
	}
	save.Exec.Path = "../data.bin"
	if _, err := s.transferAgentArtifact(ctx, execGuest(t, guest), account, save); err == nil {
		t.Fatal("accepted traversal")
	}
}

func TestAgentArtifactIncompleteReadIsNotPublished(t *testing.T) {
	store, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{sandboxStorage: store}
	for _, n := range []int{1, api.AgentArtifactMaxBytes + 1} {
		id, account := uuid.NewString(), uuid.NewString()
		guest := execGuest(t, func(_ context.Context, r sandboxproto.Request, c *sandboxproto.Call) (any, error) {
			if r.MaxBytes != api.AgentArtifactMaxBytes+1 {
				return nil, errors.New("incorrect transfer cap")
			}
			_, err := c.Data().Write(make([]byte, n))
			return sandboxproto.TransferResult{Bytes: int64(n), Truncated: n == 1}, err
		})
		if _, err := s.saveAgentArtifact(t.Context(), guest, account, id, "input"); err == nil {
			t.Fatal("published truncated file")
		}
		if _, err := store.Get(t.Context(), agentartifacts.Key(account, id)); !errors.Is(err, storage.ErrNotFound) {
			t.Fatalf("object persisted: %v", err)
		}
	}
}
