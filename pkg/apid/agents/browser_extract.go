package agents

// gregale_browser's extract action (ADR-20261210083758): a model reads the
// session's page through one of the account's AI gateway integrations and
// answers JSON matching the agent's schema.

import (
	"context"
	"encoding/json"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxextract"
)

// extractIntegrations checks an extract's integration; *agentstore.Store
// implements it.
type extractIntegrations interface {
	SandboxExtractIntegration(ctx context.Context, accountID, integrationID string) (bool, error)
}

// extractRefusal is why an extract cannot run, for the agent to act on:
// its schema does not compile, or its integration is not the account's.
func (h *Handler) extractRefusal(ctx context.Context, accountID string, e *api.SandboxBrowserExtract) (string, error) {
	if e == nil {
		return "", nil
	}
	if msg := schemaRefusal(e.Schema); msg != "" {
		return msg, nil
	}
	checker, ok := h.BrowserSessions.(extractIntegrations)
	if !ok {
		return "extract is not available on this control plane", nil
	}
	found, err := checker.SandboxExtractIntegration(ctx, accountID, e.IntegrationID)
	if err != nil {
		return "", err
	}
	if !found {
		return "extract.integration_id " + e.IntegrationID + " is not one of this account's AI gateway integrations", nil
	}
	return "", nil
}

// schemaRefusal is why an extract's schema does not compile, or "".
func schemaRefusal(schema json.RawMessage) string {
	if _, err := sandboxextract.CompileSchema(schema); err != nil {
		return "extract.schema " + err.Error()
	}
	return ""
}
