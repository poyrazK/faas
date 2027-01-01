package whycopy

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// prod 2026-11-19: an app that listened on a hard-coded 8081 failed with
// only "didn't become ready in time"; the first fix names PORT.
func TestStartupTimeoutFixNamesThePortFirst(t *testing.T) {
	fix := catalog[api.CodeAppStartupTimeout].Fix
	first, _, _ := strings.Cut(fix, "\n")
	if !strings.Contains(first, "PORT") || !strings.Contains(first, "hard-coded port") {
		t.Fatalf("first fix bullet = %q", first)
	}
}

// Prod hunt r185: an app on another port was told no listener was found.
func TestPortMismatchNamesBothPorts(t *testing.T) {
	mismatch, ok := ParsePortMismatch("startup check failed: the app listens on port 3000, but this deployment routes to port 8080")
	if !ok || mismatch != (PortMismatch{Listens: "3000", Routed: "8080"}) {
		t.Fatalf("parsed %+v, %t", mismatch, ok)
	}
	if _, ok := ParsePortMismatch("no listener was found on port 8080"); ok {
		t.Fatal("a detail without two ports is not a mismatch")
	}
	found := false
	for code, render := range catalog {
		if render.Observed == nil {
			continue
		}
		why, fix := render.Observed(mismatch)
		if !strings.Contains(why, "listens on port 3000") {
			continue
		}
		found = true
		if !strings.Contains(why, "8080") || !strings.Contains(fix, "hosting.port: 3000") {
			t.Errorf("%s: why %q fix %q", code, why, fix)
		}
	}
	if !found {
		t.Fatal("no cause renders a port mismatch")
	}
}
