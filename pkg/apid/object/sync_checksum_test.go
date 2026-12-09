package object

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/objectchecksum"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestObjectSyncChecksumReadsOnlySelectedMetadata(t *testing.T) {
	const physical, key, etag = "physical", "reports/one", `"listed"`
	const native, multipartNative = "retained/+%version", "retained-multipart"
	digest := func(body string) string {
		sum := sha256.Sum256([]byte(body))
		return base64.StdEncoding.EncodeToString(sum[:])
	}
	currentChecksum, retainedChecksum := digest("abc"), digest("xyz")
	parts := []objectchecksum.Part{{Number: 1, Size: 1, Value: digest("x")}, {Number: 2, Size: 2, Value: digest("yz")}}
	composite, err := objectchecksum.Build(objectchecksum.Policy{Algorithm: "SHA256", Type: objectchecksum.Composite}, parts)
	if err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	var wrongVersion, purged atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		attributes := strings.Join(r.Header.Values("X-Amz-Object-Attributes"), ",")
		if r.Method != http.MethodGet || r.URL.Path != "/"+physical+"/"+key || !r.URL.Query().Has("attributes") ||
			!strings.Contains(attributes, "Checksum") {
			t.Error("unexpected provider operation", r.Method, r.URL)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/xml")
		switch version := r.URL.Query().Get("versionId"); version {
		case "":
			_, _ = fmt.Fprintf(w, "<GetObjectAttributesResponse><ETag>listed</ETag><ObjectSize>3</ObjectSize><Checksum><ChecksumSHA256>%s</ChecksumSHA256></Checksum></GetObjectAttributesResponse>", currentChecksum)
		case native:
			if purged.Load() {
				w.WriteHeader(http.StatusNotFound)
				_, _ = fmt.Fprint(w, "<Error><Code>NoSuchVersion</Code></Error>")
				return
			}
			if wrongVersion.Load() {
				version = "native-new"
			}
			w.Header().Set("X-Amz-Version-Id", version)
			_, _ = fmt.Fprintf(w, "<GetObjectAttributesResponse><ETag>retained</ETag><ObjectSize>3</ObjectSize><Checksum><ChecksumSHA256>%s</ChecksumSHA256></Checksum></GetObjectAttributesResponse>", retainedChecksum)
		case multipartNative:
			w.Header().Set("X-Amz-Version-Id", version)
			_, _ = fmt.Fprintf(w, "<GetObjectAttributesResponse><ETag>retained-2</ETag><ObjectSize>3</ObjectSize><Checksum><ChecksumType>COMPOSITE</ChecksumType><ChecksumSHA256>%s</ChecksumSHA256></Checksum>"+
				"<ObjectParts><PartsCount>2</PartsCount><MaxParts>1000</MaxParts><PartNumberMarker>0</PartNumberMarker><IsTruncated>false</IsTruncated>"+
				"<Part><PartNumber>1</PartNumber><Size>1</Size><ChecksumSHA256>%s</ChecksumSHA256></Part><Part><PartNumber>2</PartNumber><Size>2</Size><ChecksumSHA256>%s</ChecksumSHA256></Part>"+
				"</ObjectParts></GetObjectAttributesResponse>", composite.Value, parts[0].Value, parts[1].Value)
		default:
			t.Error("unexpected provider version", version)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer upstream.Close()
	ctx := t.Context()
	st := state.NewMemStore()
	cfg := receiptRecoveryBackend(upstream.URL, false)
	cfg.VerifiedDownloadSHA256 = true
	cfg.VerifiedMultipartDownloadSHA256 = true
	registry := receiptRecoveryRegistry(t, api.ObjectStoragePolicy{
		MaxAccountBytes: 1000, MaxBucketBytes: 1000, MaxAccountKeys: 100, MaxMonthlyCostMillicents: 100,
		MaxMonthlyRequests: 10000, MaxMonthlyEgressBytes: 1000, MaxMonthlyAuthorizations: 10000, MaxReportAgeSeconds: 3600,
	}, cfg)
	backend, err := registry.Default("us-east-1")
	if err != nil {
		t.Fatal(err)
	}
	acct, err := st.CreateAccount(ctx, uuid.NewString()+"@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := st.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "sync-checksum", Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	bucket := receiptRecoveryBucket(t, st, backend, acct.ID, app.ID, "assets", physical)
	refs, err := st.RecordObjectVersions(ctx, acct.ID, bucket.ID, []state.ObjectVersionIdentity{
		{Key: key, ProviderVersionID: native}, {Key: key, ProviderVersionID: multipartNative},
	})
	if err != nil || len(refs) != 2 {
		t.Fatal("could not record retained versions", refs, err)
	}
	svc := &Service{Host: signedPartDownloadHost{
		storageControlHost: &storageControlHost{store: st, registry: registry, enabled: true}, app: app,
	}}
	call := func(query, tag string, apiKey *state.APIKey, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "/objects/checksum?"+query, nil)
		r.SetPathValue("bucket", bucket.ID)
		if tag != "" {
			r.Header.Set("If-Match", tag)
		}
		w := httptest.NewRecorder()
		svc.GetBucketObjectSyncChecksum(w, r.WithContext(authmw.WithPrincipal(ctx, acct, apiKey, nil)), acct)
		if w.Code != status {
			t.Fatal("unexpected response", w.Code, w.Body.String())
		}
		return w
	}
	currentQuery := url.Values{"key": {key}}.Encode()
	retainedQuery := url.Values{"key": {key}, "version_id": {refs[0].ID}}.Encode()
	multipartQuery := url.Values{"key": {key}, "version_id": {refs[1].ID}}.Encode()
	ungranted := &state.APIKey{ID: uuid.NewString(), AccountID: acct.ID, Scopes: []string{api.ScopeStorageRead}}
	call(currentQuery, "*", nil, http.StatusBadRequest)
	call(currentQuery, "", nil, http.StatusBadRequest)
	call(currentQuery+"&version_id=null", "", nil, http.StatusBadRequest)
	call(retainedQuery+"&version_id="+refs[0].ID, "", nil, http.StatusBadRequest)
	call(currentQuery+"&version_id="+url.QueryEscape(native), "", nil, http.StatusBadRequest)
	call(retainedQuery, etag, nil, http.StatusBadRequest)
	call(currentQuery, etag, ungranted, http.StatusForbidden)
	call(retainedQuery, "", ungranted, http.StatusForbidden)
	call(url.Values{"key": {"outside"}, "version_id": {refs[0].ID}}.Encode(), "", nil, http.StatusNotFound)
	if requests.Load() != 0 {
		t.Fatal("invalid or unauthorized request contacted the provider")
	}
	w := call(currentQuery, etag, nil, http.StatusOK)
	var out api.ObjectSyncChecksum
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || out.ETag != etag || out.VersionID != "" || out.SizeBytes != 3 ||
		out.SHA256 != currentChecksum || out.MultipartChecksum != nil || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("invalid checksum evidence", w.Body.String(), err)
	}
	call(currentQuery, `"previous"`, nil, http.StatusPreconditionFailed)
	w = call(retainedQuery, "", nil, http.StatusOK)
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || out.ETag != `"retained"` || out.VersionID != refs[0].ID ||
		out.SizeBytes != 3 || out.SHA256 != retainedChecksum || strings.Contains(w.Body.String(), native) {
		t.Fatal("invalid retained checksum evidence", w.Body.String(), err)
	}
	w = call(multipartQuery, "", nil, http.StatusOK)
	out = api.ObjectSyncChecksum{}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || out.VersionID != refs[1].ID || out.SHA256 != "" ||
		out.MultipartChecksum == nil || out.MultipartChecksum.ChecksumSHA256 != composite.Value || len(out.MultipartChecksum.Parts) != 2 {
		t.Fatal("invalid retained multipart evidence", w.Body.String(), err)
	}
	wrongVersion.Store(true)
	call(retainedQuery, "", nil, http.StatusServiceUnavailable)
	purged.Store(true)
	call(retainedQuery, "", nil, http.StatusNotFound)
	if requests.Load() != 6 {
		t.Fatal("expected one metadata request per authorized lookup", requests.Load())
	}
}
