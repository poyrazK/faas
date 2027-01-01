package muxroute

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestKeepPathServesDuplicateSlashesWithoutRedirect(t *testing.T) {
	named := func(name string) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			_, _ = io.WriteString(w, name+" "+r.URL.Path+" "+string(body))
		})
	}
	mux := http.NewServeMux()
	root := named("app")
	mux.Handle("/", root)
	mux.Handle("/v1/synthesize", named("synth"))
	mux.Handle("/v1/internal/realtime/", named("realtime"))
	h := KeepPath(mux, root)
	for _, tc := range []struct {
		target string
		code   int
		body   string
	}{
		{"/a//b", 200, "app /a//b x"},
		{"//a", 200, "app //a x"},
		{"/a/../b", 200, "app /a/../b x"},
		{"/a/b/", 200, "app /a/b/ x"},
		{"/v1/synthesize", 200, "synth /v1/synthesize x"},
		// A form of a private route never reaches the app handler.
		{"//v1/synthesize", 307, ""},
		{"/v1//internal/realtime/connections", 307, ""},
	} {
		rec := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "http://app.example/", strings.NewReader("x"))
		r.URL.Path = tc.target
		h.ServeHTTP(rec, r)
		if rec.Code != tc.code || tc.body != "" && rec.Body.String() != tc.body {
			t.Errorf("%s: %d %q, want %d %q", tc.target, rec.Code, rec.Body.String(), tc.code, tc.body)
		}
	}
}
