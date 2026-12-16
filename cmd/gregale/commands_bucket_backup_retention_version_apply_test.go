package main_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
)

type retentionVersionDelete struct {
	key, id string
}

type retentionVersionApplyFixture struct {
	data     *retentionTestObjects
	versions map[string][]retentionTestVersion

	mu              sync.Mutex
	backupDeletes   map[retentionVersionDelete]int
	reads           map[string]int
	interrupt       retentionVersionDelete
	failListForKey  string
	failArchivePut  string
	failJournalPut  string
	failJournalRead string
	blocked         retentionVersionDelete
}

func TestBucketBackupVersionedApplyResumesAfterManifestDeletion(t *testing.T) {
	data, old, middle, latest := seedBucketBackupRetention(t)
	versions := make(map[string][]retentionTestVersion)
	const policy = retentionVersionTestPolicy
	var policyData map[string]any
	if err := json.Unmarshal(data.entries[policy+"policy.json"], &policyData); err != nil {
		t.Fatal(err)
	}
	policyData["cleanup_guard"] = true
	data.entries[policy+"policy.json"] = marshalRetentionVersionTest(t, policyData)
	bumpGuard := func() {
		putRetentionTestVersion(data, versions, policy+"guard.json", uuid.NewString(),
			marshalRetentionVersionTest(t, map[string]string{"revision": uuid.NewString()}), false)
	}
	bumpGuard()
	pinRetentionTestManifest(t, data, versions, &old, "old-manifest+/=")
	pinRetentionTestManifest(t, data, versions, &latest, "latest-manifest")
	data.entries[policy+"latest.json"] = marshalRetentionVersionTest(t, latest)
	for _, name := range []string{"docs/pending-a", "docs/pending-b"} {
		key := retentionTestPayloadKey(middle.ID, name)
		putRetentionTestVersion(data, versions, key, "null", data.entries[key], false)
	}

	shared := retentionTestPayloadKey(old.ID, "docs/shared")
	expired := retentionTestPayloadKey(old.ID, "docs/old-only")
	expiredID := versions[expired][0].ID
	putRetentionTestVersion(data, versions, expired, "keep-expired-marker", nil, true)
	putRetentionTestVersion(data, versions, shared, "keep-shared-sibling", []byte("over"), false)
	putRetentionTestVersion(data, versions, old.ManifestKey, "keep-manifest-sibling", []byte("unreviewed"), false)

	cold := latest
	cold.RunID = uuid.NewString()
	cold.ID = uuid.NewSHA1(uuid.NameSpaceURL, []byte(policy+"runs/"+cold.RunID)).String()
	cold.ManifestKey = "gregale-backups/" + cold.ID + "/manifest.json"
	cold.ObjectCount, cold.Transfer = 0, nil
	var empty retentionTestPinnedManifest
	if err := json.Unmarshal(data.entries[latest.ManifestKey], &empty); err != nil {
		t.Fatal(err)
	}
	empty.ID, empty.Incremental, empty.Objects = cold.ID, false, []map[string]any{}
	data.entries[cold.ManifestKey] = marshalRetentionVersionTest(t, empty)
	pinRetentionTestManifest(t, data, versions, &cold, "cold-original-manifest")
	coldRun := policy + "runs/" + cold.RunID + "/"
	coldReceiptKey := coldRun + "verified.json"
	putRetentionTestVersion(data, versions, coldRun+"retired-manifest.json", "cold-archived-manifest", data.entries[cold.ManifestKey], false)
	data.entries[coldRun+"version-retirement.json"] = marshalRetentionVersionTest(t, map[string]string{
		"manifest_version_id": cold.ManifestVersionID, "archive_version_id": "cold-archived-manifest",
	})
	delete(versions, cold.ManifestKey)
	delete(data.entries, cold.ManifestKey)
	fixture := &retentionVersionApplyFixture{
		data: data, versions: versions,
		backupDeletes: make(map[retentionVersionDelete]int), reads: make(map[string]int),
	}
	target := fixture.serve(t)
	options := []string{"--endpoint", target.URL, "--region", "test", "--destination", "backups", "--json"}
	path := filepath.Join(t.TempDir(), "reviewed.json")
	args := append([]string{"bucket", "backup", "retention-plan", "reports", "--versioned", "--keep-last", "1",
		"--backup-id", old.ID, "--out", path}, options...)
	if code, _, stderr := runCLI(t, args...); code != 0 {
		t.Fatalf("could not create versioned plan: %d %s", code, stderr)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(raw)
	apply := []string{"bucket", "backup", "retention-apply", path, "--confirm", "--plan-sha256", hex.EncodeToString(digest[:]), "--state", filepath.Join(t.TempDir(), "apply-state"), "--json"}

	// A new frozen base invalidates the plan under the cleanup guard.
	frozen := policy + "runs/" + uuid.NewString() + "/snapshot.json"
	policyData["cleanup_guard"] = false
	data.entries[frozen] = marshalRetentionVersionTest(t, map[string]any{
		"policy": policyData, "captured_at": latest.CapturedAt, "objects": []any{}, "incremental": true, "versioned": true,
		"base": map[string]string{"backup_id": old.ID, "manifest_sha256": old.ManifestSHA256,
			"manifest_version_id": old.ManifestVersionID},
	})
	bumpGuard()
	if code, _, stderr := runVersionedRetentionCLI(t, apply...); code == 0 || !strings.Contains(stderr, "frozen base of a resumable run") ||
		len(fixture.backupDeletes) != 0 {
		t.Fatalf("stale plan reached a backup deletion: %d %s %+v", code, stderr, fixture.backupDeletes)
	}
	delete(data.entries, frozen)
	bumpGuard()

	manifest := retentionVersionDelete{old.ManifestKey, old.ManifestVersionID}
	payload := retentionVersionDelete{expired, expiredID}
	archiveKey := policy + "runs/" + old.RunID + "/retired-manifest.json"
	fixture.failArchivePut = archiveKey
	fixture.failListForKey = "gregale-backups/" + cold.ID + "/"
	fixture.interrupt = manifest
	if code, _, stderr := runVersionedRetentionCLI(t, apply...); code == 0 || !strings.Contains(stderr, "could not confirm deletion") {
		t.Fatalf("expected the first apply to stop after the manifest delete: %d %s", code, stderr)
	}
	retirementKey := policy + "runs/" + old.RunID + "/version-retirement.json"
	journal := policy + "cleanup/" + hex.EncodeToString(digest[:]) + "/"
	if fixture.backupDeletes[manifest] != 1 || fixture.backupDeletes[payload] != 0 ||
		len(versions[archiveKey]) != 1 || len(data.entries[journal+"archive.json"]) == 0 || data.entries[retirementKey] != nil {
		t.Fatalf("expected a pinned archive and an interrupted retirement: deletes=%+v archive=%v receipt=%s",
			fixture.backupDeletes, versions[archiveKey], data.entries[retirementKey])
	}

	if data.entries[policy+"cleanup/reclaimed-pages/000000000001/runs.json"] != nil {
		t.Fatal("cleanup indexed an archive whose optional version listing failed")
	}
	var partial struct {
		Outcomes []struct {
			VersionID string `json:"version_id"`
		} `json:"outcomes"`
	}
	fixture.blocked = payload
	code, stdout, stderr := runVersionedRetentionCLI(t, apply...)
	if err := json.Unmarshal([]byte(stdout), &partial); err != nil || code == 0 || !strings.Contains(stderr, "AccessDenied") ||
		len(partial.Outcomes) != 1 || partial.Outcomes[0].VersionID != manifest.id ||
		fixture.backupDeletes[manifest] != 1 || fixture.backupDeletes[payload] != 1 || len(data.entries[retirementKey]) == 0 {
		t.Fatalf("resume should report the verified manifest deletion and the denied payload delete: %d %s %s (%v) %+v",
			code, stdout, stderr, err, fixture.backupDeletes)
	}
	var index map[string]json.RawMessage
	if err := json.Unmarshal(data.entries[policy+"cleanup/reclaimed-pages/000000000001/runs.json"], &index); err != nil || index[cold.RunID] == nil {
		t.Fatalf("guarded apply did not index the empty historical archive: %v", err)
	}
	coldReads := fixture.reads[coldReceiptKey]
	if coldReads == 0 {
		t.Fatal("first apply indexed retirement without reading the run receipt")
	}
	fixture.blocked = retentionVersionDelete{}
	fixture.failJournalPut = journal + "progress/0000.json"
	code, stdout, stderr = runVersionedRetentionCLI(t, apply...)
	if err := json.Unmarshal([]byte(stdout), &partial); err != nil || code == 0 || !strings.Contains(stderr, "AccessDenied") ||
		len(partial.Outcomes) != 2 || partial.Outcomes[0].VersionID != manifest.id || partial.Outcomes[1].VersionID != payload.id {
		t.Fatalf("failed batch checkpoint hid confirmed deletions: %d %s %s (%v)", code, stdout, stderr, err)
	}

	code, stdout, stderr = runCLI(t, apply...)
	var result struct {
		ArchiveVersionID string `json:"archive_version_id"`
		Outcomes         []struct {
			Key       string `json:"key"`
			VersionID string `json:"version_id"`
			State     string `json:"state"`
		} `json:"outcomes"`
	}
	if err := json.Unmarshal([]byte(stdout), &result); code != 0 || err != nil || len(result.Outcomes) != 2 ||
		result.ArchiveVersionID != versions[archiveKey][0].ID ||
		result.Outcomes[0].VersionID != manifest.id || result.Outcomes[0].State != "verified_absent" ||
		result.Outcomes[1].VersionID != payload.id || result.Outcomes[1].State != "deleted" {
		t.Fatalf("resume did not verify both reviewed versions: %d %s %s (%v)", code, stdout, stderr, err)
	}
	payloadReads := fixture.reads[payload.key]
	if code, replay, stderr := runCLI(t, apply...); code != 0 || replay != stdout ||
		fixture.backupDeletes[manifest] != 1 || fixture.backupDeletes[payload] != 2 || len(fixture.backupDeletes) != 2 {
		t.Fatalf("completed replay repeated a deletion or changed the receipt: %d %s %s %+v", code, replay, stderr, fixture.backupDeletes)
	}
	if fixture.reads[payload.key] != payloadReads {
		t.Fatal("completed payload batch was rechecked with a per-payload read")
	}
	if fixture.reads[coldReceiptKey] != coldReads {
		t.Fatal("cleanup retries fetched the previously indexed archive")
	}
	if len(versions[expired]) != 1 || versions[expired][0].ID != "keep-expired-marker" ||
		len(versions[old.ManifestKey]) != 1 || versions[old.ManifestKey][0].ID != "keep-manifest-sibling" ||
		len(versions[shared]) != 2 || versions[shared][0].ID != "keep-shared-sibling" {
		t.Fatal("exact cleanup modified a marker, sibling, or shared version")
	}

	for _, survivor := range []struct {
		receipt retentionTestReceipt
		files   map[string]string
	}{
		{latest, map[string]string{"shared": "kept", "fresh": "x"}},
		{middle, map[string]string{"pending-a": "data", "pending-b": "ok"}},
	} {
		dir := t.TempDir()
		restore := append([]string{"bucket", "backup", "restore", survivor.receipt.ID, dir,
			"--manifest-sha256", survivor.receipt.ManifestSHA256}, options...)
		if survivor.receipt.ManifestVersionID != "" {
			restore = append(restore, "--manifest-version-id", survivor.receipt.ManifestVersionID)
		}
		if code, _, stderr := runCLI(t, restore...); code != 0 {
			t.Fatalf("restore surviving backup %s: %d %s", survivor.receipt.ID, code, stderr)
		}
		for name, want := range survivor.files {
			got, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil || !bytes.Equal(got, []byte(want)) {
				t.Fatalf("restore %s/%s = %q (%v), want %q", survivor.receipt.ID, name, got, err, want)
			}
		}
	}
}

func TestBucketBackupVersionedApplyReportsConfirmedDeletionsOnJournalError(t *testing.T) {
	data, old, middle, latest := seedBucketBackupRetention(t)
	versions := make(map[string][]retentionTestVersion)
	const policy = retentionVersionTestPolicy
	for key := range data.entries {
		if strings.HasSuffix(key, "/snapshot.json") {
			delete(data.entries, key)
		}
	}
	putRetentionTestVersion(data, versions, policy+"guard.json", uuid.NewString(),
		marshalRetentionVersionTest(t, map[string]string{"revision": uuid.NewString()}), false)
	pinRetentionTestManifest(t, data, versions, &old, "original-old-manifest")
	pinRetentionTestManifest(t, data, versions, &middle, "original-middle-manifest")
	pinRetentionTestManifest(t, data, versions, &latest, "original-latest-manifest")
	data.entries[policy+"latest.json"] = marshalRetentionVersionTest(t, latest)
	fixture := &retentionVersionApplyFixture{
		data: data, versions: versions, backupDeletes: make(map[retentionVersionDelete]int),
	}
	target := fixture.serve(t)
	path := filepath.Join(t.TempDir(), "cleanup.json")
	if code, _, stderr := runCLI(t, "bucket", "backup", "retention-plan", "reports", "--versioned", "--keep-last", "1",
		"--backup-id", middle.ID, "--out", path, "--endpoint", target.URL, "--region", "test", "--destination", "backups"); code != 0 {
		t.Fatalf("could not plan cleanup: %d %s", code, stderr)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var plan retentionTestVersionedPlan
	if err := json.Unmarshal(raw, &plan); err != nil || len(plan.Payloads) != 2 {
		t.Fatalf("expected two reclaimable payloads: %s (%v)", raw, err)
	}
	digest := sha256.Sum256(raw)
	digestHex := hex.EncodeToString(digest[:])
	apply := []string{"bucket", "backup", "retention-apply", path, "--confirm", "--plan-sha256", digestHex,
		"--confirm-legacy-writers-stopped", "--json"}
	second := plan.Payloads[1]
	identity := marshalRetentionVersionTest(t, struct {
		Key       string `json:"key"`
		VersionID string `json:"version_id"`
	}{second.Key, second.VersionID})
	outcomeDigest := sha256.Sum256(identity)
	outcomeKey := policy + "cleanup/" + digestHex + "/outcomes/" + hex.EncodeToString(outcomeDigest[:]) + ".json"

	checkPartial := func(wantError string, wantKeys ...string) {
		t.Helper()
		code, stdout, stderr := runVersionedRetentionCLI(t, apply...)
		var result struct {
			Outcomes []struct {
				Key string `json:"key"`
			} `json:"outcomes"`
		}
		if err := json.Unmarshal([]byte(stdout), &result); err != nil || code == 0 || !strings.Contains(stderr, wantError) {
			t.Fatalf("expected partial results and %s: %d %s %s (%v)", wantError, code, stdout, stderr, err)
		}
		gotKeys := make([]string, 0, len(result.Outcomes))
		for _, outcome := range result.Outcomes {
			gotKeys = append(gotKeys, outcome.Key)
		}
		if !slices.Equal(gotKeys, wantKeys) {
			t.Fatalf("reported deletions %v, want %v", gotKeys, wantKeys)
		}
	}
	fixture.failJournalPut = outcomeKey
	checkPartial("AccessDenied", middle.ManifestKey, plan.Payloads[0].Key, second.Key)
	fixture.failJournalRead = outcomeKey
	checkPartial("ServiceUnavailable", plan.Payloads[0].Key)
	if code, _, stderr := runVersionedRetentionCLI(t, apply...); code != 0 {
		t.Fatalf("could not resume the interrupted cleanup: %d %s", code, stderr)
	}
	for _, payload := range plan.Payloads {
		if fixture.backupDeletes[retentionVersionDelete{payload.Key, payload.VersionID}] != 1 {
			t.Fatalf("retry deleted payload %q again", payload.Key)
		}
	}
}

func TestBucketBackupVersionedApplyRetiresLegacyNullVersions(t *testing.T) {
	data, old, _, _ := seedBucketBackupRetention(t)
	versions := make(map[string][]retentionTestVersion)
	const policy = retentionVersionTestPolicy
	putRetentionTestVersion(data, versions, policy+"guard.json", uuid.NewString(),
		marshalRetentionVersionTest(t, map[string]string{"revision": uuid.NewString()}), false)
	// Both the legacy manifest and its payloads had null versions when the
	// bucket was enabled. The latest receipt still references the shared key.
	original := data.entries[old.ManifestKey]
	putRetentionTestVersion(data, versions, old.ManifestKey, "null", original, false)
	archiveKey := policy + "runs/" + old.RunID + "/retired-manifest.json"
	putRetentionTestVersion(data, versions, archiveKey, "null", original, false)
	shared := retentionTestPayloadKey(old.ID, "docs/shared")
	putRetentionTestVersion(data, versions, shared, "null", data.entries[shared], false)
	expired := retentionTestPayloadKey(old.ID, "docs/old-only")
	payload := data.entries[expired]
	putRetentionTestVersion(data, versions, expired, "historical-sibling", payload, false)
	putRetentionTestVersion(data, versions, expired, "null", payload, false)
	fixture := &retentionVersionApplyFixture{
		data: data, versions: versions, reads: make(map[string]int), backupDeletes: make(map[retentionVersionDelete]int),
	}
	target := fixture.serve(t)
	path := filepath.Join(t.TempDir(), "legacy.json")
	if code, _, stderr := runCLI(t, "bucket", "backup", "retention-plan", "reports", "--versioned", "--keep-last", "1",
		"--backup-id", old.ID, "--out", path, "--endpoint", target.URL, "--region", "test", "--destination", "backups"); code != 0 {
		t.Fatalf("could not plan retirement of the legacy backup: %d %s", code, stderr)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var plan retentionTestVersionedPlan
	if err := json.Unmarshal(raw, &plan); err != nil || plan.ManifestVersionID != "null" ||
		len(plan.Payloads) != 1 || plan.Payloads[0].Key != expired || plan.Payloads[0].VersionID != "null" {
		t.Fatalf("legacy plan selected versions other than the original and unshared payload: %s (%v)", raw, err)
	}
	digest := sha256.Sum256(raw)
	apply := []string{"bucket", "backup", "retention-apply", path, "--confirm", "--plan-sha256", hex.EncodeToString(digest[:]),
		"--confirm-legacy-writers-stopped", "--json"}

	data.entries[expired] = bytes.Repeat([]byte("!"), len(payload))
	versions[expired][0].body = data.entries[expired]
	if code, _, stderr := runVersionedRetentionCLI(t, apply...); code == 0 || !strings.Contains(stderr, "reviewed checksum or size") ||
		fixture.backupDeletes[retentionVersionDelete{expired, "null"}] != 0 {
		t.Fatalf("legacy cleanup accepted bytes that differ from the manifest: %d %s", code, stderr)
	}
	journal := policy + "cleanup/" + hex.EncodeToString(digest[:]) + "/requests/"
	requests := 0
	for key := range data.entries {
		if strings.HasPrefix(key, journal) {
			requests++
		}
	}
	if requests != 1 {
		t.Fatalf("expected only the verified manifest deletion request, got %d requests", requests)
	}
	data.entries[expired], versions[expired][0].body = payload, payload
	if code, _, stderr := runCLI(t, apply...); code != 0 {
		t.Fatalf("could not finish the reviewed legacy cleanup: %d %s", code, stderr)
	}
	if fixture.backupDeletes[retentionVersionDelete{old.ManifestKey, "null"}] != 1 ||
		fixture.backupDeletes[retentionVersionDelete{expired, "null"}] != 1 ||
		len(versions[expired]) != 1 || versions[expired][0].ID != "historical-sibling" ||
		len(versions[shared]) != 1 || versions[shared][0].ID != "null" ||
		len(versions[archiveKey]) != 1 || versions[archiveKey][0].ID != "null" {
		t.Fatalf("legacy cleanup touched a shared key or sibling version: %+v", fixture.backupDeletes)
	}
}

func (f *retentionVersionApplyFixture) serve(t *testing.T) *httptest.Server {
	t.Helper()
	base := serveVersionedRetentionTest(t, f.data, f.versions)
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		key, object := strings.CutPrefix(r.URL.Path, "/backups/")
		q := r.URL.Query()
		if r.Method == http.MethodGet && object && f.reads != nil {
			f.reads[key]++
		}
		switch {
		case r.Method == http.MethodGet && strings.TrimSuffix(r.URL.Path, "/") == "/backups" && q.Has("versioning"):
			_, _ = io.WriteString(w, "<VersioningConfiguration><Status>Enabled</Status></VersioningConfiguration>")
		case r.Method == http.MethodGet && q.Has("versions") && f.failListForKey != "" && q.Get("prefix") == f.failListForKey:
			f.failListForKey = ""
			retentionVersionApplyError(w, 503, "ServiceUnavailable")
		case r.Method == http.MethodGet && object && key == f.failJournalRead:
			f.failJournalRead = ""
			retentionVersionApplyError(w, 503, "ServiceUnavailable")
		case r.Method == http.MethodGet && object && !q.Has("versionId") && len(f.versions[key]) > 0 && !f.versions[key][0].marker:
			current := f.versions[key][0]
			w.Header().Set("X-Amz-Version-Id", current.ID)
			w.Header().Set("ETag", bucketBackupTestETag(current.body))
			_, _ = w.Write(current.body)
		case r.Method == http.MethodPut && object:
			f.put(t, w, r, key)
		case r.Method == http.MethodDelete && object:
			f.delete(t, w, key, q.Get("versionId"), r.Header.Get("If-Match"))
		default:
			base.Config.Handler.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(target.Close)
	configureBucketBackupRetentionTest(t, target)
	return target
}

func (f *retentionVersionApplyFixture) put(t *testing.T, w http.ResponseWriter, r *http.Request, key string) {
	t.Helper()
	match, none := r.Header.Get("If-Match"), r.Header.Get("If-None-Match")
	body, found := f.data.entries[key]
	if none == "*" && found || match != "" && (!found || match != bucketBackupTestETag(body)) {
		retentionVersionApplyError(w, 412, "PreconditionFailed")
		return
	}
	if match == "" && none == "" && !strings.Contains(key, "/cleanup/probes/") {
		t.Errorf("unguarded cleanup write for %q", key)
		retentionVersionApplyError(w, 400, "InvalidRequest")
		return
	}
	data, err := io.ReadAll(r.Body)
	if err != nil {
		t.Error(err)
		retentionVersionApplyError(w, 400, "InvalidRequest")
		return
	}
	if f.failJournalPut == key {
		f.failJournalPut = ""
		retentionVersionApplyError(w, 403, "AccessDenied")
		return
	}
	id := uuid.NewString()
	putRetentionTestVersion(f.data, f.versions, key, id, data, false)
	if f.failArchivePut == key {
		f.failArchivePut = ""
		retentionVersionApplyError(w, 500, "InternalError")
		return
	}
	w.Header().Set("X-Amz-Version-Id", id)
	w.Header().Set("ETag", bucketBackupTestETag(data))
}

func (f *retentionVersionApplyFixture) delete(t *testing.T, w http.ResponseWriter, key, id, match string) {
	t.Helper()
	probe := strings.Contains(key, "/cleanup/probes/")
	if id == "" {
		if !probe {
			t.Errorf("unqualified delete of backup key %q", key)
			retentionVersionApplyError(w, 400, "InvalidRequest")
			return
		}
		id = uuid.NewString()
		putRetentionTestVersion(f.data, f.versions, key, id, nil, true)
		w.Header().Set("X-Amz-Delete-Marker", "true")
		w.Header().Set("X-Amz-Version-Id", id)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	deletion := retentionVersionDelete{key, id}
	if !probe {
		f.backupDeletes[deletion]++
	}
	if f.blocked == deletion {
		retentionVersionApplyError(w, 403, "AccessDenied")
		return
	}
	versions := f.versions[key]
	i := slices.IndexFunc(versions, func(version retentionTestVersion) bool { return version.ID == id })
	if i == -1 {
		retentionVersionApplyError(w, 404, "NoSuchVersion")
		return
	}
	if id == "null" && (i != 0 || match != bucketBackupTestETag(versions[i].body)) {
		retentionVersionApplyError(w, 412, "PreconditionFailed")
		return
	}
	if versions[i].marker && !probe {
		t.Errorf("cleanup tried to remove a backup delete marker for %q", key)
		retentionVersionApplyError(w, 400, "InvalidRequest")
		return
	}
	if versions[i].marker {
		w.Header().Set("X-Amz-Delete-Marker", "true")
	}
	versions = slices.Delete(versions, i, i+1)
	if len(versions) == 0 {
		delete(f.versions, key)
	} else {
		versions[0].Latest = true
		f.versions[key] = versions
	}
	if len(versions) == 0 || versions[0].marker {
		delete(f.data.entries, key)
	} else {
		f.data.entries[key] = versions[0].body
	}
	if f.interrupt == deletion {
		f.interrupt = retentionVersionDelete{}
		f.failListForKey = key
		retentionVersionApplyError(w, 500, "InternalError")
		return
	}
	w.Header().Set("X-Amz-Version-Id", id)
	w.WriteHeader(http.StatusNoContent)
}

func retentionVersionApplyError(w http.ResponseWriter, status int, code string) {
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, "<Error><Code>%s</Code></Error>", code)
}

// JSON problems are written directly to os.Stderr by the CLI.
func runVersionedRetentionCLI(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	output, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatal(err)
	}
	defer output.Close()
	previous := os.Stderr
	os.Stderr = output
	defer func() { os.Stderr = previous }()

	code, stdout, stderr := runCLI(t, args...)
	raw, err := os.ReadFile(output.Name())
	if err != nil {
		t.Fatal(err)
	}
	return code, stdout, stderr + string(raw)
}
