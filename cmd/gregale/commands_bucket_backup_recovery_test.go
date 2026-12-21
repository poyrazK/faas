package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/s3backup"
)

type backupRecoveryTestSource map[string][]byte

func (s backupRecoveryTestSource) Open(_ context.Context, key string) (io.ReadCloser, error) {
	value, ok := s[key]
	if !ok {
		return nil, s3backup.ErrMissing
	}
	return io.NopCloser(bytes.NewReader(value)), nil
}

type backupRecoveryTestClient struct {
	bucketBackupRecoveryClient
	server                *httptest.Server
	bucket                string
	mu                    sync.Mutex
	objects               map[string][]byte
	metadata              map[string]api.ObjectHTTPMetadata
	attemptMetadata       map[string]api.ObjectHTTPMetadata
	userMetadata          map[string]map[string]string
	attemptUserMetadata   map[string]map[string]string
	legacyMetadataAPI     bool
	legacyUserMetadataAPI bool
	legacyEncodingAPI     bool
	omitContentLanguage   bool
	omitUserMetadata      bool
	tags                  map[string]map[string]string
	attemptTags           map[string]map[string]string
	legacyTagAPI          bool
	omitTags              bool
	receipts              map[string]api.ObjectWriteReceipt
	writes                map[string]int
	loseResponseFor       string
	omitCreateGuard       bool
	omitContentType       bool
	omitCacheControl      bool
	singlePutBytes        int64
	maxPartBytes          int64
	conditionalMultipart  bool
}

func newBackupRecoveryTestClient(t *testing.T, bucket string) *backupRecoveryTestClient {
	t.Helper()
	client := &backupRecoveryTestClient{
		bucket: bucket, objects: map[string][]byte{}, receipts: map[string]api.ObjectWriteReceipt{},
		writes: map[string]int{}, metadata: map[string]api.ObjectHTTPMetadata{},
		attemptMetadata: map[string]api.ObjectHTTPMetadata{}, singlePutBytes: 1024,
		userMetadata: map[string]map[string]string{}, attemptUserMetadata: map[string]map[string]string{},
		tags: map[string]map[string]string{}, attemptTags: map[string]map[string]string{},
	}
	client.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		client.mu.Lock()
		defer client.mu.Unlock()
		key := r.URL.Query().Get("key")
		switch r.Method {
		case http.MethodPut:
			if r.Header.Get("If-None-Match") != "*" {
				t.Error("recovery issued a PUT without the create-only condition")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			client.writes[key]++
			if _, ok := client.objects[key]; ok {
				w.WriteHeader(http.StatusPreconditionFailed)
				return
			}
			id := r.URL.Query().Get("id")
			receipt, metadata := client.receipts[id], client.attemptMetadata[id]
			data, err := io.ReadAll(r.Body)
			got := api.ObjectHTTPMetadata{ContentType: r.Header.Get("Content-Type"), CacheControl: r.Header.Get("Cache-Control"),
				ContentDisposition: r.Header.Get("Content-Disposition"),
				ContentEncoding:    r.Header.Get("Content-Encoding"), ContentLanguage: r.Header.Get("Content-Language")}
			userMetadata := map[string]string{}
			for name, values := range r.Header {
				if key, ok := strings.CutPrefix(strings.ToLower(name), "x-amz-meta-"); ok {
					userMetadata[key] = values[0]
				}
			}
			tags, tagErr := objectstorage.ParseObjectTags(r.Header.Get("X-Amz-Tagging"))
			if err != nil || tagErr != nil || !maps.Equal(tags, client.attemptTags[id]) || int64(len(data)) != receipt.Bytes || receipt.Key != key || got != metadata ||
				!maps.Equal(userMetadata, client.attemptUserMetadata[id]) {
				t.Errorf("unexpected upload for %q: %+v, want %+v (%v)", key, got, metadata, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			client.objects[key] = data
			client.metadata[key] = metadata
			client.userMetadata[key] = userMetadata
			client.tags[key] = tags
			receipt.ETag, receipt.Status = backupRecoveryTestETag(data), "completed"
			client.receipts[receipt.ID] = receipt
			if key == client.loseResponseFor {
				client.loseResponseFor = ""
				conn, _, err := w.(http.Hijacker).Hijack()
				if err != nil {
					t.Error(err)
					return
				}
				_ = conn.Close()
				return
			}
			w.Header().Set("ETag", receipt.ETag)
		case http.MethodGet, http.MethodHead:
			data, ok := client.objects[key]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("ETag", backupRecoveryTestETag(data))
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
			metadata := client.metadata[key]
			if metadata.ContentEncoding != "" {
				w.Header().Set("Content-Encoding", metadata.ContentEncoding)
			}
			if metadata.ContentLanguage != "" {
				w.Header().Set("Content-Language", metadata.ContentLanguage)
			}
			if r.Method == http.MethodHead {
				w.Header().Set("Content-Type", client.metadata[key].ContentType)
				w.Header().Set("Cache-Control", "no-transform")
				w.Header().Set("Content-Disposition", "attachment")
				return
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(data)
		default:
			t.Errorf("unexpected recovery capability method: %s", r.Method)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(client.server.Close)
	return client
}

func backupRecoveryTestETag(data []byte) string {
	return `"` + bucketBackupDigest(data) + `"`
}

func (c *backupRecoveryTestClient) BaseURL() string { return "https://gregale.example.test" }

func (c *backupRecoveryTestClient) ListObjectBuckets(_ context.Context, _ string) (api.ObjectBucketList, error) {
	return api.ObjectBucketList{
		Enabled: true, MaxSinglePutBytes: c.singlePutBytes, MaxUploadBytes: 4096, MaxPartBytes: c.maxPartBytes,
		Items: []api.ObjectBucket{{ID: c.bucket, State: "ready", ConditionalMultipart: c.conditionalMultipart}},
	}, nil
}

func (c *backupRecoveryTestClient) BatchBucketObjectSyncHead(ctx context.Context, app, bucket string,
	req api.ObjectSyncHeadBatchRequest,
) (api.ObjectSyncHeadBatch, error) {
	return c.BatchBucketObjectSyncHeadWithTags(ctx, app, bucket, req, "")
}

func (c *backupRecoveryTestClient) BatchBucketObjectSyncHeadWithTags(_ context.Context, _, bucket string,
	req api.ObjectSyncHeadBatchRequest, scope api.ObjectSyncHeadTagScope,
) (api.ObjectSyncHeadBatch, error) {
	if bucket != c.bucket {
		return api.ObjectSyncHeadBatch{}, errors.New("unexpected destination bucket")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	// Like the server, only a scoped batch can vouch for its tag sets.
	result := api.ObjectSyncHeadBatch{Entries: make([]api.ObjectSyncHeadResult, len(req.Entries)), HTTPMetadataSupported: !c.legacyMetadataAPI,
		UserMetadataSupported: !c.legacyMetadataAPI && !c.legacyUserMetadataAPI, TagsSupported: !c.legacyTagAPI && scope != "",
		EncodingAndLanguageSupported: !c.legacyMetadataAPI && !c.legacyEncodingAPI}
	for i, query := range req.Entries {
		row := api.ObjectSyncHeadResult{ObjectSyncHeadTarget: query, Status: api.ObjectSyncHeadMissing}
		if p, ok := c.objects[query.Key]; ok {
			size := int64(len(p))
			row.Status, row.SizeBytes, row.ETag = api.ObjectSyncHeadObserved, &size, backupRecoveryTestETag(p)
			if result.HTTPMetadataSupported {
				metadata := c.metadata[query.Key]
				row.HTTPMetadata = &metadata
			}
			if result.UserMetadataSupported {
				row.UserMetadata = map[string]string{}
				maps.Copy(row.UserMetadata, c.userMetadata[query.Key])
			}
			if result.TagsSupported && scope == api.ObjectSyncHeadCurrentTags {
				row.Tags = map[string]string{}
				maps.Copy(row.Tags, c.tags[query.Key])
			}
		}
		result.Entries[i] = row
	}
	return result, nil
}

func (c *backupRecoveryTestClient) SignBucketObject(_ context.Context, _, bucket string, req api.ObjectSignRequest) (api.ObjectSignedRequest, error) {
	if bucket != c.bucket {
		return api.ObjectSignedRequest{}, errors.New("unexpected destination bucket")
	}
	u := c.server.URL + "/?" + url.Values{"key": {req.Key}}.Encode()
	out := api.ObjectSignedRequest{Method: req.Method, URL: u, ExpiresAt: time.Now().Add(time.Minute)}
	if req.Method == http.MethodPut {
		if req.IfNoneMatch != "*" || req.SizeBytes == nil {
			return out, errors.New("recovery PUT lacks a create-only condition or declared size")
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		id := uuid.NewString()
		out.UploadID, out.URL = id, u+"&id="+id
		out.Headers = map[string]string{}
		if !c.omitCreateGuard {
			out.Headers["If-None-Match"] = "*"
		}
		if !c.omitContentType {
			out.Headers["Content-Type"] = req.ContentType
		}
		if !c.omitCacheControl && req.CacheControl != "" {
			out.Headers["Cache-Control"] = req.CacheControl
		}
		if req.ContentEncoding != "" {
			out.Headers["Content-Encoding"] = req.ContentEncoding
		}
		if !c.omitContentLanguage && req.ContentLanguage != "" {
			out.Headers["Content-Language"] = req.ContentLanguage
		}
		if req.ContentDisposition != "" {
			out.Headers["Content-Disposition"] = req.ContentDisposition
		}
		if !c.omitUserMetadata {
			for key, value := range req.Metadata {
				out.Headers["X-Amz-Meta-"+key] = value
			}
		}
		tags, err := objectstorage.EncodeObjectTags(req.Tags)
		if err != nil {
			return out, err
		}
		if tags != "" && !c.omitTags {
			out.Headers["X-Amz-Tagging"] = tags
		}
		c.attemptTags[id] = maps.Clone(req.Tags)
		c.attemptUserMetadata[id] = maps.Clone(req.Metadata)
		c.attemptMetadata[id] = api.ObjectHTTPMetadata{
			ContentType: req.ContentType, CacheControl: req.CacheControl, ContentDisposition: req.ContentDisposition,
			ContentEncoding: req.ContentEncoding, ContentLanguage: req.ContentLanguage,
		}
		c.receipts[id] = api.ObjectWriteReceipt{
			ID: id, BucketID: bucket, Key: req.Key, Bytes: *req.SizeBytes, Operation: "put", Status: "pending", ContentType: req.ContentType,
		}
	}
	return out, nil
}

func (c *backupRecoveryTestClient) GetObjectWriteReceipt(_ context.Context, _, _ string, id string) (api.ObjectWriteReceipt, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	receipt, ok := c.receipts[id]
	if !ok {
		return receipt, errors.New("unknown fixture receipt")
	}
	return receipt, nil
}

func newBackupRecoveryFixture(t *testing.T) (backupRecoveryTestSource, *backupRecoveryTestClient, bucketBackupRecoveryPlan) {
	t.Helper()
	id, older := uuid.NewString(), uuid.NewString()
	originalBucket, replacement := uuid.NewString(), uuid.NewString()
	client := newBackupRecoveryTestClient(t, replacement)
	source := make(backupRecoveryTestSource)
	manifest := bucketBackupManifest{
		Version: bucketBackupIncrementalVersion, ID: id, App: "demo", Bucket: originalBucket,
		Prefix: "docs/", PlanSHA256: strings.Repeat("0", 64),
	}
	for i, key := range []string{"docs/shared", "docs/competing", "docs/fresh", "docs/existing"} {
		bytes := []byte(key)
		entry := bucketBackupObject{
			Key: key, SHA256: bucketBackupDigest(bytes),
			Source: bucketSyncRemoteObject{SizeBytes: int64(len(bytes)), ETag: `"source"`},
		}
		if i == 0 {
			// Retention removed this owner's live manifest, while the newer
			// snapshot still refers directly to its original payload.
			entry.PayloadBackupID = older
			entry.ContentType = "application/vnd.gregale.archive"
			entry.CacheControl = "max-age=120"
			entry.ContentDisposition = `attachment; filename="original.bin"`
			entry.StoredHTTPMetadata = true
			entry.StoredEncodingAndLanguage = true
			entry.ContentLanguage = "en-US"
			entry.UserMetadata = map[string]string{"owner": "platform", "empty": ""}
			entry.Tags = map[string]string{"Team": "archive", "empty": ""}
		}
		manifest.Objects = append(manifest.Objects, entry)
		source[bucketBackupPayloadKey(id, entry)] = bytes
	}
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	source[bucketBackupManifestKey(id)] = data
	return source, client, bucketBackupRecoveryPlan{
		Version: 1, BackupID: id, ManifestSHA256: bucketBackupDigest(data),
		Backup: bucketBackupDestination{Endpoint: "https://offsite.example.test", Region: "test", Bucket: "backups"},
		Target: bucketBackupRecoveryTarget{APIBase: client.BaseURL(), App: "demo", Bucket: replacement},
	}
}

// Use an addressable version map with no current objects. All manifest and
// payload reads in this fixture must request the saved version.
type pinnedBackupRecoveryTestSource map[string]backupRecoveryTestSource

func (pinnedBackupRecoveryTestSource) Open(context.Context, string) (io.ReadCloser, error) {
	return nil, s3backup.ErrMissing
}

func (s pinnedBackupRecoveryTestSource) OpenVersion(ctx context.Context, key, version string) (io.ReadCloser, error) {
	return s[version].Open(ctx, key)
}

func TestBucketBackupRecoveryPreservesCompetingWritesAfterLostAcknowledgment(t *testing.T) {
	t.Run("unversioned", func(t *testing.T) { testBucketBackupRecoveryResume(t, false) })
	t.Run("versioned", func(t *testing.T) { testBucketBackupRecoveryResume(t, true) })
}

func testBucketBackupRecoveryResume(t *testing.T, versioned bool) {
	t.Helper()
	fixture, client, plan := newBackupRecoveryFixture(t)
	var source bucketBackupReader = fixture
	if versioned {
		key := bucketBackupManifestKey(plan.BackupID)
		var manifest bucketBackupManifest
		if err := json.Unmarshal(fixture[key], &manifest); err != nil {
			t.Fatal(err)
		}
		manifest.Version, manifest.Incremental = bucketBackupPinnedVersion, true
		versions := make(pinnedBackupRecoveryTestSource)
		for i := range manifest.Objects {
			object := &manifest.Objects[i]
			object.PayloadVersionID = uuid.NewString()
			payload := bucketBackupPayloadKey(plan.BackupID, *object)
			versions[object.PayloadVersionID] = backupRecoveryTestSource{payload: fixture[payload]}
		}
		data, err := json.Marshal(manifest)
		if err != nil {
			t.Fatal(err)
		}
		plan.ManifestSHA256, plan.ManifestVersionID = bucketBackupDigest(data), uuid.NewString()
		versions[plan.ManifestVersionID] = backupRecoveryTestSource{key: data}
		source = versions
	}
	client.objects["docs/existing"] = []byte("before review")
	client.loseResponseFor = "docs/shared"
	plan, err := planBackupRecovery(context.Background(), source, client, plan)
	if err != nil || len(plan.Entries) != 4 || plan.TotalBytes != 48 || plan.Entries[3].Action != "conflict" {
		t.Fatalf("unexpected backup recovery plan: %+v (%v)", plan, err)
	}
	path := filepath.Join(t.TempDir(), "recovery.json")
	if err := writeNewPrivateJSONFile(path, plan); err != nil {
		t.Fatal(err)
	}
	plan, digest, err := readBucketBackupRecoveryPlan(path)
	if err != nil {
		t.Fatal(err)
	}
	options := bucketBackupRecoveryOptions{
		State: filepath.Join(t.TempDir(), "state"), Scratch: t.TempDir(),
		MaxStagingBytes: 1024, Timeout: time.Minute,
	}
	report, err := applyBackupRecovery(context.Background(), source, client, plan, digest, options)
	if err != nil || len(report.Results) != 4 || report.Results[0].Status != "pending" ||
		report.Results[1].Status != "not_attempted" {
		t.Fatalf("the first apply did not leave a resumable interruption: %+v (%v)", report, err)
	}
	client.mu.Lock()
	client.objects["docs/competing"] = []byte("written after review")
	client.tags["docs/competing"] = map[string]string{"Team": "competitor"}
	client.mu.Unlock()

	options.Resume = true
	report, err = applyBackupRecovery(context.Background(), source, client, plan, digest, options)
	if err != nil || len(report.Results) != 4 || report.Results[0].Status != "verified" ||
		report.Results[1].Status != "conflict" || report.Results[2].Status != "restored" ||
		report.Results[3].Status != "conflict" {
		t.Fatalf("recovery did not reconcile the interrupted PUT and continue safely: %+v (%v)", report, err)
	}
	client.mu.Lock()
	if string(client.objects["docs/shared"]) != "docs/shared" || client.writes["docs/shared"] != 1 ||
		!maps.Equal(client.tags["docs/shared"], map[string]string{"Team": "archive", "empty": ""}) ||
		!maps.Equal(client.tags["docs/competing"], map[string]string{"Team": "competitor"}) ||
		!maps.Equal(client.userMetadata["docs/shared"], map[string]string{"owner": "platform", "empty": ""}) ||
		string(client.objects["docs/competing"]) != "written after review" || client.writes["docs/competing"] != 0 ||
		string(client.objects["docs/fresh"]) != "docs/fresh" || client.metadata["docs/fresh"].ContentType != uploadContentTypeFor("docs/fresh", "docs/fresh") ||
		string(client.objects["docs/existing"]) != "before review" {
		t.Error("recovery wrote over an existing object or failed to recover the incremental payload")
	}
	// A retry must detect metadata changes even when the bytes and ETag match.
	client.userMetadata["docs/shared"]["owner"] = "different"
	client.mu.Unlock()
	report, err = applyBackupRecovery(context.Background(), source, client, plan, digest, options)
	if err != nil || report.Results[0].Status != "conflict" || report.Results[2].Status != "verified" {
		t.Fatalf("retry did not recheck destination user metadata: %+v (%v)", report, err)
	}
	client.mu.Lock()
	client.userMetadata["docs/shared"]["owner"] = "platform"
	client.tags["docs/shared"]["Team"] = "changed"
	client.mu.Unlock()
	report, err = applyBackupRecovery(context.Background(), source, client, plan, digest, options)
	if err != nil || report.Results[0].Status != "conflict" || !strings.Contains(report.Results[0].Detail, "object tags") {
		t.Fatalf("retry did not recheck destination object tags: %+v (%v)", report, err)
	}
	client.mu.Lock()
	client.tags["docs/shared"]["Team"] = "archive"
	metadata := client.metadata["docs/shared"]
	metadata.ContentEncoding = "gzip"
	client.metadata["docs/shared"] = metadata
	client.mu.Unlock()
	report, err = applyBackupRecovery(context.Background(), source, client, plan, digest, options)
	if err != nil || report.Results[0].Status != "conflict" || !strings.Contains(report.Results[0].Detail, "Content-Encoding") {
		t.Fatalf("retry did not detect an encoding added to unchanged bytes: %+v (%v)", report, err)
	}
	if files, err := os.ReadDir(options.Scratch); err != nil || len(files) != 0 {
		t.Fatalf("recovery left staged objects: %v (%v)", files, err)
	}
}

func TestBucketBackupRecoveryRejectsUnguardedOrUnverifiedWrites(t *testing.T) {
	for _, scenario := range []string{"guard omitted", "content type omitted", "cache control omitted", "content language omitted", "legacy encoding API", "user metadata omitted", "tags omitted", "legacy tagging API", "legacy replacement API", "legacy user metadata API", "source payload corrupt", "unsupported multipart"} {
		t.Run(scenario, func(t *testing.T) {
			source, client, plan := newBackupRecoveryFixture(t)
			switch scenario {
			case "guard omitted":
				client.omitCreateGuard = true
			case "content type omitted":
				client.omitContentType = true
			case "cache control omitted":
				client.omitCacheControl = true
			case "content language omitted":
				client.omitContentLanguage = true
			case "legacy encoding API":
				client.legacyEncodingAPI = true
			case "user metadata omitted":
				client.omitUserMetadata = true
			case "tags omitted":
				client.omitTags = true
			case "legacy tagging API":
				client.legacyTagAPI = true
			case "legacy user metadata API":
				client.legacyUserMetadataAPI = true
			case "legacy replacement API":
				client.legacyMetadataAPI = true
			case "source payload corrupt":
				for key := range source {
					if strings.HasSuffix(key, "/"+bucketBackupDigest([]byte("docs/shared"))) {
						source[key] = []byte("mismatching payload")
					}
				}
			case "unsupported multipart":
				client.singlePutBytes = 1
			}
			plan, err := planBackupRecovery(context.Background(), source, client, plan)
			if scenario == "unsupported multipart" {
				if err == nil || !strings.Contains(err.Error(), "conditional multipart") {
					t.Fatalf("plan accepted an upload without the required multipart guard: %v", err)
				}
			} else if scenario == "legacy replacement API" {
				if err == nil || !strings.Contains(err.Error(), "cannot verify stored HTTP metadata") {
					t.Fatalf("plan accepted a replacement API without stored metadata: %v", err)
				}
			} else if scenario == "legacy tagging API" {
				if err == nil || !strings.Contains(err.Error(), "cannot verify stored object tags") {
					t.Fatalf("plan accepted a replacement API without tag verification: %v", err)
				}
			} else if scenario == "legacy encoding API" {
				if err == nil || !strings.Contains(err.Error(), "cannot verify Content-Encoding and Content-Language") {
					t.Fatalf("plan accepted a replacement API without encoding and language verification: %v", err)
				}
			} else if scenario == "legacy user metadata API" {
				if err == nil || !strings.Contains(err.Error(), "cannot verify stored user metadata") {
					t.Fatalf("plan accepted a replacement API without stored user metadata: %v", err)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				report, err := applyBackupRecovery(context.Background(), source, client, plan, strings.Repeat("0", 64),
					bucketBackupRecoveryOptions{State: filepath.Join(t.TempDir(), "state"), Scratch: t.TempDir(),
						MaxStagingBytes: 1024, Timeout: time.Minute})
				if err != nil || len(report.Results) == 0 || report.Results[0].Status != "failed" {
					t.Fatalf("recovery did not reject unsafe upload: %+v (%v)", report, err)
				}
			}
			if len(client.writes) != 0 {
				t.Fatal("recovery published a payload without all required checks")
			}
		})
	}
}

type backupRecoveryMultipartTypeClient struct {
	*backupRecoveryTestClient
	request api.CreateObjectMultipartUploadRequest
}

func (c *backupRecoveryMultipartTypeClient) CreateObjectMultipartUpload(_ context.Context, _, _ string,
	req api.CreateObjectMultipartUploadRequest,
) (api.ObjectMultipartUpload, error) {
	c.request = req
	return api.ObjectMultipartUpload{}, errors.New("stop after observing the multipart creation request")
}

func TestBucketBackupRecoverySetsMultipartHTTPMetadata(t *testing.T) {
	source, fixture, plan := newBackupRecoveryFixture(t)
	manifest, err := readBucketBackupManifest(t.Context(), source, plan.BackupID, plan.ManifestSHA256, "")
	if err != nil {
		t.Fatal(err)
	}
	client := &backupRecoveryMultipartTypeClient{backupRecoveryTestClient: fixture}
	fixture.singlePutBytes = 1
	catalog, err := client.ListObjectBuckets(t.Context(), plan.Target.App)
	if err != nil {
		t.Fatal(err)
	}
	catalog.Items[0].ConditionalMultipart = true
	object := manifest.Objects[0]
	scratch := t.TempDir()
	_, status, err := uploadReviewedBucketObject(t.Context(), readBackupRecoveryPayload(source, plan.BackupID), client, plan.Target, object, catalog,
		filepath.Join(t.TempDir(), "attempt.json"), bucketBackupRecoveryOptions{
			Scratch: scratch, MaxStagingBytes: 1024, run: bucketBackupRecoveryRun{ID: plan.BackupID},
		},
		bucketBackupRecoveryCheckpoint{}, "")
	if err == nil || status != "failed" || client.request.Key != object.Key ||
		client.request.ContentType != object.ContentType || client.request.CacheControl != object.CacheControl ||
		client.request.ContentDisposition != object.ContentDisposition || client.request.IfNoneMatch != "*" ||
		client.request.ResumeFingerprint != reviewedBucketMultipartFingerprint(plan.BackupID, object) ||
		client.request.ContentEncoding != object.ContentEncoding || client.request.ContentLanguage != object.ContentLanguage ||
		!maps.Equal(client.request.Metadata, object.UserMetadata) || !maps.Equal(client.request.Tags, object.Tags) {
		t.Fatalf("unexpected multipart recovery request: %+v (%s, %v)", client.request, status, err)
	}
}

func TestBucketBackupLoadsLegacyObjectCheckpoint(t *testing.T) {
	state := t.TempDir()
	digest := strings.Repeat("a", 64)
	if err := writeBucketSyncCheckpoint(filepath.Join(state, "legacy.json"), digest); err != nil {
		t.Fatal(err)
	}
	got, err := localBucketBackupCheckpoints(state).load(t.Context(), "legacy")
	if err != nil || got.SHA256 != digest || !got.bucketBackupMetadata.equal(bucketBackupMetadata{}) {
		t.Fatalf("read legacy backup checkpoint: %+v (%v)", got, err)
	}
}

type delayedBackupRecoveryReceipt struct {
	*backupRecoveryTestClient
	key     string
	payload []byte
}

func (c delayedBackupRecoveryReceipt) GetObjectWriteReceipt(ctx context.Context, app, bucket, id string) (api.ObjectWriteReceipt, error) {
	receipt, err := c.backupRecoveryTestClient.GetObjectWriteReceipt(ctx, app, bucket, id)
	if err != nil || receipt.Key != c.key {
		return receipt, err
	}
	c.mu.Lock()
	c.objects[c.key] = c.payload
	c.mu.Unlock()
	return receipt, nil
}
func TestBucketBackupRecoveryCompletionBetweenHeadAndReceipt(t *testing.T) {
	source, client, plan := newBackupRecoveryFixture(t)
	client.loseResponseFor = "docs/shared"
	plan, err := planBackupRecovery(t.Context(), source, client, plan)
	if err != nil {
		t.Fatal(err)
	}
	opts := bucketBackupRecoveryOptions{
		State: filepath.Join(t.TempDir(), "state"), Scratch: t.TempDir(),
		MaxStagingBytes: 1024, Timeout: time.Minute,
	}
	digest := strings.Repeat("a", 64)
	first, err := applyBackupRecovery(t.Context(), source, client, plan, digest, opts)
	if err != nil || first.Results[0].Status != "pending" {
		t.Fatalf("setup did not save the interrupted attempt: %+v %v", first, err)
	}
	// The previously admitted PUT becomes visible after the first head check.
	client.mu.Lock()
	payload := client.objects["docs/shared"]
	delete(client.objects, "docs/shared")
	client.mu.Unlock()
	opts.Resume = true
	resumed := delayedBackupRecoveryReceipt{backupRecoveryTestClient: client, key: "docs/shared", payload: payload}
	second, err := applyBackupRecovery(t.Context(), source, resumed, plan, digest, opts)
	if err != nil || second.Results[0].Status != "verified" {
		t.Fatalf("a completed, currently visible upload was reported as %q: %s (%v)",
			second.Results[0].Status, second.Results[0].Detail, err)
	}
}

type savedMultipartBackupRecoveryClient struct {
	*backupRecoveryTestClient
	upload api.ObjectMultipartUpload
}

func (c savedMultipartBackupRecoveryClient) GetObjectMultipartUpload(context.Context, string, string, string) (api.ObjectMultipartUpload, error) {
	return c.upload, nil
}

func TestBucketBackupRecoveryContinuesAfterAbortingWriteConflict(t *testing.T) {
	source, fixture, plan := newBackupRecoveryFixture(t)
	ctx := t.Context()
	plan, err := planBackupRecovery(ctx, source, fixture, plan)
	if err != nil {
		t.Fatal(err)
	}
	entry := plan.Entries[0]
	state := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(state, 0700); err != nil {
		t.Fatal(err)
	}
	digest := strings.Repeat("a", 64)
	if _, err := startBackupRecoveryCheckpoint(filepath.Join(state, "backup-recovery.json"), digest, false); err != nil {
		t.Fatal(err)
	}
	uploadID := uuid.NewString()
	path := filepath.Join(state, "recovery-"+bucketBackupDigest([]byte(entry.Key))+".json")
	if err := writeBucketSyncCheckpoint(path, bucketBackupRecoveryCheckpoint{UploadID: uploadID, Multipart: true}); err != nil {
		t.Fatal(err)
	}
	fixture.objects[entry.Key] = []byte("competing write")
	client := savedMultipartBackupRecoveryClient{backupRecoveryTestClient: fixture, upload: api.ObjectMultipartUpload{
		ID: uploadID, Key: entry.Key, SizeBytes: entry.SizeBytes, State: "aborting", CompletionErrorCode: "precondition_failed",
		IfNoneMatch: "*", ContentType: entry.ContentType, CacheControl: entry.CacheControl, ContentDisposition: entry.ContentDisposition,
		ContentEncoding: entry.ContentEncoding, ContentLanguage: entry.ContentLanguage, Metadata: entry.UserMetadata, Tags: entry.Tags,
	}}
	report, err := applyBackupRecovery(ctx, source, client, plan, digest, bucketBackupRecoveryOptions{
		State: state, Scratch: t.TempDir(), MaxStagingBytes: 1024, Timeout: time.Minute, Resume: true,
	})
	if err != nil || report.Results[0].Status != "conflict" || report.Results[1].Status != "restored" ||
		fixture.writes[entry.Key] != 0 {
		t.Fatalf("recorded conflict blocked recovery of later keys: %+v %v", report, err)
	}
}

type recoverySinglePutConflictClient struct {
	*backupRecoveryTestClient
	key      string
	response *httptest.Server
}

func (c recoverySinglePutConflictClient) SignBucketObject(ctx context.Context, app, bucket string, req api.ObjectSignRequest) (api.ObjectSignedRequest, error) {
	signed, err := c.backupRecoveryTestClient.SignBucketObject(ctx, app, bucket, req)
	if err == nil && req.Key == c.key && req.Method == http.MethodPut {
		signed.URL = c.response.URL + "/?" + url.Values{"id": {signed.UploadID}}.Encode()
	}
	return signed, err
}

func TestBucketBackupRecoverySinglePutConditionalConflict(t *testing.T) {
	for _, tc := range []struct {
		name, responseCode, receiptStatus, wantStatus, wantLater string
	}{
		{"settled", "ConditionalRequestConflict", "failed", "conflict", "restored"},
		{"unsettled", "ConditionalRequestConflict", "pending", "pending", "not_attempted"},
		{"other rejection", "OperationAborted", "failed", "pending", "not_attempted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source, fixture, plan := newBackupRecoveryFixture(t)
			ctx := t.Context()
			plan, err := planBackupRecovery(ctx, source, fixture, plan)
			if err != nil {
				t.Fatal(err)
			}
			response := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPut || r.Header.Get("If-None-Match") != "*" {
					t.Error("missing create-only PUT")
				}
				fixture.mu.Lock()
				id := r.URL.Query().Get("id")
				receipt := fixture.receipts[id]
				receipt.Status = tc.receiptStatus
				fixture.receipts[id] = receipt
				fixture.mu.Unlock()
				w.Header().Set("Content-Type", "application/xml")
				w.WriteHeader(http.StatusConflict)
				_, _ = io.WriteString(w, "<Error><Code>"+tc.responseCode+"</Code></Error>")
			}))
			defer response.Close()
			client := recoverySinglePutConflictClient{backupRecoveryTestClient: fixture, key: plan.Entries[0].Key, response: response}
			report, err := applyBackupRecovery(ctx, source, client, plan, strings.Repeat("a", 64), bucketBackupRecoveryOptions{
				State: filepath.Join(t.TempDir(), "state"), Scratch: t.TempDir(), MaxStagingBytes: 1024, Timeout: time.Minute,
			})
			if err != nil || report.Results[0].Status != tc.wantStatus || report.Results[1].Status != tc.wantLater {
				t.Fatalf("unexpected recovery outcome: %+v, %v", report.Results, err)
			}
		})
	}
}

func TestBucketBackupRecoveryRejectsImpossibleMultipartLayout(t *testing.T) {
	ctx := t.Context()
	source, client, plan := newBackupRecoveryFixture(t)
	client.singlePutBytes, client.maxPartBytes, client.conditionalMultipart = 1, 4, true

	if _, err := planBackupRecovery(ctx, source, client, plan); err == nil || !strings.Contains(err.Error(), "4 byte part limit") {
		t.Fatalf("expected planning to reject an impossible multipart upload: %v", err)
	}
	client.maxPartBytes = 4096 // One final part can be smaller than S3's minimum non-final part size.
	reviewed, err := planBackupRecovery(ctx, source, client, plan)
	if err != nil {
		t.Fatal(err)
	}

	// A limit may change after review. Apply must reject it before
	// opening a payload, creating scratch state, or admitting a write.
	client.maxPartBytes = 4
	stateParent := t.TempDir()
	state := filepath.Join(stateParent, "recovery-state")
	_, err = applyBackupRecovery(ctx, source, client, reviewed, strings.Repeat("a", 64), bucketBackupRecoveryOptions{
		State: state, Scratch: stateParent, MaxStagingBytes: 1024, Timeout: time.Minute,
	})
	if err == nil || !strings.Contains(err.Error(), "4 byte part limit") {
		t.Fatalf("expected apply to reject an impossible multipart upload: %v", err)
	}
	if _, err := os.Stat(state); !errors.Is(err, os.ErrNotExist) || len(client.writes) != 0 {
		t.Fatalf("apply changed state before validating the layout: writes=%v stat error=%v", client.writes, err)
	}
}

func TestBucketBackupRecoveryResumeUsesSavedAttemptAfterPartLimitChange(t *testing.T) {
	for _, checkpoint := range []string{"verified", "completed receipt", "no attempt"} {
		t.Run(checkpoint, func(t *testing.T) {
			ctx := t.Context()
			source, fixture, plan := newBackupRecoveryFixture(t)
			manifest, err := readBucketBackupManifest(ctx, source, plan.BackupID, plan.ManifestSHA256, "")
			if err != nil {
				t.Fatal(err)
			}
			var previous, next bucketBackupObject
			for _, object := range manifest.Objects {
				switch object.Key {
				case "docs/competing":
					previous = object
				case "docs/fresh":
					next = object
				}
			}
			manifest.Objects = []bucketBackupObject{previous, next}
			manifestData, err := json.Marshal(manifest)
			if err != nil {
				t.Fatal(err)
			}
			source[bucketBackupManifestKey(plan.BackupID)] = manifestData
			plan.ManifestSHA256 = bucketBackupDigest(manifestData)

			fixture.singlePutBytes, fixture.maxPartBytes, fixture.conditionalMultipart = next.Source.SizeBytes, 4096, true
			plan, err = planBackupRecovery(ctx, source, fixture, plan)
			if err != nil {
				t.Fatal(err)
			}
			// Recovery state must be private, like the CLI creates it.
			state := filepath.Join(t.TempDir(), "state")
			if err := os.Mkdir(state, 0o700); err != nil {
				t.Fatal(err)
			}
			digest := strings.Repeat("a", 64)
			run, err := startBackupRecoveryCheckpoint(filepath.Join(state, "backup-recovery.json"), digest, false)
			if err != nil {
				t.Fatal(err)
			}

			var client bucketBackupRecoveryClient = fixture
			if checkpoint != "no attempt" {
				data := source[bucketBackupPayloadKey(plan.BackupID, previous)]
				fixture.objects[previous.Key] = data
				upload := api.ObjectMultipartUpload{
					ID: uuid.NewString(), Key: previous.Key, SizeBytes: previous.Source.SizeBytes,
					State: "completed", ETag: backupRecoveryTestETag(data), IfNoneMatch: "*",
					ResumeFingerprint: reviewedBucketMultipartFingerprint(run.ID, previous),
				}
				saved := bucketBackupRecoveryCheckpoint{UploadID: upload.ID, Multipart: true}
				if checkpoint == "verified" {
					saved.ETag, saved.Verified = upload.ETag, true
				} else {
					client = savedMultipartBackupRecoveryClient{backupRecoveryTestClient: fixture, upload: upload}
				}
				path := filepath.Join(state, "recovery-"+bucketBackupDigest([]byte(previous.Key))+".json")
				if err := writeBucketSyncCheckpoint(path, saved); err != nil {
					t.Fatal(err)
				}
			}
			fixture.maxPartBytes = 4
			report, err := applyBackupRecovery(ctx, source, client, plan, digest, bucketBackupRecoveryOptions{
				State: state, Resume: true, Scratch: t.TempDir(), MaxStagingBytes: 1024, Timeout: time.Minute,
			})
			if err != nil || len(report.Results) != 2 || fixture.writes[previous.Key] != 0 {
				t.Fatalf("unexpected resume result: %+v, %v, writes=%v", report, err, fixture.writes)
			}
			if checkpoint == "no attempt" {
				if report.Results[0].Status != "failed" || !strings.Contains(report.Results[0].Detail, "4 byte part limit") ||
					report.Results[1].Status != "not_attempted" {
					t.Fatalf("a fresh upload must still honor the current part limit: %+v", report)
				}
				return
			}
			if report.Results[0].Status != "verified" || report.Results[1].Status != "restored" || fixture.writes[next.Key] != 1 {
				t.Fatalf("resume should reconcile the old upload and continue with the next key: %+v, writes=%v", report, fixture.writes)
			}
		})
	}
}
