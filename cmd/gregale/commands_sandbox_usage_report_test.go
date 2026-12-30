package main_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20261223210000 §3 — `usage --by` prints the account's use by label
// value with totals; the window flags take a day or a time.
func TestSandboxUsageReport(t *testing.T) {
	var query string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/sandbox-usage" {
			http.NotFound(w, r)
			return
		}
		query = r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"from":"2026-12-01T00:00:00Z","to":"2026-12-08T00:00:00Z","group_by":"team","gb_hours":7,"sessions":6,
			"value_millicents":35000,"rate_millicents_per_gb_hour":5000,"groups_omitted":3,"groups":[
			{"value":"search","gb_hours":3,"sessions":2,"value_millicents":15000},{"value":"","unlabelled":true,"gb_hours":2,"sessions":1,"value_millicents":10000}]}`))
	}))
	defer srv.Close()
	code, out := runSessionCLI(t, srv, "sandbox", "session", "usage", "--by", "team", "--from", "2026-12-01", "--to", "2026-12-08T00:00:00Z")
	if code != 0 || query != "from=2026-12-01T00%3A00%3A00Z&group_by=team&to=2026-12-08T00%3A00%3A00Z" {
		t.Fatalf("usage --by = %d %q (query %s)", code, out, query)
	}
	fields := strings.Join(strings.Fields(out), " ")
	for _, want := range []string{"team GB-HOURS SESSIONS VALUE", "search 3.0000 2 $0.15", "(no label) 2.0000 1 $0.10", "3 more values", "total 7.0000 6 $0.35", "$0.05/GB-hour"} {
		if !strings.Contains(fields, want) {
			t.Errorf("usage --by lacks %q:\n%s", want, out)
		}
	}
	code, out = runSessionCLI(t, srv, "--json", "sandbox", "session", "usage", "--by", "team")
	var r api.SandboxUsageReport
	if code != 0 || json.Unmarshal([]byte(out), &r) != nil || r.Sessions != 6 || len(r.Groups) != 2 || r.Groups[0].GBHours != 3 {
		t.Fatalf("usage --by --json = %d %q", code, out)
	}
	query = "unread"
	if code, _ = runSessionCLI(t, srv, "sandbox", "session", "usage", "--from", "yesterday"); code == 0 || query != "unread" {
		t.Errorf("a bad --from = %d, query %q", code, query)
	}
	if code, out := runSessionCLI(t, srv, "--json", "sandbox", "session", "usage"); code == 0 || query != "unread" {
		t.Errorf("usage without an ID = %d %q, query %q", code, out, query)
	}
}

// adr: 20261223210000 §1 — preview-token sends the user data as given and
// prints the link and token.
func TestSandboxPreviewToken(t *testing.T) {
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/sandboxes/"+sessionID+"/ports/3000/tokens" {
			http.NotFound(w, r)
			return
		}
		var req map[string]json.RawMessage
		_ = json.NewDecoder(r.Body).Decode(&req)
		body = string(req["user_data"]) + " " + string(req["ttl_seconds"])
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"port":3000,"url":"https://p.test","token":"tok","open_url":"https://p.test/?t=tok","expires_at":"2026-12-23T00:00:00Z"}`))
	}))
	defer srv.Close()
	code, out := runSessionCLI(t, srv, "sandbox", "session", "preview-token", sessionID, "3000", "--user-data", `{"user_id":"u_1"}`, "--ttl", "15m")
	if code != 0 || body != `{"user_id":"u_1"} 900` || !strings.Contains(out, "https://p.test/?t=tok") || !strings.Contains(out, "2026-12-23T00:00:00Z") {
		t.Fatalf("preview-token = %d %q (sent %s)", code, out, body)
	}
	body = "unsent"
	for _, args := range [][]string{{sessionID}, {sessionID, "http"}, {sessionID, "3000", "--user-data", "{"}, {sessionID, "3000", "--ttl", "1500ms"}} {
		if code, _ := runSessionCLI(t, srv, append([]string{"sandbox", "session", "preview-token"}, args...)...); code == 0 || body != "unsent" {
			t.Errorf("preview-token %v = %d, sent %q", args, code, body)
		}
	}
}
