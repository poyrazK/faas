package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectstorage"
)

type bucketBackupRecoveryCheckpoint struct {
	UploadID  string `json:"upload_id"`
	Multipart bool   `json:"multipart,omitempty"`
	ETag      string `json:"etag,omitempty"`
	Verified  bool   `json:"verified,omitempty"`
}

// Multipart sessions check their condition in the existing uploader. Check
// that the signed capability for a single PUT carries the create-only header.
type bucketBackupRecoveryWriter struct {
	bucketTransferClient
	metadata bucketBackupMetadata
}

func (c bucketBackupRecoveryWriter) SignBucketObject(ctx context.Context, app, bucket string,
	req api.ObjectSignRequest,
) (api.ObjectSignedRequest, error) {
	signed, err := c.bucketTransferClient.SignBucketObject(ctx, app, bucket, req)
	if err != nil {
		return signed, err
	}
	createOnly := req.Method == http.MethodPut && req.IfMatch == "" && req.IfNoneMatch == "*" &&
		backupRecoverySignedHeaderMatches(signed, "If-None-Match", "*")
	for header := range signed.Headers {
		if strings.EqualFold(header, "If-Match") {
			createOnly = false
		}
	}
	if !createOnly {
		return api.ObjectSignedRequest{}, errors.New("upload capability did not preserve the create-only condition")
	}
	if c.metadata.ContentType != "" && (req.ContentType != c.metadata.ContentType ||
		!backupRecoverySignedHeaderMatches(signed, "Content-Type", c.metadata.ContentType)) {
		return api.ObjectSignedRequest{}, errors.New("upload capability did not preserve the backup Content-Type")
	}
	if c.metadata.StoredHTTPMetadata && (req.CacheControl != c.metadata.CacheControl || req.ContentDisposition != c.metadata.ContentDisposition ||
		!backupRecoverySignedHeaderMatches(signed, "Cache-Control", c.metadata.CacheControl) ||
		!backupRecoverySignedHeaderMatches(signed, "Content-Disposition", c.metadata.ContentDisposition)) {
		return api.ObjectSignedRequest{}, errors.New("upload capability did not preserve the backup HTTP headers")
	}
	if c.metadata.StoredEncodingAndLanguage && (req.ContentEncoding != c.metadata.ContentEncoding || req.ContentLanguage != c.metadata.ContentLanguage ||
		!backupRecoverySignedHeaderMatches(signed, "Content-Encoding", c.metadata.ContentEncoding) ||
		!backupRecoverySignedHeaderMatches(signed, "Content-Language", c.metadata.ContentLanguage)) {
		return api.ObjectSignedRequest{}, errors.New("upload capability did not preserve the backup Content-Encoding or Content-Language")
	}
	if c.metadata.UserMetadata != nil && (!maps.Equal(req.Metadata, c.metadata.UserMetadata) ||
		!backupRecoverySignedUserMetadataMatches(signed, c.metadata.UserMetadata)) {
		return api.ObjectSignedRequest{}, errors.New("upload capability did not preserve the backup user metadata")
	}
	if c.metadata.Tags != nil {
		encoded, err := objectstorage.EncodeObjectTags(c.metadata.Tags)
		if err != nil || !maps.Equal(req.Tags, c.metadata.Tags) || !backupRecoverySignedHeaderMatches(signed, "X-Amz-Tagging", encoded) {
			return api.ObjectSignedRequest{}, errors.New("upload capability did not preserve the backup object tags")
		}
	}
	return signed, nil
}

func backupRecoverySignedUserMetadataMatches(signed api.ObjectSignedRequest, expected map[string]string) bool {
	seen := make(map[string]bool, len(expected))
	for name, value := range signed.Headers {
		lower := strings.ToLower(name)
		if strings.HasPrefix(lower, "x-goog-meta-") {
			return false // The Gregale gateway uses the S3 metadata header form.
		}
		key, ok := strings.CutPrefix(lower, "x-amz-meta-")
		if !ok {
			continue
		}
		want, exists := expected[key]
		if !exists || value != want || seen[key] {
			return false
		}
		seen[key] = true
	}
	return len(seen) == len(expected)
}

func backupRecoverySignedHeaderMatches(signed api.ObjectSignedRequest, name, expected string) bool {
	count := 0
	for key, value := range signed.Headers {
		if !strings.EqualFold(key, name) {
			continue
		}
		if value != expected {
			return false
		}
		count++
	}
	if expected == "" {
		return count == 0
	}
	return count == 1
}

var errBackupRecoveryConflict = errors.New("replacement object no longer matches the recovery checkpoint")

type reviewedBucketPayload func(context.Context, bucketBackupObject, io.Writer) error

func readBackupRecoveryPayload(source bucketBackupReader, backupID string) reviewedBucketPayload {
	return func(ctx context.Context, object bucketBackupObject, dst io.Writer) error {
		return copyBucketBackupPayload(ctx, source, backupID, object, dst)
	}
}

func reviewedBucketMultipartFingerprint(runID string, object bucketBackupObject) string {
	return bucketBackupDigest([]byte("gregale-reviewed-multipart\x00" + runID + "\x00" + object.Key + "\x00" + object.SHA256))
}

func recoverReviewedBucketObject(ctx context.Context, readPayload reviewedBucketPayload, client bucketBackupRecoveryClient,
	target bucketBackupRecoveryTarget, object bucketBackupObject, catalog api.ObjectBucketList, bucket api.ObjectBucket,
	path string, options bucketBackupRecoveryOptions,
) (string, string, error) {
	var checkpoint bucketBackupRecoveryCheckpoint
	err := readBucketSyncCheckpoint(path, &checkpoint)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", "failed", err
	}
	if err == nil && (!validBucketUploadID(checkpoint.UploadID) ||
		checkpoint.ETag != "" && !objectstorage.ValidExactETag(checkpoint.ETag) ||
		checkpoint.Verified && checkpoint.ETag == "") {
		return "", "failed", errors.New("invalid backup recovery checkpoint")
	}
	observed, err := readBackupRecoveryHeads(ctx, client, target, []bucketBackupRecoveryEntry{{Key: object.Key, bucketBackupMetadata: object.bucketBackupMetadata}})
	if err != nil {
		return "", "failed", err
	}
	head := observed[0]
	if head.Status == api.ObjectSyncHeadObserved && checkpoint.UploadID == "" {
		return "", "conflict", errors.New("replacement key was created after review")
	}
	if head.Status == api.ObjectSyncHeadMissing && checkpoint.ETag != "" {
		return "", "conflict", errBackupRecoveryConflict
	}

	var resumeID string
	if checkpoint.UploadID != "" && checkpoint.ETag == "" {
		fingerprint := reviewedBucketMultipartFingerprint(options.run.ID, object)
		status, etag, err := observeBackupRecoveryAttempt(ctx, client, target, object, checkpoint, fingerprint)
		if err != nil {
			if bucketSyncWriteConflict(err) {
				return "", "conflict", err
			}
			return "", "pending", err
		}
		switch {
		case status == "completed":
			// The upload may have settled after the first destination read.
			observed, err = readBackupRecoveryHeads(ctx, client, target, []bucketBackupRecoveryEntry{
				{Key: object.Key, bucketBackupMetadata: object.bucketBackupMetadata},
			})
			if err != nil {
				return "", "pending", err
			}
			head = observed[0]
			if head.Status == api.ObjectSyncHeadMissing {
				return "", "conflict", errBackupRecoveryConflict
			}
			checkpoint.ETag = etag
		case head.Status == api.ObjectSyncHeadObserved:
			if status == "failed" || status == "unseen" || status == "active" {
				return "", "conflict", errors.New("replacement object was written by a different attempt")
			}
			return "", "pending", errors.New("waiting for recovery upload confirmation")
		case (status == "active" || status == "pending") && checkpoint.Multipart:
			resumeID = checkpoint.UploadID
		case status == "pending":
			return "", "pending", errors.New("waiting for the previous create-only PUT to settle")
		}
	}
	if checkpoint.ETag != "" {
		if checkpoint.ETag != head.ETag || *head.SizeBytes != object.Source.SizeBytes {
			return "", "conflict", errBackupRecoveryConflict
		}
		if err := verifyBackupRecoveryObject(ctx, client, target, object, checkpoint.ETag); err != nil {
			return "", backupRecoveryVerificationStatus(err), err
		}
		if !checkpoint.Verified {
			checkpoint.Verified = true
			if err := writeBucketSyncCheckpoint(path, checkpoint); err != nil {
				return "", "failed", err
			}
		}
		return checkpoint.ETag, "verified", nil
	}
	if resumeID == "" {
		entry := bucketBackupRecoveryEntry{Key: object.Key, SizeBytes: object.Source.SizeBytes, bucketBackupMetadata: object.bucketBackupMetadata}
		if err := validateBackupRecoveryUpload(catalog, bucket, entry); err != nil {
			return "", "failed", err
		}
	}
	return uploadReviewedBucketObject(ctx, readPayload, client, target, object, catalog, path, options, checkpoint, resumeID)
}

func uploadReviewedBucketObject(ctx context.Context, readPayload reviewedBucketPayload, client bucketBackupRecoveryClient,
	target bucketBackupRecoveryTarget, object bucketBackupObject, catalog api.ObjectBucketList, path string,
	options bucketBackupRecoveryOptions, checkpoint bucketBackupRecoveryCheckpoint, resumeID string,
) (string, string, error) {
	if object.Source.SizeBytes > options.MaxStagingBytes {
		return "", "failed", fmt.Errorf("object requires %d staging bytes and --max-staging-bytes permits %d", object.Source.SizeBytes, options.MaxStagingBytes)
	}
	staged, err := os.CreateTemp(options.Scratch, ".gregale-backup-recovery-*")
	if err != nil {
		return "", "failed", err
	}
	unlinked := os.Remove(staged.Name()) == nil
	defer func() {
		_ = staged.Close()
		if !unlinked {
			_ = os.Remove(staged.Name())
		}
	}()
	if err := readPayload(ctx, object, staged); err != nil {
		if errors.Is(err, errBucketSyncPullRemote) {
			return "", "conflict", err
		}
		return "", "failed", err
	}
	if _, err := staged.Seek(0, io.SeekStart); err != nil {
		return "", "failed", err
	}

	contentType := object.ContentType
	if contentType == "" {
		contentType = uploadContentTypeFor(object.Key, object.Key)
	}
	optionsForUpload := bucketTransferOptions{
		action: "upload", app: target.App, bucket: target.Bucket, key: object.Key,
		path: staged.Name(), contentType: contentType, contentTypeSet: object.ContentType != "",
		cacheControl: object.CacheControl, contentDisposition: object.ContentDisposition, httpMetadataSet: object.StoredHTTPMetadata,
		userMetadata: object.UserMetadata, tags: object.Tags,
		contentEncoding: object.ContentEncoding, contentLanguage: object.ContentLanguage, encodingAndLanguageSet: object.StoredEncodingAndLanguage,
		conditions: api.ObjectWriteConditions{IfNoneMatch: "*"},
		resumeID:   resumeID, parallel: 1, uploadCatalog: &catalog,
		beforeUpload: func(id string, multipart bool) error {
			if !validBucketUploadID(id) {
				return errors.New("upload capability did not identify a durable write attempt")
			}
			saved := bucketBackupRecoveryCheckpoint{UploadID: id, Multipart: multipart}
			if err := writeBucketSyncCheckpoint(path, saved); err != nil {
				return err
			}
			checkpoint = saved
			return nil
		},
	}
	if options.portableMultipart {
		optionsForUpload.multipartCheckpointDir = options.State
	}
	if resumeID != "" || object.Source.SizeBytes > catalog.MaxSinglePutBytes {
		optionsForUpload.multipartSourceSHA256 = object.SHA256
		optionsForUpload.multipartSourceStaged = true
		optionsForUpload.multipartResumeFingerprint = reviewedBucketMultipartFingerprint(options.run.ID, object)
		optionsForUpload.allowLegacyMultipartRecovery = options.run.LegacyMultipart
	}
	writer := bucketBackupRecoveryWriter{bucketTransferClient: client, metadata: object.bucketBackupMetadata}
	transfer, err := uploadBucketFile(ctx, writer, optionsForUpload, staged, object.Source.SizeBytes)
	if err != nil {
		// An owned placement can return the same 409 while resolving an
		// earlier dispatch. Only a failed receipt proves the write lost.
		if errors.Is(err, errBucketCapabilityConditionalConflict) && !checkpoint.Multipart &&
			checkpoint.UploadID != "" && transfer.UploadID == checkpoint.UploadID {
			status, _, receiptErr := observeBackupRecoveryAttempt(ctx, client, target, object, checkpoint, "")
			if receiptErr == nil && status == "failed" {
				return "", "conflict", err
			}
		}
		switch {
		case transfer.Status == "rejected" || bucketSyncWriteConflict(err) || bucketMultipartResumeMismatch(err):
			return "", "conflict", err
		case checkpoint.UploadID != "":
			return "", "pending", err
		default:
			return "", "failed", err
		}
	}
	if transfer.UploadID != checkpoint.UploadID || !objectstorage.ValidExactETag(transfer.ETag) {
		return "", "pending", errors.New("replacement upload did not acknowledge the saved attempt and a strong ETag")
	}
	checkpoint.ETag = transfer.ETag
	if err := writeBucketSyncCheckpoint(path, checkpoint); err != nil {
		return "", "failed", err
	}
	if err := verifyBackupRecoveryObject(ctx, client, target, object, checkpoint.ETag); err != nil {
		return "", backupRecoveryVerificationStatus(err), err
	}
	checkpoint.Verified = true
	if err := writeBucketSyncCheckpoint(path, checkpoint); err != nil {
		return "", "failed", err
	}
	return checkpoint.ETag, "restored", nil
}

func observeBackupRecoveryAttempt(ctx context.Context, client bucketBackupRecoveryClient, target bucketBackupRecoveryTarget,
	object bucketBackupObject, checkpoint bucketBackupRecoveryCheckpoint, fingerprint string,
) (string, string, error) {
	if checkpoint.Multipart {
		upload, err := client.GetObjectMultipartUpload(ctx, target.App, target.Bucket, checkpoint.UploadID)
		if err != nil {
			return "", "", err
		}
		if upload.ID != checkpoint.UploadID || upload.Key != object.Key || upload.SizeBytes != object.Source.SizeBytes ||
			upload.IfNoneMatch != "*" || upload.IfMatch != "" ||
			upload.ResumeFingerprint != "" && upload.ResumeFingerprint != fingerprint ||
			object.ContentType != "" && upload.ContentType != object.ContentType ||
			object.StoredHTTPMetadata && (upload.CacheControl != object.CacheControl || upload.ContentDisposition != object.ContentDisposition) ||
			object.StoredEncodingAndLanguage && (upload.ContentEncoding != object.ContentEncoding || upload.ContentLanguage != object.ContentLanguage) ||
			object.UserMetadata != nil && !maps.Equal(upload.Metadata, object.UserMetadata) ||
			object.Tags != nil && !maps.Equal(upload.Tags, object.Tags) {
			return "", "", errors.New("multipart upload differs from the recovery checkpoint")
		}
		if upload.State == "aborting" || upload.State == "aborted" {
			if rejection := bucketMultipartCompletionRejection(upload.CompletionErrorCode); rejection != nil {
				return "", "", rejection
			}
		}
		switch upload.State {
		case "completed":
			if objectstorage.ValidExactETag(upload.ETag) {
				return "completed", upload.ETag, nil
			}
		case "active":
			if !upload.ExpiresAt.After(time.Now()) {
				return "failed", "", nil
			}
			return "active", "", nil
		case "completing", "completing_conditional":
			return "pending", "", nil
		case "aborted", "expired":
			return "failed", "", nil
		}
		return "", "", errors.New("could not confirm the recovery multipart attempt")
	}
	receipt, err := client.GetObjectWriteReceipt(ctx, target.App, target.Bucket, checkpoint.UploadID)
	if err != nil {
		var problem *api.APIError
		if errors.As(err, &problem) && problem.Problem.Status == http.StatusNotFound {
			return "unseen", "", nil
		}
		return "", "", err
	}
	if receipt.ID != checkpoint.UploadID || receipt.BucketID != target.Bucket || receipt.Key != object.Key ||
		receipt.Bytes != object.Source.SizeBytes || receipt.Operation != "put" {
		return "", "", errors.New("write receipt differs from the recovery checkpoint")
	}
	switch receipt.Status {
	case "completed":
		if objectstorage.ValidExactETag(receipt.ETag) {
			return "completed", receipt.ETag, nil
		}
	case "pending", "failed":
		return receipt.Status, "", nil
	}
	return "", "", errors.New("could not confirm the recovery PUT attempt")
}

func verifyBackupRecoveryObject(ctx context.Context, client bucketTransferClient, target bucketBackupRecoveryTarget,
	object bucketBackupObject, etag string,
) error {
	signed, err := signBucketDownload(ctx, client, bucketTransferOptions{app: target.App, bucket: target.Bucket},
		api.ObjectSignRequest{Method: http.MethodGet, Key: object.Key})
	if err != nil {
		return err
	}
	response, err := sendBucketCapability(ctx, signed, http.MethodGet, nil, 0, "identity")
	if err != nil {
		return err
	}
	defer closeBucketResource(response.Body)
	if response.StatusCode == http.StatusNotFound || response.StatusCode == http.StatusPreconditionFailed {
		return errBackupRecoveryConflict
	}
	if err := checkBucketCapabilityResponse(response, http.MethodGet); err != nil {
		return err
	}
	observed, err := bucketTransferETag(response)
	if err != nil || observed != etag {
		return errBackupRecoveryConflict
	}
	if err := copyVerifiedBucketBackupPayload(ctx, response.Body, object.Source.SizeBytes, object.SHA256, io.Discard); err != nil {
		return err
	}
	if object.ContentType == "" && !object.StoredHTTPMetadata {
		return nil
	}
	options := bucketTransferOptions{app: target.App, bucket: target.Bucket, key: object.Key}
	var metadata bucketBackupMetadata
	if object.StoredHTTPMetadata {
		var tagScope api.ObjectSyncHeadTagScope
		if object.Tags != nil {
			tagScope = api.ObjectSyncHeadCurrentTags
		}
		metadata, err = readBucketBackupMetadata(ctx, client, options, etag, object.Source.SizeBytes, true, tagScope)
	} else {
		metadata.ContentType, err = readBucketBackupContentType(ctx, client, options, etag, object.Source.SizeBytes)
	}
	if errors.Is(err, errBucketSyncPullRemote) {
		return errBackupRecoveryConflict
	}
	if err != nil {
		return err
	}
	if object.ContentType != "" && metadata.ContentType != object.ContentType {
		return fmt.Errorf("%w: replacement Content-Type differs from the backup manifest", errBackupRecoveryConflict)
	}
	if object.StoredHTTPMetadata && (metadata.CacheControl != object.CacheControl || metadata.ContentDisposition != object.ContentDisposition) {
		return fmt.Errorf("%w: replacement Cache-Control or Content-Disposition differs from the backup manifest", errBackupRecoveryConflict)
	}
	if object.StoredEncodingAndLanguage && (!metadata.StoredEncodingAndLanguage ||
		metadata.ContentEncoding != object.ContentEncoding || metadata.ContentLanguage != object.ContentLanguage) {
		return fmt.Errorf("%w: replacement Content-Encoding or Content-Language differs from the backup manifest", errBackupRecoveryConflict)
	}
	if object.UserMetadata != nil && (metadata.UserMetadata == nil || !maps.Equal(metadata.UserMetadata, object.UserMetadata)) {
		return fmt.Errorf("%w: replacement user metadata differs from the backup manifest", errBackupRecoveryConflict)
	}
	if object.Tags != nil && metadata.TagsUnverified {
		// Not a conflict: the replacement API cannot read tags, so the
		// object stays pending rather than recorded as different.
		return errors.New("the replacement bucket API cannot verify stored object tags")
	}
	if object.Tags != nil && (metadata.Tags == nil || !maps.Equal(metadata.Tags, object.Tags)) {
		return fmt.Errorf("%w: replacement object tags differ from the backup manifest", errBackupRecoveryConflict)
	}
	return nil
}

func backupRecoveryVerificationStatus(err error) string {
	if errors.Is(err, errBackupRecoveryConflict) || errors.Is(err, errBucketBackupPayloadMismatch) || bucketSyncWriteConflict(err) {
		return "conflict"
	}
	return "pending"
}
