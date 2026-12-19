package main_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

type mcpSettingsAPI struct {
	mu        sync.Mutex
	calls     []string
	queries   []string
	bodies    map[string]string
	refusePut bool
}

func newMCPSettingsAPI(t *testing.T) *mcpSettingsAPI {
	t.Helper()
	s := &mcpSettingsAPI{bodies: map[string]string{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		call := r.Method + " " + r.URL.Path
		s.calls = append(s.calls, call)
		s.queries = append(s.queries, call+"?"+r.URL.RawQuery)
		s.bodies[call] = string(body)
		refuse := s.refusePut
		s.mu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/data-api/mcp") && r.Method == http.MethodPut:
			if refuse {
				w.Header().Set("Content-Type", "application/problem+json")
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"type":"about:blank","title":"Briefly at capacity","status":503,"code":"capacity"}`))
				return
			}
			var req api.DataAPIMCPSettingsRequest
			_ = json.Unmarshal(body, &req)
			main.WriteJSONTest(w, api.DataAPIMCPSettingsResponse{App: "shop-data", Enabled: true, Subject: req.Subject, ReadOnly: req.ReadOnly})
		case strings.Contains(r.URL.Path, "/secrets/") && r.Method == http.MethodDelete:
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"type":"about:blank","title":"Not found","status":404,"code":"not_found"}`))
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FAAS_TOKEN", "test-token")
	t.Setenv("FAAS_API", srv.URL)
	return s
}

func (s *mcpSettingsAPI) joined() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.calls, "|")
}

// --mcp on clears the slot's permissions, stores its hash, then hands the
// key to apid (ADR-20261129150000); the key is never printed. Read-only is
// apid's to enforce: slot permissions would refuse read-only functions and
// the index inventory.
func TestDataAPIConfigureMCPOnHandsTheKeyToTheAPI(t *testing.T) {
	main.ResetJSONOut(t)
	s := newMCPSettingsAPI(t)
	out, restore := main.CaptureStdout(t)
	defer restore()
	if code := main.CmdDataAPI([]string{"configure", "shop-data", "--mcp", "on", "--mcp-subject", "agent-7", "--mcp-read-only", "--no-restart"}); code != 0 {
		t.Fatalf("exit %d: %s", code, out.String())
	}
	want := "DELETE /v1/apps/shop-data/secrets/DATA_API_SERVER_KEY_M_PERMISSIONS|PUT /v1/apps/shop-data/secrets/DATA_API_SERVER_KEY_M_SHA256|PUT /v1/apps/shop-data/data-api/mcp"
	if got := s.joined(); got != want {
		t.Fatalf("calls = %s", got)
	}
	var stored struct{ Value string }
	var handed api.DataAPIMCPSettingsRequest
	_ = json.Unmarshal([]byte(s.bodies["PUT /v1/apps/shop-data/data-api/mcp"]), &handed)
	_ = json.Unmarshal([]byte(s.bodies["PUT /v1/apps/shop-data/secrets/DATA_API_SERVER_KEY_M_SHA256"]), &stored)
	if handed.Validate() != nil || handed.Subject != "agent-7" || !handed.ReadOnly || len(stored.Value) != 64 {
		t.Fatalf("handed %+v with hash %q", handed, stored.Value)
	}
	if strings.Contains(out.String(), handed.Key) || !strings.Contains(out.String(), "as subject agent-7") {
		t.Fatalf("output = %s", out.String())
	}
}

// A refused hand-off turns MCP off in apid too: a previous key there no
// longer matches the stored hash.
func TestDataAPIConfigureMCPRefusedHandOffTurnsMCPOff(t *testing.T) {
	main.ResetJSONOut(t)
	s := newMCPSettingsAPI(t)
	s.refusePut = true
	_, restore := main.CaptureStdout(t)
	defer restore()
	if code := main.CmdDataAPI([]string{"configure", "shop-data", "--mcp", "on", "--no-restart"}); code == 0 {
		t.Fatal("refused hand-off reported success")
	}
	if got := s.joined(); !strings.HasSuffix(got, "PUT /v1/apps/shop-data/data-api/mcp|DELETE /v1/apps/shop-data/data-api/mcp|DELETE /v1/apps/shop-data/secrets/DATA_API_SERVER_KEY_M_SHA256") {
		t.Fatalf("calls = %s", got)
	}
}

func TestDataAPIConfigureMCPOffForgetsTheKeyFirst(t *testing.T) {
	main.ResetJSONOut(t)
	s := newMCPSettingsAPI(t)
	_, restore := main.CaptureStdout(t)
	defer restore()
	if code := main.CmdDataAPI([]string{"configure", "shop-data", "--mcp", "off", "--no-restart"}); code != 0 {
		t.Fatalf("exit %d", code)
	}
	want := "DELETE /v1/apps/shop-data/data-api/mcp|DELETE /v1/apps/shop-data/secrets/DATA_API_SERVER_KEY_M_SHA256|DELETE /v1/apps/shop-data/secrets/DATA_API_SERVER_KEY_M_PERMISSIONS"
	if got := s.joined(); got != want {
		t.Fatalf("calls = %s", got)
	}
}

func TestDataAPIConfigureMCPRejectsInvalidCombinations(t *testing.T) {
	main.ResetJSONOut(t)
	s := newMCPSettingsAPI(t)
	_, restore := main.CaptureStdout(t)
	defer restore()
	for _, args := range [][]string{
		{"--mcp", "maybe"},
		{"--mcp", "off", "--mcp-subject", "x"},
		{"--mcp-read-only"},
		{"--mcp", "on", "--scope", "pr-preview"},
		{"--mcp", "on", "--mcp-subject", "a\nb"},
	} {
		if code := main.CmdDataAPI(append([]string{"configure", "shop-data", "--no-restart"}, args...)); code == 0 {
			t.Fatalf("accepted %v", args)
		}
	}
	if got := s.joined(); got != "" {
		t.Fatalf("invalid settings reached the API: %s", got)
	}
}

// A stage keeps its own key (ADR-590 amendment 2026-12-18): the hash goes to
// the stage's scope and apid holds the key for that environment.
func TestDataAPIConfigureMCPOnInAStage(t *testing.T) {
	main.ResetJSONOut(t)
	s := newMCPSettingsAPI(t)
	out, restore := main.CaptureStdout(t)
	defer restore()
	if code := main.CmdDataAPI([]string{"configure", "shop-data", "--scope", "staging", "--mcp", "on", "--no-restart"}); code != 0 {
		t.Fatalf("exit %d: %s", code, out.String())
	}
	s.mu.Lock()
	got := strings.Join(s.queries, "|")
	s.mu.Unlock()
	want := "DELETE /v1/apps/shop-data/secrets/DATA_API_SERVER_KEY_M_PERMISSIONS?scope=staging|" +
		"PUT /v1/apps/shop-data/secrets/DATA_API_SERVER_KEY_M_SHA256?scope=staging|PUT /v1/apps/shop-data/environments/staging/data-api/mcp?"
	if got != want {
		t.Fatalf("calls = %s", got)
	}
}

// Settings stored in a stage restart only the stage's copy, so the stage
// serves its own MCP key hash and production keeps running (ADR-590
// amendment 2026-12-18).
func TestDataAPIConfigureMCPInAStageRestartsTheStage(t *testing.T) {
	main.ResetJSONOut(t)
	s := newMCPSettingsAPI(t)
	out, restore := main.CaptureStdout(t)
	defer restore()
	if code := main.CmdDataAPI([]string{"configure", "shop-data", "--scope", "staging", "--mcp", "on"}); code != 0 {
		t.Fatalf("exit %d: %s", code, out.String())
	}
	s.mu.Lock()
	got := strings.Join(s.queries, "|")
	s.mu.Unlock()
	if !strings.Contains(got, "POST /v1/apps/shop-data/restart?fresh=true&scope=staging") || strings.Contains(got, "restart?fresh=true|") || strings.HasSuffix(got, "restart?fresh=true") {
		t.Fatalf("calls = %s, want a restart of the staging copy only", got)
	}
}
