package main_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func deployEventHistoryPreviewArgs(t *testing.T, report api.EventRoutingImpactResponse) []string {
	t.Helper()
	dir := eventTestDirectory(t)
	writeEventTestFile(t, filepath.Join(dir, "gregale.yaml"), `event_triggers:
  - source: billing.*
    type: invoice.paid
    filter: '{"data":{"amount":{"$gt":200}}}'
`)
	writeEventTestFile(t, filepath.Join(dir, "package.json"), `{"scripts":{"start":"node server.js"}}`)
	writeEventTestFile(t, filepath.Join(dir, "server.js"), "require('http').createServer((req, res) => res.end('ok')).listen(process.env.PORT || 8080)\n")
	const from = "2026-10-06T09:00:00Z"
	const until = "2026-10-06T10:00:00Z"
	fallback := eventFixturePreviewHandler(t, false)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/apps/invoice-worker/event-subscriptions/impact-preview" {
			fallback(w, r)
			return
		}
		var req api.EventRoutingImpactRequest
		if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&req) != nil || req.From.Format(time.RFC3339) != from || req.Until.Format(time.RFC3339) != until ||
			req.Limit != 3 || len(req.EventSubscriptions) != 1 || req.EventSubscriptions[0].Source != "billing.*" || string(req.EventSubscriptions[0].Filter) != `{"data":{"amount":{"$gt":200}}}` {
			t.Errorf("unexpected impact preview request: method=%s %+v", r.Method, req)
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		response := report
		response.From, response.Until, response.CutoffAt = req.From, req.Until, req.Until
		_ = json.NewEncoder(w).Encode(response)
	}))
	t.Cleanup(server.Close)
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_events_test")
	return []string{"deploy", "--name", "invoice-worker", "--worktree", "--event-history-from", from, "--event-history-until", until, "--event-history-limit", "3"}
}

func TestDeployEventHistoryReportsAndEnforcesBudget(t *testing.T) {
	invoiceReport := api.EventRoutingImpactResponse{
		ExaminedCount: 3, ActiveMatchCount: 2, ProposedMatchCount: 1,
		LostEventCount: 1, LossReasons: map[string]int{"content_filter_mismatch": 1},
		Examples: []api.EventRoutingImpactExample{{EventID: "invoice-150", EventSource: "billing.us", ReceiptURL: "/v1/events/receipt?id=invoice-150&source=billing.us"}},
	}
	truncated := invoiceReport
	truncated.Truncated = true
	for _, tc := range []struct {
		name   string
		report api.EventRoutingImpactResponse
		flags  []string
		status string
		code   string
		budget int
	}{
		{name: "advisory by default", report: invoiceReport},
		{name: "strict budget", report: invoiceReport, flags: []string{"--max-event-loss=0"}, status: "failed", code: "event_loss_budget_exceeded"},
		{name: "exactly at budget", report: invoiceReport, flags: []string{"--max-event-loss=1"}, status: "passed", budget: 1},
		{name: "truncated within budget", report: truncated, flags: []string{"--max-event-loss=1"}, status: "inconclusive", code: "event_loss_scan_truncated", budget: 1},
		{name: "empty scan", flags: []string{"--max-event-loss=0"}, status: "inconclusive", code: "event_loss_scan_empty"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := append(deployEventHistoryPreviewArgs(t, tc.report), "--dry-run", "--json")
			exit, out, stderr := runCLI(t, append(args, tc.flags...)...)
			wantExit := 0
			if tc.code != "" {
				wantExit = 1
			}
			if exit != wantExit {
				t.Fatalf("exit=%d want=%d stdout=%q stderr=%q", exit, wantExit, out, stderr)
			}
			var result struct {
				api.DiffResponse
				Preview struct {
					EventHistory  *api.EventRoutingImpactResponse `json:"event_history"`
					EventLossGate *struct {
						Status       string `json:"status"`
						Code         string `json:"code"`
						MaxEventLoss int    `json:"max_event_loss"`
					} `json:"event_loss_gate"`
				} `json:"preview"`
			}
			if err := json.Unmarshal([]byte(out), &result); err != nil || result.Blocking != (wantExit == 1) ||
				result.Preview.EventHistory == nil || result.Preview.EventHistory.LostEventCount != tc.report.LostEventCount {
				t.Fatalf("unexpected preview JSON %q, %v", out, err)
			}
			gate := result.Preview.EventLossGate
			if tc.status == "" {
				if gate != nil {
					t.Fatalf("advisory preview has a gate: %+v", gate)
				}
				return
			}
			if gate == nil || gate.Status != tc.status || gate.Code != tc.code || gate.MaxEventLoss != tc.budget {
				t.Fatalf("unexpected gate %+v in %s", gate, out)
			}
			if tc.code != "" && (len(result.Diff.Breaks) == 0 || result.Diff.Breaks[0].Code != tc.code) {
				t.Fatalf("missing blocking break %q in %s", tc.code, out)
			}
		})
	}

	t.Run("server diff keeps a known breach blocking in lenient mode", func(t *testing.T) {
		args := append(deployEventHistoryPreviewArgs(t, truncated), "--server-diff", "--lenient", "--max-event-loss=0")
		exit, out, stderr := runCLI(t, args...)
		if exit != 1 {
			t.Fatalf("exit=%d stdout=%q stderr=%q", exit, out, stderr)
		}
		for _, want := range []string{"2 → 1 subscription matches", "content_filter_mismatch", "/v1/events/receipt?id=invoice-150", "Event loss gate failed (1 lost, budget 0)"} {
			if !strings.Contains(out, want) {
				t.Errorf("missing %q in %s", want, out)
			}
		}
	})
}

func TestDeployEventLossFlagValidation(t *testing.T) {
	eventTestDirectory(t)
	t.Setenv("FAAS_API", "https://offline.invalid")
	for _, tc := range []struct {
		flags []string
		want  string
	}{
		{[]string{"--max-event-loss=0"}, "--max-event-loss requires --dry-run"},
		{[]string{"--dry-run", "--max-event-loss=0"}, "--max-event-loss requires --event-history-from and --event-history-until"},
		{[]string{"--dry-run", "--max-event-loss=-1", "--event-history-from=2026-10-06T09:00:00Z", "--event-history-until=2026-10-06T10:00:00Z"}, "--max-event-loss must be non-negative"},
	} {
		exit, stderr := main.RunWithStderr(t, func() int {
			return main.Run(append([]string{"deploy", "--name", "invoice-worker"}, tc.flags...))
		})
		if exit != 1 || !strings.Contains(stderr, tc.want) {
			t.Fatalf("flags %v exit=%d stderr=%q", tc.flags, exit, stderr)
		}
	}
}

func TestDeployEventHistoryRequiresPreviewAndCompleteWindow(t *testing.T) {
	eventTestDirectory(t)
	t.Setenv("FAAS_API", "https://offline.invalid")
	for _, tc := range []struct {
		flags []string
		want  string
	}{
		{[]string{"--event-history-from", "2026-10-06T09:00:00Z"}, "requires --dry-run"},
		{[]string{"--dry-run", "--event-history-from", "2026-10-06T09:00:00Z"}, "--event-history-until requires an RFC3339"},
	} {
		code, stderr := main.RunWithStderr(t, func() int {
			return main.Run(append([]string{"deploy", "--name", "invoice-worker"}, tc.flags...))
		})
		if code != 1 || !strings.Contains(stderr, tc.want) {
			t.Fatalf("flags %v exit=%d stderr=%q", tc.flags, code, stderr)
		}
	}
}
