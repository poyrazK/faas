package apidserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/object"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

type fakeObjectProvider struct {
	created              []string
	accessed             []string
	objects              map[string][]byte
	createErr, deleteErr error
	multipartConditions  []api.ObjectWriteConditions
	multipartErr         error
	multipartParts       objectstorage.MultipartPartsPage
	multipartCompleted   []string
	multipartAborted     []string
}

func (p *fakeObjectProvider) ReadObject(_ context.Context, b, key string) (io.ReadCloser, error) {
	p.accessed = append(p.accessed, b)
	data, ok := p.objects[key]
	if !ok {
		return nil, objectstorage.ErrNotFound
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

func (p *fakeObjectProvider) CreateBucket(_ context.Context, b string) error {
	p.created = append(p.created, b)
	return p.createErr
}
func (p *fakeObjectProvider) DeleteBucket(_ context.Context, b string) error {
	p.accessed = append(p.accessed, b)
	if len(p.objects) > 0 {
		return objectstorage.ErrNotEmpty
	}
	return p.deleteErr
}
func (p *fakeObjectProvider) ListObjects(_ context.Context, b, prefix, cursor string, limit int32) (objectstorage.ObjectPage, error) {
	p.accessed = append(p.accessed, b)
	if p.objects != nil {
		items := make([]objectstorage.Object, 0, len(p.objects))
		for key, data := range p.objects {
			if strings.HasPrefix(key, prefix) {
				items = append(items, objectstorage.Object{Key: key, Size: int64(len(data))})
			}
		}
		return objectstorage.ObjectPage{Items: items}, nil
	}
	return objectstorage.ObjectPage{Items: []objectstorage.Object{{Key: prefix + "file", Size: 3}}, NextCursor: "next"}, nil
}
func (p *fakeObjectProvider) DeleteObject(_ context.Context, b, key string) error {
	p.accessed = append(p.accessed, b)
	delete(p.objects, key)
	return nil
}
func (p *fakeObjectProvider) Presign(_ context.Context, b string, r objectstorage.SignRequest) (objectstorage.SignedRequest, error) {
	p.accessed = append(p.accessed, b)
	return objectstorage.SignedRequest{URL: "https://storage.example.test/signed", Method: r.Method, Headers: map[string]string{}, ExpiresAt: time.Now().Add(time.Minute)}, nil
}
func (p *fakeObjectProvider) EnsureMultipartUpload(_ context.Context, b string, r objectstorage.MultipartCreateRequest) (string, error) {
	p.accessed = append(p.accessed, b)
	if p.multipartErr != nil {
		return "", p.multipartErr
	}
	return "provider-" + r.SessionID, nil
}
func (p *fakeObjectProvider) PresignMultipartPart(_ context.Context, b string, r objectstorage.MultipartPartRequest) (objectstorage.SignedRequest, error) {
	p.accessed = append(p.accessed, b)
	if p.multipartErr != nil {
		return objectstorage.SignedRequest{}, p.multipartErr
	}
	return objectstorage.SignedRequest{URL: "https://storage.example.test/part", Method: "PUT", Headers: map[string]string{"Content-Length": strconv.FormatInt(r.SizeBytes, 10)}, ExpiresAt: time.Now().Add(time.Minute)}, nil
}
func (p *fakeObjectProvider) ListMultipartParts(_ context.Context, b string, _ objectstorage.MultipartListPartsRequest) (objectstorage.MultipartPartsPage, error) {
	p.accessed = append(p.accessed, b)
	if p.multipartErr != nil {
		return objectstorage.MultipartPartsPage{}, p.multipartErr
	}
	return p.multipartParts, nil
}
func (p *fakeObjectProvider) CompleteMultipartUpload(_ context.Context, b string, r objectstorage.MultipartCompleteRequest) error {
	p.accessed = append(p.accessed, b)
	if p.multipartErr == nil {
		p.multipartCompleted = append(p.multipartCompleted, r.SessionID)
	}
	return p.multipartErr
}
func (p *fakeObjectProvider) AbortMultipartUpload(_ context.Context, b string, r objectstorage.MultipartAbortRequest) error {
	p.accessed = append(p.accessed, b)
	if p.multipartErr == nil {
		p.multipartAborted = append(p.multipartAborted, r.ProviderUploadID)
	}
	return p.multipartErr
}

func objectRegistry(t *testing.T, a, b objectstorage.Provider, defaultID string) *objectstorage.Registry {
	return objectRegistryWithFeed(t, a, b, defaultID, true)
}

func objectRegistryWithFeed(t *testing.T, a, b objectstorage.Provider, defaultID string, feed bool) *objectstorage.Registry {
	t.Helper()
	return objectRegistryConfigured(t, a, b, defaultID, feed, false)
}

func objectRegistryConfigured(t *testing.T, a, b objectstorage.Provider, defaultID string, feed, conditional bool) *objectstorage.Registry {
	t.Helper()
	backends := []objectstorage.BackendConfig{}
	for _, id := range []string{"external", "ceph"} {
		backend := objectstorage.BackendConfig{ID: id, Driver: id, Region: "us-east-1", Namespace: id, Endpoint: "https://" + id + ".example.test", S3Region: "us-east-1"}
		backend.ConditionalMultipart = conditional && id == defaultID
		if feed {
			backend.UsageReportsPath = "/var/spool/faas/" + id + "-usage.json"
		}
		backends = append(backends, backend)
	}
	policy := api.ObjectStoragePolicy{MaxAccountBytes: 1000, MaxBucketBytes: 500, MaxAccountKeys: 100, MaxMonthlyCostMillicents: 1000, MaxMonthlyRequests: 1000, MaxMonthlyEgressBytes: 1000, MaxMonthlyAuthorizations: 1000, MaxReportAgeSeconds: 3600}
	r, err := objectstorage.NewRegistry(objectstorage.Config{Accounting: &policy, DefaultRegion: "us-east-1", Defaults: map[string]string{"us-east-1": defaultID}, MaxUploadBytes: 100, Backends: backends}, func(string) string { return "" }, map[string]objectstorage.Factory{"external": func(objectstorage.BackendConfig, func(string) string) (objectstorage.Provider, error) { return a, nil }, "ceph": func(objectstorage.BackendConfig, func(string) string) (objectstorage.Provider, error) { return b, nil }})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestObjectStorageUnconfiguredUsageFeedBlocksNewBucketsButNotCleanup(t *testing.T) {
	e := setup(t, api.PlanHobby)
	setS3Flag(t, e, true)
	createApp(t, e, "storage-readiness")
	provider := &fakeObjectProvider{}
	e.s.WithObjectStorage(objectRegistry(t, provider, &fakeObjectProvider{}, "external"))
	path := "/v1/apps/storage-readiness/buckets"
	bucket := bucketResponse(t, e.do(t, "POST", path, map[string]any{"name": "existing"}, nil), 201)

	e.s.WithObjectStorage(objectRegistryWithFeed(t, provider, &fakeObjectProvider{}, "external", false))
	var catalog api.ObjectBucketList
	response := e.do(t, "GET", path, nil, nil)
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &catalog) != nil || catalog.Enabled || len(catalog.Items) != 1 {
		t.Fatalf("catalog with missing usage feed = %d %s", response.Code, response.Body.String())
	}
	var capabilities api.CapabilitiesResponse
	response = e.do(t, "GET", "/v1/capabilities", nil, nil)
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &capabilities) != nil || capabilityByKey(t, capabilities, "object-storage").Enabled {
		t.Fatalf("capability with missing usage feed = %d %s", response.Code, response.Body.String())
	}
	response = e.do(t, "POST", path, map[string]any{"name": "new"}, nil)
	if response.Code != 503 || !strings.Contains(response.Body.String(), "object_storage_usage_stale") || len(provider.created) != 1 {
		t.Fatalf("new bucket with missing usage feed = %d %s", response.Code, response.Body.String())
	}
	// Idempotent retries and deletion of existing buckets remain available.
	bucketResponse(t, e.do(t, "POST", path, map[string]any{"name": "existing"}, nil), 200)
	provider.objects = map[string][]byte{}
	if response := e.do(t, "DELETE", path+"/"+bucket.ID, nil, nil); response.Code != 204 {
		t.Fatalf("cleanup with missing usage feed = %d %s", response.Code, response.Body.String())
	}
}
func bucketResponse(t *testing.T, r *httptest.ResponseRecorder, status int) object.BucketView {
	t.Helper()
	if r.Code != status {
		t.Fatalf("got %d want %d: %s", r.Code, status, r.Body.String())
	}
	var b object.BucketView
	if err := json.Unmarshal(r.Body.Bytes(), &b); err != nil {
		t.Fatal(err)
	}
	return b
}

func TestObjectStorageLifecycleAndProviderSwitch(t *testing.T) {
	e := setup(t, api.PlanHobby)
	if err := e.s.runtimeConfig.apply(runtimeConfigS3, json.RawMessage("true")); err != nil {
		t.Fatal(err)
	}
	createApp(t, e, "bucket-app")
	a, b := &fakeObjectProvider{}, &fakeObjectProvider{}
	e.s.WithObjectStorage(objectRegistry(t, a, b, "external"))
	path := "/v1/apps/bucket-app/buckets"
	first := bucketResponse(t, e.do(t, "POST", path, map[string]any{"name": "assets"}, nil), 201)
	if first.State != "ready" || first.Scope != "default" || len(a.created) != 1 {
		t.Fatal(first, a.created)
	}
	e.s.WithObjectStorage(objectRegistry(t, a, b, "ceph"))
	retry := bucketResponse(t, e.do(t, "POST", path, map[string]any{"name": "assets"}, nil), 200)
	if retry.ID != first.ID || len(a.created) != 1 || len(b.created) != 0 {
		t.Fatal("retry changed placement")
	}
	bucketResponse(t, e.do(t, "POST", path, map[string]any{"name": "new-assets"}, nil), 201)
	if len(b.created) != 1 {
		t.Fatal("new default ignored")
	}
	r := e.do(t, "GET", path+"/"+first.ID+"/objects?prefix=folder%2F", nil, nil)
	if r.Code != 200 || len(a.accessed) != 1 || len(b.accessed) != 0 {
		t.Fatal("wrong provider", r.Code, r.Body.String())
	}
	if strings.Contains(e.do(t, "GET", path, nil, nil).Body.String(), "backend") {
		t.Fatal("operator placement leaked")
	}
	if r = e.do(t, "DELETE", "/v1/apps/bucket-app", nil, nil); r.Code != 409 {
		t.Fatal("app orphaned buckets", r.Code)
	}
	a.objects = map[string][]byte{} // empty listing: the 409 below is the provider's own refusal
	a.deleteErr = objectstorage.ErrNotEmpty
	if r = e.do(t, "DELETE", path+"/"+first.ID, nil, nil); r.Code != 409 {
		t.Fatal(r.Code, r.Body.String())
	}
	if r = e.do(t, "GET", path+"/"+first.ID+"/objects", nil, nil); r.Code != 200 {
		t.Fatal("nonempty bucket not restored", r.Code)
	}
	a.deleteErr = nil
	if r = e.do(t, "DELETE", path+"/"+first.ID, nil, nil); r.Code != 204 {
		t.Fatal(r.Code, r.Body.String())
	}
	if r = e.do(t, "GET", path+"/"+first.ID+"/objects", nil, nil); r.Code != 404 {
		t.Fatal(r.Code)
	}
}

func TestObjectS3CredentialLifecycle(t *testing.T) {
	e := setupSecrets(t, api.PlanHobby)
	if err := e.s.runtimeConfig.apply(runtimeConfigS3, json.RawMessage("true")); err != nil {
		t.Fatal(err)
	}
	createApp(t, e, "s3-credential-app")
	e.s.WithObjectStorage(objectRegistry(t, &fakeObjectProvider{}, &fakeObjectProvider{}, "external"))
	bucketPath := "/v1/apps/s3-credential-app/buckets"
	bucket := bucketResponse(t, e.do(t, "POST", bucketPath, map[string]any{"name": "assets"}, nil), 201)
	credentialPath := bucketPath + "/" + bucket.ID + "/s3-credentials"

	createdResponse := e.do(t, "POST", credentialPath, api.CreateObjectS3CredentialRequest{Label: "production uploader", Permission: api.ObjectBucketPermissionReadWrite}, nil)
	if createdResponse.Code != 201 || createdResponse.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("create credential = %d headers=%v body=%s", createdResponse.Code, createdResponse.Header(), createdResponse.Body.String())
	}
	var created api.ObjectS3CredentialSecret
	if err := json.Unmarshal(createdResponse.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^GRGA[A-Z2-7]{16}$`).MatchString(created.AccessKeyID) || len(created.SecretAccessKey) != 40 {
		t.Fatalf("invalid credential shape: access=%q secret_length=%d", created.AccessKeyID, len(created.SecretAccessKey))
	}
	if created.BucketID != bucket.ID || created.Status != state.ObjectS3CredentialStatusActive || created.Endpoint != "https://s3.gregale.dev" || created.Region != "us-east-1" || created.AddressingStyle != "path" {
		t.Fatalf("unexpected credential response: %+v", created)
	}

	listResponse := e.do(t, "GET", credentialPath, nil, nil)
	var list api.ObjectS3CredentialList
	if listResponse.Code != 200 || json.Unmarshal(listResponse.Body.Bytes(), &list) != nil || len(list.Items) != 1 || list.Items[0].ID != created.ID {
		t.Fatalf("list credential = %d %s", listResponse.Code, listResponse.Body.String())
	}
	if strings.Contains(listResponse.Body.String(), created.SecretAccessKey) || strings.Contains(listResponse.Body.String(), "secret_access_key") {
		t.Fatal("one-time S3 secret leaked through list endpoint")
	}

	if response := e.do(t, "DELETE", credentialPath+"/"+created.ID, nil, nil); response.Code != 204 {
		t.Fatalf("revoke credential = %d %s", response.Code, response.Body.String())
	}
	if _, _, err := e.store.ResolveObjectS3Credential(context.Background(), created.AccessKeyID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("revoked credential still resolves: %v", err)
	}
	listResponse = e.do(t, "GET", credentialPath, nil, nil)
	if listResponse.Code != 200 || strings.Contains(listResponse.Body.String(), created.AccessKeyID) {
		t.Fatalf("revoked credential still listed = %d %s", listResponse.Code, listResponse.Body.String())
	}
}

func TestObjectStorageComputeBindingLifecycle(t *testing.T) {
	_, teardown := withTestIdentities(t)
	defer teardown()
	e := setupSecrets(t, api.PlanHobby)
	if err := e.s.runtimeConfig.apply(runtimeConfigS3, json.RawMessage("true")); err != nil {
		t.Fatal(err)
	}
	app := createApp(t, e, "compute-binding-app")
	e.s.WithObjectStorage(objectRegistry(t, &fakeObjectProvider{}, &fakeObjectProvider{}, "external"))
	bucketPath := "/v1/apps/compute-binding-app/buckets"
	bucket := bucketResponse(t, e.do(t, "POST", bucketPath, map[string]any{"name": "assets"}, nil), 201)
	bindingPath := bucketPath + "/" + bucket.ID + "/compute-bindings"
	notifier := &runtimeConfigNotifyStub{}
	e.s.notif = notifier

	createdResponse := e.do(t, "POST", bindingPath, api.CreateObjectStorageComputeBindingRequest{Permission: api.ObjectBucketPermissionReadWrite}, nil)
	if createdResponse.Code != 201 || createdResponse.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("create compute binding = %d headers=%v body=%s", createdResponse.Code, createdResponse.Header(), createdResponse.Body.String())
	}
	var created api.ObjectStorageComputeBinding
	if err := json.Unmarshal(createdResponse.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Prefix != "GREGALE_S3_ASSETS" || created.Scope != state.DefaultEnvScope || created.Credential.Permission != api.ObjectBucketPermissionReadWrite {
		t.Fatalf("unexpected binding: %+v", created)
	}
	var change db.RuntimeConfigChangedPayload
	if notifier.channel != db.NotifySecretRotated || json.Unmarshal([]byte(notifier.payload), &change) != nil ||
		change.AppID != app.ID || change.AccountID != e.acct.ID || change.Kind != "binding_created" || change.Scope != state.DefaultEnvScope || change.Key != "" {
		t.Fatalf("binding runtime notification = %q %q", notifier.channel, notifier.payload)
	}
	rows, err := e.store.ListAppSecretsInScope(context.Background(), e.acct.ID, app.ID, state.DefaultEnvScope)
	if err != nil || len(rows) != 6 {
		t.Fatalf("managed secret rows = %d, err=%v", len(rows), err)
	}
	for _, row := range rows {
		if row.ManagedObjectStorageCredentialID != created.ID {
			t.Fatalf("secret %s owner = %q, want %q", row.Key, row.ManagedObjectStorageCredentialID, created.ID)
		}
	}
	if response := e.do(t, "PUT", "/v1/apps/compute-binding-app/secrets/GREGALE_S3_ASSETS_BUCKET", api.PutAppSecretRequest{Value: "tamper"}, nil); response.Code != 409 {
		t.Fatalf("managed secret overwrite = %d %s", response.Code, response.Body.String())
	}
	if _, err := e.store.CreateDeployment(context.Background(), state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:binding-test", Status: state.DeployLive}); err != nil {
		t.Fatal(err)
	}

	rotatedResponse := e.do(t, "POST", bindingPath+"/"+created.ID+"/rotate", struct{}{}, nil)
	if rotatedResponse.Code != 200 {
		t.Fatalf("rotate compute binding = %d %s", rotatedResponse.Code, rotatedResponse.Body.String())
	}
	var rotated api.ObjectStorageComputeBinding
	if err := json.Unmarshal(rotatedResponse.Body.Bytes(), &rotated); err != nil {
		t.Fatal(err)
	}
	if rotated.ID != created.ID || rotated.Credential.AccessKeyID == created.Credential.AccessKeyID || !rotated.RotationPending {
		t.Fatalf("rotation did not replace access key: before=%q after=%q", created.Credential.AccessKeyID, rotated.Credential.AccessKeyID)
	}
	if _, _, err := e.store.ResolveObjectS3Credential(context.Background(), created.Credential.AccessKeyID); err != nil {
		t.Fatalf("old access key during live overlap: %v", err)
	}
	listResponse := e.do(t, "GET", bindingPath, nil, nil)
	var listed api.ObjectStorageComputeBindingList
	if listResponse.Code != 200 || json.Unmarshal(listResponse.Body.Bytes(), &listed) != nil || len(listed.Items) != 1 || !listed.Items[0].RotationPending {
		t.Fatalf("pending binding list = %d %s", listResponse.Code, listResponse.Body.String())
	}
	retryResponse := e.do(t, "POST", bindingPath+"/"+created.ID+"/rotate", struct{}{}, nil)
	if retryResponse.Code != 200 {
		t.Fatalf("retry compute binding rotation = %d %s", retryResponse.Code, retryResponse.Body.String())
	}
	var retried api.ObjectStorageComputeBinding
	if err := json.Unmarshal(retryResponse.Body.Bytes(), &retried); err != nil {
		t.Fatal(err)
	}
	if retried.Credential.AccessKeyID != rotated.Credential.AccessKeyID || !retried.RotationPending {
		t.Fatalf("retry created another key: %+v", retried)
	}

	if response := e.do(t, "DELETE", bindingPath+"/"+created.ID, nil, nil); response.Code != 204 {
		t.Fatalf("delete compute binding = %d %s", response.Code, response.Body.String())
	}
	rows, err = e.store.ListAppSecretsInScope(context.Background(), e.acct.ID, app.ID, state.DefaultEnvScope)
	if err != nil || len(rows) != 0 {
		t.Fatalf("managed secrets after delete = %d, err=%v", len(rows), err)
	}
	if _, _, err := e.store.ResolveObjectS3Credential(context.Background(), rotated.Credential.AccessKeyID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("rotated access key still resolves after delete: %v", err)
	}
	if _, _, err := e.store.ResolveObjectS3Credential(context.Background(), created.Credential.AccessKeyID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("previous access key still resolves after delete: %v", err)
	}
}

func TestObjectStorageComputeBindingRotationWithoutLiveDeployment(t *testing.T) {
	_, teardown := withTestIdentities(t)
	defer teardown()
	e := setupSecrets(t, api.PlanHobby)
	if err := e.s.runtimeConfig.apply(runtimeConfigS3, json.RawMessage("true")); err != nil {
		t.Fatal(err)
	}
	createApp(t, e, "undeployed-binding-app")
	e.s.WithObjectStorage(objectRegistry(t, &fakeObjectProvider{}, &fakeObjectProvider{}, "external"))
	bucketPath := "/v1/apps/undeployed-binding-app/buckets"
	bucket := bucketResponse(t, e.do(t, "POST", bucketPath, map[string]any{"name": "assets"}, nil), 201)
	bindingPath := bucketPath + "/" + bucket.ID + "/compute-bindings"
	createdResponse := e.do(t, "POST", bindingPath, api.CreateObjectStorageComputeBindingRequest{Permission: api.ObjectBucketPermissionReadWrite}, nil)
	if createdResponse.Code != 201 {
		t.Fatalf("create binding = %d %s", createdResponse.Code, createdResponse.Body.String())
	}
	var created api.ObjectStorageComputeBinding
	if err := json.Unmarshal(createdResponse.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	rotatedResponse := e.do(t, "POST", bindingPath+"/"+created.ID+"/rotate", struct{}{}, nil)
	if rotatedResponse.Code != 200 {
		t.Fatalf("rotate binding = %d %s", rotatedResponse.Code, rotatedResponse.Body.String())
	}
	var rotated api.ObjectStorageComputeBinding
	if err := json.Unmarshal(rotatedResponse.Body.Bytes(), &rotated); err != nil {
		t.Fatal(err)
	}
	if rotated.RotationPending || rotated.Credential.AccessKeyID == created.Credential.AccessKeyID {
		t.Fatalf("undeployed rotation = %+v", rotated)
	}
	if _, _, err := e.store.ResolveObjectS3Credential(context.Background(), created.Credential.AccessKeyID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("old undeployed key still resolves: %v", err)
	}
}

// Resident instances of a superseded deployment with nothing live used to make
// every rotation retry fail 503; they now get the rolling refresh a live app
// gets, and the previous key stays valid until that refresh completes.
func TestObjectStorageComputeBindingRotationResidentWithoutLiveDeployment(t *testing.T) {
	_, teardown := withTestIdentities(t)
	defer teardown()
	e := setupSecrets(t, api.PlanHobby)
	if err := e.s.runtimeConfig.apply(runtimeConfigS3, json.RawMessage("true")); err != nil {
		t.Fatal(err)
	}
	app := createApp(t, e, "resident-binding-app")
	e.s.WithObjectStorage(objectRegistry(t, &fakeObjectProvider{}, &fakeObjectProvider{}, "external"))
	ctx := context.Background()
	old, err := e.store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, Status: state.DeploySuperseded, ImageDigest: appTaskTestDigest})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.CreateInstance(ctx, app.ID, old.ID, "running", 512, state.DefaultLocalNodeName, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	bucketPath := "/v1/apps/resident-binding-app/buckets"
	bucket := bucketResponse(t, e.do(t, "POST", bucketPath, map[string]any{"name": "assets"}, nil), 201)
	bindingPath := bucketPath + "/" + bucket.ID + "/compute-bindings"
	createdResponse := e.do(t, "POST", bindingPath, api.CreateObjectStorageComputeBindingRequest{Permission: api.ObjectBucketPermissionReadWrite}, nil)
	if createdResponse.Code != 201 {
		t.Fatalf("create binding = %d %s", createdResponse.Code, createdResponse.Body.String())
	}
	var created api.ObjectStorageComputeBinding
	if err := json.Unmarshal(createdResponse.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	for attempt := 0; attempt < 2; attempt++ {
		rotatedResponse := e.do(t, "POST", bindingPath+"/"+created.ID+"/rotate", struct{}{}, nil)
		if rotatedResponse.Code != 200 {
			t.Fatalf("rotate attempt %d = %d %s", attempt, rotatedResponse.Code, rotatedResponse.Body.String())
		}
		var rotated api.ObjectStorageComputeBinding
		if err := json.Unmarshal(rotatedResponse.Body.Bytes(), &rotated); err != nil {
			t.Fatal(err)
		}
		if !rotated.RotationPending {
			t.Fatalf("resident rotation must wait for the runtime refresh: %+v", rotated)
		}
	}
	if _, _, err := e.store.ResolveObjectS3Credential(ctx, created.Credential.AccessKeyID); err != nil {
		t.Fatalf("previous key must keep resolving until the refresh completes: %v", err)
	}
}

func TestObjectStorageFailuresAndAuthorization(t *testing.T) {
	_, teardown := withTestIdentities(t)
	defer teardown()
	e := setup(t, api.PlanHobby)
	if err := e.s.runtimeConfig.apply(runtimeConfigS3, json.RawMessage("true")); err != nil {
		t.Fatal(err)
	}
	createApp(t, e, "bucket-auth")
	createApp(t, e, "different-app")
	path := "/v1/apps/bucket-auth/buckets"
	if r := e.do(t, "POST", path, map[string]any{"name": "assets"}, nil); r.Code != 503 {
		t.Fatal(r.Code)
	}
	a, b := &fakeObjectProvider{createErr: objectstorage.ErrUnavailable}, &fakeObjectProvider{}
	e.s.WithObjectStorage(objectRegistry(t, a, b, "external"))
	// A temporary provider failure is retried, so the bucket is accepted as
	// provisioning and the client waits for it (Hunt 33 H33-22).
	if accepted := bucketResponse(t, e.do(t, "POST", path, map[string]any{"name": "assets"}, nil), 202); accepted.State != "provisioning" {
		t.Fatalf("accepted bucket state = %q, want provisioning", accepted.State)
	}
	a.createErr = nil
	if r := e.do(t, "POST", path, map[string]any{"name": "assets"}, nil); r.Code != 409 {
		t.Fatal("retry bypassed cooldown", r.Code)
	}
	var pending api.ObjectBucketList
	if err := json.Unmarshal(e.do(t, "GET", path, nil, nil).Body.Bytes(), &pending); err != nil || len(pending.Items) != 1 {
		t.Fatal(err, pending)
	}
	if r := e.do(t, "DELETE", path+"/"+pending.Items[0].ID, nil, nil); r.Code != 204 {
		t.Fatal("failed provisioning cleanup", r.Code)
	}
	first := bucketResponse(t, e.do(t, "POST", path, map[string]any{"name": "assets"}, nil), 201)
	if len(a.created) != 2 || len(a.accessed) != 1 || a.accessed[0] != a.created[0] {
		t.Fatal("failed bucket not cleaned up")
	}
	qualifyObjectAccounting(t, e, first.ID)
	sign := path + "/" + first.ID + "/signed-url"
	if r := e.do(t, "POST", sign, map[string]any{"method": "PUT", "key": "file", "size_bytes": 101}, nil); r.Code != 400 {
		t.Fatal(r.Code)
	}
	if r := e.do(t, "POST", sign, map[string]any{"method": "PUT", "key": "file", "size_bytes": 10}, nil); r.Code != 200 || r.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(r.Code, r.Body.String())
	}
	if r := e.do(t, "GET", "/v1/apps/different-app/buckets/"+first.ID+"/objects", nil, nil); r.Code != 404 {
		t.Fatal("cross app access", r.Code)
	}
	other, err := e.store.CreateAccount(context.Background(), "other-bucket@example.test", api.PlanHobby)
	if err != nil {
		t.Fatal(err)
	}
	pt, hash, _ := api.GenerateAPIKey()
	_, err = e.store.CreateAPIKey(context.Background(), other.ID, hash, "other", api.ScopesAdminOnly)
	if err != nil {
		t.Fatal(err)
	}
	if r := e.do(t, "GET", path, nil, map[string]string{"Authorization": "Bearer " + pt}); r.Code != 404 {
		t.Fatal("cross account access", r.Code)
	}
	pt, hash, _ = api.GenerateAPIKey()
	readKey, err := e.store.CreateAPIKey(context.Background(), e.acct.ID, hash, "read-only", []string{api.ScopeStorageRead})
	if err != nil {
		t.Fatal(err)
	}
	headers := map[string]string{"Authorization": "Bearer " + pt}
	managerPlaintext, managerHash, _ := api.GenerateAPIKey()
	if _, err = e.store.CreateAPIKey(context.Background(), e.acct.ID, managerHash, "storage-manager", []string{api.ScopeStorageManage}); err != nil {
		t.Fatal(err)
	}
	managerHeaders := map[string]string{"Authorization": "Bearer " + managerPlaintext}
	if r := e.do(t, "POST", sign, map[string]any{"method": "GET", "key": "file"}, headers); r.Code != 403 {
		t.Fatal("ungranted key read bucket", r.Code, r.Body.String())
	}
	grantPath := path + "/" + first.ID + "/access-grants/" + readKey.ID
	if r := e.do(t, "PUT", grantPath, api.SetObjectBucketAccessGrantRequest{Permission: api.ObjectBucketPermissionRead}, managerHeaders); r.Code != 200 {
		t.Fatal("grant read key", r.Code, r.Body.String())
	}
	if r := e.do(t, "GET", path+"/"+first.ID+"/access-grants", nil, headers); r.Code != 403 {
		t.Fatal("data key managed grants", r.Code)
	}
	var grantList api.ObjectBucketAccessGrantList
	grantResponse := e.do(t, "GET", path+"/"+first.ID+"/access-grants", nil, managerHeaders)
	if grantResponse.Code != 200 || json.Unmarshal(grantResponse.Body.Bytes(), &grantList) != nil || len(grantList.Items) != 1 {
		t.Fatal("manager grant list", grantResponse.Code, grantResponse.Body.String())
	}
	var visible api.ObjectBucketList
	visibleResponse := e.do(t, "GET", path, nil, headers)
	if visibleResponse.Code != 200 || json.Unmarshal(visibleResponse.Body.Bytes(), &visible) != nil || len(visible.Items) != 1 || visible.Items[0].ID != first.ID {
		t.Fatal("grant-filtered bucket list", visibleResponse.Code, visibleResponse.Body.String())
	}
	if r := e.do(t, "POST", sign, map[string]any{"method": "GET", "key": "file"}, headers); r.Code != 200 {
		t.Fatal(r.Code, r.Body.String())
	}
	if r := e.do(t, "POST", sign, map[string]any{"method": "PUT", "key": "file", "size_bytes": 10}, headers); r.Code != 403 {
		t.Fatal("read key uploaded", r.Code)
	}
	if r := e.do(t, "DELETE", path+"/"+first.ID, nil, headers); r.Code != 403 {
		t.Fatal("read key deleted", r.Code)
	}
	if r := e.do(t, "DELETE", grantPath, nil, managerHeaders); r.Code != 204 {
		t.Fatal("manager revoked grant", r.Code, r.Body.String())
	}
	if r := e.do(t, "POST", sign, map[string]any{"method": "GET", "key": "file"}, headers); r.Code != 403 {
		t.Fatal("revoked grant still authorized", r.Code, r.Body.String())
	}
}

func qualifyObjectAccounting(t *testing.T, e testEnv, bucket string) {
	t.Helper()
	p := api.ObjectStoragePolicy{MaxAccountBytes: 1000, MaxBucketBytes: 500, MaxAccountKeys: 100, MaxMonthlyCostMillicents: 1000, MaxMonthlyRequests: 1000, MaxMonthlyEgressBytes: 1000, MaxMonthlyAuthorizations: 1000, MaxReportAgeSeconds: 3600}
	e.s.objectStorage.Accounting = p
	st := any(e.store).(state.ObjectStorageAccountingStore)
	ctx := context.Background()
	if err := st.ClaimObjectInventory(ctx, bucket, "fixture"); err != nil {
		t.Fatal(err)
	}
	if err := st.FinishObjectInventory(ctx, bucket, "fixture", 0, 0); err != nil {
		t.Fatal(err)
	}
	snapshot, err := st.ObjectUsage(ctx, e.acct.ID, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range snapshot.Buckets {
		r := api.ObjectStorageUsageReport{AccountID: e.acct.ID, BackendID: b.Bucket.BackendID, BackendFingerprint: b.Bucket.BackendFingerprint, Source: "fixture", PeriodStart: state.ObjectStoragePeriod(time.Now()), ObservedAt: time.Now().Add(-time.Second)}
		if err := st.RecordObjectUsageReport(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
}

func (p *fakeObjectProvider) CompleteConditionalMultipartUpload(ctx context.Context, b string, r objectstorage.MultipartCompleteRequest, c api.ObjectWriteConditions) error {
	p.multipartConditions = append(p.multipartConditions, c)
	return p.CompleteMultipartUpload(ctx, b, r)
}

// Production-us rc.294: every bucket since 10-14 stalled on a provider that
// refused the platform's credentials (error_code configuration), while
// capabilities kept advertising object storage and each create left another
// row stuck in provisioning (Hunt 14 H14-14).
func TestObjectStorageProviderCredentialRefusalWithdrawsTheCapability(t *testing.T) {
	e := setup(t, api.PlanHobby)
	setS3Flag(t, e, true)
	createApp(t, e, "storage-creds")
	provider := &fakeObjectProvider{createErr: objectstorage.ErrConfiguration}
	e.s.WithObjectStorage(objectRegistry(t, provider, &fakeObjectProvider{}, "external"))
	path := "/v1/apps/storage-creds/buckets"
	objectCapability := func() bool {
		t.Helper()
		var capabilities api.CapabilitiesResponse
		response := e.do(t, "GET", "/v1/capabilities", nil, nil)
		if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &capabilities) != nil {
			t.Fatalf("capabilities = %d %s", response.Code, response.Body.String())
		}
		return capabilityByKey(t, capabilities, "object-storage").Enabled
	}
	if !objectCapability() {
		t.Fatal("object storage should be advertised before the provider refuses credentials")
	}
	if r := e.do(t, "POST", path, map[string]any{"name": "first"}, nil); r.Code != 503 {
		t.Fatalf("create on refused credentials = %d %s", r.Code, r.Body.String())
	}
	if objectCapability() {
		t.Fatal("capabilities still advertise object storage after the provider refused credentials")
	}
	r := e.do(t, "POST", path, map[string]any{"name": "second"}, nil)
	if r.Code != 503 || !strings.Contains(r.Body.String(), "refusing the platform's credentials") || len(provider.created) != 1 {
		t.Fatalf("second create = %d %s (provider calls %d)", r.Code, r.Body.String(), len(provider.created))
	}
	var catalog api.ObjectBucketList
	if err := json.Unmarshal(e.do(t, "GET", path, nil, nil).Body.Bytes(), &catalog); err != nil || len(catalog.Items) != 1 {
		t.Fatalf("buckets after a refused create = %v %+v; want only the first row", err, catalog.Items)
	}
	provider.createErr = nil
	if r := e.do(t, "DELETE", path+"/"+catalog.Items[0].ID, nil, nil); r.Code != 204 {
		t.Fatalf("cleanup = %d %s", r.Code, r.Body.String())
	}
	if !objectCapability() {
		t.Fatal("a successful provider operation should restore the capability")
	}
}
