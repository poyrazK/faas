package oci

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/wire"
)

// RegistryClient is a minimal OCI/Docker registry v2 client. It resolves a
// (possibly tag-only) reference to its content-addressable digest via the
// manifest endpoint, performing the anonymous Bearer-token dance public
// registries (Docker Hub, ghcr.io) require. It implements Puller.
//
// Scope (M6 groundwork): reference → digest resolution. Layer/config blob
// streaming for the app-layer build lands in a follow-up. Egress hardening
// (deny RFC1918 / metadata ranges, spec §11) is applied by injecting a
// policy-aware *http.Client via WithHTTPClient — this type does not itself
// enforce it.
type RegistryClient struct {
	hc     *http.Client
	scheme string // "https" in production; the test seam sets "http"
	host   string // "" = derive from the reference; tests pin an httptest host
	ua     string
	// pullSlots bounds concurrent registry request setup per client. A slot is
	// held through response headers, then released before the body is returned;
	// PullLayers can therefore expose arbitrarily many streaming layer readers
	// without deadlocking while it builds the result slice.
	pullSlots chan struct{}
	// pullRetries and pullRetryBase bound transient registry retries. Only
	// 429 and 5xx responses are retried; authentication and client errors keep
	// their existing immediate-failure semantics.
	pullRetries   int
	pullRetryBase time.Duration
	// blobCache is optional so existing callers and hermetic tests retain
	// the direct registry-streaming behaviour. Production imaged wires a
	// DiskBlobCache to make immutable config/layer blobs reusable across
	// deployments on the same compute node.
	blobCache BlobCache
	// blobGrants records "<registry>/<repository>@<digest>" keys this
	// process saw the registry serve to a pull, so a cached blob is read
	// only by pulls whose own repository holds it (confirmBlobInRepository).
	blobGrants sync.Map
	// timeout records an explicit WithTimeout request. It is applied once,
	// after every option has run, so the result no longer depends on the
	// order WithTimeout and WithHTTPClient were passed in.
	timeout time.Duration
	// blobHC streams blob bodies without hc's total deadline, which would
	// also bound reading the body and fail any layer that takes longer than
	// the timeout to download and extract. Its transport bounds the wait for
	// response headers; stallGuardBody bounds each body read; and
	// api.OCIBlobTransferMaxSeconds caps the whole transfer. Nil when hc's
	// transport cannot be cloned; blob requests then keep hc's deadline.
	blobHC *http.Client
	// stallTimeout is the longest one blob body read may wait for data.
	stallTimeout time.Duration
	// dockerHubMirrors serve anonymous Docker Hub pulls before Docker Hub
	// itself (WithDockerHubMirrors); onMirrorFallback hears each failure.
	dockerHubMirrors []string
	onMirrorFallback func(mirror string, err error)
	// ecrTokens caches ECR passwords exchanged for an IAM access key
	// (registryAuth); ecrAPIBase overrides the ECR API endpoint in tests.
	ecrTokens  sync.Map
	ecrAPIBase string
}

// compile-time assertion the client satisfies the puller seam imaged consumes.
var (
	_ Puller         = (*RegistryClient)(nil)
	_ ManifestPuller = (*RegistryClient)(nil)
	_ ImageResolver  = (*RegistryClient)(nil)
)

// Option configures a RegistryClient.
type Option func(*RegistryClient)

const (
	// DefaultPullConcurrency is the maximum number of registry request/response
	// header exchanges a client performs in parallel. It is deliberately
	// modest: one imaged process can serve many deployments, and each layer
	// response may remain open while BuildKit consumes it.
	DefaultPullConcurrency = 8
	// DefaultPullRetries is the number of retries after the initial request
	// for a transient registry response.
	DefaultPullRetries = 3
	// DefaultPullRetryBase is the first exponential backoff delay. The
	// backoff is capped by pullRetryMaxDelay below and always observes the
	// caller's context.
	DefaultPullRetryBase = 100 * time.Millisecond
	pullRetryMaxDelay    = 2 * time.Second
)

// WithPullConcurrency limits concurrent registry request setup performed by
// the client. Values <= 0 disable the limit, which is useful for narrowly
// scoped callers that already provide their own connection budget.
func WithPullConcurrency(max int) Option {
	return func(c *RegistryClient) {
		if max <= 0 {
			c.pullSlots = nil
			return
		}
		c.pullSlots = make(chan struct{}, max)
	}
}

// WithPullRetry configures bounded retries for transient registry responses.
// maxRetries counts attempts after the initial request. A non-positive base
// keeps DefaultPullRetryBase so callers cannot accidentally create a busy
// retry loop.
func WithPullRetry(maxRetries int, base time.Duration) Option {
	return func(c *RegistryClient) {
		if maxRetries < 0 {
			maxRetries = 0
		}
		if base <= 0 {
			base = DefaultPullRetryBase
		}
		c.pullRetries = maxRetries
		c.pullRetryBase = base
	}
}

// WithHTTPClient injects the HTTP client (timeouts, egress-policy transport).
func WithHTTPClient(hc *http.Client) Option {
	return func(c *RegistryClient) {
		if hc != nil {
			c.hc = hc
		}
	}
}

// WithTimeout overrides the per-request HTTP timeout. The default is
// api.OCIPullTimeoutSeconds (60s, ADR-021).
//
// Composition with WithHTTPClient is order-independent: the timeout is
// recorded here and applied once, after every option has run, so both of
//
//	NewRegistryClient(WithHTTPClient(myHC), WithTimeout(d))
//	NewRegistryClient(WithTimeout(d), WithHTTPClient(myHC))
//
// yield a client with deadline d. This was previously asymmetric — passing
// WithTimeout first lost the deadline entirely — and the asymmetry was
// documented rather than fixed. See resolveHTTPClient.
//
// The caller's client is never mutated; the deadline lands on a clone.
func WithTimeout(d time.Duration) Option {
	return func(c *RegistryClient) {
		if d <= 0 {
			return
		}
		c.timeout = d
	}
}

// WithEndpoint pins the scheme and API host for every request, bypassing the
// per-reference host derivation. Used by tests to point at an httptest server;
// not for production use.
func WithEndpoint(scheme, host string) Option {
	return func(c *RegistryClient) {
		c.scheme = scheme
		c.host = host
	}
}

// WithBlobCache attaches a content-addressed OCI blob cache. Cache keys are
// digests, so private-registry credentials are used only on a miss and are
// never persisted or included in the key.
func WithBlobCache(cache BlobCache) Option {
	return func(c *RegistryClient) {
		c.blobCache = cache
	}
}

// NewRegistryClient builds a client with sensible defaults (HTTPS,
// api.OCIPullTimeoutSeconds timeout — currently 60s). Tests that need a
// shorter deadline can pass WithTimeout; production passes
// WithHTTPClient(NewEgressHTTPClient()) for the §11 egress guard.
func NewRegistryClient(opts ...Option) *RegistryClient {
	c := &RegistryClient{
		scheme:        "https",
		ua:            "faas-imaged/1 (+https://" + wire.PlatformHost + ")",
		pullSlots:     make(chan struct{}, DefaultPullConcurrency),
		pullRetries:   DefaultPullRetries,
		pullRetryBase: DefaultPullRetryBase,
	}
	for _, o := range opts {
		o(c)
	}
	c.resolveHTTPClient()
	return c
}

// resolveHTTPClient settles the HTTP client and its deadline after every
// option has run.
//
// A caller-supplied client is cloned rather than used directly: the deadline
// is written onto the clone, so passing one shared *http.Client to two
// RegistryClients with different timeouts no longer has the second silently
// retune the first.
//
// The deadline resolution is deliberately total — every path assigns one.
// Before this, WithHTTPClient replaced the whole client including the
// constructor's default Timeout, so NewRegistryClient(WithHTTPClient(hc))
// with no WithTimeout produced a client with NO deadline at all. oci's own
// NewEgressHTTPClient returns exactly such a client, and that combination is
// reachable from the CLI.
func (c *RegistryClient) resolveHTTPClient() {
	if c.hc == nil {
		c.hc = &http.Client{}
	} else {
		clone := *c.hc
		c.hc = &clone
	}
	switch {
	case c.timeout > 0:
		// An explicit WithTimeout wins regardless of option order.
		c.hc.Timeout = c.timeout
	case c.hc.Timeout == 0:
		// Never leave a registry client without a deadline.
		c.hc.Timeout = time.Duration(api.OCIPullTimeoutSeconds) * time.Second
	}
	transport := c.hc.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	if base, ok := transport.(*http.Transport); ok {
		clone := base.Clone()
		// Retain at least one idle socket per parallel setup slot. Active
		// blob bodies have a separate stall budget and may outlive these slots.
		clone.MaxIdleConnsPerHost = max(clone.MaxIdleConnsPerHost, cap(c.pullSlots))
		clone.MaxIdleConns = max(clone.MaxIdleConns, clone.MaxIdleConnsPerHost)
		c.hc.Transport = clone
	}
	c.stallTimeout = c.hc.Timeout
	c.blobHC = blobClient(c.hc)
}

// blobClient derives the blob-streaming client from hc: no total deadline,
// with hc's timeout applied to the TLS handshake and the response headers.
// It returns nil for a transport it cannot clone.
func blobClient(hc *http.Client) *http.Client {
	var tr *http.Transport
	switch t := hc.Transport.(type) {
	case nil:
		base, ok := http.DefaultTransport.(*http.Transport)
		if !ok {
			return nil
		}
		tr = base.Clone()
	case *http.Transport:
		tr = t.Clone()
	default:
		return nil
	}
	if tr.ResponseHeaderTimeout <= 0 || tr.ResponseHeaderTimeout > hc.Timeout {
		tr.ResponseHeaderTimeout = hc.Timeout
	}
	if tr.TLSHandshakeTimeout <= 0 || tr.TLSHandshakeTimeout > hc.Timeout {
		tr.TLSHandshakeTimeout = hc.Timeout
	}
	clone := *hc
	clone.Transport = tr
	clone.Timeout = 0
	return &clone
}

// manifestAccept lists the manifest media types we can resolve a digest from.
var manifestAccept = strings.Join([]string{
	"application/vnd.oci.image.manifest.v1+json",
	"application/vnd.docker.distribution.manifest.v2+json",
	"application/vnd.oci.image.index.v1+json",
	"application/vnd.docker.distribution.manifest.list.v2+json",
}, ", ")

// imageManifestMediaTypes identifies executable manifests. Indexes are resolved
// to a compatible Linux/amd64 child before reading config or layers.
var imageManifestMediaTypes = []string{
	"application/vnd.oci.image.manifest.v1+json",
	"application/vnd.docker.distribution.manifest.v2+json",
}

// PullDigest resolves ref to its canonical digest. A digest-pinned reference is
// confirmed to exist; a tag reference is resolved to the digest the registry
// currently serves. Satisfies Puller.
func (c *RegistryClient) PullDigest(ctx context.Context, ref string) (string, error) {
	return c.PullDigestWithAuth(ctx, ref, nil)
}

// PullDigestWithAuth is the AuthPuller variant (issue #461 / ADR-062).
// Pass `auth == nil` for the anonymous path.
func (c *RegistryClient) PullDigestWithAuth(ctx context.Context, ref string, auth *BasicAuth) (string, error) {
	r, err := ParseReference(ref)
	if err != nil {
		return "", err
	}
	return pullFrom(ctx, c, r, auth, func(at Reference, auth *BasicAuth) (string, error) {
		return c.resolveDigestWithAuth(ctx, at, auth)
	})
}

// imageManifest is the subset of an OCI / Docker image manifest we consume.
// We accept both v1 (OCI) and v2 (Docker) shapes; their JSON differs only in
// naming. References and configs are content-addressable by digest.
type imageManifest struct {
	SchemaVersion int    `json:"schemaVersion"`
	MediaType     string `json:"mediaType"`
	Config        struct {
		MediaType string `json:"mediaType"`
		Digest    string `json:"digest"`
		Size      int64  `json:"size"`
	} `json:"config"`
	Layers []struct {
		MediaType string `json:"mediaType"`
		Digest    string `json:"digest"`
		Size      int64  `json:"size"`
	} `json:"layers"`
}

// PullImageConfig fetches only the manifest + image-config blob (no layer
// streaming) for a digest-pinned reference and returns the parsed
// ImageConfig. This is the cheap fail-fast path: imaged calls it BEFORE
// PullLayers so a manifest that cannot become a valid AppManifest (e.g. no
// Cmd) is rejected without burning bandwidth on every layer blob (review
// issue #6: a no-Cmd image was previously fetching dozens of MB before
// imaged's manifest validation even ran).
func (c *RegistryClient) PullImageConfig(ctx context.Context, ref string) (ImageConfig, error) {
	return c.PullImageConfigWithAuth(ctx, ref, nil)
}

// PullImageConfigWithAuth is the AuthPuller variant (issue #461 /
// ADR-062). Pass `auth == nil` for the anonymous path.
func (c *RegistryClient) PullImageConfigWithAuth(ctx context.Context, ref string, auth *BasicAuth) (ImageConfig, error) {
	r, err := ParseReference(ref)
	if err != nil {
		return ImageConfig{}, err
	}
	return pullFrom(ctx, c, r, auth, func(at Reference, auth *BasicAuth) (ImageConfig, error) {
		return c.pullImageConfig(ctx, at, auth)
	})
}

func (c *RegistryClient) pullImageConfig(ctx context.Context, r Reference, auth *BasicAuth) (ImageConfig, error) {
	m, _, err := c.fetchManifestWithAuth(ctx, r, auth)
	if err != nil {
		return ImageConfig{}, err
	}
	if m.Config.Digest == "" {
		return ImageConfig{}, fmt.Errorf("oci: %s manifest has no config descriptor", r.String())
	}
	cfgBytes, err := c.fetchBlobWithAuth(ctx, r, m.Config.Digest, auth)
	if err != nil {
		return ImageConfig{}, fmt.Errorf("oci: fetch image config %s: %w", r.String(), err)
	}
	cfg, err := parseImageConfig(cfgBytes)
	if err != nil {
		return ImageConfig{}, fmt.Errorf("oci: parse image config %s: %w", r.String(), err)
	}
	return cfg, nil
}

// PullLayers fetches the manifest, image-config blob, and every layer blob
// for a digest-pinned reference, returning them as gzip-compressed ReadClosers
// (bottom-to-top, the order rootfs.Builder expects). The caller closes each
// ReadCloser individually; an error return does NOT require closing them
// (the registry connections are already cleaned up by then).
//
// Layer blobs are streamed, not buffered — large app layers never fit in
// memory, and the build pipeline applies each layer directly into a staging
// tree as it arrives. Every returned layer reader verifies its bytes against
// the manifest descriptor digest when it reaches EOF.
//
// Note: imaged calls PullImageConfig first (cheap, fail-fast validation
// before any layer blob fetches), then PullLayers. The result.Config is the
// same parsed ImageConfig; the second config-blob GET is bounded (≤1 MiB)
// and pays for a stable, self-contained PullLayers interface that doesn't
// require the caller to thread an image config through.
func (c *RegistryClient) PullLayers(ctx context.Context, ref string) (PullLayersResult, error) {
	return c.PullLayersWithAuth(ctx, ref, nil)
}

// PullLayersWithAuth is the AuthPuller variant (issue #461 / ADR-062).
// Pass `auth == nil` for the anonymous path.
func (c *RegistryClient) PullLayersWithAuth(ctx context.Context, ref string, auth *BasicAuth) (PullLayersResult, error) {
	r, err := ParseReference(ref)
	if err != nil {
		return PullLayersResult{}, err
	}
	return pullFrom(ctx, c, r, auth, func(at Reference, auth *BasicAuth) (PullLayersResult, error) {
		return c.pullLayers(ctx, at, auth)
	})
}

func (c *RegistryClient) pullLayers(ctx context.Context, r Reference, auth *BasicAuth) (PullLayersResult, error) {
	m, manifestBytes, err := c.fetchManifestWithAuth(ctx, r, auth)
	if err != nil {
		return PullLayersResult{}, err
	}
	if m.Config.Digest == "" {
		return PullLayersResult{}, fmt.Errorf("oci: %s manifest has no config descriptor", r.String())
	}
	cfgBytes, err := c.fetchBlobWithAuth(ctx, r, m.Config.Digest, auth)
	if err != nil {
		return PullLayersResult{}, fmt.Errorf("oci: fetch image config %s: %w", r.String(), err)
	}
	cfg, err := parseImageConfig(cfgBytes)
	if err != nil {
		return PullLayersResult{}, fmt.Errorf("oci: parse image config %s: %w", r.String(), err)
	}

	// Open each layer as a streaming ReadCloser. We do NOT eagerly read.
	layers := make([]io.ReadCloser, 0, len(m.Layers))
	for i, layer := range m.Layers {
		rc, err := c.fetchBlobStreamWithAuth(ctx, r, layer.Digest, auth)
		if err != nil {
			// Close any we already opened so a partial result doesn't leak.
			for _, l := range layers {
				_ = l.Close()
			}
			return PullLayersResult{}, fmt.Errorf("oci: fetch layer %d (%s) of %s: %w", i, layer.Digest, r.String(), err)
		}
		layers = append(layers, rc)
	}

	// The manifest digest is sha256(content) of the manifest body bytes — not
	// the layer blobs, which would be wildly different sizes per arch.
	sum := sha256.Sum256(manifestBytes)
	digest := digestAlgo + hex.EncodeToString(sum[:])

	return PullLayersResult{Layers: layers, Config: cfg, Digest: digest}, nil
}

// fetchManifestWithAuth performs the GET on a manifest URL and parses it.
// Returns (imageManifest, raw manifest body bytes, err). Shared by
// PullImageConfig (cheap path) and PullLayers (full path), so the two can't
// drift in manifest-acceptance rules. The `auth` value is forwarded to the
// realm endpoint on a 401 challenge (issue #461 / ADR-062).
func (c *RegistryClient) fetchManifestWithAuth(ctx context.Context, r Reference, auth *BasicAuth) (imageManifest, []byte, error) {
	resolved, err := c.resolveImageManifest(ctx, r, auth)
	return resolved.manifest, resolved.body, err
}

// isImageManifest reports whether the manifest is a single-arch image
// manifest (as opposed to an index / manifest-list).
func isImageManifest(contentType, mediaType string) bool {
	resolved := imageMediaType(contentType, mediaType)
	for _, mt := range imageManifestMediaTypes {
		if resolved == mt {
			return true
		}
	}
	return false
}

// parseImageConfig decodes the OCI/Docker image config blob and projects
// onto the consumer-facing ImageConfig.
//
// Behaviour (ADR-136 §Decision 1-2):
//   - Both flat (Docker v2) and nested-`config` (OCI image-config)
//     envelopes are accepted; flat wins when both are present.
//   - Env flattening uses envSliceToMap (image.go), which preserves
//     `=VALUE`-style keys and treats bare entries as key="" — fixing
//     the byte-walk that previously dropped them silently.
//
// Unrecognised fields are ignored — the schema is large and we want to
// be resilient to additions upstream. New OCI fields are added to
// rawConfig in oci.go, not here — single decoder per ADR-136.
func parseImageConfig(b []byte) (ImageConfig, error) {
	raw, err := decodeRaw(bytes.NewReader(b))
	if err != nil {
		return ImageConfig{}, err
	}
	// Validate rootfs.type — both parsers must reject unsupported rootfs.
	// (parseImageConfig doesn't surface DiffIDs today, but it shares the
	// decoder; an image config that ParseConfig rejects here is rejected
	// here too.)
	if err := raw.validate(); err != nil {
		return ImageConfig{}, err
	}
	f := raw.resolved()
	var volumes map[string]struct{}
	if raw.Config != nil {
		volumes = raw.Config.Volumes
	}
	return ImageConfig{
		OS:                    raw.OS,
		Architecture:          raw.Architecture,
		Variant:               raw.Variant,
		Volumes:               volumes,
		Entrypoint:            f.Entrypoint,
		Cmd:                   f.Cmd,
		Env:                   envSliceToMap(f.Env),
		WorkingDir:            f.WorkingDir,
		User:                  f.User,
		Healthcheck:           healthcheckFromRaw(raw.resolvedHealthcheck()),
		StopSignal:            raw.resolvedStopSignal(),
		SecretReloadSignal:    raw.resolvedSecretReloadSignal(),
		SecretReloadReadiness: raw.resolvedSecretReloadReadiness(),
		StopGracePeriodS:      stopGraceFromRaw(raw),
		ExposedPorts:          clonePortSet(f.ExposedPorts),
	}, nil
}

// fetchManifestJSONWithAuth is the AuthPuller variant (issue #461 /
// ADR-062). `auth == nil` is the anonymous path; a non-nil auth is
// forwarded to the realm endpoint on a 401 challenge. Existing
// callers that don't thread auth continue to work via the
// nil-delegating wrapper above.
func (c *RegistryClient) fetchManifestJSONWithAuth(ctx context.Context, url string, auth *BasicAuth) ([]byte, string, error) {
	return c.fetchManifestJSONWithAuthLimit(ctx, url, auth, api.OCIManifestMaxBytes)
}

func (c *RegistryClient) fetchManifestJSONWithAuthLimit(ctx context.Context, url string, auth *BasicAuth, maxBytes int64) ([]byte, string, error) {
	ctx = withProxy(ctx, auth)
	resp, err := c.getManifest(ctx, url, "")
	if err != nil {
		return nil, "", err
	}
	if resp.StatusCode == http.StatusUnauthorized {
		challenges := resp.Header.Values("Www-Authenticate")
		_ = resp.Body.Close()
		authz, err := c.authorization(ctx, challenges, auth)
		if err != nil {
			return nil, "", err
		}
		resp, err = c.getManifest(ctx, url, authz)
		if err != nil {
			return nil, "", err
		}
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		if resp.StatusCode == http.StatusNotFound {
			return nil, "", fmt.Errorf("%w: registry returned 404", ErrImageNotFound)
		}
		return nil, "", &RegistryStatusError{Status: resp.StatusCode,
			Msg: fmt.Sprintf("oci: manifest returned %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, "", fmt.Errorf("oci: read manifest: %w", err)
	}
	if int64(len(body)) > maxBytes {
		return nil, "", fmt.Errorf("%w: manifest exceeds size limit", ErrImageManifestInvalid)
	}
	return body, resp.Header.Get("Content-Type"), nil
}

// fetchBlobWithAuth fetches a blob by digest and returns its full body. Used
// for the small image-config blob (manifests cap at 8 MiB; configs are
// usually < 64 KiB).
func (c *RegistryClient) fetchBlobWithAuth(ctx context.Context, r Reference, digest string, auth *BasicAuth) ([]byte, error) {
	_, rc, err := c.openBlobWithAuth(ctx, r, digest, auth)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()
	body, err := io.ReadAll(io.LimitReader(rc, api.OCIConfigMaxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > api.OCIConfigMaxBytes {
		return nil, fmt.Errorf("%w: config exceeds size limit", ErrImageManifestInvalid)
	}
	return body, nil
}

// fetchBlobStreamWithAuth opens a blob as a streaming ReadCloser. The caller
// is responsible for closing it; the body is not buffered.
func (c *RegistryClient) fetchBlobStreamWithAuth(ctx context.Context, r Reference, digest string, auth *BasicAuth) (io.ReadCloser, error) {
	_, body, err := c.openBlobWithAuth(ctx, r, digest, auth)
	if err != nil {
		return nil, err
	}
	return body, nil
}

// openBlobWithAuth is the AuthPuller variant. The `auth` value is
// forwarded to the realm endpoint on a 401 challenge (issue #461).
func (c *RegistryClient) openBlobWithAuth(ctx context.Context, r Reference, digest string, auth *BasicAuth) (string, io.ReadCloser, error) {
	if c.blobCache == nil {
		contentType, body, err := c.openBlobNetworkWithAuth(ctx, r, digest, auth)
		if err != nil {
			return "", nil, err
		}
		return contentType, newVerifyingBlob(body, digest), nil
	}
	// The cache is keyed by digest alone, so a pull must show its own
	// repository holds the blob before reading a copy another pull fetched.
	grant := c.baseURL(r) + "/" + r.Repository + "@" + digest
	if _, ok := c.blobGrants.Load(grant); !ok {
		if err := c.confirmBlobInRepository(ctx, r, digest, auth); err != nil {
			return "", nil, err
		}
		c.blobGrants.Store(grant, struct{}{})
	}
	fetch := func(fetchCtx context.Context) (io.ReadCloser, error) {
		_, body, err := c.openBlobNetworkWithAuth(fetchCtx, r, digest, auth)
		return body, err
	}
	// The HEAD above proves nothing against a registry the requester runs:
	// it can answer 200 for any digest. So bytes pulled with credentials
	// stay under this registry and repository and never enter the shared
	// pool another tenant's manifest could name (H77). Only anonymous pulls
	// fill the shared pool.
	var rc io.ReadCloser
	var err error
	if auth.credentialed() {
		rc, err = c.blobCache.OpenScoped(ctx, c.baseURL(r)+"/"+r.Repository, digest, fetch)
	} else {
		rc, err = c.blobCache.Open(ctx, digest, fetch)
	}
	if err != nil {
		return "", nil, err
	}
	// The content type is advisory and no caller consumes it. Returning an
	// empty value for cached readers keeps the cache seam independent of HTTP.
	return "", newVerifyingBlob(rc, digest), nil
}

// confirmBlobInRepository asks the registry, as this pull, whether r's
// repository serves digest. The blob cache shares bytes by digest across
// every pull on the node; without this a tenant who learned another
// tenant's private layer digests could list them in a manifest of its own
// repository and read them from the cache, never authenticating to the
// registry that holds them. A redirect counts as served: registries hand
// blobs to storage URLs that are often signed for GET only, so it is not
// followed.
func (c *RegistryClient) confirmBlobInRepository(ctx context.Context, r Reference, digest string, auth *BasicAuth) error {
	ctx = withProxy(ctx, auth)
	url := c.baseURL(r) + "/v2/" + r.Repository + "/blobs/" + digest
	hc := *c.hc
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	probe := func(method, authz string) (int, http.Header, error) {
		req, err := http.NewRequestWithContext(ctx, method, url, nil)
		if err != nil {
			return 0, nil, fmt.Errorf("oci: build blob check: %w", err)
		}
		req.Header.Set("User-Agent", c.ua)
		if authz != "" {
			req.Header.Set("Authorization", authz)
		}
		resp, err := c.doPullRequestWith(ctx, &hc, req)
		if err != nil {
			return 0, nil, fmt.Errorf("oci: check blob: %w", err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode, resp.Header, nil
	}
	status, header, err := probe(http.MethodHead, "")
	if err != nil {
		return err
	}
	authz := ""
	if status == http.StatusUnauthorized {
		if authz, err = c.authorization(ctx, header.Values("Www-Authenticate"), auth); err != nil {
			return err
		}
		if status, _, err = probe(http.MethodHead, authz); err != nil {
			return err
		}
	}
	// Some registries refuse HEAD on blobs while serving GET: public.ecr.aws
	// answers an authorized HEAD with 401 and the same GET with a 307 to its
	// CDN, so every public ECR image failed admission (2026-11-15 agent
	// eval). Ask again with a GET; the redirect is not followed and the body
	// is closed unread.
	if status == http.StatusUnauthorized || status == http.StatusMethodNotAllowed {
		if status, _, err = probe(http.MethodGet, authz); err != nil {
			return err
		}
	}
	switch {
	case status == http.StatusOK || status >= 300 && status < 400:
		return nil
	case status == http.StatusNotFound || status == http.StatusUnauthorized || status == http.StatusForbidden:
		return fmt.Errorf("%w: blob %s is not served by %s (%d)", ErrImageNotFound, digest, r.Repository, status)
	default:
		return fmt.Errorf("oci: check blob %s returned %d", digest, status)
	}
}

func (c *RegistryClient) openBlobNetworkWithAuth(ctx context.Context, r Reference, digest string, auth *BasicAuth) (string, io.ReadCloser, error) {
	ctx = withProxy(ctx, auth)
	url := c.baseURL(r) + "/v2/" + r.Repository + "/blobs/" + digest
	resp, err := c.getBlob(ctx, url, "")
	if err != nil {
		return "", nil, err
	}
	if resp.StatusCode == http.StatusUnauthorized {
		challenges := resp.Header.Values("Www-Authenticate")
		_ = resp.Body.Close()
		authz, err := c.authorization(ctx, challenges, auth)
		if err != nil {
			return "", nil, err
		}
		resp, err = c.getBlob(ctx, url, authz)
		if err != nil {
			return "", nil, err
		}
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		_ = resp.Body.Close()
		return "", nil, fmt.Errorf("oci: blob %s returned %d: %s", digest, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return resp.Header.Get("Content-Type"), resp.Body, nil
}

func (c *RegistryClient) getBlob(ctx context.Context, url, authz string) (*http.Response, error) {
	if c.blobHC == nil {
		return c.getBlobWith(ctx, c.hc, url, authz)
	}
	stallCtx, stall := context.WithCancelCause(ctx)
	transferCtx, cancelTransfer := context.WithTimeoutCause(stallCtx,
		time.Duration(api.OCIBlobTransferMaxSeconds)*time.Second, errBlobTransferTimeout)
	release := func() {
		cancelTransfer()
		stall(nil)
	}
	resp, err := c.getBlobWith(transferCtx, c.blobHC, url, authz)
	if err != nil {
		release()
		return nil, err
	}
	resp.Body = newStallGuard(resp.Body, transferCtx, c.stallTimeout, stall, release)
	return resp, nil
}

func (c *RegistryClient) getBlobWith(ctx context.Context, hc *http.Client, url, authz string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("oci: build blob request: %w", err)
	}
	req.Header.Set("User-Agent", c.ua)
	if authz != "" {
		req.Header.Set("Authorization", authz)
	}
	resp, err := c.doPullRequestWith(ctx, hc, req)
	if err != nil {
		return nil, fmt.Errorf("oci: fetch blob: %w", err)
	}
	return resp, nil
}

func (c *RegistryClient) baseURL(r Reference) string {
	host := c.host
	if host == "" {
		host = r.APIHost()
	}
	return c.scheme + "://" + host
}

// resolveDigestWithAuth resolves r to its manifest digest. `auth == nil` is
// the anonymous path (issue #461 / ADR-062).
func (c *RegistryClient) resolveDigestWithAuth(ctx context.Context, r Reference, auth *BasicAuth) (string, error) {
	ctx = withProxy(ctx, auth)
	if r.Digest != "" {
		body, _, err := c.fetchManifestJSONWithAuth(ctx, c.baseURL(r)+"/v2/"+r.Repository+"/manifests/"+r.Digest, auth)
		if err != nil {
			return "", err
		}
		if imageContentDigest(body) != r.Digest {
			return "", fmt.Errorf("%w: manifest content does not match requested digest", ErrImageManifestInvalid)
		}
		return r.Digest, nil
	}
	url := c.baseURL(r) + "/v2/" + r.Repository + "/manifests/" + r.ManifestRef()

	resp, err := c.getManifest(ctx, url, "")
	if err != nil {
		return "", err
	}
	// A 401 carries the token challenge: fetch a bearer token and retry once.
	if resp.StatusCode == http.StatusUnauthorized {
		challenges := resp.Header.Values("Www-Authenticate")
		_ = resp.Body.Close()
		authz, err := c.authorization(ctx, challenges, auth)
		if err != nil {
			return "", err
		}
		if resp, err = c.getManifest(ctx, url, authz); err != nil {
			return "", err
		}
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		msg := fmt.Sprintf("oci: manifest %s: registry returned %d: %s",
			r.String(), resp.StatusCode, strings.TrimSpace(string(body)))
		// ADR-021: lift the 404 (image-not-found) failure mode to a
		// sentinel that pkg/api.SentinelToCode maps to the RFC 7807
		// CodeImageNotFound so the customer / dashboard can branch on
		// a stable string. Other non-200 statuses (5xx, 401-after-
		// retry, 403) keep their free-text surface — those are not
		// the three puller-side failure modes this ADR closes.
		if resp.StatusCode == http.StatusNotFound {
			return "", fmt.Errorf("%w: %s", ErrImageNotFound, msg)
		}
		return "", &RegistryStatusError{Status: resp.StatusCode, Msg: msg}
	}

	// Prefer the registry's content digest header; fall back to hashing the
	// manifest body ourselves (some registries omit it).
	if dg := resp.Header.Get("Docker-Content-Digest"); dg != "" {
		if err := validateDigest(dg); err != nil {
			return "", fmt.Errorf("oci: %s returned malformed Docker-Content-Digest: %w", r.String(), err)
		}
		return dg, nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20)) // manifests are tiny; cap at 8 MiB
	if err != nil {
		return "", fmt.Errorf("oci: read manifest %s: %w", r.String(), err)
	}
	sum := sha256.Sum256(body)
	return digestAlgo + hex.EncodeToString(sum[:]), nil
}

func (c *RegistryClient) getManifest(ctx context.Context, url, authz string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("oci: build manifest request: %w", err)
	}
	req.Header.Set("Accept", manifestAccept)
	req.Header.Set("User-Agent", c.ua)
	if authz != "" {
		req.Header.Set("Authorization", authz)
	}
	resp, err := c.doPullRequest(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("oci: fetch manifest: %w", err)
	}
	return resp, nil
}

// doPullRequest executes one registry GET under the client's concurrency
// budget and retries only transient upstream responses. The slot covers the
// request/response-header exchange. It is released before returning a body so
// PullLayers can open every layer stream before the caller starts consuming
// them; holding slots until Close would deadlock images with more layers than
// the configured concurrency.
func (c *RegistryClient) doPullRequest(ctx context.Context, req *http.Request) (*http.Response, error) {
	if c == nil {
		return nil, errors.New("oci: registry client is not initialized")
	}
	return c.doPullRequestWith(ctx, c.hc, req)
}

func (c *RegistryClient) doPullRequestWith(ctx context.Context, hc *http.Client, req *http.Request) (*http.Response, error) {
	if c == nil || hc == nil {
		return nil, errors.New("oci: registry client is not initialized")
	}
	if rt, ok := ctx.Value(proxyTransportKey{}).(http.RoundTripper); ok {
		// ADR-20261110210000 slice 3j: the proxy holds the credential,
		// follows the registry's redirects and answers its challenges.
		hc = &http.Client{Transport: rt, CheckRedirect: hc.CheckRedirect}
	}
	for attempt := 0; ; attempt++ {
		if err := c.acquirePullSlot(ctx); err != nil {
			return nil, err
		}
		resp, err := hc.Do(req.Clone(ctx))
		if err != nil {
			c.releasePullSlot()
			if attempt >= c.pullRetries || !retryablePullError(err) {
				return nil, err
			}
			if err := c.waitPullRetry(ctx, attempt); err != nil {
				return nil, err
			}
			continue
		}
		if retryablePullStatus(resp.StatusCode) && attempt < c.pullRetries {
			if resp.Body != nil {
				_, _ = io.CopyN(io.Discard, resp.Body, 512)
				_ = resp.Body.Close()
			}
			c.releasePullSlot()
			if err := c.waitPullRetry(ctx, attempt); err != nil {
				return nil, err
			}
			continue
		}
		c.releasePullSlot()
		return resp, nil
	}
}

func (c *RegistryClient) acquirePullSlot(ctx context.Context) error {
	if c.pullSlots == nil {
		return nil
	}
	select {
	case c.pullSlots <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *RegistryClient) releasePullSlot() {
	if c.pullSlots == nil {
		return
	}
	<-c.pullSlots
}

func (c *RegistryClient) waitPullRetry(ctx context.Context, attempt int) error {
	delay := c.pullRetryBase
	if delay <= 0 {
		delay = DefaultPullRetryBase
	}
	for i := 0; i < attempt; i++ {
		if delay >= pullRetryMaxDelay/2 {
			delay = pullRetryMaxDelay
			break
		}
		delay *= 2
	}
	if delay > pullRetryMaxDelay {
		delay = pullRetryMaxDelay
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func retryablePullStatus(status int) bool {
	return status == http.StatusTooManyRequests || (status >= 500 && status < 600)
}

// Transport errors are usually connection resets or temporary upstream
// failures. Retry them within the same bounded budget, but leave context
// cancellation and deadline errors to the caller immediately.
func retryablePullError(err error) bool {
	return err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded)
}

// fetchToken performs the anonymous Bearer-token GET the WWW-Authenticate
// challenge points at (realm?service=&scope=). Public pulls need no
// credentials. The challenge-parse + token-fetch plumbing lives in auth.go
// so pkg/storage.OCIRegistryStorageBackend (issue #96 slice 2) can reuse
// it with optional Basic creds for private push.
//
// Pass `auth == nil` for the anonymous path; pass a *BasicAuth to send
// the customer's sealed registry credential over the realm endpoint
// (issue #461 / ADR-062). FetchToken already handles nil safely; the
// returned error is scrubbed of any Authorization header so the
// underlying Basic Auth value cannot leak through slog / RFC 7807
// error surfaces.
// authorization answers a 401 with the Authorization value to retry with. A
// Bearer challenge gets a token from its realm. A registry that offers only
// Basic, as Amazon ECR and htpasswd registries do, gets the pull's credential
// directly, over HTTPS only (ADR-20261025124445). An anonymous pull has
// nothing to answer Basic with and fails as before.
func (c *RegistryClient) authorization(ctx context.Context, challenges []string, auth *BasicAuth) (string, error) {
	if auth.Proxied() {
		return "", errProxyUnauthorized
	}
	header := strings.Join(challenges, ", ")
	ch := parseChallenge(header)
	if ch.realm == "" && auth != nil && auth.Username != "" && challengeOffersBasic(header) {
		if c.scheme != "https" {
			return "", errors.New("oci: registry must use https to receive credentials")
		}
		return "Basic " + base64.StdEncoding.EncodeToString([]byte(auth.Username+":"+auth.Password)), nil
	}
	token, err := c.fetchToken(ctx, ch, auth)
	if err != nil {
		return "", err
	}
	return "Bearer " + token, nil
}

func (c *RegistryClient) fetchToken(ctx context.Context, ch authChallenge, auth *BasicAuth) (string, error) {
	challenge := newAuthChallenge(ch)
	if auth != nil && c.scheme == "https" {
		// The registry chooses the realm. Never let it downgrade the
		// customer's Basic credential to a cleartext request.
		if realm, err := url.Parse(challenge.Realm()); err != nil || !strings.EqualFold(realm.Scheme, "https") {
			return "", errors.New("oci: registry token realm must use https to receive credentials")
		}
	}
	tok, err := FetchToken(ctx, c.hc, c.ua, challenge, auth)
	if err != nil {
		return "", scrubAuthFromError(err, auth)
	}
	return tok.AccessToken, nil
}

// scrubAuthFromError strips the customer's Basic Auth username + password
// (and the base64-encoded composite) from any error string the realm
// endpoint or its response chain might echo back. The realm endpoint
// SHOULD NOT echo the Authorization header in its 4xx body, but a
// defence-in-depth scrub here closes the leak path the slog stack
// would otherwise walk.
//
// The replacement is "REDACTED" so logs that survive to disk are
// unambiguously scrubbed — a future forensics sweep can grep for the
// literal substring without reconstructing the original secret.
//
// Idempotent: a second call on an already-scrubbed error is a no-op.
func scrubAuthFromError(err error, auth *BasicAuth) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	scrubbed := msg
	if auth != nil {
		if auth.Username != "" {
			scrubbed = strings.ReplaceAll(scrubbed, auth.Username, "REDACTED")
		}
		if auth.Password != "" {
			scrubbed = strings.ReplaceAll(scrubbed, auth.Password, "REDACTED")
		}
		// Replace the base64-encoded "Basic <creds>" composite as well.
		// base64.StdEncoding.EncodeToString of "<username>:<password>"
		// is the form sent on the wire; some servers echo it back.
		if comp := base64.StdEncoding.EncodeToString([]byte(auth.Username + ":" + auth.Password)); comp != "" {
			scrubbed = strings.ReplaceAll(scrubbed, comp, "REDACTED")
		}
	}
	// Strip any literal "Authorization: Basic <...>" or "Bearer <...>"
	// substrings regardless of whether we have an auth to scrub —
	// registry-returned bodies occasionally echo challenge headers.
	scrubbed = authHeaderRe.ReplaceAllString(scrubbed, "Authorization: REDACTED")
	if scrubbed == msg {
		return err
	}
	return errors.New(scrubbed)
}

var authHeaderRe = regexp.MustCompile(`(?i)(authorization\s*:\s*)(basic|bearer)\s+[A-Za-z0-9+/=._-]+`)

// ParseImageConfig reads an image config document (the JSON a registry
// serves as the config blob, or the same shape rebuilt from a local Docker
// image) with the single decoder registry pulls use.
func ParseImageConfig(b []byte) (ImageConfig, error) {
	return parseImageConfig(b)
}
