package apidserver

import (
	"context"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/orgmoves"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// orgMovesAvailable answers 404 while moving into {slug} is off, before
// step-up asks the caller to sign in again for a route that is not there.
func (s *server) orgMovesAvailable(next accountHandler) accountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		target, err := s.store.OrgBySlug(r.Context(), r.PathValue("slug"))
		_, moves := s.store.(orgmoves.Store)
		if err != nil || !moves || !s.platformFlagFor(platformflags.OrgResourceMoves,
			platformflags.Subject{AccountID: acct.ID, OrgID: target.ID, Plan: string(target.Plan)}) {
			api.WriteProblem(w, orgMovesNotFound())
			return
		}
		next(w, r, acct)
	}
}

func orgMovesNotFound() *api.Problem {
	return api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "moving projects between organizations is not available")
}

// moveIntoOrg is POST /v1/orgs/{slug}/moves (ADR-20261129140000): move a
// project with its apps, or a standalone app, into {slug}. It needs a recent
// browser sign-in by an owner or admin of both organizations; the route
// checks the flag first (orgMovesAvailable).
func (s *server) moveIntoOrg(w http.ResponseWriter, r *http.Request, acct state.Account) {
	mem, ok := s.requireMembership(w, r)
	if !ok {
		return
	}
	target, err := s.store.OrgBySlug(r.Context(), r.PathValue("slug"))
	store, moves := s.store.(orgmoves.Store)
	if err != nil || !moves || mem.OrgID != target.ID {
		// The role below must be the caller's role in the URL's
		// organization, the one the move goes into.
		api.WriteProblem(w, orgMovesNotFound())
		return
	}
	if !requireBrowserSession(w, r, "Moving a project between organizations") {
		return
	}
	var req api.OrgMoveRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	out, problem := orgmoves.Move(r.Context(), store, acct, target, mem.Role, req)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if !out.DryRun {
		orgmoves.Announce(r.Context(), store, orgMoveNotifier{s: s, r: r, acct: acct}, acct.ID, target.ID, out)
	}
	writeJSON(w, http.StatusOK, out)
}

// orgMoveNotifier is apid's activity feed and security mail for a move.
type orgMoveNotifier struct {
	s    *server
	r    *http.Request
	acct state.Account
}

func (n orgMoveNotifier) RecordMoveActivity(ctx context.Context, orgID, resourceType string, data map[string]any) {
	n.s.recordOrgActivity(ctx, newOrgAccessActivity(n.r, n.acct, orgID, "org.resource_moved", resourceType, data))
}

func (n orgMoveNotifier) OrgOwners(ctx context.Context, orgID string) []string {
	return n.s.orgOwnerIDs(ctx, orgID)
}

func (n orgMoveNotifier) MemberLabel(ctx context.Context, accountID string) string {
	return n.s.orgMemberLabel(ctx, accountID)
}

func (n orgMoveNotifier) MailMove(ctx context.Context, orgID, change string, accountIDs []string) {
	n.s.mailOrgSecurityEventTo(ctx, "org_resource_moved", orgID, change, accountIDs)
}
