package apidserver

import (
	"context"
	"fmt"
	"net/http"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agentpurchases"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/purchases"
)

// configureAgentPurchases wires the ADR-20261231203032 API. The internal
// agent-purchases capability hides its routes until it is released.
func (s *server) configureAgentPurchases(pool *pgxpool.Pool) {
	s.agentPurchases = &agentpurchases.Handler{Log: s.log, Org: s.purchaseOrg,
		Audit: func(ctx context.Context, action, accountID string, fields map[string]any) {
			s.audit.Emit(ctx, action, &accountID, fields)
		}}
	if pool != nil {
		s.agentPurchases.Store = purchases.New(pool)
	}
}

// agentPurchase serves one route once the handler is configured.
func (s *server) agentPurchase(serve func(*agentpurchases.Handler, http.ResponseWriter, *http.Request, state.Account)) accountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		if s.agentPurchases == nil {
			api.WriteProblem(w, api.ErrCapacity("agent purchases are unavailable"))
			return
		}
		serve(s.agentPurchases, w, r, acct)
	}
}

// purchaseOrg is the organization whose wallets and policies a request is
// about: the one it acts under, or else the account's own. A member sees what
// agents buy; an owner or an admin decides it.
func (s *server) purchaseOrg(r *http.Request, acct state.Account, change bool) (string, error) {
	personal, err := s.store.OrgByPersonalAccount(r.Context(), acct.ID)
	if err != nil {
		return "", fmt.Errorf("read the account's organization: %w", err)
	}
	id := requestOrgID(r)
	if id == "" || id == personal.ID {
		return personal.ID, nil
	}
	access, ok := s.store.(interface {
		OrgAccessSnapshot(ctx context.Context, orgID, accountID string) (state.OrgAccessSnapshot, error)
	})
	if !ok {
		return "", state.ErrNotFound
	}
	member, err := access.OrgAccessSnapshot(r.Context(), id, acct.ID)
	if err != nil {
		return "", fmt.Errorf("read organization access: %w", err)
	}
	if change && member.Role != state.OrgRoleOwner && member.Role != state.OrgRoleAdmin {
		return "", state.ErrNotFound
	}
	return id, nil
}
