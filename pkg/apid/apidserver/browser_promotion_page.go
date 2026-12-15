package apidserver

import (
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/dashboard"
	"github.com/onebox-faas/faas/pkg/httpsec"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/state"
)

func (h *cliAuthHandlers) renderPromotionApprovalPage(w http.ResponseWriter, r *http.Request) {
	h.promotionReviewHeaders(w)
	ticket, err := h.srv.openBrowserApprovalTicket(r.URL.Query().Get("approval"))
	acct, authenticated := AccountFrom(r.Context())
	var owner state.Account
	allowed := false
	if err == nil && authenticated {
		owner, allowed = h.srv.browserApprovalReviewer(r.Context(), acct, ticket)
	}
	if !allowed {
		h.renderPromotionReview(w, r, map[string]any{"Error": "This review is unavailable for the signed-in account or has expired."})
		return
	}
	hash, _ := hex.DecodeString(ticket.ExchangeHash)
	_, claimed, err := h.srv.store.PeekCliAuthCode(r.Context(), hash)
	if err != nil || claimed != "" {
		h.renderPromotionReview(w, r, map[string]any{"Error": "This review was already approved or has expired."})
		return
	}
	plan, problem := h.srv.checkedHumanBrowserApproval(r, owner, ticket)
	if problem != nil {
		h.renderBlockedPromotionReview(w, r, plan, problem, r.URL.Query().Get("approval"), http.StatusOK)
		return
	}
	csrf, err := middleware.IssueForAuthenticated(h.srv.sessions, browserApprovalPurpose, acct.ID+":"+ticket.ExchangeHash)
	if err != nil {
		renderProblem(w, h.log, err)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: middleware.CookieNameAuthenticated, Value: csrf, Path: "/", HttpOnly: true, Secure: h.domain != "", SameSite: http.SameSiteLaxMode, MaxAge: int(cliAuthCodeTTL.Seconds())})
	h.renderPromotionReview(w, r, map[string]any{
		"Ticket": r.URL.Query().Get("approval"), "CSRFToken": csrf, "Account": acct.Email, "AccountID": acct.ID,
		"Project": ticket.Project, "ProjectID": ticket.ProjectID, "From": plan.Preview.FromEnvironment, "FromID": ticket.FromID,
		"To": ticket.Environment, "ToID": ticket.EnvironmentID, "Hash": plan.Preview.PromotionHash, "Reason": ticket.Reason,
		"Changes": plan.Preview.Changes, "ExpiresAt": ticket.ExpiresAt,
		"SchemaReview": browserPromotionSchemaView(plan), "WriterReview": browserPromotionWriterView(plan),
	})
}

func (h *cliAuthHandlers) postPromotionApprovalPage(w http.ResponseWriter, r *http.Request) {
	h.promotionReviewHeaders(w)
	ticket, err := h.srv.openBrowserApprovalTicket(r.PostForm.Get("approval"))
	acct, authenticated := AccountFrom(r.Context())
	var owner state.Account
	allowed := false
	if err == nil && authenticated && middleware.VerifyAuthenticated(h.srv.sessions, r, browserApprovalPurpose, acct.ID+":"+ticket.ExchangeHash) == nil {
		owner, allowed = h.srv.browserApprovalReviewer(r.Context(), acct, ticket)
	}
	if !allowed {
		w.WriteHeader(http.StatusForbidden)
		h.renderPromotionReview(w, r, map[string]any{"Error": "The review form is invalid or expired. Reload the review link."})
		return
	}
	plan, problem := h.srv.checkedHumanBrowserApproval(r, owner, ticket)
	if problem != nil {
		h.renderBlockedPromotionReview(w, r, plan, problem, r.PostForm.Get("approval"), http.StatusConflict)
		return
	}
	hash, _ := hex.DecodeString(ticket.ExchangeHash)
	if err := h.srv.store.ClaimCliAuthCode(r.Context(), hash, acct.ID); err != nil {
		w.WriteHeader(http.StatusConflict)
		h.renderPromotionReview(w, r, map[string]any{"Error": "This review was already approved or has expired."})
		return
	}
	h.srv.audit.Emit(r.Context(), "mcp.promotion.reviewed", &acct.ID, map[string]any{"project_id": ticket.ProjectID, "environment_id": ticket.EnvironmentID, "org_id": ticket.OrgID})
	h.renderPromotionReview(w, r, map[string]any{"Approved": true})
}

type browserSchemaReview struct {
	Fingerprint   string
	Status, Code  string
	DatabaseCount int
}

func browserPromotionSchemaView(plan projectEnvironmentPromotionPlan) *browserSchemaReview {
	gate, manifest := plan.Preview.PostgresSchema, plan.SchemaManifest
	if gate == nil || manifest == nil {
		return nil
	}
	return &browserSchemaReview{
		Fingerprint: gate.ManifestSHA256, Status: gate.Status, Code: gate.Code, DatabaseCount: len(manifest.Databases),
	}
}

func browserPromotionSchemaSummary(gate *api.ProjectPromotionPostgresSchemaGate) string {
	if gate == nil {
		return ""
	}
	var drift, missing, unbound, unverified int
	for _, row := range gate.Databases {
		switch row.Code {
		case "postgres_schema_drift":
			drift++
		case "postgres_schema_baseline_missing":
			missing++
		case "postgres_schema_database_not_bound":
			unbound++
		case api.CodePostgresSchemaCatalogLimit:
			return "The database schema exceeds the catalog size limit."
		case "postgres_schema_binding_not_ready", "postgres_schema_catalog_unavailable", "postgres_schema_catalog_incomplete":
			unverified++
		}
	}
	var messages []string
	if drift > 0 {
		messages = append(messages, fmt.Sprintf("Schema drift affected %s.", browserDatabaseCount(drift)))
	}
	if missing > 0 {
		messages = append(messages, fmt.Sprintf("An approved baseline is missing for %s.", browserDatabaseCount(missing)))
	}
	if unbound > 0 {
		messages = append(messages, fmt.Sprintf("The destination lost bindings to %s in the reviewed manifest.", browserDatabaseCount(unbound)))
	}
	if unverified > 0 {
		messages = append(messages, fmt.Sprintf("Gregale could not verify the schema for %s.", browserDatabaseCount(unverified)))
	}
	return strings.Join(messages, " ")
}

func browserDatabaseCount(count int) string {
	if count == 1 {
		return "1 database"
	}
	return fmt.Sprintf("%d databases", count)
}

// The page displays only the fields a reviewer needs to identify this check.
type browserWriterReview struct {
	App, Migration                      string
	PR                                  int64
	ReviewedSource, ReviewedDestination string
	RunningSource, RunningDestination   string
	Status, Code                        string
}

func browserPromotionWriterView(plan projectEnvironmentPromotionPlan) *browserWriterReview {
	if plan.Preview.PostgresWriter == nil || plan.WriterBinding == nil {
		return nil
	}
	gate, evidence := plan.Preview.PostgresWriter, plan.WriterBinding.Evidence
	view := &browserWriterReview{
		App: evidence.App, Migration: evidence.Migration, PR: evidence.PR,
		ReviewedSource: evidence.HeadSHA, ReviewedDestination: evidence.BaseSHA,
		Status: gate.Status, Code: gate.Code,
	}
	if gate.Source != nil && gate.Source.CommitSHA != evidence.HeadSHA {
		view.RunningSource = gate.Source.CommitSHA
	}
	if gate.Destination != nil && gate.Destination.CommitSHA != evidence.BaseSHA {
		view.RunningDestination = gate.Destination.CommitSHA
	}
	return view
}

func (h *cliAuthHandlers) renderBlockedPromotionReview(w http.ResponseWriter, r *http.Request, plan projectEnvironmentPromotionPlan,
	problem *api.Problem, ticket string, fallbackStatus int) {
	status := fallbackStatus
	data := map[string]any{"Error": "The promotion changed or is blocked. Ask the agent for a new plan."}
	switch problem.Code {
	case api.CodePromotionPostgresSchemaUnavailable:
		status = problem.Status
		data["Error"] = strings.TrimSpace(browserPromotionSchemaSummary(plan.Preview.PostgresSchema) +
			" PostgreSQL schema evidence is temporarily unavailable. Reload this review to try again.")
		data["RetryURL"] = cliAuthPath + "?approval=" + url.QueryEscape(ticket)
	case api.CodePromotionPostgresSchemaNeedsReview:
		status = problem.Status
		summary := browserPromotionSchemaSummary(plan.Preview.PostgresSchema)
		if summary == "" {
			summary = "The destination PostgreSQL schema or database bindings changed."
		}
		data["Error"] = summary + " Ask the agent for a new plan."
	case api.CodePromotionPostgresWriterUnavailable:
		status = problem.Status
		data["Error"] = "PostgreSQL writer evidence is temporarily unavailable. Reload this review to try again."
		data["RetryURL"] = cliAuthPath + "?approval=" + url.QueryEscape(ticket)
	case api.CodePromotionPostgresWriterNeedsReview:
		status = problem.Status
		data["Error"] = "The staged writer evidence no longer matches this review. Ask the agent for a new plan."
	case api.CodePromotionPostgresWriterAccessRequired:
		status = problem.Status
		data["Error"] = "Writer evidence is unavailable for this workspace."
	}
	data["SchemaReview"] = browserPromotionSchemaView(plan)
	data["WriterReview"] = browserPromotionWriterView(plan)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if status != http.StatusOK {
		w.WriteHeader(status)
	}
	h.renderPromotionReview(w, r, data)
}

func (h *cliAuthHandlers) promotionReviewHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
}

func (h *cliAuthHandlers) renderPromotionReview(w http.ResponseWriter, r *http.Request, data map[string]any) {
	page := dashboard.Page{Title: "Review protected promotion", Body: "mcp_approval", Data: data}
	if err := dashboard.Render(w, h.log, httpsec.NonceFromContext(r.Context()), page); err != nil {
		renderProblem(w, h.log, err)
	}
}
