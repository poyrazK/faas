package runpod

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	gpu "github.com/onebox-faas/faas/pkg/gpuendpoints"
	"github.com/onebox-faas/faas/pkg/gpuendpoints/providertest"
)

const testID = "0b0c6a52-7f0e-4a53-9d2c-3f6f0f0a1b2c"

func apply(t *testing.T, p *Provider, change func(*gpu.ApplyRequest)) (gpu.Observation, error) {
	t.Helper()
	request := gpu.ApplyRequest{EndpointID: testID, Generation: 1, Spec: testSpec()}
	if change != nil {
		change(&request)
	}
	return p.Apply(context.Background(), request)
}

func mustApply(t *testing.T, p *Provider, change func(*gpu.ApplyRequest)) gpu.Observation {
	t.Helper()
	seen, err := apply(t, p, change)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	return seen
}

func TestAdapterPassesTheQualificationKit(t *testing.T) {
	fake, provider, server := newFake(t)
	report, err := providertest.Check(context.Background(), provider, providertest.Options{
		Spec: testSpec(), Ready: 10 * time.Minute, Stop: 2 * time.Minute, Usage: 15 * time.Minute, Poll: 10 * time.Second,
		Client: server.Client(), Sleep: fake.advance, Now: fake.clock,
	})
	if err != nil {
		t.Fatal(err)
	}
	if report.UsageDelay < usageDelay {
		t.Fatalf("usage counted as final after %s", report.UsageDelay)
	}
	if len(fake.endpoints) != 0 {
		t.Fatal("the kit left an endpoint behind")
	}
}

func TestCreateSendsTheSpecification(t *testing.T) {
	fake, provider, _ := newFake(t)
	seen := mustApply(t, provider, func(r *gpu.ApplyRequest) {
		r.Secrets.Env = map[string]string{"HF_TOKEN": "hf_x", "PORT": "1"}
	})
	if seen.Status != gpu.ProviderReady || seen.Generation != 1 {
		t.Fatalf("observation %+v", seen)
	}
	got := fake.endpoints[0].settings
	env := got["env"].(map[string]any)
	if got["name"] != "gregale-"+testID || got["type"] != "LOAD_BALANCER" || env["HF_TOKEN"] != "hf_x" || env["PORT"] != "8080" || env["PORT_HEALTH"] != "8080" || env["HEALTH_CHECK_PATH"] != "/healthz" {
		t.Fatalf("settings %v", got)
	}
	workers := got["workers"].(map[string]any)
	if workers["min"] != 0.0 || workers["max"] != 2.0 || workers["idleTimeout"] != 60.0 || got["timeout"] != 300_000.0 {
		t.Fatalf("capacity %v, timeout %v", workers, got["timeout"])
	}
	if centers := got["dataCenterIds"].([]any); len(centers) != 2 || got["gpu"].(map[string]any)["pools"].([]any)[0] != "AMPERE_24" {
		t.Fatalf("placement %v on %v", centers, got["gpu"])
	}
}

func TestUnchangedSettingsMakeNoRelease(t *testing.T) {
	fake, provider, _ := newFake(t)
	id := mustApply(t, provider, nil).ResourceID
	known := func(r *gpu.ApplyRequest) { r.ResourceID = id }
	mustApply(t, provider, known)
	if patches := fake.count("PATCH"); patches != 0 {
		t.Fatalf("%d updates for unchanged settings", patches)
	}
	// Runpod lowers max workers of an unused endpoint after 7 and 14 days.
	fake.endpoints[0].settings["workers"].(map[string]any)["max"] = 0.0
	mustApply(t, provider, known)
	if fake.endpoints[0].maxWorkers() != 2 || fake.endpoints[0].releases != 1 {
		t.Fatalf("max workers %v after %d releases", fake.endpoints[0].maxWorkers(), fake.endpoints[0].releases)
	}
	mustApply(t, provider, func(r *gpu.ApplyRequest) {
		known(r)
		r.Secrets.Env = map[string]string{"MODEL": "b"}
	})
	if fake.endpoints[0].releases != 2 {
		t.Fatal("a changed environment made no release")
	}
}

func TestStaleWorkersKeepAnUpdatePending(t *testing.T) {
	fake, provider, _ := newFake(t)
	id := mustApply(t, provider, nil).ResourceID
	fake.endpoints[0].started, fake.stale = fake.now, true
	seen := mustApply(t, provider, func(r *gpu.ApplyRequest) { r.ResourceID, r.Generation = id, 2 })
	if seen.Status != gpu.ProviderPending || seen.Generation != 0 {
		t.Fatalf("observation %+v while a worker runs the old release", seen)
	}
}

func TestSuspendIsReadyOnlyWithoutWorkers(t *testing.T) {
	fake, provider, _ := newFake(t)
	id := mustApply(t, provider, nil).ResourceID
	fake.endpoints[0].started, fake.lingering = fake.now, true
	stop := func(r *gpu.ApplyRequest) { r.ResourceID, r.Suspended = id, true }
	if seen := mustApply(t, provider, stop); seen.Status != gpu.ProviderPending || fake.endpoints[0].maxWorkers() != 0 {
		t.Fatalf("observation %+v with a worker still running", seen)
	}
	fake.endpoints[0].stop(fake.now)
	if seen := mustApply(t, provider, stop); seen.Status != gpu.ProviderReady {
		t.Fatalf("observation %+v once stopped", seen)
	}
}

// A stop must reach Runpod even when the new image is refused.
func TestSuspendComesBeforeARejectedImage(t *testing.T) {
	fake, provider, _ := newFake(t)
	id := mustApply(t, provider, nil).ResourceID
	fake.fail["POST /registries"] = http.StatusBadRequest
	_, err := apply(t, provider, func(r *gpu.ApplyRequest) {
		r.ResourceID, r.Suspended = id, true
		r.Secrets.Registry = &gpu.RegistryAuth{Username: "u", Password: "p"}
	})
	if !errors.Is(err, gpu.ErrRejected) || fake.endpoints[0].maxWorkers() != 0 {
		t.Fatalf("error %v, max workers %v", err, fake.endpoints[0].maxWorkers())
	}
}

func TestVanishedEndpointIsGoneAndCanBeMadeAgain(t *testing.T) {
	fake, provider, _ := newFake(t)
	first := mustApply(t, provider, nil).ResourceID
	fake.endpoints = nil // removed by hand at Runpod
	if _, err := apply(t, provider, func(r *gpu.ApplyRequest) { r.ResourceID = first }); !errors.Is(err, gpu.ErrGone) {
		t.Fatalf("error %v, want ErrGone", err)
	}
	// The same settings within a day: Runpod refuses the used key.
	if again := mustApply(t, provider, nil).ResourceID; again == first {
		t.Fatalf("made %s again", again)
	}
}

func TestAnotherEndpointIsNeverTouched(t *testing.T) {
	fake, provider, _ := newFake(t)
	id := mustApply(t, provider, nil).ResourceID
	fake.endpoints[0].settings["name"] = "someone-else"
	if _, err := apply(t, provider, func(r *gpu.ApplyRequest) { r.ResourceID = id }); !errors.Is(err, gpu.ErrConflict) {
		t.Fatalf("error %v, want ErrConflict", err)
	}
	if result, err := provider.Delete(context.Background(), gpu.DeleteRequest{EndpointID: testID, ResourceID: id}); err != nil || !result.Gone || len(fake.endpoints) != 1 {
		t.Fatalf("delete %+v %v left %d endpoints", result, err, len(fake.endpoints))
	}
}

func TestDeleteRemovesEveryCopyAndTheLogin(t *testing.T) {
	fake, provider, _ := newFake(t)
	login := func(password string) func(*gpu.ApplyRequest) {
		return func(r *gpu.ApplyRequest) { r.Secrets.Registry = &gpu.RegistryAuth{Username: "u", Password: password} }
	}
	mustApply(t, provider, login("one"))
	mustApply(t, provider, login("two"))
	if len(fake.logins) != 1 || len(fake.endpoints) != 1 {
		t.Fatalf("%d logins, %d endpoints", len(fake.logins), len(fake.endpoints))
	}
	for id, stored := range fake.logins {
		if stored["password"] != "two" || fake.endpoints[0].settings["registry"] != id {
			t.Fatalf("login %v, endpoint uses %v", stored, fake.endpoints[0].settings["registry"])
		}
	}
	// A lost create answer left two more, spread over list pages.
	for range 2 {
		copied := map[string]any{"name": "gregale-" + testID, "workers": map[string]any{"max": 1.0}}
		fake.mu.Lock()
		recorder := &discard{header: http.Header{}}
		fake.create(recorder, "lost-"+time.Now().String(), copied)
		fake.mu.Unlock()
	}
	request := gpu.DeleteRequest{EndpointID: testID}
	if result, err := provider.Delete(context.Background(), request); err != nil || result.Gone {
		t.Fatalf("first delete %+v %v; Gone needs a check that finds nothing", result, err)
	}
	if result, err := provider.Delete(context.Background(), request); err != nil || !result.Gone {
		t.Fatalf("second delete %+v %v", result, err)
	}
	if len(fake.endpoints) != 0 || len(fake.logins) != 0 {
		t.Fatalf("%d endpoints and %d logins left", len(fake.endpoints), len(fake.logins))
	}
}

type discard struct{ header http.Header }

func (d *discard) Header() http.Header         { return d.header }
func (d *discard) Write(b []byte) (int, error) { return len(b), nil }
func (d *discard) WriteHeader(int)             {}

func TestUsageCoversEarlierResourcesInOneCall(t *testing.T) {
	fake, provider, _ := newFake(t)
	hour := fake.now.Truncate(time.Hour)
	start := fake.now
	fake.deleted = []*fakeEndpoint{{id: "old", spans: [][2]time.Time{{start, start.Add(90 * time.Second)}}}}
	fake.endpoints = []*fakeEndpoint{
		{id: "new", settings: map[string]any{}, spans: [][2]time.Time{{start, start.Add(30 * time.Second)}}},
		{id: "other", settings: map[string]any{}, spans: [][2]time.Time{{start, start.Add(time.Hour)}}},
	}
	fake.advance(10 * time.Minute)
	var group sync.WaitGroup
	for range 20 {
		group.Go(func() {
			usage, err := provider.Usage(context.Background(), gpu.UsageRequest{EndpointID: testID, ResourceIDs: []string{"old", "new"}, Start: hour, End: fake.clock()})
			if err != nil || usage.GPUMilliseconds != 120_000 || !usage.CompleteThrough.Equal(fake.clock().Add(-usageDelay)) {
				t.Errorf("usage %+v %v", usage, err)
			}
		})
	}
	group.Wait()
	if calls := fake.count("GET /billing/serverless"); calls != 1 {
		t.Fatalf("%d billing calls for one sweep", calls)
	}
	fake.advance(usageTTL)
	if _, err := provider.Usage(context.Background(), gpu.UsageRequest{Start: hour, End: fake.clock()}); err != nil || fake.count("GET /billing/serverless") != 2 {
		t.Fatalf("old figures were used again: %v", err)
	}
}

func TestUsageRefusesRecordsOfAnotherHour(t *testing.T) {
	fake, provider, _ := newFake(t)
	fake.deleted = []*fakeEndpoint{{id: "old", spans: [][2]time.Time{{fake.now, fake.now.Add(time.Minute)}}}}
	fake.billing = func(record map[string]any) {
		record["startTime"] = record["startTime"].(time.Time).Add(-24 * time.Hour)
	}
	fake.advance(time.Minute)
	if _, err := provider.Usage(context.Background(), gpu.UsageRequest{Start: fake.clock().Truncate(time.Hour), End: fake.clock()}); err == nil {
		t.Fatal("a daily record was billed as an hour")
	}
}

func TestErrorsAreClassifiedWithoutTheirText(t *testing.T) {
	for status, rejected := range map[int]bool{400: true, 422: true, 401: false, 403: false, 429: false, 500: false} {
		fake, provider, _ := newFake(t)
		fake.fail["POST /serverless"] = status
		_, err := apply(t, provider, nil)
		if err == nil || errors.Is(err, gpu.ErrRejected) != rejected {
			t.Errorf("status %d: %v", status, err)
		} else if strings.Contains(err.Error(), "hf_private") {
			t.Errorf("status %d shows a customer value: %v", status, err)
		}
	}
}

func TestProviderSecretReferencesAreRejected(t *testing.T) {
	fake, provider, _ := newFake(t)
	_, err := apply(t, provider, func(r *gpu.ApplyRequest) {
		r.Secrets.Env = map[string]string{"X": "a{{ RUNPOD_SECRET_ours }}"}
	})
	if !errors.Is(err, gpu.ErrRejected) || len(fake.calls) != 0 {
		t.Fatalf("error %v after calls %v", err, fake.calls)
	}
}

func TestTargetUsesTheRequestKeyOnly(t *testing.T) {
	_, provider, _ := newFake(t)
	target, err := provider.Target(context.Background(), gpu.TargetRequest{ResourceID: "abc123"})
	if err != nil || target.Authorization != "Bearer "+testRequestKey {
		t.Fatalf("target: %v", err)
	}
	for _, id := range []string{"", "evil.example/", "a.b"} {
		if _, err := provider.Target(context.Background(), gpu.TargetRequest{ResourceID: id}); err == nil {
			t.Errorf("ID %q made a target", id)
		}
	}
}

func TestNewChecksTheBackendEntry(t *testing.T) {
	good := func(string) string { return "" }
	if _, err := New(testBackend(), good); err != nil {
		t.Fatalf("a daemon without keys must still place endpoints: %v", err)
	}
	for name, change := range map[string]func(*gpu.BackendConfig){
		"no data centers":  func(c *gpu.BackendConfig) { c.Settings = nil },
		"bad data center":  func(c *gpu.BackendConfig) { c.Settings["data-centers"] = "US-KS-2, CA" },
		"unknown setting":  func(c *gpu.BackendConfig) { c.Settings["api-url"] = "https://evil.example" },
		"zero workers":     func(c *gpu.BackendConfig) { c.Settings["max-workers"] = "0" },
		"no request key":   func(c *gpu.BackendConfig) { delete(c.SecretEnv, "request-key") },
		"one key for both": func(c *gpu.BackendConfig) { c.SecretEnv["request-key"] = "RP_MANAGE" },
	} {
		config := testBackend()
		change(&config)
		if _, err := New(config, testEnv); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	keyless, err := New(testBackend(), good)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := keyless.Apply(context.Background(), gpu.ApplyRequest{EndpointID: testID, Spec: testSpec()}); !errors.Is(err, gpu.ErrUnavailable) {
		t.Fatalf("apply without a key: %v", err)
	}
}
