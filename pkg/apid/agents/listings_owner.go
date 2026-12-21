package agents

// ADR-20261218143724 slice 3a: the people's side of handoffs to other
// accounts. The receiving account lists an agent and accepts held offers;
// an owner or admin of the calling organization allows a listed agent and
// approves held offers. The server checks the agent_cross_account flag,
// MFA and the organization role before calling these.
import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type listingStore interface {
	CreateListing(context.Context, agentstore.ListingIn) (agentstore.Listing, error)
	Listings(context.Context, string) ([]agentstore.Listing, error)
	RevokeListing(context.Context, string, string, time.Time) (agentstore.Listing, error)
	CreateAllowance(ctx context.Context, accountID, orgID, agent, approval, createdBy string, monthlyLimitCents int64) (agentstore.Allowance, error)
	Allowances(context.Context, string, time.Time) ([]agentstore.Allowance, error)
	UpdateAllowance(context.Context, string, string, agentstore.AllowanceUpdate, time.Time) (agentstore.Allowance, error)
	RevokeAllowance(context.Context, string, string, time.Time) (agentstore.Allowance, error)
	HeldHandoffs(context.Context, agentstore.HoldScope, time.Time) ([]agentstore.Handoff, error)
	ReleaseHold(context.Context, agentstore.HoldScope, string, time.Time) (agentstore.Handoff, error)
	RefuseHold(context.Context, agentstore.HoldScope, string, time.Time) (agentstore.Handoff, error)
}

var _ listingStore = (*agentstore.Store)(nil)

var listingSkillID = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

func (h *Handler) listings(w http.ResponseWriter) (listingStore, bool) {
	s, ok := h.Store.(listingStore)
	if !ok || h.CrossAccountReleased == nil {
		api.WriteProblem(w, api.ErrCapacity("agent listings are unavailable on this control-plane host"))
		return nil, false
	}
	return s, true
}

func (h *Handler) audit(r *http.Request, action, accountID string, fields map[string]any) {
	if h.Audit != nil {
		h.Audit(r.Context(), action, accountID, fields)
	}
}

func listingAPI(l agentstore.Listing) api.AgentListing { return api.AgentListing(l) }

func checkListing(req *api.CreateAgentListingRequest) string {
	if !api.ValidAppSlug(req.App) {
		return "app must be one of your app slugs"
	}
	if req.Public && len(req.Accounts) > 0 {
		return "set either public or accounts, not both"
	}
	if !req.Public && len(req.Accounts) == 0 && req.OAuthIssuer == "" {
		return "set public, accounts or oauth_issuer"
	}
	req.OAuthIssuer = strings.TrimSuffix(req.OAuthIssuer, "/")
	if req.OAuthIssuer != "" && !a2aIssuerURL(req.OAuthIssuer, 512) {
		return "oauth_issuer must be an https URL of at most 512 bytes, without credentials, query or fragment"
	}
	if req.OAuthAudience != "" && (req.OAuthIssuer == "" || len(req.OAuthAudience) > 256) {
		return "oauth_audience needs oauth_issuer and is at most 256 bytes"
	}
	if len(req.Accounts) > api.AgentListingMaxAccounts {
		return "accounts names at most 100 account IDs"
	}
	for _, a := range req.Accounts {
		if !eventUUID(a) {
			return "accounts must be account IDs"
		}
	}
	if len(req.Skills) > api.AgentCardMaxSkills {
		return "skills names at most 32 skill IDs"
	}
	for i, s := range req.Skills {
		if len(s) > api.AgentSkillIDMaxBytes || !listingSkillID.MatchString(s) || slices.Contains(req.Skills[:i], s) {
			return "skills must be unique skill IDs from the agent's card"
		}
	}
	if req.MaxConcurrent == 0 {
		req.MaxConcurrent = api.AgentListingDefaultConcurrent
	}
	if req.MaxConcurrent < 1 || req.MaxConcurrent > api.AgentListingMaxConcurrent {
		return "max_concurrent must be 1-64"
	}
	if req.MissionBudgetCents == 0 {
		req.MissionBudgetCents = api.AgentA2AMissionDefaultBudgetCents
	}
	if req.MissionBudgetCents < 1 || req.MissionBudgetCents > api.AgentMissionMaxBudgetCents {
		return fmt.Sprintf("mission_budget_cents must be 1-%d", api.AgentMissionMaxBudgetCents)
	}
	return ""
}

// CreateListing handles POST /v1/agent-listings.
func (h *Handler) CreateListing(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.listings(w)
	if !ok {
		return
	}
	var req api.CreateAgentListingRequest
	if err := httpkit.DecodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.ErrValidation("expected a listing: app, public or accounts, optional skills, max_concurrent, manual_accept and mission_budget_cents"))
		return
	}
	if why := checkListing(&req); why != "" {
		api.WriteProblem(w, api.ErrValidation(why))
		return
	}
	var jwks string
	if req.OAuthIssuer != "" {
		var err error
		if jwks, err = h.a2aOAuth().Discover(r.Context(), req.OAuthIssuer); err != nil {
			h.warn("a2a issuer discovery", "err", err)
			api.WriteProblem(w, api.ErrValidation("could not read the issuer's metadata: it must serve /.well-known/openid-configuration or /.well-known/oauth-authorization-server over https with a matching issuer and an https jwks_uri"))
			return
		}
	}
	l, err := store.CreateListing(r.Context(), agentstore.ListingIn{AccountID: acct.ID, App: req.App, CreatedBy: acct.ID, Skills: req.Skills,
		Public: req.Public, Accounts: req.Accounts, MaxConcurrent: req.MaxConcurrent, ManualAccept: req.ManualAccept,
		OAuthIssuer: req.OAuthIssuer, OAuthAudience: req.OAuthAudience, OAuthJWKSURL: jwks, MissionBudgetCents: req.MissionBudgetCents})
	switch {
	case errors.Is(err, agentstore.ErrNotFound):
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "App not found", "list one of this account's apps"))
		return
	case errors.Is(err, agentstore.ErrListingExists):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Already listed", err.Error()))
		return
	case err != nil:
		api.WriteProblem(w, h.problem(acct, "agent_listing.create", err))
		return
	}
	h.audit(r, "agent_listing.created", acct.ID, map[string]any{"listing_id": l.ID, "app": l.App, "public": l.Public,
		"accounts": len(l.Accounts), "skills": l.Skills, "max_concurrent": l.MaxConcurrent, "manual_accept": l.ManualAccept, "oauth_issuer": l.OAuthIssuer})
	httpkit.WriteJSON(w, http.StatusCreated, listingAPI(l))
}

// ListListings handles GET /v1/agent-listings.
func (h *Handler) ListListings(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.listings(w)
	if !ok {
		return
	}
	rows, err := store.Listings(r.Context(), acct.ID)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_listing.list", err))
		return
	}
	out := api.AgentListingList{Items: make([]api.AgentListing, 0, len(rows))}
	for _, l := range rows {
		out.Items = append(out.Items, listingAPI(l))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// RevokeListing handles POST /v1/agent-listings/{id}/revoke.
func (h *Handler) RevokeListing(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.listings(w)
	if !ok {
		return
	}
	l, err := store.RevokeListing(r.Context(), acct.ID, r.PathValue("id"), h.now())
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_listing.revoke", err))
		return
	}
	h.audit(r, "agent_listing.revoked", acct.ID, map[string]any{"listing_id": l.ID})
	httpkit.WriteJSON(w, http.StatusOK, listingAPI(l))
}

// CreateAllowance handles POST /v1/orgs/{slug}/agent-allowances.
func (h *Handler) CreateAllowance(w http.ResponseWriter, r *http.Request, acct state.Account, orgID string) {
	store, ok := h.listings(w)
	if !ok {
		return
	}
	var req api.CreateAgentAllowanceRequest
	if err := httpkit.DecodeJSON(r, &req); err != nil || !api.ValidAppSlug(req.Agent) {
		api.WriteProblem(w, api.ErrValidation("expected {\"agent\": <listed app slug>, \"approval\": \"first\"|\"always\"|\"never\"}"))
		return
	}
	if req.Approval == "" {
		req.Approval = agentstore.ApprovalFirst
	}
	if !slices.Contains(api.AgentListingApprovals, req.Approval) {
		api.WriteProblem(w, api.ErrValidation("approval must be first, always or never"))
		return
	}
	if !validMonthlyLimit(w, req.MonthlyLimitCents) {
		return
	}
	a, err := store.CreateAllowance(r.Context(), acct.ID, orgID, req.Agent, req.Approval, acct.ID, req.MonthlyLimitCents)
	switch {
	case errors.Is(err, agentstore.ErrNotFound):
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "No listed agent", "no live listing of that agent is visible to this account"))
		return
	case errors.Is(err, agentstore.ErrAllowanceExists):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Already allowed", err.Error()))
		return
	case err != nil:
		api.WriteProblem(w, h.problem(acct, "agent_allowance.create", err))
		return
	}
	h.audit(r, "agent_allowance.created", acct.ID, map[string]any{"allowance_id": a.ID, "org_id": orgID, "agent": a.App, "approval": a.Approval,
		"monthly_limit_cents": a.MonthlyLimitCents})
	httpkit.WriteJSON(w, http.StatusCreated, api.AgentAllowance(a))
}

// ListAllowances handles GET /v1/orgs/{slug}/agent-allowances.
func (h *Handler) ListAllowances(w http.ResponseWriter, r *http.Request, acct state.Account, orgID string) {
	store, ok := h.listings(w)
	if !ok {
		return
	}
	rows, err := store.Allowances(r.Context(), orgID, h.now())
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_allowance.list", err))
		return
	}
	out := api.AgentAllowanceList{Items: make([]api.AgentAllowance, 0, len(rows))}
	for _, a := range rows {
		out.Items = append(out.Items, api.AgentAllowance(a))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// RevokeAllowance handles POST /v1/orgs/{slug}/agent-allowances/{id}/revoke.
func (h *Handler) RevokeAllowance(w http.ResponseWriter, r *http.Request, acct state.Account, orgID string) {
	store, ok := h.listings(w)
	if !ok {
		return
	}
	a, err := store.RevokeAllowance(r.Context(), orgID, r.PathValue("id"), h.now())
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_allowance.revoke", err))
		return
	}
	h.audit(r, "agent_allowance.revoked", acct.ID, map[string]any{"allowance_id": a.ID, "org_id": orgID})
	httpkit.WriteJSON(w, http.StatusOK, api.AgentAllowance(a))
}

func validMonthlyLimit(w http.ResponseWriter, cents int64) bool {
	if cents < 0 || cents > api.AgentAllowanceMaxMonthlyCents {
		api.WriteProblem(w, api.ErrValidation(fmt.Sprintf("monthly_limit_cents must be 0 to %d (got %d)", api.AgentAllowanceMaxMonthlyCents, cents)))
		return false
	}
	return true
}

// UpdateAllowance handles POST /v1/orgs/{slug}/agent-allowances/{id}/update.
func (h *Handler) UpdateAllowance(w http.ResponseWriter, r *http.Request, acct state.Account, orgID string) {
	store, ok := h.listings(w)
	if !ok {
		return
	}
	var req api.UpdateAgentAllowanceRequest
	if err := httpkit.DecodeJSON(r, &req); err != nil || req.MonthlyLimitCents == nil && req.Approval == nil {
		api.WriteProblem(w, api.ErrValidation("expected {\"monthly_limit_cents\": <cents>} and/or {\"approval\": \"first\"|\"always\"|\"never\"}"))
		return
	}
	if req.Approval != nil && !slices.Contains(api.AgentListingApprovals, *req.Approval) {
		api.WriteProblem(w, api.ErrValidation("approval must be first, always or never"))
		return
	}
	if req.MonthlyLimitCents != nil && !validMonthlyLimit(w, *req.MonthlyLimitCents) {
		return
	}
	a, err := store.UpdateAllowance(r.Context(), orgID, r.PathValue("id"),
		agentstore.AllowanceUpdate{MonthlyLimitCents: req.MonthlyLimitCents, Approval: req.Approval}, h.now())
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_allowance.update", err))
		return
	}
	h.audit(r, "agent_allowance.updated", acct.ID, map[string]any{"allowance_id": a.ID, "org_id": orgID, "approval": a.Approval,
		"monthly_limit_cents": a.MonthlyLimitCents})
	httpkit.WriteJSON(w, http.StatusOK, api.AgentAllowance(a))
}

func heldAPI(h agentstore.Handoff) api.AgentHeldHandoff {
	out := api.AgentHeldHandoff{ID: h.ID, From: h.Sender.App, Agent: h.Recipient.App, Holds: h.Holds, CreatedAt: h.CreatedAt, ExpiresAt: h.ExpiresAt,
		PriceCents: h.PriceCents}
	var task handoffTask
	if json.Unmarshal(h.Request, &task) == nil {
		out.Skill, out.Task = task.Skill, task.Task
	}
	return out
}

func (h *Handler) listHeld(w http.ResponseWriter, r *http.Request, acct state.Account, sc agentstore.HoldScope) {
	store, ok := h.listings(w)
	if !ok {
		return
	}
	rows, err := store.HeldHandoffs(r.Context(), sc, h.now())
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_handoff.held", err))
		return
	}
	out := api.AgentHeldHandoffList{Items: make([]api.AgentHeldHandoff, 0, len(rows))}
	for _, x := range rows {
		out.Items = append(out.Items, heldAPI(x))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

func (h *Handler) decideHeld(w http.ResponseWriter, r *http.Request, acct state.Account, sc agentstore.HoldScope, release bool) {
	store, ok := h.listings(w)
	if !ok {
		return
	}
	decide, verb := store.RefuseHold, "refused"
	if release {
		decide, verb = store.ReleaseHold, "approved"
	}
	x, err := decide(r.Context(), sc, r.PathValue("id"), h.now())
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_handoff.decide", err))
		return
	}
	h.audit(r, "agent_handoff."+sc.Hold+"_"+verb, acct.ID, map[string]any{"handoff_id": x.ID, "from": x.Sender.App, "agent": x.Recipient.App,
		"org_id": sc.OrgID})
	httpkit.WriteJSON(w, http.StatusOK, heldAPI(x))
}

func receiverScope(acct state.Account) agentstore.HoldScope {
	return agentstore.HoldScope{Hold: agentstore.HoldReceiver, RecipientAccount: acct.ID}
}

func callerScope(orgID string) agentstore.HoldScope {
	return agentstore.HoldScope{Hold: agentstore.HoldCaller, OrgID: orgID}
}

// ListListingOffers handles GET /v1/agent-listing-offers: offers to the
// account's listed agents waiting for manual accept.
func (h *Handler) ListListingOffers(w http.ResponseWriter, r *http.Request, acct state.Account) {
	h.listHeld(w, r, acct, receiverScope(acct))
}

// AcceptListingOffer handles POST /v1/agent-listing-offers/{id}/accept.
func (h *Handler) AcceptListingOffer(w http.ResponseWriter, r *http.Request, acct state.Account) {
	h.decideHeld(w, r, acct, receiverScope(acct), true)
}

// DeclineListingOffer handles POST /v1/agent-listing-offers/{id}/decline.
func (h *Handler) DeclineListingOffer(w http.ResponseWriter, r *http.Request, acct state.Account) {
	h.decideHeld(w, r, acct, receiverScope(acct), false)
}

// ListHandoffApprovals handles GET /v1/orgs/{slug}/agent-approvals.
func (h *Handler) ListHandoffApprovals(w http.ResponseWriter, r *http.Request, acct state.Account, orgID string) {
	h.listHeld(w, r, acct, callerScope(orgID))
}

// ApproveHandoff handles POST /v1/orgs/{slug}/agent-approvals/{id}/approve.
func (h *Handler) ApproveHandoff(w http.ResponseWriter, r *http.Request, acct state.Account, orgID string) {
	h.decideHeld(w, r, acct, callerScope(orgID), true)
}

// DenyHandoff handles POST /v1/orgs/{slug}/agent-approvals/{id}/deny.
func (h *Handler) DenyHandoff(w http.ResponseWriter, r *http.Request, acct state.Account, orgID string) {
	h.decideHeld(w, r, acct, callerScope(orgID), false)
}
