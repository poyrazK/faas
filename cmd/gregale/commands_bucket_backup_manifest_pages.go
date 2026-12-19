package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/s3backup"
)

const (
	bucketBackupPagedManifestVersion = 4
	bucketBackupManifestPageObjects  = 250
	bucketBackupManifestPageMax      = 8 << 20
)

type bucketBackupManifestPage struct {
	SHA256    string `json:"sha256"`
	Size      int64  `json:"size_bytes"`
	VersionID string `json:"version_id,omitempty"`
}

type bucketBackupManifestWire struct {
	bucketBackupManifest
	PayloadFormat int                        `json:"payload_format,omitempty"`
	ObjectCount   int                        `json:"object_count,omitempty"`
	Pages         []bucketBackupManifestPage `json:"pages,omitempty"`
}

func bucketBackupManifestPageKey(id string, index int) string {
	return fmt.Sprintf("%s%s/manifest-pages/%04d.json", bucketBackupNamespace, id, index)
}

func publishBucketBackupPolicyManifest(ctx context.Context, target bucketBackupStore, manifest bucketBackupManifest,
	checkpoints bucketBackupCheckpoints, timeout time.Duration,
) (bucketBackupReceipt, error) {
	if len(manifest.Objects) <= bucketBackupLegacyPolicyMaxObjects {
		return publishBucketBackupManifest(ctx, target, manifest, checkpoints, timeout)
	}
	if len(manifest.Objects) > bucketBackupPolicyMaxObjects {
		return bucketBackupReceipt{}, errors.New("backup inventory exceeds its object limit")
	}
	if err := validateBucketBackupManifest(manifest); err != nil {
		return bucketBackupReceipt{}, err
	}
	index := bucketBackupManifestWire{
		bucketBackupManifest: manifest, PayloadFormat: manifest.Version, ObjectCount: len(manifest.Objects),
	}
	index.Version, index.Objects = bucketBackupPagedManifestVersion, nil
	pinned := manifest.Version == bucketBackupPinnedVersion
	var totalBytes int
	for objects := range slices.Chunk(manifest.Objects, bucketBackupManifestPageObjects) {
		page, err := json.Marshal(objects)
		if err != nil || len(page) > bucketBackupManifestPageMax || len(page) > bucketBackupManifestMax-totalBytes {
			return bucketBackupReceipt{}, errors.New("backup manifest pages exceed their size limit")
		}
		totalBytes += len(page)
		n := len(index.Pages)
		key, name := bucketBackupManifestPageKey(manifest.ID, n), fmt.Sprintf("manifest-page-%04d", n)
		version, err := publishBucketBackupManifestRecord(ctx, target, checkpoints, name, key, page, pinned, timeout)
		if err != nil {
			return bucketBackupReceipt{}, fmt.Errorf("publish backup manifest page %d: %w", n+1, err)
		}
		index.Pages = append(index.Pages, bucketBackupManifestPage{SHA256: bucketBackupDigest(page), Size: int64(len(page)), VersionID: version})
	}
	root, err := json.Marshal(index)
	if err != nil || len(root) > bucketBackupManifestMax {
		return bucketBackupReceipt{}, errors.New("backup manifest index exceeds its size limit")
	}
	return publishBucketBackupManifestRoot(ctx, target, manifest, root, checkpoints, timeout)
}

func (index bucketBackupManifestWire) validateRoot() error {
	if index.Version != bucketBackupPagedManifestVersion {
		if index.PayloadFormat != 0 || index.ObjectCount != 0 || index.Pages != nil {
			return errors.New("legacy backup manifest contains a page index")
		}
		if (index.Version == bucketBackupIncrementalVersion || index.Incremental) && len(index.Objects) > bucketBackupLegacyPolicyMaxObjects {
			return errors.New("legacy incremental backup manifest exceeds its object limit")
		}
		return validateBucketBackupManifest(index.bucketBackupManifest)
	}
	if index.Objects != nil || index.ObjectCount <= bucketBackupLegacyPolicyMaxObjects || index.ObjectCount > bucketBackupPolicyMaxObjects ||
		len(index.Pages) != (index.ObjectCount+bucketBackupManifestPageObjects-1)/bucketBackupManifestPageObjects ||
		(index.PayloadFormat != bucketBackupVersion && index.PayloadFormat != bucketBackupIncrementalVersion && index.PayloadFormat != bucketBackupPinnedVersion) ||
		!validBucketUploadID(index.ID) {
		return errors.New("invalid backup manifest page index")
	}
	pinned := index.PayloadFormat == bucketBackupPinnedVersion
	var totalBytes int64
	for _, page := range index.Pages {
		if page.Size <= 0 || page.Size > bucketBackupManifestPageMax || page.Size > bucketBackupManifestMax-totalBytes ||
			!validBucketFileHash(page.SHA256) || pinned && !s3backup.ValidVersionID(page.VersionID) || !pinned && page.VersionID != "" {
			return errors.New("invalid backup manifest page reference")
		}
		totalBytes += page.Size
	}
	return nil
}

func (index bucketBackupManifestWire) expand(ctx context.Context, target bucketBackupReader, cache *bucketBackupApplyPageCache) (bucketBackupManifest, error) {
	manifest := index.bucketBackupManifest
	if err := index.validateRoot(); err != nil {
		return manifest, err
	}
	if index.Version != bucketBackupPagedManifestVersion {
		return manifest, nil
	}
	manifest.Version = index.PayloadFormat
	manifest.Objects = make([]bucketBackupObject, 0, index.ObjectCount)
	present := cache.list(ctx, target, index)
	for n, page := range index.Pages {
		var raw bytes.Buffer
		key := bucketBackupManifestPageKey(index.ID, n)
		err := cache.read(ctx, target, key, page, present[key], &raw)
		if errors.Is(err, s3backup.ErrMissing) {
			// A missing page is corruption, not evidence that the root was retired.
			return manifest, fmt.Errorf("backup manifest page %d is missing", n+1)
		}
		if err != nil {
			return manifest, fmt.Errorf("read backup manifest page %d: %w", n+1, err)
		}
		var objects []bucketBackupObject
		decoder := json.NewDecoder(&raw)
		decoder.DisallowUnknownFields()
		want := min(bucketBackupManifestPageObjects, index.ObjectCount-len(manifest.Objects))
		if err := decoder.Decode(&objects); err != nil || decoder.Decode(new(any)) != io.EOF || len(objects) != want {
			return manifest, fmt.Errorf("invalid backup manifest page %d", n+1)
		}
		manifest.Objects = append(manifest.Objects, objects...)
	}
	return manifest, validateBucketBackupManifest(manifest)
}
