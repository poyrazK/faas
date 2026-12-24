package mcpmanagement

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	startSandboxStackTool = "gregale_start_sandbox_stack"
	getSandboxStackTool   = "gregale_get_sandbox_stack"
	waitSandboxStackTool  = "gregale_wait_sandbox_stack"
	retrySandboxStackTool = "gregale_retry_sandbox_stack"
	stopSandboxStackTool  = "gregale_stop_sandbox_stack"
)

type startSandboxStackArgs struct {
	SandboxID  string                             `json:"sandbox_id" jsonschema:"Sandbox session ID"`
	Services   map[string]api.SandboxStackService `json:"services" jsonschema:"Service definitions keyed by name. Each requires cmd as an argument array."`
	WaitMillis int64                              `json:"wait_ms,omitempty" jsonschema:"Wait for startup for up to 60000 ms. Zero returns immediately."`
}

func (m *management) startSandboxStack(ctx context.Context, a startSandboxStackArgs) (any, error) {
	req := api.SandboxStackRequest{Services: a.Services, WaitMillis: a.WaitMillis}
	if _, prob := req.Order(); prob != nil {
		return nil, invalid("invalid_argument", prob.Detail)
	}
	token, err := m.sessionToken(ctx, a.SandboxID)
	if err != nil {
		return nil, err
	}
	out, err := m.edgeClient().StartSandboxStack(ctx, a.SandboxID, token, req)
	return out, m.sandboxDataError(a.SandboxID, err)
}

type waitSandboxStackArgs struct {
	SandboxID  string `json:"sandbox_id" jsonschema:"Sandbox session ID"`
	WaitMillis int64  `json:"wait_ms,omitempty" jsonschema:"Maximum startup wait in milliseconds. Defaults to 60000, also the maximum."`
}

func (m *management) waitSandboxStack(ctx context.Context, a waitSandboxStackArgs) (any, error) {
	if prob := api.ValidateSandboxStackWait(a.WaitMillis); prob != nil {
		return nil, invalid("invalid_argument", prob.Detail)
	}
	token, err := m.sessionToken(ctx, a.SandboxID)
	if err != nil {
		return nil, err
	}
	out, err := m.edgeClient().WaitSandboxStack(ctx, a.SandboxID, token, a.WaitMillis)
	return out, m.sandboxDataError(a.SandboxID, err)
}

type retrySandboxStackArgs struct {
	SandboxID string `json:"sandbox_id" jsonschema:"Sandbox session ID"`
	api.SandboxStackRetryRequest
}

func (m *management) retrySandboxStack(ctx context.Context, a retrySandboxStackArgs) (any, error) {
	if prob := a.Validate(); prob != nil {
		return nil, invalid("invalid_argument", prob.Detail)
	}
	token, err := m.sessionToken(ctx, a.SandboxID)
	if err != nil {
		return nil, err
	}
	out, err := m.edgeClient().RetrySandboxStack(ctx, a.SandboxID, token, a.SandboxStackRetryRequest)
	return out, m.sandboxDataError(a.SandboxID, err)
}

func (m *management) stackAction(call func(*api.Client, context.Context, string, string) (api.SandboxStack, error)) func(context.Context, sandboxArgs) (any, error) {
	return func(ctx context.Context, a sandboxArgs) (any, error) {
		token, err := m.sessionToken(ctx, a.SandboxID)
		if err != nil {
			return nil, err
		}
		out, err := call(m.edgeClient(), ctx, a.SandboxID, token)
		return out, m.sandboxDataError(a.SandboxID, err)
	}
}
