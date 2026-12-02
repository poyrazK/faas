package apidserver

import (
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/orgowners"
	"github.com/onebox-faas/faas/pkg/authz"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// multipleOwnersOn reports whether org_multiple_owners is on for the
// organization (ADR-20261201201442).
func (s *server) multipleOwnersOn(acctID string, org state.Org) bool {
	return s.platformFlagFor(platformflags.OrgMultipleOwners,
		platformflags.Subject{AccountID: acctID, OrgID: org.ID, Plan: string(org.Plan)})
}

// orgOwnersAvailable answers 404 while adding owners is off, before step-up
// asks the caller to sign in again for a route that is not there.
func (s *server) orgOwnersAvailable(next accountHandler) accountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		org, err := s.store.OrgBySlug(r.Context(), r.PathValue("slug"))
		_, ok := s.store.(state.OrgOwnerAddStore)
		if err != nil || !ok || !s.multipleOwnersOn(acct.ID, org) {
			api.WriteProblem(w, orgowners.NotAvailable())
			return
		}
		next(w, r, acct)
	}
}

// addOrgOwner is POST /v1/orgs/{slug}/owners: an owner makes an active
// member one more owner (ADR-20261201201442). Like a transfer it needs a
// signed-in browser, step-up and, without two-factor, a recent sign-in.
func (s *server) addOrgOwner(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !s.requireOrgAction(w, r, authz.OrgActionTransferOwnership) ||
		!requireBrowserSession(w, r, "Adding an organization owner") ||
		!s.sessionPresenceForIrreversible(w, r, acct, "org_owner_added") {
		return
	}
	mem, ok := s.requireMembership(w, r)
	if !ok {
		return
	}
	var req api.AddOrgOwnerRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", err.Error()))
		return
	}
	targetID := strings.TrimSpace(req.AccountID)
	if _, err := uuid.Parse(targetID); err != nil {
		api.WriteProblem(w, orgowners.InvalidAccountID())
		return
	}
	activity := newOrgAccessActivity(r, acct, mem.OrgID, "org.owner.added", "member", nil)
	added, outboxID, err := s.store.(state.OrgOwnerAddStore).AddOrgOwnerWithActivity(r.Context(), mem.OrgID, targetID, activity)
	if err != nil {
		api.WriteProblem(w, orgowners.Problem(err))
		return
	}
	if outboxID > 0 {
		s.deliverOrgActivityOutbox(r.Context(), outboxID)
	}
	s.audit.Emit(r.Context(), "org.owner.added", &acct.ID, map[string]any{"org_id": mem.OrgID, "target_account": targetID})
	s.mailOrgSecurityEvent(r.Context(), "org_owner_added", mem.OrgID,
		s.orgMemberLabel(r.Context(), acct.ID)+" made "+s.orgMemberLabel(r.Context(), targetID)+" an owner", targetID)
	writeJSON(w, http.StatusOK, api.OrgMemberResponseFromRow(s.memberRowWithName(r.Context(), added)))
}

// ownerTargetChecks gives demoting or removing an owner the checks adding
// one has (ADR-20261201201442 rule 3): a leaked owner key must not strip the
// other owners and keep the organization. Changes to other members pass
// straight through.
func (s *server) ownerTargetChecks(next accountHandler) accountHandler {
	stepped := s.requireStepUp(5 * time.Minute)(func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		if s.sessionPresenceForIrreversible(w, r, acct, "org_owner_changed") {
			next(w, r, acct)
		}
	})
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		mem, ok := authz.MembershipFrom(r)
		if !ok || mem == nil {
			next(w, r, acct)
			return
		}
		target, err := s.store.OrgMemberByAccount(r.Context(), mem.OrgID, r.PathValue("user_id"))
		if err != nil || target.Role != state.OrgRoleOwner || target.RemovedAt != nil {
			next(w, r, acct)
			return
		}
		if !requireBrowserSession(w, r, "Changing or removing an organization owner") {
			return
		}
		stepped(w, r, acct)
	}
}

// dashboardOrgOwnerAdd and dashboardOrgOwnerRemove render the confirm page
// `gregale org owner grant|revoke` hands to (ADR-20261201201442).
//
// Mounted at GET /dashboard/orgs/{slug}/owners/add?member=ACCOUNT_ID and
// GET /dashboard/orgs/{slug}/owners/remove?member=ACCOUNT_ID.
func (s *server) dashboardOrgOwnerAdd(w http.ResponseWriter, r *http.Request) {
	s.dashboardOrgOwnerChange(w, r, "add_owner", "Add an organization owner")
}

func (s *server) dashboardOrgOwnerRemove(w http.ResponseWriter, r *http.Request) {
	s.dashboardOrgOwnerChange(w, r, "remove_owner", "Remove an organization owner")
}

func (s *server) dashboardOrgOwnerChange(w http.ResponseWriter, r *http.Request, action, title string) {
	member := r.URL.Query().Get("member")
	if _, err := uuid.Parse(member); err != nil {
		writeDashboardBadRequest(w, r, "member must be the member's account ID; list them with gregale org members list --org "+r.PathValue("slug"))
		return
	}
	s.renderOrgOwnerAction(w, r, title, orgOwnerActionData{Action: action, To: member})
}
