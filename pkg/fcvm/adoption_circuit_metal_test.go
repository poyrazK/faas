//go:build linux && metal

package fcvm

// adr: 201 per-app egress circuit breaker
// adr: 20261017 vmmd restart adoption

// Kinds of TestMetalAdoptionKinds for an app whose upstream circuits are open
// when vmmd dies. The surviving namespace still rejects what the dead vmmd
// pushed; the successor must adopt the guest and leave exactly the current
// set in it.

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/netns"
)

const (
	adoptionCircuitApp    = "app-adopt-circuit"
	adoptionCircuitPrefix = "circuit-"
	adoptionCircuitV4     = "203.0.113.9 . 5432"
	adoptionCircuitV6     = "2001:db8::1 . 5432"
)

func adoptionCircuitOpenSet() netns.EgressCircuitSnapshot {
	return netns.EgressCircuitSnapshot{Revision: 1,
		Targets: []netns.EgressCircuitTarget{circuitTarget("203.0.113.9", 5432), circuitTarget("2001:db8::1", 5432)}}
}

func testAdoptionCircuitKinds(t *testing.T) {
	for _, tc := range []struct {
		name, kind string
		// v4 and v6 say whether each circuit still rejects after adoption.
		v4, v6, enabled, applied bool
	}{
		{name: "both still open", kind: "circuit-open", v4: true, v6: true, enabled: true, applied: true},
		{name: "one closed during the restart", kind: "circuit-one-closed", v4: true, enabled: true, applied: true},
		{name: "all closed during the restart", kind: "circuit-closed", enabled: true, applied: true},
		{name: "policy unreadable at adoption", kind: "circuit-unreadable", enabled: true},
		{name: "breaker switched off", kind: "circuit-breaker-off", applied: true},
	} {
		t.Run("open circuits, "+tc.name, func(t *testing.T) {
			res := runAdoptionKind(t, tc.kind)
			for key, want := range map[string]any{
				"adopted": true, "same_pid": true, "api_after_adoption": "Running", "destroyed": true,
				"before_v4": true, "before_v6": true, "after_v4": tc.v4, "after_v6": tc.v6, "rules": true,
				"enabled": tc.enabled, "applied": tc.applied,
			} {
				if res[key] != want {
					t.Errorf("%s = %v, want %v", key, res[key], want)
				}
			}
			// The next push from schedd reaches the adopted guest. With the
			// breaker off schedd pushes nothing.
			if tc.enabled && (res["pushed_v4"] != true || res["pushed_v6"] != false || res["pushed_applied"] != true) {
				t.Errorf("push after adoption: %v", res)
			}
			if t.Failed() {
				t.Fatalf("result: %v", res)
			}
		})
	}
}

// bootOpenCircuits is the old vmmd's part: an app guest with both circuits
// open in its namespace.
func bootOpenCircuits(ctx context.Context, m *Manager, instance, base, layer string) (*Instance, error) {
	m.WithEgressCircuitBreaker(true).WithEgressCircuitSource(func(context.Context, string) (netns.EgressCircuitSnapshot, error) {
		return adoptionCircuitOpenSet(), nil
	})
	return m.Wake(ctx, WakeRequest{Instance: instance, AppID: adoptionCircuitApp, BaseKey: base, LayerKey: layer,
		VcpuCount: 1, MemSizeMiB: 256, Plan: api.PlanPro})
}

// adoptionCircuitSuccessor configures the successor as cmd/vmmd does, before
// it adopts, and records what the namespace rejects at that point.
func adoptionCircuitSuccessor(ctx context.Context, m *Manager, kind string, g adoptionExperimentGuest, res map[string]any) {
	// The namespace's name is not bound in this mount namespace until
	// adoption, so go through the guest.
	recordAdoptionCircuits(ctx, g, "before", res)
	if kind == "circuit-breaker-off" {
		m.WithEgressCircuitBreaker(false)
		return
	}
	m.WithEgressCircuitBreaker(true).WithEgressCircuitSource(func(context.Context, string) (netns.EgressCircuitSnapshot, error) {
		current := adoptionCircuitOpenSet()
		switch kind {
		case "circuit-one-closed":
			current.Revision, current.Targets = 2, current.Targets[:1]
		case "circuit-closed":
			current.Revision, current.Targets = 2, nil
		case "circuit-unreadable":
			return netns.EgressCircuitSnapshot{}, errors.New("database unavailable")
		}
		return current, nil
	})
}

func checkAdoptedCircuits(ctx context.Context, m *Manager, g adoptionExperimentGuest, rep AdoptionDryRunReport, res map[string]any) {
	res["adopted"] = rep.Adopted == 1 && m.HasInstanceOwnership(g.Instance)
	pid, ok := m.InstancePID(g.Instance)
	res["same_pid"] = ok && pid == g.PID
	res["api_after_adoption"] = apiState(ctx, g)
	recordAdoptionCircuits(ctx, g, "after", res)
	res["rules"] = true
	for _, family := range []string{"ip", "ip6"} {
		out, err := exec.CommandContext(ctx, "ip", "netns", "exec", g.Netns, "nft", "list", "chain", family, "faas", "forward").CombinedOutput()
		if err != nil || !strings.Contains(string(out), "@"+netns.EgressCircuitSetName) {
			res["rules"] = family + ": " + string(out)
		}
	}
	status, _ := m.EgressCircuitStatus(g.Instance)
	res["enabled"], res["applied"] = status.Enabled, status.Applied
	if status.Enabled {
		next := adoptionCircuitOpenSet()
		next.Revision, next.Targets = 3, next.Targets[:1]
		if _, err := m.UpdateEgressCircuitRevision(ctx, adoptionCircuitApp, next); err != nil {
			res["push_error"] = err.Error()
		}
		recordAdoptionCircuits(ctx, g, "pushed", res)
		status, _ = m.EgressCircuitStatus(g.Instance)
		res["pushed_applied"] = status.Applied
	}
	if err := m.Destroy(ctx, g.Instance); err != nil {
		res["destroy_error"] = err.Error()
		return
	}
	res["destroyed"] = true
}

// recordAdoptionCircuits reads both live sets. A set that cannot be read is
// recorded as the error, which equals neither true nor false.
func recordAdoptionCircuits(ctx context.Context, g adoptionExperimentGuest, when string, res map[string]any) {
	for _, f := range []struct{ key, family, element string }{{"_v4", "ip", adoptionCircuitV4}, {"_v6", "ip6", adoptionCircuitV6}} {
		out, err := exec.CommandContext(ctx, "nsenter", "--net="+filepath.Join("/proc", strconv.Itoa(g.PID), "ns", "net"), "nft", "-n", "list", "set", f.family, "faas", netns.EgressCircuitSetName).CombinedOutput()
		if err != nil {
			res[when+f.key] = err.Error() + ": " + string(out)
			continue
		}
		res[when+f.key] = strings.Contains(string(out), f.element)
	}
}
