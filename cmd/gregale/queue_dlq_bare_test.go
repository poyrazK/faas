package main_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// prod hunt 2026-11-21: `gregale queue dlq <slug>` printed the pre-rename
// usage (tail, dead-letter) because only `queue dlq list` was rewritten.
// The bare form lists; it broke again when the tree began to check group verbs.
func TestQueueDlqWithoutListLists(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/queues/dead_letter") {
			hits++
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"rows":[]}`))
	}))
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
	for _, args := range [][]string{{"queue", "dlq", "web"}, {"queue", "dlq", "list", "web"}} {
		before := hits
		if code, _, stderr := runCLI(t, args...); code != 0 || hits != before+1 {
			t.Fatalf("%v: exit %d, dead-letter reads %d: %s", args, code, hits-before, stderr)
		}
	}
	if code, _, _ := runCLI(t, "queue", "dlqq", "web"); code == 0 {
		t.Fatal("unknown queue verb exited 0")
	}
}

// A queue user without the account-wide dead-letter console must still be able
// to send a failed message again (ADR-20261224183000): the replay uses the
// queue's own route, and the list points to it.
func TestQueueDlqReplayUsesTheQueueRoute(t *testing.T) {
	const row = "0123456789abcdef0123456789abcdef"
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/apps/web/queues/dead_letter/" + row + "/replay":
			calls = append(calls, r.URL.Path)
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"id":"` + row + `","status_url":"/v1/invocations/` + row + `"}`))
		case "GET /v1/apps/web/queues/dead_letter":
			_, _ = w.Write([]byte(`{"messages":[{"id":"` + row + `","attempts":3,"last_error":"boom","payload":"{}"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
	if code, stdout, stderr := runCLI(t, "queue", "dlq", "replay", "web", row); code != 0 || len(calls) != 1 || !strings.Contains(stdout+stderr, row) {
		t.Fatalf("replay: exit %d, calls %v: %s%s", code, calls, stdout, stderr)
	}
	code, stdout, stderr := runCLI(t, "queue", "dlq", "list", "web")
	if code != 0 || !strings.Contains(stdout, "gregale queue dlq replay web ID") {
		t.Fatalf("list: exit %d: %s%s", code, stdout, stderr)
	}
}
