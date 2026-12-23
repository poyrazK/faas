package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/s3backup"
)

const (
	bucketBackupInventoryVersion  = 1
	bucketBackupInventoryMaxPages = 1024
	bucketBackupInventoryPageMax  = 8 << 20
)

type bucketBackupInventoryPage struct {
	Cursor     string             `json:"cursor"`
	NextCursor string             `json:"next_cursor"`
	Previous   string             `json:"previous_sha256"`
	Items      []api.BucketObject `json:"items"`
}

func validBucketBackupSnapshotHeader(snapshot bucketBackupSnapshot, policy bucketBackupPolicy) bool {
	if snapshot.Policy.sourceIdentity() != policy.sourceIdentity() || snapshot.CapturedAt.IsZero() ||
		!snapshot.Incremental && snapshot.Base != (bucketBackupBase{}) {
		return false
	}
	switch snapshot.InventoryVersion {
	case 0:
		return snapshot.Objects != nil && len(snapshot.Objects) <= bucketBackupLegacyPolicyMaxObjects
	case bucketBackupInventoryVersion:
		return snapshot.Objects == nil
	default:
		return false
	}
}

func loadBucketBackupSnapshot(ctx context.Context, source bucketSyncLister, target bucketBackupPolicyStore,
	key, name string, policy bucketBackupPolicy, incremental, versioned bool,
) (bucketBackupSnapshot, error) {
	snapshot, _, err := readBucketBackupRecord[bucketBackupSnapshot](ctx, target, key, bucketBackupManifestMax)
	if errors.Is(err, s3backup.ErrMissing) {
		snapshot = bucketBackupSnapshot{
			InventoryVersion: bucketBackupInventoryVersion, Policy: policy.sourceIdentity(),
			CapturedAt: time.Now().UTC(), Incremental: incremental, Versioned: versioned,
		}
		if incremental {
			snapshot.Base = verifiedBucketBackupBase(ctx, target, name, snapshot.CapturedAt)
		}
		snapshot, err = saveBucketBackupRecord(ctx, target, key, snapshot, bucketBackupPolicyRecordMax)
	}
	if err != nil {
		return snapshot, err
	}
	if snapshot.Abandoned {
		return snapshot, errors.New("backup run has been abandoned; start a new run")
	}
	if !validBucketBackupSnapshotHeader(snapshot, policy) {
		return snapshot, errors.New("invalid saved backup snapshot")
	}
	if snapshot.Incremental != incremental || snapshot.Versioned != versioned {
		return snapshot, errors.New("backup run was started with a different incremental or versioning mode")
	}
	if snapshot.InventoryVersion == 0 {
		return snapshot, nil
	}
	base, _ := strings.CutSuffix(key, "snapshot.json")
	return completeBucketBackupInventory(ctx, source, target, base+"inventory/", snapshot)
}

// Each immutable page records the cursor needed by a replacement worker and
// binds it to the preceding page. A sealed inventory can only be replayed.
func completeBucketBackupInventory(ctx context.Context, source bucketSyncLister, target bucketBackupPolicyStore,
	base string, snapshot bucketBackupSnapshot,
) (bucketBackupSnapshot, error) {
	sealKey := base + "complete.json"
	seal, _, err := readBucketBackupRecord[string](ctx, target, sealKey, bucketBackupPolicyRecordMax)
	sealed := err == nil
	if err != nil && !errors.Is(err, s3backup.ErrMissing) {
		return snapshot, err
	}
	if sealed && !validBucketFileHash(seal) {
		return snapshot, errors.New("invalid backup inventory seal")
	}
	snapshot.Objects = []bucketBackupObject{}
	seenKeys := make(map[string]bool)
	seenCursors := map[string]bool{"": true}
	var cursor, previous string
	for number := range bucketBackupInventoryMaxPages {
		key := fmt.Sprintf("%spage-%04d.json", base, number)
		page, _, err := readBucketBackupRecord[bucketBackupInventoryPage](ctx, target, key, bucketBackupInventoryPageMax)
		missing := errors.Is(err, s3backup.ErrMissing)
		if missing && !sealed {
			got, listErr := source.ListBucketObjects(ctx, snapshot.Policy.App, snapshot.Policy.Bucket,
				snapshot.Policy.Prefix, cursor, api.MaxObjectS3ListItems)
			if listErr != nil {
				return snapshot, fmt.Errorf("list backup source page %d: %w", number+1, listErr)
			}
			page = bucketBackupInventoryPage{
				Cursor: cursor, NextCursor: got.NextCursor, Previous: previous,
				Items: got.Items,
			}
			if page.Items == nil {
				page.Items = []api.BucketObject{}
			}
		} else if err != nil {
			return snapshot, fmt.Errorf("read backup inventory page %d: %w", number+1, err)
		}
		if page.Cursor != cursor || page.Previous != previous || page.Items == nil ||
			len(page.Items) > api.MaxObjectS3ListItems || len(page.NextCursor) > api.MaxObjectS3ListCursorBytes ||
			page.NextCursor != "" && (seenCursors[page.NextCursor] || len(page.Items) == 0) {
			return snapshot, fmt.Errorf("invalid backup inventory page %d", number+1)
		}
		if len(snapshot.Objects)+len(page.Items) > bucketBackupPolicyMaxObjects {
			return snapshot, fmt.Errorf("backup prefix contains more than %d objects", bucketBackupPolicyMaxObjects)
		}
		for _, item := range page.Items {
			remote := bucketSyncRemoteObject{SizeBytes: item.SizeBytes, ETag: item.ETag}
			if seenKeys[item.Key] || bucketSyncPullPath(snapshot.Policy.Prefix, item.Key) == "" ||
				item.SizeBytes < 0 || !validBucketSyncPullObject(&remote) {
				return snapshot, fmt.Errorf("invalid or repeated object %q in backup inventory", item.Key)
			}
			seenKeys[item.Key] = true
			snapshot.Objects = append(snapshot.Objects, bucketBackupObject{
				Key: item.Key, Source: remote, SHA256: strings.Repeat("0", 64),
			})
		}
		raw, err := json.Marshal(page)
		if err != nil {
			return snapshot, err
		}
		if missing {
			saved, err := saveBucketBackupRecord(ctx, target, key, page, bucketBackupInventoryPageMax)
			if err != nil {
				return snapshot, err
			}
			savedRaw, err := json.Marshal(saved)
			if err != nil || !bytes.Equal(raw, savedRaw) {
				return snapshot, errors.New("backup inventory page changed during publication")
			}
		}
		if page.NextCursor == "" {
			return snapshot, sealBucketBackupInventory(ctx, target, sealKey, seal, snapshot)
		}
		cursor, previous = page.NextCursor, bucketBackupDigest(raw)
		seenCursors[cursor] = true
	}
	return snapshot, errors.New("backup inventory exceeded its page limit")
}

func sealBucketBackupInventory(ctx context.Context, target bucketBackupPolicyStore,
	key, seal string, snapshot bucketBackupSnapshot,
) error {
	raw, err := json.Marshal(snapshot)
	if err != nil || len(raw) > bucketBackupManifestMax {
		return errors.New("backup inventory exceeds its size limit")
	}
	digest := bucketBackupDigest(raw)
	if seal == "" {
		seal, err = saveBucketBackupRecord(ctx, target, key, digest, bucketBackupPolicyRecordMax)
		if err != nil {
			return err
		}
	}
	if seal != digest {
		return errors.New("backup inventory differs from its sealed digest")
	}
	return nil
}
