package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/onebox-faas/faas/pkg/api"
)

const maxBackupVersionPages = 100

type backupSelection struct {
	prefix                 string
	asOf                   time.Time
	plannedInventorySHA256 string
}

type backupVersionCursor struct {
	key, version string
}

type backupVersion struct {
	listedObject
	deleted, ambiguous bool
}

func (s backupSelection) inventory(ctx context.Context, source store, bound limits) ([]listedObject, error) {
	if s.asOf.IsZero() {
		return inventory(ctx, source, s.prefix, bound)
	}
	status, err := source.GetBucketVersioning(ctx, &s3.GetBucketVersioningInput{Bucket: aws.String(source.bucket)}, func(o *s3.Options) {
		o.HTTPClient = backupVersionMetadataClient{o.HTTPClient, api.MaxObjectBucketVersioningBodyBytes, "VersioningConfiguration"}
	})
	if err != nil {
		return nil, fmt.Errorf("read primary bucket versioning: %w", err)
	}
	if status == nil || status.Status != types.BucketVersioningStatusEnabled {
		return nil, errors.New("--as-of requires an Enabled versioned source bucket")
	}

	candidates := make(map[string]backupVersion)
	seenVersions := make(map[[sha256.Size]byte]bool)
	var cursor backupVersionCursor
	seenCursors := map[backupVersionCursor]bool{}
	for range maxBackupVersionPages {
		page, next, err := readBackupVersionPage(ctx, source, s.prefix, cursor)
		if err != nil {
			return nil, err
		}
		for _, entry := range page {
			identity := sha256.Sum256([]byte(entry.Key + "\x00" + entry.SourceVersionID))
			if seenVersions[identity] {
				return nil, errors.New("primary listed a duplicate object version")
			}
			seenVersions[identity] = true
			if entry.Modified.After(s.asOf) {
				continue
			}
			previous, found := candidates[entry.Key]
			switch {
			case !found || entry.Modified.After(previous.Modified):
				candidates[entry.Key] = entry
			case entry.Modified.Equal(previous.Modified):
				previous.ambiguous = true
				candidates[entry.Key] = previous
			}
		}
		if next.key == "" {
			return selectBackupVersions(candidates, bound)
		}
		if seenCursors[next] {
			return nil, errors.New("primary returned a repeated version listing cursor")
		}
		seenCursors[next], cursor = true, next
	}
	return nil, fmt.Errorf("primary version listing exceeded %d pages", maxBackupVersionPages)
}

func selectBackupVersions(candidates map[string]backupVersion, bound limits) ([]listedObject, error) {
	objects := make([]listedObject, 0, min(len(candidates), bound.objects))
	var total int64
	for _, entry := range candidates {
		if entry.ambiguous {
			return nil, fmt.Errorf("ambiguous history for key %q at the backup cutoff", entry.Key)
		}
		if !immutableSnapshotVersionID(entry.SourceVersionID) {
			return nil, fmt.Errorf("key %q has a mutable null version at the backup cutoff", entry.Key)
		}
		if entry.deleted {
			continue
		}
		if len(objects) >= bound.objects || entry.Bytes > bound.bytes-total || entry.Bytes > maxSnapshotObjectBytes {
			return nil, errors.New("primary inventory exceeds the pilot object count, total bytes, or per-object transfer limit")
		}
		total += entry.Bytes
		objects = append(objects, entry.listedObject)
	}
	slices.SortFunc(objects, func(a, b listedObject) int { return strings.Compare(a.Key, b.Key) })
	return objects, nil
}

func readBackupVersionPage(ctx context.Context, source store, prefix string, cursor backupVersionCursor) ([]backupVersion, backupVersionCursor, error) {
	const pageSize = 1000
	input := &s3.ListObjectVersionsInput{
		Bucket: aws.String(source.bucket), EncodingType: types.EncodingTypeUrl, MaxKeys: aws.Int32(pageSize),
	}
	if prefix != "" {
		input.Prefix = aws.String(prefix)
	}
	if cursor.key != "" {
		input.KeyMarker = aws.String(cursor.key)
		input.VersionIdMarker = aws.String(cursor.version)
	}
	page, err := source.ListObjectVersions(ctx, input, func(o *s3.Options) {
		o.HTTPClient = backupVersionMetadataClient{o.HTTPClient, maxManifestBytes, "ListVersionsResult"}
	})
	if err != nil {
		return nil, backupVersionCursor{}, fmt.Errorf("list primary bucket versions: %w", err)
	}
	invalidPage := errors.New("primary returned an invalid version listing page")
	if page == nil || page.IsTruncated == nil || page.EncodingType != types.EncodingTypeUrl ||
		len(page.Versions)+len(page.DeleteMarkers) > pageSize || len(page.CommonPrefixes) != 0 {
		return nil, backupVersionCursor{}, invalidPage
	}
	entries := make([]backupVersion, 0, len(page.Versions)+len(page.DeleteMarkers))
	lastKey := cursor.key
	appendEntry := func(rawKey, version, etag string, modified *time.Time, size int64, deleted bool) error {
		key, err := decodeBackupVersionKey(rawKey, prefix)
		if err != nil || key < cursor.key || !validBackupVersionID(version) || modified == nil ||
			modified.IsZero() || size < 0 || !deleted && !validSnapshotPartETag(etag) {
			return invalidPage
		}
		entries = append(entries, backupVersion{
			listedObject: listedObject{
				snapshotEntry: snapshotEntry{Key: key, Bytes: size, SourceVersionID: version},
				ETag:          etag, Modified: modified.UTC(),
			},
			deleted: deleted,
		})
		lastKey = max(lastKey, key)
		return nil
	}
	for _, version := range page.Versions {
		if version.Size == nil {
			return nil, backupVersionCursor{}, invalidPage
		}
		if err := appendEntry(aws.ToString(version.Key), aws.ToString(version.VersionId), aws.ToString(version.ETag),
			version.LastModified, *version.Size, false); err != nil {
			return nil, backupVersionCursor{}, err
		}
	}
	for _, marker := range page.DeleteMarkers {
		if err := appendEntry(aws.ToString(marker.Key), aws.ToString(marker.VersionId), "", marker.LastModified, 0, true); err != nil {
			return nil, backupVersionCursor{}, err
		}
	}
	nextKey, nextVersion := aws.ToString(page.NextKeyMarker), aws.ToString(page.NextVersionIdMarker)
	if !*page.IsTruncated && nextKey == "" && nextVersion == "" {
		return entries, backupVersionCursor{}, nil
	}
	key, err := decodeBackupVersionKey(nextKey, prefix)
	next := backupVersionCursor{key: key, version: nextVersion}
	if !*page.IsTruncated || err != nil || len(entries) == 0 || key < lastKey || next == cursor ||
		!validBackupVersionID(nextVersion) {
		return nil, backupVersionCursor{}, errors.New("primary returned an invalid version listing cursor")
	}
	return entries, next, nil
}

func decodeBackupVersionKey(raw, prefix string) (string, error) {
	key, err := url.QueryUnescape(raw)
	if err != nil || !utf8.ValidString(key) || !validKey(key) || !strings.HasPrefix(key, prefix) {
		return "", errors.New("invalid version listing key")
	}
	return key, nil
}

func validBackupVersionID(id string) bool {
	return id != "" && len(id) <= api.ObjectProviderVersionIDMaxBytes && utf8.ValidString(id) &&
		strings.IndexFunc(id, func(r rune) bool { return r < 32 || r == 127 }) < 0
}

func immutableSnapshotVersionID(id string) bool {
	return id != "null" && validBackupVersionID(id)
}

type backupVersionMetadataClient struct {
	base  aws.HTTPClient
	limit int64
	root  string
}

func (c backupVersionMetadataClient) Do(r *http.Request) (*http.Response, error) {
	response, err := c.base.Do(r)
	if err != nil {
		return response, err
	}
	original := response.Body
	defer func() { _ = original.Close() }()
	body, err := io.ReadAll(io.LimitReader(original, c.limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > c.limit {
		return nil, errors.New("primary version metadata response exceeds the size limit")
	}
	if response.StatusCode >= 200 && response.StatusCode < 300 {
		var document struct{ XMLName xml.Name }
		if err := xml.Unmarshal(body, &document); err != nil || document.XMLName.Local != c.root {
			return nil, fmt.Errorf("invalid primary %s response", c.root)
		}
	}
	response.Body = io.NopCloser(bytes.NewReader(body))
	return response, nil
}
