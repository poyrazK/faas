package s3replication

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

func (w Worker) processDeleteMarker(ctx context.Context, work Work) Outcome {
	if work.DeleteReceiptID == "" {
		source, err := w.Placement.Current(ctx, work.App, work.SourceBucket, work.Key)
		if err != nil {
			return retry("source_unavailable")
		}
		if source.ID != work.SourceVersion || !source.Deleted {
			return Outcome{State: "superseded"}
		}
		if outcome := w.checkTarget(ctx, work); outcome.State != "" {
			return outcome
		}
		work.DeleteReceiptID = uuid.NewString()
		if err := w.Store.SaveDeleteAttempt(ctx, work, work.DeleteReceiptID); err != nil {
			return retry("checkpoint_unavailable")
		}
	}

	// The journal arbitrates retries of this ID, including requests that
	// reached the control API but lost their response. An admitted attempt
	// must settle before later work can change this destination key.
	receipt, err := w.Placement.DeleteMarker(ctx, work)
	if err != nil {
		return retry("destination_deletion_unavailable")
	}
	if receipt.ID != work.DeleteReceiptID || receipt.BucketID != work.TargetBucket || receipt.Key != work.Key || receipt.Selector != "" {
		return blocked("invalid_delete_receipt")
	}
	switch receipt.State {
	case "prepared", "dispatched":
		return retry("awaiting_delete_receipt")
	case "failed":
		// A terminal failed journal proves there is no marker to recover.
		// An operator retry can admit a fresh attempt after checking both heads.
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
