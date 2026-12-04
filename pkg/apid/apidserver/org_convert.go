package apidserver

import (
	"fmt"
	"net/http"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/orgmoves"
	"github.com/onebox-faas/faas/pkg/authz"
	"github.com/onebox-faas/faas/pkg/state"
)

// convertOrgToPersonal is POST /v1/orgs/{slug}/convert (ADR-20261204061753):
// the organization's only member, an owner, moves every project and
// standalone app into their personal account in one transaction; the
// organization's keys are revoked and the organization is deleted. A dry run
// lists what would move. The route checks the moves flag first
// (orgMovesAvailable).
func (s *server) convertOrgToPersonal(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !s.requireOrgAction(w, r, authz.OrgActionDelete) {
		return
	}
	var req api.OrgConvertRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	if !requireBrowserSession(w, r, "Converting an organization to a personal account") ||
		(!req.DryRun && !s.sessionPresenceForIrreversible(w, r, acct, "org_convert")) {
		return
	}
	mem, ok := s.requireMembership(w, r)
	if !ok {
		return
	}
	org, ok := s.loadMutableOrgByMembership(r.Context(), w, mem)
	if !ok {
		return
	}
	store, ok := s.store.(orgmoves.ConvertStore)
	if !ok {
		api.WriteProblem(w, orgMovesNotFound())
		return
	}
	out, problem := orgmoves.Convert(r.Context(), store, acct, org, req.DryRun)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if req.DryRun {
		writeJSON(w, http.StatusOK, out.Response)
		return
	}
	s.announceOrgConversion(r, acct, org, out)
	// The moves are committed; a failed deletion leaves the organization
	// empty, and converting again only deletes it.
	if problem := s.deleteEmptyOrg(r.Context(), org); problem != nil {
		api.WriteProblem(w, problem.WithHint("Everything moved to your personal account; convert again to delete the empty organization."))
		return
	}
	s.audit.Emit(r.Context(), "org.converted_to_personal", &acct.ID, map[string]any{
		"org_id": org.ID, "slug": org.Slug, "moves": len(out.Response.Moves), "revoked_keys": out.Response.RevokedKeys,
	})
	writeJSON(w, http.StatusOK, out.Response)
}

// announceOrgConversion records each move as a single move would and mails
// the creators of the revoked keys, each once.
func (s *server) announceOrgConversion(r *http.Request, acct state.Account, org state.Org, out orgmoves.Conversion) {
	ctx := r.Context()
	store, _ := s.store.(orgmoves.Store)
	personal, err := s.store.OrgByPersonalAccount(ctx, acct.ID)
	if err == nil && store != nil {
		for _, move := range out.Response.Moves {
			orgmoves.Announce(ctx, store, orgMoveNotifier{s: s, r: r, acct: acct}, acct.ID, personal.ID, move)
		}
	}
	creators := map[string][]string{}
	for _, key := range out.RevokedKeys {
		creators[key.AccountID] = append(creators[key.AccountID], key.Label)
	}
	ids := make([]string, 0, len(creators))
	for id := range creators {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		change := fmt.Sprintf("%s converted the organization to a personal account; %d API key(s) you created for it were revoked: %v",
			s.orgMemberLabel(ctx, acct.ID), len(creators[id]), creators[id])
		s.mailOrgSecurityEventTo(ctx, "org_converted_to_personal", org.ID, change, []string{id})
	}
}
