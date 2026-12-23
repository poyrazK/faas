package apidserver_test

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/s3gateway"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
)

const signedURLNativeReadVersion = "native-read-version"

type signedURLNative struct {
	mu              sync.Mutex
	headers         http.Header
	versionHeaders  http.Header
	attributesXML   string
	currentReadETag string
	writes, keys    int
	lost, disabled  bool
}

type signedURLResponse struct {
	StatusCode int
	Header     http.Header
	Data       string
}

type signedURLBody struct {
	reader io.Reader
	before func()
}

func (b *signedURLBody) Read(p []byte) (int, error) {
	if b.before != nil {
		before := b.before
		b.before = nil
		before()
	}
	return b.reader.Read(p)
}

func (f *signedURLNative) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("X-Amz-Target") == "TrentService.DescribeKey" {
		f.keys++
		if f.disabled {
			w.WriteHeader(400)
			_, _ = io.WriteString(w, `{"__type":"DisabledException"}`)
			return
		}
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		_, _ = fmt.Fprintf(w, `{"KeyMetadata":{"Arn":%q,"AWSAccountId":"111122223333","KeyId":"abcd8987-12d6-45ad-a4bc-d384c10d9149","Enabled":true,"KeyState":"Enabled","KeyUsage":"ENCRYPT_DECRYPT","KeySpec":"SYMMETRIC_DEFAULT","KeyManager":"CUSTOMER"}}`, journalNativeKMSKey)
		return
	}
	if r.Method == http.MethodPut {
		f.writes++
		f.headers = r.Header.Clone()
		if f.writes == 1 {
			f.versionHeaders = f.headers.Clone()
		}
		_, _ = io.Copy(io.Discard, r.Body)
		if f.lost {
			w.WriteHeader(200)
			return
		}
	}
	if f.headers == nil {
		w.WriteHeader(404)
		return
	}
	if r.Method == http.MethodGet && r.URL.Query().Has("attributes") {
		if f.attributesXML == "" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/xml")
		_, _ = io.WriteString(w, f.attributesXML)
		return
	}
	headers := f.headers
	version := r.URL.Query().Get("versionId")
	if r.Method == http.MethodGet && version != "" {
		if version != signedURLNativeReadVersion || f.versionHeaders == nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("X-Amz-Version-Id", version)
		headers = f.versionHeaders
	}
	for name, values := range headers {
		if strings.HasPrefix(strings.ToLower(name), "x-amz-") || name == "Content-Type" {
			w.Header()[name] = append([]string(nil), values...)
		}
	}
	etag := `"signed-url"`
	if r.Method == http.MethodGet && version == "" && f.currentReadETag != "" {
		etag = f.currentReadETag
	}
	w.Header().Set("ETag", etag)
	if r.Method == http.MethodGet && r.Header.Get("Range") == "bytes=1-2" {
		w.Header().Del("X-Amz-Checksum-Sha256")
		w.Header().Del("X-Amz-Checksum-Type")
		w.Header().Set("Content-Range", "bytes 1-2/3")
		w.Header().Set("Content-Length", "2")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = io.WriteString(w, "bc")
		return
	}
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		w.Header().Set("Content-Length", "3")
	}
	if r.Method == http.MethodGet {
		_, _ = io.WriteString(w, "abc")
	}
}

// adr: 557
func TestObjectSignedURLE2EMem(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	signedURLE2E(t, (*e.S()), (*e.Store()), (*e.Acct()), (*e.Key()), nil)
}
func TestObjectSignedURLE2EPG(t *testing.T) {
	e := apidserver.SetupPGHandler(t, api.PlanPro)
	signedURLE2E(t, (*e.S()), (*e.Store()), (*e.Acct()), (*e.Key()), (*e.Pool()))
}

func newSignedURLTestGateway(t *testing.T, s *apidserver.Server, st state.Store, identity *agekey.Identity) *s3gateway.Handler {
	t.Helper()
	h, err := s3gateway.New(s3gateway.Config{Registry: (*s.ObjectStorage()), Store: st.(s3gateway.Store), RequestMetrics: st.(state.ObjectStorageProviderUsageStore), SpoolDir: t.TempDir(), OpenSecret: func(blob []byte) (string, error) {
		ns, plain, e := secretbox.OpenBytes(identity, blob)
		if e != nil {
			return "", fmt.Errorf("open URL credential: %w", e)
		}
		if ns != s3gateway.CredentialSecretNamespace {
			return "", errors.New("invalid URL credential namespace")
		}
		return string(plain), nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func signedURLE2E(t *testing.T, s *apidserver.Server, st state.Store, acct state.Account, bearer string, pool *pgxpool.Pool) {
	identity, teardown := apidserver.WithTestIdentities(t)
	defer teardown()
	native := &signedURLNative{}
	upstream := httptest.NewServer(http.HandlerFunc(native.serve))
	defer upstream.Close()
	_, b, backend, _ := seedEncryptionJournalStorage(t, s, st, acct, upstream.URL, func(config *objectstorage.BackendConfig) {
		config.SignedPutChecksumSHA256 = true
		config.VerifiedDownloadSHA256 = true
		config.VerifiedMultipartDownloadSHA256 = true
		config.ResumableVerifiedDownloads = true
	})
	if _, err := st.UpsertRuntimeConfig(t.Context(), state.RuntimeConfigUpdate{Key: apidserver.RuntimeConfigS3, Scope: state.RuntimeConfigScopeGlobal, DesiredValue: apidserver.BoolJSON(true), ApplyMode: state.RuntimeConfigApplyHot, Reason: "signed URL test"}); err != nil {
		t.Fatal(err)
	}
	if err := (*s.RuntimeConfig()).Reconcile(t.Context(), st); err != nil {
		t.Fatal(err)
	}
	var gateway http.Handler
	public := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { gateway.ServeHTTP(w, r) }))
	defer public.Close()
	(*s.ObjectStorage()).PublicEndpoint = public.URL
	gateway = newSignedURLTestGateway(t, s, st, identity)
	apiHandler := s.Handler()
	readReceipt := func(id string) api.ObjectWriteReceipt {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "/v1/apps/encrypted-journal/buckets/"+b.ID+"/write-receipts/"+id, nil)
		r.Header.Set("Authorization", "Bearer "+bearer)
		w := httptest.NewRecorder()
		apiHandler.ServeHTTP(w, r)
		var receipt api.ObjectWriteReceipt
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &receipt) != nil {
			t.Fatal("read write receipt", w.Code, w.Body.String())
		}
		return receipt
	}
	issue := func(req api.ObjectSignRequest) api.ObjectSignedRequest {
		t.Helper()
		body, e := json.Marshal(req)
		if e != nil {
			t.Fatal(e)
		}
		r := httptest.NewRequest(http.MethodPost, "/v1/apps/encrypted-journal/buckets/"+b.ID+"/signed-url", strings.NewReader(string(body)))
		r.Header.Set("Authorization", "Bearer "+bearer)
		w := httptest.NewRecorder()
		apiHandler.ServeHTTP(w, r)
		var out api.ObjectSignedRequest
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil {
			t.Fatal("issue URL", w.Code, w.Body.String())
		}
		if !strings.HasPrefix(out.URL, public.URL+"/assets/") || strings.Contains(w.Body.String(), journalNativeKMSKey) || strings.Contains(w.Body.String(), "physical") {
			t.Fatal("native identity escaped")
		}
		return out
	}
	send := func(out api.ObjectSignedRequest, mutate func(*http.Request)) signedURLResponse {
		t.Helper()
		var body io.Reader
		if out.Method == http.MethodPut {
			body = strings.NewReader("abc")
		}
		r, e := http.NewRequest(out.Method, out.URL, body)
		if e != nil {
			t.Fatal(e)
		}
		for name, value := range out.Headers {
			r.Header.Set(name, value)
		}
		if mutate != nil {
			mutate(r)
		}
		response, e := public.Client().Do(r)
		if e != nil {
			t.Fatal(e)
		}
		defer func() { _ = response.Body.Close() }()
		data, e := io.ReadAll(response.Body)
		if e != nil {
			t.Fatal(e)
		}
		return signedURLResponse{StatusCode: response.StatusCode, Header: response.Header.Clone(), Data: string(data)}
	}
	size := int64(3)
	checksum := func(body string) string {
		value := sha256.Sum256([]byte(body))
		return base64.StdEncoding.EncodeToString(value[:])
	}
	request := api.ObjectSignRequest{Method: "PUT", Key: "file +%ü", SizeBytes: &size, ContentType: "text/html", Metadata: map[string]string{"Color": "blue"}, Encryption: &api.ObjectEncryption{Algorithm: "aws:kms", KeyID: backend.Encryption.Keys[0].Reference}}
	request.IfNoneMatch = "*"
	request.ChecksumSHA256 = checksum("abc")
	put := issue(request)
	if put.UploadID == "" {
		t.Fatal("PUT receipt missing")
	}
	if put.Headers["If-None-Match"] != "*" {
		t.Fatal("signed capability lost the conditional write")
	}
	if put.Headers["X-Amz-Checksum-Sha256"] != request.ChecksumSHA256 {
		t.Fatal("signed capability lost the checksum")
	}
	if receipt := readReceipt(put.UploadID); receipt.Status != "pending" || receipt.ChecksumSHA256 != "" {
		t.Fatal("prepared receipt exposed unverified checksum", receipt)
	}
	wrongBody := func(r *http.Request) { r.Body = io.NopCloser(strings.NewReader("xyz")) }
	if bad := send(put, wrongBody); bad.StatusCode != http.StatusBadRequest || !strings.Contains(bad.Data, "BadDigest") {
		t.Fatal("same-size body with changed bytes was accepted", bad)
	}
	native.mu.Lock()
	writes := native.writes
	native.mu.Unlock()
	if writes != 0 {
		t.Fatal("rejected body reached the provider")
	}
	for _, change := range []func(*http.Request){
		func(r *http.Request) { r.Header.Del("X-Amz-Checksum-Sha256") },
		func(r *http.Request) { r.Header.Set("X-Amz-Checksum-Sha256", checksum("xyz")) },
		func(r *http.Request) { r.Header.Del("If-None-Match") },
		func(r *http.Request) { r.Header.Set("If-None-Match", `"changed"`) },
		func(r *http.Request) { r.Header.Set("If-Match", `"extra"`) },
	} {
		if bad := send(put, change); bad.StatusCode != http.StatusForbidden {
			t.Fatal("signed condition could be changed", bad.StatusCode)
		}
	}
	bad := send(put, func(r *http.Request) { r.Header.Set("X-Amz-Meta-Extra", "unsigned") })
	if bad.StatusCode != 403 {
		t.Fatal("unsigned metadata accepted", bad.StatusCode)
	}
	response := send(put, nil)
	native.mu.Lock()
	preserved := native.headers.Get("If-None-Match") == "*" && native.headers.Get("X-Amz-Checksum-Sha256") == request.ChecksumSHA256
	native.mu.Unlock()
	if !preserved {
		t.Fatal("provider PUT lost the signed condition or checksum")
	}
	if response.StatusCode != 200 || response.Header.Get("X-Amz-Checksum-Sha256") != request.ChecksumSHA256 || response.Header.Get("X-Amz-Server-Side-Encryption-Aws-Kms-Key-Id") != request.Encryption.KeyID {
		t.Fatal("owned upload acknowledgment", response.StatusCode, response.Header)
	}
	for range 2 {
		if response = send(put, nil); response.StatusCode != 200 || response.Header.Get("ETag") != `"signed-url"` {
			t.Fatal("settled URL replay", response.StatusCode)
		}
	}
	get := issue(api.ObjectSignRequest{Method: "GET", Key: request.Key})
	response = send(get, nil)
	if response.StatusCode != 200 || response.Data != "abc" || response.Header.Get("X-Amz-Server-Side-Encryption-Aws-Kms-Key-Id") != request.Encryption.KeyID {
		t.Fatal("branded encrypted read", response.StatusCode, response.Data)
	}
	if strings.Contains(fmt.Sprint(response.Header), journalNativeKMSKey) {
		t.Fatal("read exposed native key")
	}
	if response.Header.Get("Content-Disposition") != "attachment" || response.Header.Get("Content-Type") != "application/octet-stream" {
		t.Fatal("control-issued GET lost download policy")
	}
	if response = send(get, func(r *http.Request) { r.Method = http.MethodHead }); response.StatusCode != http.StatusForbidden {
		t.Fatal("GET URL permitted a different method", response.StatusCode)
	}
	verified := issue(api.ObjectSignRequest{Method: "GET", Key: request.Key, ChecksumMode: "ENABLED", IfMatch: `"signed-url"`})
	response = send(verified, nil)
	if response.StatusCode != http.StatusOK || response.Data != "abc" || response.Header.Get("X-Amz-Checksum-Sha256") != checksum("abc") || response.Header.Get("Cache-Control") != "private, no-store, no-transform" {
		t.Fatal("verified current download", response)
	}
	for _, change := range []func(*http.Request){
		func(r *http.Request) { r.Header.Del("If-Match") },
		func(r *http.Request) { r.Header.Set("If-Match", `"replacement"`) },
		func(r *http.Request) { r.Header.Del("X-Amz-Checksum-Mode") },
		func(r *http.Request) { r.Header.Set("Range", "bytes=0-1") },
	} {
		if bad := send(verified, change); bad.StatusCode != http.StatusForbidden {
			t.Fatal("verified read capability was altered", bad)
		}
	}
	native.mu.Lock()
	native.headers.Set("X-Amz-Checksum-Type", "COMPOSITE")
	native.headers.Set("X-Amz-Checksum-Sha256", checksum("abc")+"-2")
	native.mu.Unlock()
	if bad := send(verified, nil); bad.StatusCode != http.StatusNotImplemented {
		t.Fatal("composite checksum accepted", bad)
	}
	first, second := sha256.Sum256([]byte("a")), sha256.Sum256([]byte("bc"))
	composite := checksum(string(first[:])+string(second[:])) + "-2"
	native.mu.Lock()
	native.headers.Set("X-Amz-Checksum-Sha256", composite)
	native.attributesXML = fmt.Sprintf(`<GetObjectAttributesResponse><ETag>signed-url</ETag><ObjectSize>3</ObjectSize><Checksum><ChecksumSHA256>%s</ChecksumSHA256><ChecksumType>COMPOSITE</ChecksumType></Checksum><ObjectParts><IsTruncated>false</IsTruncated><MaxParts>1000</MaxParts><PartsCount>2</PartsCount><Part><PartNumber>1</PartNumber><Size>1</Size><ChecksumSHA256>%s</ChecksumSHA256></Part><Part><PartNumber>2</PartNumber><Size>2</Size><ChecksumSHA256>%s</ChecksumSHA256></Part></ObjectParts></GetObjectAttributesResponse>`, composite, checksum("a"), checksum("bc"))
	native.mu.Unlock()
	multipart := issue(api.ObjectSignRequest{Method: "GET", Key: request.Key, ChecksumMode: "ENABLED", IfMatch: `"signed-url"`, VerifyMultipart: true})
	if manifest := multipart.MultipartChecksum; manifest == nil || manifest.ChecksumSHA256 != composite || len(manifest.Parts) != 2 || manifest.Parts[1].SizeBytes != 2 || manifest.Parts[1].ChecksumSHA256 != checksum("bc") {
		t.Fatal("signed multipart read did not contain the expected proof", manifest)
	}
	response = send(multipart, nil)
	if response.StatusCode != http.StatusOK || response.Data != "abc" || response.Header.Get("X-Amz-Checksum-Sha256") != composite || response.Header.Get("X-Amz-Checksum-Type") != "COMPOSITE" {
		t.Fatal("verified multipart download", response)
	}
	resumed := issue(api.ObjectSignRequest{
		Method: "GET", Key: request.Key, ChecksumMode: "ENABLED", IfMatch: `"signed-url"`, VerifyMultipart: true,
		ResumeRange: &api.ObjectDownloadResumeRange{Offset: 1, SizeBytes: size},
	})
	if resumed.Headers["Range"] != "bytes=1-2" || resumed.MultipartChecksum == nil || resumed.MultipartChecksum.ChecksumSHA256 != composite {
		t.Fatal("resume did not sign the verified remainder", resumed.Headers)
	}
	if response = send(resumed, nil); response.StatusCode != http.StatusPartialContent || response.Data != "bc" || response.Header.Get("Content-Range") != "bytes 1-2/3" {
		t.Fatal("verified multipart resume", response)
	}
	native.mu.Lock()
	native.headers.Del("X-Amz-Checksum-Type")
	native.headers.Set("X-Amz-Checksum-Sha256", checksum("abc"))
	// The provider deliberately ignores If-Match to exercise the gateway's response check.
	native.currentReadETag = `"replacement"`
	native.mu.Unlock()
	if bad := send(verified, nil); bad.StatusCode != http.StatusPreconditionFailed {
		t.Fatal("changed current revision accepted", bad)
	}
	if bad := send(multipart, nil); bad.StatusCode != http.StatusPreconditionFailed {
		t.Fatal("changed multipart revision accepted", bad)
	}
	if bad := send(resumed, nil); bad.StatusCode != http.StatusPreconditionFailed {
		t.Fatal("changed multipart revision after resume accepted", bad)
	}
	native.mu.Lock()
	native.currentReadETag = ""
	native.mu.Unlock()
	head := issue(api.ObjectSignRequest{Method: "HEAD", Key: request.Key})
	response = send(head, nil)
	if response.StatusCode != http.StatusOK || response.Data != "" || response.Header.Get("Content-Length") != "3" || response.Header.Get("Content-Type") != "text/html" || response.Header.Get("X-Amz-Server-Side-Encryption-Aws-Kms-Key-Id") != request.Encryption.KeyID || strings.Contains(fmt.Sprint(response.Header), journalNativeKMSKey) {
		t.Fatal("branded encrypted HEAD", response.StatusCode, response.Header)
	}
	// A lost native ACK retains the single attempt; retries never rewrite.
	native.mu.Lock()
	native.lost = true
	native.mu.Unlock()
	replacement := request
	replacement.IfMatch, replacement.IfNoneMatch = `"signed-url"`, ""
	replacement.ChecksumSHA256 = checksum("xyz")
	lost := issue(replacement)
	if response = send(lost, wrongBody); response.StatusCode != 503 {
		t.Fatal("lost acknowledgment accepted", response.StatusCode)
	}
	if response = send(lost, nil); response.StatusCode != 409 {
		t.Fatal("uncertain URL replayed", response.StatusCode)
	}
	u, err := url.Parse(lost.URL)
	if err != nil {
		t.Fatal(err)
	}
	access := strings.Split(u.Query().Get("X-Amz-Credential"), "/")[0]
	c, _, err := st.(state.ObjectS3CredentialStore).ResolveObjectS3Credential(t.Context(), access)
	if err != nil {
		t.Fatal(err)
	}
	forged, err := st.(state.ObjectTrackedUploadStore).GetObjectUploadReceipt(t.Context(), acct.ID, b.AppID, "", c.ID, lost.UploadID)
	if err != nil {
		t.Fatal(err)
	}
	forged.Status, forged.ETag = "completed", `"unverified"`
	forged.VerifiedEncryption = forged.Encryption.Clone().Selection
	if _, err = st.(state.ObjectTrackedUploadStore).FinishTrackedObjectUpload(t.Context(), forged); !errors.Is(err, state.ErrConflict) {
		t.Fatal("write settled without provider checksum proof", err)
	}
	native.mu.Lock()
	native.disabled = true
	native.mu.Unlock()
	if pool != nil {
		if _, err = pool.Exec(t.Context(), `UPDATE object_upload_completions SET recovery_retry_at=now()-interval '1 second' WHERE id=$1`, lost.UploadID); err != nil {
			t.Fatal(err)
		}
		(*s.Store()) = state.NewPgStore(pool)
	} else {
		st.(*state.MemStore).SetClockForTest(func() time.Time { return time.Now().Add(2 * time.Minute) })
	}
	if err = (*s.Object()).ReconcileObjectUploads(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	done, err := (*s.Store()).(state.ObjectTrackedUploadStore).GetObjectUploadReceipt(t.Context(), acct.ID, b.AppID, "", c.ID, lost.UploadID)
	if err != nil || done.Status != "completed" || done.ETag != `"signed-url"` || !done.ChecksumVerified || done.ChecksumSHA256 != replacement.ChecksumSHA256 {
		t.Fatal("URL recovery", done, err)
	}
	if response = send(lost, wrongBody); response.StatusCode != 200 || response.Header.Get("X-Amz-Checksum-Sha256") != replacement.ChecksumSHA256 {
		t.Fatal("recovered URL replay", response.StatusCode)
	}
	for id, want := range map[string]string{put.UploadID: request.ChecksumSHA256, lost.UploadID: replacement.ChecksumSHA256} {
		if receipt := readReceipt(id); receipt.Status != "completed" || receipt.ChecksumSHA256 != want {
			t.Fatal("receipt did not retain the original bytes' checksum", receipt)
		}
	}
	// Change the grant while the authenticated body is being staged. The
	// gateway must stop before another native KMS probe or PUT.
	scoped, hash, _ := api.GenerateAPIKey()
	issuer, err := st.CreateAPIKey(t.Context(), acct.ID, hash, "URL writer", []string{api.ScopeStorageWrite})
	if err != nil {
		t.Fatal(err)
	}
	accessStore := st.(state.ObjectBucketAccessStore)
	if _, err = accessStore.SetObjectBucketAccessGrant(t.Context(), acct.ID, b.ID, issuer.ID, state.ObjectBucketPermissionWrite); err != nil {
		t.Fatal(err)
	}
	ownerBearer := bearer
	bearer = scoped
	revokedRequest := request
	revokedRequest.Key = "revoked-during-staging"
	revoked := issue(revokedRequest)
	body := &signedURLBody{reader: strings.NewReader("abc")}
	r := httptest.NewRequest(http.MethodPut, revoked.URL, body)
	r.ContentLength = 3
	for name, value := range revoked.Headers {
		r.Header.Set(name, value)
	}
	body.before = func() {
		if e := accessStore.DeleteObjectBucketAccessGrant(r.Context(), acct.ID, b.ID, issuer.ID); e != nil {
			t.Error(e)
		}
	}
	w := httptest.NewRecorder()
	gateway.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatal("revoked staged URL reached provider", w.Code, w.Body.String())
	}
	bearer = ownerBearer
	refs, err := st.(state.ObjectVersionReferenceStore).RecordObjectVersions(t.Context(), acct.ID, b.ID, []state.ObjectVersionIdentity{
		{Key: request.Key, ProviderVersionID: signedURLNativeReadVersion},
	})
	if err != nil || len(refs) != 1 {
		t.Fatal("record historical version", refs, err)
	}
	version := issue(api.ObjectSignRequest{Method: "GET", Key: request.Key, ChecksumMode: "ENABLED", VersionID: refs[0].ID})
	response = send(version, nil)
	if response.StatusCode != http.StatusOK || response.Data != "abc" || response.Header.Get("X-Amz-Version-Id") != refs[0].ID || response.Header.Get("X-Amz-Checksum-Sha256") != checksum("abc") || response.Header.Get("ETag") != `"signed-url"` {
		t.Fatal("exact version download after replacement", response)
	}
	native.mu.Lock()
	defer native.mu.Unlock()
	if native.writes != 2 || native.keys != 2 {
		t.Fatal("URL replay or recovery repeated a native mutation", native.writes, native.keys)
	}
	if got := put.Headers["Content-Length"]; got != strconv.FormatInt(size, 10) {
		t.Fatal("missing byte binding", got)
	}
}
