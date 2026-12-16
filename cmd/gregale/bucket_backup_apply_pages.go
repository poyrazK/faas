package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/s3backup"
)

// Apply caches page bytes, then authenticates them against a freshly read
// manifest root. The cache contains no run observations or deletion evidence.
type bucketBackupApplyPageCache struct {
	directory string
	warnWrite sync.Once
}

func openBucketBackupApplyPageCache(state string) (*bucketBackupApplyPageCache, error) {
	if state == "" {
		return nil, nil
	}
	dir, err := filepath.Abs(state)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	if err := checkBucketSyncCheckpointDirectory(dir); err != nil {
		return nil, err
	}
	dir = filepath.Join(dir, "apply-pages")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	if err := checkBucketSyncCheckpointDirectory(dir); err != nil {
		return nil, err
	}
	return &bucketBackupApplyPageCache{directory: dir}, nil
}

const bucketBackupApplyPageListTimeout = 2 * time.Second

// One list request usually confirms the identity of every page. Fetch any
// unlisted page directly, including when listing is unavailable or truncated.
func (c *bucketBackupApplyPageCache) list(ctx context.Context, target bucketBackupReader, index bucketBackupManifestWire) map[string]string {
	if c == nil {
		return nil
	}
	prefix := bucketBackupNamespace + index.ID + "/manifest-pages/"
	expected := make(map[string]bucketBackupManifestPage, len(index.Pages))
	for n, page := range index.Pages {
		expected[bucketBackupManifestPageKey(index.ID, n)] = page
	}
	found := make(map[string]string, len(index.Pages))
	// Leave time for verified GETs if a provider stalls while listing pages.
	budget := bucketBackupApplyPageListTimeout
	if deadline, ok := ctx.Deadline(); ok {
		budget = min(budget, time.Until(deadline)/4)
	}
	listCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	if index.PayloadFormat == bucketBackupPinnedVersion {
		reader, ok := target.(bucketBackupVersionInventoryReader)
		if !ok {
			return nil
		}
		list, err := reader.ListVersions(listCtx, prefix, "", s3backup.VersionCursor{})
		if err != nil {
			return nil
		}
		for _, object := range list.Objects {
			want, ok := expected[object.Key]
			if ok && !object.DeleteMarker && object.SizeBytes == want.Size && object.VersionID == want.VersionID {
				found[object.Key] = object.VersionID
			}
		}
		return found
	}
	reader, ok := target.(bucketBackupRetentionReader)
	if !ok {
		return nil
	}
	list, err := reader.List(listCtx, prefix, "", "")
	if err != nil {
		return nil
	}
	for _, object := range list.Objects {
		want, ok := expected[object.Key]
		if ok && object.SizeBytes == want.Size && s3backup.ValidExactETag(object.ETag) {
			found[object.Key] = object.ETag
		}
	}
	return found
}

func (c *bucketBackupApplyPageCache) read(ctx context.Context, target bucketBackupReader, key string,
	page bucketBackupManifestPage, listedIdentity string, raw *bytes.Buffer,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if c == nil {
		return copyVerifiedBucketBackupBytesAt(ctx, target, key, page.VersionID, page.Size, page.SHA256, raw)
	}
	if listedIdentity != "" {
		if data := readBucketBackupCachedPage(c.path(key, page.SHA256, listedIdentity), page); data != nil {
			_, _ = raw.Write(data)
			return ctx.Err()
		}
	}
	identity := page.VersionID
	if identity != "" {
		if err := copyVerifiedBucketBackupBytesAt(ctx, target, key, page.VersionID, page.Size, page.SHA256, raw); err != nil {
			return err
		}
	} else {
		reader, ok := target.(bucketBackupRecordReader)
		if !ok {
			return copyVerifiedBucketBackupBytesAt(ctx, target, key, "", page.Size, page.SHA256, raw)
		}
		body, etag, err := reader.OpenWithETag(ctx, key)
		if err != nil {
			return err
		}
		defer closeBucketResource(body)
		if err := copyVerifiedBucketBackupPayload(ctx, body, page.Size, page.SHA256, raw); err != nil {
			return err
		}
		if !s3backup.ValidExactETag(etag) {
			return nil
		}
		identity = etag
	}
	if err := persistBucketCheckpoint(c.path(key, page.SHA256, identity), "backup cleanup page", raw.Bytes()); err != nil && !jsonOutput {
		c.warnWrite.Do(func() {
			PrintWarn(osStderr, "Could not save a verified manifest page in the retry cache (%s)", redactErrorText(err.Error()))
		})
	}
	return ctx.Err()
}

func (c *bucketBackupApplyPageCache) path(key, digest, identity string) string {
	name := bucketBackupDigest([]byte(key + "\x00" + digest + "\x00" + identity))
	return filepath.Join(c.directory, name)
}

func readBucketBackupCachedPage(path string, page bucketBackupManifestPage) []byte {
	file, err := openCustomerFile(path)
	if err != nil {
		return nil
	}
	defer closeBucketResource(file)
	info, err := file.Stat()
	if err != nil || info.Size() != page.Size+1 || runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(file, page.Size+2))
	if err != nil || int64(len(data)) != page.Size+1 || data[len(data)-1] != '\n' {
		return nil
	}
	data = data[:len(data)-1]
	if bucketBackupDigest(data) != page.SHA256 {
		return nil
	}
	return data
}
