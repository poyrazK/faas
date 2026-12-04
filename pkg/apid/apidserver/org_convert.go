package apidserver

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/orgmoves"
	"github.com/onebox-faas/faas/pkg/authz"
	"github.com/onebox-faas/faas/pkg/db"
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
	if problem != nil || req.DryRun {
		writeConvertAnswer(w, out, problem)
		return
	}
	s.recordOrgConversion(r, acct, org, out)
	// The moves are committed; a failed deletion leaves the organization
	// empty, and converting again only deletes it.
	if problem := s.deleteEmptyOrg(r.Context(), org); problem != nil {
		api.WriteProblem(w, problem.WithHint("Everything moved to your personal account; convert again to delete the empty organization."))
		return
	}
	s.audit.Emit(r.Context(), "org.deleted", &acct.ID, map[string]any{"org_id": org.ID, "slug": org.Slug, "soft": true, "converted": true})
	writeJSON(w, http.StatusOK, out.Response)
}

func writeConvertAnswer(w http.ResponseWriter, out orgmoves.Conversion, problem *api.Problem) {
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	writeJSON(w, http.StatusOK, out.Response)
}

// recordOrgConversion runs once the moves commit, before the deletion: the
// gateway drops the revoked keys, the audit log and activity feeds record
// what moved, and the owner gets one mail (not one per move); each other
// creator of a revoked key gets one mail naming their keys.
func (s *server) recordOrgConversion(r *http.Request, acct state.Account, org state.Org, out orgmoves.Conversion) {
	ctx := r.Context()
	if len(out.RevokedKeys) > 0 {
		_ = s.notif.Notify(ctx, db.NotifyKeyChanged, `{"kind":"revoked","org":"`+org.ID+`"}`)
	}
	s.audit.Emit(ctx, "org.converted_to_personal", &acct.ID, map[string]any{
		"org_id": org.ID, "slug": org.Slug, "personal_org": out.Response.PersonalOrg,
		"moves": len(out.Response.Moves), "revoked_keys": out.Response.RevokedKeys,
	})
	if store, ok := s.store.(orgmoves.Store); ok {
		quiet := convertNotifier{orgMoveNotifier{s: s, r: r, acct: acct}}
		if personal, err := s.store.OrgByPersonalAccount(ctx, acct.ID); err == nil {
			for _, move := range out.Response.Moves {
				orgmoves.Announce(ctx, store, quiet, acct.ID, personal.ID, move)
			}
		}
	}
	keys := revokedKeyLabels(out.RevokedKeys)
	moved := make([]string, 0, len(out.Response.Moves))
	for _, m := range out.Response.Moves {
		moved = append(moved, m.Kind+" "+m.Name)
	}
	summary := fmt.Sprintf("%s converted the organization to their personal account %s; moved: %s",
		s.orgMemberLabel(ctx, acct.ID), out.Response.PersonalOrg, orNone(moved))
	if mine := keys[acct.ID]; len(mine) > 0 {
		summary += "; revoked API keys: " + strings.Join(mine, ", ")
	}
	s.mailOrgSecurityEventTo(ctx, "org_converted_to_personal", org.ID, summary, []string{acct.ID})
	s.mailRevokedKeyCreators(ctx, acct, org, keys)
}

func (s *server) mailRevokedKeyCreators(ctx context.Context, acct state.Account, org state.Org, keys map[string][]string) {
	ids := make([]string, 0, len(keys))
	for id := range keys {
		if id != acct.ID {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	for _, id := range ids {
		change := fmt.Sprintf("%s converted the organization to a personal account; API keys you created for it were revoked: %s",
			s.orgMemberLabel(ctx, acct.ID), strings.Join(keys[id], ", "))
		s.mailOrgSecurityEventTo(ctx, "org_converted_to_personal", org.ID, change, []string{id})
	}
}

// revokedKeyLabels groups the revoked keys' labels by creator.
func revokedKeyLabels(keys []state.OrgConvertedKey) map[string][]string {
	out := map[string][]string{}
	for _, k := range keys {
		label := k.Label
		if label == "" {
			label = "(unnamed key)"
		}
		out[k.AccountID] = append(out[k.AccountID], label)
	}
	return out
}

func orNone(items []string) string {
	if len(items) == 0 {
		return "nothing"
	}
	return strings.Join(items, ", ")
}

// convertNotifier records each move of a conversion in the activity feeds
// but sends no per-move mail: the conversion sends one summary.
type convertNotifier struct{ orgMoveNotifier }

func (convertNotifier) MailMove(context.Context, string, string, []string) {}
