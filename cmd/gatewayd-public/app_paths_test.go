package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNormalizeAppPathsAvoidsTheMuxRedirect(t *testing.T) {
	var seen string
	mux := http.NewServeMux()
	mux.Handle("/", refuseComputePrivatePaths(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.URL.Path
		w.WriteHeader(http.StatusNoContent)
	})))
	h := normalizeAppPaths(mux, "gregale.example")
	for _, tc := range []struct {
		host, path string
		code       int
		seen       string
	}{
		{"shop.gregale.example", "/a//b", http.StatusNoContent, "/a/b"},
		{"shop.customer.example", "//mcp", http.StatusNoContent, "/mcp"},
		{"shop.gregale.example", "/a/b/", http.StatusNoContent, "/a/b/"},
		{"shop.gregale.example", "//v1/synthesize", http.StatusNotFound, ""},
		{"api.gregale.example", "/v1//apps", http.StatusTemporaryRedirect, ""},
	} {
		seen = ""
		r := httptest.NewRequest(http.MethodPost, "http://"+tc.host+"/", strings.NewReader("x"))
		r.URL.Path = tc.path
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if rec.Code != tc.code || seen != tc.seen {
			t.Errorf("%s%s: %d seen %q, want %d %q", tc.host, tc.path, rec.Code, seen, tc.code, tc.seen)
		}
	}
}

// An encoded traversal or an encoded double slash reaches the gateway as the
// client sent it, also when the rest of the path needed cleaning.
func TestNormalizeAppPathsKeepsEncodedSegments(t *testing.T) {
	var seen string
	mux := http.NewServeMux()
	mux.Handle("/", http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { seen = r.URL.EscapedPath() }))
	h := normalizeAppPaths(mux, "gregale.example")
	for target, want := range map[string]string{
		"/static/%2e%2e/%2e%2e/etc/passwd": "/static/%2e%2e/%2e%2e/etc/passwd",
		"/static/..%2f..%2fetc/passwd":     "/static/..%2f..%2fetc/passwd",
		"/files/a%2F%2Fb.png":              "/files/a%2F%2Fb.png",
		"/files//a%2F%2Fb.png":             "/files/a%2F%2Fb.png",
		"/a//%2e%2e/b":                     "/a/%2e%2e/b",
		"/a%20b//c":                        "/a%20b/c",
		"/a/../b":                          "/b",
	} {
		seen = ""
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://shop.gregale.example"+target, nil))
		if rec.Code != http.StatusOK || seen != want {
			t.Errorf("%s: %d seen %q, want %q", target, rec.Code, seen, want)
		}
	}
}
