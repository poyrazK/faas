package mcpmanagement

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
)

func (m *management) sandboxStorageInsights(ctx context.Context, _ struct{}) (any, error) {
	return m.client.GetSandboxStorageInsights(ctx)
}

func (m *management) previewSandboxStorageCleanup(ctx context.Context, p api.SandboxCachePolicy) (any, error) {
	return m.client.PreviewSandboxStorageCleanup(ctx, p)
}

func (m *management) putSandboxCachePolicy(ctx context.Context, p api.SandboxCachePolicy) (any, error) {
	return m.client.PutSandboxCachePolicy(ctx, p)
}

func (m *management) deleteSandboxCachePolicy(ctx context.Context, _ struct{}) (any, error) {
	if err := m.client.DeleteSandboxCachePolicy(ctx); err != nil {
		return nil, err
	}
	return map[string]bool{"disabled": true}, nil
}
