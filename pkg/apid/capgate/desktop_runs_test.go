// adr: 20261215080439 amendment 4 — with desktop_runs off for an account,
// starting and listing runs are hidden, and one run can still be read and
// cancelled, so a run in progress can be stopped.
// adr: 20261223230500 §6 — one-call browser runs have a flag of their own.
package capgate

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/productcap"
)

func TestDesktopRunsFlagLeavesReadAndCancel(t *testing.T) {
	catalog, err := productcap.Load()
	if err != nil {
		t.Fatal(err)
	}
	g := New(catalog, nil)
	for pattern, want := range map[string]string{
		"GET /v1/browser-runs":                                 "browser-runs",
		"GET /v1/desktop-runs":                                 "desktop-runs",
		"POST /v1/browser-runs":                                "browser-runs",
		"POST /v1/browser-recipes":                             "browser-runs",
		"POST /v1/browser-run-batches":                         "browser-runs",
		"PUT /v1/browser-run-schedules/{name}":                 "browser-runs",
		"POST /v1/desktop-runs":                                "desktop-runs",
		"POST /v1/desktop-run-batches":                         "desktop-runs",
		"GET /v1/desktop-run-batches/{id}":                     "desktop-runs",
		"PUT /v1/desktop-run-schedules/{name}":                 "desktop-runs",
		"POST /v1/sandboxes/{id}/runs":                         "desktop-runs",
		"GET /v1/sandboxes/{id}/runs":                          "desktop-runs",
		"GET /v1/sandboxes/{id}/runs/{run_id}":                 "agents",
		"POST /v1/sandboxes/{id}/runs/{run_id}/cancel":         "agents",
		"GET /v1/sandboxes/{id}/runs/{run_id}/files/{name...}": "agents",
	} {
		if got, _ := g.Capability(pattern); got != want {
			t.Errorf("%s is owned by %q, want %q", pattern, got, want)
		}
	}
}
