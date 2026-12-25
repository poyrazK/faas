package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGPUEndpointsStayOffWithoutABackendFile(t *testing.T) {
	proxy, err := startGPUEndpoints(t.Context(), func(string) string { return "" }, nil, nil, nil)
	if err != nil || proxy != nil {
		t.Fatalf("proxy = %v, err = %v", proxy, err)
	}
	path := filepath.Join(t.TempDir(), "gpu.json")
	if err := os.WriteFile(path, []byte(`{"backends":[{"id":"a","driver":"nobody"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	getenv := func(name string) string {
		if name == "FAAS_GPU_ENDPOINTS_CONFIG" {
			return path
		}
		return ""
	}
	if _, err := startGPUEndpoints(t.Context(), getenv, nil, nil, nil); err == nil {
		t.Fatal("a backend without an adapter was accepted")
	}
	runpod := `{"backends":[{"id":"runpod-na","driver":"runpod","region":"north-america","namespace":"gregale",
		"settings":{"data-centers":"CA-MTL-3,US-KS-2"},"secret_env":{"api-key":"RP_MANAGE","request-key":"RP_CALL"}}],
		"placement":{"north-america":["runpod-na"]}}`
	if err := os.WriteFile(path, []byte(runpod), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := startGPUEndpoints(t.Context(), getenv, nil, nil, nil); err == nil || !strings.Contains(err.Error(), "RP_") {
		t.Fatalf("missing provider keys: %v", err)
	}
}

func TestGPUEndpointPathsLeaveOtherPathsAlone(t *testing.T) {
	named := func(name string) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(name)) })
	}
	handler := withGPUEndpoints(named("gpu"), named("next"))
	for path, want := range map[string]string{"/gpu/x/v1": "gpu", "/gpux": "next", "/v1/chat": "next", "/": "next"} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Body.String() != want {
			t.Errorf("%s went to %s", path, w.Body.String())
		}
	}
}
