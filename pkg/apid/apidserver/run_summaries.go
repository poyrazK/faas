package apidserver

import (
	"context"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/runsummaries"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// listRunSummaries serves GET /v1/run-summaries (ADR-20270101112000).
func (s *server) listRunSummaries(w http.ResponseWriter, r *http.Request, acct state.Account) {
	h := runsummaries.Handler{
		Enabled: func(acct state.Account) bool { return s.platformFlagEnabled(platformflags.RunSummaries, acct) },
		Failed: func(ctx context.Context, operation string, err error) *api.Problem {
			s.log.ErrorContext(ctx, "run summaries", "operation", operation, "err", err)
			return api.ErrInternal("")
		}}
	if store, ok := s.agentStore(); ok {
		h.Store = store
	}
	h.List(w, r, acct)
}
