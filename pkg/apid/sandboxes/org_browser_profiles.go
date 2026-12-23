package sandboxes

// Organization browser profiles (ADR-20261203195815 §1–3): a profile owned
// by an organization's resource namespace, created and deleted by owners
// and admins at /v1/orgs/{organization}/browser-profiles and used by
// members from their own sessions with browser_profile.org.

import (
	"context"
	"errors"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/authz"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// OrgProfileOrgs resolves an organization and the caller's place in it;
// state.Store implements it.
type OrgProfileOrgs interface {
	OrgBySlug(ctx context.Context, slug string) (state.Org, error)
	OrgMemberByAccount(ctx context.Context, orgID, accountID string) (state.OrgMembership, error)
	OrgAccessSnapshot(ctx context.Context, orgID, accountID string) (state.OrgAccessSnapshot, error)
}

// OrgProfileStore creates an organization's profiles; *agentstore.Store
// implements it.
type OrgProfileStore interface {
	ProfileStore
	CreateBrowserProfile(ctx context.Context, ownerID, name string, max int) (agentstore.BrowserProfile, error)
}

// orgProfileOwner resolves the organization slug names for actor, who must
// be a current member allowed action, calling with a credential that may
// address it. The organization must own its resources, and only reads
// work in a suspended one.
func (h *Handler) orgProfileOwner(ctx context.Context, actor state.Account, slug string, action authz.OrgAction) (state.Org, *api.Problem) {
	if h.Orgs == nil {
		return state.Org{}, api.ErrSandboxUnsupported("browser_profile.org", "organization browser profiles are not available on this platform yet")
	}
	org, err := h.Orgs.OrgBySlug(ctx, slug)
	if err != nil {
		return org, orgLookupProblem(err)
	}
	_, key, _ := authmw.AccountFromCtx(ctx)
	if org.Personal || org.DeletedPending || org.Status == state.OrgStatusDeletedPending ||
		key != nil && (key.AppID != "" || key.OrgID != "" && key.OrgID != org.ID && !loginKeyActsAsPerson(ctx, h.Orgs, key, actor.ID)) {
		return org, orgNotFound()
	}
	member, err := h.Orgs.OrgMemberByAccount(ctx, org.ID, actor.ID)
	if err != nil {
		return org, orgLookupProblem(err)
	}
	if member.RemovedAt != nil {
		return org, orgNotFound()
	}
	snapshot, err := h.Orgs.OrgAccessSnapshot(ctx, org.ID, actor.ID)
	if err != nil {
		return org, orgLookupProblem(err)
	}
	member.Role = snapshot.Role
	// AuthorizeOrgAction reads the principal off the request stamped on
	// its context, as secret groups stamp it.
	pctx := authmw.WithPrincipal(ctx, actor, key, &member)
	pctx = authz.WithRequestOnContext(pctx, (&http.Request{Header: http.Header{}}).WithContext(pctx))
	if prob := authz.AuthorizeOrgAction(pctx, action, h.OrgAudit); prob != nil {
		return org, prob
	}
	switch {
	case !org.ResourceOwnershipEnabled:
		return org, api.NewProblem(http.StatusConflict, api.CodeBrowserProfileOwnershipRequired, "Organization billing adoption required",
			"complete organization billing adoption before using organization browser profiles")
	case action != authz.OrgActionReadBrowserProfiles && org.Status != state.OrgStatusActive && org.Status != state.OrgStatusPastDue,
		action != authz.OrgActionReadBrowserProfiles && org.AbuseHoldAt != nil:
		return org, api.ErrAccountSuspended()
	}
	return org, nil
}

func orgLookupProblem(err error) *api.Problem {
	if errors.Is(err, state.ErrNotFound) {
		return orgNotFound()
	}
	return api.ErrCapacity("could not resolve the organization")
}

func orgNotFound() *api.Problem {
	return api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "no such organization")
}

// orgBrowserProfileClaim points a session's claim at the organization's
// profile, which a member allowed org.use_browser_profiles uses. Admission
// never creates an org profile, so the claim carries no profile count.
func (h *Handler) orgBrowserProfileClaim(ctx context.Context, acct state.Account, claim *agentstore.BrowserProfileClaim, slug string) *api.Problem {
	org, prob := h.orgProfileOwner(ctx, acct, slug, authz.OrgActionUseBrowserProfiles)
	if prob != nil {
		return prob
	}
	claim.OwnerID = org.ID
	return nil
}

func (h *Handler) orgProfileStore(w http.ResponseWriter) (OrgProfileStore, bool) {
	store, ok := h.profileStore(w)
	if !ok {
		return nil, false
	}
	orgStore, ok := store.(OrgProfileStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("organization browser profiles are unavailable on this control-plane host"))
		return nil, false
	}
	return orgStore, true
}

// ListOrgBrowserProfiles handles GET /v1/orgs/{organization}/browser-profiles.
func (h *Handler) ListOrgBrowserProfiles(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.orgProfileStore(w)
	if !ok {
		return
	}
	org, prob := h.orgProfileOwner(r.Context(), acct, r.PathValue("organization"), authz.OrgActionReadBrowserProfiles)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	rows, err := store.BrowserProfiles(r.Context(), org.ID, browserProfilesListMax)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.org_browser_profile.list", err))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, browserProfileList(rows))
}

// CreateOrgBrowserProfile handles POST
// /v1/orgs/{organization}/browser-profiles: an empty profile, within the
// organization's plan.
func (h *Handler) CreateOrgBrowserProfile(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.orgProfileStore(w)
	if !ok {
		return
	}
	var body api.CreateBrowserProfileRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	if !agentstore.ValidBrowserProfileName(body.Name) {
		api.WriteProblem(w, api.ErrValidation("name must be 1-63 lowercase letters, digits, - or _, starting with a letter or digit"))
		return
	}
	org, prob := h.orgProfileOwner(r.Context(), acct, r.PathValue("organization"), authz.OrgActionManageBrowserProfiles)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	max := api.SandboxBrowserProfilesMax[org.Plan.PlanIndex()]
	p, err := store.CreateBrowserProfile(r.Context(), org.ID, body.Name, max)
	var limit *agentstore.LimitError
	switch {
	case errors.Is(err, agentstore.ErrBrowserProfileExists):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeBrowserProfileExists, "Browser profile exists",
			"the organization has a browser profile of that name, or one being deleted; use another name"))
		return
	case errors.As(err, &limit):
		api.WriteProblem(w, api.ErrAgentLimit(org.Plan, limit.Limit, limit.Max, limit.Observed))
		return
	case err != nil:
		api.WriteProblem(w, h.problem(acct, "sandbox.org_browser_profile.create", err))
		return
	}
	if h.Audit != nil {
		h.Audit(r.Context(), "sandbox.browser_profile.created", acct.ID, map[string]any{"name": body.Name, "org_id": org.ID})
	}
	httpkit.WriteJSON(w, http.StatusCreated, browserProfileView(p))
}

// DeleteOrgBrowserProfile handles DELETE
// /v1/orgs/{organization}/browser-profiles/{name}: one no live session
// holds.
func (h *Handler) DeleteOrgBrowserProfile(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.orgProfileStore(w)
	if !ok {
		return
	}
	org, prob := h.orgProfileOwner(r.Context(), acct, r.PathValue("organization"), authz.OrgActionManageBrowserProfiles)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	name := r.PathValue("name")
	switch err := store.DeleteBrowserProfile(r.Context(), org.ID, name); {
	case errors.Is(err, agentstore.ErrNotFound):
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeBrowserProfileNotFound, "Browser profile not found",
			"the organization has no such browser profile"))
		return
	case err != nil:
		api.WriteProblem(w, h.problem(acct, "sandbox.org_browser_profile.delete", err))
		return
	}
	if h.Audit != nil {
		h.Audit(r.Context(), "sandbox.browser_profile.deleted", acct.ID, map[string]any{"name": name, "org_id": org.ID})
	}
	w.WriteHeader(http.StatusNoContent)
}

// loginKeyActsAsPerson is authmw.LoginKeyActsAsPerson for a profile store
// that can read an organization by id; one that cannot admits no login key.
func loginKeyActsAsPerson(ctx context.Context, orgs OrgProfileOrgs, key *state.APIKey, actorID string) bool {
	resolver, ok := orgs.(authmw.OrgByIDResolver)
	return ok && authmw.LoginKeyActsAsPerson(ctx, resolver, key, actorID)
}
