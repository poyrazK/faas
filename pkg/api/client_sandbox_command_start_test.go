package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxCommandStartClient(t *testing.T) {
	const handle = "c0123456789abcdef"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/sandboxes/sbx-1/exec" ||
			r.Header.Get("Authorization") != "Bearer session" || r.Header.Get("Idempotency-Key") != "" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
		var body struct {
			Cmd        json.RawMessage   `json:"cmd"`
			Background bool              `json:"background"`
			Key        string            `json:"idempotency_key"`
			Env        map[string]string `json:"env"`
			Timeout    int64             `json:"timeout_ms"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || !body.Background {
			t.Error("bad background request")
		}
		switch body.Key {
		case "start-api":
			if string(body.Cmd) != `["npm","run","dev"]` || body.Env["PORT"] != "3000" || body.Timeout != 9000 {
				t.Errorf("wrong request %+v", body)
			}
			_ = json.NewEncoder(w).Encode(api.SandboxCommandStartResult{Handle: handle, Replayed: true, ExitCode: new(int)})
		case "":
			if string(body.Cmd) != `"echo test"` {
				t.Errorf("shell: %s", body.Cmd)
			}
			_, _ = w.Write([]byte(`{"handle":"c0123456789abcdef","exit_code":0,"wall_time_ms":0}`))
		default:
			t.Error("unexpected key")
		}
	}))
	defer srv.Close()
	c := api.NewClient(srv.URL, "account")
	req := api.SandboxCommandStartRequest{Command: []string{"npm", "run", "dev"}, Env: map[string]string{"PORT": "3000"}, TimeoutMillis: 9000, IdempotencyKey: "start-api"}
	got, err := c.StartSandboxCommand(t.Context(), "sbx-1", "session", req)
	if err != nil || got.Handle != handle || !got.Replayed || got.Running || got.ExitCode == nil || *got.ExitCode != 0 {
		t.Fatalf("keyed %+v: %v", got, err)
	}
	got, err = c.StartSandboxCommand(t.Context(), "sbx-1", "session", api.SandboxCommandStartRequest{Shell: "echo test"})
	if err != nil || !got.Running || got.Replayed || got.ExitCode != nil {
		t.Fatalf("ordinary %+v: %v", got, err)
	}
	for _, key := range []string{"has spaces", "x\n", "π", strings.Repeat("x", 129)} {
		req.IdempotencyKey = key
		if _, err := c.StartSandboxCommand(t.Context(), "sbx-1", "session", req); err == nil {
			t.Errorf("accepted %q", key)
		}
	}
	for _, raw := range []string{
		`{"handle":"c0123456789abcdef","exit_code":0}`,
		`{"handle":"wrong","replayed":true,"running":true}`,
		`{"handle":"c0123456789abcdef","replayed":true,"running":false}`,
		`{"handle":"c0123456789abcdef","replayed":false,"running":true,"exit_code":0}`,
	} {
		if _, err := api.DecodeSandboxCommandStart([]byte(raw), true); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}
