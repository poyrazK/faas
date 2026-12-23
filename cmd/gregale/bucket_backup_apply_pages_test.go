package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/s3backup"
)

type applyPageTestStore struct {
	largeBackupStore
	reads        []string
	stallListing bool
}

func (s *applyPageTestStore) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	s.reads = append(s.reads, key)
	return s.largeBackupStore.Open(ctx, key)
}

func (s *applyPageTestStore) OpenWithETag(ctx context.Context, key string) (io.ReadCloser, string, error) {
	body, err := s.Open(ctx, key)
	return body, cleanupRetryETag(s.current[key]), err
}

func (s *applyPageTestStore) OpenVersion(ctx context.Context, key, version string) (io.ReadCloser, error) {
	s.reads = append(s.reads, key)
	return s.largeBackupStore.OpenVersion(ctx, key, version)
}

func (s *applyPageTestStore) List(ctx context.Context, prefix, _, _ string) (s3backup.ListPage, error) {
	if s.stallListing {
		<-ctx.Done()
		return s3backup.ListPage{}, ctx.Err()
	}
	var page s3backup.ListPage
	for key, raw := range s.current {
		if strings.HasPrefix(key, prefix) {
			page.Objects = append(page.Objects, s3backup.ListedObject{Key: key, ETag: cleanupRetryETag(raw), SizeBytes: int64(len(raw))})
		}
	}
	return page, nil
}

func (s *applyPageTestStore) ListVersions(ctx context.Context, prefix, _ string, _ s3backup.VersionCursor) (s3backup.VersionPage, error) {
	if s.stallListing {
		<-ctx.Done()
		return s3backup.VersionPage{}, ctx.Err()
	}
	var page s3backup.VersionPage
	for entry, raw := range s.exact {
		key, version, _ := strings.Cut(entry, "#")
		if strings.HasPrefix(key, prefix) {
			page.Objects = append(page.Objects, s3backup.ListedObjectVersion{Key: key, VersionID: version, SizeBytes: int64(len(raw))})
		}
	}
	return page, nil
}

func TestBucketBackupApplyReusesVerifiedPagesAfterInterruptedRead(t *testing.T) {
	for _, mode := range []string{"unversioned", "pinned"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			store := &applyPageTestStore{largeBackupStore: largeBackupStore{current: map[string][]byte{}, exact: map[string][]byte{}}}
			state := filepath.Join(t.TempDir(), "cleanup-state")
			open := func() *bucketBackupApplyPageCache {
				t.Helper()
				cache, err := openBucketBackupApplyPageCache(state)
				if err != nil {
					t.Fatal(err)
				}
				return cache
			}
			cache := open()
			index := bucketBackupManifestWire{bucketBackupManifest: bucketBackupManifest{ID: uuid.NewString()}, PayloadFormat: bucketBackupVersion}
			var version string
			if mode == "pinned" {
				index.PayloadFormat, version = bucketBackupPinnedVersion, "initial"
			}
			first, second := bucketBackupManifestPageKey(index.ID, 0), bucketBackupManifestPageKey(index.ID, 1)
			for _, data := range []string{"first page", "second page"} {
				index.Pages = append(index.Pages, bucketBackupManifestPage{SHA256: bucketBackupDigest([]byte(data)), Size: int64(len(data)), VersionID: version})
			}
			read := func(c *bucketBackupApplyPageCache, n int) (string, error) {
				t.Helper()
				key := bucketBackupManifestPageKey(index.ID, n)
				var out bytes.Buffer
				err := c.read(ctx, store, key, index.Pages[n], c.list(ctx, store, index)[key], &out)
				return out.String(), err
			}
			put := func(key, contents string) {
				store.current[key], store.exact[key+"#initial"] = []byte(contents), []byte(contents)
			}
			put(first, "first page")
			if got, err := read(cache, 0); err != nil || got != "first page" {
				t.Fatalf("read first page = %q (%v)", got, err)
			}
			if _, err := read(cache, 1); !errors.Is(err, s3backup.ErrMissing) {
				t.Fatalf("read interrupted page: %v", err)
			}

			put(second, "second page")
			store.reads = nil
			cache = open()
			if got, err := read(cache, 0); err != nil || got != "first page" {
				t.Fatalf("resumed first page = %q (%v)", got, err)
			}
			if got, err := read(cache, 1); err != nil || got != "second page" {
				t.Fatalf("resumed second page = %q (%v)", got, err)
			}
			if !slices.Equal(store.reads, []string{second}) {
				t.Fatalf("retry downloaded %v, want only the unfinished page", store.reads)
			}

			cacheFile := cache.path(first, index.Pages[0].SHA256, cache.list(ctx, store, index)[first])
			if err := os.WriteFile(cacheFile, []byte("other page\n"), 0600); err != nil {
				t.Fatal(err)
			}
			store.reads = nil
			if got, err := read(cache, 0); err != nil || got != "first page" || !slices.Equal(store.reads, []string{first}) {
				t.Fatalf("damaged cache did not fall back to a verified GET: %q %v %v", got, err, store.reads)
			}

			if version != "" {
				delete(store.exact, first+"#"+version)
				if _, err := read(cache, 0); !errors.Is(err, s3backup.ErrMissing) {
					t.Fatalf("cached page hid a missing pinned version: %v", err)
				}
			} else {
				put(first, "other page")
				if _, err := read(cache, 0); !errors.Is(err, errBucketBackupPayloadMismatch) {
					t.Fatalf("cached page hid a same-size replacement: %v", err)
				}
			}
		})
	}
}

func TestBucketBackupApplyFallsBackWhenPageListingStalls(t *testing.T) {
	for _, mode := range []string{"unversioned", "pinned"} {
		t.Run(mode, func(t *testing.T) {
			cache, err := openBucketBackupApplyPageCache(filepath.Join(t.TempDir(), "cleanup-state"))
			if err != nil {
				t.Fatal(err)
			}
			id := uuid.NewString()
			key := bucketBackupManifestPageKey(id, 0)
			body := []byte("verified manifest page")
			page := bucketBackupManifestPage{Size: int64(len(body)), SHA256: bucketBackupDigest(body)}
			format := bucketBackupVersion
			if mode == "pinned" {
				format, page.VersionID = bucketBackupPinnedVersion, "initial"
			}
			index := bucketBackupManifestWire{
				bucketBackupManifest: bucketBackupManifest{ID: id}, PayloadFormat: format,
				Pages: []bucketBackupManifestPage{page},
			}
			store := &applyPageTestStore{
				largeBackupStore: largeBackupStore{
					current: map[string][]byte{key: body}, exact: map[string][]byte{key + "#initial": body},
				},
				stallListing: true,
			}
			ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
			defer cancel()
			listed := cache.list(ctx, store, index)
			var raw bytes.Buffer
			if err := cache.read(ctx, store, key, page, listed[key], &raw); err != nil {
				t.Fatalf("verify page after list timed out: %v", err)
			}
			if !bytes.Equal(raw.Bytes(), body) || !slices.Equal(store.reads, []string{key}) {
				t.Fatalf("expected verified provider GET, got %q from reads %v", raw.Bytes(), store.reads)
			}
		})
	}
}

func TestBucketBackupApplyKeepsVerifiedPageWhenCacheWriteFails(t *testing.T) {
	cache, err := openBucketBackupApplyPageCache(filepath.Join(t.TempDir(), "cleanup-state"))
	if err != nil {
		t.Fatal(err)
	}
	key := bucketBackupManifestPageKey(uuid.NewString(), 0)
	body := []byte("reviewed page")
	store := &applyPageTestStore{largeBackupStore: largeBackupStore{current: map[string][]byte{key: body}}}
	page := bucketBackupManifestPage{Size: int64(len(body)), SHA256: bucketBackupDigest(body)}
	etag := cleanupRetryETag(body)
	if err := os.Mkdir(cache.path(key, page.SHA256, etag), 0700); err != nil {
		t.Fatal(err)
	}
	var raw bytes.Buffer
	if err := cache.read(t.Context(), store, key, page, etag, &raw); err != nil || !bytes.Equal(raw.Bytes(), body) {
		t.Fatalf("verified provider page was rejected due to a local cache error: %q (%v)", raw.Bytes(), err)
	}
	store.current[key] = []byte("replaced page")
	raw.Reset()
	if err := cache.read(t.Context(), store, key, page, etag, &raw); !errors.Is(err, errBucketBackupPayloadMismatch) {
		t.Fatalf("cache fallback accepted a changed provider page: %v", err)
	}
}

type archivePageTestStore struct {
	*cleanupRetryStore
	pages *applyPageTestStore
}

func (s archivePageTestStore) OpenVersion(ctx context.Context, key, version string) (io.ReadCloser, error) {
	return s.pages.OpenVersion(ctx, key, version)
}

func (s archivePageTestStore) OpenCurrentVersion(ctx context.Context, key string) (io.ReadCloser, string, error) {
	body, err := s.pages.OpenVersion(ctx, key, "initial")
	return body, "initial", err
}

func (s archivePageTestStore) PutVersion(ctx context.Context, key string, raw io.Reader, size int64) (string, error) {
	return s.pages.PutVersion(ctx, key, raw, size)
}

func (s archivePageTestStore) ListVersions(ctx context.Context, prefix, delimiter string, cursor s3backup.VersionCursor) (s3backup.VersionPage, error) {
	return s.pages.ListVersions(ctx, prefix, delimiter, cursor)
}

func TestBucketBackupArchiveReusesVerifiedManifestPages(t *testing.T) {
	for _, mode := range []string{"unversioned", "pinned"} {
		t.Run(mode, func(t *testing.T) {
			const policy = "reports"
			run := uuid.NewString()
			id := bucketBackupPolicyID(policy, run)
			store := &applyPageTestStore{largeBackupStore: largeBackupStore{
				current: map[string][]byte{}, exact: map[string][]byte{},
			}}
			cache, err := openBucketBackupApplyPageCache(filepath.Join(t.TempDir(), "cleanup-state"))
			if err != nil {
				t.Fatal(err)
			}
			payloadSHA := bucketBackupDigest([]byte("payload"))
			manifest := bucketBackupManifest{
				ID: id, PlanSHA256: payloadSHA, App: "demo", Bucket: uuid.NewString(), Prefix: "docs/",
				Version: bucketBackupVersion, Objects: make([]bucketBackupObject, bucketBackupLegacyPolicyMaxObjects+1),
			}
			if mode == "pinned" {
				manifest.Version = bucketBackupPinnedVersion
			}
			for i := range manifest.Objects {
				object := bucketBackupObject{Key: fmt.Sprintf("docs/%05d", i), SHA256: payloadSHA,
					Source: bucketSyncRemoteObject{SizeBytes: 7, ETag: `"source"`}}
				if mode == "pinned" {
					object.PayloadVersionID = "initial"
				}
				manifest.Objects[i] = object
			}
			checkpoints := remoteBucketBackupCheckpoints{target: store, base: bucketBackupPolicyKey(policy) + "runs/" + run + "/"}
			ctx := t.Context()
			receipt, err := publishBucketBackupPolicyManifest(ctx, store, manifest, checkpoints, time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			key := bucketBackupManifestKey(id)
			if _, _, err := readBucketBackupManifestAt(ctx, store, key, id, receipt.ManifestSHA256, receipt.ManifestVersionID, cache); err != nil {
				t.Fatalf("warm manifest page cache: %v", err)
			}

			store.reads = nil
			if mode == "pinned" {
				records, journal := newCleanupRetryJournal(t)
				journal.store, journal.pageCache = archivePageTestStore{cleanupRetryStore: records, pages: store}, cache
				plan := bucketBackupVersionCleanupPlan{
					Policy: policy, RunID: run, BackupID: id, ManifestKey: key,
					ManifestSHA256: receipt.ManifestSHA256, ManifestVersionID: receipt.ManifestVersionID,
				}
				retirement, err := journal.prepareArchive(ctx, plan)
				if err != nil {
					t.Fatal(err)
				}
				if recovered, err := journal.loadArchive(ctx, plan); err != nil || recovered != retirement {
					t.Fatalf("verify saved archive on retry: %+v (%v)", recovered, err)
				}
			} else {
				plan := bucketBackupCleanupPlan{Policy: policy, RunID: run, BackupID: id, ManifestSHA256: receipt.ManifestSHA256}
				for range 2 {
					if err := retainBucketBackupOwnership(ctx, store, plan, cache); err != nil {
						t.Fatal(err)
					}
				}
			}
			archive := bucketBackupRetiredManifestKey(policy, run)
			if !slices.Contains(store.reads, archive) {
				t.Fatal("cleanup did not read back the archived root")
			}
			for _, key := range store.reads {
				if strings.Contains(key, "/manifest-pages/") {
					t.Fatalf("archive verification reread provider page %s after a successful cached preflight", key)
				}
			}
		})
	}
}
