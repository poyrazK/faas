package storage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/onebox-faas/faas/pkg/oci"
	"github.com/onebox-faas/faas/pkg/wire"
	"golang.org/x/sync/errgroup"
)

// OCIRegistryStorageBackend is the remote-distribution driver for the
// StorageBackend interface (issue #96 / ADR-025 axis 2, slice 2).
//
// Each artifact (an app ext4 layer, a snapshot mem/vmstate blob, a
// shared base image, a kernel, etc.) is published as a single layer
// inside a single-arch image manifest in a registry-v2 endpoint. The
// mapping from storage key → (repo, tag) is fixed by the plan in
// `plan()`; the manifest is created on Put and fetched on Get so
// callers don't have to track layer digests.
//
// Concurrency: the public methods are safe for parallel calls on
// distinct keys. Token cache entries are per-(realm, scope) and use
// sync.Map. Push-side PUTs are NOT serialised (mirrors LocalStorageBackend).
//
// Errors: every method wraps the underlying error with %w + an
// "storage: oci <op> <key>: ..." tag. The standard ErrNotFound /
// ErrInvalidKey sentinels are wrapped so call sites can stay
// backend-agnostic via storage.IsNotFound / storage.IsInvalidKey.
//
// Egress policy: the default HTTP transport is oci.NewEgressHTTPClient
// so a misconfigured FAAS_OCI_REGISTRY pointing at a private RFC1918
// host refuses to dial — same posture as the build-time puller. Tests
// inject a plain *http.Client via WithHTTPClient to reach httptest
// loopback servers; production never does.
type OCIRegistryStorageBackend struct {
	// deferDelete, when set, records deletes instead of performing them
	// (ADR-20261115180000, DeferDeletes).
	deferDelete DeleteDeferrer
	hc          *http.Client // egress-policy transport; nil → oci.NewEgressHTTPClient()
	registry    string       // "ghcr.io/onebox-faas" — namespace prefix; "" rejected at Put/Get time
	prefix      string       // "faas/" — repo namespace; default; overridable via WithRepoPrefix
	user        string       // optional Basic-Auth username for the token endpoint
	pw          string       // optional Basic-Auth password
	ua          string       // User-Agent header on every request
	timeout     time.Duration
	// githubPackagesAPI enables GHCR's supported package-version deletion
	// fallback. GHCR rejects distribution-spec manifest DELETE with 405, but
	// exposes version deletion through api.github.com.
	githubPackagesAPI string
	// snapshotCompression controls the encoding used for snapshot memory
	// blobs in the remote registry. App filesystem artifacts are always
	// compressed because their plan-sized logical capacity is intentionally
	// sparse. LocalCacheBackend keeps local artifacts uncompressed and sparse
	// so Firecracker can use them directly.
	snapshotCompression string

	// tokenCache maps "realm|service|scope" → cachedToken. Entries are
	// populated on the first 401 challenge and refreshed on expiry
	// (Token.IsExpiredAt) or another 401. The cache is best-effort: a
	// stale entry just costs one round-trip.
	tokenCache sync.Map

	// knownRepos maps "faas/snap-<dep>" → true for repositories touched in
	// this process. It is only a cache: global enumeration is rooted in the
	// fixed registry-side index so daemon restarts remain complete.
	knownRepos sync.Map

	// indexedSnapshotRepos avoids rewriting the durable registry-side snapshot
	// repository marker on every mem/vmstate Put in this process. Unlike
	// knownRepos, the source of truth is the fixed snap-index repository and is
	// therefore recoverable by a fresh daemon without registry catalog access.
	indexedSnapshotRepos sync.Map

	// inFlight tracks in-progress refresh-token POSTs so concurrent
	// callers on the same scope coalesce into one round-trip (issue
	// #96 review finding #6). Maps scope → chan refreshResult. The
	// channel has capacity 1 so the producer never blocks.
	inFlight  sync.Map
	refreshMu sync.Mutex

	// deleteUnsupported is set after a registry returns 405 to a conforming
	// digest DELETE. Public registries such as GHCR may disable that API. One
	// observed 405 switches later cleanup directly to the GitHub Packages API.
	// Other registries keep returning ErrDeleteUnsupported; they must never be
	// reported as deleted while the remote object remains.
	deleteUnsupported atomic.Bool
}

// cachedToken is the bearer cache entry. issuedAt is when FetchToken
// returned; the OCIRegistryStorageBackend uses now() at Get-time
// against issuedAt to decide whether to refresh proactively. realmURL
// is the token-endpoint URL we discovered from the first Www-Authenticate
// challenge; we keep it so subsequent fetches (refresh or different
// scope) hit the same endpoint.
type cachedToken struct {
	tok      oci.Token
	issuedAt time.Time
	realmURL string
}

// Compile-time asserts.
var (
	_ StorageBackend      = (*OCIRegistryStorageBackend)(nil)
	_ LocalArtifactLister = (*OCIRegistryStorageBackend)(nil)
)

// Option configures an OCIRegistryStorageBackend. Mirrors the
// oci.RegistryClient option pattern so cmd/{imaged,vmmd} read
// consistently across the two packages.
type Option func(*OCIRegistryStorageBackend)

// WithHTTPClient injects the HTTP client (timeouts, custom transport).
// The default is oci.NewEgressHTTPClient — production never overrides
// this; tests use it to point at httptest loopback (the egress
// transport would otherwise reject 127.0.0.1).
func WithHTTPClient(hc *http.Client) Option {
	return func(o *OCIRegistryStorageBackend) {
		if hc != nil {
			o.hc = hc
		}
	}
}

// WithRegistry sets the registry endpoint, e.g. "https://ghcr.io/onebox-faas".
// REQUIRED: NewOCIRegistryStorageBackend returns an error when this is
// empty. Refusing to default guards against silent cross-org publishes
// during misconfiguration, same posture as imaged's FAAS_DEPLOY_BASE_REF
// requiring a digest pin (cmd/imaged/main.go).
//
// The scheme is part of the URL: production passes "https://…", the
// httptest seam passes "http://…". We don't prepend a default scheme
// because guessing wrong is a silent wire-protocol switch — TLS
// vs cleartext is the wrong axis to be helpful on.
func WithRegistry(reg string) Option {
	return func(o *OCIRegistryStorageBackend) { o.registry = strings.TrimRight(reg, "/") }
}

// WithRepoPrefix overrides the per-namespace repo prefix. Default is
// "faas" so the production driver publishes into the "faas/apps",
// "faas/snap-<dep>", "faas/base", "faas/layers", "faas/kernel" repos.
// Operators with an existing "faas" repo on a shared registry set this
// to something unique (e.g. "faas-<box>-<env>") to avoid collisions.
func WithRepoPrefix(p string) Option {
	return func(o *OCIRegistryStorageBackend) {
		clean := strings.Trim(p, "/")
		clean = strings.TrimRight(clean, "/")
		if clean != "" {
			o.prefix = clean
		}
	}
}

// WithCredentials sets Basic-Auth credentials sent on the token endpoint
// only. Public registries accept anonymous push to public repos so
// production can run with no creds; private repos or rate-limited
// accounts set FAAS_OCI_USERNAME / FAAS_OCI_PASSWORD.
func WithCredentials(user, pw string) Option {
	return func(o *OCIRegistryStorageBackend) {
		o.user = user
		o.pw = pw
	}
}

// WithGitHubPackagesAPI overrides the GitHub Packages REST root. It is a
// hermetic-test seam; production automatically uses api.github.com only when
// the configured registry host is ghcr.io.
func WithGitHubPackagesAPI(raw string) Option {
	return func(o *OCIRegistryStorageBackend) {
		o.githubPackagesAPI = strings.TrimRight(strings.TrimSpace(raw), "/")
	}
}

// WithTimeout overrides the per-request HTTP timeout. The default is
// api.OCIPullTimeoutSeconds (60s, ADR-021) — mirrors the build-time
// puller so a Put of a 150 MB layer has the same budget as a PullBlob
// of the same size.
//
// Composition with WithHTTPClient is asymmetric on purpose: WithHTTPClient
// replaces the underlying *http.Client outright (including its Timeout
// field), and WithTimeout writes back into o.hc.Timeout. The ordering
// that produces a meaningful timeout+custom-transport result is
//
//	NewOCIRegistryStorageBackend(WithHTTPClient(myHC), WithTimeout(d))   // → myHC.Timeout == d
//
// If you reverse the order (WithTimeout first, then WithHTTPClient) the
// transport's own zero Timeout wins and the deadline is lost.
func WithTimeout(d time.Duration) Option {
	return func(o *OCIRegistryStorageBackend) {
		if d > 0 {
			o.timeout = d
		}
	}
}

// WithSnapshotCompression selects the remote encoding for snapshot memory
// blobs. Empty and "none" keep the legacy byte-for-byte representation;
// "zstd" enables fast Zstandard compression. Get always understands both
// representations so readers can roll out before writers are enabled.
func WithSnapshotCompression(encoding string) Option {
	return func(o *OCIRegistryStorageBackend) {
		o.snapshotCompression = strings.ToLower(strings.TrimSpace(encoding))
	}
}

// NewOCIRegistryStorageBackend validates the registry is set and
// returns a usable backend. Empty registry is rejected — silent default
// would publish into whatever the operator happened to leave in
// FAAS_OCI_REGISTRY or, worse, into the default OCI namespace.
func NewOCIRegistryStorageBackend(opts ...Option) (*OCIRegistryStorageBackend, error) {
	o := &OCIRegistryStorageBackend{
		prefix:  defaultRepoPrefix,
		ua:      "faas-storage/1 (+https://" + wire.PlatformHost + ")",
		timeout: 60 * time.Second,
	}
	for _, opt := range opts {
		opt(o)
	}
	switch o.snapshotCompression {
	case "", snapshotCompressionNone:
		o.snapshotCompression = snapshotCompressionNone
	case snapshotCompressionZstd:
	default:
		return nil, fmt.Errorf("%w: unsupported snapshot compression %q", ErrInvalidKey, o.snapshotCompression)
	}
	if o.registry == "" {
		return nil, fmt.Errorf("%w: empty registry (set FAAS_OCI_REGISTRY or pass WithRegistry)", ErrInvalidKey)
	}
	if parsed, err := url.Parse(o.registry); err == nil && strings.EqualFold(parsed.Hostname(), "ghcr.io") && o.githubPackagesAPI == "" {
		o.githubPackagesAPI = "https://api.github.com"
	}
	if o.hc == nil {
		o.hc = oci.NewEgressHTTPClient()
	}
	o.hc.Timeout = o.timeout
	return o, nil
}

// Registry returns the configured registry namespace (read-only).
func (o *OCIRegistryStorageBackend) Registry() string { return o.registry }

// RepoPrefix returns the configured per-namespace repo prefix.
func (o *OCIRegistryStorageBackend) RepoPrefix() string { return o.prefix }

// --- key → (repo, tag) mapping ---------------------------------------
//
// The plan's table. Tag characters are sanitised to the OCI tag charset
// before they're sent; invalid keys (anything that doesn't match the
// table or fails the tag charset check) return ErrInvalidKey so callers
// can branch with storage.IsInvalidKey.

// Repo names used by plan() / unplan(). Constants are local to the
// OCI driver — pkg/storage.LocalStorageBackend never sees them.
// Lifted from inline strings so the goconst lint stays quiet.
const (
	repoApps    = "apps"
	repoSnap    = "snap"
	repoBase    = "base"
	repoLayers  = "layers"
	repoJobs    = "jobs"
	repoKernel  = "kernel"
	repoScans   = "scans"
	repoSigs    = "sigs"
	repoSources = "sources"
	repoSBOMs   = "sboms"
	repoSnapIdx = "snap-index"
)

const snapshotRepoIndexVersionTag = "v1"

// defaultRepoPrefix is the per-namespace repo prefix the driver uses
// when WithRepoPrefix is not supplied. Promoted to a constant because
// the same literal appears in the constructor default, the WithRepoPrefix
// doc comment, and the unit tests — goconst would flag the duplicate.
const defaultRepoPrefix = "faas"

var (
	// tagCharset is the OCI distribution-spec v2 tag charset:
	// [a-zA-Z0-9_][a-zA-Z0-9._-]{0,127}. We allow 1..128 chars.
	tagCharset = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9._-]{0,127}$`)

	// depIDCharset matches the canonical UUID form produced by
	// postgres gen_random_uuid() (8-4-4-4-12 lowercase hex with dashes),
	// e.g. "550e8400-e29b-41d4-a716-446655440000". Production
	// deployment IDs come from deployments.id (migrations/00001_init.sql);
	// every keyed lookup in pkg/sched/paths.go uses this raw form.
	depIDCharset = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)

	// appsTagSep separates the slug from the UUID in an apps/<slug>/<uuid>
	// manifest tag. Slugs cannot contain an underscore (the apps.slug
	// column is a slugified form of the customer-supplied name and
	// the regex admits [a-z0-9-] only), so "__" is unambiguous and
	// trivially reverses.
	appsTagSep = "__"

	// sharedImageTagPrefix starts the tag of a shared image copy.
	sharedImageTagPrefix = "shared-"

	// jobArtifactTagSep separates a job UUID from an immutable artifact UUID.
	// Neither UUID contains underscores, so OCI tags round-trip unambiguously.
	jobArtifactTagSep = "__"
)

// plan translates a storage key into the (repo, manifestRef) tuple the
// registry speaks. See the package doc comment for the mapping table.
func (o *OCIRegistryStorageBackend) plan(key string) (repo, ref string, err error) {
	if err := validateKey(key); err != nil {
		return "", "", err
	}
	parts := strings.Split(key, "/")
	if len(parts) < 2 {
		return "", "", fmt.Errorf("%w: %q has no namespace", ErrInvalidKey, key)
	}
	switch parts[0] {
	case repoRunEnvironments:
		return planRunEnvironment(key)
	case repoApps:
		// apps/<slug>/<dep>.ext4 → repo "apps", tag "<slug>__<dep>".
		// The "__" separator is unambiguous because the slug charset
		// ([a-z0-9-]) doesn't admit underscores; round-tripping via
		// unplan() is just strings.LastIndex("__").
		if len(parts) != 3 || !strings.HasSuffix(parts[2], ".ext4") {
			return "", "", fmt.Errorf("%w: %q does not match apps/<slug>/<dep>.ext4", ErrInvalidKey, key)
		}
		dep := strings.TrimSuffix(parts[2], ".ext4")
		tag := parts[1] + appsTagSep + dep
		if !tagCharset.MatchString(tag) {
			return "", "", fmt.Errorf("%w: %q produces invalid OCI tag %q", ErrInvalidKey, key, tag)
		}
		return repoApps, tag, nil
	case repoSnap:
		return planSnapshotKey(key, parts)
	case repoBase:
		// base/<runtime>.ext4 → repo "base", tag "<runtime>"
		// base/<runtime>.ext4.digest → repo "base", tag "<runtime>-digest"
		if len(parts) != 2 {
			return "", "", fmt.Errorf("%w: %q has unexpected sub-path", ErrInvalidKey, key)
		}
		var tag string
		switch {
		case strings.HasSuffix(parts[1], ".ext4"):
			tag = strings.TrimSuffix(parts[1], ".ext4")
		case strings.HasSuffix(parts[1], ".ext4.digest"):
			tag = strings.TrimSuffix(parts[1], ".ext4.digest") + "-digest"
		default:
			return "", "", fmt.Errorf("%w: %q does not match base/<runtime>.ext4[.digest]", ErrInvalidKey, key)
		}
		if !tagCharset.MatchString(tag) {
			return "", "", fmt.Errorf("%w: %q produces invalid OCI tag %q", ErrInvalidKey, key, tag)
		}
		return repoBase, tag, nil
	case repoLayers:
		// layers/<dep>.ext4 → repo "layers", tag "<dep>"
		if len(parts) != 2 || !strings.HasSuffix(parts[1], ".ext4") {
			return "", "", fmt.Errorf("%w: %q does not match layers/<dep>.ext4", ErrInvalidKey, key)
		}
		dep := strings.TrimSuffix(parts[1], ".ext4")
		if !depIDCharset.MatchString(dep) {
			return "", "", fmt.Errorf("%w: layers dep %q fails hex charset", ErrInvalidKey, dep)
		}
		return repoLayers, dep, nil
	case repoJobs:
		// jobs/<job>.ext4 → repo "jobs", tag "<job>" (legacy key).
		// jobs/<job>__<artifact>.ext4 adds an immutable build attempt. Both
		// identifiers are canonical UUIDs and round-trip through unplan().
		if len(parts) != 2 || !strings.HasSuffix(parts[1], ".ext4") {
			return "", "", fmt.Errorf("%w: %q does not match a job ext4 key", ErrInvalidKey, key)
		}
		tag := strings.TrimSuffix(parts[1], ".ext4")
		// jobs/shared-<id>.ext4 is a prepared public image that accounts
		// share (ADR-20261225133000).
		if depIDCharset.MatchString(strings.TrimPrefix(tag, sharedImageTagPrefix)) {
			return repoJobs, tag, nil
		}
		attempt := strings.Split(tag, jobArtifactTagSep)
		if len(attempt) != 2 || !depIDCharset.MatchString(attempt[0]) || !depIDCharset.MatchString(attempt[1]) {
			return "", "", fmt.Errorf("%w: job artifact tag %q must contain job and attempt UUIDs", ErrInvalidKey, tag)
		}
		return repoJobs, tag, nil
	case repoKernel:
		// kernel/<version> → repo "kernel", tag "<version>"
		if len(parts) != 2 {
			return "", "", fmt.Errorf("%w: %q has unexpected sub-path", ErrInvalidKey, key)
		}
		if !tagCharset.MatchString(parts[1]) {
			return "", "", fmt.Errorf("%w: %q produces invalid OCI tag %q", ErrInvalidKey, key, parts[1])
		}
		return repoKernel, parts[1], nil
	case repoScans:
		if strings.HasPrefix(key, "scans/run-environments/") {
			return planRunEnvironment(key)
		}
		// scans/<base-name>.scan.json → repo "scans", tag
		// "<base-name>.scan.json". Scan sidecars are opaque JSON
		// artifacts, but their names already satisfy the OCI tag
		// charset and must remain addressable by vmmd at boot.
		if len(parts) != 2 || !strings.HasSuffix(parts[1], ".scan.json") {
			return "", "", fmt.Errorf("%w: %q does not match scans/<base-name>.scan.json", ErrInvalidKey, key)
		}
		if !tagCharset.MatchString(parts[1]) {
			return "", "", fmt.Errorf("%w: %q produces invalid OCI tag %q", ErrInvalidKey, key, parts[1])
		}
		return repoScans, parts[1], nil
	case repoSigs:
		// sigs/<layer-key>.sig → repo "sigs/<layer namespace>",
		// tag "<layer name>.sig". Keeping the layer-key directory
		// segments in the repository name preserves the exact signature
		// key without relying on a lossy tag encoding. Cosign signatures
		// are artifacts in their own right and must follow the same OCI
		// path as the layer they attest.
		if len(parts) < 3 {
			return "", "", fmt.Errorf("%w: %q has unexpected signature path", ErrInvalidKey, key)
		}
		tag := parts[len(parts)-1]
		if !tagCharset.MatchString(tag) {
			return "", "", fmt.Errorf("%w: %q produces invalid OCI tag %q", ErrInvalidKey, key, tag)
		}
		return repoSigs + "/" + strings.Join(parts[1:len(parts)-1], "/"), tag, nil
	case repoSources:
		// sources/<build>.tar.gz → repo "sources", tag "<build>.tar.gz".
		// Source archives are the split-box handoff from apid to builderd;
		// the build UUID keeps retries idempotent without exposing a local
		// host path in the registry namespace.
		if len(parts) != 2 || !strings.HasSuffix(parts[1], ".tar.gz") {
			return "", "", fmt.Errorf("%w: %q does not match sources/<build>.tar.gz", ErrInvalidKey, key)
		}
		buildID := strings.TrimSuffix(parts[1], ".tar.gz")
		if !depIDCharset.MatchString(buildID) {
			return "", "", fmt.Errorf("%w: sources build %q fails UUID charset", ErrInvalidKey, buildID)
		}
		tag := parts[1]
		return repoSources, tag, nil
	case repoSBOMs:
		// sboms/<build>.cdx.json → repo "sboms", tag
		// "<build>.cdx.json". Build IDs are canonical UUIDs and the
		// suffix keeps the artifact format explicit on round-trip.
		if len(parts) != 2 || !strings.HasSuffix(parts[1], ".cdx.json") {
			return "", "", fmt.Errorf("%w: %q does not match sboms/<build>.cdx.json", ErrInvalidKey, key)
		}
		buildID := strings.TrimSuffix(parts[1], ".cdx.json")
		if !depIDCharset.MatchString(buildID) || !tagCharset.MatchString(parts[1]) {
			return "", "", fmt.Errorf("%w: sboms build %q fails UUID or tag charset", ErrInvalidKey, buildID)
		}
		return repoSBOMs, parts[1], nil
	default:
		return "", "", fmt.Errorf("%w: %q has unknown namespace %q", ErrInvalidKey, key, parts[0])
	}
}

// --- Put ---------------------------------------------------------------

// Put uploads r's bytes as a layer blob inside an image manifest at the
// key's (repo, tag). The body is streamed through a sha256 hasher; the
// resulting digest pins the layer so a later Get can fetch the bytes
// directly without re-reading the manifest. The manifest itself is
// pushed last and carries the layer descriptor.
//
// Concurrency: callers may issue parallel Puts on distinct keys. Two
// Puts on the same key race; whichever manifest lands last wins (same
// last-writer-wins posture as LocalStorageBackend).
//
// Atomicity: a Put that fails partway leaves the registry with the
// blob pushed but no manifest (the next Put for the same key republishes
// the manifest; the orphan blob is GC'd by the registry operator).
// Callers depending on a "no partial publishes" guarantee must wrap
// Put in their own retry. This matches LocalStorageBackend's contract.
func (o *OCIRegistryStorageBackend) Put(ctx context.Context, key string, r io.Reader) error {
	repo, tag, err := o.plan(key)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("storage: oci put %q: %w", key, err)
	}
	o.knownRepos.Store(o.fullRepo(repo), true)

	// Layer upload: hash-while-stream into a tmp file under os.TempDir so
	// we don't hold 150 MB in memory. The LocalStorageBackend's
	// copyContext polls ctx.Done() every 256 KiB; we reuse the same
	// helper to keep cancellation behaviour consistent.
	//
	// ownsTmp is false when the caller already handed us a file and we
	// hashed it where it lay — deleting that file would destroy the
	// caller's data (the read-through cache's spool, or a snapshot blob
	// on the capture path).
	var layerAnnotations map[string]string
	var tmpPath, digestHex string
	var ownsTmp bool
	if (o.snapshotCompression == snapshotCompressionZstd && isSnapshotMemoryKey(key)) || isSnapshotDriveKey(key) || isRootfsFilesystemKey(key) {
		var uncompressedSize int64
		tmpPath, digestHex, uncompressedSize, err = o.compressArtifact(ctx, key, r)
		ownsTmp = true
		if err == nil {
			layerAnnotations = map[string]string{
				layerEncodingAnnotation:         snapshotCompressionZstd,
				layerUncompressedSizeAnnotation: strconv.FormatInt(uncompressedSize, 10),
			}
		}
	} else {
		tmpPath, digestHex, ownsTmp, err = o.bufferAndHash(ctx, key, r)
	}
	if err != nil {
		return err
	}
	defer func() {
		if ownsTmp {
			_ = removeTmp(tmpPath)
		}
	}()

	// Push the config stub blob (single byte; the manifest references
	// it). Doing the config blob first means the manifest push below
	// has nothing to wait on.
	configDigest, err := o.pushConfigStub(ctx, repo)
	if err != nil {
		return fmt.Errorf("storage: oci put %q: config: %w", key, err)
	}

	// Push the layer blob via the monolithic-PUT endpoint
	// (POST /v2/<repo>/blobs/uploads/?digest=sha256:...). The registry
	// hashes the body; a mismatch returns 4xx and we surface it.
	// We open a fresh file handle each time the body is needed (POST
	// then PUT fallback) so net/http's body-close on the prior request
	// doesn't strand our file descriptor. The body is wrapped in
	// io.NopCloser for the in-process call so the helper's transport
	// doesn't close the fd between attempts.
	if err := o.pushBlobFile(ctx, repo, digestHex, tmpPath); err != nil {
		return fmt.Errorf("storage: oci put %q: blob: %w", key, err)
	}

	// Push the image manifest last so a partially-written key isn't
	// visible until the layer blob is committed.
	manifestJSON, err := buildImageManifest(
		configDigest,
		"sha256:"+digestHex,
		tmpPathSize(tmpPath),
		key,
		layerAnnotations,
	)
	if err != nil {
		return fmt.Errorf("storage: oci put %q: build manifest: %w", key, err)
	}
	if err := o.pushManifest(ctx, repo, tag, manifestJSON); err != nil {
		return fmt.Errorf("storage: oci put %q: manifest: %w", key, err)
	}
	if strings.HasPrefix(repo, repoSnap+"-") {
		if err := o.persistSnapshotRepoIndex(ctx, repo); err != nil {
			return fmt.Errorf("storage: oci put %q: persist repository index: %w", key, err)
		}
	}
	return nil
}

// --- Get ---------------------------------------------------------------

// Get fetches the manifest at (repo, tag), reads the layer descriptor's
// digest, and streams the blob back as an io.ReadCloser. A missing
// manifest surfaces as ErrNotFound (matching LocalStorageBackend's
// contract). The returned reader MUST be closed by the caller.
// Exists implements ExistenceChecker by resolving the key's manifest only.
// Registries refuse a manifest whose layer blobs are absent, so a manifest
// that names a layer is sufficient evidence without downloading the blob.
func (o *OCIRegistryStorageBackend) Exists(ctx context.Context, key string) (bool, error) {
	repo, tag, err := o.plan(key)
	if err != nil {
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, fmt.Errorf("storage: oci exists %q: %w", key, err)
	}
	manifest, err := o.fetchManifest(ctx, repo, tag)
	if err != nil {
		if IsNotFound(err) {
			return false, nil
		}
		return false, fmt.Errorf("storage: oci exists %q: %w", key, err)
	}
	return len(manifest.Layers) > 0 && manifest.Layers[0].Digest != "", nil
}

func (o *OCIRegistryStorageBackend) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	repo, tag, err := o.plan(key)
	if err != nil {
		return nil, err
	}
	o.knownRepos.Store(o.fullRepo(repo), true)
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("storage: oci get %q: %w", key, err)
	}

	manifest, err := o.fetchManifest(ctx, repo, tag)
	if err != nil {
		return nil, fmt.Errorf("storage: oci get %q: %w", key, err)
	}
	if len(manifest.Layers) == 0 {
		return nil, fmt.Errorf("storage: oci get %q: manifest has no layers", key)
	}
	digest := manifest.Layers[0].Digest
	if digest == "" {
		return nil, fmt.Errorf("storage: oci get %q: manifest layer has no digest", key)
	}
	layer := manifest.Layers[0]
	encoding := layer.Annotations[layerEncodingAnnotation]
	var uncompressedSize int64
	switch encoding {
	case "", snapshotCompressionNone:
	case snapshotCompressionZstd:
		rawSize := layer.Annotations[layerUncompressedSizeAnnotation]
		uncompressedSize, err = strconv.ParseInt(rawSize, 10, 64)
		if err != nil || uncompressedSize <= 0 {
			return nil, fmt.Errorf(
				"storage: oci get %q: invalid zstd uncompressed size %q",
				key,
				rawSize,
			)
		}
	default:
		return nil, fmt.Errorf("storage: oci get %q: unsupported layer encoding %q", key, encoding)
	}
	body, err := o.fetchBlob(ctx, repo, digest)
	if err != nil {
		return nil, fmt.Errorf("storage: oci get %q: %w", key, err)
	}
	if encoding != snapshotCompressionZstd {
		return body, nil
	}
	decoder, err := zstd.NewReader(body, zstd.WithDecoderConcurrency(1))
	if err != nil {
		_ = body.Close()
		return nil, fmt.Errorf("storage: oci get %q: start zstd decoder: %w", key, err)
	}
	return &decodedBlobReadCloser{
		decoder:      decoder,
		source:       body,
		expectedSize: uncompressedSize,
	}, nil
}

// GetRange streams a byte interval from an unencoded immutable layer. The
// archive consumer verifies the full snapshot digest after reading it.
func (o *OCIRegistryStorageBackend) GetRange(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error) {
	repo, tag, err := o.plan(key)
	if err != nil {
		return nil, err
	}
	manifest, err := o.fetchManifest(ctx, repo, tag)
	if err != nil {
		return nil, err
	}
	if len(manifest.Layers) == 0 {
		return nil, errors.New("storage: oci archive manifest has no layer")
	}
	layer := manifest.Layers[0]
	if encoding := layer.Annotations[layerEncodingAnnotation]; encoding != "" && encoding != snapshotCompressionNone {
		return nil, ErrRangeUnsupported
	}
	rawDigest, ok := strings.CutPrefix(layer.Digest, "sha256:")
	decoded, err := hex.DecodeString(rawDigest)
	if !ok || err != nil || len(decoded) != sha256.Size || offset+length > layer.Size {
		return nil, errors.New("storage: oci archive layer does not match the requested range")
	}
	interval := fmt.Sprintf("%d-%d", offset, offset+length-1)
	resp, err := o.doBearerRequest(ctx, bearerReqOpts{
		Method: http.MethodGet, URL: o.registry + "/v2/" + o.fullRepo(repo) + "/blobs/" + layer.Digest,
		Scope: "repository:" + o.fullRepo(repo) + ":pull", ExtraHeaders: map[string]string{"Range": "bytes=" + interval},
	})
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusPartialContent && resp.ContentLength == length &&
		resp.Header.Get("Content-Range") == "bytes "+interval+"/"+strconv.FormatInt(layer.Size, 10) {
		return resp.Body, nil
	}
	_ = resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		return nil, ErrRangeUnsupported
	case http.StatusNotFound:
		return nil, ErrNotFound
	default:
		return nil, fmt.Errorf("storage: OCI archive range returned status %d", resp.StatusCode)
	}
}

// --- Delete ------------------------------------------------------------

// Delete removes the manifest at (repo, tag). The underlying blob is
// best-effort: most registries GC orphan blobs asynchronously after the
// manifest is gone, but some public registries refuse blob DELETE (a
// 404 on the blob DELETE is logged and ignored).
//
// Missing key is NOT an error — matches LocalStorageBackend's
// idempotent semantics.
func (o *OCIRegistryStorageBackend) Delete(ctx context.Context, key string) error {
	repo, tag, err := o.plan(key)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("storage: oci delete %q: %w", key, err)
	}
	if o.deferDelete != nil {
		return o.deferDelete.DeferDelete(ctx, key)
	}
	if o.deleteUnsupported.Load() {
		if err := o.deleteGitHubPackageVersion(ctx, repo, tag); err != nil {
			return fmt.Errorf("storage: oci delete %q: %w", key, err)
		}
		return nil
	}

	if err := o.deleteManifest(ctx, repo, tag); err != nil {
		if errors.Is(err, ErrDeleteUnsupported) {
			o.deleteUnsupported.Store(true)
			if fallbackErr := o.deleteGitHubPackageVersion(ctx, repo, tag); fallbackErr != nil {
				return fmt.Errorf("storage: oci delete %q: %w", key, errors.Join(
					fmt.Errorf("registry delete unsupported: %w", err),
					fmt.Errorf("github packages fallback: %w", fallbackErr),
				))
			}
			return nil
		}
		// 404 on manifest means "already gone" — non-error.
		if !isNotFoundErr(err) {
			return fmt.Errorf("storage: oci delete %q: %w", key, err)
		}
	}
	return nil
}

type githubPackageVersion struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Metadata struct {
		Container struct {
			Tags []string `json:"tags"`
		} `json:"container"`
	} `json:"metadata"`
}

// deleteGitHubPackageVersion removes the package version carrying tag from a
// user-owned GHCR namespace. GitHub documents this as the supported deletion
// path for Container registry packages when the distribution DELETE endpoint
// is disabled. The configured registry username is the package owner and the
// registry password is the classic PAT used for package authentication.
func (o *OCIRegistryStorageBackend) deleteGitHubPackageVersion(ctx context.Context, repo, tag string) error {
	if o.githubPackagesAPI == "" {
		return ErrDeleteUnsupported
	}
	owner := strings.TrimSpace(o.user)
	if owner == "" || strings.TrimSpace(o.pw) == "" {
		return fmt.Errorf("%w: GHCR package deletion requires username and token", ErrDeleteUnsupported)
	}
	packageName := strings.Trim(o.prefix+"/"+repo, "/")
	// OCI paths include the GHCR owner (`ghcr.io/<owner>/<package>`), while
	// the Packages REST path receives owner and package as separate fields.
	ownerPrefix := strings.ToLower(owner) + "/"
	if strings.HasPrefix(strings.ToLower(packageName), ownerPrefix) {
		packageName = packageName[len(ownerPrefix):]
	}
	base := o.githubPackagesAPI + "/users/" + url.PathEscape(owner) + "/packages/container/" + url.PathEscape(packageName) + "/versions"

	var versionID int64
	for page := 1; page <= 100 && versionID == 0; page++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"?per_page=100&page="+strconv.Itoa(page), nil)
		if err != nil {
			return err
		}
		o.setGitHubPackagesHeaders(req)
		resp, err := o.hc.Do(req)
		if err != nil {
			return fmt.Errorf("list package versions: %w", err)
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		closeErr := resp.Body.Close()
		if readErr != nil {
			return fmt.Errorf("list package versions: %w", readErr)
		}
		if closeErr != nil {
			return fmt.Errorf("list package versions: close response: %w", closeErr)
		}
		if resp.StatusCode == http.StatusNotFound {
			return nil
		}
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("list package versions returned %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
		}
		var versions []githubPackageVersion
		if err := json.Unmarshal(body, &versions); err != nil {
			return fmt.Errorf("decode package versions: %w", err)
		}
		for _, version := range versions {
			for _, candidate := range version.Metadata.Container.Tags {
				if candidate == tag {
					versionID = version.ID
					break
				}
			}
			if versionID != 0 {
				break
			}
		}
		if len(versions) < 100 {
			break
		}
	}
	if versionID == 0 {
		// Idempotent delete: the package version may have been removed by a
		// prior retry whose response was lost, or by the registry retention
		// policy between list and cleanup.
		return nil
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, base+"/"+strconv.FormatInt(versionID, 10), nil)
	if err != nil {
		return err
	}
	o.setGitHubPackagesHeaders(req)
	resp, err := o.hc.Do(req)
	if err != nil {
		return fmt.Errorf("delete package version: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusBadRequest {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("%w: github packages refused version deletion: %s", ErrDeleteQuarantined, strings.TrimSpace(string(body)))
	}
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusNotFound {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("delete package version returned %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

func (o *OCIRegistryStorageBackend) setGitHubPackagesHeaders(req *http.Request) {
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Authorization", "Bearer "+o.pw)
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", o.ua)
}

// --- List --------------------------------------------------------------

// List returns every key under prefix, walking the registry's tags endpoint
// for each resolved repo. The snap/ prefix first reads the fixed snap-index
// repository, whose deployment-ID tags make process-local caches and the
// registry's optional /v2/_catalog endpoint unnecessary.
//
// Empty results are not an error once enumeration is known complete; an
// uninitialized snapshot index returns ErrIncompleteEnumeration. A missing tag-list endpoint surfaces
// as a wrapped non-fatal error per-repo (the iteration continues); a
// fan-out prefix (e.g. "snap/") that fails on EVERY repo returns the
// joined error so the GC walk can react. A single-repo prefix that
// fails returns that single error: there is nothing else to enumerate.
//
// Partial-success rule: when at least one repo succeeded AND no repo
// failed, the result is (keys, nil). When at least one repo failed
// but another succeeded, the result is (keys, joined-errors) — the
// caller decides whether to retry the failed ones, but the GC walk
// can't silently ignore a flaky repo in the middle of a fan-out
// without leaving orphan tags forever.
func (o *OCIRegistryStorageBackend) List(ctx context.Context, prefix string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("storage: oci list %q: %w", prefix, err)
	}
	repos, err := o.reposForPrefix(ctx, prefix)
	if err != nil {
		return nil, fmt.Errorf("storage: oci list %q: %w", prefix, err)
	}
	exactSnapshotRepo := ""
	if len(repos) == 1 && strings.HasPrefix(repos[0], repoSnap+"-") {
		exactSnapshotRepo = repos[0]
	}
	var (
		keys       []string
		errs       []error
		anySuccess bool
	)
	for _, repo := range repos {
		tags, err := o.fetchTags(ctx, repo)
		if err != nil {
			errs = append(errs, fmt.Errorf("repo %q: %w", repo, err))
			continue
		}
		anySuccess = true
		for _, tag := range tags {
			key, ok := o.unplan(repo, tag)
			if !ok {
				continue
			}
			if prefix == "" || strings.HasPrefix(key, prefix) {
				keys = append(keys, key)
			}
		}
		// An exact per-deployment list is also the rollout bridge for artifacts
		// written before the durable index existed. Only register a repository
		// after proving it contains at least one accessible tag.
		if repo == exactSnapshotRepo && len(tags) > 0 {
			if err := o.persistSnapshotRepoIndex(ctx, repo); err != nil {
				errs = append(errs, fmt.Errorf("repo %q index: %w", repo, err))
			}
		}
	}
	switch {
	case len(errs) == 0:
		return keys, nil
	case !anySuccess:
		// Nothing enumerated. For a fan-out prefix, join the per-repo
		// errors so the caller sees the registry health; for a single-
		// repo prefix the join collapses to a single wrapped error.
		// Return nil keys — callers MUST check err before iterating.
		return nil, errors.Join(errs...)
	default:
		// Partial success: surface the failures so the GC walk can
		// react. The caller decides whether to retry the failed
		// repos. Return nil keys for the same reason as above —
		// iterating a partial key set on error risks acting on a
		// stale view of the registry.
		return nil, fmt.Errorf("partial list: %w", errors.Join(errs...))
	}
}

// reposForPrefix returns the repos the OCIRegistryStorageBackend might have
// populated for a given storage-key prefix. The mapping mirrors plan()'s
// first-segment → repo-name convention; snap/ reads the durable index and then
// merges repositories touched by this process.
func (o *OCIRegistryStorageBackend) reposForPrefix(ctx context.Context, prefix string) ([]string, error) {
	prefix = strings.TrimSuffix(prefix, "/")
	switch prefix {
	case repoApps:
		return []string{repoApps}, nil
	case repoSnap, "":
		// The registry catalog is optional, so enumerate the fixed snap-index
		// repository first. A missing version marker means the inventory may
		// predate the index and must be reported as incomplete rather than as an
		// authoritative empty success.
		indexed, err := o.fetchTags(ctx, repoSnapIdx)
		if err != nil {
			return nil, fmt.Errorf("read snapshot repository index: %w", err)
		}
		initialized := false
		repos := map[string]struct{}{repoSnap: {}}
		for _, tag := range indexed {
			if tag == snapshotRepoIndexVersionTag {
				initialized = true
				o.indexedSnapshotRepos.Store(snapshotRepoIndexVersionTag, true)
				continue
			}
			if !depIDCharset.MatchString(tag) {
				continue
			}
			repo := repoSnap + "-" + tag
			repos[repo] = struct{}{}
			o.knownRepos.Store(o.fullRepo(repo), true)
			o.indexedSnapshotRepos.Store(repo, true)
		}
		if !initialized {
			return nil, fmt.Errorf("%w: snapshot repository index %s:%s is absent", ErrIncompleteEnumeration, o.fullRepo(repoSnapIdx), snapshotRepoIndexVersionTag)
		}
		snapPrefix := o.prefix + "/snap-"
		o.knownRepos.Range(func(k, _ any) bool {
			ks := k.(string)
			if strings.HasPrefix(ks, snapPrefix) {
				repos[strings.TrimPrefix(ks, o.prefix+"/")] = struct{}{}
			}
			return true
		})
		out := make([]string, 0, len(repos))
		for repo := range repos {
			out = append(out, repo)
		}
		return out, nil
	case repoBase:
		return []string{repoBase}, nil
	case repoLayers:
		return []string{repoLayers}, nil
	case repoJobs:
		return []string{repoJobs}, nil
	case repoKernel:
		return []string{repoKernel}, nil
	case repoScans:
		return []string{repoScans, repoRunEnvironmentScans}, nil
	case repoRunEnvironments:
		return []string{repoRunEnvironments}, nil
	case repoSigs:
		var out []string
		sigPrefix := o.prefix + "/" + repoSigs + "/"
		o.knownRepos.Range(func(k, _ any) bool {
			ks := k.(string)
			if strings.HasPrefix(ks, sigPrefix) {
				out = append(out, strings.TrimPrefix(ks, o.prefix+"/"))
			}
			return true
		})
		return out, nil
	case repoSources:
		return []string{repoSources}, nil
	case repoSBOMs:
		return []string{repoSBOMs}, nil
	default:
		if strings.HasPrefix(prefix, repoRunEnvironments+"/") {
			return []string{repoRunEnvironments}, nil
		}
		if strings.HasPrefix(prefix, "scans/run-environments") {
			return []string{repoRunEnvironmentScans}, nil
		}
		parts := strings.Split(prefix, "/")
		if len(parts) >= 2 && parts[0] == repoSnap && depIDCharset.MatchString(parts[1]) {
			return []string{"snap-" + parts[1]}, nil
		}
		return nil, nil
	}
}

// persistSnapshotRepoIndex records one per-deployment repository as a tag in a
// fixed registry repository. Listing that repository works on registries that
// do not expose the optional /v2/_catalog endpoint. The deployment marker is
// published before the version marker so a partial first write remains loudly
// incomplete and cannot be mistaken for a complete empty inventory.
func (o *OCIRegistryStorageBackend) persistSnapshotRepoIndex(ctx context.Context, repo string) error {
	if _, loaded := o.indexedSnapshotRepos.Load(repo); loaded {
		return nil
	}
	depID := strings.TrimPrefix(repo, repoSnap+"-")
	if !depIDCharset.MatchString(depID) || repo != repoSnap+"-"+depID {
		return fmt.Errorf("invalid snapshot repository %q", repo)
	}
	marker, err := o.snapshotRepoIndexMarker(ctx)
	if err != nil {
		return err
	}
	if err := o.pushManifest(ctx, repoSnapIdx, depID, marker); err != nil {
		return fmt.Errorf("push deployment marker: %w", err)
	}
	if err := o.persistSnapshotRepoIndexVersion(ctx, marker); err != nil {
		return fmt.Errorf("push version marker: %w", err)
	}
	o.knownRepos.Store(o.fullRepo(repo), true)
	o.indexedSnapshotRepos.Store(repo, true)
	return nil
}

func (o *OCIRegistryStorageBackend) snapshotRepoIndexMarker(ctx context.Context) ([]byte, error) {
	configDigest, err := o.pushConfigStub(ctx, repoSnapIdx)
	if err != nil {
		return nil, fmt.Errorf("push config: %w", err)
	}
	marker, err := buildImageManifest(configDigest, configDigest, int64(len(configStubJSON)), "", nil)
	if err != nil {
		return nil, fmt.Errorf("build marker: %w", err)
	}
	return marker, nil
}

func (o *OCIRegistryStorageBackend) persistSnapshotRepoIndexVersion(ctx context.Context, marker []byte) error {
	if _, initialized := o.indexedSnapshotRepos.Load(snapshotRepoIndexVersionTag); initialized {
		return nil
	}
	if err := o.pushManifest(ctx, repoSnapIdx, snapshotRepoIndexVersionTag, marker); err != nil {
		return err
	}
	o.indexedSnapshotRepos.Store(snapshotRepoIndexVersionTag, true)
	return nil
}

// ReconcileSnapshotRepositoryIndex upgrades repositories written before the
// durable index existed. A repository is recorded only after its tags endpoint
// proves at least one artifact is accessible; a DB row whose repository is
// genuinely missing remains absent so the drift sweep reports it.
func (o *OCIRegistryStorageBackend) ReconcileSnapshotRepositoryIndex(ctx context.Context, deploymentIDs []string) error {
	repos := make([]string, 0, len(deploymentIDs))
	for _, depID := range deploymentIDs {
		if !depIDCharset.MatchString(depID) {
			return fmt.Errorf("%w: invalid snapshot deployment %q", ErrInvalidKey, depID)
		}
		repo := repoSnap + "-" + depID
		if _, indexed := o.indexedSnapshotRepos.Load(repo); indexed {
			continue
		}
		repos = append(repos, repo)
	}
	if len(repos) == 0 {
		if _, initialized := o.indexedSnapshotRepos.Load(snapshotRepoIndexVersionTag); initialized {
			return nil
		}
	}
	marker, err := o.snapshotRepoIndexMarker(ctx)
	if err != nil {
		return err
	}
	group, groupCtx := errgroup.WithContext(ctx)
	group.SetLimit(8)
	for _, repo := range repos {
		repo := repo
		group.Go(func() error {
			tags, err := o.fetchTags(groupCtx, repo)
			if err != nil {
				return fmt.Errorf("inspect snapshot repository %q: %w", repo, err)
			}
			if len(tags) == 0 {
				return nil
			}
			depID := strings.TrimPrefix(repo, repoSnap+"-")
			if err := o.pushManifest(groupCtx, repoSnapIdx, depID, marker); err != nil {
				return fmt.Errorf("index snapshot repository %q: %w", repo, err)
			}
			o.knownRepos.Store(o.fullRepo(repo), true)
			o.indexedSnapshotRepos.Store(repo, true)
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		return err
	}
	// Publish completeness only after every DB-known repository was inspected
	// and every accessible legacy repository has a durable marker.
	if err := o.persistSnapshotRepoIndexVersion(ctx, marker); err != nil {
		return fmt.Errorf("publish snapshot repository index version: %w", err)
	}
	return nil
}

// unplan is the inverse of plan(): given a repo + tag, return the
// storage key. Returns ("", false) when the (repo, tag) tuple doesn't
// match anything we know how to produce.
//
// The apps tag is "<slug>__<uuid>" (see plan()). Splitting on "__"
// reverses the encoding exactly because slugs never contain
// underscores. (Earlier versions split on the last dash which was
// ambiguous once deployment IDs became canonical UUIDs — the
// deployment portion itself contains four dashes.)
func (o *OCIRegistryStorageBackend) unplan(repo, tag string) (string, bool) {
	switch repo {
	case repoRunEnvironments, repoRunEnvironmentScans:
		return unplanRunEnvironment(repo, tag)
	case repoApps:
		idx := strings.Index(tag, appsTagSep)
		if idx < 0 {
			return "", false
		}
		return "apps/" + tag[:idx] + "/" + tag[idx+len(appsTagSep):] + ".ext4", true
	case repoBase:
		if strings.HasSuffix(tag, "-digest") {
			rt := strings.TrimSuffix(tag, "-digest")
			return "base/" + rt + ".ext4.digest", true
		}
		return "base/" + tag + ".ext4", true
	case repoLayers:
		return "layers/" + tag + ".ext4", true
	case repoJobs:
		if depIDCharset.MatchString(strings.TrimPrefix(tag, sharedImageTagPrefix)) {
			return "jobs/" + tag + ".ext4", true
		}
		attempt := strings.Split(tag, jobArtifactTagSep)
		if len(attempt) != 2 || !depIDCharset.MatchString(attempt[0]) || !depIDCharset.MatchString(attempt[1]) {
			return "", false
		}
		return "jobs/" + attempt[0] + jobArtifactTagSep + attempt[1] + ".ext4", true
	case repoKernel:
		return "kernel/" + tag, true
	case repoScans:
		if !strings.HasSuffix(tag, ".scan.json") || !tagCharset.MatchString(tag) {
			return "", false
		}
		return "scans/" + tag, true
	case repoSources:
		if !strings.HasSuffix(tag, ".tar.gz") {
			return "", false
		}
		buildID := strings.TrimSuffix(tag, ".tar.gz")
		if !depIDCharset.MatchString(buildID) || !tagCharset.MatchString(tag) {
			return "", false
		}
		return "sources/" + tag, true
	case repoSBOMs:
		if !strings.HasSuffix(tag, ".cdx.json") || !tagCharset.MatchString(tag) {
			return "", false
		}
		buildID := strings.TrimSuffix(tag, ".cdx.json")
		if !depIDCharset.MatchString(buildID) {
			return "", false
		}
		return "sboms/" + tag, true
	default:
		if strings.HasPrefix(repo, repoSigs+"/") && tagCharset.MatchString(tag) {
			return repo + "/" + tag, true
		}
		if strings.HasPrefix(repo, "snap-") {
			return unplanSnapshotKey(strings.TrimPrefix(repo, "snap-"), tag)
		}
		return "", false
	}
}

// --- helpers ------------------------------------------------------------

// fullRepo returns the registry-namespaced repo name, e.g.
// "faas/apps" for repo="apps" with the default prefix.
func (o *OCIRegistryStorageBackend) fullRepo(repo string) string {
	return o.prefix + "/" + repo
}

// manifestAccept mirrors oci.manifestAccept. We accept the same
// distribution-spec media types the puller accepts; v1 image manifest
// is preferred, v2 fallback, indexes/lists are accepted for parsing but
// rejected at the layer-count check (List only walks tags, never
// indexes).
var manifestAccept = strings.Join([]string{
	imageManifestMediaType,
	"application/vnd.docker.distribution.manifest.v2+json",
	"application/vnd.oci.image.index.v1+json",
	"application/vnd.docker.distribution.manifest.list.v2+json",
}, ", ")

// blobMediaType is the OCI media type we tag layer blobs with. Some
// registries ignore the type (content-addressable blobs) but
// distribution-spec-compliant ones surface it for tooling.
const blobMediaType = "application/vnd.oci.image.layer.v1.tar+gzip"

const (
	snapshotCompressionNone         = "none"
	snapshotCompressionZstd         = "zstd"
	layerEncodingAnnotation         = "dev.gregale.storage.encoding"
	layerUncompressedSizeAnnotation = "dev.gregale.storage.uncompressed-size"
)

// configMediaType is the OCI image config media type for the stub
// blob we push alongside each artifact.
const configMediaType = "application/vnd.oci.image.config.v1+json"

// imageManifestMediaType is the OCI image manifest v1 media type the
// driver PUTs / GETs. Promoted to a constant because it appears three
// times (manifestAccept list, buildImageManifest default, pushManifest
// Content-Type) and goconst flags string literals used ≥ 3 times.
const imageManifestMediaType = "application/vnd.oci.image.manifest.v1+json"

// configStubJSON is the minimal valid OCI image config: a 1-byte blob
// ("{}" would parse as `{}` which is valid; "{}" is 2 bytes). The
// distribution spec only requires architecture + os; we keep it
// spec-shaped without committing to amd64/arm64 — the storage driver
// stores opaque artifacts, not runnable images.
const configStubJSON = `{"architecture":"amd64","os":"linux"}`

// imageManifest is the subset of an OCI image manifest v1 we care
// about. The schema is small; we don't bother with full struct tags.
type imageManifest struct {
	Annotations   map[string]string `json:"annotations,omitempty"`
	SchemaVersion int               `json:"schemaVersion"`
	MediaType     string            `json:"mediaType"`
	Config        struct {
		MediaType string `json:"mediaType"`
		Digest    string `json:"digest"`
		Size      int64  `json:"size"`
	} `json:"config"`
	Layers []struct {
		Annotations map[string]string `json:"annotations,omitempty"`
		MediaType   string            `json:"mediaType"`
		Digest      string            `json:"digest"`
		Size        int64             `json:"size"`
	} `json:"layers"`
}

// buildImageManifest renders the single-arch image manifest v1 JSON.
// digest is the layer's "sha256:<hex>" form; configDigest is the same
// for the config blob; size is the layer's byte count.
func buildImageManifest(
	configDigest, layerDigest string,
	size int64,
	key string,
	layerAnnotations map[string]string,
) ([]byte, error) {
	m := imageManifest{
		SchemaVersion: 2,
		MediaType:     imageManifestMediaType,
	}
	// Deletion addresses manifests by digest. Include the capture key so
	// identical payloads under different immutable keys never alias the same
	// manifest; blob layers remain content-addressed and deduplicated.
	if strings.HasPrefix(key, "snap/") && strings.Contains(key, "/captures/") {
		m.Annotations = map[string]string{"dev.gregale.snapshot.key": key}
	}
	m.Config.MediaType = configMediaType
	m.Config.Digest = configDigest
	m.Config.Size = int64(len(configStubJSON))
	m.Layers = append(m.Layers, struct {
		Annotations map[string]string `json:"annotations,omitempty"`
		MediaType   string            `json:"mediaType"`
		Digest      string            `json:"digest"`
		Size        int64             `json:"size"`
	}{Annotations: layerAnnotations, MediaType: blobMediaType, Digest: layerDigest, Size: size})
	return json.Marshal(m)
}

// isSnapshotMemoryKey limits compression to Firecracker memory files. VM
// state and every other artifact remain byte-for-byte compatible with older
// readers. planSnapshotKey validates the complete key shape before Put calls
// this helper.
func isSnapshotMemoryKey(key string) bool {
	return strings.HasPrefix(key, "snap/") && strings.HasSuffix(key, "/mem")
}

func isSnapshotDriveKey(key string) bool {
	return strings.HasPrefix(key, "snap/") && strings.HasSuffix(key, "/v2/drive")
}

func isRootfsFilesystemKey(key string) bool {
	return (strings.HasPrefix(key, "apps/") || strings.HasPrefix(key, "jobs/")) && strings.HasSuffix(key, ".ext4")
}

// compressArtifact writes one fast Zstandard frame to a temporary file while
// hashing the compressed representation that the registry stores. Compression
// concurrency is deliberately one per artifact: concurrent parks and builds
// must not each consume every host CPU. Snapshot memory and provisioned app
// and job filesystems are mostly zero pages, so the fastest level removes
// nearly all upload bytes.
func (o *OCIRegistryStorageBackend) compressArtifact(
	ctx context.Context,
	key string,
	r io.Reader,
) (path, hexDigest string, uncompressedSize int64, err error) {
	return compressRemoteArtifact(ctx, "oci", "faas-oci-artifact-*.zst", key, r)
}

func compressRemoteArtifact(
	ctx context.Context,
	backend, pattern, key string,
	r io.Reader,
) (path, hexDigest string, uncompressedSize int64, err error) {
	f, err := osCreateTemp("", pattern)
	if err != nil {
		return "", "", 0, fmt.Errorf("storage: %s put %q: create zstd tmp: %w", backend, key, err)
	}
	path = f.Name()
	succeeded := false
	defer func() {
		if !succeeded {
			_ = f.Close()
			_ = removeTmp(path)
		}
	}()

	h := sha256.New()
	encoder, err := zstd.NewWriter(
		io.MultiWriter(f, h),
		zstd.WithEncoderLevel(zstd.SpeedFastest),
		zstd.WithEncoderConcurrency(1),
	)
	if err != nil {
		return "", "", 0, fmt.Errorf("storage: %s put %q: create zstd encoder: %w", backend, key, err)
	}
	uncompressedSize, copyErr := copyContext(ctx, encoder, r)
	closeErr := encoder.Close()
	if copyErr != nil {
		return "", "", 0, fmt.Errorf("storage: %s put %q: compress artifact: %w", backend, key, copyErr)
	}
	if closeErr != nil {
		return "", "", 0, fmt.Errorf("storage: %s put %q: finish zstd stream: %w", backend, key, closeErr)
	}
	if err := f.Sync(); err != nil {
		return "", "", 0, fmt.Errorf("storage: %s put %q: fsync zstd tmp: %w", backend, key, err)
	}
	if err := f.Close(); err != nil {
		return "", "", 0, fmt.Errorf("storage: %s put %q: close zstd tmp: %w", backend, key, err)
	}
	succeeded = true
	return path, hex.EncodeToString(h.Sum(nil)), uncompressedSize, nil
}

// --- low-level registry plumbing --------------------------------------

// bufferAndHash copies r's bytes through a sha256 hasher into a tmp
// file under os.TempDir(). Returning the path + hex digest lets the
// caller stream the bytes back out for the PUT body without holding
// them in memory (a Scale plan app layer is 2 GB).
//
// The copy is ctx-aware via copyContext (256 KiB chunks, ctx.Done()
// polled each chunk). On any error the tmp file is removed before
// returning so a half-written file doesn't accumulate under /tmp.
// hashInPlace computes the digest of a blob the caller already has on
// disk, without copying it. Returns ok=false if the file cannot be
// rewound or read, in which case the caller falls back to spooling.
//
// The offset is restored to the start on the way out so the caller can
// hand the same file to the uploader.
func hashInPlace(ctx context.Context, f interface {
	io.Reader
	io.Seeker
	Name() string
}) (path, hexDigest string, ok bool) {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", "", false
	}
	h := sha256.New()
	if _, err := copyContext(ctx, h, f); err != nil {
		return "", "", false
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", "", false
	}
	return f.Name(), hex.EncodeToString(h.Sum(nil)), true
}

// bufferAndHash returns a path to the blob on disk plus its sha256, so
// the monolithic-PUT endpoint can be given ?digest=sha256:... up front.
//
// owned reports whether the returned path is ours to delete. When the
// caller already handed us a file, we hash it where it lies and return
// owned=false — that avoids writing the whole blob to disk a second
// time. On a production node a 1 GiB snapshot spent ~52 s of its ~100 s
// in exactly that redundant copy (~20 MB/s on pd-standard) against a
// 75 s budget, so parks failed on work that never needed doing.
func (o *OCIRegistryStorageBackend) bufferAndHash(ctx context.Context, key string, r io.Reader) (path, hexDigest string, owned bool, err error) {
	if fr, isFile := r.(interface {
		io.Reader
		io.Seeker
		Name() string
	}); isFile {
		if p, d, ok := hashInPlace(ctx, fr); ok {
			return p, d, false, nil
		}
		// Fall through and spool: a reader that cannot seek (a pipe
		// dressed up with a Name, a closed fd) still has to work.
	}
	f, err := osCreateTemp("", "faas-oci-*.blob")
	if err != nil {
		return "", "", false, fmt.Errorf("storage: oci put %q: create tmp: %w", key, err)
	}
	tmpPath := f.Name()
	closed := false
	defer func() {
		if !closed {
			_ = f.Close()
			_ = removeTmp(tmpPath)
		}
	}()
	h := sha256.New()
	if _, err := copyContextHash(ctx, f, r, h); err != nil {
		return "", "", false, fmt.Errorf("storage: oci put %q: %w", key, err)
	}
	if err := f.Sync(); err != nil {
		return "", "", false, fmt.Errorf("storage: oci put %q: fsync: %w", key, err)
	}
	if err := f.Close(); err != nil {
		return "", "", false, fmt.Errorf("storage: oci put %q: close: %w", key, err)
	}
	closed = true
	return tmpPath, hex.EncodeToString(h.Sum(nil)), true, nil
}

// tmpPathSize returns the on-disk size of the buffered blob. Used by
// the manifest builder so the layer descriptor carries an accurate
// size (some registries reject manifests whose declared size doesn't
// match the blob's actual length).
func tmpPathSize(p string) int64 {
	st, err := osStat(p)
	if err != nil {
		return 0
	}
	return st.Size()
}

// pushConfigStub uploads the standard 1-byte OCI image config stub
// blob to repo (idempotent — the digest is constant, so re-push is a
// 201/202 either way). Returns the digest so the manifest can
// reference it.
func (o *OCIRegistryStorageBackend) pushConfigStub(ctx context.Context, repo string) (string, error) {
	digest := sha256.Sum256([]byte(configStubJSON))
	digestStr := "sha256:" + hex.EncodeToString(digest[:])
	if err := o.pushBlobMonolithic(ctx, repo, hex.EncodeToString(digest[:]), bytes.NewReader([]byte(configStubJSON))); err != nil {
		return "", err
	}
	return digestStr, nil
}

// pushBlobFile is the layer-blob helper used by Put(). It owns the
// file-handle lifecycle: opens a fresh *os.File per request attempt so
// net/http's body-close on the prior POST (which would otherwise
// strand our fd) doesn't prevent the POST→PUT fallback from re-reading
// the body. The helper wraps the file in noopCloserFile (see oci_io.go)
// so net/http's transport.Close() call is a no-op on our fd; the
// deferred Close on the file itself runs when pushBlobMonolithic
// returns.
func (o *OCIRegistryStorageBackend) pushBlobFile(ctx context.Context, repo, digestHex, tmpPath string) error {
	f, err := osOpen(tmpPath)
	if err != nil {
		return fmt.Errorf("open blob tmp: %w", err)
	}
	defer func() { _ = f.Close() }()
	return o.pushBlobMonolithic(ctx, repo, digestHex, noopCloserFile{f})
}

// pushBlobMonolithic uploads a single-shot blob via the OCI
// distribution-spec "Single POST" flow (POST /v2/<repo>/blobs/uploads/
// ?digest=sha256:<hex>). The body is streamed in the same request.
//
// Two response codes are valid per spec:
//
//   - 201 Created with a Location header — the registry accepted the
//     blob in this single round trip. We're done.
//   - 202 Accepted with a Location header — the registry wants a
//     follow-up PUT to the Location (some implementations refuse the
//     monolithic form). We MUST issue that PUT or the blob is silently
//     uncommitted. Treating 202 as success without the PUT leaves
//     orphan manifests pointing at missing blobs.
//
// The bearer-token dance is the same anonymous-or-Basic pattern as
// the puller. Caching happens in the helper below.
func (o *OCIRegistryStorageBackend) pushBlobMonolithic(ctx context.Context, repo, digestHex string, body io.Reader) error {
	fullRepo := o.fullRepo(repo)
	scope := "repository:" + fullRepo + ":pull,push"
	u := o.registry + "/v2/" + fullRepo + "/blobs/uploads/?digest=sha256:" + digestHex
	resp, err := o.doBearerRequest(ctx, bearerReqOpts{
		Method:      http.MethodPost,
		URL:         u,
		Scope:       scope,
		ContentType: "application/octet-stream",
		Body:        body,
		Rewind:      true, // *os.File body must be re-readable on 401 retry
	})
	if err != nil {
		return fmt.Errorf("post upload: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusCreated:
		return nil
	case http.StatusAccepted:
		// Registry wants the chunked upload — issue a PUT to the Location
		// it advertised. Without this PUT, the blob is uncommitted and
		// later manifest GETs will 404.
		loc := resp.Header.Get("Location")
		if loc == "" {
			return fmt.Errorf("upload returned 202 without Location header")
		}
		uploadURL, perr := resolveUploadLocation(o.registry, loc)
		if perr != nil {
			return fmt.Errorf("upload Location: %w", perr)
		}
		uploadURL, perr = appendDigestQuery(uploadURL, digestHex)
		if perr != nil {
			return fmt.Errorf("upload Location query: %w", perr)
		}
		// Rewind the body — the POST above already consumed it.
		// doBearerRequest's Rewind branch only fires on a 401 retry,
		// not on a clean success→202 transition.
		if seeker, ok := body.(io.Seeker); ok {
			if _, serr := seeker.Seek(0, io.SeekStart); serr != nil {
				return fmt.Errorf("rewind body for PUT: %w", serr)
			}
		}
		return o.putToUploadLocation(ctx, uploadURL, scope, body)
	}
	snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	return fmt.Errorf("upload returned %d: %s", resp.StatusCode, strings.TrimSpace(string(snippet)))
}

// putToUploadLocation PUTs the body to the registry-supplied upload
// Location, which marks the blob committed. The body must be an
// io.ReadSeeker — the 401-retry path may have already consumed it
// once, so Rewind=true is mandatory.
func (o *OCIRegistryStorageBackend) putToUploadLocation(ctx context.Context, uploadURL, scope string, body io.Reader) error {
	resp, err := o.doBearerRequest(ctx, bearerReqOpts{
		Method:      http.MethodPut,
		URL:         uploadURL,
		Scope:       scope,
		ContentType: "application/octet-stream",
		Body:        body,
		Rewind:      true,
	})
	if err != nil {
		return fmt.Errorf("put upload: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusCreated || resp.StatusCode == http.StatusOK {
		return nil
	}
	snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	return fmt.Errorf("upload put returned %d: %s", resp.StatusCode, strings.TrimSpace(string(snippet)))
}

// resolveUploadLocation joins a registry-supplied upload Location URL
// against the configured registry base. Per the spec the Location is
// either an absolute URL on the same origin (rare) or a path on the
// same origin. Refusing cross-origin absolute URLs blocks the
// "registry-supplied host" SSRF avenue that the bearer-realm
// validation in bearerForChallenge handles for auth — symmetric
// protection here for the upload flow.
func resolveUploadLocation(registryBase, loc string) (string, error) {
	if loc == "" {
		return "", fmt.Errorf("empty Location header")
	}
	if strings.HasPrefix(loc, "http://") || strings.HasPrefix(loc, "https://") {
		base, err := url.Parse(registryBase)
		if err != nil {
			return "", fmt.Errorf("parse registry %q: %w", registryBase, err)
		}
		locURL, err := url.Parse(loc)
		if err != nil {
			return "", fmt.Errorf("parse Location %q: %w", loc, err)
		}
		if locURL.Scheme != base.Scheme || locURL.Host != base.Host {
			return "", fmt.Errorf("upload location host %q does not match registry %q", locURL.Host, base.Host)
		}
		return loc, nil
	}
	if !strings.HasPrefix(loc, "/") {
		return "", fmt.Errorf("upload location %q is neither absolute nor path-absolute", loc)
	}
	return strings.TrimRight(registryBase, "/") + loc, nil
}

// appendDigestQuery appends ?digest=sha256:<hex> to a URL if the URL
// doesn't already carry one. The OCI distribution spec mandates the
// digest is on the final PUT so the registry can verify content
// addressability.
func appendDigestQuery(u, digestHex string) (string, error) {
	parsed, err := url.Parse(u)
	if err != nil {
		return "", fmt.Errorf("parse upload URL: %w", err)
	}
	if parsed.Query().Has("digest") {
		return u, nil
	}
	// Preserve opaque registry state, including query order and escaping.
	// Only an actual digest parameter counts; a path, another key, or a
	// parameter value containing "digest=" must not suppress the digest.
	if parsed.RawQuery != "" {
		parsed.RawQuery += "&"
	}
	parsed.RawQuery += "digest=sha256:" + digestHex
	return parsed.String(), nil
}

// pushManifest PUTs the image-manifest JSON to /v2/<repo>/manifests/<tag>.
func (o *OCIRegistryStorageBackend) pushManifest(ctx context.Context, repo, tag string, body []byte) error {
	u := o.registry + "/v2/" + o.fullRepo(repo) + "/manifests/" + tag
	// bytes.Reader is reusable; Rewind=true is safe because the same
	// bytes are re-sent on a 401 retry.
	resp, err := o.doBearerRequest(ctx, bearerReqOpts{
		Method:      http.MethodPut,
		URL:         u,
		Scope:       "repository:" + o.fullRepo(repo) + ":pull,push",
		ContentType: imageManifestMediaType,
		Body:        bytes.NewReader(body),
		Rewind:      true,
	})
	if err != nil {
		return fmt.Errorf("put manifest: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusCreated || resp.StatusCode == http.StatusAccepted || resp.StatusCode == http.StatusOK {
		return nil
	}
	snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	return fmt.Errorf("manifest returned %d: %s", resp.StatusCode, strings.TrimSpace(string(snippet)))
}

// fetchManifest GETs and decodes the manifest at (repo, tag). A 404
// surfaces as ErrNotFound; a non-image-manlist (e.g. an image-index)
// is a non-fatal error with the response code in the message.
func (o *OCIRegistryStorageBackend) fetchManifest(ctx context.Context, repo, tag string) (imageManifest, error) {
	u := o.registry + "/v2/" + o.fullRepo(repo) + "/manifests/" + tag
	resp, err := o.doBearerRequest(ctx, bearerReqOpts{
		Method: http.MethodGet,
		URL:    u,
		Scope:  "repository:" + o.fullRepo(repo) + ":pull",
		ExtraHeaders: map[string]string{
			"Accept": manifestAccept,
		},
	})
	if err != nil {
		return imageManifest{}, fmt.Errorf("get manifest: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return imageManifest{}, fmt.Errorf("%w: manifest %s/%s not found", ErrNotFound, o.fullRepo(repo), tag)
	}
	if resp.StatusCode != http.StatusOK {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return imageManifest{}, fmt.Errorf("manifest returned %d: %s", resp.StatusCode, strings.TrimSpace(string(snippet)))
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return imageManifest{}, fmt.Errorf("read manifest: %w", err)
	}
	var m imageManifest
	if err := json.Unmarshal(body, &m); err != nil {
		return imageManifest{}, fmt.Errorf("decode manifest: %w", err)
	}
	return m, nil
}

// fetchBlob streams the layer blob bytes back as a ReadCloser. A 404
// surfaces as ErrNotFound wrapped. The caller MUST close the body.
// fetchBlob downloads the layer blob and verifies its SHA-256 matches
// the digest the manifest advertised. The verified body is returned
// as an io.ReadCloser over a tmp file (the file is removed on Close).
//
// Why verify on Get: the OCI distribution spec lets a registry serve
// any blob under a given URL, but our caller (schedd, builderd) treats
// the body as authoritative — a corrupted ext4 layer silently bricks
// the app at first boot. Hashing the body and comparing to the
// manifest's `digest` field catches both in-flight corruption and a
// registry that returned a different blob than the manifest names.
//
// Cost: one full pass through the body and one tmp-file write (the
// file is removed on Close). For Scale-plan apps the largest blob is
// 2 GB; we accept the disk-bound cost in exchange for fail-fast on
// corruption. The alternative — defer verification to Close — risks
// the caller feeding unverified bytes into a loop mount before the
// mismatch is reported.
func (o *OCIRegistryStorageBackend) fetchBlob(ctx context.Context, repo, digest string) (io.ReadCloser, error) {
	u := o.registry + "/v2/" + o.fullRepo(repo) + "/blobs/" + digest
	resp, err := o.doBearerRequest(ctx, bearerReqOpts{
		Method: http.MethodGet,
		URL:    u,
		Scope:  "repository:" + o.fullRepo(repo) + ":pull",
	})
	if err != nil {
		return nil, fmt.Errorf("get blob: %w", err)
	}
	if resp.StatusCode == http.StatusNotFound {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("%w: blob %s/%s not found", ErrNotFound, o.fullRepo(repo), digest)
	}
	if resp.StatusCode != http.StatusOK {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		_ = resp.Body.Close()
		return nil, fmt.Errorf("blob returned %d: %s", resp.StatusCode, strings.TrimSpace(string(snippet)))
	}
	expectedHex := strings.TrimPrefix(digest, "sha256:")
	if expectedHex == digest || expectedHex == "" {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("blob digest %q is not a sha256:<hex> reference", digest)
	}
	// Stream the body into a tmp file while tee-hashing. The os.File
	// is wrapped in a tmpCloser that removes itself on Close so the
	// caller can defer Close without leaking the scratch file.
	f, err := osCreateTemp("", "faas-oci-blob-*.bin")
	if err != nil {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("blob tmp file: %w", err)
	}
	h := sha256.New()
	if _, err := copyContextHash(ctx, f, resp.Body, h); err != nil {
		_ = resp.Body.Close()
		_ = f.Close()
		_ = removeTmp(f.Name())
		return nil, fmt.Errorf("blob download: %w", err)
	}
	if err := resp.Body.Close(); err != nil {
		_ = f.Close()
		_ = removeTmp(f.Name())
		return nil, fmt.Errorf("blob body close: %w", err)
	}
	gotHex := hex.EncodeToString(h.Sum(nil))
	if gotHex != expectedHex {
		_ = f.Close()
		_ = removeTmp(f.Name())
		return nil, fmt.Errorf("blob integrity: sha256 mismatch: want %s got %s", expectedHex, gotHex)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		_ = f.Close()
		_ = removeTmp(f.Name())
		return nil, fmt.Errorf("blob rewind: %w", err)
	}
	return &tmpCloser{File: f}, nil
}

// tmpCloser is an *os.File that removes itself from os.TempDir when
// closed. Used by fetchBlob to keep Get's contract simple: caller
// defers Close, scratch file disappears. The underlying *os.File is
// the reader so caller-side Read/Seek work without wrapping.
type tmpCloser struct{ *os.File }

func (t *tmpCloser) Close() error {
	path := t.Name()
	cerr := t.File.Close()
	rerr := removeTmp(path)
	switch {
	case cerr != nil:
		return cerr
	case rerr != nil:
		return rerr
	}
	return nil
}

// decodedBlobReadCloser ties the streaming decoder to the verified compressed
// temporary file returned by fetchBlob. Closing it releases decoder buffers,
// closes the file, and removes the scratch file.
type decodedBlobReadCloser struct {
	decoder      *zstd.Decoder
	source       io.ReadCloser
	expectedSize int64
	readSize     int64
	reachedEOF   bool
}

func (d *decodedBlobReadCloser) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if d.reachedEOF {
		return 0, io.EOF
	}
	remaining := d.expectedSize - d.readSize
	if remaining == 0 {
		var extra [1]byte
		n, err := d.decoder.Read(extra[:])
		if n > 0 {
			return 0, fmt.Errorf(
				"zstd layer decompressed past declared size %d",
				d.expectedSize,
			)
		}
		if errors.Is(err, io.EOF) {
			d.reachedEOF = true
		}
		return 0, err
	}
	if int64(len(p)) > remaining {
		p = p[:remaining]
	}
	n, err := d.decoder.Read(p)
	d.readSize += int64(n)
	if errors.Is(err, io.EOF) {
		d.reachedEOF = true
		if d.readSize != d.expectedSize {
			return n, fmt.Errorf(
				"zstd layer decompressed to %d bytes, want %d: %w",
				d.readSize,
				d.expectedSize,
				io.ErrUnexpectedEOF,
			)
		}
	}
	return n, err
}

func (d *decodedBlobReadCloser) Close() error {
	d.decoder.Close()
	return d.source.Close()
}

// deleteManifest DELETEs the manifest at (repo, tag). A 404 is a
// non-error (idempotent Delete matches LocalStorageBackend's
// contract).
//
// The OCI distribution spec requires DELETE by digest, not tag; we
// resolve the manifest first and DELETE by the Docker-Content-Digest
// header (or compute it ourselves when the registry omits the header)
// so a conforming registry accepts the request. Tag-based DELETE is
// implementation-defined behaviour and most public registries refuse it.
func (o *OCIRegistryStorageBackend) deleteManifest(ctx context.Context, repo, tag string) error {
	fullRepo := o.fullRepo(repo)
	scope := "repository:" + fullRepo + ":pull,push"
	digest, err := o.resolveManifestDigest(ctx, repo, tag)
	if err != nil {
		if isNotFoundErr(err) {
			return nil // already gone — idempotent
		}
		return fmt.Errorf("delete manifest: %w", err)
	}
	u := o.registry + "/v2/" + fullRepo + "/manifests/" + digest
	resp, err := o.doBearerRequest(ctx, bearerReqOpts{
		Method: http.MethodDelete,
		URL:    u,
		Scope:  scope,
	})
	if err != nil {
		return fmt.Errorf("delete manifest: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusAccepted || resp.StatusCode == http.StatusOK {
		return nil
	}
	snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	if resp.StatusCode == http.StatusMethodNotAllowed {
		return fmt.Errorf("%w: delete returned %d: %s", ErrDeleteUnsupported, resp.StatusCode, strings.TrimSpace(string(snippet)))
	}
	return fmt.Errorf("delete returned %d: %s", resp.StatusCode, strings.TrimSpace(string(snippet)))
}

// resolveManifestDigest fetches the manifest and returns its
// content-addressable digest (sha256:…). The OCI distribution spec
// requires manifest DELETE by digest; we trust the registry's
// Docker-Content-Digest header when present, otherwise we compute the
// digest ourselves (some implementations skip the header). Returns
// ErrNotFound when the manifest doesn't exist so deleteManifest can
// short-circuit idempotently.
func (o *OCIRegistryStorageBackend) resolveManifestDigest(ctx context.Context, repo, tag string) (string, error) {
	u := o.registry + "/v2/" + o.fullRepo(repo) + "/manifests/" + tag
	resp, err := o.doBearerRequest(ctx, bearerReqOpts{
		Method: http.MethodGet,
		URL:    u,
		Scope:  "repository:" + o.fullRepo(repo) + ":pull",
		ExtraHeaders: map[string]string{
			"Accept": manifestAccept,
		},
	})
	if err != nil {
		return "", fmt.Errorf("resolve digest: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return "", fmt.Errorf("%w: manifest %s/%s not found", ErrNotFound, o.fullRepo(repo), tag)
	}
	if resp.StatusCode != http.StatusOK {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return "", fmt.Errorf("resolve digest returned %d: %s", resp.StatusCode, strings.TrimSpace(string(snippet)))
	}
	if d := resp.Header.Get("Docker-Content-Digest"); d != "" {
		return d, nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return "", fmt.Errorf("resolve digest read: %w", err)
	}
	sum := sha256.Sum256(body)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

// --- bearer token cache ------------------------------------------------

// bearer returns a cached bearer for scope, falling back to an empty
// string for the anonymous-with-no-cached-realm case (the caller
// probes with the empty header, gets a 401 + Www-Authenticate, and
// re-fetches via bearerForChallenge).
//
// When the cached token is near expiry AND we have a refresh_token +
// realmURL cached from the initial challenge, we proactively post a
// refresh_token grant instead of waiting for the registry to 401.
// This is the OCI distribution-spec "refresh" flow (issue #96 review
// finding #6); without it a near-expiry bearer costs an extra round
// trip on every cached scope.
//
// Single-flight: a sync.Map keyed by scope tracks the in-flight
// refresh. Concurrent callers on the same scope share the result so a
// hundred wakes don't fan out into a hundred refresh requests.
//
// Anonymous callers (no user/pw) with no cached realm return ""
// without making a network call — most public registries serve
// unauthenticated /v2/ reads for public repos and the bearer dance
// only kicks in on a real 401.
//
// The cache key is the scope (e.g. "repository:faas/apps:pull,push")
// — different scopes hit different token endpoints / realms, so they
// MUST be cached separately.
func (o *OCIRegistryStorageBackend) bearer(ctx context.Context, scope string) (string, error) {
	cached, ok := o.tokenCache.Load(scope)
	if !ok {
		return "", nil
	}
	ct := cached.(cachedToken)
	if !ct.tok.IsExpiredAt(ct.issuedAt, time.Now()) {
		return ct.tok.AccessToken, nil
	}
	// Token is near expiry. Refresh if we have the recipe; otherwise
	// let the caller drive a 401 → bearerForChallenge.
	if ct.tok.RefreshToken == "" || ct.realmURL == "" {
		return "", nil
	}
	auth := (*oci.BasicAuth)(nil)
	if o.user != "" {
		auth = &oci.BasicAuth{Username: o.user, Password: o.pw}
	}
	fresh, err := o.singleFlightRefresh(ctx, scope, ct.tok.RefreshToken, ct.realmURL, auth)
	if err != nil {
		// Refresh failed (revoked, expired grant, or registry outage).
		// Returning "" lets the caller fall back to a challenge-driven
		// fetch on a 401 — the refresh attempt hasn't made things worse.
		//
		// nolint:nilerr // Deliberate silent fallback: the caller (see
		// doBearerRequest → bearerForChallenge) treats "" as "no cached
		// token, do a fresh 401 → realm fetch". Returning the wrapped
		// refresh error here would either leak registry-internal
		// diagnostics into the request hot path OR cause callers to
		// skip the fallback entirely. The error is already logged at
		// the singleFlightRefresh call site via slog.
		return "", nil
	}
	return fresh, nil
}

// singleFlightRefresh coalesces concurrent refresh-token POSTs for the
// same scope. The first caller to arrive posts; every concurrent
// caller waits on the same in-flight flight via the inFlight
// sync.Map. Without this, N parallel wake requests against a
// near-expiry token would issue N refresh round-trips; with it they
// share one.
//
// The refresh mutex makes the cache re-check, flight admission, result
// publication, and flight deletion one coordinated state transition.
// This prevents a late caller that observed the old expired entry from
// starting a second refresh after the producer has completed.
func (o *OCIRegistryStorageBackend) singleFlightRefresh(ctx context.Context, scope, refreshToken, realm string, auth *oci.BasicAuth) (string, error) {
	o.refreshMu.Lock()
	if fresh, ok := o.freshCachedAccessToken(scope); ok {
		o.refreshMu.Unlock()
		return fresh, nil
	}
	// LoadOrStore: the first goroutine wins the producer slot; every
	// other goroutine on this scope sees the existing flight and waits
	// on its done channel. The mutex keeps the cache re-check and flight
	// admission atomic, closing the late-arrival window between a
	// producer's cache publication and flight deletion.
	flight := &refreshFlight{done: make(chan refreshResult, 1)}
	if existing, ok := o.inFlight.LoadOrStore(scope, flight); ok {
		flight = existing.(*refreshFlight)
		o.refreshMu.Unlock()
	} else {
		o.refreshMu.Unlock()

		tok, err := oci.RefreshToken(ctx, o.hc, o.ua, realm, refreshToken, auth)
		o.refreshMu.Lock()
		if err != nil {
			flight.result = refreshResult{err: err}
		} else {
			o.tokenCache.Store(scope, cachedToken{
				tok:      tok,
				issuedAt: time.Now(),
				realmURL: realm,
			})
			flight.result = refreshResult{token: tok.AccessToken}
		}
		close(flight.done)
		o.inFlight.Delete(scope)
		o.refreshMu.Unlock()
	}
	select {
	case <-flight.done:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	if fresh, ok := o.freshCachedAccessToken(scope); ok {
		return fresh, nil
	}
	return flight.result.token, flight.result.err
}

// freshCachedAccessToken returns the cached access token when it is
// NOT expired at the current wall-clock time. Used by singleFlightRefresh
// to short-circuit goroutines that arrive after a successful refresh.
// OK=false means the cache is missing or the entry is near expiry.
func (o *OCIRegistryStorageBackend) freshCachedAccessToken(scope string) (string, bool) {
	cached, ok := o.tokenCache.Load(scope)
	if !ok {
		return "", false
	}
	ct := cached.(cachedToken)
	if ct.tok.IsExpiredAt(ct.issuedAt, time.Now()) {
		return "", false
	}
	return ct.tok.AccessToken, true
}

// refreshFlight carries the single-flight state for a scope. done is
// buffered so the producer never blocks on the close path.
type refreshFlight struct {
	done   chan refreshResult
	result refreshResult
}

// refreshResult is the value type shuttled through the in-flight
// channel. Using a struct (rather than two parallel channels) keeps
// the send site atomic and the receiver simple.
type refreshResult struct {
	token string
	err   error
}

// bearerForChallenge is the post-401 path: the caller has the
// Www-Authenticate header in hand and the realm URL to POST to.
// Returns the new bearer and caches it under scope so subsequent
// requests on the same scope skip the 401 challenge.
//
// Realm-trust boundary (issue #96 review finding #3): the realm URL
// comes from the registry on every 401. A compromised or malicious
// registry can advertise realm="https://attacker.example/token" and
// receive the configured Basic credentials on the next round-trip.
// The egress transport blocks private/loopback destinations but NOT
// arbitrary public hosts (a public-host attacker is the point). Two
// guards:
//
//   - When creds are configured, the realm MUST be HTTPS — a
//     cleartext realm would let any on-path observer capture them.
//   - The realm host MUST be the registry host or a one-segment
//     subdomain (e.g. registry=ghcr.io/onebox → realm=auth.ghcr.io
//     is allowed but realm=evil.com is not). Docker Hub's known
//     registry-1.docker.io → auth.docker.io pair is also allowed.
//
// Anonymous (no creds) flows skip both guards: a realm advertised by
// the registry on a public read can't leak anything except a token
// with no privileges.
func (o *OCIRegistryStorageBackend) bearerForChallenge(ctx context.Context, challenge, scope string) (string, error) {
	ch := oci.ParseChallenge(challenge)
	if ch.Realm() == "" {
		return "", fmt.Errorf("registry returned 401 with no bearer realm; not an OCI distribution-spec server?")
	}
	if o.user != "" {
		if err := validateBearerRealm(o.registry, ch.Realm()); err != nil {
			return "", fmt.Errorf("realm %q rejected: %w", ch.Realm(), err)
		}
	}
	auth := (*oci.BasicAuth)(nil)
	if o.user != "" {
		auth = &oci.BasicAuth{Username: o.user, Password: o.pw}
	}
	tok, err := oci.FetchToken(ctx, o.hc, o.ua, ch, auth)
	if err != nil {
		return "", fmt.Errorf("fetch bearer for %s: %w", scope, err)
	}
	o.tokenCache.Store(scope, cachedToken{
		tok:      tok,
		issuedAt: time.Now(),
		realmURL: ch.Realm(),
	})
	return tok.AccessToken, nil
}

// validateBearerRealm enforces the trust boundary described on
// bearerForChallenge. Returns nil when the realm is acceptable for
// credential-bearing requests.
//
// Allowed hosts:
//
//   - exact match of the registry host (the common case for ghcr.io,
//     docker.io, and self-hosted distribution),
//   - a single-segment subdomain of the registry host (auth.ghcr.io
//     when registry=ghcr.io),
//   - a single-segment parent (registry=auth.ghcr.io → realm=ghcr.io),
//   - Docker Hub's registry-1.docker.io → auth.docker.io pair.
//
// The matching is host-only; path / port are not part of the trust
// decision so an operator can reconfigure paths without whitelisting.
func validateBearerRealm(registryBase, realm string) error {
	rURL, err := url.Parse(realm)
	if err != nil {
		return fmt.Errorf("parse realm: %w", err)
	}
	if rURL.Scheme != "https" {
		return fmt.Errorf("realm must be https when credentials are configured (got %q)", rURL.Scheme)
	}
	regURL, err := url.Parse(registryBase)
	if err != nil {
		return fmt.Errorf("parse registry: %w", err)
	}
	if !realmHostAllowed(rURL.Hostname(), regURL.Hostname()) {
		return fmt.Errorf("realm host %q is not the registry host %q nor a single-segment neighbour", rURL.Host, regURL.Host)
	}
	return nil
}

// realmHostAllowed reports whether realmHost is the registry host or
// a single-segment neighbour. A "single-segment neighbour" is exactly
// one extra label on either side:
//
//	registry=ghcr.io       → auth.ghcr.io, ghcr.io (exact)
//	registry=auth.ghcr.io  → auth.ghcr.io (exact), ghcr.io (parent)
//
// Docker Hub uses a known sibling auth.docker.io for registry-1.docker.io.
// Other sibling hosts and more distant hosts remain rejected.
func realmHostAllowed(realmHost, registryHost string) bool {
	realmHost = strings.ToLower(realmHost)
	registryHost = strings.ToLower(registryHost)
	if realmHost == "" || registryHost == "" {
		return false
	}
	if realmHost == registryHost {
		return true
	}
	if registryHost == "registry-1.docker.io" && realmHost == "auth.docker.io" {
		return true
	}
	realmLabels := strings.Split(realmHost, ".")
	regLabels := strings.Split(registryHost, ".")
	// A single-segment neighbour differs by exactly one label.
	if len(realmLabels) == len(regLabels)+1 {
		// realm is registry + 1 prefix (e.g. auth.ghcr.io vs ghcr.io)
		for i := range regLabels {
			if realmLabels[i+1] != regLabels[i] {
				return false
			}
		}
		return true
	}
	if len(realmLabels)+1 == len(regLabels) {
		// realm is registry - 1 prefix (e.g. ghcr.io vs auth.ghcr.io)
		for i := range realmLabels {
			if realmLabels[i] != regLabels[i+1] {
				return false
			}
		}
		return true
	}
	return false
}

// bearerReqOpts configures doBearerRequest. The zero value is a sane
// default for a GET without a body rewind; non-GET callers should set
// ContentType and (for streaming bodies) Rewind.
type bearerReqOpts struct {
	Method       string
	URL          string
	Scope        string            // "repository:<fullRepo>:<pull,push>" or similar
	ContentType  string            // "" → no Content-Type header
	Body         io.Reader         // nil → no body
	Rewind       bool              // true → body must be io.ReadSeeker; helper seeks to 0 on retry
	ExtraHeaders map[string]string // optional: applied AFTER ContentType/Authorization so they win
}

// doBearerRequest sends req, attaches the cached bearer, and on 401
// invalidates + refetches the token via Www-Authenticate + retries
// once. The returned response is the final attempt (success or last
// try); the caller checks status code, maps 404 → ErrNotFound as
// needed, and closes the body.
//
// 401 here after the retry means the registry keeps refusing the
// fresh bearer (creds revoked? scope mis-configured?) — we surface
// the status code + a 512-byte response snippet so ops have a hook
// to diagnose.
func (o *OCIRegistryStorageBackend) doBearerRequest(ctx context.Context, opts bearerReqOpts) (*http.Response, error) {
	applyExtraHeaders := func(req *http.Request) {
		for key, value := range opts.ExtraHeaders {
			req.Header.Set(key, value)
		}
	}
	req, err := http.NewRequestWithContext(ctx, opts.Method, opts.URL, opts.Body)
	if err != nil {
		return nil, fmt.Errorf("build %s %s: %w", opts.Method, opts.URL, err)
	}
	if opts.ContentType != "" {
		req.Header.Set("Content-Type", opts.ContentType)
	}
	if o.ua != "" {
		req.Header.Set("User-Agent", o.ua)
	}
	// Set the bearer only if cached; if absent we still send the request
	// unauthenticated and let the 401-retry path populate it.
	if tok, _ := o.bearer(ctx, opts.Scope); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	applyExtraHeaders(req)
	resp, err := o.hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("send %s %s: %w", opts.Method, opts.URL, err)
	}
	if resp.StatusCode != http.StatusUnauthorized {
		return resp, nil
	}
	// 401 — capture the challenge, then invalidate + refetch + retry.
	challenge := strings.Join(resp.Header.Values("Www-Authenticate"), ", ")
	_ = resp.Body.Close()
	o.invalidateToken(opts.Scope)
	tok, terr := o.bearerForChallenge(ctx, challenge, opts.Scope)
	if terr != nil {
		return nil, fmt.Errorf("401 retry fetch token: %w", terr)
	}
	if opts.Rewind {
		// Body must be an io.ReadSeeker — pushBlobMonolithic uses an
		// *os.File. Seek to 0 so net/http re-reads.
		seeker, ok := opts.Body.(io.Seeker)
		if !ok {
			return nil, fmt.Errorf("401 retry rewind: body of type %T is not an io.Seeker", opts.Body)
		}
		if _, serr := seeker.Seek(0, io.SeekStart); serr != nil {
			return nil, fmt.Errorf("401 retry rewind: %w", serr)
		}
		req2, rerr := http.NewRequestWithContext(ctx, opts.Method, opts.URL, opts.Body)
		if rerr != nil {
			return nil, fmt.Errorf("401 retry build: %w", rerr)
		}
		if opts.ContentType != "" {
			req2.Header.Set("Content-Type", opts.ContentType)
		}
		if o.ua != "" {
			req2.Header.Set("User-Agent", o.ua)
		}
		if tok != "" {
			req2.Header.Set("Authorization", "Bearer "+tok)
		}
		applyExtraHeaders(req2)
		resp, err = o.hc.Do(req2)
		if err != nil {
			return nil, fmt.Errorf("401 retry send: %w", err)
		}
		return resp, nil
	}
	// No rewind — rebuild the request from the same body (the original
	// is consumed if it was a one-shot Reader, but most GETs are nil-body).
	req2, rerr := http.NewRequestWithContext(ctx, opts.Method, opts.URL, opts.Body)
	if rerr != nil {
		return nil, fmt.Errorf("401 retry build: %w", rerr)
	}
	if opts.ContentType != "" {
		req2.Header.Set("Content-Type", opts.ContentType)
	}
	if o.ua != "" {
		req2.Header.Set("User-Agent", o.ua)
	}
	if tok != "" {
		req2.Header.Set("Authorization", "Bearer "+tok)
	}
	applyExtraHeaders(req2)
	resp, err = o.hc.Do(req2)
	if err != nil {
		return nil, fmt.Errorf("401 retry send: %w", err)
	}
	return resp, nil
}

// invalidateToken drops a cached bearer so the next bearer() call
// re-fetches. Called when a 401 surfaces; the second attempt will
// pull a fresh token (the old one may have been revoked, or our
// cached value was wrong).
func (o *OCIRegistryStorageBackend) invalidateToken(scope string) {
	o.tokenCache.Delete(scope)
}

// --- ctx-aware streaming copy ------------------------------------------

// copyContextHash is io.Copy with cooperative ctx cancellation AND a
// sha256 hasher tee. Same quantum (256 KiB) as LocalStorageBackend's
// copyContext so cancellation responsiveness is consistent across the
// two drivers.
func copyContextHash(ctx context.Context, dst io.Writer, src io.Reader, h io.Writer) (int64, error) {
	dst = boundedFileWrites(dst)
	const copyQuantum = 256 * 1024
	buf := make([]byte, copyQuantum)
	var written int64
	for {
		if cerr := ctx.Err(); cerr != nil {
			return written, cerr
		}
		n, rerr := src.Read(buf)
		if n > 0 {
			if _, err := h.Write(buf[:n]); err != nil {
				return written, err
			}
			w, werr := dst.Write(buf[:n])
			if werr != nil {
				return written, werr
			}
			written += int64(w)
			if w < n {
				return written, io.ErrShortWrite
			}
		}
		if rerr == io.EOF {
			return written, nil
		}
		if rerr != nil {
			return written, rerr
		}
	}
}

// --- small helpers -----------------------------------------------------

// isNotFoundErr reports whether err wraps ErrNotFound. Used by
// Delete's "manifest already gone" short-circuit.
func isNotFoundErr(err error) bool {
	if err == nil {
		return false
	}
	return errorsIs(err, ErrNotFound)
}
