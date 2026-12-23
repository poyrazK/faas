package s3replication

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"maps"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// Prepare is journaled before session creation. The stable resume fingerprint
// lets the control API return the same session if creation was acknowledged
// to the backend and the worker never received its upload ID.
func (w Worker) startMultipart(ctx context.Context, work Work, staged *StagedPayload) Outcome {
	if work.Multipart.Preparing == nil {
		return blocked("invalid_multipart_checkpoint")
	}
	proof := *work.Multipart.Preparing
	upload, err := w.Placement.BeginMultipart(ctx, work, proof)
	if errors.Is(err, errMultipartUnsupported) {
		if staged != nil {
			// The capability check ran before this worker's first create.
			return Outcome{State: "blocked", Code: "multipart_unsupported", ClearAttempt: true}
		}
		id, lookupErr := w.Store.FindMultipartAttempt(ctx, work, proof)
		if lookupErr != nil {
			return retry("multipart_creation_pending")
		}
		if id == "" {
			return Outcome{State: "blocked", Code: "multipart_unsupported", ClearAttempt: true}
		}
		// A previous create can have committed even though the placement
		// no longer advertises multipart support.
		work.UploadID = id
		upload, err = w.Placement.GetMultipart(ctx, work)
		if err == nil && upload.ID != id {
			return blocked("invalid_multipart_session")
		}
	}
	if err != nil {
		return retry("multipart_creation_pending")
	}
	work.UploadID, work.Proof = upload.ID, proof
	work.Multipart = &MultipartCheckpoint{PartSize: upload.PartSizeBytes}
	if !matchesMultipart(work, upload) {
		return blocked("invalid_multipart_session")
	}
	if err := w.Store.SaveAttempt(ctx, work, upload.ID, proof); err != nil {
		return retry("checkpoint_unavailable")
	}
	return w.resumeMultipart(ctx, work, staged)
}

func (w Worker) resumeMultipart(ctx context.Context, work Work, staged *StagedPayload) Outcome {
	upload, err := w.Placement.GetMultipart(ctx, work)
	if err != nil {
		var problem *api.APIError
		if errors.As(err, &problem) && problem.Problem.Status == http.StatusNotFound {
			return blocked("multipart_receipt_missing")
		}
		return retry("multipart_session_unavailable")
	}
	if !matchesMultipart(work, upload) {
		return blocked("invalid_multipart_session")
	}
	switch upload.State {
	case "completed":
		return w.verifyMultipartCompletion(ctx, work, upload)
	case "aborted", "expired":
		current, outcome := w.multipartSourceCurrent(ctx, work)
		if outcome.State != "" {
			return outcome
		}
		if !current {
			return Outcome{State: "superseded", ClearAttempt: true}
		}
		if outcome := w.checkTarget(ctx, work); outcome.State != "" {
			return outcome
		}
		return retryFailedWrite(work, "multipart_upload_ended")
	case "completing", "completing_conditional":
		if !work.Multipart.Completing {
			return blocked("unexpected_multipart_completion")
		}
		return retry("awaiting_multipart_completion")
	case "initiating", "aborting":
		return retry("multipart_session_pending")
	case "active":
	default:
		return blocked("invalid_multipart_session")
	}
	if upload.CompletionErrorCode != "" {
		if outcome := w.checkTarget(ctx, work); outcome.State != "" {
			return outcome
		}
		return blocked("multipart_completion_failed")
	}
	if !upload.ExpiresAt.After(time.Now()) {
		return retry("multipart_expiration_pending")
	}
	if outcome := w.checkMultipartSource(ctx, work); outcome.State != "" {
		return outcome
	}
	if outcome := w.checkTarget(ctx, work); outcome.State != "" {
		return outcome
	}
	if !work.Multipart.Completing && staged == nil {
		payload, err := w.Placement.Stage(ctx, work)
		if errors.Is(err, errRevisionChanged) {
			return blocked("source_revision_mismatch")
		}
		if err != nil {
			return retry("source_read_failed")
		}
		defer payload.Close()
		staged = &payload
	}
	var source io.ReaderAt
	if staged != nil {
		if staged.Proof.SHA256 != work.Proof.SHA256 {
			return blocked("source_revision_mismatch")
		}
		source = staged.Data
	}
	if outcome := w.verifyMultipartParts(ctx, work, upload.PartCount, source); outcome.State != "" {
		return outcome
	}
	if outcome := w.checkMultipartSource(ctx, work); outcome.State != "" {
		return outcome
	}
	if outcome := w.checkTarget(ctx, work); outcome.State != "" {
		return outcome
	}
	parts := make([]api.ObjectMultipartCompletedPart, 0, upload.PartCount)
	for n := int32(1); n <= upload.PartCount; n++ {
		part := work.Multipart.Parts[n]
		parts = append(parts, api.ObjectMultipartCompletedPart{PartNumber: n, ETag: part.ETag, ChecksumSHA256: part.SHA256})
	}
	if !work.Multipart.Completing {
		work.Multipart.Completing = true
		if err := w.Store.SaveMultipartProgress(ctx, work); err != nil {
			return retry("checkpoint_unavailable")
		}
	}
	// The upload ID and complete part list are durable before submitting.
	// On success and ambiguity alike, reconcile the version from the session.
	done, err := w.Placement.CompleteMultipart(ctx, work, parts)
	if err != nil {
		return retry("multipart_completion_unavailable")
	}
	if done.State != "completed" {
		return retry("awaiting_multipart_completion")
	}
	if !matchesMultipart(work, done) {
		return blocked("invalid_multipart_session")
	}
	return w.verifyMultipartCompletion(ctx, work, done)
}

func (w Worker) verifyMultipartCompletion(ctx context.Context, work Work, upload api.ObjectMultipartUpload) Outcome {
	if !work.Multipart.Completing || len(work.Multipart.Parts) != int(upload.PartCount) {
		return blocked("unexpected_multipart_completion")
	}
	return w.verifyCompleted(ctx, work, Receipt{Status: "completed", Phase: "settled",
		Version: upload.VersionID, ETag: upload.ETag, Size: upload.SizeBytes})
}

func (w Worker) multipartSourceCurrent(ctx context.Context, work Work) (bool, Outcome) {
	source, err := w.Placement.Current(ctx, work.App, work.SourceBucket, work.Key)
	if err != nil {
		return false, retry("source_unavailable")
	}
	if source.ID != work.SourceVersion || source.Deleted {
		return false, Outcome{}
	}
	if source.ETag != work.ETag {
		return false, blocked("source_revision_mismatch")
	}
	return true, Outcome{}
}

func (w Worker) checkMultipartSource(ctx context.Context, work Work) Outcome {
	current, outcome := w.multipartSourceCurrent(ctx, work)
	if outcome.State != "" || current {
		return outcome
	}
	// The caller observed an active session. The control API refuses aborts
	// for completions; only a later terminal observation can release this key.
	if err := w.Placement.AbortMultipart(ctx, work); err != nil {
		return retry("multipart_abort_unavailable")
	}
	return retry("multipart_abort_pending")
}

func matchesMultipart(w Work, u api.ObjectMultipartUpload) bool {
	p := w.Proof
	if !immutableID(u.ID) || u.ID != w.UploadID || u.Key != w.Key || u.SizeBytes != w.Size ||
		w.Size <= 0 || w.Size > MaxPilotObjectBytes || u.PartSizeBytes != w.Multipart.PartSize ||
		u.PartSizeBytes <= 0 || u.PartSizeBytes > api.MaxObjectSinglePutBytes ||
		u.PartCount > 1 && u.PartSizeBytes < api.MinMultipartPartBytes ||
		u.PartCount < 1 || u.PartCount > api.MaxMultipartParts || int64(u.PartCount) != (w.Size-1)/u.PartSizeBytes+1 ||
		w.Multipart.Preparing != nil || u.ResumeFingerprint != multipartFingerprint(w, p) || u.ChecksumAlgorithm != "SHA256" {
		return false
	}
	conditions := multipartConditions(w)
	return u.IfMatch == conditions.IfMatch && u.IfNoneMatch == conditions.IfNoneMatch &&
		u.ContentType == p.ContentType && u.CacheControl == p.CacheControl && u.ContentDisposition == p.ContentDisposition &&
		u.ContentEncoding == p.ContentEncoding && u.ContentLanguage == p.ContentLanguage &&
		maps.Equal(u.Metadata, p.UserMetadata) && maps.Equal(u.Tags, p.Tags)
}

func (w Worker) verifyMultipartParts(ctx context.Context, work Work, count int32, source io.ReaderAt) Outcome {
	observed, err := w.listMultipartParts(ctx, work, count)
	if errors.Is(err, errRevisionChanged) {
		return blocked("multipart_part_mismatch")
	}
	if err != nil {
		return retry("multipart_parts_unavailable")
	}
	saved := work.Multipart.Parts
	if saved == nil {
		saved = make(map[int32]VerifiedPart)
		work.Multipart.Parts = saved
	}
	for n, part := range saved {
		if observed[n] != part {
			return blocked("multipart_part_mismatch")
		}
	}
	if work.Multipart.Completing {
		if len(saved) != int(count) || len(observed) != int(count) {
			return blocked("invalid_multipart_checkpoint")
		}
		return Outcome{}
	}
	if source == nil {
		return retry("source_read_failed")
	}
	for n := int32(1); n <= count; n++ {
		if _, ok := saved[n]; ok {
			continue
		}
		offset, size := multipartPartRange(work, n)
		digest, err := partDigest(ctx, source, offset, size)
		if err != nil {
			return retry("source_read_failed")
		}
		part, exists := observed[n]
		if exists {
			if part.SHA256 != digest {
				return blocked("multipart_part_mismatch")
			}
		} else {
			part, err = w.Placement.SendPart(ctx, work, n, io.NewSectionReader(source, offset, size), size, digest)
			if err != nil {
				return retry("multipart_part_pending")
			}
			if !validETag(part.ETag) || part.SHA256 != digest {
				return blocked("multipart_part_mismatch")
			}
		}
		saved[n] = part
		if err := w.Store.SaveMultipartProgress(ctx, work); err != nil {
			return retry("checkpoint_unavailable")
		}
	}
	return Outcome{}
}

func (w Worker) listMultipartParts(ctx context.Context, work Work, count int32) (map[int32]VerifiedPart, error) {
	parts := make(map[int32]VerifiedPart)
	var marker int32
	for {
		page, err := w.Placement.ListParts(ctx, work, marker)
		if err != nil {
			return nil, err
		}
		if page.Items == nil || len(page.Items) > api.MaxObjectS3ListItems {
			return nil, errRevisionChanged
		}
		last := marker
		for _, item := range page.Items {
			if item.PartNumber <= last || item.PartNumber > count || !validETag(item.ETag) || !validPartDigest(item.ChecksumSHA256) {
				return nil, errRevisionChanged
			}
			_, size := multipartPartRange(work, item.PartNumber)
			if item.SizeBytes != size {
				return nil, errRevisionChanged
			}
			parts[item.PartNumber] = VerifiedPart{ETag: item.ETag, SHA256: item.ChecksumSHA256}
			last = item.PartNumber
		}
		if page.NextPartNumberMarker == 0 {
			return parts, nil
		}
		if last <= marker || last >= count || page.NextPartNumberMarker != last {
			return nil, errRevisionChanged
		}
		marker = last
	}
}

func multipartPartRange(work Work, number int32) (int64, int64) {
	offset := int64(number-1) * work.Multipart.PartSize
	return offset, min(work.Multipart.PartSize, work.Size-offset)
}

func partDigest(ctx context.Context, source io.ReaderAt, offset, size int64) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	digest := sha256.New()
	n, err := io.Copy(digest, io.NewSectionReader(source, offset, size))
	if err != nil {
		return "", err
	}
	if n != size {
		return "", io.ErrUnexpectedEOF
	}
	return base64.StdEncoding.EncodeToString(digest.Sum(nil)), ctx.Err()
}

func validPartDigest(value string) bool {
	sum, err := base64.StdEncoding.Strict().DecodeString(value)
	return err == nil && len(sum) == sha256.Size && base64.StdEncoding.EncodeToString(sum) == value
}
