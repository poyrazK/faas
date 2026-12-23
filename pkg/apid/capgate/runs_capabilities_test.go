package capgate

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/productcap"
)

// The runs capabilities route answers every plan, so a Free account learns its
// plan is not entitled (plan_entitled: false) instead of getting a 404. The
// rest of the executions API is released with disposable-runs, which is beta on
// the paid plans, and its extensions stay behind their own preview flag.
func TestRunsCapabilitiesAnswerAccountsWithoutTheRunsFlag(t *testing.T) {
	catalog, err := productcap.Load()
	if err != nil {
		t.Fatal(err)
	}
	g := New(catalog, nil)
	free := platformflags.Subject{AccountID: "44444444-4444-4444-8444-444444444444", Plan: "free"}
	if !g.Allowed("GET /v1/executions/capabilities", free) {
		t.Fatal("GET /v1/executions/capabilities is hidden from an account without disposable_runs")
	}
	hobby := platformflags.Subject{AccountID: "55555555-5555-4555-8555-555555555555", Plan: "hobby"}
	for _, tc := range []struct {
		pattern, capability string
		released            bool
	}{
		{"GET /v1/executions/{id}", "disposable-runs", true},
		{"DELETE /v1/executions/{id}", "disposable-runs", true},
		{"POST /v1/executions/{id}/artifact-grants", "disposable-runs", true},
		{"POST /v2/executions", "run-extensions", false},
		{"POST /v1/execution-files", "run-extensions", false},
		{"POST /v1/run-tasks", "run-extensions", false},
	} {
		if capability, _ := g.Capability(tc.pattern); capability != tc.capability {
			t.Fatalf("%s is owned by %q, want %s", tc.pattern, capability, tc.capability)
		}
		// The gate releases a beta to every plan; the handlers answer Free with
		// the plan refusal.
		for _, subject := range []platformflags.Subject{free, hobby} {
			if g.Allowed(tc.pattern, subject) != tc.released {
				t.Fatalf("%s allowed on %s = %v, want %v", tc.pattern, subject.Plan, !tc.released, tc.released)
			}
		}
	}
}
