package api

import (
	"context"
	"net/http"
	"net/url"
	"strings"
)

const (
	SandboxJobSecretMaxBytes        = 4 << 10
	SandboxJobSecretMaxBindings     = 8
	SandboxJobSecretsPerEnvironment = 32
	CodeSandboxJobSecretUnavailable = "sandbox_job_secret_unavailable"
)

// SandboxJobSecretPath identifies an explicitly provisioned sandbox credential.
type SandboxJobSecretPath struct {
	Project     string
	Environment string
	Key         string
}

func ParseSandboxJobSecretPath(ref string) (SandboxJobSecretPath, *Problem) {
	parts := strings.Split(ref, "/")
	if len(parts) != 3 || !ValidProjectSlug(parts[0]) || !ValidProjectEnvironmentSlug(parts[1]) || ValidateSecretKey(parts[2]) != nil {
		return SandboxJobSecretPath{}, ErrValidation("give a sandbox job secret reference as PROJECT/ENVIRONMENT/KEY")
	}
	if parts[1] == "production" || parts[1] == DefaultEnvScope {
		return SandboxJobSecretPath{}, ErrValidation("use a non-production environment for sandbox job secrets")
	}
	return SandboxJobSecretPath{Project: parts[0], Environment: parts[1], Key: parts[2]}, nil
}

func (p SandboxJobSecretPath) String() string {
	return p.Project + "/" + p.Environment + "/" + p.Key
}

func (p SandboxJobSecretPath) apiPath() string {
	return "/v1/sandbox-job-secrets/" + url.PathEscape(p.Project) + "/" + url.PathEscape(p.Environment) + "/" + url.PathEscape(p.Key)
}

// SandboxJobSecretRef names an environment variable and its credential.
type SandboxJobSecretRef struct {
	Env       string `json:"env" jsonschema:"Environment variable for the job command"`
	Reference string `json:"reference" jsonschema:"Provisioned sandbox job secret as PROJECT/ENVIRONMENT/KEY"`
	// Broker makes the secret a brokered credential of the job's session
	// (ADR-20261208174206 §8): the command sees a placeholder in Env, and
	// the egress gateway swaps the value in only on HTTPS requests to Hosts.
	Broker *SandboxJobSecretBroker `json:"broker,omitempty" jsonschema:"Keep the value out of the sandbox: the command sees a placeholder, swapped for the value only on HTTPS requests to these hosts"`
}

// SandboxJobSecretBroker is where a brokered job secret may go.
type SandboxJobSecretBroker struct {
	Hosts   []string `json:"hosts" jsonschema:"Hosts the value may go to, e.g. api.github.com or *.example.com"`
	Headers []string `json:"headers,omitempty" jsonschema:"Request headers the placeholder is swapped in besides Authorization"`
	Query   []string `json:"query,omitempty" jsonschema:"Query parameters the placeholder is swapped in"`
}

// SandboxCredential is the brokered credential a job secret becomes, with
// value; nil when the secret is not brokered.
func (r SandboxJobSecretRef) SandboxCredential(value string) *SandboxCredential {
	if r.Broker == nil {
		return nil
	}
	return &SandboxCredential{Env: r.Env, Hosts: r.Broker.Hosts, Headers: r.Broker.Headers, Query: r.Broker.Query, Value: value}
}

// SandboxJobSecretBinding identifies the granted credential. Version is set
// when the worker resolves the value for the command.
type SandboxJobSecretBinding struct {
	SandboxJobSecretRef
	BindingID string `json:"binding_id"`
	Version   int64  `json:"version,omitempty"`
}

// SandboxJobSecret describes a provisioned credential without its value.
type SandboxJobSecret struct {
	BindingID string `json:"binding_id"`
	Reference string `json:"reference"`
	Version   int64  `json:"version"`
}

type PutSandboxJobSecretRequest struct {
	Value string `json:"value"`
}

func ErrSandboxJobSecretUnavailable() *Problem {
	return NewProblem(http.StatusConflict, CodeSandboxJobSecretUnavailable, "Sandbox job secret unavailable",
		"A referenced sandbox credential is missing, revoked, or could not be opened.")
}

func (c *Client) PutSandboxJobSecret(ctx context.Context, path SandboxJobSecretPath, value string) (SandboxJobSecret, error) {
	var result SandboxJobSecret
	client := *c.http
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	err := c.doWithClientAndHeadersAndIdempotencyKeyPolicy(ctx, &client, http.MethodPut, path.apiPath(), PutSandboxJobSecretRequest{Value: value}, &result, "", nil, false)
	return result, err
}

func (c *Client) RevokeSandboxJobSecret(ctx context.Context, path SandboxJobSecretPath) error {
	return c.do(ctx, http.MethodDelete, path.apiPath(), nil, nil)
}
