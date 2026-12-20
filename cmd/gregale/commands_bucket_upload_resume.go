package main

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectchecksum"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"golang.org/x/sync/errgroup"
)

const bucketUploadMaxWorkers = 16
const bucketUploadSHA256 = "SHA256"
const bucketUploadSHA256Header = "X-Amz-Checksum-Sha256"

func validBucketMultipartConditions(conditions api.ObjectWriteConditions) bool {
	return conditions.Valid() && (conditions.IfMatch == "" || objectstorage.ValidExactETag(conditions.IfMatch))
}

func bucketMultipartConditions(upload api.ObjectMultipartUpload) api.ObjectWriteConditions {
	return api.ObjectWriteConditions{IfMatch: upload.IfMatch, IfNoneMatch: upload.IfNoneMatch}
}

func uploadBucketMultipart(ctx context.Context, c bucketTransferClient, o bucketTransferOptions, file *os.File, size int64) (bucketTransferResult, error) {
	if _, err := validateConfigAPIBase(c.BaseURL()); err != nil {
		return bucketTransferResult{}, errors.New("upload checkpoint API endpoint cannot contain credentials, query parameters or fragments")
	}
	hash, _, err := bucketFileFingerprint(ctx, file, size, 0)
	if err != nil {
		return bucketTransferResult{}, err
	}
	if o.multipartSourceSHA256 != "" && hash != o.multipartSourceSHA256 {
		return bucketTransferResult{}, errBucketUploadSourceChanged
	}
	fingerprint := o.multipartResumeFingerprint
	u, err := c.CreateObjectMultipartUpload(ctx, o.app, o.bucket, api.CreateObjectMultipartUploadRequest{
		Key: o.key, SizeBytes: size, ContentType: o.contentType, ChecksumAlgorithm: o.checksumAlgorithm,
		CacheControl: o.cacheControl, ContentDisposition: o.contentDisposition, Metadata: o.userMetadata, Tags: o.tags,
		ContentEncoding: o.contentEncoding, ContentLanguage: o.contentLanguage,
		IfMatch: o.conditions.IfMatch, IfNoneMatch: o.conditions.IfNoneMatch, ResumeFingerprint: fingerprint,
	})
	legacy := false
	if o.allowLegacyMultipartRecovery && fingerprint != "" && bucketMultipartResumeMismatch(err) {
		saved, lookupErr := findLegacyInitialBucketUpload(ctx, c, o, size, hash)
		if lookupErr != nil {
			return bucketTransferResult{}, lookupErr
		}
		if saved.ID != "" {
			u, err, legacy, fingerprint = saved, nil, true, ""
		}
	}
	if err != nil {
		return bucketTransferResult{}, err
	}
	result := bucketTransferResult{Key: o.key, Path: o.path, Bytes: size, UploadID: u.ID, Status: "pending"}
	if u.ResumeFingerprint != fingerprint {
		return result, errors.New("multipart upload fingerprint differs from the requested value")
	}
	if err = validateBucketMultipartSession(u, o, size); err != nil {
		return result, err
	}
	if u.ContentType != o.contentType || u.CacheControl != o.cacheControl || u.ContentDisposition != o.contentDisposition ||
		u.ContentEncoding != o.contentEncoding || u.ContentLanguage != o.contentLanguage ||
		!maps.Equal(u.Metadata, o.userMetadata) || !maps.Equal(u.Tags, o.tags) {
		return result, errors.New("multipart HTTP metadata differs from the requested values")
	}
	if u.ChecksumAlgorithm != o.checksumAlgorithm {
		return result, errors.New("multipart checksum algorithm differs from the requested value")
	}
	if bucketMultipartConditions(u) != o.conditions {
		return result, errors.New("multipart write condition differs from the requested value")
	}
	path, err := bucketUploadCheckpointPathIn(c.BaseURL(), u.ID, o.multipartCheckpointDir)
	if err != nil {
		return result, err
	}
	lock, err := lockBucketUploadCheckpoint(path)
	if err != nil {
		return result, err
	}
	defer func() { _ = lock.Close() }()
	_, inspectErr := os.Lstat(path)
	checkpointExists := inspectErr == nil
	if legacy && !checkpointExists {
		return result, errors.New("the original multipart checkpoint is no longer available")
	}
	if (checkpointExists && o.beforeUpload == nil) || (!checkpointExists && !errors.Is(inspectErr, os.ErrNotExist)) {
		return result, errors.New("upload checkpoint already exists or cannot be inspected; use --resume")
	}
	currentHash, parts, err := bucketFileFingerprint(ctx, file, size, u.PartSizeBytes)
	if err != nil {
		return result, err
	}
	if currentHash != hash {
		return result, fmt.Errorf("%w before multipart transfer", errBucketUploadSourceChanged)
	}
	cp := bucketUploadCheckpoint{
		Version: bucketUploadCheckpointVersion, APIBase: c.BaseURL(), App: o.app, Bucket: o.bucket, UploadID: u.ID,
		Key: o.key, Size: size, ContentType: u.ContentType, ChecksumAlgorithm: u.ChecksumAlgorithm,
		CacheControl: u.CacheControl, ContentDisposition: u.ContentDisposition, Metadata: u.Metadata, Tags: u.Tags,
		ContentEncoding: u.ContentEncoding, ContentLanguage: u.ContentLanguage,
		IfMatch: u.IfMatch, IfNoneMatch: u.IfNoneMatch, ResumeFingerprint: u.ResumeFingerprint,
		SHA256: hash, PartSize: u.PartSizeBytes, Phase: "uploading", Parts: parts,
	}
	if checkpointExists {
		// A reviewed operation may have stopped before saving this upload ID.
		// Adopt only the initial checkpoint for the same source and session.
		saved, err := loadBucketUploadCheckpoint(path)
		if err != nil {
			return result, err
		}
		if !sameInitialBucketUploadCheckpoint(saved, cp) {
			return result, errors.New("existing multipart checkpoint differs from the initial upload; use --resume with its upload ID")
		}
	} else if err := saveBucketUploadCheckpoint(path, cp); err != nil {
		return result, err
	}
	if u.State != "active" || !u.ExpiresAt.After(time.Now()) {
		return result, errors.New("multipart session is not active; inspect its status")
	}
	if o.beforeUpload != nil {
		if err := o.beforeUpload(u.ID, true); err != nil {
			return result, err
		}
	}
	return continueBucketMultipart(ctx, c, o, file, u, path, cp, nil)
}

func bucketMultipartResumeMismatch(err error) bool {
	var apiErr *api.APIError
	return errors.As(err, &apiErr) && apiErr.Problem.Code == "object_multipart_resume_mismatch"
}

// Old recovery runs can have a pristine local checkpoint without a saved
// upload ID. Look up that session without creating a new unbound upload.
func findLegacyInitialBucketUpload(ctx context.Context, c bucketTransferClient, o bucketTransferOptions, size int64, hash string) (api.ObjectMultipartUpload, error) {
	dir, err := bucketUploadCheckpointDirectory(o.multipartCheckpointDir)
	if err != nil {
		return api.ObjectMultipartUpload{}, err
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return api.ObjectMultipartUpload{}, nil
	}
	if err != nil {
		return api.ObjectMultipartUpload{}, err
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return api.ObjectMultipartUpload{}, err
		}
		if !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		cp, err := loadBucketUploadCheckpoint(path)
		if err != nil || cp.APIBase != c.BaseURL() || cp.App != o.app || cp.Bucket != o.bucket ||
			cp.Key != o.key || cp.Size != size || cp.SHA256 != hash || cp.Phase != "uploading" ||
			cp.ResumeFingerprint != "" || cp.writeConditions() != o.conditions ||
			slices.ContainsFunc(cp.Parts, func(part bucketUploadCheckpointPart) bool { return part.Attempted }) {
			continue
		}
		expected, err := bucketUploadCheckpointPathIn(c.BaseURL(), cp.UploadID, o.multipartCheckpointDir)
		if err != nil || expected != path {
			continue
		}
		u, err := c.GetObjectMultipartUpload(ctx, o.app, o.bucket, cp.UploadID)
		var apiErr *api.APIError
		if errors.As(err, &apiErr) && apiErr.Problem.Status == http.StatusNotFound {
			continue
		}
		if err != nil {
			return api.ObjectMultipartUpload{}, err
		}
		if u.ID == cp.UploadID && u.State == "active" && u.ResumeFingerprint == "" && u.ExpiresAt.After(time.Now()) {
			return u, nil
		}
	}
	return api.ObjectMultipartUpload{}, nil
}

func sameInitialBucketUploadCheckpoint(saved, expected bucketUploadCheckpoint) bool {
	return saved.Version == expected.Version && saved.APIBase == expected.APIBase &&
		saved.App == expected.App && saved.Bucket == expected.Bucket && saved.UploadID == expected.UploadID &&
		saved.Key == expected.Key && saved.Size == expected.Size && saved.SHA256 == expected.SHA256 &&
		saved.PartSize == expected.PartSize && saved.Phase == expected.Phase && slices.Equal(saved.Parts, expected.Parts) &&
		saved.ContentType == expected.ContentType && saved.CacheControl == expected.CacheControl &&
		saved.ContentDisposition == expected.ContentDisposition && saved.ContentEncoding == expected.ContentEncoding &&
		saved.ContentLanguage == expected.ContentLanguage && maps.Equal(saved.Metadata, expected.Metadata) &&
		maps.Equal(saved.Tags, expected.Tags) && saved.ChecksumAlgorithm == expected.ChecksumAlgorithm &&
		saved.ResumeFingerprint == expected.ResumeFingerprint && saved.writeConditions() == expected.writeConditions()
}

func resumeBucketMultipart(ctx context.Context, c bucketTransferClient, o bucketTransferOptions, file *os.File, size int64) (bucketTransferResult, error) {
	result := bucketTransferResult{Key: o.key, Path: o.path, Bytes: size, UploadID: o.resumeID, Status: "pending"}
	path, err := bucketUploadCheckpointPathIn(c.BaseURL(), o.resumeID, o.multipartCheckpointDir)
	if err != nil {
		return result, err
	}
	lock, err := lockBucketUploadCheckpoint(path)
	if err != nil {
		return result, err
	}
	defer func() { _ = lock.Close() }()
	cp, err := loadBucketUploadCheckpoint(path)
	if err != nil {
		return result, err
	}
	if cp.APIBase != c.BaseURL() || cp.App != o.app || cp.Bucket != o.bucket || cp.UploadID != o.resumeID || cp.Key != o.key || cp.Size != size || o.contentTypeSet && o.contentType != cp.ContentType {
		return result, errors.New("upload checkpoint does not match this destination, source size or content type")
	}
	if o.httpMetadataSet && (o.cacheControl != cp.CacheControl || o.contentDisposition != cp.ContentDisposition) {
		return result, errors.New("HTTP metadata differs from the saved multipart upload")
	}
	if o.encodingAndLanguageSet && (o.contentEncoding != cp.ContentEncoding || o.contentLanguage != cp.ContentLanguage) {
		return result, errors.New("Content-Encoding or Content-Language differs from the saved multipart upload")
	}
	if o.userMetadata != nil && !maps.Equal(o.userMetadata, cp.Metadata) {
		return result, errors.New("user metadata differs from the saved multipart upload")
	}
	if o.tags != nil && !maps.Equal(o.tags, cp.Tags) {
		return result, errors.New("object tags differ from the saved multipart upload")
	}
	if o.multipartSourceSHA256 != "" && cp.SHA256 != o.multipartSourceSHA256 {
		return result, errors.New("multipart checkpoint fingerprint differs from the planned source")
	}
	if o.multipartResumeFingerprint != "" && cp.ResumeFingerprint != "" && cp.ResumeFingerprint != o.multipartResumeFingerprint {
		return result, errors.New("multipart checkpoint belongs to a different recovery run")
	}
	if o.checksumAlgorithm != "" && o.checksumAlgorithm != cp.ChecksumAlgorithm {
		return result, errors.New("--checksum differs from the saved multipart upload")
	}
	conditions := cp.writeConditions()
	if !o.conditions.Empty() && o.conditions != conditions {
		return result, errors.New("write condition differs from the saved multipart upload")
	}
	if err = discardBucketStagedParts(path, len(cp.Parts)); err != nil {
		return result, err
	}
	hash, parts, err := bucketFileFingerprint(ctx, file, size, cp.PartSize)
	if err != nil {
		return result, err
	}
	if hash != cp.SHA256 {
		return result, errBucketUploadSourceChanged
	}
	if cp.ChecksumAlgorithm != "" || o.multipartSourceSHA256 != "" {
		for i, part := range parts {
			if part.SHA256 != cp.Parts[i].SHA256 {
				return result, errors.New("upload source differs from a saved part checksum")
			}
		}
	}
	u, err := c.GetObjectMultipartUpload(ctx, o.app, o.bucket, o.resumeID)
	if err != nil {
		return result, err
	}
	if u.ID != cp.UploadID || u.PartSizeBytes != cp.PartSize || int(u.PartCount) != len(cp.Parts) || u.ContentType != cp.ContentType ||
		u.ChecksumAlgorithm != cp.ChecksumAlgorithm || u.ResumeFingerprint != cp.ResumeFingerprint ||
		u.CacheControl != cp.CacheControl || u.ContentDisposition != cp.ContentDisposition ||
		u.ContentEncoding != cp.ContentEncoding || u.ContentLanguage != cp.ContentLanguage || !maps.Equal(u.Metadata, cp.Metadata) || !maps.Equal(u.Tags, cp.Tags) {
		return result, errors.New("multipart session differs from its saved checkpoint")
	}
	if err = validateBucketMultipartSession(u, o, size); err != nil {
		return result, err
	}
	if bucketMultipartConditions(u) != conditions {
		return result, errors.New("server multipart write condition differs from its saved checkpoint")
	}
	if !conditions.Empty() && (u.State == "aborting" || u.State == "aborted") {
		if rejection := bucketMultipartCompletionRejection(u.CompletionErrorCode); rejection != nil {
			result.Status = "rejected"
			return result, rejection
		}
	}
	if u.State == "completed" {
		if cp.Phase == "uploading" {
			return result, errors.New("multipart completion was not submitted by this checkpoint")
		}
		return finishBucketMultipart(o, u, path, cp)
	}
	completing := u.State == "completing" || u.State == "completing_conditional" && !conditions.Empty()
	if cp.Phase == "completed" || u.State != "active" && !completing || u.State == "active" && !u.ExpiresAt.After(time.Now()) {
		return result, errors.New("multipart session is unavailable for resume; inspect its status")
	}
	if cp.Phase == "completing" {
		return completeBucketMultipart(ctx, c, o, u, path, cp)
	}
	if u.State != "active" {
		return result, errors.New("multipart completion is already pending outside this checkpoint; inspect its status")
	}
	confirmed, err := listBucketResumeParts(ctx, c, o, u, cp)
	if err != nil {
		return result, err
	}
	recovered := false
	for number, etag := range confirmed {
		if cp.Parts[number-1].ETag == "" {
			cp.Parts[number-1].ETag = etag
			recovered = true
		}
	}
	if recovered {
		if err := saveBucketUploadCheckpoint(path, cp); err != nil {
			return result, err
		}
	}
	return continueBucketMultipart(ctx, c, o, file, u, path, cp, confirmed)
}

func validateBucketMultipartSession(u api.ObjectMultipartUpload, o bucketTransferOptions, size int64) error {
	if !validBucketUploadID(u.ID) || u.Key != o.key || u.SizeBytes != size || size <= 0 || size > api.MaxObjectUploadBytes || u.PartSizeBytes <= 0 || u.PartSizeBytes > api.MaxObjectSinglePutBytes || u.PartCount < 1 || u.PartCount > api.MaxMultipartParts || int64(u.PartCount) != (size-1)/u.PartSizeBytes+1 {
		return errors.New("invalid multipart session geometry")
	}
	return nil
}

func validBucketPartETag(etag string) bool {
	return etag != "" && len(etag) <= api.MaxObjectWriteETagBytes && utf8.ValidString(etag) && !strings.ContainsAny(etag, "\x00\r\n")
}

func bucketUploadPartSHA256(fingerprint string) string {
	// Checkpoints store validated SHA-256 digests as hex. The API uses base64.
	digest, _ := hex.DecodeString(fingerprint)
	return base64.StdEncoding.EncodeToString(digest)
}

func listBucketResumeParts(ctx context.Context, c bucketTransferClient, o bucketTransferOptions, u api.ObjectMultipartUpload, cp bucketUploadCheckpoint) (map[int32]string, error) {
	confirmed := make(map[int32]string)
	marker := int32(0)
	for pages := 0; pages < api.MaxMultipartParts; pages++ {
		page, err := c.ListObjectMultipartParts(ctx, o.app, o.bucket, u.ID, int(marker), api.MaxObjectS3ListItems)
		if err != nil {
			return nil, err
		}
		if page.Items == nil || len(page.Items) > api.MaxObjectS3ListItems {
			return nil, errors.New("multipart part page is incomplete or oversized")
		}
		last := marker
		for _, part := range page.Items {
			if part.PartNumber <= last || part.PartNumber > u.PartCount || !validBucketPartETag(part.ETag) || part.SizeBytes != min(u.PartSizeBytes, u.SizeBytes-int64(part.PartNumber-1)*u.PartSizeBytes) {
				return nil, errors.New("invalid provider-confirmed multipart parts")
			}
			local := cp.Parts[part.PartNumber-1]
			if !local.Attempted || local.ETag != "" && local.ETag != part.ETag {
				return nil, errors.New("provider part differs from its checkpoint; inspect the upload session")
			}
			if cp.ChecksumAlgorithm != "" && part.ChecksumSHA256 != bucketUploadPartSHA256(local.SHA256) {
				return nil, fmt.Errorf("provider checksum for part %d differs from its checkpoint; inspect the upload session", part.PartNumber)
			}
			// A provider checksum can confirm an attempted PUT whose ETag was lost.
			if local.ETag != "" || cp.ChecksumAlgorithm != "" {
				confirmed[part.PartNumber] = part.ETag
			}
			last = part.PartNumber
		}
		if page.NextPartNumberMarker == 0 {
			return confirmed, nil
		}
		if last <= marker || page.NextPartNumberMarker != last || last >= u.PartCount {
			return nil, errors.New("invalid multipart part continuation")
		}
		marker = last
	}
	return nil, errors.New("multipart parts exceeded the bounded scan")
}

func continueBucketMultipart(ctx context.Context, c bucketTransferClient, o bucketTransferOptions, file *os.File, u api.ObjectMultipartUpload, path string, cp bucketUploadCheckpoint, confirmed map[int32]string) (bucketTransferResult, error) {
	result := bucketTransferResult{Key: o.key, Path: o.path, Bytes: u.SizeBytes, UploadID: u.ID, Status: "pending"}
	// Stop before staging or signing parts when a new session negotiates a
	// larger part than the catalog used to reserve temporary space.
	if partBytes := min(u.SizeBytes, u.PartSizeBytes); o.maxStagedPartBytes > 0 && partBytes > o.maxStagedPartBytes {
		fileBytes := u.SizeBytes
		if o.multipartSourceSHA256 != "" {
			fileBytes = 0
		}
		return result, bucketStagingLimitError{required: fileBytes + partBytes, allowed: fileBytes + o.maxStagedPartBytes}
	}
	var confirmedBytes int64
	if o.multipartProgress != nil {
		for part := range confirmed {
			confirmedBytes += min(u.PartSizeBytes, u.SizeBytes-int64(part-1)*u.PartSizeBytes)
		}
		o.multipartProgress(confirmedBytes, false)
	}
	group, uploadCtx := errgroup.WithContext(ctx)
	group.SetLimit(max(1, o.parallel))
	var checkpointMu sync.Mutex
	recordPart := func(number int32, etag string) error {
		// Keep each durable checkpoint consistent across workers, including
		// acknowledgments obtained just before another worker is canceled.
		checkpointMu.Lock()
		defer checkpointMu.Unlock()
		cp.Parts[number-1].Attempted, cp.Parts[number-1].ETag = true, etag
		if err := saveBucketUploadCheckpoint(path, cp); err != nil {
			return err
		}
		if etag != "" && o.multipartProgress != nil {
			confirmedBytes += min(u.PartSizeBytes, u.SizeBytes-int64(number-1)*u.PartSizeBytes)
			o.multipartProgress(confirmedBytes, false)
		}
		return nil
	}
	for part := int32(1); part <= u.PartCount; part++ {
		if uploadCtx.Err() != nil {
			break
		}
		if confirmed[part] != "" {
			continue
		}
		fingerprint := cp.Parts[part-1].SHA256
		group.Go(func() error {
			return uploadBucketCheckpointPart(uploadCtx, c, o, file, u, part, path, fingerprint, recordPart)
		})
	}
	if err := group.Wait(); err != nil {
		return result, err
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	hash, _, err := bucketFileFingerprint(ctx, file, u.SizeBytes, cp.PartSize)
	if err != nil {
		return result, err
	}
	if hash != cp.SHA256 {
		return result, fmt.Errorf("%w before completion. The session remains pending", errBucketUploadSourceChanged)
	}
	cp.Phase = "completing"
	if err = saveBucketUploadCheckpoint(path, cp); err != nil {
		return result, err
	}
	return completeBucketMultipart(ctx, c, o, u, path, cp)
}

func uploadBucketCheckpointPart(ctx context.Context, c bucketTransferClient, o bucketTransferOptions, file *os.File, u api.ObjectMultipartUpload, part int32, path, fingerprint string, recordPart func(int32, string) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	offset := int64(part-1) * u.PartSizeBytes
	size := min(u.PartSizeBytes, u.SizeBytes-offset)
	// Reviewed transfers already own a private, fully verified snapshot.
	// Other callers need a private part copy of their mutable source file.
	var source io.ReaderAt = io.NewSectionReader(file, offset, size)
	if !o.multipartSourceStaged {
		staged, err := stageBucketUploadPart(ctx, file, offset, size, fingerprint, fmt.Sprintf("%s.part-%d", path, part))
		if err != nil {
			return err
		}
		defer func() { _ = staged.Close(); _ = os.Remove(staged.Name()) }()
		source = staged
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := recordPart(part, ""); err != nil {
		return err
	}
	etag, err := transferBucketUploadPart(ctx, c, o, u, part, source, size, fingerprint)
	if err != nil {
		return err
	}
	return recordPart(part, etag)
}

func completeBucketMultipart(ctx context.Context, c bucketTransferClient, o bucketTransferOptions, u api.ObjectMultipartUpload, path string, cp bucketUploadCheckpoint) (bucketTransferResult, error) {
	result := bucketTransferResult{Key: o.key, Path: o.path, Bytes: u.SizeBytes, UploadID: u.ID, Status: "pending"}
	parts := make([]api.ObjectMultipartCompletedPart, len(cp.Parts))
	for i, part := range cp.Parts {
		parts[i] = api.ObjectMultipartCompletedPart{PartNumber: int32(i + 1), ETag: part.ETag}
		if cp.ChecksumAlgorithm != "" {
			parts[i].ChecksumSHA256 = bucketUploadPartSHA256(part.SHA256)
		}
	}
	if o.multipartProgress != nil {
		o.multipartProgress(u.SizeBytes, true)
	}
	done, err := c.CompleteObjectMultipartUpload(ctx, o.app, o.bucket, u.ID, api.CompleteObjectMultipartUploadRequest{Parts: parts})
	if err != nil {
		var apiErr *api.APIError
		if !cp.writeConditions().Empty() && errors.As(err, &apiErr) {
			problem := apiErr.Problem
			code, hasPrefix := strings.CutPrefix(problem.Code, "object_storage_")
			if rejection := bucketMultipartCompletionRejection(code); hasPrefix && rejection != nil && problem.Status == rejection.Problem.Status {
				result.Status = "rejected"
				problem.Hint = rejection.Problem.Hint
				return result, &api.APIError{Problem: problem}
			}
			problem.Hint = strings.TrimSpace(problem.Hint + " Resume the same upload to check completion.")
			return result, &api.APIError{Problem: problem}
		}
		return result, fmt.Errorf("multipart completion outcome is pending; resume the same upload to recover: %w", err)
	}
	if done.ID != u.ID || done.PartSizeBytes != u.PartSizeBytes || done.PartCount != u.PartCount || done.ContentType != u.ContentType ||
		done.CacheControl != u.CacheControl || done.ContentDisposition != u.ContentDisposition ||
		done.ContentEncoding != u.ContentEncoding || done.ContentLanguage != u.ContentLanguage || !maps.Equal(done.Metadata, u.Metadata) || !maps.Equal(done.Tags, u.Tags) {
		return result, errors.New("multipart completion differs from its session; inspect its status")
	}
	return finishBucketMultipart(o, done, path, cp)
}

func bucketMultipartCompletionRejection(code string) *api.APIError {
	var status int
	var detail string
	switch code {
	case "completion_unsupported":
		status, detail = http.StatusNotImplemented, "The bucket's storage backend cannot verify this multipart completion."
	case "precondition_failed":
		status, detail = http.StatusPreconditionFailed, "The destination no longer matches the upload's write condition."
	case "conditional_conflict":
		status, detail = http.StatusConflict, "A competing write prevented multipart completion."
	case "conditional_not_found":
		status, detail = http.StatusNotFound, "The destination object was removed before multipart completion."
	default:
		return nil
	}
	return &api.APIError{Problem: api.Problem{
		Status: status, Code: "object_storage_" + code, Title: http.StatusText(status), Detail: detail,
		Hint: "Review the destination before starting a new conditional upload.",
	}}
}

func finishBucketMultipart(o bucketTransferOptions, done api.ObjectMultipartUpload, path string, cp bucketUploadCheckpoint) (bucketTransferResult, error) {
	result := bucketTransferResult{Key: o.key, Path: o.path, Bytes: cp.Size, UploadID: cp.UploadID, Status: "pending"}
	if done.State != "completed" || done.ID != cp.UploadID || done.Key != o.key || done.SizeBytes != cp.Size || !validBucketPartETag(done.ETag) || done.VersionID != "" && done.VersionID != "null" && !validBucketImmutableVersion(done.VersionID) {
		return result, errors.New("multipart completion acknowledgment is invalid or pending; inspect its status")
	}
	if done.ChecksumAlgorithm != cp.ChecksumAlgorithm {
		return result, errors.New("multipart completion uses a different checksum algorithm; inspect the upload session")
	}
	if done.ResumeFingerprint != cp.ResumeFingerprint {
		return result, errors.New("multipart completion uses a different resume fingerprint; inspect the upload session")
	}
	if bucketMultipartConditions(done) != cp.writeConditions() {
		return result, errors.New("multipart completion uses a different write condition; inspect the upload session")
	}
	if cp.ChecksumAlgorithm != "" {
		parts := make([]objectchecksum.Part, 0, len(cp.Parts))
		for i, part := range cp.Parts {
			size := min(cp.PartSize, cp.Size-int64(i)*cp.PartSize)
			parts = append(parts, objectchecksum.Part{Number: int32(i + 1), Size: size, Value: bucketUploadPartSHA256(part.SHA256)})
		}
		checksum, err := objectchecksum.Build(objectchecksum.Policy{Algorithm: bucketUploadSHA256, Type: objectchecksum.Composite}, parts)
		if err != nil || done.ChecksumSHA256 != checksum.Value {
			return result, errors.New("multipart completion checksum differs from the saved part checksums; inspect the upload session")
		}
	}
	cp.Phase = "completed"
	if err := saveBucketUploadCheckpoint(path, cp); err != nil {
		return result, err
	}
	result.ETag, result.VersionID, result.Status = done.ETag, done.VersionID, "completed"
	return result, nil
}
