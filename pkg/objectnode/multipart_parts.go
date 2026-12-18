package objectnode

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectchecksum"
	"github.com/onebox-faas/faas/pkg/objectrecovery"
	bolt "go.etcd.io/bbolt"
)

// The existing sealed part metadata carries copy provenance without
// changing the on-disk format read by older followers and backup tools.
const multipartCopySourceRecord = "X-Gregale-Part-Copy-Source"

type MultipartPart struct {
	Number int32  `json:"number"`
	Object Object `json:"object"`
	Seal   string `json:"seal"`
}

func sealPart(p MultipartPart) MultipartPart {
	p.Seal = ""
	body, _ := json.Marshal(p)
	sum := sha256.Sum256(body)
	p.Seal = hex.EncodeToString(sum[:])
	return p
}

func validPartCopySource(source *objectrecovery.MultipartPartCopySource, size int64) bool {
	return source == nil || objectrecovery.ValidPartAttempt(source.ObjectID) && validKey(source.Key) &&
		source.Size == size && size > 0 && source.First >= 0 && source.First <= api.MaxObjectUploadBytes-size &&
		(source.Bucket == "" && source.BucketGeneration == "" || ValidBucket(source.Bucket) && objectrecovery.ValidPartAttempt(source.BucketGeneration))
}

func validPartCopyPlacement(options PutOptions, destination string) bool {
	source, bound := options.MultipartCopySource, options.ObjectCopySource
	if bound == nil {
		return source == nil || source.Bucket == ""
	}
	return source != nil && source.Bucket != "" && source.Bucket != destination &&
		bound.DestinationBucket == destination && source.Bucket == bound.Bucket && source.BucketGeneration == bound.BucketGeneration &&
		source.ObjectID == bound.ObjectID && source.Key == bound.Key && objectrecovery.ValidPartAttempt(options.MultipartPartAttempt)
}

func partCopySource(o Object) (*objectrecovery.MultipartPartCopySource, error) {
	values := o.Headers.Values(multipartCopySourceRecord)
	if len(values) == 0 {
		return nil, nil
	}
	var source objectrecovery.MultipartPartCopySource
	if len(values) != 1 || json.Unmarshal([]byte(values[0]), &source) != nil || !validPartCopySource(&source, o.Size) {
		return nil, ErrCorrupt
	}
	return &source, nil
}

func (s *Store) partPath(id string, number int32) string {
	return filepath.Join(s.multipartPath(id), "parts", strconv.FormatInt(int64(number), 10))
}

func (s *Store) readPart(id string, number int32) (MultipartPart, error) {
	var part MultipartPart
	if number < 1 || number > api.MaxMultipartParts {
		return part, ErrInvalidPart
	}
	err := readJSON(filepath.Join(s.partPath(id, number), "current.json"), &part)
	if errors.Is(err, os.ErrNotExist) {
		return part, ErrInvalidPart
	}
	o := part.Object
	sha, decodeErr := hex.DecodeString(o.SHA256)
	if err != nil || part.Seal != sealPart(part).Seal || part.Number != number || o.Version != 1 || !validReceiptID(o.ID) || !validKey(o.Key) || o.Size < 0 || o.Size > api.MaxObjectSinglePutBytes || o.Modified.IsZero() || len(o.ETag) != 34 || decodeErr != nil || len(sha) != 32 || o.MultipartParts != 0 || len(o.CompletedParts) != 0 || o.ChecksumAlgorithm != "" && !objectchecksum.ValidPart(o.ChecksumAlgorithm, o.Checksum) {
		return part, ErrCorrupt
	}
	_, err = partCopySource(o)
	return part, err
}

func (s *Store) multipartParts(id string) ([]MultipartPart, error) {
	parts := make([]MultipartPart, 0)
	err := visitDirectory(filepath.Join(s.multipartPath(id), "parts"), func(e os.DirEntry) error {
		number, err := strconv.ParseInt(e.Name(), 10, 32)
		if err != nil || strconv.FormatInt(number, 10) != e.Name() || number < 1 || number > api.MaxMultipartParts {
			return ErrCorrupt
		}
		part, err := s.readPart(id, int32(number))
		if errors.Is(err, ErrInvalidPart) {
			return nil
		}
		if err != nil {
			return err
		}
		parts = append(parts, part)
		return nil
	})
	sort.Slice(parts, func(i, j int) bool { return parts[i].Number < parts[j].Number })
	return parts, err
}

func (s *Store) UploadPart(ctx context.Context, bucket, key, id string, number int32, body io.Reader, size int64, options PutOptions) (MultipartPart, error) {
	return s.uploadPart(ctx, bucket, key, id, number, body, size, options, nil)
}

// UploadPartWithReplicaCommit returns the part and the journal position of its
// publication in replica mode. Local-mode uploads return a zero commit.
func (s *Store) UploadPartWithReplicaCommit(ctx context.Context, bucket, key, id string, number int32, body io.Reader, size int64, options PutOptions) (MultipartPart, ReplicaCommit, error) {
	var commit ReplicaCommit
	part, err := s.uploadPart(ctx, bucket, key, id, number, body, size, options, &commit)
	return part, commit, err
}

func (s *Store) uploadPart(ctx context.Context, bucket, key, id string, number int32, body io.Reader, size int64, options PutOptions, commit *ReplicaCommit) (MultipartPart, error) {
	s.life.RLock()
	defer s.life.RUnlock()
	if s.closed {
		return MultipartPart{}, ErrClosed
	}
	if number < 1 || number > api.MaxMultipartParts || size < 0 || size > api.MaxObjectSinglePutBytes || options.Receipt != "" || len(options.Headers) != 0 || options.IfMatch != "" || options.IfNoneMatch != "" {
		return MultipartPart{}, ErrInvalid
	}
	if !validPartCopySource(options.MultipartCopySource, size) || !validPartCopyPlacement(options, bucket) || options.MultipartPartAttempt != "" && !objectrecovery.ValidPartAttempt(options.MultipartPartAttempt) {
		return MultipartPart{}, ErrInvalid
	}
	s.mu.RLock()
	u, err := s.upload(bucket, key, id)
	if err == nil && options.ObjectCopySource != nil {
		err = s.checkCopyBucketsLocked(bucketRecord{Name: bucket, Generation: u.Generation}, *options.ObjectCopySource)
	}
	if err == nil && u.PartWritesClosed && time.Now().Before(u.ExpiresAt) {
		err = s.closedMultipartPartLocked(u, number, options.MultipartPartAttempt, commit)
	}
	s.mu.RUnlock()
	if err != nil {
		return MultipartPart{}, err
	}
	if u.Status != multipartActive || !time.Now().Before(u.ExpiresAt) {
		return MultipartPart{}, ErrNoUpload
	}
	if _, cancelled := u.CancelledPartAttempts[options.MultipartPartAttempt]; cancelled {
		return MultipartPart{}, ErrReceiptReuse
	}
	if !u.Checksum.Empty() && (options.ChecksumAlgorithm != u.Checksum.Algorithm || options.Checksum == "" && options.MultipartCopySource == nil) {
		return MultipartPart{}, ErrInvalid
	}
	admitted, err := s.beginAdmission("part", size, "")
	if err != nil {
		return MultipartPart{}, err
	}
	defer s.releaseAdmission(admitted)
	stageID := uuid.NewString()
	stage := filepath.Join(s.root, "staging", stageID)
	defer func() { _ = os.Remove(stage) }()
	o, err := stageObject(ctx, stage, key, stageID, body, size, options)
	if err != nil {
		return MultipartPart{}, err
	}
	o.Modified = time.Now().UTC()
	if options.MultipartPartAttempt != "" {
		o.Headers = http.Header{objectrecovery.MultipartPartAttemptHeader: {options.MultipartPartAttempt}}
	}
	if options.MultipartCopySource != nil {
		source, _ := json.Marshal(options.MultipartCopySource)
		if o.Headers == nil {
			o.Headers = make(http.Header)
		}
		o.Headers.Set(multipartCopySourceRecord, string(source))
	}
	part := sealPart(MultipartPart{Number: number, Object: o})
	prepared, err := s.prepareReplay(ctx, stage, o)
	if err != nil {
		return MultipartPart{}, err
	}
	defer prepared.close()
	s.mu.Lock()
	defer s.mu.Unlock()
	defer s.bindPreparedReplay(prepared)()
	if err = s.finishPending(false); err != nil {
		return MultipartPart{}, err
	}
	current, err := s.upload(bucket, key, id)
	if err != nil {
		return MultipartPart{}, err
	}
	if current.Status != multipartActive || !time.Now().Before(current.ExpiresAt) || current.Generation != u.Generation {
		return MultipartPart{}, ErrNoUpload
	}
	if options.ObjectCopySource != nil {
		if err := s.checkCopyBucketsLocked(bucketRecord{Name: bucket, Generation: current.Generation}, *options.ObjectCopySource); err != nil {
			return MultipartPart{}, err
		}
	}
	if current.PartWritesClosed {
		return MultipartPart{}, s.closedMultipartPartLocked(current, number, options.MultipartPartAttempt, commit)
	}
	if _, cancelled := current.CancelledPartAttempts[options.MultipartPartAttempt]; cancelled {
		return MultipartPart{}, ErrReceiptReuse
	}
	previous, err := s.partForUpload(current, number, size)
	if err != nil {
		return MultipartPart{}, err
	}
	if options.MultipartPartAttempt != "" && previous.Object.Headers.Get(objectrecovery.MultipartPartAttemptHeader) == options.MultipartPartAttempt {
		if previous.Object.SHA256 != o.SHA256 || previous.Object.Size != o.Size || previous.Object.ChecksumAlgorithm != o.ChecksumAlgorithm || previous.Object.Checksum != o.Checksum || previous.Object.Headers.Get(multipartCopySourceRecord) != o.Headers.Get(multipartCopySourceRecord) {
			return MultipartPart{}, ErrReceiptReuse
		}
		if err = s.requireCatalogIndex(); err != nil {
			return MultipartPart{}, err
		}
		s.captureReplicaSnapshotLocked(commit)
		return previous, nil
	}
	if err = ctx.Err(); err != nil {
		return MultipartPart{}, err
	}
	// An initiation whose final fsync failed can be discovered by its stable ID.
	// Make that session record durable before acknowledging any of its parts.
	if err = syncDirectory(s.multipartPath(id)); err != nil {
		return MultipartPart{}, err
	}
	dir := s.partPath(id, number)
	if err = os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return MultipartPart{}, err
	}
	if err = syncDirectory(filepath.Dir(dir)); err != nil {
		return MultipartPart{}, err
	}
	if err = s.moveStagedBlob(stage, filepath.Join(dir, o.ID+".data")); err != nil {
		return MultipartPart{}, err
	}
	if err = syncDirectory(dir); err != nil {
		return MultipartPart{}, err
	}
	var before int64
	if commit != nil && s.replication != nil {
		before = s.replication.AppliedSequence
	}
	if _, err = s.writeRecord(filepath.Join(dir, "current.json"), part); err != nil {
		return MultipartPart{}, err
	}
	if previous.Number == number {
		_ = os.Remove(filepath.Join(dir, previous.Object.ID+".data"))
	}
	if commit != nil {
		*commit = s.replicaCommitSinceLocked(before)
	}
	return part, nil
}

// partForUpload checks capacity and returns the replaced part under the catalog
// write lock. An unavailable projection falls back to the authoritative files.
func (s *Store) partForUpload(u MultipartUpload, number int32, size int64) (MultipartPart, error) {
	previous, otherBytes, err := s.indexedPartReplacement(u, number)
	if err == nil {
		if otherBytes > u.MaxBytes-size {
			return MultipartPart{}, ErrCapacity
		}
		return previous, nil
	}
	if !errors.Is(err, ErrCatalogIndex) {
		return MultipartPart{}, err
	}

	parts, err := s.multipartParts(u.ID)
	if err != nil {
		return MultipartPart{}, err
	}
	remaining := u.MaxBytes - size
	for _, part := range parts {
		if part.Number == number {
			previous = part
			continue
		}
		if part.Object.Size > remaining {
			return MultipartPart{}, ErrCapacity
		}
		remaining -= part.Object.Size
	}
	if remaining < 0 {
		return MultipartPart{}, ErrCapacity
	}
	return previous, nil
}

func (s *Store) indexedPartReplacement(u MultipartUpload, number int32) (MultipartPart, int64, error) {
	if err := s.requireCatalogIndex(); err != nil {
		return MultipartPart{}, 0, err
	}
	if s.auditTrackedEpoch != s.inventoryEpoch {
		s.failCatalogIndex()
		return MultipartPart{}, 0, ErrCatalogIndex
	}
	var indexed usageUpload
	var old usageObject
	var replaced bool
	err := s.catalogIndex.db.View(func(tx *bolt.Tx) error {
		var exists bool
		var err error
		indexed, exists, err = readUsageUpload(tx, u.ID)
		scope := catalogScope(nameHash(u.Bucket), u.Generation)
		if err != nil || !exists || indexed.Scope != scope || indexed.Bytes > u.MaxBytes {
			return ErrCatalogIndex
		}
		// Match the sealed usage total to the authenticated catalog audit row.
		key := "u/" + u.ID
		var audit auditNode
		exists, err = s.readAuditRow(tx, auditSource, key, &audit)
		if err != nil || !exists || audit.Key != key || audit.Scope != scope || audit.Meta != scrubSeal(u) ||
			!audit.Active || audit.Parts.Count != indexed.Parts || audit.PartBytes != indexed.Bytes {
			return ErrCatalogIndex
		}
		partKey := []byte(u.ID + ":" + fmtSequence(int64(number)))
		old, replaced, err = readUsageObject(tx.Bucket([]byte(usagePartsBucket)), partKey)
		if err != nil || replaced && (indexed.Parts == 0 || old.Size > indexed.Bytes) {
			return ErrCatalogIndex
		}
		return nil
	})
	if err != nil {
		s.failCatalogIndex()
		return MultipartPart{}, 0, ErrCatalogIndex
	}
	previous, err := s.readPart(u.ID, number)
	if err != nil && !errors.Is(err, ErrInvalidPart) {
		return MultipartPart{}, 0, err
	}
	if replaced != (err == nil) || replaced && (previous.Object.ID != old.ID || previous.Object.Size != old.Size || previous.Object.Key != u.Key) {
		s.failCatalogIndex()
		return MultipartPart{}, 0, ErrCatalogIndex
	}
	return previous, indexed.Bytes - old.Size, nil
}

type MultipartPartPage struct {
	Parts     []MultipartPart
	Truncated bool
	Checksum  objectchecksum.Policy
}

func (s *Store) ListParts(bucket, key, id string, marker int32, limit int) ([]MultipartPart, bool, error) {
	page, err := s.listParts(bucket, key, id, marker, limit, nil)
	return page.Parts, page.Truncated, err
}

// ListPartsWithReplicaSnapshot returns the parts and session checksum policy
// from one catalog read, together with its applied journal position.
func (s *Store) ListPartsWithReplicaSnapshot(bucket, key, id string, marker int32, limit int) (MultipartPartPage, ReplicaCommit, error) {
	var snapshot ReplicaCommit
	page, err := s.listParts(bucket, key, id, marker, limit, &snapshot)
	return page, snapshot, err
}

func (s *Store) listParts(bucket, key, id string, marker int32, limit int, snapshot *ReplicaCommit) (MultipartPartPage, error) {
	s.life.RLock()
	defer s.life.RUnlock()
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return MultipartPartPage{}, ErrClosed
	}
	invalidPage := marker < 0 || marker > api.MaxMultipartParts || limit < 0 || limit > api.MaxObjectS3ListItems
	// Direct callers validate the page first. The S3 gateway has historically
	// checked that the upload exists before validating the page bounds.
	if snapshot == nil && invalidPage {
		return MultipartPartPage{}, ErrInvalid
	}
	u, err := s.upload(bucket, key, id)
	if err != nil {
		return MultipartPartPage{}, err
	}
	if invalidPage {
		return MultipartPartPage{}, ErrInvalid
	}
	if u.Status != multipartActive && u.Status != multipartCompleting || !time.Now().Before(u.ExpiresAt) {
		return MultipartPartPage{}, ErrNoUpload
	}
	if limit == 0 {
		s.captureReplicaSnapshotLocked(snapshot)
		return MultipartPartPage{Parts: []MultipartPart{}, Checksum: u.Checksum}, nil
	}
	var parts []MultipartPart
	if s.replication != nil && s.replication.Role == "follower" {
		// In-process follower reads have no catalog projection.
		parts, err = s.multipartParts(u.ID)
		first := sort.Search(len(parts), func(i int) bool { return parts[i].Number > marker })
		parts = parts[first:]
	} else {
		parts, err = s.indexedPartPage(u, marker, limit)
	}
	if err != nil {
		return MultipartPartPage{}, err
	}
	truncated := len(parts) > limit
	if truncated {
		parts = parts[:limit]
	}
	s.captureReplicaSnapshotLocked(snapshot)
	return MultipartPartPage{Parts: parts, Truncated: truncated, Checksum: u.Checksum}, nil
}

func (s *Store) indexedPartPage(u MultipartUpload, marker int32, limit int) ([]MultipartPart, error) {
	if err := s.requireCatalogIndex(); err != nil {
		return nil, err
	}
	var parts []MultipartPart
	err := s.catalogIndex.db.View(func(tx *bolt.Tx) error {
		indexed, exists, err := readUsageUpload(tx, u.ID)
		if err != nil || !exists || indexed.Scope != catalogScope(nameHash(u.Bucket), u.Generation) {
			return ErrCatalogIndex
		}
		index := tx.Bucket([]byte(usagePartsBucket))
		cursor := index.Cursor()
		prefix := []byte(u.ID + ":")
		// Check key coverage without opening part files. A missing row would
		// otherwise look like a gap in the part numbers or the end of the page.
		var count int64
		for k, _ := cursor.Seek(prefix); bytes.HasPrefix(k, prefix); k, _ = cursor.Next() {
			if _, err := usagePartNumber(k[len(prefix):]); err != nil || count >= indexed.Parts {
				return ErrCatalogIndex
			}
			count++
		}
		if count != indexed.Parts {
			return ErrCatalogIndex
		}

		parts = make([]MultipartPart, 0, min(limit+1, int(count)))
		start := []byte(u.ID + ":" + fmtSequence(int64(marker)+1))
		for k, _ := cursor.Seek(start); bytes.HasPrefix(k, prefix) && len(parts) <= limit; k, _ = cursor.Next() {
			number, err := usagePartNumber(k[len(prefix):])
			if err != nil {
				return err
			}
			row, exists, err := readUsageObject(index, k)
			if err != nil || !exists {
				return ErrCatalogIndex
			}
			s.catalogListExamined.Add(1)
			part, err := s.readPart(u.ID, number)
			if errors.Is(err, ErrInvalidPart) {
				return ErrCatalogIndex
			}
			if err != nil {
				return err
			}
			if part.Object.ID != row.ID || part.Object.Size != row.Size || part.Object.Key != u.Key {
				return ErrCatalogIndex
			}
			parts = append(parts, part)
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrCatalogIndex) && s.catalogIndex.failed.CompareAndSwap(false, true) {
			s.catalogReadFailures.Add(1)
		}
		return nil, err
	}
	return parts, nil
}

type MultipartListRequest struct {
	Prefix, KeyMarker, UploadMarker string
	Limit                           int
}

func (s *Store) ListMultipart(ctx context.Context, bucket string, r MultipartListRequest) ([]MultipartUpload, bool, error) {
	return s.listMultipart(ctx, bucket, r, nil)
}

// ListMultipartWithReplicaSnapshot returns a page of uploads and the applied
// journal position of the catalog used to build it.
func (s *Store) ListMultipartWithReplicaSnapshot(ctx context.Context, bucket string, r MultipartListRequest) ([]MultipartUpload, bool, ReplicaCommit, error) {
	var snapshot ReplicaCommit
	items, truncated, err := s.listMultipart(ctx, bucket, r, &snapshot)
	return items, truncated, snapshot, err
}

func (s *Store) listMultipart(ctx context.Context, bucket string, r MultipartListRequest, snapshot *ReplicaCommit) ([]MultipartUpload, bool, error) {
	s.life.RLock()
	defer s.life.RUnlock()
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return nil, false, ErrClosed
	}
	if r.Limit < 0 || r.Limit > api.MaxObjectS3ListItems || len(r.Prefix) > api.MaxObjectS3ListTextBytes || len(r.KeyMarker) > api.MaxObjectS3ListTextBytes || r.UploadMarker != "" && (!validReceiptID(r.UploadMarker) || r.KeyMarker == "") {
		return nil, false, ErrInvalid
	}
	b, err := s.bucket(bucket)
	if err != nil {
		return nil, false, err
	}
	if r.Limit == 0 {
		s.captureReplicaSnapshotLocked(snapshot)
		return []MultipartUpload{}, false, nil
	}
	var items []MultipartUpload
	if s.replication != nil && s.replication.Role == "follower" {
		// Followers have no catalog projection and serve no S3 traffic.
		items, err = s.scanMultipartUploads(ctx, b, r)
	} else {
		items, err = s.indexedMultipartUploads(ctx, b, r)
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].Key < items[j].Key || items[i].Key == items[j].Key && items[i].ID < items[j].ID
	})
	truncated := len(items) > r.Limit
	if truncated {
		items = items[:r.Limit]
	}
	if err == nil {
		s.captureReplicaSnapshotLocked(snapshot)
	}
	return items, truncated, err
}

func (s *Store) indexedMultipartUploads(ctx context.Context, b bucketRecord, r MultipartListRequest) ([]MultipartUpload, error) {
	if err := s.requireCatalogIndex(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	scope := catalogScope(nameHash(b.Name), b.Generation)
	now := time.Now()
	var items []MultipartUpload
	err := s.catalogIndex.db.View(func(tx *bolt.Tx) error {
		usage, err := readUsage(tx, scope)
		if err != nil {
			return err
		}
		count, err := catalogCount(tx, scope)
		if err != nil || count > api.MaxActiveMultipartUploadsPerBucket || count != uint64(usage.MultipartUploads) {
			return ErrCatalogIndex
		}
		members := tx.Bucket([]byte(usageMembersBucket)).Bucket([]byte(scope))
		if members == nil {
			return ErrCatalogIndex
		}
		items = make([]MultipartUpload, 0, int(count))
		var examined uint64
		if err = members.ForEach(func(k, v []byte) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			id := string(k)
			if examined >= count || id != string(v) || !validReceiptID(id) {
				return ErrCatalogIndex
			}
			examined++
			s.catalogListExamined.Add(1)
			u, err := s.readMultipart(id)
			if errors.Is(err, ErrNoUpload) {
				return ErrCatalogIndex
			}
			if err != nil {
				return err
			}
			if !multipartUploadInBucket(u, b) {
				return ErrCatalogIndex
			}
			items = appendMatchingMultipartUpload(items, u, r, now)
			return nil
		}); err != nil {
			return err
		}
		if examined != count {
			return ErrCatalogIndex
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrCatalogIndex) && s.catalogIndex.failed.CompareAndSwap(false, true) {
			s.catalogReadFailures.Add(1)
		}
		return nil, err
	}
	return items, nil
}

func (s *Store) scanMultipartUploads(ctx context.Context, b bucketRecord, r MultipartListRequest) ([]MultipartUpload, error) {
	items := make([]MultipartUpload, 0)
	now := time.Now()
	err := visitDirectory(filepath.Join(s.root, "multipart"), func(e os.DirEntry) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		u, err := s.readMultipart(e.Name())
		if errors.Is(err, ErrNoUpload) {
			return nil
		}
		if err != nil {
			return err
		}
		if multipartUploadInBucket(u, b) {
			items = appendMatchingMultipartUpload(items, u, r, now)
		}
		return nil
	})
	return items, err
}

func multipartUploadInBucket(u MultipartUpload, b bucketRecord) bool {
	return u.Bucket == b.Name && u.Generation == b.Generation && (u.Status == multipartActive || u.Status == multipartCompleting)
}

func appendMatchingMultipartUpload(items []MultipartUpload, u MultipartUpload, r MultipartListRequest, now time.Time) []MultipartUpload {
	if !now.Before(u.ExpiresAt) || !strings.HasPrefix(u.Key, r.Prefix) || u.Key < r.KeyMarker ||
		u.Key == r.KeyMarker && (r.UploadMarker == "" || u.ID <= r.UploadMarker) {
		return items
	}
	// Listings retain only the bounded summaries, never completion manifests.
	u.Headers, u.Completion = nil, nil
	return append(items, u)
}
