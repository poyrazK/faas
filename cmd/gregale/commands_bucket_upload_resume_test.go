package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

type bucketResumeFixture struct {
	transferFixture
	mu              sync.Mutex
	providerParts   map[int32][]byte
	writes          []int
	creates         int
	reads           int
	lists           int
	completes       int
	failSign        int
	lostPart        int
	lostComplete    bool
	pendingComplete bool
	pages           []api.ObjectMultipartPartList
	listErr         error
	onSign          func(int)
}

func (c *bucketResumeFixture) GetObjectMultipartUpload(context.Context, string, string, string) (api.ObjectMultipartUpload, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.reads++
	return c.session, nil
}

func (c *bucketResumeFixture) CreateObjectMultipartUpload(ctx context.Context, app, bucket string, req api.CreateObjectMultipartUploadRequest) (api.ObjectMultipartUpload, error) {
	c.creates++
	created, err := c.transferFixture.CreateObjectMultipartUpload(ctx, app, bucket, req)
	if err == nil {
		created.Metadata = maps.Clone(req.Metadata)
		c.session.Metadata = created.Metadata
		created.Tags = maps.Clone(req.Tags)
		c.session.Tags = created.Tags
		created.ContentEncoding, created.ContentLanguage = req.ContentEncoding, req.ContentLanguage
		c.session.ContentEncoding, c.session.ContentLanguage = req.ContentEncoding, req.ContentLanguage
	}
	return created, err
}

func (c *bucketResumeFixture) ListObjectMultipartParts(_ context.Context, _, _, _ string, marker, _ int) (api.ObjectMultipartPartList, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lists++
	if c.listErr != nil {
		return api.ObjectMultipartPartList{}, c.listErr
	}
	if c.pages != nil {
		if len(c.pages) == 0 {
			return api.ObjectMultipartPartList{}, errors.New("unexpected extra page")
		}
		page := c.pages[0]
		c.pages = c.pages[1:]
		return page, nil
	}
	// Deliberately return one part per page to exercise reconstruction.
	for part := int32(marker + 1); part <= c.session.PartCount; part++ {
		if body, exists := c.providerParts[part]; exists {
			next := int32(0)
			for p := part + 1; p <= c.session.PartCount; p++ {
				if _, exists := c.providerParts[p]; exists {
					next = part
				}
			}
			return api.ObjectMultipartPartList{Items: []api.ObjectMultipartPart{{PartNumber: part, ETag: fmt.Sprintf(`"part-%d"`, part), SizeBytes: int64(len(body))}}, NextPartNumberMarker: next}, nil
		}
	}
	return api.ObjectMultipartPartList{Items: []api.ObjectMultipartPart{}}, nil
}

func (c *bucketResumeFixture) SignObjectMultipartPart(ctx context.Context, app, bucket, upload string, part int, req api.ObjectMultipartPartSignRequest) (api.ObjectSignedRequest, error) {
	if c.onSign != nil {
		c.onSign(part)
	}
	if part == c.failSign {
		c.failSign = 0
		return api.ObjectSignedRequest{}, errors.New("signing interrupted")
	}
	signed, err := c.transferFixture.SignObjectMultipartPart(ctx, app, bucket, upload, part, req)
	signed.URL += "?part=" + strconv.Itoa(part)
	return signed, err
}

func (c *bucketResumeFixture) CompleteObjectMultipartUpload(_ context.Context, _, _, _ string, req api.CompleteObjectMultipartUploadRequest) (api.ObjectMultipartUpload, error) {
	c.completes++
	if c.pendingComplete {
		c.pendingComplete = false
		c.session.State = "completing"
		c.parts = req.Parts
		return api.ObjectMultipartUpload{}, errors.New("completion journal pending")
	}
	c.parts = req.Parts
	c.session.State, c.session.ETag = "completed", `"completed"`
	if c.lostComplete {
		c.lostComplete = false
		return api.ObjectMultipartUpload{}, errors.New("completion response lost")
	}
	return c.session, nil
}

func newBucketResumeFixture(t *testing.T) (*bucketResumeFixture, bucketTransferOptions) {
	t.Helper()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	source := filepath.Join(t.TempDir(), "source")
	if err := os.WriteFile(source, []byte("abcdefg"), 0600); err != nil {
		t.Fatal(err)
	}
	c := &bucketResumeFixture{providerParts: make(map[int32][]byte)}
	c.session = api.ObjectMultipartUpload{ID: uuid.NewString(), Key: "世界 +%", SizeBytes: 7, PartSizeBytes: 3, PartCount: 3, ContentType: "text/plain", State: "active", ExpiresAt: time.Now().Add(time.Hour), VersionID: uuid.NewString()}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.mu.Lock()
		defer c.mu.Unlock()
		part, _ := strconv.Atoi(r.URL.Query().Get("part"))
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		c.providerParts[int32(part)] = body
		c.writes = append(c.writes, part)
		if c.lostPart == part {
			c.lostPart = 0
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.Close()
			}
			return
		}
		w.Header().Set("ETag", fmt.Sprintf(`"part-%d"`, part))
	}))
	t.Cleanup(server.Close)
	c.url = server.URL
	return c, bucketTransferOptions{action: "upload", app: "demo", bucket: uuid.NewString(), key: c.session.Key, path: source, contentType: c.session.ContentType}
}

// adr: 688
func TestBucketUploadResumeAfterInterruption(t *testing.T) {
	for _, scenario := range []string{"before part", "lost part acknowledgment", "lost completion acknowledgment"} {
		t.Run(scenario, func(t *testing.T) {
			c, o := newBucketResumeFixture(t)
			o.userMetadata = map[string]string{"owner": "platform", "empty": ""}
			o.contentEncoding, o.contentLanguage, o.encodingAndLanguageSet = "identity", "en-US", true
			o.tags = map[string]string{"Team": "archive", "empty": ""}
			switch scenario {
			case "before part":
				c.failSign = 2
			case "lost part acknowledgment":
				c.lostPart = 2
			case "lost completion acknowledgment":
				c.lostComplete = true
			}
			pending, err := runBucketTransfer(t.Context(), c, o)
			if err == nil || pending.Status != "pending" || pending.UploadID != c.session.ID {
				t.Fatal(pending, err)
			}
			o.resumeID = pending.UploadID
			if !maps.Equal(c.session.Metadata, o.userMetadata) || !maps.Equal(c.session.Tags, o.tags) {
				t.Fatal("multipart session lost the requested user metadata", c.session.Metadata)
			}
			// A fresh client/process retains no in-memory completion parts.
			c.parts = nil
			result, err := runBucketTransfer(t.Context(), c, o)
			if err != nil || result.Status != "completed" || result.UploadID != pending.UploadID || result.VersionID != c.session.VersionID || c.creates != 1 || c.completes != 1 {
				t.Fatal(result, err, c.creates, c.completes)
			}
			want := []int{1, 2, 3}
			if scenario == "lost part acknowledgment" {
				want = []int{1, 2, 2, 3}
			}
			if !reflect.DeepEqual(c.writes, want) {
				t.Fatal("acknowledged parts repeated", c.writes, want)
			}
			payload := bytes.Join([][]byte{c.providerParts[1], c.providerParts[2], c.providerParts[3]}, nil)
			if string(payload) != "abcdefg" {
				t.Fatal("resumed object mixed source bytes", string(payload))
			}
			before := len(c.writes)
			if _, err = runBucketTransfer(t.Context(), c, o); err != nil || len(c.writes) != before || c.completes != 1 {
				t.Fatal("terminal replay mutated the provider", err)
			}
		})
	}
}

type legacyReviewedMultipartClient struct {
	*bucketResumeFixture
}

func (c legacyReviewedMultipartClient) CreateObjectMultipartUpload(ctx context.Context, app, bucket string, req api.CreateObjectMultipartUploadRequest) (api.ObjectMultipartUpload, error) {
	if req.ResumeFingerprint != "" {
		return api.ObjectMultipartUpload{}, &api.APIError{Problem: *api.NewProblem(
			http.StatusConflict, "object_multipart_resume_mismatch", "Conflict", "An unbound upload already exists.")}
	}
	return c.bucketResumeFixture.CreateObjectMultipartUpload(ctx, app, bucket, req)
}

func TestReviewedMultipartUploadRecoversInitialCheckpoint(t *testing.T) {
	for _, scenario := range []struct {
		name      string
		portable  bool
		attempted bool
		legacy    bool
	}{
		{name: "backup recovery"},
		{name: "bucket copy", portable: true},
		{name: "legacy recovery with a saved inner checkpoint", portable: true, legacy: true},
		{name: "reject an upload that already attempted a part", attempted: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			client, options := newBucketResumeFixture(t)
			options.conditions = api.ObjectWriteConditions{IfNoneMatch: "*"}
			client.session.IfNoneMatch = "*"
			if scenario.portable {
				options.multipartCheckpointDir = t.TempDir()
			}
			interrupted := errors.New("recovery checkpoint was not saved")
			options.beforeUpload = func(string, bool) error { return interrupted }
			file, err := os.Open(options.path) //nolint:forbidigo // test reads the file it just wrote under t.TempDir()
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()

			const size = 7
			first, err := uploadBucketMultipart(t.Context(), client, options, file, size)
			if !errors.Is(err, interrupted) || first.UploadID != client.session.ID || len(client.writes) != 0 {
				t.Fatalf("interruption did not leave only the multipart checkpoint: %+v, %v", first, err)
			}
			if scenario.attempted {
				path, err := bucketUploadCheckpointPathIn(client.BaseURL(), first.UploadID, options.multipartCheckpointDir)
				if err != nil {
					t.Fatal(err)
				}
				checkpoint, err := loadBucketUploadCheckpoint(path)
				if err != nil {
					t.Fatal(err)
				}
				checkpoint.Parts[0].Attempted = true
				if err := saveBucketUploadCheckpoint(path, checkpoint); err != nil {
					t.Fatal(err)
				}
			}
			savedID := ""
			options.beforeUpload = func(id string, multipart bool) error {
				if !multipart || len(client.writes) != 0 {
					t.Fatal("checkpoint must be saved before the first part is uploaded")
				}
				savedID = id
				return nil
			}
			var uploader bucketTransferClient = client
			if scenario.legacy {
				uploader = legacyReviewedMultipartClient{client}
				options.multipartResumeFingerprint = strings.Repeat("a", 64)
				if _, err := uploadBucketMultipart(t.Context(), uploader, options, file, size); !bucketMultipartResumeMismatch(err) {
					t.Fatalf("a new run should not adopt the legacy session: %v", err)
				}
				options.allowLegacyMultipartRecovery = true
			}
			result, err := uploadBucketMultipart(t.Context(), uploader, options, file, size)
			if scenario.attempted {
				if err == nil || savedID != "" || len(client.writes) != 0 {
					t.Fatalf("retry adopted an attempted checkpoint: %+v, %v", result, err)
				}
				return
			}
			if err != nil || result.Status != "completed" || result.UploadID != first.UploadID ||
				savedID != first.UploadID || !reflect.DeepEqual(client.writes, []int{1, 2, 3}) {
				t.Fatalf("retry did not recover the same upload: %+v, %v; writes %v", result, err, client.writes)
			}
		})
	}
}

// adr: 688
func TestBucketUploadResumeRejectsChangedIdentityBeforeAPICalls(t *testing.T) {
	for _, scenario := range []string{"same-size source", "key", "app", "bucket", "content type", "missing checkpoint"} {
		t.Run(scenario, func(t *testing.T) {
			c, o := newBucketResumeFixture(t)
			c.failSign = 2
			pending, err := runBucketTransfer(t.Context(), c, o)
			if err == nil {
				t.Fatal("fixture did not interrupt")
			}
			o.resumeID = pending.UploadID
			switch scenario {
			case "same-size source":
				if err := os.WriteFile(o.path, []byte("ABCDEFG"), 0600); err != nil {
					t.Fatal(err)
				}
			case "key":
				o.key += "changed"
			case "app":
				o.app = "other"
			case "bucket":
				o.bucket = uuid.NewString()
			case "content type":
				o.contentType, o.contentTypeSet = "application/json", true
			case "missing checkpoint":
				o.resumeID = uuid.NewString()
			}
			calls, writes := c.calls, len(c.writes)
			if _, err = runBucketTransfer(t.Context(), c, o); err == nil || c.reads != 0 || c.calls != calls || len(c.writes) != writes {
				t.Fatal("invalid resume contacted API/provider", err, c.reads)
			}
		})
	}
}

// adr: 688
func TestBucketUploadResumeRejectsMalformedPartPages(t *testing.T) {
	for _, scenario := range []string{"wrong size", "wrong ETag", "repeated marker", "out of range", "unattempted", "empty truncated page"} {
		t.Run(scenario, func(t *testing.T) {
			c, o := newBucketResumeFixture(t)
			c.failSign = 2
			pending, err := runBucketTransfer(t.Context(), c, o)
			if err == nil {
				t.Fatal("fixture did not interrupt")
			}
			o.resumeID = pending.UploadID
			part := api.ObjectMultipartPart{PartNumber: 1, ETag: `"part-1"`, SizeBytes: 3}
			page := api.ObjectMultipartPartList{Items: []api.ObjectMultipartPart{part}}
			switch scenario {
			case "wrong size":
				page.Items[0].SizeBytes = 4
			case "wrong ETag":
				page.Items[0].ETag = `"foreign"`
			case "repeated marker":
				page.NextPartNumberMarker = 1
				c.pages = append(c.pages, page)
			case "out of range":
				page.Items[0].PartNumber = 4
			case "unattempted":
				page.Items[0].PartNumber, page.Items[0].SizeBytes = 3, 1
			case "empty truncated page":
				page.Items, page.NextPartNumberMarker = nil, 1
			}
			c.pages = append(c.pages, page)
			writes := len(c.writes)
			if _, err = runBucketTransfer(t.Context(), c, o); err == nil || len(c.writes) != writes || c.completes != 0 {
				t.Fatal("malformed page admitted a write", err)
			}
		})
	}
}

// adr: 688
func TestBucketUploadStagesFingerprintBoundParts(t *testing.T) {
	c, o := newBucketResumeFixture(t)
	c.onSign = func(part int) {
		if part == 1 {
			if err := os.WriteFile(o.path, []byte("ABCDEFG"), 0600); err != nil {
				t.Error(err)
			}
		}
	}
	result, err := runBucketTransfer(t.Context(), c, o)
	if err == nil || result.Status != "pending" || string(c.providerParts[1]) != "abc" || c.completes != 0 || len(c.writes) != 1 {
		t.Fatal("mutable source reached completion", result, err, c.writes)
	}
}

// adr: 688
func TestBucketUploadResumeRejectsTerminalAndChangedSessions(t *testing.T) {
	for _, scenario := range []string{"aborted", "aborting", "expired", "key", "geometry", "content type", "cache policy", "download disposition", "content encoding", "content language", "user metadata", "tags", "foreign completion"} {
		t.Run(scenario, func(t *testing.T) {
			c, o := newBucketResumeFixture(t)
			c.failSign = 2
			pending, err := runBucketTransfer(t.Context(), c, o)
			if err == nil {
				t.Fatal("fixture did not interrupt")
			}
			o.resumeID = pending.UploadID
			switch scenario {
			case "aborted", "aborting":
				c.session.State = scenario
			case "expired":
				c.session.ExpiresAt = time.Now().Add(-time.Second)
			case "key":
				c.session.Key = "another"
			case "geometry":
				c.session.PartSizeBytes = 4
			case "content type":
				c.session.ContentType = "application/json"
			case "cache policy":
				c.session.CacheControl = "no-store"
			case "download disposition":
				c.session.ContentDisposition = "attachment"
			case "content encoding":
				c.session.ContentEncoding = "gzip"
			case "content language":
				c.session.ContentLanguage = "fr"
			case "user metadata":
				c.session.Metadata = map[string]string{"owner": "different"}
			case "tags":
				c.session.Tags = map[string]string{"Team": "different"}
			case "foreign completion":
				c.session.State, c.session.ETag = "completed", `"other"`
			}
			writes := len(c.writes)
			if _, err = runBucketTransfer(t.Context(), c, o); err == nil || len(c.writes) != writes || c.completes != 0 {
				t.Fatal("changed session mutated provider", err)
			}
		})
	}
}

// adr: 688
func TestBucketUploadResumeFlags(t *testing.T) {
	id := uuid.NewString()
	base := []string{"upload", "demo", uuid.NewString(), "key", "source"}
	o, err := parseBucketTransfer(append(base, "--resume="+id, "--content-type=text/plain"))
	if err != nil || o.resumeID != id || !o.contentTypeSet || o.parallel != 1 {
		t.Fatal(o, err)
	}
	o, err = parseBucketTransfer(append(base, "--resume="+id, "--parallel=4", "--checksum=sha256"))
	if err != nil || o.resumeID != id || o.parallel != 4 || o.checksumAlgorithm != bucketUploadSHA256 {
		t.Fatal(o, err)
	}
	for _, algorithm := range []string{"", "crc32"} {
		if _, err := parseBucketTransfer(append(base, "--checksum="+algorithm)); err == nil {
			t.Fatal("invalid checksum algorithm accepted", algorithm)
		}
	}
	for _, workers := range []string{"0", "17", "-1"} {
		if _, err := parseBucketTransfer(append(base, "--parallel="+workers)); err == nil {
			t.Fatal("invalid upload parallelism accepted", workers)
		}
	}
	for _, id := range []string{"private-native-id", uuid.Nil.String(), strings.ToUpper(uuid.NewString())} {
		if _, err := parseBucketTransfer(append(base, "--resume="+id)); err == nil {
			t.Fatal("invalid resume ID accepted", id)
		}
	}
}

func TestBucketUploadChecksumRequiresSupportedMultipart(t *testing.T) {
	for _, tc := range []struct{ source, message string }{
		{"abc", "requires a multipart upload"},
		{"abcdefg", "does not advertise SHA-256 multipart uploads"},
	} {
		file := filepath.Join(t.TempDir(), "source")
		if err := os.WriteFile(file, []byte(tc.source), 0600); err != nil {
			t.Fatal(err)
		}
		c := &transferFixture{}
		o := bucketTransferOptions{action: "upload", app: "demo", bucket: uuid.NewString(), key: "key", path: file, checksumAlgorithm: bucketUploadSHA256}
		result, err := runBucketTransfer(t.Context(), c, o)
		if err == nil || !strings.Contains(err.Error(), tc.message) || result != (bucketTransferResult{}) || c.calls != 0 {
			t.Fatal("checksum option admitted an unsupported write", result, err, c.calls)
		}
	}
}

func TestBucketUploadRejectsMismatchedCompletionChecksum(t *testing.T) {
	const fingerprint = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
	path := filepath.Join(t.TempDir(), "checkpoint.json")
	cp := bucketUploadCheckpoint{
		Version: bucketUploadCheckpointVersion, UploadID: uuid.NewString(), Key: "key", ContentType: "text/plain",
		Size: 3, PartSize: 3, Phase: "completing", SHA256: fingerprint, ChecksumAlgorithm: bucketUploadSHA256,
		Parts: []bucketUploadCheckpointPart{{SHA256: fingerprint, Attempted: true, ETag: `"part"`}},
	}
	if err := saveBucketUploadCheckpoint(path, cp); err != nil {
		t.Fatal(err)
	}
	done := api.ObjectMultipartUpload{
		ID: cp.UploadID, Key: cp.Key, SizeBytes: cp.Size, ChecksumAlgorithm: cp.ChecksumAlgorithm,
		State: "completed", ETag: `"object"`, ChecksumSHA256: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=-1",
	}
	result, err := finishBucketMultipart(bucketTransferOptions{key: cp.Key}, done, path, cp)
	if err == nil || !strings.Contains(err.Error(), "completion checksum differs") || result.Status != "pending" {
		t.Fatal("completion reported success with an incorrect checksum", result, err)
	}
	if saved, err := loadBucketUploadCheckpoint(path); err != nil || saved.Phase != "completing" {
		t.Fatal("unverified completion changed the checkpoint", saved, err)
	}
}

// adr: 688
func TestBucketUploadResumePendingCompletionReusesManifest(t *testing.T) {
	c, o := newBucketResumeFixture(t)
	c.pendingComplete = true
	pending, err := runBucketTransfer(t.Context(), c, o)
	if err == nil || pending.Status != "pending" || c.session.State != "completing" {
		t.Fatal(pending, err)
	}
	manifest := append([]api.ObjectMultipartCompletedPart(nil), c.parts...)
	o.resumeID = pending.UploadID
	result, err := runBucketTransfer(t.Context(), c, o)
	if err != nil || result.Status != "completed" || c.lists != 0 || c.creates != 1 || c.completes != 2 || len(c.writes) != 3 || !reflect.DeepEqual(c.parts, manifest) {
		t.Fatal("pending completion repeated transfer or changed manifest", result, err)
	}
}

// adr: 688
func TestBucketUploadResumeAllowsRelocatedIdenticalSource(t *testing.T) {
	c, o := newBucketResumeFixture(t)
	c.failSign = 2
	pending, err := runBucketTransfer(t.Context(), c, o)
	if err == nil {
		t.Fatal("fixture did not interrupt")
	}
	moved := filepath.Join(t.TempDir(), "relocated")
	if err := os.Rename(o.path, moved); err != nil {
		t.Fatal(err)
	}
	o.path, o.resumeID, o.contentType = moved, pending.UploadID, "application/octet-stream"
	if result, err := runBucketTransfer(t.Context(), c, o); err != nil || result.Status != "completed" || c.creates != 1 {
		t.Fatal(result, err)
	}
}

func TestBucketUploadResumeAccountingDenialPreservesCheckpoint(t *testing.T) {
	for _, code := range []string{"object_storage_budget_reached", "object_storage_usage_stale"} {
		t.Run(code, func(t *testing.T) {
			c, o := newBucketResumeFixture(t)
			c.failSign = 2
			pending, err := runBucketTransfer(t.Context(), c, o)
			if err == nil || pending.UploadID == "" {
				t.Fatal("fixture did not interrupt", pending, err)
			}
			o.resumeID = pending.UploadID
			path, err := bucketUploadCheckpointPath(c.BaseURL(), o.resumeID)
			if err != nil {
				t.Fatal(err)
			}
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			c.listErr = &api.Problem{Code: code}
			result, err := runBucketTransfer(t.Context(), c, o)
			if err == nil || !strings.Contains(err.Error(), code) || result.Status != "pending" || result.UploadID != pending.UploadID || c.creates != 1 || c.completes != 0 || !reflect.DeepEqual(c.writes, []int{1}) {
				t.Fatal("accounting denial lost the session or repeated writes", result, err, c.writes)
			}
			after, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatal("denial changed the checkpoint", err)
			}
			c.listErr = nil
			result, err = runBucketTransfer(t.Context(), c, o)
			if err != nil || result.Status != "completed" || c.creates != 1 || c.completes != 1 || !reflect.DeepEqual(c.writes, []int{1, 2, 3}) {
				t.Fatal("resume after accounting recovery failed", result, err, c.writes)
			}
		})
	}
}
