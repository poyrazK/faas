package mcpmanagement

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
)

type previewVerificationArgs struct {
	App          string `json:"app" jsonschema:"Authorized parent app slug"`
	Preview      string `json:"preview" jsonschema:"Root preview slug"`
	Head         string `json:"head" jsonschema:"Full PR head SHA"`
	Path         string `json:"path,omitempty" jsonschema:"App-relative GET path (default /)"`
	DeploymentID string `json:"deployment_id,omitempty" jsonschema:"Pins the exact deployment of this commit"`
}

type previewConfigurationRetryArgs struct {
	App     string `json:"app" jsonschema:"Authorized parent app slug"`
	Preview string `json:"preview" jsonschema:"Root preview slug"`
	Head    string `json:"head" jsonschema:"Full recorded pull request head SHA"`
}

type previewRequestArgs struct {
	App          string `json:"app" jsonschema:"Authorized parent app slug"`
	Preview      string `json:"preview" jsonschema:"Root preview slug"`
	Head         string `json:"head" jsonschema:"Full PR head SHA"`
	Path         string `json:"path" jsonschema:"Verified path without a query"`
	DeploymentID string `json:"deployment_id"`
}

func registerPreviewVerification(s *mcp.Server, m *management) {
	registerPreviewInspection(s, m)
	registerPreviewBrowserRetries(s, m)
	if m.opts.AllowWrites {
		registerTool(s, m, "gregale_verify_preview", "Record the HTTP status from an exact private PR deployment. Requires parent deploy access and can wake and run the app.", false, m.verifyPreview)
		registerTool(s, m, "gregale_request_preview", "GET the verified path on a private PR deployment. Requires parent deploy access, may wake and run the app, and returns untrusted text.", false, m.requestPreview)
		registerTool(s, m, "gregale_retry_preview_configuration", "Retry a single-app PR preview after repairing its reported configuration. Requires default-environment deploy access to the authorized parent app. Pins the recorded head and requests at most one build. Inspect gregale_get_preview for the outcome.", false, m.retryPreviewConfiguration)
	}
}

func (m *management) requestPreview(ctx context.Context, args previewRequestArgs) (any, error) {
	if !api.ValidAppSlug(args.App) || !api.ValidPreviewAppSlug(args.Preview) {
		return nil, invalid("invalid_argument", "a parent app and PR preview root slug are required")
	}
	request := api.PreviewRequest{ParentApp: args.App, CommitSHA: args.Head, DeploymentID: args.DeploymentID, Path: args.Path}
	if err := request.Validate(); err != nil {
		return nil, invalid("invalid_argument", err.Error())
	}
	result, err := m.client.RequestPreview(ctx, args.Preview, request)
	if err != nil {
		return nil, err
	}
	return &guardedRead{value: result, check: func(ctx context.Context) error {
		return m.authorizeToolArgs(ctx, args, true)
	}}, nil
}

func (m *management) retryPreviewConfiguration(ctx context.Context, args previewConfigurationRetryArgs) (any, error) {
	if !api.ValidAppSlug(args.App) || !api.ValidPreviewAppSlug(args.Preview) {
		return nil, invalid("invalid_argument", "a parent app and PR preview root slug are required")
	}
	req := api.PreviewConfigurationRetryRequest{ParentApp: args.App, CommitSHA: args.Head}
	if err := req.Validate(); err != nil {
		return nil, invalid("invalid_argument", err.Error())
	}
	return m.client.RetryPreviewConfiguration(ctx, args.Preview, req)
}

func (m *management) verifyPreview(ctx context.Context, args previewVerificationArgs) (any, error) {
	if !api.ValidAppSlug(args.App) || validateSegment(args.Preview, "preview") != nil {
		return nil, invalid("invalid_argument", "a parent app and PR preview root slug are required")
	}
	if args.Path == "" {
		args.Path = "/"
	}
	request := api.PreviewVerificationRequest{CommitSHA: args.Head, Path: args.Path, ParentApp: args.App, DeploymentID: args.DeploymentID}
	if err := request.Validate(); err != nil {
		return nil, invalid("invalid_argument", err.Error())
	}
	result, err := m.client.VerifyPreview(ctx, args.Preview, request)
	if err != nil {
		return nil, err
	}
	args.DeploymentID = result.DeploymentID
	out := struct {
		api.PreviewVerificationResponse
		Recheck previewVerificationArgs `json:"recheck"`
	}{result, args}
	return &guardedRead{value: out, check: func(ctx context.Context) error {
		return m.authorizeToolArgs(ctx, args, true)
	}}, nil
}
