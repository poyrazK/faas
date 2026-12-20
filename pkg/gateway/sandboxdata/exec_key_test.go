package sandboxdata_test

// adr: 20261027090013 — Idempotent background starts through the session gateway.

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxCommandKeyRoute(t *testing.T) {
	f := newFixture(t)
	token := f.token(t, placed())
	const route = "/v1/sandboxes/sbx-1/exec"
	const prefix = `{"cmd":["run"],"background":true,"idempotency_key":`
	const valid = prefix + `"start-api"}`
	for _, body := range []string{
		`{"cmd":"ls","idempotency_key":"start-api"}`, prefix + `""}`, prefix + "null}", prefix + "123}",
		prefix + `"a b"}`, prefix + `"line\nbreak"}`, prefix + `"π"}`, prefix + `"` + strings.Repeat("x", 129) + `"}`,
		`{"cmd":"ls","background":true,"command_key":"fake"}`,
	} {
		if rec := f.do(t, http.MethodPost, route, token, strings.NewReader(body)); rec.Code != 400 {
			t.Errorf("%q: %d %s", body, rec.Code, rec.Body)
		}
	}
	if rec := f.do(t, http.MethodPost, route, "", strings.NewReader(valid)); rec.Code != 404 || len(f.vmmd.requests()) != 0 {
		t.Fatal("invalid request reached the guest or bypassed authentication")
	}
	for program, status := range map[string]int{"old": 422, "mismatch": 409, "bad-response": 502, "run": 202} {
		body := strings.Replace(valid, "run", program, 1)
		rec := f.do(t, http.MethodPost, route, token, strings.NewReader(body))
		if rec.Code != status || strings.Contains(rec.Body.String(), "start-api") || rec.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: %d %s", program, rec.Code, rec.Body)
		}
		if program == "mismatch" && !strings.Contains(rec.Body.String(), api.CodeSandboxCommandConflict) {
			t.Error("missing command conflict code")
		}
	}
	srv := httptest.NewServer(f.mux)
	defer srv.Close()
	client := api.NewClient(srv.URL, "account")
	got, err := client.StartSandboxCommand(t.Context(), "sbx-1", token, api.SandboxCommandStartRequest{Command: []string{"finished"}, IdempotencyKey: "start-api"})
	if err != nil || !got.Replayed || got.Running || got.ExitCode == nil || *got.ExitCode != 0 {
		t.Fatalf("completed replay %+v: %v", got, err)
	}
	calls := f.vmmd.requests()
	if len(calls) != 5 {
		t.Fatalf("unexpected start retry: %d calls", len(calls))
	}
	want := fmt.Sprintf("%x", sha256.Sum256([]byte("sbx-1\x00start-api")))
	for _, req := range calls {
		raw, _ := json.Marshal(req)
		if !req.Background || req.CommandKey != want || strings.Contains(string(raw), "start-api") {
			t.Fatal("missing session digest or leaked plaintext key")
		}
	}
}
