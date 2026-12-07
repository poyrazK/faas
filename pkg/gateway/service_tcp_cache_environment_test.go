// adr: 20261116192126 — a cache binding serves one environment (amendment 5).
package gateway

import (
	"context"
	"errors"
	"net/netip"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// Prod hunt 2026-12-05: a staging copy of a production app read and wrote
// the production cache, because the grant named the app and not the
// environment. The proxy now asks which environment the caller's deployment
// serves before it opens a session to a cache.
func TestServiceTCPProxyCacheEnvironment(t *testing.T) {
	cacheAddr := netip.MustParseAddr("198.19.0.11")
	tests := []struct {
		name      string
		caller    string
		allows    func(context.Context, string, string, string) (bool, error)
		want      string
		wantAsked bool
	}{
		{name: "other environment refused", caller: "api", want: "environment_denied", wantAsked: true,
			allows: func(context.Context, string, string, string) (bool, error) { return false, nil }},
		{name: "lookup failure refuses", caller: "api", want: "authorization_unavailable", wantAsked: true,
			allows: func(context.Context, string, string, string) (bool, error) { return false, errors.New("db down") }},
		{name: "bound environment passes", caller: "api", want: "release", wantAsked: true,
			allows: func(context.Context, string, string, string) (bool, error) { return true, nil }},
		{name: "cache's own handoff is not asked", caller: "cache", want: "release",
			allows: func(context.Context, string, string, string) (bool, error) { return false, nil }},
		{name: "unwired check admits", caller: "api", want: "release"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newTCPTestHarness(t)
			h.caller = tt.caller
			h.release = "gone" // stop a passing session before it waits for commands
			h.targets[cacheAddr] = ServiceTCPTarget{AppID: "cache", AccountID: "acct", Plan: api.PlanPro,
				TCPPorts: []int{6379}, IdleTimeout: 5 * time.Minute, Redis: true}
			asked := false
			if tt.allows != nil {
				h.proxy.cfg.CacheEnvironmentAllows = func(ctx context.Context, callerAppID, callerDeploymentID, cacheAppID string) (bool, error) {
					asked = true
					if callerDeploymentID != "api-dep" || cacheAppID != "cache" {
						t.Errorf("asked about caller deployment %q, cache %q", callerDeploymentID, cacheAppID)
					}
					return tt.allows(ctx, callerAppID, callerDeploymentID, cacheAppID)
				}
			}
			if _, reason := h.serve(t, "caller", "198.19.0.11:6379"); reason != tt.want {
				t.Fatalf("reason = %q, want %q", reason, tt.want)
			}
			if asked != tt.wantAsked {
				t.Fatalf("environment check asked = %v, want %v", asked, tt.wantAsked)
			}
			if tt.want != "release" && len(h.hops) != 0 {
				t.Fatalf("refused session reached the cache: %+v", h.hops)
			}
		})
	}
}

// A non-cache target never consults the cache environment check.
func TestServiceTCPProxyCacheEnvironmentSkipsOtherTargets(t *testing.T) {
	h := newTCPTestHarness(t)
	h.release = "gone"
	h.proxy.cfg.CacheEnvironmentAllows = func(context.Context, string, string, string) (bool, error) {
		t.Fatal("environment check asked for a non-cache target")
		return false, nil
	}
	if _, reason := h.serve(t, "caller", "198.19.0.7:5432"); reason != "release" {
		t.Fatalf("reason = %q, want release", reason)
	}
}

// A read-only `gregale redis connect` session (amendment 6) is decided per
// connection from the caller's address; a failed lookup refuses the session
// rather than admitting writes, and the cache's own handoff is not asked.
func TestServiceTCPProxyCacheReadOnlyLookup(t *testing.T) {
	cacheAddr := netip.MustParseAddr("198.19.0.11")
	for _, tt := range []struct {
		name, caller, release, want string
		wantAsked                   bool
	}{
		{name: "lookup failure refuses", caller: "api", want: "authorization_unavailable", wantAsked: true},
		{name: "cache's own handoff is not asked", caller: "cache", release: "gone", want: "release"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := newTCPTestHarness(t)
			h.caller = tt.caller
			h.release = tt.release
			h.targets[cacheAddr] = ServiceTCPTarget{AppID: "cache", AccountID: "acct", Plan: api.PlanPro,
				TCPPorts: []int{6379}, IdleTimeout: 5 * time.Minute, Redis: true}
			asked := ""
			h.proxy.cfg.CacheReadOnly = func(_ context.Context, remoteAddr string) (bool, error) {
				asked = remoteAddr
				return false, errors.New("db down")
			}
			if _, reason := h.serve(t, "caller", "198.19.0.11:6379"); reason != tt.want {
				t.Fatalf("reason = %q, want %q", reason, tt.want)
			}
			if (asked != "") != tt.wantAsked {
				t.Fatalf("read-only lookup asked with %q, want asked=%v", asked, tt.wantAsked)
			}
			if len(h.hops) != 0 {
				t.Fatalf("refused session reached the cache: %+v", h.hops)
			}
		})
	}
}
