package main_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/s3backup"
)

const rehearsalPutLimit = 1 << 20

type rehearsalBucket struct {
	app, id string
}

type rehearsalConfig struct {
	apiBase, token, build string
	source, replacement   rehearsalBucket
	offsite               backupLifecycleDestination
}

type rehearsalObject struct {
	data           []byte
	headers        api.ObjectHTTPMetadata
	metadata, tags map[string]string
}

type rehearsalReport struct {
	Status                   string            `json:"status"`
	Phase                    string            `json:"phase"`
	Build                    string            `json:"build"`
	Prefix                   string            `json:"prefix"`
	SourceRegion             string            `json:"source_region,omitempty"`
	ReplacementRegion        string            `json:"replacement_region,omitempty"`
	OffsiteRegion            string            `json:"offsite_region"`
	BackupIDs                []string          `json:"backup_ids,omitempty"`
	RecoveredSHA256          map[string]string `json:"recovered_sha256,omitempty"`
	RecoveredObjects         int               `json:"recovered_objects"`
	RecoveredBytes           int64             `json:"recovered_bytes"`
	CompetingObjectPreserved bool              `json:"competing_object_preserved"`
	ReusedObjects            int               `json:"reused_objects"`
	SinglePUTAttempts        int               `json:"single_put_attempts"`
	MultipartCompletions     int               `json:"multipart_completions"`
	RestoreMillis            int64             `json:"restore_millis"`
	Cleanup                  map[string]string `json:"cleanup"`
}

func readRehearsalConfig(t *testing.T) rehearsalConfig {
	t.Helper()
	get := func(name string) string {
		t.Helper()
		value := os.Getenv(name)
		if strings.TrimSpace(value) == "" {
			t.Fatalf("set %s for the dedicated staging rehearsal", name)
		}
		return value
	}
	cfg := rehearsalConfig{
		apiBase:     strings.TrimRight(strings.TrimSpace(get("GREGALE_BACKUP_REHEARSAL_API_URL")), "/"),
		token:       get("GREGALE_BACKUP_REHEARSAL_TOKEN"),
		build:       get("GREGALE_BACKUP_REHEARSAL_BUILD"),
		source:      rehearsalBucket{get("GREGALE_BACKUP_REHEARSAL_SOURCE_APP"), get("GREGALE_BACKUP_REHEARSAL_SOURCE_BUCKET")},
		replacement: rehearsalBucket{get("GREGALE_BACKUP_REHEARSAL_REPLACEMENT_APP"), get("GREGALE_BACKUP_REHEARSAL_REPLACEMENT_BUCKET")},
		offsite: backupLifecycleDestination{
			endpoint:  get("GREGALE_BACKUP_TEST_ENDPOINT"),
			region:    get("GREGALE_BACKUP_TEST_REGION"),
			bucket:    get("GREGALE_BACKUP_TEST_DESTINATION"),
			accessKey: get("GREGALE_BACKUP_TEST_ACCESS_KEY_ID"),
			secretKey: get("GREGALE_BACKUP_TEST_SECRET_ACCESS_KEY"),
			session:   os.Getenv("GREGALE_BACKUP_TEST_SESSION_TOKEN"),
		},
	}
	for _, address := range []string{cfg.apiBase, cfg.offsite.endpoint} {
		u, err := url.Parse(address)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
			t.Fatal("configure HTTPS endpoints without credentials, queries, or fragments")
		}
	}
	label := regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._/-]{0,127}$`)
	if !label.MatchString(cfg.build) || !label.MatchString(cfg.offsite.region) {
		t.Fatal("use a release or commit identifier for the build and a region identifier for offsite storage")
	}
	if cfg.source.id == cfg.replacement.id {
		t.Fatal("use distinct dedicated source and replacement buckets")
	}
	for _, target := range []rehearsalBucket{cfg.source, cfg.replacement} {
		id, err := uuid.Parse(target.id)
		if err != nil || id == uuid.Nil || id.String() != target.id || !api.ValidAppSlug(target.app) {
			t.Fatal("configure bucket UUIDs and app slugs for dedicated staging buckets")
		}
	}
	return cfg
}

func rehearsalRunNames(id uuid.UUID) (string, string) {
	return "sr-" + id.String(), "gregale-backup-rehearsal/" + id.String() + "/"
}

func TestBackupRehearsalUsesValidScopedNames(t *testing.T) {
	id := uuid.New()
	policy, prefix := rehearsalRunNames(id)
	if !api.ValidAppSlug(policy) || !strings.Contains(policy, id.String()) ||
		prefix != "gregale-backup-rehearsal/"+id.String()+"/" {
		t.Fatal("rehearsal names must be accepted by backup run and scoped to one UUID")
	}
}

func TestLiveBucketBackupStagingRehearsal(t *testing.T) {
	if os.Getenv("GREGALE_BACKUP_REHEARSAL") != "1" {
		t.Skip("set GREGALE_BACKUP_REHEARSAL=1 with dedicated staging bucket configuration")
	}
	cfg := readRehearsalConfig(t)
	t.Setenv("GREGALE_API_URL", cfg.apiBase)
	t.Setenv("GREGALE_TOKEN", cfg.token)
	t.Setenv("GREGALE_RUN_ID", "")
	t.Setenv("GREGALE_BACKUP_ACCESS_KEY_ID", cfg.offsite.accessKey)
	t.Setenv("GREGALE_BACKUP_SECRET_ACCESS_KEY", cfg.offsite.secretKey)
	t.Setenv("GREGALE_BACKUP_SESSION_TOKEN", cfg.offsite.session)
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Minute)
	defer cancel()
	client := api.NewClient(cfg.apiBase, cfg.token)
	target, err := s3backup.NewTarget(cfg.offsite.endpoint, cfg.offsite.region, cfg.offsite.bucket, cfg.offsite.accessKey, cfg.offsite.secretKey, cfg.offsite.session)
	if err != nil {
		t.Fatal("could not initialize the configured offsite destination")
	}

	policy, prefix := rehearsalRunNames(uuid.New())
	policyPrefix := "gregale-backups/policies/" + policy + "/"
	offsitePrefixes := []string{policyPrefix}
	runIDs := []string{uuid.NewString(), uuid.NewString()}
	for _, id := range runIDs {
		backupID := uuid.NewSHA1(uuid.NameSpaceURL, []byte(policyPrefix+"runs/"+id)).String()
		offsitePrefixes = append(offsitePrefixes, "gregale-backups/"+backupID+"/")
	}

	gzipKey, competingKey, multipartKey := prefix+"a-gzip.json", prefix+"b-competing.txt", prefix+"c-multipart.bin"
	fixtures := rehearsalObjects(t, gzipKey, competingKey, multipartKey)
	report := rehearsalReport{
		Phase: "preflight", Build: cfg.build, Prefix: prefix, OffsiteRegion: cfg.offsite.region,
		Cleanup:         map[string]string{"source": "unused", "replacement": "unused", "offsite": "unused"},
		RecoveredSHA256: map[string]string{},
	}
	wrote := false
	t.Cleanup(func() {
		if wrote {
			report.Cleanup["source"] = cleanupRehearsalBucket(t, client, cfg.source, prefix, fixtures, false)
			report.Cleanup["replacement"] = cleanupRehearsalBucket(t, client, cfg.replacement, prefix, fixtures, true)
			report.Cleanup["offsite"] = "failed"
			if cleanupBackupLifecycle(t, target, offsitePrefixes) {
				report.Cleanup["offsite"] = "verified"
			}
		}
		report.Status = "passed"
		if t.Failed() {
			report.Status = "failed"
		}
		payload, err := json.Marshal(report)
		if err != nil {
			t.Error("could not render staging rehearsal report")
			return
		}
		t.Logf("backup staging rehearsal report: %s", payload)
	})

	sourceCatalog, sourceBucket := preflightRehearsalBucket(t, ctx, client, cfg.source, prefix)
	replacementCatalog, replacementBucket := preflightRehearsalBucket(t, ctx, client, cfg.replacement, prefix)
	report.SourceRegion, report.ReplacementRegion = sourceBucket.Region, replacementBucket.Region
	multipartSize := int64(len(fixtures[multipartKey].data))
	if !sourceBucket.SignedPutChecksumSHA256 || !sourceBucket.VerifiedDownloadSHA256 || multipartSize > sourceCatalog.MaxSinglePutBytes {
		t.Fatal("source needs signed PUT and verified GET SHA-256 with a single PUT limit covering the rehearsal objects")
	}
	if !replacementBucket.ConditionalMultipart || replacementCatalog.MaxUploadBytes < multipartSize ||
		replacementCatalog.MaxSinglePutBytes < int64(len(fixtures[gzipKey].data)) {
		t.Fatal("replacement needs conditional multipart and upload limits covering the rehearsal objects")
	}
	if err := target.RequireVersioned(ctx); err != nil {
		t.Fatal("offsite destination could not confirm enabled versioning")
	}
	for _, namespace := range offsitePrefixes {
		versions, err := listBackupLifecycleVersions(ctx, target, namespace)
		if err != nil || len(versions) != 0 {
			t.Fatal("offsite rehearsal namespace could not be verified empty")
		}
	}

	report.Phase, wrote = "seed", true
	for _, key := range []string{gzipKey, competingKey, multipartKey} {
		putRehearsalObject(t, ctx, client, cfg.source, key, fixtures[key], true)
	}
	offsiteArgs := []string{"--endpoint", cfg.offsite.endpoint, "--region", cfg.offsite.region, "--destination", cfg.offsite.bucket}
	backup := func(i int) backupLifecycleRun {
		t.Helper()
		args := []string{"bucket", "backup", "run", policy, cfg.source.app, cfg.source.id, "--prefix", prefix, "--run-id", runIDs[i], "--versioned", "--timeout", "2m"}
		if i == 1 {
			args = append(args, "--incremental")
		}
		var result backupLifecycleRun
		runRehearsalCLI(t, 0, &result, append(args, offsiteArgs...)...)
		report.BackupIDs = append(report.BackupIDs, result.ID)
		if result.RunID != runIDs[i] || result.ManifestKey != offsitePrefixes[i+1]+"manifest.json" || result.Objects != len(fixtures) ||
			!s3backup.ValidVersionID(result.ManifestVersion) {
			t.Fatal("backup receipt did not match the rehearsal run")
		}
		return result
	}
	report.Phase = "full_backup"
	full := backup(0)
	fullPins := readRehearsalPins(t, ctx, target, full, fixtures)
	report.Phase = "incremental_backup"
	version := rehearsalVersion(t, ctx, client, cfg.source, gzipKey)
	payload := fixtures[gzipKey]
	payload.tags = map[string]string{"stage": "updated", "empty": ""}
	updated, err := client.PutObjectBucketTags(ctx, cfg.source.app, cfg.source.id, gzipKey, version.VersionID, api.ObjectTaggingRequest{Tags: payload.tags})
	if err != nil || updated.VersionID != version.VersionID || !maps.Equal(updated.Tags, payload.tags) {
		t.Fatal("source did not acknowledge the tag-only update on the pinned object")
	}
	fixtures[gzipKey] = payload
	incremental := backup(1)
	incrementalPins := readRehearsalPins(t, ctx, target, incremental, fixtures)
	report.ReusedObjects = incremental.Transfer.ReusedObjects
	if !incremental.Transfer.Recorded || report.ReusedObjects != len(fixtures) || !maps.Equal(fullPins, incrementalPins) {
		t.Fatal("tag-only incremental backup did not reuse the original pinned payloads")
	}

	report.Phase = "review_recovery"
	path := filepath.Join(t.TempDir(), "recovery.json")
	state := filepath.Join(t.TempDir(), "state")
	transport := &backupRehearsalTransport{
		next:         http.DefaultTransport,
		catalogURL:   cfg.apiBase + "/v1/apps/" + cfg.replacement.app + "/buckets",
		bucket:       cfg.replacement.id,
		singlePUTKey: gzipKey,
	}
	withTransport := func(run func()) {
		old := http.DefaultTransport
		http.DefaultTransport = transport
		defer func() { http.DefaultTransport = old }()
		run()
	}
	var plan struct {
		PlanSHA256 string `json:"plan_sha256"`
	}
	withTransport(func() {
		args := []string{"bucket", "backup", "restore-to-bucket-plan", incremental.ID, "--manifest-sha256", incremental.SHA256,
			"--manifest-version-id", incremental.ManifestVersion, "--target-app", cfg.replacement.app, "--target-bucket", cfg.replacement.id,
			"--out", path, "--timeout", "2m"}
		runRehearsalCLI(t, 0, &plan, append(args, offsiteArgs...)...)
	})
	raw, err := os.ReadFile(path)
	if err != nil || plan.PlanSHA256 != backupLifecycleDigest(raw) {
		t.Fatal("recovery plan digest did not match the saved plan")
	}
	var reviewed struct {
		BackupID        string `json:"backup_id"`
		ManifestSHA256  string `json:"manifest_sha256"`
		ManifestVersion string `json:"manifest_version_id"`
		Target          struct {
			APIBase string `json:"api_base"`
			App     string `json:"app"`
			Bucket  string `json:"bucket_id"`
		} `json:"target"`
		Entries []struct {
			Key       string `json:"key"`
			Action    string `json:"action"`
			SHA256    string `json:"sha256"`
			SizeBytes int64  `json:"size_bytes"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(raw, &reviewed); err != nil || len(reviewed.Entries) != len(fixtures) ||
		reviewed.BackupID != incremental.ID || reviewed.ManifestSHA256 != incremental.SHA256 || reviewed.ManifestVersion != incremental.ManifestVersion ||
		reviewed.Target.APIBase != cfg.apiBase || reviewed.Target.App != cfg.replacement.app || reviewed.Target.Bucket != cfg.replacement.id {
		t.Fatal("recovery plan did not cover the expected fixture")
	}
	seen := make(map[string]bool, len(fixtures))
	for _, entry := range reviewed.Entries {
		item, exists := fixtures[entry.Key]
		if !exists || seen[entry.Key] || entry.Action != "create" || entry.SizeBytes != int64(len(item.data)) ||
			entry.SHA256 != backupLifecycleDigest(item.data) {
			t.Fatal("recovery plan did not match the staged object data")
		}
		seen[entry.Key] = true
	}

	report.Phase = "interrupt_recovery"
	started := time.Now()
	apply := []string{"bucket", "backup", "restore-to-bucket-apply", path, "--confirm", "--plan-sha256", plan.PlanSHA256,
		"--state", state, "--scratch", t.TempDir(), "--timeout", "2m"}
	var interrupted backupLifecycleRecoveryAttempt
	transport.dropAcknowledgment = true
	withTransport(func() { runRehearsalCLI(t, 1, &interrupted, apply...) })
	if !transport.dropped || transport.singlePUTAttempts != 1 {
		t.Fatal("recovery did not reach the deliberate interruption after a successful signed PUT")
	}
	checkRehearsalResults(t, interrupted.Results, map[string]string{
		gzipKey: "pending", competingKey: "not_attempted", multipartKey: "not_attempted",
	})

	competitor := rehearsalObject{data: []byte("staging competing writer\n"), headers: api.ObjectHTTPMetadata{ContentType: "text/plain"}, tags: map[string]string{"owner": "competitor"}}
	putRehearsalObject(t, ctx, client, cfg.replacement, competingKey, competitor, false)
	fixtures[competingKey] = competitor
	report.Phase = "resume_recovery"
	var resumed backupLifecycleRecoveryAttempt
	withTransport(func() { runRehearsalCLI(t, 1, &resumed, append(slices.Clone(apply), "--resume")...) })
	report.RestoreMillis = time.Since(started).Milliseconds()
	report.SinglePUTAttempts, report.MultipartCompletions = transport.singlePUTAttempts, transport.multipartCompletions
	checkRehearsalResults(t, resumed.Results, map[string]string{
		gzipKey: "verified", competingKey: "conflict", multipartKey: "restored",
	})
	if report.SinglePUTAttempts != 1 || report.MultipartCompletions != 1 {
		t.Fatal("resume must reuse the single PUT receipt and complete one real multipart upload")
	}

	report.Phase = "validate_restored_objects"
	for _, key := range []string{gzipKey, competingKey, multipartKey} {
		item := fixtures[key]
		version := rehearsalVersion(t, ctx, client, cfg.replacement, key)
		data, metadata := readBackupLifecycleReplacementObject(t, ctx, client, cfg.replacement.app, cfg.replacement.id,
			api.BucketObject{Key: key, ETag: version.ETag, SizeBytes: version.SizeBytes}, int64(len(item.data)))
		if !bytes.Equal(data, item.data) || *metadata.HTTPMetadata != item.headers || !maps.Equal(metadata.UserMetadata, item.metadata) || !maps.Equal(metadata.Tags, item.tags) {
			t.Fatalf("staging recovery changed payload, headers, metadata, or tags for %q", key)
		}
		if key == competingKey {
			report.CompetingObjectPreserved = true
			continue
		}
		report.RecoveredSHA256[key] = backupLifecycleDigest(data)
		report.RecoveredBytes += int64(len(data))
		report.RecoveredObjects++
		if key == gzipKey {
			reader, err := gzip.NewReader(bytes.NewReader(data))
			if err != nil {
				t.Fatal("restored gzip object did not decode")
			}
			decoded, err := io.ReadAll(io.LimitReader(reader, 1024))
			_ = reader.Close()
			if err != nil || string(decoded) != backupLifecycleJSON {
				t.Fatal("restored gzip object did not contain the original JSON")
			}
		}
	}
	report.Phase = "verified"
}

func checkRehearsalResults(t *testing.T, results []backupLifecycleRecoveryObject, expected map[string]string) {
	t.Helper()
	if len(results) != len(expected) {
		t.Fatal("recovery returned an unexpected number of objects")
	}
	for _, row := range results {
		if want, ok := expected[row.Key]; !ok || row.Status != want {
			t.Fatalf("unexpected recovery result for %q: %q", row.Key, row.Status)
		}
		delete(expected, row.Key)
	}
}

func rehearsalObjects(t *testing.T, gzipKey, competingKey, multipartKey string) map[string]rehearsalObject {
	t.Helper()
	var zip bytes.Buffer
	writer := gzip.NewWriter(&zip)
	if _, err := io.WriteString(writer, backupLifecycleJSON); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return map[string]rehearsalObject{
		gzipKey: {data: zip.Bytes(), headers: api.ObjectHTTPMetadata{
			ContentType: "application/json", ContentEncoding: "gzip", ContentLanguage: "en-US",
			CacheControl: "private, max-age=60", ContentDisposition: `inline; filename="rehearsal.json"`,
		}, metadata: map[string]string{"owner": "rehearsal"}, tags: map[string]string{"stage": "original", "obsolete": "yes"}},
		competingKey: {data: []byte("staging source before review\n"), headers: api.ObjectHTTPMetadata{ContentType: "text/plain"}},
		multipartKey: {data: make([]byte, api.MinMultipartPartBytes+257), headers: api.ObjectHTTPMetadata{ContentType: "application/octet-stream"},
			metadata: map[string]string{"transfer": "multipart"}, tags: map[string]string{"stage": "multipart"}},
	}
}

func preflightRehearsalBucket(t *testing.T, ctx context.Context, client *api.Client, target rehearsalBucket, prefix string) (api.ObjectBucketList, api.ObjectBucket) {
	t.Helper()
	catalog, err := client.ListObjectBuckets(ctx, target.app)
	if err != nil || !catalog.Enabled {
		t.Fatal("could not read the staging bucket catalog")
	}
	slot := slices.IndexFunc(catalog.Items, func(bucket api.ObjectBucket) bool {
		return bucket.ID == target.id && bucket.State == "ready" && !bucket.Public
	})
	if slot < 0 {
		t.Fatal("the configured staging bucket must be ready and private")
	}
	versioning, err := client.GetObjectBucketVersioning(ctx, target.app, target.id)
	if err != nil || versioning.State != "ready" || versioning.DesiredStatus != "Enabled" || versioning.ObservedStatus != "Enabled" {
		t.Fatal("the staging buckets must have enabled versioning")
	}
	page, err := client.ListObjectBucketVersions(ctx, target.app, target.id, api.ObjectVersionListRequest{Prefix: prefix, Limit: 1})
	if err != nil || len(page.Items) != 0 || page.NextKeyMarker != "" || page.NextVersionIDMarker != "" {
		t.Fatal("the staging rehearsal namespace could not be verified empty")
	}
	tgt := api.ObjectSyncHeadTarget{Key: prefix + "preflight"}
	head, err := client.BatchBucketObjectSyncHead(ctx, target.app, target.id, api.ObjectSyncHeadBatchRequest{Entries: []api.ObjectSyncHeadTarget{tgt}})
	if err != nil || !head.HTTPMetadataSupported || !head.UserMetadataSupported || !head.TagsSupported ||
		!head.EncodingAndLanguageSupported || len(head.Entries) != 1 || head.Entries[0].ObjectSyncHeadTarget != tgt ||
		head.Entries[0].Status != api.ObjectSyncHeadMissing {
		t.Fatal("staging does not support verified headers, metadata, and tags for recovery")
	}
	return catalog, catalog.Items[slot]
}

func rehearsalVersion(t *testing.T, ctx context.Context, client *api.Client, target rehearsalBucket, key string) api.ObjectVersion {
	t.Helper()
	page, err := client.ListObjectBucketVersions(ctx, target.app, target.id, api.ObjectVersionListRequest{Prefix: key, Limit: 2})
	if err != nil || page.NextKeyMarker != "" || page.NextVersionIDMarker != "" || len(page.Items) != 1 ||
		page.Items[0].Key != key || page.Items[0].DeleteMarker || !page.Items[0].IsLatest {
		t.Fatalf("expected one committed version for %q", key)
	}
	version := page.Items[0]
	if id, err := uuid.Parse(version.VersionID); err != nil || id == uuid.Nil {
		t.Fatalf("expected an immutable public version for %q", key)
	}
	return version
}

func readRehearsalPins(t *testing.T, ctx context.Context, target *s3backup.Target, backup backupLifecycleRun, fixtures map[string]rehearsalObject) map[string]retentionVersionDelete {
	t.Helper()
	headers := make(map[string]api.ObjectHTTPMetadata, len(fixtures))
	userMetadata, tags := make(map[string]map[string]string, len(fixtures)), make(map[string]map[string]string, len(fixtures))
	for key, item := range fixtures {
		headers[key], userMetadata[key], tags[key] = item.headers, item.metadata, item.tags
	}
	return readBackupLifecyclePins(t, ctx, target, backup, headers, userMetadata, tags)
}

func putRehearsalObject(t *testing.T, ctx context.Context, client *api.Client, target rehearsalBucket, key string, item rehearsalObject, checksum bool) {
	t.Helper()
	size := int64(len(item.data))
	request := api.ObjectSignRequest{
		Method: http.MethodPut, Key: key, SizeBytes: &size, IfNoneMatch: "*", ContentType: item.headers.ContentType,
		ContentEncoding: item.headers.ContentEncoding, ContentLanguage: item.headers.ContentLanguage,
		CacheControl: item.headers.CacheControl, ContentDisposition: item.headers.ContentDisposition, Metadata: item.metadata, Tags: item.tags,
	}
	if checksum {
		sum := sha256.Sum256(item.data)
		request.ChecksumSHA256 = base64.StdEncoding.EncodeToString(sum[:])
	}
	signed, err := client.SignBucketObject(ctx, target.app, target.id, request)
	if err != nil || signed.Method != http.MethodPut {
		t.Fatalf("could not sign the staging seed write for %q", key)
	}
	url, err := url.Parse(signed.URL)
	if err != nil || url.Scheme != "https" || url.Host == "" || url.User != nil {
		t.Fatal("staging seed returned an invalid transfer URL")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, signed.URL, bytes.NewReader(item.data))
	if err != nil {
		t.Fatal("could not initialize the staging seed write")
	}
	for name, value := range signed.Headers {
		req.Header.Set(name, value)
	}
	if req.Header.Get("If-None-Match") != "*" || (checksum && req.Header.Get("X-Amz-Checksum-Sha256") != request.ChecksumSHA256) {
		t.Fatal("staging seed capability lost its write guard or checksum")
	}
	transfer := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := transfer.Do(req)
	if err != nil {
		t.Fatalf("staging seed transfer failed for %q", key)
	}
	_ = response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		t.Fatalf("staging seed transfer for %q returned HTTP %d", key, response.StatusCode)
	}
}

func runRehearsalCLI(t *testing.T, wantCode int, out any, args ...string) {
	t.Helper()
	code, stdout, _ := runCLI(t, append(slices.Clone(args), "--json")...)
	if code != wantCode {
		t.Fatalf("bucket backup %s exited %d, want %d", args[2], code, wantCode)
	}
	if err := json.Unmarshal([]byte(stdout), out); err != nil {
		t.Fatalf("bucket backup %s did not return a JSON report", args[2])
	}
}
