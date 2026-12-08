package registrycache

import (
	"bytes"
	"errors"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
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
	only      map[string]string // digest -> the one repository serving it
	gate      chan struct{}     // when set before any request, blob GETs wait on it
	down      bool
	calls     []string
}

func newFakeRegistry(t *testing.T) *fakeRegistry {
	f := &fakeRegistry{t: t, manifests: map[string][]byte{}, blobs: map[string][]byte{}, only: map[string]string{}}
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
	if f.gate != nil && r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/blobs/") && r.Header.Get("Authorization") != "" {
		<-f.gate
	}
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
		if repo, pinned := f.only[ref]; pinned && repo != name {
			found = false
		}
		if !found {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if f.corrupt {
			body = []byte("not the blob")
		}
		// Ranges are honoured, as Docker Hub's blob CDN does.
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(body))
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

func TestServesAManifestTheStoreCannotKeep(t *testing.T) {
	// The disk at its floor makes a manifest a pass-through, never a 502
	// blamed on Docker Hub.
	up := newFakeRegistry(t)
	manifest := []byte(`{"layers":[]}`)
	digest := up.setTag("1", manifest)
	store, err := OpenStore(t.TempDir(), 1<<20, func() int64 { return 1 << 62 }, nil)
	if err != nil {
		t.Fatal(err)
	}
	c := &Cache{Upstreams: []string{up.host()}, Client: http.DefaultClient, Store: store, Scheme: "http"}
	for _, path := range []string{"/v2/library/hello/manifests/1", "/v2/library/hello/manifests/" + digest} {
		if rec := get(t, c, http.MethodGet, path, ""); rec.Code != http.StatusOK || rec.Body.String() != string(manifest) {
			t.Fatalf("%s with the disk at its floor = %d %q", path, rec.Code, rec.Body.String())
		}
	}
	if store.HasManifest(digest) {
		t.Fatal("the store kept a manifest past its floor")
	}
}

func TestARangedBlobMissPassesTheRangeThrough(t *testing.T) {
	// A resumed download gets the bytes it asked for, with 206, and the
	// partial body is not stored.
	up := newFakeRegistry(t)
	layer := up.setBlob([]byte("0123456789"))
	c := newTestCache(t, 1<<20, up)
	req := httptest.NewRequest(http.MethodGet, "/v2/library/hello/blobs/"+layer, nil)
	req.Header.Set("Range", "bytes=4-")
	rec := httptest.NewRecorder()
	c.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent || rec.Body.String() != "456789" || rec.Header().Get("Content-Range") != "bytes 4-9/10" {
		t.Fatalf("ranged miss = %d %q %v", rec.Code, rec.Body.String(), rec.Header())
	}
	if f, _, err := c.Store.OpenBlob(layer); err == nil {
		_ = f.Close()
		t.Fatal("a partial body was stored")
	}
	// A full GET afterwards is stored, and a ranged hit is served from it.
	if rec := get(t, c, http.MethodGet, "/v2/library/hello/blobs/"+layer, ""); rec.Code != http.StatusOK || rec.Body.String() != "0123456789" {
		t.Fatalf("full GET = %d %q", rec.Code, rec.Body.String())
	}
	before := len(up.callLog())
	rec = httptest.NewRecorder()
	c.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent || rec.Body.String() != "456789" || len(up.callLog()) != before {
		t.Fatalf("ranged hit = %d %q, upstream calls %v", rec.Code, rec.Body.String(), up.callLog()[before:])
	}
}

func TestOneTagPullCountsOnce(t *testing.T) {
	up := newFakeRegistry(t)
	up.setTag("1", []byte(`{"layers":[]}`))
	c := newTestCache(t, 1<<20, up)
	m := NewMetrics(prometheus.NewRegistry())
	c.Metrics = m
	count := func(result string) float64 { return testutil.ToFloat64(m.requests.WithLabelValues(result)) }
	get(t, c, http.MethodGet, "/v2/library/hello/manifests/1", "")
	if count("miss") != 1 || count("hit") != 0 {
		t.Fatalf("first pull: miss %v hit %v, want 1 and 0", count("miss"), count("hit"))
	}
	get(t, c, http.MethodGet, "/v2/library/hello/manifests/1", "")
	if count("hit") != 1 || count("miss") != 1 {
		t.Fatalf("second pull: hit %v miss %v, want 1 and 1", count("hit"), count("miss"))
	}
}

func TestAnUnreadableObjectLeavesTheDisk(t *testing.T) {
	dir := t.TempDir()
	store, err := OpenStore(dir, 1<<20, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	body := []byte(`{}`)
	digest := digestOf(body)
	if err := store.PutManifest(digest, "application/json", body); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, rel("manifests", digest))
	if err := os.WriteFile(path, []byte("no newline"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Manifest(digest); err == nil {
		t.Fatal("a broken manifest read")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("the forgotten manifest is still on disk: %v", err)
	}
}

// A stored layer is shared by digest across the node's sessions; asked for
// under a repository that does not hold it, the cache answers as Docker Hub
// would (404), so a session cannot learn what a neighbour pulled.
func TestAStoredBlobIsNotServedUnderAnotherRepository(t *testing.T) {
	up := newFakeRegistry(t)
	layer := up.setBlob([]byte("internal tool layer"))
	up.only[layer] = "acme/tool"
	c := newTestCache(t, 1<<20, up)
	if rec := get(t, c, http.MethodGet, "/v2/acme/tool/blobs/"+layer, ""); rec.Code != http.StatusOK {
		t.Fatalf("the neighbour's pull: %d", rec.Code)
	}
	if rec := get(t, c, http.MethodGet, "/v2/zzz/nonexistent/blobs/"+layer, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("a probe under a made-up name: %d, want 404", rec.Code)
	}
	// A repository upstream confirms is served from the store.
	delete(up.only, layer)
	before := len(up.callLog())
	if rec := get(t, c, http.MethodGet, "/v2/library/other/blobs/"+layer, ""); rec.Code != http.StatusOK {
		t.Fatalf("a repository that holds the layer: %d", rec.Code)
	}
	calls := up.callLog()[before:]
	if len(calls) != 1 || !strings.HasPrefix(calls[0], "HEAD ") {
		t.Fatalf("confirming under a new name: %v, want one HEAD", calls)
	}
	// Confirmed once, served again without asking.
	before = len(up.callLog())
	get(t, c, http.MethodGet, "/v2/library/other/blobs/"+layer, "")
	if calls := up.callLog()[before:]; len(calls) != 0 {
		t.Fatalf("a confirmed name asked upstream again: %v", calls)
	}
}

// A blob request counts once: a corrupt upstream blob is a digest_mismatch,
// not also a miss, and a HEAD that fetched nothing is a head.
func TestABlobRequestCountsOnce(t *testing.T) {
	up := newFakeRegistry(t)
	layer := up.setBlob([]byte("real"))
	up.corrupt = true
	c := newTestCache(t, 1<<20, up)
	m := NewMetrics(prometheus.NewRegistry())
	c.Metrics = m
	count := func(result string) float64 { return testutil.ToFloat64(m.requests.WithLabelValues(result)) }
	get(t, c, http.MethodGet, "/v2/library/alpine/blobs/"+layer, "")
	if count("digest_mismatch") != 1 || count("miss") != 0 {
		t.Fatalf("corrupt blob: digest_mismatch %v miss %v, want 1 and 0", count("digest_mismatch"), count("miss"))
	}
	get(t, c, http.MethodHead, "/v2/library/alpine/blobs/"+layer, "")
	if count("head") != 1 || count("miss") != 0 {
		t.Fatalf("HEAD: head %v miss %v, want 1 and 0", count("head"), count("miss"))
	}
}

// Last use survives a vmmd restart: a read stamps the file's mtime, so a
// hot old layer outlives a cold newer one when the reopened store evicts.
func TestLastUseSurvivesAReopen(t *testing.T) {
	dir := t.TempDir()
	store, err := OpenStore(dir, 1<<20, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	store.now = func() time.Time { return now }
	put := func(b []byte) string {
		d := digestOf(b)
		p, err := store.NewBlob(d, int64(len(b)))
		if err != nil {
			t.Fatal(err)
		}
		_, _ = p.Write(b)
		if err := p.Commit(); err != nil {
			t.Fatal(err)
		}
		return d
	}
	hot := put([]byte(strings.Repeat("h", 100)))
	now = now.Add(24 * time.Hour)
	cold := put([]byte(strings.Repeat("c", 100)))
	now = now.Add(24 * time.Hour)
	f, _, err := store.OpenBlob(hot)
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	reopened, err := OpenStore(dir, 150, nil, nil) // room for one
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := reopened.OpenBlob(cold); err == nil {
		t.Fatal("the cold blob outlived the hot one")
	}
	f, _, err = reopened.OpenBlob(hot)
	if err != nil {
		t.Fatalf("the hot blob was evicted by download time: %v", err)
	}
	_ = f.Close()
}

// Remembered tags are bounded and drop the least recently used in O(1).
func TestTagsDropTheLeastRecentlyUsed(t *testing.T) {
	l := newLRU[int](2)
	l.Put("a", 1)
	l.Put("b", 2)
	l.Get("a")
	l.Put("c", 3)
	if _, ok := l.Get("b"); ok {
		t.Fatal("b, the least recently used, was kept")
	}
	if v, ok := l.Get("a"); !ok || v != 1 {
		t.Fatal("a, used since, was dropped")
	}
	if l.Len() != 2 {
		t.Fatalf("len %d, want 2", l.Len())
	}
}

// Concurrent misses for one blob download it once: the others wait and are
// served from the store, so N sessions pulling a new image cost one copy of
// each layer against Docker Hub's anonymous limit.
func TestConcurrentMissesDownloadABlobOnce(t *testing.T) {
	up := newFakeRegistry(t)
	layer := up.setBlob([]byte(strings.Repeat("l", 1000)))
	up.gate = make(chan struct{})
	c := newTestCache(t, 1<<20, up)
	path := "/v2/library/node/blobs/" + layer
	codes := make(chan int, 5)
	go func() { codes <- get(t, c, http.MethodGet, path, "").Code }()
	waitInflight := time.Now().Add(5 * time.Second)
	for {
		c.mu.Lock()
		_, leading := c.inflight["blobs|"+layer]
		c.mu.Unlock()
		if leading {
			break
		}
		if time.Now().After(waitInflight) {
			t.Fatal("the first miss never started its download")
		}
		time.Sleep(5 * time.Millisecond)
	}
	for range 4 {
		go func() { codes <- get(t, c, http.MethodGet, path, "").Code }()
	}
	time.Sleep(100 * time.Millisecond)
	close(up.gate)
	for range 5 {
		if code := <-codes; code != http.StatusOK {
			t.Fatalf("a pull answered %d", code)
		}
	}
	gets := 0
	for _, call := range up.callLog() {
		if call == "GET "+path {
			gets++
		}
	}
	if gets != 1 {
		t.Fatalf("upstream blob GETs = %d, want 1", gets)
	}
}

// Writes in progress reserve their bytes, so concurrent downloads cannot
// together take the disk below its floor; an object of unknown size
// reserves as it grows and is dropped when it cannot.
func TestDownloadsReserveDiskAgainstTheFloor(t *testing.T) {
	store, err := OpenStore(t.TempDir(), 1<<30, func() int64 { return 9_000 }, nil)
	if err != nil {
		t.Fatal(err)
	}
	store.freeBytes = func() (int64, error) { return 10_000, nil } // 1,000 bytes above the floor
	a := digestOf([]byte("a"))
	first, err := store.NewBlob(a, 600)
	if err != nil {
		t.Fatalf("the first download: %v", err)
	}
	if _, err := store.NewBlob(digestOf([]byte("b")), 600); !errors.Is(err, ErrNotStored) {
		t.Fatalf("a second download past the floor: %v, want ErrNotStored", err)
	}
	first.Abort()
	second, err := store.NewBlob(digestOf([]byte("b")), 600)
	if err != nil {
		t.Fatalf("after the first was dropped: %v", err)
	}
	second.Abort()

	body := []byte("unknown size")
	unknown, err := store.NewBlob(digestOf(body), -1)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = unknown.Write(body) // needs a reserveStep the floor does not leave
	if err := unknown.Commit(); !errors.Is(err, ErrNotStored) {
		t.Fatalf("an unknown-size blob past the floor: %v, want ErrNotStored", err)
	}
	store.mu.Lock()
	left := store.outstanding
	store.mu.Unlock()
	if left != 0 {
		t.Fatalf("outstanding after every write ended = %d, want 0", left)
	}
}

// stallWriter is a guest that reads nothing until released.
type stallWriter struct {
	header  http.Header
	release chan struct{}
}

func (s *stallWriter) Header() http.Header { return s.header }
func (s *stallWriter) WriteHeader(int)      {}
func (s *stallWriter) Write(b []byte) (int, error) {
	<-s.release
	return len(b), nil
}

// A guest that reads its download slowly holds back only itself: a
// neighbour waiting on the same blob sees the fetch stall and fetches on
// its own.
func TestASlowGuestDoesNotHoldUpANeighboursPull(t *testing.T) {
	up := newFakeRegistry(t)
	layer := up.setBlob([]byte(strings.Repeat("l", 1000)))
	c := newTestCache(t, 1<<20, up)
	c.followEvery = 50 * time.Millisecond
	path := "/v2/library/node/blobs/" + layer
	slow := &stallWriter{header: http.Header{}, release: make(chan struct{})}
	leaderDone := make(chan struct{})
	go func() {
		c.ServeHTTP(slow, httptest.NewRequest(http.MethodGet, path, nil))
		close(leaderDone)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		c.mu.Lock()
		_, leading := c.inflight["blobs|"+layer]
		c.mu.Unlock()
		if leading {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the slow guest's download never started")
		}
		time.Sleep(5 * time.Millisecond)
	}
	got := make(chan int, 1)
	go func() { got <- get(t, c, http.MethodGet, path, "").Code }()
	select {
	case code := <-got:
		if code != http.StatusOK {
			t.Fatalf("the neighbour's pull: %d", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the neighbour's pull waited on a slow guest")
	}
	close(slow.release)
	<-leaderDone
}

func TestParsePathSplitsAtTheLastSegment(t *testing.T) {
	d := digestOf([]byte("x"))
	for _, tc := range []struct{ path, name, kind, ref string }{
		{"/v2/library/alpine/manifests/3.22", "library/alpine", "manifests", "3.22"},
		{"/v2/user/manifests/blobs/" + d, "user/manifests", "blobs", d},
		{"/v2/user/blobs/manifests/latest", "user/blobs", "manifests", "latest"},
	} {
		name, kind, ref, ok := parsePath(tc.path)
		if !ok || name != tc.name || kind != tc.kind || ref != tc.ref {
			t.Errorf("parsePath(%q) = %q %q %q %v", tc.path, name, kind, ref, ok)
		}
	}
	if _, _, _, ok := parsePath("/v2/user/manifests/blobs/a/b"); ok {
		t.Error("a ref with a slash parsed")
	}
}
