package s3replication

import (
	"errors"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestSettleFailedDeleteMarkerSeparatesPreconditionConflicts(t *testing.T) {
	work := Work{DeleteReceiptID: "receipt", Key: "key"}
	work.TargetBucket = "target"
	for code, want := range map[string]string{
		"precondition_failed": "destination_conflict",
		"preparation_failed":  "destination_deletion_failed",
	} {
		got := Worker{}.settleDeleteMarker(t.Context(), work, api.ObjectDeletion{
			ID: "receipt", BucketID: "target", Key: "key", State: "failed", LastErrorCode: code,
		})
		if got.State != "blocked" || got.Code != want || !got.ClearAttempt {
			t.Fatalf("%s settled as %+v, want blocked %s", code, got, want)
		}
	}
}

func TestDeleteMarkerRefusalsBlockButOutagesRetry(t *testing.T) {
	for status, want := range map[int]bool{
		http.StatusBadRequest:          true,
		http.StatusNotImplemented:      true,
		http.StatusUnprocessableEntity: true,
		http.StatusConflict:            false, // versioning may still be propagating
		http.StatusServiceUnavailable:  false, // busy key or outage
		http.StatusTooManyRequests:     false,
	} {
		err := &api.APIError{Problem: api.Problem{Status: status}}
		if got := deleteMarkerRefused(err); got != want {
			t.Fatalf("status %d: refused = %t, want %t", status, got, want)
		}
	}
	if deleteMarkerRefused(errors.New("connection reset")) {
		t.Fatal("a transport error must stay retryable")
	}
}
