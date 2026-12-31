// adr: 20261228053000 §3 — schedd relays a volume file write and its answer
// whole; a pool without a node to take it is Unavailable, which agentd tries
// again.
package scheddgrpc_test

import (
	"context"
	"slices"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/sched"
)

func TestWriteSandboxVolumeFilesIsRelayed(t *testing.T) {
	ctx := context.Background()
	runner := &fakeSandboxRunner{volumeAnswer: &vmmdpb.WriteSandboxVolumeFilesResponse{Stored: true, SizeBytes: 5, DataChunks: 6, UploadedBytes: 7,
		Failures: []*vmmdpb.SandboxVolumeFileFailure{{UploadId: "u", Message: "full"}}}}
	cli := sandboxScheddClient(t, runner)
	req := &scheddpb.WriteSandboxVolumeFilesRequest{PreferredNodeId: "agents-9", AccountId: uuid.NewString(), VolumeId: uuid.NewString(),
		BaseVersionId: uuid.NewString(), VersionId: uuid.NewString(), SizeGb: 3,
		NodeIds: []string{"agents-9", "agents-1"},
		Files: []*scheddpb.SandboxVolumeFile{{UploadId: "u", Path: "/a", Mode: 0o600, SizeBytes: 4, Sha256: "s"},
			{UploadId: "m", Path: "/b", Operation: "move", ToPath: "/c"}, {UploadId: "d", Path: "/d", Operation: "delete", Recursive: true}}}
	resp, err := cli.WriteSandboxVolumeFiles(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if want := (&scheddpb.WriteSandboxVolumeFilesResponse{NodeId: "agents-1", Stored: true, SizeBytes: 5, DataChunks: 6, UploadedBytes: 7,
		Failures: []*scheddpb.SandboxVolumeFileFailure{{UploadId: "u", Message: "full"}}}); !proto.Equal(resp, want) {
		t.Fatalf("answer = %v", resp)
	}
	if want := (&vmmdpb.WriteSandboxVolumeFilesRequest{AccountId: req.AccountId, VolumeId: req.VolumeId, BaseVersionId: req.BaseVersionId,
		VersionId: req.VersionId, SizeGb: 3, Files: []*vmmdpb.SandboxVolumeFile{{UploadId: "u", Path: "/a", Mode: 0o600, SizeBytes: 4, Sha256: "s"},
			{UploadId: "m", Path: "/b", Operation: "move", ToPath: "/c"}, {UploadId: "d", Path: "/d", Operation: "delete", Recursive: true}}}); runner.volumeWrite.PreferredNodeID != "agents-9" ||
		!slices.Equal(runner.volumeWrite.NodeIDs, req.NodeIds) || !proto.Equal(runner.volumeWrite.Request, want) {
		t.Fatalf("request = %+v", runner.volumeWrite)
	}
	placed, err := cli.PlaceSandboxVolumeWrite(ctx, &scheddpb.PlaceSandboxVolumeWriteRequest{PreferredNodeId: "agents-9"})
	if err != nil || !slices.Equal(placed.GetNodeIds(), []string{"agents-9", "agents-1"}) {
		t.Fatalf("placed = %v, %v", placed, err)
	}
	runner.err = sched.ErrNoVolumeWriteNode
	if _, err := cli.PlaceSandboxVolumeWrite(ctx, &scheddpb.PlaceSandboxVolumeWriteRequest{}); status.Code(err) != codes.Unavailable {
		t.Fatalf("place without a node: %v", err)
	}
	if _, err := cli.WriteSandboxVolumeFiles(ctx, req); status.Code(err) != codes.Unavailable {
		t.Fatalf("no node: %v", err)
	}
	req.VolumeId = "data"
	if _, err := cli.WriteSandboxVolumeFiles(ctx, req); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("a bad volume: %v", err)
	}
}
