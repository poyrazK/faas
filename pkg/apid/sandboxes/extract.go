package sandboxes

// Structured extraction (ADR-20261210083758 §1): the extract action names
// one of the account's AI gateway integrations, a model and a JSON Schema.
// apid compiles the schema and checks the integration as the action is
// recorded, so a bad request fails at once rather than after the page read.

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxextract"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// extractIntegrations checks an extract's integration; *agentstore.Store
// implements it.
type extractIntegrations interface {
	SandboxExtractIntegration(ctx context.Context, accountID, integrationID string) (bool, error)
}

// extractRefusal refuses an extract action apid cannot record: the switch
// is off, its schema does not compile, or its integration is not the
// account's. Other kinds pass; ValidateSandboxAction refuses an extract
// field on them.
func (h *Handler) extractRefusal(ctx context.Context, store any, accountID string, kind string,
	args agentstore.SandboxActionArgs) *api.Problem {
	if kind != api.SandboxBrowserActionExtract || args.Extract == nil {
		return nil
	}
	if !h.BrowserExtract {
		return api.ErrSandboxExtractUnavailable()
	}
	if _, err := sandboxextract.CompileSchema(args.Extract.Schema); err != nil {
		return api.ErrValidation("extract.schema " + err.Error())
	}
	checker, ok := store.(extractIntegrations)
	if !ok {
		return api.ErrSandboxExtractUnavailable()
	}
	found, err := checker.SandboxExtractIntegration(ctx, accountID, args.Extract.IntegrationID)
	if err != nil {
		return api.ErrCapacity("the extract's AI integration could not be checked; retry")
	}
	if !found {
		return api.ErrSandboxExtractIntegration(args.Extract.IntegrationID)
	}
	return nil
}
