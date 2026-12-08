package registrycache

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func digestOf(b []byte) string {
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// fakeRegistry serves one public repository behind an anonymous token, and
// one private repository no anonymous token opens.
type fakeRegistry struct {
	t   *testing.T
	srv *httptest.Server

	mu        sync.Mutex
	manifests map[string][]byte // tag -> body
	blobs     map[string][]byte // digest -> body
	corrupt   bool              // serve blobs with wrong bytes
	down      bool
	calls     []string
}

func newFakeRegistry(t *testing.T) *fakeRegistry {
	f := &fakeRegistry{t: t, manifests: map[string][]byte{}, blobs: map[string][]byte{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeRegistry) host() string { return strings.TrimPrefix(f.srv.URL, "http://") }

func (f *fakeRegistry) setTag(tag string, body []byte) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.manifests[tag] = body
	return digestOf(body)
}

func (f *fakeRegistry) setBlob(body []byte) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	d := digestOf(body)
	f.blobs[d] = body
	return d
}

func (f *fakeRegistry) callLog() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *fakeRegistry) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		http.Error(w, "down", http.StatusServiceUnavailable)
		return
	}
	if r.URL.Path == "/token" {
		if r.Header.Get("Authorization") != "" {
			f.t.Errorf("token request carried credentials")
		}
		scope := r.URL.Query().Get("scope")
		tok := "public"
		if strings.Contains(scope, "private/") {
			tok = "nothing"
		}
		_, _ = fmt.Fprintf(w, `{"token":%q,"expires_in":300}`, tok)
		return
	}
	if r.Header.Get("Authorization") == "" {
		w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer realm="%s/token",service="fake"`, f.srv.URL))
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	f.calls = append(f.calls, r.Method+" "+r.URL.Path)
	name, kind, ref, ok := parsePath(r.URL.Path)
	if !ok || strings.HasPrefix(name, "private/") || r.Header.Get("Authorization") != "Bearer public" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	switch kind {
	case "manifests":
		body, found := f.manifests[ref]
		if !found {
			for _, b := range f.manifests {
				if digestOf(b) == ref {
					body, found = b, true
				}
			}
		}
		if !found {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/vnd.oci.image.manifest.v1+json")
		w.Header().Set("Docker-Content-Digest", digestOf(body))
		if r.Method == http.MethodHead {
			return
		}
		_, _ = w.Write(body)
	case "blobs":
		body, found := f.blobs[ref]
		if !found {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if f.corrupt {
			body = []byte("not the blob")
		}
		_, _ = w.Write(body)
	}
}

type testCache struct {
	*Cache
	clock *time.Time
}

func newTestCache(t *testing.T, maxBytes int64, upstreams ...*fakeRegistry) testCache {
	t.Helper()
	store, err := OpenStore(t.TempDir(), maxBytes, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	hosts := make([]string, len(upstreams))
	for i, u := range upstreams {
		hosts[i] = u.host()
	}
	c := &Cache{Upstreams: hosts, Client: http.DefaultClient, Store: store, Scheme: "http"}
	c.now = func() time.Time { return now }
	store.now = c.now
	return testCache{Cache: c, clock: &now}
}

func get(t *testing.T, h http.Handler, method, path, accept string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestPullsATagOnceAndServesItFromDisk(t *testing.T) {
	up := newFakeRegistry(t)
	layer := up.setBlob([]byte("layer bytes"))
	manifest := []byte(`{"layers":[{"digest":"` + layer + `"}]}`)
	digest := up.setTag("latest", manifest)
	c := newTestCache(t, 1<<20, up)

	rec := get(t, c, http.MethodGet, "/v2/library/alpine/manifests/latest", "")
	if rec.Code != http.StatusOK || rec.Body.String() != string(manifest) || rec.Header().Get("Docker-Content-Digest") != digest {
		t.Fatalf("first pull: %d %q %v", rec.Code, rec.Body.String(), rec.Header())
	}
	if rec := get(t, c, http.MethodGet, "/v2/library/alpine/blobs/"+layer, ""); rec.Code != http.StatusOK || rec.Body.String() != "layer bytes" {
		t.Fatalf("blob: %d %q", rec.Code, rec.Body.String())
	}
	first := up.callLog()
	want := []string{"HEAD /v2/library/alpine/manifests/latest", "GET /v2/library/alpine/manifests/" + digest, "GET /v2/library/alpine/blobs/" + layer}
	if strings.Join(first, ",") != strings.Join(want, ",") {
		t.Fatalf("upstream calls %v, want %v", first, want)
	}
	// Within TagTTL nothing goes upstream.
	get(t, c, http.MethodGet, "/v2/library/alpine/manifests/latest", "")
	get(t, c, http.MethodGet, "/v2/library/alpine/blobs/"+layer, "")
	if got := up.callLog(); len(got) != len(first) {
		t.Fatalf("second pull went upstream: %v", got[len(first):])
	}
	// Past TagTTL the tag is resolved again with HEAD only.
	*c.clock = c.clock.Add(TagTTL + time.Second)
	get(t, c, http.MethodGet, "/v2/library/alpine/manifests/latest", "")
	if got := up.callLog(); len(got) != len(first)+1 || got[len(got)-1] != "HEAD /v2/library/alpine/manifests/latest" {
		t.Fatalf("re-resolve: %v", got)
	}
}

func TestATagIsKeptWhateverTheAcceptOrder(t *testing.T) {
	// Docker sends several Accept lines in no fixed order: they are one
	// set, so a second pull within TagTTL stays on disk.
	up := newFakeRegistry(t)
	up.setTag("1", []byte(`{"layers":[]}`))
	c := newTestCache(t, 1<<20, up)
	pull := func(lines ...string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodHead, "/v2/library/hello/manifests/1", nil)
		for _, l := range lines {
			req.Header.Add("Accept", l)
		}
		rec := httptest.NewRecorder()
		c.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("pull: %d", rec.Code)
		}
	}
	pull("application/vnd.oci.image.index.v1+json", "application/vnd.docker.distribution.manifest.v2+json")
	first := up.callLog()
	pull("application/vnd.docker.distribution.manifest.v2+json, application/vnd.oci.image.index.v1+json")
	if got := up.callLog(); len(got) != len(first) {
		t.Fatalf("the same types in another order went upstream: %v", got[len(first):])
	}
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Add("Accept", "b, a")
	req.Header.Add("Accept", "a")
	if got := requestAccept(req); got != "a, b" {
		t.Fatalf("requestAccept = %q, want %q", got, "a, b")
	}
}

func TestAMovedTagIsNeverStaleWhileUpstreamAnswers(t *testing.T) {
	up := newFakeRegistry(t)
	up.setTag("latest", []byte(`{"v":1}`))
	c := newTestCache(t, 1<<20, up)
	get(t, c, http.MethodGet, "/v2/library/alpine/manifests/latest", "")
	moved := up.setTag("latest", []byte(`{"v":2}`))
	*c.clock = c.clock.Add(TagTTL + time.Second)
	rec := get(t, c, http.MethodGet, "/v2/library/alpine/manifests/latest", "")
	if rec.Header().Get("Docker-Content-Digest") != moved || rec.Body.String() != `{"v":2}` {
		t.Fatalf("moved tag served %q", rec.Body.String())
	}
}

func TestServesARecentTagWhileUpstreamIsDown(t *testing.T) {
	up := newFakeRegistry(t)
	digest := up.setTag("latest", []byte(`{"v":1}`))
	c := newTestCache(t, 1<<20, up)
	get(t, c, http.MethodGet, "/v2/library/alpine/manifests/latest", "")
	up.mu.Lock()
	up.down = true
	up.mu.Unlock()
	*c.clock = c.clock.Add(30 * time.Minute)
	if rec := get(t, c, http.MethodGet, "/v2/library/alpine/manifests/latest", ""); rec.Code != http.StatusOK || rec.Header().Get("Docker-Content-Digest") != digest {
		t.Fatalf("stale within the hour: %d", rec.Code)
	}
	*c.clock = c.clock.Add(TagStaleTTL)
	if rec := get(t, c, http.MethodGet, "/v2/library/alpine/manifests/latest", ""); rec.Code != http.StatusBadGateway {
		t.Fatalf("after the hour: %d, want 502", rec.Code)
	}
}

func TestPrivateImagesAreNotFound(t *testing.T) {
	up := newFakeRegistry(t)
	c := newTestCache(t, 1<<20, up)
	for _, p := range []string{"/v2/private/app/manifests/latest", "/v2/private/app/blobs/" + digestOf([]byte("x"))} {
		if rec := get(t, c, http.MethodGet, p, ""); rec.Code != http.StatusNotFound {
			t.Fatalf("%s: %d, want 404 so dockerd falls back to its own login", p, rec.Code)
		}
	}
}

func TestMirrorsAreTriedInOrder(t *testing.T) {
	empty, full := newFakeRegistry(t), newFakeRegistry(t)
	digest := full.setTag("3.22", []byte(`{"m":1}`))
	c := newTestCache(t, 1<<20, empty, full)
	if rec := get(t, c, http.MethodGet, "/v2/library/alpine/manifests/3.22", ""); rec.Header().Get("Docker-Content-Digest") != digest {
		t.Fatalf("second mirror not used: %d", rec.Code)
	}
}

func TestABlobThatDoesNotMatchItsDigestIsNotKept(t *testing.T) {
	up := newFakeRegistry(t)
	layer := up.setBlob([]byte("real"))
	up.corrupt = true
	c := newTestCache(t, 1<<20, up)
	get(t, c, http.MethodGet, "/v2/library/alpine/blobs/"+layer, "")
	if _, _, err := c.Store.OpenBlob(layer); err == nil {
		t.Fatal("a corrupt blob was stored")
	}
}

func TestEvictsTheLeastRecentlyUsed(t *testing.T) {
	up := newFakeRegistry(t)
	var blobs []string
	for _, ch := range "abcde" {
		blobs = append(blobs, up.setBlob([]byte(strings.Repeat(string(ch), 60))))
	}
	c := newTestCache(t, 250, up) // four 60-byte objects fit; each is under a quarter
	pull := func(d string) {
		get(t, c, http.MethodGet, "/v2/library/x/blobs/"+d, "")
		*c.clock = c.clock.Add(time.Second)
	}
	for _, d := range blobs[:4] {
		pull(d)
	}
	pull(blobs[0]) // a is now newer than b
	pull(blobs[4])
	if _, _, err := c.Store.OpenBlob(blobs[1]); err == nil {
		t.Fatal("b, the least recently used, was kept")
	}
	for _, i := range []int{0, 2, 3, 4} {
		f, _, err := c.Store.OpenBlob(blobs[i])
		if err != nil {
			t.Fatalf("blob %d evicted: %v", i, err)
		}
		_ = f.Close()
	}
}

func TestRefusesAnythingButPulls(t *testing.T) {
	c := newTestCache(t, 1<<20, newFakeRegistry(t))
	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, "/v2/library/alpine/blobs/uploads/"},
		{http.MethodGet, "/v2/library/../secrets/manifests/latest"},
		{http.MethodGet, "/v2/_catalog"},
		{http.MethodGet, "/v2/library/alpine/tags/list"},
		{http.MethodGet, "/v2/library/alpine/manifests/sha512:" + strings.Repeat("a", 128)},
	} {
		if rec := get(t, c, tc.method, tc.path, ""); rec.Code < 400 {
			t.Fatalf("%s %s answered %d", tc.method, tc.path, rec.Code)
		}
	}
	rec := get(t, c, http.MethodGet, "/v2/", "")
	if rec.Code != http.StatusOK || rec.Header().Get("Docker-Distribution-API-Version") != "registry/2.0" {
		t.Fatalf("version check: %d", rec.Code)
	}
}

func TestParseBearer(t *testing.T) {
	got, ok := parseBearer(`Bearer realm="https://auth.docker.io/token",service="registry.docker.io",scope="repository:library/alpine:pull"`)
	if !ok || got["realm"] != "https://auth.docker.io/token" || got["service"] != "registry.docker.io" || got["scope"] != "repository:library/alpine:pull" {
		t.Fatalf("parseBearer = %v %v", got, ok)
	}
	if _, ok := parseBearer(`Basic realm="x"`); ok {
		t.Fatal("Basic parsed as Bearer")
	}
}
