package capgate

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/productcap"
)

// The runs capabilities route answers every plan, so a Free account learns its
// plan is not entitled (plan_entitled: false) instead of getting a 404. The
// rest of the executions API stays behind the disposable-runs preview flag.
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
	for _, pattern := range []string{"GET /v1/executions/{id}", "POST /v2/executions", "DELETE /v1/executions/{id}"} {
		if capability, _ := g.Capability(pattern); capability != "disposable-runs" {
			t.Fatalf("%s is owned by %q, want disposable-runs", pattern, capability)
		}
		if g.Allowed(pattern, free) {
			t.Fatalf("%s is allowed without disposable_runs", pattern)
		}
	}
}
