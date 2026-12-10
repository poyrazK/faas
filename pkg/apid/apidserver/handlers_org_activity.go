package apidserver

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/authz"
	"github.com/onebox-faas/faas/pkg/cursor"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	orgActivityLimitDefault = 50
	orgActivityLimitMax     = 100
)

// listOrgActivity serves the organization-wide customer timeline. LoadOrg
// establishes membership and this handler pins every store query to that org.
func (s *server) listOrgActivity(w http.ResponseWriter, r *http.Request, _ state.Account) {
	if !s.requireOrgAction(w, r, authz.OrgActionView) {
		return
	}
	mem, ok := s.requireMembership(w, r)
	if !ok {
		return
	}
	activityStore, ok := s.store.(state.OrgActivityStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("organization activity is unavailable"))
		return
	}
	filter, limit, ok := parseOrgActivityQuery(w, r, mem.OrgID)
	if !ok {
		return
	}
	rows, err := activityStore.ListOrgActivity(r.Context(), filter)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not list organization activity"))
		return
	}
	writeOrgActivityPage(w, rows, limit)
}

func parseOrgActivityQuery(w http.ResponseWriter, r *http.Request, orgID string) (state.OrgActivityFilter, int, bool) {
	id, err := uuid.Parse(orgID)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("organization id is invalid"))
		return state.OrgActivityFilter{}, 0, false
	}
	filter := state.OrgActivityFilter{OrgID: id, KindPrefix: r.URL.Query().Get("kind_prefix")}
	limit, ok := parseOrgActivityLimit(w, r.URL.Query().Get("limit"))
	if !ok || !parseOrgActivityCursor(w, r.URL.Query().Get("before"), &filter) ||
		!parseOrgActivityActor(w, r.URL.Query().Get("actor_type"), &filter) ||
		!parseOrgActivityApp(w, r.URL.Query().Get("app_id"), &filter) {
		return state.OrgActivityFilter{}, 0, false
	}
	filter.Limit = limit + 1
	return filter, limit, true
}

func parseOrgActivityLimit(w http.ResponseWriter, raw string) (int, bool) {
	if raw == "" {
		return orgActivityLimitDefault, true
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit < 1 {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Invalid limit", "limit must be a positive integer"))
		return 0, false
	}
	if limit > orgActivityLimitMax {
		limit = orgActivityLimitMax
	}
	return limit, true
}

func parseOrgActivityCursor(w http.ResponseWriter, raw string, filter *state.OrgActivityFilter) bool {
	if raw == "" {
		return true
	}
	key, err := cursor.Decode(raw)
	id, idErr := strconv.ParseInt(key.ID, 10, 64)
	if err != nil || idErr != nil || id < 1 {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Invalid before", "before must be an opaque cursor returned as next_before"))
		return false
	}
	filter.Before = &state.OrgActivityCursor{OccurredAt: key.CreatedAt, ID: id}
	return true
}

func parseOrgActivityActor(w http.ResponseWriter, raw string, filter *state.OrgActivityFilter) bool {
	if raw == "" {
		return true
	}
	actor := state.OrgActivityActorType(raw)
	switch actor {
	case state.OrgActivityActorUser, state.OrgActivityActorAPIKey,
		state.OrgActivityActorGitHub, state.OrgActivityActorSystem, state.OrgActivityActorOperator:
		filter.ActorType = actor
		return true
	default:
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Invalid actor_type", "actor_type is not supported"))
		return false
	}
}

func parseOrgActivityApp(w http.ResponseWriter, raw string, filter *state.OrgActivityFilter) bool {
	if raw == "" {
		return true
	}
	id, err := uuid.Parse(raw)
	if err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Invalid app_id", "app_id must be a UUID"))
		return false
	}
	filter.AppID = &id
	return true
}

func writeOrgActivityPage(w http.ResponseWriter, rows []state.OrgActivity, limit int) {
	hasNext := len(rows) > limit
	if hasNext {
		rows = rows[:limit]
	}
	items := make([]api.OrgActivityResponse, 0, len(rows))
	for _, row := range rows {
		items = append(items, orgActivityResponse(row))
	}
	response := api.ListOrgActivityResponse{Items: items}
	if hasNext && len(rows) > 0 {
		last := rows[len(rows)-1]
		response.NextBefore = cursor.Encode(cursor.Key{CreatedAt: last.OccurredAt, ID: strconv.FormatInt(last.ID, 10)})
	}
	writeJSON(w, http.StatusOK, response)
}

func orgActivityResponse(row state.OrgActivity) api.OrgActivityResponse {
	response := api.OrgActivityResponse{
		ID: strconv.FormatInt(row.ID, 10), OccurredAt: row.OccurredAt.UTC().Format("2006-01-02T15:04:05.999999999Z07:00"),
		Kind: row.Kind, Summary: orgActivitySummary(row), Data: row.Data,
		Actor:    api.ActivityActorResponse{Type: string(row.ActorType), Label: row.ActorLabel},
		Resource: api.ActivityResourceResponse{Type: row.ResourceType, ID: row.ResourceID, Label: row.ResourceLabel},
	}
	if row.ActorAccountID != nil {
		response.Actor.AccountID = row.ActorAccountID.String()
	}
	if row.AppID != nil {
		response.AppID = row.AppID.String()
	}
	if row.ProjectID != nil {
		response.ProjectID = row.ProjectID.String()
	}
	if row.DeploymentID != nil {
		response.DeploymentID = row.DeploymentID.String()
	}
	return response
}

func orgActivitySummary(row state.OrgActivity) string {
	role := orgActivityDataString(row, "role")
	newRole := orgActivityDataString(row, "new_role")
	switch row.Kind {
	case "app.created":
		return fmt.Sprintf("%s created app %s", row.ActorLabel, row.ResourceLabel)
	case "app.deleted":
		return fmt.Sprintf("%s deleted app %s", row.ActorLabel, row.ResourceLabel)
	case "app.restored":
		return fmt.Sprintf("%s restored app %s", row.ActorLabel, row.ResourceLabel)
	case "app.config_updated":
		fields := orgActivityDataChangeFields(row)
		if len(fields) == 0 {
			return fmt.Sprintf("%s updated %s settings", row.ActorLabel, row.ResourceLabel)
		}
		return fmt.Sprintf("%s updated %s settings (%s)", row.ActorLabel, row.ResourceLabel, strings.Join(fields, ", "))
	case "deploy.requested":
		return fmt.Sprintf("%s requested a deployment of %s", row.ActorLabel, row.ResourceLabel)
	case "app.deployed":
		return fmt.Sprintf("%s deployed %s", row.ActorLabel, row.ResourceLabel)
	case "deploy.failed":
		return fmt.Sprintf("Deployment of %s failed (requested by %s)", row.ResourceLabel, row.ActorLabel)
	case "deploy.rejected":
		if reason := orgActivityDataString(row, "reason"); reason != "" {
			return fmt.Sprintf("%s was not deployed from %s: %s", row.ResourceLabel, row.ActorLabel, reason)
		}
		return fmt.Sprintf("%s was not deployed from %s", row.ResourceLabel, row.ActorLabel)
	case "deploy.cancelled":
		return fmt.Sprintf("%s cancelled deployment %s", row.ActorLabel, row.ResourceLabel)
	case "env.set":
		return fmt.Sprintf("%s changed %s", row.ActorLabel, row.ResourceLabel)
	case "env.deleted":
		return fmt.Sprintf("%s removed %s", row.ActorLabel, row.ResourceLabel)
	case "domain.added":
		return fmt.Sprintf("%s added", row.ResourceLabel)
	case "domain.removed":
		return fmt.Sprintf("%s removed", row.ResourceLabel)
	case "domain.tls_issued":
		return fmt.Sprintf("%s issued TLS certificate", row.ActorLabel)
	case "api_key.created":
		return fmt.Sprintf("%s created API key %s", row.ActorLabel, row.ResourceLabel)
	case "api_key.rotated":
		return fmt.Sprintf("%s rotated API key %s", row.ActorLabel, row.ResourceLabel)
	case "api_key.revoked":
		return fmt.Sprintf("%s revoked API key %s", row.ActorLabel, row.ResourceLabel)
	case "org.agent_policy.updated":
		return fmt.Sprintf("%s changed the agent policy", row.ActorLabel)
	case "org.invitation.created":
		return orgActivitySummaryWithRole(fmt.Sprintf("%s invited %s", row.ActorLabel, row.ResourceLabel), role)
	case "org.invitation.accepted":
		return orgActivitySummaryWithRole(fmt.Sprintf("%s accepted an invitation for %s", row.ActorLabel, row.ResourceLabel), role)
	case "org.invitation.revoked":
		return fmt.Sprintf("%s revoked the invitation for %s", row.ActorLabel, row.ResourceLabel)
	case "org.member.added":
		return orgActivitySummaryWithRole(fmt.Sprintf("%s joined the workspace", row.ResourceLabel), role)
	case "org.member.role_changed":
		return orgActivitySummaryWithRole(fmt.Sprintf("%s changed %s's role", row.ActorLabel, row.ResourceLabel), newRole)
	case "org.member.removed":
		summary := orgActivitySummaryWithRole(fmt.Sprintf("%s removed %s", row.ActorLabel, row.ResourceLabel), role)
		if n := orgActivityPausedIntegrations(row); n > 0 {
			summary += fmt.Sprintf("; paused %d alerts, log drains and webhooks they set up on company apps", n)
		}
		return summary
	case "org.ownership_transferred":
		return fmt.Sprintf("%s transferred ownership to %s", row.ActorLabel, row.ResourceLabel)
	case "org.owner.added":
		return fmt.Sprintf("%s made %s an owner", row.ActorLabel, row.ResourceLabel)
	case "deploy.rolled_back":
		return fmt.Sprintf("%s rolled back %s", row.ActorLabel, row.ResourceLabel)
	case "deploy.rollback_failed":
		return fmt.Sprintf("Rollback of %s failed (requested by %s)", row.ResourceLabel, row.ActorLabel)
	case "deploy.rollback_requested":
		return fmt.Sprintf("%s requested a rollback of %s", row.ActorLabel, row.ResourceLabel)
	case "release.freeze_created":
		return fmt.Sprintf("%s froze production releases of %s: %s", row.ActorLabel, row.ResourceLabel, orgActivityDataString(row, "reason"))
	case "release.freeze_lifted":
		return fmt.Sprintf("%s lifted the freeze on %s: %s", row.ActorLabel, row.ResourceLabel, orgActivityDataString(row, "reason"))
	case "release.freeze_overridden":
		return fmt.Sprintf("%s released %s through a freeze: %s", row.ActorLabel, row.ResourceLabel, orgActivityDataString(row, "reason"))
	default:
		return strings.TrimSpace(fmt.Sprintf("%s %s %s", row.ActorLabel, row.Kind, row.ResourceLabel))
	}
}

// orgActivityPausedIntegrations sums what a member's departure paused, as
// the removal recorded it.
func orgActivityPausedIntegrations(row state.OrgActivity) int64 {
	var data map[string]int64
	// "role" is not a count: Unmarshal skips it and still decodes the counts.
	_ = json.Unmarshal(row.Data, &data)
	var n int64
	for _, key := range []string{"paused_alert_rules", "cleared_alert_webhooks", "unbound_alert_channels", "paused_log_drains", "paused_webhooks"} {
		n += data[key]
	}
	return n
}

func orgActivityDataChangeFields(row state.OrgActivity) []string {
	var data map[string]json.RawMessage
	if err := json.Unmarshal(row.Data, &data); err != nil {
		return nil
	}
	var changes []struct {
		Field string `json:"field"`
	}
	if err := json.Unmarshal(data["changes"], &changes); err != nil {
		return nil
	}
	fields := make([]string, 0, len(changes))
	for _, change := range changes {
		if field := strings.TrimSpace(change.Field); field != "" {
			fields = append(fields, field)
		}
	}
	return fields
}

func orgActivityDataString(row state.OrgActivity, key string) string {
	var data map[string]json.RawMessage
	if err := json.Unmarshal(row.Data, &data); err != nil {
		return ""
	}
	var value string
	if err := json.Unmarshal(data[key], &value); err != nil {
		return ""
	}
	return strings.TrimSpace(value)
}

func orgActivitySummaryWithRole(summary, role string) string {
	if role == "" {
		return summary
	}
	return fmt.Sprintf("%s (%s)", summary, role)
}
