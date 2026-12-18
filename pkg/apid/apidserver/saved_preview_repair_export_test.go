//go:build !no_pg

package apidserver

import (
	"context"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubrepair"
	"github.com/onebox-faas/faas/pkg/repairpatch"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) UseRepairGitHubFixture(client GithubdClient, transport http.RoundTripper) {
	s.githubd = client
	s.replayDraftGitHubTransport = transport
}

// RunPromotionRepairPreviewPass exercises the real worker with the test store.
func (s *server) RunPromotionRepairPreviewPass(ctx context.Context) {
	if store, ok := s.store.(state.PromotionRepairPreviewStore); ok {
		s.runPromotionRepairPreviewPass(ctx, store)
	}
}

func (s *server) UseRepairPatchFixture(run func(context.Context, state.PromotionRepairPatchPlan, api.PromotionRepairPatchRequest) (repairpatch.Result, error)) {
	s.repairPatchRunner = run
}

func (s *server) RunPromotionRepairPatchPass(ctx context.Context) {
	if store, ok := s.store.(state.PromotionRepairPatchStore); ok {
		s.runPromotionRepairPatchPass(ctx, store)
	}
}

// RunGitHubRepairRequestPass runs one durable APID request against the fixture store.
func (s *server) RunGitHubRepairRequestPass(ctx context.Context, jobs *githubrepair.Store) {
	s.runGitHubRepairRequestPass(ctx, jobs)
}
