package object

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/objectchecksum"
	"github.com/onebox-faas/faas/pkg/objectmultipart"
	"github.com/onebox-faas/faas/pkg/objectnode"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/s3gateway"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
)

type signedPartDownloadHost struct {
	*storageControlHost
	app      state.App
	identity *agekey.Identity
}

func (h signedPartDownloadHost) LoadApp(_ http.ResponseWriter, _ *http.Request, _ state.Account, _ string) (state.App, bool) {
	return h.app, true
}

func (h signedPartDownloadHost) HostHMACKey() []byte {
	return []byte("signed-download-plan-fixture")
}

func (h signedPartDownloadHost) RequireScope(...string) func(httpkit.AccountHandler) httpkit.AccountHandler {
	return func(next httpkit.AccountHandler) httpkit.AccountHandler { return next }
}

func (h signedPartDownloadHost) StorageCredentialRecipients() ([]*agekey.Recipient, string, error) {
	return []*agekey.Recipient{h.identity.Recipient()}, "signed-part-test", nil
}

func TestSignedPartDownloadEndToEnd(t *testing.T) {
	storageControlStores(t, func(t *testing.T, st state.Store) {
		ctx := t.Context()
		const physical, key = "physical", "parts/object"
		node, err := objectnode.Open(filepath.Join(t.TempDir(), "node"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = node.Close() })
		if err := node.CreateBucket(physical); err != nil {
			t.Fatal(err)
		}
		layout := objectchecksum.Policy{Algorithm: "SHA256", Type: objectchecksum.Composite}
		upload, err := node.CreateMultipart(physical, key, objectnode.MultipartOptions{Checksum: layout})
		if err != nil {
			t.Fatal(err)
		}
		var completion objectnode.MultipartCompletion
		var selectedChecksum string
		for i, body := range []string{strings.Repeat("x", int(api.MinMultipartPartBytes)), "tail"} {
			digest := sha256.Sum256([]byte(body))
			checksum := base64.StdEncoding.EncodeToString(digest[:])
			number := int32(i + 1)
			part, err := node.UploadPart(ctx, physical, key, upload.ID, number, strings.NewReader(body), int64(len(body)),
				objectnode.PutOptions{ChecksumAlgorithm: layout.Algorithm, Checksum: checksum})
			if err != nil {
				t.Fatal(err)
			}
			completion.Parts = append(completion.Parts, objectmultipart.Part{PartNumber: number, ETag: part.Object.ETag, Checksum: checksum})
			selectedChecksum = checksum
		}
		o, err := node.CompleteMultipart(ctx, physical, key, upload.ID, completion, nil)
		if err != nil {
			t.Fatal(err)
		}
		native, err := s3gateway.NewDiskHandler(s3gateway.DiskConfig{
			Store: node, AccessKeyID: "node-key", SecretAccessKey: "node-secret", Region: "us-east-1", MinFreeBytes: 1,
		})
		if err != nil {
			t.Fatal(err)
		}
		var upstreamCalls atomic.Int32
		var wrongRange atomic.Bool
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			upstreamCalls.Add(1)
			if wrongRange.Load() && r.Method == http.MethodGet {
				w.Header().Set("ETag", o.ETag)
				w.Header().Set("X-Amz-Mp-Parts-Count", "2")
				w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-3/%d", o.Size))
				w.Header().Set("Content-Length", "4")
				w.WriteHeader(http.StatusPartialContent)
				_, _ = io.WriteString(w, "leak")
				return
			}
			native.ServeHTTP(w, r)
		}))
		defer upstream.Close()
		_, bucket, policy := seedOwnedPartRecoveryBucket(t, st.(ownedPartRecoveryStore), upstream.URL, physical)
		config := receiptRecoveryBackend(upstream.URL, false)
		config.VerifiedDownloadSHA256, config.VerifiedMultipartDownloadSHA256, config.ResumableVerifiedDownloads = true, true, true
		registry := receiptRecoveryRegistry(t, policy, config)
		var timeShift atomic.Int64
		number := int32(2)
		req := api.ObjectSignRequest{Method: "GET", Key: key, PartNumber: &number, IfMatch: o.ETag, ExpiresIn: 60, ChecksumMode: "ENABLED"}
		blockedIssue, redeemOrdinary, blockedPlan, blockedBatch, _ := newSignedDownloadFixture(t, st, registry, bucket, &timeShift)
		selection := api.ObjectDownloadPlanRequest{Key: key, IfMatch: o.ETag}
		beforeRollout := upstreamCalls.Load()
		blockedPlan(selection, http.StatusNotImplemented)
		blockedIssue(req, http.StatusNotImplemented)
		blockedBatch(api.ObjectDownloadPartBatchRequest{
			ObjectDownloadPlanRequest: selection, ExpiresIn: 60, Parts: []api.ObjectDownloadPartProof{{PartNumber: number, Proof: "proof"}},
		}, http.StatusNotImplemented)
		if upstreamCalls.Load() != beforeRollout {
			t.Fatal("part operation contacted storage before the rollout gate opened")
		}
		ordinary := blockedIssue(api.ObjectSignRequest{Method: http.MethodHead, Key: key, ExpiresIn: 60}, http.StatusOK)
		if status, _, _ := redeemOrdinary(ordinary, nil); status != http.StatusOK {
			t.Fatalf("ordinary object URL failed with rollout gate off: %d", status)
		}
		registry = receiptRecoveryRegistry(t, policy, config)
		registry.SignedPartDownloadsEnabled = true
		issue, redeem, plan, _, _ := newSignedDownloadFixture(t, st, registry, bucket, &timeShift)
		signed := issue(req, http.StatusOK)
		if signed.Headers["If-Match"] != o.ETag || signed.UploadID != "" || strings.Contains(signed.URL, "/physical/") {
			t.Fatal("read grant exposed native identity or lacked its ETag")
		}
		status, header, body := redeem(signed, nil)
		if status != http.StatusPartialContent || body != "tail" || header.Get("X-Amz-Checksum-Sha256") != selectedChecksum ||
			header.Get("Content-Range") != fmt.Sprintf("bytes %d-%d/%d", api.MinMultipartPartBytes, o.Size-1, o.Size) {
			t.Fatal("part download mismatch", status, header, body)
		}
		before := upstreamCalls.Load()
		if status, _, _ = redeem(signed, func(r *http.Request) {
			q := r.URL.Query()
			q.Set("partNumber", "1")
			r.URL.RawQuery = q.Encode()
		}); status != http.StatusForbidden || upstreamCalls.Load() != before {
			t.Fatal("changed selector reached storage", status)
		}
		if status, _, _ = redeem(signed, func(r *http.Request) { r.Header.Set("Range", "bytes=0-3") }); status != http.StatusForbidden || upstreamCalls.Load() != before {
			t.Fatal("added range reached storage", status)
		}
		wrongRange.Store(true)
		if status, _, body = redeem(signed, nil); status != http.StatusBadGateway || strings.Contains(body, "leak") {
			t.Fatal("different range returned object bytes", status, body)
		}
		wrongRange.Store(false)
		planned := plan(api.ObjectDownloadPlanRequest{Key: key, IfMatch: o.ETag}, http.StatusOK)
		resume := req
		resume.ChecksumMode = ""
		resume.PartResumeRange = &api.ObjectDownloadPartResumeRange{Start: o.Size - 2, End: o.Size - 1}
		suffix := issue(resume, http.StatusOK, planned.PartProofs[1])
		if status, header, body := redeem(suffix, nil); status != http.StatusPartialContent || body != "il" ||
			header.Get("Content-Range") != resume.PartResumeRange.ContentRangeHeader(o.Size) {
			t.Fatal("owned node suffix download mismatch", status, header, body)
		}
		suffix = issue(resume, http.StatusOK, planned.PartProofs[1])
		if _, err := node.Put(ctx, physical, key, strings.NewReader("new"), 3, objectnode.PutOptions{}); err != nil {
			t.Fatal(err)
		}
		if status, _, body = redeem(signed, nil); status != http.StatusPreconditionFailed || body == "new" {
			t.Fatal("replacement escaped the ETag binding", status, body)
		}
		if status, _, body = redeem(suffix, nil); status != http.StatusPreconditionFailed || body == "new" {
			t.Fatal("replacement escaped the suffix ETag binding", status, body)
		}
		issue(req, http.StatusPreconditionFailed)
		timeShift.Store(int64(2 * time.Minute))
		before = upstreamCalls.Load()
		if status, _, _ = redeem(signed, nil); status != http.StatusForbidden || upstreamCalls.Load() != before {
			t.Fatal("expired grant reached storage", status)
		}
	})
}

func newSignedDownloadFixture(t *testing.T, st state.Store, registry *objectstorage.Registry, bucket state.ObjectBucket, timeShift *atomic.Int64) (
	func(api.ObjectSignRequest, int, ...string) api.ObjectSignedRequest,
	func(api.ObjectSignedRequest, func(*http.Request)) (int, http.Header, string),
	func(api.ObjectDownloadPlanRequest, int) api.ObjectDownloadPlan,
	func(api.ObjectDownloadPartBatchRequest, int) api.ObjectDownloadPartBatch,
	*http.Client,
) {
	t.Helper()
	ctx := t.Context()
	account, err := st.AccountByID(ctx, bucket.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	client := newSignedDownloadGateway(t, st, registry, identity, timeShift)
	svc := &Service{Host: signedPartDownloadHost{storageControlHost: &storageControlHost{store: st, registry: registry, enabled: true},
		identity: identity, app: state.App{ID: bucket.AppID}}}
	call := func(path string, handler httpkit.AccountHandler, input any, status int, proof ...string) []byte {
		t.Helper()
		body, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(string(body)))
		r.SetPathValue("bucket", bucket.ID)
		r = r.WithContext(authmw.WithPrincipal(ctx, account, nil, nil))
		for _, value := range proof {
			r.Header.Add(api.ObjectDownloadPartProofHeader, value)
		}
		w := httptest.NewRecorder()
		handler(w, r, account)
		if w.Code != status {
			t.Fatal("unexpected control response", w.Code, w.Body.String())
		}
		return w.Body.Bytes()
	}
	issue := func(req api.ObjectSignRequest, status int, proof ...string) api.ObjectSignedRequest {
		t.Helper()
		body := call("/signed-url", svc.SignBucketObject, req, status, proof...)
		var signed api.ObjectSignedRequest
		if status == http.StatusOK && json.Unmarshal(body, &signed) != nil {
			t.Fatal("invalid signed URL response")
		}
		return signed
	}
	plan := func(req api.ObjectDownloadPlanRequest, status int) api.ObjectDownloadPlan {
		t.Helper()
		body := call("/download-plan", svc.PlanBucketObjectDownload, req, status)
		var result api.ObjectDownloadPlan
		if status == http.StatusOK && json.Unmarshal(body, &result) != nil {
			t.Fatal("invalid download plan response")
		}
		return result
	}
	batch := func(req api.ObjectDownloadPartBatchRequest, status int) api.ObjectDownloadPartBatch {
		t.Helper()
		body := call("/download-plan/parts", svc.SignBucketDownloadParts, req, status)
		var result api.ObjectDownloadPartBatch
		if status == http.StatusOK && json.Unmarshal(body, &result) != nil {
			t.Fatal("invalid download part batch response")
		}
		return result
	}
	redeem := func(signed api.ObjectSignedRequest, change func(*http.Request)) (int, http.Header, string) {
		t.Helper()
		r, err := http.NewRequestWithContext(ctx, signed.Method, signed.URL, nil)
		if err != nil {
			t.Fatal(err)
		}
		for name, value := range signed.Headers {
			r.Header.Set(name, value)
		}
		if change != nil {
			change(r)
		}
		response, err := client.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatal(err)
		}
		return response.StatusCode, response.Header, string(body)
	}
	return issue, redeem, plan, batch, client
}

func newSignedDownloadGateway(t *testing.T, st state.Store, registry *objectstorage.Registry, identity *agekey.Identity, timeShift *atomic.Int64) *http.Client {
	t.Helper()
	var handler http.Handler
	public := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { handler.ServeHTTP(w, r) }))
	t.Cleanup(public.Close)
	registry.PublicEndpoint, registry.PublicRegion = public.URL, "us-east-1"
	gateway, err := s3gateway.New(s3gateway.Config{Registry: registry, Store: st.(s3gateway.Store),
		RequestMetrics: st.(state.ObjectStorageProviderUsageStore), SpoolDir: t.TempDir(),
		Now: func() time.Time { return time.Now().UTC().Add(time.Duration(timeShift.Load())) },
		OpenSecret: func(blob []byte) (string, error) {
			ns, plain, err := secretbox.OpenBytes(identity, blob)
			if err != nil || ns != s3gateway.CredentialSecretNamespace {
				return "", errors.New("invalid URL credential")
			}
			return string(plain), nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	handler = gateway
	return public.Client()
}

func TestSignedVersionPartDownloadEndToEnd(t *testing.T) {
	storageControlStores(t, func(t *testing.T, st state.Store) {
		ctx := t.Context()
		const physical, key, old, latest = "physical", "parts/versioned", "native-old/+%", "native-latest"
		var calls atomic.Int32
		var wrongVersion, wrongRange, purged atomic.Bool
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			q := r.URL.Query()
			ranged := r.Method == http.MethodGet && r.Header.Get("Range") == "bytes=8-9" && !q.Has("partNumber")
			if r.URL.Path != "/"+physical+"/"+key || q.Get("versionId") != old || !ranged && q.Get("partNumber") != "2" ||
				(r.Method != http.MethodHead && r.Method != http.MethodGet) {
				t.Error("upstream request did not select the old version and its second part", r.Method, r.URL)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if purged.Load() {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			native := old
			if wrongVersion.Load() {
				native = latest
			}
			rangeHeader := "bytes 6-9/10"
			if wrongRange.Load() {
				rangeHeader = "bytes 0-3/10"
			}
			w.Header().Set("X-Amz-Version-Id", native)
			w.Header().Set("ETag", `"old"`)
			if ranged {
				w.Header().Set("Content-Range", "bytes 8-9/10")
				w.Header().Set("Content-Length", "2")
				w.WriteHeader(http.StatusPartialContent)
				_, _ = io.WriteString(w, "il")
				return
			}
			w.Header().Set("Content-Range", rangeHeader)
			w.Header().Set("Content-Length", "4")
			w.Header().Set("X-Amz-Mp-Parts-Count", "2")
			if r.Method == http.MethodGet {
				w.WriteHeader(http.StatusPartialContent)
				_, _ = io.WriteString(w, "tail")
			}
		}))
		t.Cleanup(upstream.Close)
		config := receiptRecoveryBackend(upstream.URL, false)
		config.OwnedNodeReceipts = false
		config.VerifiedDownloadSHA256, config.VerifiedMultipartDownloadSHA256 = true, true
		config.ResumableVerifiedDownloads = true
		policy := api.ObjectStoragePolicy{
			MaxAccountBytes: 1000, MaxBucketBytes: 1000, MaxAccountKeys: 100, MaxMonthlyCostMillicents: 100,
			MaxMonthlyRequests: 1000, MaxMonthlyEgressBytes: 1000, MaxMonthlyAuthorizations: 100, MaxReportAgeSeconds: 3600,
		}
		registry := receiptRecoveryRegistry(t, policy, config)
		registry.SignedPartDownloadsEnabled = true
		backend, err := registry.Default("us-east-1")
		if err != nil {
			t.Fatal(err)
		}
		acct, err := st.CreateAccount(ctx, uuid.NewString()+"@example.test", api.PlanPro)
		if err != nil {
			t.Fatal(err)
		}
		app, err := st.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "version-part", Status: state.AppActive})
		if err != nil {
			t.Fatal(err)
		}
		bucket := receiptRecoveryBucket(t, st.(ownedPartRecoveryStore), backend, acct.ID, app.ID, "assets", physical)
		refs, err := st.(state.ObjectVersionReferenceStore).RecordObjectVersions(ctx, acct.ID, bucket.ID, []state.ObjectVersionIdentity{
			{Key: key, ProviderVersionID: old}, {Key: key, ProviderVersionID: latest},
		})
		if err != nil || len(refs) != 2 {
			t.Fatal("record public version references", refs, err)
		}
		var timeShift atomic.Int64
		issue, redeem, _, _, _ := newSignedDownloadFixture(t, st, registry, bucket, &timeShift)
		number := int32(2)
		request := api.ObjectSignRequest{Method: http.MethodGet, Key: key, VersionID: refs[0].ID, PartNumber: &number, ExpiresIn: 60}
		signed := issue(request, http.StatusOK)
		if strings.Contains(signed.URL, "native-") || !strings.Contains(signed.URL, "versionId="+refs[0].ID) {
			t.Fatal("signed part URL did not keep the native version private")
		}
		status, header, body := redeem(signed, nil)
		if status != http.StatusPartialContent || header.Get("X-Amz-Version-Id") != refs[0].ID || body != "tail" {
			t.Fatal("versioned part download mismatch", status, header, body)
		}

		resume := request
		resume.PartResumeRange = &api.ObjectDownloadPartResumeRange{Start: 8, End: 9}
		claims := objectDownloadPartClaims{Expires: time.Now().Add(time.Minute).Unix(),
			Range: state.ObjectURLDownloadPart{Offset: 6, SizeBytes: 4, ObjectSizeBytes: 10, PartsCount: 2}}
		proof := sealObjectDownloadPartProof(signedPartDownloadHost{}.HostHMACKey(), bucket, objectstorage.SignRequest(request), old, claims)
		suffix := issue(resume, http.StatusOK, proof)
		if status, header, body := redeem(suffix, nil); status != http.StatusPartialContent ||
			header.Get("X-Amz-Version-Id") != refs[0].ID || body != "il" {
			t.Fatal("versioned suffix download mismatch", status, header, body)
		}
		otherReplicaProof := sealObjectDownloadPartProof([]byte("different-replica"), bucket, objectstorage.SignRequest(request), old, claims)
		suffix = issue(resume, http.StatusOK, otherReplicaProof)
		wrongVersion.Store(true)
		if status, _, body := redeem(suffix, nil); status != http.StatusServiceUnavailable || body == "il" {
			t.Fatal("wrong upstream version returned suffix bytes", status, body)
		}
		wrongVersion.Store(false)

		before := calls.Load()
		for _, change := range []func(*http.Request){
			func(r *http.Request) {
				q := r.URL.Query()
				q.Set("versionId", refs[1].ID)
				r.URL.RawQuery = q.Encode()
			},
			func(r *http.Request) {
				q := r.URL.Query()
				q.Set("partNumber", strconv.Itoa(int(number-1)))
				r.URL.RawQuery = q.Encode()
			},
			func(r *http.Request) { r.Header.Set("Range", "bytes=0-3") },
		} {
			if status, _, _ := redeem(signed, change); status != http.StatusForbidden || calls.Load() != before {
				t.Fatal("changed version request reached storage", status)
			}
		}
		wrongVersion.Store(true)
		if status, _, body := redeem(signed, nil); status != http.StatusServiceUnavailable || strings.Contains(body, "tail") {
			t.Fatal("wrong version returned object bytes", status, body)
		}
		issue(request, http.StatusServiceUnavailable)
		wrongVersion.Store(false)
		wrongRange.Store(true)
		if status, _, body := redeem(signed, nil); status != http.StatusBadGateway || strings.Contains(body, "tail") {
			t.Fatal("wrong range returned object bytes", status, body)
		}
		wrongRange.Store(false)
		purged.Store(true)
		if status, _, body := redeem(signed, nil); status != http.StatusNotFound || !strings.Contains(body, "NoSuchVersion") {
			t.Fatal("purged version did not return NoSuchVersion", status, body)
		}
		issue(request, http.StatusNotFound)
	})
}
