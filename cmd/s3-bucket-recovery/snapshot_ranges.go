package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/onebox-faas/faas/pkg/api"
)

const (
	snapshotPartBytes      int64 = 16 << 20
	maxSnapshotObjectBytes int64 = 1 << 30
)

var (
	errSnapshotSHA256   = errors.New("SHA-256 mismatch")
	errSnapshotMetadata = errors.New("metadata SHA-256 mismatch")
)

type snapshotRangeSource struct {
	store
	key, etag, version string
	requestedVersion   string
	size               int64
	headers            *s3.GetObjectOutput
}

func usesSnapshotMultipart(size int64) bool {
	return size > api.MaxObjectProxiedRequestBytes
}

func headSnapshotRanges(ctx context.Context, source store, key string, size int64, etag, version string) (snapshotRangeSource, error) {
	input := &s3.HeadObjectInput{
		Bucket: aws.String(source.bucket), Key: aws.String(key),
	}
	if version != "" {
		input.VersionId = aws.String(version)
	}
	head, err := source.HeadObject(ctx, input)
	if err != nil {
		return snapshotRangeSource{}, err
	}
	if head == nil {
		return snapshotRangeSource{}, errSnapshotResponseLength
	}
	current := aws.ToString(head.ETag)
	actualVersion := aws.ToString(head.VersionId)
	if head.ContentLength == nil || *head.ContentLength != size || aws.ToBool(head.DeleteMarker) ||
		!validSnapshotPartETag(current) || etag != "" && current != etag || version != "" && actualVersion != version {
		return snapshotRangeSource{}, errSnapshotResponseLength
	}
	return snapshotRangeSource{
		store: source, key: key, size: size, etag: current, version: actualVersion, requestedVersion: version,
		headers: &s3.GetObjectOutput{
			ContentType: head.ContentType, ContentDisposition: head.ContentDisposition, CacheControl: head.CacheControl,
			ContentEncoding: head.ContentEncoding, ContentLanguage: head.ContentLanguage, Metadata: head.Metadata,
			ServerSideEncryption: head.ServerSideEncryption, MissingMeta: head.MissingMeta,
		},
	}, nil
}

func snapshotPartSize(size int64, number int32) int64 {
	return min(snapshotPartBytes, size-int64(number-1)*snapshotPartBytes)
}

func (s snapshotRangeSource) scan(ctx context.Context, part func(int32, []byte) error) (string, error) {
	hash := sha256.New()
	for offset, number := int64(0), int32(1); offset < s.size; number++ {
		size := snapshotPartSize(s.size, number)
		data, err := s.readPart(ctx, offset, size)
		if err != nil {
			return "", fmt.Errorf("read part %d: %w", number, err)
		}
		_, _ = hash.Write(data)
		if part != nil {
			if err := part(number, data); err != nil {
				return "", fmt.Errorf("save part %d: %w", number, err)
			}
		}
		offset += size
	}
	after, err := headSnapshotRanges(ctx, s.store, s.key, s.size, s.etag, s.requestedVersion)
	if err != nil {
		return "", err
	}
	if after.version != s.version || snapshotMetadataDigest(after.headers) != snapshotMetadataDigest(s.headers) ||
		after.headers.ServerSideEncryption != s.headers.ServerSideEncryption {
		return "", errors.New("object identity or metadata changed during range reads")
	}
	return base64.StdEncoding.EncodeToString(hash.Sum(nil)), nil
}

func (s snapshotRangeSource) readPart(ctx context.Context, offset, size int64) ([]byte, error) {
	last := offset + size - 1
	input := &s3.GetObjectInput{
		Bucket: aws.String(s.bucket), Key: aws.String(s.key), IfMatch: aws.String(s.etag),
		Range: aws.String(fmt.Sprintf("bytes=%d-%d", offset, last)),
	}
	if s.requestedVersion != "" {
		input.VersionId = aws.String(s.requestedVersion)
	}
	object, err := s.GetObject(ctx, input)
	if err != nil {
		return nil, err
	}
	if object == nil || object.Body == nil {
		return nil, errSnapshotResponseLength
	}
	defer func() { _ = object.Body.Close() }()
	if object.ContentLength == nil || *object.ContentLength != size || aws.ToString(object.ETag) != s.etag ||
		aws.ToString(object.VersionId) != s.version || aws.ToBool(object.DeleteMarker) ||
		aws.ToString(object.ContentRange) != fmt.Sprintf("bytes %d-%d/%d", offset, last, s.size) {
		return nil, errSnapshotResponseLength
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(object.Body, data); err != nil {
		return nil, err
	}
	var extra [1]byte
	if _, err := io.ReadFull(object.Body, extra[:]); err == nil {
		return nil, errSnapshotBodyLength
	} else if !errors.Is(err, io.EOF) {
		return nil, err
	}
	return data, nil
}

func verifySnapshotRanges(ctx context.Context, source store, key string, entry snapshotEntry, checkMetadata bool) (snapshotRangeSource, error) {
	object, err := headSnapshotRanges(ctx, source, key, entry.Bytes, "", "")
	if err != nil {
		return object, err
	}
	sum, err := object.scan(ctx, nil)
	if err != nil {
		return object, err
	}
	if sum != entry.SHA256 {
		return object, errSnapshotSHA256
	}
	if checkMetadata && snapshotMetadataDigest(object.headers) != entry.MetadataSHA256 {
		return object, errSnapshotMetadata
	}
	return object, nil
}
