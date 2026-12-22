package s3gateway

import (
	"bytes"
	"context"
	"crypto/md5" // #nosec G501 -- S3 test fixture.
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"hash/crc32"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsv4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	testAccess = "GRGAAAAAAAAAAAAAAAAA"
	testSecret = "0123456789012345678901234567890123456789"
)

type gatewayTestStore struct {
	state.ObjectDeletionStore
	credential                          state.ObjectS3Credential
	bucket                              state.ObjectBucket
	touched                             int
	touchBudget                         time.Duration
	admitted                            []string
	activityMu                          sync.Mutex
	activity                            map[string]state.ObjectBucketMutation
	fenced                              bool
	activityBeginErr, activityFinishErr error
	cors                                []api.ObjectBucketCORSRule
	resolves                            int
	resolveErr                          error
}

func (s *gatewayTestStore) ObjectBucketCORSRules(context.Context, string) ([]api.ObjectBucketCORSRule, error) {
	return s.cors, nil
}

// Deletion admission owns the same source hold as generic mutation admission
// in the production stores. Keep both seams on this fixture's barrier.
func (s *gatewayTestStore) BeginObjectDeletion(ctx context.Context, input state.ObjectDeletion, policy api.ObjectStoragePolicy) (state.ObjectDeletion, bool, error) {
	s.activityMu.Lock()
	defer s.activityMu.Unlock()
	if err := ctx.Err(); err != nil {
		return state.ObjectDeletion{}, false, err
	}
	if s.activityBeginErr != nil {
		return state.ObjectDeletion{}, false, s.activityBeginErr
	}
	if s.fenced {
		return state.ObjectDeletion{}, false, state.ErrObjectBucketWriteFenced
	}
	return s.ObjectDeletionStore.BeginObjectDeletion(ctx, input, policy)
}

func (s *gatewayTestStore) BeginObjectBucketMutation(ctx context.Context, b state.ObjectBucket, kind string) (state.ObjectBucketMutation, error) {
	s.activityMu.Lock()
	defer s.activityMu.Unlock()
	if err := ctx.Err(); err != nil {
		return state.ObjectBucketMutation{}, err
	}
	if s.activityBeginErr != nil {
		return state.ObjectBucketMutation{}, s.activityBeginErr
	}
	if s.fenced {
		return state.ObjectBucketMutation{}, state.ErrObjectBucketWriteFenced
	}
	if s.activity == nil {
		s.activity = map[string]state.ObjectBucketMutation{}
	}
	receipt := state.ObjectBucketMutation{ID: uuid.NewString(), Bucket: b, Kind: kind}
	s.activity[receipt.ID] = receipt
	return receipt, nil
}

func (s *gatewayTestStore) FinishObjectBucketMutation(ctx context.Context, receipt state.ObjectBucketMutation) error {
	s.activityMu.Lock()
	defer s.activityMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.activityFinishErr != nil {
		return s.activityFinishErr
	}
	delete(s.activity, receipt.ID)
	return nil
}

func (s *gatewayTestStore) CreateObjectS3Credential(context.Context, state.ObjectS3Credential, int) (state.ObjectS3Credential, error) {
	panic("not used")
}
func (s *gatewayTestStore) ListObjectS3Credentials(context.Context, string, string) ([]state.ObjectS3Credential, error) {
	panic("not used")
}
func (s *gatewayTestStore) RevokeObjectS3Credential(context.Context, string, string, string) error {
	panic("not used")
}
func (s *gatewayTestStore) ResolveObjectS3Credential(_ context.Context, access string) (state.ObjectS3Credential, state.ObjectBucket, error) {
	s.resolves++
	if s.resolveErr != nil {
		return state.ObjectS3Credential{}, state.ObjectBucket{}, s.resolveErr
	}
	if access != s.credential.AccessKeyID {
		return state.ObjectS3Credential{}, state.ObjectBucket{}, state.ErrNotFound
	}
	return s.credential, s.bucket, nil
}
func (s *gatewayTestStore) TouchObjectS3Credential(ctx context.Context, _ string, _ time.Time) error {
	s.touched++
	if deadline, ok := ctx.Deadline(); ok {
		s.touchBudget = time.Until(deadline)
	}
	return nil
}
func (s *gatewayTestStore) AdmitObjectURL(_ context.Context, _, _, key string, _ int64, _ bool, _ api.ObjectStoragePolicy) error {
	s.admitted = append(s.admitted, key)
	return nil
}

type gatewayTestProvider struct {
	multipartMu           sync.Mutex
	deleteMu              sync.Mutex // bulk deletes run entries concurrently
	deleteDelay           time.Duration
	deleting, maxDeleting int
	keepPartsOnAbort      bool
	multipartListErr      error
	multipartSignErr      error
	objects               objectstorage.ObjectPage
	objectSize            int64
	copyRequests          []objectstorage.CopyObjectRequest
	presignRequests       []objectstorage.SignRequest
	conditions            []objectstorage.ObjectWriteConditions
	listRequests          []objectstorage.ObjectListRequest
	tags                  map[string]string
	deleted               []string
	deleteErrors          map[string]error
	multipart             map[string]map[int32]objectstorage.MultipartPart
	multipartCreates      []objectstorage.MultipartCreateRequest
	completedUploads      []string
	abortedUploads        []string
}

type gatewayRequestMetrics struct {
	mu    sync.Mutex
	calls int
	err   error
}

func (m *gatewayRequestMetrics) RecordObjectStorageProviderRequest(context.Context, string, time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	return m.err
}
func (*gatewayRequestMetrics) ListObjectStorageProviderRequestMetrics(context.Context, string, string, time.Time) ([]state.ObjectStorageProviderRequestMetric, error) {
	return nil, nil
}
func (*gatewayRequestMetrics) ListObjectStorageProviderBuckets(context.Context, string, string) ([]state.ObjectBucket, error) {
	return nil, nil
}

func (*gatewayTestProvider) CreateBucket(context.Context, string) error { return nil }
func (*gatewayTestProvider) DeleteBucket(context.Context, string) error { return nil }
func (p *gatewayTestProvider) ListObjects(context.Context, string, string, string, int32) (objectstorage.ObjectPage, error) {
	return p.objects, nil
}
func (p *gatewayTestProvider) ListObjectsDelimited(context.Context, string, string, string, string, int32) (objectstorage.ObjectPage, error) {
	return p.objects, nil
}
func (p *gatewayTestProvider) ObjectSize(context.Context, string, string) (int64, error) {
	return p.objectSize, nil
}
func (p *gatewayTestProvider) CopyObject(_ context.Context, _ string, request objectstorage.CopyObjectRequest) (objectstorage.CopyObjectResult, error) {
	p.copyRequests = append(p.copyRequests, request)
	return objectstorage.CopyObjectResult{ETag: `"copy-etag"`, LastModified: time.Date(2026, 9, 7, 12, 0, 0, 0, time.UTC)}, nil
}
func (p *gatewayTestProvider) DeleteObject(_ context.Context, _ string, key string) error {
	p.deleteMu.Lock()
	p.deleting++
	p.maxDeleting = max(p.maxDeleting, p.deleting)
	delay := p.deleteDelay
	p.deleteMu.Unlock()
	time.Sleep(delay)
	p.deleteMu.Lock()
	defer p.deleteMu.Unlock()
	p.deleting--
	p.deleted = append(p.deleted, key)
	return p.deleteErrors[key]
}
func (p *gatewayTestProvider) DeleteMutableObject(ctx context.Context, bucket, key, selector string) (objectstorage.MutableDeleteResult, error) {
	if selector != "" {
		return objectstorage.MutableDeleteResult{}, objectstorage.ErrUnsupported
	}
	e := p.DeleteObject(ctx, bucket, key)
	if errors.Is(e, objectstorage.ErrNotFound) {
		e = nil
	}
	return objectstorage.MutableDeleteResult{}, e
}
func (p *gatewayTestProvider) Presign(_ context.Context, bucket string, request objectstorage.SignRequest) (objectstorage.SignedRequest, error) {
	p.presignRequests = append(p.presignRequests, request)
	return objectstorage.SignedRequest{URL: "https://provider.invalid/" + bucket + "/" + request.Key, Method: request.Method, Headers: map[string]string{"Content-Type": request.ContentType}}, nil
}
func (p *gatewayTestProvider) GetObjectTags(context.Context, string, string) (map[string]string, error) {
	return p.tags, nil
}
func (p *gatewayTestProvider) PutObjectTags(_ context.Context, _, _ string, tags map[string]string) error {
	p.tags = tags
	return nil
}
func (p *gatewayTestProvider) DeleteObjectTags(context.Context, string, string) error {
	p.tags = nil
	return nil
}
func (p *gatewayTestProvider) EnsureMultipartUpload(_ context.Context, _ string, r objectstorage.MultipartCreateRequest) (string, error) {
	p.multipartMu.Lock()
	defer p.multipartMu.Unlock()
	p.multipartCreates = append(p.multipartCreates, r)
	if p.multipart == nil {
		p.multipart = map[string]map[int32]objectstorage.MultipartPart{}
	}
	const id = "provider-upload-id"
	if p.multipart[id] == nil {
		p.multipart[id] = map[int32]objectstorage.MultipartPart{}
	}
	return id, nil
}
func (p *gatewayTestProvider) PresignMultipartPart(_ context.Context, _ string, r objectstorage.MultipartPartRequest) (objectstorage.SignedRequest, error) {
	p.multipartMu.Lock()
	defer p.multipartMu.Unlock()
	if p.multipartSignErr != nil {
		return objectstorage.SignedRequest{}, p.multipartSignErr
	}
	if p.multipart == nil {
		p.multipart = map[string]map[int32]objectstorage.MultipartPart{}
	}
	if p.multipart[r.ProviderUploadID] == nil {
		p.multipart[r.ProviderUploadID] = map[int32]objectstorage.MultipartPart{}
	}
	p.multipart[r.ProviderUploadID][r.PartNumber] = objectstorage.MultipartPart{
		PartNumber: r.PartNumber, ETag: `"etag-` + strconv.FormatInt(int64(r.PartNumber), 10) + `"`, SizeBytes: r.SizeBytes,
		LastModified: time.Date(2026, 9, 7, 12, 0, 0, 0, time.UTC),
	}
	return objectstorage.SignedRequest{URL: "https://provider.invalid/upload/" + r.ProviderUploadID + "/" + strconv.FormatInt(int64(r.PartNumber), 10), Method: http.MethodPut, Headers: map[string]string{"Content-Length": strconv.FormatInt(r.SizeBytes, 10)}}, nil
}
func (p *gatewayTestProvider) ListMultipartParts(_ context.Context, _ string, r objectstorage.MultipartListPartsRequest) (objectstorage.MultipartPartsPage, error) {
	p.multipartMu.Lock()
	defer p.multipartMu.Unlock()
	if p.multipartListErr != nil {
		return objectstorage.MultipartPartsPage{}, p.multipartListErr
	}
	parts := make([]objectstorage.MultipartPart, 0, len(p.multipart[r.ProviderUploadID]))
	for _, part := range p.multipart[r.ProviderUploadID] {
		if part.PartNumber > r.PartNumberMarker {
			parts = append(parts, part)
		}
	}
	sort.Slice(parts, func(i, j int) bool { return parts[i].PartNumber < parts[j].PartNumber })
	if len(parts) > int(r.Limit) {
		next := parts[r.Limit-1].PartNumber
		return objectstorage.MultipartPartsPage{Items: parts[:r.Limit], NextPartNumberMarker: next}, nil
	}
	return objectstorage.MultipartPartsPage{Items: parts}, nil
}
func (p *gatewayTestProvider) CompleteMultipartUpload(_ context.Context, _ string, r objectstorage.MultipartCompleteRequest) error {
	p.multipartMu.Lock()
	defer p.multipartMu.Unlock()
	p.completedUploads = append(p.completedUploads, r.ProviderUploadID)
	return nil
}
func (p *gatewayTestProvider) AbortMultipartUpload(_ context.Context, _ string, r objectstorage.MultipartAbortRequest) error {
	p.multipartMu.Lock()
	defer p.multipartMu.Unlock()
	p.abortedUploads = append(p.abortedUploads, r.ProviderUploadID)
	if !p.keepPartsOnAbort {
		delete(p.multipart, r.ProviderUploadID)
	}
	return nil
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type gatewayMultipartStore struct {
	pending          map[string]map[int32]string
	mu               sync.Mutex
	uploads          map[string]state.ObjectMultipartUpload
	partGrants       []int64
	completionGrants []int64
	capacityError    error
}

func newGatewayMultipartStore() *gatewayMultipartStore {
	return &gatewayMultipartStore{uploads: map[string]state.ObjectMultipartUpload{}, pending: map[string]map[int32]string{}}
}

func (s *gatewayMultipartStore) ReserveObjectMultipartUpload(_ context.Context, upload state.ObjectMultipartUpload, _ int) (state.ObjectMultipartUpload, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, existing := range s.uploads {
		if existing.Key == upload.Key && existing.BucketID == upload.BucketID && existing.State != state.ObjectMultipartCompleted && existing.State != state.ObjectMultipartAborted {
			return existing, nil
		}
	}
	now := time.Date(2026, 9, 7, 12, 0, 0, 0, time.UTC)
	upload.State, upload.CreatedAt, upload.UpdatedAt = state.ObjectMultipartInitiating, now, now
	upload.Parts = []api.ObjectMultipartCompletedPart{}
	s.uploads[upload.ID] = upload
	return upload, nil
}

func (s *gatewayMultipartStore) ListObjectMultipartUploads(_ context.Context, account, app, bucket string, limit int32, _ string) ([]state.ObjectMultipartUpload, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows := make([]state.ObjectMultipartUpload, 0)
	for _, upload := range s.uploads {
		if upload.AccountID == account && upload.AppID == app && upload.BucketID == bucket {
			rows = append(rows, upload)
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].ID < rows[j].ID })
	if len(rows) > int(limit) {
		return rows[:limit], rows[limit-1].ID, nil
	}
	return rows, "", nil
}

func (s *gatewayMultipartStore) GetObjectMultipartUpload(_ context.Context, account, app, bucket, id string) (state.ObjectMultipartUpload, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	upload, ok := s.uploads[id]
	if !ok || upload.AccountID != account || upload.AppID != app || upload.BucketID != bucket {
		return state.ObjectMultipartUpload{}, state.ErrNotFound
	}
	return upload, nil
}

func (s *gatewayMultipartStore) ClaimObjectMultipartUpload(_ context.Context, account, app, bucket, id, token, operation string, parts []api.ObjectMultipartCompletedPart, _ bool) (state.ObjectMultipartUpload, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	upload, ok := s.uploads[id]
	if !ok || upload.AccountID != account || upload.AppID != app || upload.BucketID != bucket || token == "" {
		return state.ObjectMultipartUpload{}, state.ErrConflict
	}
	if upload.LeaseToken != "" || upload.RetryAt.After(time.Now()) {
		return state.ObjectMultipartUpload{}, state.ErrConflict
	}
	if operation == state.ObjectMultipartInitiating && upload.State != state.ObjectMultipartInitiating || state.ObjectMultipartIsCompleting(operation) && upload.State != state.ObjectMultipartActive && upload.State != operation || operation == state.ObjectMultipartAborting && upload.State != state.ObjectMultipartActive && upload.State != state.ObjectMultipartAborting {
		return state.ObjectMultipartUpload{}, state.ErrConflict
	}
	upload.State, upload.LeaseToken = operation, token
	if state.ObjectMultipartIsCompleting(operation) {
		upload.Parts = append([]api.ObjectMultipartCompletedPart(nil), parts...)
	}
	s.uploads[id] = upload
	return upload, nil
}

func (s *gatewayMultipartStore) ActivateObjectMultipartUpload(_ context.Context, id, token, providerID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	upload, ok := s.uploads[id]
	if !ok || upload.State != state.ObjectMultipartInitiating || upload.LeaseToken != token || providerID == "" {
		return state.ErrConflict
	}
	upload.State, upload.ProviderUploadID, upload.LeaseToken = state.ObjectMultipartActive, providerID, ""
	s.uploads[id] = upload
	return nil
}

func (s *gatewayMultipartStore) SetObjectMultipartUploadSize(_ context.Context, id, token string, size int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	upload, ok := s.uploads[id]
	if !ok || !state.ObjectMultipartIsCompleting(upload.State) || upload.LeaseToken != token {
		return state.ErrConflict
	}
	upload.SizeBytes = size
	s.uploads[id] = upload
	return nil
}

func (s *gatewayMultipartStore) FinishObjectMultipartUpload(_ context.Context, id, token, next string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	upload, ok := s.uploads[id]
	if !ok || upload.LeaseToken != token || next != state.ObjectMultipartCompleted && next != state.ObjectMultipartAborted {
		return state.ErrConflict
	}
	upload.State, upload.LeaseToken = next, ""
	s.uploads[id] = upload
	return nil
}

func (s *gatewayMultipartStore) RetryObjectMultipartUpload(_ context.Context, id, token, code string, delay time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u := s.uploads[id]
	if u.LeaseToken != token {
		return state.ErrConflict
	}
	u.LeaseToken = ""
	u.LastErrorCode = code
	u.RetryAt = time.Now().Add(delay)
	s.uploads[id] = u
	return nil
}

func (*gatewayMultipartStore) DueObjectMultipartUploads(context.Context, int32) ([]state.ObjectMultipartUpload, error) {
	return nil, nil
}

func newGatewayTestHandler(t *testing.T, permission string, roundTrip roundTripFunc) (*Handler, *gatewayTestStore, *gatewayTestProvider) {
	t.Helper()
	provider := &gatewayTestProvider{objects: objectstorage.ObjectPage{Items: []objectstorage.Object{{Key: "folder/a.txt", Size: 3, LastModified: time.Date(2026, 9, 7, 1, 2, 3, 0, time.UTC)}}}}
	registry, err := objectstorage.NewRegistry(objectstorage.Config{
		DefaultRegion: "us-east-1", Defaults: map[string]string{"us-east-1": "test"}, MaxUploadBytes: 16 << 20,
		Backends: []objectstorage.BackendConfig{{ID: "test", Driver: "test", Region: "us-east-1", Namespace: "fixture", AllowedOrigins: []string{"https://console.example.test"}}},
	}, func(string) string { return "" }, map[string]objectstorage.Factory{"test": func(objectstorage.BackendConfig, func(string) string) (objectstorage.Provider, error) {
		return provider, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	backend, err := registry.Default("us-east-1")
	if err != nil {
		t.Fatal(err)
	}
	journal := state.NewMemStore()
	account, e := journal.CreateAccount(t.Context(), uuid.NewString()+"@example.test", api.PlanPro)
	if e != nil {
		t.Fatal(e)
	}
	app, e := journal.CreateApp(t.Context(), state.App{AccountID: account.ID, Slug: "delete-fixture", Status: state.AppActive})
	if e != nil {
		t.Fatal(e)
	}
	b, e := journal.ReserveObjectBucket(t.Context(), state.ObjectBucket{ID: uuid.NewString(), AccountID: account.ID, AppID: app.ID, Name: "assets", Scope: "default", Region: "us-east-1", PhysicalName: "gregale-physical", BackendID: backend.ID, BackendFingerprint: backend.Fingerprint}, 10)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = journal.ClaimObjectBucket(t.Context(), account.ID, app.ID, b.ID, "create", "provisioning"); e != nil {
		t.Fatal(e)
	}
	if e = journal.FinishObjectBucket(t.Context(), b.ID, "create", "ready"); e != nil {
		t.Fatal(e)
	}
	b.State = "ready"
	store := &gatewayTestStore{ObjectDeletionStore: journal,
		credential: state.ObjectS3Credential{ID: "credential", AccountID: account.ID, BucketID: b.ID, AccessKeyID: testAccess, SecretSealed: []byte("sealed"), Permission: permission, Status: state.ObjectS3CredentialStatusActive}, bucket: b,
	}
	handler, err := New(Config{
		Registry: registry, Store: store, Host: "s3.gregale.dev", Region: "us-east-1", SpoolDir: t.TempDir(),
		MinSpoolFreeBytes: 1,
		OpenSecret: func(sealed []byte) (string, error) {
			if string(sealed) != "sealed" {
				t.Fatal("unexpected sealed secret")
			}
			return testSecret, nil
		},
		HTTPClient: &http.Client{Transport: roundTrip, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		Now:        func() time.Time { return time.Date(2026, 9, 7, 12, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatal(err)
	}
	return handler, store, provider
}

func signedGatewayRequest(t *testing.T, method, target string, body []byte, payloadHash string) *http.Request {
	t.Helper()
	request := httptest.NewRequest(method, target, bytes.NewReader(body))
	request.Host = "s3.gregale.dev"
	request.Header.Set("X-Amz-Content-Sha256", payloadHash)
	request.Header.Set("X-Amz-Date", "20260907T120000Z")
	if method == http.MethodPut {
		request.Header.Set("Content-Type", "application/octet-stream")
	}
	signGatewayRequest(t, request, payloadHash)
	return request
}

func signGatewayRequest(t *testing.T, request *http.Request, payloadHash string) {
	t.Helper()
	if err := awsv4.NewSigner(func(o *awsv4.SignerOptions) { o.DisableURIPathEscaping = true }).SignHTTP(context.Background(), aws.Credentials{AccessKeyID: testAccess, SecretAccessKey: testSecret}, request, payloadHash, "s3", "us-east-1", time.Date(2026, 9, 7, 12, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
}

func presignedGatewayRequest(t *testing.T, method, target string, body []byte) *http.Request {
	t.Helper()
	request := httptest.NewRequest(method, target, bytes.NewReader(body))
	request.Host = "s3.gregale.dev"
	query := request.URL.Query()
	query.Set("X-Amz-Expires", "300")
	request.URL.RawQuery = query.Encode()
	signed, headers, err := awsv4.NewSigner().PresignHTTP(context.Background(), aws.Credentials{AccessKeyID: testAccess, SecretAccessKey: testSecret}, request, "UNSIGNED-PAYLOAD", "s3", "us-east-1", time.Date(2026, 9, 7, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := http.NewRequest(method, signed, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	parsed.Host = "s3.gregale.dev"
	for name, values := range headers {
		for _, value := range values {
			if !strings.EqualFold(name, "Host") {
				parsed.Header.Add(name, value)
			}
		}
	}
	return parsed
}

func awsChunkedGatewayRequest(t *testing.T, target, payloadHash, trailer string, decodedLength int64, encoded []byte) *http.Request {
	t.Helper()
	request := httptest.NewRequest(http.MethodPut, target, bytes.NewReader(encoded))
	request.Host = "s3.gregale.dev"
	request.Header.Set("Content-Type", "application/octet-stream")
	request.Header.Set("Content-Encoding", "aws-chunked")
	request.Header.Set("X-Amz-Content-Sha256", payloadHash)
	request.Header.Set("X-Amz-Decoded-Content-Length", strconv.FormatInt(decodedLength, 10))
	request.Header.Set("X-Amz-Date", "20260907T120000Z")
	if trailer != "" {
		request.Header.Set("X-Amz-Trailer", trailer)
	}
	if err := awsv4.NewSigner(func(o *awsv4.SignerOptions) { o.DisableURIPathEscaping = true }).SignHTTP(context.Background(), aws.Credentials{AccessKeyID: testAccess, SecretAccessKey: testSecret}, request, payloadHash, "s3", "us-east-1", time.Date(2026, 9, 7, 12, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	return request
}

func TestGatewayPutAndGetHideProvider(t *testing.T) {
	var uploaded []byte
	handler, store, _ := newGatewayTestHandler(t, state.ObjectBucketPermissionReadWrite, func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodPut {
			uploaded, _ = io.ReadAll(r.Body)
			header := make(http.Header)
			header.Set("ETag", `"etag"`)
			header.Set("x-goog-generation", "provider-leak")
			return &http.Response{StatusCode: http.StatusOK, Header: header, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
		}
		header := make(http.Header)
		header.Set("Content-Type", "text/plain")
		header.Set("Content-Length", "5")
		header.Set("x-goog-generation", "provider-leak")
		return &http.Response{StatusCode: http.StatusOK, Header: header, Body: io.NopCloser(strings.NewReader("hello")), Request: r}, nil
	})
	body := []byte("hello")
	sum := sha256.Sum256(body)
	put := signedGatewayRequest(t, http.MethodPut, "https://s3.gregale.dev/assets/folder/hello.txt?x-id=PutObject", body, hex.EncodeToString(sum[:]))
	putRecorder := httptest.NewRecorder()
	handler.ServeHTTP(putRecorder, put)
	if putRecorder.Code != http.StatusOK || string(uploaded) != "hello" || putRecorder.Header().Get("ETag") != `"etag"` {
		t.Fatalf("PUT = %d headers=%v uploaded=%q body=%s", putRecorder.Code, putRecorder.Header(), uploaded, putRecorder.Body.String())
	}
	if putRecorder.Header().Get("x-goog-generation") != "" {
		t.Fatal("provider header escaped branded endpoint")
	}

	get := signedGatewayRequest(t, http.MethodGet, "https://s3.gregale.dev/assets/folder/hello.txt?x-id=GetObject", nil, "UNSIGNED-PAYLOAD")
	getRecorder := httptest.NewRecorder()
	handler.ServeHTTP(getRecorder, get)
	if getRecorder.Code != http.StatusOK || getRecorder.Body.String() != "hello" || getRecorder.Header().Get("x-goog-generation") != "" {
		t.Fatalf("GET = %d headers=%v body=%q", getRecorder.Code, getRecorder.Header(), getRecorder.Body.String())
	}
	if len(store.admitted) != 2 || store.admitted[0] != "folder/hello.txt" || store.touched != 1 {
		t.Fatalf("admission=%v touched=%d", store.admitted, store.touched)
	}
}

func TestGatewayBlocksProviderCallWhenRequestMetricCannotBeRecorded(t *testing.T) {
	handler, _, _ := newGatewayTestHandler(t, state.ObjectBucketPermissionRead, func(*http.Request) (*http.Response, error) {
		t.Fatal("provider must not be called when request metrics fail")
		return nil, nil
	})
	metrics := &gatewayRequestMetrics{err: state.ErrConflict}
	handler.requestMetrics = metrics
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, signedGatewayRequest(t, http.MethodGet, "https://s3.gregale.dev/assets/key", nil, "UNSIGNED-PAYLOAD"))
	if recorder.Code != http.StatusServiceUnavailable || metrics.calls != 1 || !strings.Contains(recorder.Body.String(), "ServiceUnavailable") {
		t.Fatalf("response = %d %s calls=%d", recorder.Code, recorder.Body.String(), metrics.calls)
	}
}

func TestGatewayListsOnlyCredentialBucket(t *testing.T) {
	handler, _, _ := newGatewayTestHandler(t, state.ObjectBucketPermissionRead, func(*http.Request) (*http.Response, error) {
		t.Fatal("list must use provider interface, not HTTP")
		return nil, nil
	})
	for _, target := range []string{"https://s3.gregale.dev/", "https://s3.gregale.dev/assets?list-type=2&max-keys=10&x-id=ListObjectsV2"} {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, signedGatewayRequest(t, http.MethodGet, target, nil, "UNSIGNED-PAYLOAD"))
		if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), "assets") {
			t.Fatalf("GET %s = %d %s", target, recorder.Code, recorder.Body.String())
		}
		if err := xml.Unmarshal(recorder.Body.Bytes(), new(any)); err != nil {
			t.Fatalf("invalid XML: %v", err)
		}
	}
}

func TestGatewayListsCommonPrefixes(t *testing.T) {
	handler, _, provider := newGatewayTestHandler(t, state.ObjectBucketPermissionRead, func(*http.Request) (*http.Response, error) {
		t.Fatal("delimiter listing must use provider capability")
		return nil, nil
	})
	provider.objects = objectstorage.ObjectPage{
		Items:          []objectstorage.Object{{Key: "root.txt", Size: 4, LastModified: time.Date(2026, 9, 7, 1, 2, 3, 0, time.UTC)}},
		CommonPrefixes: []string{"photos/", "videos/"},
	}
	recorder := httptest.NewRecorder()
	request := signedGatewayRequest(t, http.MethodGet, "https://s3.gregale.dev/assets?list-type=2&delimiter=%2F&x-id=ListObjectsV2", nil, "UNSIGNED-PAYLOAD")
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), "<CommonPrefixes><Prefix>photos/</Prefix></CommonPrefixes>") || !strings.Contains(recorder.Body.String(), "<KeyCount>3</KeyCount>") {
		t.Fatalf("delimiter listing = %d %s", recorder.Code, recorder.Body.String())
	}
}

func TestGatewayCopyObjectWithReplacementMetadata(t *testing.T) {
	handler, store, provider := newGatewayTestHandler(t, state.ObjectBucketPermissionReadWrite, func(*http.Request) (*http.Response, error) {
		t.Fatal("copy must use provider capability")
		return nil, nil
	})
	provider.objectSize = 12
	request := httptest.NewRequest(http.MethodPut, "https://s3.gregale.dev/assets/archive/copy.txt", nil)
	request.Host = "s3.gregale.dev"
	request.Header.Set("X-Amz-Copy-Source", "/assets/source.txt")
	request.Header.Set("X-Amz-Metadata-Directive", "REPLACE")
	request.Header.Set("X-Amz-Meta-Owner", "platform")
	request.Header.Set("Content-Type", "text/plain")
	request.Header.Set("X-Amz-Content-Sha256", "UNSIGNED-PAYLOAD")
	request.Header.Set("X-Amz-Date", "20260907T120000Z")
	if err := awsv4.NewSigner(func(o *awsv4.SignerOptions) { o.DisableURIPathEscaping = true }).SignHTTP(context.Background(), aws.Credentials{AccessKeyID: testAccess, SecretAccessKey: testSecret}, request, "UNSIGNED-PAYLOAD", "s3", "us-east-1", time.Date(2026, 9, 7, 12, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), "CopyObjectResult") || len(provider.copyRequests) != 1 {
		t.Fatalf("copy = %d %s requests=%+v", recorder.Code, recorder.Body.String(), provider.copyRequests)
	}
	copy := provider.copyRequests[0]
	if copy.SourceKey != "source.txt" || copy.DestinationKey != "archive/copy.txt" || copy.MetadataDirective != "REPLACE" || copy.Metadata.ContentType != "text/plain" || copy.Metadata.Metadata["owner"] != "platform" {
		t.Fatalf("copy request = %+v", copy)
	}
	if len(store.admitted) == 0 || store.admitted[len(store.admitted)-1] != "archive/copy.txt" {
		t.Fatalf("copy was not admitted: %v", store.admitted)
	}
}

func TestGatewayPutMetadataAndObjectTags(t *testing.T) {
	var upstreamHeaders http.Header
	handler, _, provider := newGatewayTestHandler(t, state.ObjectBucketPermissionReadWrite, func(r *http.Request) (*http.Response, error) {
		upstreamHeaders = r.Header.Clone()
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Etag": {`"etag"`}}, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
	})
	body := []byte("hello")
	sum := sha256.Sum256(body)
	request := httptest.NewRequest(http.MethodPut, "https://s3.gregale.dev/assets/metadata.txt", bytes.NewReader(body))
	request.Host = "s3.gregale.dev"
	request.Header.Set("Content-Type", "text/plain")
	request.Header.Set("Cache-Control", "max-age=60")
	request.Header.Set("X-Amz-Meta-Owner", "platform")
	request.Header.Set("X-Amz-Tagging", "env=prod&team=core")
	request.Header.Set("X-Amz-Content-Sha256", hex.EncodeToString(sum[:]))
	request.Header.Set("X-Amz-Date", "20260907T120000Z")
	if err := awsv4.NewSigner(func(o *awsv4.SignerOptions) { o.DisableURIPathEscaping = true }).SignHTTP(context.Background(), aws.Credentials{AccessKeyID: testAccess, SecretAccessKey: testSecret}, request, hex.EncodeToString(sum[:]), "s3", "us-east-1", time.Date(2026, 9, 7, 12, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK || len(provider.presignRequests) != 1 {
		t.Fatalf("PUT = %d %s presigns=%+v", recorder.Code, recorder.Body.String(), provider.presignRequests)
	}
	presign := provider.presignRequests[0]
	if presign.ContentType != "text/plain" || presign.CacheControl != "max-age=60" || presign.Metadata["owner"] != "platform" || presign.Tags["env"] != "prod" || upstreamHeaders.Get("Content-Type") != "text/plain" {
		t.Fatalf("metadata did not reach provider: %+v upstream=%v", presign, upstreamHeaders)
	}

	provider.tags = map[string]string{"env": "prod"}
	getRecorder := httptest.NewRecorder()
	handler.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/plain"}, "x-goog-meta-owner": {"platform"}}, Body: io.NopCloser(strings.NewReader("hello")), Request: r}, nil
	}), CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	handler.ServeHTTP(getRecorder, signedGatewayRequest(t, http.MethodGet, "https://s3.gregale.dev/assets/metadata.txt", nil, "UNSIGNED-PAYLOAD"))
	if getRecorder.Code != http.StatusOK || getRecorder.Header().Get("x-amz-meta-owner") != "platform" {
		t.Fatalf("GET metadata = %d headers=%v", getRecorder.Code, getRecorder.Header())
	}

	tagBody := []byte(`<Tagging><TagSet><Tag><Key>team</Key><Value>core</Value></Tag></TagSet></Tagging>`)
	wrongTagSum := sha256.Sum256([]byte("different tagging body"))
	badTagRecorder := httptest.NewRecorder()
	handler.ServeHTTP(badTagRecorder, signedGatewayRequest(t, http.MethodPut, "https://s3.gregale.dev/assets/metadata.txt?tagging", tagBody, hex.EncodeToString(wrongTagSum[:])))
	if badTagRecorder.Code != http.StatusBadRequest || !strings.Contains(badTagRecorder.Body.String(), "XAmzContentSHA256Mismatch") || provider.tags["team"] != "" {
		t.Fatalf("tampered tagging = %d %s tags=%v", badTagRecorder.Code, badTagRecorder.Body.String(), provider.tags)
	}
	tagSum := sha256.Sum256(tagBody)
	tagRequest := signedGatewayRequest(t, http.MethodPut, "https://s3.gregale.dev/assets/metadata.txt?tagging", tagBody, hex.EncodeToString(tagSum[:]))
	tagRecorder := httptest.NewRecorder()
	handler.ServeHTTP(tagRecorder, tagRequest)
	if tagRecorder.Code != http.StatusOK || provider.tags["team"] != "core" {
		t.Fatalf("PUT tagging = %d %s tags=%v", tagRecorder.Code, tagRecorder.Body.String(), provider.tags)
	}

	getTags := httptest.NewRecorder()
	handler.ServeHTTP(getTags, signedGatewayRequest(t, http.MethodGet, "https://s3.gregale.dev/assets/metadata.txt?tagging", nil, "UNSIGNED-PAYLOAD"))
	if getTags.Code != http.StatusOK || !strings.Contains(getTags.Body.String(), "<Key>team</Key>") {
		t.Fatalf("GET tagging = %d %s", getTags.Code, getTags.Body.String())
	}
	deleteTags := httptest.NewRecorder()
	handler.ServeHTTP(deleteTags, signedGatewayRequest(t, http.MethodDelete, "https://s3.gregale.dev/assets/metadata.txt?tagging", nil, "UNSIGNED-PAYLOAD"))
	if deleteTags.Code != http.StatusNoContent || provider.tags != nil {
		t.Fatalf("DELETE tagging = %d tags=%v", deleteTags.Code, provider.tags)
	}
}

func TestGatewayRejectsBadBodyAndWrongBucket(t *testing.T) {
	handler, _, _ := newGatewayTestHandler(t, state.ObjectBucketPermissionReadWrite, func(*http.Request) (*http.Response, error) {
		t.Fatal("rejected request reached provider")
		return nil, nil
	})
	other := sha256.Sum256([]byte("other"))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, signedGatewayRequest(t, http.MethodPut, "https://s3.gregale.dev/assets/bad.txt", []byte("body"), hex.EncodeToString(other[:])))
	if recorder.Code != http.StatusBadRequest || !strings.Contains(recorder.Body.String(), "XAmzContentSHA256Mismatch") {
		t.Fatalf("bad digest = %d %s", recorder.Code, recorder.Body.String())
	}

	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, signedGatewayRequest(t, http.MethodGet, "https://s3.gregale.dev/other/key", nil, "UNSIGNED-PAYLOAD"))
	if recorder.Code != http.StatusNotFound || !strings.Contains(recorder.Body.String(), "NoSuchBucket") {
		t.Fatalf("wrong bucket = %d %s", recorder.Code, recorder.Body.String())
	}
}

func TestGatewayRejectsUnsupportedSemanticHeaders(t *testing.T) {
	handler, _, provider := newGatewayTestHandler(t, state.ObjectBucketPermissionReadWrite, func(*http.Request) (*http.Response, error) {
		t.Fatal("unsupported request reached provider")
		return nil, nil
	})
	tests := []struct {
		name   string
		method string
		target string
		header string
		value  string
	}{
		{name: "acl", method: http.MethodPut, target: "https://s3.gregale.dev/assets/key", header: "X-Amz-Acl", value: "public-read"},
		{name: "server side encryption", method: http.MethodPut, target: "https://s3.gregale.dev/assets/key", header: "X-Amz-Server-Side-Encryption", value: "AES256"},
		{name: "conditional copy", method: http.MethodPut, target: "https://s3.gregale.dev/assets/key", header: "X-Amz-Copy-Source-If-Match", value: `"etag"`},
		{name: "orphan metadata directive", method: http.MethodPut, target: "https://s3.gregale.dev/assets/key", header: "X-Amz-Metadata-Directive", value: "REPLACE"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := signedGatewayRequest(t, test.method, test.target, nil, "UNSIGNED-PAYLOAD")
			request.Header.Set(test.header, test.value)
			signGatewayRequest(t, request, "UNSIGNED-PAYLOAD")
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, request)
			status, code := http.StatusNotImplemented, "NotImplemented"
			if recorder.Code != status || !strings.Contains(recorder.Body.String(), code) {
				t.Fatalf("response = %d %s", recorder.Code, recorder.Body.String())
			}
		})
	}
	request := signedGatewayRequest(t, http.MethodGet, "https://s3.gregale.dev/assets/key?x-amz-checksum-mode=INVALID", nil, "UNSIGNED-PAYLOAD")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusNotImplemented || len(provider.presignRequests) != 0 {
		t.Fatalf("checksum-mode response = %d %s presigns=%v", recorder.Code, recorder.Body.String(), provider.presignRequests)
	}
}

// Backup tools and upload libraries name the default storage class. It asks
// for what every Gregale object already is, so it is accepted and ignored.
func TestGatewayIgnoresStandardStorageClass(t *testing.T) {
	var uploads int
	handler, _, _ := newGatewayTestHandler(t, state.ObjectBucketPermissionReadWrite, func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("X-Amz-Storage-Class") != "" {
			t.Errorf("storage class reached the provider: %q", r.Header.Get("X-Amz-Storage-Class"))
		}
		uploads++
		header := make(http.Header)
		header.Set("ETag", `"etag"`)
		return &http.Response{StatusCode: http.StatusOK, Header: header, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
	})
	body := []byte("hello")
	sum := sha256.Sum256(body)
	for _, test := range []struct {
		class string
		want  int
	}{
		{"STANDARD", http.StatusOK},
		{"STANDARD_IA", http.StatusNotImplemented},
		{"GLACIER", http.StatusNotImplemented},
	} {
		t.Run(test.class, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPut, "https://s3.gregale.dev/assets/folder/hello.txt?x-id=PutObject", bytes.NewReader(body))
			request.Host = "s3.gregale.dev"
			request.Header.Set("X-Amz-Content-Sha256", hex.EncodeToString(sum[:]))
			request.Header.Set("X-Amz-Date", "20260907T120000Z")
			request.Header.Set("Content-Type", "application/octet-stream")
			request.Header.Set("X-Amz-Storage-Class", test.class)
			if err := awsv4.NewSigner(func(o *awsv4.SignerOptions) { o.DisableURIPathEscaping = true }).SignHTTP(context.Background(), aws.Credentials{AccessKeyID: testAccess, SecretAccessKey: testSecret}, request, hex.EncodeToString(sum[:]), "s3", "us-east-1", time.Date(2026, 9, 7, 12, 0, 0, 0, time.UTC)); err != nil {
				t.Fatal(err)
			}
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, request)
			if recorder.Code != test.want {
				t.Fatalf("PUT with x-amz-storage-class %s = %d %s", test.class, recorder.Code, recorder.Body.String())
			}
		})
	}
	if uploads != 1 {
		t.Fatalf("provider uploads = %d, want only the STANDARD one", uploads)
	}
}

func TestGatewayIgnoresPrivateCannedACL(t *testing.T) {
	var uploads int
	handler, _, _ := newGatewayTestHandler(t, state.ObjectBucketPermissionReadWrite, func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("X-Amz-Acl") != "" {
			t.Errorf("canned ACL reached the provider: %q", r.Header.Get("X-Amz-Acl"))
		}
		uploads++
		header := make(http.Header)
		header.Set("ETag", `"etag"`)
		return &http.Response{StatusCode: http.StatusOK, Header: header, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
	})
	body := []byte("hello")
	sum := sha256.Sum256(body)
	for _, test := range []struct {
		acl  string
		want int
	}{
		{"private", http.StatusOK},
		{"bucket-owner-full-control", http.StatusOK},
		{"public-read", http.StatusNotImplemented},
		{"authenticated-read", http.StatusNotImplemented},
	} {
		t.Run(test.acl, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPut, "https://s3.gregale.dev/assets/folder/hello.txt?x-id=PutObject", bytes.NewReader(body))
			request.Host = "s3.gregale.dev"
			request.Header.Set("X-Amz-Content-Sha256", hex.EncodeToString(sum[:]))
			request.Header.Set("X-Amz-Date", "20260907T120000Z")
			request.Header.Set("Content-Type", "application/octet-stream")
			request.Header.Set("X-Amz-Acl", test.acl)
			if err := awsv4.NewSigner(func(o *awsv4.SignerOptions) { o.DisableURIPathEscaping = true }).SignHTTP(context.Background(), aws.Credentials{AccessKeyID: testAccess, SecretAccessKey: testSecret}, request, hex.EncodeToString(sum[:]), "s3", "us-east-1", time.Date(2026, 9, 7, 12, 0, 0, 0, time.UTC)); err != nil {
				t.Fatal(err)
			}
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, request)
			if recorder.Code != test.want {
				t.Fatalf("PUT with x-amz-acl %s = %d %s", test.acl, recorder.Code, recorder.Body.String())
			}
		})
	}
	if uploads != 2 {
		t.Fatalf("provider uploads = %d, want the two private ones", uploads)
	}
}

func TestGatewayResponsesBypassTheCDNCache(t *testing.T) {
	handler, _, _ := newGatewayTestHandler(t, state.ObjectBucketPermissionRead, func(r *http.Request) (*http.Response, error) {
		header := make(http.Header)
		header.Set("Content-Type", "image/png")
		header.Set("Content-Length", "5")
		header.Set("Cache-Control", "public, max-age=86400")
		return &http.Response{StatusCode: http.StatusOK, Header: header, Body: io.NopCloser(strings.NewReader("hello")), Request: r}, nil
	})
	for _, request := range []*http.Request{
		signedGatewayRequest(t, http.MethodGet, "https://s3.gregale.dev/assets/logo.png?x-id=GetObject", nil, "UNSIGNED-PAYLOAD"),
		signedGatewayRequest(t, http.MethodGet, "https://s3.gregale.dev/other/logo.png", nil, "UNSIGNED-PAYLOAD"),
	} {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if got := recorder.Header().Get("Cloudflare-CDN-Cache-Control"); got != "no-store" {
			t.Fatalf("%s %d: Cloudflare-CDN-Cache-Control = %q, want no-store", request.URL.Path, recorder.Code, got)
		}
	}
}

func TestGatewayBoundsTheCredentialLastUsedWrite(t *testing.T) {
	handler, store, _ := newGatewayTestHandler(t, state.ObjectBucketPermissionRead, func(r *http.Request) (*http.Response, error) {
		header := make(http.Header)
		header.Set("Content-Length", "5")
		return &http.Response{StatusCode: http.StatusOK, Header: header, Body: io.NopCloser(strings.NewReader("hello")), Request: r}, nil
	})
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, signedGatewayRequest(t, http.MethodGet, "https://s3.gregale.dev/assets/key?x-id=GetObject", nil, "UNSIGNED-PAYLOAD"))
	if recorder.Code != http.StatusOK || store.touched != 1 {
		t.Fatalf("GET = %d touched=%d", recorder.Code, store.touched)
	}
	if store.touchBudget <= 0 || store.touchBudget > api.ObjectCredentialTouchTimeout {
		t.Fatalf("last-used write had %s, want at most %s rather than the transfer budget", store.touchBudget, api.ObjectCredentialTouchTimeout)
	}
}

func TestGatewayBoundsConcurrentPutStaging(t *testing.T) {
	handler, _, _ := newGatewayTestHandler(t, state.ObjectBucketPermissionWrite, func(*http.Request) (*http.Response, error) {
		t.Fatal("throttled request reached provider")
		return nil, nil
	})
	for range cap(handler.putSlots) {
		handler.putSlots <- struct{}{}
	}
	body := []byte("body")
	sum := sha256.Sum256(body)
	recorder := httptest.NewRecorder()
	// The request gives up waiting for a slot when its context ends.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	request := signedGatewayRequest(t, http.MethodPut, "https://s3.gregale.dev/assets/key", body, hex.EncodeToString(sum[:])).WithContext(ctx)
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusServiceUnavailable || !strings.Contains(recorder.Body.String(), "SlowDown") {
		t.Fatalf("concurrent PUT limit = %d %s", recorder.Code, recorder.Body.String())
	}
}

func TestGatewayPermissionAndUnsupportedMultipart(t *testing.T) {
	handler, _, _ := newGatewayTestHandler(t, state.ObjectBucketPermissionRead, func(*http.Request) (*http.Response, error) {
		t.Fatal("rejected request reached provider")
		return nil, nil
	})
	body := []byte("body")
	sum := sha256.Sum256(body)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, signedGatewayRequest(t, http.MethodPut, "https://s3.gregale.dev/assets/key", body, hex.EncodeToString(sum[:])))
	if recorder.Code != http.StatusForbidden || !strings.Contains(recorder.Body.String(), "AccessDenied") {
		t.Fatalf("permission = %d %s", recorder.Code, recorder.Body.String())
	}

	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, signedGatewayRequest(t, http.MethodPost, "https://s3.gregale.dev/assets/key?uploads=", nil, "UNSIGNED-PAYLOAD"))
	if recorder.Code != http.StatusForbidden || !strings.Contains(recorder.Body.String(), "AccessDenied") {
		t.Fatalf("multipart permission = %d %s", recorder.Code, recorder.Body.String())
	}
}

func TestGatewayRejectsTamperedSignatureAndAcceptsPresignedRequests(t *testing.T) {
	handler, _, _ := newGatewayTestHandler(t, state.ObjectBucketPermissionReadWrite, func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodPut {
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Etag": []string{`"etag"`}}, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Length": {"5"}}, Body: io.NopCloser(strings.NewReader("hello")), Request: r}, nil
	})

	tampered := signedGatewayRequest(t, http.MethodGet, "https://s3.gregale.dev/assets/file.txt", nil, "UNSIGNED-PAYLOAD")
	tampered.Header.Set("Authorization", strings.Replace(tampered.Header.Get("Authorization"), "Signature=", "Signature=00", 1))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, tampered)
	if recorder.Code != http.StatusForbidden || !strings.Contains(recorder.Body.String(), "SignatureDoesNotMatch") {
		t.Fatalf("tampered signature = %d %s", recorder.Code, recorder.Body.String())
	}

	presigned := presignedGatewayRequest(t, http.MethodGet, "https://s3.gregale.dev/assets/file.txt", nil)
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, presigned)
	if recorder.Code != http.StatusOK || recorder.Body.String() != "hello" {
		t.Fatalf("presigned query = %d %s", recorder.Code, recorder.Body.String())
	}

	presignedPut := presignedGatewayRequest(t, http.MethodPut, "https://s3.gregale.dev/assets/presigned.txt", []byte("body"))
	presignedPut.Header.Set("Content-Type", "application/octet-stream")
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, presignedPut)
	if recorder.Code != http.StatusOK {
		t.Fatalf("presigned PUT = %d %s", recorder.Code, recorder.Body.String())
	}

	streaming := httptest.NewRequest(http.MethodPut, "https://s3.gregale.dev/assets/file.txt", strings.NewReader("chunked"))
	streaming.Host = "s3.gregale.dev"
	streaming.Header.Set("X-Amz-Content-Sha256", "STREAMING-AWS4-HMAC-SHA256-PAYLOAD")
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, streaming)
	if recorder.Code != http.StatusForbidden || !strings.Contains(recorder.Body.String(), "SignatureDoesNotMatch") {
		t.Fatalf("streaming payload = %d %s", recorder.Code, recorder.Body.String())
	}
}

func TestGatewayAcceptsAWSChunkedChecksumTrailer(t *testing.T) {
	var uploaded []byte
	handler, _, provider := newGatewayTestHandler(t, state.ObjectBucketPermissionReadWrite, func(r *http.Request) (*http.Response, error) {
		uploaded, _ = io.ReadAll(r.Body)
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Etag": {`"etag"`}}, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
	})
	encoded := []byte("b\r\nhello world\r\n0\r\nx-amz-checksum-crc32:DUoRhQ==\r\n\r\n")
	request := awsChunkedGatewayRequest(t, "https://s3.gregale.dev/assets/chunked.txt", streamingUnsignedTrailer, "x-amz-checksum-crc32", 11, encoded)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK || string(uploaded) != "hello world" {
		t.Fatalf("aws-chunked PUT = %d body=%s uploaded=%q", recorder.Code, recorder.Body.String(), uploaded)
	}
	if got := provider.presignRequests[len(provider.presignRequests)-1]; got.SizeBytes == nil || *got.SizeBytes != 11 || got.ContentEncoding != "" {
		t.Fatalf("decoded provider request = %#v", got)
	}

	tampered := []byte("b\r\nhello world\r\n0\r\nx-amz-checksum-crc32:AAAAAA==\r\n\r\n")
	request = awsChunkedGatewayRequest(t, "https://s3.gregale.dev/assets/tampered.txt", streamingUnsignedTrailer, "x-amz-checksum-crc32", 11, tampered)
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusBadRequest || !strings.Contains(recorder.Body.String(), "BadDigest") {
		t.Fatalf("tampered trailer = %d %s", recorder.Code, recorder.Body.String())
	}
}

func TestGatewayAcceptsSignedAWSChunkedPayload(t *testing.T) {
	var uploaded []byte
	handler, _, _ := newGatewayTestHandler(t, state.ObjectBucketPermissionReadWrite, func(r *http.Request) (*http.Response, error) {
		uploaded, _ = io.ReadAll(r.Body)
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Etag": []string{`"etag"`}}, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
	})
	body := []byte("hello world")
	placeholder := []byte("b;chunk-signature=" + strings.Repeat("0", 64) + "\r\nhello world\r\n0;chunk-signature=" + strings.Repeat("0", 64) + "\r\n\r\n")
	request := awsChunkedGatewayRequest(t, "https://s3.gregale.dev/assets/signed.txt", streamingSignedPayload, "", int64(len(body)), placeholder)
	seed, err := parseSignatureOnly(request.Header.Get("Authorization"))
	if err != nil {
		t.Fatal(err)
	}
	key := deriveSigV4Key(testSecret, "20260907", "us-east-1", "s3")
	empty := sha256.Sum256(nil)
	digest := sha256.Sum256(body)
	scope := "20260907/us-east-1/s3/aws4_request"
	chunkString := "AWS4-HMAC-SHA256-PAYLOAD\n20260907T120000Z\n" + scope + "\n" + seed + "\n" + hex.EncodeToString(empty[:]) + "\n" + hex.EncodeToString(digest[:])
	chunkSignature := hex.EncodeToString(hmacSHA256(key, chunkString))
	zeroString := "AWS4-HMAC-SHA256-PAYLOAD\n20260907T120000Z\n" + scope + "\n" + chunkSignature + "\n" + hex.EncodeToString(empty[:]) + "\n" + hex.EncodeToString(empty[:])
	zeroSignature := hex.EncodeToString(hmacSHA256(key, zeroString))
	encoded := []byte("b;chunk-signature=" + chunkSignature + "\r\nhello world\r\n0;chunk-signature=" + zeroSignature + "\r\n\r\n")
	request.Body = io.NopCloser(bytes.NewReader(encoded))
	request.ContentLength = int64(len(encoded))

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK || string(uploaded) != string(body) {
		t.Fatalf("signed aws-chunked PUT = %d body=%s uploaded=%q", recorder.Code, recorder.Body.String(), uploaded)
	}
}

func TestGatewayAcceptsSignedAWSChunkedTrailer(t *testing.T) {
	var uploaded []byte
	handler, _, _ := newGatewayTestHandler(t, state.ObjectBucketPermissionReadWrite, func(r *http.Request) (*http.Response, error) {
		uploaded, _ = io.ReadAll(r.Body)
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Etag": []string{`"etag"`}}, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
	})
	body := []byte("hello world")
	checksumValue := "DUoRhQ=="
	placeholder := []byte("b;chunk-signature=" + strings.Repeat("0", 64) + "\r\nhello world\r\n0;chunk-signature=" + strings.Repeat("0", 64) + "\r\nx-amz-checksum-crc32:" + checksumValue + "\r\nx-amz-trailer-signature:" + strings.Repeat("0", 64) + "\r\n\r\n")
	request := awsChunkedGatewayRequest(t, "https://s3.gregale.dev/assets/signed-trailer.txt", streamingSignedPayloadTrailer, "x-amz-checksum-crc32", int64(len(body)), placeholder)
	seed, err := parseSignatureOnly(request.Header.Get("Authorization"))
	if err != nil {
		t.Fatal(err)
	}
	key := deriveSigV4Key(testSecret, "20260907", "us-east-1", "s3")
	empty := sha256.Sum256(nil)
	digest := sha256.Sum256(body)
	scope := "20260907/us-east-1/s3/aws4_request"
	chunkString := "AWS4-HMAC-SHA256-PAYLOAD\n20260907T120000Z\n" + scope + "\n" + seed + "\n" + hex.EncodeToString(empty[:]) + "\n" + hex.EncodeToString(digest[:])
	chunkSignature := hex.EncodeToString(hmacSHA256(key, chunkString))
	zeroString := "AWS4-HMAC-SHA256-PAYLOAD\n20260907T120000Z\n" + scope + "\n" + chunkSignature + "\n" + hex.EncodeToString(empty[:]) + "\n" + hex.EncodeToString(empty[:])
	zeroSignature := hex.EncodeToString(hmacSHA256(key, zeroString))
	canonicalTrailer := "x-amz-checksum-crc32:" + checksumValue + "\n"
	trailerDigest := sha256.Sum256([]byte(canonicalTrailer))
	trailerString := "AWS4-HMAC-SHA256-TRAILER\n20260907T120000Z\n" + scope + "\n" + zeroSignature + "\n" + hex.EncodeToString(trailerDigest[:])
	trailerSignature := hex.EncodeToString(hmacSHA256(key, trailerString))
	encoded := []byte("b;chunk-signature=" + chunkSignature + "\r\nhello world\r\n0;chunk-signature=" + zeroSignature + "\r\nx-amz-checksum-crc32:" + checksumValue + "\r\nx-amz-trailer-signature:" + trailerSignature + "\r\n\r\n")
	if len(encoded) != len(placeholder) {
		t.Fatalf("fixture changed encoded length: %d != %d", len(encoded), len(placeholder))
	}
	request.Body = io.NopCloser(bytes.NewReader(encoded))
	request.ContentLength = int64(len(encoded))

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK || string(uploaded) != string(body) {
		t.Fatalf("signed trailer PUT = %d body=%s uploaded=%q", recorder.Code, recorder.Body.String(), uploaded)
	}
}

func TestGatewayDeleteObjects(t *testing.T) {
	handler, _, provider := newGatewayTestHandler(t, state.ObjectBucketPermissionReadWrite, func(*http.Request) (*http.Response, error) {
		t.Fatal("DeleteObjects must use the provider abstraction")
		return nil, nil
	})
	body := []byte(`<Delete xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Object><Key>one.txt</Key></Object><Object><Key>folder/two.txt</Key></Object></Delete>`)
	sum := sha256.Sum256(body)
	request := httptest.NewRequest(http.MethodPost, "https://s3.gregale.dev/assets?delete=", bytes.NewReader(body))
	request.Host = "s3.gregale.dev"
	request.Header.Set("X-Amz-Content-Sha256", hex.EncodeToString(sum[:]))
	request.Header.Set("X-Amz-Date", "20260907T120000Z")
	checksum := crc32.NewIEEE()
	_, _ = checksum.Write(body)
	request.Header.Set("X-Amz-Checksum-Crc32", base64.StdEncoding.EncodeToString(checksum.Sum(nil)))
	request.Header.Set("X-Amz-Sdk-Checksum-Algorithm", "CRC32")
	if err := awsv4.NewSigner(func(o *awsv4.SignerOptions) { o.DisableURIPathEscaping = true }).SignHTTP(context.Background(), aws.Credentials{AccessKeyID: testAccess, SecretAccessKey: testSecret}, request, hex.EncodeToString(sum[:]), "s3", "us-east-1", time.Date(2026, 9, 7, 12, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), "<DeleteResult") || !strings.Contains(recorder.Body.String(), "<Key>one.txt</Key>") {
		t.Fatalf("DeleteObjects = %d %s", recorder.Code, recorder.Body.String())
	}
	// Entries run concurrently (ADR-20261025115958); the response keeps order.
	if slices.Sort(provider.deleted); strings.Join(provider.deleted, ",") != "folder/two.txt,one.txt" {
		t.Fatalf("deleted keys = %v", provider.deleted)
	}
	if strings.Index(recorder.Body.String(), "<Key>one.txt</Key>") > strings.Index(recorder.Body.String(), "<Key>folder/two.txt</Key>") {
		t.Fatalf("DeleteObjects reordered its entries: %s", recorder.Body.String())
	}

	quietBody := []byte(`<Delete><Object><Key>quiet.txt</Key></Object><Quiet>true</Quiet></Delete>`)
	quietSum := sha256.Sum256(quietBody)
	request = signedGatewayRequest(t, http.MethodPost, "https://s3.gregale.dev/assets?delete=", quietBody, hex.EncodeToString(quietSum[:]))
	md5sum := md5.Sum(quietBody) // #nosec G401 -- S3 Content-MD5 fixture.
	request.Header.Set("Content-MD5", base64.StdEncoding.EncodeToString(md5sum[:]))
	// Content-MD5 was added after signing intentionally: S3 permits integrity
	// headers that are not part of SignedHeaders and Gregale still verifies it.
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK || strings.Contains(recorder.Body.String(), "<Deleted>") {
		t.Fatalf("quiet DeleteObjects = %d %s", recorder.Code, recorder.Body.String())
	}

	missingBody := []byte(`<Delete><Object><Key>missing-integrity.txt</Key></Object></Delete>`)
	missingSum := sha256.Sum256(missingBody)
	request = signedGatewayRequest(t, http.MethodPost, "https://s3.gregale.dev/assets?delete=", missingBody, hex.EncodeToString(missingSum[:]))
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusBadRequest || !strings.Contains(recorder.Body.String(), "MissingContentMD5") {
		t.Fatalf("missing DeleteObjects integrity = %d %s", recorder.Code, recorder.Body.String())
	}
}

func TestGatewayConditionalDownloadStatuses(t *testing.T) {
	for _, status := range []int{http.StatusNotModified, http.StatusPreconditionFailed} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			handler, _, _ := newGatewayTestHandler(t, state.ObjectBucketPermissionRead, func(r *http.Request) (*http.Response, error) {
				if r.Header.Get("If-None-Match") != `"etag"` {
					t.Fatalf("conditional header not forwarded: %v", r.Header)
				}
				header := make(http.Header)
				header.Set("ETag", `"etag"`)
				header.Set("X-Goog-Generation", "provider-leak")
				return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(strings.NewReader("provider error body")), Request: r}, nil
			})
			request := signedGatewayRequest(t, http.MethodGet, "https://s3.gregale.dev/assets/file.txt", nil, "UNSIGNED-PAYLOAD")
			request.Header.Set("If-None-Match", `"etag"`)
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, request)
			if recorder.Code != status || recorder.Body.Len() != 0 || recorder.Header().Get("ETag") != `"etag"` || recorder.Header().Get("X-Goog-Generation") != "" {
				t.Fatalf("conditional status = %d headers=%v body=%q", recorder.Code, recorder.Header(), recorder.Body.String())
			}
		})
	}
}

func TestGatewayAcceptsBotocoreCanonicalHeaderFixture(t *testing.T) {
	handler, _, _ := newGatewayTestHandler(t, state.ObjectBucketPermissionRead, func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("fixture")), Request: r}, nil
	})
	request := httptest.NewRequest(http.MethodGet, "https://s3.gregale.dev/assets/botocore.txt", nil)
	request.Host = "s3.gregale.dev"
	request.Header.Set("X-Amz-Content-Sha256", "UNSIGNED-PAYLOAD")
	request.Header.Set("X-Amz-Date", "20260907T120000Z")
	// Fixed independently calculated canonical request with the same signed
	// header set emitted by botocore/AWS CLI. Keeping the wire value literal
	// prevents the Go signer used by most tests from validating itself.
	request.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=GRGAAAAAAAAAAAAAAAAA/20260907/us-east-1/s3/aws4_request, SignedHeaders=host;x-amz-content-sha256;x-amz-date, Signature=652d5e97ae07856d1bba97e6543fcf71a0706cc04ba747f8cc028d10e877de9d")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK || recorder.Body.String() != "fixture" {
		t.Fatalf("botocore fixture = %d %s", recorder.Code, recorder.Body.String())
	}
}

func TestGatewayAcceptsSDKWritesWithUnsignedContentLength(t *testing.T) {
	handler, _, _ := newGatewayTestHandler(t, state.ObjectBucketPermissionReadWrite, func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Etag": []string{`"etag"`}}, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
	})

	body := []byte("hello")
	sum := sha256.Sum256(body)
	signedAt := time.Date(2026, 9, 7, 12, 0, 0, 0, time.UTC)

	// Botocore does not sign content-length for PutObject. The transport still
	// supplies the length when the request reaches net/http, so verification
	// must not add it to the reconstructed canonical request.
	headerRequest := httptest.NewRequest(http.MethodPut, "https://s3.gregale.dev/assets/header.txt", bytes.NewReader(body))
	headerRequest.Host = "s3.gregale.dev"
	headerRequest.ContentLength = 0
	headerRequest.Header.Set("Content-Type", "text/plain")
	headerRequest.Header.Set("X-Amz-Content-Sha256", hex.EncodeToString(sum[:]))
	headerRequest.Header.Set("X-Amz-Date", "20260907T120000Z")
	if err := awsv4.NewSigner(func(o *awsv4.SignerOptions) { o.DisableURIPathEscaping = true }).SignHTTP(context.Background(), aws.Credentials{AccessKeyID: testAccess, SecretAccessKey: testSecret}, headerRequest, hex.EncodeToString(sum[:]), "s3", "us-east-1", signedAt); err != nil {
		t.Fatal(err)
	}
	headerRequest.ContentLength = int64(len(body))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, headerRequest)
	if recorder.Code != http.StatusOK {
		t.Fatalf("header-signed PUT = %d %s", recorder.Code, recorder.Body.String())
	}

	// The same distinction applies to a presigned URL whose signed headers
	// contain only host, which is the default botocore behavior.
	presignRequest := httptest.NewRequest(http.MethodPut, "https://s3.gregale.dev/assets/presigned-unsigned-length.txt", bytes.NewReader(body))
	presignRequest.Host = "s3.gregale.dev"
	presignRequest.ContentLength = 0
	query := presignRequest.URL.Query()
	query.Set("X-Amz-Expires", "300")
	presignRequest.URL.RawQuery = query.Encode()
	signedURL, signedHeaders, err := awsv4.NewSigner().PresignHTTP(context.Background(), aws.Credentials{AccessKeyID: testAccess, SecretAccessKey: testSecret}, presignRequest, "UNSIGNED-PAYLOAD", "s3", "us-east-1", signedAt)
	if err != nil {
		t.Fatal(err)
	}
	presigned, err := http.NewRequest(http.MethodPut, signedURL, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	presigned.Host = "s3.gregale.dev"
	presigned.ContentLength = int64(len(body))
	for name, values := range signedHeaders {
		for _, value := range values {
			if !strings.EqualFold(name, "Host") {
				presigned.Header.Add(name, value)
			}
		}
	}
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, presigned)
	if recorder.Code != http.StatusOK {
		t.Fatalf("presigned PUT = %d %s", recorder.Code, recorder.Body.String())
	}
}

func TestGatewayPublicMultipartLifecycle(t *testing.T) {
	handler, store, provider := newGatewayTestHandler(t, state.ObjectBucketPermissionReadWrite, func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/upload/") {
			if _, err := io.Copy(io.Discard, r.Body); err != nil {
				return nil, err
			}
			part := strings.TrimPrefix(r.URL.Path, "/upload/provider-upload-id/")
			header := make(http.Header)
			header.Set("ETag", `"etag-`+part+`"`)
			return &http.Response{StatusCode: http.StatusOK, Header: header, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
		}
		t.Fatalf("unexpected provider request: %s %s", r.Method, r.URL.String())
		return nil, nil
	})
	handler.multipartStore = newGatewayMultipartStore()

	recorder := httptest.NewRecorder()
	initiateRequest := signedGatewayRequest(t, http.MethodPost, "https://s3.gregale.dev/assets/archive.bin?uploads=", nil, "UNSIGNED-PAYLOAD")
	initiateRequest.Header.Set("Content-Type", "application/octet-stream")
	initiateRequest.Header.Set("Cache-Control", "public, max-age=60")
	initiateRequest.Header.Set("Content-Disposition", `attachment; filename="archive.bin"`)
	initiateRequest.Header.Set("Content-Encoding", "gzip")
	initiateRequest.Header.Set("Content-Language", "en")
	initiateRequest.Header.Set("X-Amz-Meta-Owner", "platform")
	initiateRequest.Header.Set("X-Amz-Tagging", "env=prod&team=core")
	signGatewayRequest(t, initiateRequest, "UNSIGNED-PAYLOAD")
	handler.ServeHTTP(recorder, initiateRequest)
	if recorder.Code != http.StatusOK {
		t.Fatalf("initiate = %d %s", recorder.Code, recorder.Body.String())
	}
	var initiated initiateMultipartResult
	if err := xml.Unmarshal(recorder.Body.Bytes(), &initiated); err != nil || initiated.UploadID == "" {
		t.Fatalf("initiate response = %q %v", recorder.Body.String(), err)
	}
	if len(provider.multipartCreates) != 1 {
		t.Fatalf("multipart creates = %d", len(provider.multipartCreates))
	}
	created := provider.multipartCreates[0].Metadata
	if created.ContentType != "application/octet-stream" || created.CacheControl != "public, max-age=60" || created.ContentDisposition != `attachment; filename="archive.bin"` || created.ContentEncoding != "gzip" || created.ContentLanguage != "en" || created.Metadata["owner"] != "platform" || created.Tags["env"] != "prod" || created.Tags["team"] != "core" {
		t.Fatalf("multipart metadata was not preserved: %+v", created)
	}

	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodPost, http.MethodDelete} {
		t.Run("wrong key "+method, func(t *testing.T) {
			body := []byte(nil)
			if method == http.MethodPost {
				body = []byte(`<CompleteMultipartUpload><Part><PartNumber>1</PartNumber><ETag>"etag-1"</ETag></Part></CompleteMultipartUpload>`)
			}
			target := "https://s3.gregale.dev/assets/wrong.bin?uploadId=" + initiated.UploadID
			if method == http.MethodPut {
				target += "&partNumber=1"
				body = []byte("part")
			}
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, signedGatewayRequest(t, method, target, body, "UNSIGNED-PAYLOAD"))
			if recorder.Code != http.StatusNotFound || !strings.Contains(recorder.Body.String(), "NoSuchUpload") {
				t.Fatalf("response = %d %s", recorder.Code, recorder.Body.String())
			}
		})
	}

	for partNumber, body := range map[int]string{1: strings.Repeat("a", int(api.MinMultipartPartBytes)), 2: "world"} {
		target := "https://s3.gregale.dev/assets/archive.bin?partNumber=" + strconv.Itoa(partNumber) + "&uploadId=" + initiated.UploadID
		recorder = httptest.NewRecorder()
		request := signedGatewayRequest(t, http.MethodPut, target, []byte(body), "UNSIGNED-PAYLOAD")
		if partNumber == 2 {
			checksum := crc32.NewIEEE()
			_, _ = checksum.Write([]byte(body))
			encoded := []byte(strconv.FormatInt(int64(len(body)), 16) + "\r\n" + body + "\r\n0\r\nx-amz-checksum-crc32:" + base64.StdEncoding.EncodeToString(checksum.Sum(nil)) + "\r\n\r\n")
			request = awsChunkedGatewayRequest(t, target, streamingUnsignedTrailer, "x-amz-checksum-crc32", int64(len(body)), encoded)
		}
		handler.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusOK || recorder.Header().Get("ETag") != `"etag-`+strconv.Itoa(partNumber)+`"` {
			t.Fatalf("part %d = %d headers=%v body=%s", partNumber, recorder.Code, recorder.Header(), recorder.Body.String())
		}
	}

	// ListParts is admitted and its page counted as egress like the other
	// listings (bug hunt 33: it skipped both).
	recorder = httptest.NewRecorder()
	store.admitted = nil
	served, listMetrics := handler.requestMetrics, &readEgressMetrics{}
	handler.requestMetrics = listMetrics
	handler.ServeHTTP(recorder, signedGatewayRequest(t, http.MethodGet, "https://s3.gregale.dev/assets/archive.bin?uploadId="+initiated.UploadID, nil, "UNSIGNED-PAYLOAD"))
	handler.requestMetrics = served
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), "<PartNumber>1</PartNumber>") || !strings.Contains(recorder.Body.String(), "<PartNumber>2</PartNumber>") {
		t.Fatalf("list parts = %d %s", recorder.Code, recorder.Body.String())
	}
	if !slices.Contains(store.admitted, "__list__") || listMetrics.delivered != int64(recorder.Body.Len()) {
		t.Fatalf("list parts admitted %v, recorded %d of %d bytes", store.admitted, listMetrics.delivered, recorder.Body.Len())
	}

	completeBody := []byte(`<CompleteMultipartUpload><Part><PartNumber>1</PartNumber><ETag>"etag-1"</ETag></Part><Part><PartNumber>2</PartNumber><ETag>"etag-2"</ETag></Part></CompleteMultipartUpload>`)
	badCompleteSum := sha256.Sum256([]byte("different completion body"))
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, signedGatewayRequest(t, http.MethodPost, "https://s3.gregale.dev/assets/archive.bin?uploadId="+initiated.UploadID, completeBody, hex.EncodeToString(badCompleteSum[:])))
	if recorder.Code != http.StatusBadRequest || !strings.Contains(recorder.Body.String(), "XAmzContentSHA256Mismatch") || len(provider.completedUploads) != 0 {
		t.Fatalf("tampered complete = %d %s completed=%v", recorder.Code, recorder.Body.String(), provider.completedUploads)
	}
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, signedGatewayRequest(t, http.MethodPost, "https://s3.gregale.dev/assets/archive.bin?uploadId="+initiated.UploadID, completeBody, "UNSIGNED-PAYLOAD"))
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), "CompleteMultipartUploadResult") || len(provider.completedUploads) != 1 {
		t.Fatalf("complete = %d %s completed=%v", recorder.Code, recorder.Body.String(), provider.completedUploads)
	}
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, signedGatewayRequest(t, http.MethodPost, "https://s3.gregale.dev/assets/archive.bin?uploadId="+initiated.UploadID, completeBody, hex.EncodeToString(badCompleteSum[:])))
	if recorder.Code != http.StatusBadRequest || !strings.Contains(recorder.Body.String(), "XAmzContentSHA256Mismatch") || len(provider.completedUploads) != 1 {
		t.Fatalf("tampered completed replay = %d %s completed=%v", recorder.Code, recorder.Body.String(), provider.completedUploads)
	}
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, signedGatewayRequest(t, http.MethodPost, "https://s3.gregale.dev/assets/archive.bin?uploadId="+initiated.UploadID, completeBody, "UNSIGNED-PAYLOAD"))
	if recorder.Code != http.StatusOK || len(provider.completedUploads) != 1 {
		t.Fatalf("idempotent complete = %d %s completed=%v", recorder.Code, recorder.Body.String(), provider.completedUploads)
	}

	// A second upload can be initiated for a different key and aborted without
	// leaking the provider upload identifier through the public response.
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, signedGatewayRequest(t, http.MethodPost, "https://s3.gregale.dev/assets/discard.bin?uploads=", nil, "UNSIGNED-PAYLOAD"))
	var discarded initiateMultipartResult
	if recorder.Code != http.StatusOK || xml.Unmarshal(recorder.Body.Bytes(), &discarded) != nil {
		t.Fatalf("second initiate = %d %s", recorder.Code, recorder.Body.String())
	}
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, signedGatewayRequest(t, http.MethodDelete, "https://s3.gregale.dev/assets/discard.bin?uploadId="+discarded.UploadID, nil, "UNSIGNED-PAYLOAD"))
	if recorder.Code != http.StatusNoContent || len(provider.abortedUploads) != 1 {
		t.Fatalf("abort = %d %s aborted=%v", recorder.Code, recorder.Body.String(), provider.abortedUploads)
	}
}

func (s *gatewayMultipartStore) BeginObjectMultipartPart(ctx context.Context, account, bucket, id, token string, part int32, size, maxObject int64, p api.ObjectStoragePolicy) error {
	if err := s.AdmitObjectMultipartPart(ctx, account, bucket, id, part, size, maxObject, p); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	u := s.uploads[id]
	if u.State != state.ObjectMultipartActive || s.pending[id][part] != "" {
		return state.ErrConflict
	}
	if s.pending[id] == nil {
		s.pending[id] = map[int32]string{}
	}
	s.pending[id][part] = token
	u.PartRevision++
	s.uploads[id] = u
	return nil
}
func (s *gatewayMultipartStore) SettleObjectMultipartPart(_ context.Context, account, id string, part int32, token string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.uploads[id].AccountID != account || s.pending[id][part] != token {
		return state.ErrConflict
	}
	delete(s.pending[id], part)
	return nil
}
func (s *gatewayMultipartStore) PrepareObjectMultipartCompletion(ctx context.Context, u state.ObjectMultipartUpload, token string, size int64, parts []api.ObjectMultipartCompletedPart, p api.ObjectStoragePolicy) (state.ObjectMultipartUpload, error) {
	s.mu.Lock()
	pending := len(s.pending[u.ID]) != 0 || s.uploads[u.ID].PartRevision != u.PartRevision
	s.mu.Unlock()
	if pending {
		return state.ObjectMultipartUpload{}, state.ErrConflict
	}
	if err := s.AdmitObjectMultipartCompletion(ctx, u.AccountID, u.BucketID, u.ID, u.Key, size, p); err != nil {
		return state.ObjectMultipartUpload{}, err
	}
	operation := state.ObjectMultipartCompleting
	if !u.CompletionConditions.Empty() {
		operation = state.ObjectMultipartCompletingConditional
	}
	claimed, err := s.ClaimObjectMultipartUpload(ctx, u.AccountID, u.AppID, u.BucketID, u.ID, token, operation, parts, false)
	if err == nil {
		err = s.SetObjectMultipartUploadSize(ctx, u.ID, token, size)
		claimed.SizeBytes = size
		claimed.CompletionConditions = u.CompletionConditions
		s.mu.Lock()
		s.uploads[u.ID] = claimed
		s.mu.Unlock()
	}
	return claimed, err
}
func (s *gatewayMultipartStore) ObjectMultipartAbortReady(_ context.Context, id, token string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u := s.uploads[id]
	if u.State != state.ObjectMultipartAborting || u.LeaseToken != token {
		return false, state.ErrConflict
	}
	return len(s.pending[id]) == 0, nil
}
func (s *gatewayMultipartStore) FinishVerifiedObjectMultipartAbort(ctx context.Context, id, token string) error {
	return s.FinishObjectMultipartUpload(ctx, id, token, state.ObjectMultipartAborted)
}

func (s *gatewayMultipartStore) RejectObjectMultipartCompletion(_ context.Context, id, token, code string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u := s.uploads[id]
	if u.State != state.ObjectMultipartCompletingConditional || u.LeaseToken != token {
		return state.ErrConflict
	}
	u.State, u.CompletionErrorCode, u.LeaseToken = state.ObjectMultipartAborting, code, ""
	s.uploads[id] = u
	return nil
}
