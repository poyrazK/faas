package main_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/s3backup"
)

const backupLifecycleJSON = `{"report":"stable from the second backup"}`

type backupLifecycleDestination struct {
	endpoint, region, bucket      string
	accessKey, secretKey, session string
}

type backupLifecycleRun struct {
	bucketBackupTestRunReceipt
	ManifestKey string    `json:"manifest_key"`
	CapturedAt  time.Time `json:"captured_at"`
	Transfer    struct {
		Recorded      bool  `json:"recorded"`
		CopiedObjects int   `json:"copied_objects"`
		CopiedBytes   int64 `json:"copied_bytes"`
		ReusedObjects int   `json:"reused_objects"`
		ReusedBytes   int64 `json:"reused_bytes"`
	} `json:"transfer"`
}

type backupLifecyclePlan struct {
	Path             string `json:"path"`
	SHA256           string `json:"plan_sha256"`
	Count            int    `json:"payload_count"`
	ReclaimableBytes int64  `json:"reclaimable_bytes"`
}

type backupLifecycleApply struct {
	PlanSHA256       string `json:"plan_sha256"`
	BackupID         string `json:"backup_id"`
	ArchiveVersionID string `json:"archive_version_id"`
	Outcomes         []struct {
		Key       string `json:"key"`
		VersionID string `json:"version_id"`
		State     string `json:"state"`
	} `json:"outcomes"`
}

type backupLifecycleRestore struct {
	BackupID string            `json:"backup_id"`
	After    string            `json:"after_retiring,omitempty"`
	SHA256   map[string]string `json:"file_sha256"`
}

type backupLifecycleReport struct {
	Status           string                          `json:"status"`
	Mode             string                          `json:"mode"`
	Policy           string                          `json:"policy"`
	Backups          []backupLifecycleRun            `json:"backups"`
	PreviewBytes     *int64                          `json:"preview_reclaimable_bytes,omitempty"`
	Applied          []backupLifecycleApply          `json:"applied"`
	Restores         []backupLifecycleRestore        `json:"restores"`
	SharedVersion    string                          `json:"shared_version_id,omitempty"`
	SiblingVersion   string                          `json:"sibling_version_id,omitempty"`
	Protected        bool                            `json:"shared_version_protected"`
	Reclaimed        bool                            `json:"shared_version_reclaimed"`
	TeardownComplete *bool                           `json:"teardown_complete,omitempty"`
	Recoveries       []backupLifecycleBucketRecovery `json:"replacement_recoveries,omitempty"`
}

func TestBucketBackupVersionedLifecycle(t *testing.T) {
	fixture := &retentionVersionApplyFixture{
		data:          &retentionTestObjects{entries: make(map[string][]byte)},
		versions:      make(map[string][]retentionTestVersion),
		backupDeletes: make(map[retentionVersionDelete]int),
	}
	destination := backupLifecycleDestination{
		endpoint: fixture.serve(t).URL, region: "test", bucket: "backups",
		accessKey: "backup-test-key", secretKey: "backup-test-secret",
	}
	testBucketBackupVersionedLifecycle(t, destination, false)
}

func TestLiveBucketBackupVersionedLifecycle(t *testing.T) {
	if os.Getenv("GREGALE_BACKUP_TEST_LIFECYCLE") != "1" {
		t.Skip("set GREGALE_BACKUP_TEST_LIFECYCLE=1 to qualify a dedicated disposable versioned bucket")
	}
	destination := backupLifecycleDestination{
		endpoint:  os.Getenv("GREGALE_BACKUP_TEST_ENDPOINT"),
		region:    os.Getenv("GREGALE_BACKUP_TEST_REGION"),
		bucket:    os.Getenv("GREGALE_BACKUP_TEST_DESTINATION"),
		accessKey: os.Getenv("GREGALE_BACKUP_TEST_ACCESS_KEY_ID"),
		secretKey: os.Getenv("GREGALE_BACKUP_TEST_SECRET_ACCESS_KEY"),
		session:   os.Getenv("GREGALE_BACKUP_TEST_SESSION_TOKEN"),
	}
	if destination.endpoint == "" || destination.region == "" || destination.bucket == "" ||
		destination.accessKey == "" || destination.secretKey == "" {
		t.Fatal("set GREGALE_BACKUP_TEST_ENDPOINT, GREGALE_BACKUP_TEST_REGION, GREGALE_BACKUP_TEST_DESTINATION, GREGALE_BACKUP_TEST_ACCESS_KEY_ID and GREGALE_BACKUP_TEST_SECRET_ACCESS_KEY")
	}
	testBucketBackupVersionedLifecycle(t, destination, true)
}

func testBucketBackupVersionedLifecycle(t *testing.T, destination backupLifecycleDestination, live bool) {
	t.Helper()
	target, err := s3backup.NewTarget(destination.endpoint, destination.region, destination.bucket,
		destination.accessKey, destination.secretKey, destination.session)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GREGALE_BACKUP_ACCESS_KEY_ID", destination.accessKey)
	t.Setenv("GREGALE_BACKUP_SECRET_ACCESS_KEY", destination.secretKey)
	t.Setenv("GREGALE_BACKUP_SESSION_TOKEN", destination.session)
	t.Setenv("FAAS_CAPABILITY_FLAGS_RELEASE_ALL", "1")
	t.Setenv("GREGALE_RUN_ID", "")
	// The policy and every backup namespace are allocated before the first write
	// so that teardown has a known scope even if a run fails before its receipt.
	policy := "lc-" + uuid.NewString()
	policyPrefix := "gregale-backups/policies/" + policy + "/"
	report := backupLifecycleReport{Mode: "local", Policy: policy}
	if live {
		report.Mode = "live"
	}
	var runIDs, backupIDs [3]string
	prefixes := []string{policyPrefix}
	for i := range runIDs {
		runIDs[i] = uuid.NewString()
		backupIDs[i] = uuid.NewSHA1(uuid.NameSpaceURL, []byte(policyPrefix+"runs/"+runIDs[i])).String()
		prefixes = append(prefixes, "gregale-backups/"+backupIDs[i]+"/")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	cleanup := false
	t.Cleanup(func() {
		if cleanup {
			complete := cleanupBackupLifecycle(t, target, prefixes)
			report.TeardownComplete = &complete
		}
		report.Status = "passed"
		if t.Failed() {
			report.Status = "failed"
		}
		data, err := json.Marshal(report)
		if err != nil {
			t.Error(err)
			return
		}
		t.Logf("backup lifecycle report: %s", data)
	})
	if err := target.RequireVersioned(ctx); err != nil {
		t.Fatal(err)
	}
	for _, prefix := range prefixes {
		page, err := target.ListVersions(ctx, prefix, "", s3backup.VersionCursor{})
		if err != nil || len(page.Objects) != 0 || page.Next.Key != "" {
			t.Fatalf("require empty test scope %q: %v", prefix, err)
		}
	}
	cleanup = true

	const (
		shared      = "docs/shared"
		oldOnly     = "docs/old-only"
		middle      = "docs/middle"
		latest      = "docs/new-latest.txt"
		notes       = "docs/notes + summary.txt"
		sharedBody  = "stable from the full backup\n"
		oldBody     = "retire with the full backup\n"
		latestBody  = "written by the third backup\x00\n"
		notesBody   = "a third object to recover after the competing write\n"
		siblingBody = "unreferenced sibling version\n"
	)
	var compressed bytes.Buffer
	gzipWriter := gzip.NewWriter(&compressed)
	if _, err := io.WriteString(gzipWriter, backupLifecycleJSON); err != nil {
		t.Fatal(err)
	}
	if err := gzipWriter.Close(); err != nil {
		t.Fatal(err)
	}
	middleBody := compressed.String()
	snapshots := []map[string]string{
		{shared: sharedBody, oldOnly: oldBody},
		{shared: sharedBody, middle: middleBody},
		{middle: middleBody, latest: latestBody, notes: notesBody},
	}
	const textType, binaryType = "text/plain; charset=utf-8", "application/octet-stream"
	oldHeaders := api.ObjectHTTPMetadata{ContentType: "application/json", ContentEncoding: "gzip", ContentLanguage: "en-US", CacheControl: "private, max-age=60", ContentDisposition: `inline; filename="original.txt"`}
	newHeaders := api.ObjectHTTPMetadata{ContentType: "application/json", ContentEncoding: "gzip", CacheControl: "private, no-store", ContentDisposition: `attachment; filename="renamed.txt"`}
	objectMetadata := []map[string]api.ObjectHTTPMetadata{
		{shared: {ContentType: binaryType}, oldOnly: {ContentType: textType}},
		{shared: {ContentType: binaryType}, middle: oldHeaders},
		{middle: newHeaders, latest: {ContentType: binaryType, CacheControl: "no-cache", ContentDisposition: `attachment; filename="latest.bin"`}, notes: {ContentType: textType}},
	}
	userMetadata := []map[string]map[string]string{
		{shared: {"team": "reports"}},
		{shared: {"team": "reports"}, middle: {"owner": "platform", "temporary": "keep-for-review", "empty": ""}},
		{middle: {"owner": "storage", "empty": ""}},
	}
	tags := []map[string]map[string]string{
		{shared: {"Tier": "cold"}},
		{shared: {"Tier": "warm"}, middle: {"Team": "platform", "temporary": "remove", "empty": ""}},
		{middle: {"Team": "storage", "empty": ""}},
	}
	sourceBucket := uuid.NewString()
	snapshot, sourceURL := serveBackupLifecycleSource(t, sourceBucket, backupLifecycleSourceSnapshot{
		files: snapshots[0], metadata: objectMetadata[0], userMetadata: userMetadata[0], tags: tags[0],
	})
	t.Setenv("GREGALE_API_URL", sourceURL)
	t.Setenv("GREGALE_TOKEN", "gregale-test-token")

	options := []string{"--endpoint", destination.endpoint, "--region", destination.region, "--destination", destination.bucket}
	command := func(out any, args ...string) {
		t.Helper()
		call := append([]string{"bucket", "backup"}, args...)
		if args[0] != "retention-apply" {
			call = append(call, options...)
		}
		code, stdout, stderr := runCLI(t, append(call, "--json")...)
		if code != 0 {
			t.Fatalf("%s exited %d: %s", args[0], code, stderr)
		}
		if out != nil {
			if err := json.Unmarshal([]byte(stdout), out); err != nil {
				t.Fatalf("decode %s result: %v", args[0], err)
			}
		}
	}
	pins := make([]map[string]retentionVersionDelete, len(snapshots))
	for i, files := range snapshots {
		snapshot.Store(backupLifecycleSourceSnapshot{files: files, metadata: objectMetadata[i], userMetadata: userMetadata[i], tags: tags[i]})
		var backup backupLifecycleRun
		args := []string{"run", policy, "demo", sourceBucket, "--prefix", "docs/", "--run-id", runIDs[i], "--versioned"}
		if i > 0 {
			args = append(args, "--incremental")
		}
		command(&backup, args...)
		report.Backups = append(report.Backups, backup)
		if backup.ID != backupIDs[i] || backup.RunID != runIDs[i] || backup.ManifestKey != prefixes[i+1]+"manifest.json" ||
			backup.Objects != len(files) || backup.CapturedAt.IsZero() || !s3backup.ValidVersionID(backup.ManifestVersion) {
			t.Fatalf("unexpected receipt for run %d: %+v", i+1, backup)
		}
		if i > 0 {
			copied, reused := len(files[middle]), len(files[shared])
			if i == 2 {
				copied, reused = len(files[latest])+len(files[notes]), len(files[middle])
			}
			got := backup.Transfer
			if !got.Recorded || got.CopiedObjects != len(files)-1 || got.ReusedObjects != 1 ||
				got.CopiedBytes != int64(copied) || got.ReusedBytes != int64(reused) {
				t.Fatalf("run %d transfer: %+v", i+1, got)
			}
		}
		pins[i] = readBackupLifecyclePins(t, ctx, target, backup, objectMetadata[i], userMetadata[i], tags[i])
	}
	first, second, third := report.Backups[0], report.Backups[1], report.Backups[2]
	sharedPin, middlePin := pins[0][shared], pins[1][middle]
	if sharedPin.key != retentionTestPayloadKey(first.ID, shared) ||
		middlePin.key != retentionTestPayloadKey(second.ID, middle) ||
		pins[1][shared] != sharedPin || pins[2][middle] != middlePin {
		t.Fatal("incremental manifest does not reuse the exact payload version from its base")
	}
	report.SharedVersion = sharedPin.id
	body, etag, err := target.OpenWithETag(ctx, sharedPin.key)
	if err != nil {
		t.Fatal(err)
	}
	if err := body.Close(); err != nil {
		t.Fatal(err)
	}
	if err := target.Replace(ctx, sharedPin.key, etag, strings.NewReader(siblingBody), int64(len(siblingBody))); err != nil {
		t.Fatal(err)
	}
	body, siblingID, err := target.OpenCurrentVersion(ctx, sharedPin.key)
	if err != nil {
		t.Fatal(err)
	}
	checkBackupLifecycleBody(t, body, siblingBody)
	if siblingID == sharedPin.id || !s3backup.ValidVersionID(siblingID) {
		t.Fatalf("expected a distinct sibling version, got %q", siblingID)
	}
	report.SiblingVersion = siblingID
	sibling := retentionVersionDelete{key: sharedPin.key, id: siblingID}

	var preview retentionTestReport
	command(&preview, "retention-preview", policy, "--versioned", "--keep-last", "1")
	oldPin := pins[0][oldOnly]
	var expiredCandidate bool
	for _, payload := range preview.Payloads {
		if payload.Key == oldPin.key && payload.VersionID == oldPin.id && payload.State == "reclaim_candidate" {
			expiredCandidate = true
			break
		}
	}
	if !preview.Complete || !preview.Versioned || !expiredCandidate {
		t.Fatalf("preview did not identify the expired exclusive version: %+v", preview)
	}
	report.PreviewBytes = &preview.Reclaimable.Bytes

	retire := func(backup backupLifecycleRun, pin retentionVersionDelete, content string) {
		t.Helper()
		path := filepath.Join(t.TempDir(), "reviewed.json")
		var summary backupLifecyclePlan
		command(&summary, "retention-plan", policy, "--versioned", "--backup-id", backup.ID, "--keep-last", "1", "--out", path)
		plan, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var reviewed retentionTestVersionedPlan
		if err := json.Unmarshal(plan, &reviewed); err != nil {
			t.Fatal(err)
		}
		want := retentionTestVersionCandidate{
			Key: pin.key, VersionID: pin.id, SizeBytes: int64(len(content)), SHA256: backupLifecycleDigest([]byte(content)),
		}
		if summary.Path != path || summary.SHA256 != backupLifecycleDigest(plan) || summary.Count != 1 ||
			summary.ReclaimableBytes != want.SizeBytes || reviewed.ReclaimableBytes != want.SizeBytes ||
			reviewed.ManifestKey != backup.ManifestKey || reviewed.ManifestVersionID != backup.ManifestVersion ||
			reviewed.ManifestSHA256 != backup.SHA256 || !slices.Equal(reviewed.Payloads, []retentionTestVersionCandidate{want}) {
			t.Fatalf("unexpected cleanup plan for %s: %+v (%+v)", backup.ID, reviewed, summary)
		}
		var apply backupLifecycleApply
		command(&apply, "retention-apply", path, "--confirm", "--plan-sha256", summary.SHA256)
		report.Applied = append(report.Applied, apply)
		if apply.BackupID != backup.ID || apply.PlanSHA256 != summary.SHA256 ||
			!s3backup.ValidVersionID(apply.ArchiveVersionID) || len(apply.Outcomes) != 2 {
			t.Fatalf("unexpected apply receipt: %+v", apply)
		}
		archiveKey := policyPrefix + "runs/" + backup.RunID + "/retired-manifest.json"
		if _, err := readBackupLifecycleManifest(ctx, target, archiveKey, apply.ArchiveVersionID, backup.SHA256); err != nil {
			t.Fatalf("read archived manifest for %s: %v", backup.ID, err)
		}
		manifest := retentionVersionDelete{key: backup.ManifestKey, id: backup.ManifestVersion}
		for i, removed := range []retentionVersionDelete{manifest, pin} {
			outcome := apply.Outcomes[i]
			if outcome.Key != removed.key || outcome.VersionID != removed.id || outcome.State != "deleted" {
				t.Fatalf("apply did not delete %s version %s: %+v", removed.key, removed.id, outcome)
			}
			checkBackupLifecycleVersionAbsent(t, ctx, target, removed)
		}
	}
	restore := func(backup backupLifecycleRun, files map[string]string, after string) {
		t.Helper()
		dir := t.TempDir()
		command(nil, "restore", backup.ID, dir, "--manifest-sha256", backup.SHA256, "--manifest-version-id", backup.ManifestVersion)
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != len(files) {
			t.Fatalf("restored directory for %s: %v (%v)", backup.ID, entries, err)
		}
		check := backupLifecycleRestore{BackupID: backup.ID, After: after, SHA256: make(map[string]string)}
		for key, want := range files {
			name := strings.TrimPrefix(key, "docs/")
			content, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil || string(content) != want {
				t.Fatalf("restored %s from %s: %q (%v), want %q", key, backup.ID, content, err, want)
			}
			check.SHA256[name] = backupLifecycleDigest(content)
		}
		report.Restores = append(report.Restores, check)
	}

	restore(first, snapshots[0], "")
	retire(first, oldPin, oldBody)
	checkBackupLifecycleVersion(t, ctx, target, sharedPin, sharedBody)
	checkBackupLifecycleVersion(t, ctx, target, sibling, siblingBody)
	restore(second, snapshots[1], first.ID)
	restore(third, snapshots[2], first.ID)
	report.Protected = true

	report.Recoveries = append(report.Recoveries, backupLifecycleBucketRecovery{Scenario: "before_header_change"})
	t.Run("before_header_change", func(t *testing.T) {
		testBackupLifecycleBucketRecovery(t, &report.Recoveries[len(report.Recoveries)-1], second,
			backupLifecycleSourceSnapshot{files: snapshots[1], metadata: objectMetadata[1], userMetadata: userMetadata[1], tags: tags[1]}, options, "", "")
	})

	retire(second, sharedPin, sharedBody)
	checkBackupLifecycleVersion(t, ctx, target, sibling, siblingBody)
	restore(third, snapshots[2], second.ID)
	report.Reclaimed = true

	for _, scenario := range []struct {
		name, interruptedKey, competingKey string
	}{
		{name: "empty_replacement"},
		{name: "resume_with_competing_write", interruptedKey: middle, competingKey: latest},
	} {
		report.Recoveries = append(report.Recoveries, backupLifecycleBucketRecovery{Scenario: scenario.name})
		t.Run(scenario.name, func(t *testing.T) {
			recovery := &report.Recoveries[len(report.Recoveries)-1]
			testBackupLifecycleBucketRecovery(t, recovery, third,
				backupLifecycleSourceSnapshot{files: snapshots[2], metadata: objectMetadata[2], userMetadata: userMetadata[2], tags: tags[2]}, options,
				scenario.interruptedKey, scenario.competingKey)
		})
	}
}

func readBackupLifecyclePins(t *testing.T, ctx context.Context, target *s3backup.Target, backup backupLifecycleRun, objectMetadata map[string]api.ObjectHTTPMetadata,
	userMetadata, tags map[string]map[string]string,
) map[string]retentionVersionDelete {
	t.Helper()
	data, err := readBackupLifecycleManifest(ctx, target, backup.ManifestKey, backup.ManifestVersion, backup.SHA256)
	if err != nil {
		t.Fatalf("read pinned manifest for %s: %v", backup.ID, err)
	}
	var manifest struct {
		Objects []struct {
			Key      string `json:"key"`
			BackupID string `json:"payload_backup_id"`
			api.ObjectHTTPMetadata
			StoredHTTPMetadata        bool              `json:"stored_http_metadata"`
			StoredEncodingAndLanguage bool              `json:"stored_encoding_and_language"`
			UserMetadata              map[string]string `json:"user_metadata"`
			Tags                      map[string]string `json:"tags"`
			VersionID                 string            `json:"payload_version_id"`
		} `json:"objects"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	pins := make(map[string]retentionVersionDelete, len(objectMetadata))
	for _, object := range manifest.Objects {
		owner := object.BackupID
		if owner == "" {
			owner = backup.ID
		}
		if want, ok := objectMetadata[object.Key]; !ok || !object.StoredHTTPMetadata || !object.StoredEncodingAndLanguage || object.ObjectHTTPMetadata != want ||
			pins[object.Key].id != "" || !s3backup.ValidVersionID(object.VersionID) ||
			object.UserMetadata == nil || !maps.Equal(object.UserMetadata, userMetadata[object.Key]) ||
			object.Tags == nil || !maps.Equal(object.Tags, tags[object.Key]) {
			t.Fatalf("unexpected pinned manifest object: %+v", object)
		}
		pins[object.Key] = retentionVersionDelete{key: retentionTestPayloadKey(owner, object.Key), id: object.VersionID}
	}
	if len(pins) != len(objectMetadata) {
		t.Fatalf("manifest has %d pinned objects, want %d", len(pins), len(objectMetadata))
	}
	return pins
}

func readBackupLifecycleManifest(ctx context.Context, target *s3backup.Target, key, version, digest string) ([]byte, error) {
	body, err := target.OpenVersion(ctx, key, version)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	data, err := io.ReadAll(io.LimitReader(body, 1<<20))
	if err != nil {
		return nil, err
	}
	if backupLifecycleDigest(data) != digest {
		return nil, errors.New("manifest SHA-256 differs from the backup receipt")
	}
	return data, nil
}

func backupLifecycleDigest(content []byte) string {
	digest := sha256.Sum256(content)
	return hex.EncodeToString(digest[:])
}

func checkBackupLifecycleBody(t *testing.T, body io.ReadCloser, want string) {
	t.Helper()
	defer body.Close()
	data, err := io.ReadAll(io.LimitReader(body, int64(len(want))+1))
	if err != nil || string(data) != want {
		t.Fatalf("version bytes: %q (%v), want %q", data, err, want)
	}
}

func checkBackupLifecycleVersion(t *testing.T, ctx context.Context, target *s3backup.Target, pin retentionVersionDelete, want string) {
	t.Helper()
	body, err := target.OpenVersion(ctx, pin.key, pin.id)
	if err != nil {
		t.Fatalf("read %s version %s: %v", pin.key, pin.id, err)
	}
	checkBackupLifecycleBody(t, body, want)
}

func checkBackupLifecycleVersionAbsent(t *testing.T, ctx context.Context, target *s3backup.Target, pin retentionVersionDelete) {
	t.Helper()
	body, err := target.OpenVersion(ctx, pin.key, pin.id)
	if err == nil {
		body.Close()
	}
	if !errors.Is(err, s3backup.ErrMissing) {
		t.Fatalf("expected %s version %s to be absent, got %v", pin.key, pin.id, err)
	}
}
