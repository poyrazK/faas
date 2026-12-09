package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectchecksum"
)

type snapshotMultipartPart struct {
	ETag   string `json:"etag"`
	SHA256 string `json:"sha256"`
}

type snapshotMultipartState struct {
	Key            string                  `json:"key"`
	UploadID       string                  `json:"upload_id"`
	Size           int64                   `json:"size"`
	SourceETag     string                  `json:"source_etag"`
	SourceVersion  string                  `json:"source_version,omitempty"`
	SourceMetadata string                  `json:"source_metadata"`
	Parts          []snapshotMultipartPart `json:"parts,omitempty"`
}

func (s snapshotMultipartState) valid() bool {
	if !validKey(s.Key) || !validSnapshotUploadID(s.UploadID) ||
		!usesSnapshotMultipart(s.Size) || s.Size > maxSnapshotObjectBytes ||
		!validSnapshotPartETag(s.SourceETag) || len(s.SourceVersion) > 4096 ||
		!objectchecksum.ValidPart("SHA256", s.SourceMetadata) ||
		len(s.Parts) > int((s.Size+snapshotPartBytes-1)/snapshotPartBytes) {
		return false
	}
	for _, part := range s.Parts {
		if !validSnapshotPartETag(part.ETag) || !objectchecksum.ValidPart("SHA256", part.SHA256) {
			return false
		}
	}
	return true
}

func validSnapshotPartETag(etag string) bool {
	return etag != "" && (api.ObjectWriteConditions{IfMatch: etag}).Valid()
}

func validSnapshotUploadID(id string) bool {
	return id != "" && len(id) <= 4096 && !strings.ContainsAny(id, "\r\n\x00")
}

type snapshotMultipartOptions struct {
	vault, allowExisting bool
	expectedSHA256       string
	checkpoint           *snapshotMultipartCheckpoint
}

func transferSnapshotMultipart(ctx context.Context, source snapshotRangeSource, target store, key string, options snapshotMultipartOptions) (snapshotEntry, error) {
	entry := snapshotEntry{Bytes: source.size}
	var active *snapshotMultipartState
	if options.checkpoint != nil {
		active = options.checkpoint.multipart
	}
	metadata := snapshotMetadataDigest(source.headers)
	if active != nil && active.Key == key && (active.Size != source.size || active.SourceETag != source.etag ||
		active.SourceVersion != source.version || active.SourceMetadata != metadata) {
		return entry, errors.New("source version changed since multipart upload began")
	}
	if options.allowExisting {
		existing, err := headSnapshotRanges(ctx, target, key, source.size, "", "")
		if err == nil {
			sum, err := source.scan(ctx, nil)
			if err != nil {
				return entry, err
			}
			if options.expectedSHA256 != "" && options.expectedSHA256 != sum {
				return entry, errSnapshotSHA256
			}
			entry, err = verifyMultipartDestination(ctx, existing, source.headers, sum, options.vault)
			if err == nil && active != nil && active.Key == key {
				err = options.checkpoint.saveMultipart(nil)
			}
			return entry, err
		}
		if !isMissingS3Object(err) {
			return entry, fmt.Errorf("inspect existing multipart destination: %w", err)
		}
	}

	listed := map[int32]snapshotMultipartPart{}
	if active != nil {
		if active.Key != key {
			return entry, errors.New("saved multipart upload belongs to another object")
		}
		var err error
		listed, err = listSnapshotParts(ctx, target, *active)
		if err != nil {
			return entry, fmt.Errorf("read saved multipart upload: %w", err)
		}
	} else {
		id, err := startSnapshotMultipart(ctx, target, key, source.headers, options.vault)
		if err != nil {
			return entry, fmt.Errorf("start multipart upload: %w", err)
		}
		active = &snapshotMultipartState{
			Key: key, UploadID: id, Size: source.size, SourceETag: source.etag,
			SourceVersion: source.version, SourceMetadata: metadata,
		}
		if !active.valid() {
			abortSnapshotMultipart(ctx, target, *active)
			return entry, errors.New("invalid multipart upload identity")
		}
		if err := options.checkpoint.saveMultipart(active); err != nil {
			abortSnapshotMultipart(ctx, target, *active)
			return entry, err
		}
	}
	abort := options.checkpoint == nil
	defer func() {
		if abort {
			abortSnapshotMultipart(ctx, target, *active)
		}
	}()

	partCount := int((source.size + snapshotPartBytes - 1) / snapshotPartBytes)
	parts := make([]types.CompletedPart, 0, partCount)
	proofs := make([]objectchecksum.Part, 0, partCount)
	sum, err := source.scan(ctx, func(number int32, data []byte) error {
		checksum := digest(data)
		part, found := listed[number]
		index := int(number - 1)
		saved := index < len(active.Parts)
		if !found || part.SHA256 != checksum || (saved && active.Parts[index] != part) {
			var err error
			part, err = uploadSnapshotPart(ctx, target, *active, number, data, checksum)
			if err != nil {
				return err
			}
		}
		if !saved || active.Parts[index] != part {
			if saved {
				active.Parts[index] = part
			} else {
				active.Parts = append(active.Parts, part)
			}
			if err := options.checkpoint.saveMultipart(active); err != nil {
				return err
			}
		}
		parts = append(parts, types.CompletedPart{
			PartNumber: aws.Int32(number), ETag: aws.String(part.ETag), ChecksumSHA256: aws.String(part.SHA256),
		})
		proofs = append(proofs, objectchecksum.Part{Number: number, Size: int64(len(data)), Value: part.SHA256})
		return nil
	})
	if err != nil {
		return entry, err
	}
	if options.expectedSHA256 != "" && options.expectedSHA256 != sum {
		return entry, errSnapshotSHA256
	}
	checksum, err := objectchecksum.Build(objectchecksum.Policy{Algorithm: "SHA256", Type: objectchecksum.Composite}, proofs)
	if err != nil {
		return entry, err
	}
	// After an uncertain completion, keep the upload and let the next run
	// verify the current object before deciding whether any parts are needed.
	abort = false
	done, err := target.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{
		Bucket: aws.String(target.bucket), Key: aws.String(key), UploadId: aws.String(active.UploadID),
		IfNoneMatch: aws.String("*"), MpuObjectSize: aws.Int64(source.size), ChecksumType: types.ChecksumTypeComposite,
		MultipartUpload: &types.CompletedMultipartUpload{Parts: parts},
	})
	if err != nil {
		var apiError smithy.APIError
		if options.checkpoint == nil && errors.As(err, &apiError) &&
			(apiError.ErrorCode() == "PreconditionFailed" || apiError.ErrorCode() == "ConditionalRequestConflict") {
			abort = true
		}
		return entry, fmt.Errorf("complete create-only multipart upload: %w", err)
	}
	if done == nil || !validSnapshotPartETag(aws.ToString(done.ETag)) ||
		done.ChecksumType != "" && done.ChecksumType != types.ChecksumTypeComposite ||
		done.ChecksumSHA256 != nil && *done.ChecksumSHA256 != checksum.Value {
		return entry, errors.New("multipart completion returned an invalid receipt")
	}
	written, err := headSnapshotRanges(ctx, target, key, source.size, aws.ToString(done.ETag), "")
	if err != nil {
		return entry, fmt.Errorf("inspect completed multipart object: %w", err)
	}
	if version := aws.ToString(done.VersionId); version != "" && version != written.version {
		return entry, errors.New("multipart destination version changed before verification")
	}
	entry, err = verifyMultipartDestination(ctx, written, source.headers, sum, options.vault)
	if err != nil {
		return entry, err
	}
	return entry, options.checkpoint.saveMultipart(nil)
}

func verifyMultipartDestination(ctx context.Context, written snapshotRangeSource, expected *s3.GetObjectOutput, sum string, vault bool) (snapshotEntry, error) {
	got, err := written.scan(ctx, nil)
	if err != nil {
		return snapshotEntry{}, fmt.Errorf("verify multipart destination: %w", err)
	}
	if got != sum || !sameMetadata(expected, written.headers) ||
		vault && written.headers.ServerSideEncryption != types.ServerSideEncryptionAes256 {
		return snapshotEntry{}, errors.New("multipart destination checksum, metadata or vault encryption verification failed")
	}
	return snapshotEntry{Bytes: written.size, SHA256: got, MetadataSHA256: snapshotMetadataDigest(written.headers)}, nil
}

func startSnapshotMultipart(ctx context.Context, target store, key string, headers *s3.GetObjectOutput, vault bool) (string, error) {
	input := &s3.CreateMultipartUploadInput{
		Bucket: aws.String(target.bucket), Key: aws.String(key), ChecksumAlgorithm: types.ChecksumAlgorithmSha256,
		ChecksumType: types.ChecksumTypeComposite, ContentType: headers.ContentType, ContentDisposition: headers.ContentDisposition,
		CacheControl: headers.CacheControl, ContentEncoding: headers.ContentEncoding, ContentLanguage: headers.ContentLanguage,
		Metadata: headers.Metadata,
	}
	if vault {
		input.ServerSideEncryption = types.ServerSideEncryptionAes256
	}
	started, err := target.CreateMultipartUpload(ctx, input)
	if err != nil {
		return "", err
	}
	if started == nil || !validSnapshotUploadID(aws.ToString(started.UploadId)) {
		return "", errors.New("multipart initiation did not return a valid upload ID")
	}
	return *started.UploadId, nil
}

func listSnapshotParts(ctx context.Context, target store, upload snapshotMultipartState) (map[int32]snapshotMultipartPart, error) {
	page, err := target.ListParts(ctx, &s3.ListPartsInput{
		Bucket: aws.String(target.bucket), Key: aws.String(upload.Key), UploadId: aws.String(upload.UploadID),
		MaxParts: aws.Int32(int32(maxSnapshotObjectBytes / snapshotPartBytes)),
	})
	if err != nil {
		return nil, err
	}
	if page == nil || page.IsTruncated == nil || *page.IsTruncated || len(page.Parts) > int(maxSnapshotObjectBytes/snapshotPartBytes) ||
		page.Key != nil && *page.Key != upload.Key || page.Bucket != nil && *page.Bucket != target.bucket ||
		page.UploadId != nil && *page.UploadId != upload.UploadID {
		return nil, errors.New("unexpected multipart part listing")
	}
	parts := make(map[int32]snapshotMultipartPart, len(page.Parts))
	var previous int32
	for _, item := range page.Parts {
		number := aws.ToInt32(item.PartNumber)
		size := snapshotPartSize(upload.Size, number)
		part := snapshotMultipartPart{ETag: aws.ToString(item.ETag), SHA256: aws.ToString(item.ChecksumSHA256)}
		if number <= previous || size <= 0 || item.Size == nil || *item.Size != size ||
			!validSnapshotPartETag(part.ETag) || !objectchecksum.ValidPart("SHA256", part.SHA256) {
			return nil, errors.New("invalid multipart part proof")
		}
		parts[number], previous = part, number
	}
	return parts, nil
}

func uploadSnapshotPart(ctx context.Context, target store, upload snapshotMultipartState, number int32, data []byte, checksum string) (snapshotMultipartPart, error) {
	result, err := target.UploadPart(ctx, &s3.UploadPartInput{
		Bucket: aws.String(target.bucket), Key: aws.String(upload.Key), UploadId: aws.String(upload.UploadID), PartNumber: aws.Int32(number),
		ContentLength: aws.Int64(int64(len(data))), Body: bytes.NewReader(data), ChecksumSHA256: aws.String(checksum),
	})
	if err != nil {
		return snapshotMultipartPart{}, err
	}
	if result == nil || !validSnapshotPartETag(aws.ToString(result.ETag)) || aws.ToString(result.ChecksumSHA256) != checksum {
		return snapshotMultipartPart{}, errors.New("multipart part acknowledgment lacks the expected checksum or ETag")
	}
	return snapshotMultipartPart{ETag: *result.ETag, SHA256: checksum}, nil
}

func abortSnapshotMultipart(ctx context.Context, target store, upload snapshotMultipartState) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_, _ = target.AbortMultipartUpload(ctx, &s3.AbortMultipartUploadInput{
		Bucket: aws.String(target.bucket), Key: aws.String(upload.Key), UploadId: aws.String(upload.UploadID),
	})
}
