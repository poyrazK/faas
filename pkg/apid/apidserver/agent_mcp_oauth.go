// adr: 20261215203446
package apidserver

import (
	"context"
	"net/http"
	"os"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/agentmcp"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/toolgrant"
)

func (s *server) hostedMCPAllowed(acct state.Account) bool {
	return s.agentStepsAllowed(acct) && (s.capGate == nil || s.capGate.Enabled("mcp-hosted-tool-invocations", platformflags.Subject{AccountID: acct.ID, Plan: string(acct.Plan)}))
}

func (s *server) configureHostedMCP(pool *pgxpool.Pool, h *agents.Handler) {
	if pool == nil || os.Getenv("FAAS_AGENT_MCP_OAUTH") != "1" {
		return
	}
	s.privateToolsOnce.Do(func() { s.privateTools = s.newPrivateTools() })
	live := func(ctx context.Context, t agentmcp.Thread) bool {
		acct, err := s.store.AccountByID(ctx, t.Account)
		return err == nil && acct.Active() && s.hostedMCPAllowed(acct) && h.LiveMCPThread(ctx, t)
	}
	if hosted := s.privateTools.HostedMCP(pool, live); hosted != nil {
		s.hostedMCP = hosted
		h.InvokeMCP = hosted.Invoke
		h.DeliverMCP = hosted.DeliverNotifications
	}
}

func (s *server) bindHostedMCP(w http.ResponseWriter, r *http.Request, acct state.Account) {
	principal, ok := httpkit.PrincipalFrom(r)
	if !ok || principal.Key == nil || s.hostedMCP == nil || !s.hostedMCPAllowed(acct) {
		http.NotFound(w, r)
		return
	}
	s.hostedMCP.Bind(w, r, acct)
}

func (s *server) reviewHostedMCP(w http.ResponseWriter, r *http.Request) {
	acct, ok := AccountFrom(r.Context())
	if !ok || s.hostedMCP == nil || !s.hostedMCPAllowed(acct) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if !cliApprovalFresh(r, acct) {
		next := agentmcp.ReviewPath
		if id := r.PathValue("id"); toolgrant.ValidID(id) {
			next += "/" + id
		}
		http.Redirect(w, r, cliApprovalFreshnessURL(acct, next), http.StatusSeeOther)
		return
	}
	s.hostedMCP.Review(w, r, acct.ID, s.sessions)
}
