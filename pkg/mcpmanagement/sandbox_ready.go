package mcpmanagement

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
)

type waitSandboxServiceArgs struct {
	SandboxID string `json:"sandbox_id" jsonschema:"Sandbox session ID"`
	Handle    string `json:"handle" jsonschema:"Command handle returned by background exec in this session"`
	api.SandboxCommandReadyRequest
}

func (m *management) waitSandboxService(ctx context.Context, a waitSandboxServiceArgs) (any, error) {
	if prob := a.Validate(a.Handle); prob != nil {
		return nil, invalid("invalid_argument", prob.Detail)
	}
	token, err := m.sessionToken(ctx, a.SandboxID)
	if err != nil {
		return nil, err
	}
	out, err := m.edgeClient().WaitSandboxCommandReady(ctx, a.SandboxID, token, a.Handle, a.SandboxCommandReadyRequest)
	return out, m.sandboxDataError(a.SandboxID, err)
}
