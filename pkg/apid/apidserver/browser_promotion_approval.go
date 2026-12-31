package apidserver

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/projectaccess"
	"github.com/onebox-faas/faas/pkg/apid/promotion"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

const browserApprovalPurpose = "mcp-promotion-review-v1"

// The sealed browser ticket contains only a hash of the private exchange code.
// Durable cli_auth_codes rows provide the atomic human-claim gate. This domain
// cannot be exchanged through the CLI login endpoints or mint an API key.
type browserApprovalTicket struct {
	Purpose        string
	ExchangeHash   string
	AccountID      string
	Project        string
	ProjectID      string
	FromID         string
	Environment    string
	EnvironmentID  string
	PromotionToken string
	Reason         string
	ExpiresAt      time.Time
	// OrgID and RequesterID are set for a company project
	// (ADR-20261112230000): AccountID is then the project's resource owner,
	// the review is approved by a member who may approve its protected
	// environments, and only the member who asked exchanges it.
	OrgID       string `json:",omitempty"`
	RequesterID string `json:",omitempty"`
}

// browserApprovalReviewer checks the signed-in account that opens or approves
// a review and returns the account the ticket's checks run as: the reviewer
// itself for a personal project, or the company project's resource owner when
// the reviewer is a member who may approve.
func (s *server) browserApprovalReviewer(ctx context.Context, reviewer state.Account, ticket browserApprovalTicket) (state.Account, bool) {
	if ticket.OrgID == "" {
		return reviewer, ticket.AccountID == reviewer.ID
	}
	allowed, err := projectaccess.MayApprove(ctx, s.store, ticket.OrgID, reviewer.ID)
	if err != nil || !allowed {
		return state.Account{}, false
	}
	owner, err := s.store.AccountByID(ctx, ticket.AccountID)
	if err != nil {
		return state.Account{}, false
	}
	return owner, true
}

func browserApprovalCodeHash(code string) []byte {
	return api.HashToken([]byte(browserApprovalPurpose + ":" + code))
}

func (s *server) openBrowserApprovalTicket(value string) (browserApprovalTicket, error) {
	var ticket browserApprovalTicket
	if len(value) > 32<<10 {
		return ticket, state.ErrNotFound
	}
	raw, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return ticket, state.ErrNotFound
	}
	data, err := s.sessions.OpenForCSRF(raw)
	if err != nil || json.Unmarshal(data, &ticket) != nil || ticket.Purpose != browserApprovalPurpose || !ticket.ExpiresAt.After(time.Now()) {
		return browserApprovalTicket{}, state.ErrNotFound
	}
	return ticket, nil
}

func (s *server) checkedBrowserApproval(ctx context.Context, acct state.Account, ticket browserApprovalTicket) (projectEnvironmentPromotionPlan, *api.Problem) {
	if ticket.AccountID != acct.ID {
		return projectEnvironmentPromotionPlan{}, browserApprovalUnavailable()
	}
	plan, problem := s.validateProjectEnvironmentPromotionApproval(ctx, acct, ticket.Project, ticket.Environment, ticket.PromotionToken)
	if problem != nil {
		return plan, problem
	}
	source, sourceErr := s.store.ProjectEnvironmentBySlug(ctx, acct.ID, plan.ProjectID, plan.Preview.FromEnvironment)
	target, targetErr := s.store.ProjectEnvironmentBySlug(ctx, acct.ID, plan.ProjectID, ticket.Environment)
	if sourceErr != nil || targetErr != nil || !target.Protected || plan.SyncConfig || plan.ProjectID != ticket.ProjectID || source.ID != ticket.FromID || target.ID != ticket.EnvironmentID {
		return projectEnvironmentPromotionPlan{}, browserApprovalUnavailable()
	}
	return plan, nil
}

// The browser has an authenticated human session and a checked ticket.
func (s *server) checkedHumanBrowserApproval(r *http.Request, owner state.Account, ticket browserApprovalTicket) (projectEnvironmentPromotionPlan, *api.Problem) {
	ctx := r.Context()
	plan, problem := s.checkedBrowserApproval(ctx, owner, ticket)
	if problem != nil {
		return plan, problem
	}
	var schemaProblem *api.Problem
	if plan.SchemaManifest != nil {
		check := s.observeHumanBrowserPromotionSchema(r, owner, ticket, &plan)
		plan.Preview.PostgresSchema = &check.Verdict
		if !check.Verdict.Matches(*plan.SchemaManifest) {
			schemaProblem = promotionSchemaAdmissionProblem(check)
			if schemaProblem.Code == api.CodePromotionPostgresSchemaNeedsReview {
				return plan, schemaProblem
			}
		}
	}
	if plan.WriterBinding == nil {
		return plan, schemaProblem
	}
	if ticket.OrgID != "" {
		return plan, api.NewProblem(http.StatusForbidden, api.CodePromotionPostgresWriterAccessRequired,
			"Writer evidence unavailable", "Hosted PostgreSQL writer evidence is available for personal workspace promotions.")
	}
	binding := plan.WriterBinding
	check := observeBoundPromotionWriter(s.readPromotionPostgresWriter(ctx, owner, &plan, binding.Evidence), binding)
	plan.Preview.PostgresWriter = &check.Verdict
	if !check.Verdict.Matches(binding.Evidence) {
		return plan, browserPromotionEvidenceProblem(schemaProblem, promotionWriterAdmissionProblem(check))
	}
	return plan, schemaProblem
}

func (s *server) observeHumanBrowserPromotionSchema(r *http.Request, owner state.Account, ticket browserApprovalTicket,
	plan *projectEnvironmentPromotionPlan) api.ProjectPromotionPostgresSchemaObservation {
	manifest := *plan.SchemaManifest
	// A browser session has no project grant. Use the scope of the ticket whose
	// reviewer and project/environment identity have already been checked.
	ctx := managedpostgres.WithOwnership(r.Context(), ticket.OrgID, owner.ResourceOwnerID())
	subject := flagSubject(r, actorAccount(r, owner))
	subject.OrgID = ticket.OrgID
	var orgSlug string
	if ticket.OrgID != "" {
		org, err := s.store.OrgByID(ctx, ticket.OrgID)
		if err != nil {
			return schemaObservation(manifest, promotion.UnknownPostgresSchema("postgres_schema_unavailable", "Could not verify the destination organization."))
		}
		orgSlug = org.Slug
	}
	return s.observePromotionPostgresSchemaInScope(ctx, owner, plan, manifest, subject, orgSlug)
}

func (s *server) checkBrowserPromotionSchemaForAPI(r *http.Request, acct state.Account, plan *projectEnvironmentPromotionPlan) *api.Problem {
	if plan.SchemaManifest == nil {
		return nil
	}
	check := s.observePromotionPostgresSchema(r, acct, plan, *plan.SchemaManifest)
	if check.Verdict.Matches(*plan.SchemaManifest) {
		return nil
	}
	if !s.canReadPromotionPostgres(r) {
		check.Verdict.Databases = []api.ProjectPromotionPostgresSchemaRow{}
	}
	return promotionSchemaAdmissionProblem(check)
}

func (s *server) checkBrowserPromotionWriterForAPI(r *http.Request, acct state.Account, plan *projectEnvironmentPromotionPlan) *api.Problem {
	if plan.WriterBinding == nil {
		return nil
	}
	check := s.observeAdmissionWriter(r, acct, plan)
	if !check.Verdict.Matches(plan.WriterBinding.Evidence) {
		return promotionWriterAdmissionProblem(check)
	}
	return nil
}

func (s *server) checkBrowserPromotionEvidenceForAPI(r *http.Request, acct state.Account, plan *projectEnvironmentPromotionPlan, checkSchema bool) *api.Problem {
	var schemaProblem *api.Problem
	if checkSchema {
		schemaProblem = s.checkBrowserPromotionSchemaForAPI(r, acct, plan)
		if schemaProblem != nil && schemaProblem.Code == api.CodePromotionPostgresSchemaNeedsReview {
			return schemaProblem
		}
	}
	return browserPromotionEvidenceProblem(schemaProblem, s.checkBrowserPromotionWriterForAPI(r, acct, plan))
}

// A definitive writer conflict takes precedence over a temporary schema outage.
func browserPromotionEvidenceProblem(schema, writer *api.Problem) *api.Problem {
	if schema != nil && (writer == nil || writer.Code == api.CodePromotionPostgresWriterUnavailable) {
		return schema
	}
	return writer
}

func browserApprovalUnavailable() *api.Problem {
	return api.NewProblem(http.StatusGone, api.CodeBrowserApprovalUnavailable, "Review unavailable", "the review expired, was used, or its account or environment changed; create a new plan")
}

func (s *server) requestBrowserPromotionApproval(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var input api.BrowserPromotionApprovalRequest
	if decodeJSON(r, &input) != nil || strings.TrimSpace(input.Reason) == "" || utf8.RuneCountInString(input.Reason) > 280 || len(input.PromotionToken) > 16<<10 {
		api.WriteProblem(w, api.NewProblem(400, api.CodeValidation, "Invalid review", "provide an exact promotion token and a reason of at most 280 characters"))
		return
	}
	if _, ok := promotionReviewTTL(input.ExpiresInSeconds); !ok {
		api.WriteProblem(w, api.NewProblem(400, api.CodeValidation, "Invalid review", fmt.Sprintf("expires_in_seconds must be from %d to %d",
			int(api.PromotionReviewTTLMin.Seconds()), int(api.PromotionReviewTTLMax.Seconds()))))
		return
	}
	plan, problem := s.validateProjectEnvironmentPromotionApproval(r.Context(), acct, r.PathValue("slug"), r.PathValue("environment"), input.PromotionToken)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if !plan.Preview.ToEnvironmentProtected || plan.SyncConfig {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeProjectEnvironmentApprovalInvalid, "Protected promotion required", "browser review is available only for protected promotions that preserve target configuration"))
		return
	}
	if problem := s.checkBrowserPromotionEvidenceForAPI(r, acct, &plan, true); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	result, err := s.mintBrowserApproval(r.Context(), acct, plan, input)
	if err != nil {
		if errors.Is(err, state.ErrConflict) || errors.Is(err, state.ErrNotFound) {
			api.WriteProblem(w, browserApprovalUnavailable())
			return
		}
		api.WriteProblem(w, api.ErrCapacity("could not start human promotion review"))
		return
	}
	writeJSON(w, http.StatusCreated, result)
}

// promotionReviewTTL is how long a review link works, and whether the
// requested number of seconds is allowed.
func promotionReviewTTL(seconds int) (time.Duration, bool) {
	if seconds == 0 {
		return api.PromotionReviewTTLDefault, true
	}
	if seconds < int(api.PromotionReviewTTLMin.Seconds()) || seconds > int(api.PromotionReviewTTLMax.Seconds()) {
		return 0, false
	}
	return time.Duration(seconds) * time.Second, true
}

func (s *server) mintBrowserApproval(ctx context.Context, acct state.Account, plan projectEnvironmentPromotionPlan, input api.BrowserPromotionApprovalRequest) (api.BrowserPromotionApprovalResponse, error) {
	var result api.BrowserPromotionApprovalResponse
	source, err := s.store.ProjectEnvironmentBySlug(ctx, acct.ID, plan.ProjectID, plan.Preview.FromEnvironment)
	if err != nil {
		return result, err
	}
	target, err := s.store.ProjectEnvironmentBySlug(ctx, acct.ID, plan.ProjectID, plan.Preview.ToEnvironment)
	if err != nil || !target.Protected || plan.SyncConfig {
		return result, state.ErrConflict
	}
	entropy := make([]byte, 32)
	if _, err := rand.Read(entropy); err != nil {
		return result, err
	}
	ttl, ok := promotionReviewTTL(input.ExpiresInSeconds)
	if !ok {
		return result, state.ErrInvalidArgument
	}
	code := base64.RawURLEncoding.EncodeToString(entropy)
	hash := browserApprovalCodeHash(code)
	ticket := browserApprovalTicket{Purpose: browserApprovalPurpose, ExchangeHash: hex.EncodeToString(hash), AccountID: acct.ID, Project: plan.Preview.ProjectSlug, ProjectID: plan.ProjectID, FromID: source.ID, Environment: target.Slug, EnvironmentID: target.ID, PromotionToken: input.PromotionToken, Reason: input.Reason, ExpiresAt: time.Now().UTC().Add(ttl)}
	if grant, shared := projectaccess.From(ctx); shared {
		ticket.OrgID, ticket.RequesterID = grant.Org.ID, grant.Actor.ID
	}
	data, err := json.Marshal(ticket)
	if err != nil {
		return result, err
	}
	sealed, err := s.sessions.SealForCSRF(data)
	if err != nil {
		return result, err
	}
	if err := s.store.IssueCliAuthCode(ctx, hash, ticket.ExpiresAt); err != nil {
		return result, err
	}
	return api.BrowserPromotionApprovalResponse{ReviewURL: strings.TrimRight(s.cliAuthURLBase, "/") + cliAuthPath + "?approval=" + url.QueryEscape(sealed), Ticket: sealed, ExchangeCode: code, ExpiresAt: ticket.ExpiresAt.Format(time.RFC3339Nano)}, nil
}

func (s *server) exchangeBrowserPromotionApproval(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var input api.BrowserPromotionApprovalExchange
	if decodeJSON(r, &input) != nil || len(input.ExchangeCode) != 43 {
		api.WriteProblem(w, browserApprovalUnavailable())
		return
	}
	ticket, err := s.openBrowserApprovalTicket(input.Ticket)
	if err != nil || ticket.AccountID != acct.ID || ticket.Project != r.PathValue("slug") || ticket.Environment != r.PathValue("environment") || ticket.ExchangeHash != hex.EncodeToString(browserApprovalCodeHash(input.ExchangeCode)) {
		api.WriteProblem(w, browserApprovalUnavailable())
		return
	}
	_, claimedAccount, err := s.store.PeekCliAuthCode(r.Context(), browserApprovalCodeHash(input.ExchangeCode))
	if err != nil {
		api.WriteProblem(w, browserApprovalUnavailable())
		return
	}
	if claimedAccount == "" {
		wire, err := decodeProjectEnvironmentPromotionToken(ticket.PromotionToken)
		if err != nil {
			api.WriteProblem(w, browserApprovalUnavailable())
			return
		}
		if wire.PostgresWriter == nil {
			api.WriteProblem(w, browserApprovalPending())
			return
		}
	}
	if !s.browserApprovalExchangeAllowed(r, acct, ticket, claimedAccount) {
		api.WriteProblem(w, browserApprovalUnavailable())
		return
	}
	plan, problem := s.checkedBrowserApproval(r.Context(), acct, ticket)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	// Pending exchange polls do not read catalogs before the human approves.
	if problem := s.checkBrowserPromotionEvidenceForAPI(r, acct, &plan, claimedAccount != ""); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if claimedAccount == "" {
		api.WriteProblem(w, browserApprovalPending())
		return
	}
	s.returnBrowserApproval(w, r, acct, ticket, input.ExchangeCode, claimedAccount)
}

func browserApprovalPending() *api.Problem {
	return api.NewProblem(http.StatusNotFound, api.CodeBrowserApprovalPending, "Awaiting human review", "open the review link in Gregale and approve the exact promotion")
}

// browserApprovalExchangeAllowed checks who exchanges the review and, after
// the review is claimed, who approved it. A personal review is claimed and exchanged by the account
// itself. A company project's review is exchanged only by the member who
// asked for it, and its reviewer must still be a member who may approve.
func (s *server) browserApprovalExchangeAllowed(r *http.Request, acct state.Account, ticket browserApprovalTicket, claimedAccount string) bool {
	if ticket.OrgID == "" {
		return claimedAccount == "" || claimedAccount == acct.ID
	}
	grant, shared := projectaccess.From(r.Context())
	if !shared || grant.Org.ID != ticket.OrgID || grant.Actor.ID != ticket.RequesterID {
		return false
	}
	if claimedAccount == "" {
		return true
	}
	allowed, err := projectaccess.MayApprove(r.Context(), s.store, ticket.OrgID, claimedAccount)
	return err == nil && allowed
}

// Deterministic private credentials make a lost exchange response retryable
// without renewing approval or reviving a consumed credential. Only hashes
// reach durable state. The unique approval hash fences concurrent exchanges.
func (s *server) returnBrowserApproval(w http.ResponseWriter, r *http.Request, acct state.Account, ticket browserApprovalTicket, code, reviewer string) {
	mac := hmac.New(sha256.New, s.sessions.BindingKey())
	_, _ = mac.Write([]byte(browserApprovalPurpose + ":credential:" + code))
	credential := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	record := state.ProjectEnvironmentApproval{AccountID: acct.ID, ProjectSlug: ticket.Project, EnvironmentSlug: ticket.Environment, TokenKind: "promotion", PlanTokenHash: hashProjectEnvironmentApprovalMaterial(ticket.PromotionToken), ApprovalTokenHash: hashProjectEnvironmentApprovalMaterial(credential), ExpiresAt: ticket.ExpiresAt}
	if ticket.OrgID != "" {
		// The member who approved in the browser, so release approval
		// policies judge that member, not the agent's (ADR-20261112230000).
		record.ApprovedByAccountID = reviewer
	}
	approval, err := s.store.CreateProjectEnvironmentApproval(r.Context(), record)
	if errors.Is(err, state.ErrConflict) {
		approval, err = s.store.ProjectEnvironmentApprovalByToken(r.Context(), acct.ID, ticket.Project, ticket.Environment, hashProjectEnvironmentApprovalMaterial(ticket.PromotionToken), hashProjectEnvironmentApprovalMaterial(credential))
	} else if err == nil {
		s.audit.Emit(r.Context(), "project.environment.approved", &acct.ID, map[string]any{"approval_id": approval.ID, "project_slug": ticket.Project, "environment": ticket.Environment, "method": "mcp-browser"})
	}
	if err != nil {
		api.WriteProblem(w, browserApprovalUnavailable())
		return
	}
	writeJSON(w, 200, projectEnvironmentApprovalResponse(credential, approval))
}
