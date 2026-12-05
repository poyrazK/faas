package apidserver

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/jobresult"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/s3gateway"
	"github.com/onebox-faas/faas/pkg/secretbox"
)

type jobObjectReader struct {
	body      string
	readBytes *int
}

func (r jobObjectReader) ReadObject(_ context.Context, _, _ string) (io.ReadCloser, error) {
	if r.readBytes != nil {
		return &countedJobReadCloser{Reader: strings.NewReader(r.body), readBytes: r.readBytes}, nil
	}
	return io.NopCloser(strings.NewReader(r.body)), nil
}

type countedJobReadCloser struct {
	io.Reader
	readBytes *int
}

func (r *countedJobReadCloser) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	*r.readBytes += n
	return n, err
}

func (r *countedJobReadCloser) Close() error { return nil }

func TestJobManagedObjectManifestAndVerification(t *testing.T) {
	uri := "obj://123e4567-e89b-12d3-a456-426614174000/123e4567-e89b-12d3-a456-426614174001/results/task.json"
	app, bucket, key, err := parseJobManagedObjectURI(uri)
	if err != nil || app == "" || bucket == "" || key != "results/task.json" {
		t.Fatalf("parse = %q %q %q, %v", app, bucket, key, err)
	}
	if _, _, _, err := parseJobManagedObjectURI("obj://other-account/bucket/key"); err == nil {
		t.Fatal("accepted non-UUID bucket identity")
	}
	body := `[{"input_id":"first","input_ref":"data/first"}]`
	digest := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(body)))
	inputs, err := readJobInputManifest(context.Background(), jobObjectReader{body: body}, bucket, key, digest)
	if err != nil || len(inputs) != 1 || inputs[0].ID != "first" {
		t.Fatalf("inputs = %+v, %v", inputs, err)
	}
	if _, err := readJobInputManifest(context.Background(), jobObjectReader{body: body}, bucket, key, "sha256:"+strings.Repeat("0", 64)); err == nil {
		t.Fatal("accepted wrong input checksum")
	}
	unknownField := `[{"input_id":"first","input_ref":"data/first","extra":"ignored"}]`
	unknownSHA := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(unknownField)))
	if _, err := readJobInputManifest(context.Background(), jobObjectReader{body: unknownField}, bucket, key, unknownSHA); err == nil {
		t.Fatal("accepted undeclared external input field")
	}
	artifact := jobresult.Artifact{Name: "part", URI: uri, SizeBytes: int64(len(body)), SHA256: digest}
	if _, err := verifyJobManagedArtifact(context.Background(), jobObjectReader{body: body}, bucket, key, artifact); err != nil {
		t.Fatal(err)
	}
	artifact.SizeBytes++
	if _, err := verifyJobManagedArtifact(context.Background(), jobObjectReader{body: body}, bucket, key, artifact); err == nil {
		t.Fatal("accepted wrong artifact size")
	}
	readBytes := 0
	artifact.SizeBytes = 3
	if _, err := verifyJobManagedArtifact(context.Background(), jobObjectReader{
		body: strings.Repeat("x", 1<<20), readBytes: &readBytes,
	}, bucket, key, artifact); !errors.Is(err, errJobManagedArtifactMismatch) {
		t.Fatalf("oversized artifact error = %v", err)
	}
	if readBytes != 4 {
		t.Fatalf("oversized object read %d bytes, want declared size plus one", readBytes)
	}
}

func TestJobManagedObjectsThroughRunAndDownloadAPI(t *testing.T) {
	e := setup(t, api.PlanHobby)
	provider := &fakeObjectProvider{objects: map[string][]byte{}}
	e.s.WithObjectStorage(objectRegistry(t, provider, &fakeObjectProvider{}, "external"))
	setS3Flag(t, e, true)
	bucket := reserveRecoveryBucket(t, e)
	ctx := context.Background()
	if _, err := e.store.ClaimObjectBucket(ctx, bucket.AccountID, bucket.AppID, bucket.ID, "job-seed", "provisioning"); err != nil {
		t.Fatal(err)
	}
	if err := e.store.FinishObjectBucket(ctx, bucket.ID, "job-seed", "ready"); err != nil {
		t.Fatal(err)
	}
	qualifyObjectAccounting(t, e, bucket.ID)

	name := seedJob(t, e, "managed-object-job", "registry.example/worker:v1")
	uriPrefix := fmt.Sprintf("obj://%s/%s/", bucket.AppID, bucket.ID)
	inputsBody := []byte(`[{"input_id":"first","input_ref":"data/first"},{"input_id":"second","input_ref":"data/second"}]`)
	provider.objects["inputs.json"] = inputsBody
	inputSHA := fmt.Sprintf("sha256:%x", sha256.Sum256(inputsBody))
	request := api.CreateJobRunRequest{InputManifestURI: uriPrefix + "inputs.json", InputManifestSHA256: inputSHA}
	path := "/v1/jobs/" + name + "/runs"
	bad := request
	bad.InputManifestSHA256 = "sha256:" + strings.Repeat("0", 64)
	if rec := e.do(t, http.MethodPost, path, bad, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("wrong manifest digest = %d: %s", rec.Code, rec.Body.String())
	}
	missing := request
	missing.InputManifestURI = uriPrefix + "missing.json"
	if rec := e.do(t, http.MethodPost, path, missing, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("missing input manifest = %d: %s", rec.Code, rec.Body.String())
	}
	rec := e.do(t, http.MethodPost, path, request, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create external-input run = %d: %s", rec.Code, rec.Body.String())
	}
	var run api.JobRunResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &run); err != nil {
		t.Fatal(err)
	}
	if run.Tasks != 2 || run.InputManifestURI != request.InputManifestURI || run.InputManifestSHA256 != inputSHA || run.InputDigest == "" {
		t.Fatalf("run manifest evidence = %+v", run)
	}
	rec = e.do(t, http.MethodGet, path+"/"+run.ID+"/tasks", nil, nil)
	var listed api.ListJobTasksResponse
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &listed) != nil || len(listed.Tasks) != 2 ||
		listed.Tasks[0].InputID != "first" || listed.Tasks[1].InputID != "second" {
		t.Fatalf("assigned inputs = %d %s", rec.Code, rec.Body.String())
	}

	output := []byte("verified result bytes")
	provider.objects["outputs/first.bin"] = output
	outputSHA := fmt.Sprintf("sha256:%x", sha256.Sum256(output))
	manifest, err := json.Marshal(jobresult.Manifest{Version: 1, Artifacts: []jobresult.Artifact{{
		Name: "result", URI: uriPrefix + "outputs/first.bin", SizeBytes: int64(len(output)), SHA256: outputSHA,
	}}})
	if err != nil {
		t.Fatal(err)
	}
	instanceID, lease := uuid.NewString(), uuid.NewString()
	if err := e.store.JobTaskMarkClaimed(ctx, run.ID, 0, instanceID, lease, time.Now().Add(time.Minute), "test-node"); err != nil {
		t.Fatal(err)
	}
	if err := e.store.JobTaskCompleteClaimedWithLogs(ctx, run.ID, 0, instanceID, lease,
		"succeeded", 0, "", "", "", false, time.Now(), manifest); err != nil {
		t.Fatal(err)
	}
	downloadPath := fmt.Sprintf("%s/%s/tasks/0/artifacts/result/download", path, run.ID)
	rec = e.do(t, http.MethodGet, downloadPath, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("managed download = %d: %s", rec.Code, rec.Body.String())
	}
	var download api.JobArtifactDownloadResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &download); err != nil || download.SHA256 != outputSHA || download.SizeBytes != int64(len(output)) || download.Download.URL == "" {
		t.Fatalf("download response = %+v, %v", download, err)
	}
	provider.objects["outputs/first.bin"] = []byte("changed")
	if rec := e.do(t, http.MethodGet, downloadPath, nil, nil); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("changed output object = %d: %s", rec.Code, rec.Body.String())
	}
	delete(provider.objects, "outputs/first.bin")
	if rec := e.do(t, http.MethodGet, downloadPath, nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("missing output object = %d: %s", rec.Code, rec.Body.String())
	}
}

func TestJobManagedArtifactThroughMeteredGateway(t *testing.T) {
	e := setup(t, api.PlanScale)
	identity, teardown := withTestIdentities(t)
	t.Cleanup(teardown)
	output := "abc"
	var providerReads atomic.Int64
	var closeFenceOnRead atomic.Bool
	var stored atomic.Pointer[string]
	stored.Store(&output)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || !strings.HasSuffix(r.URL.Path, "/result.json") {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		providerReads.Add(1)
		if closeFenceOnRead.Swap(false) {
			e.store.SetObjectStorageTimelineForTest("00000003")
		}
		data := stored.Load()
		if data == nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(*data)))
		w.Header().Set("Cache-Control", "public, max-age=300")
		_, _ = io.WriteString(w, *data)
	}))
	t.Cleanup(upstream.Close)

	var gateway http.Handler
	public := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { gateway.ServeHTTP(w, r) }))
	t.Cleanup(public.Close)
	since := time.Now().UTC().Add(-time.Second)
	policy := api.ObjectStoragePolicy{
		AccountingMode: api.ObjectStorageGatewaySafetyV1, GatewayMeteringSince: &since,
		MaxAccountBytes: 100, MaxBucketBytes: 100, MaxAccountKeys: 10,
		MaxMonthlyRequests: 100, MaxMonthlyEgressBytes: 3, MaxMonthlyAuthorizations: 100, MaxReportAgeSeconds: 3600,
	}
	registry, err := objectstorage.NewRegistry(objectstorage.Config{
		Accounting: &policy, PublicEndpoint: public.URL, Transfer: objectstorage.ObjectTransferConfig{Profile: "proxied"},
		DefaultRegion: "us-east-1", Defaults: map[string]string{"us-east-1": "test"},
		Backends: []objectstorage.BackendConfig{{
			ID: "test", Driver: "s3", Region: "us-east-1", Namespace: "test", Endpoint: upstream.URL,
			S3Region: "us-east-1", PathStyle: true, AllowHTTP: true, AccessKeyEnv: "TEST_KEY", SecretKeyEnv: "TEST_SECRET",
		}},
	}, func(string) string { return "fixture-secret" }, map[string]objectstorage.Factory{"s3": objectstorage.NewS3})
	if err != nil {
		t.Fatal(err)
	}
	e.s.WithObjectStorage(registry)
	setS3Flag(t, e, true)
	gateway, err = s3gateway.New(s3gateway.Config{
		Registry: registry, Store: e.store, RequestMetrics: e.store,
		SpoolDir: t.TempDir(),
		OpenSecret: func(blob []byte) (string, error) {
			ns, data, err := secretbox.OpenBytes(identity, blob)
			if err != nil || ns != s3gateway.CredentialSecretNamespace {
				return "", errors.New("invalid fixture credential")
			}
			return string(data), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx := t.Context()
	bucket := reserveRecoveryBucket(t, e)
	if _, err := e.store.ClaimObjectBucket(ctx, bucket.AccountID, bucket.AppID, bucket.ID, "job-seed", "provisioning"); err != nil {
		t.Fatal(err)
	}
	if err := e.store.FinishObjectBucket(ctx, bucket.ID, "job-seed", "ready"); err != nil {
		t.Fatal(err)
	}
	accounting := e.store
	if err := accounting.ClaimObjectInventory(ctx, bucket.ID, "initial"); err != nil {
		t.Fatal(err)
	}
	if err := accounting.FinishObjectInventory(ctx, bucket.ID, "initial", int64(len(output)), 1); err != nil {
		t.Fatal(err)
	}

	name := seedJob(t, e, "gateway-artifact-job", "registry.example/worker:v1")
	run := seedJobRun(t, e, name, 1)
	digest := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(output)))
	manifest, err := json.Marshal(jobresult.Manifest{Version: 1, Artifacts: []jobresult.Artifact{{
		Name: "report", URI: fmt.Sprintf("obj://%s/%s/result.json", bucket.AppID, bucket.ID),
		SizeBytes: int64(len(output)), SHA256: digest,
	}}})
	if err != nil {
		t.Fatal(err)
	}
	instanceID, lease := uuid.NewString(), uuid.NewString()
	if err := e.store.JobTaskMarkClaimed(ctx, run, 0, instanceID, lease, time.Now().Add(time.Minute), "test-node"); err != nil {
		t.Fatal(err)
	}
	if err := e.store.JobTaskCompleteClaimedWithLogs(ctx, run, 0, instanceID, lease, "succeeded", 0, "", "", "", false, time.Now(), manifest); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/v1/jobs/%s/runs/%s/tasks/0/artifacts/report/download", name, run)
	scoped, hash, err := api.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.store.CreateAPIKey(ctx, e.acct.ID, hash, "no-bucket-grant", []string{api.ScopeAppsRead, api.ScopeStorageRead}); err != nil {
		t.Fatal(err)
	}
	denied := e.do(t, http.MethodGet, path, nil, map[string]string{"Authorization": "Bearer " + scoped})
	if denied.Code != http.StatusForbidden || providerReads.Load() != 0 || !strings.Contains(denied.Body.String(), "object_storage_access_denied") {
		t.Fatalf("missing bucket grant: status=%d reads=%d", denied.Code, providerReads.Load())
	}
	if err := e.store.BootstrapObjectStorageTimeline(ctx); err != nil {
		t.Fatal(err)
	}
	e.store.SetObjectStorageTimelineForTest("00000002")
	fenced := e.do(t, http.MethodGet, path, nil, nil)
	if fenced.Code != http.StatusServiceUnavailable || !strings.Contains(fenced.Body.String(), "object_storage_restore_fenced") || providerReads.Load() != 0 {
		t.Fatalf("closed restore fence: status=%d provider reads=%d", fenced.Code, providerReads.Load())
	}
	if _, err := e.store.AcceptObjectStorageTimeline(ctx, "fixture"); err != nil {
		t.Fatal(err)
	}
	registry.Accounting.MaxMonthlyAuthorizations = 1
	limited := e.do(t, http.MethodGet, path, nil, nil)
	if limited.Code != http.StatusPaymentRequired || !strings.Contains(limited.Body.String(), "authorizations") || providerReads.Load() != 0 {
		t.Fatalf("one authorization left: status=%d provider reads=%d", limited.Code, providerReads.Load())
	}
	registry.Accounting.MaxMonthlyAuthorizations = policy.MaxMonthlyAuthorizations
	closeFenceOnRead.Store(true)
	fenced = e.do(t, http.MethodGet, path, nil, nil)
	if fenced.Code != http.StatusServiceUnavailable || !strings.Contains(fenced.Body.String(), "object_storage_restore_fenced") ||
		strings.Contains(fenced.Body.String(), "X-Amz-Signature") || providerReads.Load() != 1 {
		t.Fatalf("timeline changed during verification: status=%d provider reads=%d", fenced.Code, providerReads.Load())
	}
	if _, err := e.store.AcceptObjectStorageTimeline(ctx, "fixture"); err != nil {
		t.Fatal(err)
	}
	stored.Store(nil)
	missing := e.do(t, http.MethodGet, path, nil, nil)
	if missing.Code != http.StatusNotFound || strings.Contains(missing.Body.String(), "X-Amz-Signature") {
		t.Fatalf("missing object had status=%d, want 404 without a capability", missing.Code)
	}
	oversized := "too large"
	stored.Store(&oversized)
	tooLarge := e.do(t, http.MethodGet, path, nil, nil)
	if tooLarge.Code != http.StatusUnprocessableEntity || strings.Contains(tooLarge.Body.String(), "X-Amz-Signature") {
		t.Fatalf("oversized object had status=%d, want 422 without a capability", tooLarge.Code)
	}
	stored.Store(&output)
	rec := e.do(t, http.MethodGet, path, nil, nil)
	var result api.JobArtifactDownloadResponse
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &result) != nil ||
		result.Name != "report" || result.SizeBytes != int64(len(output)) || result.SHA256 != digest ||
		!strings.HasPrefix(result.Download.URL, public.URL+"/") || rec.Header().Get("Cache-Control") != "no-store" || providerReads.Load() != 4 {
		t.Fatalf("expected verified gateway-only URL, status=%d, provider reads=%d", rec.Code, providerReads.Load())
	}

	fetch := func(wantStatus int, wantBody string) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, result.Download.Method, result.Download.URL, nil)
		if err != nil {
			t.Fatal("could not build fixture download")
		}
		for key, value := range result.Download.Headers {
			req.Header.Set(key, value)
		}
		res, err := public.Client().Do(req)
		if err != nil {
			t.Fatal("fixture download failed")
		}
		defer func() { _ = res.Body.Close() }()
		body, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != wantStatus || wantBody != "" && string(body) != wantBody {
			t.Fatalf("gateway fetch status=%d, want %d", res.StatusCode, wantStatus)
		}
		if wantStatus == http.StatusOK && res.Header.Get("Cache-Control") != "private, no-store, no-transform" {
			t.Fatal("download could be cached rather than going through gateway admission")
		}
	}
	// Change the original key after issuance. No byte of either replacement
	// should be delivered or counted as customer egress.
	stored.Store(&oversized)
	fetch(http.StatusPreconditionFailed, "")
	changed := "xyz" // Same length: only the SHA-256 check can detect this change.
	stored.Store(&changed)
	fetch(http.StatusPreconditionFailed, "")
	stored.Store(&output)
	fetch(http.StatusOK, output)

	// Verification alone left enough quota for the single successful GET.
	fetch(http.StatusPaymentRequired, "")
	rec = e.do(t, http.MethodGet, path, nil, nil)
	if rec.Code != http.StatusPaymentRequired || !strings.Contains(rec.Body.String(), "object_storage_budget_reached") {
		t.Fatalf("budget refusal status=%d body=%s", rec.Code, rec.Body.String())
	}
	receipt := e.do(t, http.MethodGet, "/v1/account/object-storage-usage", nil, nil)
	if receipt.Code != http.StatusOK {
		t.Fatalf("storage usage status=%d, body=%s", receipt.Code, receipt.Body.String())
	}
	var usage struct {
		Usage struct {
			EgressBytes int64 `json:"egress_bytes"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(receipt.Body.Bytes(), &usage); err != nil || usage.Usage.EgressBytes != int64(len(output)) {
		t.Fatalf("expected only the successful download to count as egress, body=%s", receipt.Body.String())
	}
}
