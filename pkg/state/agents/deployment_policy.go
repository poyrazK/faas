// adr: 20261223120000
package agents

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/agentsearch"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// resolvePolicy replaces the outbound integrations that a declared agent's
// connections and web search name with their IDs. Whether each one can serve
// its use is checked when a version is made.
func (s *Store) resolvePolicy(ctx context.Context, tx pgx.Tx, accountID string, d *DeployedAgent) error {
	policy := d.Spec.CapabilityPolicy
	if policy == nil || policy.Data == nil && len(policy.Web) == 0 {
		return nil
	}
	resolve := func(name string) (string, error) {
		ids, err := s.q.AgentOutboundIntegrationsNamed(ctx, tx, sqlc.AgentOutboundIntegrationsNamedParams{AccountID: accountID, Name: name})
		if err != nil {
			return "", fmt.Errorf("find outbound integration: %w", err)
		}
		if len(ids) != 1 {
			return "", &ReferenceError{Agent: d.Name, Kind: ReferenceIntegration, Name: name, Ambiguous: len(ids) > 1}
		}
		return ids[0], nil
	}
	resolved := *policy
	if policy.Data != nil {
		data := api.AgentCapabilityData{Connections: append([]api.AgentConnection(nil), policy.Data.Connections...)}
		for i := range data.Connections {
			c := &data.Connections[i]
			if c.Provider != "" {
				continue
			}
			id, err := resolve(c.Integration)
			if err != nil {
				return err
			}
			c.Integration = id
		}
		resolved.Data = &data
	}
	if len(policy.Web) > 0 {
		web, err := agentsearch.ReplaceIntegrations(policy.Web, resolve)
		if err != nil {
			return err
		}
		resolved.Web = web
	}
	d.Spec.CapabilityPolicy = &resolved
	return nil
}
