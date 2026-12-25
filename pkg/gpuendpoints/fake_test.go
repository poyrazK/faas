package gpuendpoints

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/migrations"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
)

const (
	gpuMigration = "20261224103409455_gpu_endpoints.sql"
	providerRate = int64(100_000) // $1.00 per GPU-hour, $1.05 to customers
	testRegion   = "us-east"
)

// fakeProvider runs endpoints in memory. busy workers accrue usage on the
// test clock until the endpoint is suspended or deleted.
type fakeProvider struct {
	mu           sync.Mutex
	clock        *testClock
	capabilities Capabilities
	resources    map[string]*fakeResource // the newest per endpoint
	made         []*fakeResource
	usageLag     time.Duration
	applyErr     error
	loseAnswer   bool
	usageErr     error
	pending      bool
	duringApply  func()
	applies      []ApplyRequest
}

type fakeResource struct {
	id        string
	workers   int
	spans     []fakeSpan
	suspended bool
	gone      bool
}

type fakeSpan struct {
	workers    int
	start, end time.Time
}

func (f *fakeProvider) Capabilities() Capabilities { return f.capabilities }

func (f *fakeProvider) Apply(_ context.Context, request ApplyRequest) (Observation, error) {
	if hook := f.takeHook(); hook != nil {
		hook()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.applies = append(f.applies, request)
	if f.applyErr != nil {
		return Observation{}, f.applyErr
	}
	resource := f.resources[request.EndpointID]
	if request.ResourceID != "" && (resource == nil || resource.gone) {
		return Observation{}, ErrGone
	}
	if resource == nil || resource.gone {
		resource = &fakeResource{id: fmt.Sprintf("res-%d", len(f.made)+1)}
		f.resources[request.EndpointID], f.made = resource, append(f.made, resource)
	}
	resource.suspended = request.Suspended
	if request.Suspended {
		f.setWorkers(resource, 0)
	}
	if f.loseAnswer {
		return Observation{}, errors.New("connection reset")
	}
	status := ProviderReady
	if f.pending {
		status = ProviderPending
	}
	return Observation{ResourceID: resource.id, Status: status, Generation: request.Generation}, nil
}

func (f *fakeProvider) takeHook() func() {
	f.mu.Lock()
	defer f.mu.Unlock()
	hook := f.duringApply
	f.duringApply = nil
	return hook
}

func (f *fakeProvider) Delete(_ context.Context, request DeleteRequest) (DeleteResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if resource := f.resources[request.EndpointID]; resource != nil {
		f.setWorkers(resource, 0)
		resource.gone = true
	}
	return DeleteResult{Gone: true}, nil
}

func (f *fakeProvider) Usage(_ context.Context, request UsageRequest) (Usage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.usageErr != nil {
		return Usage{}, f.usageErr
	}
	complete := f.clock.now().Add(-f.usageLag)
	usage := Usage{CompleteThrough: complete}
	end := request.End
	if complete.Before(end) {
		end = complete
	}
	// Like a provider that knows a deleted resource by its own ID only.
	var spans []fakeSpan
	for _, resource := range f.made {
		if slices.Contains(request.ResourceIDs, resource.id) {
			spans = append(spans, resource.spans...)
		}
	}
	for _, span := range spans {
		from, to := span.start, span.end
		if to.IsZero() {
			to = f.clock.now()
		}
		if from.Before(request.Start) {
			from = request.Start
		}
		if to.After(end) {
			to = end
		}
		if to.After(from) {
			usage.GPUMilliseconds += int64(span.workers) * to.Sub(from).Milliseconds()
		}
	}
	return usage, nil
}

func (f *fakeProvider) Target(_ context.Context, request TargetRequest) (Target, error) {
	return Target{URL: "https://gpu.example/" + request.ResourceID, Authorization: "Bearer secret"}, nil
}

func (f *fakeProvider) setWorkers(resource *fakeResource, workers int) {
	now := f.clock.now()
	if last := len(resource.spans) - 1; last >= 0 && resource.spans[last].end.IsZero() {
		resource.spans[last].end = now
	}
	if workers > 0 {
		resource.spans = append(resource.spans, fakeSpan{workers: workers, start: now})
	}
	resource.workers = workers
}

// load puts workers on the endpoint, as customer traffic would.
func (f *fakeProvider) load(t *testing.T, endpointID string, workers int) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	resource := f.resources[endpointID]
	if resource == nil || resource.suspended || resource.gone {
		t.Fatalf("endpoint %s cannot take traffic", endpointID)
	}
	f.setWorkers(resource, workers)
}

func (f *fakeProvider) workers(endpointID string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.resources[endpointID].workers
}

type testClock struct {
	mu sync.Mutex
	at time.Time
}

func (c *testClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *testClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = c.at.Add(d)
}

type fixture struct {
	t        *testing.T
	pool     *pgxpool.Pool
	service  *Service
	provider *fakeProvider
	clock    *testClock
	account  string
	mu       sync.Mutex
	policy   Policy
}

func (f *fixture) setPolicy(change func(*Policy)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	next := f.policy
	next.ProviderRates = map[string]map[GPUClass]int64{"backend-a": {GPU24GB: providerRate}}
	change(&next)
	f.policy = next
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	pool := pgtest.Open(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `CREATE TABLE accounts (id uuid PRIMARY KEY, status text NOT NULL DEFAULT 'active', deletion_requested_at timestamptz)`); err != nil {
		t.Fatal(err)
	}
	raw, err := migrations.FS.ReadFile(gpuMigration)
	if err != nil {
		t.Fatal(err)
	}
	if err := pgtest.ExecMigration(ctx, t, pool, string(raw), true); err != nil {
		t.Fatalf("apply migration: %v", err)
	}
	f := &fixture{t: t, pool: pool, account: uuid.NewString(), clock: &testClock{at: time.Date(2027, 1, 10, 9, 20, 0, 0, time.UTC)}}
	if _, err := pool.Exec(ctx, `INSERT INTO accounts (id) VALUES ($1)`, f.account); err != nil {
		t.Fatal(err)
	}
	f.provider = &fakeProvider{clock: f.clock, resources: map[string]*fakeResource{}, capabilities: goodCapabilities()}
	registry, err := NewRegistry(testConfig(), noEnv, map[string]Factory{"fake": f.factory})
	if err != nil {
		t.Fatal(err)
	}
	f.setPolicy(func(p *Policy) { p.Enabled = true })
	f.service, err = NewService(registry, NewStore(pool), Options{Now: f.clock.now, MaxEndpoints: func(context.Context, string) (int, error) { return 3, nil }, Seal: testSeal, Open: testOpen, Policy: func() Policy {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.policy
	}})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) factory(BackendConfig, func(string) string) (Provider, error) {
	return f.provider, nil
}

func (f *fixture) create(name string, spec Spec) Endpoint {
	f.t.Helper()
	endpoint, err := f.service.Create(context.Background(), f.account, name, spec, Secrets{})
	if err != nil {
		f.t.Fatalf("create %s: %v", name, err)
	}
	return endpoint
}

func (f *fixture) sweep() {
	f.t.Helper()
	if _, err := f.service.Sweep(context.Background()); err != nil {
		f.t.Fatalf("sweep: %v", err)
	}
}

// run sweeps every step for the given time.
func (f *fixture) run(total, step time.Duration) {
	f.t.Helper()
	for elapsed := time.Duration(0); elapsed < total; elapsed += step {
		f.clock.advance(step)
		f.sweep()
	}
}

func (f *fixture) get(id string) Endpoint {
	f.t.Helper()
	endpoint, err := f.service.Get(context.Background(), f.account, id)
	if err != nil {
		f.t.Fatalf("get: %v", err)
	}
	return endpoint
}

func (f *fixture) want(id string, state State, suspended SuspendReason) Endpoint {
	f.t.Helper()
	endpoint := f.get(id)
	if endpoint.State != state || endpoint.Suspended != suspended {
		f.t.Fatalf("endpoint is %s/%q (error %q), want %s/%q", endpoint.State, endpoint.Suspended, endpoint.LastErrorCode, state, suspended)
	}
	return endpoint
}

func (f *fixture) spent(endpoint Endpoint) int64 {
	f.t.Helper()
	spent, err := f.service.SpendThisMonth(context.Background(), endpoint)
	if err != nil {
		f.t.Fatal(err)
	}
	return spent
}

// testSeal keeps the namespace beside the encoded plaintext: enough to show
// that nothing is stored or accepted unsealed.
func testSeal(_ context.Context, namespace string, plaintext []byte) ([]byte, error) {
	return []byte(namespace + "|" + base64.StdEncoding.EncodeToString(plaintext)), nil
}

func testOpen(_ context.Context, sealed []byte) (string, []byte, error) {
	namespace, encoded, _ := strings.Cut(string(sealed), "|")
	plaintext, err := base64.StdEncoding.DecodeString(encoded)
	return namespace, plaintext, err
}

func noEnv(string) string { return "" }

func goodCapabilities() Capabilities {
	return Capabilities{GPUClasses: []GPUClass{GPU24GB, GPU80GB}, MaxWorkers: 10, HTTPIngress: true, UsageAfterDelete: true, PrivateImages: true, MaxRequestTimeoutSeconds: 600}
}

func testConfig() Config {
	return Config{
		Backends:  []BackendConfig{{ID: "backend-a", Driver: "fake", Region: testRegion, Namespace: "team", SecretEnv: map[string]string{"api-key": "GPU_KEY"}}},
		Placement: map[string][]string{testRegion: {"backend-a"}},
	}
}

func testSpec() Spec {
	return Spec{
		Region: testRegion, GPUClass: GPU24GB, Image: "registry.example/model@sha256:" + strings.Repeat("a", 64), Port: 8080, HealthPath: "/healthz",
		MaxWorkers: 2, IdleTimeoutSeconds: 60, RequestTimeoutSeconds: 300, MonthlySpendCapMillicents: 1_000_000,
	}
}
