package mcpmanagement

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
)

type workspaceBaselineArgs struct {
	SandboxID string `json:"sandbox_id" jsonschema:"Sandbox session ID"`
	api.SandboxWorkspaceBaselineRequest
}

type workspaceDiffArgs struct {
	SandboxID string `json:"sandbox_id" jsonschema:"Sandbox session ID"`
	api.SandboxWorkspaceDiffRequest
}

type workspaceRestoreArgs struct {
	SandboxID string `json:"sandbox_id" jsonschema:"Sandbox session ID"`
	api.SandboxWorkspaceRestoreRequest
}

type workspaceApplyArgs struct {
	SandboxID string `json:"sandbox_id" jsonschema:"Sandbox session ID"`
	api.SandboxWorkspaceApplyRequest
}

type workspacePlanArgs struct {
	SandboxID string `json:"sandbox_id" jsonschema:"Sandbox session ID"`
	api.SandboxWorkspacePlanRequest
}

func (m *management) planSandboxWorkspace(ctx context.Context, a workspacePlanArgs) (any, error) {
	if prob := a.Validate(); prob != nil {
		return nil, invalid("invalid_argument", prob.Detail)
	}
	token, err := m.sessionToken(ctx, a.SandboxID)
	if err != nil {
		return nil, err
	}
	out, err := m.edgeClient().PlanSandboxWorkspace(ctx, a.SandboxID, token, a.SandboxWorkspacePlanRequest)
	return out, m.sandboxDataError(a.SandboxID, err)
}

type workspaceUndoArgs struct {
	SandboxID string `json:"sandbox_id" jsonschema:"Sandbox session ID"`
	api.SandboxWorkspaceUndoRequest
}

func (m *management) undoSandboxWorkspace(ctx context.Context, a workspaceUndoArgs) (any, error) {
	if prob := a.Validate(); prob != nil {
		return nil, invalid("invalid_argument", prob.Detail)
	}
	token, err := m.sessionToken(ctx, a.SandboxID)
	if err != nil {
		return nil, err
	}
	out, err := m.edgeClient().UndoSandboxWorkspace(ctx, a.SandboxID, token, a.SandboxWorkspaceUndoRequest)
	return out, m.sandboxDataError(a.SandboxID, err)
}

func (m *management) applySandboxWorkspace(ctx context.Context, a workspaceApplyArgs) (any, error) {
	if prob := a.ValidateForSession(a.SandboxID); prob != nil {
		return nil, invalid("invalid_argument", prob.Detail)
	}
	token, err := m.sessionToken(ctx, a.SandboxID)
	if err != nil {
		return nil, err
	}
	out, err := m.edgeClient().ApplySandboxWorkspace(ctx, a.SandboxID, token, a.SandboxWorkspaceApplyRequest)
	return out, m.sandboxDataError(a.SandboxID, err)
}

func (m *management) restoreSandboxWorkspaceFile(ctx context.Context, a workspaceRestoreArgs) (any, error) {
	if prob := a.Validate(); prob != nil {
		return nil, invalid("invalid_argument", prob.Detail)
	}
	token, err := m.sessionToken(ctx, a.SandboxID)
	if err != nil {
		return nil, err
	}
	out, err := m.edgeClient().RestoreSandboxWorkspaceFile(ctx, a.SandboxID, token, a.SandboxWorkspaceRestoreRequest)
	return out, m.sandboxDataError(a.SandboxID, err)
}

func (m *management) createWorkspaceBaseline(ctx context.Context, a workspaceBaselineArgs) (any, error) {
	if prob := a.Validate(); prob != nil {
		return nil, invalid("invalid_argument", prob.Detail)
	}
	token, err := m.sessionToken(ctx, a.SandboxID)
	if err != nil {
		return nil, err
	}
	out, err := m.edgeClient().CreateSandboxWorkspaceBaseline(ctx, a.SandboxID, token, a.SandboxWorkspaceBaselineRequest)
	return out, m.sandboxDataError(a.SandboxID, err)
}

func (m *management) diffSandboxWorkspace(ctx context.Context, a workspaceDiffArgs) (any, error) {
	if prob := a.Validate(); prob != nil {
		return nil, invalid("invalid_argument", prob.Detail)
	}
	token, err := m.sessionToken(ctx, a.SandboxID)
	if err != nil {
		return nil, err
	}
	out, err := m.edgeClient().DiffSandboxWorkspace(ctx, a.SandboxID, token, a.SandboxWorkspaceDiffRequest)
	return out, m.sandboxDataError(a.SandboxID, err)
}
