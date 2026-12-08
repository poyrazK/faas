package objectstorage

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"golang.org/x/sync/singleflight"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Derived objects (ADR-20261207225454): when a public bucket's provider
// answers 404 for a key one of the bucket's derive rules matches, the edge
// asks the app's route to render it once, keeps the answer in the bucket and
// serves it. Later reads are ordinary public reads with the app asleep.

// DeriveConfig configures rendering on a public read handler.
type DeriveConfig struct {
	// Rules reads the rules the edge may render: none while the account's
	// plan does not run app code.
	Rules state.ObjectDeriveRenderRuleReader
	// App receives render requests: the app path behind the public read
	// handler. Required unless Forward is set.
	App http.Handler
	// Store keeps rendered objects through the tracked gateway write.
	// Required unless Forward is set.
	Store state.ObjectTrackedGatewayUploadStore
	// Forward, when set, sends a matched miss on instead of rendering it:
	// a compute-node edge holds no bucket-admin credential and forwards to
	// the control plane, which renders.
	Forward    http.Handler
	HTTPClient *http.Client
	Metrics    *DeriveMetrics
	Now        func() time.Time
	Log        *slog.Logger
	// RulesTTL is how long a bucket's rules are reused; default 30 s.
	RulesTTL time.Duration
}

// DeriveMetrics counts renders by outcome and times them.
type DeriveMetrics struct {
	renders  *prometheus.CounterVec
	duration prometheus.Histogram
}

// NewDeriveMetrics makes the derive collectors; register Collectors().
func NewDeriveMetrics() *DeriveMetrics {
	return &DeriveMetrics{
		renders: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "faas_object_derive_renders_total",
			Help: "Public bucket misses a derive rule matched, by outcome: stored, unstored, no_store, not_found, source_missing, source_unavailable, refused_value, failed, limited, busy or forwarded (ADR-20261207225454)."}, []string{"outcome"}),
		duration: prometheus.NewHistogram(prometheus.HistogramOpts{Name: "faas_object_derive_render_seconds",
			Help: "Time the app took to answer a render request.", Buckets: prometheus.ExponentialBuckets(0.05, 2, 10)}),
	}
}

// Collectors returns the metrics to register.
func (m *DeriveMetrics) Collectors() []prometheus.Collector {
	return []prometheus.Collector{m.renders, m.duration}
}

func (m *DeriveMetrics) count(outcome string) {
	if m != nil {
		m.renders.WithLabelValues(outcome).Inc()
	}
}

func (m *DeriveMetrics) observe(d time.Duration) {
	if m != nil {
		m.duration.Observe(d.Seconds())
	}
}

type deriveRuleEntry struct {
	set     *api.ObjectDeriveRuleSet
	byName  map[string]state.ObjectDeriveRule
	expires time.Time
}

type deriveRender struct {
	status      int
	body        []byte
	contentType string
	etag        string
	outcome     string
	message     string
	retryAfter  bool
}

type deriver struct {
	cfg       DeriveConfig
	registry  *Registry
	metrics   state.ObjectStorageProviderUsageStore
	clientKey func(*http.Request) string

	mu        sync.Mutex
	rules     map[string]deriveRuleEntry
	notFound  map[string]time.Time
	renders   singleflight.Group
	ruleReads singleflight.Group
	slots     chan struct{}
	buckets   *keyedLimiters
	clients   *keyedLimiters
}

func newDeriver(c DeriveConfig, registry *Registry, metrics state.ObjectStorageProviderUsageStore, clientKey func(*http.Request) string) (*deriver, error) {
	if c.Rules == nil {
		return nil, errors.New("object storage derive: rules are required")
	}
	if c.Forward == nil && (c.App == nil || c.Store == nil || registry == nil) {
		return nil, errors.New("object storage derive: app, store and registry are required to render")
	}
	if c.Now == nil {
		c.Now = func() time.Time { return time.Now().UTC() }
	}
	if c.Log == nil {
		c.Log = slog.Default()
	}
	if c.RulesTTL <= 0 {
		c.RulesTTL = api.ObjectDeriveRulesTTL
	}
	if c.HTTPClient == nil {
		c.HTTPClient = &http.Client{Timeout: api.ObjectDeriveSourceCheckTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	return &deriver{
		cfg: c, registry: registry, metrics: metrics, clientKey: clientKey,
		rules: map[string]deriveRuleEntry{}, notFound: map[string]time.Time{},
		slots:   make(chan struct{}, api.MaxObjectDeriveRendersInFlight),
		buckets: newKeyedLimiters(api.ObjectDeriveRenderRatePerBucket, api.ObjectDeriveRenderBurstPerBucket, api.MaxPublicObjectReadLimiters),
		clients: newKeyedLimiters(api.ObjectDeriveRenderRatePerClient, api.ObjectDeriveRenderBurstPerClient, api.MaxPublicObjectReadClientLimiters),
	}, nil
}

// bucketRules returns the bucket's compiled rules, reusing a recent read. A
// failed read is remembered as no rules for api.ObjectDeriveRuleErrorTTL, so
// a database outage answers plain 404s instead of stalling each one.
func (d *deriver) bucketRules(ctx context.Context, bucket state.ObjectBucket) (deriveRuleEntry, error) {
	now := d.cfg.Now()
	d.mu.Lock()
	entry, ok := d.rules[bucket.ID]
	d.mu.Unlock()
	if ok && now.Before(entry.expires) {
		return entry, nil
	}
	v, err, _ := d.ruleReads.Do(bucket.ID, func() (any, error) {
		// Shared by every miss waiting on this bucket: one viewer leaving
		// must not fail the read for the others.
		readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), api.ObjectDeriveRuleReadTimeout)
		defer cancel()
		rules, err := d.cfg.Rules.ListRenderableObjectDeriveRules(readCtx, bucket.AccountID, bucket.AppID, bucket.ID)
		ttl := d.cfg.RulesTTL
		if err != nil {
			d.cfg.Log.Warn("object derive rules unavailable", "bucket_id", bucket.ID, "err", err)
			rules, ttl = nil, api.ObjectDeriveRuleErrorTTL
		}
		apiRules := make([]api.ObjectDeriveRule, 0, len(rules))
		byName := make(map[string]state.ObjectDeriveRule, len(rules))
		for _, r := range rules {
			apiRules = append(apiRules, r.API())
			byName[r.Name] = r
		}
		e := deriveRuleEntry{set: api.CompileObjectDeriveRuleSet(apiRules), byName: byName, expires: now.Add(ttl)}
		d.mu.Lock()
		if len(d.rules) >= api.MaxPublicObjectReadLimiters {
			clear(d.rules)
		}
		d.rules[bucket.ID] = e
		d.mu.Unlock()
		return e, nil
	})
	if err != nil {
		return deriveRuleEntry{}, err
	}
	return v.(deriveRuleEntry), nil
}

// match reports the rule and placeholder values for a missed key.
func (d *deriver) match(ctx context.Context, bucket state.ObjectBucket, key string) (state.ObjectDeriveRule, api.ObjectDeriveRule, map[string]string, bool) {
	if !PublicServed(bucket) {
		return state.ObjectDeriveRule{}, api.ObjectDeriveRule{}, nil, false
	}
	entry, err := d.bucketRules(ctx, bucket)
	if err != nil {
		d.cfg.Log.Warn("object derive rules unavailable", "bucket_id", bucket.ID, "err", err)
		return state.ObjectDeriveRule{}, api.ObjectDeriveRule{}, nil, false
	}
	if entry.set.Empty() {
		return state.ObjectDeriveRule{}, api.ObjectDeriveRule{}, nil, false
	}
	rule, values, ok := entry.set.Select(key)
	if !ok {
		return state.ObjectDeriveRule{}, api.ObjectDeriveRule{}, nil, false
	}
	return entry.byName[rule.Name], rule, values, true
}

// renderMeter meters a rendered body the way the public read handler meters
// an object body: reserved against the anonymous egress ceiling before it is
// sent (gateway safety) or recorded after it (legacy), and paced like any
// public transfer. Each viewer sharing a render is metered for its own copy.
// served reports that a body was sent, so the caller keeps the read admitted.
type renderMeter struct {
	reserve func(ctx context.Context, bytes int64) error
	pace    func(ctx context.Context, body io.Reader) io.Reader
	record  func(ctx context.Context, bytes int64)
	refuse  func(w http.ResponseWriter, err error)
	served  bool
}

// serveMiss answers a GET or HEAD whose object is missing when a rule
// matches its key, and reports whether it did. A false return leaves the
// response untouched for the caller's 404. A nil meter sends bodies
// unmetered. A HEAD renders like a GET (so it agrees with the GET that
// follows) and gets the headers without the body.
func (d *deriver) serveMiss(w http.ResponseWriter, r *http.Request, bucket state.ObjectBucket, key string, meter *renderMeter) bool {
	if d == nil || r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	stored, rule, values, ok := d.match(r.Context(), bucket, key)
	if !ok {
		return false
	}
	if !api.ObjectDeriveAllowed(rule, values) {
		d.cfg.Metrics.count("refused_value")
		http.NotFound(w, r)
		return true
	}
	if d.cfg.Forward != nil {
		d.cfg.Metrics.count("forwarded")
		d.cfg.Forward.ServeHTTP(w, r)
		return true
	}
	missKey := bucket.ID + "\x00" + key
	if d.recentlyNotFound(missKey) {
		d.cfg.Metrics.count("not_found")
		http.NotFound(w, r)
		return true
	}
	source, ok := renderSource(rule, values, key)
	if !ok {
		d.cfg.Metrics.count("source_missing")
		http.NotFound(w, r)
		return true
	}
	// Viewers missing one key at once share the limiter tokens, the source
	// check and the render: only the viewer that starts it spends a token.
	ch := d.renders.DoChan(missKey, func() (any, error) {
		return d.startRender(r, bucket, stored, values, key, source), nil
	})
	select {
	case res := <-ch:
		d.write(w, r, res.Val.(deriveRender), meter)
	case <-r.Context().Done():
	}
	return true
}

// startRender runs one shared render: it spends the render budget, then
// checks the source and renders. A panic in the app path (a reverse proxy
// aborts a failed body copy with http.ErrAbortHandler) becomes a failed
// render: singleflight would re-raise it where nothing can recover it.
func (d *deriver) startRender(viewer *http.Request, bucket state.ObjectBucket, rule state.ObjectDeriveRule, values map[string]string, key, source string) (result deriveRender) {
	defer func() {
		if p := recover(); p != nil {
			if err, ok := p.(error); !ok || !errors.Is(err, http.ErrAbortHandler) {
				d.cfg.Log.Error("object derive render panicked", "bucket_id", bucket.ID, "rule", rule.Name, "panic", p)
			}
			d.cfg.Metrics.count("failed")
			result = deriveRender{status: http.StatusBadGateway, outcome: "failed"}
		}
	}()
	if message := d.spendRenderBudget(viewer, bucket); message != "" {
		d.cfg.Metrics.count("limited")
		return deriveRender{status: http.StatusTooManyRequests, retryAfter: true, outcome: "limited", message: message}
	}
	return d.checkAndRender(viewer, bucket, rule, values, key, source)
}

// spendRenderBudget takes the client's and the bucket's render tokens, or
// says which budget is spent.
func (d *deriver) spendRenderBudget(r *http.Request, bucket state.ObjectBucket) string {
	if d.clientKey != nil {
		if client := d.clientKey(r); client != "" && !d.clients.allow(bucket.ID+"\x00"+client) {
			return "too many renders for this public bucket from this client"
		}
	}
	if !d.buckets.allow(bucket.ID) {
		return "too many renders for this public bucket"
	}
	return ""
}

// renderSource expands a rule's source key for a missed key; "" when the
// rule has none. ok is false when the expansion is not a readable key.
func renderSource(rule api.ObjectDeriveRule, values map[string]string, key string) (string, bool) {
	if rule.Source == "" {
		return "", true
	}
	source, err := api.ExpandObjectDeriveTemplate(rule.Source, values)
	if err != nil || source == key || !ValidKey(source) || !validPublicKey(source) {
		return "", false
	}
	return source, true
}

// checkAndRender checks the source, once for every viewer sharing this miss,
// then renders. A missing source is not remembered: it may be uploading.
func (d *deriver) checkAndRender(viewer *http.Request, bucket state.ObjectBucket, rule state.ObjectDeriveRule, values map[string]string, key, source string) deriveRender {
	if source != "" {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(viewer.Context()), api.ObjectDeriveSourceCheckTimeout)
		exists, err := d.sourceExists(ctx, bucket, source)
		cancel()
		if err != nil {
			d.cfg.Log.Warn("object derive source check failed", "bucket_id", bucket.ID, "err", err)
			d.cfg.Metrics.count("source_unavailable")
			return deriveRender{status: http.StatusServiceUnavailable, outcome: "source_unavailable"}
		}
		if !exists {
			d.cfg.Metrics.count("source_missing")
			return deriveRender{status: http.StatusNotFound, outcome: "source_missing"}
		}
	}
	return d.render(viewer, bucket, rule, values, key, source)
}

func (d *deriver) write(w http.ResponseWriter, r *http.Request, result deriveRender, meter *renderMeter) {
	switch {
	case result.status == http.StatusOK:
		d.writeRendered(w, r, result, meter)
	case result.status == http.StatusNotFound:
		http.Error(w, "object not found", http.StatusNotFound)
	case result.outcome == "source_unavailable":
		http.Error(w, "object storage is temporarily unavailable", http.StatusServiceUnavailable)
	case result.outcome == "busy":
		w.Header().Set("Retry-After", "1")
		http.Error(w, "too many renders in progress; retry shortly", http.StatusServiceUnavailable)
	case result.outcome == "limited":
		w.Header().Set("Retry-After", "1")
		http.Error(w, result.message, http.StatusTooManyRequests)
	default:
		if result.retryAfter {
			w.Header().Set("Retry-After", "1")
		}
		api.WriteProblem(w, api.NewProblem(result.status, "object_derive_failed", "Render failed",
			"the app's derive route did not return a storable object"))
	}
}

// writeRendered serves a rendered object, metered like a public read body. A
// HEAD gets the headers only.
func (d *deriver) writeRendered(w http.ResponseWriter, r *http.Request, result deriveRender, meter *renderMeter) {
	head := r.Method == http.MethodHead
	if meter != nil && meter.reserve != nil && !head {
		if err := meter.reserve(r.Context(), int64(len(result.body))); err != nil {
			if meter.refuse != nil {
				meter.refuse(w, err)
			} else {
				http.Error(w, "object storage is temporarily unavailable", http.StatusServiceUnavailable)
			}
			return
		}
	}
	h := w.Header()
	h.Set("Content-Type", result.contentType)
	h.Set("Content-Length", strconv.Itoa(len(result.body)))
	h.Set("X-Content-Type-Options", "nosniff")
	if result.outcome == "stored" {
		h.Set("Cache-Control", publicCacheControl)
		h.Set(api.ObjectDeriveOutcomeHeader, "rendered")
		if result.etag != "" {
			h.Set("ETag", result.etag)
		}
	} else {
		h.Set("Cache-Control", "no-store")
		h.Set(api.ObjectDeriveOutcomeHeader, "rendered-unstored")
	}
	w.WriteHeader(http.StatusOK)
	if meter != nil {
		meter.served = true
	}
	if head {
		return
	}
	body := io.Reader(bytes.NewReader(result.body))
	if meter != nil && meter.pace != nil {
		body = meter.pace(r.Context(), body)
	}
	n, _ := io.Copy(w, body)
	if meter != nil && meter.record != nil {
		meter.record(r.Context(), n)
	}
}

func (d *deriver) recentlyNotFound(key string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	until, ok := d.notFound[key]
	if !ok {
		return false
	}
	if d.cfg.Now().After(until) {
		delete(d.notFound, key)
		return false
	}
	return true
}

func (d *deriver) rememberNotFound(key string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.cfg.Now()
	if len(d.notFound) >= api.MaxObjectDeriveNotFoundEntries {
		for k, until := range d.notFound {
			if now.After(until) {
				delete(d.notFound, k)
			}
		}
		if len(d.notFound) >= api.MaxObjectDeriveNotFoundEntries {
			clear(d.notFound)
		}
	}
	d.notFound[key] = now.Add(api.ObjectDeriveNotFoundTTL)
}

// sourceExists HEADs the source object, counted as a provider request.
func (d *deriver) sourceExists(ctx context.Context, bucket state.ObjectBucket, source string) (bool, error) {
	backend, err := d.registry.Resolve(bucket.BackendID, bucket.BackendFingerprint)
	if err != nil {
		return false, err
	}
	signed, err := PresignObjectRead(ctx, backend.Provider, bucket.PhysicalName, http.MethodHead, source, 60)
	if err != nil {
		return false, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, signed.URL, nil)
	if err != nil {
		return false, err
	}
	for name, value := range signed.Headers {
		req.Header.Set(name, value)
	}
	if d.metrics != nil {
		if err := RecordGatewayProviderRequest(ctx, d.metrics, bucket.ID, d.cfg.Now(), d.registry.Accounting.AnonymousReadPolicy()); err != nil {
			return false, err
		}
	}
	resp, err := d.cfg.HTTPClient.Do(req)
	if err != nil {
		return false, err
	}
	_ = resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		return true, nil
	case http.StatusNotFound:
		return false, nil
	}
	return false, errors.New("object storage derive: source check answered " + resp.Status)
}

// renderRecorder keeps an app answer up to limit bytes.
type renderRecorder struct {
	header   http.Header
	status   int
	body     []byte
	limit    int64
	overflow bool
}

func (rr *renderRecorder) Header() http.Header { return rr.header }

// WriteHeader keeps the final status. Informational answers (103 Early
// Hints) come before it and are dropped.
func (rr *renderRecorder) WriteHeader(status int) {
	if rr.status == 0 && (status < 100 || status > 199) {
		rr.status = status
	}
}

func (rr *renderRecorder) Write(p []byte) (int, error) {
	if rr.status == 0 {
		rr.status = http.StatusOK
	}
	// Past the limit the body is discarded but accepted: an error would make
	// a reverse proxy abort the copy with a panic. The render still fails.
	need := int64(len(rr.body)) + int64(len(p))
	if rr.overflow || need > rr.limit {
		if !rr.overflow {
			rr.overflow = true
			rr.body = nil
		}
		return len(p), nil
	}
	// Grow by doubling but never past the limit, so a render holds at most
	// limit bytes.
	if need > int64(cap(rr.body)) {
		grown := make([]byte, len(rr.body), min(max(2*int64(cap(rr.body)), need, 4096), rr.limit))
		copy(grown, rr.body)
		rr.body = grown
	}
	rr.body = append(rr.body, p...)
	return len(p), nil
}

// Flush lets streaming apps write through the recorder.
func (rr *renderRecorder) Flush() {}

// renderHeadersKept are the only viewer headers a render carries. The result
// is stored and served to every viewer, so nothing that could pick a
// representation (Accept, Accept-Language, Accept-Encoding, User-Agent,
// cookies, credentials, conditionals, Range) may reach the app: only the
// request ID and the edge's client-address and scheme headers, which the app
// path uses for tracing, client limits and logs.
var renderHeadersKept = []string{api.RequestIDHeader, "CF-Connecting-IP", "X-Forwarded-For", "X-Real-IP",
	"X-Forwarded-Proto", "X-Forwarded-Host"}

// renderUserAgent identifies render requests to the app.
const renderUserAgent = "gregale-derive/1"

// renderRequest builds the request the app renders from: a fresh GET to the
// rule's route that keeps the viewer's host, peer and context values, and
// only the allow-listed headers.
func renderRequest(ctx context.Context, viewer *http.Request, bucket state.ObjectBucket, rule state.ObjectDeriveRule, values map[string]string, key, source string) *http.Request {
	u := *viewer.URL
	u.Path, u.RawPath, u.RawQuery, u.Fragment = rule.Route, "", api.ObjectDeriveQuery(values, source), ""
	req := (&http.Request{
		Method: http.MethodGet, URL: &u, Proto: viewer.Proto, ProtoMajor: viewer.ProtoMajor, ProtoMinor: viewer.ProtoMinor,
		Header: http.Header{}, Body: http.NoBody, Host: viewer.Host, RemoteAddr: viewer.RemoteAddr, TLS: viewer.TLS,
	}).WithContext(ctx)
	req.RequestURI = u.RequestURI()
	for _, name := range renderHeadersKept {
		if v := viewer.Header.Values(name); len(v) > 0 {
			req.Header[http.CanonicalHeaderKey(name)] = append([]string(nil), v...)
		}
	}
	req.Header.Set("User-Agent", renderUserAgent)
	req.Header.Set("Accept-Encoding", "identity")
	req.Header.Set(api.ObjectDeriveRuleHeader, rule.Name)
	req.Header.Set(api.ObjectDeriveBucketHeader, bucket.Name)
	req.Header.Set(api.ObjectDeriveKeyHeader, key)
	if source != "" {
		req.Header.Set(api.ObjectDeriveSourceHeader, source)
	}
	return req
}

// identityEncoding reports whether a body is stored as sent: the bucket keeps
// the object's bytes, not a content coding, so a compressed answer is refused.
func identityEncoding(contentEncoding string) bool {
	v := strings.TrimSpace(strings.ToLower(contentEncoding))
	return v == "" || v == "identity"
}

func (d *deriver) render(viewer *http.Request, bucket state.ObjectBucket, rule state.ObjectDeriveRule, values map[string]string, key, source string) deriveRender {
	// Validation refuses platform routes; a rule stored before that check
	// existed must not reach them either.
	if api.ObjectDeriveRouteReserved(rule.Route) {
		d.cfg.Metrics.count("failed")
		return deriveRender{status: http.StatusBadGateway, outcome: "failed"}
	}
	select {
	case d.slots <- struct{}{}:
		defer func() { <-d.slots }()
	default:
		d.cfg.Metrics.count("busy")
		return deriveRender{status: http.StatusServiceUnavailable, retryAfter: true, outcome: "busy"}
	}
	rec := d.callApp(viewer, bucket, rule, values, key, source)
	result := d.renderResult(bucket, key, rec)
	if result.outcome != "render" {
		return result
	}
	// The store has its own deadline, so a render that used most of its
	// budget is still kept rather than rendered again on the next view.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(viewer.Context()), api.ObjectDeriveStoreTimeout)
	defer cancel()
	etag, err := d.store(ctx, viewer, bucket, rule, key, result.contentType, result.body)
	if err != nil {
		d.cfg.Log.Warn("object derive store failed", "bucket_id", bucket.ID, "rule", rule.Name, "err", err)
		d.cfg.Metrics.count("unstored")
		result.outcome = "unstored"
		return result
	}
	d.cfg.Metrics.count("stored")
	result.etag, result.outcome = etag, "stored"
	return result
}

// callApp sends the render request through the app path and records the
// answer up to the rule's max_bytes. The render outlives the viewer that
// started it: others may share it.
func (d *deriver) callApp(viewer *http.Request, bucket state.ObjectBucket, rule state.ObjectDeriveRule, values map[string]string, key, source string) *renderRecorder {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(viewer.Context()), api.ObjectDeriveRenderTimeout)
	defer cancel()
	limit := effectiveDeriveMaxBytes(rule)
	if d.registry.MaxSinglePutBytes > 0 {
		limit = min(limit, d.registry.MaxSinglePutBytes)
	}
	rec := &renderRecorder{header: http.Header{}, limit: limit}
	started := time.Now()
	d.cfg.App.ServeHTTP(rec, renderRequest(ctx, viewer, bucket, rule, values, key, source))
	d.cfg.Metrics.observe(time.Since(started))
	return rec
}

// renderResult classifies the app's answer. Outcome "render" is a storable
// object; anything else is final.
func (d *deriver) renderResult(bucket state.ObjectBucket, key string, rec *renderRecorder) deriveRender {
	status := rec.status
	if status == 0 {
		status = http.StatusOK
	}
	switch {
	case status == http.StatusNotFound || status == http.StatusGone:
		d.cfg.Metrics.count("not_found")
		d.rememberNotFound(bucket.ID + "\x00" + key)
		return deriveRender{status: http.StatusNotFound, outcome: "not_found"}
	case status != http.StatusOK || rec.overflow || !identityEncoding(rec.header.Get("Content-Encoding")):
		d.cfg.Metrics.count("failed")
		return deriveRender{status: http.StatusBadGateway, outcome: "failed"}
	}
	contentType := normalizedContentType(rec.header.Get("Content-Type"))
	if contentType == "" || ValidateContentType(contentType) != nil || ActiveContentType(contentType) {
		d.cfg.Metrics.count("failed")
		return deriveRender{status: http.StatusBadGateway, outcome: "failed"}
	}
	// The recorder is not reused, so its buffer becomes the render.
	body := rec.body
	if noStoreResponse(rec.header.Get("Cache-Control")) {
		d.cfg.Metrics.count("no_store")
		return deriveRender{status: http.StatusOK, body: body, contentType: contentType, outcome: "no_store"}
	}
	return deriveRender{status: http.StatusOK, body: body, contentType: contentType, outcome: "render"}
}

func effectiveDeriveMaxBytes(rule state.ObjectDeriveRule) int64 {
	if rule.MaxBytes <= 0 {
		return api.ObjectDeriveDefaultMaxBytes
	}
	return rule.MaxBytes
}

func noStoreResponse(cacheControl string) bool {
	for _, directive := range strings.Split(strings.ToLower(cacheControl), ",") {
		name, _, _ := strings.Cut(strings.TrimSpace(directive), "=")
		if name == "no-store" || name == "private" {
			return true
		}
	}
	return false
}

// store writes a render through the tracked gateway write: admitted against
// the bucket, account and organization ceilings, receipted, recovered after
// a crash and announced as object.created like any write.
func (d *deriver) store(ctx context.Context, viewer *http.Request, bucket state.ObjectBucket, rule state.ObjectDeriveRule, key, contentType string, body []byte) (string, error) {
	backend, writer, err := d.storeBackend(ctx, bucket)
	if err != nil {
		return "", err
	}
	st := d.cfg.Store
	u := &uploadHandler{registry: d.registry, requestMetrics: d.metrics, now: d.cfg.Now, log: d.cfg.Log}
	intent := state.ObjectUploadCompletion{
		ID: NewWriteReceiptID(), AccountID: bucket.AccountID, AppID: bucket.AppID, BucketID: bucket.ID,
		SubjectID: state.ObjectDeriveSubject(rule.Name), Key: key, Bytes: int64(len(body)), ContentType: contentType,
		RequestID: viewer.Header.Get(api.RequestIDHeader), Status: "pending", QueueNodeSettlement: QueueOwnedNodeSettlement(backend.Provider),
	}
	intent.Protection.AdmitEventHolds = backend.ObjectLock.EventHolds
	c, err := st.BeginTrackedGatewayUpload(ctx, intent, d.registry.Accounting)
	if err != nil {
		return "", err
	}
	// The begin fences the key against other tracked writes. An object that
	// arrived while the app rendered (the customer's own upload) wins: the
	// render is served once, not stored over it.
	if exists, err := d.sourceExists(ctx, bucket, key); err != nil || exists {
		c.Status, c.ErrorCode = "failed", "derive_key_exists"
		if err != nil {
			c.ErrorCode = "derive_key_check_failed"
		}
		_, _ = u.finishTrackedUpload(ctx, st, c)
		return "", errors.Join(errDeriveKeyTaken, err)
	}
	if c.Encryption.Empty() {
		if c, err = d.dispatchRender(ctx, u, bucket, c); err != nil {
			return "", err
		}
	}
	return d.writeRender(ctx, u, writer, bucket, c, body)
}

var errDeriveKeyTaken = errors.New("object storage derive: the key was written while the app rendered")

// storeBackend resolves the bucket's writer and applies the object-lock
// admission every tracked app write makes (route delivery): a bucket that
// requires object lock, or a default event hold, on a backend that cannot
// apply it refuses the write.
func (d *deriver) storeBackend(ctx context.Context, bucket state.ObjectBucket) (Backend, TrackedObjectWriter, error) {
	backend, err := d.registry.Resolve(bucket.BackendID, bucket.BackendFingerprint)
	if err != nil {
		return backend, nil, err
	}
	writer, ok := backend.Provider.(TrackedObjectWriter)
	if !ok {
		return backend, nil, ErrUnsupported
	}
	locks, ok := d.cfg.Store.(state.ObjectBucketObjectLockStore)
	if !ok {
		return backend, nil, ErrUnavailable
	}
	if err := objectLockWriteAdmitted(ctx, locks, backend, bucket); err != nil {
		return backend, nil, err
	}
	return backend, writer, nil
}

// dispatchRender records the provider request and dispatches a plain
// (unencrypted) render's receipt; encrypted writes dispatch inside the write.
func (d *deriver) dispatchRender(ctx context.Context, u *uploadHandler, bucket state.ObjectBucket, c state.ObjectUploadCompletion) (state.ObjectUploadCompletion, error) {
	st := d.cfg.Store
	if d.metrics != nil {
		if err := RecordGatewayProviderRequest(ctx, d.metrics, bucket.ID, d.cfg.Now(), d.registry.Accounting); err != nil {
			c.Status, c.ErrorCode = "failed", "usage_unavailable"
			_, _ = u.finishTrackedUpload(ctx, st, c)
			return c, err
		}
	}
	dispatched, err := st.DispatchTrackedObjectUpload(ctx, c.AccountID, c.BucketID, c.ID)
	if err != nil {
		c.Status, c.ErrorCode = "failed", "dispatch_failed"
		_, _ = u.finishTrackedUpload(ctx, st, c)
		return c, err
	}
	return dispatched, nil
}

// writeRender writes the render's bytes and settles its receipt.
func (d *deriver) writeRender(ctx context.Context, u *uploadHandler, writer TrackedObjectWriter, bucket state.ObjectBucket, c state.ObjectUploadCompletion, body []byte) (string, error) {
	st := d.cfg.Store
	result, err := u.writeCapturedRouteUpload(ctx, st, writer, bucket, &c, bytes.NewReader(body))
	if err != nil && !errors.Is(err, ErrWriteRejected) || err == nil && !validUploadETag(result.ETag) {
		// Recovery settles the receipt from provider evidence.
		return "", errors.Join(ErrUnavailable, err)
	}
	c.Status, c.ETag = "completed", result.ETag
	c.VerifiedProtection, c.VerifiedEncryption, c.ProviderVersionID = result.VerifiedProtection, result.Encryption, result.ProviderVersionID
	c.RecoveryVersionsObserved = result.ProviderVersionID != "" && result.ProviderVersionID != "null"
	if err != nil {
		c.Status, c.ETag, c.ProviderVersionID, c.VerifiedProtection = "failed", "", "", ""
		c.VerifiedEncryption = api.ObjectEncryption{}
		c.ErrorCode = "provider_write_rejected"
	}
	done, err := u.finishTrackedUpload(ctx, st, c)
	if err != nil {
		return "", err
	}
	if done.Status != "completed" {
		return "", ErrWriteRejected
	}
	return done.ETag, nil
}
