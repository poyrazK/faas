package api

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// How a telemetry destination's credential is sent (ADR-20261222121500
// amendment 4). Basic encodes the value, a "user:password" pair; Header sends
// it as it is in a header the destination names.
const (
	AgentTelemetryAuthNone   = "none"
	AgentTelemetryAuthBearer = "bearer"
	AgentTelemetryAuthBasic  = "basic"
	AgentTelemetryAuthHeader = "header"
)

const (
	// CodeAgentTelemetryNotFound: no telemetry destination of that name.
	// CodeAgentTelemetryExists: one of that name exists.
	// CodeAgentTelemetrySecret: the credential it names cannot be used.
	CodeAgentTelemetryNotFound = "agent_telemetry_not_found"
	CodeAgentTelemetryExists   = "agent_telemetry_exists"
	CodeAgentTelemetrySecret   = "agent_telemetry_secret_unusable" //nolint:gosec // an error code
)

// CreateAgentTelemetryRequest is POST /v1/agent-telemetry. Preset fills in a
// known tool's endpoint and headers, for the Region and Project it needs;
// without one, Endpoint is the OTLP/HTTP base URL, to which /v1/traces is
// appended. Secret is GROUP/KEY, a value of one of the account's secret
// groups. Headers are not secret and are shown again.
type CreateAgentTelemetryRequest struct {
	Name       string            `json:"name"`
	Preset     string            `json:"preset,omitempty"`
	Region     string            `json:"region,omitempty"`
	Project    string            `json:"project,omitempty"`
	Endpoint   string            `json:"endpoint,omitempty"`
	Secret     string            `json:"secret,omitempty"`
	Auth       string            `json:"auth,omitempty"`
	AuthHeader string            `json:"auth_header,omitempty"`
	Headers    map[string]string `json:"headers,omitempty"`
	// IncludeContent also sends what steps read and wrote, for the runs whose
	// agent version records it (record_content).
	IncludeContent bool `json:"include_content,omitempty"`
}

// UpdateAgentTelemetryRequest is PATCH /v1/agent-telemetry/{name}. What is
// not given is kept. An endpoint cannot change: add another destination.
type UpdateAgentTelemetryRequest struct {
	Secret         *string `json:"secret,omitempty"`
	IncludeContent *bool   `json:"include_content,omitempty"`
	Enabled        *bool   `json:"enabled,omitempty"`
}

// AgentTelemetryDestination is where an account's finished agent runs are
// sent as OpenTelemetry traces.
type AgentTelemetryDestination struct {
	Name           string            `json:"name"`
	Preset         string            `json:"preset,omitempty"`
	Endpoint       string            `json:"endpoint"`
	Secret         string            `json:"secret,omitempty"`
	Auth           string            `json:"auth"`
	AuthHeader     string            `json:"auth_header,omitempty"`
	Headers        map[string]string `json:"headers,omitempty"`
	IncludeContent bool              `json:"include_content"`
	Enabled        bool              `json:"enabled"`
	// SentTotal and DroppedTotal count runs.
	SentTotal    int64 `json:"sent_total"`
	DroppedTotal int64 `json:"dropped_total"`
	// LastSuccessAt is the last run the endpoint accepted; LastError is why
	// the newest delivery failed, or empty.
	LastSuccessAt *time.Time `json:"last_success_at,omitempty"`
	LastError     string     `json:"last_error,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

// AgentTelemetryList is GET /v1/agent-telemetry.
type AgentTelemetryList struct {
	Destinations []AgentTelemetryDestination `json:"destinations"`
}

// agentTelemetryPreset is a tool whose OTLP endpoint and headers are known.
// The first region is the default.
type agentTelemetryPreset struct {
	regions    []string
	endpoint   func(region string) string
	auth       string
	authHeader string
	headers    map[string]string
	// projectHeader carries the project; projectNeeded: the tool refuses
	// traces without one.
	projectHeader string
	projectNeeded bool
}

func telemetryHosts(hosts map[string]string, path string) func(string) string {
	return func(region string) string { return "https://" + hosts[region] + path }
}

var (
	telemetryRegionShape = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

	agentTelemetryPresets = map[string]agentTelemetryPreset{
		"braintrust": {regions: []string{"us", "eu"}, auth: AgentTelemetryAuthBearer, projectHeader: "X-Bt-Parent", projectNeeded: true,
			endpoint: telemetryHosts(map[string]string{"us": "api.braintrust.dev", "eu": "api-eu.braintrust.dev"}, "/otel")},
		// Grafana Cloud names the region of a stack, such as prod-us-east-0.
		"grafana": {auth: AgentTelemetryAuthBasic,
			endpoint: func(region string) string { return "https://otlp-gateway-" + region + ".grafana.net/otlp" }},
		"honeycomb": {regions: []string{"us", "eu"}, auth: AgentTelemetryAuthHeader, authHeader: "X-Honeycomb-Team",
			endpoint: telemetryHosts(map[string]string{"us": "api.honeycomb.io", "eu": "api.eu1.honeycomb.io"}, "")},
		"langfuse": {regions: []string{"eu", "us", "jp", "hipaa"}, auth: AgentTelemetryAuthBearer, projectHeader: "Langfuse-Project-Id", projectNeeded: true,
			headers: map[string]string{"X-Langfuse-Ingestion-Version": "4"},
			endpoint: telemetryHosts(map[string]string{"eu": "cloud.langfuse.com", "us": "us.cloud.langfuse.com", "jp": "jp.cloud.langfuse.com",
				"hipaa": "hipaa.cloud.langfuse.com"}, "/api/public/otel")},
		"langsmith": {regions: []string{"us", "eu", "apac"}, auth: AgentTelemetryAuthHeader, authHeader: "X-Api-Key", projectHeader: "Langsmith-Project",
			endpoint: telemetryHosts(map[string]string{"us": "api.smith.langchain.com", "eu": "eu.api.smith.langchain.com", "apac": "apac.api.smith.langchain.com"}, "/otel")},
	}
)

// AgentTelemetryPresets lists the presets by name.
func AgentTelemetryPresets() []string {
	names := make([]string, 0, len(agentTelemetryPresets))
	for name := range agentTelemetryPresets {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// ResolvePreset returns the request with its preset's endpoint, auth and
// headers filled in. A request without a preset is returned as it is.
func (r CreateAgentTelemetryRequest) ResolvePreset() (CreateAgentTelemetryRequest, error) {
	if r.Preset == "" {
		if r.Region != "" || r.Project != "" {
			return r, fmt.Errorf("region and project belong to a preset: %s", strings.Join(AgentTelemetryPresets(), ", "))
		}
		return r, nil
	}
	p, ok := agentTelemetryPresets[r.Preset]
	switch {
	case !ok:
		return r, fmt.Errorf("preset must be one of %s; without a preset, give an endpoint", strings.Join(AgentTelemetryPresets(), ", "))
	case r.Endpoint != "" || r.Auth != "" || r.AuthHeader != "":
		return r, fmt.Errorf("the %s preset sets the endpoint and how the secret is sent; leave endpoint, auth and auth_header out", r.Preset)
	case r.Secret == "":
		return r, fmt.Errorf("the %s preset needs a secret", r.Preset)
	}
	if r.Region == "" && len(p.regions) > 0 {
		r.Region = p.regions[0]
	}
	switch {
	case len(p.regions) > 0 && !slices.Contains(p.regions, r.Region):
		return r, fmt.Errorf("region of the %s preset must be one of %s", r.Preset, strings.Join(p.regions, ", "))
	case !telemetryRegionShape.MatchString(r.Region):
		return r, fmt.Errorf("the %s preset needs a region, such as prod-us-east-0", r.Preset)
	case p.projectHeader == "" && r.Project != "":
		return r, fmt.Errorf("the %s preset takes no project", r.Preset)
	case p.projectNeeded && r.Project == "":
		return r, fmt.Errorf("the %s preset needs a project", r.Preset)
	}
	headers := map[string]string{}
	for k, v := range r.Headers {
		headers[k] = v
	}
	for k, v := range p.headers {
		headers[k] = v
	}
	if r.Project != "" {
		// Braintrust takes a project by name or by ID, and says which.
		if r.Preset == "braintrust" && !strings.Contains(r.Project, ":") {
			r.Project = "project_name:" + r.Project
		}
		headers[p.projectHeader] = r.Project
	}
	r.Endpoint, r.Auth, r.AuthHeader, r.Headers = p.endpoint(r.Region), p.auth, p.authHeader, headers
	return r, nil
}

// AgentTelemetryCredentialHeader is the request header a credential makes; no
// name for a destination without one.
func AgentTelemetryCredentialHeader(auth, header, value string) (string, string) {
	switch auth {
	case AgentTelemetryAuthBearer:
		return "Authorization", "Bearer " + value
	case AgentTelemetryAuthBasic:
		return "Authorization", "Basic " + base64.StdEncoding.EncodeToString([]byte(value))
	case AgentTelemetryAuthHeader:
		return header, value
	}
	return "", ""
}

// AgentTelemetry lists the account's telemetry destinations.
func (c *Client) AgentTelemetry(ctx context.Context) (AgentTelemetryList, error) {
	var out AgentTelemetryList
	return out, c.do(ctx, "GET", "/v1/agent-telemetry", nil, &out)
}

// CreateAgentTelemetry adds a telemetry destination.
func (c *Client) CreateAgentTelemetry(ctx context.Context, req CreateAgentTelemetryRequest) (AgentTelemetryDestination, error) {
	var out AgentTelemetryDestination
	return out, c.do(ctx, "POST", "/v1/agent-telemetry", req, &out)
}

// UpdateAgentTelemetry changes a telemetry destination.
func (c *Client) UpdateAgentTelemetry(ctx context.Context, name string, req UpdateAgentTelemetryRequest) (AgentTelemetryDestination, error) {
	var out AgentTelemetryDestination
	return out, c.do(ctx, "PATCH", "/v1/agent-telemetry/"+url.PathEscape(name), req, &out)
}

// DeleteAgentTelemetry removes a telemetry destination.
func (c *Client) DeleteAgentTelemetry(ctx context.Context, name string) error {
	return c.do(ctx, "DELETE", "/v1/agent-telemetry/"+url.PathEscape(name), nil, nil)
}
