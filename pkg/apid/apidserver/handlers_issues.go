package apidserver

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/queueleases"
	"github.com/onebox-faas/faas/pkg/issues"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/workloadidentity"
)

var issueEnvironmentPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

func (s *server) registerIssueRoutes(mux *http.ServeMux) {
	s.registerIssueCustomerRoutes(mux)
	s.registerIssueExplanationRoutes(mux)
	s.registerIssueFixRoutes(mux)
	s.registerIssueBrowserRoutes(mux)
	mux.HandleFunc("GET /v1/apps/{slug}/issues/{issue_id}/tracker-links/{link_id}/native-linear-status", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getNativeLinearIssueTrackerStatus)))
	mux.HandleFunc("POST /v1/apps/{slug}/issues/{issue_id}/tracker-links/{link_id}/native-linear-status", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.updateNativeLinearIssueTrackerStatus))))
	mux.HandleFunc("POST /v1/apps/{slug}/issues/{issue_id}/native-linear-tickets", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.createNativeLinearIssueTicket))))
	mux.HandleFunc("GET /v1/apps/{slug}/issue-tracker-linear-connection", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getIssueTrackerLinearConnection)))
	mux.HandleFunc("PUT /v1/apps/{slug}/issue-tracker-linear-connection", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.updateIssueTrackerLinearConnection))))
	mux.HandleFunc("GET /v1/apps/{slug}/issue-saved-views", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.listIssueSavedViews)))
	mux.HandleFunc("GET /v1/apps/{slug}/issue-saved-views/{view_key}", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getIssueSavedView)))
	mux.HandleFunc("PUT /v1/apps/{slug}/issue-saved-views/{view_key}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.putIssueSavedView))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/issue-saved-views/{view_key}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteIssueSavedView))))
	mux.HandleFunc("POST /v1/apps/{slug}/issues/{issue_id}/native-tickets", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.createNativeIssueTicket))))
	mux.HandleFunc("GET /v1/apps/{slug}/issues/{issue_id}/tracker-links/{link_id}/auto-sync", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getIssueTrackerAutoSync)))
	mux.HandleFunc("PUT /v1/apps/{slug}/issues/{issue_id}/tracker-links/{link_id}/auto-sync", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.updateIssueTrackerAutoSync))))
	mux.HandleFunc("GET /v1/apps/{slug}/issues/{issue_id}/tracker-links/{link_id}/native-status", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getNativeIssueTrackerStatus)))
	mux.HandleFunc("POST /v1/apps/{slug}/issues/{issue_id}/tracker-links/{link_id}/native-status", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.updateNativeIssueTrackerStatus))))
	mux.HandleFunc("GET /v1/apps/{slug}/issues/{issue_id}/tracker-links", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.listIssueTrackerLinks)))
	mux.HandleFunc("POST /v1/apps/{slug}/issues/{issue_id}/tracker-links", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.putIssueTrackerLink))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/issues/{issue_id}/tracker-links/{link_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteIssueTrackerLink))))
	mux.HandleFunc("GET /v1/apps/{slug}/issue-teams", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.listIssueTeams)))
	mux.HandleFunc("GET /v1/apps/{slug}/issue-teams/{team_key}", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getIssueTeam)))
	mux.HandleFunc("PUT /v1/apps/{slug}/issue-teams/{team_key}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.putIssueTeam))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/issue-teams/{team_key}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteIssueTeam))))
	mux.HandleFunc("GET /v1/apps/{slug}/issue-release-comparison", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.compareIssueReleases)))
	mux.HandleFunc("POST /v1/apps/{slug}/issues/bulk-actions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.bulkActOnIssues)))))
	mux.HandleFunc("PUT /v1/apps/{slug}/deployments/{deployment_id}/issue-source-maps", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.publishIssueSourceMaps))))
	mux.HandleFunc("GET /v1/apps/{slug}/deployments/{deployment_id}/issue-source-maps", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getIssueSourceMaps)))
	mux.HandleFunc("DELETE /v1/apps/{slug}/deployments/{deployment_id}/issue-source-maps", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.retireIssueSourceMaps))))
	mux.HandleFunc("POST /v1/apps/{slug}/issue-events", s.ingestIssueEvent)
	mux.HandleFunc("POST /v1/apps/{slug}/issue-events/otlp/{signal}", s.ingestIssueOTLP)
	mux.HandleFunc("GET /v1/apps/{slug}/issues", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.listIssues)))
	mux.HandleFunc("GET /v1/apps/{slug}/issue-lifecycle-alert-policy", s.authLimited(s.requireScope(issuePolicyReadScopes...)(s.getIssueLifecycleAlertPolicy)))
	mux.HandleFunc("PUT /v1/apps/{slug}/issue-lifecycle-alert-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.setIssueLifecycleAlertPolicy))))
	mux.HandleFunc("POST /v1/apps/{slug}/issue-lifecycle-alert-policy/preview", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.previewIssueLifecycleAlert)))
	mux.HandleFunc("GET /v1/apps/{slug}/issue-compound-alert-policy", s.authLimited(s.requireScope(issuePolicyReadScopes...)(s.getIssueCompoundAlertPolicy)))
	mux.HandleFunc("PUT /v1/apps/{slug}/issue-compound-alert-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.setIssueCompoundAlertPolicy))))
	mux.HandleFunc("POST /v1/apps/{slug}/issue-compound-alert-policy/preview", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.previewIssueCompoundAlert)))
	mux.HandleFunc("GET /v1/apps/{slug}/issue-frequency-alert-policy", s.authLimited(s.requireScope(issuePolicyReadScopes...)(s.getIssueFrequencyAlertPolicy)))
	mux.HandleFunc("PUT /v1/apps/{slug}/issue-frequency-alert-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.setIssueFrequencyAlertPolicy))))
	mux.HandleFunc("GET /v1/apps/{slug}/issue-impact-alert-policy", s.authLimited(s.requireScope(issuePolicyReadScopes...)(s.getIssueImpactAlertPolicy)))
	mux.HandleFunc("PUT /v1/apps/{slug}/issue-impact-alert-policy", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.setIssueImpactAlertPolicy))))
	mux.HandleFunc("GET /v1/apps/{slug}/issue-ownership-rules", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getIssueOwnershipRules)))
	mux.HandleFunc("PUT /v1/apps/{slug}/issue-ownership-rules", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.setIssueOwnershipRules))))
	mux.HandleFunc("GET /v1/apps/{slug}/issues/{issue_id}", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getIssue)))
	mux.HandleFunc("DELETE /v1/apps/{slug}/issues/{issue_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteIssue))))
	mux.HandleFunc("POST /v1/apps/{slug}/issues/{issue_id}/split-rules", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.createIssueSplitRule)))))
	mux.HandleFunc("POST /v1/apps/{slug}/issues/{issue_id}/split-rules/{rule_id}/undo", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.undoIssueSplitRule)))))
	mux.HandleFunc("PATCH /v1/apps/{slug}/issues/{issue_id}/split-rules/{rule_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.updateIssueSplitRule)))))
	mux.HandleFunc("POST /v1/apps/{slug}/issues/{issue_id}/split-preview", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.previewIssueSplit)))
	mux.HandleFunc("POST /v1/apps/{slug}/issues/{issue_id}/actions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.actOnIssue)))))
	mux.HandleFunc("POST /v1/apps/{slug}/issue-ingest-tokens", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.createIssueIngestToken))))
	mux.HandleFunc("GET /v1/apps/{slug}/issue-ingest-tokens", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.listIssueIngestTokens))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/issue-ingest-tokens/{token_id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.revokeIssueIngestToken))))
}

// issuePolicyReadScopes lets a deploy:write key that may replace an alert
// policy also read it, so it can send the policy's current revision (Issues
// hunt r126: PUT worked, GET was 403).
var issuePolicyReadScopes = append(append([]string{}, api.ScopesReadSurface...), api.ScopesDeployWriteSurface...)

func (s *server) issueStore(w http.ResponseWriter, acct state.Account) (state.IssueStore, bool) {
	if !acct.Plan.IssueLimits().Enabled {
		api.WriteProblem(w, api.ErrPlanFeatureGated("issues", acct.Plan))
		return nil, false
	}
	st, ok := s.store.(state.IssueStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("issues persistence is unavailable"))
	}
	return st, ok
}
func decodeIssueBody(w http.ResponseWriter, r *http.Request, out any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, api.IssueEventMaxBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		api.WriteProblem(w, api.ErrValidation(issueBodyProblem(err)))
		return false
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		api.WriteProblem(w, api.ErrValidation("issue body must contain one JSON object"))
		return false
	}
	return true
}

// issueBodyProblem says what is wrong with a rejected issue body instead of
// a generic "invalid or oversized" (Issues hunt r117).
func issueBodyProblem(err error) string {
	var tooLarge *http.MaxBytesError
	var syntax *json.SyntaxError
	var typeErr *json.UnmarshalTypeError
	switch {
	case errors.As(err, &tooLarge):
		return fmt.Sprintf("issue body exceeds the %d KiB limit", api.IssueEventMaxBytes>>10)
	case errors.As(err, &syntax):
		return fmt.Sprintf("issue body is not valid JSON (at byte %d)", syntax.Offset)
	case errors.As(err, &typeErr):
		return fmt.Sprintf("issue field %q has the wrong type (got %s)", typeErr.Field, typeErr.Value)
	case strings.HasPrefix(err.Error(), "json: unknown field "):
		return "unknown issue field " + strings.TrimPrefix(err.Error(), "json: unknown field ") + "; see https://gregale.dev/docs/issues#connect-exception-reporting"
	case errors.Is(err, io.EOF):
		return "issue body is empty"
	default:
		return "invalid issue JSON body: " + err.Error()
	}
}

func writeIssueError(w http.ResponseWriter, err error) {
	var limit *state.IssueLimitError
	if errors.As(err, &limit) {
		status, code := 409, "issue_quota_exceeded"
		if limit.Rate || limit.Resource == "events" {
			status = 429
			if limit.Rate {
				code = "issue_rate_limited"
			}
			w.Header().Set("Retry-After", "60")
		}
		p := api.NewProblem(status, code, "Issue limit exceeded", "issue reporting limit reached")
		p = p.WithLimit(limit.Limit, limit.Observed).WithDocs("https://gregale.dev/docs/issues#limits")
		api.WriteProblem(w, p)
		return
	}

	switch {
	case errors.Is(err, state.ErrIssuePolicyChanged):
		api.WriteProblem(w, api.NewProblem(403, "issue_policy_changed", "Issues unavailable", "the app owner is inactive or its current plan does not permit Issues"))
	case errors.Is(err, state.ErrIssueLifecycleAlertRevision):
		api.WriteProblem(w, api.NewProblem(409, "issue_lifecycle_alert_policy_changed", "Policy changed", "reload the lifecycle alert policy before saving"))
	case errors.Is(err, state.ErrIssueCompoundAlertRevision):
		api.WriteProblem(w, api.NewProblem(409, "issue_compound_alert_revision_conflict", "Policy changed", "reload compound alerts before saving"))
	case errors.Is(err, state.ErrIssueFrequencyAlertRevision):
		api.WriteProblem(w, api.NewProblem(409, "issue_frequency_alert_revision_conflict", "Policy changed", "reload the frequency alert policy before saving"))
	case errors.Is(err, state.ErrIssueTeamInUse):
		api.WriteProblem(w, api.NewProblem(409, "issue_team_in_use", "Team in use", "remove this team’s issue assignments and ownership rules before deleting it"))
	case errors.Is(err, state.ErrIssueSourceMapsConflict):
		api.WriteProblem(w, api.NewProblem(409, "issue_source_maps_conflict", "Conflict", "source-map manifest is immutable for this deployment"))
	case errors.Is(err, state.ErrIssueSourceMapsUnavailable):
		w.Header().Set("Retry-After", "60")
		api.WriteProblem(w, api.NewProblem(503, "issue_source_maps_unavailable", "Source maps unavailable", "publish or restore this deployment's source-map artifacts before retrying"))
	case errors.Is(err, state.ErrNotFound):
		api.WriteProblem(w, api.NewProblem(404, api.CodeNotFound, "Not found", "issue resource not found"))
	case errors.Is(err, state.ErrIssueGroupingConflict):
		api.WriteProblem(w, api.NewProblem(409, "issue_grouping_conflict", "Conflict", "issue membership changed or is incompatible with the requested regrouping"))
	case errors.Is(err, state.ErrIssueTicketPending):
		api.WriteProblem(w, api.NewProblem(409, "issue_ticket_pending", "Ticket creation pending", "complete or recover the native ticket before deleting the issue"))
	case errors.Is(err, state.ErrIssueEventConflict):
		api.WriteProblem(w, api.NewProblem(409, "issue_event_conflict", "Conflict", "event_id was already used with a different payload"))
	case errors.Is(err, state.ErrIssueQuota):
		api.WriteProblem(w, api.NewProblem(409, "issue_quota_exceeded", "Quota exceeded", "issue storage or ingest-token limit reached; see /docs/issues"))
	case errors.Is(err, state.ErrIssueRateLimited):
		w.Header().Set("Retry-After", "60")
		api.WriteProblem(w, api.NewProblem(429, "issue_rate_limited", "Rate limited", "issue ingestion rate limit reached"))
	case errors.Is(err, state.ErrInvalidArgument):
		api.WriteProblem(w, api.ErrValidation("invalid issue action or context"))
	default:
		api.WriteProblem(w, api.ErrCapacity("could not persist issue operation"))
	}
}

// Ingest credentials deliberately bypass account API-key auth: they have no
// authority to read issues, change lifecycle state, or operate deployments.
func (s *server) ingestIssueEvent(w http.ResponseWriter, r *http.Request) {
	st, ok := s.store.(state.IssueStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("issues persistence is unavailable"))
		return
	}
	credential, acct, ok := s.authenticateIssueIngest(w, r, st)
	if !ok {
		return
	}
	var in api.IssueEvent
	if !decodeIssueBody(w, r, &in) {
		return
	}
	digest := issues.PayloadDigest(in)
	now := time.Now().UTC()
	event, fp, title, err := issues.Normalize(in, now, acct.Plan.IssueLimits())
	if err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	if event.SourceKind != "exception" && event.SourceKind != "worker" {
		api.WriteProblem(w, api.ErrValidation("application ingestion accepts exception or worker events"))
		return
	}
	out, err := st.RecordIssue(r.Context(), state.RecordIssueParams{Credential: credential, Event: event, Fingerprint: fp, Title: title, PayloadHash: digest, GroupingVersion: issues.GroupingVersionFor(event), Limits: acct.Plan.IssueLimits(), Now: now, EnforceResourcePolicy: true})
	s.observeIssueEvent(out, err)
	if err != nil {
		writeIssueError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, out)
}
func (s *server) authenticateIssueIngest(w http.ResponseWriter, r *http.Request, st state.IssueStore) (state.IssueCredential, state.Account, bool) {
	fail := func() (state.IssueCredential, state.Account, bool) {
		api.WriteProblem(w, api.NewProblem(401, "issue_ingest_unauthorized", "Unauthorized", "invalid or expired issue-ingest token"))
		return state.IssueCredential{}, state.Account{}, false
	}
	if queueleases.WorkloadBearer(r) {
		return s.authenticateIssueWorkload(w, r, fail)
	}
	auth := strings.Fields(r.Header.Get("Authorization"))
	if len(auth) != 2 || !strings.EqualFold(auth[0], "Bearer") || !strings.HasPrefix(auth[1], "g_issue_") {
		return fail()
	}
	hash := sha256.Sum256([]byte(auth[1]))
	c, acct, err := s.lookupIssueCredential(r, st, hash[:])
	if errors.Is(err, state.ErrNotFound) {
		return fail()
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("issue credential lookup unavailable"))
		return c, acct, false
	}
	if !acct.Active() {
		api.WriteProblem(w, acct.InactiveProblem())
		return c, acct, false
	}
	if _, ok := s.issueStore(w, acct); !ok {
		return c, acct, false
	}
	return c, acct, true
}

// authenticateIssueWorkload accepts a gregale:issues workload-identity token
// from a live instance of the app (ADR-20261206183000). The deployment is the
// one the instance runs, so a report can never be filed under a stale or
// rolled-back release, and there is no stored credential to rotate or expire.
func (s *server) authenticateIssueWorkload(w http.ResponseWriter, r *http.Request, fail func() (state.IssueCredential, state.Account, bool)) (state.IssueCredential, state.Account, bool) {
	// A store failure is retryable: answering 401 would make the SDKs drop
	// the exception after one token refresh.
	unavailable := func() (state.IssueCredential, state.Account, bool) {
		w.Header().Set("Retry-After", strconv.Itoa(int(api.IssueIngestUnavailableRetryAfter/time.Second)))
		api.WriteProblem(w, api.ErrCapacity("issue credential lookup unavailable"))
		return state.IssueCredential{}, state.Account{}, false
	}
	acct, app, instanceID, err := s.queueLeases.WorkloadScopeFor(r, workloadidentity.IssuesAudience, false)
	if errors.Is(err, queueleases.ErrWorkloadStoreUnavailable) {
		return unavailable()
	}
	if err != nil {
		return fail()
	}
	instance, err := s.store.InstanceByID(r.Context(), instanceID)
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		return unavailable()
	}
	if err != nil {
		return fail()
	}
	deployment, err := s.store.DeploymentByID(r.Context(), instance.DeploymentID)
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		return unavailable()
	}
	if err != nil || deployment.AppID != app.ID {
		return fail()
	}
	c := state.IssueCredential{AccountID: app.AccountID, AppID: app.ID, DeploymentID: deployment.ID, Environment: issueEnvironmentForScope(deployment.Scope)}
	if _, ok := s.issueStore(w, acct); !ok {
		return c, acct, false
	}
	return c, acct, true
}

// issueEnvironmentForScope files production deployments under the default
// "application" environment and stage deployments under their scope.
func issueEnvironmentForScope(scope string) string {
	if state.ProductionDeploymentScope(scope) || !issueEnvironmentPattern.MatchString(scope) {
		return "application"
	}
	return scope
}

func (s *server) createIssueIngestToken(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	st, ok := s.issueStore(w, acct)
	if !ok {
		return
	}
	var in api.CreateIssueIngestTokenRequest
	if !decodeIssueBody(w, r, &in) {
		return
	}
	if in.Environment == "" {
		in.Environment = "application"
	}
	now := time.Now()
	if _, err := uuid.Parse(in.DeploymentID); err != nil || !issueEnvironmentPattern.MatchString(in.Environment) || len(in.Name) == 0 || len(in.Name) > 64 || !in.ExpiresAt.After(now) || in.ExpiresAt.After(now.Add(api.IssueMaxTokenLifetime)) {
		api.WriteProblem(w, api.ErrValidation("token requires a deployment UUID, valid environment/name, and expiry within 90 days"))
		return
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		api.WriteProblem(w, api.ErrInternal("could not create ingest token"))
		return
	}
	token := "g_issue_" + base64.RawURLEncoding.EncodeToString(raw)
	hash := sha256.Sum256([]byte(token))
	out, err := st.CreateIssueToken(r.Context(), app.AccountID, app.ID, in, hash[:], acct.Plan.IssueLimits())
	if err != nil {
		writeIssueError(w, err)
		return
	}
	out.Token = token
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, out)
}
func (s *server) listIssueIngestTokens(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	st, ok := s.issueStore(w, acct)
	if !ok {
		return
	}
	out, err := st.ListIssueTokens(r.Context(), app.ID)
	if err != nil {
		writeIssueError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, api.ListIssueIngestTokensResponse{Items: out})
}
func (s *server) revokeIssueIngestToken(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	st, ok := s.issueStore(w, acct)
	if !ok {
		return
	}
	if _, err := uuid.Parse(r.PathValue("token_id")); err != nil {
		writeIssueError(w, state.ErrNotFound)
		return
	}
	if err := st.RevokeIssueToken(r.Context(), app.ID, r.PathValue("token_id")); err != nil {
		writeIssueError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
func (s *server) listIssues(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	st, ok := s.issueStore(w, acct)
	if !ok {
		return
	}
	filter, err := parseIssueListFilter(r, acct.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	cur, err := state.DecodeIssueCursor(r.URL.Query().Get("cursor"))
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("invalid issue cursor"))
		return
	}
	if err := state.ValidateIssueListCursor(filter, cur); err != nil {
		api.WriteProblem(w, api.ErrValidation("issue cursor does not match the selected sort and customer filter"))
		return
	}
	out, err := st.ListIssues(r.Context(), app.ID, filter, cur)
	if err != nil {
		writeIssueError(w, err)
		return
	}
	out.AutomaticCapture = s.issueAutomaticCapture(app, acct, out.Items)
	writeJSON(w, http.StatusOK, out)
}

func (s *server) getIssueImpactAlertPolicy(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	st, ok := s.issueStore(w, acct)
	if !ok {
		return
	}
	policy, err := st.GetIssueImpactAlertPolicy(r.Context(), app.ID)
	if err != nil {
		writeIssueError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, policy)
}

func (s *server) setIssueImpactAlertPolicy(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	st, ok := s.issueStore(w, acct)
	if !ok {
		return
	}
	var in api.UpdateIssueImpactAlertPolicyRequest
	if !decodeIssueBody(w, r, &in) {
		return
	}
	if in.MinimumCustomers < 0 || in.MinimumCustomers > api.IssueImpactAlertMaxCustomers {
		api.WriteProblem(w, api.ErrValidation("minimum_customers must be between 0 and 10000"))
		return
	}
	policy, err := st.SetIssueImpactAlertPolicy(r.Context(), app.ID, app.AccountID, in.MinimumCustomers, time.Now().UTC())
	if err != nil {
		writeIssueError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, policy)
}

func (s *server) getIssueOwnershipRules(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	st, ok := s.issueStore(w, acct)
	if !ok {
		return
	}
	rules, err := st.GetIssueOwnershipRules(r.Context(), app.ID)
	if err != nil {
		writeIssueError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rules)
}

func (s *server) setIssueOwnershipRules(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	st, ok := s.issueStore(w, acct)
	if !ok {
		return
	}
	var in api.IssueOwnershipRules
	if !decodeIssueBody(w, r, &in) {
		return
	}
	normalized, err := api.NormalizeIssueOwnershipRules(in.Rules)
	if err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	out, err := st.SetIssueOwnershipRules(r.Context(), app.ID, app.AccountID, normalized)
	if err != nil {
		writeIssueError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func parseIssueListFilter(r *http.Request, accountID string) (state.IssueListFilter, error) {
	q := r.URL.Query()
	filter := state.IssueListFilter{State: q.Get("state"), Environment: q.Get("environment"), Tag: q.Get("tag")}
	if _, err := api.ParseIssueTagFilter(filter.Tag); err != nil {
		return state.IssueListFilter{}, err
	}
	if filter.State != "" && filter.State != "open" && filter.State != "resolved" && filter.State != "ignored" {
		return state.IssueListFilter{}, errors.New("state must be open, resolved, or ignored")
	}
	switch assignee := strings.TrimSpace(q.Get("assignee")); assignee {
	case "":
	case "me":
		filter.AssigneeAccountID = accountID
	case "unassigned":
		filter.Unassigned = true
	default:
		id, err := uuid.Parse(assignee)
		if err != nil {
			return state.IssueListFilter{}, errors.New("assignee must be me, unassigned, or an account UUID")
		}
		filter.AssigneeAccountID = id.String()
	}
	if team := strings.TrimSpace(q.Get("team")); team != "" {
		id, err := uuid.Parse(team)
		if err != nil || id == uuid.Nil || filter.AssigneeAccountID != "" || filter.Unassigned {
			return state.IssueListFilter{}, errors.New("team must be a nonzero team UUID and cannot be combined with assignee")
		}
		filter.TeamID = id.String()
	}
	switch sortBy := strings.TrimSpace(q.Get("sort")); sortBy {
	case "", "recent":
		filter.Sort = "recent"
	case "impact":
		filter.Sort = "impact"
	default:
		return state.IssueListFilter{}, errors.New("sort must be recent or impact")
	}
	if raw := strings.TrimSpace(q.Get("min_customers")); raw != "" {
		minimum, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || minimum < 0 {
			return state.IssueListFilter{}, errors.New("min_customers must be a non-negative integer")
		}
		filter.MinCustomers = minimum
	}
	return filter, nil
}
func (s *server) getIssue(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	st, ok := s.issueStore(w, acct)
	if !ok {
		return
	}
	if _, err := uuid.Parse(r.PathValue("issue_id")); err != nil {
		writeIssueError(w, state.ErrNotFound)
		return
	}
	cur, err := issueDetailCursors(r)
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("invalid issue detail cursor"))
		return
	}
	since, until, err := issueWindow(r, acct.Plan)
	if err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	out, err := st.GetIssueDetail(r.Context(), app.ID, r.PathValue("issue_id"), since, until, cur)
	if err != nil {
		writeIssueError(w, err)
		return
	}
	s.linkIssueDebugRequests(r.Context(), acct.ID, app.ID, &out)
	writeJSON(w, http.StatusOK, out)
}

// deleteIssue permanently removes a standalone issue and its retained history.
func (s *server) deleteIssue(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	if _, ok := s.issueStore(w, acct); !ok {
		return
	}
	if _, err := uuid.Parse(r.PathValue("issue_id")); err != nil {
		writeIssueError(w, state.ErrNotFound)
		return
	}
	store, ok := s.store.(interface {
		DeleteIssue(context.Context, string, string) error
	})
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("issue deletion is unavailable"))
		return
	}
	abandon := false
	if raw := r.URL.Query().Get("abandon_unconfirmed_tickets"); raw != "" {
		var err error
		abandon, err = strconv.ParseBool(raw)
		if err != nil {
			api.WriteProblem(w, api.ErrValidation("abandon_unconfirmed_tickets must be a boolean"))
			return
		}
	}
	var abandoned []string
	var err error
	if abandon {
		withOptions, ok := s.store.(interface {
			DeleteIssueWithOptions(context.Context, string, string, bool) ([]string, error)
		})
		if !ok {
			api.WriteProblem(w, api.ErrCapacity("explicit ticket abandonment is unavailable"))
			return
		}
		abandoned, err = withOptions.DeleteIssueWithOptions(r.Context(), app.ID, r.PathValue("issue_id"), true)
	} else {
		err = store.DeleteIssue(r.Context(), app.ID, r.PathValue("issue_id"))
	}
	if err != nil {
		writeIssueError(w, err)
		return
	}
	if s.audit != nil {
		actor := actorAccount(r, acct)
		s.audit.Emit(r.Context(), "issue.deleted", &actor.ID, map[string]any{"app_id": app.ID, "issue_id": r.PathValue("issue_id"), "abandoned_ticket_request_ids": abandoned})
	}
	w.WriteHeader(http.StatusNoContent)
}

func issueWindow(r *http.Request, plan api.Plan) (time.Time, time.Time, error) {
	until := time.Now().UTC()
	since := until.Add(-24 * time.Hour)
	if raw := r.URL.Query().Get("since"); raw != "" {
		var err error
		since, err = time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			return since, until, errors.New("since must be RFC3339")
		}
	}
	earliest := until.AddDate(0, 0, -plan.IssueLimits().RetentionDays)
	if since.Before(earliest) {
		since = earliest
	}
	if since.After(until) {
		return since, until, errors.New("since must not be in the future")
	}
	return since, until, nil
}
func (s *server) actOnIssue(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	st, ok := s.issueStore(w, acct)
	if !ok {
		return
	}
	if _, err := uuid.Parse(r.PathValue("issue_id")); err != nil {
		writeIssueError(w, state.ErrNotFound)
		return
	}
	var in api.IssueActionRequest
	if !decodeIssueBody(w, r, &in) {
		return
	}
	if err := validateIssueAction(in, time.Now()); err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	out, err := st.ActOnIssue(r.Context(), app.ID, r.PathValue("issue_id"), acct.ID, in, time.Now().UTC())
	if err != nil {
		writeIssueError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}
func validateIssueAction(in api.IssueActionRequest, now time.Time) error {
	switch in.Action {
	case "assign":
		if _, _, err := api.NormalizeIssueAssignment(in.AssigneeAccountID, in.AssigneeTeamID); err != nil {
			return err
		}
	case "resolve":
		if _, err := uuid.Parse(in.FixedDeploymentID); err != nil {
			return errors.New("resolution requires fixed_deployment_id")
		}
	case "reopen":
	case "merge":
		if _, err := uuid.Parse(in.TargetIssueID); err != nil {
			return errors.New("merge requires target_issue_id")
		}
	case "split":
		if _, err := uuid.Parse(in.MemberIssueID); err != nil {
			return errors.New("split requires member_issue_id")
		}
	case "ignore":
		if in.IgnoredUntil == nil || !in.IgnoredUntil.After(now) || in.IgnoredUntil.After(now.Add(api.IssueMaxTokenLifetime)) {
			return errors.New("ignored_until must be in the future and within 90 days")
		}
	default:
		return errors.New("action must be assign, resolve, reopen, ignore, merge, or split")
	}
	if in.Action != "assign" && (in.AssigneeAccountID != "" || in.AssigneeTeamID != "") || in.Action != "resolve" && in.FixedDeploymentID != "" || in.Action != "ignore" && in.IgnoredUntil != nil || in.Action != "merge" && in.TargetIssueID != "" || in.Action != "split" && in.MemberIssueID != "" {
		return errors.New("action contains unrelated fields")
	}
	return nil
}

func issueDetailCursors(r *http.Request) (state.IssueDetailCursors, error) {
	var out state.IssueDetailCursors
	for _, item := range []struct {
		key string
		dst *state.IssueCursor
	}{{"event_cursor", &out.Events}, {"release_cursor", &out.Releases}, {"activity_cursor", &out.Activity}} {
		v, err := state.DecodeIssueCursor(r.URL.Query().Get(item.key))
		if err != nil {
			return out, err
		}
		*item.dst = v
	}
	return out, nil
}

func (s *server) observeIssueEvent(out api.IssueEventResponse, err error) {
	outcome := "accepted"
	switch {
	case errors.Is(err, state.ErrIssueQuota):
		outcome = "quota_exceeded"
	case errors.Is(err, state.ErrIssueRateLimited):
		outcome = "rate_limited"
	case errors.Is(err, state.ErrIssueEventConflict):
		outcome = "conflict"
	case err != nil:
		outcome = "db_error"
	case out.Duplicate:
		outcome = "duplicate"
	}
	s.ops.ObserveIssueEvent(outcome)
}

func (s *server) lookupIssueCredential(r *http.Request, st state.IssueStore, hash []byte) (state.IssueCredential, state.Account, error) {
	c, err := st.FindIssueToken(r.Context(), hash, time.Now())
	if err != nil {
		return c, state.Account{}, err
	}
	// The token carries the app; the path slug only has to name it, by its
	// current slug or one it had before a rename that no other app holds,
	// so a rename does not silently break every running reporter (r142).
	app, err := s.store.AppByID(r.Context(), c.AppID)
	if err != nil {
		return c, state.Account{}, err
	}
	if app.AccountID != c.AccountID || app.Status == state.AppDeleted {
		return c, state.Account{}, state.ErrNotFound
	}
	// Apps keep no slug history, so a slug no other app holds is accepted:
	// the token already names the app. A store error stays retryable.
	if slug := r.PathValue("slug"); slug != app.Slug {
		other, err := s.store.AppBySlug(r.Context(), slug)
		if err != nil && !errors.Is(err, state.ErrNotFound) {
			return c, state.Account{}, err
		}
		if err == nil && other.ID != app.ID {
			return c, state.Account{}, state.ErrNotFound
		}
	}
	acct, err := state.AppResourceAccount(r.Context(), s.store, app)
	return c, acct, err
}
