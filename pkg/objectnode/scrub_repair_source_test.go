package objectnode

import (
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectchecksum"
)

func TestLiveMultipartRepairRejectsElapsedActiveUpload(t *testing.T) {
	primary, _ := replicationPair(t)
	upload := newMultipart(t, primary, objectchecksum.Policy{})
	part := multipartPart(t, primary, upload, 1, []byte("original part"))
	head, err := primary.ReplicationStatus()
	if err != nil {
		t.Fatal(err)
	}
	request := ReplicationRepairRequest{
		Primary: ScrubRepairPrimarySource{
			ScrubRepairReplicaSource: ScrubRepairReplicaSource{
				StreamID: head.StreamID, NodeID: head.NodeID, AppliedSequence: head.AppliedSequence, AppliedHash: head.AppliedHash,
			},
			Epoch: head.Epoch,
		},
		Targets: []ScrubTarget{{
			Kind: "part", Bucket: upload.Bucket, Generation: upload.Generation, Key: upload.Key,
			UploadID: upload.ID, PartNumber: part.Number, BlobID: part.Object.ID, Size: part.Object.Size, SHA256: part.Object.SHA256,
		}},
		Length: part.Object.Size,
	}
	file, err := primary.OpenReplicationRepair(t.Context(), request)
	if err != nil || file == nil {
		t.Fatal("live part is unavailable", err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}

	// Model an elapsed deadline while the stored upload is still active and
	// its exact part remains on disk. Expiry cleanup has not run.
	upload.ExpiresAt = time.Now().Add(-time.Minute)
	upload.CreatedAt = upload.ExpiresAt.Add(-api.ObjectMultipartUploadTTL)
	primary.mu.Lock()
	err = primary.writeMultipart(upload)
	primary.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	for _, length := range []int64{0, request.Length} {
		request.Length = length
		file, err := primary.OpenReplicationRepair(t.Context(), request)
		if file != nil {
			_ = file.Close()
		}
		if file != nil || !errors.Is(err, ErrPrecondition) {
			t.Fatal("accepted a part past its upload deadline", length, err)
		}
	}
}
