// adr: 20261214133500 — workspace checkpoint actions share the persist protocol.
package vmmdgrpc_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

type checkpointVMM struct{ *workspaceVMM }

func (*checkpointVMM) RunSandboxTask(context.Context, string, string, []string, time.Duration, int64) (fcvm.SandboxTaskResult, error) {
	panic("a checkpoint must not execute a guest command")
}

func TestSandboxCheckpointWaitsForStorage(t *testing.T) {
	for _, recorded := range []bool{true, false} {
		store := &memStorage{blob: map[string][]byte{}}
		vmm := &checkpointVMM{&workspaceVMM{sandboxRunVMM: newSandboxRunVMM()}}
		stream := bootSandbox(t, newWorkspaceClient(t, vmm, store))
		id := uuid.NewString()
		req := &vmmdpb.RunSandboxAction{ActionId: id, Kind: api.SandboxExecActionCheckpoint, Exec: &vmmdpb.RunSandboxExecAction{}}
		if err := stream.Send(&vmmdpb.RunSandboxRequest{Frame: &vmmdpb.RunSandboxRequest_Action{Action: req}}); err != nil {
			t.Fatal(err)
		}
		ev := recvUntil(t, stream, func(e *vmmdpb.RunSandboxEvent) bool {
			return e.GetPersistRequested() != nil || e.GetActionDone() != nil
		})
		grant := granted()
		grant.SnapshotId = sandboxproto.JobArchiveSnapshotID("sbx-1", id)
		grant.RequestId = ev.GetPersistRequested().GetRequestId()
		if !strings.HasPrefix(grant.RequestId, sandboxproto.JobArchiveRequestPrefix+id+"/") {
			t.Fatalf("reservation did not use the queued action ID: %v", ev)
		}
		if err := stream.Send(&vmmdpb.RunSandboxRequest{Frame: &vmmdpb.RunSandboxRequest_PersistGrant{PersistGrant: grant}}); err != nil {
			t.Fatal(err)
		}
		ev = recvUntil(t, stream, func(e *vmmdpb.RunSandboxEvent) bool {
			return e.GetPersistDone() != nil || e.GetActionDone() != nil
		})
		if ev.GetPersistDone().GetSnapshotId() != grant.SnapshotId || store.keys()[snapshotKey] != workspaceArchive || vmm.archives[0].Path != "." {
			t.Fatalf("workspace not archived: %v", ev)
		}
		ack := &vmmdpb.RunSandboxPersistRecorded{RequestId: grant.RequestId, Recorded: recorded}
		if err := stream.Send(&vmmdpb.RunSandboxRequest{Frame: &vmmdpb.RunSandboxRequest_PersistRecorded{PersistRecorded: ack}}); err != nil {
			t.Fatal(err)
		}
		done := recvUntil(t, stream, func(e *vmmdpb.RunSandboxEvent) bool { return e.GetActionDone() != nil }).GetActionDone()
		if !recorded {
			if done.GetExitCode() == 0 || len(done.GetOutput()) != 0 || done.GetError() == "" {
				t.Fatalf("unrecorded checkpoint returned: %v", done)
			}
			continue
		}
		var receipt api.PersistSandboxWorkspaceResponse
		if done.GetExitCode() != 0 || done.GetActionId() != id || json.Unmarshal(done.GetOutput(), &receipt) != nil ||
			receipt.SnapshotID != grant.SnapshotId || receipt.Bytes != int64(len(workspaceArchive)) || receipt.Entries != 4 ||
			receipt.ExpiresAt.UnixMilli() != grant.ExpiresAtUnixMs || strings.Contains(string(done.GetOutput()), snapshotKey) {
			t.Fatalf("checkpoint receipt: %v", done)
		}
	}
}
