package mcpmanagement

import (
	"context"

	"github.com/onebox-faas/faas/pkg/sandboxdoctor"
)

type sandboxProviderArgs struct {
	sandboxArgs
	Provider string `json:"provider" jsonschema:"Provider to probe (anthropic)"`
}

func (m *management) sandboxDoctor(ctx context.Context, a sandboxArgs) (any, error) {
	if err := validateSegment(a.SandboxID, "sandbox_id"); err != nil {
		return nil, err
	}
	return sandboxdoctor.Inspect(ctx, m.edgeClient(), a.SandboxID, "")
}

func (m *management) probeSandboxProvider(ctx context.Context, a sandboxProviderArgs) (any, error) {
	if err := validateSegment(a.SandboxID, "sandbox_id"); err != nil {
		return nil, err
	}
	if a.Provider != sandboxdoctor.ProviderAnthropic {
		return nil, invalid("invalid_argument", "provider must be anthropic")
	}
	return sandboxdoctor.Inspect(ctx, m.edgeClient(), a.SandboxID, a.Provider)
}
