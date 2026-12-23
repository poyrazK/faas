package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

const copyTestPartSize = 5 << 20

type bucketCopyTestClient struct {
	*backupRecoveryTestClient
	sourceID    string
	source      *httptest.Server
	uploads     *httptest.Server
	sourceBytes map[string][]byte
	sourceTags  atomic.Bool
	interrupt   atomic.Bool
	partMu      sync.Mutex
	session     api.ObjectMultipartUpload
	parts       map[int32][]byte
	partPuts    map[int32]int
	initiations int
}

func newBucketCopyTestClient(t *testing.T) *bucketCopyTestClient {
	t.Helper()
	c := &bucketCopyTestClient{
		backupRecoveryTestClient: newBackupRecoveryTestClient(t, uuid.NewString()),
		sourceID:                 uuid.NewString(), parts: map[int32][]byte{}, partPuts: map[int32]int{},
		sourceBytes: map[string][]byte{
			"docs/a-multipart":       bytes.Repeat([]byte{'a'}, copyTestPartSize+10),
			"docs/b-competing":       []byte("source value"),
			"docs/c-tag-change":      []byte("same bytes"),
			"docs/d-single":          []byte("small source"),
			"docs/e-review-conflict": []byte("source value"),
		},
	}
	c.source = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, found := c.sourceBytes[r.URL.Query().Get("key")]
		if r.Method != http.MethodGet || !found || r.Header.Get("Authorization") != "" || r.Header.Get("Accept-Encoding") != "identity" {
			t.Errorf("unexpected source capability request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		etag := backupRecoveryTestETag(data)
		if r.Header.Get("If-Match") != etag {
			w.WriteHeader(http.StatusPreconditionFailed)
			return
		}
		w.Header().Set("ETag", etag)
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		_, _ = w.Write(data)
	}))
	c.uploads = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		number, err := strconv.Atoi(r.URL.Query().Get("part"))
		body, readErr := io.ReadAll(r.Body)
		c.partMu.Lock()
		defer c.partMu.Unlock()
		if r.Method != http.MethodPut || err != nil || readErr != nil || number < 1 || number > int(c.session.PartCount) {
			t.Error("unexpected multipart capability request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		c.parts[int32(number)] = body
		c.partPuts[int32(number)]++
		w.Header().Set("ETag", backupRecoveryTestETag(body))
	}))
	t.Cleanup(c.source.Close)
	t.Cleanup(c.uploads.Close)
	c.objects["docs/e-review-conflict"] = []byte("occupied at review")
	c.interrupt.Store(true)
	return c
}

func (c *bucketCopyTestClient) ListBucketObjects(_ context.Context, app, id, prefix, cursor string, _ int) (api.BucketObjectPage, error) {
	if app != "source" || id != c.sourceID || prefix != "docs/" || cursor != "" {
		return api.BucketObjectPage{}, errors.New("unexpected copy source listing")
	}
	var page api.BucketObjectPage
	for key, data := range c.sourceBytes {
		page.Items = append(page.Items, api.BucketObject{Key: key, ETag: backupRecoveryTestETag(data), SizeBytes: int64(len(data))})
	}
	slices.SortFunc(page.Items, func(a, b api.BucketObject) int { return strings.Compare(a.Key, b.Key) })
	return page, nil
}

func (c *bucketCopyTestClient) ListObjectBuckets(ctx context.Context, app string) (api.ObjectBucketList, error) {
	catalog, err := c.backupRecoveryTestClient.ListObjectBuckets(ctx, app)
	catalog.MaxUploadBytes, catalog.MaxPartBytes = 32<<20, copyTestPartSize
	catalog.Items[0].ConditionalMultipart = true
	return catalog, err
}

func (c *bucketCopyTestClient) BatchBucketObjectSyncHeadWithTags(ctx context.Context, app, bucket string,
	request api.ObjectSyncHeadBatchRequest, scope api.ObjectSyncHeadTagScope,
) (api.ObjectSyncHeadBatch, error) {
	if bucket != c.sourceID {
		return c.backupRecoveryTestClient.BatchBucketObjectSyncHeadWithTags(ctx, app, bucket, request, scope)
	}
	response := api.ObjectSyncHeadBatch{
		HTTPMetadataSupported: true, UserMetadataSupported: true, TagsSupported: true, EncodingAndLanguageSupported: true,
	}
	for _, entry := range request.Entries {
		data, ok := c.sourceBytes[entry.Key]
		if !ok || scope != api.ObjectSyncHeadCurrentTags {
			return response, errors.New("unexpected source metadata request")
		}
		size := int64(len(data))
		tag := "reviewed"
		if entry.Key == "docs/c-tag-change" && c.sourceTags.Load() {
			tag = "changed"
		}
		response.Entries = append(response.Entries, api.ObjectSyncHeadResult{
			ObjectSyncHeadTarget: entry, Status: api.ObjectSyncHeadObserved,
			ETag: backupRecoveryTestETag(data), SizeBytes: &size,
			HTTPMetadata: &api.ObjectHTTPMetadata{
				ContentType: "application/octet-stream", CacheControl: "private, max-age=60",
				ContentDisposition: "inline", ContentLanguage: "en-US",
			},
			UserMetadata: map[string]string{"team": "storage"},
			Tags:         map[string]string{"stage": tag},
		})
	}
	return response, nil
}

func (c *bucketCopyTestClient) SignBucketObject(ctx context.Context, app, bucket string, request api.ObjectSignRequest) (api.ObjectSignedRequest, error) {
	if bucket != c.sourceID {
		return c.backupRecoveryTestClient.SignBucketObject(ctx, app, bucket, request)
	}
	if !request.ValidSignedConditionalRead() {
		return api.ObjectSignedRequest{}, errors.New("copy source must use a conditional read")
	}
	location := c.source.URL + "/?" + url.Values{"key": {request.Key}}.Encode()
	return api.ObjectSignedRequest{Method: request.Method, URL: location, ExpiresAt: time.Now().Add(time.Minute),
		Headers: map[string]string{"If-Match": request.IfMatch}}, nil
}

func (c *bucketCopyTestClient) CreateObjectMultipartUpload(_ context.Context, _, bucket string,
	req api.CreateObjectMultipartUploadRequest,
) (api.ObjectMultipartUpload, error) {
	c.partMu.Lock()
	defer c.partMu.Unlock()
	if bucket != c.bucket || req.IfNoneMatch != "*" || req.IfMatch != "" ||
		req.ResumeFingerprint == "" || !api.ValidObjectMultipartResumeFingerprint(req.ResumeFingerprint) {
		return api.ObjectMultipartUpload{}, errors.New("unexpected or unbound multipart creation")
	}
	if c.session.ID != "" {
		if c.session.ResumeFingerprint != req.ResumeFingerprint {
			return api.ObjectMultipartUpload{}, &api.APIError{Problem: *api.NewProblem(
				http.StatusConflict, "object_multipart_resume_mismatch", "Conflict", "A different copy owns this upload.")}
		}
		return c.session, nil
	}
	c.initiations++
	c.session = api.ObjectMultipartUpload{
		ID: uuid.NewString(), Key: req.Key, SizeBytes: req.SizeBytes, PartSizeBytes: copyTestPartSize,
		PartCount: int32((req.SizeBytes-1)/copyTestPartSize + 1), State: "active", ExpiresAt: time.Now().Add(time.Hour),
		ContentType: req.ContentType, CacheControl: req.CacheControl, ContentDisposition: req.ContentDisposition,
		ContentEncoding: req.ContentEncoding, ContentLanguage: req.ContentLanguage,
		Metadata: req.Metadata, Tags: req.Tags, IfNoneMatch: req.IfNoneMatch, IfMatch: req.IfMatch,
		ResumeFingerprint: req.ResumeFingerprint,
	}
	return c.session, nil
}

func (c *bucketCopyTestClient) GetObjectMultipartUpload(_ context.Context, _, bucket, id string) (api.ObjectMultipartUpload, error) {
	c.partMu.Lock()
	defer c.partMu.Unlock()
	if c.session.ID != id || c.bucket != bucket {
		return api.ObjectMultipartUpload{}, errors.New("unexpected multipart receipt")
	}
	return c.session, nil
}

func (c *bucketCopyTestClient) SignObjectMultipartPart(ctx context.Context, _, bucket, id string, number int,
	_ api.ObjectMultipartPartSignRequest,
) (api.ObjectSignedRequest, error) {
	if _, err := c.GetObjectMultipartUpload(ctx, "", bucket, id); err != nil {
		return api.ObjectSignedRequest{}, err
	}
	if number == 2 && c.interrupt.Swap(false) {
		return api.ObjectSignedRequest{}, errors.New("worker stopped before uploading the second part")
	}
	return api.ObjectSignedRequest{Method: http.MethodPut, URL: c.uploads.URL + "/?part=" + strconv.Itoa(number),
		ExpiresAt: time.Now().Add(time.Minute)}, nil
}

func (c *bucketCopyTestClient) ListObjectMultipartParts(_ context.Context, _, bucket, id string, marker, _ int) (api.ObjectMultipartPartList, error) {
	c.partMu.Lock()
	defer c.partMu.Unlock()
	if c.session.ID != id || c.bucket != bucket || marker != 0 {
		return api.ObjectMultipartPartList{}, errors.New("unexpected multipart part inventory")
	}
	result := api.ObjectMultipartPartList{Items: []api.ObjectMultipartPart{}}
	for part := int32(1); part <= c.session.PartCount; part++ {
		if data, exists := c.parts[part]; exists {
			result.Items = append(result.Items, api.ObjectMultipartPart{
				PartNumber: part, ETag: backupRecoveryTestETag(data), SizeBytes: int64(len(data)),
			})
		}
	}
	return result, nil
}

func (c *bucketCopyTestClient) CompleteObjectMultipartUpload(_ context.Context, _, bucket, id string,
	req api.CompleteObjectMultipartUploadRequest,
) (api.ObjectMultipartUpload, error) {
	c.partMu.Lock()
	defer c.partMu.Unlock()
	c.mu.Lock()
	defer c.mu.Unlock()
	u := &c.session
	if u.ID != id || c.bucket != bucket || len(req.Parts) != int(u.PartCount) || u.IfNoneMatch != "*" {
		return api.ObjectMultipartUpload{}, errors.New("unexpected multipart completion")
	}
	if _, exists := c.objects[u.Key]; exists {
		return api.ObjectMultipartUpload{}, &api.APIError{Problem: api.Problem{Status: http.StatusPreconditionFailed, Code: "object_storage_precondition_failed"}}
	}
	var whole []byte
	for i, part := range req.Parts {
		data := c.parts[int32(i+1)]
		if part.PartNumber != int32(i+1) || part.ETag != backupRecoveryTestETag(data) {
			return api.ObjectMultipartUpload{}, errors.New("unverified multipart completion")
		}
		whole = append(whole, data...)
	}
	c.objects[u.Key] = whole
	c.metadata[u.Key] = api.ObjectHTTPMetadata{
		ContentType: u.ContentType, CacheControl: u.CacheControl, ContentDisposition: u.ContentDisposition,
		ContentEncoding: u.ContentEncoding, ContentLanguage: u.ContentLanguage,
	}
	c.userMetadata[u.Key], c.tags[u.Key] = u.Metadata, u.Tags
	u.State, u.ETag = "completed", backupRecoveryTestETag(whole)
	return *u, nil
}

func TestBucketCopyResumesMultipartAcrossWorkersAndPreservesConflicts(t *testing.T) {
	client := newBucketCopyTestClient(t)
	ctx := t.Context()
	plan, err := planBucketCopy(ctx, client, bucketCopyPlan{
		Version: 1, Prefix: "docs/",
		Source: bucketBackupRecoveryTarget{APIBase: client.BaseURL(), App: "source", Bucket: client.sourceID},
		Target: bucketBackupRecoveryTarget{APIBase: client.BaseURL(), App: "target", Bucket: client.bucket},
	})
	if err != nil || len(plan.Entries) != 5 || plan.Entries[4].Action != "conflict" {
		t.Fatalf("unexpected copy plan: %v, %d objects", err, len(plan.Entries))
	}
	planPath := filepath.Join(t.TempDir(), "copy.json")
	if err := writeNewPrivateJSONFile(planPath, plan); err != nil {
		t.Fatal(err)
	}
	plan, digest, err := readBucketCopyPlan(planPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAAS_CAPABILITY_FLAGS_RELEASE_ALL", "1")
	t.Cleanup(resetCapabilityView)
	var stderr bytes.Buffer
	oldStderr := osStderr
	osStderr = &stderr
	badDigest := run([]string{"bucket", "copy", "apply", planPath, "--confirm", "--plan-sha256", strings.Repeat("0", 64), "--state", t.TempDir()})
	osStderr = oldStderr
	if badDigest == 0 || !strings.Contains(stderr.String(), "plan file does not match the reviewed SHA-256") {
		t.Fatalf("CLI accepted a different plan digest: %d %s", badDigest, stderr.String())
	}
	options := bucketBackupRecoveryOptions{State: filepath.Join(t.TempDir(), "state"), Scratch: t.TempDir(), MaxStagingBytes: 16 << 20, Timeout: time.Minute}
	first, err := applyBucketCopy(ctx, client, plan, digest, options)
	if err != nil || first.Results[0].Status != "pending" || first.Results[1].Status != "not_attempted" {
		t.Fatalf("interrupted copy: %+v (%v)", first, err)
	}
	oldWorker := options.State
	options.State, options.Scratch, options.Resume = filepath.Join(t.TempDir(), "state"), t.TempDir(), true
	if err := os.Mkdir(options.State, 0700); err != nil {
		t.Fatal(err)
	}
	checkpoints, err := os.ReadDir(oldWorker)
	if err != nil {
		t.Fatal(err)
	}
	for _, checkpoint := range checkpoints {
		if !strings.HasSuffix(checkpoint.Name(), ".json") {
			continue
		}
		oldFile := filepath.Join(oldWorker, checkpoint.Name())
		data, err := os.ReadFile(oldFile)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(options.State, checkpoint.Name()), data, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(oldFile); err != nil {
			t.Fatal(err)
		}
	}
	client.mu.Lock()
	client.objects["docs/b-competing"] = []byte("competing writer")
	client.mu.Unlock()
	client.sourceTags.Store(true)
	last, err := applyBucketCopy(ctx, client, plan, digest, options)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"copied", "conflict", "conflict", "copied", "conflict"}
	for i, row := range last.Results {
		if row.Status != want[i] {
			t.Errorf("copy result for %q = %q, want %q (detail: %s)", row.Key, row.Status, want[i], row.Detail)
		}
	}
	client.partMu.Lock()
	defer client.partMu.Unlock()
	client.mu.Lock()
	defer client.mu.Unlock()
	if client.initiations != 1 || client.partPuts[1] != 1 || client.partPuts[2] != 1 ||
		!bytes.Equal(client.objects["docs/a-multipart"], client.sourceBytes["docs/a-multipart"]) ||
		string(client.objects["docs/b-competing"]) != "competing writer" ||
		string(client.objects["docs/e-review-conflict"]) != "occupied at review" ||
		client.tags["docs/a-multipart"]["stage"] != "reviewed" || client.tags["docs/d-single"]["stage"] != "reviewed" {
		t.Fatalf("copy lost bytes, metadata, or checkpoint progress: %v", client.partPuts)
	}
}

func TestBucketCopyDoesNotReuseAnotherRunsMultipartSession(t *testing.T) {
	client := newBucketCopyTestClient(t)
	ctx := t.Context()
	const key = "docs/a-multipart"
	for other := range client.sourceBytes {
		if other != key {
			delete(client.sourceBytes, other)
		}
	}
	plan, err := planBucketCopy(ctx, client, bucketCopyPlan{
		Version: 1, Prefix: "docs/",
		Source: bucketBackupRecoveryTarget{APIBase: client.BaseURL(), App: "source", Bucket: client.sourceID},
		Target: bucketBackupRecoveryTarget{APIBase: client.BaseURL(), App: "target", Bucket: client.bucket},
	})
	if err != nil || len(plan.Entries) != 1 {
		t.Fatalf("plan setup: %+v %v", plan, err)
	}
	digest := strings.Repeat("a", 64)
	options := bucketBackupRecoveryOptions{State: filepath.Join(t.TempDir(), "state"), Scratch: t.TempDir(), MaxStagingBytes: 16 << 20, Timeout: time.Minute}
	first, err := applyBucketCopy(ctx, client, plan, digest, options)
	if err != nil || first.Results[0].Status != "pending" {
		t.Fatalf("first copy did not leave an incomplete upload: %+v %v", first, err)
	}

	// Even the same plan started in another state directory is a different run.
	other := options
	other.State = filepath.Join(t.TempDir(), "state")
	second, err := applyBucketCopy(ctx, client, plan, digest, other)
	if err != nil || second.Results[0].Status != "conflict" || client.initiations != 1 ||
		client.partPuts[1] != 1 || client.partPuts[2] != 0 {
		t.Fatalf("independent copy reused the active upload: %+v %v; puts %v", second, err, client.partPuts)
	}

	options.Resume = true
	resumed, err := applyBucketCopy(ctx, client, plan, digest, options)
	if err != nil || resumed.Results[0].Status != "copied" || client.initiations != 1 ||
		client.partPuts[1] != 1 || client.partPuts[2] != 1 {
		t.Fatalf("original copy did not resume its upload: %+v %v; puts %v", resumed, err, client.partPuts)
	}
}

type bucketCopyStagingTestClient struct {
	*bucketCopyTestClient
	state string
}

func (c *bucketCopyStagingTestClient) SignObjectMultipartPart(ctx context.Context, app, bucket, id string, number int,
	req api.ObjectMultipartPartSignRequest,
) (api.ObjectSignedRequest, error) {
	if number == 1 {
		path, err := bucketUploadCheckpointPathIn(c.BaseURL(), id, c.state)
		if err != nil {
			return api.ObjectSignedRequest{}, err
		}
		if _, err := os.Stat(path + ".part-1"); !errors.Is(err, os.ErrNotExist) {
			return api.ObjectSignedRequest{}, errors.New("multipart copy stages a second copy of the part")
		}
	}
	return c.bucketCopyTestClient.SignObjectMultipartPart(ctx, app, bucket, id, number, req)
}

func TestBucketCopyMultipartFitsObjectStagingBudget(t *testing.T) {
	fixture := newBucketCopyTestClient(t)
	ctx := t.Context()
	const key = "docs/a-multipart"
	for other := range fixture.sourceBytes {
		if other != key {
			delete(fixture.sourceBytes, other)
		}
	}
	fixture.interrupt.Store(false)
	state := filepath.Join(t.TempDir(), "state")
	client := &bucketCopyStagingTestClient{bucketCopyTestClient: fixture, state: state}
	plan, err := planBucketCopy(ctx, client, bucketCopyPlan{
		Version: 1, Prefix: "docs/",
		Source: bucketBackupRecoveryTarget{APIBase: client.BaseURL(), App: "source", Bucket: client.sourceID},
		Target: bucketBackupRecoveryTarget{APIBase: client.BaseURL(), App: "target", Bucket: client.bucket},
	})
	if err != nil || len(plan.Entries) != 1 {
		t.Fatalf("plan: %v (%+v)", err, plan)
	}
	maxStaged := plan.Entries[0].SizeBytes
	report, err := applyBucketCopy(ctx, client, plan, strings.Repeat("a", 64), bucketBackupRecoveryOptions{
		State: state, Scratch: t.TempDir(), MaxStagingBytes: maxStaged, Timeout: time.Minute,
	})
	if err != nil || report.Results[0].Status != "copied" ||
		client.partPuts[1] != 1 || client.partPuts[2] != 1 || !bytes.Equal(client.objects[key], fixture.sourceBytes[key]) {
		t.Fatalf("multipart copy failed within the staging budget: %+v, %v", report, err)
	}
}
