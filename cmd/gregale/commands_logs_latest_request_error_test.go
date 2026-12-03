package main_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestLatestRequestErrorPinsEvidenceHandoff(t *testing.T) {
	selected := api.DebugTelemetryRequestItem{
		ID: "retained-row", RequestID: "public-request", Route: "/checkout", Method: "GET",
		Status: 503, ReceivedAt: "2026-11-29T12:10:00Z", Count: 2,
	}
	older := selected
	older.ID, older.RequestID, older.ReceivedAt = "older-row", "older-request", "2026-11-29T12:08:00Z"
	var selections, evidenceReads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet {
			t.Errorf("error selection used %s", req.Method)
		}
		switch req.URL.Path {
		case "/v1/apps/api":
			_ = json.NewEncoder(w).Encode(api.AppResponse{ID: "app-api", Slug: "api"})
		case "/v1/apps/api/debug/requests":
			selections.Add(1)
			_ = json.NewEncoder(w).Encode(api.DebugTelemetryListResponse{
				Since: "15m", Complete: true, Requests: []api.DebugTelemetryRequestItem{older, selected},
			})
		case "/v1/apps/api/debug/requests/public-request":
			_ = json.NewEncoder(w).Encode(selected)
		case "/v1/apps/api/debug/requests/retained-row/evidence":
			evidenceReads.Add(1)
			_ = json.NewEncoder(w).Encode(api.DebugRequestEvidenceResponse{Request: selected})
		default:
			t.Errorf("unexpected request lookup: %s", req.URL.Path)
			http.NotFound(w, req)
		}
	}))
	t.Cleanup(server.Close)
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_fixture")
	t.Setenv("FAAS_JSON", "0")
	t.Chdir(t.TempDir())

	const inspect = "debug requests inspect -- api retained-row"
	code, text, stderr := runExplanationCLI(t, false, "api", "--latest-request-error")
	if code != 0 || !strings.Contains(text, inspect) {
		t.Fatalf("human handoff exit=%d, stdout=%s, stderr=%s", code, text, stderr)
	}
	code, text, stderr = runExplanationCLI(t, true, "api", "--latest-request-error")
	if code != 0 {
		t.Fatalf("JSON handoff exit=%d, stderr=%s", code, stderr)
	}
	decoder := json.NewDecoder(strings.NewReader(text))
	var receipt struct {
		RequestID   string `json:"request_id"`
		NextCommand string `json:"next_command"`
		Next        struct {
			Tool      string            `json:"tool"`
			Arguments map[string]string `json:"arguments"`
		} `json:"next"`
	}
	if err := decoder.Decode(&receipt); err != nil || receipt.RequestID != selected.RequestID ||
		!strings.Contains(receipt.NextCommand, inspect) || receipt.Next.Tool != "gregale_get_request_evidence" ||
		receipt.Next.Arguments["app"] != "api" || receipt.Next.Arguments["request_id"] != selected.ID {
		t.Fatalf("JSON handoff = %s, decode error = %v", text, err)
	}
	if err := decoder.Decode(new(json.RawMessage)); err != nil {
		t.Fatalf("canonical HTTP log row missing: %v", err)
	}
	if err := decoder.Decode(new(json.RawMessage)); err != io.EOF {
		t.Fatalf("unexpected extra record: %v", err)
	}
	output, _, restore := main.SwapIO(t)
	defer restore()
	if code := main.Run(strings.Fields(receipt.NextCommand)[1:]); code != 0 || selections.Load() != 2 || evidenceReads.Load() != 1 {
		t.Fatalf("follow-up exit=%d, selections=%d, evidence reads=%d", code, selections.Load(), evidenceReads.Load())
	}
	if got := output.String(); !strings.Contains(got, "public request public-request") ||
		!strings.Contains(got, "does not establish why this request failed") {
		t.Fatalf("follow-up output = %s", got)
	}
}
