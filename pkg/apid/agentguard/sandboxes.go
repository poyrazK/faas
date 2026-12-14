package agentguard

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// SandboxCaps returns the caps a sandbox session the key starts counts
// against (ADR-20261213183141 §1–§2): the connection's open sessions and,
// for a keyless CI run token, the run's. A key that is not an agent
// connection is capped by nothing here.
func (g *Guard) SandboxCaps(ctx context.Context, acct state.Account, key state.APIKey) (agentstore.CreatorCaps, error) {
	if !key.ProjectLimitable() {
		return agentstore.CreatorCaps{}, nil
	}
	if uuid.Validate(key.ID) != nil {
		return agentstore.CreatorCaps{}, nil // not a stored key
	}
	limits, err := g.Limits(ctx, key.ID, acct.Plan)
	if err != nil {
		return agentstore.CreatorCaps{}, fmt.Errorf("agent connection limits: %w", err)
	}
	caps := agentstore.CreatorCaps{Enforce: true, KeyMax: limits.Sandboxes}
	if key.AgentRunTokenID == "" {
		return caps, nil
	}
	ids, err := g.Store.AgentRunTokenIDs(ctx, key.AgentRunTokenID)
	if err != nil {
		return agentstore.CreatorCaps{}, fmt.Errorf("keyless run tokens: %w", err)
	}
	caps.RunTokenID, caps.RunTokenIDs, caps.RunMax = key.AgentRunTokenID, ids, limits.RunSandboxes
	return caps, nil
}
