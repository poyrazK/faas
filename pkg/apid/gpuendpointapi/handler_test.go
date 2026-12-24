package gpuendpointapi_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/migrations"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/gpuendpointapi"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/gpuendpoints"
	"github.com/onebox-faas/faas/pkg/state"
)

// idleProvider accepts every specification. The API never calls it.
type idleProvider struct{ gpuendpoints.Provider }

func (idleProvider) Capabilities() gpuendpoints.Capabilities {
	return gpuendpoints.Capabilities{GPUClasses: []gpuendpoints.GPUClass{gpuendpoints.GPU24GB}, MaxWorkers: 4, HTTPIngress: true, UsageAfterDelete: true, PrivateImages: true, MaxRequestTimeoutSeconds: 600}
}

func newService(t *testing.T, accounts ...string) *gpuendpoints.Service {
	t.Helper()
	pool := pgtest.Open(t)
	if _, err := pool.Exec(t.Context(), `CREATE TABLE accounts (id uuid PRIMARY KEY, status text NOT NULL DEFAULT 'active', deletion_requested_at timestamptz)`); err != nil {
		t.Fatal(err)
	}
	raw, err := migrations.FS.ReadFile("20261224103409455_gpu_endpoints.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := pgtest.ExecMigration(t.Context(), t, pool, string(raw), true); err != nil {
		t.Fatal(err)
	}
	for _, account := range accounts {
		if _, err := pool.Exec(t.Context(), `INSERT INTO accounts (id) VALUES ($1)`, account); err != nil {
			t.Fatal(err)
		}
	}
	registry, err := gpuendpoints.NewRegistry(gpuendpoints.Config{
		Backends:  []gpuendpoints.BackendConfig{{ID: "a", Driver: "idle", Region: "us-east", Namespace: "team"}},
		Placement: map[string][]string{"us-east": {"a"}},
	}, func(string) string { return "" }, map[string]gpuendpoints.Factory{"idle": func(gpuendpoints.BackendConfig, func(string) string) (gpuendpoints.Provider, error) {
		return idleProvider{}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	service, err := gpuendpoints.NewService(registry, gpuendpoints.NewStore(pool), gpuendpoints.Options{
		Policy: func() gpuendpoints.Policy {
			return gpuendpoints.Policy{Enabled: true, ProviderRates: map[string]map[gpuendpoints.GPUClass]int64{"a": {gpuendpoints.GPU24GB: 100_000}}}
		},
		MaxEndpoints: func(context.Context, string) (int, error) { return 1, nil },
		Seal: func(_ context.Context, _ string, plain []byte) ([]byte, error) {
			return append([]byte("sealed"), byte(len(plain))), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return service
}

func client(t *testing.T, service *gpuendpoints.Service, account string) *api.Client {
	t.Helper()
	h := gpuendpointapi.Handler{Service: service, BaseURL: "https://gpu.example/", Audit: func(context.Context, string, *string, map[string]any) {}}
	mux := http.NewServeMux()
	for pattern, serve := range map[string]func(http.ResponseWriter, *http.Request, state.Account){
		"GET /v1/gpu-endpoints": h.List, "POST /v1/gpu-endpoints": h.Create,
		"GET /v1/gpu-endpoints/{id}": h.Get, "PUT /v1/gpu-endpoints/{id}": h.Update, "DELETE /v1/gpu-endpoints/{id}": h.Delete,
		"GET /v1/gpu-endpoints/{id}/tokens": h.ListTokens, "POST /v1/gpu-endpoints/{id}/tokens": h.CreateToken,
		"DELETE /v1/gpu-endpoints/{id}/tokens/{name}": h.RevokeToken,
	} {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			serve(w, r, state.Account{ID: account, Plan: api.PlanPro})
		})
	}
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return api.NewClient(server.URL, "key")
}

func wantStatus(t *testing.T, err error, status int) {
	t.Helper()
	var failure *api.APIError
	if !errors.As(err, &failure) || failure.Problem.Status != status {
		t.Fatalf("err = %v, want status %d", err, status)
	}
}

func request(name string) api.CreateGPUEndpointRequest {
	return api.CreateGPUEndpointRequest{Name: name, GPUEndpointSpec: api.GPUEndpointSpec{
		Region: "us-east", GPUClass: "gpu-24gb", Image: "registry.example/m@sha256:" + strings.Repeat("a", 64), Port: 8080, HealthPath: "/healthz",
		MaxWorkers: 1, IdleTimeoutSeconds: 60, RequestTimeoutSeconds: 300, MonthlySpendCapMillicents: 1_000_000,
	}}
}

func TestCustomerManagesAnEndpoint(t *testing.T) {
	ctx, owner, other := t.Context(), uuid.NewString(), uuid.NewString()
	service := newService(t, owner, other)
	mine, theirs := client(t, service, owner), client(t, service, other)

	create := request("chat")
	create.Secrets = &api.GPUEndpointSecrets{Env: map[string]string{"HF_TOKEN": "hf_secret"}}
	made, err := mine.CreateGPUEndpoint(ctx, create)
	if err != nil {
		t.Fatal(err)
	}
	if made.URL != "https://gpu.example/gpu/"+made.ID || made.PriceMillicentsPerGPUHour != 105_000 || len(made.SecretNames) != 1 {
		t.Fatalf("endpoint = %+v", made)
	}
	_, err = mine.CreateGPUEndpoint(ctx, request("second"))
	wantStatus(t, err, http.StatusForbidden)

	update := api.UpdateGPUEndpointRequest{Generation: made.Generation, GPUEndpointSpec: made.GPUEndpointSpec}
	update.MonthlySpendCapMillicents = 2_000_000
	changed, err := mine.UpdateGPUEndpoint(ctx, made.ID, update)
	if err != nil {
		t.Fatal(err)
	}
	if changed.MonthlySpendCapMillicents != 2_000_000 || len(changed.SecretNames) != 1 {
		t.Fatalf("update lost data: %+v", changed)
	}
	_, err = mine.UpdateGPUEndpoint(ctx, made.ID, update) // stale generation
	wantStatus(t, err, http.StatusConflict)

	token, err := mine.CreateGPUEndpointToken(ctx, made.ID, "web")
	if err != nil || token.Token == "" {
		t.Fatalf("token = %+v, %v", token, err)
	}
	tokens, err := mine.ListGPUEndpointTokens(ctx, made.ID)
	if err != nil || len(tokens.Tokens) != 1 || tokens.Tokens[0].Token != "" {
		t.Fatalf("tokens = %+v, %v", tokens, err)
	}

	for name, call := range map[string]func() error{
		"get":    func() error { _, err := theirs.GetGPUEndpoint(ctx, made.ID); return err },
		"update": func() error { _, err := theirs.UpdateGPUEndpoint(ctx, made.ID, update); return err },
		"delete": func() error { _, err := theirs.DeleteGPUEndpoint(ctx, made.ID); return err },
		"tokens": func() error { _, err := theirs.ListGPUEndpointTokens(ctx, made.ID); return err },
		"token":  func() error { _, err := theirs.CreateGPUEndpointToken(ctx, made.ID, "x"); return err },
		"revoke": func() error { return theirs.RevokeGPUEndpointToken(ctx, made.ID, "web") },
	} {
		t.Run("another account cannot "+name, func(t *testing.T) { wantStatus(t, call(), http.StatusNotFound) })
	}

	if err := mine.RevokeGPUEndpointToken(ctx, made.ID, "web"); err != nil {
		t.Fatal(err)
	}
	if gone, err := mine.DeleteGPUEndpoint(ctx, made.ID); err != nil || gone.State != "deleting" {
		t.Fatalf("delete = %+v, %v", gone, err)
	}
}

func TestClosedServiceSaysSo(t *testing.T) {
	_, err := client(t, nil, uuid.NewString()).ListGPUEndpoints(t.Context())
	wantStatus(t, err, http.StatusServiceUnavailable)
}
