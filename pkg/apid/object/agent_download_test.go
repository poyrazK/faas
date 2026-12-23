// adr: 20261217094200
package object_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/object"
)

func TestAgentObjectDownload(t *testing.T) {
	const etag = `"observed"`
	var redirects atomic.Int32
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", etag)
		switch r.URL.Path {
		case "/changed":
			w.Header().Set("ETag", `"changed"`)
		case "/large":
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
			_, _ = io.WriteString(w, "abcd")
			return
		case "/redirect":
			http.Redirect(w, r, "/target", http.StatusFound)
			return
		case "/target":
			redirects.Add(1)
		}
		_, _ = io.WriteString(w, "abc")
	}))
	defer gateway.Close()
	s := &object.Service{}
	if err := s.SetBackupGatewayAddress(gateway.Listener.Addr().String()); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path string
		size int64
		ok   bool
	}{
		{"/ok", 3, true},
		{"/ok", 4, false},
		{"/ok", api.AgentArtifactMaxBytes + 1, false},
		{"/changed", 3, false},
		{"/large", 3, false},
		{"/redirect", 3, false},
	} {
		t.Run(tc.path, func(t *testing.T) {
			signed := api.ObjectSignedRequest{Method: http.MethodGet, URL: "https://objects.example.test" + tc.path}
			data, err := s.ReadAgentObject(t.Context(), signed, etag, tc.size)
			if tc.ok && (err != nil || string(data) != "abc") || !tc.ok && (err == nil || len(data) != 0) {
				t.Fatalf("data %q, error %v", data, err)
			}
		})
	}
	if redirects.Load() != 0 {
		t.Fatal("followed a redirect")
	}
}
