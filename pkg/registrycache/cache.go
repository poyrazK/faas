// Package registrycache is the node-local Docker Hub pull-through cache that
// vmmd serves to sandbox sessions running Docker (ADR-20261207161113 §6).
//
// A guest's dockerd lists the cache as its Docker Hub mirror. The cache
// answers only the pull API (GET and HEAD of /v2/), fetches anonymously
// from the operator's Docker Hub mirrors and then Docker Hub itself, and
// keeps manifests and blobs on disk by digest, each checked against its
// digest before it is stored. Tags are resolved upstream on every pull
// (with HEAD, which Docker Hub does not count as a pull) and remembered for
// at most TagTTL, so a moved tag is never served stale while an upstream
// answers. Because every fetch is anonymous, the cache holds only public
// images, the same for every account: a private image is answered 404, and
// dockerd falls back to Docker Hub with the session's own login.
package registrycache

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/onebox-faas/faas/pkg/lazyregexp"
)

const (
	// DockerHub is the registry the cache falls back to after the mirrors.
	DockerHub = "registry-1.docker.io"
	// TagTTL bounds how long a resolved tag is reused without asking
	// upstream again.
	TagTTL = 60 * time.Second
	// TagStaleTTL bounds how old a resolution may be when every upstream
	// is unreachable and the cache answers from what it has.
	TagStaleTTL = time.Hour
	// MaxManifestBytes bounds a manifest the cache reads into memory.
	MaxManifestBytes = 4 << 20
	// maxAcceptBytes bounds the media types a request lists. They are part of
	// a tag's in-memory key, so a guest must not choose their size; Docker
	// and containerd send well under 1 KiB.
	maxAcceptBytes = 4 << 10
	// maxTags bounds the in-memory tag resolutions.
	maxTags = 20_000
	// maxConfirmed bounds the remembered (repository, object) pairs the
	// cache has seen upstream serve under that repository.
	maxConfirmed = 100_000
)

var (
	repoName  = lazyregexp.New(`^[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*(?:/[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*)*$`)
	tagRef    = lazyregexp.New(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,127}$`)
	digestRef = lazyregexp.New(`^sha256:[a-f0-9]{64}$`)
)

// manifestTypes is the Accept the cache sends for a manifest when the guest
// sent none it may forward.
const manifestTypes = "application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, " +
	"application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json"

// Cache is an http.Handler serving the Docker Hub mirror API.
type Cache struct {
	// Upstreams are tried in order: the operator's Docker Hub mirrors,
	// then DockerHub. Each is a host reached over HTTPS.
	Upstreams []string
	// Client fetches from upstreams; it must not add credentials.
	Client  *http.Client
	Store   *Store
	Metrics *Metrics
	Log     *slog.Logger
	// Scheme is https; tests set http.
	Scheme string

	now    func() time.Time
	tokens tokenCache
	// followEvery replaces followCheck in tests.
	followEvery time.Duration

	mu   sync.Mutex
	tags *lru[tagEntry]
	// confirmed holds "<kind>|<name>|<digest>" for each object upstream
	// served under that repository name. A stored object is shared by
	// digest across every session on the node, so it is served under a
	// name only once that name is confirmed to hold it: otherwise a
	// session could ask for a neighbour's layer under a made-up name and
	// learn from the hit what the neighbour pulled.
	confirmed *lru[struct{}]
	// inflight holds the fetch under way per object: a concurrent miss for
	// the same object waits for it and then reads the store, instead of
	// downloading it again.
	inflight map[string]*flight
}

// flight is one object's fetch. done closes when it ends; progress counts
// the bytes it has stored, so a waiter can tell a fetch moving from one a
// slow guest holds back.
type flight struct {
	done     chan struct{}
	progress atomic.Int64
}

const (
	// followCheck is how often a waiter checks the fetch it waits on, and
	// followMinBytes the least that fetch must store between checks. A
	// leader its own guest holds back (a slow reader) stalls; its waiters
	// then fetch on their own, so no tenant can hold up a neighbour's pull.
	// A manifest fetch stores nothing until it ends, so a waiter gives one
	// at most followCheck.
	followCheck    = 5 * time.Second
	followMinBytes = 256 << 10
)

// lead makes the caller the one fetching key (leader true), or returns the
// fetch already under way.
func (c *Cache) lead(key string) (f *flight, leader bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if f, ok := c.inflight[key]; ok {
		return f, false
	}
	if c.inflight == nil {
		c.inflight = map[string]*flight{}
	}
	f = &flight{done: make(chan struct{})}
	c.inflight[key] = f
	return f, true
}

// land ends the leader's fetch of key and wakes its waiters.
func (c *Cache) land(key string, f *flight) {
	c.mu.Lock()
	if c.inflight[key] == f {
		delete(c.inflight, key)
	}
	c.mu.Unlock()
	close(f.done)
}

// follow returns the flight the caller now leads (land it when done), or
// nil when the caller should read the store and fetch on its own if that
// misses: the fetch it waited for ended, or stalled. ok is false when the
// caller's client left.
func (c *Cache) follow(r *http.Request, key string) (lead *flight, ok bool) {
	f, leader := c.lead(key)
	if leader {
		return f, true
	}
	every := followCheck
	if c.followEvery > 0 {
		every = c.followEvery
	}
	t := time.NewTicker(every)
	defer t.Stop()
	last := f.progress.Load()
	for {
		select {
		case <-f.done:
			return nil, true
		case <-r.Context().Done():
			return nil, false
		case <-t.C:
			now := f.progress.Load()
			if now-last < followMinBytes {
				return nil, true
			}
			last = now
		}
	}
}

type tagEntry struct {
	digest      string
	contentType string
	resolved    time.Time
}

// New returns a cache over store pulling from mirrors, then Docker Hub.
func New(store *Store, mirrors []string, client *http.Client, metrics *Metrics, log *slog.Logger) *Cache {
	if log == nil {
		log = slog.Default()
	}
	ups := append(append([]string(nil), mirrors...), DockerHub)
	return &Cache{Upstreams: ups, Client: client, Store: store, Metrics: metrics, Log: log, Scheme: "https"}
}

func (c *Cache) logger() *slog.Logger {
	if c.Log != nil {
		return c.Log
	}
	return slog.Default()
}

func (c *Cache) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

// ServeHTTP implements http.Handler.
func (c *Cache) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		registryError(w, http.StatusMethodNotAllowed, "UNSUPPORTED", "the Docker Hub cache only pulls")
		return
	}
	if r.URL.Path == "/v2" || r.URL.Path == "/v2/" {
		w.Header().Set("Docker-Distribution-API-Version", "registry/2.0")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, "{}")
		}
		return
	}
	name, kind, ref, ok := parsePath(r.URL.Path)
	if !ok {
		registryError(w, http.StatusNotFound, "NAME_UNKNOWN", "the Docker Hub cache serves only manifests and blobs")
		return
	}
	if kind == "manifests" && len(requestAccept(r)) > maxAcceptBytes {
		registryError(w, http.StatusRequestHeaderFieldsTooLarge, "UNSUPPORTED", "the Accept header lists too many media types")
		return
	}
	switch {
	case kind == "blobs" && digestRef.MatchString(ref):
		c.serveBlob(w, r, name, ref)
	case kind == "manifests" && digestRef.MatchString(ref):
		c.serveManifestDigest(w, r, name, ref, requestAccept(r), true)
	case kind == "manifests" && tagRef.MatchString(ref):
		c.serveManifestTag(w, r, name, ref)
	default:
		registryError(w, http.StatusNotFound, "MANIFEST_UNKNOWN", "only sha256 digests and plain tags are served")
	}
}

// parsePath splits /v2/<name>/{manifests,blobs}/<ref> at whichever of the
// two segments comes last: a repository may itself have a path segment
// named manifests or blobs (user/manifests).
func parsePath(p string) (name, kind, ref string, ok bool) {
	rest, found := strings.CutPrefix(p, "/v2/")
	if !found {
		return "", "", "", false
	}
	i, k := -1, ""
	for _, seg := range []string{"/manifests/", "/blobs/"} {
		if j := strings.LastIndex(rest, seg); j > i {
			i, k = j, seg
		}
	}
	if i <= 0 {
		return "", "", "", false
	}
	name, ref = rest[:i], rest[i+len(k):]
	if len(name) > 255 || !repoName.MatchString(name) || ref == "" || strings.Contains(ref, "/") {
		return "", "", "", false
	}
	return name, strings.Trim(k, "/"), ref, true
}

// serveManifestTag resolves name:tag upstream, then serves its digest.
func (c *Cache) serveManifestTag(w http.ResponseWriter, r *http.Request, name, tag string) {
	accept := requestAccept(r)
	key := name + ":" + tag + "|" + accept
	c.mu.Lock()
	var entry tagEntry
	known := false
	if c.tags != nil {
		entry, known = c.tags.Get(key)
	}
	c.mu.Unlock()
	now := c.clock()
	if known && now.Sub(entry.resolved) < TagTTL && c.Store.HasManifest(entry.digest) {
		c.Metrics.request("hit")
		c.serveManifestDigest(w, r, name, entry.digest, accept, false)
		return
	}
	digest, contentType, err := c.resolveTag(r.Context(), name, tag, accept)
	if err != nil {
		if errors.Is(err, errNotFound) {
			c.Metrics.request("not_found")
			registryError(w, http.StatusNotFound, "MANIFEST_UNKNOWN", "not a public Docker Hub image")
			return
		}
		if known && now.Sub(entry.resolved) < TagStaleTTL && c.Store.HasManifest(entry.digest) {
			c.Metrics.request("stale")
			c.logger().Warn("registrycache: upstreams unreachable; serving a recent tag", "name", name, "tag", tag, "err", err)
			c.serveManifestDigest(w, r, name, entry.digest, accept, false)
			return
		}
		c.Metrics.request("error")
		c.logger().Warn("registrycache: tag not resolved", "name", name, "tag", tag, "err", err)
		registryError(w, http.StatusBadGateway, "UNAVAILABLE", "Docker Hub did not answer")
		return
	}
	c.rememberTag(key, tagEntry{digest: digest, contentType: contentType, resolved: now})
	// Upstream resolved the tag under this name, so the digest is this
	// repository's.
	c.confirm("manifests", name, digest)
	c.serveManifestDigest(w, r, name, digest, accept, true)
}

// rememberTag keeps a resolution, dropping the least recently used one when
// the map is full: O(1) under the lock every manifest request takes.
func (c *Cache) rememberTag(key string, e tagEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.tags == nil {
		c.tags = newLRU[tagEntry](maxTags)
	}
	c.tags.Put(key, e)
}

// confirm records that upstream serves the object under name.
func (c *Cache) confirm(kind, name, digest string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.confirmed == nil {
		c.confirmed = newLRU[struct{}](maxConfirmed)
	}
	c.confirmed.Put(kind+"|"+name+"|"+digest, struct{}{})
}

// servesUnder reports whether a stored object may be served under name:
// the name is confirmed already, or upstream answers HEAD for it under the
// name now. When an upstream cannot answer, the stored object is served:
// a pull keeps working through an outage, which a probe cannot tell from a
// neighbour's pull only while that outage lasts.
func (c *Cache) servesUnder(r *http.Request, kind, name, digest, accept string) bool {
	key := kind + "|" + name + "|" + digest
	c.mu.Lock()
	ok := false
	if c.confirmed != nil {
		_, ok = c.confirmed.Get(key)
	}
	c.mu.Unlock()
	if ok {
		return true
	}
	if kind == "manifests" {
		accept = manifestAccept(accept)
	} else {
		accept = ""
	}
	notFound, failed := 0, 0
	for _, up := range c.Upstreams {
		resp, err := c.fetch(r.Context(), http.MethodHead, up, name, "/v2/"+name+"/"+kind+"/"+digest, accept, "")
		if err != nil {
			failed++
			continue
		}
		_ = resp.Body.Close()
		switch resp.StatusCode {
		case http.StatusOK:
			c.confirm(kind, name, digest)
			return true
		case http.StatusNotFound, http.StatusUnauthorized, http.StatusForbidden:
			notFound++
		default:
			failed++
		}
	}
	// Refused only when every upstream answered and none has it under the
	// name, as resolveTag decides not_found: a mirror without the image
	// while Docker Hub is down is not a "no".
	return notFound == 0 || failed > 0
}

// resolveTag asks each upstream for the tag's digest with HEAD; an upstream
// that answers HEAD without a digest is asked with GET, and the manifest it
// returns is stored.
func (c *Cache) resolveTag(ctx context.Context, name, tag, accept string) (string, string, error) {
	path := "/v2/" + name + "/manifests/" + tag
	var errs []error
	notFound := 0
	for _, up := range c.Upstreams {
		resp, err := c.fetch(ctx, http.MethodHead, up, name, path, manifestAccept(accept), "")
		if err != nil {
			errs = append(errs, err)
			continue
		}
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			notFound++
			continue
		}
		if resp.StatusCode != http.StatusOK {
			errs = append(errs, fmt.Errorf("%s: HEAD manifest: %s", up, resp.Status))
			continue
		}
		if d := resp.Header.Get("Docker-Content-Digest"); digestRef.MatchString(d) {
			return d, resp.Header.Get("Content-Type"), nil
		}
		d, ct, _, err := c.fetchManifest(ctx, up, name, path, accept, "")
		if err != nil {
			errs = append(errs, err)
			continue
		}
		return d, ct, nil
	}
	if notFound > 0 && len(errs) == 0 {
		return "", "", errNotFound
	}
	return "", "", errors.Join(errs...)
}

// errClientGone is a request whose client left while it waited.
var errClientGone = errors.New("registrycache: client left")

// serveManifestDigest serves a manifest by digest from the store, fetching
// it once when missing. count records the request's result; a tag request
// that already recorded its own (hit, stale) passes false, so one pull
// counts once.
func (c *Cache) serveManifestDigest(w http.ResponseWriter, r *http.Request, name, digest, accept string, count bool) {
	record := func(result string) {
		if count {
			c.Metrics.request(result)
		}
	}
	body, contentType, result, err := c.manifestByDigest(r, name, digest, accept)
	switch {
	case errors.Is(err, errClientGone):
		return
	case errors.Is(err, errNotFound):
		record("not_found")
		registryError(w, http.StatusNotFound, "MANIFEST_UNKNOWN", "not a public Docker Hub image")
		return
	case err != nil:
		record("error")
		c.logger().Warn("registrycache: manifest fetch failed", "name", name, "digest", digest, "err", err)
		registryError(w, http.StatusBadGateway, "UNAVAILABLE", "Docker Hub did not answer")
		return
	}
	record(result)
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Docker-Content-Digest", digest)
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(body)
	}
}

// manifestByDigest returns a manifest from the store (result hit) or from
// upstream (miss). One fetch per manifest runs at a time, and it ends before
// its own response is written, so a waiter never waits on another guest.
func (c *Cache) manifestByDigest(r *http.Request, name, digest, accept string) (body []byte, contentType, result string, err error) {
	key := "manifests|" + digest
	body, contentType, err = c.Store.Manifest(digest)
	if err != nil {
		f, ok := c.follow(r, key)
		if !ok {
			return nil, "", "", errClientGone
		}
		if f != nil {
			defer c.land(key, f)
		} else {
			body, contentType, err = c.Store.Manifest(digest)
		}
	}
	if err != nil {
		body, contentType, err = c.fetchManifestAny(r.Context(), name, digest, accept)
		return body, contentType, "miss", err
	}
	if !c.servesUnder(r, "manifests", name, digest, accept) {
		return nil, "", "", errNotFound
	}
	return body, contentType, "hit", nil
}

// fetchManifestAny fetches a manifest by digest from the first upstream
// that has it. A manifest the store cannot keep (disk at its floor) is
// still returned: it was checked against its digest.
func (c *Cache) fetchManifestAny(ctx context.Context, name, digest, accept string) (body []byte, contentType string, err error) {
	for _, up := range c.Upstreams {
		if _, contentType, body, err = c.fetchManifest(ctx, up, name, "/v2/"+name+"/manifests/"+digest, accept, digest); err == nil {
			return body, contentType, nil
		}
	}
	return nil, "", err
}

// fetchManifest GETs a manifest from up, checks it against want (or computes
// its digest when want is empty) and stores it. It returns the manifest
// even when the store cannot keep it: the disk at its floor or the
// manifest's own size makes a pass-through, never an upstream failure.
func (c *Cache) fetchManifest(ctx context.Context, up, name, path, accept, want string) (digest, contentType string, body []byte, err error) {
	resp, err := c.fetch(ctx, http.MethodGet, up, name, path, manifestAccept(accept), "")
	if err != nil {
		return "", "", nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound, http.StatusUnauthorized, http.StatusForbidden:
		return "", "", nil, errNotFound
	default:
		return "", "", nil, fmt.Errorf("%s: GET manifest: %s", up, resp.Status)
	}
	body, err = io.ReadAll(io.LimitReader(resp.Body, MaxManifestBytes+1))
	if err != nil {
		return "", "", nil, fmt.Errorf("%s: read manifest: %w", up, err)
	}
	if len(body) > MaxManifestBytes {
		return "", "", nil, fmt.Errorf("%s: manifest over %d bytes", up, MaxManifestBytes)
	}
	sum := sha256.Sum256(body)
	digest = "sha256:" + hex.EncodeToString(sum[:])
	if want != "" && digest != want {
		return "", "", nil, fmt.Errorf("%s: manifest digest %s, want %s", up, digest, want)
	}
	contentType = resp.Header.Get("Content-Type")
	c.confirm("manifests", name, digest)
	if err := c.Store.PutManifest(digest, contentType, body); err != nil {
		c.logger().Warn("registrycache: manifest served, not kept", "digest", digest, "err", err)
	}
	return digest, contentType, body, nil
}

// serveBlob serves a blob from the store or streams it from upstream while
// storing it.
func (c *Cache) serveBlob(w http.ResponseWriter, r *http.Request, name, digest string) {
	if c.serveStoredBlob(w, r, name, digest) {
		return
	}
	// A ranged GET (a resumed download) is passed through with its range:
	// the partial body is relayed as the upstream answers it, never stored.
	ranged := r.Header.Get("Range")
	var progress *atomic.Int64
	if ranged == "" && r.Method == http.MethodGet {
		// One download per blob at a time: a concurrent miss waits for it
		// and is served from the store, or fetches on its own when the
		// first could not keep it or stalls.
		key := "blobs|" + digest
		f, ok := c.follow(r, key)
		if !ok {
			return
		}
		if f != nil {
			defer c.land(key, f)
			progress = &f.progress
		} else if c.serveStoredBlob(w, r, name, digest) {
			return
		}
	}
	resp, err := c.fetchBlob(r, name, digest, ranged)
	if resp != nil {
		// relayBlob and relayRange close it too; a second Close is a no-op.
		defer func() { _ = resp.Body.Close() }()
	}
	switch {
	case errors.Is(err, errNotFound):
		c.Metrics.request("not_found")
		registryError(w, http.StatusNotFound, "BLOB_UNKNOWN", "not a public Docker Hub blob")
	case err != nil:
		c.Metrics.request("error")
		c.logger().Warn("registrycache: blob fetch failed", "name", name, "digest", digest, "err", err)
		registryError(w, http.StatusBadGateway, "UNAVAILABLE", "Docker Hub did not answer")
	case resp.StatusCode != http.StatusOK:
		c.Metrics.request("passthrough")
		relayRange(w, r, resp, digest)
	default:
		c.relayBlob(w, r, resp, digest, ranged, progress)
	}
}

// fetchBlob asks each upstream for the blob: a 200, or for a ranged GET its
// 206 or 416. errNotFound when every upstream answered and none has it.
func (c *Cache) fetchBlob(r *http.Request, name, digest, ranged string) (*http.Response, error) {
	var errs []error
	notFound := 0
	for _, up := range c.Upstreams {
		resp, err := c.fetch(r.Context(), r.Method, up, name, "/v2/"+name+"/blobs/"+digest, "", ranged)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		code := resp.StatusCode
		if code == http.StatusOK || code == http.StatusPartialContent {
			c.confirm("blobs", name, digest)
		}
		if code == http.StatusOK || ranged != "" && (code == http.StatusPartialContent || code == http.StatusRequestedRangeNotSatisfiable) {
			return resp, nil
		}
		_ = resp.Body.Close()
		if code == http.StatusNotFound || code == http.StatusUnauthorized || code == http.StatusForbidden {
			notFound++
		} else {
			errs = append(errs, fmt.Errorf("%s: blob: %s", up, resp.Status))
		}
	}
	if notFound > 0 && len(errs) == 0 {
		return nil, errNotFound
	}
	return nil, errors.Join(errs...)
}

// serveStoredBlob answers from the store when it holds the blob and the
// name is confirmed to hold it, and reports whether it answered.
func (c *Cache) serveStoredBlob(w http.ResponseWriter, r *http.Request, name, digest string) bool {
	f, size, err := c.Store.OpenBlob(digest)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	if !c.servesUnder(r, "blobs", name, digest, "") {
		c.Metrics.request("not_found")
		registryError(w, http.StatusNotFound, "BLOB_UNKNOWN", "not a public Docker Hub blob")
		return true
	}
	c.Metrics.request("hit")
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Docker-Content-Digest", digest)
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	http.ServeContent(w, r, "", time.Time{}, f)
	return true
}

// relayBlob copies a full upstream blob to the guest and, for a GET
// without a range, into the store. An upstream that ignored a range
// answers the whole blob with 200, which is what the guest is told.
func (c *Cache) relayBlob(w http.ResponseWriter, r *http.Request, resp *http.Response, digest, ranged string, progress *atomic.Int64) {
	defer func() { _ = resp.Body.Close() }()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Docker-Content-Digest", digest)
	if resp.ContentLength >= 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(resp.ContentLength, 10))
	}
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		// Upstream answered a HEAD; nothing was fetched or stored.
		c.Metrics.request("head")
		return
	}
	var pending *PendingBlob
	var err error
	if ranged == "" {
		pending, err = c.Store.NewBlob(digest, resp.ContentLength)
	}
	if ranged != "" || err != nil {
		// Not stored (a range, too big, disk low): the guest still gets
		// its bytes.
		c.Metrics.request("passthrough")
		_, _ = io.Copy(w, resp.Body)
		return
	}
	defer pending.Abort()
	// The guest checks the digest itself; the store keeps the blob only
	// when it matches. A guest that goes away ends the copy. The request
	// counts once: a miss, or a digest mismatch when upstream's bytes were
	// wrong.
	dst := io.MultiWriter(w, pending)
	if progress != nil {
		dst = io.MultiWriter(w, pending, progressWriter{progress})
	}
	if _, err := io.Copy(dst, resp.Body); err != nil {
		c.Metrics.request("miss")
		return
	}
	err = pending.Commit()
	switch {
	case errors.Is(err, errDigestMismatch):
		c.Metrics.request("digest_mismatch")
	default:
		c.Metrics.request("miss")
	}
	if err != nil {
		c.logger().Warn("registrycache: blob not kept", "digest", digest, "err", err)
	}
}

// relayRange relays an upstream's answer to a ranged blob GET: 206 with
// its Content-Range, or 416.
func relayRange(w http.ResponseWriter, r *http.Request, resp *http.Response, digest string) {
	defer func() { _ = resp.Body.Close() }()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Docker-Content-Digest", digest)
	for _, h := range []string{"Content-Range", "Content-Length"} {
		if v := resp.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	if r.Method != http.MethodHead {
		_, _ = io.Copy(w, resp.Body)
	}
}

// requestAccept is every media type the client's Accept headers list,
// sorted and without duplicates. Docker sends several Accept lines, in no
// fixed order: the first alone would key tags by chance and ask upstream
// for one type.
func requestAccept(r *http.Request) string {
	var types []string
	for _, line := range r.Header.Values("Accept") {
		for _, t := range strings.Split(line, ",") {
			if t = strings.TrimSpace(t); t != "" {
				types = append(types, t)
			}
		}
	}
	slices.Sort(types)
	return strings.Join(slices.Compact(types), ", ")
}

func manifestAccept(accept string) string {
	if strings.TrimSpace(accept) == "" {
		return manifestTypes
	}
	return accept
}

var errNotFound = errors.New("registrycache: not found upstream")

// registryError writes the distribution API's error body.
func registryError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"errors": []map[string]string{{"code": code, "message": message}}})
}

// progressWriter counts the bytes a leader's fetch has stored.
type progressWriter struct{ n *atomic.Int64 }

func (p progressWriter) Write(b []byte) (int, error) {
	p.n.Add(int64(len(b)))
	return len(b), nil
}
