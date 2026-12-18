package s3replication

import (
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
