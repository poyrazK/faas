package api

import (
	"context"
	"net/http"
	"net/url"
)

// CodeGPUEndpoint is the problem code of a request a GPU endpoint could not
// serve (ADR-20261224103256).
const CodeGPUEndpoint = "gpu_endpoint_unavailable"

// GPUEndpointSpec is what a customer chooses for a GPU endpoint.
type GPUEndpointSpec struct {
	Region                string `json:"region"`
	GPUClass              string `json:"gpu_class"`
	Image                 string `json:"image"`
	Port                  int    `json:"port"`
	HealthPath            string `json:"health_path"`
	MaxWorkers            int    `json:"max_workers"`
	IdleTimeoutSeconds    int    `json:"idle_timeout_seconds"`
	RequestTimeoutSeconds int    `json:"request_timeout_seconds"`
	// MonthlySpendCapMillicents stops the endpoint for the rest of the UTC
	// month before it is passed. 100,000 is one US dollar.
	MonthlySpendCapMillicents int64 `json:"monthly_spend_cap_millicents"`
}

// GPUEndpointRegistryAuth is the login of a private image's registry.
type GPUEndpointRegistryAuth struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// GPUEndpointSecrets are write-only.
type GPUEndpointSecrets struct {
	Env      map[string]string        `json:"env,omitempty"`
	Registry *GPUEndpointRegistryAuth `json:"registry,omitempty"`
}

type CreateGPUEndpointRequest struct {
	Name string `json:"name"`
	GPUEndpointSpec
	Secrets *GPUEndpointSecrets `json:"secrets,omitempty"`
}

// UpdateGPUEndpointRequest replaces the specification. Generation is the one
// the caller read. Without secrets the stored ones stay; with them, all are
// replaced.
type UpdateGPUEndpointRequest struct {
	Generation int64 `json:"generation"`
	GPUEndpointSpec
	Secrets *GPUEndpointSecrets `json:"secrets,omitempty"`
}

type GPUEndpoint struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	URL  string `json:"url"`
	GPUEndpointSpec
	State string `json:"state"`
	// Suspended is spend_cap, usage_stale or account while Gregale holds the
	// endpoint at zero workers.
	Suspended                 string   `json:"suspended,omitempty"`
	LastErrorCode             string   `json:"last_error_code,omitempty"`
	Generation                int64    `json:"generation"`
	SecretNames               []string `json:"secret_names"`
	PriceMillicentsPerGPUHour int64    `json:"price_millicents_per_gpu_hour"`
	SpentThisMonthMillicents  int64    `json:"spent_this_month_millicents"`
	UsageRecordedThrough      string   `json:"usage_recorded_through"`
	CreatedAt                 string   `json:"created_at"`
}

type GPUEndpointsResponse struct {
	Endpoints []GPUEndpoint `json:"endpoints"`
	Limit     int           `json:"limit"`
}

type CreateGPUEndpointTokenRequest struct {
	Name string `json:"name"`
}

// GPUEndpointToken carries Token only in the answer that creates it.
type GPUEndpointToken struct {
	Name      string `json:"name"`
	Token     string `json:"token,omitempty"`
	CreatedAt string `json:"created_at,omitempty"`
}

type GPUEndpointTokensResponse struct {
	Tokens []GPUEndpointToken `json:"tokens"`
}

const gpuEndpointsPath = "/v1/gpu-endpoints"

func gpuEndpointPath(id string) string { return gpuEndpointsPath + "/" + url.PathEscape(id) }

// ListGPUEndpoints lists the account's GPU endpoints.
func (c *Client) ListGPUEndpoints(ctx context.Context) (GPUEndpointsResponse, error) {
	var out GPUEndpointsResponse
	return out, c.do(ctx, http.MethodGet, gpuEndpointsPath, nil, &out)
}

// CreateGPUEndpoint reserves an endpoint; it is ready once its state says so.
func (c *Client) CreateGPUEndpoint(ctx context.Context, request CreateGPUEndpointRequest) (GPUEndpoint, error) {
	var out GPUEndpoint
	return out, c.do(ctx, http.MethodPost, gpuEndpointsPath, request, &out)
}

// GetGPUEndpoint reads one endpoint with this month's spend.
func (c *Client) GetGPUEndpoint(ctx context.Context, id string) (GPUEndpoint, error) {
	var out GPUEndpoint
	return out, c.do(ctx, http.MethodGet, gpuEndpointPath(id), nil, &out)
}

// UpdateGPUEndpoint replaces an endpoint's specification.
func (c *Client) UpdateGPUEndpoint(ctx context.Context, id string, request UpdateGPUEndpointRequest) (GPUEndpoint, error) {
	var out GPUEndpoint
	return out, c.do(ctx, http.MethodPut, gpuEndpointPath(id), request, &out)
}

// DeleteGPUEndpoint stops an endpoint and deletes it once its last usage is in.
func (c *Client) DeleteGPUEndpoint(ctx context.Context, id string) (GPUEndpoint, error) {
	var out GPUEndpoint
	return out, c.do(ctx, http.MethodDelete, gpuEndpointPath(id), nil, &out)
}

// ListGPUEndpointTokens lists an endpoint's tokens without their values.
func (c *Client) ListGPUEndpointTokens(ctx context.Context, id string) (GPUEndpointTokensResponse, error) {
	var out GPUEndpointTokensResponse
	return out, c.do(ctx, http.MethodGet, gpuEndpointPath(id)+"/tokens", nil, &out)
}

// CreateGPUEndpointToken makes a bearer token that calls only this endpoint.
func (c *Client) CreateGPUEndpointToken(ctx context.Context, id, name string) (GPUEndpointToken, error) {
	var out GPUEndpointToken
	return out, c.do(ctx, http.MethodPost, gpuEndpointPath(id)+"/tokens", CreateGPUEndpointTokenRequest{Name: name}, &out)
}

// RevokeGPUEndpointToken deletes a token.
func (c *Client) RevokeGPUEndpointToken(ctx context.Context, id, name string) error {
	return c.do(ctx, http.MethodDelete, gpuEndpointPath(id)+"/tokens/"+url.PathEscape(name), nil, nil)
}
