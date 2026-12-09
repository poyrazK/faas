package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectchecksum"
)

const (
	maxManifestBytes                = 16 << 20
	maxSnapshotObjects              = 10000
	snapshotVersionBytesOnly        = 1
	snapshotVersionWithMetadata     = 2
	snapshotVersionWithSourcePrefix = 3
	snapshotVersionWithSourceBucket = 4
	snapshotVersionWithAsOf         = 5
	snapshotPrefix                  = "gregale-snapshots/"
)

var (
	errInvalidSnapshotManifest   = errors.New("invalid snapshot manifest")
	errSnapshotKeySelectionLimit = errors.New("selected snapshot objects exceed the object or byte limit")
	errSnapshotResponseLength    = errors.New("object response length or identity disagrees with the snapshot")
	errSnapshotBodyLength        = errors.New("object body length disagrees with the response")
)

type recoveryReport struct {
	SnapshotID           string                  `json:"snapshot_id"`
	Prefix               string                  `json:"prefix,omitempty"`
	DestinationPrefix    string                  `json:"destination_prefix,omitempty"`
	Keys                 []string                `json:"keys,omitempty"`
	Objects              int                     `json:"objects"`
	Bytes                int64                   `json:"bytes"`
	AsOf                 time.Time               `json:"as_of,omitzero"`
	StartedAt            time.Time               `json:"started_at"`
	CompletedAt          time.Time               `json:"completed_at"`
	DurationMilliseconds int64                   `json:"duration_ms"`
	Preflight            *restorePreflightReport `json:"preflight,omitempty"`
}

func (r *recoveryReport) finish() {
	r.CompletedAt = time.Now().UTC()
	r.DurationMilliseconds = r.CompletedAt.Sub(r.StartedAt).Milliseconds()
}

type snapshotManifest struct {
	Version            int             `json:"version"`
	ID                 string          `json:"snapshot_id"`
	SourceBucketSHA256 string          `json:"source_bucket_sha256,omitempty"`
	SourcePrefix       string          `json:"source_prefix,omitempty"`
	AsOf               time.Time       `json:"as_of,omitzero"`
	StartedAt          time.Time       `json:"started_at"`
	FinishedAt         time.Time       `json:"finished_at"`
	Objects            []snapshotEntry `json:"objects"`
	manifestSHA256     string
}

func (m snapshotManifest) hasMetadata() bool {
	return m.Version >= snapshotVersionWithMetadata && m.Version <= snapshotVersionWithAsOf
}

func (m snapshotManifest) recoveryPoint() time.Time {
	if !m.AsOf.IsZero() {
		return m.AsOf.UTC()
	}
	return m.StartedAt.UTC()
}

func (m snapshotManifest) containsKeys(keys snapshotKeySet) bool {
	remaining := len(keys)
	if remaining == 0 {
		return true
	}
	// A validated manifest contains each key at most once.
	for _, entry := range m.Objects {
		if _, wanted := keys[entry.Key]; wanted {
			remaining--
			if remaining == 0 {
				return true
			}
		}
	}
	return false
}

func validSnapshotSourcePrefix(prefix string) bool {
	return len(prefix) <= api.MaxObjectS3ListTextBytes && utf8.ValidString(prefix) && !strings.ContainsRune(prefix, 0)
}

type snapshotManifestChecks struct {
	trustedKey           ed25519.PublicKey
	expectedSHA256       string
	expectedSHA256Source string
}

type snapshotKeySet map[string]struct{}

func (keys *snapshotKeySet) add(key string) error {
	if !validKey(key) {
		return fmt.Errorf("invalid snapshot key %q", key)
	}
	if _, exists := (*keys)[key]; exists {
		return nil
	}
	if len(*keys) >= maxSnapshotObjects {
		return fmt.Errorf("snapshot key selection exceeds %d keys", maxSnapshotObjects)
	}
	if *keys == nil {
		*keys = make(snapshotKeySet)
	}
	(*keys)[key] = struct{}{}
	return nil
}

type restoreSelection struct {
	prefix            string
	destinationPrefix string
	keys              snapshotKeySet
}

func (s restoreSelection) sortedKeys() []string {
	return slices.Sorted(maps.Keys(s.keys))
}

func (s restoreSelection) destinationKey(original string) string {
	if s.destinationPrefix == "" {
		return original
	}
	return s.destinationPrefix + strings.TrimPrefix(original, s.prefix)
}

type snapshotEntry struct {
	Key             string `json:"key"`
	Bytes           int64  `json:"bytes"`
	SHA256          string `json:"sha256"`
	MetadataSHA256  string `json:"metadata_sha256,omitempty"`
	SourceVersionID string `json:"source_version_id,omitempty"`
}

type listedObject struct {
	snapshotEntry
	ETag     string    `json:"etag"`
	Modified time.Time `json:"modified"`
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
	return snapshotPrefix + id + "/manifest.json"
}

func snapshotObjectKey(id, key string) string {
	sum := sha256.Sum256([]byte(key))
	return snapshotPrefix + id + "/objects/" + hex.EncodeToString(sum[:])
}

func walkPrimaryListing(ctx context.Context, source store, prefix string, visit func(string, types.Object) error) error {
	input := &s3.ListObjectsV2Input{
		Bucket: aws.String(source.bucket), EncodingType: types.EncodingTypeUrl,
	}
	if prefix != "" {
		input.Prefix = aws.String(prefix)
	}
	const pageSize = 1000
	pages := s3.NewListObjectsV2Paginator(source.Client, input, func(o *s3.ListObjectsV2PaginatorOptions) { o.Limit = pageSize })
	seen := make(map[string]bool)
	tokens := make(map[string]bool)
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return fmt.Errorf("list primary bucket: %w", err)
		}
		if page.IsTruncated == nil || page.EncodingType != types.EncodingTypeUrl ||
			len(page.Contents) > pageSize || len(page.CommonPrefixes) != 0 {
			return errors.New("primary returned an incomplete inventory listing")
		}
		if aws.ToBool(page.IsTruncated) {
			token := aws.ToString(page.NextContinuationToken)
			if token == "" || tokens[token] || len(page.Contents) == 0 {
				return errors.New("primary returned an invalid inventory cursor")
			}
			tokens[token] = true
		}
		for _, object := range page.Contents {
			key, err := url.QueryUnescape(aws.ToString(object.Key))
			if err != nil || key == "" || len(key) > 1024 || !utf8.ValidString(key) || !strings.HasPrefix(key, prefix) {
				return errors.New("primary returned an invalid object listing entry")
			}
			if seen[key] {
				return errors.New("primary listed a duplicate key")
			}
			if err := visit(key, object); err != nil {
				return err
			}
			seen[key] = true
		}
	}
	return nil
}

func inventory(ctx context.Context, source store, prefix string, bound limits) ([]listedObject, error) {
	var result []listedObject
	var total int64
	if err := walkPrimaryListing(ctx, source, prefix, func(key string, object types.Object) error {
		entry, err := readListedObject(key, object)
		if err != nil {
			return err
		}
		if len(result) >= bound.objects || entry.Bytes > bound.bytes-total || entry.Bytes > maxSnapshotObjectBytes {
			return errors.New("primary inventory exceeds the pilot object count, total bytes, or per-object transfer limit")
		}
		total += entry.Bytes
		result = append(result, entry)
		return nil
	}); err != nil {
		return nil, err
	}
	slices.SortFunc(result, func(a, b listedObject) int { return strings.Compare(a.Key, b.Key) })
	return result, nil
}

func readListedObject(key string, object types.Object) (listedObject, error) {
	if !validKey(key) || object.Size == nil ||
		*object.Size < 0 || object.LastModified == nil || aws.ToString(object.ETag) == "" {
		return listedObject{}, errors.New("primary returned an invalid object listing entry")
	}
	return listedObject{
		snapshotEntry: snapshotEntry{Key: key, Bytes: *object.Size},
		ETag:          *object.ETag, Modified: object.LastModified.UTC(),
	}, nil
}

func backup(ctx context.Context, source, vault store, id string, selection backupSelection, bound limits, checkpoint *backupCheckpoint, signer ed25519.PrivateKey, workers int) (snapshotManifest, int64, error) {
	if !objectchecksum.ValidPart("SHA256", source.scopeSHA256) {
		return snapshotManifest{}, 0, errors.New("invalid backup source bucket identity")
	}
	m := snapshotManifest{
		Version: snapshotVersionWithSourceBucket, ID: id, SourceBucketSHA256: source.scopeSHA256,
		SourcePrefix: selection.prefix, AsOf: selection.asOf, StartedAt: time.Now().UTC(),
	}
	if !m.AsOf.IsZero() {
		m.Version = snapshotVersionWithAsOf
		if m.AsOf.After(m.StartedAt) {
			return snapshotManifest{}, 0, errors.New("backup cutoff is after backup start")
		}
	}
	manifestHeaders := &s3.GetObjectOutput{ContentType: aws.String("application/json")}
	var signingKey ed25519.PublicKey
	var signingKeySHA256 string
	if signer != nil {
		signingKey = signer.Public().(ed25519.PublicKey)
		signingKeySHA256 = digest(signingKey)
	}
	resuming := checkpoint != nil && checkpoint.state.SnapshotID != ""
	if resuming {
		if checkpoint.state.SnapshotID != id {
			return snapshotManifest{}, 0, errors.New("backup checkpoint snapshot ID changed")
		}
		if checkpoint.state.SourcePrefix != selection.prefix {
			return snapshotManifest{}, 0, errors.New("backup checkpoint belongs to a different source prefix")
		}
		if !checkpoint.state.AsOf.Equal(m.AsOf) {
			return snapshotManifest{}, 0, errors.New("backup checkpoint requires the original --as-of setting")
		}
		if checkpoint.state.PlannedInventorySHA256 != selection.plannedInventorySHA256 {
			return snapshotManifest{}, 0, errors.New("backup checkpoint requires the original --from-plan setting")
		}
		if checkpoint.state.SigningKeySHA256 != signingKeySHA256 {
			return snapshotManifest{}, 0, errors.New("backup checkpoint requires the original signing key setting")
		}
		if checkpoint.state.SourceBucketSHA256 == "" {
			// Keep the original manifest format for backups started by an older CLI.
			m.SourceBucketSHA256 = ""
			m.Version = snapshotVersionWithMetadata
			if selection.prefix != "" {
				m.Version = snapshotVersionWithSourcePrefix
			}
		} else if checkpoint.state.SourceBucketSHA256 != m.SourceBucketSHA256 {
			return snapshotManifest{}, 0, errors.New("backup checkpoint belongs to a different source bucket identity")
		}
		m.StartedAt = checkpoint.state.StartedAt
		if len(checkpoint.manifest) != 0 {
			prepared, err := decodeSnapshotManifest(checkpoint.manifest, signingKey)
			if err != nil {
				return snapshotManifest{}, 0, fmt.Errorf("invalid prepared backup manifest: %w", err)
			}
			if prepared.Version != m.Version || prepared.SourceBucketSHA256 != m.SourceBucketSHA256 ||
				prepared.SourcePrefix != m.SourcePrefix || !prepared.AsOf.Equal(m.AsOf) || !prepared.StartedAt.Equal(m.StartedAt) {
				return snapshotManifest{}, 0, errors.New("invalid prepared backup manifest")
			}
			total, err := validateManifest(prepared, id, bound)
			if err != nil {
				return snapshotManifest{}, 0, fmt.Errorf("validate prepared backup manifest: %w", err)
			}
			_, err = verifyStoredObject(ctx, vault, manifestKey(id), checkpoint.manifest, manifestHeaders, true)
			if err == nil {
				prepared.manifestSHA256 = digest(checkpoint.manifest)
				return prepared, total, nil
			}
			if !isMissingS3Object(err) {
				return snapshotManifest{}, 0, fmt.Errorf("recover vault manifest: %w", err)
			}
			m.FinishedAt = prepared.FinishedAt
		}
	}
	objects, err := selection.inventory(ctx, source, bound)
	if err != nil {
		return snapshotManifest{}, 0, err
	}
	if err := selection.verifyPlannedInventory(objects); err != nil {
		return snapshotManifest{}, 0, err
	}
	if resuming && !slices.Equal(objects, checkpoint.state.Inventory) {
		return snapshotManifest{}, 0, errors.New("source inventory changed since the backup checkpoint")
	}
	if checkpoint != nil && !resuming {
		if err := checkpoint.saveInventory(m, objects, signingKeySHA256, selection.plannedInventorySHA256); err != nil {
			return snapshotManifest{}, 0, err
		}
	}
	var multipartCheckpoint *snapshotMultipartCheckpoint
	if checkpoint != nil {
		multipartCheckpoint = &checkpoint.snapshotMultipartCheckpoint
	}
	// Keep manifest order independent of the order workers finish in.
	m.Objects = make([]snapshotEntry, len(objects))
	err = transferSnapshotObjects(ctx, len(objects), workers, func(i int) int64 {
		return objects[i].Bytes
	}, func(ctx context.Context, i int) error {
		entry, err := backupSnapshotObject(ctx, source, vault, id, objects[i], i+1, resuming, multipartCheckpoint)
		m.Objects[i] = entry
		return err
	})
	if err != nil {
		return snapshotManifest{}, 0, err
	}
	// Recheck the selected state before publishing. A live inventory still
	// requires paused writers for a consistent recovery point.
	after, err := selection.inventory(ctx, source, bound)
	if err != nil {
		return snapshotManifest{}, 0, err
	}
	if !slices.Equal(objects, after) {
		return snapshotManifest{}, 0, errors.New("source inventory changed during backup")
	}
	if checkpoint != nil && checkpoint.multipart != nil {
		return snapshotManifest{}, 0, errors.New("backup has an unfinished multipart upload")
	}
	if m.FinishedAt.IsZero() {
		m.FinishedAt = time.Now().UTC()
	}
	body, err := encodeSnapshotManifest(m, signer)
	if err != nil {
		return snapshotManifest{}, 0, err
	}
	if len(body) > maxManifestBytes {
		return snapshotManifest{}, 0, errors.New("snapshot manifest exceeds the recovery size limit")
	}
	if checkpoint != nil {
		if len(checkpoint.manifest) == 0 {
			if err := checkpoint.saveManifest(body); err != nil {
				return snapshotManifest{}, 0, fmt.Errorf("save prepared backup manifest: %w", err)
			}
		} else {
			if !bytes.Equal(body, checkpoint.manifest) {
				return snapshotManifest{}, 0, errors.New("verified vault copies changed since the backup manifest was prepared")
			}
			body = checkpoint.manifest
		}
	}
	if _, err := writeObject(ctx, vault, manifestKey(id), body, manifestHeaders, true, resuming); err != nil {
		return snapshotManifest{}, 0, fmt.Errorf("publish vault manifest: %w", err)
	}
	m.manifestSHA256 = digest(body)
	var total int64
	for _, entry := range m.Objects {
		total += entry.Bytes
	}
	return m, total, nil
}

func backupSnapshotObject(ctx context.Context, source, vault store, id string, object listedObject, number int, resuming bool, checkpoint *snapshotMultipartCheckpoint) (snapshotEntry, error) {
	key := snapshotObjectKey(id, object.Key)
	if usesSnapshotMultipart(object.Bytes) {
		from, err := headSnapshotRanges(ctx, source, object.Key, object.Bytes, object.ETag, object.SourceVersionID)
		if err != nil {
			return snapshotEntry{}, fmt.Errorf("inspect source object %d: %w", number, err)
		}
		entry, err := transferSnapshotMultipart(ctx, from, vault, key, snapshotMultipartOptions{
			vault: true, allowExisting: resuming, checkpoint: checkpoint,
		})
		if err != nil {
			return snapshotEntry{}, fmt.Errorf("copy object %d to vault: %w", number, err)
		}
		entry.Key = object.Key
		entry.SourceVersionID = object.SourceVersionID
		return entry, nil
	}
	data, headers, err := readObjectVersion(ctx, source, object.Key, object.ETag, object.SourceVersionID, object.Bytes)
	if err != nil {
		return snapshotEntry{}, fmt.Errorf("read source object %d: %w", number, err)
	}
	if err := ctx.Err(); err != nil {
		return snapshotEntry{}, err
	}
	object.SHA256 = digest(data)
	vaultHeaders, err := copySnapshotObjectToVault(ctx, vault, key, data, headers, resuming)
	if err != nil {
		return snapshotEntry{}, fmt.Errorf("copy object %d to vault: %w", number, err)
	}
	object.MetadataSHA256 = snapshotMetadataDigest(vaultHeaders)
	return object.snapshotEntry, nil
}

func copySnapshotObjectToVault(ctx context.Context, vault store, key string, data []byte, headers *s3.GetObjectOutput, resuming bool) (*s3.GetObjectOutput, error) {
	if resuming {
		stored, err := verifyStoredObject(ctx, vault, key, data, headers, true)
		if !isMissingS3Object(err) {
			return stored, err
		}
	}
	return writeObject(ctx, vault, key, data, headers, true, resuming)
}

func restore(ctx context.Context, vault, target store, id string, selection restoreSelection, bound limits, preflight *restorePreflightReport, checkpoint *restoreCheckpoint, checks snapshotManifestChecks, workers int) (int, int64, error) {
	m, total, err := loadRestoreManifest(ctx, vault, id, selection, bound, checks)
	if err != nil {
		return 0, 0, err
	}
	var multipartCheckpoint *snapshotMultipartCheckpoint
	if checkpoint != nil {
		if err := checkpoint.bindManifest(m, selection, time.Time{}); err != nil {
			return 0, 0, err
		}
		multipartCheckpoint = &checkpoint.snapshotMultipartCheckpoint
	}
	if preflight != nil {
		if err := checkRestorePreflight(ctx, vault, target, m, selection, preflight, workers); err != nil {
			return 0, 0, err
		}
	}
	if err := restoreSnapshotObjects(ctx, vault, target, m, selection, multipartCheckpoint, workers); err != nil {
		return 0, 0, err
	}
	return len(m.Objects), total, nil
}

func restoreSnapshotObjects(ctx context.Context, vault, target store, m snapshotManifest, selection restoreSelection, checkpoint *snapshotMultipartCheckpoint, workers int) error {
	return transferSnapshotObjects(ctx, len(m.Objects), workers, func(i int) int64 {
		return m.Objects[i].Bytes
	}, func(ctx context.Context, i int) error {
		entry := m.Objects[i]
		destinationKey := selection.destinationKey(entry.Key)
		if usesSnapshotMultipart(entry.Bytes) {
			return restoreMultipartObject(ctx, vault, target, m.ID, entry, destinationKey, i+1, checkpoint)
		}
		data, headers, err := readRestoreVaultObject(ctx, vault, m, entry)
		if err != nil {
			return fmt.Errorf("check vault object %d (%q): %w", i+1, entry.Key, err)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := writeObject(ctx, target, destinationKey, data, headers, false, true); err != nil {
			return fmt.Errorf("restore object %d (%q): %w", i+1, destinationKey, err)
		}
		return nil
	})
}

func loadRestoreManifest(ctx context.Context, vault store, id string, selection restoreSelection, bound limits, checks snapshotManifestChecks) (snapshotManifest, int64, error) {
	manifest, total, err := loadSelectedSnapshotManifest(ctx, vault, id, selection.prefix, selection.keys, bound, checks)
	if err != nil {
		if errors.Is(err, errSnapshotKeySelectionLimit) {
			err = errors.New("selected snapshot objects exceed the restore object or byte limit")
		}
		return snapshotManifest{}, 0, err
	}
	if selection.destinationPrefix != "" {
		for _, entry := range manifest.Objects {
			if !validKey(selection.destinationKey(entry.Key)) {
				return snapshotManifest{}, 0, fmt.Errorf("invalid mapped destination key for snapshot object %q", entry.Key)
			}
		}
	}
	return manifest, total, nil
}

func loadSelectedSnapshotManifest(ctx context.Context, vault store, id, prefix string, keys snapshotKeySet, bound limits, checks snapshotManifestChecks) (snapshotManifest, int64, error) {
	explicitKeys := keys != nil
	scoped := prefix != "" || explicitKeys
	manifestBounds := bound
	if scoped {
		// Authenticate and validate every entry before selecting a subset.
		manifestBounds = limits{objects: maxSnapshotObjects, bytes: math.MaxInt64}
	}
	manifest, total, err := loadSnapshotManifest(ctx, vault, id, manifestBounds, checks)
	if err != nil {
		return snapshotManifest{}, 0, err
	}
	if scoped {
		missing := maps.Clone(keys)
		selected := manifest.Objects[:0]
		total = 0
		for _, entry := range manifest.Objects {
			if !strings.HasPrefix(entry.Key, prefix) {
				continue
			}
			if explicitKeys {
				if _, requested := missing[entry.Key]; !requested {
					continue
				}
				delete(missing, entry.Key)
			}
			if len(selected) >= bound.objects || entry.Bytes > bound.bytes-total {
				if explicitKeys {
					return snapshotManifest{}, 0, errSnapshotKeySelectionLimit
				}
				return snapshotManifest{}, 0, fmt.Errorf("snapshot objects matching prefix %q exceed the restore object or byte limit", prefix)
			}
			selected = append(selected, entry)
			total += entry.Bytes
		}
		if len(missing) != 0 {
			key := slices.Sorted(maps.Keys(missing))[0]
			return snapshotManifest{}, 0, fmt.Errorf("requested snapshot key %q is missing from the manifest", key)
		}
		if len(selected) == 0 && (!explicitKeys || len(manifest.Objects) != 0) {
			return snapshotManifest{}, 0, fmt.Errorf("no snapshot objects match prefix %q", prefix)
		}
		manifest.Objects = selected
	}
	return manifest, total, nil
}

func restoreMultipartObject(ctx context.Context, vault, target store, id string, entry snapshotEntry, destinationKey string, number int, checkpoint *snapshotMultipartCheckpoint) error {
	from, err := headSnapshotRanges(ctx, vault, snapshotObjectKey(id, entry.Key), entry.Bytes, "", "")
	if err != nil {
		return fmt.Errorf("inspect vault object %d (%q): %w", number, entry.Key, err)
	}
	if snapshotMetadataDigest(from.headers) != entry.MetadataSHA256 {
		return fmt.Errorf("check vault object %d (%q): %w", number, entry.Key, errSnapshotMetadata)
	}
	if _, err := transferSnapshotMultipart(ctx, from, target, destinationKey, snapshotMultipartOptions{
		allowExisting: true, expectedSHA256: entry.SHA256, checkpoint: checkpoint,
	}); err != nil {
		return fmt.Errorf("restore object %d (%q): %w", number, destinationKey, err)
	}
	return nil
}

func readRestoreVaultObject(ctx context.Context, vault store, manifest snapshotManifest, entry snapshotEntry) ([]byte, *s3.GetObjectOutput, error) {
	data, headers, err := readObject(ctx, vault, snapshotObjectKey(manifest.ID, entry.Key), "", entry.Bytes)
	if err != nil {
		return nil, nil, err
	}
	if digest(data) != entry.SHA256 {
		return nil, nil, errors.New("SHA-256 mismatch")
	}
	if manifest.hasMetadata() && snapshotMetadataDigest(headers) != entry.MetadataSHA256 {
		return nil, nil, errors.New("metadata SHA-256 mismatch")
	}
	return data, headers, nil
}

func loadSnapshotManifest(ctx context.Context, vault store, id string, bound limits, checks snapshotManifestChecks) (snapshotManifest, int64, error) {
	var manifest snapshotManifest
	body, _, err := readObject(ctx, vault, manifestKey(id), "", -1)
	if err != nil {
		if errors.Is(err, errSnapshotResponseLength) || errors.Is(err, errSnapshotBodyLength) {
			return manifest, 0, fmt.Errorf("%w: %w", errInvalidSnapshotManifest, err)
		}
		return manifest, 0, fmt.Errorf("read vault manifest: %w", err)
	}
	checksum := digest(body)
	if checks.expectedSHA256 != "" && checks.expectedSHA256 != checksum {
		return manifest, 0, fmt.Errorf("%w: vault manifest SHA-256 does not match the %s", errInvalidSnapshotManifest, checks.expectedSHA256Source)
	}
	manifest, err = decodeSnapshotManifest(body, checks.trustedKey)
	if err != nil {
		return manifest, 0, fmt.Errorf("%w: decode vault manifest: %w", errInvalidSnapshotManifest, err)
	}
	total, err := validateManifest(manifest, id, bound)
	if err != nil {
		return manifest, 0, fmt.Errorf("%w: %w", errInvalidSnapshotManifest, err)
	}
	manifest.manifestSHA256 = checksum
	return manifest, total, nil
}

func isMissingS3Object(err error) bool {
	var apiError smithy.APIError
	return errors.As(err, &apiError) && (apiError.ErrorCode() == "NoSuchKey" || apiError.ErrorCode() == "NotFound")
}

func validateManifest(m snapshotManifest, id string, bound limits) (int64, error) {
	if (m.Version != snapshotVersionBytesOnly && !m.hasMetadata()) ||
		m.ID != id || m.Objects == nil || len(m.Objects) > bound.objects ||
		m.StartedAt.IsZero() || m.FinishedAt.Before(m.StartedAt) {
		return 0, errors.New("invalid vault manifest identity, dates, or object count")
	}
	hasSourcePrefix := m.SourcePrefix != ""
	if !validSnapshotSourcePrefix(m.SourcePrefix) ||
		m.Version < snapshotVersionWithSourceBucket && hasSourcePrefix != (m.Version == snapshotVersionWithSourcePrefix) {
		return 0, errors.New("invalid snapshot source prefix")
	}
	if m.Version >= snapshotVersionWithSourceBucket {
		if !objectchecksum.ValidPart("SHA256", m.SourceBucketSHA256) {
			return 0, errors.New("invalid snapshot source bucket identity")
		}
	} else if m.SourceBucketSHA256 != "" {
		return 0, errors.New("snapshot format does not support a source bucket identity")
	}
	if (m.Version == snapshotVersionWithAsOf) != !m.AsOf.IsZero() || m.AsOf.After(m.StartedAt) {
		return 0, errors.New("invalid snapshot cutoff")
	}
	seen := make(map[string]bool)
	var total int64
	maxObjectBytes := api.MaxObjectProxiedRequestBytes
	if m.hasMetadata() {
		maxObjectBytes = maxSnapshotObjectBytes
	}
	for i, entry := range m.Objects {
		sum, err := base64.StdEncoding.DecodeString(entry.SHA256)
		if !validKey(entry.Key) || seen[entry.Key] || len(sum) != sha256.Size || err != nil ||
			entry.Bytes < 0 || entry.Bytes > maxObjectBytes || entry.Bytes > bound.bytes-total {
			return 0, errors.New("invalid or oversized vault manifest entry")
		}
		if !strings.HasPrefix(entry.Key, m.SourcePrefix) {
			return 0, fmt.Errorf("vault manifest key %q is outside the snapshot source prefix %q", entry.Key, m.SourcePrefix)
		}
		if m.Version == snapshotVersionWithAsOf && !immutableSnapshotVersionID(entry.SourceVersionID) ||
			m.Version != snapshotVersionWithAsOf && entry.SourceVersionID != "" {
			return 0, fmt.Errorf("invalid source version ID for vault manifest entry %d", i+1)
		}
		if m.hasMetadata() {
			sum, err := base64.StdEncoding.DecodeString(entry.MetadataSHA256)
			if err != nil || len(sum) != sha256.Size || base64.StdEncoding.EncodeToString(sum) != entry.MetadataSHA256 {
				return 0, fmt.Errorf("invalid metadata SHA-256 for vault manifest entry %d", i+1)
			}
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
	return readObjectVersion(ctx, source, key, etag, "", expected)
}

func readObjectVersion(ctx context.Context, source store, key, etag, version string, expected int64) ([]byte, *s3.GetObjectOutput, error) {
	input := &s3.GetObjectInput{Bucket: aws.String(source.bucket), Key: aws.String(key)}
	if etag != "" {
		input.IfMatch = aws.String(etag)
	}
	if version != "" {
		input.VersionId = aws.String(version)
	}
	object, err := source.GetObject(ctx, input)
	if err != nil {
		return nil, nil, err
	}
	if object == nil || object.Body == nil {
		return nil, nil, errSnapshotResponseLength
	}
	defer func() { _ = object.Body.Close() }()
	limit := expected
	if expected < 0 {
		limit = maxManifestBytes
	}
	if object.ContentLength == nil || *object.ContentLength < 0 || *object.ContentLength > limit ||
		(expected >= 0 && *object.ContentLength != expected) ||
		(etag != "" && aws.ToString(object.ETag) != etag) ||
		(version != "" && (aws.ToString(object.VersionId) != version || aws.ToBool(object.DeleteMarker))) {
		return nil, nil, errSnapshotResponseLength
	}
	data, err := io.ReadAll(io.LimitReader(object.Body, limit+1))
	if err != nil {
		return nil, nil, err
	}
	if int64(len(data)) != *object.ContentLength {
		return nil, nil, errSnapshotBodyLength
	}
	return data, object, nil
}

func writeObject(ctx context.Context, target store, key string, data []byte, headers *s3.GetObjectOutput, vault, allowExisting bool) (*s3.GetObjectOutput, error) {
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
			return nil, err
		}
	}
	return verifyStoredObject(ctx, target, key, data, headers, vault)
}

func verifyStoredObject(ctx context.Context, target store, key string, data []byte, headers *s3.GetObjectOutput, vault bool) (*s3.GetObjectOutput, error) {
	got, gotHeaders, err := readObject(ctx, target, key, "", int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("verify destination: %w", err)
	}
	if !bytes.Equal(got, data) || (vault && gotHeaders.ServerSideEncryption != types.ServerSideEncryptionAes256) ||
		!sameMetadata(headers, gotHeaders) {
		return nil, errors.New("destination checksum, metadata or vault encryption verification failed")
	}
	return gotHeaders, nil
}

func snapshotMetadataDigest(object *s3.GetObjectOutput) string {
	hash := sha256.New()
	write := func(value string) {
		_, _ = fmt.Fprintf(hash, "%d:%s", len(value), value)
	}
	// The manifest version fixes this field order and the byte-length prefixes.
	write(aws.ToString(object.ContentType))
	write(aws.ToString(object.ContentDisposition))
	write(aws.ToString(object.CacheControl))
	write(aws.ToString(object.ContentEncoding))
	write(aws.ToString(object.ContentLanguage))
	for _, key := range slices.Sorted(maps.Keys(object.Metadata)) {
		write(key)
		write(object.Metadata[key])
	}
	return base64.StdEncoding.EncodeToString(hash.Sum(nil))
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
