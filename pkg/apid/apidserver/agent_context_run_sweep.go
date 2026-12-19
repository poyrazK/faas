package apidserver

import (
	"context"

	agentcontextsapi "github.com/onebox-faas/faas/pkg/apid/agentcontexts"
)

// runAgentContextRunSweep removes context runs past their plan's retention
// (ADR-20261218233807 §4).
func (s *server) runAgentContextRunSweep(ctx context.Context) {
	if s.agentContexts == nil {
		return
	}
	sweeper, ok := s.agentContexts.Store.(agentcontextsapi.RunSweeper)
	if !ok {
		return
	}
	agentcontextsapi.RunRetentionSweeper(ctx, sweeper, s.log)
}
