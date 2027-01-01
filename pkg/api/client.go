// Package api is the one-box FaaS platform's wire contract. It holds:
//   - DTOs for every v1 REST request/response (this file + dto.go)
//   - RFC 7807 Problem envelope and error constructors (errors.go)
//   - The typed Go SDK clients use against apid (Client below)
//
// Client is the public SDK surface. New customers should:
//
//	c := api.NewClient("https://api.example.com", os.Getenv("FAAS_TOKEN"))
//	app, err := c.GetApp(ctx, "hello-world")
//	apps, err := c.ListApps(ctx)
//
// All methods are safe for concurrent use; the underlying HTTP
// transport is shared and the only mutable state is via the per-call
// context. Conventions:
//
//   - Auth — every method sends Authorization: Bearer <token> when the
//     Client was constructed with a non-empty token. Tokenless clients
//     are useful for the anonymous device-code flow only (MintCliAuthCode,
//     ExchangeCliAuthCode).
//
//   - Idempotency — non-GET/HEAD calls auto-mint an Idempotency-Key
//     header (UUIDv4) on the way out when the caller didn't supply one.
//     The server's replay middleware (apid/server.go::idempotent) keeps
//     responses for 24h; SDK callers who want deterministic retry
//     semantics should pass their own key. Live realtime channel publishes
//     are high volume and opt in with ContextWithIdempotencyKey or the
//     explicit PublishManagedRealtimeChannelWithIdempotencyKey method.
//     DeleteAccount accepts an explicit key argument for this reason.
//
//   - Errors — every 4xx/5xx with a Problem-shaped body returns an
//     *APIError wrapping the canonical Problem. Bodies that fail JSON
//     decoding fall through to errors.New("API error: <status>") so
//     non-problem responses (e.g. the authlimiter's plain-text 429)
//     still surface.
//
//   - Timeouts — the default HTTP client has a 30s timeout. SSE
//     streams and tarball uploads use dedicated transports; see
//     NewClientWithDeployTimeout and the *SSE methods (added in
//     commit 2).
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/lazyregexp"
	"github.com/onebox-faas/faas/pkg/reqbudget"
	"github.com/onebox-faas/faas/pkg/sessioncookie"
)

// cookieOnlyPathRE matches routes that are gated server-side to the
// dashboard session cookie. The bearer-key CLI cannot reach
// them — a request would 401 (or 302 to the login page) because the
// session-cookie middleware (cmd/apid/server.go:1097 and
// cmd/apid/handlers_sessions.go:71-77) treats bearer-key callers
// as anonymous. The guard in c.do (below) short-circuits the
// request with CodeUnsupportedByCLI so the failure mode is honest
// ("the CLI cannot reach this route") rather than a confusing
// 401/302. The companion tripwire
// (pkg/api/lint_tripwires_test.go) ensures no other pkg/api file
// composes a path that matches this regex.
const cookieOnlyAdminStatusPath = "/v1/admin/status/incidents"

const (
	maxResponseBodyBytes  = int64(4 << 20)
	maxAccountExportBytes = int64(1 << 30)
	// A gateway observation can include a fully JSON-escaped content version.
	// The response limits also reserve space for receipt and saved check metadata.
	cacheGatewayObservationMaxBytes          = 1 << 10
	cacheRefreshGroupRecheckMaxResponseBytes = int64(CacheRefreshMaxRoutes*TrafficRuntimeObservationMaxNodes*cacheGatewayObservationMaxBytes + (128 << 10))
	cacheSavedCheckListMaxResponseBytes      = int64(CacheSavedChecksMaxPerApp * (TrafficRuntimeObservationMaxNodes*cacheGatewayObservationMaxBytes + (32 << 10)))
	// rollbackRequestTimeout covers the server-side durability check for a
	// historical rootfs. On an OCI cache miss apid downloads and hashes the
	// signed layer before accepting the rollback; the normal 30s JSON timeout
	// can cancel that healthy verification midway through materialization.
	rollbackRequestTimeout = time.Duration(OCIPullTimeoutSeconds+30) * time.Second
)

// ResponseTooLargeError reports a response that exceeded the explicit SDK
// limit. The client reads one byte past the limit so a body is never silently
// accepted after truncation.
type ResponseTooLargeError struct {
	Limit    int64
	Observed int64
}

func (e *ResponseTooLargeError) Error() string {
	return fmt.Sprintf("API response exceeded %d-byte limit (received at least %d bytes)", e.Limit, e.Observed)
}

// ResponseTruncatedError reports a response whose body ended before the
// server-declared Content-Length. Callers can use errors.As to retry a transfer
// with the same request id.
type ResponseTruncatedError struct {
	Expected int64
	Received int64
}

func (e *ResponseTruncatedError) Error() string {
	return fmt.Sprintf("API response was truncated: expected %d bytes, received %d", e.Expected, e.Received)
}

var cookieOnlyPathRE = lazyregexp.New(`^(/v1/auth/capabilities(/.*)?|/dashboard/account/set-password|/v1/admin/status/incidents(?:/[^/]+/updates)?)(?:\?.*)?$`)

// Client is a typed wrapper over the v1 REST API. Construct with
// NewClient (30s default timeout) or NewClientWithDeployTimeout
// (longer upload timeout). Pass-through to net/http for SSE streams is
// configured internally; see logs.go.
//
// Path and query parameters are passed verbatim to net/http. The
// OpenAPI spec constrains every path param to a regex that excludes
// URL-unsafe characters (slug = ^[a-z0-9-]+$, id = ^[a-f0-9]{32}$,
// key = ^[A-Za-z][A-Za-z0-9_]*$, domain = ^[a-z0-9.\-]+$); apid validates
// input with these patterns, so malformed input surfaces as a 4xx
// Problem rather than a URL-mangled 404. SDK callers that compose
// slugs from user input should validate against the spec pattern
// before calling.
type Client struct {
	baseURL string
	token   string
	// projectOrg routes /v1/projects calls to a company's projects
	// (WithProjectOrganization).
	projectOrg string

	http       *http.Client // 30s default — used for every JSON call
	deployHTTP *http.Client // optional, used by DeployMultipart
	// requestTimeoutExplicit prevents operation-specific defaults from
	// extending a budget selected by NewClientWithRequestTimeout.
	requestTimeoutExplicit bool

	// cache powers `gregale completion <shell>` for the per-account
	// positional completion paths (e.g. <slug> in `gregale app <slug>`).
	// Nil → the c.do middleware short-circuits the refresh (preserves
	// the test-suite posture where no on-disk cache should leak between
	// subtests). NewClient wires a fresh cache so completion just works;
	// tests that want hermetic isolation call SetCompletionCache(nil).
	cache *CompletionCache

	// noConfigGuard sends `guard=false` on env and secret writes, so they
	// open no config guard (ADR-1451, CLI --no-guard).
	noConfigGuard bool
	// replaceKind adds replace_kind=true to env and secret writes.
	replaceKind bool
	// purgeHistory makes secret deletes purge retained versions
	// (WithPurgeHistory).
	purgeHistory bool
	// contextRun is sent as X-Gregale-Context-Run on agent context reads
	// (ADR-20261218233807 §2).
	contextRun string
	// kindChangeNotice, when set, retries a kind conflict (see
	// WithKindChangeNotice in client_env_kind.go).
	kindChangeNotice KindChangeNotice

	// approvalWait makes a call answered approval_required wait for a
	// person's decision and retry once (WaitForApproval).
	approvalWait   bool
	approvalNotify func(AgentApprovalPendingInfo)
	// environmentChangeNotify is told about a held change a call waits
	// for (WaitForEnvironmentChange).
	environmentChangeNotify func(EnvironmentChange)
	approvalPoll            time.Duration
	readRetries             int // opt-in, restricted JSON reads only (WithReadRetries)
}

// WithoutConfigGuard returns a client whose env and secret writes open no
// config guard (ADR-1451). The receiver is unchanged.
func (c *Client) WithoutConfigGuard() *Client {
	cp := *c
	cp.noConfigGuard = true
	return &cp
}

// WithPurgeHistory returns a client whose secret deletes also delete every
// retained earlier value of the key (ADR-20261128195037 §2.5).
func (c *Client) WithPurgeHistory() *Client {
	cp := *c
	cp.purgeHistory = true
	return &cp
}

// WithContextRun returns a client whose agent context reads record read
// events under the context run key (ADR-20261218233807 §2).
func (c *Client) WithContextRun(key string) *Client {
	cp := *c
	cp.contextRun = key
	return &cp
}

// WithReplaceKind returns a client whose env and secret writes replace a key
// that exists as the other kind (sealed vs plain) instead of answering 409
// env_key_kind_conflict (ADR-20261128195037 §1.3).
func (c *Client) WithReplaceKind() *Client {
	cp := *c
	cp.replaceKind = true
	return &cp
}

// configWriteQuery is scopeQuery for env and secret writes: it also carries
// the config guard opt-out.
func (c *Client) configWriteQuery(path, scope string) string {
	v := url.Values{}
	if scope != "" {
		v.Set("scope", scope)
	}
	if c.noConfigGuard {
		v.Set("guard", "false")
	}
	if c.replaceKind {
		v.Set("replace_kind", "true")
	}
	if len(v) == 0 {
		return path
	}
	return path + "?" + v.Encode()
}

// NewClient builds a client for baseURL with the given bearer token.
// An empty token disables Authorization (useful for the anonymous
// device-code endpoints).
func NewClient(baseURL, token string) *Client {
	return &Client{
		baseURL: baseURL,
		token:   token,
		http:    &http.Client{Timeout: DefaultClientTimeout, Transport: newClientTransport()},
		cache:   NewCompletionCacheForCredential(baseURL, token),
	}
}

// DefaultClientTimeout bounds every request a NewClient makes. Server-side
// long-polls (SyncInvokeWaitSeconds) stay below it so the server's answer
// arrives before the client gives up.
const DefaultClientTimeout = 30 * time.Second

// newClientTransport returns a private copy of the standard transport. The
// default HTTP transport is process-global; httptest.Server.Close calls
// CloseIdleConnections on it, so sharing it makes independent clients race
// when tests (or applications) close test servers while another request is
// in flight. Clone preserves the standard proxy, dial, TLS, and idle-pool
// settings without coupling this client to that global lifecycle.
func newClientTransport() http.RoundTripper {
	if transport, ok := http.DefaultTransport.(*http.Transport); ok {
		clone := transport.Clone()
		clone.ResponseHeaderTimeout = DefaultClientTimeout
		recheck := clone.Clone()
		recheck.ResponseHeaderTimeout = CacheRefreshRecheckTimeout
		releaseStart := clone.Clone()
		releaseStart.ResponseHeaderTimeout = ProjectReleaseStartTimeout
		longAnswer := clone.Clone()
		longAnswer.ResponseHeaderTimeout = max(MarketPublishTimeout, IssueFixClientTimeout)
		return agentReasonTransport{next: clone, cacheRecheck: recheck, releaseStart: releaseStart, longAnswer: longAnswer}
	}
	return agentReasonTransport{next: http.DefaultTransport}
}

// SetCompletionCache wires a (possibly nil) cache. Passing nil
// disables the auto-refresh — useful for tests that don't want
// disk writes leaking between cases. Returns the receiver so the
// call site can chain or discard.
func (c *Client) SetCompletionCache(cache *CompletionCache) *Client {
	c.cache = cache
	return c
}

// CompletionCache returns the current cache. May be nil if the
// client was built before NewCompletionCache existed (binary
// compat — older callers that constructed Client{} directly) or
// after an explicit SetCompletionCache(nil). Completion scripts
// that want to read the cache for TAB-time lookups should call
// this rather than constructing their own cache, so the file
// path stays consistent with whatever the middleware wrote.
func (c *Client) CompletionCache() *CompletionCache {
	return c.cache
}

// NewClientWithDeployTimeout is like NewClient but configures a
// longer upload HTTP client. A non-positive duration falls back to
// the 30s default. Used by SDK consumers uploading multi-MB tarballs
// where the 30s default would otherwise trip.
func NewClientWithDeployTimeout(baseURL, token string, deployTimeout time.Duration) *Client {
	c := NewClient(baseURL, token)
	if deployTimeout > 0 {
		c.deployHTTP = &http.Client{Timeout: deployTimeout, Transport: newClientTransportWithHeaderTimeout(deployTimeout)}
	}
	return c
}

// newClientTransportWithHeaderTimeout is newClientTransport waiting up to d
// for response headers. The upload client used the 30s header wait of JSON
// requests, so a synchronous upload the server took longer to accept failed
// with "timeout awaiting response headers" whatever deploy timeout the
// caller chose (seen on a cold `gregale dev` first sync, 2026-11-11).
func newClientTransportWithHeaderTimeout(d time.Duration) http.RoundTripper {
	if transport, ok := http.DefaultTransport.(*http.Transport); ok {
		clone := transport.Clone()
		clone.ResponseHeaderTimeout = d
		return agentReasonTransport{next: clone}
	}
	return agentReasonTransport{next: http.DefaultTransport}
}

// HTTPClient returns the underlying JSON HTTP client. Exposed so SDK
// callers can swap transport-level knobs (TLS, retries) without
// depending on a private field.
func (c *Client) HTTPClient() *http.Client { return c.http }

// WrapTransport replaces the transport of every HTTP client c sends with
// (JSON, streams and uploads) by wrap(current), so a caller can stamp
// headers or watch responses on all of them. It returns c.
func (c *Client) WrapTransport(wrap func(http.RoundTripper) http.RoundTripper) *Client {
	for _, cli := range []*http.Client{c.http, c.deployHTTP} {
		if cli == nil {
			continue
		}
		base := cli.Transport
		if base == nil {
			base = http.DefaultTransport
		}
		cli.Transport = wrap(base)
	}
	return c
}

// BaseURL returns the URL prefix the client was constructed with.
func (c *Client) BaseURL() string { return c.baseURL }

// Token returns the bearer token the client was constructed with
// (empty for anonymous clients). The returned value is the raw
// secret; do NOT log it, surface it in errors, or persist it. SDK
// callers that need to forward the token to other surfaces should
// copy it into a local variable scoped to the request.
func (c *Client) Token() string { return c.token }

// uploadHTTP returns the upload client or falls back to the default.
func (c *Client) uploadHTTP() *http.Client {
	if c.deployHTTP != nil {
		return c.deployHTTP
	}
	return c.http
}

// do executes an HTTP request against c.baseURL+path with the SDK's
// standard auth + idempotency conventions. It marshals body as JSON
// when body != nil, decodes non-2xx as Problem, and unmarshals a
// successful response into out when out != nil.
func (c *Client) do(ctx context.Context, method, path string, body, out any) error {
	return c.doWithIdempotencyKey(ctx, method, path, body, out, "")
}

func (c *Client) doWithHeaders(ctx context.Context, method, path string, body, out any, headers http.Header) error {
	cli := c.http
	if strings.HasPrefix(path, "/v1/runtime/job-operations/") || headers.Get(OperationJobCapabilityHeader) != "" {
		clone := *cli
		clone.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		cli = &clone
	}
	return c.doWithClientAndHeadersAndIdempotencyKey(ctx, cli, method, path, body, out, "", headers)
}

// doWithIdempotencyKey is the same request path as do, with an optional
// caller-supplied key. Safe-release actions use a rollout-scoped key so two
// alert rules cannot repeat the same mutation after a meterd race.
func (c *Client) doWithIdempotencyKey(ctx context.Context, method, path string, body, out any, idempotencyKey string) error {
	return c.doWithClientAndIdempotencyKey(ctx, c.http, method, path, body, out, idempotencyKey)
}

// doWithClientAndIdempotencyKey is the shared JSON request path for methods
// whose server-side work has a deliberately different transport deadline.
// Most calls use c.http; rollback uses rollbackHTTP because its integrity gate
// may need one complete OCI artifact fetch on a cold cache.
func (c *Client) doWithClientAndIdempotencyKey(ctx context.Context, cli *http.Client, method, path string, body, out any, idempotencyKey string) error {
	return c.doWithClientAndHeadersAndIdempotencyKey(ctx, cli, method, path, body, out, idempotencyKey, nil)
}

func (c *Client) doWithClientAndHeadersAndIdempotencyKey(ctx context.Context, cli *http.Client, method, path string, body, out any, idempotencyKey string, headers http.Header) error {
	return c.doWithClientAndHeadersAndIdempotencyKeyPolicy(ctx, cli, method, path, body, out, idempotencyKey, headers, true)
}

func (c *Client) doWithoutIdempotencyKey(ctx context.Context, method, path string, body, out any) error {
	return c.doWithClientAndHeadersAndIdempotencyKeyPolicy(ctx, c.http, method, path, body, out, "", nil, false)
}

func (c *Client) doWithClientAndHeadersAndIdempotencyKeyPolicy(ctx context.Context, cli *http.Client, method, path string, body, out any, idempotencyKey string, headers http.Header, addDefaultIdempotencyKey bool) error {
	// Cookie-only-route guard — reject paths the bearer-key CLI cannot
	// reach before allocating anything. The regex matches the closed
	// set /v1/auth/sessions and /v1/auth/capabilities (with optional
	// trailing subpath), plus the dashboard set-password form. The
	// status is 403 because the call is
	// well-formed but the caller's auth mode does not match the
	// route's policy — semantically a peer of CodeDeploySignatureInvalid
	// (403 for "this caller cannot complete this action"). Docs URL
	// points at the (forthcoming) /cli/cookie-only-routes page; the
	// tripwire enforces the same URL in pkg/api/lint_tripwires_test.go.
	if cookieOnlyPathRE.MatchString(path) {
		return NewProblem(
			http.StatusForbidden,
			CodeUnsupportedByCLI,
			"endpoint requires the dashboard session cookie",
			"the gregale CLI cannot reach this route — use the dashboard at "+docsBase+"/dashboards#sessions",
		).WithDocs(docsBase + "/cli")
	}
	path, err := c.orgRoute(method, path)
	if err != nil {
		return err
	}
	var payload []byte
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("marshal request: %w", err)
		}
		payload = b
	}
	// UX §3.2 / impl §4.2: every mutating call carries Idempotency-Key
	// so a retried deploy/park/wake/rollback/etc. never double-charges
	// or double-creates. We never override an explicit key the caller
	// already set. The key is chosen once, so every attempt below shares it.
	if method != http.MethodGet && method != http.MethodHead && (idempotencyKey != "" || addDefaultIdempotencyKey) {
		if idempotencyKey == "" && addDefaultIdempotencyKey {
			idempotencyKey = IdempotencyKeyFromContext(ctx)
		}
		if idempotencyKey == "" && addDefaultIdempotencyKey {
			idempotencyKey = newUUIDv4()
		}
	} else {
		idempotencyKey = ""
	}
	waitedForApproval := false
	readEligible := c.readRetries > 0 && retryableReadRoute(method, path)
	readRetry, readDelay := 0, time.Duration(0)
	for attempt := 1; ; attempt++ {
		if readEligible && ctx.Err() != nil {
			return ctx.Err()
		}
		requestCtx := ctx
		if readEligible {
			requestCtx = context.WithValue(ctx, readRetryAttemptKey{}, ReadRetryAttempt{Attempt: readRetry + 1, MaxAttempts: c.readRetries + 1, Delay: readDelay})
		}
		req, err := c.newJSONRequest(requestCtx, method, path, payload, body != nil, idempotencyKey, headers)
		if err != nil {
			return err
		}
		response, err := c.doReqWithResponseMeta(cli, req, out)
		if pending, ok := pendingApproval(err); ok && c.approvalWait && !waitedForApproval {
			// The approval gate answers before the idempotency layer, so
			// the retry may carry the same Idempotency-Key.
			waitedForApproval = true
			if waitErr := c.awaitApproval(ctx, pending, err); waitErr != nil {
				return waitErr
			}
			continue
		}
		if change, statusPath, ok := pendingEnvironmentChange(err); ok && c.approvalWait && !waitedForApproval {
			// A held request applies when the same request is repeated
			// once it is approved (ADR-20261205155648 amendment 6).
			waitedForApproval = true
			if waitErr := c.awaitEnvironmentChange(ctx, change, statusPath, err); waitErr != nil {
				return waitErr
			}
			continue
		}
		pause, retry := trafficPolicyRetryPause(err, attempt)
		if readEligible {
			pause, retry = c.readRetryPause(ctx, response, err, readRetry+1)
		}
		if !retry {
			return err
		}
		if readEligible {
			readRetry++
			readDelay = pause
		}
		timer := time.NewTimer(pause)
		select {
		case <-ctx.Done():
			timer.Stop()
			return errors.Join(err, ctx.Err())
		case <-timer.C:
		}
	}
}

func (c *Client) newJSONRequest(ctx context.Context, method, path string, payload []byte, hasBody bool, idempotencyKey string, headers http.Header) (*http.Request, error) {
	var r io.Reader
	if hasBody {
		r = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, r)
	if err != nil {
		return nil, err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	for key, values := range headers {
		for _, value := range values {
			req.Header.Add(key, value)
		}
	}
	if idempotencyKey != "" {
		req.Header.Set("Idempotency-Key", idempotencyKey)
	}
	if hasBody {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, nil
}

// trafficPolicyCheckAttempts bounds how often a request is sent while its
// traffic policy check keeps running out of time.
const trafficPolicyCheckAttempts = 4

// trafficPolicyRetryPause reports whether err is a policy check that ran out
// of time (TrafficPolicyCheckTimedOut) and how long to wait before resending.
// apid saved nothing and does not replay the refusal, so the resend reuses
// the Idempotency-Key and any Deployment-Attempt-ID. On n2 a deploy sent
// while the app served about 30 requests a second needed four attempts.
func trafficPolicyRetryPause(err error, attempt int) (time.Duration, bool) {
	var apiErr *APIError
	if err == nil || attempt >= trafficPolicyCheckAttempts || !errors.As(err, &apiErr) || !TrafficPolicyCheckTimedOut(apiErr.Problem) {
		return 0, false
	}
	pause := time.Duration(*apiErr.Problem.RetryAfterSeconds) * time.Second
	return min(max(pause, 50*time.Millisecond), 10*time.Second), true
}

func (c *Client) rollbackHTTP() *http.Client {
	if c.requestTimeoutExplicit || c.http == nil || c.http.Timeout == 0 || c.http.Timeout >= rollbackRequestTimeout {
		return c.http
	}
	copy := *c.http
	copy.Timeout = rollbackRequestTimeout
	return &copy
}

// doReq executes a prepared request against the given *http.Client
// (default c.http or uploadHTTP for tarball uploads) and applies the
// SDK's standard response handling: 4 MiB body cap, non-2xx → Problem,
// 2xx → unmarshal into out when out != nil. The caller is responsible
// for auth + Idempotency-Key + Content-Type — see do for the standard
// recipe; methods that need a custom header set it on req before
// calling doReq.
func (c *Client) doReq(cli *http.Client, req *http.Request, out any) error {
	_, err := c.doReqWithResponseMeta(cli, req, out)
	return err
}

// The response body is closed before return. Retry decisions use its actual
// status and headers rather than trusting a problem body's claimed status.
func (c *Client) doReqWithResponseMeta(cli *http.Client, req *http.Request, out any) (readRetryResponse, error) {
	return c.doReqWithSuccessAndResponseMeta(cli, req, out, func(resp *http.Response) bool {
		return resp.StatusCode >= 200 && resp.StatusCode < 300
	})
}

// doReqWithSuccess is doReq with a caller-supplied success predicate.
// Dashboard form mutations use a 302 redirect as their successful
// response, while the generic SDK path treats all 3xx responses as
// errors. Keeping the predicate local prevents that dashboard
// convention from changing response handling for every other method.
func (c *Client) doReqWithSuccess(cli *http.Client, req *http.Request, out any, success func(*http.Response) bool) error {
	_, err := c.doReqWithSuccessAndResponseMeta(cli, req, out, success)
	return err
}

func (c *Client) doReqWithSuccessAndResponseMeta(cli *http.Client, req *http.Request, out any, success func(*http.Response) bool) (readRetryResponse, error) {
	// ADR-093 / PR-E: outbound SDK call becomes a child of the
	// inbound budget when one is attached. The CLI / SDK never
	// receives a Budget from the user today — but apid's
	// gatewayd-internal handlers do call into the SDK to issue
	// outbound HTTP (issue #739 / ADR-092 source-ref refresh), so
	// the SDK honours any budget that's on the inbound ctx.
	// childDeadline = min(parentRemaining, cli.Timeout) — the
	// client's Timeout stays as the absolute ceiling; the budget
	// can only tighten it. cli.Timeout == 0 is treated as "no
	// ceiling configured" by WithCeiling (it inherits the
	// parent's remaining time) so a default-constructed
	// http.Client{} doesn't immediately expire; cli.Do then
	// applies no Timeout of its own — the SDK no longer enforces
	// a wall-clock cap on those calls, same as pre-PR-E. When
	// no Budget is on the inbound ctx, cli.Timeout alone bounds
	// the request (the legacy contract).
	if b, ok := reqbudget.FromContext(req.Context()); ok {
		newCtx, cancel, _ := b.WithCeiling(req.Context(), cli.Timeout)
		defer cancel()
		req = req.Clone(newCtx)
	}
	preventDeploymentReplay(req)
	if err := recordDeploymentSubmissionBoundary(req); err != nil {
		return readRetryResponse{}, err
	}
	resp, err := cli.Do(req)
	result := readRetryResponse{}
	if resp != nil {
		result = readRetryResponse{status: resp.StatusCode, headers: resp.Header}
	}
	if err != nil {
		return result, fmt.Errorf("could not reach the API: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	limit := maxResponseBodyBytes
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		switch out.(type) {
		case *RouteCheckHistoryEntry, *AutomaticRouteCheck:
			limit = RouteCheckHistoryEntryMaxBytes
		case *CacheRefreshGroupRecheckResult:
			limit = cacheRefreshGroupRecheckMaxResponseBytes
		case *[]CacheSavedCheck:
			limit = cacheSavedCheckListMaxResponseBytes
		}
	}
	data, err := readBoundedResponse(resp, limit)
	if err != nil {
		return result, err
	}
	if !success(resp) {
		return result, apiErrorFromResponse(resp, data)
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		// Tier A8 / ADR-083: auto-refresh the completion cache on every
		// 2xx. Runs before the unmarshal so the raw body is still in hand;
		// errors are swallowed inside MaybeRefresh so a broken cache
		// (disk full, permission denied, corrupt JSON) never fails a
		// request. Nil-safe for tests that opt out via SetCompletionCache(nil).
		if c.cache != nil {
			c.cache.MaybeRefresh(req.URL.Path, data)
		}
		if out != nil && len(data) > 0 {
			if err := json.Unmarshal(data, out); err != nil {
				return result, fmt.Errorf("decode response: %w", err)
			}
			if app, ok := out.(*AppResponse); ok {
				app.ResourcePlan = Plan(resp.Header.Get(AppResourcePlanHeader))
			}
			if rule, ok := out.(*EdgeRuleResponse); ok {
				rule.SetETag = resp.Header.Get("ETag")
			}
		}
	}
	return result, nil
}

// doBytes executes an HTTP request and returns the raw response body
// verbatim (issue #299, used by GetBuildsIdSbom for the CycloneDX
// JSON document the server streams back). Mirrors do for auth +
// idempotency conventions but skips the JSON unmarshal — the
// caller passes a *[]byte and receives the body untouched. Returns
// (nil, *APIError) on a non-2xx, same shape as do.
func (c *Client) doBytes(ctx context.Context, method, path string, body, out any) error {
	_, err := c.doBytesWithHeader(ctx, method, path, body, out)
	return err
}

// doBytesWithHeader is doBytes that also returns the response headers.
func (c *Client) doBytesWithHeader(ctx context.Context, method, path string, body, out any) (http.Header, error) {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("marshal request: %w", err)
		}
		r = bytes.NewReader(b)
	}
	path, err := c.orgRoute(method, path)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, r)
	if err != nil {
		return nil, err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	if c.contextRun != "" {
		req.Header.Set(AgentContextRunHeader, c.contextRun)
	}
	if method != http.MethodGet && method != http.MethodHead && req.Header.Get("Idempotency-Key") == "" {
		req.Header.Set("Idempotency-Key", newUUIDv4())
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("could not reach the API: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := readBoundedResponse(resp, maxResponseBodyBytes)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		return nil, apiErrorFromResponse(resp, data)
	}
	if out != nil {
		if bp, ok := out.(*[]byte); ok {
			*bp = data
			return resp.Header, nil
		}
		// Fall through: caller wants JSON-decoded, do the same
		// unmarshal as doReq. Untyped callers will get a decode
		// error if they pass anything other than *[]byte.
		if len(data) > 0 {
			if err := json.Unmarshal(data, out); err != nil {
				return nil, fmt.Errorf("decode response: %w", err)
			}
		}
	}
	return resp.Header, nil
}

func readBoundedResponse(resp *http.Response, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("read API response: %w", err)
	}
	if int64(len(data)) > limit {
		return nil, &ResponseTooLargeError{Limit: limit, Observed: int64(len(data))}
	}
	if resp.ContentLength >= 0 && int64(len(data)) != resp.ContentLength {
		return nil, &ResponseTruncatedError{Expected: resp.ContentLength, Received: int64(len(data))}
	}
	return data, nil
}

// apiErrorFromResponse preserves the wire status even when an intermediary
// returns plaintext, HTML, an empty body, or malformed JSON. The raw body is
// deliberately excluded: proxy error pages can contain untrusted markup and
// are not a stable customer-facing contract.
func apiErrorFromResponse(resp *http.Response, data []byte) error {
	var p Problem
	if json.Unmarshal(data, &p) != nil || p.Code == "" {
		p = Problem{
			Status: resp.StatusCode,
			Code:   "http_error",
			Title:  http.StatusText(resp.StatusCode),
			Detail: fmt.Sprintf("API returned HTTP %d", resp.StatusCode),
		}
	} else if p.Status == 0 {
		p.Status = resp.StatusCode
	}
	if ra := resp.Header.Get("Retry-After"); ra != "" {
		p = *p.WithHeader("Retry-After", ra)
		value := strings.TrimSpace(ra)
		if seconds, err := strconv.ParseInt(value, 10, 64); err == nil && seconds >= 0 {
			p.RetryAfterSeconds = &seconds
		} else if at, err := http.ParseTime(value); err == nil {
			// HTTP dates have second precision. Round up so the client waits
			// until the advertised time, even if the current second is partial.
			seconds := max(at.Unix()-time.Now().Unix(), 0)
			seconds = min(seconds, int64((1<<63-1)/time.Second))
			p.RetryAfterSeconds = &seconds
		}
	}
	for _, name := range []string{"RateLimit-Limit", "RateLimit-Remaining", "RateLimit-Reset", EdgeRulesStateHeader, SandboxWorkspaceCaptureOutcomeHeader} {
		if value := resp.Header.Get(name); value != "" {
			p = *p.WithHeader(name, value)
		}
	}
	if id := ResponseRequestID(resp.Header); id != "" {
		p = *p.WithRequestID(id)
	}
	return &APIError{Problem: p}
}

// EdgeRulesStateHeader reports whether the serving gateways have applied an
// edge-rule, rule-list or CORS-preset change (ADR-091): "active" once they
// all have, "converging" on a 503 that saved the change before every gateway
// acknowledged it.
const (
	EdgeRulesStateHeader     = "X-Faas-Edge-Rules-State"
	EdgeRulesStateConverging = "converging"
)

// EdgeRuleChangeConverging reports whether p is a 503 for an edge-rule change
// that was saved but not yet applied by every serving gateway. Resending it
// would repeat a change that already happened.
func EdgeRuleChangeConverging(p Problem) bool {
	return slices.Contains(p.HasHeader(EdgeRulesStateHeader), EdgeRulesStateConverging)
}

// ErrNoBody is returned by helpers that expected a body but got none.
// Errors.Is/As users can match it directly; it's also wrapped inside
// *APIError.Problem paths so callers don't need to import errors.
var ErrNoBody = errors.New("api: response body was empty")

// Whoami returns the authenticated account.
func (c *Client) Whoami(ctx context.Context) (AccountResponse, error) {
	var out AccountResponse
	return out, c.do(ctx, "GET", "/v1/account", nil, &out)
}

// GetAccountHealth returns what may stop the authenticated account from
// working: restrictions, failed deployments, custom-domain problems and
// refused API requests (ADR-20261112210000).
func (c *Client) GetAccountHealth(ctx context.Context) (AccountHealth, error) {
	var out AccountHealth
	return out, c.do(ctx, "GET", "/v1/account/health", nil, &out)
}

// PatchAccountBilling updates the authenticated account's legal billing
// identity. Omitted fields are preserved; an explicitly empty string clears
// that field. The response is the refreshed account profile.
func (c *Client) PatchAccountBilling(ctx context.Context, req UpdateAccountBillingInfoRequest) (AccountResponse, error) {
	var out AccountResponse
	return out, c.do(ctx, "PATCH", "/v1/account/billing", req, &out)
}

// GetAccountRateLimits returns the authenticated account's current deploy
// rate window and plan-derived limit.
func (c *Client) GetAccountRateLimits(ctx context.Context) (AccountRateLimitsResponse, error) {
	var out AccountRateLimitsResponse
	return out, c.do(ctx, "GET", "/v1/account/rate-limits", nil, &out)
}

// GetCapabilities returns the canonical feature maturity and plan
// entitlement registry for the authenticated account.
func (c *Client) GetCapabilities(ctx context.Context) (CapabilitiesResponse, error) {
	var out CapabilitiesResponse
	return out, c.do(ctx, "GET", "/v1/capabilities", nil, &out)
}

// ExportAccount downloads the GDPR export bundle (spec §17 G6) into
// the provided writer. includeSecrets=false drops the ciphertext
// slice. The streamed body is decoded as a single JSON document for
// the SDK caller to inspect, so memory usage scales with bundle size.
func (c *Client) ExportAccount(ctx context.Context, includeSecrets bool) (AccountExportResponse, error) {
	var out AccountExportResponse
	var data bytes.Buffer
	if _, err := c.StreamAccountExport(ctx, includeSecrets, newUUIDv4(), &data); err != nil {
		return out, err
	}
	if err := json.Unmarshal(data.Bytes(), &out); err != nil {
		return out, fmt.Errorf("decode response: %w", err)
	}
	return out, nil
}

// StreamAccountExport writes one complete GDPR export directly to dst. The
// request id is caller-supplied so a retry after a partial transfer reaches
// the server's idempotent replay path instead of consuming another 24-hour
// quota slot. An empty requestID is replaced with a fresh value.
func (c *Client) StreamAccountExport(ctx context.Context, includeSecrets bool, requestID string, dst io.Writer) (int64, error) {
	path := "/v1/account/export"
	if !includeSecrets {
		path += "?include_secrets=false"
	}
	if requestID == "" {
		requestID = newUUIDv4()
	}
	path, err := c.orgRoute(http.MethodGet, path)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return 0, err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	req.Header.Set("X-Faas-Request-Id", requestID)
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, fmt.Errorf("could not reach the API: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		data, readErr := readBoundedResponse(resp, maxResponseBodyBytes)
		if readErr != nil {
			return 0, readErr
		}
		return 0, apiErrorFromResponse(resp, data)
	}
	if resp.ContentLength > maxAccountExportBytes {
		return 0, &ResponseTooLargeError{Limit: maxAccountExportBytes, Observed: resp.ContentLength}
	}
	n, copyErr := io.Copy(dst, io.LimitReader(resp.Body, maxAccountExportBytes+1))
	if n > maxAccountExportBytes {
		return n, &ResponseTooLargeError{Limit: maxAccountExportBytes, Observed: n}
	}
	if resp.ContentLength >= 0 && n != resp.ContentLength {
		return n, &ResponseTruncatedError{Expected: resp.ContentLength, Received: n}
	}
	if copyErr != nil {
		return n, fmt.Errorf("stream account export: %w", copyErr)
	}
	return n, nil
}

// DeleteAccount schedules the account for deletion. The server is
// idempotent under Idempotency-Key; callers may pass an explicit
// stable key (CI retries) or "" to auto-mint a UUIDv4 per call.
func (c *Client) DeleteAccount(ctx context.Context, idempotencyKey string) (AccountDeletionResponse, error) {
	return c.deleteAccount(ctx, idempotencyKey, "/v1/account")
}

// DeleteAccountIncludingManagedPostgres schedules the deletion and asks it to
// include the account's managed PostgreSQL databases, which are deleted when
// the 30-day grace ends (ADR-20261024150500). Dark until launch: apid ignores
// the request for accounts outside FAAS_ACCOUNT_DELETION_MANAGED_POSTGRES_ACCOUNTS.
func (c *Client) DeleteAccountIncludingManagedPostgres(ctx context.Context, idempotencyKey string) (AccountDeletionResponse, error) {
	return c.deleteAccount(ctx, idempotencyKey, "/v1/account?include_managed_postgres_databases=true")
}

func (c *Client) deleteAccount(ctx context.Context, idempotencyKey, path string) (AccountDeletionResponse, error) {
	if idempotencyKey == "" {
		idempotencyKey = newUUIDv4()
	}
	path, err := c.orgRoute(http.MethodDelete, path)
	if err != nil {
		return AccountDeletionResponse{}, err
	}
	req, err := http.NewRequestWithContext(ctx, "DELETE", c.baseURL+path, nil)
	if err != nil {
		return AccountDeletionResponse{}, err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	req.Header.Set("Idempotency-Key", idempotencyKey)
	var out AccountDeletionResponse
	return out, c.doReq(c.http, req, &out)
}

// RestoreAccount cancels a pending deletion (spec §17 G6).
func (c *Client) RestoreAccount(ctx context.Context) (AccountResponse, error) {
	var out AccountResponse
	return out, c.do(ctx, "POST", "/v1/account/restore", nil, &out)
}

// MFA (IAM-2, issue #186) — TOTP second-factor on the dashboard.
// The server returns the otpauth URL + scratch codes ONCE on
// EnrollMFA; the customer must complete ConfirmMFA before the server
// stamps mfa_enrolled_at. VerifyMFA is the step-up route for an
// already-enrolled customer whose session cookie is mfa_pending.
// RecoverMFA burns a recovery code; DisableMFA clears MFA state
// (re-auth via password or recovery_code). The email fallback is a
// two-step, 24-hour cooldown path. All seven require the
// session cookie — API keys bypass MFA per the IAM-2 decision.

// EnrollMFA starts enrollment. The plaintext TOTP secret + QR +
// 10 recovery codes are returned exactly once. The caller is
// responsible for rendering the QR + showing the codes to the
// customer — the server-side blob is sealed at rest under the
// host age key, and subsequent /enroll calls overwrite the
// secret without re-surfacing the plaintexts.
func (c *Client) PostAccountMfaEnroll(ctx context.Context) (MFAEnrollResponse, error) {
	var out MFAEnrollResponse
	return out, c.do(ctx, "POST", "/v1/account/mfa/enroll", MFAEnrollRequest{}, &out)
}

// ConfirmMFA finishes enrollment with the customer's first 6-digit
// TOTP code. On success the server stamps mfa_enrolled_at, clears
// mfa_required, and re-issues the session cookie without
// mfa_pending. An already-confirmed enrollment returns a conflict; use
// verification for subsequent challenges. This method requires a session
// and its action-bound CSRF token, plus CurrentPassword when the account has
// one; the CLI opens the browser form instead.
func (c *Client) PostAccountMfaConfirm(ctx context.Context, req MFAConfirmRequest) (MFAConfirmResponse, error) {
	var out MFAConfirmResponse
	return out, c.do(ctx, "POST", "/v1/account/mfa/confirm", req, &out)
}

// VerifyMFA steps up an mfa_pending session for an already-enrolled
// customer. Does NOT re-stamp mfa_enrolled_at — only re-issues the
// session cookie without mfa_pending.
func (c *Client) PostAccountMfaVerify(ctx context.Context, req MFAVerifyRequest) (MFAVerifyResponse, error) {
	var out MFAVerifyResponse
	return out, c.do(ctx, "POST", "/v1/account/mfa/verify", req, &out)
}

// RecoverMFA burns a recovery code to regain access when the
// customer's TOTP device is lost. The matching hash is removed
// from the stored set; subsequent calls with the same code return
// 401. If the burn would consume the last code, the handler refuses
// and the caller should fall back to DisableMFA via password.
func (c *Client) PostAccountMfaRecover(ctx context.Context, req MFARecoverRequest) (MFARecoverResponse, error) {
	var out MFARecoverResponse
	return out, c.do(ctx, "POST", "/v1/account/mfa/recover", req, &out)
}

// DisableMFA opts out of MFA. The request body must include exactly
// one of Password or RecoveryCode — both empty and both set return
// 400 CodeValidation. On success the server clears
// mfa_secret_encrypted + mfa_recovery_codes_hash + mfa_enrolled_at;
// mfa_required is left as-is so the plan-upgrade / 2nd-deploy
// chokepoints can re-arm on the next trigger.
func (c *Client) PostAccountMfaDisable(ctx context.Context, req MFADisableRequest) (MFADisableResponse, error) {
	var out MFADisableResponse
	return out, c.do(ctx, "POST", "/v1/account/mfa/disable", req, &out)
}

// PostAccountMfaDisableEmail requests a one-time email link to disable MFA.
// Confirmation is intentionally delayed by a server-enforced 24-hour
// cooldown so possession of the authenticated session alone is insufficient.
func (c *Client) PostAccountMfaDisableEmail(ctx context.Context, req MFADisableEmailRequest) (MFADisableEmailResponse, error) {
	var out MFADisableEmailResponse
	return out, c.do(ctx, "POST", "/v1/account/mfa/disable-email", req, &out)
}

// PostAccountMfaDisableEmailCancel cancels every pending email-assisted MFA
// disable on the account. It needs a session that passed the second factor
// (or a full-access key); a session from a password reset alone cannot.
func (c *Client) PostAccountMfaDisableEmailCancel(ctx context.Context, req MFADisableEmailCancelRequest) (MFADisableEmailCancelResponse, error) {
	var out MFADisableEmailCancelResponse
	return out, c.do(ctx, "POST", "/v1/account/mfa/disable-email-cancel", req, &out)
}

// PostAccountMfaDisableEmailConfirm consumes the emailed token after the
// mandatory cooldown and clears the account's MFA state.
func (c *Client) PostAccountMfaDisableEmailConfirm(ctx context.Context, req MFADisableEmailConfirmRequest) (MFADisableEmailConfirmResponse, error) {
	var out MFADisableEmailConfirmResponse
	return out, c.do(ctx, "POST", "/v1/account/mfa/disable-email/confirm", req, &out)
}

// IAM-3 server-side session revocation (ADR-039, issue #187 + #244
// merged). The dashboard's "Active sessions" panel is driven by
// these four endpoints. All four require the session cookie —
// API keys bypass session tracking per the IAM-3 design decision
// (bearer keys never create or query the sessions table).
//
// Each method ignores 204 No Content; the SDK surfaces either a
// structured response (for List + RevokeAll) or just the error
// (for Logout + RevokeSession). The CLI's `faas logout` and
// `faas sessions` subcommands wrap these.

func (c *Client) PostAccountLogout(ctx context.Context) error {
	return c.do(ctx, "POST", "/v1/auth/logout", struct{}{}, nil)
}

// Session + auth-capabilities routes are session-cookie-only endpoints
// (server.go:1085 mounts /v1/auth/capabilities behind sessionAuth; the
// three /v1/auth/sessions handlers at handlers_sessions.go:99/134/174
// read `sessionFrom(r)`, which pkg/auth/middleware/context.go:141
// documents as cookie-only — bearer-key calls return ok=false and the
// handlers reject with 401). The SDK therefore does not expose them;
// they remain dashboard-only until a CLI-friendly auth surface ships.

// ListApps returns the account's apps.
func (c *Client) ListApps(ctx context.Context) ([]AppResponse, error) {
	if c.projectOrg != "" {
		return c.listOrgAppsAsApps(ctx)
	}
	var out []AppResponse
	return out, c.do(ctx, "GET", "/v1/apps", nil, &out)
}

// listOrgAppsAsApps is ListApps under --org: GET /v1/apps lists only the apps
// the caller created, so a teammate saw none of the company's other apps
// (ADR-20261128120000). The organization's inventory carries fewer fields
// than an app; the rest stay empty.
func (c *Client) listOrgAppsAsApps(ctx context.Context) ([]AppResponse, error) {
	listed, err := c.ListOrgApps(ctx, c.projectOrg)
	if err != nil {
		return nil, err
	}
	out := make([]AppResponse, 0, len(listed.Apps))
	for _, app := range listed.Apps {
		out = append(out, AppResponse{
			ID: app.ID, Slug: app.Slug, Type: app.Type, Runtime: app.Runtime,
			ProjectID: app.ProjectID, Status: app.Status, URL: app.URL,
		})
	}
	return out, nil
}

// ListAppsSelected lists the apps a label selector picks
// (ADR-20261031100025). An apid without labels ignores the selector and
// returns every app, so callers match the returned labels again.
func (c *Client) ListAppsSelected(ctx context.Context, selector string) ([]AppResponse, error) {
	var out []AppResponse
	return out, c.do(ctx, "GET", "/v1/apps?"+url.Values{"selector": {selector}}.Encode(), nil, &out)
}

// CreateApp creates an app.
func (c *Client) CreateApp(ctx context.Context, req CreateAppRequest) (AppResponse, error) {
	var out AppResponse
	return out, c.do(ctx, "POST", "/v1/apps", req, &out)
}

// CreatePreview provisions or reopens the stable pull-request preview for a
// parent app. The returned app is ready to receive a deployment.
func (c *Client) CreatePreview(ctx context.Context, parentSlug string, req CreatePreviewRequest) (AppResponse, error) {
	var out AppResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+parentSlug+"/previews", req, &out)
}

// ListAPIConsumers returns the end-customer identities registered for an app.
func (c *Client) ListAPIConsumers(ctx context.Context, slug string) (APIConsumerListResponse, error) {
	var out APIConsumerListResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"/consumers", nil, &out)
}

// ListAPIConsumersInEnvironment lists one project environment's consumers;
// "" lists production's (ADR-20261104120000 amendment 2026-11-22).
func (c *Client) ListAPIConsumersInEnvironment(ctx context.Context, slug, environment string) (APIConsumerListResponse, error) {
	var out APIConsumerListResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"/consumers"+consumerEnvironmentQuery(environment), nil, &out)
}

// CreateAPIConsumerInEnvironment registers a consumer in one project
// environment; "" creates a production consumer.
func (c *Client) CreateAPIConsumerInEnvironment(ctx context.Context, slug, environment string, req CreateAPIConsumerRequest) (APIConsumerResponse, error) {
	var out APIConsumerResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+slug+"/consumers"+consumerEnvironmentQuery(environment), req, &out)
}

func consumerEnvironmentQuery(environment string) string {
	if environment == "" {
		return ""
	}
	return "?environment=" + url.QueryEscape(environment)
}

// CreateAPIConsumer registers an end-customer identity for an app.
func (c *Client) CreateAPIConsumer(ctx context.Context, slug string, req CreateAPIConsumerRequest) (APIConsumerResponse, error) {
	var out APIConsumerResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+slug+"/consumers", req, &out)
}

// GetAPIConsumer returns one end-customer identity by id.
func (c *Client) GetAPIConsumer(ctx context.Context, slug, consumerID string) (APIConsumerResponse, error) {
	var out APIConsumerResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"/consumers/"+consumerID, nil, &out)
}

// ListAPIConsumerRateCards returns the versioned request prices for an app.
func (c *Client) ListAPIConsumerRateCards(ctx context.Context, slug string) (APIConsumerRateCardListResponse, error) {
	var out APIConsumerRateCardListResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"/rate-cards", nil, &out)
}

// CreateAPIConsumerRateCard adds an immutable request price effective at a UTC minute.
func (c *Client) CreateAPIConsumerRateCard(ctx context.Context, slug string, req CreateAPIConsumerRateCardRequest) (APIConsumerRateCardResponse, error) {
	var out APIConsumerRateCardResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+slug+"/rate-cards", req, &out)
}

// GetAPIConsumerRateCard returns one app rate card by ID.
func (c *Client) GetAPIConsumerRateCard(ctx context.Context, slug, rateCardID string) (APIConsumerRateCardResponse, error) {
	var out APIConsumerRateCardResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"/rate-cards/"+rateCardID, nil, &out)
}

// APIConsumerUsageOptions controls the optional RFC3339 window for the
// consumer usage and usage-quote methods. Empty bounds use the server's
// trailing-30d default.
type APIConsumerUsageOptions struct {
	Since     string
	Until     string
	Breakdown bool
}

// GetAPIConsumerUsage returns durable minute usage for one stable API
// consumer. The ledger's billable_units field is a raw request-unit count;
// use GetAPIConsumerUsageQuote to apply the app's versioned rate cards.
func (c *Client) GetAPIConsumerUsage(ctx context.Context, slug, consumerID string, opts APIConsumerUsageOptions) (APIConsumerUsageResponse, error) {
	var out APIConsumerUsageResponse
	path := "/v1/apps/" + slug + "/consumers/" + consumerID + "/usage"
	q := url.Values{}
	if opts.Since != "" {
		q.Set("since", opts.Since)
	}
	if opts.Until != "" {
		q.Set("until", opts.Until)
	}
	if opts.Breakdown {
		q.Set("breakdown", "true")
	}
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// GetAPIConsumerUsageQuote returns the usage total under the app's versioned rate cards.
func (c *Client) GetAPIConsumerUsageQuote(ctx context.Context, slug, consumerID string, opts APIConsumerUsageOptions) (APIConsumerUsageQuoteResponse, error) {
	var out APIConsumerUsageQuoteResponse
	path := "/v1/apps/" + slug + "/consumers/" + consumerID + "/usage/quote"
	q := url.Values{}
	if opts.Since != "" {
		q.Set("since", opts.Since)
	}
	if opts.Until != "" {
		q.Set("until", opts.Until)
	}
	if opts.Breakdown {
		q.Set("breakdown", "true")
	}
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// CreateAPIConsumerUsageStatement snapshots a consumer's quote for a period.
// Repeating the same period returns the original immutable statement.
func (c *Client) CreateAPIConsumerUsageStatement(ctx context.Context, slug, consumerID string, req CreateAPIConsumerUsageStatementRequest) (APIConsumerUsageStatementResponse, error) {
	var out APIConsumerUsageStatementResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+slug+"/consumers/"+consumerID+"/usage-statements", req, &out)
}

// ListAPIConsumerUsageStatements returns durable statements newest period first.
func (c *Client) ListAPIConsumerUsageStatements(ctx context.Context, slug, consumerID string) (APIConsumerUsageStatementListResponse, error) {
	var out APIConsumerUsageStatementListResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"/consumers/"+consumerID+"/usage-statements", nil, &out)
}

// GetAPIConsumerUsageStatement returns one durable statement by ID.
func (c *Client) GetAPIConsumerUsageStatement(ctx context.Context, slug, consumerID, statementID string) (APIConsumerUsageStatementResponse, error) {
	var out APIConsumerUsageStatementResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"/consumers/"+consumerID+"/usage-statements/"+statementID, nil, &out)
}

// FinalizeAPIConsumerUsageStatement marks a fully priced statement payable.
func (c *Client) FinalizeAPIConsumerUsageStatement(ctx context.Context, slug, consumerID, statementID string) (APIConsumerUsageStatementResponse, error) {
	var out APIConsumerUsageStatementResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+slug+"/consumers/"+consumerID+"/usage-statements/"+statementID+"/finalize", struct{}{}, &out)
}

// ClaimAPIConsumerUsageStatement records the customer's external invoice
// reference for a finalized statement. Repeating the same claim is safe and
// returns the original immutable handoff receipt.
func (c *Client) ClaimAPIConsumerUsageStatement(ctx context.Context, slug, consumerID, statementID string, req ClaimAPIConsumerUsageStatementRequest) (APIConsumerUsageStatementHandoffResponse, error) {
	var out APIConsumerUsageStatementHandoffResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+slug+"/consumers/"+consumerID+"/usage-statements/"+statementID+"/handoff", req, &out)
}

// GetAPIConsumerUsageStatementHandoff returns the customer's immutable
// invoice-handoff receipt for a finalized statement.
func (c *Client) GetAPIConsumerUsageStatementHandoff(ctx context.Context, slug, consumerID, statementID string) (APIConsumerUsageStatementHandoffResponse, error) {
	var out APIConsumerUsageStatementHandoffResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"/consumers/"+consumerID+"/usage-statements/"+statementID+"/handoff", nil, &out)
}

// RevokeAPIConsumer revokes an end-customer identity and all future key issuance for it.
func (c *Client) RevokeAPIConsumer(ctx context.Context, slug, consumerID string) (APIConsumerResponse, error) {
	var out APIConsumerResponse
	return out, c.do(ctx, "DELETE", "/v1/apps/"+slug+"/consumers/"+consumerID, nil, &out)
}

// ListConsumerCredentialFields lists the upstream credentials an app asks
// its consumers for (ADR-20261206150000).
func (c *Client) ListConsumerCredentialFields(ctx context.Context, slug string) (ConsumerCredentialFieldsResponse, error) {
	var out ConsumerCredentialFieldsResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+url.PathEscape(slug)+"/consumer-credential-fields", nil, &out)
}

// PutConsumerCredentialField declares or replaces one field.
func (c *Client) PutConsumerCredentialField(ctx context.Context, slug, name string, req PutConsumerCredentialFieldRequest) (ConsumerCredentialField, error) {
	var out ConsumerCredentialField
	return out, c.do(ctx, "PUT", "/v1/apps/"+url.PathEscape(slug)+"/consumer-credential-fields/"+url.PathEscape(name), req, &out)
}

// DeleteConsumerCredentialField removes a field and every consumer's value.
func (c *Client) DeleteConsumerCredentialField(ctx context.Context, slug, name string) error {
	return c.do(ctx, "DELETE", "/v1/apps/"+url.PathEscape(slug)+"/consumer-credential-fields/"+url.PathEscape(name), nil, nil)
}

// ConsumerCredentials is a consumer's view of its credentials; the client's
// token is the consumer key.
func (c *Client) ConsumerCredentials(ctx context.Context, slug string) (ConsumerCredentialsResponse, error) {
	var out ConsumerCredentialsResponse
	return out, c.do(ctx, "GET", "/v1/consumer-credentials/"+url.PathEscape(slug), nil, &out)
}

// PutConsumerCredential stores the consumer's value for one field.
func (c *Client) PutConsumerCredential(ctx context.Context, slug, name, value string) error {
	return c.do(ctx, "PUT", "/v1/consumer-credentials/"+url.PathEscape(slug)+"/"+url.PathEscape(name), PutConsumerCredentialRequest{Value: value}, nil)
}

// DeleteConsumerCredential removes the consumer's value for one field.
func (c *Client) DeleteConsumerCredential(ctx context.Context, slug, name string) error {
	return c.do(ctx, "DELETE", "/v1/consumer-credentials/"+url.PathEscape(slug)+"/"+url.PathEscape(name), nil, nil)
}

// ConsumerTeam reads the caller's team (ADR-20261209184216); all lists
// removed members too.
func (c *Client) ConsumerTeam(ctx context.Context, slug string, all bool) (ConsumerTeamResponse, error) {
	var out ConsumerTeamResponse
	path := "/v1/consumer-team/" + url.PathEscape(slug) + "/members"
	if all {
		path += "?all=true"
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// InviteConsumerTeamMember invites one address to the caller's team.
func (c *Client) InviteConsumerTeamMember(ctx context.Context, slug string, req InviteConsumerTeamMemberRequest) (InviteConsumerTeamMemberResponse, error) {
	var out InviteConsumerTeamMemberResponse
	return out, c.do(ctx, "POST", "/v1/consumer-team/"+url.PathEscape(slug)+"/members", req, &out)
}

// UpdateConsumerTeamMember changes a member's role or monthly cap.
func (c *Client) UpdateConsumerTeamMember(ctx context.Context, slug, memberID string, req UpdateConsumerTeamMemberRequest) (ConsumerTeamMember, error) {
	var out ConsumerTeamMember
	return out, c.do(ctx, "PATCH", "/v1/consumer-team/"+url.PathEscape(slug)+"/members/"+url.PathEscape(memberID), req, &out)
}

// RemoveConsumerTeamMember removes a member or cancels an invite.
func (c *Client) RemoveConsumerTeamMember(ctx context.Context, slug, memberID string) (RemoveConsumerTeamMemberResponse, error) {
	var out RemoveConsumerTeamMemberResponse
	return out, c.do(ctx, "DELETE", "/v1/consumer-team/"+url.PathEscape(slug)+"/members/"+url.PathEscape(memberID), nil, &out)
}

// TransferConsumerTeam hands ownership to an active member.
func (c *Client) TransferConsumerTeam(ctx context.Context, slug, memberID string) error {
	return c.do(ctx, "POST", "/v1/consumer-team/"+url.PathEscape(slug)+"/transfer", TransferConsumerTeamRequest{MemberID: memberID}, nil)
}

// JoinConsumerTeam accepts a team invite with its token; no credential is
// sent.
func (c *Client) JoinConsumerTeam(ctx context.Context, slug, token string) (JoinConsumerTeamResponse, error) {
	var out JoinConsumerTeamResponse
	return out, c.do(ctx, "POST", "/v1/consumer-signup/"+url.PathEscape(slug)+"/join", JoinConsumerTeamRequest{Token: token}, &out)
}

// ConsumerTeamUsage reads per-member usage over the last months months.
func (c *Client) ConsumerTeamUsage(ctx context.Context, slug string, months int) (ConsumerTeamUsageResponse, error) {
	var out ConsumerTeamUsageResponse
	return out, c.do(ctx, "GET", "/v1/consumer-team/"+url.PathEscape(slug)+"/usage?months="+strconv.Itoa(months), nil, &out)
}

// consumerCredentialPageRequest is a hosted-page write: the signed link
// token and, for a put, the value.
type consumerCredentialPageRequest struct {
	Token string `json:"token"`
	Value string `json:"value,omitempty"`
}

// ConsumerCredentialPageState reads the hosted credentials page's state with
// its signed link token. It needs no other credential.
func (c *Client) ConsumerCredentialPageState(ctx context.Context, slug, token string) (ConsumerCredentialsResponse, error) {
	var out ConsumerCredentialsResponse
	return out, c.do(ctx, "GET", "/v1/consumer-signup/"+url.PathEscape(slug)+"/credentials/state?token="+url.QueryEscape(token), nil, &out)
}

// PutConsumerCredentialFromPage stores a value with the hosted page's signed
// link token.
func (c *Client) PutConsumerCredentialFromPage(ctx context.Context, slug, name, token, value string) error {
	return c.do(ctx, "PUT", "/v1/consumer-signup/"+url.PathEscape(slug)+"/credentials/"+url.PathEscape(name), consumerCredentialPageRequest{Token: token, Value: value}, nil)
}

// DeleteConsumerCredentialFromPage removes a value with the hosted page's
// signed link token.
func (c *Client) DeleteConsumerCredentialFromPage(ctx context.Context, slug, name, token string) error {
	return c.do(ctx, "DELETE", "/v1/consumer-signup/"+url.PathEscape(slug)+"/credentials/"+url.PathEscape(name), consumerCredentialPageRequest{Token: token}, nil)
}

// ListConsumerKeys returns the credential metadata for an end-customer identity.
func (c *Client) ListConsumerKeys(ctx context.Context, slug, consumerID string) (ConsumerKeyListResponse, error) {
	var out ConsumerKeyListResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"/consumers/"+consumerID+"/keys", nil, &out)
}

// CreateConsumerKey issues a credential. The plaintext is returned only in this response.
func (c *Client) CreateConsumerKey(ctx context.Context, slug, consumerID string, req CreateConsumerKeyRequest) (ConsumerKeyResponse, error) {
	var out ConsumerKeyResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+slug+"/consumers/"+consumerID+"/keys", req, &out)
}

// RevokeConsumerKey revokes a credential while retaining its audit metadata.
func (c *Client) RevokeConsumerKey(ctx context.Context, slug, consumerID, keyID string) (ConsumerKeyResponse, error) {
	var out ConsumerKeyResponse
	return out, c.do(ctx, "DELETE", "/v1/apps/"+slug+"/consumers/"+consumerID+"/keys/"+keyID, nil, &out)
}

// UpsertDevSession creates or refreshes the stable developer preview for a
// project. Source is uploaded separately through the normal deploy surface.
func (c *Client) UpsertDevSession(ctx context.Context, project string, req UpsertDevSessionRequest) (DevSessionResponse, error) {
	return c.PutDevSessionsProject(ctx, project, req)
}

// PutDevSessionsProject is the path-shaped SDK method for
// PUT /v1/dev/sessions/{project}.
func (c *Client) PutDevSessionsProject(ctx context.Context, project string, req UpsertDevSessionRequest) (DevSessionResponse, error) {
	var out DevSessionResponse
	return out, c.do(ctx, "PUT", "/v1/dev/sessions/"+project, req, &out)
}

// GetDevSession reads a developer environment without renewing its lease.
// Pass an empty workspaceID only for a legacy account+project session.
func (c *Client) GetDevSession(ctx context.Context, project, workspaceID string) (DevSessionResponse, error) {
	return c.GetDevSessionsProject(ctx, project, workspaceID)
}

// GetDevPatchStatus reports whether a published developer live patch reached
// the running environment (GET /v1/dev/sessions/{project}/patches/{generation}).
func (c *Client) GetDevPatchStatus(ctx context.Context, project, workspaceID string, generation int64) (DevPatchStatusResponse, error) {
	return c.GetDevSessionsProjectPatchesGeneration(ctx, project, generation, workspaceID)
}

// GetDevSessionsProjectPatchesGeneration is the path-shaped SDK method for
// GET /v1/dev/sessions/{project}/patches/{generation}.
func (c *Client) GetDevSessionsProjectPatchesGeneration(ctx context.Context, project string, generation int64, workspaceID ...string) (DevPatchStatusResponse, error) {
	path := "/v1/dev/sessions/" + project + "/patches/" + strconv.FormatInt(generation, 10)
	if len(workspaceID) > 0 && workspaceID[0] != "" {
		path += "?" + url.Values{"workspace_id": {workspaceID[0]}}.Encode()
	}
	var out DevPatchStatusResponse
	return out, c.do(ctx, "GET", path, nil, &out)
}

// GetDevSessionsProject is the path-shaped SDK method for
// GET /v1/dev/sessions/{project}.
func (c *Client) GetDevSessionsProject(ctx context.Context, project string, workspaceID ...string) (DevSessionResponse, error) {
	path := "/v1/dev/sessions/" + project
	if len(workspaceID) > 0 && workspaceID[0] != "" {
		query := url.Values{"workspace_id": {workspaceID[0]}}
		path += "?" + query.Encode()
	}
	var out DevSessionResponse
	return out, c.do(ctx, "GET", path, nil, &out)
}

// DestroyDevSession tears down the developer preview for a project. Passing a
// workspace ID targets an isolated developer workspace; omission retains the
// legacy account+project behavior.
func (c *Client) DestroyDevSession(ctx context.Context, project string, workspaceID ...string) error {
	return c.DeleteDevSessionsProject(ctx, project, workspaceID...)
}

// DeleteDevSessionsProject is the path-shaped SDK method for
// DELETE /v1/dev/sessions/{project}.
func (c *Client) DeleteDevSessionsProject(ctx context.Context, project string, workspaceID ...string) error {
	path := "/v1/dev/sessions/" + project
	if len(workspaceID) > 0 && workspaceID[0] != "" {
		query := url.Values{"workspace_id": {workspaceID[0]}}
		path += "?" + query.Encode()
	}
	return c.do(ctx, "DELETE", path, nil, nil)
}

// DestroyDevSessionByApp stops a developer environment selected by its
// backing dev-* app slug instead of the local workspace, for environments
// whose checkout moved (DELETE /v1/dev/sessions/{project}?app=).
func (c *Client) DestroyDevSessionByApp(ctx context.Context, project, appSlug string) error {
	path := "/v1/dev/sessions/" + project + "?" + url.Values{"app": {appSlug}}.Encode()
	return c.do(ctx, "DELETE", path, nil, nil)
}

// GetDevSessions is the path-shaped SDK method for GET /v1/dev/sessions: the
// account's developer environments, wherever they were started.
func (c *Client) GetDevSessions(ctx context.Context) (DevSessionListResponse, error) {
	var out DevSessionListResponse
	return out, c.do(ctx, "GET", "/v1/dev/sessions", nil, &out)
}

// RegisterScenarioTest gives a run's developer sessions a private service
// namespace before source deployment. Registration is create-only.
func (c *Client) RegisterScenarioTest(ctx context.Context, runID string, req RegisterScenarioTestRequest) error {
	if req.CommandVersion != 0 && (req.CommandVersion != 1 || req.Simulation == nil) {
		return errors.New("contained commands require protocol version 1 and simulation enrollment")
	}
	if req.NetworkMode != "" && (req.NetworkMode != "contained" || req.WebhookMode != "capture") {
		return errors.New("contained rehearsal networking requires capture mode")
	}
	if req.ActionEvidenceVersion != 0 && ((req.ActionEvidenceVersion != ScenarioActionSnapshotVersion && req.ActionEvidenceVersion != ScenarioSimulationSnapshotVersion) || req.WebhookMode != "capture") {
		return errors.New("sealed action evidence requires capture mode and a supported evidence version")
	}
	simulationDigest := ""
	if req.Simulation != nil {
		if req.NetworkMode != "contained" || req.WebhookMode != "capture" || req.ActionEvidenceVersion != ScenarioSimulationSnapshotVersion {
			return errors.New("simulation requires contained networking and action evidence version 2")
		}
		names := make([]string, 0, len(req.Members))
		for _, m := range req.Members {
			names = append(names, m.Workload)
		}
		_, digest, err := NormalizeScenarioSimulationPlan(*req.Simulation, names)
		if err != nil {
			return err
		}
		simulationDigest = digest
	} else if req.ActionEvidenceVersion == ScenarioSimulationSnapshotVersion {
		return errors.New("action evidence version 2 requires simulation fixtures")
	}
	_, resumeDigest, err := ScenarioSuspendResumeEnrollment(req)
	if err != nil {
		return err
	}
	_, coldDigest, err := ScenarioColdStartEnrollment(req)
	if err != nil {
		return err
	}
	workDigest, err := validateScenarioManagedWorkEnrollment(req)
	if err != nil {
		return err
	}
	path := "/v1/dev/test-runs/" + runID
	if req.WebhookMode == "" {
		return c.do(ctx, "PUT", path, req, nil)
	}
	var out RegisterScenarioTestResponse
	if err := c.do(ctx, "PUT", path, req, &out); err != nil {
		return err
	}
	if out.SuspendResumeSHA256 != resumeDigest {
		return errors.New("server did not acknowledge the exact suspend/resume plan")
	}
	if out.ColdStartSHA256 != coldDigest {
		return errors.New("server did not acknowledge the exact cold-start plan")
	}
	if out.ManagedWorkSHA256 != workDigest {
		return errors.New("server did not acknowledge the exact managed-work plan")
	}
	if req.CommandVersion != 0 && out.CommandVersion != req.CommandVersion {
		return errors.New("server did not acknowledge contained command execution")
	}
	if req.Simulation != nil && out.RecorderVersion != 1 {
		return errors.New("server did not acknowledge durable rehearsal recorder support")
	}
	if out.SimulationSHA256 != simulationDigest {
		return errors.New("server did not acknowledge the exact rehearsal simulation fixtures")
	}
	if out.NetworkMode != req.NetworkMode {
		return errors.New("server did not acknowledge the requested rehearsal network containment")
	}
	if out.PolicyVersion != 1 || out.WebhookMode != req.WebhookMode {
		return errors.New("server did not acknowledge the requested rehearsal webhook capture policy")
	}
	if req.ActionEvidenceVersion != 0 && out.ActionEvidenceVersion != req.ActionEvidenceVersion {
		return errors.New("server did not acknowledge the requested sealed action evidence version")
	}
	return nil
}

// InjectScenarioTestChaos installs bounded HTTP and TCP faults for one isolated run.
func (c *Client) InjectScenarioTestChaos(ctx context.Context, runID string, req InjectScenarioTestChaosRequest) (InjectScenarioTestChaosResponse, error) {
	var out InjectScenarioTestChaosResponse
	return out, retryScenarioControl(ctx, func() error {
		out = InjectScenarioTestChaosResponse{}
		return c.do(ctx, "PUT", "/v1/dev/test-runs/"+runID+"/chaos", req, &out)
	})
}

// ClearScenarioTestChaos removes the active fault plan from a live scenario run.
func (c *Client) ClearScenarioTestChaos(ctx context.Context, runID string) error {
	return retryScenarioControl(ctx, func() error {
		return c.do(ctx, "DELETE", "/v1/dev/test-runs/"+runID+"/chaos", nil, nil)
	})
}

// scenarioControlRetryDelay is the first wait before retrying a scenario
// chaos call; tests shorten it.
var scenarioControlRetryDelay = time.Second

// retryScenarioControl retries the scenario chaos calls after a transport
// failure, up to three attempts. Both replace or remove the run's whole plan,
// so a repeat is safe. On production-us a cold `gregale test` run failed
// because one PUT met a connection reset at the edge (hunt #10).
func retryScenarioControl(ctx context.Context, call func() error) error {
	for attempt := 1; ; attempt++ {
		err := call()
		var apiErr *APIError
		if err == nil || attempt == 3 || errors.As(err, &apiErr) || !strings.Contains(err.Error(), "could not reach the API") {
			return err
		}
		select {
		case <-ctx.Done():
			return errors.Join(err, ctx.Err())
		case <-time.After(time.Duration(attempt) * scenarioControlRetryDelay):
		}
	}
}

// ScenarioTestChaosMatches returns bounded per-rule match counts for the
// current or most recently cleared plan in one isolated run.
func (c *Client) ScenarioTestChaosMatches(ctx context.Context, runID string) (ScenarioTestChaosMatchesResponse, error) {
	var out ScenarioTestChaosMatchesResponse
	return out, c.do(ctx, "GET", "/v1/dev/test-runs/"+runID+"/chaos/matches", nil, &out)
}

func (c *Client) DeleteScenarioTest(ctx context.Context, runID string) error {
	return c.do(ctx, "DELETE", "/v1/dev/test-runs/"+runID, nil, nil)
}

// RecordDevSync stores one safe edit-to-live receipt. Repeating a deployment
// ID returns the original row, so a CLI retry cannot double-count a sync.
func (c *Client) RecordDevSync(ctx context.Context, project string, req RecordDevSyncRequest) (DevSyncHistoryItem, error) {
	var out DevSyncHistoryItem
	return out, c.do(ctx, "POST", "/v1/dev/sessions/"+project+"/syncs", req, &out)
}

// GetDevSyncHistory returns the bounded, newest-first timing history for a
// project workspace. Omit workspaceID only for a legacy developer session.
func (c *Client) GetDevSyncHistory(ctx context.Context, project, workspaceID string, limit int) (DevSyncHistoryResponse, error) {
	query := url.Values{}
	if workspaceID != "" {
		query.Set("workspace_id", workspaceID)
	}
	if limit > 0 {
		query.Set("limit", strconv.Itoa(limit))
	}
	path := "/v1/dev/sessions/" + project + "/history"
	if encoded := query.Encode(); encoded != "" {
		path += "?" + encoded
	}
	var out DevSyncHistoryResponse
	return out, c.do(ctx, "GET", path, nil, &out)
}

// Deploy creates a deployment for an app slug (JSON variant).
// For tarball / dockerfile deploys use DeployMultipart.
func (c *Client) Deploy(ctx context.Context, slug string, req CreateDeploymentRequest) (DeploymentResponse, error) {
	var out DeploymentResponse
	return out, c.doWithHeaders(deploymentSubmissionContext(ctx), "POST", "/v1/apps/"+slug+"/deployments", req, &out, deploymentAttemptHeaders(ctx))
}

// PublishAppImage deploys a published digest from the configured project image
// repository. Repeated app/scope/digest deliveries return the original row.
func (c *Client) PublishAppImage(ctx context.Context, slug string, req CreateDeploymentRequest) (DeploymentResponse, error) {
	var out DeploymentResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+slug+"/image-published", req, &out)
}

// RetryDeploymentFromStage (ADR-117 §Production-ready follow-on,
// C2) inserts a fresh `deployments` row copying the failed
// deployment's input primitives and seeds the new row's
// stage_state.current to fromStage. Returns the new row's typed
// DeploymentResponse.
//
// The fromStage value MUST be one of the closed-6 stage
// vocabulary (source_download | dependency_restore | image_build
// | security_scan | snapshot_prepare | readiness). A typo or
// empty value surfaces as a 400 with an api.Problem whose code
// is api.CodeValidation. Cross-account probes return 404 (the
// same IDOR posture as GetDeployment / GetDeploymentStages).
//
// fromStage=source_download re-runs the entire pipeline
// (intentional — that's how a user "retry from the top" works).
//
// The route is keyed on the deployment id alone — the handler
// resolves the parent app via deployments.app_id, so the SDK
// caller (the CLI's `gregale deploys retry <id>`) doesn't need
// to know the slug.
func (c *Client) RetryDeploymentFromStage(ctx context.Context, id, fromStage string) (DeploymentResponse, error) {
	var out DeploymentResponse
	return out, c.do(ctx, "POST", "/v1/deployments/"+id+"/retry",
		RetryDeploymentRequest{FromStage: fromStage}, &out)
}

// GetDeployment returns a deployment by ID.
func (c *Client) GetDeployment(ctx context.Context, id string) (DeploymentResponse, error) {
	var out DeploymentResponse
	err := c.do(ctx, "GET", "/v1/deployments/"+id, nil, &out)
	return out, err
}

// GetLatestAppDeployment returns the newest deployment for one app. A 404
// means either the app is not visible to the caller or it has never deployed.
func (c *Client) GetLatestAppDeployment(ctx context.Context, slug string) (DeploymentResponse, error) {
	var out DeploymentResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"/deployments/latest", nil, &out)
}

// GetAppDeploymentSummary returns the release cockpit for one deployment:
// the deployment detail, its immediate predecessor, stable field-level
// changes, and the currently eligible rollback target.
func (c *Client) GetAppDeploymentSummary(ctx context.Context, slug, id string) (DeploymentSummaryResponse, error) {
	var out DeploymentSummaryResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"/deployments/"+id+"/summary", nil, &out)
}

// GetDeploymentScan returns the per-deploy grype CVE scan
// payload for one deployment (issue #464 / ADR-055). Returns
// the typed api.ScanResult envelope (status, severity counts,
// vulnerabilities, error). The handler returns 404 in three
// cases — deployment row missing, deployment belongs to a
// different account (IDOR-safe), or scan hasn't run yet —
// surfaced via the same ErrNotFound wrapping callers already
// branch on with errors.Is(err, api.ErrNotFound). Status
// is the closed enum (complete|failed|skipped); see
// pkg/api.ScanResult for the full wire shape.
func (c *Client) GetDeploymentScan(ctx context.Context, id string) (ScanResult, error) {
	var out ScanResult
	return out, c.do(ctx, "GET", "/v1/deployments/"+id+"/scan", nil, &out)
}

// GetDeploymentSecretScan returns the per-deploy image-layer
// secret-scan payload (PR-A). Same IDOR posture as
// GetDeploymentScan (404 on missing-deployment OR cross-account
// OR scan-pending). The wire shape is SecretScanResult — a
// closed-form {status, scanned_at, findings[], image_digest}
// envelope where the findings carry the per-finding layer
// label ("app" | "sidecar-<slug>") so the CLI / dashboard can
// attribute findings to the right image segment.
//
// Status is the closed enum (complete | complete_with_redactions)
// — distinct from the grype-side Status field on ScanResult
// because the two pipelines stamp separate audit rows.
func (c *Client) GetDeploymentSecretScan(ctx context.Context, id string) (SecretScanResult, error) {
	var out SecretScanResult
	return out, c.do(ctx, "GET", "/v1/deployments/"+id+"/secret-scan", nil, &out)
}

// GetDeploymentStages returns the closed-6-stage summary for a
// deployment (ADR-117 follow-up). Companion to GetDeployment (which
// returns the typed state.Deployment row) and the /logs SSE stream
// (which emits `event: stage` frames during a live deploy). This
// endpoint serves the post-stream summary use case — `gregale
// deploys show <id>` and the future dashboard widget.
//
// Wire shape: the same `state.StageState` JSON already stored on
// `deployments.stage_state` (migration 00302). The handler does NOT
// add a typed API DTO — the column's jsonb IS the wire. To avoid
// pulling the pkg/state import into pkg/api (which would create a
// cycle: pkg/state/memstore.go imports pkg/api for error codes), the
// SDK returns the raw jsonb; callers that want the typed view
// json.Unmarshal into state.StageState themselves. The closed
// vocabulary (`source_download` / `dependency_restore` / `image_build`
// / `security_scan` / `snapshot_prepare` / `readiness`) is enforced
// at the database layer by
// `deployments_stage_state_current_check`, so a malformed row would
// never reach the wire.
//
// 404 surfaces in three cases — deployment row missing, deployment
// belongs to a different account (IDOR-safe), or the deployment
// predates the migration backfill (unreachable in practice; the
// migration set NOT NULL DEFAULT on every existing row). All three
// are returned via the same ErrNotFound wrapping callers already
// branch on with errors.Is(err, api.ErrNotFound).
func (c *Client) GetDeploymentStages(ctx context.Context, id string) (json.RawMessage, error) {
	var out json.RawMessage
	return out, c.do(ctx, "GET", "/v1/deployments/"+id+"/stages", nil, &out)
}

// GetDeploymentURL (issue #976 / ADR-122 / SAFE-RELEASES-C.3) returns
// the per-deployment preview URL for one deployment. Wire call:
// GET /v1/deployments/{id}/url (returns the typed
// api.DeploymentPreviewURL envelope — Host and URL empty when the
// deployment isn't preview-active or the deployment-preview zone is
// disabled on this platform).
//
// Used by the dashboard's copy-URL chip + `gregale deploys show
// --url` to mint a link to a shareable preview surface without
// round-tripping gatewayd-internal. The 404 envelope mirrors
// GetDeploymentStages (cross-account probes are 404, never 403).
func (c *Client) GetDeploymentURL(ctx context.Context, id string) (DeploymentPreviewURL, error) {
	var out DeploymentPreviewURL
	return out, c.do(ctx, "GET", "/v1/deployments/"+id+"/url", nil, &out)
}

// PatchDeployment sets the per-deployment cold-wake floor override
// (issue #557 closure / ADR-072). MinInstances is the only mutable
// field on a deployment post-create — image / digest / overrides /
// sidecars stay immutable (a new deployment is the canonical way to
// change them). Pass MinInstances=0 to inherit from the parent app's
// floor; a positive value is the deployment's own floor. The handler
// validates against the parent app's plan MaxMinInstances cap.
func (c *Client) PatchDeployment(ctx context.Context, id string, req UpdateDeploymentRequest) (DeploymentResponse, error) {
	var out DeploymentResponse
	return out, c.do(ctx, "PATCH", "/v1/deployments/"+id, req, &out)
}

// GetBuildsIdProvenance returns the ADR-038 build_provenance row for
// a build id. Backs the `faas build provenance <id>` CLI command.
// The backend surfaces a missing row as a 404 with code
// build_provenance_not_found, which the SDK propagates as a
// *APIError — callers should check against apierr.Code() when the
// distinction matters (vs. a hard 404 "no such build").
//
// Method name: the sdk-coverage drift gate
// (cmd/sdk-coverage/main.go::deriveMethodName) auto-derives
// "Get<PathSegments>" from the route; for `GET /v1/builds/{id}/provenance`
// the natural form is `GetBuildsIdProvenance`. Renaming here is
// cheaper than pinning a methodRouteMap row that would diverge from
// every other /v1/{resource}/{id} SDK shape.
func (c *Client) GetBuildsIdProvenance(ctx context.Context, id string) (BuildProvenanceResponse, error) {
	var out BuildProvenanceResponse
	return out, c.do(ctx, "GET", "/v1/builds/"+id+"/provenance", nil, &out)
}

// GetBuildsIdSbom returns the CycloneDX SBOM for a build id
// (issue #299, ADR-038 Phase 3). Backs the `faas build sbom <id>`
// CLI command. The body is the raw CycloneDX 1.5 JSON the imaged
// populator wrote into storage at build-completion time; the SDK
// returns it as []byte (not a typed struct) so callers can hand it
// straight to `cyclonedx-cli validate` or to a dashboard renderer
// without an intermediate decode.
//
// Returns (nil, *APIError) when no SBOM exists for the build id —
// Phase-3 populator hasn't landed yet, the build predates the
// schema column, or the storage backend lost the artifact. The
// caller (CLI) surfaces this as a "no SBOM" hint.
func (c *Client) GetBuildsIdSbom(ctx context.Context, id string) ([]byte, error) {
	var out []byte
	return out, c.doBytes(ctx, "GET", "/v1/builds/"+id+"/sbom", nil, &out)
}

// GetBuildsId returns the lifecycle row for a build id (DEPLOY-PROV-6
// / ADR-089, issue #741). Backs `gregale build status <id>` and the
// CLI's SSE fallback pollBuildStatus loop.
//
// The 404 surface is "no such build" — both for non-existent ids
// and for cross-account probes (the server's IDOR chain collapses
// every negative path to a uniform 404). The SDK propagates the
// server's *APIError; callers can check apierr.Code() against
// CodeBuildNotFound when the distinction matters (e.g. for
// "follow manually" hints in the CLI).
//
// Method name: derived by cmd/sdk-coverage/main.go::deriveMethodName
// from `GET /v1/builds/{id}` → GetBuildsId. Mirrors the existing
// GetBuildsIdProvenance / GetBuildsIdSbom. No methodRouteMap entry
// needed; sdk-check fails if the derived name doesn't match.
func (c *Client) GetBuildsId(ctx context.Context, id string) (BuildResponse, error) {
	var out BuildResponse
	return out, c.do(ctx, "GET", "/v1/builds/"+id, nil, &out)
}

// GetBuilds returns a single page of builds across the
// authenticated account's deployments, ordered started_at DESC
// (nulls last; queued builds stay at the bottom of the first
// page). status="" means "any status". app="" means "any app".
// before is the opaque pagination cursor from a previous
// resp.NextBefore ("" for first page); limit is the page size
// (server clamps at 200, 0 means default).
//
// Cursor shape (post-review fix for issues #74 + #75): the wire
// format is "<started_at>|<id_hex>" — the id is the Build.ID of
// the last row on the previous page. The id tiebreaker solves
// two problems the original single-column cursor had:
//  1. queued builds (started_at IS NULL) had no anchor — the
//     cursor was always the last non-null row, which silently
//     dropped the queued tail across page boundaries.
//  2. whole-second wire precision truncates sub-second DB
//     started_at — two rows in the same wall-clock second
//     were always both bound by the same strict-less-than.
//
// The id tiebreaker makes the keyset comparison deterministic
// regardless of precision loss and lets queued-only pages
// still thread a cursor (the started_at segment is empty).
//
// The cursor is opaque — re-parse it on the wire side via the
// server's `?before=<cursor>` round-trip, not via time.Parse.
// See ADR-091 §3 + the code-review fix.
//
// Backs `gregale build list` and any CI script that wants
// "what's still running for app X" without scraping SSE
// (DEPLOY-PROV-6 follow-up / ADR-091, issue #741 close-out).
//
// Method name: derived by cmd/sdk-coverage/main.go::deriveMethodName
// from `GET /v1/builds` → GetBuilds. Matches the existing
// aggregate-from-all-apps convention (/v1/instances → GetInstances,
// /v1/secrets → GetSecrets, /v1/apps/metrics → GetAppsMetrics —
// see cmd/sdk-coverage/main.go:306-310). No methodRouteMap entry
// needed; sdk-check fails if the derived name doesn't match.
func (c *Client) GetBuilds(ctx context.Context, app, status, before string, limit int) (BuildListResponse, error) {
	var out BuildListResponse
	v := url.Values{}
	if app != "" {
		v.Set("app", app)
	}
	if status != "" {
		v.Set("status", status)
	}
	if before != "" {
		v.Set("before", before)
	}
	if limit > 0 {
		v.Set("limit", fmt.Sprintf("%d", limit))
	}
	path := "/v1/builds"
	if encoded := v.Encode(); encoded != "" {
		path += "?" + encoded
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// DeployMultipart ships a source tarball (with optional runtime +
// handler) to the multipart deploy endpoint. sourceName is the form
// filename apid sees in the multipart "source" part; pass the
// basename of the customer's file. source must implement io.Reader
// (e.g. *os.File, *bytes.Buffer). The caller is responsible for any
// pre-open security validation the surface requires — the SDK makes
// no assumptions about the file backend.
//
// For zero-knowledge of a customer file's provenance (the CLI's
// `faas deploy --tarball` refuses symlinks via openCustomerFile),
// wrap openCustomerFile before calling DeployMultipart.
func (c *Client) DeployMultipart(ctx context.Context, slug string, source io.Reader, sourceName, runtime, handler string, dockerfile bool, ann DeployAnnotations) (DeploymentResponse, error) {
	return c.DeployMultipartWithSourceRoot(ctx, slug, source, sourceName, runtime, handler, dockerfile, "", ann)
}

// DeployMultipartWithSourceRoot is the workspace-aware source upload path.
// sourceRoot is a repository-relative directory inside the uploaded archive;
// an empty value uses the app's configured root (the archive root for standalone
// apps). An explicit "." selects the archive root even for a nested app.
func (c *Client) DeployMultipartWithSourceRoot(ctx context.Context, slug string, source io.Reader, sourceName, runtime, handler string, dockerfile bool, sourceRoot string, ann DeployAnnotations) (DeploymentResponse, error) {
	ctx = deploymentSubmissionContext(ctx)
	storedRoot, err := normalizeMultipartSourceRoot(sourceRoot)
	if err != nil {
		return DeploymentResponse{}, fmt.Errorf("invalid source root: %w", err)
	}
	var b bytes.Buffer
	w := newMultipartWriterWithSourceRoot(&b, slug, dockerfile, runtime, handler, storedRoot, ann)
	fw, err := w.CreateFormFile("source", sourceName)
	if err != nil {
		return DeploymentResponse{}, fmt.Errorf("create form file: %w", err)
	}
	if _, err := io.Copy(fw, source); err != nil {
		return DeploymentResponse{}, fmt.Errorf("copy source: %w", err)
	}
	if err := w.Close(); err != nil {
		return DeploymentResponse{}, fmt.Errorf("close multipart writer: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, "POST", c.baseURL+"/v1/apps/"+slug+"/deployments", &b)
	if err != nil {
		return DeploymentResponse{}, err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	req.Header.Set("Content-Type", w.FormDataContentType())
	// DeployMultipart bypasses Client.do (multipart Content-Type wins
	// over the JSON default) and routes through the longer-timeout
	// upload client. Prefer a caller-supplied context key so a CLI retry
	// replays the same deployment; otherwise preserve the SDK's UUID
	// default. The file-open guard (if any) runs at the caller before
	// this mint, so a rejected path never produces a key on the wire.
	idempotencyKey := IdempotencyKeyFromContext(ctx)
	if idempotencyKey == "" {
		idempotencyKey = newUUIDv4()
	}
	req.Header.Set("Idempotency-Key", idempotencyKey)
	for key, values := range deploymentAttemptHeaders(ctx) {
		req.Header[key] = values
	}
	var out DeploymentResponse
	return out, c.doReq(c.uploadHTTP(), req, &out)
}

// DeployDevSource uploads either a complete developer source snapshot
// (baseRevision empty) or a delta against a previously accepted revision. The
// server always reconstructs a complete archive before normal deploy
// validation. A missing disposable base returns CodeDevSourceBaseMissing so
// callers can transparently retry with the complete snapshot.
func (c *Client) DeployDevSource(ctx context.Context, slug string, source io.Reader, sourceName, runtime, handler string, dockerfile bool, sourceRoot string, ann DeployAnnotations, baseRevision, targetRevision string, deleted []string) (DeploymentResponse, error) {
	ctx = deploymentSubmissionContext(ctx)
	storedRoot, err := normalizeMultipartSourceRoot(sourceRoot)
	if err != nil {
		return DeploymentResponse{}, fmt.Errorf("invalid source root: %w", err)
	}
	if targetRevision == "" {
		return DeploymentResponse{}, errors.New("developer source target revision is required")
	}
	var b bytes.Buffer
	w := newDevSourceMultipartWriter(&b, slug, dockerfile, runtime, handler, storedRoot, ann, baseRevision, targetRevision, deleted)
	fw, err := w.CreateFormFile("source", sourceName)
	if err != nil {
		return DeploymentResponse{}, fmt.Errorf("create form file: %w", err)
	}
	if _, err := io.Copy(fw, source); err != nil {
		return DeploymentResponse{}, fmt.Errorf("copy source: %w", err)
	}
	if err := w.Close(); err != nil {
		return DeploymentResponse{}, fmt.Errorf("close multipart writer: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, "POST", c.baseURL+"/v1/apps/"+slug+"/deployments/dev-source", &b)
	if err != nil {
		return DeploymentResponse{}, err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	req.Header.Set("Content-Type", w.FormDataContentType())
	// Like DeployTarball: a caller-supplied key and attempt identity let a
	// retried or timed-out sync replay or recover the same deployment
	// instead of starting a second build nobody can cancel.
	idempotencyKey := IdempotencyKeyFromContext(ctx)
	if idempotencyKey == "" {
		idempotencyKey = newUUIDv4()
	}
	req.Header.Set("Idempotency-Key", idempotencyKey)
	for key, values := range deploymentAttemptHeaders(ctx) {
		req.Header[key] = values
	}
	var out DeploymentResponse
	return out, c.doReq(c.uploadHTTP(), req, &out)
}

// DeployFromSourceRef is the headless CI deploy path (issue #739 /
// DEPLOY-PROV-4 / ADR-092). Caller supplies a GitHub repo slug and
// the ref they want to deploy — branch, tag, or 40-char SHA — and
// apid resolves the durable install, mints an install-token via
// githubd, fetches the codeload tarball, spools it under the
// per-plan SourceTarballMaxMB cap, and enqueues a build pinned to
// the resolved commit SHA. The full Idempotency-Key envelope is
// auto-minted by c.do; CI retries with the same key fold into one
// build row.
//
// Format: PR-A only supports "tarball". The field is required by
// the wire shape but the server enforces it; passing an empty
// string keeps callers forward-compat when a future format lands.
func (c *Client) DeployFromSourceRef(ctx context.Context, slug string, req SourceRefDeployRequest) (DeploymentResponse, error) {
	ctx = deploymentSubmissionContext(ctx)
	var out DeploymentResponse
	return out, c.doWithHeaders(ctx, "POST",
		"/v1/apps/"+slug+"/deployments/source-ref", req, &out, deploymentAttemptHeaders(ctx))
}

// DeployFromSourceTarball is the zero-config local-tarball deploy
// path (issue #961 / Mega-A PR-1). The caller (CLI) uploads a tarball
// it produced locally; apid does NOT consult github_installations
// and does NOT attempt a server-side git fetch. The CLI is the trust
// root for this path; see docs/adr/0XX-local-tarball-deploy-trust-
// root.md.
//
// tarballName is the form filename apid sees in the multipart
// "tarball" part (basename is fine). repo + ref are optional
// informational fields shipped as the JSON `sidecar` part; the
// build pipeline does NOT use them to fetch upstream.
//
// Idempotency-Key is auto-minted here so retries fold into one
// build row, mirroring DeployFromSourceRef.
func (c *Client) DeployFromSourceTarball(ctx context.Context, slug string, tarball io.Reader, tarballName string, sidecar SourceTarballDeployRequest) (DeploymentResponse, error) {
	ctx = deploymentSubmissionContext(ctx)
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	// tarball: file part. The CLI side wraps `packDirToTarGz` so the
	// shape is already §9-valid (≤10k files, no symlinks/.., absolute
	// paths stripped); the server's validateAndSpool validates again
	// before rename so the upload is defence-in-depth.
	fw, err := w.CreateFormFile("tarball", tarballName)
	if err != nil {
		return DeploymentResponse{}, fmt.Errorf("create form file: %w", err)
	}
	if _, err := io.Copy(fw, tarball); err != nil {
		return DeploymentResponse{}, fmt.Errorf("copy tarball: %w", err)
	}
	// Derive presence from the wire object so every supplied option, including
	// scheduling fields, survives without a separate field allowlist.
	sidecarJSON, err := json.Marshal(sidecar)
	if err != nil {
		return DeploymentResponse{}, fmt.Errorf("marshal sidecar: %w", err)
	}
	if string(sidecarJSON) != "{}" {
		if err := w.WriteField("sidecar", string(sidecarJSON)); err != nil {
			return DeploymentResponse{}, fmt.Errorf("write sidecar: %w", err)
		}
	}
	if err := w.Close(); err != nil {
		return DeploymentResponse{}, fmt.Errorf("close multipart writer: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, "POST", c.baseURL+"/v1/apps/"+slug+"/deployments/source-tarball", &b)
	if err != nil {
		return DeploymentResponse{}, err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	req.Header.Set("Content-Type", w.FormDataContentType())
	// Prefer a caller-supplied context key so a CLI retry replays the
	// original source-tarball deployment; otherwise preserve the SDK's
	// UUID default.
	idempotencyKey := IdempotencyKeyFromContext(ctx)
	if idempotencyKey == "" {
		idempotencyKey = newUUIDv4()
	}
	req.Header.Set("Idempotency-Key", idempotencyKey)
	for key, values := range deploymentAttemptHeaders(ctx) {
		req.Header[key] = values
	}

	var out DeploymentResponse
	return out, c.doReq(c.uploadHTTP(), req, &out)
}

// Diff returns a read-only preview of what a deploy would change
// without writing. CI calls this in the same job that calls
// Deploy; non-zero exit (or Blocking=true in the wire) means
// "don't deploy". Mirrors the CLI's `gregale deploy --diff --json`
// output byte-for-byte — a CI consumer parsing either path
// agrees.
//
// Read-only: auth chain on the server is apps:read or deploy:write (no
// MFA). The handler does not call CreateApp /
// CreateDeployment / anything in the write path.
func (c *Client) Diff(ctx context.Context, slug string, req DiffRequest) (DiffResponse, error) {
	var out DiffResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+slug+"/diff", req, &out)
}

// GetApp returns the app metadata for a slug.
func (c *Client) GetApp(ctx context.Context, slug string) (AppResponse, error) {
	var out AppResponse
	err := c.do(ctx, "GET", "/v1/apps/"+slug, nil, &out)
	return out, err
}

// GetAppImageBase returns the app's image base: the layers a local-image
// redeploy may leave out of its upload (ADR-20261127120000 amendment 1).
func (c *Client) GetAppImageBase(ctx context.Context, slug string) (ImageBase, error) {
	var out ImageBase
	err := c.do(ctx, "GET", "/v1/apps/"+url.PathEscape(slug)+"/image-base", nil, &out)
	return out, err
}

// GetAppsSlugPolicyStatus reports gateway application of app-cache changes,
// traffic weights, and edge-rule changes. Edge rules have their own revision
// sequence in the response. wait may be zero for a snapshot or up to 10
// seconds for a bounded server-side wait; a pending result remains possible
// on timeout. TrafficRuntime reports fresh compute gateway wiring separately
// from convergence; it does not attest request enforcement or backend health.
func (c *Client) GetAppsSlugPolicyStatus(ctx context.Context, slug string, wait time.Duration) (RuntimePolicyStatusResponse, error) {
	var out RuntimePolicyStatusResponse
	if wait < 0 || wait > 10*time.Second {
		return out, fmt.Errorf("runtime policy wait must be between 0 and 10 seconds")
	}
	path := "/v1/apps/" + slug + "/policy/status"
	if wait > 0 {
		path += "?wait=" + url.QueryEscape(wait.String())
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// GetAppsSlugFleetEdgePolicyStatus includes cross-app wildcard mutations in
// the edge-rule revision. Other response components retain their usual scope.
func (c *Client) GetAppsSlugFleetEdgePolicyStatus(ctx context.Context, slug string) (RuntimePolicyStatusResponse, error) {
	var out RuntimePolicyStatusResponse
	err := c.do(ctx, "GET", "/v1/apps/"+slug+"/policy/status?edge_rules_scope=fleet", nil, &out)
	return out, err
}

// GetAppsSlugAccountEdgePolicyStatus covers all app-owned rules of the
// authenticated app's account, with a conservative unknown-history floor.
func (c *Client) GetAppsSlugAccountEdgePolicyStatus(ctx context.Context, slug string) (RuntimePolicyStatusResponse, error) {
	var out RuntimePolicyStatusResponse
	err := c.do(ctx, "GET", "/v1/apps/"+slug+"/policy/status?edge_rules_scope=account", nil, &out)
	return out, err
}

// UpdateApp applies a partial update to an app.
func (c *Client) UpdateApp(ctx context.Context, slug string, req UpdateAppRequest) (AppResponse, error) {
	var out AppResponse
	return out, c.do(ctx, "PATCH", "/v1/apps/"+slug, req, &out)
}

func (c *Client) GetAppInEnvironment(ctx context.Context, slug, environment string) (AppResponse, error) {
	var out AppResponse
	if !ValidProjectEnvironmentSlug(environment) {
		return out, fmt.Errorf("invalid project environment")
	}
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"?environment="+url.QueryEscape(environment), nil, &out)
}

// GetAppInEnvironmentRevision returns the revision observed with the settings.
// Callers merging nested configuration should pass it to the guarded update.
func (c *Client) GetAppInEnvironmentRevision(ctx context.Context, slug, environment string) (AppResponse, int64, error) {
	var out AppResponse
	if !ValidProjectEnvironmentSlug(environment) {
		return out, 0, fmt.Errorf("invalid project environment")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/v1/apps/"+slug+"?environment="+url.QueryEscape(environment), nil)
	if err != nil {
		return out, 0, err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	req.Header.Set("Accept", "application/json")
	var revision int64
	var revisionErr error
	err = c.doReqWithSuccess(c.http, req, &out, func(response *http.Response) bool {
		if response.StatusCode < 200 || response.StatusCode >= 300 {
			return false
		}
		revision, revisionErr = strconv.ParseInt(response.Header.Get("X-Gregale-Workload-Revision"), 10, 64)
		if revisionErr == nil && revision < 0 {
			revisionErr = fmt.Errorf("negative workload revision")
		}
		return true
	})
	if err != nil {
		return out, 0, err
	}
	if revisionErr != nil {
		return out, 0, fmt.Errorf("API did not return a valid workload revision: %w", revisionErr)
	}
	return out, revision, nil
}

func (c *Client) UpdateAppInEnvironment(ctx context.Context, slug, environment string, req UpdateAppRequest) (AppResponse, error) {
	var out AppResponse
	if !ValidProjectEnvironmentSlug(environment) {
		return out, fmt.Errorf("invalid project environment")
	}
	return out, c.do(ctx, "PATCH", "/v1/apps/"+slug+"?environment="+url.QueryEscape(environment), req, &out)
}

func (c *Client) UpdateAppInEnvironmentAtRevision(ctx context.Context, slug, environment string, expectedRevision int64, req UpdateAppRequest) (AppResponse, error) {
	var out AppResponse
	if !ValidProjectEnvironmentSlug(environment) || expectedRevision < 0 {
		return out, fmt.Errorf("invalid project environment or workload revision")
	}
	headers := http.Header{"If-Workload-Revision": []string{strconv.FormatInt(expectedRevision, 10)}}
	return out, c.doWithHeaders(ctx, "PATCH", "/v1/apps/"+slug+"?environment="+url.QueryEscape(environment), req, &out, headers)
}

// RenameApp swaps an app's slug atomically (issue #63).
func (c *Client) RenameApp(ctx context.Context, oldSlug, newSlug string) (AppResponse, error) {
	var out AppResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+oldSlug+"/rename",
		RenameAppRequest{NewSlug: newSlug}, &out)
}

// DeleteApp removes an app.
func (c *Client) DeleteApp(ctx context.Context, slug string) error {
	return c.do(ctx, "DELETE", "/v1/apps/"+slug, nil, nil)
}

// RestoreApp brings a soft-deleted app back before its grace deadline.
func (c *Client) RestoreApp(ctx context.Context, slug string) (AppResponse, error) {
	var out AppResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+slug+"/restore", nil, &out)
}

// DestroyPreview tears down a preview app (issue #961 Mega-C
// PR-1, leaf 3). Distinct from DeleteApp because the preview
// teardown also stamps apps.preview_pr_state='torn_down' so the
// janitor doesn't re-process the row, and emits a distinct audit
// kind (preview.destroyed_by_customer vs app.deleted). The slug
// must identify a preview app (PreviewOfSlug != "") — a
// production slug returns 404, not 204.
func (c *Client) DestroyPreview(ctx context.Context, slug string) error {
	return c.do(ctx, "POST", "/v1/preview/"+slug+"/destroy", nil, nil)
}

// ScanProject ships a source tarball to the dry-run endpoint without a
// GitHub project binding. It preserves the original SDK shape; callers that
// need push reconciliation should use ScanProjectWithBinding.
func (c *Client) ScanProject(
	ctx context.Context,
	source io.Reader, sourceName, projectSlug, productionBranch string,
	installID int64, only, exclude []string, persistExclude, noTriggers bool,
) (PlanResponse, error) {
	return c.ScanProjectWithBinding(ctx, source, sourceName, projectSlug, "", productionBranch,
		installID, only, exclude, persistExclude, noTriggers)
}

// ScanProjectWithBinding is ScanProject with the repository identity needed
// for GitHub push reconciliation.
func (c *Client) ScanProjectWithBinding(
	ctx context.Context,
	source io.Reader, sourceName, projectSlug, repoFullName, productionBranch string,
	installID int64, only, exclude []string, persistExclude, noTriggers bool,
) (PlanResponse, error) {
	return c.ScanProjectWithBindingEnvironment(ctx, source, sourceName, projectSlug, repoFullName, productionBranch,
		installID, only, exclude, persistExclude, noTriggers, "")
}

// ScanProjectWithBindingEnvironment scans a project while selecting a
// registered project environment. The environment is carried through the
// plan token so apply cannot target a different environment than the scan.
func (c *Client) ScanProjectWithBindingEnvironment(
	ctx context.Context,
	source io.Reader, sourceName, projectSlug, repoFullName, productionBranch string,
	installID int64, only, exclude []string, persistExclude, noTriggers bool,
	environment string,
	platformTenantRequired ...*bool,
) (PlanResponse, error) {
	if projectSafeReleaseRequested(ctx) && environment == "" {
		environment = "production"
	}
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	if err := writeProjectMultipartFields(w, source, sourceName, projectSlug, repoFullName, productionBranch, installID, only, exclude, persistExclude, noTriggers, environment); err != nil {
		return PlanResponse{}, fmt.Errorf("build multipart: %w", err)
	}
	if raw := projectReleaseConfigFromContext(ctx); len(raw) > 0 {
		if err := w.WriteField("release_config", string(raw)); err != nil {
			return PlanResponse{}, fmt.Errorf("build release configuration field: %w", err)
		}
	}
	if err := writeProjectTenantPolicy(w, platformTenantRequired); err != nil {
		return PlanResponse{}, fmt.Errorf("build tenant policy field: %w", err)
	}
	if err := writeProjectAppSlugPrefix(ctx, w); err != nil {
		return PlanResponse{}, fmt.Errorf("build app name prefix field: %w", err)
	}
	if err := writeProjectAdopt(ctx, w); err != nil {
		return PlanResponse{}, fmt.Errorf("build adopt field: %w", err)
	}
	if err := writeProjectLocalImages(ctx, w); err != nil {
		return PlanResponse{}, fmt.Errorf("build local images field: %w", err)
	}
	if err := writeProjectImagePins(ctx, w); err != nil {
		return PlanResponse{}, fmt.Errorf("build image pins field: %w", err)
	}
	if err := writeProjectRegistryCredentials(ctx, w); err != nil {
		return PlanResponse{}, fmt.Errorf("build registry credentials field: %w", err)
	}
	if err := w.Close(); err != nil {
		return PlanResponse{}, fmt.Errorf("close multipart writer: %w", err)
	}
	scanPath, err := c.projectRoute("/v1/projects/scan")
	if err != nil {
		return PlanResponse{}, err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", c.baseURL+scanPath, &b)
	if err != nil {
		return PlanResponse{}, err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	req.Header.Set("Content-Type", w.FormDataContentType())
	if projectSafeReleaseRequested(ctx) {
		req.Header.Set(ProjectSafeReleaseHeader, projectSafeReleaseMode(ctx))
		if projectServiceAdditionsRequested(ctx) {
			req.Header.Set(ProjectAddServicesHeader, "required")
		}
		if projectStabilizationRequested(ctx) {
			req.Header.Set(ProjectStabilizationHeader, "required")
		}
		if projectProgressiveRequested(ctx) {
			req.Header.Set(ProjectProgressiveHeader, "required")
		}
		if projectWorkerHealthRequested(ctx) {
			req.Header.Set(ProjectWorkerHealthHeader, "required")
		}
	}
	var out PlanResponse
	return out, c.doReq(c.uploadHTTP(), req, &out)
}

// ScanProjectSourceRef resolves a connected GitHub installation on the
// control plane and scans the fetched commit without exposing an installation
// token to the CLI.
func (c *Client) ScanProjectSourceRef(ctx context.Context, request ProjectSourceRefScanRequest) (PlanResponse, error) {
	var out PlanResponse
	return out, c.do(ctx, "POST", "/v1/projects/scan/source-ref", request, &out)
}

// ApplyProjectPlan ships the same multipart body as ScanProject without a
// GitHub project binding. It preserves the original SDK shape; callers that
// need push reconciliation should use ApplyProjectPlanWithBinding.
func (c *Client) ApplyProjectPlan(
	ctx context.Context,
	planToken string,
	source io.Reader, sourceName, projectSlug, productionBranch string,
	installID int64, only, exclude []string, persistExclude, noTriggers bool,
) (ApplyResponse, error) {
	return c.ApplyProjectPlanWithBinding(ctx, planToken, source, sourceName, projectSlug, "", productionBranch,
		installID, only, exclude, persistExclude, noTriggers)
}

// ApplyProjectPlanWithBinding applies a project plan while carrying the
// repository identity needed for GitHub push reconciliation.
func (c *Client) ApplyProjectPlanWithBinding(
	ctx context.Context,
	planToken string,
	source io.Reader, sourceName, projectSlug, repoFullName, productionBranch string,
	installID int64, only, exclude []string, persistExclude, noTriggers bool,
) (ApplyResponse, error) {
	return c.ApplyProjectPlanWithBindingEnvironment(ctx, planToken, source, sourceName, projectSlug, repoFullName, productionBranch,
		installID, only, exclude, persistExclude, noTriggers, "")
}

// ApplyProjectPlanWithBindingEnvironment applies a scanned project to the
// same registered environment that was used during scanning.
func (c *Client) ApplyProjectPlanWithBindingEnvironment(
	ctx context.Context,
	planToken string,
	source io.Reader, sourceName, projectSlug, repoFullName, productionBranch string,
	installID int64, only, exclude []string, persistExclude, noTriggers bool,
	environment string,
) (ApplyResponse, error) {
	return c.ApplyProjectPlanWithBindingEnvironmentApproval(ctx, planToken, source, sourceName, projectSlug, repoFullName, productionBranch,
		installID, only, exclude, persistExclude, noTriggers, environment, "")
}

// ApplyProjectPlanWithBindingEnvironmentApproval applies a plan and, when
// needed, carries the short-lived approval for a protected environment.
func (c *Client) ApplyProjectPlanWithBindingEnvironmentApproval(
	ctx context.Context,
	planToken string,
	source io.Reader, sourceName, projectSlug, repoFullName, productionBranch string,
	installID int64, only, exclude []string, persistExclude, noTriggers bool,
	environment, approvalToken string,
	platformTenantRequired ...*bool,
) (ApplyResponse, error) {
	return c.applyProjectPlan(ctx, planToken, source, sourceName, projectSlug, repoFullName, productionBranch,
		installID, only, exclude, persistExclude, noTriggers, environment, approvalToken, nil, nil, platformTenantRequired...)
}

// ApplyProjectPlanWithSecrets seals the bundle for every selected workload before
// admitting any builds. Values are sent only in the apply body, never in source.
func (c *Client) ApplyProjectPlanWithSecrets(
	ctx context.Context, planToken string,
	source io.Reader, sourceName, projectSlug, repoFullName, productionBranch string,
	installID int64, only, exclude []string, persistExclude, noTriggers bool,
	environment, approvalToken string, secrets map[string]string, platformTenantRequired ...*bool,
) (ApplyResponse, error) {
	return c.applyProjectPlan(ctx, planToken, source, sourceName, projectSlug, repoFullName, productionBranch,
		installID, only, exclude, persistExclude, noTriggers, environment, approvalToken, secrets, nil, platformTenantRequired...)
}

// ApplyProjectPlanWithInitialSecrets seals initial workload configuration on
// the server before any selected workload's first build is enqueued.
func (c *Client) ApplyProjectPlanWithInitialSecrets(
	ctx context.Context, planToken string,
	source io.Reader, sourceName, projectSlug, repoFullName, productionBranch string,
	installID int64, only, exclude []string, persistExclude, noTriggers bool,
	environment, approvalToken string, initialSecrets ProjectInitialSecrets,
	platformTenantRequired ...*bool,
) (ApplyResponse, error) {
	return c.applyProjectPlan(ctx, planToken, source, sourceName, projectSlug, repoFullName, productionBranch,
		installID, only, exclude, persistExclude, noTriggers, environment, approvalToken, nil, initialSecrets, platformTenantRequired...)
}

func (c *Client) applyProjectPlan(
	ctx context.Context, planToken string,
	source io.Reader, sourceName, projectSlug, repoFullName, productionBranch string,
	installID int64, only, exclude []string, persistExclude, noTriggers bool,
	environment, approvalToken string, secrets map[string]string, initialSecrets ProjectInitialSecrets,
	platformTenantRequired ...*bool,
) (ApplyResponse, error) {
	if projectSafeReleaseRequested(ctx) && environment == "" {
		environment = "production"
	}
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	if err := writeProjectMultipartFields(w, source, sourceName, projectSlug, repoFullName, productionBranch, installID, only, exclude, persistExclude, noTriggers, environment, approvalToken, OverrideFreezeFromContext(ctx)); err != nil {
		return ApplyResponse{}, fmt.Errorf("build multipart: %w", err)
	}
	if raw := projectReleaseConfigFromContext(ctx); len(raw) > 0 {
		if err := w.WriteField("release_config", string(raw)); err != nil {
			return ApplyResponse{}, fmt.Errorf("build release configuration field: %w", err)
		}
	}
	if err := writeProjectTenantPolicy(w, platformTenantRequired); err != nil {
		return ApplyResponse{}, fmt.Errorf("build tenant policy field: %w", err)
	}
	if err := writeProjectLocalImages(ctx, w); err != nil {
		return ApplyResponse{}, fmt.Errorf("build local images field: %w", err)
	}
	if err := writeProjectImagePins(ctx, w); err != nil {
		return ApplyResponse{}, fmt.Errorf("build image pins field: %w", err)
	}
	if err := writeProjectRegistryCredentials(ctx, w); err != nil {
		return ApplyResponse{}, fmt.Errorf("build registry credentials field: %w", err)
	}
	if len(secrets) > 0 {
		payload, err := json.Marshal(secrets)
		if err != nil {
			return ApplyResponse{}, fmt.Errorf("encode project secrets: %w", err)
		}
		if err := w.WriteField("secrets", string(payload)); err != nil {
			return ApplyResponse{}, fmt.Errorf("build secrets field: %w", err)
		}
	}
	if len(initialSecrets) > 0 {
		body, err := json.Marshal(initialSecrets)
		if err != nil {
			return ApplyResponse{}, fmt.Errorf("encode initial project configuration: %w", err)
		}
		if err := w.WriteField("initial_secrets", string(body)); err != nil {
			return ApplyResponse{}, fmt.Errorf("write initial project configuration: %w", err)
		}
	}
	if err := w.Close(); err != nil {
		return ApplyResponse{}, fmt.Errorf("close multipart writer: %w", err)
	}
	applyPath, err := c.projectRoute(projectApplyRequestPath(ctx))
	if err != nil {
		return ApplyResponse{}, err
	}
	endpoint := c.baseURL + applyPath
	if planToken != "" {
		endpoint += "?plan_token=" + url.QueryEscape(planToken)
	}
	req, err := http.NewRequestWithContext(ctx, "POST", endpoint, &b)
	if err != nil {
		return ApplyResponse{}, err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	req.Header.Set("Content-Type", w.FormDataContentType())
	// Multipart project applies bypass Client.do because the request body
	// carries a file. Preserve the caller's logical retry key just like the
	// JSON and single-app multipart paths; only mint a key for legacy callers
	// that did not attach one to the context.
	idempotencyKey := IdempotencyKeyFromContext(ctx)
	if idempotencyKey == "" {
		idempotencyKey = newUUIDv4()
	}
	req.Header.Set("Idempotency-Key", idempotencyKey)
	for key, values := range deploymentAttemptHeaders(ctx) {
		req.Header[key] = values
	}
	if retry := projectRetryHeader(ctx); retry != "" {
		req.Header.Set(ProjectRetryHeader, retry)
	}
	if projectSafeReleaseRequested(ctx) {
		req.Header.Set(ProjectSafeReleaseHeader, projectSafeReleaseMode(ctx))
		if projectServiceAdditionsRequested(ctx) {
			req.Header.Set(ProjectAddServicesHeader, "required")
		}
		if projectStabilizationRequested(ctx) {
			req.Header.Set(ProjectStabilizationHeader, "required")
		}
		if projectProgressiveRequested(ctx) {
			req.Header.Set(ProjectProgressiveHeader, "required")
		}
		if projectWorkerHealthRequested(ctx) {
			req.Header.Set(ProjectWorkerHealthHeader, "required")
		}
	}
	var out ApplyResponse
	return out, c.doReq(c.uploadHTTP(), req, &out)
}

// ApplyCachedProjectPlan deploys exactly the account-owned source from scan.
func (c *Client) ApplyCachedProjectPlan(ctx context.Context, request ApplyCachedProjectPlanRequest) (ApplyResponse, error) {
	var out ApplyResponse
	return out, c.do(ctx, http.MethodPost, "/v1/projects/apply-plan", request, &out)
}

// DeleteDeploymentScopeExclusion drops a single persisted
// --exclude row from deployment_scope_exclusions (ADR-124
// code-review fix #2). The CLI's `gregale deployments exclude clear
// --slug=...` calls into here as the operator-grade escape hatch
// when a persisted slug no longer exists in the repo and is
// blocking deploys. The server returns 404 with Problem
// code="scope_exclusion_not_found" when no row matches; the CLI
// branches on that via errors.As(&*api.APIError) to render
// "already clear" rather than surface a hard error.
func (c *Client) DeleteDeploymentScopeExclusion(ctx context.Context, projectSlug, slug string) error {
	path := "/v1/projects/" + url.PathEscape(projectSlug) + "/exclusions/" + url.PathEscape(slug)
	return c.do(ctx, "DELETE", path, nil, nil)
}

// CreateProject creates an empty project with a production environment. The
// first deploy into it reuses it.
func (c *Client) CreateProject(ctx context.Context, req CreateProjectRequest) (ProjectResponse, error) {
	var out ProjectResponse
	return out, c.do(ctx, http.MethodPost, "/v1/projects/create", req, &out)
}

// ListProjects returns durable projects owned by the current account.
func (c *Client) ListProjects(ctx context.Context) ([]ProjectSummaryResponse, error) {
	var out []ProjectSummaryResponse
	return out, c.do(ctx, http.MethodGet, "/v1/projects", nil, &out)
}

// GetProject returns one project with workloads and recovery metadata.
func (c *Client) GetProject(ctx context.Context, slug string) (ProjectResponse, error) {
	var out ProjectResponse
	return out, c.do(ctx, http.MethodGet, "/v1/projects/"+url.PathEscape(slug), nil, &out)
}

// GetProjectWithRollback requests exact production deployment membership.
func (c *Client) GetProjectWithRollback(ctx context.Context, slug string) (ProjectResponse, error) {
	var out ProjectResponse
	return out, c.do(ctx, http.MethodGet, "/v1/projects/"+url.PathEscape(slug)+"?include_rollback=true", nil, &out)
}

// UpdateProject changes a project's repository or production branch.
func (c *Client) UpdateProject(ctx context.Context, slug string, req UpdateProjectRequest) (ProjectResponse, error) {
	var out ProjectResponse
	return out, c.do(ctx, http.MethodPatch, "/v1/projects/"+url.PathEscape(slug), req, &out)
}

// AddAppToProject moves the standalone app into the project
// (ADR-20261219113705) and returns the moved app.
func (c *Client) AddAppToProject(ctx context.Context, project string, req AddProjectAppRequest) (AppResponse, error) {
	var out AppResponse
	return out, c.do(ctx, http.MethodPost, "/v1/projects/"+url.PathEscape(project)+"/apps", req, &out)
}

// StopAppScope stops serving a standalone app's non-production scope
// (ADR-20261219113705 amendment 1).
func (c *Client) StopAppScope(ctx context.Context, app, scope string) (StopAppScopeResponse, error) {
	var out StopAppScopeResponse
	path := "/v1/apps/" + url.PathEscape(app) + "/environments/" + url.PathEscape(scope) + "/stop"
	return out, c.do(ctx, http.MethodPost, path, nil, &out)
}

// ListProjectEnvironments returns the durable environment registry for a
// project.
func (c *Client) ListProjectEnvironments(ctx context.Context, projectSlug string) ([]ProjectEnvironmentResponse, error) {
	var out []ProjectEnvironmentResponse
	path := "/v1/projects/" + url.PathEscape(projectSlug) + "/environments"
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}

// GetProjectEnvironment returns one durable project environment.
func (c *Client) GetProjectEnvironment(ctx context.Context, projectSlug, environmentSlug string) (ProjectEnvironmentResponse, error) {
	var out ProjectEnvironmentResponse
	path := "/v1/projects/" + url.PathEscape(projectSlug) + "/environments/" + url.PathEscape(environmentSlug)
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}

// GetProjectEnvironmentDeletionPlan returns the environment with the databases
// and buckets that deleting it removes. Deletion is nil from an older server.
func (c *Client) GetProjectEnvironmentDeletionPlan(ctx context.Context, projectSlug, environmentSlug string) (ProjectEnvironmentResponse, error) {
	var out ProjectEnvironmentResponse
	path := "/v1/projects/" + url.PathEscape(projectSlug) + "/environments/" + url.PathEscape(environmentSlug) + "?include=deletion"
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}

// GetProjectEnvironmentReleases returns the current non-secret live release
// inventory for every workload in one project environment.
func (c *Client) GetProjectEnvironmentReleases(ctx context.Context, projectSlug, environmentSlug string) (ProjectEnvironmentReleaseListResponse, error) {
	var out ProjectEnvironmentReleaseListResponse
	path := "/v1/projects/" + url.PathEscape(projectSlug) + "/environments/" + url.PathEscape(environmentSlug) + "/releases"
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}

// PublishProjectReleaseSet atomically activates a complete project deployment graph.
func (c *Client) PublishProjectReleaseSet(ctx context.Context, projectSlug, environmentSlug string, req PublishProjectReleaseSetRequest) (ProjectReleaseSetResponse, error) {
	var out ProjectReleaseSetResponse
	path := "/v1/projects/" + url.PathEscape(projectSlug) + "/environments/" + url.PathEscape(environmentSlug) + "/release-sets"
	return out, c.do(ctx, http.MethodPost, path, req, &out)
}

// CreateProjectEnvironmentQualification records closed-schema health and
// smoke results for the exact active source release set.
func (c *Client) CreateProjectEnvironmentQualification(ctx context.Context, projectSlug, environmentSlug string, req CreateProjectEnvironmentQualificationRequest) (ProjectEnvironmentQualificationResponse, error) {
	var out ProjectEnvironmentQualificationResponse
	path := "/v1/projects/" + url.PathEscape(projectSlug) + "/environments/" + url.PathEscape(environmentSlug) + "/qualifications"
	return out, c.do(ctx, http.MethodPost, path, req, &out)
}

// GetProjectEnvironmentState returns the effective configuration, release,
// variable, safe secret metadata, and managed bindings for one environment.
func (c *Client) GetProjectEnvironmentState(ctx context.Context, projectSlug, environmentSlug string) (ProjectEnvironmentStateResponse, error) {
	var out ProjectEnvironmentStateResponse
	path := "/v1/projects/" + url.PathEscape(projectSlug) + "/environments/" + url.PathEscape(environmentSlug) + "/state"
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}

// GetProjectEnvironmentDiff returns a unified effective-state comparison.
func (c *Client) GetProjectEnvironmentDiff(ctx context.Context, projectSlug, targetEnvironment, sourceEnvironment string) (ProjectEnvironmentDiffResponse, error) {
	var out ProjectEnvironmentDiffResponse
	path := "/v1/projects/" + url.PathEscape(projectSlug) + "/environments/" + url.PathEscape(targetEnvironment) + "/diff?from=" + url.QueryEscape(sourceEnvironment)
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}

// CreateProjectEnvironment adds a named environment to a project.
func (c *Client) CreateProjectEnvironment(ctx context.Context, projectSlug string, req CreateProjectEnvironmentRequest) (ProjectEnvironmentResponse, error) {
	if req.Full {
		return c.CreateFullProjectEnvironmentClone(ctx, projectSlug, req)
	}
	var out ProjectEnvironmentResponse
	path := "/v1/projects/" + url.PathEscape(projectSlug) + "/environments"
	c, ctx = c.longOperation(ctx)
	return out, c.do(ctx, http.MethodPost, path, req, &out)
}

// UpdateProjectEnvironment changes only the protection policy for an
// environment. Runtime and deployment behavior are intentionally unchanged by
// this registry surface.
func (c *Client) UpdateProjectEnvironment(ctx context.Context, projectSlug, environmentSlug string, req UpdateProjectEnvironmentRequest) (ProjectEnvironmentResponse, error) {
	var out ProjectEnvironmentResponse
	path := "/v1/projects/" + url.PathEscape(projectSlug) + "/environments/" + url.PathEscape(environmentSlug)
	return out, c.do(ctx, http.MethodPatch, path, req, &out)
}

// DeleteProjectEnvironment removes an unused project environment. Gregale
// rejects production, protected, and environments with live releases.
func (c *Client) DeleteProjectEnvironment(ctx context.Context, projectSlug, environmentSlug string) error {
	path := "/v1/projects/" + url.PathEscape(projectSlug) + "/environments/" + url.PathEscape(environmentSlug)
	return c.do(ctx, http.MethodDelete, path, nil, nil)
}

// DeleteProjectEnvironmentRetiringDeployments deletes the environment and
// stops and removes its deployments in the same transaction (prod hunt r89).
func (c *Client) DeleteProjectEnvironmentRetiringDeployments(ctx context.Context, projectSlug, environmentSlug string) error {
	path := "/v1/projects/" + url.PathEscape(projectSlug) + "/environments/" + url.PathEscape(environmentSlug) + "?retire_deployments=true"
	return c.do(ctx, http.MethodDelete, path, nil, nil)
}

// DeleteProjectsSlugEnvironmentsEnvironment is the route-shaped alias used by
// the SDK coverage contract. Prefer DeleteProjectEnvironment for new callers.
func (c *Client) DeleteProjectsSlugEnvironmentsEnvironment(ctx context.Context, projectSlug, environmentSlug string) error {
	return c.DeleteProjectEnvironment(ctx, projectSlug, environmentSlug)
}

// GetProjectEnvironmentConfig returns the latest non-secret configuration
// snapshot for one project environment. An unconfigured environment returns
// version zero with an empty object and its canonical empty hash.
func (c *Client) GetProjectEnvironmentConfig(ctx context.Context, projectSlug, environmentSlug string) (ProjectEnvironmentConfigResponse, error) {
	var out ProjectEnvironmentConfigResponse
	path := "/v1/projects/" + url.PathEscape(projectSlug) + "/environments/" + url.PathEscape(environmentSlug) + "/config"
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}

// UpdateProjectEnvironmentConfig appends an immutable non-secret
// configuration version for one project environment.
func (c *Client) UpdateProjectEnvironmentConfig(ctx context.Context, projectSlug, environmentSlug string, req UpdateProjectEnvironmentConfigRequest) (ProjectEnvironmentConfigResponse, error) {
	var out ProjectEnvironmentConfigResponse
	path := "/v1/projects/" + url.PathEscape(projectSlug) + "/environments/" + url.PathEscape(environmentSlug) + "/config"
	return out, c.do(ctx, http.MethodPut, path, req, &out)
}

// UpdateProjectEnvironmentRoutes replaces a workload's declared-route contract
// in one registered project environment.
func (c *Client) UpdateProjectEnvironmentRoutes(ctx context.Context, projectSlug, environmentSlug, workloadSlug string, req UpdateProjectEnvironmentRoutePolicyRequest) (ProjectEnvironmentRoutePolicyResponse, error) {
	var out ProjectEnvironmentRoutePolicyResponse
	path := "/v1/projects/" + url.PathEscape(projectSlug) + "/environments/" + url.PathEscape(environmentSlug) + "/workloads/" + url.PathEscape(workloadSlug) + "/routes"
	return out, c.do(ctx, http.MethodPut, path, req, &out)
}

// PutProjectsSlugEnvironmentsEnvironmentWorkloadsWorkloadRoutes is the
// route-shaped SDK coverage alias. Prefer UpdateProjectEnvironmentRoutes.
func (c *Client) PutProjectsSlugEnvironmentsEnvironmentWorkloadsWorkloadRoutes(ctx context.Context, projectSlug, environmentSlug, workloadSlug string, req UpdateProjectEnvironmentRoutePolicyRequest) (ProjectEnvironmentRoutePolicyResponse, error) {
	return c.UpdateProjectEnvironmentRoutes(ctx, projectSlug, environmentSlug, workloadSlug, req)
}

// UpdateProjectEnvironmentPolicies replaces headers/CORS rules for a stable
// named-environment workload URL without changing app-wide edge rules.
func (c *Client) UpdateProjectEnvironmentPolicies(ctx context.Context, projectSlug, environmentSlug, workloadSlug string, req UpdateProjectEnvironmentEdgePolicyRequest) (ProjectEnvironmentEdgePolicyResponse, error) {
	var out ProjectEnvironmentEdgePolicyResponse
	path := "/v1/projects/" + url.PathEscape(projectSlug) + "/environments/" + url.PathEscape(environmentSlug) + "/workloads/" + url.PathEscape(workloadSlug) + "/policies"
	return out, c.do(ctx, http.MethodPut, path, req, &out)
}

// PutProjectsSlugEnvironmentsEnvironmentWorkloadsWorkloadPolicies is the
// route-shaped SDK coverage alias. Prefer UpdateProjectEnvironmentPolicies.
func (c *Client) PutProjectsSlugEnvironmentsEnvironmentWorkloadsWorkloadPolicies(ctx context.Context, projectSlug, environmentSlug, workloadSlug string, req UpdateProjectEnvironmentEdgePolicyRequest) (ProjectEnvironmentEdgePolicyResponse, error) {
	return c.UpdateProjectEnvironmentPolicies(ctx, projectSlug, environmentSlug, workloadSlug, req)
}

// GetProjectEnvironmentConfigDiff compares the latest snapshots in the
// source environment and the requested target environment.
func (c *Client) GetProjectEnvironmentConfigDiff(ctx context.Context, projectSlug, targetEnvironment, sourceEnvironment string) (ProjectEnvironmentConfigDiffResponse, error) {
	var out ProjectEnvironmentConfigDiffResponse
	path := "/v1/projects/" + url.PathEscape(projectSlug) + "/environments/" + url.PathEscape(targetEnvironment) + "/config/diff?from=" + url.QueryEscape(sourceEnvironment)
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}

// ListProjectEnvironmentConfigVersions lists an environment's configuration
// versions, newest first, with the keys each changed (at most limit).
func (c *Client) ListProjectEnvironmentConfigVersions(ctx context.Context, projectSlug, environmentSlug string, limit int) (ProjectEnvironmentConfigVersionsResponse, error) {
	var out ProjectEnvironmentConfigVersionsResponse
	path := "/v1/projects/" + url.PathEscape(projectSlug) + "/environments/" + url.PathEscape(environmentSlug) + "/config/versions?limit=" + strconv.Itoa(limit)
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}

// GetProjectsSlugEnvironmentsEnvironmentConfig is the route-shaped alias
// used by the SDK coverage contract. Prefer GetProjectEnvironmentConfig for
// new Go callers.
func (c *Client) GetProjectsSlugEnvironmentsEnvironmentConfig(ctx context.Context, projectSlug, environmentSlug string) (ProjectEnvironmentConfigResponse, error) {
	return c.GetProjectEnvironmentConfig(ctx, projectSlug, environmentSlug)
}

// PutProjectsSlugEnvironmentsEnvironmentConfig is the route-shaped alias used
// by the SDK coverage contract. Prefer UpdateProjectEnvironmentConfig for new
// Go callers.
func (c *Client) PutProjectsSlugEnvironmentsEnvironmentConfig(ctx context.Context, projectSlug, environmentSlug string, req UpdateProjectEnvironmentConfigRequest) (ProjectEnvironmentConfigResponse, error) {
	return c.UpdateProjectEnvironmentConfig(ctx, projectSlug, environmentSlug, req)
}

// GetProjectsSlugEnvironmentsEnvironmentConfigDiff is the route-shaped alias
// used by the SDK coverage contract. Prefer GetProjectEnvironmentConfigDiff
// for new Go callers.
func (c *Client) GetProjectsSlugEnvironmentsEnvironmentConfigDiff(ctx context.Context, projectSlug, targetEnvironment, sourceEnvironment string) (ProjectEnvironmentConfigDiffResponse, error) {
	return c.GetProjectEnvironmentConfigDiff(ctx, projectSlug, targetEnvironment, sourceEnvironment)
}

// GetProjectEnvironmentPromotionPreview returns a read-only promotion plan
// from one registered environment to another. The promotion token is an
// identity for a future execute step; this call never mutates deployments.
func (c *Client) GetProjectEnvironmentPromotionPreview(ctx context.Context, projectSlug, targetEnvironment, sourceEnvironment string) (ProjectEnvironmentPromotionPreviewResponse, error) {
	return c.GetProjectEnvironmentPromotionPreviewWithConfig(ctx, projectSlug, targetEnvironment, sourceEnvironment, false)
}

// GetProjectEnvironmentPromotionPreviewWithConfig opts into copying the
// source's non-secret environment configuration with the promoted release.
func (c *Client) GetProjectEnvironmentPromotionPreviewWithConfig(ctx context.Context, projectSlug, targetEnvironment, sourceEnvironment string, syncConfig bool) (ProjectEnvironmentPromotionPreviewResponse, error) {
	return c.GetProjectEnvironmentPromotionPreviewWithHealth(ctx, projectSlug, targetEnvironment, sourceEnvironment, syncConfig, false)
}

// GetProjectEnvironmentPromotionPreviewWithHealth includes the exact probe
// contract in the preview identity when verify is requested.
func (c *Client) GetProjectEnvironmentPromotionPreviewWithHealth(ctx context.Context, projectSlug, targetEnvironment, sourceEnvironment string, syncConfig, verify bool) (ProjectEnvironmentPromotionPreviewResponse, error) {
	return c.GetProjectEnvironmentPromotionPreviewWithMigration(ctx, projectSlug, targetEnvironment, sourceEnvironment, syncConfig, verify, false)
}

// GetProjectEnvironmentPromotionPreviewWithMigration authorizes one backward-compatible
// source release command against the destination runtime before health-gated cutover.
func (c *Client) GetProjectEnvironmentPromotionPreviewWithMigration(ctx context.Context, projectSlug, targetEnvironment, sourceEnvironment string, syncConfig, verify, migrate bool, workers ...bool) (ProjectEnvironmentPromotionPreviewResponse, error) {
	return c.GetProjectEnvironmentPromotionPreviewWithOptions(ctx, projectSlug, targetEnvironment, sourceEnvironment, ProjectEnvironmentPromotionPreviewOptions{
		SyncConfig: syncConfig, Verify: verify, Migrate: migrate, Workers: len(workers) > 0 && workers[0],
	})
}

type ProjectEnvironmentPromotionPreviewOptions struct {
	SyncConfig, Verify, Migrate, Workers bool
	BackupMaxAge                         time.Duration // Zero omits the advisory portable backup check.
	PostgresSchemaBaselines              *ProjectPromotionPostgresSchemaManifest
	PostgresWriterEvidence               *ProjectPromotionPostgresWriterEvidence
	PostgresWriterSelection              *ProjectPromotionPostgresWriterSelection
	PostgresWriterQualificationID        string // Request a verdict only, bound to this source qualification.
}

// GetProjectEnvironmentPromotionPreviewWithOptions returns a read-only preview
// with optional backup, schema, and staged writer checks.
func (c *Client) GetProjectEnvironmentPromotionPreviewWithOptions(ctx context.Context, projectSlug, targetEnvironment, sourceEnvironment string, opts ProjectEnvironmentPromotionPreviewOptions) (ProjectEnvironmentPromotionPreviewResponse, error) {
	return c.getProjectEnvironmentPromotionPreview(ctx, "/v1/projects", projectSlug, targetEnvironment, sourceEnvironment, opts)
}

func (c *Client) getProjectEnvironmentPromotionPreview(ctx context.Context, prefix, projectSlug, targetEnvironment, sourceEnvironment string, opts ProjectEnvironmentPromotionPreviewOptions) (ProjectEnvironmentPromotionPreviewResponse, error) {
	var out ProjectEnvironmentPromotionPreviewResponse
	query := url.Values{"from": []string{sourceEnvironment}}
	if opts.BackupMaxAge < 0 {
		return out, ErrValidation("backup_max_age must be a positive duration such as 24h or 7d")
	}
	if opts.BackupMaxAge > 0 {
		query.Set("backup_max_age", opts.BackupMaxAge.String())
	}
	if opts.PostgresSchemaBaselines != nil {
		if !opts.PostgresSchemaBaselines.Valid() {
			return out, ErrValidation("invalid postgres_schema_baselines manifest")
		}
		encoded, err := json.Marshal(opts.PostgresSchemaBaselines)
		if err != nil {
			return out, err
		}
		query.Set("postgres_schema_baselines", string(encoded))
	}
	if selection := opts.PostgresWriterSelection; selection != nil {
		if opts.PostgresWriterEvidence != nil {
			return out, ErrValidation("use postgres_writer_selection or postgres_writer_evidence")
		}
		if !selection.Valid() {
			return out, ErrValidation("invalid postgres_writer_selection")
		}
		encoded, err := json.Marshal(selection)
		if err != nil {
			return out, err
		}
		if len(encoded) > MaxPromotionPostgresWriterEvidenceBytes {
			return out, ErrValidation("postgres_writer_selection exceeds the size limit")
		}
		query.Set("postgres_writer_selection", string(encoded))
	}
	if opts.PostgresWriterEvidence != nil {
		if !opts.PostgresWriterEvidence.Valid() {
			return out, ErrValidation("invalid postgres_writer_evidence manifest")
		}
		encoded, err := json.Marshal(opts.PostgresWriterEvidence)
		if err != nil {
			return out, err
		}
		if len(encoded) > MaxPromotionPostgresWriterEvidenceBytes {
			return out, ErrValidation("postgres_writer_evidence manifest exceeds the size limit")
		}
		query.Set("postgres_writer_evidence", string(encoded))
	}
	if opts.PostgresWriterQualificationID != "" {
		if opts.PostgresWriterEvidence == nil || !ValidPromotionWriterQualificationID(opts.PostgresWriterQualificationID) {
			return out, ErrValidation("postgres_writer_qualification must be a qualification UUID used with postgres_writer_evidence")
		}
		query.Set("postgres_writer_qualification", opts.PostgresWriterQualificationID)
	}
	if opts.Workers {
		query.Set("workers", "true")
	}
	if opts.Migrate {
		query.Set("migrate", "true")
	}
	if opts.SyncConfig {
		query.Set("sync_config", "true")
	}
	if opts.Verify {
		query.Set("verify", "true")
	}
	path := prefix + "/" + url.PathEscape(projectSlug) + "/environments/" + url.PathEscape(targetEnvironment) + "/promotion-preview?" + query.Encode()
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}

// GetProjectsSlugEnvironmentsEnvironmentPromotionPreview is the route-shaped
// alias used by SDK coverage. Prefer GetProjectEnvironmentPromotionPreview
// for new Go callers.
func (c *Client) GetProjectsSlugEnvironmentsEnvironmentPromotionPreview(ctx context.Context, projectSlug, targetEnvironment, sourceEnvironment string) (ProjectEnvironmentPromotionPreviewResponse, error) {
	return c.GetProjectEnvironmentPromotionPreview(ctx, projectSlug, targetEnvironment, sourceEnvironment)
}

// ApproveProjectEnvironment authorizes one exact plan for a protected
// environment. The returned token is short-lived and must be passed to apply.
func (c *Client) ApproveProjectEnvironment(ctx context.Context, projectSlug, environmentSlug string, req CreateProjectEnvironmentApprovalRequest) (ProjectEnvironmentApprovalResponse, error) {
	var out ProjectEnvironmentApprovalResponse
	path := "/v1/projects/" + url.PathEscape(projectSlug) + "/environments/" + url.PathEscape(environmentSlug) + "/approvals"
	return out, c.do(ctx, http.MethodPost, path, req, &out)
}

// PostProjectsSlugEnvironmentsEnvironmentApprovals is the route-shaped SDK
// alias used by the SDK coverage contract. Prefer ApproveProjectEnvironment
// for new Go callers.
func (c *Client) PostProjectsSlugEnvironmentsEnvironmentApprovals(ctx context.Context, projectSlug, environmentSlug string, req CreateProjectEnvironmentApprovalRequest) (ProjectEnvironmentApprovalResponse, error) {
	return c.ApproveProjectEnvironment(ctx, projectSlug, environmentSlug, req)
}

// GetProjectEnvironmentApprovalStatus returns the durable lifecycle state of
// an approval without exposing its raw single-use token.
func (c *Client) GetProjectEnvironmentApprovalStatus(ctx context.Context, projectSlug, environmentSlug, approvalID string) (ProjectEnvironmentApprovalStatusResponse, error) {
	var out ProjectEnvironmentApprovalStatusResponse
	path := "/v1/projects/" + url.PathEscape(projectSlug) + "/environments/" + url.PathEscape(environmentSlug) + "/approvals/" + url.PathEscape(approvalID)
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}

// GetProjectsSlugEnvironmentsEnvironmentApprovalsApproval is the
// route-shaped SDK alias used by SDK coverage.
func (c *Client) GetProjectsSlugEnvironmentsEnvironmentApprovalsApproval(ctx context.Context, projectSlug, environmentSlug, approvalID string) (ProjectEnvironmentApprovalStatusResponse, error) {
	return c.GetProjectEnvironmentApprovalStatus(ctx, projectSlug, environmentSlug, approvalID)
}

// PromoteProjectEnvironment executes a previously previewed promotion after
// revalidating the promotion token against current live releases and config.
func (c *Client) PromoteProjectEnvironment(ctx context.Context, projectSlug, targetEnvironment string, req PromoteProjectEnvironmentRequest) (ProjectEnvironmentPromotionResponse, error) {
	var out ProjectEnvironmentPromotionResponse
	path := "/v1/projects/" + url.PathEscape(projectSlug) + "/environments/" + url.PathEscape(targetEnvironment) + "/promote"
	c, ctx = c.longOperation(ctx)
	return out, c.doWithHeaders(ctx, http.MethodPost, path, req, &out, environmentPromotionHeaders(ctx))
}

// PromoteProjectEnvironmentWithIdempotencyKey executes a promotion with an
// explicit retry key. An empty key keeps the normal SDK auto-mint behavior.
func (c *Client) PromoteProjectEnvironmentWithIdempotencyKey(ctx context.Context, projectSlug, targetEnvironment string, req PromoteProjectEnvironmentRequest, idempotencyKey string) (ProjectEnvironmentPromotionResponse, error) {
	var out ProjectEnvironmentPromotionResponse
	path := "/v1/projects/" + url.PathEscape(projectSlug) + "/environments/" + url.PathEscape(targetEnvironment) + "/promote"
	c, ctx = c.longOperation(ctx)
	return out, c.doWithClientAndHeadersAndIdempotencyKey(ctx, c.http, http.MethodPost, path, req, &out, idempotencyKey, environmentPromotionHeaders(ctx))
}

// PostProjectsSlugEnvironmentsEnvironmentPromote is the route-shaped SDK
// alias used by SDK coverage. Prefer PromoteProjectEnvironment for new Go
// callers.
func (c *Client) PostProjectsSlugEnvironmentsEnvironmentPromote(ctx context.Context, projectSlug, targetEnvironment string, req PromoteProjectEnvironmentRequest) (ProjectEnvironmentPromotionResponse, error) {
	return c.PromoteProjectEnvironment(ctx, projectSlug, targetEnvironment, req)
}

// GetProjectEnvironmentPromotionStatus returns the durable operation and its
// per-workload checkpoints.
func (c *Client) GetProjectEnvironmentPromotionStatus(ctx context.Context, projectSlug, targetEnvironment, promotionID string) (ProjectEnvironmentPromotionStatusResponse, error) {
	var out ProjectEnvironmentPromotionStatusResponse
	path := "/v1/projects/" + url.PathEscape(projectSlug) + "/environments/" + url.PathEscape(targetEnvironment) + "/promotions/" + url.PathEscape(promotionID)
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}

// ListProjectEnvironmentPromotions returns the newest promotion history for a
// target environment. before is an opaque cursor from NextBefore; status and
// sourceEnvironment are optional filters.
func (c *Client) ListProjectEnvironmentPromotions(ctx context.Context, projectSlug, targetEnvironment, before string, limit int, sourceEnvironment, status string) (ProjectEnvironmentPromotionListResponse, error) {
	return c.ListProjectEnvironmentPromotionsWithOptions(ctx, projectSlug, targetEnvironment,
		ProjectEnvironmentPromotionHistoryOptions{Before: before, Limit: limit, SourceEnvironment: sourceEnvironment, Status: status})
}

// ProjectEnvironmentPromotionHistoryOptions selects a page of environment promotion history.
type ProjectEnvironmentPromotionHistoryOptions struct {
	Before            string
	Limit             int
	SourceEnvironment string
	Status            string
	IncludePostgres   bool
}

func (c *Client) ListProjectEnvironmentPromotionsWithOptions(ctx context.Context, projectSlug, targetEnvironment string, opts ProjectEnvironmentPromotionHistoryOptions) (ProjectEnvironmentPromotionListResponse, error) {
	return c.listProjectEnvironmentPromotions(ctx, "/v1/projects", projectSlug, targetEnvironment, opts)
}

func (c *Client) listProjectEnvironmentPromotions(ctx context.Context, prefix, projectSlug, targetEnvironment string, opts ProjectEnvironmentPromotionHistoryOptions) (ProjectEnvironmentPromotionListResponse, error) {
	var out ProjectEnvironmentPromotionListResponse
	path := prefix + "/" + url.PathEscape(projectSlug) + "/environments/" + url.PathEscape(targetEnvironment) + "/promotions"
	query := url.Values{}
	if opts.Before != "" {
		query.Set("before", opts.Before)
	}
	if opts.Limit > 0 {
		query.Set("limit", strconv.Itoa(opts.Limit))
	}
	if opts.SourceEnvironment != "" {
		query.Set("from", opts.SourceEnvironment)
	}
	if opts.Status != "" {
		query.Set("status", opts.Status)
	}
	if opts.IncludePostgres {
		query.Set("postgres", "true")
	}
	if encoded := query.Encode(); encoded != "" {
		path += "?" + encoded
	}
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}

// GetProjectsSlugEnvironmentsEnvironmentPromotionsPromotion is the
// route-shaped SDK alias used by SDK coverage.
func (c *Client) GetProjectsSlugEnvironmentsEnvironmentPromotionsPromotion(ctx context.Context, projectSlug, targetEnvironment, promotionID string) (ProjectEnvironmentPromotionStatusResponse, error) {
	return c.GetProjectEnvironmentPromotionStatus(ctx, projectSlug, targetEnvironment, promotionID)
}

// RollbackProjectEnvironmentPromotion restores the target environment to the
// per-workload state captured before a durable promotion. The request is
// idempotent through ContextWithIdempotencyKey or the client's normal mutation
// key handling.
func (c *Client) RollbackProjectEnvironmentPromotion(ctx context.Context, projectSlug, targetEnvironment, promotionID string) (ProjectEnvironmentPromotionStatusResponse, error) {
	var out ProjectEnvironmentPromotionStatusResponse
	path := "/v1/projects/" + url.PathEscape(projectSlug) + "/environments/" + url.PathEscape(targetEnvironment) + "/promotions/" + url.PathEscape(promotionID) + "/rollback"
	c, ctx = c.longOperation(ctx)
	return out, c.doWithHeaders(ctx, http.MethodPost, path, nil, &out, environmentRollbackHeaders(ctx))
}

// ResumeProjectEnvironmentPromotion finishes a promotion that stopped part way,
// from its stored record. A promotion that already succeeded is returned.
func (c *Client) ResumeProjectEnvironmentPromotion(ctx context.Context, projectSlug, targetEnvironment, promotionID string) (ProjectEnvironmentPromotionResponse, error) {
	var out ProjectEnvironmentPromotionResponse
	path := "/v1/projects/" + url.PathEscape(projectSlug) + "/environments/" + url.PathEscape(targetEnvironment) + "/promotions/" + url.PathEscape(promotionID) + "/resume"
	c, ctx = c.longOperation(ctx)
	return out, c.do(ctx, http.MethodPost, path, nil, &out)
}

// PostProjectsSlugEnvironmentsEnvironmentPromotionsPromotionRollback is the
// route-shaped SDK alias used by SDK coverage.
func (c *Client) PostProjectsSlugEnvironmentsEnvironmentPromotionsPromotionRollback(ctx context.Context, projectSlug, targetEnvironment, promotionID string) (ProjectEnvironmentPromotionStatusResponse, error) {
	return c.RollbackProjectEnvironmentPromotion(ctx, projectSlug, targetEnvironment, promotionID)
}

// PreviewDeleteProject returns the state related to a project deletion.
func (c *Client) PreviewDeleteProject(ctx context.Context, slug string) (ProjectDeletePreviewResponse, error) {
	var out ProjectDeletePreviewResponse
	path := "/v1/projects/" + url.PathEscape(slug) + "/delete-preview"
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}

// DeleteProject removes the project row and detaches its live workloads.
func (c *Client) DeleteProject(ctx context.Context, slug string) error {
	return c.do(ctx, http.MethodDelete, "/v1/projects/"+url.PathEscape(slug), nil, nil)
}

// DeleteProjectDetachingServices deletes a project whose services may still
// call each other by service name: the caller confirms they no longer do, so
// the API's 409 project_services_call_each_other refusal is waived
// (ADR-20261104221217).
func (c *Client) DeleteProjectDetachingServices(ctx context.Context, slug string) error {
	return c.do(ctx, http.MethodDelete, "/v1/projects/"+url.PathEscape(slug)+"?detach_services=true", nil, nil)
}

func writeProjectTenantPolicy(w *multipart.Writer, policy []*bool) error {
	if len(policy) == 0 || policy[0] == nil {
		return nil
	}
	return w.WriteField("platform_tenant_required", fmt.Sprintf("%t", *policy[0]))
}

// writeProjectMultipartFields serializes the multipart body shared
// by ScanProject + ApplyProjectPlan. The fields exactly mirror the
// OpenAPI ProjectScanRequest schema (the spec-compliance AST gate
// enforces the field-for-field mapping).
func writeProjectMultipartFields(
	w *multipart.Writer, source io.Reader, sourceName, projectSlug,
	repoFullName, productionBranch string, installID int64, only, exclude []string,
	persistExclude, noTriggers bool, environmentAndApproval ...string,
) error {
	fw, err := w.CreateFormFile("source", sourceName)
	if err != nil {
		return err
	}
	if _, err := io.Copy(fw, source); err != nil {
		return err
	}
	if projectSlug != "" {
		if err := w.WriteField("project_slug", projectSlug); err != nil {
			return err
		}
	}
	if repoFullName != "" {
		if err := w.WriteField("repo_full_name", repoFullName); err != nil {
			return err
		}
	}
	if productionBranch != "" {
		if err := w.WriteField("production_branch", productionBranch); err != nil {
			return err
		}
	}
	if installID > 0 {
		if err := w.WriteField("install_id", fmt.Sprintf("%d", installID)); err != nil {
			return err
		}
	}
	if len(only) > 0 {
		if err := w.WriteField("only", strings.Join(only, ",")); err != nil {
			return err
		}
	}
	// ADR-124: inverse-allowlist. Server treats this as a sibling of
	// `only` (lowercased name match). intersect(only, exclude) is
	// rejected at the server with code='exclude_only_overlap'.
	if len(exclude) > 0 {
		if err := w.WriteField("exclude", strings.Join(exclude, ",")); err != nil {
			return err
		}
	}
	// ADR-124 follow-up #3 (PR-B commit 5): write-side persist
	// flag. Server ignores it on the scan path; on the apply path
	// it triggers CreateDeploymentScopeExclusion per excluded slug
	// on a successful apply. Default OFF — the operator's intent
	// is explicit. The field is emitted only when true to keep
	// existing wire captures stable.
	if persistExclude {
		if err := w.WriteField("persist_exclude", "true"); err != nil {
			return err
		}
	}
	if noTriggers {
		if err := w.WriteField("no_triggers", "true"); err != nil {
			return err
		}
	}
	if len(environmentAndApproval) > 0 && strings.TrimSpace(environmentAndApproval[0]) != "" {
		if err := w.WriteField("environment", strings.TrimSpace(environmentAndApproval[0])); err != nil {
			return err
		}
	}
	if len(environmentAndApproval) > 1 && strings.TrimSpace(environmentAndApproval[1]) != "" {
		if err := w.WriteField("approval_token", strings.TrimSpace(environmentAndApproval[1])); err != nil {
			return err
		}
	}
	// ADR-20261019071733: an apply into production during a freeze
	// carries the audited override reason.
	if len(environmentAndApproval) > 2 && strings.TrimSpace(environmentAndApproval[2]) != "" {
		if err := w.WriteField("override_freeze", strings.TrimSpace(environmentAndApproval[2])); err != nil {
			return err
		}
	}
	return nil
}

// ChangePlan changes the account's subscription tier.
func (c *Client) ChangePlan(ctx context.Context, plan string) (AccountResponse, error) {
	var out AccountResponse
	return out, c.do(ctx, "PATCH", "/v1/account/plan",
		map[string]string{"plan": plan}, &out)
}

// GetOverageCap reads the account's saved monthly overage cap.
// A nil cap means no ceiling; zero means no overage is allowed.
func (c *Client) GetOverageCap(ctx context.Context) (AccountOverageCapResponse, error) {
	var out AccountOverageCapResponse
	err := c.do(ctx, "GET", "/v1/account/overage-cap", nil, &out)
	return out, err
}

// RaiseOverageCap sets the account's monthly overage cap (issue #561).
// Pass a non-negative int64 to set the cap (0 = "no overage allowed");
// pass nil to clear the cap (NULL round-trip). The server returns the
// updated account state. Caps are enforced by schedd: once the
// current-month overage meets/exceeds the cap, new wakes are refused
// with CodeAdmissionRefused (HTTP 402). The Idempotency-Key header
// is auto-minted by the underlying do() helper unless the caller
// passes an override via c.doRequest.
func (c *Client) RaiseOverageCap(ctx context.Context, overageCapCents *int64) (AccountResponse, error) {
	body := map[string]any{"overage_cap_cents": overageCapCents}
	var out AccountResponse
	return out, c.do(ctx, "POST", "/v1/account/overage-cap", body, &out)
}

// GetEgressAllowlistExtra returns the per-account additive budget on
// top of the plan's apps.egress_allowlist cap (issue #679 / PR-B /
// ADR-082). The response carries the live value plus the plan cap
// and the global ceiling so the CLI can render the trio without a
// second round-trip. Admin scope + MFA are required.
func (c *Client) GetEgressAllowlistExtra(ctx context.Context) (AccountEgressAllowlistExtraResponse, error) {
	var out AccountEgressAllowlistExtraResponse
	return out, c.do(ctx, "GET", "/v1/account/egress_allowlist_extra", nil, &out)
}

// SetEgressAllowlistExtra sets the per-account additive budget
// (issue #679 / PR-B / ADR-082). Pass 0 to clear the override (the
// plan cap is authoritative again). Negative values or values above
// the global ceiling are rejected with
// CodeAccountEgressAllowlistExtraOutOfRange (HTTP 400). Admin scope
// + MFA are required.
func (c *Client) SetEgressAllowlistExtra(ctx context.Context, extra int) (AccountEgressAllowlistExtraResponse, error) {
	var out AccountEgressAllowlistExtraResponse
	return out, c.do(ctx, "PATCH", "/v1/account/egress_allowlist_extra",
		SetAccountEgressAllowlistExtraRequest{Extra: extra}, &out)
}

// GetStatusSLO fetches the public SLO snapshot.
func (c *Client) GetStatusSLO(ctx context.Context) (StatusPage, error) {
	var out StatusPage
	return out, c.do(ctx, "GET", "/status/slo.json", nil, &out)
}

// Rollback re-promotes the most recent superseded deployment.
func (c *Client) Rollback(ctx context.Context, slug string) (DeploymentResponse, error) {
	var out DeploymentResponse
	return out, c.doWithClientAndIdempotencyKey(ctx, c.rollbackHTTP(), "POST", "/v1/apps/"+slug+"/rollback", nil, &out, "")
}

// RollbackTo is the SAFE-RELEASES-G (issue #976) variant of Rollback.
// When targetDeploymentID is empty it degrades to the legacy
// "rollback to most-recent superseded" path (same as Rollback) and
// sends no body. When non-empty, the handler validates that the id
// (a) belongs to the app and (b) has status='superseded', and
// returns a typed error otherwise. Prefer this over Rollback in any
// new code so the future-safe shape is the default; Rollback is
// kept for SDK back-compat (generated SDK consumers don't break).
func (c *Client) RollbackTo(ctx context.Context, slug, targetDeploymentID string) (DeploymentResponse, error) {
	var out DeploymentResponse
	if targetDeploymentID == "" {
		// Match Rollback: no body for the legacy "most-recent
		// superseded" path. Avoids wire noise and keeps the
		// DisallowUnknownFields handler happy when fields are added
		// to RollbackRequest later.
		return out, c.doWithClientAndIdempotencyKey(ctx, c.rollbackHTTP(), "POST", "/v1/apps/"+slug+"/rollback", nil, &out, "")
	}
	body := RollbackRequest{TargetDeploymentID: &targetDeploymentID}
	return out, c.doWithClientAndIdempotencyKey(ctx, c.rollbackHTTP(), "POST", "/v1/apps/"+slug+"/rollback", body, &out, "")
}

// RollbackWithRequest sends a full rollback request, for fields such as
// AcknowledgeReleases (ADR-1448) that the narrower helpers do not carry.
func (c *Client) RollbackWithRequest(ctx context.Context, slug string, req RollbackRequest) (DeploymentResponse, error) {
	var out DeploymentResponse
	return out, c.doWithClientAndIdempotencyKey(ctx, c.rollbackHTTP(), "POST", "/v1/apps/"+slug+"/rollback", req, &out, "")
}

// RollbackToWithRule (SAFE-RELEASES-OBS PR-D, issue #976 / ADR-122)
// is the variant of RollbackTo that ALSO stamps the
// deployment_audit row's alert_rule_id column with the supplied
// alert rule UUID. Used by the meterd safedeploy ActionDispatcher
// when an alert rule's action=rollback fires and the dispatcher
// triggers the apid rollback; this lets the operator click from
// the audit timeline back to /dashboard/alerts/{id}.
//
// Why a separate method (not just adding an optional parameter to
// RollbackTo): keeping RollbackTo's signature stable preserves the
// generated SDK surface (RollbackTo is a public SDK method). The
// new entry point is an internal seam used only by meterd; SDK
// callers continue to call RollbackTo unchanged.
//
// alertRuleID is the UUID of the alert_rules row that fired;
// pass "" (empty) to fall back to RollbackTo's behaviour with no
// rule stamping. The handler stamps alert_rule_id only when both
// the body's AlertRuleID parses as a UUID AND the rule row
// exists — otherwise the audit row is emitted with alert_rule_id
// NULL (fail-soft; an invalid rule id should not block the
// rollback itself).
func (c *Client) RollbackToWithRule(ctx context.Context, slug, targetDeploymentID, alertRuleID string) (DeploymentResponse, error) {
	return c.RollbackToWithRuleAndIdempotencyKey(ctx, slug, targetDeploymentID, alertRuleID, "")
}

// RollbackToWithRuleAndIdempotencyKey is the safe-release internal variant
// that lets meterd derive one stable mutation key per rollout. An empty key
// preserves the normal SDK auto-mint behavior.
func (c *Client) RollbackToWithRuleAndIdempotencyKey(ctx context.Context, slug, targetDeploymentID, alertRuleID, idempotencyKey string) (DeploymentResponse, error) {
	var out DeploymentResponse
	body := RollbackRequest{TargetDeploymentID: &targetDeploymentID}
	if alertRuleID != "" {
		body.AlertRuleID = &alertRuleID
	}
	return out, c.doWithClientAndIdempotencyKey(ctx, c.rollbackHTTP(), "POST", "/v1/apps/"+slug+"/rollback", body, &out, idempotencyKey)
}

// ListDeploymentAudit returns the deployment_audit timeline for
// one deployment (issue #976 / ADR-122 / SAFE-RELEASES-E.2 +
// production-leveling Stream A). The handler
// (cmd/apid/handlers_audit.go::listDeploymentAudit) caps the
// page at listAuditEventsLimitMax (100) — pass a smaller limit
// for paginated iteration. Newest-first ordering matches the
// (deployment_id, at DESC) index on the table
// (migrations/00477_deployment_audit.sql).
func (c *Client) ListDeploymentAudit(ctx context.Context, deploymentID string, limit int) (ListDeploymentAuditResponse, error) {
	var out ListDeploymentAuditResponse
	err := c.do(ctx, "GET",
		fmt.Sprintf("/v1/deployments/%s/audit?limit=%d", deploymentID, limit),
		nil, &out)
	return out, err
}

// UpdateDeploymentTraffic stamps the per-deployment traffic-split
// weight (issue #556 PR-A). percent must be in [0, 100]; the
// handler enforces the range (422) and the plan gate (403,
// Pro/Scale only). PR-A semantics: zeroing sibling live rows so
// Σ over the app's live rows stays 100 by construction. The
// returned DTO carries the refreshed TrafficPercent field.
//
// Method name matches the OpenAPI operationId-derived SDK alias
// `PatchDeploymentsIdTraffic` (cmd/sdk-coverage derives names via
// `<Method><PathSegments>` — PATCH /v1/deployments/{id}/traffic
// becomes `PatchDeploymentsIdTraffic`). The PascalCase name
// matches the route's verb path, which is how the generated SDK
// names align.
func (c *Client) PatchDeploymentsIdTraffic(ctx context.Context, id string, percent int) (DeploymentResponse, error) {
	var out DeploymentResponse
	return out, c.do(ctx, "PATCH", "/v1/deployments/"+id+"/traffic",
		UpdateDeploymentTrafficRequest{TrafficPercent: percent}, &out)
}

// PatchDeploymentTrafficIfSplit updates traffic only if the environment's
// split still matches expected (live release ID → positive percent) at the
// transaction boundary; otherwise apid answers 409 traffic_serving_changed.
func (c *Client) PatchDeploymentTrafficIfSplit(ctx context.Context, id string, percent int, expected map[string]int) (DeploymentResponse, error) {
	var out DeploymentResponse
	return out, c.do(ctx, "PATCH", "/v1/deployments/"+id+"/traffic",
		UpdateDeploymentTrafficRequest{TrafficPercent: percent, ExpectedTraffic: expected}, &out)
}

// PatchDeploymentTrafficIfServing updates traffic only if the named live
// sibling still owns all production traffic at the transaction boundary.
// An empty servingID requires no live sibling with positive traffic.
func (c *Client) PatchDeploymentTrafficIfServing(ctx context.Context, id string, percent int, servingID string) (DeploymentResponse, error) {
	return c.PatchDeploymentTrafficIfServingWithMCPAccess(ctx, id, percent, servingID, nil)
}

// PatchDeploymentTrafficIfServingWithMCPAccess atomically fences serving and stored access policy.
func (c *Client) PatchDeploymentTrafficIfServingWithMCPAccess(ctx context.Context, id string, percent int, servingID string, policy *MCPAccessPolicyExpectation) (DeploymentResponse, error) {
	var out DeploymentResponse
	err := c.doWithHeaders(ctx, "PATCH", "/v1/deployments/"+id+"/traffic", UpdateDeploymentTrafficRequest{TrafficPercent: percent, ExpectedServingDeploymentID: &servingID, ExpectedMCPAccessPolicy: policy}, &out, deploymentPromotionHeaders(ctx))
	return out, err
}

// PromoteDeploymentWithEventLoss applies a server-side event loss budget at cutover.
func (c *Client) PromoteDeploymentWithEventLoss(ctx context.Context, id string, servingID *string, policy EventLossPromotionPolicy) (DeploymentResponse, error) {
	var out DeploymentResponse
	err := c.do(ctx, "PATCH", "/v1/deployments/"+url.PathEscape(id)+"/traffic", UpdateDeploymentTrafficRequest{
		TrafficPercent: 100, ExpectedServingDeploymentID: servingID, EventLossPolicy: &policy,
	}, &out)
	return out, err
}

// AdvanceCanary advances exactly one persisted canary step. APID resolves
// the next percentage from the deployment's stored preset and performs the
// expected-step compare-and-swap together with traffic, rollout state, and
// audit writes. A 409 means another worker won the race and the caller should
// re-read the row on its next tick.
func (c *Client) AdvanceCanary(ctx context.Context, id string, expectedStep int) (CanaryAdvanceResponse, error) {
	var out CanaryAdvanceResponse
	return out, c.do(ctx, "POST", "/v1/deployments/"+id+"/canary/advance",
		AdvanceCanaryRequest{ExpectedStep: expectedStep}, &out)
}

// RecoverRollout (issue #976 / ADR-122 / SAFE-RELEASES-R) is the
// operator manual-recovery escape hatch — POST
// /v1/apps/{slug}/rollouts/recover. The CLI subcommand
// `gregale rollouts recover <slug> --action advance|promote|abort
// --reason <text>` is the canonical caller; the SDK method is
// here for the rare operator who scripts recovery directly.
//
// action ∈ {"advance", "promote", "abort"} — the handler does
// the closed-set check (422 ErrInvalidRecoverAction on bad
// input). reason is captured into the deployment_audit row's
// data payload. The returned RolloutTransitionResponse carries
// the post-transition Deployment + the audit row id so the
// operator's terminal can echo the chip.
func (c *Client) RecoverRollout(ctx context.Context, slug, action, reason string) (RolloutTransitionResponse, error) {
	return c.RecoverRolloutAndIdempotencyKey(ctx, slug, action, reason, "")
}

// RecoverRolloutAtStep is RecoverRollout guarded by the canary step the
// caller observed (advance and promote only).
func (c *Client) RecoverRolloutAtStep(ctx context.Context, slug, action, reason string, expectedStep int) (RolloutTransitionResponse, error) {
	var out RolloutTransitionResponse
	body := RecoverRolloutRequest{Action: action, Reason: reason, ExpectedStep: &expectedStep}
	return out, c.doWithIdempotencyKey(ctx, "POST", "/v1/apps/"+slug+"/rollouts/recover", body, &out, "")
}

// RecoverRolloutAndIdempotencyKey is the safe-release internal variant that
// lets meterd share a rollout-scoped idempotency key across alert rules.
// An empty key preserves the normal SDK auto-mint behavior.
func (c *Client) RecoverRolloutAndIdempotencyKey(ctx context.Context, slug, action, reason, idempotencyKey string) (RolloutTransitionResponse, error) {
	var out RolloutTransitionResponse
	body := RecoverRolloutRequest{Action: action, Reason: reason}
	return out, c.doWithIdempotencyKey(ctx, "POST", "/v1/apps/"+slug+"/rollouts/recover", body, &out, idempotencyKey)
}

// Park and Wake toggle the app between cold-parked and live.
func (c *Client) Park(ctx context.Context, slug string) error {
	return c.park(ctx, slug, "/v1/apps/"+slug+"/park", nil)
}

// ParkPreviewFresh drains an isolated preview and invalidates its snapshots
// after the drain. The next customer request must take the artifact boot path.
// The server rejects production apps before changing their state.
func (c *Client) ParkPreviewFresh(ctx context.Context, slug string) error {
	return c.park(ctx, slug, "/v1/apps/"+slug+"/park?fresh=true", nil)
}

// ParkIfDeployment refuses to park a newer deployment, including on drain retries.
func (c *Client) ParkIfDeployment(ctx context.Context, slug, deploymentID string) error {
	if deploymentID == "" {
		return errors.New("expected deployment ID is required")
	}
	return c.park(ctx, slug, "/v1/apps/"+slug+"/park/conditional", map[string]string{"expected_deployment_id": deploymentID})
}

func (c *Client) park(ctx context.Context, slug, path string, body any) error {
	// The first POST commits evicted_cold before schedd snapshots the live
	// instances. A multi-revision app can need more than the API's five-second
	// drain wait; the resulting retryable 503 does not mean the park failed.
	// Repeating this idempotent operation waits for the zero-live boundary
	// before callers issue a wake. Never retry an unrelated capacity failure.
	const maxDrainWait = time.Minute
	waitCtx, cancel := context.WithTimeout(ctx, maxDrainWait)
	defer cancel()
	for {
		err := c.do(waitCtx, "POST", path, body, nil)
		if err == nil {
			return nil
		}
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.Problem.Code != CodeCapacity ||
			apiErr.Problem.Detail != "app instances did not drain before the park deadline" {
			return err
		}
		pause := time.Second
		if retry := apiErr.Problem.RetryAfterSeconds; retry != nil {
			pause = time.Duration(*retry) * time.Second
			if pause < 100*time.Millisecond {
				pause = 100 * time.Millisecond
			}
		}
		timer := time.NewTimer(pause)
		select {
		case <-waitCtx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("app instances did not drain within %s: %w", maxDrainWait, err)
		case <-timer.C:
		}
	}
}
func (c *Client) Wake(ctx context.Context, slug string) (AppWakeResponse, error) {
	var out AppWakeResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+slug+"/wake", nil, &out)
}

// RestartApp queues a fresh snapshot restart and returns its wake correlation
// id. The API performs the park and replacement wake asynchronously.
func (c *Client) RestartApp(ctx context.Context, slug string) (AppRestartResponse, error) {
	var out AppRestartResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+slug+"/restart", nil, &out)
}

// RestartAppFresh destroys live instances without snapshotting their process
// memory, invalidates cached snapshots, and cold-wakes with current runtime
// configuration. Use this after environment or secret mutations.
func (c *Client) RestartAppFresh(ctx context.Context, slug string) (AppRestartResponse, error) {
	var out AppRestartResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+slug+"/restart?fresh=true", nil, &out)
}

// RestartAppFreshInScope is RestartAppFresh limited to the deployment serving
// one env scope, so a staging secret change leaves production running. An
// empty scope, or the default lane, restarts every live deployment.
// notRunning reports that nothing of the scope was running, so nothing
// restarted and the response carries no wake id.
func (c *Client) RestartAppFreshInScope(ctx context.Context, slug, scope string) (out AppRestartResponse, notRunning bool, err error) {
	if scope == "" || scope == DefaultEnvScope {
		out, err = c.RestartAppFresh(ctx, slug)
		return out, false, err
	}
	var body struct {
		AppRestartResponse
		AppRestartNotRunningResponse
	}
	err = c.do(ctx, "POST", "/v1/apps/"+slug+"/restart?fresh=true&scope="+url.QueryEscape(scope), nil, &body)
	return body.AppRestartResponse, body.NotRunning, err
}

// GetRuntimeConfigRestartStatus returns the durable status of an accepted
// fresh restart, including retry progress and its stable failure category.
func (c *Client) GetRuntimeConfigRestartStatus(ctx context.Context, slug, wakeID string) (RuntimeConfigRestartStatusResponse, error) {
	var out RuntimeConfigRestartStatusResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"/runtime-config-restarts/"+wakeID, nil, &out)
}

// PurgeAppCache asks the gateways to evict cached responses for an app. An
// empty pathGlob purges the complete app cache; otherwise it is sent as the
// optional path glob accepted by the API.
func (c *Client) PurgeAppCache(ctx context.Context, slug, pathGlob string) error {
	endpoint := "/v1/apps/" + slug + "/cache"
	if pathGlob != "" {
		q := url.Values{}
		q.Set("path", pathGlob)
		endpoint += "?" + q.Encode()
	}
	return c.do(ctx, "DELETE", endpoint, nil, nil)
}

// PurgeAppCacheTag asks gateways to evict responses carrying one cache tag.
func (c *Client) PurgeAppCacheTag(ctx context.Context, slug, tag string) error {
	q := url.Values{}
	q.Set("tag", tag)
	return c.do(ctx, "DELETE", "/v1/apps/"+slug+"/cache?"+q.Encode(), nil, nil)
}

func (c *Client) ListInstances(ctx context.Context, slug string) ([]InstanceResponse, error) {
	return c.ListInstancesWithHistory(ctx, slug, false)
}

func (c *Client) ListInstancesWithHistory(ctx context.Context, slug string, history bool) ([]InstanceResponse, error) {
	var out []InstanceResponse
	endpoint := "/v1/apps/" + slug + "/instances"
	if history {
		endpoint += "?history=true"
	}
	return out, c.do(ctx, "GET", endpoint, nil, &out)
}

// ProbeMCPInstanceHealth fetches /healthz from one exact running deployment
// replica. The platform validates ownership and target identity and returns
// those identities alongside the bounded workload response.
func (c *Client) ProbeMCPInstanceHealth(ctx context.Context, slug, deploymentID, instanceID, host string) (MCPInstanceHealthProbeResponse, error) {
	var out MCPInstanceHealthProbeResponse
	endpoint := "/v1/apps/" + url.PathEscape(slug) + "/deployments/" + url.PathEscape(deploymentID) + "/instances/" + url.PathEscape(instanceID) + "/mcp-health"
	query := url.Values{}
	query.Set("host", host)
	return out, c.do(ctx, "GET", endpoint+"?"+query.Encode(), nil, &out)
}

// ProbeMCPInstanceProtocol sends one read-only MCP protocol request to an
// exact running replica. The optional workload token uses a dedicated header
// so it cannot replace the Gregale API credential and is never put in a URL.
func (c *Client) ProbeMCPInstanceProtocol(ctx context.Context, slug, deploymentID, instanceID string, probe MCPInstanceProtocolProbeRequest, token string) (MCPInstanceProtocolProbeResponse, error) {
	var out MCPInstanceProtocolProbeResponse
	endpoint := "/v1/apps/" + url.PathEscape(slug) + "/deployments/" + url.PathEscape(deploymentID) + "/instances/" + url.PathEscape(instanceID) + "/mcp-probe"
	headers := make(http.Header)
	if token != "" {
		headers.Set("Mcp-Probe-Authorization", token)
	}
	return out, c.doWithHeaders(ctx, "POST", endpoint, probe, &out, headers)
}

// GetInstances returns every live instance across the caller's account
// (issue #393). One call replaces N per-app ListInstances calls. The
// cursor / limit semantics mirror /v1/invoices: before is the last
// instance.id from a previous page, limit clamps to 1..100 (default 25).
// Cross-account isolation is a property of the SQL — the SDK doesn't
// need to scope the call. See ADR-045.
func (c *Client) GetInstances(ctx context.Context, before string, limit int) (ListInstancesResponse, error) {
	var out ListInstancesResponse
	q := url.Values{}
	if before != "" {
		q.Set("before", before)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	path := "/v1/instances"
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// Domains.
func (c *Client) ListDomains(ctx context.Context) ([]CustomDomainResponse, error) {
	var out []CustomDomainResponse
	return out, c.do(ctx, "GET", "/v1/domains", nil, &out)
}
func (c *Client) CreateDomain(ctx context.Context, req CreateCustomDomainRequest) (CustomDomainResponse, error) {
	var out CustomDomainResponse
	return out, c.do(ctx, "POST", "/v1/domains", req, &out)
}
func (c *Client) DeleteDomain(ctx context.Context, domain string) error {
	return c.do(ctx, "DELETE", "/v1/domains/"+domain, nil, nil)
}

// VerifyDomain (issue #961 / Mega-A PR-3) re-runs the DNS + cert
// walk for a custom domain. Idempotent — POSTing twice does not
// change the durable verification state. Backed by
// POST /v1/domains/{domain}/verify; the SDK caller does not need to
// pass an Idempotency-Key (auto-minted by the SDK roundtripper).
func (c *Client) VerifyDomain(ctx context.Context, domain string) (CustomDomainResponse, error) {
	var out CustomDomainResponse
	return out, c.do(ctx, "POST", "/v1/domains/"+domain+"/verify", nil, &out)
}

// PostDomainsDomainDefault is the path-shaped SDK method for marking a
// verified custom domain as the canonical host for its app. The server
// replaces the previous default atomically.
func (c *Client) PostDomainsDomainDefault(ctx context.Context, domain string) (CustomDomainResponse, error) {
	var out CustomDomainResponse
	return out, c.do(ctx, "POST", "/v1/domains/"+domain+"/default", nil, &out)
}

// SetDefaultDomain is the readable alias for PostDomainsDomainDefault.
func (c *Client) SetDefaultDomain(ctx context.Context, domain string) (CustomDomainResponse, error) {
	return c.PostDomainsDomainDefault(ctx, domain)
}

// GetDomainHosts returns a wildcard custom domain's host allowlist (ADR-520
// amendment 2). Backed by GET /v1/domains/{domain}/hosts.
func (c *Client) GetDomainHosts(ctx context.Context, domain string) (CustomDomainHostsResponse, error) {
	var out CustomDomainHostsResponse
	return out, c.do(ctx, "GET", "/v1/domains/"+domain+"/hosts", nil, &out)
}

// SetDomainHosts replaces a wildcard custom domain's host allowlist: only the
// listed names below it get certificates. Backed by PUT
// /v1/domains/{domain}/hosts.
func (c *Client) SetDomainHosts(ctx context.Context, domain string, names []string) (CustomDomainHostsResponse, error) {
	var out CustomDomainHostsResponse
	return out, c.do(ctx, "PUT", "/v1/domains/"+domain+"/hosts", SetCustomDomainHostsRequest{Names: names}, &out)
}

// ClearDomainHosts removes a wildcard custom domain's host allowlist, so every
// name below it may get a certificate again. Backed by DELETE
// /v1/domains/{domain}/hosts.
func (c *Client) ClearDomainHosts(ctx context.Context, domain string) error {
	return c.do(ctx, "DELETE", "/v1/domains/"+domain+"/hosts", nil, nil)
}

// RetryDomainVerification re-arms a pending domain after its bounded polling
// backoff or retry budget expires. The server returns 202 with no response
// body; mutating-call idempotency is supplied by Client.do.
func (c *Client) RetryDomainVerification(ctx context.Context, domain string) error {
	return c.do(ctx, "POST", "/v1/domains/"+domain+"/retry", nil, nil)
}

// GetDomain (issue #961 / Mega-A PR-3) returns a domain's durable
// row + the live cert chain (NotAfter, SANs). Backed by GET
// /v1/domains/{domain}. The cert dial is on-demand; failures to
// reach the cert surface as no cert metadata on the response (the
// next show retry picks up the propagation).
func (c *Client) GetDomain(ctx context.Context, domain string) (CustomDomainResponse, error) {
	var out CustomDomainResponse
	return out, c.do(ctx, "GET", "/v1/domains/"+domain, nil, &out)
}

// DomainDoctor (ADR-120) returns the 5-check doctor report
// for a domain. Backed by GET /v1/domains/{domain}/doctor.
// The handler reads the latest observation row from
// domain_doctor_observations (the dns_poller writes a row
// every 30s); on a stale or missing row the handler
// triggers a synchronous re-probe with a 5s budget and
// returns the refreshed report. Stale=true on the response
// means the cache was older than FAAS_DOMAIN_DOCTOR_TTL_SECONDS
// when the handler ran.
//
// Used by `gregale domains doctor <domain>`. The 503
// CodeDoctorDisabled error is returned when the operator
// hasn't set FAAS_DOMAIN_DOCTOR_ENABLED.
func (c *Client) DomainDoctor(ctx context.Context, domain string) (DomainDoctorReport, error) {
	var out DomainDoctorReport
	return out, c.do(ctx, "GET", "/v1/domains/"+domain+"/doctor", nil, &out)
}

// Tenant surfaces (issue #879 / ADR-100 PR-C). The CLI surface
// (cmd/gregale/commands_tenant_surfaces.go) calls these; the
// HTTP handlers they're backed by live in
// cmd/apid/handlers_tenant_surfaces.go. The ListTenantSurfaces
// path is /v1/apps/{slug}/tenant-surfaces and the SDK signature
// takes the slug so the call site doesn't rebuild the URL.

// ListTenantSurfaces returns every active tenant surface on the
// app the slug belongs to. Soft-deleted surfaces are filtered
// server-side, so the SDK returns the same set the dashboard sees.
func (c *Client) ListTenantSurfaces(ctx context.Context, slug string) ([]TenantSurfaceResponse, error) {
	var out ListTenantSurfacesResponse
	if err := c.do(ctx, "GET", "/v1/apps/"+slug+"/tenant-surfaces", nil, &out); err != nil {
		return nil, err
	}
	return out.Surfaces, nil
}

// CreateTenantSurface attaches a new surface to the app. The
// hostnames list is the seed set the customer wants to certify
// under one SAN bundle; further hostnames can be added via
// AddTenantHostname.
func (c *Client) CreateTenantSurface(ctx context.Context, slug string, req CreateTenantSurfaceRequest) (TenantSurfaceResponse, error) {
	var out TenantSurfaceResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+slug+"/tenant-surfaces", req, &out)
}

// GetTenantSurface returns one surface by id (UUID).
func (c *Client) GetTenantSurface(ctx context.Context, slug, id string) (TenantSurfaceResponse, error) {
	var out TenantSurfaceResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"/tenant-surfaces/"+id, nil, &out)
}

// DeleteTenantSurface soft-deletes the surface and cascades the
// hostnames (server-side). The next attempt to add the same
// hostname to a new surface succeeds because the orphan rows
// are hard-deleted.
func (c *Client) DeleteTenantSurface(ctx context.Context, slug, id string) error {
	return c.do(ctx, "DELETE", "/v1/apps/"+slug+"/tenant-surfaces/"+id, nil, nil)
}

// AddTenantHostname appends a hostname to an existing surface.
// The challenge token is returned in the response so the CLI
// can print the TXT record the customer must publish.
func (c *Client) AddTenantHostname(ctx context.Context, slug, surfaceID string, req AddTenantHostnameRequest) (TenantHostnameResponse, error) {
	var out TenantHostnameResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+slug+"/tenant-surfaces/"+surfaceID+"/hostnames", req, &out)
}

// RemoveTenantHostname deletes a hostname from a surface. The
// hostname is the lowercased canonical form (the server
// lowercases on the way in).
func (c *Client) RemoveTenantHostname(ctx context.Context, slug, surfaceID, hostname string) error {
	return c.do(ctx, "DELETE", "/v1/apps/"+slug+"/tenant-surfaces/"+surfaceID+"/hostnames/"+hostname, nil, nil)
}

// GetCron returns one cron by id (issue #791 PR-E / ADR-090 closure).
// Backs `gregale crons info <id>`. Wire shape matches CronResponse
// (same projection as ListCrons' per-row). The server returns a
// byte-identical 404 on missing or cross-account so the SDK does not
// invent a local branch that could leak existence.
func (c *Client) GetCron(ctx context.Context, id string) (CronResponse, error) {
	var out CronResponse
	return out, c.do(ctx, "GET", "/v1/crons/"+id, nil, &out)
}

// ListCrons returns every cron on the account when slug is empty, or
// every cron of the app named by slug (a slug or id). The ?slug= filter
// is sent only when slug is non-empty.
func (c *Client) ListCrons(ctx context.Context, slug string) ([]CronResponse, error) {
	path := "/v1/crons"
	if slug != "" {
		q := url.Values{}
		q.Set("slug", slug)
		path += "?" + q.Encode()
	}
	var out []CronResponse
	return out, c.do(ctx, "GET", path, nil, &out)
}

// ListCronsSelected lists the crons a label selector picks, on the app named
// by slug or, when slug is empty, on every app (ADR-20261031100025). An apid
// without labels ignores the selector, so callers match the returned labels
// again.
func (c *Client) ListCronsSelected(ctx context.Context, slug, selector string) ([]CronResponse, error) {
	q := url.Values{"selector": {selector}}
	if slug != "" {
		q.Set("slug", slug)
	}
	var out []CronResponse
	return out, c.do(ctx, "GET", "/v1/crons?"+q.Encode(), nil, &out)
}
func (c *Client) CreateCron(ctx context.Context, slug string, req CreateCronRequest) (CronResponse, error) {
	var out CronResponse
	return out, c.do(ctx, "POST", "/v1/crons", req, &out)
}

// UpdateCron edits a cron's schedule/path/enabled. Pointer-based
// fields let the caller distinguish "unset" from "explicit zero" —
// matches the partial-update shape of Client.UpdateApp. The wire
// method is PATCH; the idempotency-key auto-mint covers this call
// (TestDo_MutatingCallsCarryIdempotencyKey in client_test.go).
func (c *Client) UpdateCron(ctx context.Context, id string, req UpdateCronRequest) (CronResponse, error) {
	var out CronResponse
	return out, c.do(ctx, "PATCH", "/v1/crons/"+id, req, &out)
}
func (c *Client) DeleteCron(ctx context.Context, id string) error {
	return c.do(ctx, "DELETE", "/v1/crons/"+id, nil, nil)
}

// --- Jobs (issue #1184 Workstream A) ----------------------------------------
// Methods mirror the /v1/jobs surface added in M11.4. Routes are
// keyed on the customer's slug (`name`) for create/list/update/delete;
// runs + tasks use the opaque run id (uuid) so cross-account
// enumeration cannot scrape run ids. Task logs are a durable combined
// stdout/stderr tail captured before the terminal microVM is destroyed.
// The CLI surface lives in cmd/gregale/commands_jobs.go.

// ListJobs returns one account-scoped page of jobs (the /v1/jobs GET route).
// The optional arguments are limit and offset; omitting them, or passing zero
// for either, uses the server default. Non-zero values are sent verbatim so
// callers can advance using ListJobsResponse.NextOffset. The variadic form
// preserves the original ListJobs(ctx) call for existing SDK consumers.
func (c *Client) ListJobs(ctx context.Context, pagination ...int) (ListJobsResponse, error) {
	var out ListJobsResponse
	limit, offset := 0, 0
	if len(pagination) != 0 && len(pagination) != 2 {
		return out, fmt.Errorf("ListJobs expects optional limit and offset")
	}
	if len(pagination) == 2 {
		limit, offset = pagination[0], pagination[1]
	}
	path := "/v1/jobs"
	q := url.Values{}
	if limit != 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if offset != 0 {
		q.Set("offset", strconv.Itoa(offset))
	}
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// ListJobsSelected returns one page of the jobs a label selector picks
// (ADR-20261031100025); limit and offset page the matches, and zero uses the
// server default. An apid without labels ignores the selector and pages every
// job, so callers match the returned labels again.
func (c *Client) ListJobsSelected(ctx context.Context, selector string, limit, offset int) (ListJobsResponse, error) {
	q := url.Values{"selector": {selector}}
	if limit != 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if offset != 0 {
		q.Set("offset", strconv.Itoa(offset))
	}
	var out ListJobsResponse
	return out, c.do(ctx, "GET", "/v1/jobs?"+q.Encode(), nil, &out)
}

// CreateJob creates a new job under the calling account. Idempotent
// (POST → 201; replay returns the existing JobResponse with the same
// Idempotency-Key header). The handler applies per-plan defaults
// + clamps every numeric field; passing 0 on ram_mb / task_timeout_s
// / max_parallelism / retry_max lets the plan default win.
func (c *Client) CreateJob(ctx context.Context, req CreateJobRequest) (JobResponse, error) {
	var out JobResponse
	return out, c.do(ctx, "POST", "/v1/jobs", req, &out)
}

// GetJob returns one job by name (issue #1184 Workstream A).
// Backs `gregale jobs info <name>`. Wire shape matches JobResponse.
// The server returns a byte-identical 404 on missing or
// cross-account so the SDK does not leak existence (matches
// GetCron's IDOR posture).
func (c *Client) GetJob(ctx context.Context, name string) (JobResponse, error) {
	var out JobResponse
	return out, c.do(ctx, "GET", "/v1/jobs/"+name, nil, &out)
}

// ListJobRegistryCredentials returns the metadata-only credential list for a
// job. Passwords are never returned by the API.
func (c *Client) ListJobRegistryCredentials(ctx context.Context, name string) (JobRegistryCredentialListResponse, error) {
	var out JobRegistryCredentialListResponse
	return out, c.do(ctx, "GET", "/v1/jobs/"+name+"/registry-credentials", nil, &out)
}

// SetJobRegistryCredential seals and stores a private-registry credential for
// a job. The plaintext password is sent only in the TLS request body.
func (c *Client) SetJobRegistryCredential(ctx context.Context, name, registry, username, password string) (JobRegistryCredentialResponse, error) {
	var out JobRegistryCredentialResponse
	return out, c.do(ctx, "PUT", "/v1/jobs/"+name+"/registry-credentials",
		PutJobRegistryCredentialRequest{Registry: registry, Username: username, Password: password}, &out)
}

// DeleteJobRegistryCredential removes one job registry credential.
func (c *Client) DeleteJobRegistryCredential(ctx context.Context, name, registry string) error {
	return c.do(ctx, "DELETE", "/v1/jobs/"+name+"/registry-credentials?registry="+url.QueryEscape(registry), nil, nil)
}

// UpdateJob patches a job's image_ref / command / env_overrides /
// ram_mb / task_timeout_sec / max_parallelism / retry_max / status.
// Pointer-based fields let the caller distinguish "unset" from
// "explicit zero". Wire method is PATCH; the idempotency-key
// auto-mint covers this call (TestDo_MutatingCallsCarryIdempotencyKey
// in client_test.go).
func (c *Client) UpdateJob(ctx context.Context, name string, req UpdateJobRequest) (JobResponse, error) {
	var out JobResponse
	return out, c.do(ctx, "PATCH", "/v1/jobs/"+name, req, &out)
}

// DeleteJob soft-deletes a job (issue #1184 Workstream A). Returns
// 204 with a JobDeletedResponse body on success; returns 409
// CodeJobHasLiveInstances when live (kind='job_task', status NOT
// IN ('parked','destroyed')) instances exist. The server check is
// enforced inside the soft_delete_job_if_no_live_instances stored
// function (migrations/00576) so the dispatch tick cannot lose a
// task mid-flight.
func (c *Client) DeleteJob(ctx context.Context, name string) (JobDeletedResponse, error) {
	var out JobDeletedResponse
	return out, c.do(ctx, "DELETE", "/v1/jobs/"+name, nil, &out)
}

// CreateJobRun fan-outs N tasks for the given job (POST
// /v1/jobs/{name}/runs). Atomic via generate_series INSERT inside
// state.PgStore.JobRunCreate (see migrations/00255 + 00574). The
// handler validates Tasks against Plan.JobMaxTasksPerRun
// (Hobby=100, Pro=1000, Scale=5000). Idempotent (Idempotency-Key
// header auto-mint).
func (c *Client) CreateJobRun(ctx context.Context, name string, req CreateJobRunRequest) (JobRunResponse, error) {
	var out JobRunResponse
	return out, c.do(ctx, "POST", "/v1/jobs/"+name+"/runs", req, &out)
}

// CreateImageRun starts a one-task run from an OCI image (ADR-1161). A
// "pulling" status means the image is still being prepared; call again once
// GetJob reports the runner job's image ready.
func (c *Client) CreateImageRun(ctx context.Context, req CreateImageRunRequest) (ImageRunResponse, error) {
	var out ImageRunResponse
	return out, c.do(ctx, http.MethodPost, "/v1/image-runs", req, &out)
}

// SubmitExclusiveJobOperation admits a JobRun to an account-scoped policy.
// Idempotency-Key makes retries safe when the response is lost.
func (c *Client) SubmitExclusiveJobOperation(ctx context.Context, name string, request ExclusiveJobOperationRequest, idempotencyKey string) (ExclusiveOperationAccepted, error) {
	var out ExclusiveOperationAccepted
	path := "/v1/jobs/" + url.PathEscape(name) + "/operations"
	return out, c.doWithIdempotencyKey(ctx, http.MethodPost, path, request, &out, idempotencyKey)
}

// ListJobRuns returns a page of the job's run history
// (issue #1184 Workstream A). newest-first by created_at desc.
// Server clamps limit to [1,200] and surfaces a 400 Problem on
// garbage input. For a wider, cross-source view use ListInvocations.
func (c *Client) ListJobRuns(ctx context.Context, name string) (ListJobRunsResponse, error) {
	return c.ListJobRunsPage(ctx, name, 0, 0)
}

// ListJobRunsPage requests one offset page; zero limit uses the server default.
func (c *Client) ListJobRunsPage(ctx context.Context, name string, limit, offset int) (ListJobRunsResponse, error) {
	var out ListJobRunsResponse
	q := url.Values{}
	if limit != 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if offset != 0 {
		q.Set("offset", strconv.Itoa(offset))
	}
	path := "/v1/jobs/" + url.PathEscape(name) + "/runs"
	if len(q) != 0 {
		path += "?" + q.Encode()
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// ListJobScheduleOccurrences returns the durable decision history for each
// nominal scheduled time. before is the previous page's next_before cursor.
func (c *Client) ListJobScheduleOccurrences(ctx context.Context, name string, limit int, before string) (ListScheduleOccurrencesResponse, error) {
	var out ListScheduleOccurrencesResponse
	q := url.Values{}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if before != "" {
		q.Set("before", before)
	}
	path := "/v1/jobs/" + name + "/occurrences"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// ListCronScheduleOccurrences returns the durable decision history for each
// nominal cron fire. before is the previous page's next_before cursor.
func (c *Client) ListCronScheduleOccurrences(ctx context.Context, id string, limit int, before string) (ListScheduleOccurrencesResponse, error) {
	var out ListScheduleOccurrencesResponse
	q := url.Values{}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if before != "" {
		q.Set("before", before)
	}
	path := "/v1/crons/" + id + "/occurrences"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// GetCronsIdOccurrences is the typed OpenAPI route method for cron history.
func (c *Client) GetCronsIdOccurrences(ctx context.Context, id string, limit int, before string) (ListScheduleOccurrencesResponse, error) {
	return c.ListCronScheduleOccurrences(ctx, id, limit, before)
}

// GetJobsNameOccurrences is the typed OpenAPI route method for job history.
func (c *Client) GetJobsNameOccurrences(ctx context.Context, name string, limit int, before string) (ListScheduleOccurrencesResponse, error) {
	return c.ListJobScheduleOccurrences(ctx, name, limit, before)
}

// GetJobRun returns one run by id (uuid). Backs `gregale jobs run
// <name> <id>`. Wire shape matches JobRunResponse.
func (c *Client) GetJobRun(ctx context.Context, name, runID string) (JobRunResponse, error) {
	var out JobRunResponse
	return out, c.do(ctx, "GET", "/v1/jobs/"+name+"/runs/"+runID, nil, &out)
}

// CancelJobRun cancels a run (POST /v1/jobs/{name}/runs/{id}/
// cancel). For queued tasks: JobTaskCancel (status='cancelled',
// instance_id=NULL). For claimed/running tasks: SIGTERM via
// vmmd.SendSignal — the guest's job supervisor handles SIGTERM
// (30s grace), writes job_exit{exit_code=143, error_class=
// 'cancelled'}, then poweroff. Naturally idempotent (a second
// cancel returns the already-cancelled run with the same wire
// shape). Wire shape: JobRunCancelledResponse (run +
// cancelled_at).
func (c *Client) CancelJobRun(ctx context.Context, name, runID string) (JobRunCancelledResponse, error) {
	var out JobRunCancelledResponse
	return out, c.do(ctx, "POST", "/v1/jobs/"+name+"/runs/"+runID+"/cancel", nil, &out)
}

// ReplayFailedJobRun creates a linked run for unsuccessful tasks from a
// terminal run, with a fresh retry budget and the source input bindings.
func (c *Client) ReplayFailedJobRun(ctx context.Context, name, runID string) (JobRunResponse, error) {
	var out JobRunResponse
	path := "/v1/jobs/" + url.PathEscape(name) + "/runs/" + url.PathEscape(runID) + "/replay-failed"
	return out, c.do(ctx, "POST", path, nil, &out)
}

// ListJobRunTasks returns a page of the run's task rows
// (issue #1184 Workstream A). task_index 0..N-1 (zero-based; matches
// the server's CTE fan-out). Status is the closed-set {queued,
// claimed, succeeded, failed, timeout, oom, cancelled}. LeaseToken
// is intentionally OMITTED from the wire response (internal
// dispatch primitive).
func (c *Client) ListJobRunTasks(ctx context.Context, name, runID string) (ListJobTasksResponse, error) {
	return c.ListJobRunTasksPage(ctx, name, runID, 0, 0)
}

// ListJobRunTasksPage reads one offset page of task rows.
func (c *Client) ListJobRunTasksPage(ctx context.Context, name, runID string, limit, offset int) (ListJobTasksResponse, error) {
	var out ListJobTasksResponse
	path := "/v1/jobs/" + url.PathEscape(name) + "/runs/" + url.PathEscape(runID) + "/tasks"
	q := url.Values{}
	if limit != 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if offset != 0 {
		q.Set("offset", strconv.Itoa(offset))
	}
	if len(q) != 0 {
		path += "?" + q.Encode()
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// ListJobTaskAttempts returns the retained terminal outcomes for a task.
func (c *Client) ListJobTaskAttempts(ctx context.Context, name, runID string, taskIndex int) (ListJobTaskAttemptsResponse, error) {
	return c.ListJobTaskAttemptsPage(ctx, name, runID, taskIndex, 0, 0)
}

// ListJobTaskAttemptsPage reads one offset page of retained task attempts.
func (c *Client) ListJobTaskAttemptsPage(ctx context.Context, name, runID string, taskIndex, limit, offset int) (ListJobTaskAttemptsResponse, error) {
	var out ListJobTaskAttemptsResponse
	path := "/v1/jobs/" + url.PathEscape(name) + "/runs/" + url.PathEscape(runID) + "/tasks/" + strconv.Itoa(taskIndex) + "/attempts"
	q := url.Values{}
	if limit != 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if offset != 0 {
		q.Set("offset", strconv.Itoa(offset))
	}
	if len(q) != 0 {
		path += "?" + q.Encode()
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// DownloadJobArtifact verifies a managed output object and returns a signed
// GET request. Callers should also verify the downloaded SHA-256.
func (c *Client) DownloadJobArtifact(ctx context.Context, name, runID string, taskIndex int, artifact string) (JobArtifactDownloadResponse, error) {
	var out JobArtifactDownloadResponse
	path := "/v1/jobs/" + url.PathEscape(name) + "/runs/" + url.PathEscape(runID) + "/tasks/" + strconv.Itoa(taskIndex) + "/artifacts/" + url.PathEscape(artifact) + "/download"
	return out, c.do(ctx, "GET", path, nil, &out)
}

// RetryJobTask re-queues one failed, timeout, OOM, or cancelled task while
// its configured retry budget remains. The server applies the same capped
// exponential backoff as automatic retries and reopens a dead-letter run.
func (c *Client) RetryJobTask(ctx context.Context, name, runID string, taskIndex int) (JobTaskRetryResponse, error) {
	var out JobTaskRetryResponse
	path := "/v1/jobs/" + name + "/runs/" + runID + "/tasks/" + strconv.Itoa(taskIndex) + "/retry"
	return out, c.do(ctx, "POST", path, nil, &out)
}

// GetJobTaskLogs returns the task's durable combined stdout/stderr tail
// (issue #1184 Workstream A). Wire shape:
// JobTaskLogResponse (task_status + log_content + truncated +
// max_bytes). Truncated=true means the tail was capped at
// MaxBytes; clients should re-fetch with a larger limit to see
// more. Empty LogContent with Truncated=false means the task
// never produced output (common for OOM-killed tasks).
func (c *Client) GetJobTaskLogs(ctx context.Context, name, runID string, taskIndex int) (JobTaskLogResponse, error) {
	return c.GetJobTaskLogsWithMaxBytes(ctx, name, runID, taskIndex, 0)
}

// GetJobTaskLogsWithMaxBytes is GetJobTaskLogs with an optional tail size.
// A value of zero preserves the server default; positive values are sent as
// max_bytes and must be within the public 1..1 MiB range.
func (c *Client) GetJobTaskLogsWithMaxBytes(ctx context.Context, name, runID string, taskIndex, maxBytes int) (JobTaskLogResponse, error) {
	if maxBytes < 0 || maxBytes > MaxJobTaskLogMaxBytes {
		return JobTaskLogResponse{}, fmt.Errorf("max_bytes must be between 1 and %d (or 0 for the default)", MaxJobTaskLogMaxBytes)
	}
	path := "/v1/jobs/" + name + "/runs/" + runID + "/tasks/" + strconv.Itoa(taskIndex) + "/logs"
	if maxBytes > 0 {
		q := url.Values{}
		q.Set("max_bytes", strconv.Itoa(maxBytes))
		path += "?" + q.Encode()
	}
	var out JobTaskLogResponse
	return out, c.do(ctx, "GET", path, nil, &out)
}

// --- Triggers (issue #757 / ADR-100) ----------------------------------------
// Unified event-source-mapping primitive. Method names follow the
// convention pinned by cmd/sdk-coverage/main.go::methodRouteMap.

// GetTriggers lists every trigger owned by the calling account,
// optionally filtered by app_id and/or kind. Newest-first by
// created_at.
func (c *Client) GetTriggers(ctx context.Context, appID string, kind TriggerKind) ([]Trigger, error) {
	path := "/v1/triggers"
	q := url.Values{}
	if appID != "" {
		q.Set("app_id", appID)
	}
	if kind != "" {
		q.Set("kind", string(kind))
	}
	if enc := q.Encode(); enc != "" {
		path += "?" + enc
	}
	var out []Trigger
	return out, c.do(ctx, "GET", path, nil, &out)
}

// PostTriggers creates a new trigger. The Idempotency-Key header is
// auto-minted (TestDo_MutatingCallsCarryIdempotencyKey).
func (c *Client) PostTriggers(ctx context.Context, req CreateTriggerRequest) (Trigger, error) {
	var out Trigger
	return out, c.do(ctx, "POST", "/v1/triggers", req, &out)
}

// GetTriggersId returns one trigger.
func (c *Client) GetTriggersId(ctx context.Context, id string) (Trigger, error) {
	var out Trigger
	return out, c.do(ctx, "GET", "/v1/triggers/"+id, nil, &out)
}

// PatchTriggersId is a partial update.
func (c *Client) PatchTriggersId(ctx context.Context, id string, req UpdateTriggerRequest) (Trigger, error) {
	var out Trigger
	return out, c.do(ctx, "PATCH", "/v1/triggers/"+id, req, &out)
}

// DeleteTriggersId removes the trigger; ON DELETE CASCADE drops the
// trigger_records and trigger_dead_letter rows.
func (c *Client) DeleteTriggersId(ctx context.Context, id string) error {
	return c.do(ctx, "DELETE", "/v1/triggers/"+id, nil, nil)
}

// PostTriggersIdPause sets enabled=false and emits trigger_changed pg_notify.
func (c *Client) PostTriggersIdPause(ctx context.Context, id string) error {
	return c.do(ctx, "POST", "/v1/triggers/"+id+"/pause", nil, nil)
}

// PostTriggersIdResume sets enabled=true and emits trigger_changed pg_notify.
func (c *Client) PostTriggersIdResume(ctx context.Context, id string) error {
	return c.do(ctx, "POST", "/v1/triggers/"+id+"/resume", nil, nil)
}

// GetTriggersIdRecords returns records for one trigger.
func (c *Client) GetTriggersIdRecords(ctx context.Context, id, state string) (ListTriggerRecordsResponse, error) {
	path := "/v1/triggers/" + id + "/records"
	if state != "" {
		q := url.Values{}
		q.Set("state", state)
		path += "?" + q.Encode()
	}
	var out ListTriggerRecordsResponse
	return out, c.do(ctx, "GET", path, nil, &out)
}

// PostTriggersIdRecordsRidRetry moves a single record from retry/
// dead_letter back to pending. Operator-only scope on the server.
func (c *Client) PostTriggersIdRecordsRidRetry(ctx context.Context, id, recordID string) error {
	return c.do(ctx, "POST", "/v1/triggers/"+id+"/records/"+recordID+"/retry", nil, nil)
}

// PostTriggersIdRecordsRidDrop marks a dead-letter row routed_to=drop
// (already the default; this is the explicit acknowledgement).
func (c *Client) PostTriggersIdRecordsRidDrop(ctx context.Context, id, recordID string) error {
	return c.do(ctx, "POST", "/v1/triggers/"+id+"/records/"+recordID+"/drop", nil, nil)
}

// GetTriggersIdDlq returns rows from trigger_dead_letter for the trigger.
func (c *Client) GetTriggersIdDlq(ctx context.Context, id, reason string) (ListTriggerDeadLetterResponse, error) {
	path := "/v1/triggers/" + id + "/dlq"
	if reason != "" {
		q := url.Values{}
		q.Set("reason", reason)
		path += "?" + q.Encode()
	}
	var out ListTriggerDeadLetterResponse
	return out, c.do(ctx, "GET", path, nil, &out)
}

// GetTriggersIdMetrics returns the per-state count roll-up. Not the
// Prometheus surface; /v1/metrics is.
func (c *Client) GetTriggersIdMetrics(ctx context.Context, id string) (TriggerMetricsResponse, error) {
	var out TriggerMetricsResponse
	return out, c.do(ctx, "GET", "/v1/triggers/"+id+"/metrics", nil, &out)
}

// PostInvocationsDispatchBatch is the internal route schedd uses to
// post a closed batch envelope (size / window / 6MB cap). The function
// under the trigger responds with ReportBatchItemFailures verbatim.
func (c *Client) PostInvocationsDispatchBatch(ctx context.Context, body map[string]any) error {
	return c.do(ctx, "POST", "/v1/invocations:dispatch_batch", body, nil)
}

// PostTriggersBatchCreate applies a gregale.yaml triggers fragment in
// one transaction (dashboard-only shortcut).
func (c *Client) PostTriggersBatchCreate(ctx context.Context, req CreateTriggerBatchRequest) (map[string]any, error) {
	var out map[string]any
	return out, c.do(ctx, "POST", "/v1/triggers:batch_create", req, &out)
}

func (c *Client) GetTriggerWorkBinding(ctx context.Context, id string) (TriggerWorkBinding, error) {
	var out TriggerWorkBinding
	return out, c.do(ctx, "GET", "/v1/triggers/"+id+"/work-binding", nil, &out)
}

func (c *Client) PutTriggerWorkBinding(ctx context.Context, id string, binding TriggerWorkBinding) (TriggerWorkBinding, error) {
	var out TriggerWorkBinding
	return out, c.do(ctx, "PUT", "/v1/triggers/"+id+"/work-binding", binding, &out)
}

func (c *Client) DeleteTriggerWorkBinding(ctx context.Context, id string) error {
	return c.do(ctx, "DELETE", "/v1/triggers/"+id+"/work-binding", nil, nil)
}

// FireCron manually triggers a cron fire-now (issue #791 PR-C /
// ADR-090). The endpoint is asynchronous: apid inserts a pending row
// into cron_fire_now_requests and emits db.NotifyCronRunNow; schedd
// picks it up and stamps the terminal status. FireCron returns the
// 202 response immediately with the request id — callers that need
// the terminal status poll GET /v1/crons/{id}/runs (PR-A's surface)
// for the matching `cron.fired.manually` audit row, or watch the
// future GET /v1/cron-fire-now-requests/{id} endpoint.
//
// The idempotency-key auto-mint (TestDo_MutatingCallsCarryIdempotencyKey
// in client_test.go) covers this call — replays with the same key
// return the stored 202 without enqueuing a second fire.
func (c *Client) FireCron(ctx context.Context, id string) (FireCronResponse, error) {
	var out FireCronResponse
	return out, c.do(ctx, "POST", "/v1/crons/"+id+"/run", nil, &out)
}

// GetFireCronRequest is the polling surface for the cron fire-now
// read shape (issue #791 PR-D / ADR-090 §Sub-decision 7). Pairs
// with FireCron: clients POST to enqueue, then GET this endpoint
// with the returned request_id until Status reaches a terminal
// value. Read-side scope (ScopesReadSurface) — does NOT require
// deploy:write.
func (c *Client) GetFireCronRequest(ctx context.Context, requestID string) (FireCronRequestResponse, error) {
	var out FireCronRequestResponse
	return out, c.do(ctx, "GET", "/v1/cron-fire-now-requests/"+requestID, nil, &out)
}

// ListCronRuns returns a page of the cron's execution history (issue
// #791 / PR A): newest-first, server-computed duration_ms, outcome
// classification (success/failed/timeout/dead_letter/running).
// before is the LAST run id of the previous page; omit for the most
// recent page. limit is 1..100, default 10 — the handler validates
// and surfaces a 400 Problem with limit + observed on garbage input
// (matches the canonical parseCronRunsLimit helper). For a wider,
// cross-source view use ListInvocations.
func (c *Client) ListCronRuns(ctx context.Context, id, before string, limit int) (ListCronRunsResponse, error) {
	path := "/v1/crons/" + id + "/runs"
	q := url.Values{}
	if before != "" {
		q.Set("before", before)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}
	var out ListCronRunsResponse
	return out, c.do(ctx, "GET", path, nil, &out)
}

// --- Alert rules (issue #396 / ADR-045 PR 3) -------------------------------

// ListAlertRules returns every alert rule visible at the given app
// (both app-scoped and account-wide rules — design decision recorded
// in the PR 3 plan). Free plans get 402 plan_alert_rules_not_allowed;
// per-account / per-app cap trips return 403 plan_alert_rule_quota.
func (c *Client) ListAlertRules(ctx context.Context, slug string) ([]AlertRuleResponse, error) {
	var out []AlertRuleResponse
	err := c.do(ctx, "GET", "/v1/apps/"+slug+"/alerts", nil, &out)
	return out, err
}

// ListAlertRulesInEnvironment lists the rules of one project environment;
// "" lists production's (ADR-20261104120000).
func (c *Client) ListAlertRulesInEnvironment(ctx context.Context, slug, environment string) ([]AlertRuleResponse, error) {
	var out []AlertRuleResponse
	err := c.do(ctx, "GET", "/v1/apps/"+slug+"/alerts"+consumerEnvironmentQuery(environment), nil, &out)
	return out, err
}

// CreateAlertRuleInEnvironment creates a rule in one project environment;
// "" creates a production rule.
func (c *Client) CreateAlertRuleInEnvironment(ctx context.Context, slug, environment string, req CreateAlertRuleRequest) (AlertRuleResponse, error) {
	var out AlertRuleResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+slug+"/alerts"+consumerEnvironmentQuery(environment), req, &out)
}

// CreateAlertRule pins a metric to a threshold + comparison + window
// and seals the plaintext webhook_secret. The response carries the
// masked constant ("***") in webhook_secret_sealed_masked; the
// plaintext is never echoed. SSRF block (loopback / metadata) returns
// 403 image_egress_denied.
func (c *Client) CreateAlertRule(ctx context.Context, slug string, req CreateAlertRuleRequest) (AlertRuleResponse, error) {
	var out AlertRuleResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+slug+"/alerts", req, &out)
}

// GetAlertRule fetches one rule by id. IDOR-safe: a foreign account's
// rule id returns 404, not 403.
func (c *Client) GetAlertRule(ctx context.Context, slug, id string) (AlertRuleResponse, error) {
	var out AlertRuleResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"/alerts/"+id, nil, &out)
}

// UpdateAlertRule applies a partial update. Pointer-everything
// optionals let the caller distinguish "omitted" from "explicit zero".
// Metric-family swaps (e.g. error_rate_pct → failed_invocations) are
// rejected with 400 alert_rule_invalid; the caller must delete +
// recreate.
func (c *Client) UpdateAlertRule(ctx context.Context, slug, id string, req UpdateAlertRuleRequest) (AlertRuleResponse, error) {
	var out AlertRuleResponse
	return out, c.do(ctx, "PATCH", "/v1/apps/"+slug+"/alerts/"+id, req, &out)
}

// DeleteAlertRule removes the rule and returns nil on 204.
func (c *Client) DeleteAlertRule(ctx context.Context, slug, id string) error {
	return c.do(ctx, "DELETE", "/v1/apps/"+slug+"/alerts/"+id, nil, nil)
}

// RotateAlertRuleSecret installs a caller-supplied HMAC secret immediately.
// Customers should provision the receiver first; there is no old-key overlap.
// The response remains masked and never echoes the plaintext.
func (c *Client) RotateAlertRuleSecret(ctx context.Context, slug, id string, req RotateAlertRuleSecretRequest) (RotateAlertRuleSecretResponse, error) {
	var out RotateAlertRuleSecretResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+slug+"/alerts/"+id+"/rotate-secret", req, &out)
}

// ListAlertRuleDeliveries returns the most-recent alert_deliveries
// rows for one alert rule (ADR-123 PR-D), newest-first. The default
// (includeTest=false) hides rows written by Dispatcher.DispatchTest
// ("send test alert" clicks); flipping includeTest=true surfaces the
// test rows so an operator can verify the customer's webhook is
// wired correctly without polluting the production pane. limit
// clamps to 100 server-side; the SDK passes through unchanged. The
// 404 posture matches GetAlertRule (IDOR-safe — a foreign account's
// rule id is indistinguishable from a missing one).
//
// Closed-set vocabulary: each row's Status is one of
// {pending, delivered, failed}; IsTest is the PR-D discriminator.
func (c *Client) ListAlertRuleDeliveries(ctx context.Context, slug, id string, includeTest bool, limit int) ([]AlertDeliveryResponse, error) {
	var out []AlertDeliveryResponse
	q := url.Values{}
	if includeTest {
		q.Set("include_test", "true")
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	path := "/v1/apps/" + slug + "/alerts/" + id + "/deliveries"
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// --- Alert presets (ADR-123 / issue #1233) -------------------------------

// ListAlertPresets returns the 8-row alert-preset catalog (issue
// #1233, ADR-123). The catalog is small enough that no pagination
// is needed — the SDK returns the flat slice verbatim. Disabled
// rows are returned with enabled_in_catalog=false (so the CLI
// renders them as "coming soon") and below-minimum-plan rows are
// returned with their minimum_plan field intact (so the CLI /
// dashboard can render an "upgrade to <plan>" hint per row).
func (c *Client) ListAlertPresets(ctx context.Context) ([]AlertPresetResponse, error) {
	var out []AlertPresetResponse
	return out, c.do(ctx, "GET", "/v1/alert-presets", nil, &out)
}

// EnableAlertPreset instantiates a catalog row as a real
// alert_rules row. The (metric, comparison, threshold, window_spec,
// default_cooldown_minutes) quadruple is pre-filled server-side;
// the caller supplies webhook_url + webhook_secret (the delivery
// channel). CooldownMinutes and Enabled are optional overrides
// (catalog defaults win when omitted). Returns 201 with the
// instantiated AlertRuleResponse so the dashboard renders the new
// rule alongside hand-rolled ones.
//
// Plan-tier gate: if the caller's plan is below the preset's
// minimum_plan, the server returns 402
// plan_alert_presets_not_allowed. The SDK surfaces the error
// verbatim; the CLI prints the message and exits 1.
func (c *Client) EnableAlertPreset(ctx context.Context, slug, presetName string, req EnableAlertPresetRequest) (AlertRuleResponse, error) {
	var out AlertRuleResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+slug+"/alert-presets/"+presetName+"/enable", req, &out)
}

// TestAlertPreset test-fires the customer's instantiated alert
// preset against the webhook URL they configured at enable time
// (issue #1233 / ADR-123 PR-C commit 2). The synthetic event body
// carries payload.test=true so the customer's receiver can branch
// on the discriminator and skip production alert paths (e.g.
// PagerDuty incidents). Returns 200 with the TestAlertPresetResponse
// on success — Status, Test, DeliveryID, Attempts — or 502 when
// the dispatcher's retry budget is exhausted.
//
// Idempotency-Key is intentionally NOT required here: every POST
// mints a fresh 32-char-hex delivery_id, so replay-safety is
// guaranteed per-call rather than via the SDK dedup table. A
// retried POST by the customer is a fresh dispatch attempt, which
// is the right semantic for "is my webhook working?" — the
// customer wants to see the receiver handle the test again.
func (c *Client) TestAlertPreset(ctx context.Context, slug, presetName string) (TestAlertPresetResponse, error) {
	var out TestAlertPresetResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+slug+"/alert-presets/"+presetName+"/test", nil, &out)
}

// --- Edge rules (ADR-089, planned) ----------------------------------------

// ListEdgeRules returns every edge rule owned by the authenticated
// account across all apps. The dashboard uses this for the "Edge
// Rules" overview pane; the CLI uses it for `gregale edge-rules list`.
// Empty account → empty slice (NOT an error). Free plans only see
// rule kinds their plan unlocks — the server still lists them.
func (c *Client) ListEdgeRules(ctx context.Context) ([]EdgeRuleResponse, error) {
	var out []EdgeRuleResponse
	return out, c.do(ctx, "GET", "/v1/edge-rules", nil, &out)
}

// ListEdgeRulesForApp returns every edge rule bound to one app,
// ordered by priority ASC (gateway match order). Empty list when the
// app has no rules.
func (c *Client) ListEdgeRulesForApp(ctx context.Context, slug string) ([]EdgeRuleResponse, error) {
	var out []EdgeRuleResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"/edge-rules", nil, &out)
}

// ListCoveringEdgeRulesForApp is ListEdgeRulesForApp plus the rules of the
// account's other apps whose host pattern can cover the app's hosts, which
// the gateway applies there too (ADR-091 amendment 2026-10-31). Each rule
// carries its own app_id. An apid that predates the parameter returns the
// app's own rules.
func (c *Client) ListCoveringEdgeRulesForApp(ctx context.Context, slug string) ([]EdgeRuleResponse, error) {
	var out []EdgeRuleResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"/edge-rules?covering=true", nil, &out)
}

// CreateEdgeRule attaches a new rule to the slug's app. Plan-kind
// gate (jwt|ip → 402 plan_edge_rule_kind_not_allowed) and per-app
// quota (402 plan_limit_edge_rules) surface on this call. Action is
// a kind-tagged json.RawMessage — the SDK doesn't constrain which
// kinds pair with which shapes; that's the server's job. The
// response is the row the gateway matcher will see.
func (c *Client) CreateEdgeRule(ctx context.Context, slug string, req CreateEdgeRuleRequest) (EdgeRuleResponse, error) {
	var out EdgeRuleResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+slug+"/edge-rules", req, &out)
}

// GetEdgeRule fetches one rule by id. IDOR-safe: a foreign account's
// rule id returns 404, not 403 — same convention as GetAlertRule.
func (c *Client) GetEdgeRule(ctx context.Context, id string) (EdgeRuleResponse, error) {
	var out EdgeRuleResponse
	return out, c.do(ctx, "GET", "/v1/edge-rules/"+id, nil, &out)
}

// UpdateEdgeRule applies a partial update. Pointer-everything
// optionals mirror UpdateAlertRule. Kind is NOT patchable (rotating
// kind mid-life would break the action union); the customer must
// delete + recreate. Action is *json.RawMessage — nil leaves the
// existing jsonb column untouched; non-nil replaces it whole.
func (c *Client) UpdateEdgeRule(ctx context.Context, id string, req UpdateEdgeRuleRequest) (EdgeRuleResponse, error) {
	var out EdgeRuleResponse
	return out, c.do(ctx, "PATCH", "/v1/edge-rules/"+id, req, &out)
}

// UpdateEdgeRuleIfMatch is UpdateEdgeRule with an If-Match precondition
// (ADR-961): ifMatch is the SetETag of an earlier read, and the update is
// refused with CodeEdgeRulesVersionMismatch when the app's rules changed
// since. An empty ifMatch sends no precondition.
func (c *Client) UpdateEdgeRuleIfMatch(ctx context.Context, id string, req UpdateEdgeRuleRequest, ifMatch string) (EdgeRuleResponse, error) {
	if ifMatch == "" {
		return c.UpdateEdgeRule(ctx, id, req)
	}
	var out EdgeRuleResponse
	return out, c.doWithHeaders(ctx, "PATCH", "/v1/edge-rules/"+id, req, &out, http.Header{"If-Match": {ifMatch}})
}

// DeleteEdgeRule removes the rule and returns nil on 204.
func (c *Client) DeleteEdgeRule(ctx context.Context, id string) error {
	return c.do(ctx, "DELETE", "/v1/edge-rules/"+id, nil, nil)
}

// GetEdgeRuleStats returns per-rule match counts over window (1h, 24h or 7d;
// empty means 24h) (ADR-960).
func (c *Client) GetEdgeRuleStats(ctx context.Context, slug, window string) (EdgeRuleStatsResponse, error) {
	path := "/v1/apps/" + slug + "/edge-rules/stats"
	if window != "" {
		path += "?window=" + url.QueryEscape(window)
	}
	var out EdgeRuleStatsResponse
	return out, c.do(ctx, "GET", path, nil, &out)
}

// GetEdgeRuleRecipeSuggestions returns the protection recipes suggested from
// the app's last 7 days of traffic (ADR-20261020105000).
func (c *Client) GetEdgeRuleRecipeSuggestions(ctx context.Context, slug string) (EdgeRuleRecipeSuggestionsResponse, error) {
	var out EdgeRuleRecipeSuggestionsResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"/edge-rules/suggestions", nil, &out)
}

// GetEdgeRuleStatsWithSeries is GetEdgeRuleStats with each rule's hourly
// match totals (ADR-20261020105001).
func (c *Client) GetEdgeRuleStatsWithSeries(ctx context.Context, slug, window string) (EdgeRuleStatsResponse, error) {
	v := url.Values{"series": {"true"}}
	if window != "" {
		v.Set("window", window)
	}
	var out EdgeRuleStatsResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"/edge-rules/stats?"+v.Encode(), nil, &out)
}

// ListEdgeRuleEvents returns sampled edge-rule matches for an app, newest
// first (ADR-964). Pass the response's NextCursor to continue.
func (c *Client) ListEdgeRuleEvents(ctx context.Context, slug string, q EdgeRuleEventsQuery) (EdgeRuleEventsResponse, error) {
	v := url.Values{}
	for k, val := range map[string]string{"rule": q.RuleID, "outcome": q.Outcome, "request_id": q.RequestID, "since": q.Since, "cursor": q.Cursor} {
		if val != "" {
			v.Set(k, val)
		}
	}
	if q.Limit > 0 {
		v.Set("limit", strconv.Itoa(q.Limit))
	}
	path := "/v1/apps/" + slug + "/edge-rules/events"
	if len(v) > 0 {
		path += "?" + v.Encode()
	}
	var out EdgeRuleEventsResponse
	return out, c.do(ctx, "GET", path, nil, &out)
}

// GetEdgeWAFReview returns an app's WAF detections grouped for a
// false-positive review (ADR-831 amendment 13). ruleID and since are
// optional; since defaults to 7d.
func (c *Client) GetEdgeWAFReview(ctx context.Context, slug, ruleID, since string) (EdgeWAFReviewResponse, error) {
	v := url.Values{}
	if ruleID != "" {
		v.Set("rule", ruleID)
	}
	if since != "" {
		v.Set("since", since)
	}
	path := "/v1/apps/" + slug + "/edge-rules/waf-review"
	if len(v) > 0 {
		path += "?" + v.Encode()
	}
	var out EdgeWAFReviewResponse
	return out, c.do(ctx, "GET", path, nil, &out)
}

// UpdateEdgeWAFExclusions adds and removes CRS rule IDs on a kind=waf rule's
// exclusions, keeping the rest of its action (ADR-831 amendment 13).
func (c *Client) UpdateEdgeWAFExclusions(ctx context.Context, id string, req EdgeWAFExclusionsRequest) (EdgeRuleResponse, error) {
	var out EdgeRuleResponse
	return out, c.do(ctx, "POST", "/v1/edge-rules/"+url.PathEscape(id)+"/waf-exclusions", req, &out)
}

// edgeRuleListPath is a list URL. A non-empty app names a company app whose
// organization's lists the call manages (ADR-091 amendment 2026-11-03);
// empty manages the caller's personal lists.
func edgeRuleListPath(name, app string) string {
	path := "/v1/edge-rule-lists"
	if name != "" {
		path += "/" + url.PathEscape(name)
	}
	if app != "" {
		path += "?app=" + url.QueryEscape(app)
	}
	return path
}

// ListEdgeRuleLists returns the reusable edge-rule lists, without items
// (ADR-963): the caller's own, or a company app's when app is set.
func (c *Client) ListEdgeRuleLists(ctx context.Context, app string) (ListEdgeRuleListsResponse, error) {
	var out ListEdgeRuleListsResponse
	return out, c.do(ctx, "GET", edgeRuleListPath("", app), nil, &out)
}

// GetEdgeRuleList returns one list with its items (ADR-963).
func (c *Client) GetEdgeRuleList(ctx context.Context, name, app string) (EdgeRuleListResponse, error) {
	var out EdgeRuleListResponse
	return out, c.do(ctx, "GET", edgeRuleListPath(name, app), nil, &out)
}

// CreateEdgeRuleList creates a list (ADR-963).
func (c *Client) CreateEdgeRuleList(ctx context.Context, req CreateEdgeRuleListRequest, app string) (EdgeRuleListResponse, error) {
	var out EdgeRuleListResponse
	return out, c.do(ctx, "POST", edgeRuleListPath("", app), req, &out)
}

// UpdateEdgeRuleList edits a list (ADR-963).
func (c *Client) UpdateEdgeRuleList(ctx context.Context, name string, req UpdateEdgeRuleListRequest, app string) (EdgeRuleListResponse, error) {
	var out EdgeRuleListResponse
	return out, c.do(ctx, "PATCH", edgeRuleListPath(name, app), req, &out)
}

// DeleteEdgeRuleList deletes an unreferenced list (ADR-963).
func (c *Client) DeleteEdgeRuleList(ctx context.Context, name, app string) error {
	return c.do(ctx, "DELETE", edgeRuleListPath(name, app), nil, nil)
}

// ListEdgeRuleSetVersions returns the app's recorded edge-rule set versions,
// newest first, without rule bodies (ADR-961).
func (c *Client) ListEdgeRuleSetVersions(ctx context.Context, slug string) ([]EdgeRuleSetVersionResponse, error) {
	var out []EdgeRuleSetVersionResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"/edge-rules/versions", nil, &out)
}

// GetEdgeRuleSetVersion returns one recorded version with its rules.
func (c *Client) GetEdgeRuleSetVersion(ctx context.Context, slug string, version int) (EdgeRuleSetVersionResponse, error) {
	var out EdgeRuleSetVersionResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"/edge-rules/versions/"+strconv.Itoa(version), nil, &out)
}

// RollbackEdgeRules restores the app's edge rules to a recorded version and
// returns the rules now in force. The restore is recorded as a new version.
func (c *Client) RollbackEdgeRules(ctx context.Context, slug string, version int) ([]EdgeRuleResponse, error) {
	var out []EdgeRuleResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+slug+"/edge-rules/rollback", RollbackEdgeRulesRequest{Version: version}, &out)
}

// CreateCORSEdgeRuleOpts is the typed CORS convenience shape used by
// CreateCORSEdgeRule (CORS improvements D5). Every field maps 1:1 to
// an EdgeRuleCORSAction field; the helper below packs them into a
// CreateEdgeRuleRequest with Kind="cors" so the customer-side SDK
// surface doesn't expose the kind/action union. Node + Python SDKs
// get the same shape via `make sdk-gen` (they read the kebab-style
// POST directly from OpenAPI — no parallel typed helper there).
//
// Priority defaults to 100 when zero (the gateway's middle bucket,
// matching the validator-side default on CreateEdgeRuleRequest).
// MaxAgeSeconds defaults to 600 (10 min — within the 24h cap
// EdgeRuleCORSAction.Validate enforces server-side). AllowOrigins
// must be non-empty; passing an empty slice returns an error before
// the HTTP round-trip so the customer gets a synchronous signal
// rather than a 422.
type CreateCORSEdgeRuleOpts struct {
	MatchHost        string
	MatchPath        string
	MatchMethods     []string
	AllowOrigins     []string
	AllowMethods     []string
	AllowHeaders     []string
	ExposeHeaders    []string
	AllowCredentials bool
	MaxAgeSeconds    int
}

// CreateCORSEdgeRule attaches a CORS-kind edge rule to the slug's
// app (CORS improvements D5). It is a thin wrapper around
// CreateEdgeRule that builds the EdgeRuleCORSAction JSON payload
// and pins the kind to "cors" so callers don't have to assemble
// the action blob themselves. Plan gate (402 plan_edge_rule_kind_not_allowed)
// and per-app quota (402 plan_limit_edge_rules) still surface
// from the underlying CreateEdgeRule — the helper adds zero
// behaviour beyond action-blob construction.
func (c *Client) CreateCORSEdgeRule(ctx context.Context, slug string, opts CreateCORSEdgeRuleOpts) (EdgeRuleResponse, error) {
	if len(opts.AllowOrigins) == 0 {
		var zero EdgeRuleResponse
		return zero, errors.New("CreateCORSEdgeRule: AllowOrigins must be non-empty")
	}
	if opts.MatchHost == "" {
		var zero EdgeRuleResponse
		return zero, errors.New("CreateCORSEdgeRule: MatchHost is required (use the app's primary domain)")
	}
	priority := 100
	action := EdgeRuleCORSAction{
		AllowOrigins:     opts.AllowOrigins,
		AllowMethods:     opts.AllowMethods,
		AllowHeaders:     opts.AllowHeaders,
		ExposeHeaders:    opts.ExposeHeaders,
		AllowCredentials: opts.AllowCredentials,
		MaxAgeSeconds:    opts.MaxAgeSeconds,
	}
	if action.MaxAgeSeconds == 0 {
		action.MaxAgeSeconds = 600
	}
	raw, err := json.Marshal(action)
	if err != nil {
		var zero EdgeRuleResponse
		return zero, fmt.Errorf("CreateCORSEdgeRule: marshal action: %w", err)
	}
	req := CreateEdgeRuleRequest{
		MatchHost:    opts.MatchHost,
		MatchPath:    opts.MatchPath,
		MatchMethods: opts.MatchMethods,
		Priority:     &priority,
		Kind:         "cors",
		Action:       raw,
	}
	var out EdgeRuleResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+slug+"/edge-rules", req, &out)
}

// --- Event-driven surface (Move 2) -----------------------------------------
//
// The 10 routes exposed under /v1/apps/{slug}/invoke[/async],
// /v1/apps/{slug}/queues/{send,receive,{id}/ack},
// /v1/apps/{slug}/delayed-tasks, /v1/delayed-tasks/{id}, and
// /v1/invocations[/{id}]. Names follow the spec's natural verb, not
// the route path — see cmd/sdk-coverage/main.go::methodRouteMap for
// the explicit rename table.

// InvokeApp synchronously invokes an app and long-polls for the
// result. Timeout is bounded by the server (5s on Free, 30s on paid
// plans); the call returns 504 long_poll_timeout if the cap elapses
// before the row reaches a terminal state.
func (c *Client) InvokeApp(ctx context.Context, slug string, req InvokeRequest) (InvokeResponse, error) {
	var out InvokeResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+slug+"/invoke", req, &out)
}

// InvokeAppAsync enqueues the invocation and returns 202 + id + the
// status URL. The drain picks the row up on the next 1s tick.
func (c *Client) InvokeAppAsync(ctx context.Context, slug string, req InvokeRequest) (AsyncInvokeResponse, error) {
	var out AsyncInvokeResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+slug+"/invoke/async", req, &out)
}

func (c *Client) ListAppWorkPolicies(ctx context.Context, slug string) (WorkPolicyListResponse, error) {
	var out WorkPolicyListResponse
	return out, c.do(ctx, http.MethodGet, "/v1/apps/"+url.PathEscape(slug)+"/work-policies", nil, &out)
}

func (c *Client) UpsertAppWorkPolicy(ctx context.Context, slug, name string, req UpsertWorkPolicyRequest) (WorkPolicyResponse, error) {
	var out WorkPolicyResponse
	return out, c.do(ctx, http.MethodPut, "/v1/apps/"+url.PathEscape(slug)+"/work-policies/"+url.PathEscape(name), req, &out)
}

func (c *Client) DeleteAppWorkPolicy(ctx context.Context, slug, name string) error {
	return c.do(ctx, http.MethodDelete, "/v1/apps/"+url.PathEscape(slug)+"/work-policies/"+url.PathEscape(name), nil, nil)
}

func (c *Client) CancelPendingAppWork(ctx context.Context, slug, name string, req CancelPendingWorkRequest) (CancelPendingWorkResponse, error) {
	var out CancelPendingWorkResponse
	return out, c.do(ctx, http.MethodPost, "/v1/apps/"+url.PathEscape(slug)+"/work-policies/"+url.PathEscape(name)+"/cancel-pending", req, &out)
}

// QueueSend enqueues a payload on the per-app FIFO queue. Cap-checked
// against the plan's MaxQueueDepth at the handler.
func (c *Client) QueueSend(ctx context.Context, slug string, req QueueSendRequest) (QueueSendResponse, error) {
	var out QueueSendResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+slug+"/queues/send", req, &out)
}

// QueueSendBatch sends up to QueueSendBatchMaxMessages messages to one queue
// in order, as one API request. Each result says whether its message was
// accepted.
func (c *Client) QueueSendBatch(ctx context.Context, slug string, req QueueSendBatchRequest) (QueueSendBatchResponse, error) {
	var out QueueSendBatchResponse
	return out, c.do(ctx, http.MethodPost, "/v1/apps/"+url.PathEscape(slug)+"/queues/send-batch", req, &out)
}

// SendAppMessage reliably enqueues a CloudEvents-wrapped message for another
// Gregale application. The returned invocation id is visible through the
// ordinary invocation and DLQ APIs.
func (c *Client) SendAppMessage(ctx context.Context, targetApp string, req SendAppMessageRequest) (SendAppMessageResponse, error) {
	var out SendAppMessageResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+targetApp+"/inbox", req, &out)
}

// QueueReceive long-polls for the next dispatched row on the queue.
// 30s server-side cap; on timeout returns (zero, ErrLongPollTimeout)
// — caller is expected to retry. Stays open across the app's
// dispatched rows until one lands or the cap elapses.
func (c *Client) QueueReceive(ctx context.Context, slug string) (QueueReceiveResponse, error) {
	var out QueueReceiveResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+slug+"/queues/receive", nil, &out)
}

// AckQueueRow is a no-op state change (the row is already completed
// when invocation_done fires) — idempotent; a re-ack returns 204.
func (c *Client) AckQueueRow(ctx context.Context, slug, id string) error {
	return c.do(ctx, "POST", "/v1/apps/"+slug+"/queues/"+id+"/ack", nil, nil)
}

// QueueState returns depth / in-flight / oldest-pending stats for the
// app's queue. Read-only: no lease is acquired, no row is mutated.
// PlanCap is MaxQueueDepth for the app's plan so dashboards can render
// "depth / cap" without a second plan lookup.
func (c *Client) QueueState(ctx context.Context, slug string) (QueueStateResponse, error) {
	var out QueueStateResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"/queues/state", nil, &out)
}

// QueuePeek lists up to `limit` pending messages on the app's queue
// without acquiring a lease or incrementing attempts. Repeated calls
// return the same rows in the same order (the server guarantee is
// "byte-identical" — no SQL state changes). Pass `before` (the id
// returned as NextBefore in the previous page) to paginate; empty
// NextBefore means "no more pages".
func (c *Client) QueuePeek(ctx context.Context, slug string, limit int, before string) (QueuePeekResponse, error) {
	q := url.Values{}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if before != "" {
		q.Set("before", before)
	}
	path := "/v1/apps/" + slug + "/queues/peek"
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}
	var out QueuePeekResponse
	return out, c.do(ctx, "GET", path, nil, &out)
}

// ReplayQueueDeadLetter sends a dead-lettered queue message again.
func (c *Client) ReplayQueueDeadLetter(ctx context.Context, slug, id string) (AsyncInvokeResponse, error) {
	var out AsyncInvokeResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+url.PathEscape(slug)+"/queues/dead_letter/"+url.PathEscape(id)+"/replay", nil, &out)
}

// QueueDeadLetter lists messages that exhausted the plan's retry
// budget (state='dead_letter'). Read-only: no lease, no mutation.
// Ordered newest-first; same cursor convention as QueuePeek.
func (c *Client) QueueDeadLetter(ctx context.Context, slug string, limit int, before string) (QueueDeadLetterResponse, error) {
	q := url.Values{}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if before != "" {
		q.Set("before", before)
	}
	path := "/v1/apps/" + slug + "/queues/dead_letter"
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}
	var out QueueDeadLetterResponse
	return out, c.do(ctx, "GET", path, nil, &out)
}

// ListDeadLetterEvents returns the unified app-level dead-letter ledger for
// queue invocations and broker trigger records, newest first.
func (c *Client) ListDeadLetterEvents(ctx context.Context, slug string, limit int, before string) (DeadLetterEventsResponse, error) {
	q := url.Values{}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if before != "" {
		q.Set("before", before)
	}
	path := "/v1/apps/" + slug + "/dlq"
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}
	var out DeadLetterEventsResponse
	return out, c.do(ctx, "GET", path, nil, &out)
}

// GetDeadLetterEvent reads one unified dead-letter event by app-scoped id.
func (c *Client) GetDeadLetterEvent(ctx context.Context, slug, eventID string) (DeadLetterEvent, error) {
	var out DeadLetterEvent
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"/dlq/"+eventID, nil, &out)
}

// ReplayDeadLetterEvent atomically resets the source queue or trigger record
// to pending and stamps the event's replayed_at audit field.
func (c *Client) ReplayDeadLetterEvent(ctx context.Context, slug, eventID string) (DeadLetterEvent, error) {
	var out DeadLetterEvent
	return out, c.do(ctx, "POST", "/v1/apps/"+slug+"/dlq/"+eventID+"/replay", nil, &out)
}

// ReplayAllDeadLetterEvents atomically replays up to limit pending unified
// dead-letter events for an app.
func (c *Client) ReplayAllDeadLetterEvents(ctx context.Context, slug string, limit int) (DeadLetterReplayAllResponse, error) {
	q := url.Values{}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	path := "/v1/apps/" + slug + "/dlq:replay_all"
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}
	var out DeadLetterReplayAllResponse
	return out, c.do(ctx, "POST", path, nil, &out)
}

// DeleteDeadLetterEvent purges one app-scoped ledger row without touching its
// dead-lettered source record.
func (c *Client) DeleteDeadLetterEvent(ctx context.Context, slug, eventID string) error {
	return c.do(ctx, "DELETE", "/v1/apps/"+slug+"/dlq/"+eventID, nil, nil)
}

// PurgeDeadLetterEvents removes up to limit unified ledger rows while leaving
// their dead-lettered source records untouched.
func (c *Client) PurgeDeadLetterEvents(ctx context.Context, slug string, limit int) (DeadLetterPurgeResponse, error) {
	q := url.Values{}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	path := "/v1/apps/" + slug + "/dlq"
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}
	var out DeadLetterPurgeResponse
	return out, c.do(ctx, "DELETE", path, nil, &out)
}

// Generated-name compatibility helpers kept alongside the ergonomic methods
// above so sdk-check can prove every OpenAPI path has a Go entry point.
func (c *Client) GetAppsSlugDlq(ctx context.Context, slug string, limit int, before string) (DeadLetterEventsResponse, error) {
	return c.ListDeadLetterEvents(ctx, slug, limit, before)
}

func (c *Client) GetAppsSlugDlqId(ctx context.Context, slug, eventID string) (DeadLetterEvent, error) {
	return c.GetDeadLetterEvent(ctx, slug, eventID)
}

func (c *Client) PostAppsSlugDlqIdReplay(ctx context.Context, slug, eventID string) (DeadLetterEvent, error) {
	return c.ReplayDeadLetterEvent(ctx, slug, eventID)
}

func (c *Client) PostAppsSlugDlqReplayAll(ctx context.Context, slug string, limit int) (DeadLetterReplayAllResponse, error) {
	return c.ReplayAllDeadLetterEvents(ctx, slug, limit)
}

func (c *Client) DeleteAppsSlugDlqId(ctx context.Context, slug, eventID string) error {
	return c.DeleteDeadLetterEvent(ctx, slug, eventID)
}

func (c *Client) DeleteAppsSlugDlq(ctx context.Context, slug string, limit int) (DeadLetterPurgeResponse, error) {
	return c.PurgeDeadLetterEvents(ctx, slug, limit)
}

// ListAccountDeadLetterEvents returns the account-wide failed-events ledger,
// including app-owned events and account-owned job/workflow failures.
func (c *Client) ListAccountDeadLetterEvents(ctx context.Context, limit int, before string) (AccountDeadLetterEventsResponse, error) {
	q := url.Values{}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if before != "" {
		q.Set("before", before)
	}
	path := "/v1/account/dlq"
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}
	var out AccountDeadLetterEventsResponse
	return out, c.do(ctx, "GET", path, nil, &out)
}

func (c *Client) GetAccountDeadLetterEvent(ctx context.Context, eventID string) (DeadLetterEvent, error) {
	var out DeadLetterEvent
	return out, c.do(ctx, "GET", "/v1/account/dlq/"+eventID, nil, &out)
}

func (c *Client) ReplayAccountDeadLetterEvent(ctx context.Context, eventID string) (DeadLetterEvent, error) {
	var out DeadLetterEvent
	return out, c.do(ctx, "POST", "/v1/account/dlq/"+eventID+"/replay", nil, &out)
}

func (c *Client) ReplayAllAccountDeadLetterEvents(ctx context.Context, limit int) (AccountDeadLetterReplayAllResponse, error) {
	q := url.Values{}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	path := "/v1/account/dlq:replay_all"
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}
	var out AccountDeadLetterReplayAllResponse
	return out, c.do(ctx, "POST", path, nil, &out)
}

func (c *Client) DeleteAccountDeadLetterEvent(ctx context.Context, eventID string) error {
	return c.do(ctx, "DELETE", "/v1/account/dlq/"+eventID, nil, nil)
}

func (c *Client) PurgeAccountDeadLetterEvents(ctx context.Context, limit int) (AccountDeadLetterPurgeResponse, error) {
	q := url.Values{}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	path := "/v1/account/dlq"
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}
	var out AccountDeadLetterPurgeResponse
	return out, c.do(ctx, "DELETE", path, nil, &out)
}

// Generated-name compatibility helpers for account-wide DLQ routes.
func (c *Client) GetAccountDlq(ctx context.Context, limit int, before string) (AccountDeadLetterEventsResponse, error) {
	return c.ListAccountDeadLetterEvents(ctx, limit, before)
}

func (c *Client) GetAccountDlqId(ctx context.Context, eventID string) (DeadLetterEvent, error) {
	return c.GetAccountDeadLetterEvent(ctx, eventID)
}

func (c *Client) PostAccountDlqIdReplay(ctx context.Context, eventID string) (DeadLetterEvent, error) {
	return c.ReplayAccountDeadLetterEvent(ctx, eventID)
}

func (c *Client) PostAccountDlqReplayAll(ctx context.Context, limit int) (AccountDeadLetterReplayAllResponse, error) {
	return c.ReplayAllAccountDeadLetterEvents(ctx, limit)
}

func (c *Client) DeleteAccountDlqId(ctx context.Context, eventID string) error {
	return c.DeleteAccountDeadLetterEvent(ctx, eventID)
}

func (c *Client) DeleteAccountDlq(ctx context.Context, limit int) (AccountDeadLetterPurgeResponse, error) {
	return c.PurgeAccountDeadLetterEvents(ctx, limit)
}

// CreateDelayedTask schedules a delayed-task row to fire at the
// given future timestamp. Cap-checked against MaxDelayedTasksPerApp.
func (c *Client) CreateDelayedTask(ctx context.Context, slug string, req DelayedTaskRequest) (DelayedTaskResponse, error) {
	var out DelayedTaskResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+slug+"/delayed-tasks", req, &out)
}

// CreateDelayedTaskWithIdempotencyKey lets producers reuse the same key when
// retrying an uncertain create response, preventing duplicate scheduled work.
func (c *Client) CreateDelayedTaskWithIdempotencyKey(ctx context.Context, slug string, req DelayedTaskRequest, idempotencyKey string) (DelayedTaskResponse, error) {
	var out DelayedTaskResponse
	return out, c.doWithIdempotencyKey(ctx, "POST", "/v1/apps/"+slug+"/delayed-tasks", req, &out, idempotencyKey)
}

// ListDelayedTasks returns one newest-first page for an app.
func (c *Client) ListDelayedTasks(ctx context.Context, slug, before string, limit int) (ListDelayedTasksResponse, error) {
	var out ListDelayedTasksResponse
	q := url.Values{}
	if before != "" {
		q.Set("before", before)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	path := "/v1/apps/" + slug + "/delayed-tasks"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// GetDelayedTask returns a single delayed-task by id. Account-scoped
// — cross-account reads surface 404, not 200 with a foreign row.
func (c *Client) GetDelayedTask(ctx context.Context, id string) (DelayedTaskResponse, error) {
	var out DelayedTaskResponse
	return out, c.do(ctx, "GET", "/v1/delayed-tasks/"+id, nil, &out)
}

// CancelDelayedTask cancels a pending delayed-task and returns the row's
// resulting state. A dispatching or terminal row is reported unchanged.
func (c *Client) CancelDelayedTask(ctx context.Context, id string) (DelayedTaskResponse, error) {
	var out DelayedTaskResponse
	return out, c.do(ctx, "DELETE", "/v1/delayed-tasks/"+id, nil, &out)
}

// ListInvocations paginates the account's invocations by `?before=<id>`
// (the LAST id of the returned slice). Defaults to 20 per page.
func (c *Client) ListInvocations(ctx context.Context, before string, limit int) (ListInvocationsResponse, error) {
	var out ListInvocationsResponse
	q := url.Values{}
	if before != "" {
		q.Set("before", before)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	path := "/v1/invocations"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// GetInvocation returns a single invocation by id. Account-scoped.
func (c *Client) GetInvocation(ctx context.Context, id string) (Invocation, error) {
	var out Invocation
	return out, c.do(ctx, "GET", "/v1/invocations/"+id, nil, &out)
}

func (c *Client) ListExclusiveWorkPolicies(ctx context.Context) (ExclusiveWorkPolicyList, error) {
	var out ExclusiveWorkPolicyList
	return out, c.do(ctx, http.MethodGet, "/v1/account/operation-policies", nil, &out)
}

func (c *Client) UpsertExclusiveWorkPolicy(ctx context.Context, name string, policy ExclusivePolicyRequest) (ExclusiveWorkPolicyRecord, error) {
	var out ExclusiveWorkPolicyRecord
	return out, c.do(ctx, http.MethodPut, "/v1/account/operation-policies/"+url.PathEscape(name), policy, &out)
}

func (c *Client) RetireExclusiveWorkPolicy(ctx context.Context, name string) (ExclusiveWorkPolicyRecord, error) {
	var out ExclusiveWorkPolicyRecord
	err := c.do(ctx, http.MethodDelete, "/v1/account/operation-policies/"+url.PathEscape(name), nil, &out)
	return out, err
}

func (c *Client) UpsertExclusiveTriggerBinding(ctx context.Context, source, triggerID string, binding ExclusiveTriggerBindingRequest) (ExclusiveTriggerBindingRecord, error) {
	var out ExclusiveTriggerBindingRecord
	path := "/v1/account/operation-trigger-bindings/" + url.PathEscape(source) + "/" + url.PathEscape(triggerID)
	return out, c.do(ctx, http.MethodPut, path, binding, &out)
}

func (c *Client) GetExclusiveTriggerBinding(ctx context.Context, source, triggerID string) (ExclusiveTriggerBindingRecord, error) {
	var out ExclusiveTriggerBindingRecord
	path := "/v1/account/operation-trigger-bindings/" + url.PathEscape(source) + "/" + url.PathEscape(triggerID)
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}

func (c *Client) DeleteExclusiveTriggerBinding(ctx context.Context, source, triggerID string) error {
	path := "/v1/account/operation-trigger-bindings/" + url.PathEscape(source) + "/" + url.PathEscape(triggerID)
	return c.do(ctx, http.MethodDelete, path, nil, nil)
}

// SubmitExclusiveOperation uses an account-authorized tenant selection when
// tenantID is set. A downstream tenant credential should use
// SubmitPlatformTenantExclusiveOperation so identity comes from that token.
func (c *Client) SubmitExclusiveOperation(ctx context.Context, slug, tenantID string, request ExclusiveOperationRequest, idempotencyKey string) (ExclusiveOperationAccepted, error) {
	var out ExclusiveOperationAccepted
	path := "/v1/apps/" + url.PathEscape(slug) + "/operations"
	if tenantID != "" {
		path = "/v1/account/platform-tenants/" + url.PathEscape(tenantID) + "/apps/" + url.PathEscape(slug) + "/operations"
	}
	return out, c.doWithIdempotencyKey(ctx, http.MethodPost, path, request, &out, idempotencyKey)
}

// SubmitExclusiveAppTaskOperation admits a deployment-attached command to an
// app's account-scoped exclusive-operation lane.
func (c *Client) SubmitExclusiveAppTaskOperation(ctx context.Context, slug string, request ExclusiveAppTaskOperationRequest, idempotencyKey string) (ExclusiveOperationAccepted, error) {
	var out ExclusiveOperationAccepted
	path := "/v1/apps/" + url.PathEscape(slug) + "/operations/tasks"
	return out, c.doWithIdempotencyKey(ctx, http.MethodPost, path, request, &out, idempotencyKey)
}

func (c *Client) SubmitPlatformTenantExclusiveOperation(ctx context.Context, slug string, request ExclusiveOperationRequest, idempotencyKey string) (ExclusiveOperationAccepted, error) {
	var out ExclusiveOperationAccepted
	path := "/v1/platform-tenant-self/apps/" + url.PathEscape(slug) + "/operations"
	return out, c.doWithIdempotencyKey(ctx, http.MethodPost, path, request, &out, idempotencyKey)
}

func (c *Client) GetExclusiveOperation(ctx context.Context, id string) (ExclusiveOperationRecord, error) {
	var out ExclusiveOperationRecord
	return out, c.do(ctx, http.MethodGet, "/v1/operations/"+url.PathEscape(id), nil, &out)
}

func (c *Client) CancelExclusiveOperation(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodPost, "/v1/operations/"+url.PathEscape(id)+"/cancel", nil, nil)
}

func (c *Client) GetPlatformTenantExclusiveOperation(ctx context.Context, id string) (ExclusiveOperationRecord, error) {
	var out ExclusiveOperationRecord
	return out, c.do(ctx, http.MethodGet, "/v1/platform-tenant-self/operations/"+url.PathEscape(id), nil, &out)
}

func (c *Client) CancelPlatformTenantExclusiveOperation(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodPost, "/v1/platform-tenant-self/operations/"+url.PathEscape(id)+"/cancel", nil, nil)
}

// ReplayInvocation recovers failed or dead-lettered unbound unkeyed work.
// Each parent creates one durable child, preserving its request, customer,
// environment and trusted lineage. Repeated calls return that child regardless
// of request keys, including after completion. Further recovery targets the
// failed child. A pruned child returns 409 invocation_replay_unavailable.
// The parent and its current app must still belong to the caller.
func (c *Client) ReplayInvocation(ctx context.Context, id string) (AsyncInvokeResponse, error) {
	var out AsyncInvokeResponse
	return out, c.do(ctx, "POST", "/v1/invocations/"+id+"/replay", nil, &out)
}

// ReplayKeyedInvocation recovers failed keyed work in its captured lane.
// Repeating the same parent returns its existing child without re-execution.
func (c *Client) ReplayKeyedInvocation(ctx context.Context, id string) (AsyncInvokeResponse, error) {
	var out AsyncInvokeResponse
	return out, c.do(ctx, "POST", "/v1/invocations/"+url.PathEscape(id)+"/replay-keyed", nil, &out)
}

// QueueDeadLetterReplay resets a dead-letter queue row back to
// 'pending' with attempts=0 so the drain picks it up again. ADR-134
// PR-C closes the previously-missing queue DLQ replay path —
// distinct from ReplayInvocation (which enqueues a NEW row tagged
// Source=InvocationReplay). This endpoint mutates the row in place
// so the dashboard's replay history view can track the chain on a
// single row id.
func (c *Client) QueueDeadLetterReplay(ctx context.Context, slug, id string) (AsyncInvokeResponse, error) {
	var out AsyncInvokeResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+slug+"/queues/dead_letter/"+id+"/replay", nil, &out)
}

// API keys.
//
// CreateKey accepts an explicit scopes slice. Pass nil to preserve the
// historical "full access" behavior (the server defaults nil to
// ["admin"]). See ADR-034 for the scope vocabulary.
func (c *Client) ListKeys(ctx context.Context) ([]APIKeyResponse, error) {
	var out []APIKeyResponse
	return out, c.do(ctx, "GET", "/v1/keys", nil, &out)
}

// CreateKey mints an account key; projects limits an agent key to those
// projects' apps (ADR-20261104085712).
func (c *Client) CreateKey(ctx context.Context, label string, scopes []string, projects ...string) (APIKeyResponse, error) {
	var out APIKeyResponse
	return out, c.do(ctx, "POST", "/v1/keys", CreateKeyRequest{Label: label, Scopes: scopes, Projects: projects}, &out)
}
func (c *Client) DeleteKey(ctx context.Context, id string) error {
	return c.do(ctx, "DELETE", "/v1/keys/"+id, nil, nil)
}

// RotateKey mints a new key and demotes the old key in a single
// transaction (issue #189 / IAM-5). The new plaintext is returned
// exactly once; the old plaintext is never re-issued.
//
// OldKey.ExpiresAt is the GRACE deadline applied to the old key
// (set to now() when grace_window_days=0, atomic rotation). The
// customer's CI captures the new plaintext at rotation time and
// rolls over before old_key_expires_at.
func (c *Client) RotateKey(ctx context.Context, id string) (RotateKeyResponse, error) {
	var out RotateKeyResponse
	return out, c.do(ctx, "POST", "/v1/keys/"+id+"/rotate", nil, &out)
}

// RotateKeyWithGrace rotates a key and sets, for this rotation only, how
// many days the old key keeps working. 0 revokes the old key at once; use
// it when the key leaked.
func (c *Client) RotateKeyWithGrace(ctx context.Context, id string, graceWindowDays int) (RotateKeyResponse, error) {
	var out RotateKeyResponse
	return out, c.do(ctx, "POST", "/v1/keys/"+id+"/rotate", RotateKeyRequest{GraceWindowDays: &graceWindowDays}, &out)
}

// GetGraceWindow returns the customer's per-account rotation
// grace-window override (issue #189 / IAM-5). days=null means
// "no override" — the rotation handler uses the plan default.
func (c *Client) GetGraceWindow(ctx context.Context) (GraceWindowResponse, error) {
	var out GraceWindowResponse
	return out, c.do(ctx, "GET", "/v1/account/keys/grace_window_days", nil, &out)
}

// SetGraceWindow writes the per-account rotation grace-window
// override. days=0 means atomic rotation; days=nil clears the
// override and falls back to the plan default.
func (c *Client) SetGraceWindow(ctx context.Context, days *int) (GraceWindowResponse, error) {
	var out GraceWindowResponse
	return out, c.do(ctx, "PATCH", "/v1/account/keys/grace_window_days", SetGraceWindowRequest{Days: days}, &out)
}

// PR 6 (issue #190 / IAM-6 / ADR-061) — org-scoped API key surface.
// Every method takes the org slug as the first argument; the wire
// paths under /v1/orgs/{slug}/keys/* are the canonical replacement
// for the legacy /v1/keys/* paths (which stamp org_id = caller's
// personal org but otherwise stay working through PR 9).
//
// The org-scoped and account-scoped surfaces emit the same wire
// shape (APIKeyResponse), so swapping the SDK client call is the
// only change a downstream consumer makes.

// ListOrgAPIKeys returns every API key the org owns, including
// rotated/revoked rows. The active org must be set via the X-Active-Org
// header (the client picks that up from the WithActiveOrg option or
// the request middleware). Returns the response wrapper that includes
// the total list and the per-row org_id.
func (c *Client) ListOrgAPIKeys(ctx context.Context, slug string) (ListOrgAPIKeysResponse, error) {
	var out ListOrgAPIKeysResponse
	return out, c.do(ctx, "GET", "/v1/orgs/"+slug+"/keys", nil, &out)
}

// CreateOrgAPIKey mints a new API key against the org. Returns the
// standard APIKeyResponse — plaintext is present on this single
// response and never returned again. `scopes` is optional; nil
// defaults to ["admin"] on the server side (mirrors CreateKey). projects
// limits an agent key to those projects' apps (ADR-20261104085712).
func (c *Client) CreateOrgAPIKey(ctx context.Context, slug, label string, scopes []string, projects ...string) (APIKeyResponse, error) {
	var out APIKeyResponse
	return out, c.do(ctx, "POST", "/v1/orgs/"+slug+"/keys", CreateOrgAPIKeyRequest{Label: label, Scopes: scopes, Projects: projects}, &out)
}

// GetOrgAPIKey fetches a single key by id within the org. Cross-org
// probes collapse to 404 server-side (IDOR-safe; matches
// DeleteAppReturning).
func (c *Client) GetOrgAPIKey(ctx context.Context, slug, id string) (APIKeyResponse, error) {
	var out APIKeyResponse
	return out, c.do(ctx, "GET", "/v1/orgs/"+slug+"/keys/"+id, nil, &out)
}

// RevokeOrgAPIKey soft-revokes an API key within the org. Returns no
// body (204); subsequent bearer-auth attempts hit ErrAPIKeyRevoked.
func (c *Client) RevokeOrgAPIKey(ctx context.Context, slug, id string) error {
	return c.do(ctx, "DELETE", "/v1/orgs/"+slug+"/keys/"+id, nil, nil)
}

// RotateOrgAPIKey mints a new key and demotes the predecessor in
// one transaction (mirrors RotateKey semantics on the org-scoped
// path). The new key inherits the predecessor's label when `label`
// is empty. The grace window resolves from the per-account override
// (set via SetGraceWindow), with the api.DefaultAPIKeyGraceWindowDays
// fallback.
func (c *Client) RotateOrgAPIKey(ctx context.Context, slug, id, label string) (RotateOrgAPIKeyResponse, error) {
	var out RotateOrgAPIKeyResponse
	return out, c.do(ctx, "POST", "/v1/orgs/"+slug+"/keys/"+id+"/rotate",
		RotateOrgAPIKeyRequest{Label: label}, &out)
}

// Per-app deploy tokens. These credentials are scoped to one app and are
// intended for CI/CD callers that should not hold an account-wide fp_live_
// key. The plaintext is returned only by CreateDeployToken and
// RotateDeployToken; ListDeployTokens is always metadata-only.

// ListDeployTokens returns every deploy-token row for an app, including
// grace and revoked predecessors. The server never returns plaintext here.
func (c *Client) ListDeployTokens(ctx context.Context, slug string) (ListDeployTokensResponse, error) {
	var out ListDeployTokensResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"/deploy-tokens", nil, &out)
}

// CreateDeployToken mints a deploy:write credential bound to slug. The
// response contains the plaintext exactly once; store it in CI immediately.
func (c *Client) CreateDeployToken(ctx context.Context, slug string, req CreateDeployTokenRequest) (DeployTokenResponse, error) {
	var out DeployTokenResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+slug+"/deploy-tokens", req, &out)
}

// RevokeDeployToken permanently disables an app deploy token. The operation
// is idempotent for an already-revoked row.
func (c *Client) RevokeDeployToken(ctx context.Context, slug, id string) error {
	return c.do(ctx, "DELETE", "/v1/apps/"+slug+"/deploy-tokens/"+id, nil, nil)
}

// RotateDeployToken atomically mints a replacement and revokes the
// predecessor. The replacement plaintext is returned exactly once.
func (c *Client) RotateDeployToken(ctx context.Context, slug, id string, req RotateDeployTokenRequest) (RotateDeployTokenResponse, error) {
	var out RotateDeployTokenResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+slug+"/deploy-tokens/"+id+"/rotate", req, &out)
}

// Audit events (IAM-4, ADR-035). The events table is append-only
// (spec §5), so this surface is read-only by design. since and
// kindPrefix are optional — pass empty strings to read the full
// 50-row default window. limit is bounded server-side at 100; values
// larger are silently capped per the same convention as ListSecrets.

// ListWakeTimeline returns the typed wake-stage timeline for a given
// wake_id (issue #517 / PR-C / ADR-064). Oldest-first; the dashboard
// reads it as a forward narrative (queue_accepted → admitted →
// boot_started → boot_completed → readiness_200 → proxy_first_byte).
//
// since is an exclusive RFC3339 lower bound (at > since). The legacy
// timestamp hint can skip equal-time events; use ListWakeTimelinePage for
// keyset continuation. limit is bounded to 1..1000; larger values are rejected.
//
// Cross-account visibility is enforced server-side: the slug must
// resolve to the caller's account, and each row's data.app_id is
// forge-checked against the resolved app id. A row that mismatches
// is dropped silently so a malicious admin can't surface a
// foreign-tenant frame in this timeline.
func (c *Client) ListWakeTimeline(ctx context.Context, slug, wakeID, since string, limit int) (WakeTimelineResponse, error) {
	var out WakeTimelineResponse
	q := url.Values{}
	if since != "" {
		q.Set("since", since)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	path := "/v1/apps/" + slug + "/wakes/" + wakeID + "/timeline"
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// ListSidecarTimeline returns the init, restart, and health-transition frames
// for one sidecar (issue #463 / ADR-069). Events are oldest-first and Latest
// contains the most recent health status when a health frame exists.
//
// since is an RFC 3339 timestamp and limit is bounded server-side at 1000.
// Cross-account visibility is enforced server-side by the slug ownership and
// per-row data.app_id forge-proof checks.
func (c *Client) ListSidecarTimeline(ctx context.Context, slug, sidecarName, since string, limit int) (SidecarTimelineResponse, error) {
	var out SidecarTimelineResponse
	q := url.Values{}
	if since != "" {
		q.Set("since", since)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	path := "/v1/apps/" + slug + "/sidecars/" + sidecarName + "/timeline"
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// ListAuditEvents returns the caller's auth audit events newest-first.
// includeAnonymous (Wave 0 PR-C / ADR-047) toggles subject=NULL rows —
// the defensive case where the app row was deleted between wake and
// the stateless-advisory audit emit. Default false to match the
// /v1/audit-events route's customer-facing default. appID (Wave 0
// PR-C / ADR-047) filters the overscan window to events whose
// data.app_id matches — the dashboard's per-app drill-down.
func (c *Client) ListAuditEvents(ctx context.Context, since, kindPrefix, appID string, limit int, includeAnonymous bool) (ListAuditEventsResponse, error) {
	var out ListAuditEventsResponse
	q := url.Values{}
	if since != "" {
		q.Set("since", since)
	}
	if kindPrefix != "" {
		q.Set("kind_prefix", kindPrefix)
	}
	if appID != "" {
		q.Set("app_id", appID)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if includeAnonymous {
		q.Set("include_anonymous", "true")
	}
	path := "/v1/audit-events"
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// GetAuditEvent fetches a single auth audit event by id. Cross-account
// lookups 404 the same way unknown ids do, so a caller cannot enumerate
// other accounts' row counts by id-probing.
func (c *Client) GetAuditEvent(ctx context.Context, id string) (AuditEventResponse, error) {
	var out AuditEventResponse
	return out, c.do(ctx, "GET", "/v1/audit-events/"+id, nil, &out)
}

// ListAuditLog returns the caller's audit-log entries newest-first
// (issue #755 / PR-6). Reads the FK-free `audit_log` table
// (migrations/00163_audit_log.sql), distinct from ListAuditEvents
// which reads the live `events` table. Customer-scoped: pinned to
// the calling account's id inside the handler; `account_id IS NULL`
// rows are filtered out server-side.
func (c *Client) ListAuditLog(ctx context.Context, since, kindPrefix string, limit int) (ListAuditLogResponse, error) {
	return c.ListAuditLogPage(ctx, "", since, kindPrefix, limit)
}

// ListAuditLogPage is the cursor-aware customer audit-log read. Pass the
// previous response's NextBefore back unchanged; an empty before starts at
// the newest row.
func (c *Client) ListAuditLogPage(ctx context.Context, before, since, kindPrefix string, limit int) (ListAuditLogResponse, error) {
	var out ListAuditLogResponse
	q := url.Values{}
	if before != "" {
		q.Set("before", before)
	}
	if since != "" {
		q.Set("since", since)
	}
	if kindPrefix != "" {
		q.Set("kind_prefix", kindPrefix)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	path := "/v1/audit-log"
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// ListAuditLogAll is the operator-side read of the audit-log
// surface (issue #755 / PR-6). Admin-scoped: reads across accounts
// when `accountID == ""` and surfaces `account_id IS NULL` rows
// when `includeAnonymous == true`. Gated server-side on the
// admin scope; the SDK caller must be holding an admin API key or
// an admin session.
func (c *Client) ListAuditLogAll(ctx context.Context, accountID, since, kindPrefix string, limit int, includeAnonymous bool) (ListAuditLogResponse, error) {
	return c.ListAuditLogAllPage(ctx, "", accountID, since, kindPrefix, limit, includeAnonymous)
}

// ListAuditLogAllPage is the cursor-aware operator audit-log read. Pass the
// previous response's NextBefore back unchanged; an empty before starts at
// the newest row.
func (c *Client) ListAuditLogAllPage(ctx context.Context, before, accountID, since, kindPrefix string, limit int, includeAnonymous bool) (ListAuditLogResponse, error) {
	var out ListAuditLogResponse
	q := url.Values{}
	if before != "" {
		q.Set("before", before)
	}
	if accountID != "" {
		q.Set("account_id", accountID)
	}
	if since != "" {
		q.Set("since", since)
	}
	if kindPrefix != "" {
		q.Set("kind_prefix", kindPrefix)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if includeAnonymous {
		q.Set("include_anonymous", "true")
	}
	path := "/v1/audit-log/all"
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// CLI auth device-code flow (spec §2.2).

// MintCliAuthCode anonymously mints a fresh login code bound to a device
// code; ExchangeCliAuthLogin exchanges it.
func (c *Client) MintCliAuthCode(ctx context.Context) (CliAuthCodeResponse, error) {
	return c.mintCliAuthLoginCode(ctx, CliAuthCodeRequest{Device: true})
}

// MintCliAuthLoopbackCode mints a one-click login code whose approval is
// sent to 127.0.0.1:port (ADR-20261111170000). The response's Loopback is
// false when the server kept the typed-code flow.
func (c *Client) MintCliAuthLoopbackCode(ctx context.Context, port int) (CliAuthCodeResponse, error) {
	return c.mintCliAuthLoginCode(ctx, CliAuthCodeRequest{Device: true, LoopbackPort: port})
}

// mintCliAuthLoginCode mints a login code bound to a fresh verifier, whose
// SHA-256 goes as the code challenge and which only the exchange sees, so a
// device code that leaks on its way back (browser history, a local server's
// log) is useless alone. A server that predates code challenges refuses the
// unknown field with 400; the request is then sent once without it.
func (c *Client) mintCliAuthLoginCode(ctx context.Context, req CliAuthCodeRequest) (CliAuthCodeResponse, error) {
	verifier, challenge, err := NewCliAuthVerifier()
	if err != nil {
		return CliAuthCodeResponse{}, err
	}
	withChallenge := req
	withChallenge.CodeChallenge = challenge
	var out CliAuthCodeResponse
	err = c.do(ctx, "POST", "/v1/cli-auth/code", withChallenge, &out)
	var ae *APIError
	if errors.As(err, &ae) && ae.Problem.Status == http.StatusBadRequest {
		out = CliAuthCodeResponse{}
		return out, c.do(ctx, "POST", "/v1/cli-auth/code", req, &out)
	}
	if err != nil {
		return out, err
	}
	out.Verifier = verifier
	return out, nil
}

// ExchangeCliAuthLogin polls for a minted code's approval: with its device
// code when the server issued one, else with the code (an older server).
func (c *Client) ExchangeCliAuthLogin(ctx context.Context, minted CliAuthCodeResponse) (CliAuthExchangeResponse, error) {
	if minted.DeviceCode == "" {
		return c.ExchangeCliAuthCode(ctx, strings.ReplaceAll(minted.Code, "-", ""))
	}
	var out CliAuthExchangeResponse
	return out, c.do(ctx, "POST", "/v1/cli-auth/exchange",
		CliAuthExchangeRequest{DeviceCode: minted.DeviceCode, CodeVerifier: minted.Verifier}, &out)
}

// ExchangeCliAuthCode polls the server for the user's approval.
func (c *Client) ExchangeCliAuthCode(ctx context.Context, code string) (CliAuthExchangeResponse, error) {
	var out CliAuthExchangeResponse
	return out, c.do(ctx, "POST", "/v1/cli-auth/exchange",
		CliAuthExchangeRequest{Code: code}, &out)
}

// Dashboard auth (issue #165, ADR-032 PR #2). The SDK uses these
// against a tokenless Client (NewClient returns one with token="");
// the auth flows issue a session cookie but the SDK does not consume
// it — the dashboard cookie is the only auth artifact on the browser
// side. Programmatic auth stays on the device-code flow above, where
// the customer can mint a real api_key via the dashboard after
// signing in.
//
// PasswordSignup creates an account (if the email is unbound) and
// signs the caller in. The same response shape as PasswordLogin:
// {account_id, plan}, no api_key. Anti-enumeration: a colliding
// signup attempt returns 401 invalid_credentials, not 409 — the
// SDK and the CLI render the same generic "sign in failed" copy.
func (c *Client) PasswordSignup(ctx context.Context, email, password string) (PasswordLoginResponse, error) {
	var out PasswordLoginResponse
	return out, c.do(ctx, "POST", "/signup",
		PasswordSignupRequest{Email: email, Password: password}, &out)
}

// PasswordLogin signs the caller in with email + password. The
// success response does NOT carry an API key — the session cookie is
// the only auth artifact. The SDK does not consume the cookie; the
// caller is expected to follow the 302 redirect or to exchange the
// session via the device-code flow for API access.
func (c *Client) PasswordLogin(ctx context.Context, email, password string) (PasswordLoginResponse, error) {
	var out PasswordLoginResponse
	return out, c.do(ctx, "POST", "/login",
		PasswordLoginRequest{Email: email, Password: password}, &out)
}

// PostAuthSignup creates an account (or signs in an existing one)
// and returns a freshly-minted api_key. Used by `gregale signup` on
// the interactive (password) path. The success body carries an
// api_key.Plaintext — the caller must persist it before returning.
//
// Distinct from PasswordSignup: this hits the JSON-only
// /v1/auth/signup route (no session cookie), and the response
// carries the api_key payload. Both /v1/auth/signup and
// /v1/auth/login return the same ProgrammaticAuthResponse shape.
//
// Method name follows deriveMethodName (cmd/sdk-coverage/main.go) —
// POST + auth/signup → PostAuthSignup. Auto-derived; no pin needed.
func (c *Client) PostAuthSignup(ctx context.Context, email, password string) (ProgrammaticAuthResponse, error) {
	var out ProgrammaticAuthResponse
	return out, c.do(ctx, "POST", "/v1/auth/signup",
		PasswordSignupRequest{Email: email, Password: password}, &out)
}

// PostAuthLogin signs the caller in via email + password and
// returns a freshly-issued api_key. Mirror of PostAuthSignup for the
// "I already have an account" CLI use case. Both endpoints share the
// same wire shape.
//
// Method name follows deriveMethodName — POST + auth/login →
// PostAuthLogin. Auto-derived; no pin needed.
func (c *Client) PostAuthLogin(ctx context.Context, email, password string) (ProgrammaticAuthResponse, error) {
	var out ProgrammaticAuthResponse
	return out, c.do(ctx, "POST", "/v1/auth/login",
		PasswordLoginRequest{Email: email, Password: password}, &out)
}

// PostAuthOidcExchange trades an IdP-issued JWT (e.g. the
// ACTIONS_ID_TOKEN_REQUEST_TOKEN from GitHub Actions) for a
// short-lived opaque bearer (5 min TTL, fp_oidc_ prefix). Used by
// the CI deploy path so customers can swap the long-lived
// GREGALE_TOKEN secret for keyless OIDC. The wire contract is
// PR-A (ADR-101 / issue #270); PR-B adds the CLI flag + Action
// input that drives this call.
//
// Method name follows deriveMethodName — POST + auth/oidc/exchange →
// PostAuthOidcExchange. Auto-derived; no pin needed.
func (c *Client) PostAuthOidcExchange(ctx context.Context, req OIDCExchangeRequest) (OIDCExchangeResponse, error) {
	var out OIDCExchangeResponse
	return out, c.do(ctx, "POST", "/v1/auth/oidc/exchange", req, &out)
}

// PostAuthSignupMagicLink asks the server to email a one-time signup
// link. Always returns 200 with an identical body — the response is
// not a promise of email; the CLI prints "Check your email" and
// exits 0 regardless of whether the email is bound (anti-enumeration).
//
// Method name follows deriveMethodName — POST + auth/signup/magic-link
// → PostAuthSignupMagic-link (the dash survives because deriveMethodName
// only title-cases the first byte of each segment).
func (c *Client) PostAuthSignupMagicLink(ctx context.Context, email string) error {
	return c.do(ctx, "POST", "/v1/auth/signup/magic-link",
		MagicLinkSignupRequest{Email: email}, nil)
}

// RequestPasswordReset mints a password-reset email. The server
// always returns 200 with an identical body regardless of whether the
// email is bound to an account, so the surface does not leak account
// presence. The full reset URL is sent via the platform's mailer
// (recorded in mail_wiring_test.go); the SDK caller never sees the
// token.
func (c *Client) RequestPasswordReset(ctx context.Context, email string) error {
	return c.do(ctx, "POST", "/login/forgot",
		PasswordResetRequest{Email: email}, nil)
}

// ConfirmPasswordReset consumes a one-shot reset token and sets the
// new password. The token is the base64url-encoded value from the
// email link (NOT the SHA-256 hash the server stored). A replay
// (already-consumed token) returns 410 reset_token_invalid.
func (c *Client) ConfirmPasswordReset(ctx context.Context, token, newPassword string) error {
	return c.do(ctx, "POST", "/auth/reset",
		PasswordResetConfirm{Token: token, NewPassword: newPassword}, nil)
}

// SetPassword is retained for source compatibility, but the endpoint
// is dashboard-session-only and cannot be called by this bearer-key
// client. Use SetPasswordWithSession when the caller owns the
// dashboard session cookie and the matching CSRF token.
func (c *Client) SetPassword(ctx context.Context, password string) error {
	return c.do(ctx, "POST", "/dashboard/account/set-password",
		SetPasswordRequest{Password: password}, nil)
}

// SetPasswordWithSession updates the password through the
// dashboard-cookie form surface. sessionCookie is the opaque value
// of the faas_sid cookie; input.CSRFToken is sent both as the
// csrf_token form field and as the faas_csrf double-submit cookie.
// The endpoint returns 302 /dashboard/account/ on success, so this
// method accepts only that redirect and does not follow it. A 302 to
// /login (missing or invalid session) remains an error.
func (c *Client) SetPasswordWithSession(ctx context.Context, sessionCookie string, input SetPasswordRequest) error {
	form := url.Values{
		"password":   {input.Password},
		"csrf_token": {input.CSRFToken},
	}
	if input.CurrentPassword != "" {
		form.Set("current_password", input.CurrentPassword)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		c.baseURL+"/dashboard/account/set-password", strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Idempotency-Key", newUUIDv4())
	sessioncookie.AddToRequest(req, sessionCookie)
	req.AddCookie(&http.Cookie{Name: "faas_csrf", Value: input.CSRFToken})

	noRedirect := *c.http
	noRedirect.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return c.doReqWithSuccess(&noRedirect, req, nil, func(resp *http.Response) bool {
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return true
		}
		return resp.StatusCode == http.StatusFound && resp.Header.Get("Location") == "/dashboard/account/"
	})
}

// Logout clears the dashboard session. Idempotent — clearing a
// non-existent session is a no-op.
func (c *Client) Logout(ctx context.Context) error {
	return c.do(ctx, "POST", "/logout", nil, nil)
}

// Secrets (spec §11/G2). Plaintext VALUE never leaves the caller
// except via SetSecret's body.
//
// ADR-092 PR-B: every secrets helper gains an optional scope
// argument. Pass "" to write to / read from the default scope
// (same wire shape as pre-PR-B callers — pre-PR-B code paths
// are preserved by the scope="" branch). Pass a scope name to
// read or write a specific row; the client appends ?scope=<name>
// to the path. The pre-PR-B ListSecrets / SetSecret / UnsetSecret /
// RotateSecret stay as scope="" wrappers for backward-compat.
func (c *Client) ListSecrets(ctx context.Context, slug string) (AppSecretListResponse, error) {
	return c.ListSecretsWithScope(ctx, slug, "")
}

// ListSecretsWithScope is the scope-aware sibling of ListSecrets.
// scope="" reads from the default scope (flat `secrets` array);
// scope="__all__" returns the nested `secrets_by_scope` map
// (ADR-092, mirror of ADR-090 D3's env_by_scope).
func (c *Client) ListSecretsWithScope(ctx context.Context, slug, scope string) (AppSecretListResponse, error) {
	var out AppSecretListResponse
	return out, c.do(ctx, "GET", c.scopeQuery("/v1/apps/"+slug+"/secrets", scope), nil, &out)
}

// GetAppEnvDiff returns the (rows × scopes) matrix of env
// vars + secrets for an app (ADR-117 PR-C). The matrix is
// always full — there is no `?scope=` filter in v1. Secret
// cells never carry plaintext on the wire (the EnvDiffCell
// DTO's omitempty on Value for secret cells is the
// load-bearing security property; the renderer in
// cmd/gregale/commands_env_diff.go::renderEnvDiffCell is
// the other half of the same property).
func (c *Client) GetAppEnvDiff(ctx context.Context, slug string) (EnvDiffResponse, error) {
	var out EnvDiffResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"/env-diff", nil, &out)
}

// GetSecrets returns every sealed secret across the caller's account
// (issue #393). One call replaces N per-app ListSecrets calls. Each
// row carries app_id and app_slug so the dashboard renders
// "foo-app / DATABASE_URL" without a parallel /v1/apps lookup.
// Ciphertext is the age-sealed envelope (base64); plaintext VALUE
// is never on the wire (same invariant as ListSecrets). Cursor is
// the (app_slug, key) pair, encoded as "<slug>|<key>" — see
// ADR-045.
func (c *Client) GetSecrets(ctx context.Context, before string, limit int) (ListSecretsForAccountResponse, error) {
	var out ListSecretsForAccountResponse
	path := "/v1/secrets"
	if before != "" || limit > 0 {
		path += "?"
		if before != "" {
			path += "before=" + url.QueryEscape(before)
		}
		if limit > 0 {
			if before != "" {
				path += "&"
			}
			path += "limit=" + strconv.Itoa(limit)
		}
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}
func (c *Client) SetSecret(ctx context.Context, slug, key, value string) error {
	return c.SetSecretWithScope(ctx, slug, key, value, "")
}

// SetSecretWithScope is the scope-aware sibling of SetSecret. The
// reserved sentinel "__all__" is rejected by the server with 400
// env_scope_reserved; the client doesn't pre-validate so the
// error envelope reaches the caller verbatim.
func (c *Client) SetSecretWithScope(ctx context.Context, slug, key, value, scope string) error {
	return c.SetSecretWithScopeAndClass(ctx, slug, key, value, scope, "")
}

// SetSecretWithScopeAndClass updates one sealed secret and optionally changes
// its snapshot-retention class. Empty class preserves an existing class and
// defaults a new row to persistent.
func (c *Client) SetSecretWithScopeAndClass(ctx context.Context, slug, key, value, scope, secretClass string) error {
	return c.putVariable(ctx, "/v1/apps/"+slug+"/secrets/"+key, scope, key, false,
		PutAppSecretRequest{Value: value, SecretClass: secretClass})
}
func (c *Client) UnsetSecret(ctx context.Context, slug, key string) error {
	return c.UnsetSecretWithScope(ctx, slug, key, "")
}

// UnsetSecretWithScope is the scope-aware sibling of UnsetSecret.
// Same reserved-sentinel posture as SetSecretWithScope.
func (c *Client) UnsetSecretWithScope(ctx context.Context, slug, key, scope string) error {
	return c.do(ctx, "DELETE", c.configWriteQuery("/v1/apps/"+slug+"/secrets/"+key, scope), nil, nil)
}

// UnsetSecretWithScopeAndStatus deletes a secret and returns the durable
// runtime acknowledgement snapshot created by the same transaction.
func (c *Client) UnsetSecretWithScopeAndStatus(ctx context.Context, slug, key, scope string) (AppSecretRevocationResponse, error) {
	var out AppSecretRevocationResponse
	headers := make(http.Header)
	headers.Set("Prefer", "return=representation")
	path := c.configWriteQuery("/v1/apps/"+slug+"/secrets/"+key, scope)
	if c.purgeHistory {
		sep := "?"
		if strings.Contains(path, "?") {
			sep = "&"
		}
		path += sep + "purge_history=true"
	}
	err := c.doWithHeaders(ctx, "DELETE", path, nil, &out, headers)
	return out, err
}

// GetSecretRevocation reads the durable, value-free progress record for a
// deleted app secret.
func (c *Client) GetSecretRevocation(ctx context.Context, slug, revocationID string) (AppSecretRevocationResponse, error) {
	var out AppSecretRevocationResponse
	path := "/v1/apps/" + url.PathEscape(slug) + "/secret-revocations/" + url.PathEscape(revocationID)
	return out, c.do(ctx, "GET", path, nil, &out)
}

// RotateSecret (ADR-089 PR-B) re-seals the (slug, key) row under
// the current host identity. Distinct verb from SetSecret so the
// server can emit the secret.rotated audit kind (vs secret.set).
// Returns the RotateAppSecretResponse so the CLI can render the
// rotated_at timestamp and the kid.
func (c *Client) RotateSecret(ctx context.Context, slug, key, value string) (RotateAppSecretResponse, error) {
	return c.RotateSecretWithScope(ctx, slug, key, value, "")
}

// RotateSecretWithScope is the scope-aware sibling of RotateSecret.
// Same reserved-sentinel posture as SetSecretWithScope.
func (c *Client) RotateSecretWithScope(ctx context.Context, slug, key, value, scope string) (RotateAppSecretResponse, error) {
	var out RotateAppSecretResponse
	return out, c.do(ctx, "POST",
		c.configWriteQuery("/v1/apps/"+slug+"/secrets/"+key+"/rotate", scope),
		RotateAppSecretRequest{Value: value}, &out)
}

// ListConfigRevisions lists a scope's config revisions, newest first, with
// its newest config guard (ADR-1451). limit <= 0 uses the server default.
func (c *Client) ListConfigRevisions(ctx context.Context, slug, scope string, limit int) (ListConfigRevisionsResponse, error) {
	var out ListConfigRevisionsResponse
	v := url.Values{}
	if scope != "" {
		v.Set("scope", scope)
	}
	if limit > 0 {
		v.Set("limit", strconv.Itoa(limit))
	}
	path := "/v1/apps/" + url.PathEscape(slug) + "/config/revisions"
	if len(v) > 0 {
		path += "?" + v.Encode()
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// GetConfigRevision reads one config revision with its variables and secret
// versions (never secret values).
func (c *Client) GetConfigRevision(ctx context.Context, slug, scope string, revision int64) (ConfigRevisionDetail, error) {
	var out ConfigRevisionDetail
	path := c.scopeQuery("/v1/apps/"+url.PathEscape(slug)+"/config/revisions/"+strconv.FormatInt(revision, 10), scope)
	return out, c.do(ctx, "GET", path, nil, &out)
}

// GetConfigGuard reads a scope's newest config guard and its verdict.
func (c *Client) GetConfigGuard(ctx context.Context, slug, scope string) (ConfigGuard, error) {
	var out ConfigGuard
	return out, c.do(ctx, "GET", c.scopeQuery("/v1/apps/"+url.PathEscape(slug)+"/config/guard", scope), nil, &out)
}

// RollbackConfig restores a scope's variables to a config revision.
func (c *Client) RollbackConfig(ctx context.Context, slug, scope string, revision int64) (ConfigRollbackResponse, error) {
	return c.RollbackConfigReviewed(ctx, slug, scope, ConfigRollbackRequest{Revision: revision})
}

// RollbackConfigReviewed submits the original revision and optional native guards.
func (c *Client) RollbackConfigReviewed(ctx context.Context, slug, scope string, request ConfigRollbackRequest) (ConfigRollbackResponse, error) {
	var out ConfigRollbackResponse
	return out, c.do(ctx, "POST", c.configWriteQuery("/v1/apps/"+url.PathEscape(slug)+"/config/rollback", scope),
		request, &out)
}

// GetConfigRollbackReceipt reads an original reviewed rollback without replaying it.
func (c *Client) GetConfigRollbackReceipt(ctx context.Context, slug, scope, requestID, proof string) (ConfigRollbackReceipt, error) {
	var out ConfigRollbackReceipt
	path := "/v1/apps/" + url.PathEscape(slug) + "/config/rollback/requests/" + url.PathEscape(requestID)
	headers := http.Header{}
	if proof != "" {
		headers.Set(EnvBatchReceiptProofHeader, proof)
	}
	err := c.doWithHeaders(ctx, http.MethodGet, c.scopeQuery(path, scope), nil, &out, headers)
	return out, err
}

// scopeQuery appends "?scope=<name>" to path when scope is
// non-empty. Empty scope returns the path unchanged (pre-PR-B
// callers see no behaviour change). url.Values.Encode handles
// percent-encoding of edge cases (e.g. a future scope name with a
// reserved char — not currently possible given the
// api.EnvScopePattern regex, but defensive).
func (c *Client) scopeQuery(path, scope string) string {
	if scope == "" {
		return path
	}
	v := url.Values{}
	v.Set("scope", scope)
	return path + "?" + v.Encode()
}

// Per-app private-registry Basic Auth (issue #461 / ADR-062). Password
// is sealed at rest server-side; the SDK only carries plaintext in the
// PUT body and never sees the ciphertext. Hosts MUST be supplied with
// an explicit "https://" prefix; apid rejects schemeless / http://
// inputs with 400 invalid_registry_host at normalizeRegistryHost.
//
// Method names follow the MethodResource convention the sdk-coverage
// gate expects (ListAppRegistryCredentials / SetAppRegistryCredential /
// DeleteAppRegistryCredential). See cmd/sdk-coverage/main.go::methodRouteMap
// for the pin table.
func (c *Client) ListAppRegistryCredentials(ctx context.Context, slug string) (AppRegistryCredentialListResponse, error) {
	var out AppRegistryCredentialListResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"/registry-credentials", nil, &out)
}
func (c *Client) SetAppRegistryCredential(ctx context.Context, slug, registry, username, password string) (AppRegistryCredentialResponse, error) {
	var out AppRegistryCredentialResponse
	return out, c.do(ctx, "PUT", "/v1/apps/"+slug+"/registry-credentials",
		PutAppRegistryCredentialRequest{Registry: registry, Username: username, Password: password}, &out)
}
func (c *Client) DeleteAppRegistryCredential(ctx context.Context, slug, registry string) error {
	return c.do(ctx, "DELETE", "/v1/apps/"+slug+"/registry-credentials?registry="+url.QueryEscape(registry), nil, nil)
}

// Project registry credentials (ADR-20261205140000): the same surface on a
// project, whose apps use them for the hosts they hold none for.
func (c *Client) ListProjectRegistryCredentials(ctx context.Context, slug string) (AppRegistryCredentialListResponse, error) {
	var out AppRegistryCredentialListResponse
	return out, c.do(ctx, "GET", "/v1/projects/"+url.PathEscape(slug)+"/registry-credentials", nil, &out)
}
func (c *Client) SetProjectRegistryCredential(ctx context.Context, slug, registry, username, password string) (AppRegistryCredentialResponse, error) {
	var out AppRegistryCredentialResponse
	return out, c.do(ctx, "PUT", "/v1/projects/"+url.PathEscape(slug)+"/registry-credentials",
		PutAppRegistryCredentialRequest{Registry: registry, Username: username, Password: password}, &out)
}
func (c *Client) DeleteProjectRegistryCredential(ctx context.Context, slug, registry string) error {
	return c.do(ctx, "DELETE", "/v1/projects/"+url.PathEscape(slug)+"/registry-credentials?registry="+url.QueryEscape(registry), nil, nil)
}

// Env vars (issue #395 / ADR-045). Plaintext by contract — values are
// non-sensitive runtime config. Value never appears in the GET
// response; only the key set + timestamps do (AppEnvResponse shape).
// PutAppsSlugEnvKey's body is the value path; DeleteAppsSlugEnvKey is
// identity-only. Method names match the sdk-coverage gate's
// MethodResource convention so every spec route ships with a Go SDK
// method (the older secrets surface used helper-style names like
// ListSecrets/SetSecret/UnsetSecret which the gate tolerates as
// pre-existing helpers — new surfaces follow MethodResource).
func (c *Client) GetAppsSlugEnv(ctx context.Context, slug string) (AppEnvListResponse, error) {
	return c.GetAppsSlugEnvWithScope(ctx, slug, "")
}

// GetAppsSlugEnvWithScope lists runtime variable names in one scope. Empty
// scope preserves the default endpoint; values are never returned.
func (c *Client) GetAppsSlugEnvWithScope(ctx context.Context, slug, scope string) (AppEnvListResponse, error) {
	var out AppEnvListResponse
	return out, c.do(ctx, "GET", c.scopeQuery("/v1/apps/"+slug+"/env", scope), nil, &out)
}

// GetAppsSlugEnvValues lists runtime variables in one scope with their
// plaintext values (?values=true). Variables are non-sensitive by contract;
// sealed secrets are listed separately and never carry a value.
func (c *Client) GetAppsSlugEnvValues(ctx context.Context, slug, scope string) (AppEnvListResponse, error) {
	var out AppEnvListResponse
	path := c.scopeQuery("/v1/apps/"+slug+"/env", scope)
	if strings.Contains(path, "?") {
		path += "&" + EnvValuesQuery + "=true"
	} else {
		path += "?" + EnvValuesQuery + "=true"
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

func (c *Client) PutAppsSlugEnvKey(ctx context.Context, slug, key, value string) error {
	return c.do(ctx, "PUT", c.configWriteQuery("/v1/apps/"+slug+"/env/"+key, ""),
		PutAppEnvRequest{Value: value}, nil)
}
func (c *Client) DeleteAppsSlugEnvKey(ctx context.Context, slug, key string) error {
	return c.do(ctx, "DELETE", c.configWriteQuery("/v1/apps/"+slug+"/env/"+key, ""), nil, nil)
}

// Usage.
//
// GetUsage returns per-app usage rows for the given month — the wire
// shape is an ARRAY of UsageResponse objects, not a single struct.
// The OpenAPI spec (api/openapi.yaml GET /v1/usage), the server handler
// (cmd/apid/handlers_ext.go getUsage), the cross-language fixture
// (sdk/fakeapid/main.go), and the Node/Python SDKs all agree. This
// Go SDK is the sole outlier — see memory: getusage-wire-shape-mismatch.
// Empty month falls back to the server's default (current month).
func (c *Client) GetUsage(ctx context.Context, month string) ([]UsageResponse, error) {
	var out []UsageResponse
	path := "/v1/usage"
	if month != "" {
		q := url.Values{}
		q.Set("month", month)
		path += "?" + q.Encode()
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// GetAppMetrics returns the per-app metrics snapshot for slug over
// the named range window. rng is one of "5m", "15m", "1h", "6h",
// "24h", "7d", "15d" — empty falls back to the server's default
// (5m). Issue #273 / ADR-042.
func (c *Client) GetAppMetrics(ctx context.Context, slug, rng string) (AppMetricsResponse, error) {
	var out AppMetricsResponse
	path := "/v1/apps/" + slug + "/metrics"
	if rng != "" {
		q := url.Values{}
		q.Set("range", rng)
		path += "?" + q.Encode()
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// GetAppPreAuthObservations returns observe-mode decisions for each configured
// pre-auth policy. An empty range uses the server's five-minute default.
func (c *Client) GetAppPreAuthObservations(ctx context.Context, slug, rng string) (PreAuthObservationsResponse, error) {
	var out PreAuthObservationsResponse
	path := "/v1/apps/" + slug + "/pre-auth-observations"
	if rng != "" {
		q := url.Values{}
		q.Set("range", rng)
		path += "?" + q.Encode()
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// GetAppEdgeProtection summarizes edge rejections for slug over rng. An empty
// range uses the server's one-hour default.
func (c *Client) GetAppEdgeProtection(ctx context.Context, slug, rng string) (EdgeProtectionResponse, error) {
	var out EdgeProtectionResponse
	path := "/v1/apps/" + slug + "/edge-protection"
	if rng != "" {
		q := url.Values{}
		q.Set("range", rng)
		path += "?" + q.Encode()
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// GetAppEdgeAttackMode reads slug's attack mode (ADR-20261021220456).
func (c *Client) GetAppEdgeAttackMode(ctx context.Context, slug string) (EdgeAttackModeStatus, error) {
	var out EdgeAttackModeStatus
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"/edge-protection/attack-mode", nil, &out)
}

// EnableAppEdgeAttackMode switches slug's attack mode on for
// durationSeconds from now, or moves the end of an active one. Zero applies
// the server's default.
func (c *Client) EnableAppEdgeAttackMode(ctx context.Context, slug string, durationSeconds int) (EdgeAttackModeStatus, error) {
	var out EdgeAttackModeStatus
	return out, c.do(ctx, "PUT", "/v1/apps/"+slug+"/edge-protection/attack-mode",
		EnableEdgeAttackModeRequest{DurationSeconds: durationSeconds}, &out)
}

// DisableAppEdgeAttackMode switches slug's attack mode off.
func (c *Client) DisableAppEdgeAttackMode(ctx context.Context, slug string) (EdgeAttackModeStatus, error) {
	var out EdgeAttackModeStatus
	return out, c.do(ctx, "DELETE", "/v1/apps/"+slug+"/edge-protection/attack-mode", nil, &out)
}

// AppWakeTimelineOptions controls the optional query params for
// GetAppWakeTimeline. Since and Until are RFC3339Nano strings (NOT
// time.Time — the wire form is the canonical string so caller-side
// parse failures surface at the SDK boundary, not inside the
// transport). Empty values fall through to the server's defaults
// (24h trailing window). Per-app observability backend PR series.
type AppWakeTimelineOptions struct {
	Since string
	Until string
}

// GetAppWakeTimeline returns the wire-friendly mirror of the
// per-app dashboard wake-timeline HTML page
// (cmd/apid/handlers_dashboard.go renderAppWakeTimeline). The
// aggregation math (descending-cutoff break, two-denominator rule,
// em-dash policy) is shared with the HTML page via the cmd/apid
// helper; this method is the SDK entry point.
//
// opts.Since / opts.Until default to the server's trailing-24h
// window when empty. Plan-gated Hobby+ — Free gets 402
// plan_per_app_metrics_not_allowed (same code as GetAppMetrics so a
// plan downgrade flips both endpoints at once).
func (c *Client) GetAppWakeTimeline(ctx context.Context, slug string, opts AppWakeTimelineOptions) (AppWakeTimelineResponse, error) {
	var out AppWakeTimelineResponse
	path := "/v1/apps/" + slug + "/wake-timeline"
	q := url.Values{}
	if opts.Since != "" {
		q.Set("since", opts.Since)
	}
	if opts.Until != "" {
		q.Set("until", opts.Until)
	}
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// AppUsageSummaryOptions controls the optional query params for
// GetAppUsageSummary. Since and Until are RFC3339Nano strings; empty
// values fall through to the server's defaults (trailing-30d window
// ending at UTC midnight). Caller-side parse failures surface at the
// SDK boundary so the wire form stays canonical. Per-app
// observability backend PR series.
type AppUsageSummaryOptions struct {
	Since string
	Until string
}

// GetAppUsageSummary returns the per-app billing usage rollup for
// slug over the [since, until] window (default: trailing 30d,
// clamped at 90d upper bound). Plan-gated Hobby+ — Free gets 402
// plan_app_usage_summary_not_allowed. The handler computes
// overage_gb_hours as max(0, total_gb_hours - plan_included) so the
// dashboard's red overage chip has no second-roundtrip cost.
func (c *Client) GetAppUsageSummary(ctx context.Context, slug string, opts AppUsageSummaryOptions) (AppUsageSummaryResponse, error) {
	var out AppUsageSummaryResponse
	path := "/v1/apps/" + slug + "/usage"
	q := url.Values{}
	if opts.Since != "" {
		q.Set("since", opts.Since)
	}
	if opts.Until != "" {
		q.Set("until", opts.Until)
	}
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// GetAppRequestAnalytics returns the bounded historical request analytics
// overview for slug. Since is a duration such as "24h" or "7d"; the server
// clamps it to the plan's request-telemetry retention and reports that fact
// in WindowClamped. Free accounts receive the normal plan-gated response.
func (c *Client) GetAppRequestAnalytics(ctx context.Context, slug, since string) (RequestAnalyticsResponse, error) {
	return c.GetAppRequestAnalyticsOpts(ctx, slug, AppRequestAnalyticsOptions{Since: since})
}

// AppRequestAnalyticsOptions carries the optional historical analytics
// window. Since accepts a duration (24h, 7d) or an RFC3339 start timestamp;
// Until is an optional RFC3339 exclusive upper bound. Status keeps only the
// requests answered with one HTTP status code (404) or class (4xx, 5xx);
// it goes with GroupBy route or status. Compare "previous" adds the window
// of the same length just before (RequestAnalyticsResponse.Previous).
type AppRequestAnalyticsOptions struct {
	Since   string
	Until   string
	GroupBy string
	Status  string
	Compare string
	// Country (US) or ConsumerID (an API consumer's UUID) keeps only that
	// country's or consumer's requests; neither goes with the other, with
	// GroupBy or with the route, method and status filters.
	Country    string
	ConsumerID string
}

// GetAppRequestAnalyticsOpts returns the bounded historical request analytics
// overview for slug. The server clamps the effective window to plan retention.
func (c *Client) GetAppRequestAnalyticsOpts(ctx context.Context, slug string, opts AppRequestAnalyticsOptions) (RequestAnalyticsResponse, error) {
	var out RequestAnalyticsResponse
	path := "/v1/apps/" + slug + "/analytics"
	q := url.Values{}
	if opts.Since != "" {
		q.Set("since", opts.Since)
	}
	if opts.Until != "" {
		q.Set("until", opts.Until)
	}
	if opts.GroupBy != "" {
		q.Set("group_by", opts.GroupBy)
	}
	if opts.Status != "" {
		q.Set("status", opts.Status)
	}
	if opts.Compare != "" {
		q.Set("compare", opts.Compare)
	}
	if opts.Country != "" {
		q.Set("country", opts.Country)
	}
	if opts.ConsumerID != "" {
		q.Set("consumer_id", opts.ConsumerID)
	}
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// AppRequestAnalyticsTimeseriesOptions carries the optional historical
// analytics window and exact route/method drill-down for the zero-filled
// hourly series. Route and Method must be supplied together; empty values
// request the app-wide series. Status is the same filter as
// AppRequestAnalyticsOptions.Status.
type AppRequestAnalyticsTimeseriesOptions struct {
	Since   string
	Until   string
	Route   string
	Method  string
	GroupBy string
	Status  string
	// Bucket is 1h (the default) or 5m; the server answers 5m only for an
	// ungrouped window of at most six recent hours, else 1h.
	Bucket string
	// Country (US) or ConsumerID (an API consumer's UUID) keeps only that
	// country's or consumer's requests; neither goes with the other, with
	// GroupBy or with the route, method and status filters.
	Country    string
	ConsumerID string
}

// GetAppRequestAnalyticsTimeseries returns the zero-filled request
// analytics series for slug. The effective window is bounded by plan
// retention and echoed in the response.
func (c *Client) GetAppRequestAnalyticsTimeseries(ctx context.Context, slug string, opts AppRequestAnalyticsTimeseriesOptions) (RequestAnalyticsTimeseriesResponse, error) {
	var out RequestAnalyticsTimeseriesResponse
	path := "/v1/apps/" + slug + "/analytics/timeseries"
	q := url.Values{}
	if opts.Since != "" {
		q.Set("since", opts.Since)
	}
	if opts.Until != "" {
		q.Set("until", opts.Until)
	}
	if opts.Route != "" {
		q.Set("route", opts.Route)
	}
	if opts.Method != "" {
		q.Set("method", opts.Method)
	}
	if opts.GroupBy != "" {
		q.Set("group_by", opts.GroupBy)
	}
	if opts.Status != "" {
		q.Set("status", opts.Status)
	}
	if opts.Bucket != "" {
		q.Set("bucket", opts.Bucket)
	}
	if opts.Country != "" {
		q.Set("country", opts.Country)
	}
	if opts.ConsumerID != "" {
		q.Set("consumer_id", opts.ConsumerID)
	}
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// AppRequestExecutionPathsOptions selects a retained analytics window and
// optional route/method pair and deployment UUID. The budget defaults to 500 milliseconds.
type AppRequestExecutionPathsOptions struct {
	Since          string
	Until          string
	Route          string
	Method         string
	DeploymentID   string
	BudgetMS       int
	MatchedMinutes []time.Time
}

func (c *Client) GetAppRequestExecutionPaths(ctx context.Context, slug string, opts AppRequestExecutionPathsOptions) (RequestExecutionPathsResponse, error) {
	var out RequestExecutionPathsResponse
	path := "/v1/apps/" + slug + "/analytics/execution-paths"
	q := url.Values{}
	if opts.DeploymentID != "" {
		q.Set("deployment_id", opts.DeploymentID)
	}
	for key, value := range map[string]string{"since": opts.Since, "until": opts.Until, "route": opts.Route, "method": opts.Method} {
		if value != "" {
			q.Set(key, value)
		}
	}
	if opts.BudgetMS != 0 {
		q.Set("budget_ms", strconv.Itoa(opts.BudgetMS))
	}
	for _, minute := range opts.MatchedMinutes {
		q.Add("matched_minute", minute.UTC().Format(time.RFC3339))
	}
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// GetSlowRoutes returns the workspace ranking from retained request telemetry.
func (c *Client) GetSlowRoutes(ctx context.Context, opts SlowRoutesOptions) (SlowRoutesResponse, error) {
	var out SlowRoutesResponse
	path := "/v1/analytics/slow-routes"
	q := url.Values{}
	for key, value := range map[string]string{"view": opts.View, "since": opts.Since, "until": opts.Until, "project": opts.Project, "org": opts.Org} {
		if value != "" {
			q.Set(key, value)
		}
	}
	if opts.BudgetMS != 0 {
		q.Set("budget_ms", strconv.Itoa(opts.BudgetMS))
	}
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// GetAppThrottleSuggestions returns the per-route throttle
// recommendation payload for slug over the named range window
// (ADR-091 D20.5 amendment, issue #881). The recommender is
// read-only — it never auto-applies — and the suggestion is
// always ≤ the customer's plan ceiling so the customer can act
// on it without a 422 from apid's sub-plan validator.
//
// rng is the same closed vocabulary as GetAppMetrics; empty
// falls back to the server's default (5m). The response is
// HTTP 200 with empty Suggestions on Prometheus failure (the
// dashboard's empty-state branch handles it). RouteMetricsDisabled
// is true when apps.route_metrics_enabled=false (Free plan).
//
// Back-compat shim for callers that don't supply dry-run opts.
func (c *Client) GetAppThrottleSuggestions(ctx context.Context, slug, rng string) (ThrottleSuggestionsResponse, error) {
	return c.GetAppThrottleSuggestionsOpts(ctx, slug, rng, ThrottleSuggestionsOpts{})
}

// ThrottleSuggestionsOpts carries the dry-run preview knobs
// (ADR-104 amendment 5, issue #881 Phase 4 D2). Zero-value (the
// default) reproduces the Phase 1+2+3 wire shape — the server
// treats DryRun=false identically whether CandidateRPS/CandidateBurst
// are set or not.
type ThrottleSuggestionsOpts struct {
	DryRun         bool
	CandidateRPS   float64
	CandidateBurst int
}

// GetAppThrottleSuggestionsOpts returns the per-route throttle
// recommendation payload for slug over the named range window
// with dry-run preview support. When opts.DryRun is true and
// opts.CandidateRPS > 0 the server runs the per-route
// would-have-rejected pass and returns WouldHaveRejected +
// PerConsumerLimitNote on the response (per-Phase 4 D1 wire
// shape). When opts.DryRun is false the function is byte-identical
// to GetAppThrottleSuggestions (no extra query params emitted).
func (c *Client) GetAppThrottleSuggestionsOpts(ctx context.Context, slug, rng string, opts ThrottleSuggestionsOpts) (ThrottleSuggestionsResponse, error) {
	var out ThrottleSuggestionsResponse
	path := "/v1/apps/" + slug + "/throttle-suggestions"
	q := url.Values{}
	if rng != "" {
		q.Set("range", rng)
	}
	if opts.DryRun {
		q.Set("dry_run", "true")
		if opts.CandidateRPS > 0 {
			q.Set("candidate_rps", strconv.FormatFloat(opts.CandidateRPS, 'f', -1, 64))
		}
		if opts.CandidateBurst > 0 {
			q.Set("candidate_burst", strconv.Itoa(opts.CandidateBurst))
		}
	}
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// GetAppRoutes returns the per-route label snapshot for the named
// app (ADR-093). Production returns the bounded union from every active
// compute collector through the control-plane Prometheus aggregate;
// each entry is "METHOD /raw/path" with overflow collapsed to
// "__route_other__" when the per-app cap (50) is exceeded. Source
// is "live" for complete collection, "partial" when some collectors are
// unavailable, and "unavailable" when the fleet bridge failed. Collector
// counts distinguish those states from healthy no traffic.
//
// CapHit (ADR-093 Tier B item #1) is true iff the fleet route union
// reached RouteMetricsPerAppCap (50) or a collector emitted the
// reserved __route_other__ bucket. CapHit is the zero value
// (false) on the source: unavailable path — the cap state is
// unknown when collection fails.
func (c *Client) GetAppRoutes(ctx context.Context, slug string) (AppRoutesResponse, error) {
	var out AppRoutesResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"/routes", nil, &out)
}

// GetAppsSlugAuditRequests reads a bounded exact-request window. Zero times
// use the server defaults; limit 0 uses the server default of 100.
func (c *Client) GetAppsSlugAuditRequests(ctx context.Context, slug string, since, until time.Time, limit int) (RequestAuditListResponse, error) {
	var out RequestAuditListResponse
	q := url.Values{}
	if !since.IsZero() {
		q.Set("since", since.UTC().Format(time.RFC3339Nano))
	}
	if !until.IsZero() {
		q.Set("until", until.UTC().Format(time.RFC3339Nano))
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	path := "/v1/apps/" + slug + "/audit/requests"
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// GetAppsSlugDiscoveredRoutes returns the durable, bounded route inventory
// independently of exact request-audit retention.
func (c *Client) GetAppsSlugDiscoveredRoutes(ctx context.Context, slug string) (DiscoveredRoutesResponse, error) {
	var out DiscoveredRoutesResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"/discovered-routes", nil, &out)
}

// StreamingCapRequest identifies the request shape used to resolve a
// per-edge-rule streaming response cap. A zero value preserves the
// plan-level probe and avoids the gatewayd control-listener hop.
type StreamingCapRequest struct {
	Host   string
	Path   string
	Method string
}

// GetAppStreamingStatus returns the per-request streaming classification for
// the named app (ADR-102 D6). With no request shape it reports the plan cap;
// use GetAppStreamingStatusForRequest to resolve a matching kind=limit
// endpoint override using gatewayd's compiled rule cache.
func (c *Client) GetAppStreamingStatus(ctx context.Context, slug string) (AppStreamingStatus, error) {
	return c.GetAppStreamingStatusForRequest(ctx, slug, StreamingCapRequest{})
}

// GetAppStreamingStatusForRequest is the route-aware streaming probe. Host,
// Path, and Method must be supplied together; when present the server asks
// gatewayd to apply the same host/path/method matcher used by live requests.
// A gatewayd miss or unavailable control listener falls back to the plan cap
// and still returns a successful probe response.
func (c *Client) GetAppStreamingStatusForRequest(ctx context.Context, slug string, shape StreamingCapRequest) (AppStreamingStatus, error) {
	var out AppStreamingStatus
	path := "/v1/apps/" + slug + "/streaming-cap"
	if shape.Host != "" || shape.Path != "" || shape.Method != "" {
		q := url.Values{}
		q.Set("host", shape.Host)
		q.Set("path", shape.Path)
		q.Set("method", shape.Method)
		path += "?" + q.Encode()
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// GetAppsMetrics returns the account-wide per-app metrics rollup
// (issue #393). One call replaces N per-app GetAppMetrics calls;
// the response is keyed by app_slug so the dashboard renders rows
// without a parallel /v1/apps lookup. rng follows the same closed
// vocabulary as the per-app endpoint. First Prometheus failure
// short-circuits the entire response with source="degraded: …"
// and zeroed apps — see ADR-045.
func (c *Client) GetAppsMetrics(ctx context.Context, rng string) (AppsMetricsResponse, error) {
	var out AppsMetricsResponse
	path := "/v1/apps/metrics"
	if rng != "" {
		q := url.Values{}
		q.Set("range", rng)
		path += "?" + q.Encode()
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// GetAppSLO returns the per-app SLO panel for slug over the
// named SLO window. window is one of "1h", "24h", "7d"
// (strict subset of the /metrics vocabulary) — empty
// falls back to the server's default (24h). Issue #696 /
// ADR-082. Distinct from GetAppMetrics (issue #273 /
// ADR-042) which is the 5m-window dashboard panel.
func (c *Client) GetAppSLO(ctx context.Context, slug, window string) (AppSLOResponse, error) {
	var out AppSLOResponse
	path := "/v1/apps/" + slug + "/slo"
	if window != "" {
		q := url.Values{}
		q.Set("window", window)
		path += "?" + q.Encode()
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// GetAccountSLO returns the account-wide SLO rollup over
// the named SLO window. Flat scalar response (no per-app
// map). window follows the same closed vocabulary as the
// per-app endpoint. Issue #696 / ADR-082.
func (c *Client) GetAccountSLO(ctx context.Context, window string) (AccountSLOResponse, error) {
	var out AccountSLOResponse
	path := "/v1/account/slo"
	if window != "" {
		q := url.Values{}
		q.Set("window", window)
		path += "?" + q.Encode()
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// AppErrorsSummaryOptions controls the query for GetAppErrorsSummary.
// Both Since and Until are RFC3339Nano strings (NOT time.Time — the
// wire form is the canonical string so caller-side parse failures
// surface at the SDK boundary, not inside the transport). When Since
// or Until is empty, the server applies its own defaults
// (until=now(), since=until-24h) and may clamp the span to
// AppErrorsWindowMaxHours (168h). Cursor is an opaque base64 token
// from a previous response's NextCursor; empty starts a fresh scan.
// Limit defaults to AppErrorsSummaryDefaultLimit (20) and is capped
// at AppErrorsSummaryMaxLimit (100) by the server. ADR-096 / PR-B.
type AppErrorsSummaryOptions struct {
	Since  string
	Until  string
	Cursor string
	Limit  int
}

// appendAppErrorsSummaryQuery joins since/until/cursor/limit onto a
// path with the right separator. Shared by GetAppErrorsSummary so
// the query-string shape stays consistent regardless of which subset
// of fields the caller populates.
func appendAppErrorsSummaryQuery(path string, opts AppErrorsSummaryOptions) string {
	q := url.Values{}
	if opts.Since != "" {
		q.Set("since", opts.Since)
	}
	if opts.Until != "" {
		q.Set("until", opts.Until)
	}
	if opts.Cursor != "" {
		q.Set("cursor", opts.Cursor)
	}
	if opts.Limit > 0 {
		q.Set("limit", fmt.Sprintf("%d", opts.Limit))
	}
	if len(q) == 0 {
		return path
	}
	return path + "?" + q.Encode()
}

// GetAppErrorsSummary returns the per-app top-N grouped error
// fingerprints for slug over the [since, until] window (Sentry-style
// continuous window, NOT the SLO closed-set ?window= vocabulary). One
// row per (account_id, app_id, fingerprint), sorted by count DESC,
// then last_seen_at DESC, then fingerprint ASC. The server clamps the
// span to AppErrorsWindowMaxHours (168h) and reports
// WindowClamped=true on the response when it does so. ADR-096 /
// PR-B. Sibling surface: GetAppSLO is the latency/error-rate panel
// (ADR-082); GetAppRoutes is the per-route panel (ADR-093).
func (c *Client) GetAppErrorsSummary(ctx context.Context, slug string, opts AppErrorsSummaryOptions) (AppErrorsSummaryResponse, error) {
	var out AppErrorsSummaryResponse
	path := appendAppErrorsSummaryQuery("/v1/apps/"+slug+"/errors/summary", opts)
	return out, c.do(ctx, "GET", path, nil, &out)
}

// ListAppErrorRequests paginates the drill-down rows for one
// fingerprint under GET /v1/apps/{slug}/errors/{fingerprint}. The
// response's NextCursor (when non-empty) feeds the next call's
// cursor arg. limit defaults to AppErrorsSummaryDefaultLimit on the
// server when zero; passing 0 from the SDK hits the same default.
// Returns 404 when the fingerprint has been purged by the retention
// cron or never existed (cross-account slug returns 404 too — the
// IDOR posture is byte-identical). ADR-096 / PR-B.
func (c *Client) ListAppErrorRequests(ctx context.Context, slug, fingerprint, cursor string, limit int) (AppErrorRequestsResponse, error) {
	var out AppErrorRequestsResponse
	path := "/v1/apps/" + slug + "/errors/" + fingerprint
	q := url.Values{}
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	if limit > 0 {
		q.Set("limit", fmt.Sprintf("%d", limit))
	}
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// ListAppErrorRequestsAll is the cursor walker; NOT a route — the
// route returns a single page, this method pages through to the
// end. Mirrors the ListOrgInvitationsAll / ListAuditLogAll walker
// shape. Returns the accumulated []AppErrorRequestItem slice;
// terminates cleanly when NextCursor is empty. ADR-096 / PR-B.
func (c *Client) ListAppErrorRequestsAll(ctx context.Context, slug, fingerprint string) ([]AppErrorRequestItem, error) {
	var out []AppErrorRequestItem
	cursor := ""
	for {
		page, err := c.ListAppErrorRequests(ctx, slug, fingerprint, cursor, 100)
		if err != nil {
			return out, err
		}
		out = append(out, page.Requests...)
		if page.NextCursor == "" {
			return out, nil
		}
		cursor = page.NextCursor
		if err := ctx.Err(); err != nil {
			return out, err
		}
	}
}

// GetAppErrorSample returns the single sample row for fingerprint
// under GET /v1/apps/{slug}/errors/{fingerprint}/first — the row that
// surfaces the redacted headers_sample + the list of redaction
// pattern names applied (so the dashboard can render "we redacted X
// / Y / Z"). When the fingerprint has been purged the server returns
// 404 (same posture as ListAppErrorRequests). ADR-096 / PR-B.
func (c *Client) GetAppErrorSample(ctx context.Context, slug, fingerprint string) (AppErrorSampleResponse, error) {
	var out AppErrorSampleResponse
	path := "/v1/apps/" + slug + "/errors/" + fingerprint + "/first"
	return out, c.do(ctx, "GET", path, nil, &out)
}

// UsageSummary returns the account-wide monthly roll-up
// (used_gb_hours, included_gb_hours, overage_gb_hours, overage_cents), plus
// optional disposable-execution usage from the terminal usage ledger.
// Distinct from GetUsage which returns per-app rows; empty month falls
// back to the server's default (current month).
func (c *Client) UsageSummary(ctx context.Context, month string) (UsageSummaryResponse, error) {
	var out UsageSummaryResponse
	path := "/v1/usage/summary"
	if month != "" {
		q := url.Values{}
		q.Set("month", month)
		path += "?" + q.Encode()
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// AccountUsage returns the account-level usage projection. It combines the
// compute summary with optional object-storage and managed-PostgreSQL views;
// an empty month asks the server for the current UTC month.
func (c *Client) AccountUsage(ctx context.Context, month string) (AccountUsageResponse, error) {
	var out AccountUsageResponse
	path := "/v1/account/usage"
	if month != "" {
		q := url.Values{}
		q.Set("month", month)
		path += "?" + q.Encode()
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// UsageDaily returns the per-(app, day) rollup rows the meterd rollup
// loop populated into usage_daily (ADR-048 §5). day is "YYYY-MM-DD"
// and is required; the server 400s on empty so callers don't get
// ambiguous "current day" semantics from the SDK side.
func (c *Client) UsageDaily(ctx context.Context, day string) (DailyUsageListResponse, error) {
	var out DailyUsageListResponse
	q := url.Values{}
	q.Set("day", day)
	return out, c.do(ctx, "GET", "/v1/usage/daily?"+q.Encode(), nil, &out)
}

// StorageUsage returns the per-(app, day) snapshot+layer byte rollup
// (ADR-049 §B.3). day is "YYYY-MM-DD" and is required; the server
// 400s on empty. Informational only — not billed today.
func (c *Client) StorageUsage(ctx context.Context, day string) (StorageUsageListResponse, error) {
	var out StorageUsageListResponse
	q := url.Values{}
	q.Set("day", day)
	return out, c.do(ctx, "GET", "/v1/usage/storage?"+q.Encode(), nil, &out)
}

// ListDeployments returns a single page of account history. Use
// page.Continuation(before) for the next boundary, or ListDeploymentsAll.
func (c *Client) ListDeployments(ctx context.Context, before string, limit int) (DeploymentListResponse, error) {
	return c.listDeploymentPage(ctx, "/v1/deployments", before, "", DeploymentHistoryFilter{}, limit, false)
}

// ListDeploymentHistoryPage requests a consistent walk for one app or, when
// slug is empty, the account. Send "start" on page one, then echo Snapshot
// along with the cursor. Older servers omit Snapshot and serve live history.
func (c *Client) ListDeploymentHistoryPage(ctx context.Context, slug, before, snapshot string, limit int) (DeploymentListResponse, error) {
	path := "/v1/deployments"
	if slug != "" {
		path = "/v1/apps/" + slug + "/deployments"
	}
	return c.listDeploymentPage(ctx, path, before, snapshot, DeploymentHistoryFilter{}, limit, false)
}

// ListAppDeploymentHistoryByCommit asks for an exact match before pagination.
// Legacy servers ignore commit_sha. Callers must verify rows and follow the
// native cursor even on pages with no matching deployments.
func (c *Client) ListAppDeploymentHistoryByCommit(ctx context.Context, slug, commitSHA, before, snapshot string, limit int) (DeploymentListResponse, error) {
	if slug == "" || !ValidSourceConfigurationCommit(commitSHA) {
		return DeploymentListResponse{}, errors.New("expected an app and a full lowercase commit SHA")
	}
	return c.ListFilteredAppDeploymentHistory(ctx, slug, DeploymentHistoryFilter{CommitSHA: commitSHA}, before, snapshot, limit)
}

// ListFilteredAppDeploymentHistory keeps the selection on every native page.
// Require explicit support even on an empty response from a legacy server.
func (c *Client) ListFilteredAppDeploymentHistory(ctx context.Context, slug string, filter DeploymentHistoryFilter, before, snapshot string, limit int) (DeploymentListResponse, error) {
	if slug == "" {
		return DeploymentListResponse{}, errors.New("expected an app")
	}
	if err := filter.Validate(); err != nil {
		return DeploymentListResponse{}, err
	}
	page, err := c.listDeploymentPage(ctx, "/v1/apps/"+slug+"/deployments", before, snapshot, filter, limit, false)
	if err == nil && filter.RequiresConfirmation() && !page.FiltersApplied {
		return DeploymentListResponse{}, ErrDeploymentFiltersUnsupported
	}
	return page, err
}

// ListLatestDeploymentsByApp returns at most one newest deployment for every
// non-deleted app owned by the authenticated account.
func (c *Client) ListLatestDeploymentsByApp(ctx context.Context) (LatestDeploymentsByAppResponse, error) {
	var out LatestDeploymentsByAppResponse
	return out, c.do(ctx, "GET", "/v1/deployments/latest-by-app", nil, &out)
}

// ListAppDeployments returns one page for slug. Pass page.Continuation(before)
// back as before to include older deployments with the same timestamp.
func (c *Client) ListAppDeployments(ctx context.Context, slug, before string, limit int) (DeploymentListResponse, error) {
	return c.listAppDeployments(ctx, slug, before, limit, false)
}

func (c *Client) listAppDeployments(ctx context.Context, slug, before string, limit int, includeProductionGraph bool) (DeploymentListResponse, error) {
	return c.listDeploymentPage(ctx, "/v1/apps/"+slug+"/deployments", before, "", DeploymentHistoryFilter{}, limit, includeProductionGraph)
}

func (c *Client) listDeploymentPage(ctx context.Context, path, before, snapshot string, filter DeploymentHistoryFilter, limit int, includeProductionGraph bool) (DeploymentListResponse, error) {
	var out DeploymentListResponse
	q := filter.query()
	if before != "" {
		q.Set("before", before)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if includeProductionGraph {
		q.Set("include_production_graph", "true")
	}
	if snapshot != "" {
		q.Set("snapshot", snapshot)
	}
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// GetBillingPortal returns the active provider's billing
// portal URL for the authenticated account (issue #253). Empty string
// means the box has FAAS_BILLING_PORTAL_URL unset — the CLI prints a
// friendly hint instead of opening the browser to "". The endpoint
// is authenticated via the standard Bearer / API-key chain (same
// surface as usage reads).
//
// Issue #242: this signature is preserved for callers that only
// care about the URL (cmdBillingPortal). New callers that need
// the payment-method summary should use GetBillingPortalFull.
func (c *Client) GetBillingPortal(ctx context.Context) (string, error) {
	full, err := c.GetBillingPortalFull(ctx)
	if err != nil {
		return "", err
	}
	return full.URL, nil
}

// GetBillingPortalFull returns both the portal URL AND the
// card-on-file summary (issue #242). The CLI's `faas billing
// payment-method` subcommand renders from this method; the
// dashboard's billing page does the same. PaymentMethod is the
// zero value when the account has no card on file — the CLI
// branches on the empty brand to print a "no payment method on
// file" hint.
func (c *Client) GetBillingPortalFull(ctx context.Context) (BillingPortalResponse, error) {
	var out BillingPortalResponse
	if err := c.do(ctx, "GET", "/v1/billing/portal", nil, &out); err != nil {
		return BillingPortalResponse{}, err
	}
	return out, nil
}

// GetBillingStatus returns the authenticated customer's provider-independent
// billing projection. Unlike the operator catalog surface, this endpoint is
// available to ordinary usage:read credentials and works for every provider.
func (c *Client) GetBillingStatus(ctx context.Context) (BillingStatusResponse, error) {
	var out BillingStatusResponse
	if err := c.do(ctx, "GET", "/v1/billing/status", nil, &out); err != nil {
		return BillingStatusResponse{}, err
	}
	return out, nil
}

// PostBillingRetry retries the latest unpaid invoice / transaction
// for the authenticated account (issue #242). Closes the
// customer-trust lie in pkg/mail/account.go:107,150 — the dunning
// email promises `faas billing retry`; this is what it calls.
// Returns the apId-side attempt id + the provider-side reference
// id + a status string ("pending_provider_confirmation" today).
func (c *Client) PostBillingRetry(ctx context.Context) (BillingRetryResponse, error) {
	var out BillingRetryResponse
	if err := c.do(ctx, "POST", "/v1/billing/retry", nil, &out); err != nil {
		return BillingRetryResponse{}, err
	}
	return out, nil
}

// PostBillingCancel sets cancel_at_period_end on the authenticated
// account's subscription (issue #242). Account keeps running
// until period end then downgrades to Free (spec §4.7). The
// destructive nature is gated on the CLI side (typed-confirm from
// PR #782: "cancel subscription"); apid itself does not gate.
// Returns the effective-at timestamp so the CLI can print
// "your apps will stop on <date>".
func (c *Client) PostBillingCancel(ctx context.Context) (BillingCancelResponse, error) {
	var out BillingCancelResponse
	if err := c.do(ctx, "POST", "/v1/billing/cancel", nil, &out); err != nil {
		return BillingCancelResponse{}, err
	}
	return out, nil
}

// ListInvoices returns a single page of the authenticated account's
// invoices (issue #259). month is "YYYY-MM" or "" for all months;
// before is the RFC3339Nano cursor for the next page ("" for first
// page). limit is clamped server-side at 100. Empty history returns
// a response with Items=nil (or empty) and no error.
func (c *Client) ListInvoices(ctx context.Context, month, before string, limit int) (InvoiceListResponse, error) {
	var out InvoiceListResponse
	v := url.Values{}
	if month != "" {
		v.Set("month", month)
	}
	if before != "" {
		v.Set("before", before)
	}
	if limit > 0 {
		v.Set("limit", fmt.Sprintf("%d", limit))
	}
	path := "/v1/invoices"
	if encoded := v.Encode(); encoded != "" {
		path += "?" + encoded
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// EgressFlowQuery filters ListEgressFlows. Zero values use the server
// defaults (last 24 hours, 200 rows).
type EgressFlowQuery struct {
	Remote    string // IP address or CIDR
	AccountID string
	Verdict   string // "allowed", "blocked" or "" for both
	From, To  time.Time
	Limit     int
}

// ListEgressFlows searches the ADR-371 egress flow log via
// GET /v1/admin/egress-flows. Operator-only.
func (c *Client) ListEgressFlows(ctx context.Context, q EgressFlowQuery) (EgressFlowLogResponse, error) {
	v := url.Values{}
	if q.Remote != "" {
		v.Set("remote", q.Remote)
	}
	if q.AccountID != "" {
		v.Set("account_id", q.AccountID)
	}
	if q.Verdict != "" {
		v.Set("verdict", q.Verdict)
	}
	if !q.From.IsZero() {
		v.Set("from", q.From.UTC().Format(time.RFC3339))
	}
	if !q.To.IsZero() {
		v.Set("to", q.To.UTC().Format(time.RFC3339))
	}
	if q.Limit > 0 {
		v.Set("limit", strconv.Itoa(q.Limit))
	}
	path := "/v1/admin/egress-flows"
	if encoded := v.Encode(); encoded != "" {
		path += "?" + encoded
	}
	var out EgressFlowLogResponse
	return out, c.do(ctx, "GET", path, nil, &out)
}

// GetAccountRisk reads an account's abuse risk via
// GET /v1/admin/accounts/{id}/risk (ADR-20261115090000). includePII adds
// email, sign-up address and user agent and is audited. Operator-only.
func (c *Client) GetAccountRisk(ctx context.Context, accountID string, includePII bool) (AccountRiskResponse, error) {
	path := "/v1/admin/accounts/" + url.PathEscape(accountID) + "/risk"
	if includePII {
		path += "?include_pii=1"
	}
	var out AccountRiskResponse
	return out, c.do(ctx, "GET", path, nil, &out)
}

// ListHeldLinks lists links to abuse-held accounts detected in the last
// since via GET /v1/admin/held-links (ADR-20261114174600). since and limit
// default to 24h and 200 when zero. Operator-only.
func (c *Client) ListHeldLinks(ctx context.Context, since time.Duration, limit int) (HeldLinksResponse, error) {
	v := url.Values{}
	if since > 0 {
		v.Set("since", since.String())
	}
	if limit > 0 {
		v.Set("limit", strconv.Itoa(limit))
	}
	path := "/v1/admin/held-links"
	if encoded := v.Encode(); encoded != "" {
		path += "?" + encoded
	}
	var out HeldLinksResponse
	return out, c.do(ctx, "GET", path, nil, &out)
}

// PlaceAccountAbuseHold places an ADR-361 account abuse hold via
// POST /v1/admin/accounts/{id}/abuse-hold. note is the operator's audit note
// (3..500 chars). Operator-only, like credits.
func (c *Client) PlaceAccountAbuseHold(ctx context.Context, accountID, note string) (AccountAbuseHoldActionResponse, error) {
	return c.changeAccountAbuseHold(ctx, http.MethodPost, accountID, note)
}

// ReleaseAccountAbuseHold releases an ADR-361 account abuse hold via
// DELETE /v1/admin/accounts/{id}/abuse-hold. note is the operator's audit
// note (3..500 chars).
func (c *Client) ReleaseAccountAbuseHold(ctx context.Context, accountID, note string) (AccountAbuseHoldActionResponse, error) {
	return c.changeAccountAbuseHold(ctx, http.MethodDelete, accountID, note)
}

func (c *Client) changeAccountAbuseHold(ctx context.Context, method, accountID, note string) (AccountAbuseHoldActionResponse, error) {
	body, err := json.Marshal(AccountAbuseHoldAction{Note: note})
	if err != nil {
		return AccountAbuseHoldActionResponse{}, err
	}
	req, err := http.NewRequestWithContext(ctx, method,
		c.baseURL+"/v1/admin/accounts/"+accountID+"/abuse-hold", bytes.NewReader(body))
	if err != nil {
		return AccountAbuseHoldActionResponse{}, err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	req.Header.Set("Idempotency-Key", newUUIDv4())
	req.Header.Set("Content-Type", "application/json")
	var out AccountAbuseHoldActionResponse
	return out, c.doReq(c.http, req, &out)
}

// CloseAccountSandboxSessions closes every sandbox session of an account,
// paused ones included, via POST
// /v1/admin/accounts/{id}/sandbox-sessions/close (operator-only). note is the
// operator's audit note (3..500 chars).
func (c *Client) CloseAccountSandboxSessions(ctx context.Context, accountID, note string) (AccountSandboxCloseResponse, error) {
	body, err := json.Marshal(AccountSandboxCloseAction{Note: note})
	if err != nil {
		return AccountSandboxCloseResponse{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		c.baseURL+"/v1/admin/accounts/"+url.PathEscape(accountID)+"/sandbox-sessions/close", bytes.NewReader(body))
	if err != nil {
		return AccountSandboxCloseResponse{}, err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	req.Header.Set("Idempotency-Key", newUUIDv4())
	req.Header.Set("Content-Type", "application/json")
	var out AccountSandboxCloseResponse
	return out, c.doReq(c.http, req, &out)
}

// IssueAccountCredit issues a positive-cents credit to the named
// account via POST /v1/admin/accounts/{id}/credits (issue #279).
// accountID is the target account's UUID. idemKey is the
// Idempotency-Key header value; pass an empty string to let the SDK
// auto-UUIDv4 (the typical path for the dashboard) or a stable
// string (the CLI's `cli-admin-credit-…` path) so a flaky-network
// retry returns the same credit_id. reason is operator-supplied
// (3..500 chars; the handler validates client-side).
//
// Auth: requires an admin-scoped API key in c.Token (admin-only
// endpoint, two-layer auth: requireScope(ScopesAdminOnly) +
// adminAllows email allowlist).
func (c *Client) IssueAccountCredit(ctx context.Context, accountID, idemKey string, cents int64, reason string) (AccountCreditResponse, error) {
	if idemKey == "" {
		idemKey = newUUIDv4()
	}
	body, err := json.Marshal(map[string]any{"cents": cents, "reason": reason})
	if err != nil {
		return AccountCreditResponse{}, err
	}
	req, err := http.NewRequestWithContext(ctx, "POST",
		c.baseURL+"/v1/admin/accounts/"+accountID+"/credits", bytes.NewReader(body))
	if err != nil {
		return AccountCreditResponse{}, err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	req.Header.Set("Idempotency-Key", idemKey)
	req.Header.Set("Content-Type", "application/json")
	var out AccountCreditResponse
	return out, c.doReq(c.http, req, &out)
}

// RefundAccount issues an operator-initiated refund for a local invoice via
// POST /v1/admin/accounts/{id}/refunds. The server resolves the provider order
// from invoiceID and verifies that it belongs to accountID before moving money.
//
// idemKey is forwarded to the provider's native idempotency mechanism. Pass a
// stable key when retrying an ambiguous request; an empty key is auto-generated
// for one-shot SDK calls.
func (c *Client) RefundAccount(ctx context.Context, accountID, invoiceID, idemKey string, amountCents int64, reason string) (AdminRefundResponse, error) {
	if idemKey == "" {
		idemKey = newUUIDv4()
	}
	body, err := json.Marshal(map[string]any{
		"invoice_id":   invoiceID,
		"amount_cents": amountCents,
		"reason":       reason,
	})
	if err != nil {
		return AdminRefundResponse{}, err
	}
	req, err := http.NewRequestWithContext(ctx, "POST",
		c.baseURL+"/v1/admin/accounts/"+accountID+"/refunds", bytes.NewReader(body))
	if err != nil {
		return AdminRefundResponse{}, err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	req.Header.Set("Idempotency-Key", idemKey)
	req.Header.Set("Content-Type", "application/json")
	var out AdminRefundResponse
	return out, c.doReq(c.http, req, &out)
}

// ConsumeInvoiceCredits drains the account's active credits FIFO
// against an invoice's overage (issue #279 PR-C). Triggered by the
// operator at month-rollover today; the same reducer will be called
// from the PR-B UpsertInvoice webhook Tx and a future meterd cron —
// the HTTP endpoint is the contract the SDK exposes.
//
// invoiceID is the row ID (UUID) from GET /v1/invoices; the reducer
// re-resolves account + period + provider_invoice_id internally.
// idemKey is the Idempotency-Key header value — auto-UUIDv4 by
// default; pass a stable string for retryable ops.
//
// Auth: admin-scoped API key (admin-only endpoint, two-layer auth:
// requireScope(ScopesAdminOnly) + adminAllows email allowlist +
// requireMFA).
func (c *Client) ConsumeInvoiceCredits(ctx context.Context, invoiceID, idemKey string) (ConsumeInvoiceResponse, error) {
	if idemKey == "" {
		idemKey = newUUIDv4()
	}
	body, err := json.Marshal(map[string]any{})
	if err != nil {
		return ConsumeInvoiceResponse{}, err
	}
	req, err := http.NewRequestWithContext(ctx, "POST",
		c.baseURL+"/v1/invoices/"+invoiceID+"/consume-credits", bytes.NewReader(body))
	if err != nil {
		return ConsumeInvoiceResponse{}, err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	req.Header.Set("Idempotency-Key", idemKey)
	req.Header.Set("Content-Type", "application/json")
	var out ConsumeInvoiceResponse
	return out, c.doReq(c.http, req, &out)
}

// --- cosign trusted-publisher list (issue #472 / ADR-054) -------------------
//
// Four admin-scoped methods. Mounted in apid under the
// authLimited → requireMFA → requireScope(ScopesAdminOnly) chain
// (cmd/apid/server.go). The SDK callers here are operator-side
// (`gregale trusted-publishers add|remove|list`); programmatic
// SDK users reach the surface through the same methods.
//
// ListAppTrustedSigners returns every (name, public_key_pem) row on
// the app. The empty-slice case returns a non-nil empty slice (the
// server uses `make([]TrustedSigner, 0)`), so callers can iterate
// without a nil check.
func (c *Client) ListAppTrustedSigners(ctx context.Context, slug string) (AppTrustedSignerListResponse, error) {
	var out AppTrustedSignerListResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"/trusted_signers", nil, &out)
}

// PutAppTrustedSigner uploads a base64-encoded DER SPKI pubkey to
// the per-app trusted-publisher list. The PEM-armoured wrapper is
// stripped on the CLI side (commands_trusted_publishers.go) so the
// wire shape is canonical across operators. Idempotent: re-PUT
// replaces the key material and stamps the calling admin's id on
// added_by_account_id.
func (c *Client) PutAppTrustedSigner(ctx context.Context, slug, name string, req AddTrustedSignerRequest) error {
	return c.do(ctx, "PUT", "/v1/apps/"+slug+"/trusted_signers/"+name, req, nil)
}

// DeleteAppTrustedSigner removes the (slug, name) row. 404 is
// surfaced as a *Problem with code trusted_signer_not_found; the
// CLI treats that as a no-op success (matching the cmdKeys delete
// shape on the customer API-key surface).
func (c *Client) DeleteAppTrustedSigner(ctx context.Context, slug, name string) error {
	return c.do(ctx, "DELETE", "/v1/apps/"+slug+"/trusted_signers/"+name, nil, nil)
}

// UpdateAppSecurity updates the admin-scoped signature flag and deploy-time
// posture policy. Both request fields are optional, so callers can change one
// control without overwriting the other. Audit event: app.security_updated.
func (c *Client) UpdateAppSecurity(ctx context.Context, slug string, req AppSecurityRequest) (AppSecurityResponse, error) {
	var out AppSecurityResponse
	return out, c.do(ctx, "PATCH", "/v1/apps/"+slug+"/security", req, &out)
}

// GetAppSecurity returns the read-only configuration posture for an app.
// The report is deterministic and contains no credential or raw allowlist
// material, so it is safe for customer automation and dashboards.
func (c *Client) GetAppSecurity(ctx context.Context, slug string) (AppSecurityPostureResponse, error) {
	var out AppSecurityPostureResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"/security", nil, &out)
}

// RecoverAppSecurityQuarantine restores a quarantined app only after the
// selected newer live deployment and every live canary have fresh,
// digest-matched clean scan evidence. The server performs the atomic
// lifecycle transition and emits the corresponding audit/notification event.
func (c *Client) RecoverAppSecurityQuarantine(ctx context.Context, slug string, req SecurityQuarantineRecoveryRequest) (SecurityQuarantineRecoveryResponse, error) {
	var out SecurityQuarantineRecoveryResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+slug+"/security/recover", req, &out)
}

// GetAppStaticEgressIP reads the per-app static egress IP pin
// (ADR-119). Plan-agnostic — returns the current pin status even
// when the plan doesn't allow static egress IPs (plan_allowed=false,
// plan_cap=0 in that case). Customer-scoped (no admin required).
func (c *Client) GetAppStaticEgressIP(ctx context.Context, slug string) (AppStaticEgressIPResponse, error) {
	var out AppStaticEgressIPResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"/static-egress-ip", nil, &out)
}

// SetAppStaticEgressIP pins a customer-supplied IPv4 to the app's
// egress traffic (ADR-119). Scale-only — apid returns 402
// plan_static_egress_ip_not_allowed for Free/Hobby/Pro. The handler
// validates family=4 + non-RFC1918 + non-link-local +
// non-multicast before the column write. Set=false with empty
// IP clears the pin. Audit event: app.static_egress_ip_set.
func (c *Client) SetAppStaticEgressIP(ctx context.Context, slug string, req SetAppStaticEgressIPRequest) (AppStaticEgressIPResponse, error) {
	var out AppStaticEgressIPResponse
	return out, c.do(ctx, "PUT", "/v1/apps/"+slug+"/static-egress-ip", req, &out)
}

// ClearAppStaticEgressIP drops the per-app static egress IP pin
// (ADR-119). Convenience wrapper around SetAppStaticEgressIP with
// Set=false. Idempotent — clearing a non-existent pin is a 204.
func (c *Client) ClearAppStaticEgressIP(ctx context.Context, slug string) error {
	return c.do(ctx, "DELETE", "/v1/apps/"+slug+"/static-egress-ip", nil, nil)
}

// GetAppPrivateNetworkAttachment reads the provider-neutral private-network
// attachment intent for an app. A missing attachment is represented by a
// successful response with attachment=null.
func (c *Client) GetAppPrivateNetworkAttachment(ctx context.Context, slug string) (AppPrivateNetworkAttachmentResponse, error) {
	var out AppPrivateNetworkAttachmentResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"/network/private", nil, &out)
}

// GetAppBlockedEgress lists the destinations the app tried to reach and the
// egress policy blocked. since is a duration such as "24h" or "7d" ("" for
// the server default); limit <= 0 uses the server default.
func (c *Client) GetAppBlockedEgress(ctx context.Context, slug, since string, limit int) (AppBlockedEgressResponse, error) {
	q := url.Values{}
	if since != "" {
		q.Set("since", since)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	path := "/v1/apps/" + url.PathEscape(slug) + "/egress/blocked"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	var out AppBlockedEgressResponse
	return out, c.do(ctx, "GET", path, nil, &out)
}

// SetAppPrivateNetworkAttachment replaces the app's private-network intent.
// The API returns pending until a provider connector reconciles the request.
func (c *Client) SetAppPrivateNetworkAttachment(ctx context.Context, slug string, req AppPrivateNetworkAttachmentRequest) (AppPrivateNetworkAttachmentResponse, error) {
	var out AppPrivateNetworkAttachmentResponse
	return out, c.do(ctx, "PUT", "/v1/apps/"+slug+"/network/private", req, &out)
}

// ClearAppPrivateNetworkAttachment removes the app's private-network intent.
// The operation is idempotent and returns no body.
func (c *Client) ClearAppPrivateNetworkAttachment(ctx context.Context, slug string) error {
	return c.do(ctx, "DELETE", "/v1/apps/"+slug+"/network/private", nil, nil)
}

// ListPrivateNetworks returns the caller's Gregale-owned private networks.
func (c *Client) ListPrivateNetworks(ctx context.Context) (PrivateNetworkListResponse, error) {
	var out PrivateNetworkListResponse
	return out, c.do(ctx, "GET", "/v1/networks", nil, &out)
}

// CreatePrivateNetwork creates a Gregale-owned private address space. The
// network is ready as a control-plane definition; app attachments converge
// asynchronously on the host fabric.
func (c *Client) CreatePrivateNetwork(ctx context.Context, req CreatePrivateNetworkRequest) (PrivateNetwork, error) {
	var out PrivateNetwork
	return out, c.do(ctx, "POST", "/v1/networks", req, &out)
}

// GetPrivateNetwork reads one of the caller's Gregale-owned networks.
func (c *Client) GetPrivateNetwork(ctx context.Context, id string) (PrivateNetwork, error) {
	var out PrivateNetwork
	return out, c.do(ctx, "GET", "/v1/networks/"+id, nil, &out)
}

// DeletePrivateNetwork removes a network with no active app attachments.
func (c *Client) DeletePrivateNetwork(ctx context.Context, id string) error {
	return c.do(ctx, "DELETE", "/v1/networks/"+id, nil, nil)
}

// UpdatePrivateNetworkPolicy replaces the reusable network-level CIDR allowlist.
func (c *Client) UpdatePrivateNetworkPolicy(ctx context.Context, id string, req UpdatePrivateNetworkPolicyRequest) (PrivateNetwork, error) {
	var out PrivateNetwork
	return out, c.do(ctx, "PUT", "/v1/networks/"+id+"/policy", req, &out)
}

// SetGithubWebhookSecret sets the per-tenant webhook secret for
// the given installation_id (PR-D / ADR-012 §7 amendment). The
// server hex-decodes SecretHex and writes the raw bytes to
// github_webhook_secrets. ON CONFLICT DO UPDATE so a rotation
// is a single idempotent call — every successful call bumps
// upgraded_at (the audit trail; an operator re-running with
// the same secret is itself a rotation event worth recording).
//
// Auth: admin-scoped API key (ScopesAdminOnly +
// adminAllows email allowlist). The handler also emits
// githubd_webhook_secret_total{status="set"} so a Prometheus
// alert can fire if a tenant rotates unexpectedly often.
func (c *Client) SetGithubWebhookSecret(ctx context.Context, req AdminSetGithubWebhookSecretRequest) (AdminSetGithubWebhookSecretResponse, error) {
	var out AdminSetGithubWebhookSecretResponse
	return out, c.do(ctx, "POST", "/v1/admin/github-webhook-secrets", req, &out)
}

// Org surface (issue #190 / IAM-6 / ADR-061, PR 5). The methods
// below mirror the spec routes documented under api/openapi.yaml
// paths /v1/orgs*, /v1/invitations/{token}. Each maps 1:1 to a
// spec route so the sdk-coverage gate (cmd/sdk-coverage) doesn't
// false-positive on drift. Bearer-auth only; account-scoped routes
// (ListOrgs, CreateOrg) skip the X-Active-Org hint, path-scoped
// routes require it (the apid loadOrg middleware resolves the slug
// from the path and stamps the membership onto the principal).

// ListOrgs returns the orgs the caller has an active membership in
// (the personal org + every shared org the caller belongs to).
// Account-scoped — no X-Active-Org hint needed.
func (c *Client) ListOrgs(ctx context.Context) (OrgListResponse, error) {
	var out OrgListResponse
	return out, c.do(ctx, "GET", "/v1/orgs", nil, &out)
}

// ListOrgsIncludingDeleted is ListOrgs with deleted organizations, which
// GET /v1/orgs leaves out by default (ADR-061 amendment 1).
func (c *Client) ListOrgsIncludingDeleted(ctx context.Context) (OrgListResponse, error) {
	var out OrgListResponse
	return out, c.do(ctx, "GET", "/v1/orgs?include_deleted=true", nil, &out)
}

// CreateOrg creates a new shared (non-personal) org. The caller
// becomes the first owner. Personal orgs are minted by the PR 3
// backfill and cannot be re-created here.
func (c *Client) CreateOrg(ctx context.Context, req CreateOrgRequest) (OrgResponse, error) {
	var out OrgResponse
	return out, c.do(ctx, "POST", "/v1/orgs", req, &out)
}

// CreateOrgApp creates an app attributed to the selected organization. The
// creator retains account-level quota/billing identity in this rollout slice.
func (c *Client) CreateOrgApp(ctx context.Context, slug string, req CreateAppRequest) (AppResponse, error) {
	var out AppResponse
	return out, c.do(ctx, "POST", "/v1/orgs/"+slug+"/apps", req, &out)
}

// GetOrg returns the active org by slug. Authz: any active member
// (`org.view`); non-members see 403 `org_role_forbidden`. Unknown
// slugs are 404 `org_not_found`.
func (c *Client) GetOrg(ctx context.Context, slug string) (OrgResponse, error) {
	var out OrgResponse
	return out, c.do(ctx, "GET", "/v1/orgs/"+url.PathEscape(slug), nil, &out)
}

// ListOrgActivity returns one newest-first page of the organization's global
// infrastructure history. before is the opaque NextBefore value from the
// prior page; empty-string filters are omitted.
func (c *Client) ListOrgActivity(ctx context.Context, slug, before, kindPrefix, actorType, appID string, limit int) (ListOrgActivityResponse, error) {
	var out ListOrgActivityResponse
	q := url.Values{}
	if before != "" {
		q.Set("before", before)
	}
	if kindPrefix != "" {
		q.Set("kind_prefix", kindPrefix)
	}
	if actorType != "" {
		q.Set("actor_type", actorType)
	}
	if appID != "" {
		q.Set("app_id", appID)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	path := "/v1/orgs/" + slug + "/activity"
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// ListOrgApps returns the newest-first, safe app inventory attributed to an
// organization. It does not grant access to creator-scoped app APIs.
func (c *Client) ListOrgApps(ctx context.Context, slug string) (OrgAppListResponse, error) {
	var out OrgAppListResponse
	return out, c.do(ctx, "GET", "/v1/orgs/"+slug+"/apps", nil, &out)
}

// PatchOrg applies a partial update to the org (name and/or plan).
// Authz routing:
//   - Name → org.manage_billing (owner + billing)
//   - Plan → org.change_plan     (owner only)
//
// Personal orgs are immutable (409 `org_personal_immutable`).
func (c *Client) PatchOrg(ctx context.Context, slug string, req PatchOrgRequest) (OrgResponse, error) {
	var out OrgResponse
	return out, c.do(ctx, "PATCH", "/v1/orgs/"+slug, req, &out)
}

// DeleteOrg soft-deletes the org (sets status=deleted_pending).
// Hard-delete + GDPR purge land in PR 8. Personal orgs are
// immutable.
func (c *Client) DeleteOrg(ctx context.Context, slug string) error {
	return c.do(ctx, "DELETE", "/v1/orgs/"+slug, nil, nil)
}

// ListOrgMembers returns the active member list. Removed rows are
// filtered at the API boundary; live-cap count drops on remove
// even though the row stays for audit.
func (c *Client) ListOrgMembers(ctx context.Context, slug string) (MemberListResponse, error) {
	var out MemberListResponse
	return out, c.do(ctx, "GET", "/v1/orgs/"+slug+"/members", nil, &out)
}

// InviteOrgMember mints a 32-byte plaintext token (returned ONCE
// in the response) and stores only the SHA-256 hash. Token expires
// after 14 days. Role cannot be `owner`.
func (c *Client) InviteOrgMember(ctx context.Context, slug string, req InviteMemberRequest) (InvitationWithTokenResponse, error) {
	var out InvitationWithTokenResponse
	return out, c.do(ctx, "POST", "/v1/orgs/"+slug+"/members", req, &out)
}

// ChangeOrgMemberRole changes a member's role. Owner-only
// (`org.change_role`). Role cannot be `owner`; transfer-ownership is
// the only path to owner.
func (c *Client) ChangeOrgMemberRole(ctx context.Context, slug, accountID string, req ChangeMemberRoleRequest) (OrgMemberResponse, error) {
	var out OrgMemberResponse
	return out, c.do(ctx, "PATCH", "/v1/orgs/"+slug+"/members/"+accountID, req, &out)
}

// RemoveOrgMember removes a member. Owner-only
// (`org.remove_members`). Stamps `removed_at` on the row (the row
// stays for audit; live-cap count drops). Self-removal is rejected
// at the boundary.
func (c *Client) RemoveOrgMember(ctx context.Context, slug, accountID string) error {
	return c.do(ctx, "DELETE", "/v1/orgs/"+slug+"/members/"+accountID, nil, nil)
}

// TransferOrgOwnership atomically promotes new_owner_account_id to
// owner and demotes the caller to admin. The new owner must already
// be an active member of the org.
func (c *Client) TransferOrgOwnership(ctx context.Context, slug string, req TransferOwnershipRequest) (OrgResponse, error) {
	var out OrgResponse
	return out, c.do(ctx, "POST", "/v1/orgs/"+slug+"/transfer_ownership", req, &out)
}

// MoveIntoOrg moves a project with its apps, or a standalone app, from
// req.FromOrg into the organization slug. It needs a browser session, so an
// API key is refused; moving back is the undo.
func (c *Client) MoveIntoOrg(ctx context.Context, slug string, req OrgMoveRequest) (OrgMoveResponse, error) {
	var out OrgMoveResponse
	return out, c.do(ctx, "POST", "/v1/orgs/"+slug+"/moves", req, &out)
}

// ConvertOrgToPersonal moves every project and standalone app of an
// organization whose only member is the caller into the caller's personal
// account, revokes the organization's API keys and deletes it
// (ADR-20261204061753). DryRun lists what would move. The API takes it only
// from a signed-in browser session, so an API-key client gets
// browser_session_required.
func (c *Client) ConvertOrgToPersonal(ctx context.Context, slug string, req OrgConvertRequest) (OrgConvertResponse, error) {
	var out OrgConvertResponse
	return out, c.do(ctx, "POST", "/v1/orgs/"+slug+"/convert", req, &out)
}

// AddOrgOwner makes an active member another owner (ADR-20261201201442).
// The API takes it only from a signed-in browser session, so an API-key
// client gets browser_session_required.
func (c *Client) AddOrgOwner(ctx context.Context, slug string, req AddOrgOwnerRequest) (OrgMemberResponse, error) {
	var out OrgMemberResponse
	return out, c.do(ctx, "POST", "/v1/orgs/"+slug+"/owners", req, &out)
}

// GetOrgSecurityPolicy returns the organization's security policy, such
// as whether members must use two-factor authentication.
func (c *Client) GetOrgSecurityPolicy(ctx context.Context, slug string) (OrgSecurityPolicy, error) {
	var out OrgSecurityPolicy
	return out, c.do(ctx, "GET", "/v1/orgs/"+slug+"/security-policy", nil, &out)
}

// PutOrgSecurityPolicy replaces the organization's security policy. Only
// an owner can change it, after a fresh step-up.
func (c *Client) PutOrgSecurityPolicy(ctx context.Context, slug string, req OrgSecurityPolicy) (OrgSecurityPolicy, error) {
	var out OrgSecurityPolicy
	return out, c.do(ctx, "PUT", "/v1/orgs/"+slug+"/security-policy", req, &out)
}

// PeekInvitation is a read-only lookup that returns the invitation
// metadata (email, role, org slug, expires_at) without consuming
// the token. Used by the dashboard to render "you've been invited
// to Acme Inc. as developer" before the invitee accepts.
func (c *Client) PeekInvitation(ctx context.Context, token string) (OrgInvitationResponse, error) {
	var out OrgInvitationResponse
	return out, c.do(ctx, "GET", "/v1/invitations/"+token, nil, &out)
}

// AcceptInvitation consumes the token via Store.ConsumeOrgInvitation
// (the load-bearing cap-in-tx check lives there) and inserts the
// bearer as a new active member. Two audit rows fire post-mutation:
// `org.invitation.accepted` and `org.member.added`. Returns 410
// (`org_invitation_invalid`) on unknown / consumed / revoked /
// expired tokens; 409 (`org_already_member`) if the bearer is
// already a member; 403 (`org_member_cap_exceeded`) at the plan cap.
func (c *Client) AcceptInvitation(ctx context.Context, token string) (OrgMemberResponse, error) {
	var out OrgMemberResponse
	return out, c.do(ctx, "POST", "/v1/invitations/"+token+"/accept", nil, &out)
}

// RevokeInvitation stamps revoked_at on the org-scoped invitation row ID
// returned by list operations. Plaintext tokens are accepted only by the
// separate peek and accept flows.
func (c *Client) RevokeInvitation(ctx context.Context, slug, invitationID string) error {
	return c.do(ctx, "DELETE", "/v1/orgs/"+slug+"/invitations/"+invitationID, nil, nil)
}

// ListOrgInvitationsAll walks the next_before cursor on
// GET /v1/orgs/{slug}/invitations until the server returns an
// empty cursor, returning every invitation in created_at DESC
// order. Useful for the dashboard "Pending invitations" panel
// that wants the full list without forcing the customer to wire
// a loop.
//
// The server caps each page at 100 rows (handled by
// ListOrgInvitations); this method requests max page size when
// walking. Cancelling ctx stops the walk at the next page
// boundary — the current page's rows are returned up to the
// cancellation point.
func (c *Client) ListOrgInvitationsAll(ctx context.Context, slug string) ([]OrgInvitationResponse, error) {
	var out []OrgInvitationResponse
	cursor := ""
	for {
		page, err := c.ListOrgInvitations(ctx, slug, cursor, 100)
		if err != nil {
			return out, err
		}
		out = append(out, page.Invitations...)
		if page.NextBefore == "" {
			return out, nil
		}
		cursor = page.NextBefore
		if err := ctx.Err(); err != nil {
			return out, err
		}
	}
}

// ListOrgInvitations returns a single page of invitations for the
// given org slug, cursor-paginated via ?before=<id>&limit=<n>
// (default 25, max 100). Every role on the org can read (the
// authz gate is OrgActionView, same as GET /v1/orgs/{slug}/members).
// Emits one `org.invitation.viewed` audit row per render.
func (c *Client) ListOrgInvitations(ctx context.Context, slug, before string, limit int) (InvitationListResponse, error) {
	var out InvitationListResponse
	path := "/v1/orgs/" + slug + "/invitations"
	q := url.Values{}
	if before != "" {
		q.Set("before", before)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// GetOrgSeatUsage returns {used, limit, plan} for the active org.
// `limit` is the plan cap (OrgMembersMax). Free / unknown plans
// return 0 (the fail-closed accessor). Visibility-only — PR 9 ships
// the per-seat pricing cut-over.
func (c *Client) GetOrgSeatUsage(ctx context.Context, slug string) (SeatUsageResponse, error) {
	var out SeatUsageResponse
	return out, c.do(ctx, "GET", "/v1/orgs/"+slug+"/seat_usage", nil, &out)
}

// --- Webhook delivery (issue #476 / ADR-076) -----------------------------
//
// Outbound webhook subscription + delivery ledger. Mirrors the
// pkg/api/webhooks.go DTO definitions and the eight apid routes
// under /v1/apps/{slug}/webhooks[/...]. Same posture as the
// crons surface: `Client` is a thin HTTP wrapper; the wire DTOs
// are exported types in this package.

// ListAppWebhooks returns the per-app webhook subscriptions.
func (c *Client) ListAppWebhooks(ctx context.Context, slug string) ([]AppWebhookResponse, error) {
	var out []AppWebhookResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"/webhooks", nil, &out)
}

// CreateAppWebhook subscribes a target URL to events on the app.
// The plaintext WebhookSecret is sent over the wire; the response
// carries only the masked constant `***` for WebhookSecretSealedMasked.
func (c *Client) CreateAppWebhook(ctx context.Context, slug string, req CreateAppWebhookRequest) (AppWebhookResponse, error) {
	var out AppWebhookResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+slug+"/webhooks", req, &out)
}

// DeliverAppEvent queues an arbitrary event for a registered webhook
// destination. The webhook subscription supplies signing, retries, timeout,
// delivery format, and dead-letter behavior.
func (c *Client) DeliverAppEvent(ctx context.Context, sourceApp string, req DeliverAppEventRequest) (DeliverAppEventResponse, error) {
	var out DeliverAppEventResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+sourceApp+"/outbox", req, &out)
}

// TestAppWebhookDataChange queues a sample data_api.change delivery to a
// webhook with data change rules (ADR-20261130140000).
func (c *Client) TestAppWebhookDataChange(ctx context.Context, slug, id string, req DataAPIChangeWebhookTestRequest) (DeliverAppEventResponse, error) {
	var out DeliverAppEventResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+slug+"/webhooks/"+id+"/data-change-test", req, &out)
}

// GetAppWebhook returns a single subscription by id.
func (c *Client) GetAppWebhook(ctx context.Context, slug, id string) (AppWebhookResponse, error) {
	var out AppWebhookResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"/webhooks/"+id, nil, &out)
}

// UpdateAppWebhook PATCHes the target_url / event_filter /
// retry_policy / enabled triple. Pointer fields let callers
// distinguish "leave as-is" from "set to empty / nil".
func (c *Client) UpdateAppWebhook(ctx context.Context, slug, id string, req UpdateAppWebhookRequest) (AppWebhookResponse, error) {
	var out AppWebhookResponse
	return out, c.do(ctx, "PATCH", "/v1/apps/"+slug+"/webhooks/"+id, req, &out)
}

// DeleteAppWebhook removes the subscription. Pending deliveries
// remain in the ledger but no new ones will be enqueued after
// delete; existing rows drain per their next_attempt_at.
func (c *Client) DeleteAppWebhook(ctx context.Context, slug, id string) error {
	return c.do(ctx, "DELETE", "/v1/apps/"+slug+"/webhooks/"+id, nil, nil)
}

// RotateAppWebhookSecret replaces the sealed signing secret with the
// caller-supplied value. The response remains masked.
func (c *Client) RotateAppWebhookSecret(ctx context.Context, slug, id string, req RotateAppWebhookSecretRequest) (RotateAppWebhookSecretResponse, error) {
	var out RotateAppWebhookSecretResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+slug+"/webhooks/"+id+"/rotate-secret", req, &out)
}

// ListAppWebhookDeliveries paginates the per-subscription delivery
// ledger. Status is one of pending|in_flight|succeeded|failed|dead
// or empty (all statuses). PageSize caps the response (1..100).
func (c *Client) ListAppWebhookDeliveries(ctx context.Context, slug, id string, opts ListAppWebhookDeliveriesOptions) (AppWebhookDeliveryListResponse, error) {
	var out AppWebhookDeliveryListResponse
	path := "/v1/apps/" + slug + "/webhooks/" + id + "/deliveries"
	if opts.Status != "" || opts.PageSize > 0 || opts.PageToken != "" {
		q := url.Values{}
		if opts.Status != "" {
			q.Set("status", opts.Status)
		}
		if opts.PageSize > 0 {
			q.Set("page_size", strconv.Itoa(opts.PageSize))
		}
		if opts.PageToken != "" {
			q.Set("page_token", opts.PageToken)
		}
		path += "?" + q.Encode()
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

func (c *Client) GetAppWebhookDeliveryHealth(ctx context.Context, slug, id string) (AppWebhookDeliveryHealthResponse, error) {
	var out AppWebhookDeliveryHealthResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"/webhooks/"+id+"/health", nil, &out)
}

func (c *Client) ListAppWebhookDeliveryAttempts(ctx context.Context, slug, webhookID, deliveryID string, opts ListAppWebhookDeliveryAttemptsOptions) (AppWebhookDeliveryAttemptListResponse, error) {
	path := "/v1/apps/" + slug + "/webhooks/" + webhookID + "/deliveries/" + deliveryID + "/attempts"
	return c.listWebhookAttemptPath(ctx, path, opts)
}

func (c *Client) listWebhookAttemptPath(ctx context.Context, path string, opts ListAppWebhookDeliveryAttemptsOptions) (AppWebhookDeliveryAttemptListResponse, error) {
	var out AppWebhookDeliveryAttemptListResponse
	q := url.Values{}
	if opts.PageSize > 0 {
		q.Set("page_size", strconv.Itoa(opts.PageSize))
	}
	if opts.PageToken != "" {
		q.Set("page_token", opts.PageToken)
	}
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// RetryAppWebhookDelivery moves a `dead` row back to `pending` and
// resets next_attempt_at to now(). Returns the refreshed delivery
// row so callers can show "queued for attempt N+1 at HH:MM:SS".
func (c *Client) RetryAppWebhookDelivery(ctx context.Context, slug, id, deliveryID string) (AppWebhookRetryDeliveryResponse, error) {
	var out AppWebhookRetryDeliveryResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+slug+"/webhooks/"+id+"/deliveries/"+deliveryID+"/retry", nil, &out)
}

// Account release receivers follow release events from every app owned by
// the active account, including apps created after the receiver.
func (c *Client) ListAccountReleaseWebhooks(ctx context.Context) ([]AccountReleaseWebhookResponse, error) {
	var out []AccountReleaseWebhookResponse
	return out, c.do(ctx, "GET", "/v1/account/release-webhooks", nil, &out)
}

func (c *Client) CreateAccountReleaseWebhook(ctx context.Context, req CreateAccountReleaseWebhookRequest) (AccountReleaseWebhookResponse, error) {
	var out AccountReleaseWebhookResponse
	return out, c.do(ctx, "POST", "/v1/account/release-webhooks", req, &out)
}

func (c *Client) GetAccountReleaseWebhook(ctx context.Context, id string) (AccountReleaseWebhookResponse, error) {
	var out AccountReleaseWebhookResponse
	return out, c.do(ctx, "GET", "/v1/account/release-webhooks/"+id, nil, &out)
}

func (c *Client) UpdateAccountReleaseWebhook(ctx context.Context, id string, req UpdateAccountReleaseWebhookRequest) (AccountReleaseWebhookResponse, error) {
	var out AccountReleaseWebhookResponse
	return out, c.do(ctx, "PATCH", "/v1/account/release-webhooks/"+id, req, &out)
}

func (c *Client) DeleteAccountReleaseWebhook(ctx context.Context, id string) error {
	return c.do(ctx, "DELETE", "/v1/account/release-webhooks/"+id, nil, nil)
}

func (c *Client) RotateAccountReleaseWebhookSecret(ctx context.Context, id string, req RotateAppWebhookSecretRequest) (RotateAppWebhookSecretResponse, error) {
	var out RotateAppWebhookSecretResponse
	return out, c.do(ctx, "POST", "/v1/account/release-webhooks/"+id+"/rotate-secret", req, &out)
}

func (c *Client) ListAccountReleaseWebhookDeliveries(ctx context.Context, id string, opts ListAppWebhookDeliveriesOptions) (AppWebhookDeliveryListResponse, error) {
	var out AppWebhookDeliveryListResponse
	path := "/v1/account/release-webhooks/" + id + "/deliveries"
	if opts.PageSize > 0 || opts.PageToken != "" {
		q := url.Values{}
		if opts.PageSize > 0 {
			q.Set("page_size", strconv.Itoa(opts.PageSize))
		}
		if opts.PageToken != "" {
			q.Set("page_token", opts.PageToken)
		}
		path += "?" + q.Encode()
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

func (c *Client) ListAccountReleaseWebhookDeliveryAttempts(ctx context.Context, id, deliveryID string, opts ListAppWebhookDeliveryAttemptsOptions) (AppWebhookDeliveryAttemptListResponse, error) {
	return c.listWebhookAttemptPath(ctx, "/v1/account/release-webhooks/"+id+"/deliveries/"+deliveryID+"/attempts", opts)
}

func (c *Client) GetAccountReleaseWebhookDeliveryHealth(ctx context.Context, id string) (AppWebhookDeliveryHealthResponse, error) {
	var out AppWebhookDeliveryHealthResponse
	return out, c.do(ctx, "GET", "/v1/account/release-webhooks/"+id+"/health", nil, &out)
}

func (c *Client) RetryAccountReleaseWebhookDelivery(ctx context.Context, id, deliveryID string) (AppWebhookRetryDeliveryResponse, error) {
	var out AppWebhookRetryDeliveryResponse
	return out, c.do(ctx, "POST", "/v1/account/release-webhooks/"+id+"/deliveries/"+deliveryID+"/retry", nil, &out)
}

// --- Durable inbound webhooks (ADR-212) ----------------------------------

func (c *Client) ListInboundWebhookEndpoints(ctx context.Context, slug string) ([]InboundWebhookEndpointResponse, error) {
	var out []InboundWebhookEndpointResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"/inbound-webhooks", nil, &out)
}

func (c *Client) CreateInboundWebhookEndpoint(ctx context.Context, slug string, req CreateInboundWebhookEndpointRequest) (InboundWebhookEndpointResponse, error) {
	var out InboundWebhookEndpointResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+slug+"/inbound-webhooks", req, &out)
}

func (c *Client) GetInboundWebhookEndpoint(ctx context.Context, slug, id string) (InboundWebhookEndpointResponse, error) {
	var out InboundWebhookEndpointResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"/inbound-webhooks/"+id, nil, &out)
}

func (c *Client) UpdateInboundWebhookEndpoint(ctx context.Context, slug, id string, req UpdateInboundWebhookEndpointRequest) (InboundWebhookEndpointResponse, error) {
	var out InboundWebhookEndpointResponse
	return out, c.do(ctx, "PATCH", "/v1/apps/"+slug+"/inbound-webhooks/"+id, req, &out)
}

func (c *Client) DeleteInboundWebhookEndpoint(ctx context.Context, slug, id string) error {
	return c.do(ctx, "DELETE", "/v1/apps/"+slug+"/inbound-webhooks/"+id, nil, nil)
}

// --- Managed realtime endpoints (ADR-156) -------------------------------

func (c *Client) ListManagedRealtimeEndpoints(ctx context.Context, slug string) ([]ManagedRealtimeEndpointResponse, error) {
	var out []ManagedRealtimeEndpointResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"/realtime/endpoints", nil, &out)
}

func (c *Client) CreateManagedRealtimeEndpoint(ctx context.Context, slug string, req CreateManagedRealtimeEndpointRequest) (ManagedRealtimeEndpointResponse, error) {
	var out ManagedRealtimeEndpointResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+slug+"/realtime/endpoints", req, &out)
}

func (c *Client) GetManagedRealtimeEndpoint(ctx context.Context, slug, id string) (ManagedRealtimeEndpointResponse, error) {
	var out ManagedRealtimeEndpointResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"/realtime/endpoints/"+id, nil, &out)
}

func (c *Client) UpdateManagedRealtimeEndpoint(ctx context.Context, slug, id string, req UpdateManagedRealtimeEndpointRequest) (ManagedRealtimeEndpointResponse, error) {
	var out ManagedRealtimeEndpointResponse
	return out, c.do(ctx, "PATCH", "/v1/apps/"+slug+"/realtime/endpoints/"+id, req, &out)
}

// RotateManagedRealtimeAuth starts a bounded overlap window for a replacement
// static bearer credential. The plaintext credential is write-only.
func (c *Client) RotateManagedRealtimeAuth(ctx context.Context, slug, id string, req RotateManagedRealtimeAuthRequest) (RotateManagedRealtimeAuthResponse, error) {
	var out RotateManagedRealtimeAuthResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+slug+"/realtime/endpoints/"+id+"/auth/rotate", req, &out)
}

// FinalizeManagedRealtimeAuth immediately revokes the predecessor credential
// instead of waiting for its grace deadline.
func (c *Client) FinalizeManagedRealtimeAuth(ctx context.Context, slug, id string) (FinalizeManagedRealtimeAuthResponse, error) {
	var out FinalizeManagedRealtimeAuthResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+slug+"/realtime/endpoints/"+id+"/auth/rotate/finalize", nil, &out)
}

func (c *Client) DeleteManagedRealtimeEndpoint(ctx context.Context, slug, id string) error {
	return c.do(ctx, "DELETE", "/v1/apps/"+slug+"/realtime/endpoints/"+id, nil, nil)
}

// ListManagedRealtimeConnections returns a bounded point-in-time inventory of
// live connections for one endpoint. Partial is surfaced in the response when
// one or more active realtime nodes could not be queried.
func (c *Client) ListManagedRealtimeConnections(ctx context.Context, slug, endpointID, channel string, limit int) (ManagedRealtimeConnectionListResponse, error) {
	return c.ListManagedRealtimeConnectionsWithOptions(ctx, slug, endpointID, channel, "", "", limit)
}

// ListManagedRealtimeConnectionsWithOptions returns a bounded point-in-time
// inventory with optional principal filtering and cursor pagination.
func (c *Client) ListManagedRealtimeConnectionsWithOptions(ctx context.Context, slug, endpointID, channel, principal, cursor string, limit int) (ManagedRealtimeConnectionListResponse, error) {
	var out ManagedRealtimeConnectionListResponse
	query := url.Values{}
	if channel != "" {
		query.Set("channel", channel)
	}
	if principal != "" {
		query.Set("principal", principal)
	}
	if cursor != "" {
		query.Set("cursor", cursor)
	}
	if limit > 0 {
		query.Set("limit", strconv.Itoa(limit))
	}
	path := "/v1/apps/" + url.PathEscape(slug) + "/realtime/endpoints/" + url.PathEscape(endpointID) + "/connections"
	if encoded := query.Encode(); encoded != "" {
		path += "?" + encoded
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// DrainManagedRealtimeConnections closes a bounded set of live connections
// selected by the request. Dry-run and partial-fleet safeguards are handled
// by the control-plane endpoint and are preserved in the response.
func (c *Client) DrainManagedRealtimeConnections(ctx context.Context, slug, endpointID string, req ManagedRealtimeDrainRequest) (ManagedRealtimeDrainResponse, error) {
	var out ManagedRealtimeDrainResponse
	path := "/v1/apps/" + url.PathEscape(slug) + "/realtime/endpoints/" + url.PathEscape(endpointID) + "/connections/drain"
	return out, c.do(ctx, "POST", path, req, &out)
}

// GetManagedRealtimeDrainOperation returns a durable drain result scoped to
// the application and endpoint.
func (c *Client) GetManagedRealtimeDrainOperation(ctx context.Context, slug, endpointID, drainID string) (ManagedRealtimeDrainResponse, error) {
	var out ManagedRealtimeDrainResponse
	path := "/v1/apps/" + url.PathEscape(slug) + "/realtime/endpoints/" + url.PathEscape(endpointID) + "/connections/drain/" + url.PathEscape(drainID)
	return out, c.do(ctx, "GET", path, nil, &out)
}

// SendManagedRealtimeConnection queues a binary-safe message for one live
// connection owned by the endpoint.
func (c *Client) SendManagedRealtimeConnection(ctx context.Context, slug, endpointID, connectionID string, req ManagedRealtimeMessageRequest) error {
	return c.do(ctx, "POST", "/v1/apps/"+slug+"/realtime/endpoints/"+endpointID+"/connections/"+connectionID+"/send", req, nil)
}

// SendManagedRealtimePrincipal sends a live-only message to active connections
// for one verified OIDC principal on the endpoint.
func (c *Client) SendManagedRealtimePrincipal(ctx context.Context, slug, endpointID string, req ManagedRealtimePrincipalMessageRequest) (ManagedRealtimePrincipalSendResponse, error) {
	var out ManagedRealtimePrincipalSendResponse
	path := "/v1/apps/" + url.PathEscape(slug) + "/realtime/endpoints/" + url.PathEscape(endpointID) + "/principals:send"
	err := c.do(ctx, "POST", path, req, &out)
	return out, err
}

// GetManagedRealtimePrincipalReceipt returns the per-connection queue and
// acknowledgement state for a receipt-enabled principal message.
func (c *Client) GetManagedRealtimePrincipalReceipt(ctx context.Context, slug, endpointID, messageID string) (ManagedRealtimePrincipalReceiptResponse, error) {
	var out ManagedRealtimePrincipalReceiptResponse
	path := "/v1/apps/" + url.PathEscape(slug) + "/realtime/endpoints/" + url.PathEscape(endpointID) + "/principals/messages/" + url.PathEscape(messageID) + "/receipt"
	err := c.do(ctx, "GET", path, nil, &out)
	return out, err
}

// CloseManagedRealtimeConnection asks the realtime owner to close one live
// connection. A missing or already-closed connection returns an API 410.
func (c *Client) CloseManagedRealtimeConnection(ctx context.Context, slug, endpointID, connectionID string, req ManagedRealtimeCloseRequest) error {
	return c.do(ctx, "POST", "/v1/apps/"+slug+"/realtime/endpoints/"+endpointID+"/connections/"+connectionID+"/close", req, nil)
}

// SubscribeManagedRealtimeConnection adds a live connection to an endpoint
// channel.
func (c *Client) SubscribeManagedRealtimeConnection(ctx context.Context, slug, endpointID, connectionID, channel string) error {
	return c.do(ctx, "PUT", "/v1/apps/"+slug+"/realtime/endpoints/"+endpointID+"/connections/"+connectionID+"/subscriptions/"+channel, nil, nil)
}

// UnsubscribeManagedRealtimeConnection removes a live connection from an
// endpoint channel.
func (c *Client) UnsubscribeManagedRealtimeConnection(ctx context.Context, slug, endpointID, connectionID, channel string) error {
	return c.do(ctx, "DELETE", "/v1/apps/"+slug+"/realtime/endpoints/"+endpointID+"/connections/"+connectionID+"/subscriptions/"+channel, nil, nil)
}

// PublishManagedRealtimeChannel publishes a live-only message to subscribed
// raw-frame connections on an endpoint channel. Supply a stable key with
// ContextWithIdempotencyKey or PublishManagedRealtimeChannelWithIdempotencyKey
// when retries must replay the original queue outcome. Unkeyed publishes avoid
// creating one durable idempotency receipt per high-volume event.
func (c *Client) PublishManagedRealtimeChannel(ctx context.Context, slug, endpointID, channel string, req ManagedRealtimeMessageRequest) (ManagedRealtimePublishResponse, error) {
	return c.PublishManagedRealtimeChannelWithIdempotencyKey(ctx, slug, endpointID, channel, req, IdempotencyKeyFromContext(ctx))
}

// PublishManagedRealtimeChannelWithIdempotencyKey publishes a live-only
// message using a caller-stable key. Reuse the key only for the same decoded
// payload and binary flag; the server replays the original queue outcome for
// 24 hours.
func (c *Client) PublishManagedRealtimeChannelWithIdempotencyKey(ctx context.Context, slug, endpointID, channel string, req ManagedRealtimeMessageRequest, idempotencyKey string) (ManagedRealtimePublishResponse, error) {
	return c.PublishManagedRealtimeChannelWithDelivery(ctx, slug, endpointID, channel, req, ManagedRealtimeDeliveryLive, idempotencyKey)
}

// PublishManagedRealtimeChannelWithDelivery publishes a live-only message or
// commits a retained message before fan-out. Retained delivery requires a
// stable Idempotency-Key because it assigns a durable channel sequence.
func (c *Client) PublishManagedRealtimeChannelWithDelivery(ctx context.Context, slug, endpointID, channel string, req ManagedRealtimeMessageRequest, delivery ManagedRealtimeDelivery, idempotencyKey string) (ManagedRealtimePublishResponse, error) {
	var out ManagedRealtimePublishResponse
	path := "/v1/apps/" + slug + "/realtime/endpoints/" + endpointID + "/channels/" + channel + "/publish"
	switch delivery {
	case "", ManagedRealtimeDeliveryLive:
	case ManagedRealtimeDeliveryRetained:
		query := url.Values{"delivery": {string(ManagedRealtimeDeliveryRetained)}}
		path += "?" + query.Encode()
	default:
		return out, fmt.Errorf("unsupported managed realtime delivery mode %q", delivery)
	}
	idempotencyKey = strings.TrimSpace(idempotencyKey)
	if delivery == ManagedRealtimeDeliveryRetained && idempotencyKey == "" {
		return out, fmt.Errorf("retained realtime publishing requires an Idempotency-Key")
	}
	if idempotencyKey == "" {
		return out, c.doWithoutIdempotencyKey(ctx, http.MethodPost, path, req, &out)
	}
	return out, c.doWithIdempotencyKey(ctx, http.MethodPost, path, req, &out, idempotencyKey)
}

// AppendManagedRealtimeRetainedMessage commits a message to ordered channel
// history. This storage API does not deliver the message to WebSocket clients.
func (c *Client) AppendManagedRealtimeRetainedMessage(ctx context.Context, slug, endpointID, channel string, req ManagedRealtimeRetainedMessageRequest) (ManagedRealtimeRetainedMessageResponse, error) {
	var out ManagedRealtimeRetainedMessageResponse
	path := "/v1/apps/" + url.PathEscape(slug) + "/realtime/endpoints/" + url.PathEscape(endpointID) + "/channels/" + url.PathEscape(channel) + "/retained-messages"
	return out, c.do(ctx, http.MethodPost, path, req, &out)
}

// ReadManagedRealtimeRetainedMessages reads a bounded page after a channel
// sequence. An expired cursor returns a 410 history_unavailable APIError.
func (c *Client) ReadManagedRealtimeRetainedMessages(ctx context.Context, slug, endpointID, channel string, after int64, limit int) (ManagedRealtimeRetainedHistoryResponse, error) {
	var out ManagedRealtimeRetainedHistoryResponse
	path := "/v1/apps/" + url.PathEscape(slug) + "/realtime/endpoints/" + url.PathEscape(endpointID) + "/channels/" + url.PathEscape(channel) + "/retained-messages"
	query := url.Values{"after": {strconv.FormatInt(after, 10)}}
	if limit > 0 {
		query.Set("limit", strconv.Itoa(limit))
	}
	return out, c.do(ctx, http.MethodGet, path+"?"+query.Encode(), nil, &out)
}

// --- Customer runtime log drains (issue #1398 O4) -------------------------

func (c *Client) ListAppLogDrains(ctx context.Context, slug string) ([]AppLogDrainResponse, error) {
	var out []AppLogDrainResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"/log-drains", nil, &out)
}

func (c *Client) CreateAppLogDrain(ctx context.Context, slug string, req CreateAppLogDrainRequest) (AppLogDrainResponse, error) {
	var out AppLogDrainResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+slug+"/log-drains", req, &out)
}

func (c *Client) GetAppLogDrain(ctx context.Context, slug, id string) (AppLogDrainResponse, error) {
	var out AppLogDrainResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"/log-drains/"+id, nil, &out)
}

func (c *Client) GetAppLogDrainHealth(ctx context.Context, slug, id string) (AppLogDrainHealthResponse, error) {
	var out AppLogDrainHealthResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"/log-drains/"+id+"/health", nil, &out)
}

func (c *Client) GetAppLogDrainAnalytics(ctx context.Context, slug, id, window string) (AppLogDrainAnalyticsResponse, error) {
	var out AppLogDrainAnalyticsResponse
	path := "/v1/apps/" + slug + "/log-drains/" + id + "/analytics"
	if window != "" {
		path += "?window=" + url.QueryEscape(window)
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

func (c *Client) UpdateAppLogDrain(ctx context.Context, slug, id string, req UpdateAppLogDrainRequest) (AppLogDrainResponse, error) {
	var out AppLogDrainResponse
	return out, c.do(ctx, "PATCH", "/v1/apps/"+slug+"/log-drains/"+id, req, &out)
}

func (c *Client) DeleteAppLogDrain(ctx context.Context, slug, id string) error {
	return c.do(ctx, "DELETE", "/v1/apps/"+slug+"/log-drains/"+id, nil, nil)
}

// --- /v1/account/dpa (spec §17 G6) ----------------------------------------
//
// DPA = Data Processing Addendum. Public, no-auth endpoint that
// returns the GDPR DPA template as text/markdown (cmd/apid/handlers_account.go:231).
// Customers pipe the body into their vendor-onboarding automation.
//
// c.do unmarshals JSON; doBytes returns the raw response so the
// caller gets the markdown verbatim.
func (c *Client) GetAccountDPA(ctx context.Context) ([]byte, error) {
	var out []byte
	return out, c.doBytes(ctx, "GET", "/v1/account/dpa", nil, &out)
}

// --- /v1/orgs/me (IAM-6 / ADR-061) ----------------------------------------
//
// Returns the caller's currently-active org + membership role. Without an
// explicit X-Active-Org / ?org= hint, the server returns the caller's personal
// organization. Drives `gregale orgs me`.
func (c *Client) GetMyOrg(ctx context.Context) (OrgMeResponse, error) {
	var out OrgMeResponse
	return out, c.do(ctx, "GET", "/v1/orgs/me", nil, &out)
}

// --- PR-P3 admin billing surface -------------------------------------------
//
// Five methods backing the operator-facing CLI subcommands:
//
//	ListPaddleCatalog                 — GET    /v1/admin/billing-paddle-catalog
//	SyncPaddleCatalog                 — POST   /v1/admin/billing-paddle-catalog/sync
//	ResetPaddleCatalog                — DELETE /v1/admin/billing-paddle-catalog
//	ReconcileAccount                  — POST   /v1/admin/billing-reconcile/{id}
//	GetBillingPaddleOveragePreflight  — GET    /v1/admin/billing-paddle-overage/preflight (B4 / Tier 1)
//
// Auth: admin-scoped API key + email in FAAS_ADMIN_EMAILS allowlist.
// The handlers return 501 with code billing_op_unsupported when the
// active provider does not implement paddle.OpProvider (Stripe
// today). The client surfaces that as a typed error via c.do's
// Problem unmarshal; callers that care can branch on the code.

// ListPaddleCatalog fetches the cached Paddle price + product
// catalog. Returns 200 + BillingCatalogResponse on success; the
// handler 501s on non-Paddle providers.
func (c *Client) ListPaddleCatalog(ctx context.Context) (BillingCatalogResponse, error) {
	var out BillingCatalogResponse
	return out, c.do(ctx, "GET", "/v1/admin/billing-paddle-catalog", nil, &out)
}

// SyncPaddleCatalog forces an EnsurePlanProducts round-trip and
// returns the post-sync catalog. idemKey is the Idempotency-Key
// header value; pass an empty string to let the SDK auto-UUIDv4
// (the typical CLI path; the dashboard's manual retry uses a
// stable "cli-paddle-sync-<ts>" key).
func (c *Client) SyncPaddleCatalog(ctx context.Context, idemKey string) (BillingCatalogResponse, error) {
	if idemKey == "" {
		idemKey = newUUIDv4()
	}
	req, err := http.NewRequestWithContext(ctx, "POST",
		c.baseURL+"/v1/admin/billing-paddle-catalog/sync", nil)
	if err != nil {
		return BillingCatalogResponse{}, err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	req.Header.Set("Idempotency-Key", idemKey)
	var out BillingCatalogResponse
	return out, c.doReq(c.http, req, &out)
}

// ResetPaddleCatalog signals a Paddle catalog reset. The handler
// is a no-op for Paddle (catalog is durable on the platform); the
// CLI prints the "delete products from the Paddle Dashboard, then
// call sync" warning based on the empty entries + empty synced_at
// in the response.
func (c *Client) ResetPaddleCatalog(ctx context.Context) (BillingCatalogResponse, error) {
	var out BillingCatalogResponse
	return out, c.do(ctx, "DELETE", "/v1/admin/billing-paddle-catalog", nil, &out)
}

// ReconcileAccount runs a single-account reconcile against the
// active billing Provider. accountID is the target account UUID.
// Stripe implements this; Paddle returns 501 with code
// billing_reconcile_unsupported.
func (c *Client) ReconcileAccount(ctx context.Context, accountID string) (BillingReconcileResponse, error) {
	var out BillingReconcileResponse
	return out, c.do(ctx, "POST", "/v1/admin/billing-reconcile/"+accountID, nil, &out)
}

// GetBillingPaddleOveragePreflight runs the B4 pre-flight probe
// against the paddle_overage_dedupe table. Returns 200 +
// BillingPaddleOveragePreflightResponse on success; the handler
// is admin-only and the JSON shape always includes the four
// HasX bools + the per-state row counts so the CLI can render
// either a green-light or a "missing column X" hint without a
// second round-trip.
func (c *Client) GetBillingPaddleOveragePreflight(ctx context.Context) (BillingPaddleOveragePreflightResponse, error) {
	var out BillingPaddleOveragePreflightResponse
	return out, c.do(ctx, "GET", "/v1/admin/billing-paddle-overage/preflight", nil, &out)
}

// --- ADR-089 PR-C rekey progress -------------------------------------------
//
// GetRekeyProgress polls the background re-seal runner (ADR-089 PR-C).
// The operator pings this after a host-age rotation to monitor when
// the migration completes; the dashboard renders the cumulative
// (rekeyed+skipped) vs (failed) so an operator can spot stuck or
// errored rows.
//
// 503 + code=rekey_disabled when the runner is not enabled on the
// host (FAAS_REKEY_ENABLED unset). The SDK does not special-case the
// 503 — callers that care can branch on the *Problem's Code field.
// Auth: admin-scoped API key + email in FAAS_ADMIN_EMAILS allowlist
// (two-layer gate, same as every other /v1/admin/* route).
func (c *Client) GetRekeyProgress(ctx context.Context) (RekeyProgress, error) {
	var out RekeyProgress
	return out, c.do(ctx, "GET", "/v1/admin/secrets/rekey-progress", nil, &out)
}

// Data upstreams (ADR-098 §9.A PR-B). The 5 endpoints back
// `gregale upstreams list/get/create/delete`. The wire routes
// are owned by cmd/apid/handlers_upstreams.go; the typed DTOs
// live next to this method in pkg/api/upstreams.go (closed-vocab
// DataUpstreamKind, RFC 952/1123 host regex, port range).
//
// §11 invariant: the DTO surface NEVER includes the plaintext
// host — only host_redacted_hash (sha256(salt||host)) surfaces
// to the caller. A custom POST that includes `host` is rejected
// server-side; the SDK does not special-case that 400 — the
// *Problem's Code field is `upstream_invalid_host`.
func (c *Client) ListAppDataUpstreams(ctx context.Context, slug string) ([]DataUpstreamResponse, error) {
	var out []DataUpstreamResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"/upstreams", nil, &out)
}

// ListAppDataUpstreamsWithQuota is the quota-aware sibling of
// ListAppDataUpstreams (issue #952). Decodes the wrapped
// DataUpstreamListResponse envelope so the CLI's
// `gregale inspect <slug> --upstreams` command can render the
// "N/M upstreams" stamp without a second request.
//
// The bare ListAppDataUpstreams is preserved for callers that
// don't need quota (PR #894 e2e tests, future dashboard
// hydration paths) — both methods live side by side and decode
// the same wire surface, just into different shapes.
//
// scope is the optional filter forwarded as ?scope=<scope> in
// the query string. Empty means "all scopes" (handlers_upstreams.go
// treats empty as the all-scopes branch via scopeFromQuery); any
// non-empty value is validated server-side. The CLI itself does
// not impose a closed vocabulary on scope — the SDK mirrors what
// the wire accepts.
//
// §11 invariant: the decoded shape NEVER carries plaintext host —
// only HostRedactedHash + HostLast4 (handlers_upstreams.go:339).
// The CLI renderer in commands_inspect_upstreams.go references
// only those two fields.
func (c *Client) ListAppDataUpstreamsWithQuota(ctx context.Context, slug, scope string) ([]DataUpstreamResponse, int, int, error) {
	path := "/v1/apps/" + slug + "/upstreams"
	if scope != "" {
		q := url.Values{}
		q.Set("scope", scope)
		path += "?" + q.Encode()
	}
	var out DataUpstreamListResponse
	if err := c.do(ctx, "GET", path, nil, &out); err != nil {
		return nil, 0, 0, err
	}
	return out.Upstreams, out.Count, out.Quota, nil
}

// GetAppDataUpstreamHistory returns bucketed probe history for an app. The
// from/to values are RFC3339 timestamps and bucket is a duration such as
// "5m"; empty values use the server defaults. The response carries only
// redacted host hashes and never plaintext upstream hosts.
func (c *Client) GetAppDataUpstreamHistory(ctx context.Context, slug, from, to, bucket, region, deploymentScope string) ([]DataUpstreamHistoryResponse, error) {
	path := "/v1/apps/" + slug + "/upstreams/history"
	q := url.Values{}
	if from != "" {
		q.Set("from", from)
	}
	if to != "" {
		q.Set("to", to)
	}
	if bucket != "" {
		q.Set("bucket", bucket)
	}
	if region != "" {
		q.Set("region", region)
	}
	if deploymentScope != "" {
		q.Set("deployment_scope", deploymentScope)
	}
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}
	var out []DataUpstreamHistoryResponse
	return out, c.do(ctx, "GET", path, nil, &out)
}

func (c *Client) GetAppDataUpstream(ctx context.Context, slug, id string) (DataUpstreamResponse, error) {
	var out DataUpstreamResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"/upstreams/"+id, nil, &out)
}

// UpdateAppDataUpstreamCircuitBreaker opts one upstream into (or out of)
// egress circuit breaking and optionally tunes its thresholds (ADR-201 §3).
//
// Enabling this grants the platform permission to reject the app's
// connections to that upstream while its circuit is open — which is the
// point, but also why it is an explicit per-upstream call rather than
// anything inferred.
func (c *Client) UpdateAppDataUpstreamCircuitBreaker(ctx context.Context, slug, id string, req UpdateUpstreamCircuitBreakerRequest) (DataUpstreamResponse, error) {
	var out DataUpstreamResponse
	return out, c.do(ctx, "PATCH", "/v1/apps/"+slug+"/upstreams/"+id+"/circuit-breaker", req, &out)
}
func (c *Client) CreateAppDataUpstream(ctx context.Context, slug string, req PutDataUpstreamRequest) (DataUpstreamResponse, error) {
	var out DataUpstreamResponse
	return out, c.do(ctx, "PUT", "/v1/apps/"+slug+"/upstreams", req, &out)
}
func (c *Client) DeleteAppDataUpstream(ctx context.Context, slug, id string) error {
	return c.do(ctx, "DELETE", "/v1/apps/"+slug+"/upstreams/"+id, nil, nil)
}

// CancelDeployment flips a deployment in {pending, building, imaging,
// snapshotting} to "cancelled" and cascades the cancel to its
// in-flight builds. Live deployments return 409 with code
// "deployment_cancel_live_forbidden" and the canonical hint pointing
// at `gregale deploys rollback` — the per-deployment contract from
// ADR-118 / ADR-124. Optional reason values are the closed set
// "user" | "auto_quota" | "auto_health" | "system" (pkg/state.CancelReason);
// an empty string defaults to "user" server-side.
func (c *Client) CancelDeployment(ctx context.Context, appSlug, id string, reason string) (DeploymentResponse, error) {
	var out DeploymentResponse
	body := CancelDeploymentRequest{Reason: reason}
	return out, c.do(ctx, "POST", "/v1/apps/"+appSlug+"/deployments/"+id+"/cancel", body, &out)
}

// ReorderDeployment updates the priority of a still-pending deployment.
// 0 = "deploy immediately" (top of queue), 100 = FIFO default, 1000 =
// background rebuild. Plan-gated (Hobby/Pro/Scale only); Free returns
// 402 "plan_reorder_disabled". Returns ErrReorderNotPending (409) when
// the deployment has already moved off the pending queue.
func (c *Client) ReorderDeployment(ctx context.Context, id string, newPriority int) (DeploymentResponse, error) {
	var out DeploymentResponse
	body := struct {
		Priority int `json:"priority"`
	}{Priority: newPriority}
	return out, c.do(ctx, "POST", "/v1/deployments/"+id+"/reorder", body, &out)
}

// ClearDeployment soft-deletes one deployment (admin audit trail).
// Live deployments return 409 with the cancel-live hint; the IDOR gate
// is the standard resolveDeploymentAccount helper. Free-allowed.
func (c *Client) ClearDeployment(ctx context.Context, id string) error {
	return c.do(ctx, "DELETE", "/v1/deployments/"+id, nil, nil)
}

// ClearObsoleteDeployments bulk soft-deletes terminal-but-not-current
// rows (status ∈ {superseded, failed, cancelled}) older than olderThan.
// Plan-gated (Free returns 402). The retention cap is enforced inside
// the store so INV 3 (always-current-deployment) stays satisfied.
func (c *Client) ClearObsoleteDeployments(ctx context.Context, appSlug string, olderThan time.Duration) (ClearObsoleteReport, error) {
	var out ClearObsoleteReport
	body := struct {
		OlderThan string `json:"older_than,omitempty"`
	}{OlderThan: olderThan.String()}
	return out, c.do(ctx, "POST", "/v1/apps/"+appSlug+"/deployments/clear-obsolete", body, &out)
}

// GetAppsDeploymentOpenAPIDoc returns the OpenAPI document the
// cold-boot probe captured for a deployment (issue #975 item #1 /
// ADR-122). The probe runs unconditionally; this endpoint surfaces
// the captured body only on paid plans — Free returns 402 +
// openapi_docs_not_allowed. The handler returns 404 when no doc has
// been captured yet (probe hasn't completed) OR when the deployment
// is owned by a different account (IDOR floor), so callers branch
// on errors.Is(err, api.ErrNotFound).
func (c *Client) GetAppsDeploymentOpenAPIDoc(ctx context.Context, slug, deployment string) (OpenAPIDocResponse, error) {
	var out OpenAPIDocResponse
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/v1/apps/"+url.PathEscape(slug)+"/deployments/"+url.PathEscape(deployment)+"/openapi", nil)
	if err != nil {
		return out, err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	var raw json.RawMessage
	err = c.doReqWithSuccess(c.http, req, &raw, func(resp *http.Response) bool {
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return false
		}
		out.DeploymentID = resp.Header.Get("X-Openapi-Doc-Deployment-Id")
		out.AppID = resp.Header.Get("X-Openapi-Doc-App-Id")
		out.Source = resp.Header.Get("X-Openapi-Doc-Source")
		out.DocSHA256 = resp.Header.Get("X-Openapi-Doc-Sha256")
		out.CapturedAt = resp.Header.Get("X-Openapi-Doc-Captured-At")
		out.UpdatedAt = resp.Header.Get("X-Openapi-Doc-Updated-At")
		out.ByteSize, _ = strconv.Atoi(resp.Header.Get("X-Openapi-Doc-Byte-Size"))
		out.Truncated = resp.Header.Get("X-Openapi-Doc-Truncated") == "1"
		return true
	})
	if err != nil {
		return out, err
	}
	var document map[string]any
	if err = json.Unmarshal(raw, &document); err != nil {
		return out, err
	}
	if _, rawDocument := document["openapi"]; rawDocument {
		// GET serves the captured OpenAPI body unchanged. Identity and digest
		// come from server metadata, never inferred from requested selectors.
		out.Doc = document
		return out, nil
	}
	// Accept the historical wrapped response used by alternate API versions.
	// Callers still reject an incomplete identity or capture source.
	err = json.Unmarshal(raw, &out)
	return out, err
}

// GetAppsDeploymentRoutePolicySnapshot returns the gateway edge-rule policy
// captured with one deployment's first live transition. Missing snapshots for
// older deployments are reported as 404 and remain unknown to route reports.
func (c *Client) GetAppsDeploymentRoutePolicySnapshot(ctx context.Context, slug, deployment string) (DeploymentRoutePolicySnapshotResponse, error) {
	var out DeploymentRoutePolicySnapshotResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"/deployments/"+deployment+"/route-policy", nil, &out)
}

// PatchAppsDeploymentOpenAPIDoc manually uploads (or overwrites) the
// OpenAPI document for a deployment. Body is the raw OpenAPI
// document — the server validates shape against Draft 2020-12 +
// OpenAPI 3.1 schema (vendored jsonschema v6.0.2) before persisting.
// Source must be the closed enum value "manual_upload". Returns 413
// if the doc exceeds Plan.OpenAPIDocMaxBytes() and 402 if the
// per-account Plan.OpenAPIDocsPerAccount() cap has been reached.
func (c *Client) PatchAppsDeploymentOpenAPIDoc(ctx context.Context, slug, deployment string, doc map[string]any, source string) (OpenAPIDocResponse, error) {
	body := map[string]any{"doc": doc, "source": source}
	var out OpenAPIDocResponse
	return out, c.do(ctx, "PATCH", "/v1/apps/"+slug+"/deployments/"+deployment+"/openapi", body, &out)
}

// DeleteAppsDeploymentOpenAPIDoc wipes the captured OpenAPI doc for
// a deployment. The next cold boot of the deployment re-captures a
// fresh body (the probe always runs). 402 on Free plan; 404 when
// the deployment has no captured doc or is owned by a different
// account.
func (c *Client) DeleteAppsDeploymentOpenAPIDoc(ctx context.Context, slug, deployment string) error {
	return c.do(ctx, "DELETE", "/v1/apps/"+slug+"/deployments/"+deployment+"/openapi", nil, nil)
}

// GetAppOpenAPI returns the imported or auto-generated OpenAPI
// document for an app (issue #975 item #2 / ADR-126). The source
// query param selects between the customer's imported doc verbatim
// (`manual_import`, default) and the platform-merged spec
// (`auto` — imported doc ∪ observed routes ∪ existing edge rules).
// The body is the raw OpenAPI document; provenance lives in the
// X-OpenAPI-Doc-Source response header. Limits are abuse-surface
// (every plan including Free), per-account row cap is
// Plan.OpenAPIImportsPerAccount.
func (c *Client) GetAppOpenAPI(ctx context.Context, slug, source string) ([]byte, error) {
	q := url.Values{}
	if source != "" {
		q.Set("source", source)
	}
	u := "/v1/apps/" + slug + "/openapi"
	if encoded := q.Encode(); encoded != "" {
		u += "?" + encoded
	}
	var body []byte
	if err := c.doBytes(ctx, "GET", u, nil, &body); err != nil {
		return nil, err
	}
	return body, nil
}

// PreviewAppOpenAPIPolicy returns the read-only declared-vs-observed route
// diff for an app, including the edge rules matching each route. It never
// mutates the imported document or policy state; ObservedAvailable is false
// when the gatewayd route bridge is unavailable.
func (c *Client) PreviewAppOpenAPIPolicy(ctx context.Context, slug string) (AppOpenAPIPolicyPreviewResponse, error) {
	var out AppOpenAPIPolicyPreviewResponse
	err := c.do(ctx, "GET", "/v1/apps/"+slug+"/openapi/preview", nil, &out)
	return out, err
}

// DiffAppOpenAPIContract returns the production contract diff that the
// feature-flagged promotion gate would evaluate. It is read-only and uses
// apps:read; scope defaults to prod when empty.
func (c *Client) DiffAppOpenAPIContract(ctx context.Context, slug, scope string) (OpenAPIContractDiffResponse, error) {
	q := url.Values{}
	if scope != "" {
		q.Set("scope", scope)
	}
	u := "/v1/apps/" + slug + "/openapi/diff"
	if encoded := q.Encode(); encoded != "" {
		u += "?" + encoded
	}
	var out OpenAPIContractDiffResponse
	err := c.do(ctx, "GET", u, nil, &out)
	return out, err
}

// ImportAppOpenAPI uploads (or overwrites) the customer's OpenAPI
// document for an app. Body is the raw OpenAPI document; the
// server validates shape (Draft 2020-12 + OpenAPI 3.1 schema) +
// enforces size + endpoint caps before persisting. Returns the
// stored row metadata (uuid + source + version + counts +
// timestamps). 413 if the doc exceeds Plan.OpenAPIImportMaxDocBytes
// (state constant 256 KiB), 422 on validation / endpoint-cap
// failure, 403 on per-account quota.
//
// Wire format is the raw OpenAPI doc (no envelope) — the apid
// handler reads r.Body bytes verbatim and feeds them to
// openapiimport.ValidateImport. Wrapping in {"doc":...} would
// fail the meta-schema compile because the top-level shape
// would no longer be the OAI doc itself.
func (c *Client) ImportAppOpenAPI(ctx context.Context, slug string, doc map[string]any) (AppOpenAPIImportResponse, error) {
	var out AppOpenAPIImportResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+slug+"/openapi", doc, &out)
}

// DryRunAppOpenAPI previews edge-rule suggestions for a candidate
// OpenAPI doc without persisting it. Same body shape as the import
// endpoint (raw OpenAPI document); returns one EdgeRuleSuggestion
// per (path, method) pair NOT already covered by an existing
// validate edge rule. Empty array when the doc is fully covered.
// Read-only — no pg_notify, no audit emit, no MFA requirement.
//
// Wire format mirrors ImportAppOpenAPI: raw OpenAPI doc, no
// envelope.
func (c *Client) DryRunAppOpenAPI(ctx context.Context, slug string, doc map[string]any) (AppOpenAPIImportDryRunResponse, error) {
	var out AppOpenAPIImportDryRunResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+slug+"/openapi/dry-run", doc, &out)
}

// ApplyAppOpenAPIPolicy plans or applies validation edge rules derived from
// the persisted app-level OpenAPI document. Call with Confirm=false first;
// the returned PreviewSHA256 is an approval token for a subsequent
// Confirm=true call. A stale token is rejected so concurrent policy changes
// cannot be accidentally overwritten. MatchHost is optional and defaults to
// the app's platform hostname.
func (c *Client) ApplyAppOpenAPIPolicy(ctx context.Context, slug string, req ApplyAppOpenAPIPolicyRequest) (AppOpenAPIPolicyApplyResponse, error) {
	var out AppOpenAPIPolicyApplyResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+slug+"/openapi/apply", req, &out)
}

// DeleteAppOpenAPI wipes the imported OpenAPI document for an app.
// Idempotent: returns 204 even if no row existed. Emits
// app.openapi_import.deleted audit + pg_notify on
// NotifyAppOpenAPIDocChanged so the auto-gen cache flushes.
func (c *Client) DeleteAppOpenAPI(ctx context.Context, slug string) error {
	return c.do(ctx, "DELETE", "/v1/apps/"+slug+"/openapi", nil, nil)
}

// ListAppDebugRequests returns the recent per-app request-telemetry
// rows (status, latency_ms, route, deployment_id, trace_id,
// received_at) for slug (ADR-127 / PR-A). The endpoint is the
// read-side of the production-debugger data plane; the write-side
// (gateway publisher → apid gRPC IncrementRequestTelemetry →
// sqlc INSERT) lands in PR-B.
//
// since is a duration or 'Nd' alias (e.g. "30m", "24h", "3d") and
// is clamped server-side to the plan's DebugTelemetryRetentionDays
// (Free=off / 402; Hobby=3d; Pro=7d; Scale=14d). Empty falls
// back to the server's default (24h). The response envelope's
// `since` echoes the effective window applied, so a customer who
// asks for 30d on Hobby gets 3d back with the same payload. Cursor
// pagination is available through ListAppDebugRequestsWithOptions;
// NextCursor is opaque and Complete marks the end of the retained window.
//
// 402 when the plan gates the feature (DebugTelemetryEnabled=false);
// 404 when the app is owned by a different account (IDOR-safe
// byte-identical-404).
func (c *Client) ListAppDebugRequests(ctx context.Context, slug, since string) (DebugTelemetryListResponse, error) {
	return c.ListAppDebugRequestsWithOptions(ctx, slug, DebugTelemetryListOptions{Since: since})
}

// ListAppDebugRequestsWithOptions is the filtered and cursor-paginated form
// of ListAppDebugRequests. All filters, the cursor, and the limit are sent to
// the API so filtering and pagination happen before rows are read from the
// database.
func (c *Client) ListAppDebugRequestsWithOptions(ctx context.Context, slug string, opts DebugTelemetryListOptions) (DebugTelemetryListResponse, error) {
	var out DebugTelemetryListResponse
	path := "/v1/apps/" + slug + "/debug/requests"
	q := url.Values{}
	if opts.Since != "" {
		q.Set("since", opts.Since)
	}
	if opts.From != "" {
		q.Set("from", opts.From)
	}
	if opts.Until != "" {
		q.Set("until", opts.Until)
	}
	if opts.Method != "" {
		q.Set("method", opts.Method)
	}
	if opts.MinStatus != 0 {
		q.Set("min_status", strconv.Itoa(opts.MinStatus))
	}
	if opts.Route != "" {
		q.Set("route", opts.Route)
	}
	if opts.ExactRoute {
		q.Set("exact_route", "true")
	}
	if opts.WarmOnly {
		q.Set("warm_only", "true")
	}
	if opts.DeploymentID != "" {
		q.Set("deployment_id", opts.DeploymentID)
	}
	if opts.Status != 0 {
		q.Set("status", strconv.Itoa(opts.Status))
	}
	if opts.ColdBoot != nil {
		q.Set("cold_boot", strconv.FormatBool(*opts.ColdBoot))
	}
	if opts.ConsumerID != "" {
		q.Set("consumer_id", opts.ConsumerID)
	}
	if opts.MinLatencyMS != 0 {
		q.Set("min_latency_ms", strconv.Itoa(opts.MinLatencyMS))
	}
	if opts.Cursor != "" {
		q.Set("cursor", opts.Cursor)
	}
	if opts.Limit > 0 {
		q.Set("limit", strconv.Itoa(opts.Limit))
	}
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// ListAppDebugRequestsAll walks the request telemetry cursor until the
// server reports Complete. The initial filters are preserved; subsequent
// calls feed the opaque NextCursor back unchanged. A caller can cancel ctx
// between pages and receives the rows accumulated so far.
func (c *Client) ListAppDebugRequestsAll(ctx context.Context, slug string, opts DebugTelemetryListOptions) ([]DebugTelemetryRequestItem, error) {
	if opts.Limit == 0 {
		opts.Limit = 200
	}
	var out []DebugTelemetryRequestItem
	for {
		page, err := c.ListAppDebugRequestsWithOptions(ctx, slug, opts)
		if err != nil {
			return out, err
		}
		out = append(out, page.Requests...)
		if page.Complete || page.NextCursor == "" {
			return out, nil
		}
		if page.NextCursor == opts.Cursor {
			return out, fmt.Errorf("debug requests cursor did not advance")
		}
		opts.Cursor = page.NextCursor
		if err := ctx.Err(); err != nil {
			return out, err
		}
	}
}

// ExportAppDebugRequests downloads a bounded, metadata-only request-log
// artifact for an app. The default server format is NDJSON; callers may set
// Format to "csv" for spreadsheet/support workflows. Since and Route have the
// same retention-clamped semantics as ListAppDebugRequestsWithOptions, and
// Limit is capped by the server at 10,000 rows. Request bodies, headers, and
// raw span attributes are never included.
func (c *Client) ExportAppDebugRequests(ctx context.Context, slug string, opts DebugTelemetryExportOptions) ([]byte, error) {
	export, err := c.ExportAppDebugRequestsWithInfo(ctx, slug, opts)
	return export.Data, err
}

// DebugTelemetryExport is a downloaded export with what the server applied:
// the effective window, whether plan retention clamped it, and whether the
// row limit cut it short. It is assembled from the response headers, not a
// wire schema.
type DebugTelemetryExport struct {
	Data             []byte
	Window           string
	RetentionClamped bool
	Truncated        bool
}

// ExportAppDebugRequestsWithInfo is ExportAppDebugRequests with the window
// the server applied and whether the row limit cut the export short.
func (c *Client) ExportAppDebugRequestsWithInfo(ctx context.Context, slug string, opts DebugTelemetryExportOptions) (DebugTelemetryExport, error) {
	path := "/v1/apps/" + slug + "/debug/requests/export"
	q := url.Values{}
	if opts.Since != "" {
		q.Set("since", opts.Since)
	}
	if opts.From != "" {
		q.Set("from", opts.From)
	}
	if opts.Until != "" {
		q.Set("until", opts.Until)
	}
	if opts.Method != "" {
		q.Set("method", opts.Method)
	}
	if opts.MinStatus != 0 {
		q.Set("min_status", strconv.Itoa(opts.MinStatus))
	}
	if opts.Route != "" {
		q.Set("route", opts.Route)
	}
	if opts.ExactRoute {
		q.Set("exact_route", "true")
	}
	if opts.WarmOnly {
		q.Set("warm_only", "true")
	}
	if opts.Format != "" {
		q.Set("format", opts.Format)
	}
	if opts.Limit > 0 {
		q.Set("limit", strconv.Itoa(opts.Limit))
	}
	if opts.DeploymentID != "" {
		q.Set("deployment_id", opts.DeploymentID)
	}
	if opts.Status != 0 {
		q.Set("status", strconv.Itoa(opts.Status))
	}
	if opts.ColdBoot != nil {
		q.Set("cold_boot", strconv.FormatBool(*opts.ColdBoot))
	}
	if opts.ConsumerID != "" {
		q.Set("consumer_id", opts.ConsumerID)
	}
	if opts.MinLatencyMS > 0 {
		q.Set("min_latency_ms", strconv.Itoa(opts.MinLatencyMS))
	}
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}
	var out DebugTelemetryExport
	header, err := c.doBytesWithHeader(ctx, http.MethodGet, path, nil, &out.Data)
	if err != nil {
		return out, err
	}
	out.Window = header.Get("X-Faas-Request-Log-Window")
	out.RetentionClamped, _ = strconv.ParseBool(header.Get("X-Faas-Request-Log-Retention-Clamped"))
	out.Truncated, _ = strconv.ParseBool(header.Get("X-Faas-Request-Log-Truncated"))
	return out, nil
}

// GetAppDebugCoverage returns observed debugger signal coverage for one app.
// The response distinguishes collapsed telemetry rows from represented
// requests and reports percentages only for signals attached to persisted
// rows; it never invents a denominator for requests dropped before storage.
func (c *Client) GetAppDebugCoverage(ctx context.Context, slug, since string) (DebugCoverageResponse, error) {
	var out DebugCoverageResponse
	path := "/v1/apps/" + slug + "/debug/coverage"
	if since != "" {
		path += "?since=" + url.QueryEscape(since)
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// GetAppDebugDependencyLatency returns bounded historical dependency
// percentiles, error rates, and a split-window regression signal. The server
// clamps since to the plan's debugger retention and never returns raw span
// attributes or destinations.
func (c *Client) GetAppDebugDependencyLatency(ctx context.Context, slug, since string) (DebugDependencyLatencyResponse, error) {
	var out DebugDependencyLatencyResponse
	path := "/v1/apps/" + slug + "/debug/dependencies"
	if since != "" {
		path += "?since=" + url.QueryEscape(since)
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// GetAppDebugCriticalPaths returns bounded historical critical-path
// aggregates and a split-window regression signal. The server clamps since
// to debugger retention and returns only redacted span identities.
func (c *Client) GetAppDebugCriticalPaths(ctx context.Context, slug, since string) (DebugCriticalPathHistoryResponse, error) {
	var out DebugCriticalPathHistoryResponse
	path := "/v1/apps/" + slug + "/debug/critical-paths"
	if since != "" {
		path += "?since=" + url.QueryEscape(since)
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// GetAppDebugRunning returns the observed scheduler explanations for why an
// app remains resident. The response includes the newest causes, current
// floor/idle configuration, and bounded history. It reports observations only
// and never estimates a hypothetical saving.
func (c *Client) GetAppDebugRunning(ctx context.Context, slug, since string) (DebugRunningResponse, error) {
	var out DebugRunningResponse
	path := "/v1/apps/" + slug + "/debug/running"
	q := url.Values{}
	if since != "" {
		q.Set("since", since)
	}
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// GetAppDebugRollout explains why the app's newest canary rollout was
// rolled back or is held, with the routes and requests behind the decision.
// deploymentID selects a specific deployment; empty picks the newest rollout.
func (c *Client) GetAppDebugRollout(ctx context.Context, slug, deploymentID string) (DebugRolloutExplanation, error) {
	var out DebugRolloutExplanation
	path := "/v1/apps/" + slug + "/debug/rollout"
	if deploymentID != "" {
		path += "?deployment_id=" + url.QueryEscape(deploymentID)
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// GetAppDebugStatus summarizes the app's health, release, open regressions,
// and recent failures over since (default 1h).
func (c *Client) GetAppDebugStatus(ctx context.Context, slug, since string) (DebugStatusResponse, error) {
	var out DebugStatusResponse
	path := "/v1/apps/" + slug + "/debug/status"
	if since != "" {
		path += "?since=" + url.QueryEscape(since)
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// GetAppDebugRunningWithLimit is the bounded-history form of
// GetAppDebugRunning. Limit is sent only when positive so the API default is
// preserved for callers that do not need a custom history size.
func (c *Client) GetAppDebugRunningWithLimit(ctx context.Context, slug, since string, limit int) (DebugRunningResponse, error) {
	var out DebugRunningResponse
	path := "/v1/apps/" + slug + "/debug/running"
	q := url.Values{}
	if since != "" {
		q.Set("since", since)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// GetAppDebugRequest returns one request-telemetry row by id. The
// server scopes the lookup to the app resolved from slug, so a request
// id from another app is indistinguishable from a missing request.
func (c *Client) GetAppDebugRequest(ctx context.Context, slug, reqID string) (DebugTelemetryRequestItem, error) {
	var out DebugTelemetryRequestItem
	path := "/v1/apps/" + url.PathEscape(slug) + "/debug/requests/" + url.PathEscape(reqID)
	return out, c.do(ctx, "GET", path, nil, &out)
}

// GetAppDebugRequestEvidence returns bounded, redacted span evidence and a
// deterministic explanation for one request telemetry row.
func (c *Client) GetAppDebugRequestEvidence(ctx context.Context, slug, reqID string) (DebugRequestEvidenceResponse, error) {
	var out DebugRequestEvidenceResponse
	path := "/v1/apps/" + url.PathEscape(slug) + "/debug/requests/" + url.PathEscape(reqID) + "/evidence"
	return out, c.do(ctx, "GET", path, nil, &out)
}

// GetAccountTrace returns the durable tenant-scoped trace correlation view.
// The server joins retained debugger and HTTP access-log evidence with queue
// invocation lifecycle rows so callers do not fan out across the account.
func (c *Client) GetAccountTrace(ctx context.Context, traceID string) (AccountTraceLookupResponse, error) {
	return c.GetAccountTraceWithLimit(ctx, traceID, 0)
}

// GetAccountTraceWithLimit is the bounded form used by callers that need to
// choose how much per-trace evidence to display. Zero preserves the API default.
func (c *Client) GetAccountTraceWithLimit(ctx context.Context, traceID string, limit int) (AccountTraceLookupResponse, error) {
	var out AccountTraceLookupResponse
	path := "/v1/account/traces/" + url.PathEscape(traceID)
	if limit > 0 {
		path += "?limit=" + strconv.Itoa(limit)
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// ListAppDebugRegressions returns the active regression
// observations for an app (ADR-127 / PR-B). Ordered by
// regression_factor DESC, last_detected_at DESC (worst first).
// `since` is clamped server-side to the plan's
// DebugTelemetryRetentionDays.
//
// 402 when the plan gates the feature (DebugTelemetryEnabled=false).
func (c *Client) ListAppDebugRegressions(ctx context.Context, slug, since string) (DebugRegressionsResponse, error) {
	var out DebugRegressionsResponse
	path := "/v1/apps/" + slug + "/debug/regressions"
	if since != "" {
		path += "?since=" + url.QueryEscape(since)
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// UpdateAppDebugRegression changes the workflow state of one regression
// observation. The server validates the deployment/route pair within the
// app and keeps the operation idempotent under the SDK's normal PATCH
// request handling.
func (c *Client) UpdateAppDebugRegression(ctx context.Context, slug string, req DebugRegressionActionRequest) (DebugRegressionActionResponse, error) {
	var out DebugRegressionActionResponse
	path := "/v1/apps/" + slug + "/debug/regressions"
	return out, c.do(ctx, "PATCH", path, req, &out)
}

// PatchAppsSlugDebugRegressions is the route-shaped SDK alias required by
// the public SDK coverage gate. UpdateAppDebugRegression remains the
// descriptive helper for new callers.
func (c *Client) PatchAppsSlugDebugRegressions(ctx context.Context, slug string, req DebugRegressionActionRequest) (DebugRegressionActionResponse, error) {
	return c.UpdateAppDebugRegression(ctx, slug, req)
}

// CompareAppDebugDeployments compares two deployments' per-route
// latency distributions in a shared window (ADR-127 / PR-B).
// `route` is optional (empty = all routes). `until` is optional
// (empty = now). The response shape is stable across the dashboard
// / API / CLI surfaces.
func (c *Client) CompareAppDebugDeployments(ctx context.Context, slug, source, mirror, route, since, until string) (DebugCompareResponse, error) {
	return c.CompareAppDebugDeploymentWindows(ctx, slug, DebugCompareRequest{
		Source: source,
		Mirror: mirror,
		Route:  route,
		Since:  since,
		Until:  until,
	})
}

// CompareAppDebugDeploymentWindows reads a shared window or two cutover windows.
func (c *Client) CompareAppDebugDeploymentWindows(ctx context.Context, slug string, body DebugCompareRequest) (DebugCompareResponse, error) {
	var out DebugCompareResponse
	path := "/v1/apps/" + url.PathEscape(slug) + "/debug/compare"
	return out, c.do(ctx, "POST", path, body, &out)
}

// ReplayAppDebugRequest queues a retained request for execution through its
// enabled mirror rule (ADR-127). The returned mirror invocation ID can be
// used to poll the invocation and its comparison result.
func (c *Client) ReplayAppDebugRequest(ctx context.Context, slug, reqID string) (DebugReplayResponse, error) {
	return c.ReplayAppDebugRequestWithTarget(ctx, slug, reqID, "")
}

// ReplayAppDebugRequestWithTarget queues a retained request through an
// explicitly selected enabled mirror rule. An empty mirrorDeploymentID keeps
// the default behavior of selecting the first enabled rule for the serving
// deployment.
func (c *Client) ReplayAppDebugRequestWithTarget(ctx context.Context, slug, reqID, mirrorDeploymentID string) (DebugReplayResponse, error) {
	var out DebugReplayResponse
	path := "/v1/apps/" + url.PathEscape(slug) + "/debug/requests/" + url.PathEscape(reqID) + "/replay"
	var body any
	if strings.TrimSpace(mirrorDeploymentID) != "" {
		body = DebugReplayRequest{MirrorDeploymentID: strings.TrimSpace(mirrorDeploymentID)}
	}
	return out, c.do(ctx, "POST", path, body, &out)
}

// --- Traffic mirroring (issue #72 / ADR-125 PR-A2) ---------------------
//
// Six thin wrappers over the /v1/apps/{slug}/mirrors CRUD surface.
// Method names follow the auto-derived convention cmd/sdk-coverage
// enforces (Verb + PascalCase(path-with-placeholders-stripped)) so
// the wire + SDK name surface stays in lockstep. All methods thread
// the authed client's bearer token through c.do so the server-side
// auth chain is identical to a hand-rolled HTTP call.

// PostAppsSlugMirrors creates a mirror rule on an app. The body is
// the canonical CreateMirrorRuleRequest; the server returns the
// stored MirrorRuleResponse (with id, always_stripped_headers
// manifest, and the CreatedAt/UpdatedAt stamps).
func (c *Client) PostAppsSlugMirrors(ctx context.Context, slug string, req CreateMirrorRuleRequest) (MirrorRuleResponse, error) {
	var out MirrorRuleResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+slug+"/mirrors", req, &out)
}

// GetAppsSlugMirrors returns every rule on the app (enabled or
// not). At most Limits.MirrorTargetsPerApp rows so no cursor is
// needed in A2 (1-3 rows).
func (c *Client) GetAppsSlugMirrors(ctx context.Context, slug string) (MirrorRuleListResponse, error) {
	var out MirrorRuleListResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"/mirrors", nil, &out)
}

// GetAppsSlugMirrorsId loads one rule by id. The server enforces
// the IDOR posture (silent 404 on cross-account); the SDK does not
// translate — the caller sees the raw 404.
func (c *Client) GetAppsSlugMirrorsId(ctx context.Context, slug, id string) (MirrorRuleResponse, error) {
	var out MirrorRuleResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"/mirrors/"+id, nil, &out)
}

// PatchAppsSlugMirrorsId applies a partial update. The pointer
// fields on UpdateMirrorRuleRequest let the caller distinguish
// "absent" from "set to zero" — Percent=0 is legal (disable without
// removing) and distinct from omitting the field.
func (c *Client) PatchAppsSlugMirrorsId(ctx context.Context, slug, id string, req UpdateMirrorRuleRequest) (MirrorRuleResponse, error) {
	var out MirrorRuleResponse
	return out, c.do(ctx, "PATCH", "/v1/apps/"+slug+"/mirrors/"+id, req, &out)
}

// DeleteAppsSlugMirrorsId removes the rule. The server returns 204;
// downstream mirror_invocation_results rows cascade via FK ON
// DELETE CASCADE (migration 00384_mirror_rules.sql).
func (c *Client) DeleteAppsSlugMirrorsId(ctx context.Context, slug, id string) error {
	return c.do(ctx, "DELETE", "/v1/apps/"+slug+"/mirrors/"+id, nil, nil)
}

// GetAppsSlugMirrorsIdSummary returns the aggregate drift counts
// over the requested window. windowStr must be one of "1h" / "24h"
// / "7d"; the server returns 422 invalid_mirror_window on anything
// else.
func (c *Client) GetAppsSlugMirrorsIdSummary(ctx context.Context, slug, id, windowStr string) (MirrorSummaryResponse, error) {
	var out MirrorSummaryResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"/mirrors/"+id+"/summary?window="+windowStr, nil, &out)
}

// PostAppsSlugMirrorsIdReplay queues an explicitly sanitized historical
// request corpus against one mirror rule.
func (c *Client) PostAppsSlugMirrorsIdReplay(ctx context.Context, slug, id string, req MirrorReplayBatchRequest) (MirrorReplayBatchResponse, error) {
	var out MirrorReplayBatchResponse
	return out, c.do(ctx, "POST", "/v1/apps/"+slug+"/mirrors/"+id+"/replay", req, &out)
}

// --- CORS presets (issue #975 item #4 / ADR-129) -------------------------
//
// Customer-owned, named, reusable CORS configurations. The data
// model shipped in PR-A (migration 00304_cors_presets.sql); the
// write surface lands in PR-B. A preset is wired into a kind=cors
// edge rule via EdgeRuleCORSAction.cors_preset_id; the gateway
// merge happens at compile time (state.MergeCorsPresetIntoRule).
//
// Plan gates: Free → 402 plan_cors_preset_not_allowed (the cap
// is 0); Hobby/Pro/Scale → 403 plan_cors_preset_quota_reached
// at the per-account / per-app quota. The wire-level codes are
// surfaced verbatim on *api.Problem; the SDK does not retry.

// ListCorsPresets returns every cors_presets row the caller's
// account owns (account-wide + every app-scoped row). The
// optional appID argument scopes the listing to a single app's
// presets; empty = union of account-wide + every app-scoped
// row. No pagination (the per-account quota caps the row count).
func (c *Client) ListCorsPresets(ctx context.Context, appID string) (CorsPresetListResponse, error) {
	var out CorsPresetListResponse
	path := "/v1/cors-presets"
	if appID != "" {
		path += "?app_id=" + url.QueryEscape(appID)
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// CreateCorsPreset attaches a new cors_presets row to the
// caller's account. AppID is *string on the wire (nil =
// account-wide, non-nil = app-scoped); the SDK takes the
// pointer verbatim so JSON null can be distinguished from an
// omitted field.
//
// Pre-loadApp gates fire in this order: 402
// plan_cors_preset_not_allowed on the Free-tier cap-0 → 422
// cors_preset_invalid on body shape → 404 on a cross-tenant
// app_id → 402 plan_cors_preset_quota_reached on the cap → 409
// cors_preset_name_conflict on duplicate
// (account_id, COALESCE(app_id, '00..00'), name).
func (c *Client) CreateCorsPreset(ctx context.Context, req CreateCorsPresetRequest) (CorsPresetResponse, error) {
	var out CorsPresetResponse
	return out, c.do(ctx, "POST", "/v1/cors-presets", req, &out)
}

// GetCorsPreset fetches one cors_presets row by id. IDOR-safe:
// a foreign account's id collapses to 404, not 403 — same
// convention as GetEdgeRule and GetAlertRule.
func (c *Client) GetCorsPreset(ctx context.Context, id string) (CorsPresetResponse, error) {
	var out CorsPresetResponse
	return out, c.do(ctx, "GET", "/v1/cors-presets/"+id, nil, &out)
}

// UpdateCorsPreset applies a partial update (nil-skip
// convention). At-least-one-field is enforced server-side;
// an empty PATCH body returns 422
// cors_preset_update_requires_field. AppID is **string
// tri-state: outer nil = "do not touch", inner nil = "set to
// NULL (account-wide)", inner non-nil = "set to UUID
// (app-scoped)" — the wire-format is the same as the create
// shape so the SDK passes the value through verbatim.
//
// The pgstore trigger fires pg_notify('cors_preset_changed',
// account_id) AFTER the UPDATE commits; gatewayd-internal
// reloads the affected account's preset overlay (ADR-129 D4).
func (c *Client) UpdateCorsPreset(ctx context.Context, id string, req UpdateCorsPresetRequest) (CorsPresetResponse, error) {
	var out CorsPresetResponse
	return out, c.do(ctx, "PATCH", "/v1/cors-presets/"+id, req, &out)
}

// DeleteCorsPreset removes the cors_presets row. The FK ON
// DELETE SET NULL on edge_rules.cors_preset_id clears every
// referencing rule's FK atomically with the preset's deletion;
// the gatewayd-internal compile path fails closed
// (MergeCorsPresetIntoRule returns ErrNotFound) until the
// customer wires a new preset or inlines fallback values.
// Returns nil on 204.
func (c *Client) DeleteCorsPreset(ctx context.Context, id string) error {
	return c.do(ctx, "DELETE", "/v1/cors-presets/"+id, nil, nil)
}

// RunWorkflow (ADR-081) triggers a new workflow execution run for an app.
func (c *Client) RunWorkflow(ctx context.Context, slug, workflowName string, input json.RawMessage) (WorkflowRunResponse, error) {
	return c.RunWorkflowWithIdempotencyKey(ctx, slug, workflowName, input, "")
}

// RunWorkflowWithIdempotencyKey starts a durable run with a caller-stable key.
// Reuse the same key after an uncertain response; a different input with that
// key returns a conflict. An empty key uses the SDK's per-request default.
func (c *Client) RunWorkflowWithIdempotencyKey(ctx context.Context, slug, workflowName string, input json.RawMessage, idempotencyKey string) (WorkflowRunResponse, error) {
	return c.RunWorkflowInEnvironment(ctx, slug, workflowName, "", input, idempotencyKey)
}

// RunWorkflowInEnvironment starts the run on a project environment's live
// deployment, with that stage's own stored workflows; "" is production
// (ADR-20261104120000).
func (c *Client) RunWorkflowInEnvironment(ctx context.Context, slug, workflowName, environment string, input json.RawMessage, idempotencyKey string) (WorkflowRunResponse, error) {
	var resp WorkflowRunResponse
	path := fmt.Sprintf("/v1/apps/%s/workflows/%s/runs", slug, workflowName)
	err := c.doWithIdempotencyKey(ctx, "POST", inStoredWorkflowEnvironment(path, environment), input, &resp, idempotencyKey)
	return resp, err
}

// LookupWorkflowRunStart reads the retained run ID for a pipeline tool's original start key.
func (c *Client) LookupWorkflowRunStart(ctx context.Context, slug, workflowName, key string) (WorkflowRunStartLookupResponse, error) {
	var resp WorkflowRunStartLookupResponse
	path := "/v1/apps/" + url.PathEscape(slug) + "/workflows/run-starts/" + url.PathEscape(workflowName)
	err := c.doWithHeaders(ctx, "GET", path, nil, &resp, http.Header{"Idempotency-Key": {key}})
	return resp, err
}

// ListWorkflowRuns (ADR-081) lists workflow runs for an app.
func (c *Client) ListWorkflowRuns(ctx context.Context, slug string, limit, offset int, status string) (ListWorkflowRunsResponse, error) {
	return c.ListWorkflowRunsWithOptions(ctx, slug, WorkflowRunListOptions{
		Limit: limit, Offset: offset, Status: status,
	})
}

// ListWorkflowRunsWithOptions lists workflow runs for an app with optional filters.
func (c *Client) ListWorkflowRunsWithOptions(ctx context.Context, slug string, opts WorkflowRunListOptions) (ListWorkflowRunsResponse, error) {
	var resp ListWorkflowRunsResponse
	query := url.Values{}
	query.Set("limit", strconv.Itoa(opts.Limit))
	query.Set("offset", strconv.Itoa(opts.Offset))
	if opts.Status != "" {
		query.Set("status", opts.Status)
	}
	if opts.WorkflowName != "" {
		query.Set("workflow_name", opts.WorkflowName)
	}
	if opts.CreatedAfter != nil {
		query.Set("created_after", opts.CreatedAfter.UTC().Format(time.RFC3339Nano))
	}
	if opts.CreatedBefore != nil {
		query.Set("created_before", opts.CreatedBefore.UTC().Format(time.RFC3339Nano))
	}
	path := fmt.Sprintf("/v1/apps/%s/workflows/runs?%s", slug, query.Encode())
	err := c.do(ctx, "GET", path, nil, &resp)
	return resp, err
}

// GetWorkflowRun (ADR-081) retrieves the state of a workflow run.
func (c *Client) GetWorkflowRun(ctx context.Context, runID string) (WorkflowRunResponse, error) {
	var resp WorkflowRunResponse
	err := c.do(ctx, "GET", "/v1/workflows/runs/"+runID, nil, &resp)
	return resp, err
}

// ListWorkflowSteps (ADR-081) lists step records for a workflow run.
func (c *Client) ListWorkflowSteps(ctx context.Context, runID string) (ListWorkflowStepsResponse, error) {
	var resp ListWorkflowStepsResponse
	err := c.do(ctx, "GET", "/v1/workflows/runs/"+url.PathEscape(runID)+"/steps", nil, &resp)
	return resp, err
}

// ListWorkflowStepAttempts lists executor attempts for one step in a run.
func (c *Client) ListWorkflowStepAttempts(ctx context.Context, runID, stepName string) (ListWorkflowStepAttemptsResponse, error) {
	var resp ListWorkflowStepAttemptsResponse
	path := "/v1/workflows/runs/" + url.PathEscape(runID) + "/steps/" + url.PathEscape(stepName) + "/attempts"
	err := c.do(ctx, "GET", path, nil, &resp)
	return resp, err
}

// ListWorkflowCallbacks lists stable handles for the run's callback waits.
func (c *Client) ListWorkflowCallbacks(ctx context.Context, runID string) (ListWorkflowCallbacksResponse, error) {
	var out ListWorkflowCallbacksResponse
	return out, c.do(ctx, "GET", "/v1/workflows/runs/"+url.PathEscape(runID)+"/callbacks", nil, &out)
}

// CompleteWorkflowCallback supplies the JSON value for an authenticated callback wait.
func (c *Client) CompleteWorkflowCallback(ctx context.Context, runID, callbackID string, payload json.RawMessage) (CompleteWorkflowCallbackResponse, error) {
	var out CompleteWorkflowCallbackResponse
	path := "/v1/workflows/runs/" + url.PathEscape(runID) + "/callbacks/" + url.PathEscape(callbackID)
	return out, c.do(ctx, "POST", path, payload, &out)
}

// PutWorkflowCallbackWebhookBinding binds a verified Stripe object event to a callback wait.
func (c *Client) PutWorkflowCallbackWebhookBinding(ctx context.Context, runID, callbackID string, req CreateWorkflowCallbackWebhookBindingRequest) (WorkflowCallbackWebhookBindingResponse, error) {
	var out WorkflowCallbackWebhookBindingResponse
	path := "/v1/workflows/runs/" + url.PathEscape(runID) + "/callbacks/" + url.PathEscape(callbackID) + "/webhook-binding"
	return out, c.do(ctx, "PUT", path, req, &out)
}

// GetWorkflowCallbackWebhookBinding reads the callback's verified webhook binding.
func (c *Client) GetWorkflowCallbackWebhookBinding(ctx context.Context, runID, callbackID string) (WorkflowCallbackWebhookBindingResponse, error) {
	var out WorkflowCallbackWebhookBindingResponse
	path := "/v1/workflows/runs/" + url.PathEscape(runID) + "/callbacks/" + url.PathEscape(callbackID) + "/webhook-binding"
	return out, c.do(ctx, "GET", path, nil, &out)
}

// DeleteWorkflowCallbackWebhookBinding restores ordinary delivery for later matching events.
func (c *Client) DeleteWorkflowCallbackWebhookBinding(ctx context.Context, runID, callbackID string) error {
	path := "/v1/workflows/runs/" + url.PathEscape(runID) + "/callbacks/" + url.PathEscape(callbackID) + "/webhook-binding"
	return c.do(ctx, "DELETE", path, nil, nil)
}

// SendWorkflowEvent (ADR-081) injects an external event into a workflow run.
func (c *Client) SendWorkflowEvent(ctx context.Context, runID, eventName string, payload json.RawMessage) (InjectWorkflowEventResponse, error) {
	var resp InjectWorkflowEventResponse
	req := InjectWorkflowEventRequest{EventName: eventName, Payload: payload}
	err := c.do(ctx, "POST", "/v1/workflows/runs/"+runID+"/events", req, &resp)
	return resp, err
}

// ListPlatformTenantSelfWorkflowCallbacks lists callback waits for a run owned
// by the authenticated platform tenant.
func (c *Client) ListPlatformTenantSelfWorkflowCallbacks(ctx context.Context, runID string) (ListWorkflowCallbacksResponse, error) {
	var out ListWorkflowCallbacksResponse
	path := "/v1/platform-tenant-self/workflows/runs/" + url.PathEscape(runID) + "/callbacks"
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}

// CompletePlatformTenantSelfWorkflowCallback supplies the JSON value for one
// callback wait owned by the authenticated platform tenant.
func (c *Client) CompletePlatformTenantSelfWorkflowCallback(ctx context.Context, runID, callbackID string, payload json.RawMessage) (CompleteWorkflowCallbackResponse, error) {
	var out CompleteWorkflowCallbackResponse
	path := "/v1/platform-tenant-self/workflows/runs/" + url.PathEscape(runID) + "/callbacks/" + url.PathEscape(callbackID)
	return out, c.do(ctx, http.MethodPost, path, payload, &out)
}

// SendPlatformTenantSelfWorkflowEvent injects an event into a run owned by the
// authenticated platform tenant. Reuse idempotencyKey when retrying an
// uncertain request.
func (c *Client) SendPlatformTenantSelfWorkflowEvent(ctx context.Context, runID, eventName string, payload json.RawMessage, idempotencyKey string) (InjectWorkflowEventResponse, error) {
	var out InjectWorkflowEventResponse
	request := InjectWorkflowEventRequest{EventName: eventName, Payload: payload}
	path := "/v1/platform-tenant-self/workflows/runs/" + url.PathEscape(runID) + "/events"
	return out, c.doWithIdempotencyKey(ctx, http.MethodPost, path, request, &out, idempotencyKey)
}

// PublishEvent durably accepts one tenant-scoped internal event envelope.
// Matching and delivery are asynchronous consumers of the accepted event.
// PublishEventBatch returns one result per input; callers inspect each status.
func (c *Client) PublishEventBatch(ctx context.Context, req PublishEventBatchRequest) (PublishEventBatchResponse, error) {
	var resp PublishEventBatchResponse
	err := c.do(ctx, "POST", "/v1/events:publish-batch", req, &resp)
	return resp, err
}

func (c *Client) PublishEvent(ctx context.Context, req PublishEventRequest) (PublishEventResponse, error) {
	var resp PublishEventResponse
	err := c.do(ctx, "POST", "/v1/events:publish", req, &resp)
	return resp, err
}

// PreviewEvent evaluates one tenant-scoped event against enabled subscriptions
// without persisting it or waking asynchronous fanout.
func (c *Client) PreviewEvent(ctx context.Context, req PreviewEventRequest) (PreviewEventResponse, error) {
	var resp PreviewEventResponse
	err := c.do(ctx, "POST", "/v1/events:preview", req, &resp)
	return resp, err
}

// RegisterEventSchema stores an immutable version of an event contract.
func (c *Client) RegisterEventSchema(ctx context.Context, req RegisterEventSchemaRequest) (RegisterEventSchemaResponse, error) {
	var resp RegisterEventSchemaResponse
	err := c.do(ctx, "POST", "/v1/event-schemas", req, &resp)
	return resp, err
}

// ListEventSchemas returns the registered versions for a source and type.
func (c *Client) ListEventSchemas(ctx context.Context, source, typ string) ([]EventSchema, error) {
	var resp []EventSchema
	query := url.Values{"source": {source}, "type": {typ}}
	err := c.do(ctx, "GET", "/v1/event-schemas?"+query.Encode(), nil, &resp)
	return resp, err
}

// ListEventSubscriptions returns the manifest declarations currently
// reconciled for one app, in stable creation order.
func (c *Client) ListEventSubscriptions(ctx context.Context, slug string) (EventSubscriptionListResponse, error) {
	var out EventSubscriptionListResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+url.PathEscape(slug)+"/event-subscriptions", nil, &out)
}

// ListAppsSlugEventSubscriptions is the route-shaped alias used by generated
// SDK coverage and callers that prefer method names matching the REST path.
func (c *Client) ListAppsSlugEventSubscriptions(ctx context.Context, slug string) (EventSubscriptionListResponse, error) {
	return c.ListEventSubscriptions(ctx, slug)
}

// ListEventDeliveries returns the app's invocation lifecycle and terminal
// pre-invocation fanout failures. Optional filters are exact event-id/state
// matches; an event ID alone may match more than one source.
func (c *Client) ListEventDeliveries(ctx context.Context, slug, eventID, deliveryState, before string, limit int) (EventDeliveryListResponse, error) {
	return c.ListEventDeliveriesPage(ctx, slug, eventID, deliveryState, before, "", limit)
}

// ListEventDeliveriesPage returns both invocation deliveries and pre-invocation
// fanout failures. The two histories have independent cursors. It retains the
// original event-id-only filter for callers that need the broad view.
func (c *Client) ListEventDeliveriesPage(ctx context.Context, slug, eventID, deliveryState, before, fanoutBefore string, limit int) (EventDeliveryListResponse, error) {
	return c.ListEventDeliveriesPageByEventIdentity(ctx, slug, "", eventID, deliveryState, before, fanoutBefore, limit)
}

// ListEventDeliveriesPageByEventIdentity optionally narrows event deliveries
// and fanout failures by source as well as ID. The source filter requires an ID.
func (c *Client) ListEventDeliveriesPageByEventIdentity(ctx context.Context, slug, eventSource, eventID, deliveryState, before, fanoutBefore string, limit int) (EventDeliveryListResponse, error) {
	var out EventDeliveryListResponse
	q := url.Values{}
	if eventSource != "" {
		q.Set("event_source", eventSource)
	}
	if eventID != "" {
		q.Set("event_id", eventID)
	}
	if deliveryState != "" {
		q.Set("state", deliveryState)
	}
	if before != "" {
		q.Set("before", before)
	}
	if fanoutBefore != "" {
		q.Set("fanout_before", fanoutBefore)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	path := "/v1/apps/" + url.PathEscape(slug) + "/event-deliveries"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// ListAppsSlugEventDeliveries is the route-shaped alias used by generated
// SDK coverage and callers that prefer method names matching the REST path.
func (c *Client) ListAppsSlugEventDeliveries(ctx context.Context, slug, eventID, deliveryState, before string, limit int) (EventDeliveryListResponse, error) {
	return c.ListEventDeliveries(ctx, slug, eventID, deliveryState, before, limit)
}

// ListEventFanoutAttemptHistory returns the bounded recipient routing timeline
// for one exact event identity. Event source and ID are required; recipient
// and cursor filters are optional.
func (c *Client) ListEventFanoutAttemptHistory(ctx context.Context, slug, eventSource, eventID, subscriptionID, before string, limit int) (EventFanoutAttemptHistoryResponse, error) {
	var out EventFanoutAttemptHistoryResponse
	q := url.Values{"event_source": {eventSource}, "event_id": {eventID}}
	if subscriptionID != "" {
		q.Set("subscription_id", subscriptionID)
	}
	if before != "" {
		q.Set("before", before)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	path := "/v1/apps/" + url.PathEscape(slug) + "/event-deliveries/attempts?" + q.Encode()
	return out, c.do(ctx, "GET", path, nil, &out)
}

// ReplayEventFanoutFailure requeues one terminal pre-invocation recipient
// using its acceptance-time subscription snapshot. The mutation carries the
// SDK's standard Idempotency-Key.
func (c *Client) ReplayEventFanoutFailure(ctx context.Context, slug string, req ReplayEventFanoutFailureRequest) (ReplayEventFanoutFailureResponse, error) {
	var out ReplayEventFanoutFailureResponse
	path := "/v1/apps/" + url.PathEscape(slug) + "/event-deliveries:replay-fanout-failure"
	return out, c.do(ctx, "POST", path, req, &out)
}

// ReplayRetryableEventFanoutFailures requeues a bounded batch of terminal
// recipients classified as retryable. The mutation carries the SDK's standard
// Idempotency-Key.
func (c *Client) ReplayRetryableEventFanoutFailures(ctx context.Context, slug string, req ReplayRetryableEventFanoutFailuresRequest) (ReplayRetryableEventFanoutFailuresResponse, error) {
	var out ReplayRetryableEventFanoutFailuresResponse
	path := "/v1/apps/" + url.PathEscape(slug) + "/event-deliveries:replay-retryable-fanout-failures"
	return out, c.do(ctx, "POST", path, req, &out)
}

// CancelWorkflowRun (ADR-081) cancels an in-flight workflow run.
func (c *Client) CancelWorkflowRun(ctx context.Context, runID string) (WorkflowRunResponse, error) {
	var resp WorkflowRunResponse
	err := c.do(ctx, "POST", "/v1/workflows/runs/"+runID+"/cancel", nil, &resp)
	return resp, err
}

// RetryWorkflowStep retries one safe failed HTTP step inside its existing run.
func (c *Client) RetryWorkflowStep(ctx context.Context, runID, stepName string) (WorkflowRunResponse, error) {
	var resp WorkflowRunResponse
	path := "/v1/workflows/runs/" + url.PathEscape(runID) + "/steps/" + url.PathEscape(stepName) + "/retry"
	err := c.do(ctx, "POST", path, nil, &resp)
	return resp, err
}

// --- ADR-202 custom application metrics ---------------------------------
//
// Method names come from cmd/sdk-coverage's explicit alias map rather than
// its auto-derivation: the `custom-metrics` path segment contains a hyphen,
// which is not a Go identifier. Same treatment as GetAppEnvDiff.

// GetAppCustomMetrics lists the app's pushed metrics, including rows whose
// last push has gone stale. Stale rows carry Stale=true rather than being
// hidden — an operator debugging "why isn't my custom target scaling" needs
// to see that the value is old, because a hidden expired row is
// indistinguishable from one that was never pushed.
func (c *Client) GetAppCustomMetrics(ctx context.Context, slug string) (CustomMetricListResponse, error) {
	var out CustomMetricListResponse
	return out, c.do(ctx, "GET", "/v1/apps/"+slug+"/custom-metrics", nil, &out)
}

// PutAppCustomMetric pushes one gauge. The value is FLEET-TOTAL: a
// `metric: custom` scaling target divides it by the per-instance target.
//
// Safe to call from anywhere with a metrics:write token — the app itself, a
// cron, or a database trigger. That is the point of the push: a parked app
// has no process, so a signal only a running instance could produce could
// never scale the app up from zero.
func (c *Client) PutAppCustomMetric(ctx context.Context, slug, name string, value float64) error {
	return c.do(ctx, "PUT", "/v1/apps/"+slug+"/custom-metrics/"+name,
		CustomMetricRequest{Value: value}, nil)
}

// DeleteAppCustomMetric removes one gauge, freeing a slot against the
// per-app name cap. Deleting a name that does not exist succeeds.
func (c *Client) DeleteAppCustomMetric(ctx context.Context, slug, name string) error {
	return c.do(ctx, "DELETE", "/v1/apps/"+slug+"/custom-metrics/"+name, nil, nil)
}

// GetEventReceipt reads one account-scoped event identity and a bounded page
// of acceptance-time recipients. Pass NextAfter verbatim for another page.
func (c *Client) GetEventReceipt(ctx context.Context, source, id, after string, limit int) (EventReceiptResponse, error) {
	var out EventReceiptResponse
	query := url.Values{"source": {source}, "id": {id}}
	if after != "" {
		query.Set("after", after)
	}
	if limit > 0 {
		query.Set("limit", strconv.Itoa(limit))
	}
	return out, c.do(ctx, "GET", "/v1/events/receipt?"+query.Encode(), nil, &out)
}

func (c *Client) GetEventReceiptReplays(ctx context.Context, source, id, subscriptionID, after string, limit int) (EventReceiptReplayHistoryResponse, error) {
	var out EventReceiptReplayHistoryResponse
	query := url.Values{"source": {source}, "id": {id}, "subscription_id": {subscriptionID}}
	if after != "" {
		query.Set("after", after)
	}
	if limit > 0 {
		query.Set("limit", strconv.Itoa(limit))
	}
	return out, c.do(ctx, "GET", "/v1/events/receipt/replays?"+query.Encode(), nil, &out)
}

func (c *Client) GetEventReceiptAttempts(ctx context.Context, source, id, subscriptionID, after string, limit int) (EventReceiptAttemptHistoryResponse, error) {
	var out EventReceiptAttemptHistoryResponse
	query := url.Values{"source": {source}, "id": {id}, "subscription_id": {subscriptionID}}
	if after != "" {
		query.Set("after", after)
	}
	if limit > 0 {
		query.Set("limit", strconv.Itoa(limit))
	}
	return out, c.do(ctx, "GET", "/v1/events/receipt/attempts?"+query.Encode(), nil, &out)
}

// GetEventStorageUsage reads retained customer event usage and plan budgets.
func (c *Client) GetEventStorageUsage(ctx context.Context) (EventStorageUsageResponse, error) {
	var out EventStorageUsageResponse
	err := c.do(ctx, http.MethodGet, "/v1/events/storage", nil, &out)
	return out, err
}

// ReadManagedRealtimeInbox inspects retained principal messages and, optionally,
// a device checkpoint. A negative after uses the checkpoint (or zero).
func (c *Client) ReadManagedRealtimeInbox(ctx context.Context, slug, endpointID, principal, consumer string, after int64, limit int) (ManagedRealtimeInboxResponse, error) {
	var out ManagedRealtimeInboxResponse
	query := url.Values{"principal": {principal}}
	if consumer != "" {
		query.Set("consumer", consumer)
	}
	if after >= 0 {
		query.Set("after", fmt.Sprint(after))
	}
	if limit > 0 {
		query.Set("limit", fmt.Sprint(limit))
	}
	path := "/v1/apps/" + url.PathEscape(slug) + "/realtime/endpoints/" + url.PathEscape(endpointID) + "/principals/inbox?" + query.Encode()
	err := c.do(ctx, "GET", path, nil, &out)
	return out, err
}

// GetAppHealth reads the default-scope HTTP health evidence without waking the app.
func (c *Client) GetAppHealth(ctx context.Context, slug string) (AppHealthResponse, error) {
	var out AppHealthResponse
	err := c.do(ctx, "GET", "/v1/apps/"+url.PathEscape(slug)+"/health", nil, &out)
	return out, err
}

// GetAppStatus reads an app's conditions (ADR-20261030151810). An empty
// environment reads the app's default environment.
func (c *Client) GetAppStatus(ctx context.Context, slug, environment string) (ResourceStatus, error) {
	path := "/v1/apps/" + url.PathEscape(slug) + "/status"
	if environment != "" {
		path += "?" + url.Values{"environment": {environment}}.Encode()
	}
	var out ResourceStatus
	err := c.do(ctx, "GET", path, nil, &out)
	return out, err
}

// UpdateAppLabels sets and removes an app's labels in one write and returns
// every label it carries after it (ADR-20261031100025).
func (c *Client) UpdateAppLabels(ctx context.Context, slug string, change LabelChange) (LabelsResponse, error) {
	var out LabelsResponse
	err := c.do(ctx, "PATCH", "/v1/apps/"+url.PathEscape(slug)+"/labels", change, &out)
	return out, err
}

// UpdateDatabaseLabels sets and removes a managed database's labels
// (ADR-20261031100025, preview).
func (c *Client) UpdateDatabaseLabels(ctx context.Context, id string, change LabelChange) (LabelsResponse, error) {
	var out LabelsResponse
	err := c.do(ctx, "PATCH", "/v1/postgres/databases/"+url.PathEscape(id)+"/labels", change, &out)
	return out, err
}

// UpdateCronLabels sets and removes a cron's labels (ADR-20261031100025,
// preview).
func (c *Client) UpdateCronLabels(ctx context.Context, id string, change LabelChange) (LabelsResponse, error) {
	var out LabelsResponse
	err := c.do(ctx, "PATCH", "/v1/crons/"+url.PathEscape(id)+"/labels", change, &out)
	return out, err
}

// UpdateJobLabels sets and removes a job's labels (ADR-20261031100025,
// preview).
func (c *Client) UpdateJobLabels(ctx context.Context, name string, change LabelChange) (LabelsResponse, error) {
	var out LabelsResponse
	err := c.do(ctx, "PATCH", "/v1/jobs/"+url.PathEscape(name)+"/labels", change, &out)
	return out, err
}

// GetDeploymentStatus reads a deployment's conditions (ADR-20261030151810).
func (c *Client) GetDeploymentStatus(ctx context.Context, id string) (ResourceStatus, error) {
	var out ResourceStatus
	err := c.do(ctx, "GET", "/v1/deployments/"+url.PathEscape(id)+"/status", nil, &out)
	return out, err
}

// GetManagedPostgresDatabaseStatus returns a managed database's conditions
// (GET /v1/postgres/databases/{id}/status).
func (c *Client) GetManagedPostgresDatabaseStatus(ctx context.Context, id string) (ResourceStatus, error) {
	var out ResourceStatus
	err := c.do(ctx, "GET", "/v1/postgres/databases/"+url.PathEscape(id)+"/status", nil, &out)
	return out, err
}

// GetDomainStatus returns a custom domain's conditions
// (GET /v1/domains/{domain}/status).
func (c *Client) GetDomainStatus(ctx context.Context, domain string) (ResourceStatus, error) {
	var out ResourceStatus
	err := c.do(ctx, "GET", "/v1/domains/"+url.PathEscape(domain)+"/status", nil, &out)
	return out, err
}

// GetCronStatus returns a cron's conditions (GET /v1/crons/{id}/status).
func (c *Client) GetCronStatus(ctx context.Context, id string) (ResourceStatus, error) {
	var out ResourceStatus
	err := c.do(ctx, "GET", "/v1/crons/"+url.PathEscape(id)+"/status", nil, &out)
	return out, err
}

// GetJobRunStatus returns a job run's conditions
// (GET /v1/jobs/{name}/runs/{id}/status).
func (c *Client) GetJobRunStatus(ctx context.Context, name, runID string) (ResourceStatus, error) {
	var out ResourceStatus
	err := c.do(ctx, "GET", "/v1/jobs/"+url.PathEscape(name)+"/runs/"+url.PathEscape(runID)+"/status", nil, &out)
	return out, err
}

func (c *Client) ListAppHealthHistory(ctx context.Context, slug string, limit int, before string) (AppHealthHistoryPage, error) {
	query := url.Values{}
	if limit > 0 {
		query.Set("limit", fmt.Sprint(limit))
	}
	if before != "" {
		query.Set("before", before)
	}
	var out AppHealthHistoryPage
	err := c.do(ctx, "GET", "/v1/apps/"+url.PathEscape(slug)+"/health/history?"+query.Encode(), nil, &out)
	return out, err
}
