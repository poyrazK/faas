package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestOperatorMultipartRecoveryCLI(t *testing.T) {
	const upload = "11111111-1111-1111-1111-111111111111"
	const retryAt = "2026-12-05T12:34:56.123456Z"
	expected, err := time.Parse(time.RFC3339Nano, retryAt)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if cookie, err := r.Cookie("faas_sid"); err != nil || cookie.Value != "opaque-session" {
			t.Errorf("session cookie = %v, %v", cookie, err)
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == operatorMultipartRecoveryPath:
			if q.Get("backend") != "slow" || q.Get("limit") != "2" || q.Get("offset") != "1" {
				t.Errorf("queue query = %s", r.URL.RawQuery)
			}
			next := 3
			writeTestJSON(w, http.StatusOK, api.OperatorMultipartRecoveryResponse{BackendID: "slow", NextOffset: &next,
				CooldownUntil: &expected, CooldownReason: "provider_throttled",
				Items: []api.OperatorMultipartRecoveryItem{{UploadID: upload, Operation: "initiating", RetryAt: expected}},
			})
		case r.Method == http.MethodPost && r.URL.Path == operatorMultipartRecoveryPath+"/"+upload+"/retry":
			if q.Get("expected_retry_at") != retryAt || q.Get("operation") != "initiating" || q.Get("confirm") != "true" ||
				q.Get("reason") != "fixed_provider" || r.Header.Get("Idempotency-Key") == "" {
				t.Errorf("retry query = %s, idempotency key present = %t", r.URL.RawQuery, r.Header.Get("Idempotency-Key") != "")
			}
			writeTestJSON(w, http.StatusOK, api.OperatorMultipartRetryResponse{BackendID: "slow", UploadID: upload, RetryAt: expected})
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	installTestOperatorSession(t, server.URL, "opaque-session")
	out, stderr, restore := captureOperatorIO()
	defer restore()
	queueArgs := []string{"object-storage", "multipart-recovery", "--backend", "slow", "--limit", "2", "--offset", "1"}
	if code := run(queueArgs); code != 0 ||
		!strings.Contains(out.String(), "retry_at="+retryAt) || !strings.Contains(out.String(), "next_offset=3") ||
		!strings.Contains(out.String(), "cooldown_until="+retryAt+" cooldown_reason=provider_throttled") {
		t.Fatalf("queue command = %d, stdout=%s, stderr=%s", code, out, stderr)
	}
	out.Reset()
	args := []string{"object-storage", "retry-multipart", "--upload-id", upload, "--operation", "initiating", "--expected-retry-at", retryAt, "--reason", "fixed_provider", "--yes"}
	if code := run(args); code != 0 || !strings.Contains(out.String(), "Scheduled recovery for "+upload) {
		t.Fatalf("retry command = %d, stdout=%s, stderr=%s", code, out, stderr)
	}
	if code := run(args[:len(args)-1]); code != 2 {
		t.Fatalf("retry without confirmation returned %d", code)
	}
	out.Reset()
	if code := run(append([]string{"--json"}, queueArgs...)); code != 0 {
		t.Fatalf("JSON queue command = %d, stderr=%s", code, stderr)
	}
	var queue api.OperatorMultipartRecoveryResponse
	if err := json.Unmarshal(out.Bytes(), &queue); err != nil || queue.BackendID != "slow" || len(queue.Items) != 1 ||
		queue.Items[0].UploadID != upload || queue.NextOffset == nil || *queue.NextOffset != 3 {
		t.Fatalf("unexpected queue JSON: %s (%v)", out, err)
	}
	out.Reset()
	if code := run(append([]string{"--json"}, args...)); code != 0 {
		t.Fatalf("JSON retry command = %d, stderr=%s", code, stderr)
	}
	var result api.OperatorMultipartRetryResponse
	if err := json.Unmarshal(out.Bytes(), &result); err != nil || result.UploadID != upload || !result.RetryAt.Equal(expected) {
		t.Fatalf("unexpected retry JSON: %s (%v)", out, err)
	}
}
