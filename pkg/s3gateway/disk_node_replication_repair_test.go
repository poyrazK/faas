package s3gateway

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectnode"
)

func TestDiskReplicationRepairRequiresSignedExactBoundedRequest(t *testing.T) {
	store, handler, _, _, source := replicaDiskFixture(t)
	object, err := store.Put(t.Context(), "test-bucket", "key", strings.NewReader("data"), 4, objectnode.PutOptions{})
	if err != nil {
		t.Fatal(err)
	}
	head, err := source.Head(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// A different bucket generation must fail even when the blob ID and digest match.
	request := objectnode.ReplicationRepairRequest{
		Primary: objectnode.ScrubRepairPrimarySource{
			ScrubRepairReplicaSource: objectnode.ScrubRepairReplicaSource{
				StreamID: head.StreamID, NodeID: head.NodeID, AppliedSequence: head.AppliedSequence, AppliedHash: head.AppliedHash,
			},
			Epoch: head.Epoch,
		},
		Targets: []objectnode.ScrubTarget{{
			Kind: "object", Bucket: "test-bucket", Generation: uuid.NewString(), Key: object.Key,
			BlobID: object.ID, Size: object.Size, SHA256: object.SHA256,
		}},
		Length: object.Size,
	}
	path := "/?" + objectnode.ReplicationQuery + "=" + objectnode.ReplicationRepairObjects
	headers := http.Header{"Content-Type": {"application/json"}}
	encode := func(request objectnode.ReplicationRepairRequest) []byte {
		t.Helper()
		data, err := json.Marshal(request)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	assertStatus := func(r *http.Request, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatal("unexpected repair response", w.Code, want, w.Body.String())
		}
	}
	data := encode(request)
	assertStatus(httptest.NewRequest(http.MethodPost, path, bytes.NewReader(data)), http.StatusForbidden)
	assertStatus(signedDurabilityRequest(t, t.Context(), http.MethodPost, path, data, headers), http.StatusPreconditionFailed)
	tampered := signedDurabilityRequest(t, t.Context(), http.MethodPost, path, data, headers)
	request.Length--
	tampered.Body = io.NopCloser(bytes.NewReader(encode(request)))
	assertStatus(tampered, http.StatusBadRequest)

	request.Length = api.ObjectNodeReplicationChunkBytes + 1
	request.Targets[0].Size = request.Length
	assertStatus(signedDurabilityRequest(t, t.Context(), http.MethodPost, path, encode(request), headers), http.StatusBadRequest)

	target := request.Targets[0]
	target.Size = object.Size
	targetBody, err := json.Marshal(target)
	if err != nil {
		t.Fatal(err)
	}
	probe := objectnode.ReplicationRepairAvailabilityRequest{
		Primary: request.Primary,
		Entries: []objectnode.ScrubRepairBatchEntry{{FindingID: fmt.Sprintf("%x", sha256.Sum256(targetBody)), Target: target}},
	}
	probeBody, err := json.Marshal(probe)
	if err != nil {
		t.Fatal(err)
	}
	probePath := "/?" + objectnode.ReplicationQuery + "=" + objectnode.ReplicationRepairAvailability
	assertStatus(httptest.NewRequest(http.MethodPost, probePath, bytes.NewReader(probeBody)), http.StatusForbidden)
	assertStatus(signedDurabilityRequest(t, t.Context(), http.MethodPost, probePath+"&extra=1", probeBody, headers), http.StatusBadRequest)
	assertStatus(signedDurabilityRequest(t, t.Context(), http.MethodPost, probePath, probeBody, headers), http.StatusOK)
}
