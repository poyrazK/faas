package s3replication

import (
	"context"
	"errors"
	"net/http"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

func (w Worker) processDeleteMarker(ctx context.Context, work Work) Outcome {
	resuming := work.DeleteReceiptID != ""
	if resuming {
		receipt, admitted, err := w.Placement.FindDeleteMarkerReceipt(ctx, work)
		if err != nil {
			return retry("destination_deletion_unavailable")
		}
		if admitted {
			return w.settleDeleteMarker(ctx, work, receipt)
		}
	}

	source, err := w.Placement.Current(ctx, work.App, work.SourceBucket, work.Key)
	if err != nil {
		return retry("source_unavailable")
	}
	if source.ID != work.SourceVersion || !source.Deleted {
		return Outcome{State: "superseded", RequireUnadmittedDelete: resuming}
	}
	if outcome := w.checkTarget(ctx, work); outcome.State != "" {
		outcome.RequireUnadmittedDelete = resuming && outcome.State == "blocked"
		return outcome
	}
	if work.Prior.TargetVersion == "null" {
		// An object written before versioning has no public version the
		// destination can guard on; a guarded marker request always fails.
		return Outcome{State: "blocked", Code: "destination_unversioned_head", RequireUnadmittedDelete: resuming}
	}
	if !resuming {
		work.DeleteReceiptID = uuid.NewString()
		if err := w.Store.SaveDeleteAttempt(ctx, work, work.DeleteReceiptID); err != nil {
			return retry("checkpoint_unavailable")
		}
	}

	receipt, err := w.Placement.DeleteMarker(ctx, work)
	if deleteMarkerRefused(err) {
		// The destination refused before admitting a journal, so the same
		// request can never succeed. A resumed attempt's receipt is already
		// saved, so the store re-checks its admission first; a fresh
		// attempt's receipt exists only in this pass.
		return Outcome{State: "blocked", Code: "destination_deletion_rejected", RequireUnadmittedDelete: resuming}
	}
	if err != nil {
		return retry("destination_deletion_unavailable")
	}
	return w.settleDeleteMarker(ctx, work, receipt)
}

// An admitted attempt must settle before later work changes the destination key.
func (w Worker) settleDeleteMarker(ctx context.Context, work Work, receipt api.ObjectDeletion) Outcome {
	if receipt.ID != work.DeleteReceiptID || receipt.BucketID != work.TargetBucket || receipt.Key != work.Key || receipt.Selector != "" {
		return blocked("invalid_delete_receipt")
	}
	switch receipt.State {
	case "prepared", "dispatched":
		return retry("awaiting_delete_receipt")
	case "failed":
		// A terminal failed journal proves there is no marker to recover.
		// An operator retry can admit a fresh attempt after checking both heads.
		if receipt.LastErrorCode == "precondition_failed" {
			// The destination head moved away from the replicated revision.
			return Outcome{State: "blocked", Code: "destination_conflict", ClearAttempt: true}
		}
		return Outcome{State: "blocked", Code: "destination_deletion_failed", ClearAttempt: true}
	case "completed":
		if !receipt.DeleteMarker || !immutableID(receipt.VersionID) || receipt.VersionID == work.Prior.TargetVersion {
			return blocked("invalid_delete_receipt")
		}
		target, err := w.Placement.Current(ctx, work.App, work.TargetBucket, work.Key)
		if err != nil {
			return retry("destination_unavailable")
		}
		if !target.Deleted || target.ID != receipt.VersionID {
			return blocked("destination_conflict")
		}
		return Outcome{State: "completed", TargetVersion: receipt.VersionID}
	default:
		return blocked("invalid_delete_receipt")
	}
}

func (p APIPlacement) DeleteMarker(ctx context.Context, work Work) (api.ObjectDeletion, error) {
	expected := work.Prior.TargetVersion
	if expected == "" {
		expected = api.ObjectDeletionExpectAbsent
	}
	return p.Client.CreateObjectDeletion(ctx, work.App, work.TargetBucket, api.ObjectDeletionRequest{
		ID: work.DeleteReceiptID, Key: work.Key, ExpectedCurrentVersionID: expected,
	})
}

func (p APIPlacement) FindDeleteMarkerReceipt(ctx context.Context, work Work) (api.ObjectDeletion, bool, error) {
	receipt, err := p.Client.GetObjectDeletion(ctx, work.App, work.TargetBucket, work.DeleteReceiptID)
	var problem *api.APIError
	if errors.As(err, &problem) && problem.Problem.Status == http.StatusNotFound {
		return api.ObjectDeletion{}, false, nil
	}
	return receipt, err == nil, err
}

func (p APIPlacement) hasDeleteMarker(ctx context.Context, app, bucket, key, version string) (bool, error) {
	req := api.ObjectVersionListRequest{Prefix: key, Limit: api.MaxObjectS3ListItems}
	seen := make(map[string]bool)
	for range api.ObjectDeletionHistoryPages {
		page, err := p.Client.ListObjectBucketVersions(ctx, app, bucket, req)
		if err != nil {
			return false, err
		}
		cursor := sourceVersionCursor{req.KeyMarker, req.VersionIDMarker}
		if _, err := validateSourceVersionPage(key, cursor, page, int(req.Limit)); err != nil {
			return false, err
		}
		for _, item := range page.Items {
			if item.Key == key && item.VersionID == version {
				if item.DeleteMarker {
					return true, nil
				}
				return false, errors.New("replication marker version changed type")
			}
		}
		if page.NextKeyMarker != key {
			return false, nil
		}
		if page.NextVersionIDMarker == "" || seen[page.NextVersionIDMarker] {
			return false, errors.New("invalid replication marker history boundary")
		}
		seen[page.NextVersionIDMarker] = true
		req.KeyMarker, req.VersionIDMarker = key, page.NextVersionIDMarker
	}
	return false, errors.New("replication marker history exceeded the page limit")
}

// deleteMarkerRefused reports a definitive refusal of the guarded marker
// request. Conflicts (409) stay retryable: versioning may still be
// propagating; busy keys and outages answer 5xx.
func deleteMarkerRefused(err error) bool {
	var problem *api.APIError
	if !errors.As(err, &problem) {
		return false
	}
	switch problem.Problem.Status {
	case http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound, http.StatusMethodNotAllowed,
		http.StatusPreconditionFailed, http.StatusUnprocessableEntity, http.StatusNotImplemented:
		return true
	}
	return false
}
