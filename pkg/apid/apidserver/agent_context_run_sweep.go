package apidserver

import (
	"context"

	agentcontextsapi "github.com/onebox-faas/faas/pkg/apid/agentcontexts"
)

// runAgentContextRunSweep removes context runs and needs past their
// retention (ADR-20261218233807 §4, §6), and applies drafted proposals
// (§8).
func (s *server) runAgentContextRunSweep(ctx context.Context) {
	if s.agentContexts == nil {
		return
	}
	if drafts, ok := s.agentContexts.Store.(agentcontextsapi.DraftMaterializer); ok {
		go agentcontextsapi.RunDraftMaterializer(ctx, drafts, s.log)
	}
	sweeper, ok := s.agentContexts.Store.(agentcontextsapi.RunSweeper)
	if !ok {
		return
	}
	agentcontextsapi.RunRetentionSweeper(ctx, sweeper, s.log)
}
