package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"time"

	"github.com/google/uuid"
)

func restoreBucketBackup(ctx context.Context, target bucketBackupReader, id, digest, version, directory string, timeout time.Duration) (int, error) {
	manifestCtx, cancel := context.WithTimeout(ctx, timeout)
	manifest, err := readBucketBackupManifest(manifestCtx, target, id, digest, version)
	cancel()
	if err != nil {
		return 0, err
	}
	directory, err = filepath.Abs(directory)
	if err != nil {
		return 0, err
	}
	root, err := openBucketSyncPullRoot(directory, true)
	if err != nil {
		return 0, err
	}
	defer closeBucketResource(root)
	stats, err := restoreBucketBackupInto(ctx, target, manifest, root, timeout)
	if err != nil {
		return 0, err
	}
	return stats.Objects, nil
}

type bucketBackupRestoreStats struct {
	Objects int   `json:"objects_restored"`
	Bytes   int64 `json:"bytes_restored"`
}

func restoreBucketBackupInto(ctx context.Context, target bucketBackupReader, manifest bucketBackupManifest,
	root *os.Root, timeout time.Duration,
) (bucketBackupRestoreStats, error) {
	var stats bucketBackupRestoreStats
	for _, object := range manifest.Objects {
		if err := ctx.Err(); err != nil {
			return stats, err
		}
		relative := bucketSyncPullPath(manifest.Prefix, object.Key)
		objectCtx, cancel := context.WithTimeout(ctx, timeout)
		err := restoreBucketBackupObject(objectCtx, target, root, manifest.ID, relative, object)
		cancel()
		if err != nil {
			return stats, fmt.Errorf("restore %q: %w", object.Key, err)
		}
		stats.Objects++
		stats.Bytes += object.Source.SizeBytes
	}
	return stats, nil
}

func readBucketBackupManifest(ctx context.Context, target bucketBackupReader, id, digest, version string, cache ...*bucketBackupApplyPageCache) (bucketBackupManifest, error) {
	manifest, _, err := readBucketBackupManifestAt(ctx, target, bucketBackupManifestKey(id), id, digest, version, cache...)
	if err == nil && manifest.Version == bucketBackupPinnedVersion && version == "" {
		return bucketBackupManifest{}, errors.New("version-pinned backup requires the manifest version ID from its receipt")
	}
	return manifest, err
}

func readBucketBackupManifestAt(ctx context.Context, target bucketBackupReader, key, id, digest, version string, caches ...*bucketBackupApplyPageCache) (bucketBackupManifest, []byte, error) {
	wire, data, err := readBucketBackupManifestRoot(ctx, target, key, id, digest, version)
	if err != nil {
		return bucketBackupManifest{}, nil, err
	}
	var cache *bucketBackupApplyPageCache
	if len(caches) > 0 {
		cache = caches[0]
	}
	manifest, err := wire.expand(ctx, target, cache)
	return manifest, data, err
}

// Retention can authenticate an archived index before deciding whether it
// needs the ownership records on its pages.
func readBucketBackupManifestRoot(ctx context.Context, target bucketBackupReader,
	key, id, digest, version string,
) (bucketBackupManifestWire, []byte, error) {
	var wire bucketBackupManifestWire
	body, err := openBucketBackupObject(ctx, target, key, version)
	if err != nil {
		return wire, nil, fmt.Errorf("open verified backup manifest: %w", err)
	}
	defer closeBucketResource(body)
	data, err := io.ReadAll(io.LimitReader(body, bucketBackupManifestMax+1))
	if err != nil {
		return wire, nil, err
	}
	if len(data) > bucketBackupManifestMax || bucketBackupDigest(data) != digest {
		return wire, nil, errors.New("backup manifest does not match the expected SHA-256")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&wire); err != nil {
		return wire, nil, err
	}
	if err := decoder.Decode(new(any)); err != io.EOF || wire.ID != id {
		return wire, nil, errors.New("backup manifest does not match the selected backup")
	}
	return wire, data, nil
}

func restoreBucketBackupObject(ctx context.Context, target bucketBackupReader, root *os.Root,
	id, relative string, object bucketBackupObject,
) error {
	want := bucketSyncLocalFile{Path: relative, SizeBytes: object.Source.SizeBytes, SHA256: object.SHA256}
	if err := verifyBucketSyncRestoredFile(ctx, root, want); !errors.Is(err, fs.ErrNotExist) {
		if errors.Is(err, errBucketSyncSourceChanged) {
			return errors.New("existing file differs from the backup")
		}
		return err
	}
	parent, err := openBucketSyncPullDirectory(root, path.Dir(relative), true)
	if err != nil {
		return err
	}
	defer closeBucketResource(parent)
	stage := ".gregale-backup-" + uuid.NewString()
	file, err := parent.OpenFile(stage, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close(); _ = parent.Remove(stage) }()
	if err := copyBucketBackupPayload(ctx, target, id, object, file); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	stat, err := file.Stat()
	if err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	current, err := openBucketSyncPullDirectory(root, path.Dir(relative), false)
	if err != nil {
		return err
	}
	defer closeBucketResource(current)
	before, beforeErr := parent.Stat(".")
	after, afterErr := current.Stat(".")
	staged, stageErr := parent.Lstat(stage)
	if beforeErr != nil || afterErr != nil || !os.SameFile(before, after) ||
		stageErr != nil || !os.SameFile(stat, staged) || staged.Size() != want.SizeBytes ||
		!stat.ModTime().Equal(staged.ModTime()) {
		return errBucketSyncPullDestination
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := parent.Link(stage, path.Base(relative)); err != nil {
		return fmt.Errorf("publish verified backup file without overwriting: %w", err)
	}
	return syncBucketSyncPullDirectory(parent)
}
