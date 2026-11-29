package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
	"github.com/onebox-faas/faas/pkg/api"
)

const maxManifestBytes = 16 << 20

type recoveryReport struct {
	SnapshotID           string    `json:"snapshot_id"`
	Objects              int       `json:"objects"`
	Bytes                int64     `json:"bytes"`
	StartedAt            time.Time `json:"started_at"`
	CompletedAt          time.Time `json:"completed_at"`
	DurationMilliseconds int64     `json:"duration_ms"`
}

type snapshotManifest struct {
	Version    int             `json:"version"`
	ID         string          `json:"snapshot_id"`
	StartedAt  time.Time       `json:"started_at"`
	FinishedAt time.Time       `json:"finished_at"`
	Objects    []snapshotEntry `json:"objects"`
}

type snapshotEntry struct {
	Key    string `json:"key"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

type listedObject struct {
	snapshotEntry
	etag     string
	modified time.Time
}

func validSnapshotID(id string) bool {
	if len(id) != 26 {
		return false
	}
	for _, ch := range id {
		if (ch < 'A' || ch > 'Z') && (ch < '2' || ch > '7') {
			return false
		}
	}
	return true
}

func manifestKey(id string) string {
	return "gregale-snapshots/" + id + "/manifest.json"
}

func snapshotObjectKey(id, key string) string {
	sum := sha256.Sum256([]byte(key))
	return "gregale-snapshots/" + id + "/objects/" + hex.EncodeToString(sum[:])
}

func inventory(ctx context.Context, source store, bound limits) ([]listedObject, error) {
	pages := s3.NewListObjectsV2Paginator(source.Client, &s3.ListObjectsV2Input{
		Bucket: aws.String(source.bucket), EncodingType: types.EncodingTypeUrl,
	}, func(o *s3.ListObjectsV2PaginatorOptions) { o.Limit = 1000 })
	seen := make(map[string]bool)
	tokens := make(map[string]bool)
	var result []listedObject
	var total int64
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("list primary bucket: %w", err)
		}
		if page.IsTruncated == nil || page.EncodingType != types.EncodingTypeUrl || len(page.Contents) > 1000 {
			return nil, errors.New("primary returned an incomplete inventory listing")
		}
		if aws.ToBool(page.IsTruncated) {
			token := aws.ToString(page.NextContinuationToken)
			if token == "" || tokens[token] || len(page.Contents) == 0 {
				return nil, errors.New("primary returned an invalid inventory cursor")
			}
			tokens[token] = true
		}
		for _, object := range page.Contents {
			entry, err := readListedObject(object)
			if err != nil {
				return nil, err
			}
			if seen[entry.Key] {
				return nil, errors.New("primary listed a duplicate key")
			}
			if len(result) >= bound.objects || entry.Bytes > bound.bytes-total || entry.Bytes > api.MaxObjectProxiedRequestBytes {
				return nil, errors.New("primary inventory exceeds the pilot object count, total bytes, or per-object transfer limit")
			}
			seen[entry.Key] = true
			total += entry.Bytes
			result = append(result, entry)
		}
	}
	slices.SortFunc(result, func(a, b listedObject) int { return strings.Compare(a.Key, b.Key) })
	return result, nil
}

func readListedObject(object types.Object) (listedObject, error) {
	key, err := url.QueryUnescape(aws.ToString(object.Key))
	if err != nil || !validKey(key) || object.Size == nil ||
		*object.Size < 0 || object.LastModified == nil || aws.ToString(object.ETag) == "" {
		return listedObject{}, errors.New("primary returned an invalid object listing entry")
	}
	return listedObject{
		snapshotEntry: snapshotEntry{Key: key, Bytes: *object.Size},
		etag:          *object.ETag, modified: object.LastModified.UTC(),
	}, nil
}

func backup(ctx context.Context, source, vault store, id string, bound limits) (int, int64, error) {
	m := snapshotManifest{Version: 1, ID: id, StartedAt: time.Now().UTC(), Objects: []snapshotEntry{}}
	objects, err := inventory(ctx, source, bound)
	if err != nil {
		return 0, 0, err
	}
	var total int64
	for i, object := range objects {
		data, headers, err := readObject(ctx, source, object.Key, object.etag, object.Bytes)
		if err != nil {
			return 0, 0, fmt.Errorf("read source object %d: %w", i+1, err)
		}
		object.SHA256 = digest(data)
		target := snapshotObjectKey(id, object.Key)
		if err := writeObject(ctx, vault, target, data, headers, true, false); err != nil {
			return 0, 0, fmt.Errorf("copy object %d to vault: %w", i+1, err)
		}
		m.Objects = append(m.Objects, object.snapshotEntry)
		total += object.Bytes
	}
	// A second complete inventory detects changes that occurred during the
	// copy. Concurrent writers must be paused for a consistent recovery point.
	after, err := inventory(ctx, source, bound)
	if err != nil {
		return 0, 0, err
	}
	if len(objects) != len(after) {
		return 0, 0, errors.New("source inventory changed during backup")
	}
	for i := range objects {
		if objects[i] != after[i] {
			return 0, 0, errors.New("source inventory changed during backup")
		}
	}
	m.FinishedAt = time.Now().UTC()
	body, err := json.Marshal(m)
	if err != nil {
		return 0, 0, err
	}
	if len(body) > maxManifestBytes {
		return 0, 0, errors.New("snapshot manifest exceeds the recovery size limit")
	}
	if err := writeObject(ctx, vault, manifestKey(id), body, &s3.GetObjectOutput{ContentType: aws.String("application/json")}, true, false); err != nil {
		return 0, 0, fmt.Errorf("publish vault manifest: %w", err)
	}
	return len(m.Objects), total, nil
}

func restore(ctx context.Context, vault, target store, id string, bound limits) (int, int64, error) {
	manifestBody, _, err := readObject(ctx, vault, manifestKey(id), "", -1)
	if err != nil {
		return 0, 0, fmt.Errorf("read vault manifest: %w", err)
	}
	var m snapshotManifest
	if err := json.Unmarshal(manifestBody, &m); err != nil {
		return 0, 0, fmt.Errorf("decode vault manifest: %w", err)
	}
	total, err := validateManifest(m, id, bound)
	if err != nil {
		return 0, 0, err
	}
	for i, entry := range m.Objects {
		data, headers, err := readObject(ctx, vault, snapshotObjectKey(id, entry.Key), "", entry.Bytes)
		if err != nil {
			return 0, 0, fmt.Errorf("read vault object %d: %w", i+1, err)
		}
		if digest(data) != entry.SHA256 {
			return 0, 0, fmt.Errorf("SHA-256 mismatch for vault object %d", i+1)
		}
		if err := writeObject(ctx, target, entry.Key, data, headers, false, true); err != nil {
			return 0, 0, fmt.Errorf("restore object %d: %w", i+1, err)
		}
	}
	return len(m.Objects), total, nil
}

func validateManifest(m snapshotManifest, id string, bound limits) (int64, error) {
	if m.Version != 1 || m.ID != id || m.Objects == nil || len(m.Objects) > bound.objects ||
		m.StartedAt.IsZero() || m.FinishedAt.Before(m.StartedAt) {
		return 0, errors.New("invalid vault manifest identity, dates, or object count")
	}
	seen := make(map[string]bool)
	var total int64
	for _, entry := range m.Objects {
		sum, err := base64.StdEncoding.DecodeString(entry.SHA256)
		if !validKey(entry.Key) || seen[entry.Key] || len(sum) != sha256.Size || err != nil ||
			entry.Bytes < 0 || entry.Bytes > api.MaxObjectProxiedRequestBytes || entry.Bytes > bound.bytes-total {
			return 0, errors.New("invalid or oversized vault manifest entry")
		}
		seen[entry.Key] = true
		total += entry.Bytes
	}
	return total, nil
}

func validKey(key string) bool {
	if key == "" || len(key) > 1024 || strings.ContainsRune(key, 0) {
		return false
	}
	for _, segment := range strings.Split(key, "/") {
		if segment == "." || segment == ".." {
			return false
		}
	}
	return true
}

func readObject(ctx context.Context, source store, key, etag string, expected int64) ([]byte, *s3.GetObjectOutput, error) {
	input := &s3.GetObjectInput{Bucket: aws.String(source.bucket), Key: aws.String(key)}
	if etag != "" {
		input.IfMatch = aws.String(etag)
	}
	object, err := source.GetObject(ctx, input)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = object.Body.Close() }()
	limit := expected
	if expected < 0 {
		limit = maxManifestBytes
	}
	if object.ContentLength == nil || *object.ContentLength < 0 || *object.ContentLength > limit ||
		(expected >= 0 && *object.ContentLength != expected) ||
		(etag != "" && aws.ToString(object.ETag) != etag) {
		return nil, nil, errors.New("object response length or identity disagrees with the snapshot")
	}
	data, err := io.ReadAll(io.LimitReader(object.Body, limit+1))
	if err != nil {
		return nil, nil, err
	}
	if int64(len(data)) != *object.ContentLength {
		return nil, nil, errors.New("object body length disagrees with the response")
	}
	return data, object, nil
}

func writeObject(ctx context.Context, target store, key string, data []byte, headers *s3.GetObjectOutput, vault, allowExisting bool) error {
	size := int64(len(data))
	in := &s3.PutObjectInput{
		Bucket: aws.String(target.bucket), Key: aws.String(key), IfNoneMatch: aws.String("*"),
		Body: bytes.NewReader(data), ContentLength: aws.Int64(size),
		ContentType: headers.ContentType, ContentDisposition: headers.ContentDisposition,
		CacheControl: headers.CacheControl, ContentEncoding: headers.ContentEncoding,
		ContentLanguage: headers.ContentLanguage, Metadata: headers.Metadata,
	}
	if vault {
		in.ServerSideEncryption = types.ServerSideEncryptionAes256
		in.ChecksumAlgorithm = types.ChecksumAlgorithmSha256
		in.ChecksumSHA256 = aws.String(digest(data))
	}
	_, err := target.PutObject(ctx, in)
	if err != nil {
		var apiErr smithy.APIError
		if !allowExisting || !errors.As(err, &apiErr) || apiErr.ErrorCode() != "PreconditionFailed" {
			return err
		}
	}
	got, gotHeaders, err := readObject(ctx, target, key, "", size)
	if err != nil {
		return fmt.Errorf("verify destination: %w", err)
	}
	if !bytes.Equal(got, data) || (vault && gotHeaders.ServerSideEncryption != types.ServerSideEncryptionAes256) ||
		!sameMetadata(headers, gotHeaders) {
		return errors.New("destination checksum, metadata or vault encryption verification failed")
	}
	return nil
}

func sameMetadata(expected, got *s3.GetObjectOutput) bool {
	// Providers may assign a default content type when the source omits one.
	return (expected.ContentType == nil || aws.ToString(expected.ContentType) == aws.ToString(got.ContentType)) &&
		aws.ToString(expected.ContentDisposition) == aws.ToString(got.ContentDisposition) &&
		aws.ToString(expected.ContentEncoding) == aws.ToString(got.ContentEncoding) &&
		aws.ToString(expected.ContentLanguage) == aws.ToString(got.ContentLanguage) &&
		aws.ToString(expected.CacheControl) == aws.ToString(got.CacheControl) &&
		maps.Equal(expected.Metadata, got.Metadata)
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return base64.StdEncoding.EncodeToString(sum[:])
}
