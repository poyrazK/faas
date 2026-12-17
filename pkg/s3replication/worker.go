package s3replication

import (
	"context"
	"errors"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

var errRevisionChanged = errors.New("object revision changed")

type Worker struct {
	Store     Repository
	Placement Placement
}

func (w Worker) RunOnce(ctx context.Context, policyID string) (bool, error) {
	work, err := w.Store.Claim(ctx, policyID)
	if err != nil || work == nil {
		return false, err
	}
	outcome := w.transfer(ctx, *work)
	scheduleRetry(*work, &outcome)
	finishCtx, finishCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer finishCancel()
	return true, w.Store.Finish(finishCtx, *work, outcome)
}

func blocked(code string) Outcome { return Outcome{State: "blocked", Code: code} }

func (w Worker) transfer(ctx context.Context, work Work) Outcome {
	multipart := work.plannedMultipart()
	if !multipart && work.UploadID == "" && !work.DeleteMarker && work.Size > 0 {
		preflight, cancel := context.WithTimeout(ctx, transferPreflightTimeout)
		defer cancel()
		limit, err := w.Placement.SinglePutLimit(preflight, work.Policy)
		if err != nil {
			return retry("placement_unavailable")
		}
		multipart = work.Size > limit
		if multipart {
			if err := w.Store.RenewTransferLease(preflight, work, multipartLeaseDuration); err != nil {
				return retry("checkpoint_unavailable")
			}
		}
	}
	deadline, lease := transferDeadline, leaseDuration
	if multipart {
		deadline, lease = multipartDeadline, multipartLeaseDuration
	}
	budget := deadline
	if !work.DeleteMarker && work.Size > 0 && work.Size <= MaxPilotObjectBytes {
		// A copy reads the source, writes the destination, and reads the
		// destination for verification. The signed transfers can all share
		// one gateway paced at its minimum supported rate.
		rate := api.MinObjectGatewayTransferBytesPerSecond
		seconds := (work.Size + rate - 1) / rate
		budget = max(deadline, 3*time.Duration(seconds)*time.Second+time.Minute)
	}
	transfer, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	if budget > deadline {
		done := make(chan struct{})
		go func() {
			defer close(done)
			w.renewTransferLease(transfer, work, lease)
			cancel()
		}()
		defer func() {
			cancel()
			<-done
		}()
	}
	return w.process(transfer, work, multipart)
}

// Renew the policy lease during a longer transfer. If the worker stops,
// another worker can claim the policy after the current lease expires.
func (w Worker) renewTransferLease(ctx context.Context, work Work, lease time.Duration) {
	ticker := time.NewTicker(lease / 2)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			renewal, stop := context.WithTimeout(ctx, transferPreflightTimeout)
			err := w.Store.RenewTransferLease(renewal, work, lease)
			stop()
			if err != nil {
				return
			}
		}
	}
}

func (w Worker) process(ctx context.Context, work Work, multipart bool) Outcome {
	if err := w.Placement.CheckVersioning(ctx, work.Policy); err != nil {
		return retry("placement_unavailable")
	}
	var corruption *CorruptionRepairIdentity
	if work.Repair != nil {
		if work.Prior.DeleteMarker || work.Prior.SourceVersion != work.SourceVersion ||
			work.Prior.TargetVersion != work.Repair.MissingTargetVersion {
			return blocked("repair_head_changed")
		}
		corruption = work.Repair.Corruption
	}
	if corruption != nil {
		if work.Prior.TargetETag != corruption.TargetETag {
			return blocked("repair_head_changed")
		}
		if work.DeleteMarker || work.Size < 0 || work.Size > MaxPilotObjectBytes ||
			(work.Multipart != nil && work.Size == 0) ||
			(work.UploadID != "" && work.Proof.SHA256 != corruption.SHA256) ||
			(work.Multipart != nil && work.Multipart.Preparing != nil && work.Multipart.Preparing.SHA256 != corruption.SHA256) {
			return blocked("invalid_corruption_repair_proof")
		}
	}
	if work.DeleteMarker {
		return w.processDeleteMarker(ctx, work)
	}
	if work.Multipart != nil {
		if work.UploadID == "" {
			return w.startMultipart(ctx, work, nil)
		}
		return w.resumeMultipart(ctx, work, nil)
	}
	// A prepared write can have committed even if its worker died. No
	// replacement attempt is admitted until there is a terminal receipt.
	if work.UploadID != "" {
		return w.reconcile(ctx, work)
	}
	source, err := w.Placement.Current(ctx, work.App, work.SourceBucket, work.Key)
	if err != nil {
		return retry("source_unavailable")
	}
	if source.ID != work.SourceVersion || source.Deleted {
		return Outcome{State: "superseded"}
	}
	if source.ETag != work.ETag {
		return blocked("source_revision_mismatch")
	}
	if work.Size < 0 || work.Size > MaxPilotObjectBytes {
		return blocked("pilot_size_limit")
	}
	if work.Prior.SourceVersion != "" && work.Repair == nil {
		if work.Prior.SourceVersion == work.SourceVersion {
			return Outcome{State: "superseded"}
		}
		// If the last copied version disappeared, an older version could
		// have become current by deletion. Keep the replica at its head.
		exists, err := w.Placement.HasVersion(ctx, work.App, work.SourceBucket, work.Key, work.Prior.SourceVersion, work.Prior.DeleteMarker)
		if err != nil {
			return retry("source_history_unavailable")
		}
		if !exists {
			return blocked("source_history_changed")
		}
	}
	if outcome := w.checkTarget(ctx, work); outcome.State != "" {
		return outcome
	}
	staged, err := w.Placement.Stage(ctx, work)
	if errors.Is(err, errRevisionChanged) {
		return blocked("source_revision_mismatch")
	}
	if err != nil {
		return retry("source_read_failed")
	}
	defer staged.Close()
	if corruption != nil && staged.Proof.SHA256 != corruption.SHA256 {
		return blocked("source_checksum_mismatch")
	}
	source, err = w.Placement.Current(ctx, work.App, work.SourceBucket, work.Key)
	if err != nil {
		return retry("source_unavailable")
	}
	if source.ID != work.SourceVersion || source.Deleted {
		return Outcome{State: "superseded"}
	}
	if source.ETag != work.ETag {
		return blocked("source_revision_mismatch")
	}
	if outcome := w.checkTarget(ctx, work); outcome.State != "" {
		return outcome
	}
	if multipart {
		work.Multipart = &MultipartCheckpoint{Preparing: &staged.Proof}
		if err := w.Store.SaveMultipartProgress(ctx, work); err != nil {
			return retry("checkpoint_unavailable")
		}
		return w.startMultipart(ctx, work, &staged)
	}
	match := work.Prior.TargetETag
	if work.Repair != nil && corruption == nil {
		match = ""
	}
	write, err := staged.Prepare(ctx, match)
	if err != nil {
		return retry("destination_sign_failed")
	}
	if err := w.Store.SaveAttempt(ctx, work, write.ID, staged.Proof); err != nil {
		return retry("checkpoint_unavailable")
	}
	work.UploadID, work.Proof = write.ID, staged.Proof
	// After admission, confirm the same destination version still owns the
	// head. An object written with the same ETag can have a different version.
	if outcome := w.checkTarget(ctx, work); outcome.State != "" {
		return outcome
	}
	// A response or a transport error is not a settlement. The tracked
	// receipt is the evidence used by both this worker and its successor.
	_ = write.Send(ctx)
	return w.reconcile(ctx, work)
}

func (w Worker) checkTarget(ctx context.Context, work Work) Outcome {
	if work.Repair != nil && work.Repair.Corruption == nil {
		return checkRepairDestination(ctx, w.Placement, work)
	}
	target, err := w.Placement.Current(ctx, work.App, work.TargetBucket, work.Key)
	if err != nil {
		return retry("destination_unavailable")
	}
	if target.Deleted != work.Prior.DeleteMarker || target.ID != work.Prior.TargetVersion || target.ETag != work.Prior.TargetETag {
		return blocked("destination_conflict")
	}
	return Outcome{}
}

func (w Worker) reconcile(ctx context.Context, work Work) Outcome {
	receipt, err := w.Store.Receipt(ctx, work)
	if errors.Is(err, ErrReceiptMissing) {
		return blocked("write_receipt_missing")
	}
	if err != nil {
		return retry("write_receipt_unavailable")
	}
	if receipt.Phase != "settled" {
		return retry("awaiting_write_receipt")
	}
	if receipt.Status == "failed" || receipt.Status == "rejected" {
		if outcome := w.checkTarget(ctx, work); outcome.State != "" {
			return outcome
		}
		return retryFailedWrite(work, "destination_write_failed")
	}
	return w.verifyCompleted(ctx, work, receipt)
}

func (w Worker) verifyCompleted(ctx context.Context, work Work, receipt Receipt) Outcome {
	if receipt.Status != "completed" || !immutableID(receipt.Version) ||
		receipt.Version == work.Prior.TargetVersion || !validETag(receipt.ETag) || receipt.Size != work.Size {
		return blocked("invalid_write_receipt")
	}
	if err := w.Placement.Verify(ctx, work, receipt); err != nil {
		if errors.Is(err, errRevisionChanged) {
			return blocked("destination_verification_failed")
		}
		return retry("destination_verification_unavailable")
	}
	target, err := w.Placement.Current(ctx, work.App, work.TargetBucket, work.Key)
	if err != nil {
		return retry("destination_unavailable")
	}
	if target.Deleted || target.ID != receipt.Version || target.ETag != receipt.ETag {
		return blocked("destination_conflict")
	}
	return Outcome{State: "completed", TargetVersion: receipt.Version, TargetETag: receipt.ETag}
}

func validETag(value string) bool {
	return (api.ObjectSignRequest{Method: "GET", IfMatch: value}).ValidSignedConditionalRead()
}
