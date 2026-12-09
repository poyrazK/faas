package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/role"
)

// The private control listener (ADR-20261022004500) runs only on compute
// nodes and serves only the control routes apid calls across hosts.
func TestPrivateControlAddr(t *testing.T) {
	env := func(v string) func(string) string { return func(string) string { return v } }
	tests := []struct {
		name string
		role role.Role
		env  string
		want string
	}{
		{"compute node with the listener set", role.RoleComputeOnly, " 0.0.0.0:9097 ", "0.0.0.0:9097"},
		{"compute node without it", role.RoleComputeOnly, "", ""},
		{"single box ignores it", role.RoleSingleBox, "0.0.0.0:9097", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := privateControlAddr(tt.role, env(tt.env)); got != tt.want {
				t.Fatalf("privateControlAddr = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestPrivateControlMuxServesOnlyApidRoutes(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })
	mux := newPrivateControlMux(ok, ok, ok)
	tests := []struct {
		path string
		want int
	}{
		{"/v1/internal/apps/web/mcp-health", http.StatusTeapot},
		{"/v1/internal/apps/web/mcp-probe", http.StatusTeapot},
		{"/v1/internal/apps/web/routes", http.StatusTeapot},
		{"/v1/internal/apps/web/streaming-cap", http.StatusTeapot},
		{api.DeploymentResponseCheckCapabilitiesControlPath, http.StatusTeapot},
		{"/v1/internal/realtime/internal/connections", http.StatusTeapot},
		{"/metrics", http.StatusNotFound},
		{"/v1/internal/quota", http.StatusNotFound},
		{"/v1/internal/services/web", http.StatusNotFound},
		{"/debug/pprof/", http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tt.path, nil))
			if rec.Code != tt.want {
				t.Fatalf("%s = %d, want %d", tt.path, rec.Code, tt.want)
			}
		})
	}
}

func TestSandboxArchivePrivateControlBudget(t *testing.T) {
	const socketTimeout = 75 * time.Millisecond
	const path = "/v1/sandboxes/session/workspace:persist"
	mux := newPrivateControlMux(nil, nil, nil)
	mountSandboxArchiveControl(mux, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		deadline, ok := r.Context().Deadline()
		if !ok || time.Until(deadline) < time.Duration(api.SandboxPersistTimeoutSec)*time.Second ||
			r.PathValue("id") != "session" || r.Header.Get("Authorization") != "Bearer fixture" {
			t.Errorf("archive request lost its deadline, session ID, or credential")
		}
		time.Sleep(2 * socketTimeout)
		w.WriteHeader(http.StatusCreated)
	}))
	server := httptest.NewUnstartedServer(mux)
	server.Config.WriteTimeout = socketTimeout
	server.Start()
	defer server.Close()
	client := server.Client()
	client.Timeout = time.Second
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, server.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer fixture")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("archive status = %d", resp.StatusCode)
	}
	other := httptest.NewRecorder()
	mux.ServeHTTP(other, httptest.NewRequest(http.MethodPost, "/v1/sandboxes/session/exec", nil))
	if other.Code != http.StatusNotFound {
		t.Fatalf("control listener exposed the command path: %d", other.Code)
	}
}
