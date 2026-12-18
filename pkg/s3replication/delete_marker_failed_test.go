package s3replication

import (
	"context"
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

type refusingMarkerPlacement struct {
	Placement
	source, target Version
	refusal        error
}

func (p refusingMarkerPlacement) FindDeleteMarkerReceipt(context.Context, Work) (api.ObjectDeletion, bool, error) {
	return api.ObjectDeletion{}, false, nil
}

func (p refusingMarkerPlacement) Current(_ context.Context, _, bucket, _ string) (Version, error) {
	if bucket == "source" {
		return p.source, nil
	}
	return p.target, nil
}

func (p refusingMarkerPlacement) DeleteMarker(context.Context, Work) (api.ObjectDeletion, error) {
	return api.ObjectDeletion{}, p.refusal
}

func TestDeleteMarkerRefusalBlocksAndChecksOnlySavedAttempts(t *testing.T) {
	work := Work{Key: "key", SourceVersion: "marker", DeleteReceiptID: "saved-receipt", Prior: Head{TargetVersion: "current"}}
	work.SourceBucket, work.TargetBucket = "source", "target"
	placement := refusingMarkerPlacement{
		source: Version{ID: "marker", Deleted: true}, target: Version{ID: "current"},
		refusal: &api.APIError{Problem: api.Problem{Status: http.StatusNotImplemented}},
	}
	got := Worker{Placement: placement}.processDeleteMarker(t.Context(), work)
	if got.State != "blocked" || got.Code != "destination_deletion_rejected" || !got.RequireUnadmittedDelete {
		t.Fatalf("resumed refusal = %+v, want blocked with an admission re-check", got)
	}

	// A pre-versioning head blocks before any receipt is created, so a fresh
	// attempt has nothing for the store to re-check.
	work.DeleteReceiptID, work.Prior.TargetVersion, placement.target.ID = "", "null", "null"
	got = Worker{Placement: placement}.processDeleteMarker(t.Context(), work)
	if got.State != "blocked" || got.Code != "destination_unversioned_head" || got.RequireUnadmittedDelete {
		t.Fatalf("fresh null head = %+v, want blocked without an admission re-check", got)
	}
}
