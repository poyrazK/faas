package api

import (
	"context"
	"net/url"
	"time"
)

// Signals of a sandbox telemetry destination (ADR-20261226103000 §1).
const (
	SandboxTelemetryMetrics = "metrics"
	SandboxTelemetryLogs    = "logs"
)

// SandboxTelemetryNamespace binds a destination's sealed headers to it.
func SandboxTelemetryNamespace(destinationID string) string {
	return "sandbox_telemetry:" + destinationID
}

// CreateSandboxTelemetryRequest is POST /v1/sandbox-telemetry. Endpoint is
// the OTLP/HTTP base URL: /v1/metrics and /v1/logs are appended. No Signals
// means both.
type CreateSandboxTelemetryRequest struct {
	Name     string            `json:"name"`
	Endpoint string            `json:"endpoint"`
	Headers  map[string]string `json:"headers,omitempty"`
	Signals  []string          `json:"signals,omitempty"`
}

// UpdateSandboxTelemetryRequest is PATCH /v1/sandbox-telemetry/{name}. What
// is not given is kept; Headers replaces every header, and {} removes them.
type UpdateSandboxTelemetryRequest struct {
	Endpoint *string            `json:"endpoint,omitempty"`
	Headers  *map[string]string `json:"headers,omitempty"`
	Signals  []string           `json:"signals,omitempty"`
	Enabled  *bool              `json:"enabled,omitempty"`
}

// SandboxTelemetryDestination is where an account's sandbox metrics and
// lifecycle events go. Header values are never returned.
type SandboxTelemetryDestination struct {
	Name         string   `json:"name"`
	Endpoint     string   `json:"endpoint"`
	HeaderNames  []string `json:"header_names,omitempty"`
	Signals      []string `json:"signals"`
	Enabled      bool     `json:"enabled"`
	DroppedTotal int64    `json:"dropped_total"`
	// FailingSince is set while the endpoint accepts nothing. LastSuccessAt is
	// the last delivery it accepted. LastError is what went wrong in the newest
	// one, or empty; without FailingSince, the rest of it was accepted.
	FailingSince  *time.Time `json:"failing_since,omitempty"`
	LastSuccessAt *time.Time `json:"last_success_at,omitempty"`
	LastError     string     `json:"last_error,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

// SandboxTelemetryList is GET /v1/sandbox-telemetry.
type SandboxTelemetryList struct {
	Destinations []SandboxTelemetryDestination `json:"destinations"`
}

// SandboxTelemetry lists the account's telemetry destinations.
func (c *Client) SandboxTelemetry(ctx context.Context) (SandboxTelemetryList, error) {
	var out SandboxTelemetryList
	return out, c.do(ctx, "GET", "/v1/sandbox-telemetry", nil, &out)
}

// CreateSandboxTelemetry adds a telemetry destination.
func (c *Client) CreateSandboxTelemetry(ctx context.Context, req CreateSandboxTelemetryRequest) (SandboxTelemetryDestination, error) {
	var out SandboxTelemetryDestination
	return out, c.do(ctx, "POST", "/v1/sandbox-telemetry", req, &out)
}

// UpdateSandboxTelemetry changes a telemetry destination.
func (c *Client) UpdateSandboxTelemetry(ctx context.Context, name string, req UpdateSandboxTelemetryRequest) (SandboxTelemetryDestination, error) {
	var out SandboxTelemetryDestination
	return out, c.do(ctx, "PATCH", "/v1/sandbox-telemetry/"+url.PathEscape(name), req, &out)
}

// DeleteSandboxTelemetry removes a telemetry destination.
func (c *Client) DeleteSandboxTelemetry(ctx context.Context, name string) error {
	return c.do(ctx, "DELETE", "/v1/sandbox-telemetry/"+url.PathEscape(name), nil, nil)
}
