package apidserver

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// getAppChangeTimeline serves GET /v1/apps/{slug}/changes (ADR-751): a
// read-only, newest-first merge of the app's recorded changes and health
// transitions. A dark preview: without FAAS_CHANGE_TIMELINE_ENABLED=1 it
// answers 503.
func (s *server) getAppChangeTimeline(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !s.changeTimelineFor(flagSubject(r, acct)) {
		api.WriteProblem(w, api.ErrPreviewNotEnabled("change_timeline_unavailable",
			"Change timeline unavailable", "the change timeline preview is not enabled"))
		return
	}
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug")) //nolint:contextcheck // loadApp uses r.Context().
	if !ok {
		return
	}
	now := time.Now().UTC()
	since, until, err := changeTimelineWindow(r, now)
	if err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "invalid window", err.Error()))
		return
	}
	resp := s.appChangeTimeline(r.Context(), acct, app, since, until, now)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, resp)
}

// changeTimelineWindow parses ?since= and ?until= (RFC 3339). Until defaults
// to now and is clamped to it; since defaults to until minus the default
// window. The window must be positive and at most ChangeTimelineMaxWindow.
func changeTimelineWindow(r *http.Request, now time.Time) (time.Time, time.Time, error) {
	until := now
	if raw := r.URL.Query().Get("until"); raw != "" {
		t, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			return time.Time{}, time.Time{}, errors.New("until must be RFC 3339 (e.g. 2026-10-09T12:00:00Z)")
		}
		if t.Before(now) {
			until = t.UTC()
		}
	}
	since := until.Add(-api.ChangeTimelineDefaultWindow)
	if raw := r.URL.Query().Get("since"); raw != "" {
		t, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			return time.Time{}, time.Time{}, errors.New("since must be RFC 3339 (e.g. 2026-10-08T12:00:00Z)")
		}
		since = t.UTC()
	}
	if !since.Before(until) {
		return time.Time{}, time.Time{}, errors.New("since must be before until")
	}
	if until.Sub(since) > api.ChangeTimelineMaxWindow {
		return time.Time{}, time.Time{}, fmt.Errorf("window must be at most %s", api.ChangeTimelineMaxWindow)
	}
	return since, until, nil
}

type changeTimelineSource struct {
	name  string
	fetch func(context.Context) ([]api.AppChangeEvent, error)
}

// appChangeTimeline reads every source independently. A failed source is
// reported in UnavailableSources instead of failing the timeline.
func (s *server) appChangeTimeline(ctx context.Context, acct state.Account, app state.App, since, until, now time.Time) api.AppChangeTimelineResponse {
	resp := api.AppChangeTimelineResponse{
		AppID: app.ID, AppSlug: app.Slug, Since: since, Until: until,
		Events: []api.AppChangeEvent{}, UnavailableSources: []string{},
	}
	// A deploy the account audit records (auditDeploymentSummaries) shows
	// only when deployment_audit, read first, has no row of that kind for
	// the deployment.
	recorded := map[deploymentChangeKey]bool{}
	for _, src := range s.changeTimelineSources(acct, app, since, until, now) {
		events, err := src.fetch(ctx)
		if err != nil {
			if s.log != nil {
				s.log.Warn("apid: change timeline source failed", "source", src.name, "err", err)
			}
			resp.UnavailableSources = append(resp.UnavailableSources, src.name)
			continue
		}
		for _, e := range events {
			if e.Source == api.ChangeSourceDeployment && e.DeploymentID != "" {
				k := newDeploymentChangeKey(e)
				if src.name == api.ChangeSourceDeployment {
					recorded[k] = true
				} else if recorded[k] {
					continue
				}
			}
			if !e.At.Before(since) && e.At.Before(until) {
				resp.Events = append(resp.Events, e)
			}
		}
	}
	sort.SliceStable(resp.Events, func(i, j int) bool { return resp.Events[i].At.After(resp.Events[j].At) })
	if len(resp.Events) > api.ChangeTimelineMaxEvents {
		resp.Events, resp.Truncated = resp.Events[:api.ChangeTimelineMaxEvents], true
	}
	return resp
}

type deploymentChangeKey struct{ kind, deployment string }

// newDeploymentChangeKey normalizes the deployment id: deployment_audit and
// the account audit spell the same UUID differently.
func newDeploymentChangeKey(e api.AppChangeEvent) deploymentChangeKey {
	id := e.DeploymentID
	if parsed, err := uuid.Parse(id); err == nil {
		id = parsed.String()
	}
	return deploymentChangeKey{e.Kind, id}
}

// changeTimelineSourceRows reads one row past the response cap from each
// source, so a single source holding more rows than the cap still marks the
// merged timeline truncated.
const changeTimelineSourceRows = api.ChangeTimelineMaxEvents + 1

func (s *server) changeTimelineSources(acct state.Account, app state.App, since, until, now time.Time) []changeTimelineSource {
	return []changeTimelineSource{
		{api.ChangeSourceDeployment, func(ctx context.Context) ([]api.AppChangeEvent, error) {
			store, ok := s.store.(state.AppChangeSourceStore)
			if !ok {
				return nil, errors.New("store lacks app change reads")
			}
			rows, err := store.ListAppDeploymentAuditBetween(ctx, acct.ID, app.ID, since, until, changeTimelineSourceRows)
			return deploymentChangeEvents(rows), err
		}},
		{api.ChangeSourceEdgeRule, func(ctx context.Context) ([]api.AppChangeEvent, error) {
			store, ok := s.store.(state.AppChangeSourceStore)
			if !ok {
				return nil, errors.New("store lacks app change reads")
			}
			rows, err := store.ListAppEdgeRuleChangesBetween(ctx, acct.ID, app.ID, since, until, changeTimelineSourceRows)
			return edgeRuleChangeEvents(rows), err
		}},
		{api.ChangeSourceRuntimeConfig, func(ctx context.Context) ([]api.AppChangeEvent, error) {
			at, ok, err := s.store.AppRuntimeConfigChangedAt(ctx, app.ID)
			if err != nil || !ok {
				return nil, err
			}
			return []api.AppChangeEvent{{At: at.UTC(), Source: api.ChangeSourceRuntimeConfig, Kind: "runtime_config.changed", Summary: "Runtime configuration changed"}}, nil
		}},
		{api.ChangeSourceIncident, func(ctx context.Context) ([]api.AppChangeEvent, error) {
			return s.incidentChangeEvents(ctx, acct, app)
		}},
		{api.ChangeSourceHealth, func(ctx context.Context) ([]api.AppChangeEvent, error) {
			return s.healthChangeEvents(ctx, acct, app, now)
		}},
		{api.ChangeSourceActivity, func(ctx context.Context) ([]api.AppChangeEvent, error) {
			events, err := s.activityChangeEvents(ctx, app)
			if err != nil {
				return nil, err
			}
			// The audit rows add to org activity; an unreadable audit trail
			// must not hide the activity already read (code review of r91).
			audited, err := s.auditChangeEvents(ctx, acct, app, since, until, app.OrgID != "")
			if err != nil {
				if s.log != nil {
					s.log.WarnContext(ctx, "change timeline audit read failed", "app_id", app.ID, "err", err)
				}
				if len(events) == 0 {
					return nil, err
				}
			}
			return append(events, audited...), nil
		}},
	}
}

var deploymentChangeSummaries = map[string]string{
	"deploy.created":              "Deployment %s created",
	"deploy.source_ref":           "Deployment %s built from a source ref",
	"deploy.local_tarball":        "Deployment %s uploaded from local source",
	"deploy.traffic_changed":      "Traffic changed for deployment %s",
	"deploy.health_probe_failed":  "Health probe failed for deployment %s",
	"deploy.health_recovered":     "Deployment %s passed health probes again",
	"deploy.rolled_back":          "Rollback recorded for deployment %s",
	"deploy.removed":              "Deployment %s removed",
	"deploy.rollout_started":      "Rollout of deployment %s started",
	"deploy.rollout_completed":    "Rollout of deployment %s completed",
	"deploy.rollout_aborted":      "Rollout of deployment %s aborted",
	"deploy.canary_step_advanced": "Canary of deployment %s advanced",
	"deploy.alert_rule_fired":     "Alert fired for deployment %s",
	"deploy.scan_regressed":       "Vulnerability scan regressed for deployment %s",
	"deploy.rollout_held":         "Rollout of deployment %s held by its health gate",
}

// rolledBackPhaseSummaries names what a deploy.rolled_back row records:
// one kind covers a rollback's start, its outcome and a rollout abort, and
// "Rollback recorded" on both deployments of a failed rollback read as if
// the target served (prod hunt r94).
var rolledBackPhaseSummaries = map[string]string{
	"preparing":       "Rollback to deployment %s started",
	"complete":        "Rollback to deployment %s completed",
	"completed":       "Rollback to deployment %s completed",
	"failed":          "Rollback to deployment %s failed; the serving release kept its traffic",
	"abort":           "Rollout of deployment %s aborted and rolled back",
	"abort_requested": "Rollback of deployment %s's rollout requested",
}

func deploymentChangeSummary(row state.AppChangeRow) string {
	format, ok := deploymentChangeSummaries[row.Kind]
	if row.Kind == string(state.DeployRolledBack) {
		if phased, found := rolledBackPhaseSummaries[row.Phase]; found {
			format = phased
		}
	}
	if !ok && format == "" {
		// A raw kind read as a log line ("deploy.rollout_held for ...",
		// prod hunt r88): spell it as words.
		format = strings.ReplaceAll(strings.TrimPrefix(row.Kind, "deploy."), "_", " ") + " for deployment %s"
		format = strings.ToUpper(format[:1]) + format[1:]
	}
	summary := fmt.Sprintf(format, shortChangeID(row.DeploymentID))
	if row.Phase == "failed" && row.ErrorCode != "" {
		summary += " (" + row.ErrorCode + ")"
	}
	return summary
}

func deploymentChangeEvents(rows []state.AppChangeRow) []api.AppChangeEvent {
	out := make([]api.AppChangeEvent, 0, len(rows))
	for _, row := range rows {
		out = append(out, api.AppChangeEvent{
			At: row.At.UTC(), Source: api.ChangeSourceDeployment, Kind: row.Kind,
			DeploymentID: row.DeploymentID, Summary: deploymentChangeSummary(row),
		})
	}
	return out
}

func edgeRuleChangeEvents(rows []state.AppChangeRow) []api.AppChangeEvent {
	out := make([]api.AppChangeEvent, 0, len(rows))
	for _, row := range rows {
		out = append(out, api.AppChangeEvent{
			At: row.At.UTC(), Source: api.ChangeSourceEdgeRule, Kind: "edge_rule." + row.Kind,
			Summary: fmt.Sprintf("Edge rule %s %s", shortChangeID(row.RuleID), row.Kind),
		})
	}
	return out
}

func (s *server) incidentChangeEvents(ctx context.Context, acct state.Account, app state.App) ([]api.AppChangeEvent, error) {
	store, ok := s.store.(state.RouteMonitorStore)
	if !ok {
		return nil, errors.New("store lacks route monitor reads")
	}
	page, err := store.ListRouteMonitorIncidents(ctx, acct.ID, app.ID, api.RouteMonitorMaxPage, "")
	if errors.Is(err, state.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []api.AppChangeEvent
	for _, inc := range page.Incidents {
		out = append(out, api.AppChangeEvent{
			At: inc.OpenedAt.UTC(), Source: api.ChangeSourceIncident, Kind: "incident.opened",
			DeploymentID: inc.DeploymentID, Summary: "Route incident opened",
		})
		if inc.ClosedAt != nil {
			out = append(out, api.AppChangeEvent{
				At: inc.ClosedAt.UTC(), Source: api.ChangeSourceIncident, Kind: "incident.closed",
				DeploymentID: inc.DeploymentID, Summary: "Route incident closed",
			})
		}
	}
	return out, nil
}

func (s *server) healthChangeEvents(ctx context.Context, acct state.Account, app state.App, now time.Time) ([]api.AppChangeEvent, error) {
	store, ok := s.store.(state.AppHealthHistoryStore)
	if !ok {
		return nil, errors.New("store lacks app health history")
	}
	page, err := store.ListAppHealthHistory(ctx, acct.ID, app.ID, api.AppHealthHistoryMaxPage, "", now)
	if errors.Is(err, state.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []api.AppChangeEvent
	for _, entry := range page.Entries {
		at, err := time.Parse(time.RFC3339Nano, entry.ObservedAt)
		if err != nil {
			continue
		}
		if healthConfidenceFlap(entry.PreviousStatus, entry.Assessment.Status) {
			// healthy<->unknown is a confidence change (no traffic to
			// sample, e.g. every park), not a change to the app; it filled
			// the timeline and pushed real changes past its cap (prod hunt
			// r84). So is a status that stayed the same, or a first
			// reading with nothing to sample yet (rechecked on rc.391: a
			// new app showed "Health recorded as unknown" twice).
			continue
		}
		summary := "Health recorded as " + entry.Assessment.Status
		if entry.PreviousStatus != "" && entry.PreviousStatus != entry.Assessment.Status {
			summary = fmt.Sprintf("Health changed from %s to %s", entry.PreviousStatus, entry.Assessment.Status)
		}
		out = append(out, api.AppChangeEvent{
			At: at.UTC(), Source: api.ChangeSourceHealth, Kind: "health." + entry.Kind, Summary: summary,
		})
	}
	return out, nil
}

// healthConfidenceFlap reports a health entry that changes nothing: a
// transition between healthy and unknown, an unchanged status, or a first
// reading of unknown.
func healthConfidenceFlap(previous, current string) bool {
	if previous == current || (previous == "" && current == "unknown") {
		return true
	}
	return (previous == "healthy" && current == "unknown") || (previous == "unknown" && current == "healthy")
}

// activityChangeSummaries is the closed set of org-activity kinds the
// timeline shows. deploy.* activity is excluded because deployment_audit
// already records it.
var activityChangeSummaries = map[string]string{
	"env.set":           "Environment variable %s set",
	"env.deleted":       "Environment variable %s deleted",
	"domain.added":      "Domain %s added",
	"domain.removed":    "Domain %s removed",
	"domain.tls_issued": "TLS certificate issued for %s",
}

// auditChangeSummaries are the account audit kinds the timeline shows. Org
// activity covered only org-owned apps, so a personal account's renames,
// env changes, webhooks and parks were missing (prod hunt r84). Each format
// takes the label auditChangeLabel picks.
var auditChangeSummaries = map[string]string{
	"env.set":                    "Environment variable %s set",
	"env.deleted":                "Environment variable %s deleted",
	"secret.set":                 "Secret %s set",
	"secret.deleted":             "Secret %s deleted",
	"app.renamed":                "App renamed %s",
	"app.updated":                "App settings changed%s",
	"app.scaling":                "Scaling changed%s",
	"app.parked":                 "App parked%s",
	"app.webhook_created":        "Webhook %s created",
	"app.webhook_updated":        "Webhook %s updated",
	"app.webhook_deleted":        "Webhook %s deleted",
	"app.webhook_secret_rotated": "Webhook %s signing secret rotated",
	"app.access_changed":         "Access settings changed%s",
	"app.visibility_changed":     "Visibility changed%s",
	"app.security_updated":       "Security settings changed%s",
	"domain.added":               "Domain %s added",
	"domain.removed":             "Domain %s removed",
	"config.rollback":            "Configuration rolled back%s",
}

// auditDeploymentSummaries are the account audit kinds that record a new
// deployment. deployment_audit holds no row for them, so the timeline
// missed every deploy itself and showed only rollouts (rechecked on rc.391:
// an app's first deploy was absent). Each maps to the deployment kind the
// timeline shows.
var auditDeploymentSummaries = map[string]string{
	"deploy.local_tarball": "deploy.local_tarball",
	"deploy.source_ref":    "deploy.source_ref",
	"app.deployed":         "deploy.created",
}

func (s *server) auditChangeEvents(ctx context.Context, acct state.Account, app state.App, since, until time.Time, orgActivity bool) ([]api.AppChangeEvent, error) {
	lister, ok := s.store.(state.CustomerEventLister)
	if !ok {
		return nil, nil
	}
	rows, err := lister.ListCustomerEvents(ctx, state.CustomerEventFilter{AccountID: acct.ID, AppID: app.ID, Since: since, Until: until, Limit: state.CustomerEventLimitMax})
	if err != nil {
		return nil, err
	}
	var out []api.AppChangeEvent
	for _, row := range rows {
		if kind, ok := auditDeploymentSummaries[row.Kind]; ok {
			var data struct {
				DeploymentID string `json:"deployment_id"`
			}
			if json.Unmarshal(row.Data, &data) != nil || data.DeploymentID == "" {
				continue
			}
			out = append(out, api.AppChangeEvent{
				At: row.At.UTC(), Source: api.ChangeSourceDeployment, Kind: kind, DeploymentID: data.DeploymentID,
				Summary: deploymentChangeSummary(state.AppChangeRow{Kind: kind, DeploymentID: data.DeploymentID}),
			})
			continue
		}
		format, ok := auditChangeSummaries[row.Kind]
		if !ok {
			continue
		}
		if _, dup := activityChangeSummaries[row.Kind]; dup && orgActivity {
			continue // org activity already lists it
		}
		out = append(out, api.AppChangeEvent{
			At: row.At.UTC(), Source: api.ChangeSourceActivity, Kind: row.Kind,
			Summary: fmt.Sprintf(format, auditChangeLabel(row.Kind, row.Data)),
		})
	}
	return out, nil
}

// auditChangeLabel picks the name an audit row's summary shows; formats
// ending in a bare %s get a leading space or nothing.
func auditChangeLabel(kind string, raw json.RawMessage) string {
	var data struct {
		Name      string   `json:"name"`
		Names     []string `json:"names"`
		From      string   `json:"from"`
		To        string   `json:"to"`
		WebhookID string   `json:"webhook_id"`
		Domain    string   `json:"domain"`
		Hostname  string   `json:"hostname"`
		Fields    []string `json:"fields"`
	}
	_ = json.Unmarshal(raw, &data)
	switch {
	case kind == "app.renamed":
		return data.From + " → " + data.To
	case strings.HasPrefix(kind, "app.webhook_"):
		return shortChangeID(data.WebhookID)
	case strings.HasPrefix(kind, "domain."):
		return cmp.Or(data.Domain, data.Hostname)
	case data.Name != "":
		return data.Name
	case len(data.Names) > 0:
		return strings.Join(data.Names, ", ")
	case len(data.Fields) > 0:
		return ": " + strings.Join(data.Fields, ", ")
	}
	return ""
}

func (s *server) activityChangeEvents(ctx context.Context, app state.App) ([]api.AppChangeEvent, error) {
	if app.OrgID == "" {
		return nil, nil // apps without an owning org have no org activity
	}
	orgID, err := uuid.Parse(app.OrgID)
	if err != nil {
		return nil, fmt.Errorf("parse org id: %w", err)
	}
	appID, err := uuid.Parse(app.ID)
	if err != nil {
		return nil, fmt.Errorf("parse app id: %w", err)
	}
	store, ok := s.store.(state.OrgActivityStore)
	if !ok {
		return nil, errors.New("store lacks org activity reads")
	}
	rows, err := store.ListOrgActivity(ctx, state.OrgActivityFilter{OrgID: orgID, AppID: &appID, Limit: changeTimelineSourceRows})
	if err != nil {
		return nil, err
	}
	var out []api.AppChangeEvent
	for _, row := range rows {
		format, ok := activityChangeSummaries[row.Kind]
		if !ok {
			continue
		}
		e := api.AppChangeEvent{
			At: row.OccurredAt.UTC(), Source: api.ChangeSourceActivity, Kind: row.Kind,
			Summary: fmt.Sprintf(format, row.ResourceLabel),
		}
		if row.DeploymentID != nil {
			e.DeploymentID = row.DeploymentID.String()
		}
		out = append(out, e)
	}
	return out, nil
}

// shortChangeID renders the first eight hex digits of an ID for summaries.
func shortChangeID(id string) string {
	id = strings.ReplaceAll(id, "-", "")
	if len(id) > 8 {
		return id[:8]
	}
	return id
}
