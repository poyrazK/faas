package main_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestGPUCommands(t *testing.T) {
	stored := api.GPUEndpoint{ID: "id-1", Name: "chat", URL: "https://gpu.example/gpu/id-1", State: "ready", Generation: 4, SecretNames: []string{"HF_TOKEN"},
		GPUEndpointSpec: api.GPUEndpointSpec{Region: "us-east", GPUClass: "gpu-24gb", Image: "r/m@sha256:a", Port: 9000, HealthPath: "/up", MaxWorkers: 2,
			IdleTimeoutSeconds: 90, RequestTimeoutSeconds: 120, MonthlySpendCapMillicents: 5_000_000}, SpentThisMonthMillicents: 123_000}
	var method string
	var body bytes.Buffer
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_ = json.NewEncoder(w).Encode(api.GPUEndpointsResponse{Endpoints: []api.GPUEndpoint{stored}, Limit: 3})
			return
		}
		method = r.Method + " " + r.URL.Path
		body.Reset()
		_, _ = body.ReadFrom(r.Body)
		_ = json.NewEncoder(w).Encode(stored)
	}))
	t.Cleanup(server.Close)
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "test-token")
	run := func(args ...string) (int, string) {
		out := &bytes.Buffer{}
		old := *main.OsStdout
		*main.OsStdout = out
		defer func() { *main.OsStdout = old }()
		method = ""
		return main.Run(append([]string{"gpu"}, args...)), out.String()
	}

	if code, _ := run("list"); code == 0 {
		t.Fatal("the command ran without the preview switch")
	}
	t.Setenv("FAAS_GPU_ENDPOINTS_PREVIEW", "1")
	if code, out := run("list"); code != 0 || !strings.Contains(out, "$1.23 of $50.00") {
		t.Fatalf("list = %d %q", code, out)
	}

	// An update sends every field, so the ones not named must keep their values.
	if code, _ := run("update", "chat", "--cap", "100"); code != 0 || method != "PUT /v1/gpu-endpoints/id-1" {
		t.Fatalf("update = %d %s", code, method)
	}
	var update api.UpdateGPUEndpointRequest
	if err := json.Unmarshal(body.Bytes(), &update); err != nil {
		t.Fatal(err)
	}
	want := stored.GPUEndpointSpec
	want.MonthlySpendCapMillicents = 10_000_000
	if update.GPUEndpointSpec != want || update.Generation != 4 || update.Secrets != nil {
		t.Fatalf("update = %+v", update)
	}

	env := filepath.Join(t.TempDir(), "env")
	if err := os.WriteFile(env, []byte("# models\nHF_TOKEN=a=b\n\nEMPTY=\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _ := run("create", "chat", "--image", "r/m@sha256:a", "--gpu", "gpu-24gb", "--region", "us-east", "--cap", "0.5", "--env-file", env); code != 0 {
		t.Fatalf("create = %d", code)
	}
	var create api.CreateGPUEndpointRequest
	if err := json.Unmarshal(body.Bytes(), &create); err != nil {
		t.Fatal(err)
	}
	if create.MonthlySpendCapMillicents != 50_000 || create.Secrets == nil || create.Secrets.Env["HF_TOKEN"] != "a=b" || len(create.Secrets.Env) != 2 {
		t.Fatalf("create = %+v", create)
	}

	for name, args := range map[string][]string{
		"no cap":                     {"create", "chat", "--image", "x"},
		"negative cap":               {"update", "chat", "--cap", "-1"},
		"delete without --yes":       {"delete", "chat"},
		"registry user, no password": {"update", "chat", "--registry-user", "u"},
		"unknown endpoint":           {"delete", "nope", "--yes"},
	} {
		if code, _ := run(args...); code == 0 || method != "" {
			t.Errorf("%s: exit %d, sent %q", name, code, method)
		}
	}
	if code, _ := run("delete", "chat", "--yes"); code != 0 || method != "DELETE /v1/gpu-endpoints/id-1" {
		t.Fatalf("delete = %d %s", code, method)
	}
}
