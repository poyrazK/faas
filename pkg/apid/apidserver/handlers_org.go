// Organization CRUD handlers (issue #190 / IAM-6 / ADR-061, PR 5).
//
// Mounted at:
//   - GET    /v1/orgs                    listOrgsForCaller
//   - POST   /v1/orgs                    createSharedOrg
//   - GET    /v1/orgs/{slug}             getOrg
//   - PATCH  /v1/orgs/{slug}             patchOrg
//   - DELETE /v1/orgs/{slug}             softDeleteOrg
//
// Routes compose s.authLimited + s.requireMFA + s.requireScope(+s.loadOrg)
// in the same shape as the rest of the /v1/* surface (cmd/apid/server.go).
// GET /v1/orgs and POST /v1/orgs skip s.loadOrg because they are
// account-scoped (no active-org yet).
//
// Authz vocabulary (PR 4): every org-scoped handler composes
// authz.AuthorizeOrgAction(ctx, OrgAction*, s.audit) — the role
// matrix lives in pkg/authz/authorize.go and is the single source of
// truth for "may the active-org principal perform X?". Handlers in
// this file MUST NOT branch on mem.Role directly.

package apidserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/postgresaccess"
	"github.com/onebox-faas/faas/pkg/authz"
	"github.com/onebox-faas/faas/pkg/state"
)

// listOrgsForCaller returns every org the caller has an active
// membership in (personal + shared). Account-scoped; no s.loadOrg.
// Sorted server-side by slug (matches ListOrgsForAccount's ORDER BY).
//
// Mounted at GET /v1/orgs.
func (s *server) listOrgsForCaller(w http.ResponseWriter, r *http.Request, acct state.Account) {
	orgs, err := s.store.ListOrgsForAccount(r.Context(), acct.ID)
	if err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusInternalServerError,
			api.CodeCapacity,
			"ListOrgsForAccount failed",
			"try again; if the problem persists, contact support"))
		return
	}
	out := api.ListOrgsResponse{
		Orgs: make([]api.OrgResponse, 0, len(orgs)),
	}
	// A deleted organization stayed in every member's list until its slug
	// was purged, and after (prod hunt r73). ?include_deleted=true keeps it.
	includeDeleted := r.URL.Query().Get("include_deleted") == "true"
	for _, o := range orgs {
		if o.DeletedPending && !includeDeleted {
			continue
		}
		out.Orgs = append(out.Orgs, api.OrgResponseFromRow(orgToRow(o)))
	}
	writeJSON(w, http.StatusOK, out)
}

// createSharedOrg inserts a new shared (non-personal) org with the
// caller as the first owner. Slug validation runs at the handler so
// the wire shape stays consistent (the schema's 23514 tripwire
// would otherwise produce a raw 500).
//
// Mounted at POST /v1/orgs.
func (s *server) createSharedOrg(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var req api.CreateOrgRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", err.Error()))
		return
	}
	slug := strings.TrimSpace(req.Slug)
	name := strings.TrimSpace(req.Name)
	if reason := api.ValidateOrgSlug(slug); reason != "" {
		api.WriteProblem(w, api.ErrOrgSlugInvalid(reason))
		return
	}
	if name == "" {
		api.WriteProblem(w, api.NewProblem(http.StatusUnprocessableEntity,
			api.CodeValidation, "Name required", "name must be a non-empty string"))
		return
	}
	creation, ok := s.store.(state.SharedOrgCreationStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("organization creation unavailable"))
		return
	}
	newOrg, err := creation.CreateSharedOrg(r.Context(), acct.ID, slug, name)
	if err != nil {
		var limit *state.OrgFreeLimitError
		switch {
		case errors.As(err, &limit):
			api.WriteProblem(w, api.ErrOrgFreeLimitExceeded(api.FreeOrganizationsOwnedMax, limit.Owned))
		case errors.Is(err, state.ErrConflict):
			api.WriteProblem(w, api.ErrOrgSlugTaken(slug))
		default:
			api.WriteProblem(w, api.ErrCapacity("could not create organization"))
		}
		return
	}
	s.audit.Emit(r.Context(), "org.created", &acct.ID, map[string]any{
		"org_id": newOrg.ID, "slug": newOrg.Slug, "name": newOrg.Name,
	})
	writeJSON(w, http.StatusCreated, api.OrgResponseFromRow(orgToRow(newOrg)))
}

// getOrg returns the active org by slug. Authorise org.view first
// so a non-member sees a 403 (not a 200 with someone else's data)
// — LoadOrg has already mapped the IDOR-safe shape (404 unknown
// slug, 403 known-but-non-member), and AuthorizeOrgAction is the
// closed-vocabulary deny gate.
//
// Mounted at GET /v1/orgs/{slug}.
func (s *server) getOrg(w http.ResponseWriter, r *http.Request, _ state.Account) {
	if !s.requireOrgAction(w, r, authz.OrgActionView) {
		return
	}
	mem, ok := s.requireMembership(w, r)
	if !ok {
		return
	}
	org, err := s.store.OrgByID(r.Context(), mem.OrgID)
	if err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusInternalServerError,
			api.CodeCapacity,
			"OrgByID failed",
			"try again; if the problem persists, contact support"))
		return
	}
	writeJSON(w, http.StatusOK, api.OrgResponseFromRow(orgToRow(org)))
}

// patchOrg updates Name. Plan is retained in the request DTO for wire
// compatibility but cannot be written locally: only a provider-confirmed
// billing flow may change an organisation's paid entitlement.
// Authz routing:
//   - name → OrgActionManageBilling (owner + billing)
//   - plan → OrgActionChangePlan (owner only)
//
// Mounted at PATCH /v1/orgs/{slug}.
func (s *server) patchOrg(w http.ResponseWriter, r *http.Request, _ state.Account) {
	var req api.PatchOrgRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", err.Error()))
		return
	}
	if req.Name == nil && req.Plan == nil {
		api.WriteProblem(w, api.NewProblem(http.StatusUnprocessableEntity,
			api.CodeValidation, "No fields to update",
			"either name or plan must be supplied"))
		return
	}
	mem, ok := s.requireMembership(w, r)
	if !ok {
		return
	}
	if !s.authorizeOrgPatchFields(w, r, req) {
		return
	}
	if req.Plan != nil {
		plan := api.Plan(strings.TrimSpace(*req.Plan))
		if !plan.Valid() {
			api.WriteProblem(w, api.NewProblem(http.StatusUnprocessableEntity,
				api.CodeOrgSlugInvalid, "Invalid org plan",
				"plan must be one of free, hobby, pro, scale"))
			return
		}
		api.WriteProblem(w, api.NewProblem(http.StatusPaymentRequired,
			api.CodePayment, "Billing confirmation required",
			"organization plans cannot be changed directly; use a provider-backed billing flow"))
		return
	}
	newName := strings.TrimSpace(*req.Name)
	if newName == "" {
		api.WriteProblem(w, api.NewProblem(http.StatusUnprocessableEntity,
			api.CodeValidation, "Name required",
			"name must be a non-empty string when supplied"))
		return
	}
	org, ok := s.loadMutableOrgByMembership(r.Context(), w, mem)
	if !ok {
		return
	}
	if err := s.store.UpdateOrgName(r.Context(), org.ID, newName); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusInternalServerError,
			api.CodeCapacity, "UpdateOrgName failed",
			"try again; if the problem persists, contact support"))
		return
	}
	s.audit.Emit(r.Context(), "org.updated", nil, map[string]any{
		"org_id": org.ID, "name": true, "plan": false,
	})
	updated, ok := s.rehydrateOrg(r.Context(), w, mem)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, api.OrgResponseFromRow(orgToRow(updated)))
}

// authorizeOrgPatchFields authorises the operation(s) that match
// which fields the caller is touching. Plan changes short-circuit
// on ChangePlan (owner-only); name changes fall through to
// ManageBilling (owner + billing). Both checks fire when both
// fields are present in the request body.
func (s *server) authorizeOrgPatchFields(w http.ResponseWriter, r *http.Request, req api.PatchOrgRequest) bool {
	if req.Plan != nil {
		if p := authz.AuthorizeOrgAction(r.Context(), authz.OrgActionChangePlan, s.audit); p != nil {
			api.WriteProblem(w, p)
			return false
		}
	}
	if req.Name != nil {
		if p := authz.AuthorizeOrgAction(r.Context(), authz.OrgActionManageBilling, s.audit); p != nil {
			api.WriteProblem(w, p)
			return false
		}
	}
	return true
}

// softDeleteOrg sets the deleted_pending flag. Hard delete lands
// in PR 8 (GDPR); PR 5 stamps the flag and emits the audit row.
//
// Mounted at DELETE /v1/orgs/{slug}.
func (s *server) softDeleteOrg(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !s.requireOrgAction(w, r, authz.OrgActionDelete) {
		return
	}
	if !requireBrowserSession(w, r, "Deleting an organization") ||
		!s.sessionPresenceForIrreversible(w, r, acct, "org_delete") {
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
	if problem := s.deleteEmptyOrg(r.Context(), org); problem != nil {
		api.WriteProblem(w, problem)
		return
	}

	s.audit.Emit(r.Context(), "org.deleted", &acct.ID, map[string]any{
		"org_id": org.ID,
		"slug":   org.Slug,
		"soft":   true,
	})
	s.mailOrgSecurityEvent(r.Context(), "org_deleted", org.ID,
		s.orgMemberLabel(r.Context(), acct.ID)+" deleted the organization and ended its subscription", s.orgAdminIDs(r.Context(), org.ID)...)
	w.WriteHeader(http.StatusNoContent)
}

// deleteEmptyOrg deletes an organization that holds no apps and ends its
// subscription at the end of the period. Deleting and converting to a
// personal account (ADR-20261204061753) both end here.
func (s *server) deleteEmptyOrg(ctx context.Context, org state.Org) *api.Problem {
	// Organizations are never purged, so deleting one with apps left them,
	// their deployments, secrets and artifacts, in place forever, and blocked
	// their creators' own account erasure (bug hunt 2026-10-28 B20).
	if lister, ok := s.store.(state.OrgAppLister); ok {
		apps, err := lister.ListAppsByOrg(ctx, org.ID)
		if err != nil {
			return api.ErrCapacity("could not check the organization's apps; try again")
		}
		if len(apps) > 0 {
			return api.NewProblem(http.StatusConflict, api.CodeConflict, "Organization has apps",
				fmt.Sprintf("delete the organization's %d apps before deleting the organization", len(apps)))
		}
	}
	// A deleted organization must not keep paying (Hunt 17 H17-2), and
	// organizations are never hard-deleted, so this is the only chance.
	endBilling := func(ctx context.Context) *api.Problem {
		subject, err := state.BillingResourceAccount(ctx, s.store, org.ID)
		if errors.Is(err, state.ErrNotFound) {
			return nil
		}
		if err == nil {
			err = s.endSubscriptionForDeletion(ctx, subject)
		}
		if err != nil {
			s.log.Error("org deletion: end billing subscription", "org", org.ID, "err", err)
			return api.ErrCapacity("could not cancel the organization's billing subscription; try again")
		}
		return nil
	}
	return postgresaccess.DeleteOrganization(ctx, s.store, s.managedPostgres, org, endBilling)
}

// getOrgSeatUsage returns {used, limit, plan} for the active org.
// Used comes from Store.CountActiveOrgMembers (the same row the
// cap-in-tx inside ConsumeOrgInvitation reads). Limit comes from
// org.Plan.OrgMembersMax() — Free + unknown plans return 0 to match
// the fail-closed accessor. Visibility-only (no billing / meterd
// change); PR-9 ships the pricing cut-over per ADR-061 §"Out of
// scope".
//
// Mounted at GET /v1/orgs/{slug}/seat_usage. Gated by
// authz.OrgActionView (every role). The dashboard consumes the
// response directly; no further round-trip to GET /v1/orgs/{slug}
// is needed.
func (s *server) getOrgSeatUsage(w http.ResponseWriter, r *http.Request, _ state.Account) {
	if !s.requireOrgAction(w, r, authz.OrgActionView) {
		return
	}
	mem, ok := s.requireMembership(w, r)
	if !ok {
		return
	}
	org, err := s.store.OrgByID(r.Context(), mem.OrgID)
	if err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusInternalServerError,
			api.CodeCapacity,
			"OrgByID failed",
			"try again; if the problem persists, contact support"))
		return
	}
	used, err := s.store.CountActiveOrgMembers(r.Context(), org.ID)
	if err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusInternalServerError,
			api.CodeCapacity, "CountActiveOrgMembers failed",
			"try again; if the problem persists, contact support"))
		return
	}
	writeJSON(w, http.StatusOK, api.SeatUsageResponse{
		Used:  used,
		Limit: org.Plan.OrgMembersMax(),
		Plan:  string(org.Plan),
	})
}
