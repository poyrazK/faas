package apidserver

import (
	"context"

	agentcontextsapi "github.com/onebox-faas/faas/pkg/apid/agentcontexts"
)

// runAgentContextRunSweep removes context runs and needs past their
// retention (ADR-20261218233807 §4, §6), applies drafted proposals (§8)
// and judges package canaries (§7.2). It also removes old working files of
// dev runs and unused agent images, reads the settings of agents in
// code (ADR-20261226200000 §3), runs the test cases of releases and
// judges the rollouts of agent versions (ADR-20261223120000 §5–§7, §11), and
// tests prompt fixes (ADR-20261227160000 §3).
func (s *server) runAgentContextRunSweep(ctx context.Context) {
	if s.agentAPI != nil {
		go s.agentAPI.RunDevSourceSweeper(ctx)
		go s.agentAPI.RunImageSweeper(ctx)
		go s.agentAPI.RunCodeVersions(ctx)
		go s.agentAPI.RunReleaseTests(ctx)
		go s.agentAPI.RunRollouts(ctx)
		s.agentAPI.Prompts = s.newPromptRepository()
		go s.agentAPI.RunPromptFixes(ctx)
	}
	if s.agentContexts == nil {
		return
	}
	if drafts, ok := s.agentContexts.Store.(agentcontextsapi.DraftMaterializer); ok {
		go agentcontextsapi.RunDraftMaterializer(ctx, drafts, s.log)
	}
	if judge, ok := s.agentContexts.Store.(agentcontextsapi.CanaryJudge); ok {
		go agentcontextsapi.RunCanaryJudge(ctx, judge, s.log)
	}
	sweeper, ok := s.agentContexts.Store.(agentcontextsapi.RunSweeper)
	if !ok {
		return
	}
	agentcontextsapi.RunRetentionSweeper(ctx, sweeper, s.log)
}
