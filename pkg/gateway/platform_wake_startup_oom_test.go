package gateway

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/sched"
)

// startupOOMBackend reports, like the schedd client does for a response
// carrying startup_oom, that the app ran out of memory while an instance this
// admission booted came up. oomInstance "" marks the admitted instance itself;
// any other value marks a sibling the request is not routed to.
// grace marks the same instance as a cold boot inside the snapshot grace, as
// the client does for a response carrying snapshot_grace.
type startupOOMBackend struct {
	*fakeBackend
	oom         bool
	grace       bool
	oomInstance string
}

func (b *startupOOMBackend) Admit(ctx context.Context, app, deployment, scope, trigger string, maximum int) (string, WakeMethod, bool, error) {
	wakeID, method, atCapacity, err := b.fakeBackend.Admit(ctx, app, deployment, scope, trigger, maximum)
	if err == nil && !atCapacity && (b.oom || b.grace) {
		instance := b.oomInstance
		if instance == "" {
			b.mu.Lock()
			instance = b.targets[len(b.targets)-1].InstanceID
			b.mu.Unlock()
		}
		if b.oom {
			sched.NoteStartupOOM(ctx, instance)
		}
		if b.grace {
			sched.NoteSnapshotGrace(ctx, instance)
		}
	}
	return wakeID, method, atCapacity, err
}

// stampedNoContent answers 204 after stamping the first upstream byte, as the
// production forwarders do (recordForwardedFirstByte). A wake without the
// stamp has no platform interval and is excluded (ADR-20261219122834).
func stampedNoContent() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recordForwardedFirstByte(r.Context())
		w.WriteHeader(http.StatusNoContent)
	})
}

// metricLineValue returns the value of the exposition line that starts with
// prefix, failing when no such line exists so a renamed or unregistered
// series cannot pass a zero assertion.
func metricLineValue(t *testing.T, m *Metrics, prefix string) int {
	t.Helper()
	for _, line := range strings.Split(bodyForHistogram(t, m), "\n") {
		if !strings.HasPrefix(line, prefix) {
			continue
		}
		var n int
		if _, err := fmt.Sscanf(strings.TrimSpace(strings.TrimPrefix(line, prefix)), "%d", &n); err != nil {
			t.Fatalf("parse %q: %v", line, err)
		}
		return n
	}
	t.Fatalf("metric line %q missing", prefix)
	return 0
}

// TestPlatformWakeExcludesStartupOOM: a wake whose app the kernel OOM-killed
// while it booted (2026-11-23: 4 gunicorn workers in a 256 MB VM held every
// cold boot until the kill, 2.9-4.9 s) is the app's latency. It stays out of
// the platform wake SLO histogram and its phase breakdown, is counted as
// excluded, and still lands in the app's own wake latency — also when the
// final pick routes the request to an instance other than the OOM-killed one.
func TestPlatformWakeExcludesStartupOOM(t *testing.T) {
	for _, tc := range []struct {
		name               string
		oom                bool
		oomInstance        string
		platform, excluded int
	}{
		{name: "startup oom", oom: true, platform: 0, excluded: 1},
		{name: "startup oom on a sibling", oom: true, oomInstance: "sibling", platform: 0, excluded: 1},
		{name: "healthy wake", oom: false, platform: 1, excluded: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, fixture, _ := newTestHandler(t)
			h.backend = &startupOOMBackend{fakeBackend: fixture, oom: tc.oom, oomInstance: tc.oomInstance}
			h.WithForwarding(func(Target) http.Handler {
				return stampedNoContent()
			})
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://"+fixture.host+"/", nil))
			if rec.Code != http.StatusNoContent {
				t.Fatalf("status = %d, want %d", rec.Code, http.StatusNoContent)
			}
			for prefix, want := range map[string]int{
				"gateway_platform_wake_latency_seconds_count ":                tc.platform,
				`gateway_platform_wake_excluded_total{reason="startup_oom"} `: tc.excluded,
				"gateway_wake_latency_seconds_count ":                         1,
			} {
				if got := metricLineValue(t, h.metrics, prefix); got != want {
					t.Errorf("%s= %d, want %d", prefix, got, want)
				}
			}
		})
	}
}

// TestPlatformWakeExcludesSnapshotGrace: a wake schedd reports inside the
// snapshot grace cold-booted within the first minute after its deployment's
// snapshot on that node stopped being usable, while the platform makes it
// again (2026-11-30: one parked app's cold boots set the public p95 at
// 4.9 s). It stays out of the platform wake SLO, is counted as excluded, and
// still lands in the app's own wake latency. A startup OOM keeps its own
// reason.
func TestPlatformWakeExcludesSnapshotGrace(t *testing.T) {
	for _, tc := range []struct {
		name                   string
		oom, grace             bool
		platform, oomN, graceN int
	}{
		{name: "cold boot inside the grace", grace: true, graceN: 1},
		{name: "startup oom inside the grace", oom: true, grace: true, oomN: 1},
		{name: "cold boot after the grace", platform: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, fixture, _ := newTestHandler(t)
			h.backend = &startupOOMBackend{fakeBackend: fixture, oom: tc.oom, grace: tc.grace}
			h.WithForwarding(func(Target) http.Handler {
				return stampedNoContent()
			})
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://"+fixture.host+"/", nil))
			if rec.Code != http.StatusNoContent {
				t.Fatalf("status = %d, want %d", rec.Code, http.StatusNoContent)
			}
			for prefix, want := range map[string]int{
				"gateway_platform_wake_latency_seconds_count ":                   tc.platform,
				`gateway_platform_wake_excluded_total{reason="startup_oom"} `:    tc.oomN,
				`gateway_platform_wake_excluded_total{reason="snapshot_grace"} `: tc.graceN,
				"gateway_wake_latency_seconds_count ":                            1,
			} {
				if got := metricLineValue(t, h.metrics, prefix); got != want {
					t.Errorf("%s= %d, want %d", prefix, got, want)
				}
			}
		})
	}
}

// TestPlatformWakeExcludesUnstampedFirstByte: a wake whose first upstream
// byte was never stamped has no platform interval (spec §6.3). The gateway's
// fallback times the whole request, the rest of the application response
// included (2026-12-19: one such wake helped flip the status page). It stays
// out of the platform wake SLO and its over-target count, is counted as
// excluded, and still lands in the app's own wake latency. A startup OOM
// keeps its own reason (ADR-20261219122834).
func TestPlatformWakeExcludesUnstampedFirstByte(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		stamp, oom                bool
		platform, unstamped, oomN int
	}{
		{name: "unstamped", unstamped: 1},
		{name: "unstamped startup oom", oom: true, oomN: 1},
		{name: "stamped", stamp: true, platform: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, fixture, _ := newTestHandler(t)
			h.backend = &startupOOMBackend{fakeBackend: fixture, oom: tc.oom}
			h.WithForwarding(func(Target) http.Handler {
				if tc.stamp {
					return stampedNoContent()
				}
				return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
			})
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://"+fixture.host+"/", nil))
			if rec.Code != http.StatusNoContent {
				t.Fatalf("status = %d, want %d", rec.Code, http.StatusNoContent)
			}
			for prefix, want := range map[string]int{
				"gateway_platform_wake_latency_seconds_count ":                         tc.platform,
				`gateway_platform_wake_excluded_total{reason="first_byte_unstamped"} `: tc.unstamped,
				`gateway_platform_wake_excluded_total{reason="startup_oom"} `:          tc.oomN,
				"gateway_wake_latency_seconds_count ":                                  1,
			} {
				if got := metricLineValue(t, h.metrics, prefix); got != want {
					t.Errorf("%s= %d, want %d", prefix, got, want)
				}
			}
			if body := bodyForHistogram(t, h.metrics); strings.Contains(body, "gateway_platform_wake_over_target_total{") {
				t.Errorf("over-target counted for a fast or excluded wake:\n%s", body)
			}
		})
	}
}
