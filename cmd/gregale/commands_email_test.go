package main_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20261209094951 — `gregale email` sends, reads the message log and
// manages domains and suppressions through /v1/email.
func TestCmdEmailRoutes(t *testing.T) {
	dir := t.TempDir()
	body := filepath.Join(dir, "body.txt")
	if err := os.WriteFile(body, []byte("Order 1042 is on its way."), 0o600); err != nil {
		t.Fatal(err)
	}
	batch := filepath.Join(dir, "batch.json")
	if err := os.WriteFile(batch, []byte(`[{"idempotency_key":"a","from":"o@shop.test","to":["b@example.org"],"subject":"s","text":"t"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name, response, method, path, query string
		args                                []string
		wantBody                            string
		wantOut                             string
	}{
		{name: "send", args: []string{"send", "--from", "o@shop.test", "--to", "a@example.org", "--to", "b@example.org", "--subject", "Shipped", "--text-file", body, "--idempotency-key", "order-1042"},
			response: `{"id":"m1","recipients":[{"id":"r1","status":"queued"},{"id":"r2","status":"queued"}]}`, method: "POST", path: "/v1/email/messages",
			wantBody: `"to":["a@example.org","b@example.org"]`, wantOut: "Queued message m1 to 2 recipient(s)"},
		{name: "batch", args: []string{"send", "--batch", batch},
			response: `{"results":[{"message":{"id":"m2","recipients":[]}}]}`, method: "POST", path: "/v1/email/batch",
			wantBody: `"idempotency_key":"a"`, wantOut: "1 queued, 0 refused"},
		{name: "domain create", args: []string{"domain", "add", "shop.test"},
			response: `{"id":"d1","name":"shop.test","status":"pending","records":[{"name":"_gregale-mail.shop.test","type":"TXT","value":"x"}]}`, method: "POST", path: "/v1/email/domains",
			wantBody: `"name":"shop.test"`, wantOut: "gregale email domain verify d1"},
		{name: "test domain", args: []string{"domain", "create", "--test"},
			response: `{"id":"d2","name":"abc.test.example","status":"verified","test":true}`, method: "POST", path: "/v1/email/test-domain", wantOut: "Test domain"},
		{name: "message list", args: []string{"message", "list", "--status", "bounced", "--limit", "5"},
			response: `{"messages":[{"id":"m1","created_at":"2026-12-10T10:00:00Z","recipients":[{"status":"accepted"},{"status":"bounced"},{"status":"accepted"}]}],"next":"c2"}`,
			method:   "GET", path: "/v1/email/messages", query: "limit=5&status=bounced", wantOut: "2 accepted, 1 bounced"},
		{name: "message events", args: []string{"message", "events", "m1"},
			response: `{"events":[{"id":"e1","recipient_id":"r1","kind":"accepted","code":"smtp_250"}]}`, method: "GET", path: "/v1/email/messages/m1/events", wantOut: "smtp_250"},
		{name: "suppression release", args: []string{"suppression", "rm", "a@example.org"},
			response: `{"address":"a@example.org","suppressed":false}`, method: "POST", path: "/v1/email/suppressions/release",
			wantBody: `"address":"a@example.org"`, wantOut: "no longer suppressed"},
		{name: "binding list", args: []string{"binding", "list", "--app", "web"},
			response: `{"bindings":[{"app":"web","environment":"production","created_at":"2026-12-10T10:00:00Z"}]}`,
			method:   "GET", path: "/v1/email/bindings", query: "app=web", wantOut: "production"},
		{name: "binding create", args: []string{"binding", "create", "--app", "web", "--environment", "staging", "--no-env"},
			response: `{"app":"web","environment":"staging"}`, method: "PUT", path: "/v1/email/bindings/web/staging", wantOut: "staging deployments"},
		{name: "binding delete", args: []string{"binding", "delete", "--app", "web"},
			response: `{}`, method: "DELETE", path: "/v1/email/bindings/web/production", wantOut: "no longer send email"},
		{name: "usage", args: []string{"usage"},
			response: `{"plan":"pro","allowance":50000,"month":12,"daily_limit":400,"standing":{"state":"warned","reason":"bounce_rate"}}`,
			method:   "GET", path: "/v1/email/usage", wantOut: "warned (bounce_rate)"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := main.AuthedFakeAPI(t, tc.response, 200)
			var out bytes.Buffer
			if code := main.CaptureStdoutSwap(t, &out, func() int { return main.CmdEmail(tc.args) }); code != 0 {
				t.Fatalf("exit = %d, out %s", code, out.String())
			}
			if *f.SawMethod() != tc.method || *f.SawPath() != tc.path || *f.SawQuery() != tc.query {
				t.Fatalf("route = %s %s?%s", *f.SawMethod(), *f.SawPath(), *f.SawQuery())
			}
			if !bytes.Contains(*f.SawBody(), []byte(tc.wantBody)) {
				t.Fatalf("body = %s, want %s", *f.SawBody(), tc.wantBody)
			}
			if !strings.Contains(out.String(), tc.wantOut) {
				t.Fatalf("stdout = %q, want %q", out.String(), tc.wantOut)
			}
		})
	}
}

func TestCmdEmailSendKeepsIdempotencyKeyAndRefusesMixedBatch(t *testing.T) {
	f := main.AuthedFakeAPI(t, `{"id":"m1","recipients":[]}`, 200)
	var out bytes.Buffer
	args := []string{"send", "--from", "o@shop.test", "--to", "a@example.org", "--subject", "s", "--text", "t", "--idempotency-key", "order-7"}
	if code := main.CaptureStdoutSwap(t, &out, func() int { return main.CmdEmail(args) }); code != 0 {
		t.Fatalf("exit = %d", code)
	}
	if got := f.SawHeader().Get("Idempotency-Key"); got != "order-7" {
		t.Fatalf("Idempotency-Key = %q", got)
	}
	var req api.SendEmailRequest
	if err := json.Unmarshal(*f.SawBody(), &req); err != nil || req.Text != "t" || req.HTML != "" {
		t.Fatalf("request = %+v %v", req, err)
	}
	if code := main.CaptureStdoutSwap(t, &out, func() int {
		return main.CmdEmail([]string{"send", "--batch", "x.json", "--to", "a@example.org"})
	}); code == 0 {
		t.Fatal("--batch with message flags was accepted")
	}
	if code := main.CaptureStdoutSwap(t, &out, func() int {
		return main.CmdEmail([]string{"send", "--from", "o@shop.test", "--to", "a@example.org"})
	}); code == 0 {
		t.Fatal("a send without subject and text was accepted")
	}
}

// adr: 20261209094951 — `gregale email usage --json` prints the usage object.
func TestCmdEmailUsageJSON(t *testing.T) {
	main.AuthedFakeAPI(t, `{"plan":"pro","allowance":50000,"month":12,"daily_limit":400}`, 200)
	prev := *main.JsonOutput
	*main.JsonOutput = true
	defer func() { *main.JsonOutput = prev }()
	var out bytes.Buffer
	if code := main.CaptureStdoutSwap(t, &out, func() int { return main.CmdEmail([]string{"usage"}) }); code != 0 {
		t.Fatalf("exit = %d, out %s", code, out.String())
	}
	var got api.EmailUsage
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("--json output is not email usage: %v\n%s", err, out.String())
	}
	if got.Plan != "pro" || got.Allowance != 50000 || got.Month != 12 || got.DailyLimit != 400 {
		t.Fatalf("usage = %+v", got)
	}
}
