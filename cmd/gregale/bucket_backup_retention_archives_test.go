package main

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/s3backup"
)

type archivedBackupTestStore struct {
	largeBackupStore
	runPrefixes []string
	payloads    map[string][]s3backup.ListedObject
}

func (store archivedBackupTestStore) List(_ context.Context, prefix, delimiter, cursor string) (s3backup.ListPage, error) {
	if delimiter == "/" {
		var start int
		if cursor != "" {
			start, _ = strconv.Atoi(cursor)
		}
		end := min(start+1000, len(store.runPrefixes))
		page := s3backup.ListPage{Prefixes: store.runPrefixes[start:end]}
		if end < len(store.runPrefixes) {
			page.NextCursor = strconv.Itoa(end)
		}
		return page, nil
	}
	if !strings.HasSuffix(prefix, "/objects/") {
		return s3backup.ListPage{}, fmt.Errorf("unexpected list prefix %q", prefix)
	}
	return s3backup.ListPage{Objects: store.payloads[prefix]}, nil
}

func (store archivedBackupTestStore) Head(_ context.Context, key string) (s3backup.ObjectIdentity, error) {
	raw, found := store.current[key]
	if !found {
		return s3backup.ObjectIdentity{}, s3backup.ErrMissing
	}
	return s3backup.ObjectIdentity{ETag: cleanupRetryETag(raw), SizeBytes: int64(len(raw))}, nil
}

func TestBucketBackupRetentionDoesNotExhaustBudgetOnRetiredHistory(t *testing.T) {
	const name = "history"
	policy := bucketBackupPolicy{Version: bucketBackupVersion, APIBase: "https://api.example.com", App: "demo", Bucket: uuid.NewString(), Prefix: "docs/"}
	now := time.Now().UTC()
	store := archivedBackupTestStore{largeBackupStore: largeBackupStore{current: map[string][]byte{}}}
	save := func(key string, value any) []byte {
		t.Helper()
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		store.current[key] = raw
		return raw
	}
	policyKey := bucketBackupPolicyKey(name)
	save(policyKey+"policy.json", policy)
	pages := make([]bucketBackupManifestPage, bucketBackupPolicyMaxObjects/bucketBackupManifestPageObjects)
	for i := range pages {
		pages[i] = bucketBackupManifestPage{SHA256: bucketBackupDigest([]byte("page")), Size: 100}
	}
	for i := range bucketBackupRetentionMaxRuns + 1 {
		id := uuid.NewString()
		backupID := bucketBackupPolicyID(name, id)
		runPrefix := policyKey + "runs/" + id + "/"
		store.runPrefixes = append(store.runPrefixes, runPrefix)
		wire := bucketBackupManifestWire{bucketBackupManifest: bucketBackupManifest{
			Version: bucketBackupVersion, ID: backupID, App: policy.App, Bucket: policy.Bucket, Prefix: policy.Prefix,
			PlanSHA256: bucketBackupDigest([]byte("snapshot")), Objects: []bucketBackupObject{},
		}}
		// Enough 10,000-object manifests to exceed the former object budget.
		// An empty run can prove retirement from its archived index alone.
		if i <= bucketBackupRetentionMaxObjects/bucketBackupPolicyMaxObjects {
			wire.Version, wire.Objects = bucketBackupPagedManifestVersion, nil
			wire.PayloadFormat, wire.ObjectCount, wire.Pages = bucketBackupVersion, bucketBackupPolicyMaxObjects, pages
		}
		raw := save(bucketBackupRetiredManifestKey(name, id), wire)
		receipt := bucketBackupVerifiedRun{
			bucketBackupReceipt: bucketBackupReceipt{
				ID: backupID, ManifestKey: bucketBackupManifestKey(backupID), ManifestSHA256: bucketBackupDigest(raw), ObjectCount: wire.ObjectCount,
			},
			RunID: id, CapturedAt: now.Add(-time.Hour), VerifiedAt: now,
		}
		save(runPrefix+"verified.json", receipt)
	}
	// Add a live receipt so the test exercises a normal policy head.
	runID := uuid.NewString()
	id := bucketBackupPolicyID(name, runID)
	manifestKey := bucketBackupManifestKey(id)
	raw := save(manifestKey, bucketBackupManifest{
		Version: bucketBackupVersion, ID: id, App: policy.App, Bucket: policy.Bucket, Prefix: policy.Prefix,
		PlanSHA256: bucketBackupDigest([]byte("live snapshot")), Objects: []bucketBackupObject{},
	})
	latest := bucketBackupVerifiedRun{
		bucketBackupReceipt: bucketBackupReceipt{ID: id, ManifestKey: manifestKey, ManifestSHA256: bucketBackupDigest(raw)},
		RunID:               runID, CapturedAt: now, VerifiedAt: now,
	}
	runPrefix := policyKey + "runs/" + runID + "/"
	store.runPrefixes = append(store.runPrefixes, runPrefix)
	save(runPrefix+"verified.json", latest)
	save(policyKey+"latest.json", latest)
	slices.Sort(store.runPrefixes)

	report, err := previewBucketBackupRetention(t.Context(), store, name, 1, 0, now, bucketBackupRetentionScanOptions{})
	if err != nil || !report.Complete || len(report.Runs) != len(store.runPrefixes) {
		t.Fatalf("retired history prevented retention: runs %d/%d, issues %v, error %v", len(report.Runs), len(store.runPrefixes), report.Issues, err)
	}
	states := make(map[string]int)
	for _, run := range report.Runs {
		states[run.State]++
	}
	if !maps.Equal(states, map[string]int{"retired": bucketBackupRetentionMaxRuns + 1, "retained": 1}) {
		t.Fatalf("unexpected retention states: %v", states)
	}
}

func TestBucketBackupRetentionPlansAbovePreviewRunLimit(t *testing.T) {
	const name = "large-policy"
	now := time.Now().UTC()
	policy := bucketBackupPolicy{
		Version: bucketBackupVersion, APIBase: "https://api.example.com",
		App: "demo", Bucket: uuid.NewString(), Prefix: "docs/",
	}
	store := archivedBackupTestStore{
		largeBackupStore: largeBackupStore{current: map[string][]byte{}},
		payloads:         make(map[string][]s3backup.ListedObject),
	}
	save := func(key string, value any) []byte {
		t.Helper()
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		store.current[key] = raw
		return raw
	}
	policyKey := bucketBackupPolicyKey(name)
	save(policyKey+"policy.json", policy)

	const oldestRunID = "00000000-0000-4000-8000-000000000001"
	oldestID := bucketBackupPolicyID(name, oldestRunID)
	exclusive := bucketBackupObject{
		Key: "docs/exclusive", Source: bucketSyncRemoteObject{ETag: `"exclusive"`, SizeBytes: 1},
		SHA256: bucketBackupDigest([]byte("x")),
	}
	shared := bucketBackupObject{
		Key: "docs/shared", Source: bucketSyncRemoteObject{ETag: `"shared"`, SizeBytes: 1},
		SHA256: bucketBackupDigest([]byte("y")),
	}
	for i, object := range []bucketBackupObject{exclusive, shared} {
		key := bucketBackupPayloadKey(oldestID, object)
		prefix := bucketBackupNamespace + oldestID + "/objects/"
		store.current[key] = []byte{"xy"[i]}
		store.payloads[prefix] = append(store.payloads[prefix], s3backup.ListedObject{Key: key, SizeBytes: 1})
	}

	for i := range bucketBackupRetentionMaxRuns + 1 {
		runID := fmt.Sprintf("00000000-0000-4000-8000-%012d", i+1)
		id := bucketBackupPolicyID(name, runID)
		manifest := bucketBackupManifest{
			Version: bucketBackupVersion, ID: id, App: policy.App, Bucket: policy.Bucket, Prefix: policy.Prefix,
			PlanSHA256: bucketBackupDigest([]byte(runID)), Objects: []bucketBackupObject{},
		}
		if i == 0 {
			manifest.Objects = []bucketBackupObject{exclusive, shared}
		} else if i == bucketBackupRetentionMaxRuns {
			// The reference is deliberately in the run beyond the old cap.
			borrowed := shared
			borrowed.PayloadBackupID = oldestID
			manifest.Version, manifest.Incremental = bucketBackupIncrementalVersion, true
			manifest.Objects = []bucketBackupObject{borrowed}
		}
		key := bucketBackupManifestKey(id)
		raw := save(key, manifest)
		receipt := bucketBackupVerifiedRun{
			bucketBackupReceipt: bucketBackupReceipt{
				ID: id, ManifestKey: key, ManifestSHA256: bucketBackupDigest(raw), ObjectCount: len(manifest.Objects),
			},
			RunID: runID, CapturedAt: now.Add(time.Duration(i-bucketBackupRetentionMaxRuns) * time.Second),
			VerifiedAt: now, Transfer: transferStatsForBucketBackup(manifest),
		}
		runPrefix := policyKey + "runs/" + runID + "/"
		store.runPrefixes = append(store.runPrefixes, runPrefix)
		save(runPrefix+"verified.json", receipt)
		if i == bucketBackupRetentionMaxRuns {
			save(policyKey+"latest.json", receipt)
		}
	}

	report, err := previewBucketBackupRetention(t.Context(), store, name, 1, 0, now, bucketBackupRetentionScanOptions{})
	if err != nil || report.Complete || len(report.Runs) != bucketBackupRetentionMaxRuns {
		t.Fatalf("whole-policy preview should preserve its run budget: %v %v", report.Issues, err)
	}
	plan, err := planBucketBackupCleanup(t.Context(), store, bucketBackupDestination{}, name, oldestID, 1, 0, bucketBackupRetentionScanOptions{})
	if err != nil || len(plan.Payloads) != 1 || plan.Payloads[0].Key != bucketBackupPayloadKey(oldestID, exclusive) {
		t.Fatalf("expected only the unshared payload in the cleanup plan: %+v (%v)", plan, err)
	}
}
