package apidserver

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agentconnections"
	"github.com/onebox-faas/faas/pkg/dashboard"
	"github.com/onebox-faas/faas/pkg/httpsec"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// The mission budget review page (ADR-20261218143724 slice 1d). When a
// mission reaches its budget, its members' calls wait and the people who
// decide the account's agent approvals get a link here. The page is on the
// session-authenticated /cli-auth surface, like agent approval reviews: no
// agent key reaches it, so an agent cannot raise its own budget.

const agentMissionPurpose = "agent-mission-budget"

// missionReviewStore is what the page needs from the agent store.
type missionReviewStore interface {
	MissionOwner(ctx context.Context, id string) (accountID, orgID string, err error)
	AccountMission(ctx context.Context, accountID, id string, now time.Time) (agentstore.MissionView, error)
	RaiseAccountMissionBudget(ctx context.Context, accountID, id string, cents int64, now time.Time) (agentstore.MissionView, error)
	CancelAccountMission(ctx context.Context, accountID, id string, now time.Time) (agentstore.MissionView, error)
}

// missionReview is a mission the signed-in person may decide.
type missionReview struct {
	store   missionReviewStore
	owner   string
	mission agentstore.MissionView
	acct    state.Account
}

// authorizedMission loads a mission the signed-in person may decide: the
// account that owns it, or an owner or admin of its shared organization,
// as for agent approvals.
func (h *cliAuthHandlers) authorizedMission(r *http.Request, id string) (missionReview, string) {
	acct, ok := AccountFrom(r.Context())
	if !ok || acct.ID == "" {
		return missionReview{}, "Sign in to Gregale to review this mission."
	}
	var store missionReviewStore
	if h.srv.agentAPI != nil {
		store, _ = h.srv.agentAPI.Store.(missionReviewStore)
	}
	unavailable := "This mission is unavailable for the signed-in account."
	if store == nil {
		return missionReview{}, unavailable
	}
	owner, org, err := store.MissionOwner(r.Context(), id)
	if err != nil {
		return missionReview{}, unavailable
	}
	may, err := agentconnections.MayDecide(r.Context(), h.srv.store, state.AgentApproval{AccountID: owner, OrgID: org}, acct.ID)
	if err != nil || !may {
		return missionReview{}, unavailable
	}
	m, err := store.AccountMission(r.Context(), owner, id, time.Now())
	if err != nil {
		return missionReview{}, unavailable
	}
	return missionReview{store: store, owner: owner, mission: m, acct: acct}, ""
}

func (h *cliAuthHandlers) renderAgentMissionPage(w http.ResponseWriter, r *http.Request) {
	h.promotionReviewHeaders(w)
	review, problem := h.authorizedMission(r, r.URL.Query().Get("agent_mission"))
	if problem != "" {
		h.renderAgentMission(w, r, map[string]any{"Error": problem})
		return
	}
	h.renderOpenMission(w, r, review, http.StatusOK, "")
}

func (h *cliAuthHandlers) renderOpenMission(w http.ResponseWriter, r *http.Request, review missionReview, status int, problem string) {
	m := review.mission
	if m.State != agentstore.MissionOpen {
		h.renderAgentMission(w, r, map[string]any{"Error": "This mission has already finished (" + m.State + ")."})
		return
	}
	csrf, err := middleware.IssueForAuthenticated(h.srv.sessions, agentMissionPurpose, review.acct.ID+":"+m.ID)
	if err != nil {
		renderProblem(w, h.log, err)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: middleware.CookieNameAuthenticated, Value: csrf, Path: "/", HttpOnly: true, Secure: h.domain != "", SameSite: http.SameSiteLaxMode, MaxAge: int(api.AgentApprovalTTL.Seconds())})
	w.WriteHeader(status)
	h.renderAgentMission(w, r, map[string]any{
		"ID": m.ID, "CSRFToken": csrf, "Account": review.acct.Email, "Title": m.Title, "StartedBy": cmp.Or(m.StartedBy, m.RootApp),
		"Spent": usdText(api.CentsCeil(m.SpentMillicents)), "Budget": usdText(m.BudgetCents),
		"Suggested": usdInput(m.BudgetCents * 2), "WaitingCalls": m.WaitingCalls,
		"Deadline": m.DeadlineAt.UTC().Format(time.RFC1123), "Problem": problem,
	})
}

func (h *cliAuthHandlers) postAgentMissionPage(w http.ResponseWriter, r *http.Request) {
	h.promotionReviewHeaders(w)
	review, problem := h.authorizedMission(r, r.PostForm.Get("agent_mission"))
	if problem == "" && middleware.VerifyAuthenticated(h.srv.sessions, r, agentMissionPurpose, review.acct.ID+":"+review.mission.ID) != nil {
		problem = "The review form is invalid or expired. Reload the review link."
	}
	if problem != "" {
		w.WriteHeader(http.StatusForbidden)
		h.renderAgentMission(w, r, map[string]any{"Error": problem})
		return
	}
	switch r.PostForm.Get("decision") {
	case "raise":
		h.raiseMissionBudget(w, r, review)
	case "cancel":
		h.cancelMission(w, r, review)
	default:
		h.renderOpenMission(w, r, review, http.StatusBadRequest, "Choose to raise the budget or cancel the mission.")
	}
}

// raiseMissionBudget raises the budget to the amount the person entered.
// Like approving a billing change, it needs a recent sign-in.
func (h *cliAuthHandlers) raiseMissionBudget(w http.ResponseWriter, r *http.Request, review missionReview) {
	m := review.mission
	cents, err := parseBudgetUSD(r.PostForm.Get("budget"))
	if err != nil {
		h.renderOpenMission(w, r, review, http.StatusBadRequest, err.Error())
		return
	}
	if !cliApprovalFresh(r, review.acct) {
		h.srv.audit.Emit(r.Context(), "auth.recent_sign_in_required", &review.acct.ID, map[string]any{
			"action": "agent_mission_budget", "window_sec": int(api.RecentSignInWindow.Seconds()),
		})
		next := cliAuthPath + "?agent_mission=" + url.QueryEscape(m.ID)
		http.Redirect(w, r, cliApprovalFreshnessURL(review.acct, next), http.StatusSeeOther)
		return
	}
	raised, err := review.store.RaiseAccountMissionBudget(r.Context(), review.owner, m.ID, cents, time.Now())
	if err != nil {
		h.missionDecisionFailed(w, r, review, err)
		return
	}
	h.srv.audit.Emit(r.Context(), "agent_mission.budget_raised", &review.acct.ID, map[string]any{
		"mission_id": m.ID, "budget_cents": raised.BudgetCents, "mission_account": review.owner, "via": "review_page",
	})
	h.renderAgentMission(w, r, map[string]any{"Raised": true, "Budget": usdText(raised.BudgetCents), "WaitingCalls": raised.WaitingCalls})
}

// cancelMission cancels the mission; waiting calls answer mission_closed.
func (h *cliAuthHandlers) cancelMission(w http.ResponseWriter, r *http.Request, review missionReview) {
	m := review.mission
	if _, err := review.store.CancelAccountMission(r.Context(), review.owner, m.ID, time.Now()); err != nil {
		h.missionDecisionFailed(w, r, review, err)
		return
	}
	h.srv.audit.Emit(r.Context(), "agent_mission.cancelled", &review.acct.ID, map[string]any{
		"mission_id": m.ID, "mission_account": review.owner, "via": "review_page",
	})
	h.renderAgentMission(w, r, map[string]any{"Cancelled": true})
}

func (h *cliAuthHandlers) missionDecisionFailed(w http.ResponseWriter, r *http.Request, review missionReview, err error) {
	switch {
	case errors.Is(err, agentstore.ErrMissionBudget):
		h.renderOpenMission(w, r, review, http.StatusConflict, strings.TrimPrefix(err.Error(), agentstore.ErrMissionBudget.Error()+": "))
	case errors.Is(err, agentstore.ErrMissionClosed), errors.Is(err, agentstore.ErrNotFound):
		w.WriteHeader(http.StatusConflict)
		h.renderAgentMission(w, r, map[string]any{"Error": "This mission has already finished."})
	default:
		w.WriteHeader(http.StatusInternalServerError)
		h.log.Error("agent mission review", "mission_id", review.mission.ID, "err", err)
		h.renderAgentMission(w, r, map[string]any{"Error": "Gregale could not record the decision. Reload the review link and try again."})
	}
}

func (h *cliAuthHandlers) renderAgentMission(w http.ResponseWriter, r *http.Request, data map[string]any) {
	page := dashboard.Page{Title: "Review an agent mission's budget", Body: "agent_mission_review", Data: data}
	if err := dashboard.Render(w, h.log, httpsec.NonceFromContext(r.Context()), page); err != nil {
		renderProblem(w, h.log, err)
	}
}

func usdText(cents int64) string { return fmt.Sprintf("$%d.%02d", cents/100, cents%100) }

func usdInput(cents int64) string {
	cents = min(cents, api.AgentMissionMaxBudgetCents)
	return fmt.Sprintf("%d.%02d", cents/100, cents%100)
}

// parseBudgetUSD reads "25", "25.5" or "25.50" (an optional leading $) as
// cents within the mission budget limit.
func parseBudgetUSD(value string) (int64, error) {
	value = strings.TrimPrefix(strings.TrimSpace(value), "$")
	bad := fmt.Errorf("enter a dollar amount such as 25 or 12.50, at most %s", usdText(api.AgentMissionMaxBudgetCents))
	whole, frac, hasFrac := strings.Cut(value, ".")
	if whole == "" || len(whole) > 9 || (hasFrac && (frac == "" || len(frac) > 2)) {
		return 0, bad
	}
	dollars, err := strconv.ParseUint(whole, 10, 63)
	if err != nil {
		return 0, bad
	}
	var cents uint64
	if hasFrac {
		if len(frac) == 1 {
			frac += "0"
		}
		if cents, err = strconv.ParseUint(frac, 10, 63); err != nil {
			return 0, bad
		}
	}
	total := int64(dollars)*100 + int64(cents)
	if total < 1 || total > api.AgentMissionMaxBudgetCents {
		return 0, bad
	}
	return total, nil
}
