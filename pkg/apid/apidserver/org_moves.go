package apidserver

import (
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/orgmoves"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// moveIntoOrg is POST /v1/orgs/{slug}/moves (ADR-20261129140000): move a
// project with its apps, or a standalone app, into {slug}. It needs a recent
// browser sign-in by an owner or admin of both organizations.
func (s *server) moveIntoOrg(w http.ResponseWriter, r *http.Request, acct state.Account) {
	mem, ok := s.requireMembership(w, r)
	if !ok {
		return
	}
	target, err := s.store.OrgBySlug(r.Context(), r.PathValue("slug"))
	store, moves := s.store.(orgmoves.Store)
	if err != nil || !moves || !s.platformFlagFor(platformflags.OrgResourceMoves,
		platformflags.Subject{AccountID: acct.ID, OrgID: target.ID, Plan: string(target.Plan)}) {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "moving projects between organizations is not available"))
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
	if out.DryRun {
		writeJSON(w, http.StatusOK, out)
		return
	}
	s.announceOrgResourceMove(r, acct, target.ID, out)
	writeJSON(w, http.StatusOK, out)
}

// announceOrgResourceMove records a committed move in both organizations'
// activity feeds and mails both organizations' owners and the actor
// (ADR-20261129140000 rule 7).
func (s *server) announceOrgResourceMove(r *http.Request, acct state.Account, targetID string, out api.OrgMoveResponse) {
	data := map[string]any{"move_id": out.ID, "kind": out.Kind, "name": out.Name, "from_org": out.FromOrg, "to_org": out.ToOrg, "app_ids": out.AppIDs}
	change := out.Kind + " " + out.Name + " moved from " + out.FromOrg + " to " + out.ToOrg + " by " + s.orgMemberLabel(r.Context(), acct.ID)
	// The actor is copied on the target's mail only, so they get one.
	also := acct.ID
	for _, orgID := range []string{targetID, s.orgIDBySlug(r, out.FromOrg)} {
		if orgID == "" {
			continue
		}
		s.recordOrgActivity(r.Context(), newOrgAccessActivity(r, acct, orgID, "org.resource_moved", out.Kind, data))
		s.mailOrgSecurityEvent(r.Context(), "org_resource_moved", orgID, change, also)
		also = ""
	}
}

func (s *server) orgIDBySlug(r *http.Request, slug string) string {
	org, err := s.store.OrgBySlug(r.Context(), slug)
	if err != nil {
		return ""
	}
	return org.ID
}
