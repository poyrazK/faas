package apidserver

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agentconnections"
	"github.com/onebox-faas/faas/pkg/dashboard"
	"github.com/onebox-faas/faas/pkg/httpsec"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/state"
)

// Human approval of agents' risky requests (ADR-20261104140058). A person
// decides on the session-authenticated /cli-auth surface; no API key reaches
// these handlers, so an agent cannot approve its own request.

const agentApprovalPurpose = "agent-approval"

// agentApprovalReviewURL is the page where a person decides an agent's
// approval request.
func (s *server) agentApprovalReviewURL(id string) string {
	return strings.TrimRight(s.cliAuthURLBase, "/") + cliAuthPath + "?agent_approval=" + url.QueryEscape(id)
}

var approvalCategoryLabels = map[string]string{
	api.AgentApprovalDelete:      "Delete",
	api.AgentApprovalProduction:  "Change production",
	api.AgentApprovalCredentials: "Mint or rotate credentials",
	api.AgentApprovalBilling:     "Change billing",
	api.AgentApprovalBudget:      "Go past the agent's monthly budget",
	api.AgentApprovalUndo:        "Undo the agent's own changes",
}

// approvalNeedsFreshSignIn lists the categories whose approval, like a CLI
// sign-in approval, needs a recent sign-in or two-factor code: a week-old
// session must not approve an agent deleting, changing production, minting
// credentials or changing billing (F12-2, ADR-20261115160000). Denying never
// needs one.
var approvalNeedsFreshSignIn = map[string]bool{
	api.AgentApprovalDelete:      true,
	api.AgentApprovalProduction:  true,
	api.AgentApprovalCredentials: true,
	api.AgentApprovalBilling:     true,
}

// staleApprover sends a session too old to approve approval to sign in again
// (or, with two-factor authentication, to the authenticator challenge),
// coming back to the same review page. It reports whether it answered.
func (h *cliAuthHandlers) staleApprover(w http.ResponseWriter, r *http.Request, acct state.Account, approval state.AgentApproval) bool {
	if !approvalNeedsFreshSignIn[approval.Category] || cliApprovalFresh(r, acct) {
		return false
	}
	h.srv.audit.Emit(r.Context(), "auth.recent_sign_in_required", &acct.ID, map[string]any{
		"action":     "agent_approval",
		"category":   approval.Category,
		"window_sec": int(api.RecentSignInWindow.Seconds()),
	})
	next := cliAuthPath + "?agent_approval=" + url.QueryEscape(approval.ID)
	http.Redirect(w, r, cliApprovalFreshnessURL(acct, next), http.StatusSeeOther)
	return true
}

// authorizedApproval loads a request the signed-in person may review.
func (h *cliAuthHandlers) authorizedApproval(r *http.Request, id string) (state.AgentApproval, state.Account, string) {
	acct, ok := AccountFrom(r.Context())
	if !ok || acct.ID == "" {
		return state.AgentApproval{}, acct, "Sign in to Gregale to review this request."
	}
	store, ok := h.srv.store.(state.AgentApprovalStore)
	if !ok {
		return state.AgentApproval{}, acct, "This request is unavailable."
	}
	approval, err := store.AgentApproval(r.Context(), id)
	if err != nil {
		return state.AgentApproval{}, acct, "This request is unavailable."
	}
	may, err := agentconnections.MayDecide(r.Context(), h.srv.store, approval, acct.ID)
	if err != nil || !may {
		return state.AgentApproval{}, acct, "This request is unavailable for the signed-in account."
	}
	return approval, acct, ""
}

func (h *cliAuthHandlers) renderAgentApprovalPage(w http.ResponseWriter, r *http.Request) {
	h.promotionReviewHeaders(w)
	id := r.URL.Query().Get("agent_approval")
	approval, acct, problem := h.authorizedApproval(r, id)
	if problem != "" {
		h.renderAgentApproval(w, r, map[string]any{"Error": problem})
		return
	}
	if approval.ComparisonAdvance != nil {
		h.renderComparisonApproval(w, r, approval, acct, h.comparisonApproval(r.Context(), approval))
		return
	}
	if approval.EffectiveStatus(time.Now()) != api.AgentApprovalPending {
		h.renderAgentApproval(w, r, map[string]any{"Error": "This request was already decided or has expired."})
		return
	}
	h.renderPendingAgentApproval(w, r, approval, acct, nil)
}

func (h *cliAuthHandlers) renderPendingAgentApproval(w http.ResponseWriter, r *http.Request, approval state.AgentApproval, acct state.Account, comparison *comparisonApprovalView) {
	if h.staleApprover(w, r, acct, approval) {
		return
	}
	csrf, err := middleware.IssueForAuthenticated(h.srv.sessions, agentApprovalPurpose, acct.ID+":"+approval.ID)
	if err != nil {
		renderProblem(w, h.log, err)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: middleware.CookieNameAuthenticated, Value: csrf, Path: "/", HttpOnly: true, Secure: h.domain != "", SameSite: http.SameSiteLaxMode, MaxAge: int(api.AgentApprovalTTL.Seconds())})
	connectedBy := approval.AccountID
	if member, err := h.srv.store.AccountByID(r.Context(), approval.AccountID); err == nil {
		connectedBy = member.Email
	}
	workflow, hostedWorkflow := h.srv.hostedWorkflowApproval(r.Context(), approval, acct)
	h.renderAgentApproval(w, r, map[string]any{
		"ID": approval.ID, "CSRFToken": csrf, "Account": acct.Email,
		"Agent": agentconnections.AgentName(r.Context(), h.srv.store, approval), "ConnectedBy": connectedBy,
		"CategoryLabel": approvalCategoryLabels[approval.Category], "Method": approval.Method, "Path": approval.Path,
		"BodyBound": approval.BodySHA256 != nil, "ExpiresAt": approval.ExpiresAt.UTC().Format(time.RFC1123),
		"Reason": approval.Reason, "BudgetCost": budgetCostText(approval), "Comparison": comparison,
		"WorkflowResume": workflow, "WorkflowResumeStale": hostedWorkflow && workflow == nil,
	})
}

func (h *cliAuthHandlers) postAgentApprovalPage(w http.ResponseWriter, r *http.Request) {
	h.promotionReviewHeaders(w)
	id := r.PostForm.Get("agent_approval")
	decision := r.PostForm.Get("decision")
	queueAdvance := decision == "approve_advance"
	approval, acct, problem := h.authorizedApproval(r, id)
	if problem == "" && middleware.VerifyAuthenticated(h.srv.sessions, r, agentApprovalPurpose, acct.ID+":"+approval.ID) != nil {
		problem = "The review form is invalid or expired. Reload the review link."
	}
	if problem == "" && queueAdvance && approval.ComparisonExecution.Status != "" {
		h.renderComparisonApproval(w, r, approval, acct, h.comparisonApproval(r.Context(), approval))
		return
	}
	if problem == "" && approval.EffectiveStatus(time.Now()) != api.AgentApprovalPending {
		problem = "This request was already decided or has expired."
	}
	if problem != "" {
		w.WriteHeader(http.StatusForbidden)
		h.renderAgentApproval(w, r, map[string]any{"Error": problem})
		return
	}
	approve := queueAdvance || decision == "approve"
	if approve && h.staleApprover(w, r, acct, approval) {
		return
	}
	if approve {
		if view, hosted := h.srv.hostedWorkflowApproval(r.Context(), approval, acct); hosted && view == nil {
			w.WriteHeader(http.StatusConflict)
			h.renderAgentApproval(w, r, map[string]any{"Error": "The workflow recovery plan is unavailable or has changed. Ask the agent for a new plan."})
			return
		}
	}
	if approve && approval.ComparisonAdvance != nil {
		view := h.comparisonApproval(r.Context(), approval)
		if !view.CanDecide {
			w.WriteHeader(http.StatusConflict)
			h.renderComparisonApproval(w, r, approval, acct, view)
			return
		}
	}
	store := h.srv.store.(state.AgentApprovalStore)
	note := r.PostForm.Get("note") // shown to the agent on a denial (ADR-20261107140000 §6)
	var err error
	if queueAdvance {
		execution, ok := h.srv.store.(state.ComparisonApprovalExecutionStore)
		if !ok || approval.ComparisonAdvance == nil {
			w.WriteHeader(http.StatusConflict)
			h.renderAgentApproval(w, r, map[string]any{"Error": "This canary advance is unavailable. Reload the review link."})
			return
		}
		err = execution.QueueApprovedComparisonAdvance(r.Context(), approval.ID, acct.ID)
	} else {
		err = store.DecideAgentApproval(r.Context(), approval.ID, approve, acct.ID, note)
	}
	if err != nil {
		w.WriteHeader(http.StatusConflict)
		if approval.ComparisonAdvance != nil && (errors.Is(err, state.ErrComparisonCanaryStageChanged) || errors.Is(err, state.ErrComparisonCanaryHeld)) {
			view := h.comparisonApproval(r.Context(), approval)
			view.CanDecide = false
			h.renderComparisonApproval(w, r, approval, acct, view)
			return
		}
		message := "This request was already decided or has expired."
		if !errors.Is(err, state.ErrNotFound) {
			message = "Gregale could not record the decision. Reload the review link and try again."
		}
		h.renderAgentApproval(w, r, map[string]any{"Error": message})
		return
	}
	kind := "agent.approval.denied"
	if approve {
		kind = "agent.approval.approved"
	}
	h.srv.audit.Emit(r.Context(), kind, &acct.ID, map[string]any{
		"approval_id": approval.ID, "key_id": approval.KeyID, "org_id": approval.OrgID, "category": approval.Category,
		"method": approval.Method, "path": approval.Path, "connected_by": approval.AccountID,
		"note_given": !approve && strings.TrimSpace(note) != "",
	})
	if approval.ComparisonAdvance != nil {
		saved, err := store.AgentApproval(r.Context(), approval.ID)
		if err == nil {
			h.renderComparisonApproval(w, r, saved, acct, h.comparisonApproval(r.Context(), saved))
			return
		}
	}
	if approve {
		h.renderAgentApproval(w, r, map[string]any{"Approved": true, "ExpiresAt": approval.ExpiresAt.UTC().Format(time.RFC1123)})
		return
	}
	h.renderAgentApproval(w, r, map[string]any{"Denied": true})
}

func (h *cliAuthHandlers) renderAgentApproval(w http.ResponseWriter, r *http.Request, data map[string]any) {
	page := dashboard.Page{Title: "Review an agent's request", Body: "agent_approval", Data: data}
	if err := dashboard.Render(w, h.log, httpsec.NonceFromContext(r.Context()), page); err != nil {
		renderProblem(w, h.log, err)
	}
}

// budgetCostText is a budget request's added cost for the review page
// (ADR-20261111114059); empty for other requests.
func budgetCostText(approval state.AgentApproval) string {
	if approval.Category != api.AgentApprovalBudget {
		return ""
	}
	cents := api.CentsCeil(approval.BudgetCostMillicents)
	return fmt.Sprintf("about $%d.%02d a month of always-on capacity", cents/100, cents%100)
}

// missionReviewURL is the page where a person decides an agent mission
// that reached its budget (ADR-20261218143724 slice 1d); an empty id is the
// base the mission ID completes.
func (s *server) missionReviewURL(id string) string {
	return strings.TrimRight(s.cliAuthURLBase, "/") + cliAuthPath + "?agent_mission=" + url.QueryEscape(id)
}
