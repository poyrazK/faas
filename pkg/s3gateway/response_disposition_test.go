package s3gateway

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/state"
)

// Data API signed file links name the download with a signed
// response-content-disposition; the gateway answered them 501 on prod
// (journey run on rc.398, 2026-12-06).
func TestGatewayHonoursSignedResponseDisposition(t *testing.T) {
	handler, _, _ := newGatewayTestHandler(t, state.ObjectBucketPermissionReadWrite, func(r *http.Request) (*http.Response, error) {
		header := http.Header{"Content-Length": {"5"}, "Content-Type": {"text/plain"}}
		if strings.HasSuffix(r.URL.Path, ".html") {
			header.Set("Content-Type", "text/html")
		}
		return &http.Response{StatusCode: http.StatusOK, Header: header, Body: io.NopCloser(strings.NewReader("hello")), Request: r}, nil
	})
	get := func(object, disposition string) *httptest.ResponseRecorder {
		target := "https://s3.gregale.dev/assets/" + object
		if disposition != "" {
			target += "?" + url.Values{"response-content-disposition": {disposition}}.Encode()
		}
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, presignedGatewayRequest(t, http.MethodGet, target, nil))
		return recorder
	}

	named := get("report.txt", `attachment; filename="Q4 report.txt"; filename*=UTF-8''Q4%20report.txt`)
	if named.Code != http.StatusOK || named.Body.String() != "hello" || named.Header().Get("Content-Disposition") != `attachment; filename="Q4 report.txt"` {
		t.Fatalf("named download = %d %q, Content-Disposition %q", named.Code, named.Body.String(), named.Header().Get("Content-Disposition"))
	}
	// An active type is still an attachment on the shared host, keeping the name.
	page := get("page.html", `inline; filename="page.html"`)
	if page.Code != http.StatusOK || page.Header().Get("Content-Disposition") != `attachment; filename=page.html` || page.Header().Get("Content-Security-Policy") == "" {
		t.Fatalf("active type = %d, Content-Disposition %q, CSP %q", page.Code, page.Header().Get("Content-Disposition"), page.Header().Get("Content-Security-Policy"))
	}
	if bad := get("report.txt", "evil"); bad.Code != http.StatusBadRequest || !strings.Contains(bad.Body.String(), "InvalidArgument") {
		t.Fatalf("invalid disposition = %d %s", bad.Code, bad.Body.String())
	}

	// Other response overrides stay refused (OS-9), and so does an override
	// on a write.
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, presignedGatewayRequest(t, http.MethodGet, "https://s3.gregale.dev/assets/report.txt?response-content-type=text%2Fhtml", nil))
	if recorder.Code != http.StatusNotImplemented {
		t.Fatalf("response-content-type override = %d %s", recorder.Code, recorder.Body.String())
	}
	put := presignedGatewayRequest(t, http.MethodPut, "https://s3.gregale.dev/assets/x.txt?response-content-disposition=attachment", []byte("body"))
	put.Header.Set("Content-Type", "application/octet-stream")
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, put)
	if recorder.Code != http.StatusNotImplemented {
		t.Fatalf("override on PUT = %d %s", recorder.Code, recorder.Body.String())
	}
}

// A credential that may not read gets AccessDenied, not a hint about the
// override's syntax. The versioned case also pins that a link pinned to a
// version may carry the override: it used to answer 501 before any check.
func TestResponseDispositionChecksReadPermissionFirst(t *testing.T) {
	handler, _, _ := newGatewayTestHandler(t, state.ObjectBucketPermissionWrite, func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Length": {"5"}}, Body: io.NopCloser(strings.NewReader("hello")), Request: r}, nil
	})
	for _, target := range []string{
		"https://s3.gregale.dev/assets/report.txt?response-content-disposition=evil",
		"https://s3.gregale.dev/assets/report.txt?versionId=v1&response-content-disposition=evil",
	} {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, presignedGatewayRequest(t, http.MethodGet, target, nil))
		if recorder.Code != http.StatusForbidden || !strings.Contains(recorder.Body.String(), "AccessDenied") {
			t.Fatalf("%s with a write-only key = %d %s", target, recorder.Code, recorder.Body.String())
		}
	}
}
