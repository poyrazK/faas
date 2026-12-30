package middleware

import (
	"bufio"
	"context"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/logsanitize"
)

// AuthLimitConfig is the per-IP rate limit on failed auth attempts from a
// protected handler (spec §11: "rate limit auth failures (10/min/IP)").
// Default values match the spec; tests can override.
//
// Keying is by client IP alone — do not fragment to per-endpoint or
// per-tenant. Spec §11 says "10/min/IP" — the doc-comment on the wire
// field makes the binding explicit so a future maintainer doesn't add
// a parallel limiter.
type AuthLimitConfig struct {
	// Window is the sliding-window length. Default 1m.
	Window time.Duration
	// MaxFailures is the threshold inside the window. Default 10.
	MaxFailures int
	// MaxFailuresFn, when set on the config a Limiter is made from, is read
	// on every check and replaces MaxFailures while it returns a positive
	// number: a threshold an operator can change without a restart.
	MaxFailuresFn func() int
	// Now is injectable for tests. nil ⇒ time.Now.
	Now func() time.Time
	// Log is the structured logger for the 429 event. nil ⇒ slog.Default.
	Log *slog.Logger
	// ClientIPFn extracts the rate-limit key. nil ⇒ RateLimitClientIP:
	// an address a trusted layer recorded, else ClientIP.
	ClientIPFn func(*http.Request) string
	// CountStatuses lists the HTTP statuses that count toward the
	// per-IP bucket. Default: [401]. The sentinel value 0 means
	// "count every response, regardless of status" — used on /login
	// where anti-enumeration returns 200 even for unknown emails, so
	// a true 401/403-only limiter would miss the brute-force signal.
	CountStatuses []int
	// OnLimited overrides the default Problem 429 response after the
	// shared IP bucket is exhausted. Authentication stacks use it to validate
	// the presented credential and admit a valid principal behind a shared
	// NAT, while retaining the limiter's single IP bucket for invalid calls.
	// It must emit the complete response and must not call the wrapped handler.
	OnLimited http.HandlerFunc
	// Discovery says how a sign-in discovery challenge counts: an answer
	// its handler marked with MarkAuthDiscovery, given to a request that
	// presented no credential and is only told how to sign in. An address
	// already over the limit is still refused. Honoured by
	// AuthLimitWithLimiter.
	Discovery AuthDiscovery
}

// AuthDiscovery is how AuthLimitWithLimiter treats discovery challenges.
type AuthDiscovery int

const (
	// AuthDiscoveryCounted counts a discovery challenge like any answer.
	AuthDiscoveryCounted AuthDiscovery = iota
	// AuthDiscoverySkipped never counts a discovery challenge.
	AuthDiscoverySkipped
	// AuthDiscoveryOnly counts discovery challenges and nothing else: a
	// second, larger bucket for calls AuthDiscoverySkipped lets through.
	// Over its limit it refuses only requests without a Bearer credential,
	// so a caller that signs in is not stopped by its address's discovery.
	AuthDiscoveryOnly
)

type authDiscoveryKey struct{}

type authDiscoveryMark struct{ set atomic.Bool }

// MarkAuthDiscovery marks the request's answer as a sign-in discovery
// challenge. It does nothing outside AuthLimitWithLimiter.
func MarkAuthDiscovery(r *http.Request) {
	if mark, ok := r.Context().Value(authDiscoveryKey{}).(*authDiscoveryMark); ok {
		mark.set.Store(true)
	}
}

// CountEveryAttempt is the sentinel status for CountStatuses meaning
// "count every response regardless of status". See AuthLimitConfig.
const CountEveryAttempt = 0

// AuthLimit wraps next so that after MaxFailures tracked responses from
// a single client IP inside the Window, subsequent requests from that IP
// get 429 Retry-After=60 with no further handler work. The limiter is
// in-memory; this is a defence-in-depth layer over the gateway's
// edge-level per-app limiter, not a multi-host accurate counter.
//
// The bucket is fresh per call. To share one bucket across multiple
// routes (so spec §11 "10/min/IP" is enforced across the entire /v1/*
// surface, not per route), use NewLimiter + AuthLimitWithLimiter.
func AuthLimit(cfg AuthLimitConfig) func(http.Handler) http.Handler {
	return AuthLimitWithLimiter(cfg, NewLimiter(cfg))
}

// statusRecorder is a tiny ResponseWriter wrapper that captures the
// status code so AuthLimit can react to 401s without buffering the
// body. Forwarding Flush/Hijack is required: SSE handlers (e.g. apid's
// streamDeploymentLogs) type-assert http.Flusher and panic if the
// wrapper doesn't expose it.
type statusRecorder struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (r *statusRecorder) WriteHeader(code int) {
	if r.wroteHeader {
		return
	}
	if code >= 100 && code < 200 && code != http.StatusSwitchingProtocols {
		r.ResponseWriter.WriteHeader(code)
		return
	}
	r.status = code
	r.wroteHeader = true
	r.ResponseWriter.WriteHeader(code)
}

// lgtm[go/reflected-xss] false-positive: statusRecorder is a pass-through; the 429 path uses api.WriteProblemForRequest, and the success path forwards to next.ServeHTTP. See statusRecorder doc-comment.
func (r *statusRecorder) Write(p []byte) (int, error) {
	if !r.wroteHeader {
		r.status = http.StatusOK
		r.wroteHeader = true
	}

	// lgtm[go/reflected-xss] false-positive: statusRecorder is a pass-through; the 429 path uses api.WriteProblemForRequest, and the success path forwards to next.ServeHTTP. See statusRecorder doc-comment.
	return r.ResponseWriter.Write(p)
}

// Unwrap preserves response-controller deadlines for streams and uploads.
func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// Flush forwards to the underlying ResponseWriter if it implements
// http.Flusher, recording the implicit 200 when headers have not been sent.
func (r *statusRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		if !r.wroteHeader {
			r.status = http.StatusOK
			r.wroteHeader = true
		}
		f.Flush()
	}
}

// Hijack forwards to the underlying ResponseWriter if it implements
// http.Hijacker (WebSocket upgrade, raw TCP behind the writer).
// Returning http.ErrNotSupported keeps net/http's contract: a handler
// that requests Hijack on a non-hijackable writer must fail loudly.
func (r *statusRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if h, ok := r.ResponseWriter.(http.Hijacker); ok {
		return h.Hijack()
	}
	return nil, nil, http.ErrNotSupported
}

// authLimiter is the in-memory per-IP token bucket. failures is a
// sorted slice of timestamps; on each new failure we drop anything
// older than Now()-Window and check the length against MaxFailures.
//
// mutex covers the whole map because the cost of contention is
// dwarfed by the response work — auth failures are rare, not hot.
type authLimiter struct {
	cfg AuthLimitConfig
	mu  sync.Mutex
	// failures is keyed by limiterKey(client IP). Each value is a slice
	// of failure timestamps in arrival order.
	failures map[string][]time.Time
	// lastSweep bounds how often recordFailure walks the map to drop
	// keys whose failures all expired.
	lastSweep time.Time
}

// limiterSweepThreshold is the tracked-key count past which
// recordFailure prunes expired keys (at most once per window).
const limiterSweepThreshold = 4096

// limiterKey buckets IPv6 clients by /64. A single subscriber is
// routinely delegated a whole /64, so keying on the full address gave
// them 2^64 fresh budgets: rotating the interface ID bypassed the
// per-IP auth limit (and grew the failure map without bound). IPv4
// and IPv4-mapped addresses keep their exact address.
func limiterKey(ip string) string {
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return ip
	}
	addr = addr.Unmap()
	if addr.Is4() {
		return addr.String()
	}
	prefix, err := addr.WithZone("").Prefix(64)
	if err != nil {
		return ip
	}
	return prefix.String()
}

// RateLimitKey is the per-client key for any per-address rate limit: the
// IPv4 address, or the /64 an IPv6 client sits in (see limiterKey). Pass it
// ClientIP's result.
func RateLimitKey(ip string) string { return limiterKey(ip) }

// Limiter is the exported handle on an authLimiter. Use NewLimiter to
// share one bucket across multiple AuthLimit-wrapped handlers
// (spec §11 "rate limit auth failures 10/min/IP" is per-IP, not per
// (IP, endpoint) — callers MUST share a Limiter across every route
// they want covered by the same budget, otherwise each route gets its
// own 10/min budget and the spec is silently violated).
type Limiter struct{ inner *authLimiter }

// NewLimiter returns a fresh Limiter for cfg. Pass the same Limiter
// to AuthLimitWithLimiter on every handler that should share the
// budget.
func NewLimiter(cfg AuthLimitConfig) *Limiter {
	if cfg.Window == 0 {
		cfg.Window = time.Minute
	}
	if cfg.MaxFailures == 0 {
		cfg.MaxFailures = 10
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.ClientIPFn == nil {
		cfg.ClientIPFn = RateLimitClientIP
	}
	return &Limiter{inner: &authLimiter{cfg: cfg}}
}

// LimiterSnapshot is a point-in-time view of a Limiter's tracked
// failures, suitable for the operator observability surface
// (ADR-091 §3.5). The snapshot is a deep copy: the underlying
// timestamps are owned by the caller, so the operator handler can
// project them onto the wire without holding the limiter mutex.
//
// Per-IP entries are de-duplicated against the configured Window so a
// caller never sees stale entries that the limiter itself would
// immediately drop. The hits counter is "failures inside Window as
// of snapshot time"; it is not the lifetime counter.
type LimiterSnapshot struct {
	Window      time.Duration
	MaxFailures int
	Entries     []LimiterSnapshotEntry
	Now         time.Time
}

// LimiterSnapshotEntry is one client-IP row in a LimiterSnapshot.
// AccountID is empty: the limiter is keyed by IP alone (per spec §11
// "10/min/IP"); correlation to account_id is the durable view's job
// (events.kind = 'auth.rate_limited'), see PerAccountRateLimitAggregate
// in pkg/state/queries.sql.
type LimiterSnapshotEntry struct {
	IP   string
	Hits int
}

// Snapshot returns a deep-copy view of every tracked IP failure
// inside the configured Window as of lim.inner.cfg.Now(). The slice
// is sorted by Hits DESC then IP ASC for deterministic operator-UI
// rendering.
//
// Cost is O(n) over the failure map, holding the limiter mutex for
// the duration of the copy. The handler that calls this is the
// operator endpoint, which is rare — the lock window is bounded by
// the bucket count (today: <100 IPs in normal ops, <10k under attack).
//
// Callers MUST NOT mutate the returned LimiterSnapshot: the deep
// copy is by-value, but the entry slice is shared via reference.
// Treat the returned value as read-only.
func (l *Limiter) Snapshot() LimiterSnapshot {
	if l == nil || l.inner == nil {
		return LimiterSnapshot{}
	}
	l.inner.mu.Lock()
	defer l.inner.mu.Unlock()
	now := l.inner.cfg.Now()
	cutoff := now.Add(-l.inner.cfg.Window)
	out := LimiterSnapshot{
		Window:      l.inner.cfg.Window,
		MaxFailures: l.inner.cfg.MaxFailures,
		Now:         now,
	}
	if len(l.inner.failures) == 0 {
		return out
	}
	for ip, fs := range l.inner.failures {
		// Drop expired entries from the front — same logic as
		// isLimited / recordFailure. The slice is in arrival order.
		i := 0
		for i < len(fs) && fs[i].Before(cutoff) {
			i++
		}
		fs = fs[i:]
		if len(fs) == 0 {
			continue
		}
		out.Entries = append(out.Entries, LimiterSnapshotEntry{IP: ip, Hits: len(fs)})
	}
	// Sort by Hits DESC, then IP ASC for stable render.
	sort.Slice(out.Entries, func(i, j int) bool {
		if out.Entries[i].Hits != out.Entries[j].Hits {
			return out.Entries[i].Hits > out.Entries[j].Hits
		}
		return out.Entries[i].IP < out.Entries[j].IP
	})
	return out
}

// AuthLimitWithLimiter is AuthLimit but the bucket is shared with other
// handlers that pass the same Limiter. Use this on a server's entire
// /v1/* surface so a brute-force attack spread across routes still
// trips the per-IP budget. The cfg's Window/MaxFailures/Now/Log fields
// are read from limiter's underlying cfg; the cfg passed here is used
// only for CountStatuses / CountEveryAttempt semantics.
func AuthLimitWithLimiter(cfg AuthLimitConfig, lim *Limiter) func(http.Handler) http.Handler {
	if lim == nil {
		// Refuse to silently fall back to a fresh bucket: that is exactly
		// the spec-violating behaviour this constructor exists to prevent.
		panic("middleware: AuthLimitWithLimiter called with nil Limiter")
	}
	if cfg.Now == nil {
		// Default time source — NewLimiter already set this on lim.inner.cfg,
		// but the cfg the caller passes here drives cfg.Now() inside the
		// per-request closure, so it must also default independently.
		cfg.Now = time.Now
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.ClientIPFn == nil {
		cfg.ClientIPFn = RateLimitClientIP
	}
	countAll := false
	for _, s := range cfg.CountStatuses {
		if s == CountEveryAttempt {
			countAll = true
			break
		}
	}
	if !countAll && len(cfg.CountStatuses) == 0 {
		cfg.CountStatuses = []int{http.StatusUnauthorized}
	}
	countFn := func(status int) bool {
		if countAll {
			return true
		}
		for _, s := range cfg.CountStatuses {
			if s == status {
				return true
			}
		}
		return false
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ip := cfg.ClientIPFn(r)
			key := limiterKey(ip)
			signingIn := cfg.Discovery == AuthDiscoveryOnly && strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ")
			if !signingIn && lim.inner.isLimited(key, cfg.Now()) {
				if cfg.OnLimited != nil {
					cfg.OnLimited(w, r)
					return
				}
				api.WriteProblemForRequest(w, r, api.ErrAuthRateLimited(60))
				cfg.Log.Warn("auth_limit blocked",
					"ip", logsanitize.Field(ip),
					"path", logsanitize.Field(r.URL.Path),
					// The id helper falls back to the X-Request-ID header set
					// by an upstream proxy (or directly by the caller); both
					// are attacker-influenced. Sanitize before logging so a
					// crafted id with a CR/LF can't smuggle an extra log line
					// (CWE-117, CodeQL go/log-injection).
					"request_id", logsanitize.Field(RequestIDFrom(r)),
				)
				return
			}
			// Nested limiters share one mark, taken before the handler
			// runs: it may replace the request.
			mark, ok := r.Context().Value(authDiscoveryKey{}).(*authDiscoveryMark)
			if !ok {
				mark = &authDiscoveryMark{}
				// In place: the metrics around this read the principal that
				// sign-in puts on the same request.
				*r = *r.WithContext(context.WithValue(r.Context(), authDiscoveryKey{}, mark))
			}
			rw := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
			next.ServeHTTP(rw, r)
			discovery := mark.set.Load()
			counted := cfg.Discovery == AuthDiscoveryCounted || discovery == (cfg.Discovery == AuthDiscoveryOnly)
			if countFn(rw.status) && counted {
				lim.inner.recordFailure(key, cfg.Now())
			}
		})
	}
}

func (l *authLimiter) recordFailure(ip string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.failures == nil {
		l.failures = make(map[string][]time.Time)
	}
	cutoff := now.Add(-l.cfg.Window)
	if len(l.failures) >= limiterSweepThreshold && now.Sub(l.lastSweep) >= l.cfg.Window {
		// Keys are otherwise pruned only when the same client comes
		// back; one-shot failures from many addresses accumulated
		// forever.
		for key, times := range l.failures {
			if len(times) == 0 || times[len(times)-1].Before(cutoff) {
				delete(l.failures, key)
			}
		}
		l.lastSweep = now
	}
	fs := l.failures[ip]
	// Drop expired entries from the front.
	i := 0
	for i < len(fs) && fs[i].Before(cutoff) {
		i++
	}
	fs = fs[i:]
	fs = append(fs, now)
	l.failures[ip] = fs
}

func (l *authLimiter) isLimited(ip string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	fs, ok := l.failures[ip]
	if !ok {
		return false
	}
	cutoff := now.Add(-l.cfg.Window)
	i := 0
	for i < len(fs) && fs[i].Before(cutoff) {
		i++
	}
	fs = fs[i:]
	if len(fs) == 0 {
		delete(l.failures, ip)
		return false
	}
	l.failures[ip] = fs
	maximum := l.cfg.MaxFailures
	if l.cfg.MaxFailuresFn != nil {
		if v := l.cfg.MaxFailuresFn(); v > 0 {
			maximum = v
		}
	}
	return len(fs) >= maximum
}

// defaultClientIP returns the IP portion of r.RemoteAddr, falling back
// to the literal string when no host:port split is possible (unix
// sockets, tests).
//
// Issue #89: apid binds loopback-only (spec §11), so when requests
// reach apid via the gatewayd-internal → apid loopback hop, r.RemoteAddr is
// 127.0.0.1:<ephemeral> for every customer and the per-IP bucket
// collapses to one. gatewayd-internal pins X-Forwarded-For to the real client
// IP on every /v1/* forward (cmd/gatewayd-internal/proxy.go::proxyToApid). We
// trust the header only when:
//
//   - r.RemoteAddr is loopback (127.0.0.0/8 or ::1) — the connection
//     came from this host, so the only way X-Forwarded-For is set
//     is by a trusted local proxy (gatewayd-internal). A customer on the
//     public internet cannot reach a loopback hop directly.
//   - the header carries exactly one IP — gatewayd-internal always sets one
//     value; a chain ("a, b") means an upstream proxy is already in
//     the path and we cannot trust any link in it.
//
// In every other case (no header, multi-hop chain, non-loopback hop,
// malformed value) we fall back to r.RemoteAddr's host, which is the
// safe default — the bucket may over-merge, but a customer can never
// reach a position where they can spoof the header to bypass it.
func defaultClientIP(r *http.Request) string {
	if r.RemoteAddr == "" {
		return "unknown"
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		// RemoteAddr may already be a bare IP (rare); accept it.
		return strings.TrimSpace(r.RemoteAddr)
	}
	if isLoopbackHost(host) {
		// Loopback hop — try to recover the real client IP from
		// gatewayd-internal's pin. Only trust the header when it carries
		// exactly one value (see function comment).
		if v := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); v != "" &&
			!strings.Contains(v, ",") {
			if ip := strings.TrimSpace(v); ip != "" && !isLoopbackHost(ip) &&
				net.ParseIP(ip) != nil {
				return ip
			}
		}
	}
	return host
}

// ClientIP is the exported counterpart of defaultClientIP. Handlers
// outside pkg/middleware (e.g. cmd/apid/handlers_auth_login.go for
// the failed-login audit row, issue #286) must call this helper —
// NEVER reach for r.RemoteAddr directly, because the loopback+XFF
// trust contract documented on defaultClientIP is the one that keeps
// the per-IP bucket key, the Prometheus `ip` label, and the audit
// row's `ip` field in sync. Disagreement between the rate-limit
// bucket and the audit surface would silently make a credential-
// stuffing burst look like a different (smaller) attack. The limiter
// itself reads RateLimitClientIP, which is ClientIP unless a trusted
// layer recorded the visitor; the failed-login audit row reads it too.
//
// The implementation is intentionally a one-line wrapper so the
// trust contract has a single source of truth.
func ClientIP(r *http.Request) string {
	return defaultClientIP(r)
}

type rateLimitClientIPKey struct{}

// WithRateLimitClientIP returns r carrying the client address a trusted
// layer established for per-address rate limits, which RateLimitClientIP
// then prefers to ClientIP. apid sets it for the visitor address its own web
// tier vouches for (ADR-20261129074240 amendment 1); nothing a client sends
// can set it. An invalid addr leaves r unchanged.
func WithRateLimitClientIP(r *http.Request, addr netip.Addr) *http.Request {
	if !addr.IsValid() {
		return r
	}
	return r.WithContext(context.WithValue(r.Context(), rateLimitClientIPKey{}, addr.Unmap()))
}

// RateLimitClientIP is the address per-address rate limits key on, and the
// default AuthLimitConfig.ClientIPFn: the one a trusted layer recorded with
// WithRateLimitClientIP, else ClientIP. Audit rows, sessions and logs that
// describe the connection keep ClientIP.
func RateLimitClientIP(r *http.Request) string {
	if addr, ok := r.Context().Value(rateLimitClientIPKey{}).(netip.Addr); ok {
		return addr.String()
	}
	return defaultClientIP(r)
}

// isLoopbackHost reports whether s is an IPv4 127.0.0.0/8 address or
// IPv6 ::1. Returns false on unparseable input (untrusted callers
// default to the RemoteAddr fallback above).
func isLoopbackHost(s string) bool {
	ip := net.ParseIP(s)
	if ip == nil {
		return false
	}
	return ip.IsLoopback()
}
