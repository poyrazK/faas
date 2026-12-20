package s3gateway

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 955
func TestConditionalURLHeadersCannotChange(t *testing.T) {
	size := int64(3)
	for _, condition := range []objectstorage.ObjectWriteConditions{{IfMatch: `"old"`}, {IfNoneMatch: "*"}} {
		expected, err := objectstorage.PublicSignedObjectHeaders(objectstorage.SignRequest{Method: "PUT", Key: "key", SizeBytes: &size, IfMatch: condition.IfMatch, IfNoneMatch: condition.IfNoneMatch})
		if err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			name string
			edit func(http.Header)
			want bool
		}{
			{"unchanged", func(http.Header) {}, true},
			{"removed", func(h http.Header) { h.Del("If-Match"); h.Del("If-None-Match") }, false},
			{"different", func(h http.Header) { h.Set("If-Match", `"changed"`) }, false},
			{"duplicate", func(h http.Header) {
				for k := range expected {
					h.Add(k, expected.Get(k))
				}
			}, false},
			{"incompatible addition", func(h http.Header) { h.Set("If-Unmodified-Since", "Thu, 01 Oct 2026 00:00:00 GMT") }, false},
		} {
			t.Run(condition.IfMatch+condition.IfNoneMatch+tc.name, func(t *testing.T) {
				r := httptest.NewRequest("PUT", "https://public.test/assets/key", nil)
				r.Header = expected.Clone()
				tc.edit(r.Header)
				if fixedURLHeaders(r, expected) != tc.want {
					t.Fatal("changed write authority accepted")
				}
			})
		}
	}
	if fixedURLHeaders(httptest.NewRequest("PUT", "https://public.test/assets/key", nil), http.Header{"If-Match": {`"old"`}}) {
		t.Fatal("missing bound header accepted")
	}
}

func TestGatewayVerifiedDownloadPinsETagAndRequiresFullChecksum(t *testing.T) {
	const checksum = "ungWv48Bz+pBQUDeXa4iI7ADYaOWF3qctBD/YfIAFa0="
	const expected = `"selected"`
	headers := make(http.Header)
	headers.Set("ETag", expected)
	headers.Set("X-Amz-Checksum-Sha256", checksum)
	calls := 0
	h, store, _ := newGatewayTestHandler(t, state.ObjectBucketPermissionRead, func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Header.Get("If-Match") != expected || r.Header.Get("Accept-Encoding") != "identity" {
			t.Fatalf("verified read did not reach provider with fixed headers: %v", r.Header)
		}
		return &http.Response{StatusCode: http.StatusOK, Header: headers.Clone(), ContentLength: 3, Body: io.NopCloser(strings.NewReader("abc")), Request: r}, nil
	})
	req := api.ObjectSignRequest{Method: http.MethodGet, Key: "file.txt", ChecksumMode: "ENABLED", IfMatch: expected, ExpiresIn: 60}
	store.credential.URL = &state.ObjectURLCapability{Request: req, ExpiresAt: h.now().Add(time.Minute)}
	signed, err := objectstorage.PresignPublicObject(t.Context(), "https://s3.gregale.dev", "us-east-1", "assets", testAccess, testSecret, objectstorage.SignRequest(req), h.now())
	if err != nil {
		t.Fatal(err)
	}
	const origin = "https://console.example.test"
	preflight := httptest.NewRequest(http.MethodOptions, signed.URL, nil)
	preflight.Header.Set("Origin", origin)
	preflight.Header.Set("Access-Control-Request-Method", http.MethodGet)
	preflight.Header.Set("Access-Control-Request-Headers", "if-match,x-amz-checksum-mode")
	cors := httptest.NewRecorder()
	h.ServeHTTP(cors, preflight)
	if cors.Code != http.StatusNoContent || cors.Header().Get("Access-Control-Allow-Headers") != "if-match,x-amz-checksum-mode" {
		t.Fatalf("verified browser preflight = %d %v", cors.Code, cors.Header())
	}
	send := func(edit func(http.Header)) *httptest.ResponseRecorder {
		r := httptest.NewRequest(signed.Method, signed.URL, nil)
		r.Header.Set("Origin", origin)
		for name, value := range signed.Headers {
			r.Header.Set(name, value)
		}
		if edit != nil {
			edit(r.Header)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := send(nil); w.Code != http.StatusOK || w.Body.String() != "abc" || w.Header().Get("X-Amz-Checksum-Sha256") != checksum || w.Header().Get("Cache-Control") != "private, no-store, no-transform" {
		t.Fatalf("verified response = %d %v %s", w.Code, w.Header(), w.Body.String())
	}
	for _, edit := range []func(http.Header){
		func(h http.Header) { h.Del("If-Match") },
		func(h http.Header) { h.Del("X-Amz-Checksum-Mode") },
		func(h http.Header) { h.Set("Range", "bytes=0-1") },
	} {
		if w := send(edit); w.Code != http.StatusForbidden || calls != 1 {
			t.Fatalf("modified verified request reached provider: %d %s", w.Code, w.Body.String())
		}
	}
	headers.Set("ETag", `"changed"`)
	if w := send(nil); w.Code != http.StatusPreconditionFailed {
		t.Fatalf("changed ETag response = %d %s", w.Code, w.Body.String())
	}
	headers.Set("ETag", expected)
	headers.Set("X-Amz-Checksum-Type", "COMPOSITE")
	headers.Set("X-Amz-Checksum-Sha256", checksum+"-2")
	if w := send(nil); w.Code != http.StatusNotImplemented {
		t.Fatalf("composite checksum response = %d %s", w.Code, w.Body.String())
	}
	store.credential.URL.Request.VerifyMultipart = true
	if w := send(nil); w.Code != http.StatusOK || w.Body.String() != "abc" || w.Header().Get("X-Amz-Checksum-Sha256") != checksum+"-2" {
		t.Fatalf("multipart verified response = %d %v %s", w.Code, w.Header(), w.Body.String())
	}
}

func TestConditionalURLReadsStoredGzipBytes(t *testing.T) {
	const etag = `"selected"`
	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	if _, err := io.WriteString(writer, `{"size":7}`); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	headers := http.Header{"Etag": {etag}, "Content-Encoding": {"gzip"}, "Content-Language": {"en-US"}}
	calls := 0
	h, store, _ := newGatewayTestHandler(t, state.ObjectBucketPermissionRead, func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Header.Get("If-Match") != etag || r.Header.Get("X-Amz-Checksum-Mode") != "" {
			t.Fatalf("unexpected provider headers: %v", r.Header)
		}
		return &http.Response{
			StatusCode: http.StatusOK, Header: headers.Clone(), ContentLength: int64(compressed.Len()),
			Body: io.NopCloser(bytes.NewReader(compressed.Bytes())), Request: r,
		}, nil
	})
	req := api.ObjectSignRequest{Method: http.MethodGet, Key: "data.json", IfMatch: etag, ExpiresIn: 60}
	store.credential.URL = &state.ObjectURLCapability{Request: req, ExpiresAt: h.now().Add(time.Minute)}
	signed, err := objectstorage.PresignPublicObject(t.Context(), "https://s3.gregale.dev", "us-east-1", "assets", testAccess, testSecret, objectstorage.SignRequest(req), h.now())
	if err != nil {
		t.Fatal(err)
	}
	send := func(useCondition bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(signed.Method, signed.URL, nil)
		for name, value := range signed.Headers {
			r.Header.Set(name, value)
		}
		if !useCondition {
			r.Header.Del("If-Match")
		}
		result := httptest.NewRecorder()
		h.ServeHTTP(result, r)
		return result
	}
	w := send(true)
	if w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), compressed.Bytes()) ||
		w.Header().Get("Content-Encoding") != "gzip" || w.Header().Get("Content-Language") != "en-US" {
		t.Fatalf("conditional read did not preserve gzip bytes and headers: %d %v", w.Code, w.Header())
	}
	if w := send(false); w.Code != http.StatusForbidden || calls != 1 {
		t.Fatalf("unbound read reached provider: %d with %d calls", w.Code, calls)
	}
	headers.Set("ETag", `"replacement"`)
	if w := send(true); w.Code != http.StatusPreconditionFailed {
		t.Fatalf("different ETag returned %d: %s", w.Code, w.Body)
	}
}

func TestGatewayVerifiedDownloadBindsResumeRange(t *testing.T) {
	const etag = `"selected"`
	headers := http.Header{}
	headers.Set("ETag", etag)
	headers.Set("Content-Range", "bytes 2-5/6")
	status, length := http.StatusPartialContent, int64(4)
	calls := 0
	h, store, _ := newGatewayTestHandler(t, state.ObjectBucketPermissionRead, func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Header.Get("If-Match") != etag || r.Header.Get("Range") != "bytes=2-5" || r.Header.Get("Accept-Encoding") != "identity" ||
			r.Header.Get("X-Amz-Checksum-Mode") != "" {
			t.Fatalf("incorrect provider range request: %v", r.Header)
		}
		return &http.Response{StatusCode: status, Header: headers.Clone(), ContentLength: length, Body: io.NopCloser(strings.NewReader("cdef")), Request: r}, nil
	})
	req := api.ObjectSignRequest{
		Method: http.MethodGet, Key: "file.txt", ChecksumMode: "ENABLED", VerifyMultipart: true, IfMatch: etag, ExpiresIn: 60,
		ResumeRange: &api.ObjectDownloadResumeRange{Offset: 2, SizeBytes: 6},
	}
	store.credential.URL = &state.ObjectURLCapability{Request: req, ExpiresAt: h.now().Add(time.Minute)}
	signed, err := objectstorage.PresignPublicObject(t.Context(), "https://s3.gregale.dev", "us-east-1", "assets", testAccess, testSecret, objectstorage.SignRequest(req), h.now())
	if err != nil {
		t.Fatal(err)
	}
	send := func(edit func(http.Header)) *httptest.ResponseRecorder {
		r := httptest.NewRequest(signed.Method, signed.URL, nil)
		for name, value := range signed.Headers {
			r.Header.Set(name, value)
		}
		if edit != nil {
			edit(r.Header)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := send(nil); w.Code != http.StatusPartialContent || w.Body.String() != "cdef" || w.Header().Get("Content-Range") != "bytes 2-5/6" {
		t.Fatalf("verified range = %d %v %s", w.Code, w.Header(), w.Body)
	}
	for _, mutate := range []func(http.Header){
		func(h http.Header) { h.Del("Range") },
		func(h http.Header) { h.Set("Range", "bytes=3-5") },
		func(h http.Header) { h.Add("Range", "bytes=2-5") },
		func(h http.Header) { h.Set("If-Range", etag) },
	} {
		if w := send(mutate); w.Code != http.StatusForbidden || calls != 1 {
			t.Fatalf("altered range reached provider: %d %s", w.Code, w.Body)
		}
	}
	status = http.StatusOK
	if w := send(nil); w.Code != http.StatusBadGateway {
		t.Fatalf("ignored range = %d %s", w.Code, w.Body)
	}
	status = http.StatusPartialContent
	headers.Set("Content-Range", "bytes 2-5/9")
	if w := send(nil); w.Code != http.StatusBadGateway {
		t.Fatalf("different object size = %d %s", w.Code, w.Body)
	}
	headers.Set("Content-Range", "bytes 2-5/6")
	length = 3
	if w := send(nil); w.Code != http.StatusBadGateway {
		t.Fatalf("different range length = %d %s", w.Code, w.Body)
	}
	headers.Set("ETag", `"replacement"`)
	if w := send(nil); w.Code != http.StatusPreconditionFailed {
		t.Fatalf("different ETag = %d %s", w.Code, w.Body)
	}
}

func TestPostgresBackupArchiveUsesLongerGatewayBudget(t *testing.T) {
	for _, tc := range []struct {
		label string
		want  time.Duration
	}{
		{"signed-url", time.Minute},
		{state.ObjectPostgresBackupURLLabel, api.ObjectPostgresBackupTransferTimeout},
	} {
		t.Run(tc.label, func(t *testing.T) {
			h, store, _ := newGatewayTestHandler(t, state.ObjectBucketPermissionRead, func(r *http.Request) (*http.Response, error) {
				deadline, ok := r.Context().Deadline()
				if left := time.Until(deadline); !ok || left < tc.want-5*time.Second || left > tc.want {
					t.Errorf("gateway gave provider %s, want %s", left, tc.want)
				}
				return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), ContentLength: 1, Body: io.NopCloser(strings.NewReader("x")), Request: r}, nil
			})
			h.transferTimeout, h.client.Timeout = time.Minute, time.Minute
			req := api.ObjectSignRequest{Method: http.MethodGet, Key: "postgres-backups/database/archive.dump", ExpiresIn: 60}
			store.credential.Label = tc.label
			store.credential.URL = &state.ObjectURLCapability{Request: req, ExpiresAt: h.now().Add(time.Minute)}
			signed, err := objectstorage.PresignPublicObject(t.Context(), "https://s3.gregale.dev", "us-east-1", "assets", testAccess, testSecret, objectstorage.SignRequest(req), h.now())
			if err != nil {
				t.Fatal(err)
			}
			r := httptest.NewRequest(signed.Method, signed.URL, nil)
			for name, value := range signed.Headers {
				r.Header.Set(name, value)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != http.StatusOK || w.Body.String() != "x" {
				t.Fatalf("archive read failed: %d %s", w.Code, w.Body)
			}
		})
	}
}

func TestGatewayConditionalReadRefusesClientRange(t *testing.T) {
	const etag = `"selected"`
	calls := 0
	h, store, _ := newGatewayTestHandler(t, state.ObjectBucketPermissionRead, func(r *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: http.StatusPartialContent, Header: http.Header{"Etag": {etag}, "Content-Range": {"bytes 0-3/10"}},
			ContentLength: 4, Body: io.NopCloser(strings.NewReader("abcd")), Request: r}, nil
	})
	req := api.ObjectSignRequest{Method: http.MethodGet, Key: "data.json", IfMatch: etag, ExpiresIn: 60}
	store.credential.URL = &state.ObjectURLCapability{Request: req, ExpiresAt: h.now().Add(time.Minute)}
	signed, err := objectstorage.PresignPublicObject(t.Context(), "https://s3.gregale.dev", "us-east-1", "assets", testAccess, testSecret, objectstorage.SignRequest(req), h.now())
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(signed.Method, signed.URL, nil)
	for name, value := range signed.Headers {
		r.Header.Set(name, value)
	}
	r.Header.Set("Range", "bytes=0-3")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	// The conditional read binds whole-object bytes; an unsigned client range
	// is refused before dispatch rather than surfacing a provider 206 as 502.
	if w.Code != http.StatusForbidden || calls != 0 {
		t.Fatalf("unsigned client range on a conditional read: %d after %d provider calls", w.Code, calls)
	}
}
