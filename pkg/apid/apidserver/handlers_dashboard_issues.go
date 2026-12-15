package apidserver

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/dashboard"
	"github.com/onebox-faas/faas/pkg/httpsec"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/state"
)

const dashboardIssueAction = "issue_action"
const dashboardIssueCookie = "faas_csrf_issue_action"

type dashboardIssuesData struct {
	TrackerLinks         *dashboard.IssueTrackerLinksView
	Teams                []api.IssueTeam
	TeamFilter           string
	SavedViews           *dashboard.IssueSavedViewsView
	SavedViewKey         string
	ReleaseComparison    *dashboard.IssueReleaseComparisonView
	BaselineDeployment   string
	CandidateDeployment  string
	BulkActionSaved      bool
	SplitPreviewCanApply bool
	SplitRuleSaved       bool
	SplitUndo            *dashboardIssueSplitUndo
	SplitPreview         *api.IssueSplitPreview
	SplitMatcher         api.IssueSplitMatcher
	SplitPreviewError    string
	AppSlug              string
	Items                []api.Issue
	Detail               *api.IssueDetail
	CurrentAccountID     string
	StateFilter          string
	EnvironmentFilter    string
	AssigneeFilter       string
	SortFilter           string
	MinCustomersFilter   string
	TagFilter            string
	OwnerLabels          map[string]string
	CSRF                 string
	ReplayCSRF           string
	Error                string
	NextURL              string
	Members              []dashboardIssueMember
	Deployments          []state.Deployment
	ReplayTargets        map[string][]dashboardIssueReplayTarget
	Since                string
	EventCursor          string
	FrequencyAvailable   bool
	FrequencyPolicy      api.IssueFrequencyAlertPolicy
	FrequencySaved       bool
	FrequencyMaxRules    int
	FrequencyMaxEvents   int
	FrequencyMinWindow   int
	FrequencyMaxWindow   int
	FrequencyMinCooldown int
	FrequencyMaxCooldown int
	ImpactAlertPolicy    api.IssueImpactAlertPolicy
	ImpactAlertSaved     bool
	OwnershipRulesJSON   string
	OwnershipRulesSaved  bool
	Replay               *dashboard.DebugReplayView
	ReplayEventID        string
	ReplayDebugURL       string
	ReplayActionMessage  string
	ReplayActionError    bool
	ReplayPoll           int
	ReplayPollActive     bool
	ReplayPollExhausted  bool
}

type dashboardIssueReplayTarget struct {
	DeploymentID string
	Label        string
}

func parseAppIssuesPath(rest string) (string, bool) {
	rest = strings.TrimSuffix(rest, "/")
	if !strings.HasSuffix(rest, "/issues") {
		return "", false
	}
	slug := strings.TrimSuffix(rest, "/issues")
	return slug, validSlug(slug) && !strings.Contains(slug, "/")
}
func (s *server) renderAppIssues(w http.ResponseWriter, r *http.Request, log *slog.Logger, acct state.Account, slug string) {
	app, ok := s.loadApp(w, r, acct, slug)
	if !ok {
		return
	}
	st, ok := s.issueStore(w, acct)
	if !ok {
		return
	}
	data := dashboardIssuesData{AppSlug: slug, CurrentAccountID: acct.ID}
	if !s.resolveDashboardSavedView(w, r, app, &data) {
		return
	}
	data.BulkActionSaved = r.URL.Query().Get("bulk_action") == "updated"
	data.SplitRuleSaved = r.URL.Query().Get("split_rule") == "updated"
	data.ImpactAlertSaved = r.URL.Query().Get("impact_alert") == "updated"
	data.OwnershipRulesSaved = r.URL.Query().Get("ownership_rules") == "updated"
	data.Since = strings.TrimSpace(r.URL.Query().Get("since"))
	data.EventCursor = strings.TrimSpace(r.URL.Query().Get("event_cursor"))
	token, err := middleware.IssueForAuthenticatedNamed(s.sessions, dashboardIssueAction, actorAccount(r, acct).ID, dashboardIssueCookie)
	if err != nil {
		renderProblem(w, log, err)
		return
	}
	data.CSRF = token
	data.ImpactAlertPolicy, err = st.GetIssueImpactAlertPolicy(r.Context(), app.ID)
	if err != nil {
		writeIssueError(w, err)
		return
	}
	if frequency, ok := s.store.(state.IssueFrequencyAlertStore); ok {
		data.FrequencyAvailable = true
		data.FrequencySaved = r.URL.Query().Get("frequency_alert") == "updated"
		data.FrequencyMaxRules = api.IssueFrequencyAlertMaxRules
		data.FrequencyMaxEvents = api.IssueFrequencyAlertMaxEvents
		data.FrequencyMinWindow = api.IssueFrequencyAlertMinWindowSeconds
		data.FrequencyMaxWindow = api.IssueFrequencyAlertMaxWindowSeconds
		data.FrequencyMinCooldown = api.IssueFrequencyAlertMinCooldownSeconds
		data.FrequencyMaxCooldown = api.IssueFrequencyAlertMaxCooldownSeconds
		data.FrequencyPolicy, err = frequency.GetIssueFrequencyAlertPolicy(r.Context(), app.ID, app.AccountID)
		if err != nil {
			writeIssueError(w, err)
			return
		}
	}
	ownershipRules, err := st.GetIssueOwnershipRules(r.Context(), app.ID)
	if err != nil {
		writeIssueError(w, err)
		return
	}
	ownershipRulesJSON, err := json.MarshalIndent(ownershipRules, "", "  ")
	if err != nil {
		writeIssueError(w, err)
		return
	}
	data.OwnershipRulesJSON = string(ownershipRulesJSON)
	// #nosec G124 -- configured production domains use Secure; empty domain supports local HTTP development.
	http.SetCookie(w, &http.Cookie{Name: dashboardIssueCookie, Value: token, Path: "/", HttpOnly: true, Secure: s.domain != "", SameSite: http.SameSiteLaxMode, MaxAge: int(middleware.DefaultCSRFTTL.Seconds())})
	if api.MustLimitsFor(acct.Plan).DebugTelemetryEnabled && s.sessions != nil {
		replayToken, replayErr := middleware.IssueForAuthenticatedNamed(s.sessions, dashboardDebugReplayAction, actorAccount(r, acct).ID, dashboardDebugReplayCSRFCookie)
		if replayErr != nil {
			log.Warn("dashboard issues: issue replay csrf", "account_id", acct.ID, "app_id", app.ID, "err", replayErr)
		} else {
			data.ReplayCSRF = replayToken
			http.SetCookie(w, &http.Cookie{Name: dashboardDebugReplayCSRFCookie, Value: replayToken, Path: "/", HttpOnly: true,
				Secure: s.domain != "", SameSite: http.SameSiteLaxMode, MaxAge: int(middleware.DefaultCSRFTTL.Seconds())})
		}
	}
	if !populateIssueDashboardList(w, r, app, st, &data) || !populateIssueDashboardDetail(w, r, app, acct, st, &data) {
		return
	}
	if data.Detail != nil {
		s.linkIssueDebugRequests(r.Context(), acct.ID, app.ID, data.Detail)
	}
	if !s.populateDashboardTrackerLinks(w, r, app, &data) {
		return
	}
	if !s.populateDashboardSavedViews(w, r, app, &data) {
		return
	}
	if st, ok := s.store.(state.IssueTeamStore); ok {
		teams, err := st.ListIssueTeams(r.Context(), app.ID, app.AccountID)
		if err != nil {
			writeIssueError(w, err)
			return
		}
		data.Teams = teams.Items
	}
	s.populateIssueDashboardChoices(r.Context(), app, acct, &data)
	if !s.populateIssueReleaseComparison(w, r, acct, app, &data) {
		return
	}
	populateIssueDashboardOwnerLabels(&data)
	s.populateIssueDashboardReplay(r.Context(), app, acct, r, &data)
	count, _ := s.store.CountDeployedApps(r.Context(), acct.ID)
	if err := dashboard.Render(w, log, httpsec.NonceFromContext(r.Context()), dashboard.Page{Title: slug + " issues", Body: "issues", Account: dashboardAccountView(acct, count), Data: data}); err != nil {
		renderProblem(w, log, err)
	}
}
func (s *server) dashboardIssueActionHandler(w http.ResponseWriter, r *http.Request) {
	acct, ok := AccountFrom(r.Context())
	if !ok {
		writeDashboardUnauthorized(w, r)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, api.IssueEventMaxBytes)
	if err := middleware.VerifyAuthenticatedNamed(s.sessions, r, dashboardIssueAction, acct.ID, dashboardIssueCookie); err != nil {
		api.WriteProblem(w, api.ErrValidation("invalid CSRF token; reload the issues page"))
		return
	}
	// Session principal authorization remains identical to the API write surface.
	s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.dashboardIssueActionForAccount)))(w, r)
}

func (s *server) dashboardIssueImpactAlertPolicyHandler(w http.ResponseWriter, r *http.Request) {
	acct, ok := AccountFrom(r.Context())
	if !ok {
		writeDashboardUnauthorized(w, r)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1024)
	if err := middleware.VerifyAuthenticatedNamed(s.sessions, r, dashboardIssueAction, acct.ID, dashboardIssueCookie); err != nil {
		api.WriteProblem(w, api.ErrValidation("invalid CSRF token; reload the issues page"))
		return
	}
	s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.dashboardIssueImpactAlertPolicyForAccount)))(w, r)
}

func (s *server) dashboardIssueImpactAlertPolicyForAccount(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	st, ok := s.issueStore(w, acct)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		api.WriteProblem(w, api.ErrValidation("invalid impact alert policy form"))
		return
	}
	minimum, err := strconv.ParseInt(r.FormValue("minimum_customers"), 10, 64)
	if err != nil || minimum < 0 || minimum > api.IssueImpactAlertMaxCustomers {
		api.WriteProblem(w, api.ErrValidation("minimum_customers must be between 0 and 10000"))
		return
	}
	if _, err := st.SetIssueImpactAlertPolicy(r.Context(), app.ID, app.AccountID, minimum, time.Now().UTC()); err != nil {
		writeIssueError(w, err)
		return
	}
	http.Redirect(w, r, "/dashboard/apps/"+url.PathEscape(app.Slug)+"/issues?impact_alert=updated", http.StatusSeeOther)
}

func (s *server) dashboardIssueOwnershipRulesHandler(w http.ResponseWriter, r *http.Request) {
	acct, ok := AccountFrom(r.Context())
	if !ok {
		writeDashboardUnauthorized(w, r)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, api.IssueEventMaxBytes)
	if err := middleware.VerifyAuthenticatedNamed(s.sessions, r, dashboardIssueAction, acct.ID, dashboardIssueCookie); err != nil {
		api.WriteProblem(w, api.ErrValidation("invalid CSRF token; reload the issues page"))
		return
	}
	s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.dashboardIssueOwnershipRulesForAccount)))(w, r)
}

func (s *server) dashboardIssueOwnershipRulesForAccount(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	st, ok := s.issueStore(w, acct)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		api.WriteProblem(w, api.ErrValidation("invalid ownership rules form"))
		return
	}
	var in api.IssueOwnershipRules
	decoder := json.NewDecoder(strings.NewReader(r.FormValue("rules_json")))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&in); err != nil {
		api.WriteProblem(w, api.ErrValidation("rules_json must contain one valid ownership rules JSON object"))
		return
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		api.WriteProblem(w, api.ErrValidation("rules_json must contain one valid ownership rules JSON object"))
		return
	}
	if _, err := st.SetIssueOwnershipRules(r.Context(), app.ID, app.AccountID, in.Rules); err != nil {
		writeIssueError(w, err)
		return
	}
	http.Redirect(w, r, "/dashboard/apps/"+url.PathEscape(app.Slug)+"/issues?ownership_rules=updated", http.StatusSeeOther)
}

func (s *server) dashboardIssueActionForAccount(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	st, ok := s.issueStore(w, acct)
	if !ok {
		return
	}
	if _, err := uuid.Parse(r.PathValue("issue_id")); err != nil {
		http.NotFound(w, r)
		return
	}
	in, err := decodeDashboardIssueAction(r)
	if err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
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
	http.Redirect(w, r, "/dashboard/apps/"+url.PathEscape(app.Slug)+"/issues?issue="+url.QueryEscape(out.ID), http.StatusSeeOther)
}

type dashboardIssueMember struct{ ID, Name string }

func populateIssueDashboardList(w http.ResponseWriter, r *http.Request, app state.App, st state.IssueStore, data *dashboardIssuesData) bool {
	slug := app.Slug
	filter, err := parseIssueListFilter(r, data.CurrentAccountID)
	if err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return false
	}
	data.TeamFilter = filter.TeamID
	data.TagFilter = filter.Tag
	data.StateFilter = filter.State
	data.EnvironmentFilter = filter.Environment
	data.AssigneeFilter = r.URL.Query().Get("assignee")
	data.SortFilter = filter.Sort
	data.MinCustomersFilter = strings.TrimSpace(r.URL.Query().Get("min_customers"))
	cur, err := state.DecodeIssueCursor(r.URL.Query().Get("cursor"))
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("invalid issue cursor"))
		return false
	}
	if err := state.ValidateIssueListCursor(filter, cur); err != nil {
		api.WriteProblem(w, api.ErrValidation("issue cursor does not match the selected sort and customer filter"))
		return false
	}
	list, err := st.ListIssues(r.Context(), app.ID, filter, cur)
	if err != nil {
		writeIssueError(w, err)
		return false
	}
	data.Items = list.Items
	if list.NextCursor != "" {
		q := r.URL.Query()
		q.Set("cursor", list.NextCursor)
		data.NextURL = "/dashboard/apps/" + url.PathEscape(slug) + "/issues?" + q.Encode()
	}
	return true
}

func populateIssueDashboardDetail(w http.ResponseWriter, r *http.Request, app state.App, acct state.Account, st state.IssueStore, data *dashboardIssuesData) bool {
	if id := r.URL.Query().Get("issue"); id != "" {
		if _, err := uuid.Parse(id); err != nil {
			http.NotFound(w, r)
			return false
		}
		since, until, err := issueWindow(r, acct.Plan)
		if err != nil {
			api.WriteProblem(w, api.ErrValidation(err.Error()))
			return false
		}
		eventCur, err := issueDetailCursors(r)
		if err != nil {
			api.WriteProblem(w, api.ErrValidation("invalid event cursor"))
			return false
		}
		detail, err := st.GetIssueDetail(r.Context(), app.ID, id, since, until, eventCur)
		if err != nil {
			writeIssueError(w, err)
			return false
		}
		data.Detail = &detail
		if !populateIssueDashboardSplitPreview(w, r, app, st, data) || !populateIssueDashboardSplitUndo(w, r, app, st, data) {
			return false
		}
	}
	return true
}

func (s *server) populateIssueDashboardChoices(ctx context.Context, app state.App, acct state.Account, data *dashboardIssuesData) {
	if app.OrgID != "" {
		members, _ := s.store.ListOrgMembers(ctx, app.OrgID)
		for _, member := range members {
			if member.RemovedAt == nil {
				if a, err := s.store.AccountByID(ctx, member.AccountID); err == nil {
					data.Members = append(data.Members, dashboardIssueMember{ID: a.ID, Name: a.Email})
				}
			}
		}
	}
	if len(data.Members) == 0 {
		data.Members = []dashboardIssueMember{{ID: app.AccountID, Name: acct.Email}}
	}
	data.Deployments, _ = s.store.ListDeploymentsForApp(ctx, app.ID, api.IssuePageSize, 0)
	data.ReplayTargets = make(map[string][]dashboardIssueReplayTarget)
	limits := api.MustLimitsFor(acct.Plan)
	if !limits.DebugTelemetryEnabled || limits.MirrorTargetsPerApp == 0 {
		return
	}
	rules, err := s.store.ListMirrorRules(ctx, app.ID)
	if err != nil {
		return
	}
	deploymentLabels := make(map[string]string, len(data.Deployments))
	for _, dep := range data.Deployments {
		label := dep.ID
		if dep.Revision != 0 {
			label = fmt.Sprintf("v%d · %s", dep.Revision, dep.Status)
		}
		deploymentLabels[dep.ID] = label
	}
	for _, rule := range rules {
		if !rule.Enabled {
			continue
		}
		label := deploymentLabels[rule.MirrorDeploymentID]
		if label == "" {
			label = rule.MirrorDeploymentID
		}
		data.ReplayTargets[rule.SourceDeploymentID] = append(data.ReplayTargets[rule.SourceDeploymentID], dashboardIssueReplayTarget{
			DeploymentID: rule.MirrorDeploymentID,
			Label:        label,
		})
	}
}

func populateIssueDashboardOwnerLabels(data *dashboardIssuesData) {
	memberNames := make(map[string]string, len(data.Members))
	for _, member := range data.Members {
		memberNames[member.ID] = member.Name
	}
	data.OwnerLabels = make(map[string]string, len(data.Items))
	for _, issue := range data.Items {
		if issue.AssigneeTeamID != "" {
			label := "Team " + issue.AssigneeTeamID
			for _, team := range data.Teams {
				if team.ID == issue.AssigneeTeamID {
					label = "Team " + team.Name
				}
			}
			data.OwnerLabels[issue.ID] = label
			continue
		}
		if issue.AssigneeAccountID == "" {
			data.OwnerLabels[issue.ID] = "Unassigned"
			continue
		}
		if name, ok := memberNames[issue.AssigneeAccountID]; ok {
			data.OwnerLabels[issue.ID] = name
		} else {
			data.OwnerLabels[issue.ID] = "Account " + issue.AssigneeAccountID
		}
	}
}

func (s *server) populateIssueDashboardReplay(ctx context.Context, app state.App, acct state.Account, r *http.Request, data *dashboardIssuesData) {
	data.ReplayActionMessage = dashboardIssueReplayActionFlash(r)
	data.ReplayActionError = r.URL.Query().Get("action") == "replay_error"
	if data.Detail == nil {
		return
	}
	replayID := strings.TrimSpace(r.URL.Query().Get("replay_id"))
	eventID := strings.TrimSpace(r.URL.Query().Get("replay_event"))
	if replayID == "" && eventID == "" {
		return
	}
	if _, err := uuid.Parse(replayID); err != nil {
		return
	}
	if _, err := uuid.Parse(eventID); err != nil {
		return
	}
	var occurrence *api.IssueOccurrence
	for i := range data.Detail.Events {
		if data.Detail.Events[i].ID == eventID {
			occurrence = &data.Detail.Events[i]
			break
		}
	}
	if occurrence == nil || occurrence.DebugRequestID == "" {
		return
	}
	debugData := dashboard.DebugPageData{}
	if err := s.populateDashboardDebugReplay(ctx, app, acct, replayID, occurrence.DebugRequestID, occurrence.TraceID, &debugData); err != nil {
		return
	}
	if debugData.Replay == nil || (debugData.Replay.SourceDeploymentID != "" && debugData.Replay.SourceDeploymentID != occurrence.DeploymentID) {
		return
	}
	data.Replay = debugData.Replay
	data.ReplayEventID = eventID
	q := url.Values{"request_id": {occurrence.DebugRequestID}, "replay_id": {replayID}}
	data.ReplayDebugURL = "/dashboard/apps/" + url.PathEscape(app.Slug) + "/debug?" + q.Encode() + "#request-detail"
	if data.Replay.State == "queued" || data.Replay.State == "running" {
		data.ReplayPoll = parseDashboardDebugReplayPoll(r.URL.Query().Get("replay_poll"))
		data.ReplayPollActive = data.ReplayPoll < dashboardDebugReplayPollLimit
		data.ReplayPollExhausted = !data.ReplayPollActive
	}
}

func dashboardIssueReplayActionFlash(r *http.Request) string {
	switch r.URL.Query().Get("action") {
	case "replay_queued":
		return "Metadata-only replay queued. The mirror status will update automatically."
	case "replay_error":
		switch r.URL.Query().Get("error") {
		case api.CodeDebugReplayUnsupported:
			return "Replay unavailable: this request does not have the selected enabled mirror target, or its method needs a mirror rule that allows unsafe methods."
		case api.CodeNotFound:
			return "Replay unavailable: the retained request was not found or has aged out."
		default:
			return "Replay could not be queued. Please try again shortly."
		}
	default:
		return ""
	}
}

func decodeDashboardIssueAction(r *http.Request) (api.IssueActionRequest, error) {
	if err := r.ParseForm(); err != nil {
		return api.IssueActionRequest{}, fmt.Errorf("invalid issue form: %w", err)
	}
	in := api.IssueActionRequest{Action: r.FormValue("action"), AssigneeAccountID: r.FormValue("assignee_account_id"), AssigneeTeamID: r.FormValue("assignee_team_id"), FixedDeploymentID: r.FormValue("fixed_deployment_id"), TargetIssueID: r.FormValue("target_issue_id"), MemberIssueID: r.FormValue("member_issue_id")}
	if raw := r.FormValue("ignored_until"); raw != "" {
		v, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			return in, fmt.Errorf("ignored_until must be RFC3339: %w", err)
		}
		in.IgnoredUntil = &v
	}
	return in, nil
}
