package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestOperatorDocsFeedback(t *testing.T) {
	seen := operatorAPIServer(t, api.DocsFeedbackList{Items: []api.DocsFeedbackItem{{
		ID: "report-1", AccountID: testAccountID, Page: "cron", Section: "limits",
		Feedback: "Wrong limit.\n\x1b[31mred", ReceivedAt: time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC),
	}}, Truncated: true})
	out, stderr, restore := captureOperatorIO()
	defer restore()
	if code := run([]string{"docs-feedback", "--since", "48h", "--page", "cron", "--limit", "5"}); code != 0 {
		t.Fatalf("run = %d, stderr=%s", code, stderr.String())
	}
	if got := (*seen)[0]; got.path != "/v1/admin/docs-feedback" || got.query != "limit=5&page=cron&since=48h0m0s" {
		t.Fatalf("request = %+v", got)
	}
	text := out.String()
	for _, want := range []string{"received_at=2026-12-23T09:00:00Z page=cron section=limits account_id=" + testAccountID, "  Wrong limit.", "truncated=true"} {
		if !strings.Contains(text, want) {
			t.Errorf("stdout = %q; want %q", text, want)
		}
	}
	if strings.Contains(text, "\x1b") {
		t.Errorf("stdout passes an escape sequence through: %q", text)
	}
	out.Reset()
	oldJSON := jsonOutput
	jsonOutput = true
	defer func() { jsonOutput = oldJSON }()
	if code := cmdDocsFeedback(nil); code != 0 {
		t.Fatalf("json run = %d, stderr=%s", code, stderr.String())
	}
	var list api.DocsFeedbackList
	if err := json.Unmarshal([]byte(out.String()), &list); err != nil || len(list.Items) != 1 || list.Items[0].ID != "report-1" || !list.Truncated {
		t.Fatalf("json = %+v, %v; stdout=%s", list, err, out.String())
	}
	for _, bad := range [][]string{{"--since", "forever"}, {"--since", "9000h"}, {"--limit", "5000"}} {
		if code := run(append([]string{"docs-feedback"}, bad...)); code != 2 {
			t.Errorf("docs-feedback %v = %d, want 2", bad, code)
		}
	}
}
