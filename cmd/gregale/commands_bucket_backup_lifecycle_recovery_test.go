package main_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

type backupLifecycleRecoveryObject struct {
	Key       string `json:"key"`
	Status    string `json:"status"`
	ETag      string `json:"etag"`
	SizeBytes int64  `json:"size_bytes"`
	api.ObjectHTTPMetadata
	UserMetadata map[string]string `json:"user_metadata,omitzero"`
	Tags         map[string]string `json:"tags,omitzero"`
}

type backupLifecycleRecoveryAttempt struct {
	ExitCode int                             `json:"exit_code"`
	Results  []backupLifecycleRecoveryObject `json:"results"`
}

type backupLifecycleBucketRecovery struct {
	Scenario          string                           `json:"scenario"`
	BackupID          string                           `json:"backup_id"`
	ReplacementBucket string                           `json:"replacement_bucket_id"`
	PlanSHA256        string                           `json:"plan_sha256"`
	SnapshotAgeMillis int64                            `json:"snapshot_age_millis"`
	ElapsedMillis     int64                            `json:"elapsed_millis"`
	VerifiedBytes     int64                            `json:"verified_bytes"`
	Objects           []backupLifecycleRecoveryObject  `json:"read_back"`
	SHA256            map[string]string                `json:"object_sha256"`
	Attempts          []backupLifecycleRecoveryAttempt `json:"attempts"`
}

func testBackupLifecycleBucketRecovery(t *testing.T, report *backupLifecycleBucketRecovery, backup backupLifecycleRun,
	snapshot backupLifecycleSourceSnapshot, destinationOptions []string, interruptedKey, competingKey string,
) {
	t.Helper()
	started := time.Now()
	files := snapshot.files
	report.BackupID = backup.ID
	report.ReplacementBucket = uuid.NewString()
	report.SnapshotAgeMillis = max(0, started.Sub(backup.CapturedAt).Milliseconds())
	defer func() { report.ElapsedMillis = time.Since(started).Milliseconds() }()

	const app, token = "replacement", "gregale-test-token"
	fixture := main.NewBackupRecoveryCLIFixture(t, app, report.ReplacementBucket, interruptedKey)
	t.Setenv("GREGALE_API_URL", fixture.URL)
	t.Setenv("GREGALE_TOKEN", token)
	client := api.NewClient(fixture.URL, token)

	path := filepath.Join(t.TempDir(), "recovery.json")
	planArgs := []string{"bucket", "backup", "restore-to-bucket-plan", backup.ID,
		"--manifest-version-id", backup.ManifestVersion, "--manifest-sha256", backup.SHA256,
		"--target-app", app, "--target-bucket", report.ReplacementBucket, "--out", path, "--timeout", "30s", "--json"}
	code, stdout, stderr := runCLI(t, append(planArgs, destinationOptions...)...)
	var summary struct {
		Path       string `json:"path"`
		PlanSHA256 string `json:"plan_sha256"`
	}
	if err := json.Unmarshal([]byte(stdout), &summary); code != 0 || err != nil || summary.Path != path {
		t.Fatalf("plan replacement recovery: exit %d, %s (%v)", code, stderr, err)
	}
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	report.PlanSHA256 = backupLifecycleDigest(contents)
	var plan struct {
		BackupID          string `json:"backup_id"`
		ManifestSHA256    string `json:"manifest_sha256"`
		ManifestVersionID string `json:"manifest_version_id"`
		TotalBytes        int64  `json:"total_bytes"`
		Target            struct {
			App    string `json:"app"`
			API    string `json:"api_base"`
			Bucket string `json:"bucket_id"`
		} `json:"target"`
		Entries []struct {
			Key       string `json:"key"`
			SizeBytes int64  `json:"size_bytes"`
			SHA256    string `json:"sha256"`
			Action    string `json:"action"`
			api.ObjectHTTPMetadata
			StoredHTTPMetadata        bool              `json:"stored_http_metadata"`
			StoredEncodingAndLanguage bool              `json:"stored_encoding_and_language"`
			UserMetadata              map[string]string `json:"user_metadata"`
			Tags                      map[string]string `json:"tags"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(contents, &plan); err != nil || summary.PlanSHA256 != report.PlanSHA256 ||
		plan.BackupID != backup.ID || plan.ManifestVersionID != backup.ManifestVersion || plan.ManifestSHA256 != backup.SHA256 ||
		plan.Target.App != app || plan.Target.API != fixture.URL || plan.Target.Bucket != report.ReplacementBucket ||
		len(plan.Entries) != len(files) {
		t.Fatalf("unexpected saved replacement plan: %+v (%v)", plan, err)
	}
	wantBytes, seen := int64(0), make(map[string]bool, len(files))
	for _, entry := range plan.Entries {
		content, ok := files[entry.Key]
		if !ok || seen[entry.Key] || entry.SizeBytes != int64(len(content)) ||
			entry.SHA256 != backupLifecycleDigest([]byte(content)) || entry.Action != "create" ||
			!entry.StoredHTTPMetadata || !entry.StoredEncodingAndLanguage || entry.ObjectHTTPMetadata != snapshot.metadata[entry.Key] ||
			entry.UserMetadata == nil || !maps.Equal(entry.UserMetadata, snapshot.userMetadata[entry.Key]) ||
			entry.Tags == nil || !maps.Equal(entry.Tags, snapshot.tags[entry.Key]) {
			t.Fatalf("unexpected entry for empty replacement bucket: %+v", entry)
		}
		seen[entry.Key] = true
		wantBytes += entry.SizeBytes
	}
	if plan.TotalBytes != wantBytes {
		t.Fatalf("replacement plan totals %d bytes, want %d", plan.TotalBytes, wantBytes)
	}

	scratch := t.TempDir()
	args := []string{"bucket", "backup", "restore-to-bucket-apply", path, "--confirm", "--plan-sha256", report.PlanSHA256,
		"--state", filepath.Join(t.TempDir(), "state"), "--scratch", scratch, "--timeout", "30s", "--json"}
	apply := func(wantCode int, extra ...string) []backupLifecycleRecoveryObject {
		t.Helper()
		code, stdout, stderr := runCLI(t, append(slices.Clone(args), extra...)...)
		var result struct {
			BackupID   string                          `json:"backup_id"`
			PlanSHA256 string                          `json:"plan_sha256"`
			Results    []backupLifecycleRecoveryObject `json:"results"`
		}
		err := json.Unmarshal([]byte(stdout), &result)
		report.Attempts = append(report.Attempts, backupLifecycleRecoveryAttempt{ExitCode: code, Results: result.Results})
		if code != wantCode || err != nil || result.BackupID != backup.ID || result.PlanSHA256 != report.PlanSHA256 ||
			len(result.Results) != len(plan.Entries) {
			t.Fatalf("apply replacement recovery: exit %d, %s, %+v (%v)", code, stderr, result, err)
		}
		for i, row := range result.Results {
			if row.Key != plan.Entries[i].Key || row.SizeBytes != plan.Entries[i].SizeBytes {
				t.Fatalf("replacement recovery result does not match the reviewed plan: %+v", row)
			}
		}
		return result.Results
	}

	const competingBody = "application write after review\n"
	var results []backupLifecycleRecoveryObject
	if interruptedKey != "" {
		for _, row := range apply(1) {
			want := "not_attempted"
			if row.Key == interruptedKey {
				want = "pending"
			}
			if row.Status != want {
				t.Fatalf("unexpected result after the lost upload response: %+v, want %s", row, want)
			}
		}
		if fixture.Writes(interruptedKey) != 1 {
			t.Fatalf("lost response should follow exactly one committed PUT for %q", interruptedKey)
		}
		fixture.PutCompetingObject(competingKey, competingBody, map[string]string{"Team": "competitor"})
		results = apply(1, "--resume")
	} else {
		results = apply(0)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	page, err := client.ListBucketObjects(ctx, app, report.ReplacementBucket, "", "", 0)
	if err != nil || page.NextCursor != "" || len(page.Items) != len(files) {
		t.Fatalf("list replacement objects: %+v (%v)", page, err)
	}
	listed := make(map[string]api.BucketObject, len(page.Items))
	for _, object := range page.Items {
		listed[object.Key] = object
	}
	report.SHA256 = make(map[string]string, len(results))
	for _, row := range results {
		want, wantStatus, wantWrites := files[row.Key], "restored", 1
		switch row.Key {
		case competingKey:
			want, wantStatus, wantWrites = competingBody, "conflict", 0
		case interruptedKey:
			wantStatus = "verified"
		}
		if row.Status != wantStatus || fixture.Writes(row.Key) != wantWrites {
			t.Fatalf("replacement object %q: status %q and %d PUTs, want %q and %d PUTs",
				row.Key, row.Status, fixture.Writes(row.Key), wantStatus, wantWrites)
		}
		observed := listed[row.Key]
		if observed.Key != row.Key || observed.SizeBytes != int64(len(want)) ||
			(wantWrites != 0 && observed.ETag != row.ETag) {
			t.Fatalf("unexpected metadata in replacement bucket: %+v for %+v", observed, row)
		}
		wantMetadata, wantUserMetadata, wantTags := snapshot.metadata[row.Key], snapshot.userMetadata[row.Key], snapshot.tags[row.Key]
		if row.Key == competingKey {
			wantMetadata, wantUserMetadata, wantTags = api.ObjectHTTPMetadata{}, nil, map[string]string{"Team": "competitor"}
		}
		got, metadata := readBackupLifecycleReplacementObject(t, ctx, client, app, report.ReplacementBucket, observed, int64(len(want)))
		if *metadata.HTTPMetadata != wantMetadata || !maps.Equal(metadata.UserMetadata, wantUserMetadata) {
			t.Fatalf("replacement metadata for %q: %+v, %+v, want %+v, %+v",
				row.Key, *metadata.HTTPMetadata, metadata.UserMetadata, wantMetadata, wantUserMetadata)
		}
		if !maps.Equal(metadata.Tags, wantTags) {
			t.Fatalf("replacement tags for %q: %v, want %v", row.Key, metadata.Tags, wantTags)
		}
		if string(got) != want {
			t.Fatalf("replacement object %q has different bytes", row.Key)
		}
		if wantMetadata.ContentEncoding == "gzip" {
			reader, err := gzip.NewReader(bytes.NewReader(got))
			if err != nil {
				t.Fatalf("open restored gzip object %q: %v", row.Key, err)
			}
			decoded, err := io.ReadAll(reader)
			_ = reader.Close()
			if err != nil || string(decoded) != backupLifecycleJSON {
				t.Fatalf("restore did not decode to the original JSON: %q (%v)", decoded, err)
			}
		}
		report.Objects = append(report.Objects, backupLifecycleRecoveryObject{
			Key: observed.Key, Status: row.Status, ETag: observed.ETag, SizeBytes: observed.SizeBytes,
			ObjectHTTPMetadata: *metadata.HTTPMetadata, UserMetadata: metadata.UserMetadata, Tags: metadata.Tags,
		})
		report.SHA256[row.Key] = backupLifecycleDigest(got)
		if wantWrites != 0 {
			report.VerifiedBytes += int64(len(got))
		}
	}
	if entries, err := os.ReadDir(scratch); err != nil || len(entries) != 0 {
		t.Fatalf("replacement recovery left staged files: %v (%v)", entries, err)
	}
}

func readBackupLifecycleReplacementObject(t *testing.T, ctx context.Context, client *api.Client, app, bucket string,
	object api.BucketObject, size int64,
) ([]byte, api.ObjectSyncHeadResult) {
	t.Helper()
	signed, err := client.SignBucketObject(ctx, app, bucket, api.ObjectSignRequest{Method: http.MethodGet, Key: object.Key})
	if err != nil {
		t.Fatalf("sign replacement object %q: %v", object.Key, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, signed.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range signed.Headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("Accept-Encoding", "identity")
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("read replacement object %q: %v", object.Key, err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK || response.Uncompressed || response.Header.Get("ETag") != object.ETag {
		t.Fatalf("replacement read for %q: %s, ETag %q", object.Key, response.Status, response.Header.Get("ETag"))
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, size+1))
	if err != nil || int64(len(data)) != size {
		t.Fatalf("read replacement object %q: got %d bytes, want %d (%v)", object.Key, len(data), size, err)
	}
	target := api.ObjectSyncHeadTarget{Key: object.Key}
	metadata, err := client.BatchBucketObjectSyncHeadWithTags(ctx, app, bucket, api.ObjectSyncHeadBatchRequest{Entries: []api.ObjectSyncHeadTarget{target}}, api.ObjectSyncHeadCurrentTags)
	if err != nil || !metadata.HTTPMetadataSupported || !metadata.EncodingAndLanguageSupported || !metadata.UserMetadataSupported || !metadata.TagsSupported || len(metadata.Entries) != 1 {
		t.Fatalf("inspect replacement object %q: %+v (%v)", object.Key, metadata, err)
	}
	row := metadata.Entries[0]
	if row.ObjectSyncHeadTarget != target || row.Status != api.ObjectSyncHeadObserved ||
		row.ETag != object.ETag || row.SizeBytes == nil || *row.SizeBytes != size || row.HTTPMetadata == nil || row.UserMetadata == nil || row.Tags == nil {
		t.Fatalf("unexpected replacement metadata for %q: %+v", object.Key, row)
	}
	if response.Header.Get("Content-Encoding") != row.HTTPMetadata.ContentEncoding ||
		response.Header.Get("Content-Language") != row.HTTPMetadata.ContentLanguage {
		t.Fatalf("download for %q did not serve the stored encoding and language", object.Key)
	}
	return data, row
}
