package apidserver

import (
	"net/http"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apistatus"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// getMCPServerStatus serves a sold MCP server's status to its seller
// (ADR-20261209184217 §4); the logic is pkg/apistatus.
func (s *server) getMCPServerStatus(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !s.platformFlagFor(platformflags.MCPServerStatus, platformflags.Subject{AccountID: acct.ID, Plan: string(acct.Plan)}) {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "MCP server status unavailable", "MCP server status is not enabled for this account").
			WithHint("An operator releases MCP server status account by account. Your credentials are not the cause."))
		return
	}
	days := api.APIStatusDefaultDays
	if raw := r.URL.Query().Get("days"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > api.APIStatusRetentionDays {
			problem := api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation, "Invalid days",
				"days must be a whole number from 1 to "+strconv.Itoa(api.APIStatusRetentionDays)).
				WithDocs("https://gregale.dev/docs/api-monetization#server-status")
			if err == nil {
				problem = problem.WithLimit(api.APIStatusRetentionDays, int64(n))
			}
			api.WriteProblem(w, problem)
			return
		}
		days = n
	}
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	store, ok := s.store.(state.APIStatusStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("server status"))
		return
	}
	resp, err := apistatus.Read(r.Context(), store, app.Slug, app.ID, days, time.Now())
	if err != nil {
		s.log.Error("mcp server status", "err", err, "app_id", app.ID)
		api.WriteProblem(w, api.ErrCapacity("server status"))
		return
	}
	writeJSON(w, http.StatusOK, resp)
}
