// adr: 20261207161113 §6 — sandboxes write these requests and root vmmd
// serves them.
package registrycache

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestRefusesAnOversizedAccept(t *testing.T) {
	up := newFakeRegistry(t)
	up.setTag("latest", []byte(`{"schemaVersion":2}`))
	c := newTestCache(t, 1<<20, up)
	if rec := get(t, c, http.MethodGet, "/v2/library/app/manifests/latest", manifestTypes+", "+strings.Repeat("a", api.SandboxRegistryCacheAcceptMaxBytes)); rec.Code != http.StatusRequestHeaderFieldsTooLarge {
		t.Fatalf("status %d", rec.Code)
	}
	if calls := up.callLog(); len(calls) != 0 || c.tags != nil {
		t.Fatalf("the request reached upstream or was remembered: %q", calls)
	}
}

// Whatever a sandbox asks, the cache must not panic, must send upstream only
// a GET or HEAD for a plain manifest or blob path on the configured host, and
// must keep only bounded keys in memory.
func FuzzServeHTTP(f *testing.F) {
	digest := "sha256:" + strings.Repeat("a", 64)
	f.Add("GET", "/v2/", "", "")
	f.Add("GET", "/v2/library/redis/manifests/latest", manifestTypes, "")
	f.Add("HEAD", "/v2/library/redis/manifests/"+digest, "a,b, a", "")
	f.Add("GET", "/v2/library/redis/blobs/"+digest, "", "bytes=1-9")
	f.Add("GET", "/v2/user/manifests/manifests/v1", "", "")
	f.Add("GET", "/v2/../../etc/passwd/blobs/"+digest, "", "bytes=-1")
	f.Add("GET", "/v2/a@evil.example/manifests/x", strings.Repeat("a,", 9000), "")
	f.Add("POST", "/v2/library/redis/blobs/uploads", "", "")
	f.Fuzz(func(t *testing.T, method, path, accept, byteRange string) {
		if !strings.HasPrefix(path, "/") {
			return
		}
		store, err := OpenStore(t.TempDir(), 1<<20, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		c := &Cache{Upstreams: []string{"hub.invalid"}, Store: store, Scheme: "https"}
		c.Client = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			if r.URL.Scheme != "https" || r.URL.Host != "hub.invalid" || r.URL.User != nil || r.URL.RawQuery != "" ||
				(r.Method != http.MethodGet && r.Method != http.MethodHead) {
				t.Errorf("upstream request %s %s", r.Method, r.URL)
			}
			if _, _, _, ok := parsePath(r.URL.Path); !ok || strings.Contains(r.URL.Path, "..") && !strings.Contains(r.URL.Path, "/manifests/") {
				t.Errorf("upstream path %q", r.URL.Path)
			}
			if len(r.Header.Get("Accept")) > api.SandboxRegistryCacheAcceptMaxBytes {
				t.Errorf("forwarded a %d-byte Accept", len(r.Header.Get("Accept")))
			}
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
				Body: io.NopCloser(strings.NewReader("{}")), ContentLength: 2, Request: r}, nil
		})}
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Method, req.URL = method, &url.URL{Path: path}
		if accept != "" {
			req.Header.Set("Accept", accept)
		}
		if byteRange != "" {
			req.Header.Set("Range", byteRange)
		}
		c.ServeHTTP(httptest.NewRecorder(), req)
		if c.tags != nil {
			for key := range c.tags.items {
				if len(key) > api.SandboxRegistryCacheAcceptMaxBytes+512 {
					t.Errorf("remembered a %d-byte key", len(key))
				}
			}
		}
		if len(c.inflight) != 0 {
			t.Errorf("%d fetches never landed", len(c.inflight))
		}
	})
}
