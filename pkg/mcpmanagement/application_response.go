package mcpmanagement

import (
	"context"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/safetext"
)

const applicationResponseTool = "gregale_verify_application_response"

type applicationResponseArgs struct {
	App           string  `json:"app" jsonschema:"Gregale app slug"`
	DeploymentID  string  `json:"deployment_id" jsonschema:"Exact accepted deployment UUID; not a revision or alias"`
	Path          string  `json:"path,omitempty" jsonschema:"App-relative GET path; defaults to /"`
	ExpectJSON    *string `json:"expect_json,omitempty" jsonschema:"Optional whole JSON value as text, at most 4096 bytes; must match to verify"`
	ExpectSHA256  *string `json:"expect_sha256,omitempty" jsonschema:"Optional lowercase SHA-256 of the exact complete response body. Omit expect_json when supplied. Returns a verdict without the response body"`
	Project       string  `json:"project,omitempty" jsonschema:"Project slug required with a named environment"`
	Environment   string  `json:"environment,omitempty" jsonschema:"Registered named environment; omit for default"`
	ProjectID     string  `json:"project_id,omitempty" jsonschema:"Optional pinned named-environment project UUID; supply environment_id together"`
	EnvironmentID string  `json:"environment_id,omitempty" jsonschema:"Optional pinned named environment UUID; supply project_id together"`
}

type applicationResponseResult struct {
	api.DeploymentResponseCheckResult
	SchemaVersion int       `json:"schema_version"`
	Path          string    `json:"path"`
	CheckedAt     time.Time `json:"checked_at"`
	api.DeploymentResponseEvidence
	PublicAccessVerified bool `json:"public_access_verified"`
}

// The shallower body field omits the preview in SHA-256 mode.
type applicationResponseSHA256Result struct {
	applicationResponseResult
	Body *string `json:"body,omitempty"`
	Code string  `json:"code"`
}

func registerApplicationResponse(s *mcp.Server, m *management) {
	if m.opts.AllowWrites {
		registerTool(s, m, applicationResponseTool, "Run one owner-authorized GET against an exact live deployment. Can wake the app, execute application code and incur costs; requires deploy access. Returns HTTP status and up to 4 KB of untrusted response body. A 2xx passes the HTTP check. Use expect_json for whole-value comparison or expect_sha256 for a digest verdict without the response body. Public access remains unverified. Does not follow redirects, promote, deploy or retry the GET.", false, m.verifyApplicationResponse)
	}
}

func (m *management) verifyApplicationResponse(ctx context.Context, args applicationResponseArgs) (any, error) {
	if !m.opts.AllowWrites {
		return nil, invalid("writes_disabled", "application response checks require a connection with deploy access")
	}
	if !api.ValidAppSlug(args.App) || !api.ValidDeploymentResponseCheckID(args.DeploymentID) {
		return nil, invalid("invalid_argument", "a valid app slug and exact deployment UUID are required")
	}
	if args.Path == "" {
		args.Path = "/"
	}
	if !api.ValidDeploymentResponseCheckPath(args.Path) {
		return nil, invalid("invalid_argument", "path must be a bounded app-relative GET path without a fragment or controls")
	}
	if args.ExpectSHA256 != nil && (args.ExpectJSON != nil || !api.ValidRestoreIdentityDigest(*args.ExpectSHA256)) {
		return nil, invalid("invalid_argument", "use expect_sha256 with a lowercase SHA-256 and omit expect_json")
	}
	if (args.ProjectID == "") != (args.EnvironmentID == "") ||
		args.ProjectID != "" && (args.Project == "" || normalizedScope(args.Environment) == api.DefaultEnvScope ||
			!api.ValidDeploymentResponseCheckID(args.ProjectID) || !api.ValidDeploymentResponseCheckID(args.EnvironmentID)) {
		return nil, invalid("invalid_argument", "supply both pinned UUIDs with a named project and environment")
	}
	var expected string
	if args.ExpectJSON != nil {
		expected = *args.ExpectJSON
	}
	expectation, err := api.ParseDeploymentResponseExpectation(expected, args.ExpectJSON != nil)
	if err != nil {
		return nil, invalid("invalid_argument", err.Error())
	}
	request, deploymentID, err := m.applicationResponseTarget(ctx, args)
	if err != nil {
		return nil, err
	}
	if err := m.requireApplicationResponseSupport(ctx); err != nil {
		return nil, err
	}
	// Reuse the native release-verify API, including its pre/post execution
	// ownership checks and credential isolation. No public-URL fallback.
	result, err := m.client.CheckDeploymentResponse(ctx, args.App, deploymentID, request)
	if err != nil {
		return nil, err
	}
	if !result.Matches(request, deploymentID) {
		return nil, invalid("invalid_response", "response did not identify the selected app, deployment, environment and running instance")
	}
	out := applicationResponseResult{DeploymentResponseCheckResult: result, SchemaVersion: 1, Path: args.Path, CheckedAt: time.Now().UTC()}
	var value any
	if args.ExpectSHA256 != nil {
		evidence := api.EvaluateDeploymentResponseSHA256(result, *args.ExpectSHA256)
		out.DeploymentResponseEvidence, out.Body = evidence.DeploymentResponseEvidence, ""
		value = applicationResponseSHA256Result{applicationResponseResult: out, Code: evidence.Code}
	} else {
		out.DeploymentResponseEvidence = expectation.Evaluate(result)
		// Redaction can expand short credential-like strings. Preserve the body
		// bound after sanitization too, without splitting UTF-8 or hiding truncation.
		out.Body = m.clean(result.Body)
		if len(out.Body) > api.DeploymentResponseCheckMaxBodyBytes {
			out.Body = safetext.Truncate(out.Body, api.DeploymentResponseCheckMaxBodyBytes)
			out.BodyTruncated = true
		}
		value = out
	}
	// Active checks also withhold their response if consent or identity changed.
	return &guardedRead{value: value, check: func(ctx context.Context) error {
		return m.recheckApplicationResponseTarget(ctx, args, request)
	}}, nil
}

func (m *management) applicationResponseTarget(ctx context.Context, args applicationResponseArgs) (api.DeploymentResponseCheckRequest, string, error) {
	var empty api.DeploymentResponseCheckRequest
	app, environment, err := m.appEnvironment(ctx, args.App, args.Project, args.Environment, true)
	if err != nil {
		return empty, "", err
	}
	if app.Slug != args.App {
		return empty, "", invalid("invalid_response", "app does not identify the selected slug")
	}
	if args.EnvironmentID != "" && (args.EnvironmentID != environment.ID || args.ProjectID != environment.ProjectID) {
		return empty, "", invalid("deployment_changed", "the named environment no longer matches the reviewed IDs; review the target again")
	}
	deployment, err := m.client.GetDeployment(ctx, args.DeploymentID)
	if err != nil {
		return empty, "", err
	}
	// The API uses both UUID wire forms. Pin its canonical form for the request
	// and evidence checks, just as release verify does.
	if !api.ValidDeploymentResponseCheckID(deployment.ID) || strings.ReplaceAll(deployment.ID, "-", "") != strings.ReplaceAll(args.DeploymentID, "-", "") || deployment.AppID != app.ID || normalizedScope(deployment.Scope) != normalizedScope(args.Environment) {
		return empty, "", invalid("invalid_response", "deployment does not identify the selected app and environment")
	}
	if deployment.Status != "live" {
		return empty, "", invalid("deployment_not_live", "the selected deployment is not live; inspect that deployment before checking its response")
	}
	request := api.DeploymentResponseCheckRequest{AppID: app.ID, Scope: normalizedScope(deployment.Scope), Path: args.Path, ProjectID: environment.ProjectID, EnvironmentID: environment.ID}
	if err := request.Validate(); err != nil {
		return empty, "", invalid("invalid_response", "app or environment did not identify a valid response-check target")
	}
	return request, deployment.ID, nil
}

func (m *management) requireApplicationResponseSupport(ctx context.Context) error {
	capabilityCtx, cancel := context.WithTimeout(ctx, api.DeploymentResponseCheckPreflightTimeout)
	defer cancel()
	capabilities, err := m.client.GetDeploymentResponseCheckCapabilities(capabilityCtx)
	if err != nil {
		return err
	}
	if capabilities.SupportsCurrentProtocol() {
		return nil
	}
	if capabilities.ProtocolVersion != api.DeploymentResponseCheckProtocolVersion || capabilities.UnavailableReason == api.DeploymentResponseCheckGatewayUnsupported || capabilities.UnavailableReason == api.DeploymentResponseCheckGatewayUnconfigured {
		return invalid("verification_unsupported", "the installation has incompatible application response-check support; update or configure it before checking again")
	}
	return invalid("verification_unavailable", "application response checks are temporarily unavailable; inspect the deployment before checking again")
}

func (m *management) recheckApplicationResponseTarget(ctx context.Context, args applicationResponseArgs, request api.DeploymentResponseCheckRequest) error {
	if err := m.authorizeToolArgs(ctx, args, true); err != nil {
		return err
	}
	current, environment, err := m.appEnvironment(ctx, args.App, args.Project, args.Environment, true)
	if err != nil {
		return err
	}
	if current.ID != request.AppID || current.Slug != args.App || environment.ID != request.EnvironmentID || environment.ProjectID != request.ProjectID {
		return invalid("app_access_denied", "app or environment identity changed during the response check; review access again")
	}
	return nil
}

func applicationResponseSchema() map[string]any {
	props := map[string]any{}
	for _, name := range []string{"app_id", "deployment_id", "scope", "project_id", "environment_id", "instance_id", "path", "method", "body"} {
		props[name] = map[string]any{"type": "string"}
	}
	props["schema_version"] = map[string]any{"type": "integer", "const": 1}
	props["http_status"] = map[string]any{"type": "integer", "minimum": 200, "maximum": 599}
	props["body"] = map[string]any{"type": "string", "maxLength": api.DeploymentResponseCheckMaxBodyBytes}
	props["body_truncated"] = map[string]any{"type": "boolean"}
	props["http_2xx"] = map[string]any{"type": "boolean"}
	props["content_check"] = map[string]any{"type": "string", "enum": []string{"not_requested", "not_checked", "unavailable", "failed", "passed"}}
	props["code"] = map[string]any{"type": "string", "enum": []string{"matched", "body_mismatch", "body_truncated", "http_status"}}
	props["verified"] = map[string]any{"type": "boolean"}
	props["public_access_verified"] = map[string]any{"type": "boolean", "const": false}
	props["checked_at"] = map[string]any{"type": "string", "format": "date-time"}
	return map[string]any{"type": "object", "required": []string{"schema_version", "app_id", "deployment_id", "scope", "instance_id", "http_status", "body_truncated", "path", "checked_at", "http_2xx", "content_check", "verified", "public_access_verified"}, "properties": props, "additionalProperties": false}
}
