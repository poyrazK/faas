package objectstorage

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// deriveTestProvider serves GETs of written keys, HEADs of seeded sources,
// and records tracked writes.
type deriveTestProvider struct {
	publicReadTestProvider
	mu      sync.Mutex
	objects map[string]string
	types   map[string]string
	receipt map[string]string
	writes  int
}

func (p *deriveTestProvider) PresignObjectRead(_ context.Context, _ string, method, key string, _ int64) (SignedRequest, error) {
	return SignedRequest{URL: p.endpoint + "/" + key, Method: method}, nil
}

func (p *deriveTestProvider) WriteTrackedObject(_ context.Context, _, key, receipt string, body io.Reader, size int64, metadata ObjectMetadata) (UploadResult, error) {
	b, err := io.ReadAll(body)
	if err != nil || int64(len(b)) != size {
		return UploadResult{}, ErrConflict
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.objects[key], p.types[key], p.receipt[key] = string(b), metadata.ContentType, receipt
	p.writes++
	return UploadResult{ETag: `"etag-` + key + `"`}, nil
}

func (p *deriveTestProvider) ConfirmTrackedObject(_ context.Context, _, key, receipt string, size int64) (UploadResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.receipt[key] != receipt || int64(len(p.objects[key])) != size {
		return UploadResult{}, ErrConflict
	}
	return UploadResult{ETag: `"etag-` + key + `"`}, nil
}

func (p *deriveTestProvider) serve(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimPrefix(r.URL.Path, "/")
	p.mu.Lock()
	body, ok := p.objects[key]
	ct := p.types[key]
	p.mu.Unlock()
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("ETag", `"etag-`+key+`"`)
	if r.Method == http.MethodGet {
		_, _ = io.WriteString(w, body)
	}
}

type deriveFixture struct {
	store    *state.MemStore
	provider *deriveTestProvider
	bucket   state.ObjectBucket
	backend  [2]string // ID, fingerprint
	handler  http.Handler
	appCalls atomic.Int32
	app      func(w http.ResponseWriter, r *http.Request)
	rules    *deriveTestRules
}

// deriveTestRules reads the store's rules and can fail on demand.
type deriveTestRules struct {
	store *state.MemStore
	fail  atomic.Bool
	reads atomic.Int32
}

func (r *deriveTestRules) ListRenderableObjectDeriveRules(ctx context.Context, accountID, appID, bucketID string) ([]state.ObjectDeriveRule, error) {
	r.reads.Add(1)
	if r.fail.Load() {
		return nil, errors.New("database unavailable")
	}
	return r.store.ListRenderableObjectDeriveRules(ctx, accountID, appID, bucketID)
}

func newDeriveFixture(t *testing.T, forward http.Handler) *deriveFixture {
	t.Helper()
	ctx := context.Background()
	f := &deriveFixture{}
	f.provider = &deriveTestProvider{objects: map[string]string{"cat.png": "original"}, types: map[string]string{"cat.png": "image/png"}, receipt: map[string]string{}}
	server := httptest.NewServer(http.HandlerFunc(f.provider.serve))
	t.Cleanup(server.Close)
	f.provider.endpoint = server.URL
	registry, err := NewRegistry(Config{
		Accounting:    &api.ObjectStoragePolicy{MaxAccountBytes: 1 << 30, MaxBucketBytes: 1 << 30, MaxAccountKeys: 1000, MaxMonthlyCostMillicents: 1 << 30, MaxMonthlyRequests: 1000, MaxMonthlyEgressBytes: 1 << 30, MaxMonthlyAuthorizations: 1000, MaxReportAgeSeconds: 3600},
		DefaultRegion: "us-east-1", Defaults: map[string]string{"us-east-1": "test"},
		Backends: []BackendConfig{{ID: "test", Driver: "s3", Region: "us-east-1", Namespace: "test", Endpoint: "https://storage.test", S3Region: "us-east-1"}},
	}, func(string) string { return "" }, map[string]Factory{"s3": func(BackendConfig, func(string) string) (Provider, error) { return f.provider, nil }})
	if err != nil {
		t.Fatal(err)
	}
	backend, err := registry.Default("us-east-1")
	if err != nil {
		t.Fatal(err)
	}
	f.backend = [2]string{backend.ID, backend.Fingerprint}
	f.store = state.NewMemStore()
	f.rules = &deriveTestRules{store: f.store}
	account, err := f.store.CreateAccount(ctx, "derive@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := f.store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "media-app", Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	f.bucket, err = f.store.ReserveObjectBucket(ctx, state.ObjectBucket{
		ID: uuid.NewString(), AccountID: account.ID, AppID: app.ID, Name: "media", Scope: "default", Region: "us-east-1",
		BackendID: backend.ID, BackendFingerprint: backend.Fingerprint, PhysicalName: "gregale-media", PublicRead: true, ServeAt: "/img",
	}, api.DefaultObjectBucketsPerApp)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.ClaimObjectBucket(ctx, account.ID, app.ID, f.bucket.ID, "token", "provisioning"); err != nil {
		t.Fatal(err)
	}
	if err := f.store.FinishObjectBucket(ctx, f.bucket.ID, "token", "ready"); err != nil {
		t.Fatal(err)
	}
	if err := f.store.ClaimObjectInventory(ctx, f.bucket.ID, "inventory"); err != nil {
		t.Fatal(err)
	}
	if err := f.store.FinishObjectInventory(ctx, f.bucket.ID, "inventory", 0, 0); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := f.store.RecordObjectUsageReport(ctx, api.ObjectStorageUsageReport{AccountID: account.ID, BackendID: backend.ID, BackendFingerprint: backend.Fingerprint, Source: "test", PeriodStart: state.ObjectStoragePeriod(now), ObservedAt: now}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.ReplaceObjectDeriveRules(ctx, account.ID, app.ID, f.bucket.ID, api.ObjectDeriveManagedByAPI, []state.ObjectDeriveRule{{
		ID: uuid.NewString(), Name: "thumbs", Pattern: "w{width}/{key...}", Route: "/_derive/thumb", Source: "{key}",
		Values: map[string][]string{"width": {"100", "200"}}, MaxBytes: 64, Enabled: true,
	}}); err != nil {
		t.Fatal(err)
	}
	f.app = func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/webp")
		_, _ = io.WriteString(w, "thumb:"+r.URL.Query().Get("width")+":"+r.URL.Query().Get("source"))
	}
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.appCalls.Add(1)
		f.app(w, r)
	})
	f.handler, err = NewPublicReadHandler(PublicReadConfig{
		Store: f.store, Registry: registry, RequestMetrics: f.store, Accounting: f.store, AppsDomain: "apps.example", Next: next,
		Derive: &DeriveConfig{Rules: f.rules, Store: f.store, Forward: forward, HTTPClient: server.Client()},
	})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *deriveFixture) get(path string, header ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "http://media-app.apps.example"+path, nil)
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	res := httptest.NewRecorder()
	f.handler.ServeHTTP(res, req)
	return res
}

func TestDeriveRendersOnceThenServesFromTheBucket(t *testing.T) {
	f := newDeriveFixture(t, nil)
	var seen *http.Request
	f.app = func(w http.ResponseWriter, r *http.Request) {
		seen = r
		w.Header().Set("Content-Type", "image/webp")
		_, _ = io.WriteString(w, "thumb:"+r.URL.Query().Get("width")+":"+r.URL.Query().Get("source"))
	}
	res := f.get("/img/w200/cat.png", "Cookie", "session=secret", "Authorization", "Bearer x", "X-Gregale-Derive-Key", "forged",
		"Accept", "image/avif", "Accept-Language", "fr", "Accept-Encoding", "gzip, br", "User-Agent", "Safari",
		api.RequestIDHeader, "req-1", "X-Forwarded-For", "203.0.113.9")
	if res.Code != http.StatusOK || res.Body.String() != "thumb:200:cat.png" {
		t.Fatalf("render = %d %q", res.Code, res.Body.String())
	}
	// Only allow-listed headers reach the app: the stored object must not
	// depend on whichever viewer triggered the render.
	for name, want := range map[string]string{"Accept": "", "Accept-Language": "", "Accept-Encoding": "identity", "User-Agent": renderUserAgent,
		api.RequestIDHeader: "req-1", "X-Forwarded-For": "203.0.113.9"} {
		if got := seen.Header.Get(name); got != want {
			t.Errorf("render request %s = %q, want %q", name, got, want)
		}
	}
	// The rendered body is metered like a public read's body.
	metrics, err := f.store.ListObjectStorageProviderRequestMetrics(context.Background(), f.backend[0], f.backend[1], time.Now().UTC())
	if err != nil || len(metrics) != 1 || metrics[0].EgressBytes != int64(len("thumb:200:cat.png")) {
		t.Fatalf("egress metrics = %+v, err=%v", metrics, err)
	}
	if res.Header().Get(api.ObjectDeriveOutcomeHeader) != "rendered" || res.Header().Get("Cache-Control") != publicCacheControl || res.Header().Get("Content-Type") != "image/webp" {
		t.Fatalf("headers = %v", res.Header())
	}
	if seen.URL.Path != "/_derive/thumb" || seen.Header.Get("Cookie") != "" || seen.Header.Get("Authorization") != "" ||
		seen.Header.Get(api.ObjectDeriveKeyHeader) != "w200/cat.png" || seen.Header.Get(api.ObjectDeriveRuleHeader) != "thumbs" ||
		seen.Header.Get(api.ObjectDeriveSourceHeader) != "cat.png" || seen.Header.Get(api.ObjectDeriveBucketHeader) != "media" {
		t.Fatalf("render request = %s %v", seen.URL, seen.Header)
	}
	if got := f.provider.objects["w200/cat.png"]; got != "thumb:200:cat.png" {
		t.Fatalf("stored = %q", got)
	}
	receipts, err := f.store.ListObjectDeriveReceipts(context.Background(), f.bucket.AccountID, f.bucket.ID, state.ObjectDeriveSubject("thumbs"), "", 10)
	if err != nil || len(receipts) != 1 || receipts[0].Key != "w200/cat.png" || receipts[0].ETag != `"etag-w200/cat.png"` {
		t.Fatalf("receipts = %+v %v", receipts, err)
	}
	again := f.get("/img/w200/cat.png")
	if again.Code != http.StatusOK || again.Body.String() != "thumb:200:cat.png" || again.Header().Get(api.ObjectDeriveOutcomeHeader) != "" {
		t.Fatalf("second read = %d %q %v", again.Code, again.Body.String(), again.Header())
	}
	if f.appCalls.Load() != 1 {
		t.Fatalf("app called %d times, want once", f.appCalls.Load())
	}
}

func TestDeriveRefusesWithoutWakingTheApp(t *testing.T) {
	f := newDeriveFixture(t, nil)
	for _, path := range []string{"/img/w300/cat.png", "/img/w200/missing.png", "/img/unmatched.png"} {
		if res := f.get(path); res.Code != http.StatusNotFound {
			t.Errorf("%s = %d", path, res.Code)
		}
	}
	if f.appCalls.Load() != 0 {
		t.Fatalf("app woke %d times", f.appCalls.Load())
	}
}

func TestDeriveAppAnswers(t *testing.T) {
	for name, tc := range map[string]struct {
		app        func(w http.ResponseWriter, r *http.Request)
		code       int
		stored     bool
		outcome    string
		secondCall bool
	}{
		"not found remembered": {func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) }, http.StatusNotFound, false, "", false},
		"active type": {func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, "<script>")
		}, http.StatusBadGateway, false, "", true},
		"too large": {func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "image/png")
			_, _ = io.WriteString(w, strings.Repeat("x", 65))
		}, http.StatusBadGateway, false, "", true},
		"server error": {func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) }, http.StatusBadGateway, false, "", true},
		"compressed": {func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "image/png")
			w.Header().Set("Content-Encoding", "gzip")
			_, _ = io.WriteString(w, "\x1f\x8b")
		}, http.StatusBadGateway, false, "", true},
		"no store": {func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "image/png")
			w.Header().Set("Cache-Control", "private, max-age=60")
			_, _ = io.WriteString(w, "p")
		}, http.StatusOK, false, "rendered-unstored", true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newDeriveFixture(t, nil)
			f.app = tc.app
			res := f.get("/img/w100/cat.png")
			if res.Code != tc.code || res.Header().Get(api.ObjectDeriveOutcomeHeader) != tc.outcome {
				t.Fatalf("= %d %q %v", res.Code, res.Body.String(), res.Header())
			}
			if strings.Contains(res.Body.String(), "<script>") {
				t.Fatal("app body leaked")
			}
			if _, ok := f.provider.objects["w100/cat.png"]; ok != tc.stored {
				t.Fatalf("stored = %v", ok)
			}
			f.get("/img/w100/cat.png")
			if want := map[bool]int32{true: 2, false: 1}[tc.secondCall]; f.appCalls.Load() != want {
				t.Fatalf("app calls = %d, want %d", f.appCalls.Load(), want)
			}
		})
	}
}

func TestDeriveForwardsFromAComputeEdge(t *testing.T) {
	forwarded := 0
	f := newDeriveFixture(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		forwarded++
		w.WriteHeader(http.StatusTeapot)
	}))
	if res := f.get("/img/w200/cat.png"); res.Code != http.StatusTeapot || forwarded != 1 || f.appCalls.Load() != 0 {
		t.Fatalf("= %d forwarded %d app %d", res.Code, forwarded, f.appCalls.Load())
	}
	if res := f.get("/img/w999/cat.png"); res.Code != http.StatusNotFound || forwarded != 1 {
		t.Fatalf("refused value forwarded: %d %d", res.Code, forwarded)
	}
}

func TestDeriveSharesConcurrentRenders(t *testing.T) {
	f := newDeriveFixture(t, nil)
	release := make(chan struct{})
	f.app = func(w http.ResponseWriter, _ *http.Request) {
		<-release
		w.Header().Set("Content-Type", "image/png")
		_, _ = io.WriteString(w, "t")
	}
	var wg sync.WaitGroup
	codes := make(chan int, 5)
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes <- f.get("/img/w100/cat.png").Code
		}()
	}
	time.Sleep(100 * time.Millisecond)
	close(release)
	wg.Wait()
	close(codes)
	// Viewers waiting on one render share it: none is refused by the
	// render budget the first one spent.
	for code := range codes {
		if code != http.StatusOK {
			t.Fatalf("code = %d", code)
		}
	}
	if f.appCalls.Load() != 1 || f.provider.writes != 1 {
		t.Fatalf("app calls %d writes %d, want one each", f.appCalls.Load(), f.provider.writes)
	}
}

func (f *deriveFixture) head(path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodHead, "http://media-app.apps.example"+path, nil)
	res := httptest.NewRecorder()
	f.handler.ServeHTTP(res, req)
	return res
}

func TestDeriveRendersOnHead(t *testing.T) {
	f := newDeriveFixture(t, nil)
	res := f.head("/img/w200/cat.png")
	if res.Code != http.StatusOK || res.Body.Len() != 0 || res.Header().Get("Content-Length") != strconv.Itoa(len("thumb:200:cat.png")) {
		t.Fatalf("head = %d %q %v", res.Code, res.Body.String(), res.Header())
	}
	if got := f.get("/img/w200/cat.png"); got.Code != http.StatusOK || got.Body.String() != "thumb:200:cat.png" || f.appCalls.Load() != 1 {
		t.Fatalf("get after head = %d %q, app calls %d", got.Code, got.Body.String(), f.appCalls.Load())
	}
}

func TestDeriveDoesNotRememberAMissingSource(t *testing.T) {
	f := newDeriveFixture(t, nil)
	if res := f.get("/img/w200/new.png"); res.Code != http.StatusNotFound {
		t.Fatalf("missing source = %d", res.Code)
	}
	f.provider.mu.Lock()
	f.provider.objects["new.png"], f.provider.types["new.png"] = "src", "image/png"
	f.provider.mu.Unlock()
	if res := f.get("/img/w200/new.png"); res.Code != http.StatusOK || f.appCalls.Load() != 1 {
		t.Fatalf("after the source upload = %d, app calls %d", res.Code, f.appCalls.Load())
	}
}

func TestDeriveNeverRendersAPlatformRoute(t *testing.T) {
	f := newDeriveFixture(t, nil)
	// A rule stored before route validation refused platform paths.
	if _, err := f.store.ReplaceObjectDeriveRules(context.Background(), f.bucket.AccountID, f.bucket.AppID, f.bucket.ID, api.ObjectDeriveManagedByAPI, []state.ObjectDeriveRule{{
		ID: uuid.NewString(), Name: "thumbs", Pattern: "w{width}/{key...}", Route: "/v1/internal/metrics", Enabled: true,
	}}); err != nil {
		t.Fatal(err)
	}
	if res := f.get("/img/w200/cat.png"); res.Code != http.StatusBadGateway || f.appCalls.Load() != 0 {
		t.Fatalf("platform route = %d, app calls %d", res.Code, f.appCalls.Load())
	}
}

func TestDeriveStopsWhenThePlanNoLongerRunsAppCode(t *testing.T) {
	f := newDeriveFixture(t, nil)
	if err := f.store.UpdateAccountPlan(context.Background(), f.bucket.AccountID, api.PlanFree); err != nil {
		t.Fatal(err)
	}
	if res := f.get("/img/w200/cat.png"); res.Code != http.StatusNotFound || f.appCalls.Load() != 0 {
		t.Fatalf("free plan = %d, app calls %d", res.Code, f.appCalls.Load())
	}
}

func TestDeriveSurvivesAPanickingApp(t *testing.T) {
	for name, value := range map[string]any{"abort": http.ErrAbortHandler, "bug": "boom"} {
		t.Run(name, func(t *testing.T) {
			f := newDeriveFixture(t, nil)
			f.app = func(http.ResponseWriter, *http.Request) { panic(value) }
			if res := f.get("/img/w100/cat.png"); res.Code != http.StatusBadGateway {
				t.Fatalf("panicking app = %d", res.Code)
			}
			if _, ok := f.provider.objects["w100/cat.png"]; ok {
				t.Fatal("a panicked render was stored")
			}
		})
	}
}

func TestDeriveRemembersAFailedRuleRead(t *testing.T) {
	f := newDeriveFixture(t, nil)
	f.rules.fail.Store(true)
	for range 3 {
		if res := f.get("/img/w200/cat.png"); res.Code != http.StatusNotFound {
			t.Fatalf("rules unavailable = %d", res.Code)
		}
	}
	if f.rules.reads.Load() != 1 || f.appCalls.Load() != 0 {
		t.Fatalf("rule reads %d app calls %d, want one read and no render", f.rules.reads.Load(), f.appCalls.Load())
	}
}

func TestDeriveKeepsAnObjectWrittenDuringTheRender(t *testing.T) {
	f := newDeriveFixture(t, nil)
	f.app = func(w http.ResponseWriter, _ *http.Request) {
		// The customer uploads the key while the app renders it.
		f.provider.mu.Lock()
		f.provider.objects["w100/cat.png"], f.provider.types["w100/cat.png"] = "customer", "image/png"
		f.provider.mu.Unlock()
		w.Header().Set("Content-Type", "image/webp")
		_, _ = io.WriteString(w, "render")
	}
	res := f.get("/img/w100/cat.png")
	if res.Code != http.StatusOK || res.Body.String() != "render" || res.Header().Get(api.ObjectDeriveOutcomeHeader) != "rendered-unstored" {
		t.Fatalf("= %d %q %v", res.Code, res.Body.String(), res.Header())
	}
	f.provider.mu.Lock()
	got, writes := f.provider.objects["w100/cat.png"], f.provider.writes
	f.provider.mu.Unlock()
	if got != "customer" || writes != 0 {
		t.Fatalf("object = %q after %d writes, want the customer's untouched", got, writes)
	}
}

func TestDeriveWaitsPastEarlyHints(t *testing.T) {
	f := newDeriveFixture(t, nil)
	f.app = func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Link", "</style.css>; rel=preload")
		w.WriteHeader(http.StatusEarlyHints)
		w.Header().Set("Content-Type", "image/webp")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "hinted")
	}
	if res := f.get("/img/w100/cat.png"); res.Code != http.StatusOK || res.Body.String() != "hinted" {
		t.Fatalf("= %d %q", res.Code, res.Body.String())
	}
}

func TestRenderRecorderHoldsAtMostItsLimit(t *testing.T) {
	rec := &renderRecorder{header: http.Header{}, limit: 5000}
	for range 5 {
		_, _ = rec.Write(make([]byte, 1000))
	}
	if rec.overflow || len(rec.body) != 5000 || cap(rec.body) != 5000 {
		t.Fatalf("len %d cap %d overflow %v", len(rec.body), cap(rec.body), rec.overflow)
	}
	_, _ = rec.Write([]byte{1})
	if !rec.overflow || rec.body != nil {
		t.Fatal("over the limit kept the body")
	}
}

func TestDeriveBusyIsNotBlamedOnTheApp(t *testing.T) {
	res := httptest.NewRecorder()
	(&deriver{}).write(res, httptest.NewRequest(http.MethodGet, "/", nil), deriveRender{status: http.StatusServiceUnavailable, retryAfter: true, outcome: "busy"}, nil)
	if res.Code != http.StatusServiceUnavailable || res.Header().Get("Retry-After") == "" || strings.Contains(res.Body.String(), "object_derive_failed") {
		t.Fatalf("busy = %d %v %q", res.Code, res.Header(), res.Body.String())
	}
}
