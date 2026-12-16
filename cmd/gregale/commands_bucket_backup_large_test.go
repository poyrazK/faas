package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/s3backup"
)

type largeBackupStore struct {
	bucketBackupPolicyStore
	bucketBackupVersionWriter
	bucketBackupRetentionReader
	current map[string][]byte
	exact   map[string][]byte
}

func (s largeBackupStore) Open(_ context.Context, key string) (io.ReadCloser, error) {
	raw, exists := s.current[key]
	if !exists {
		return nil, s3backup.ErrMissing
	}
	return io.NopCloser(bytes.NewReader(raw)), nil
}

func (s largeBackupStore) OpenWithETag(ctx context.Context, key string) (io.ReadCloser, string, error) {
	body, err := s.Open(ctx, key)
	return body, `"test"`, err
}

func (s largeBackupStore) OpenVersion(_ context.Context, key, version string) (io.ReadCloser, error) {
	raw, exists := s.exact[key+"#"+version]
	if !exists {
		return nil, s3backup.ErrMissing
	}
	return io.NopCloser(bytes.NewReader(raw)), nil
}

func (s largeBackupStore) Put(ctx context.Context, key string, content io.Reader, size int64) error {
	_, err := s.PutVersion(ctx, key, content, size)
	return err
}

func (s largeBackupStore) PutVersion(_ context.Context, key string, content io.Reader, size int64) (string, error) {
	if _, exists := s.current[key]; exists {
		return "", errors.New("conditional write rejected")
	}
	raw, err := io.ReadAll(content)
	if err != nil || int64(len(raw)) != size {
		return "", errors.New("test write was incomplete")
	}
	s.current[key], s.exact[key+"#initial"] = raw, raw
	return "initial", nil
}

type largeBackupLister func(cursor string) (api.BucketObjectPage, error)

func (f largeBackupLister) ListBucketObjects(_ context.Context, _, _, _, cursor string, _ int) (api.BucketObjectPage, error) {
	return f(cursor)
}

func TestLargeScheduledBackupResumesInventoryAndSealsIt(t *testing.T) {
	const name = "large-backup"
	ctx := t.Context()
	store := largeBackupStore{current: map[string][]byte{}, exact: map[string][]byte{}}
	policy := bucketBackupPolicy{Version: 1, App: "demo", Bucket: uuid.NewString(), Prefix: "docs/"}
	key := bucketBackupPolicyKey(name) + "runs/" + uuid.NewString() + "/snapshot.json"
	interrupted := errors.New("interrupted listing")
	hasFirstPage := false
	source := func(cursor string) (api.BucketObjectPage, error) {
		start := 0
		if cursor != "" {
			var err error
			start, err = strconv.Atoi(cursor)
			if err != nil {
				t.Fatalf("unexpected cursor %q", cursor)
			}
		}
		end := min(start+api.MaxObjectS3ListItems, bucketBackupPolicyMaxObjects)
		page := api.BucketObjectPage{Items: make([]api.BucketObject, 0, end-start)}
		for i := start; i < end; i++ {
			page.Items = append(page.Items, api.BucketObject{Key: fmt.Sprintf("docs/%05d", i), ETag: `"source"`, SizeBytes: 4})
		}
		if end < bucketBackupPolicyMaxObjects {
			page.NextCursor = strconv.Itoa(end)
		}
		return page, nil
	}
	_, err := loadBucketBackupSnapshot(ctx, largeBackupLister(func(cursor string) (api.BucketObjectPage, error) {
		if cursor != "" {
			return api.BucketObjectPage{}, interrupted
		}
		hasFirstPage = true
		return source(cursor)
	}), store, key, name, policy, false, false)
	if !hasFirstPage || !errors.Is(err, interrupted) {
		t.Fatalf("did not interrupt after the first inventory page: %v", err)
	}
	snapshot, err := loadBucketBackupSnapshot(ctx, largeBackupLister(func(cursor string) (api.BucketObjectPage, error) {
		if cursor == "" {
			t.Fatal("retry listed a saved inventory page again")
		}
		return source(cursor)
	}), store, key, name, policy, false, false)
	if err != nil || len(snapshot.Objects) != 10000 || snapshot.Objects[9999].Key != "docs/09999" {
		t.Fatalf("resumed inventory has %d objects: %v", len(snapshot.Objects), err)
	}
	offline := largeBackupLister(func(string) (api.BucketObjectPage, error) {
		t.Fatal("sealed inventory contacted the source")
		return api.BucketObjectPage{}, nil
	})
	replay, err := loadBucketBackupSnapshot(ctx, offline, store, key, name, policy, false, false)
	if err != nil || !replay.CapturedAt.Equal(snapshot.CapturedAt) || len(replay.Objects) != len(snapshot.Objects) {
		t.Fatalf("sealed inventory changed after replay: %v", err)
	}
	delete(store.current, strings.TrimSuffix(key, "snapshot.json")+"inventory/page-0003.json")
	if _, err := loadBucketBackupSnapshot(ctx, offline, store, key, name, policy, false, false); err == nil {
		t.Fatal("sealed inventory accepted a missing page")
	}
}

func TestLargeScheduledBackupVerifiesPinnedPagesAndSharedPayloads(t *testing.T) {
	const name = "large-backup"
	ctx := t.Context()
	store := largeBackupStore{current: map[string][]byte{}, exact: map[string][]byte{}}
	policy := bucketBackupPolicy{Version: 1, App: "demo", Bucket: uuid.NewString(), Prefix: "docs/"}
	base := bucketBackupPolicyKey(name)
	oldRun, newRun := uuid.NewString(), uuid.NewString()
	oldID := bucketBackupPolicyID(name, oldRun)
	data := []byte("test payload")
	digest := bucketBackupDigest(data)
	manifest := bucketBackupManifest{
		Version: bucketBackupPinnedVersion, ID: oldID, PlanSHA256: digest,
		App: policy.App, Bucket: policy.Bucket, Prefix: policy.Prefix,
		Objects: make([]bucketBackupObject, bucketBackupPolicyMaxObjects),
	}
	for i := range manifest.Objects {
		object := bucketBackupObject{
			Key: fmt.Sprintf("docs/%05d", i), SHA256: digest, PayloadVersionID: "initial",
			Source: bucketSyncRemoteObject{SizeBytes: int64(len(data)), ETag: `"source"`},
		}
		manifest.Objects[i] = object
		key := bucketBackupPayloadKey(oldID, object)
		store.current[key], store.exact[key+"#initial"] = data, data
	}
	publish := func(run string) bucketBackupVerifiedRun {
		t.Helper()
		key := base + "runs/" + run + "/"
		receipt, err := publishBucketBackupPolicyManifest(ctx, store, manifest,
			remoteBucketBackupCheckpoints{target: store, base: key + "objects/"}, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().Add(-time.Second).UTC()
		result := bucketBackupVerifiedRun{
			bucketBackupReceipt: receipt, RunID: run, CapturedAt: now, VerifiedAt: now,
			Transfer: transferStatsForBucketBackup(manifest),
		}
		if _, err := saveBucketBackupRecord(ctx, store, key+"verified.json", result, bucketBackupPolicyRecordMax); err != nil {
			t.Fatal(err)
		}
		return result
	}
	old := publish(oldRun)
	manifest.ID, manifest.Incremental = bucketBackupPolicyID(name, newRun), true
	for i := range manifest.Objects {
		manifest.Objects[i].PayloadBackupID = oldID
	}
	latest := publish(newRun)
	if err := publishBucketBackupLatest(ctx, store, name, latest); err != nil {
		t.Fatal(err)
	}

	lastPage := bucketBackupManifestPageKey(latest.ID, (latest.ObjectCount-1)/bucketBackupManifestPageObjects)
	store.current[lastPage] = []byte("different current version")
	verified := verifyBucketBackup(ctx, store, name)
	if verified.Status != "passed" || verified.ObjectsVerified != 10000 || latest.Transfer.ReusedObjects != 10000 {
		t.Fatalf("pinned incremental backup did not verify: %+v", verified)
	}
	oldEvidence, err := observeBucketBackupRun(ctx, store, policy, name, old.RunID, true)
	if err != nil {
		t.Fatal(err)
	}
	newEvidence, err := observeBucketBackupRun(ctx, store, policy, name, latest.RunID, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(oldEvidence.manifest.Objects) != 10000 || len(newEvidence.manifest.Objects) != 10000 {
		t.Fatal("retention did not load all manifest pages")
	}
	report := bucketBackupRetentionReport{Complete: true}
	evidence := bucketBackupVersionEvidence{owned: map[bucketBackupPayloadVersion]bucketBackupPayloadProof{}, required: map[bucketBackupPayloadVersion]bucketBackupPayloadProof{}}
	for _, object := range oldEvidence.manifest.Objects {
		evidence.owned[object.version()] = object.proof()
	}
	evidence.protect(newEvidence.manifest, &report)
	if !report.Complete || len(evidence.required) != 10000 {
		t.Fatal("retention could not prove ownership of the retained shared payloads")
	}
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	restorable, err := readBucketBackupManifest(ctx, store, latest.ID, latest.ManifestSHA256, latest.ManifestVersionID)
	if err != nil {
		t.Fatal(err)
	}
	last := restorable.Objects[9999]
	if err := restoreBucketBackupObject(ctx, store, root, latest.ID, "09999", last); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "09999"))
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("last-page payload did not restore: %v", err)
	}
	delete(store.exact, lastPage+"#initial")
	_, err = readBucketBackupManifest(ctx, store, latest.ID, latest.ManifestSHA256, latest.ManifestVersionID)
	if err == nil || errors.Is(err, s3backup.ErrMissing) {
		t.Fatalf("missing manifest page was mistaken for a valid or retired backup: %v", err)
	}
}
