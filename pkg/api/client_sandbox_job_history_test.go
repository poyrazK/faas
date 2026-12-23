package api_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxJobDefinitionHistoryClient(t *testing.T) {
	control := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.RequestURI() {
		case "GET /v1/sandbox-job-definitions/ci/history":
			_, _ = w.Write([]byte(`{"name":"ci","items":[{"revision":7,"previous_active_revision":5,"method":"promotion","published_at":"2026-12-15T20:00:00Z","published_by":"key:example","protection":{"require_draft":true,"require_passing_gate":true,"max_runtime_growth_percent":10},"gate":{"outcome":"passed","checks":[{"metric":"median_command_ms","limit":0}],"matching":{"pairs":[{"current_job_id":"a","baseline_job_id":"b"}]}}}],"next_before_revision":7}`))
		case "GET /v1/sandbox-job-definitions/ci/history?before_revision=7&limit=2":
			_, _ = w.Write([]byte(`{"name":"ci","items":[{"revision":5,"method":"rollback","restored_from_revision":1},{"revision":1,"method":"legacy"}]}`))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
		}
	}))
	defer control.Close()
	c := api.NewClient(control.URL, "test")
	first, err := c.GetSandboxJobDefinitionHistory(t.Context(), "ci")
	if err != nil || len(first.Items) != 1 || first.NextBeforeRevision != 7 {
		t.Fatalf("first page %+v %v", first, err)
	}
	p := first.Items[0]
	if p.PreviousActiveRevision != 5 || p.PublishedAt == nil || p.PublishedBy != "key:example" || p.Protection == nil || !p.Protection.RequirePassingGate || p.Gate == nil || p.Gate.Matching == nil || len(p.Gate.Matching.Pairs) != 1 || p.Gate.Matching.Pairs[0].BaselineJobID != "b" {
		t.Fatalf("promotion %+v", p)
	}
	second, err := c.GetSandboxJobDefinitionHistoryWithOptions(t.Context(), "ci", api.SandboxJobDefinitionHistoryOptions{Limit: 2, BeforeRevision: first.NextBeforeRevision})
	if err != nil || len(second.Items) != 2 || second.Items[0].RestoredFromRevision != 1 || second.Items[1].PublishedAt != nil || second.NextBeforeRevision != 0 {
		t.Fatalf("second page %+v %v", second, err)
	}
	if _, err := c.GetSandboxJobDefinitionHistory(t.Context(), "../ci"); err == nil {
		t.Fatal("invalid name reached the server")
	}
	for _, o := range []api.SandboxJobDefinitionHistoryOptions{{Limit: -1}, {Limit: 51}, {BeforeRevision: -1}, {BeforeRevision: 257}} {
		if _, err := c.GetSandboxJobDefinitionHistoryWithOptions(t.Context(), "ci", o); err == nil {
			t.Fatalf("accepted %+v", o)
		}
	}
}
