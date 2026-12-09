package s3gateway

import (
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectnode"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

func gatewayAdmissionFixture(t *testing.T, wrap func(http.Handler) http.Handler, recovery ...bool) (*Handler, *gatewayReceiptStore, *objectnode.Store) {
	t.Helper()
	settlements := len(recovery) != 0 && recovery[0]
	var s *objectnode.Store
	var node *DiskHandler
	if settlements {
		s, node = recoveryDiskFixture(t)
	} else {
		s, node = diskFixture(t)
	}
	if err := s.CreateBucket("physical"); err != nil {
		t.Fatal(err)
	}
	setDiskAdmissionPressure(t, s, false)
	var upstream http.Handler = node
	if wrap != nil {
		upstream = wrap(node)
	}
	server := httptest.NewServer(upstream)
	t.Cleanup(server.Close)
	p, err := objectstorage.NewS3(objectstorage.BackendConfig{Driver: "s3", Endpoint: server.URL, PathStyle: true, S3Region: "us-east-1", OwnedNodeReceipts: true, OwnedNodeSettlements: settlements, AccessKeyEnv: "KEY", SecretKeyEnv: "SECRET"}, func(name string) string {
		if name == "" {
			return ""
		}
		return diskTestCredential
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.(objectstorage.ObjectWriteAdmissionChecker).CheckObjectWriteAdmission(t.Context(), "physical", "put", 4); err != nil {
		t.Fatal("fixture pressure probe", err)
	}
	h, st, _ := newGatewayReceiptHandler(t, http.DefaultTransport.RoundTrip)
	registry, err := objectstorage.NewRegistry(objectstorage.Config{Accounting: &h.registry.Accounting, DefaultRegion: "us-east-1", Defaults: map[string]string{"us-east-1": "test"}, Backends: []objectstorage.BackendConfig{{ID: "test", Driver: "test", Region: "us-east-1", Namespace: "test"}}}, func(string) string { return "" }, map[string]objectstorage.Factory{"test": func(objectstorage.BackendConfig, func(string) string) (objectstorage.Provider, error) { return p, nil }})
	if err != nil {
		t.Fatal(err)
	}
	backend, err := registry.Default("us-east-1")
	if err != nil || backend.Fingerprint != st.bucket.BackendFingerprint {
		t.Fatal("fixture placement changed", err)
	}
	h.registry = registry
	h.now = func() time.Time { return time.Now().UTC() }
	return h, st, s
}

func admissionGatewayRequest(t *testing.T, method, path string, body []byte) *http.Request {
	t.Helper()
	r := signedGatewayRequest(t, method, "http://s3.gregale.dev/assets/"+path, body, "UNSIGNED-PAYLOAD")
	if err := s3Signer().SignHTTP(t.Context(), aws.Credentials{AccessKeyID: testAccess, SecretAccessKey: testSecret}, r, "UNSIGNED-PAYLOAD", "s3", "us-east-1", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	return r
}

type unreadGatewayAdmissionBody struct{ read bool }

func (r *unreadGatewayAdmissionBody) Read([]byte) (int, error) {
	r.read = true
	return 0, errors.New("body read before admission")
}

func TestGatewayWritePressurePreflightAndUncertainRaces(t *testing.T) {
	for _, mode := range []string{"visible pressure", "pressure after hint", "lost committed response"} {
		t.Run(mode, func(t *testing.T) {
			var s *objectnode.Store
			var writes atomic.Int64
			h, st, store := gatewayAdmissionFixture(t, func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/key") {
						writes.Add(1)
						if mode == "pressure after hint" {
							setDiskAdmissionPressure(t, s, true)
						}
						if mode == "lost committed response" {
							next.ServeHTTP(httptest.NewRecorder(), r)
							conn, _, err := w.(http.Hijacker).Hijack()
							if err != nil {
								t.Error(err)
								return
							}
							_ = conn.Close()
							return
						}
					}
					next.ServeHTTP(w, r)
				})
			})
			s = store
			if mode == "visible pressure" {
				setDiskAdmissionPressure(t, s, true)
			}
			r := admissionGatewayRequest(t, "PUT", "key", []byte("data"))
			var unread *unreadGatewayAdmissionBody
			if mode == "visible pressure" {
				unread = &unreadGatewayAdmissionBody{}
				r.Body = io.NopCloser(unread)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != 503 {
				t.Fatal(w.Code, w.Body.String())
			}
			usage, err := st.ObjectUsage(t.Context(), st.bucket.AccountID, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			id := w.Header().Get("X-Gregale-Upload-ID")
			if mode == "visible pressure" {
				if id != "" || usage.Buckets[0].GrantedBytes != 0 || writes.Load() != 0 || unread.read || !strings.Contains(w.Body.String(), "SlowDown") || w.Header().Get("Retry-After") != "1" {
					t.Fatal("preflight created a hold, read the body or dispatched", id, usage, writes.Load(), unread.read, w.Body.String())
				}
				setDiskAdmissionPressure(t, s, false)
				recovered := httptest.NewRecorder()
				h.ServeHTTP(recovered, admissionGatewayRequest(t, "PUT", "key", []byte("data")))
				if recovered.Code != 200 {
					t.Fatal("new write did not recover", recovered.Code, recovered.Body.String())
				}
				return
			}
			c, err := st.GetObjectUploadReceipt(t.Context(), st.bucket.AccountID, st.bucket.AppID, "", st.credential.ID, id)
			if err != nil || c.WritePhase != state.ObjectUploadDispatched || c.Status != "pending" || usage.Buckets[0].GrantedBytes != 4 || writes.Load() != 1 {
				t.Fatal("uncertain dispatch lost its hold or replayed", c, usage, writes.Load(), err)
			}
			backend, _ := h.registry.Default("us-east-1")
			_, err = backend.Provider.(objectstorage.ObjectWriteConfirmer).ConfirmTrackedObject(t.Context(), "physical", "key", id, 4)
			if mode == "pressure after hint" && !errors.Is(err, objectstorage.ErrUnavailable) {
				t.Fatal("absence became rejection proof", err)
			}
			if mode == "lost committed response" && err != nil {
				t.Fatal("lost acknowledgement lost durable receipt", err)
			}
		})
	}
}

func TestGatewayWritePressureMultipartDoesNotFreezeOrReserveNewWork(t *testing.T) {
	h, st, s := gatewayAdmissionFixture(t, nil)
	init := httptest.NewRecorder()
	h.ServeHTTP(init, admissionGatewayRequest(t, "POST", "key?uploads", nil))
	if init.Code != 200 {
		t.Fatal(init.Code, init.Body.String())
	}
	var started struct {
		UploadID string `xml:"UploadId"`
	}
	if err := xml.Unmarshal(init.Body.Bytes(), &started); err != nil {
		t.Fatal(err)
	}
	setDiskAdmissionPressure(t, s, true)
	part := httptest.NewRecorder()
	h.ServeHTTP(part, admissionGatewayRequest(t, "PUT", "key?uploadId="+started.UploadID+"&partNumber=1", []byte("part")))
	if part.Code != 503 || part.Header().Get(objectstorage.MultipartPartRetryHeader) != "" {
		t.Fatal(part.Code, part.Body.String())
	}
	setDiskAdmissionPressure(t, s, false)
	part = httptest.NewRecorder()
	h.ServeHTTP(part, admissionGatewayRequest(t, "PUT", "key?uploadId="+started.UploadID+"&partNumber=1", []byte("part")))
	if part.Code != 200 {
		t.Fatal(part.Code, part.Body.String())
	}
	setDiskAdmissionPressure(t, s, true)
	complete := httptest.NewRecorder()
	body := []byte("<CompleteMultipartUpload><Part><PartNumber>1</PartNumber><ETag>" + part.Header().Get("ETag") + "</ETag></Part></CompleteMultipartUpload>")
	h.ServeHTTP(complete, admissionGatewayRequest(t, "POST", "key?uploadId="+started.UploadID, body))
	if complete.Code != 503 {
		t.Fatal(complete.Code, complete.Body.String())
	}
	u, err := st.GetObjectMultipartUpload(t.Context(), st.bucket.AccountID, st.bucket.AppID, st.bucket.ID, started.UploadID)
	if err != nil || u.State != state.ObjectMultipartActive || len(u.Parts) != 0 || u.CompletionDispatched {
		t.Fatal("pressure froze a new completion", u, err)
	}
	usage, err := st.ObjectUsage(t.Context(), st.bucket.AccountID, time.Now())
	if err != nil || usage.Buckets[0].GrantedBytes != 0 {
		t.Fatal("pressure created object capacity hold", usage, err)
	}
	abort := httptest.NewRecorder()
	h.ServeHTTP(abort, admissionGatewayRequest(t, "DELETE", "key?uploadId="+started.UploadID, nil))
	if abort.Code != 204 {
		t.Fatal("pressure blocked cleanup", abort.Code, abort.Body.String())
	}
}

func TestGatewaySignedMultipartMarksPreWriteThrottle(t *testing.T) {
	var writes atomic.Int64
	h, st, disk := gatewayAdmissionFixture(t, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPut && r.URL.Query().Has("partNumber") {
				writes.Add(1)
			}
			next.ServeHTTP(w, r)
		})
	})
	ctx := t.Context()
	bucket := st.bucket
	size := int64(4)
	u, err := st.ReserveObjectMultipartUpload(ctx, state.ObjectMultipartUpload{
		ID: uuid.NewString(), AccountID: bucket.AccountID, AppID: bucket.AppID, BucketID: bucket.ID,
		Key: "key", SizeBytes: size, PartSizeBytes: size, PartCount: 1, ExpiresAt: h.now().Add(time.Hour),
	}, 10)
	if err != nil {
		t.Fatal(err)
	}
	const token = "start"
	if _, err := st.ClaimObjectMultipartUpload(ctx, bucket.AccountID, bucket.AppID, bucket.ID, u.ID, token, state.ObjectMultipartInitiating, nil, false); err != nil {
		t.Fatal(err)
	}
	if err := st.ActivateObjectMultipartUpload(ctx, u.ID, token, "provider-upload"); err != nil {
		t.Fatal(err)
	}
	part := state.ObjectURLMultipartPart{UploadID: u.ID, PartNumber: 1}
	request := api.ObjectSignRequest{Method: http.MethodPut, Key: u.Key, SizeBytes: &size, ExpiresIn: 60}
	st.credential.URL = &state.ObjectURLCapability{Request: request, Multipart: &part, ExpiresAt: h.now().Add(time.Minute)}
	signed, err := objectstorage.PresignPublicMultipartPart(ctx, "https://s3.gregale.dev", "us-east-1", bucket.Name, testAccess, testSecret, objectstorage.SignRequest(request), part, h.now())
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPut, signed.URL, strings.NewReader("data"))
	for name, value := range signed.Headers {
		r.Header.Set(name, value)
	}
	unread := &unreadGatewayAdmissionBody{}
	r.Body = io.NopCloser(unread)
	setDiskAdmissionPressure(t, disk, true)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusServiceUnavailable || w.Header().Get(objectstorage.MultipartPartRetryHeader) != objectstorage.MultipartPartRetryBeforeWrite ||
		w.Header().Get("Retry-After") != "1" || !strings.Contains(w.Body.String(), "SlowDown") || unread.read || writes.Load() != 0 {
		t.Fatal("signed part throttle was not an explicit pre-write refusal", w.Code, w.Header(), w.Body.String(), unread.read, writes.Load())
	}
}

func TestGatewayWritePressureFrozenCompletionResumes(t *testing.T) {
	var interrupt atomic.Bool
	interrupt.Store(true)
	h, st, s := gatewayAdmissionFixture(t, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost && r.URL.Query().Has("uploadId") && interrupt.CompareAndSwap(true, false) {
				// Interrupt at the after-freeze hook to leave durable work to resume.
				node := next.(*DiskHandler)
				payload, err := node.authenticate(r)
				if err != nil {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				const bucket, key = "physical", "key"
				id := r.URL.Query().Get("uploadId")
				upload, err := node.config.Store.MultipartInfo(bucket, key, id)
				if err != nil {
					node.failure(w, r, "test-freeze", err)
					return
				}
				request, err := diskCompletionRequest(w, r, payload, upload.Checksum)
				if err == nil {
					_, err = node.config.Store.CompleteMultipart(r.Context(), bucket, key, id, request, func(int64) (func(), error) {
						return nil, objectnode.ErrCapacity
					})
				}
				node.failure(w, r, "test-freeze", err)
				return
			}
			next.ServeHTTP(w, r)
		})
	})
	init := httptest.NewRecorder()
	h.ServeHTTP(init, admissionGatewayRequest(t, "POST", "key?uploads", nil))
	if init.Code != 200 {
		t.Fatal(init.Code, init.Body.String())
	}
	var started struct {
		UploadID string `xml:"UploadId"`
	}
	if err := xml.Unmarshal(init.Body.Bytes(), &started); err != nil {
		t.Fatal(err)
	}
	part := httptest.NewRecorder()
	h.ServeHTTP(part, admissionGatewayRequest(t, "PUT", "key?uploadId="+started.UploadID+"&partNumber=1", []byte("part")))
	if part.Code != 200 {
		t.Fatal(part.Code, part.Body.String())
	}
	body := []byte("<CompleteMultipartUpload><Part><PartNumber>1</PartNumber><ETag>" + part.Header().Get("ETag") + "</ETag></Part></CompleteMultipartUpload>")
	first := httptest.NewRecorder()
	h.ServeHTTP(first, admissionGatewayRequest(t, "POST", "key?uploadId="+started.UploadID, body))
	if first.Code != 503 {
		t.Fatal(first.Code, first.Body.String())
	}
	u, err := st.GetObjectMultipartUpload(t.Context(), st.bucket.AccountID, st.bucket.AppID, st.bucket.ID, started.UploadID)
	if err != nil || !state.ObjectMultipartIsCompleting(u.State) || !u.CompletionDispatched || len(u.Parts) != 1 {
		t.Fatal("fault did not retain frozen work", u, err)
	}
	frozen, err := s.MultipartInfo("physical", "key", u.ProviderUploadID)
	if err != nil || frozen.Completion == nil {
		t.Fatal("fault did not freeze the disk upload", frozen, err)
	}
	replacement := httptest.NewRecorder()
	h.ServeHTTP(replacement, admissionGatewayRequest(t, "PUT", "key?uploadId="+started.UploadID+"&partNumber=1", []byte("replacement")))
	if replacement.Code != http.StatusConflict {
		t.Fatal("ambiguous dispatch allowed part replacement", replacement.Code, replacement.Body.String())
	}
	setDiskAdmissionPressure(t, s, true)
	// Advance only the fixture's settlement clock past its retry lease.
	st.SetClockForTest(func() time.Time { return u.RetryAt.Add(time.Second) })
	resumed := httptest.NewRecorder()
	h.ServeHTTP(resumed, admissionGatewayRequest(t, "POST", "key?uploadId="+started.UploadID, body))
	if resumed.Code != 200 {
		t.Fatal("frozen work was throttled", resumed.Code, resumed.Body.String())
	}
	finished, err := st.GetObjectMultipartUpload(t.Context(), st.bucket.AccountID, st.bucket.AppID, st.bucket.ID, started.UploadID)
	if err != nil || finished.State != state.ObjectMultipartCompleted || finished.CompletionETag == "" {
		t.Fatal(finished, err)
	}
}

func TestGatewayMultipartAssemblySlotRejectionAllowsReplacement(t *testing.T) {
	var exhaust atomic.Bool
	exhaust.Store(true)
	h, st, disk := gatewayAdmissionFixture(t, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost && r.URL.Query().Has("uploadId") && exhaust.CompareAndSwap(true, false) {
				node := next.(*DiskHandler)
				for range cap(node.writes) {
					node.writes <- struct{}{}
				}
				defer func() {
					for range cap(node.writes) {
						<-node.writes
					}
				}()
			}
			next.ServeHTTP(w, r)
		})
	})
	request := func(method, path string, body []byte, status int) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, admissionGatewayRequest(t, method, path, body))
		if w.Code != status {
			t.Fatalf("%s %s returned %d: %s", method, path, w.Code, w.Body.String())
		}
		return w
	}
	init := request(http.MethodPost, "key?uploads", nil, http.StatusOK)
	var started struct {
		UploadID string `xml:"UploadId"`
	}
	if err := xml.Unmarshal(init.Body.Bytes(), &started); err != nil {
		t.Fatal(err)
	}
	path := "key?uploadId=" + started.UploadID
	putPart := func(body string) string {
		return request(http.MethodPut, path+"&partNumber=1", []byte(body), http.StatusOK).Header().Get("ETag")
	}
	complete := func(etag string, status int) *httptest.ResponseRecorder {
		body := []byte("<CompleteMultipartUpload><Part><PartNumber>1</PartNumber><ETag>" + etag + "</ETag></Part></CompleteMultipartUpload>")
		return request(http.MethodPost, path, body, status)
	}
	rejected := complete(putPart("first"), http.StatusServiceUnavailable)
	if !strings.Contains(rejected.Body.String(), "<Code>SlowDown</Code>") || rejected.Header().Get(objectstorage.OwnedNodeMultipartAttemptHeader) != "" {
		t.Fatal(rejected.Body.String(), rejected.Header())
	}
	u, err := st.GetObjectMultipartUpload(t.Context(), st.bucket.AccountID, st.bucket.AppID, st.bucket.ID, started.UploadID)
	if err != nil || u.State != state.ObjectMultipartActive || u.CompletionDispatched || len(u.Parts) != 0 {
		t.Fatal("gateway retained rejected completion", u, err)
	}
	native, err := disk.MultipartInfo("physical", "key", u.ProviderUploadID)
	if err != nil || native.Completion != nil {
		t.Fatal("disk froze rejected completion", native, err)
	}
	usage, err := st.ObjectUsage(t.Context(), st.bucket.AccountID, time.Now())
	if err != nil || usage.Buckets[0].GrantedBytes != 0 || usage.Buckets[0].GrantedKeys != 0 || usage.Buckets[0].MultipartBytes != 5 {
		t.Fatal("gateway released incorrect capacity", usage, err)
	}
	complete(putPart("replacement"), http.StatusOK)
	if got := request(http.MethodGet, "key", nil, http.StatusOK).Body.String(); got != "replacement" {
		t.Fatal(got)
	}
}
