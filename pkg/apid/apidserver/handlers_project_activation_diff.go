package apidserver

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/cursor"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) projectActivationReadContext(w http.ResponseWriter, r *http.Request, acct state.Account) (state.Project, state.ProjectReleaseActivationEventStore, bool) {
	if p, ok := principalFrom(r); ok && p.Key != nil && p.Key.AppID != "" {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden,
			"Project access required", "reading activation history requires access to the project"))
		return state.Project{}, nil, false
	}
	project, _, ok := s.projectReleaseReadContext(w, r, acct)
	if !ok {
		return state.Project{}, nil, false
	}
	history, ok := s.store.(state.ProjectReleaseActivationEventStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("project activation history is unavailable"))
	}
	return project, history, ok
}

func (s *server) listProjectReleaseActivations(w http.ResponseWriter, r *http.Request, acct state.Account) {
	project, history, ok := s.projectActivationReadContext(w, r, acct)
	if !ok {
		return
	}
	limit, ok := parseProjectReleasePageLimit(w, r)
	if !ok {
		return
	}
	at, id, ok := parseProjectEnvironmentPromotionHistoryCursor(w, r)
	if !ok {
		return
	}
	if id != "" {
		id = uuid.MustParse(id).String()
	}
	rows, err := history.ListProjectReleaseActivationEvents(r.Context(), acct.ID, project.ID, r.PathValue("environment"),
		cursor.Key{CreatedAt: at, ID: id}, limit+1)
	if err != nil {
		logCustomerFailure(s.log, "list project activation events", err)
		s.writeProjectReleaseReadError(w, err)
		return
	}
	page := api.ProjectReleaseActivationPage{Items: rows}
	if len(rows) > limit {
		tail := rows[limit-1]
		page.NextBefore = cursor.Encode(cursor.Key{CreatedAt: tail.RecordedAt, ID: tail.ID})
		page.Items = rows[:limit]
	}
	writeJSON(w, http.StatusOK, page)
}

func (s *server) getProjectReleaseActivationDiff(w http.ResponseWriter, r *http.Request, acct state.Account) {
	project, history, ok := s.projectActivationReadContext(w, r, acct)
	if !ok {
		return
	}
	id, err := uuid.Parse(r.PathValue("activation"))
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("activation must be a UUID"))
		return
	}
	environment := r.PathValue("environment")
	against := strings.TrimSpace(r.URL.Query().Get("against_activation"))
	rawBefore := strings.TrimSpace(r.URL.Query().Get("intervening_before"))
	impact := strings.TrimSpace(r.URL.Query().Get("impact"))
	if impact != "" && impact != "true" && impact != "false" {
		api.WriteProblem(w, api.ErrValidation("impact must be true or false"))
		return
	}
	impactTimeline := strings.TrimSpace(r.URL.Query().Get("impact_timeline"))
	if impactTimeline != "" && impactTimeline != "true" && impactTimeline != "false" {
		api.WriteProblem(w, api.ErrValidation("impact_timeline must be true or false"))
		return
	}
	if impactTimeline == "true" && against == "" {
		api.WriteProblem(w, api.ErrValidation("impact_timeline requires against_activation"))
		return
	}
	var flagBefore int64
	if raw := strings.TrimSpace(r.URL.Query().Get("flag_before")); raw != "" {
		flagBefore, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || flagBefore <= 0 {
			api.WriteProblem(w, api.ErrValidation("flag_before must be a positive flag version"))
			return
		}
		if impactTimeline != "true" || rawBefore != "" {
			api.WriteProblem(w, api.ErrValidation("flag_before requires impact_timeline and cannot be combined with intervening_before"))
			return
		}
	}
	gatewayBefore, gatewayBeforeID, err := parseProjectGatewayCursor(strings.TrimSpace(r.URL.Query().Get("gateway_before")))
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("gateway_before must be an opaque cursor returned as gateway_edits.next_before"))
		return
	}
	if !gatewayBefore.IsZero() && (impactTimeline != "true" || rawBefore != "" || flagBefore > 0) {
		api.WriteProblem(w, api.ErrValidation("gateway_before requires impact_timeline and cannot be combined with another cursor"))
		return
	}
	var configBefore int64
	if raw := strings.TrimSpace(r.URL.Query().Get("config_before")); raw != "" {
		configBefore, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || configBefore <= 0 {
			api.WriteProblem(w, api.ErrValidation("config_before must be a positive configuration version"))
			return
		}
		if impactTimeline != "true" || rawBefore != "" || flagBefore > 0 || !gatewayBefore.IsZero() {
			api.WriteProblem(w, api.ErrValidation("config_before requires impact_timeline and cannot be combined with another cursor"))
			return
		}
	}
	sealedBefore, err := parseProjectActivationHistoryCursor(strings.TrimSpace(r.URL.Query().Get("sealed_before")))
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("sealed_before must be an opaque cursor returned as sealed_variable_changes.next_before"))
		return
	}
	if !sealedBefore.IsZero() && (impactTimeline != "true" || rawBefore != "" || flagBefore > 0 || !gatewayBefore.IsZero() || configBefore > 0) {
		api.WriteProblem(w, api.ErrValidation("sealed_before requires impact_timeline and cannot be combined with another cursor"))
		return
	}
	changeTimeline, changeKind, rawChangeBefore, err := readProjectReleaseChangeOptions(r.URL.Query())
	if err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	since := strings.TrimSpace(r.URL.Query().Get("since_activation"))
	rawThrough := strings.TrimSpace(r.URL.Query().Get("change_through"))
	if since != "" && since != "true" && since != "false" || since != "true" && rawThrough != "" {
		api.WriteProblem(w, api.ErrValidation("since_activation must be true or false and change_through requires since_activation"))
		return
	}
	if since == "true" {
		if !changeTimeline || against != "" || impact == "true" || impactTimeline == "true" || rawBefore != "" ||
			flagBefore != 0 || configBefore != 0 || !gatewayBefore.IsZero() || !sealedBefore.IsZero() {
			api.WriteProblem(w, api.ErrValidation("since_activation requires change_timeline and uses a single activation"))
			return
		}
		s.getProjectChangesSinceActivation(w, r, acct, project, history, environment, id.String(), changeKind, rawThrough, rawChangeBefore)
		return
	}
	if changeKind == api.ProjectReleaseChangeWorkloadConfig {
		api.WriteProblem(w, api.ErrValidation("workload_config requires since_activation"))
		return
	}
	if changeTimeline && (against == "" || rawBefore != "" || flagBefore != 0 || configBefore != 0 || !gatewayBefore.IsZero() || !sealedBefore.IsZero()) {
		api.WriteProblem(w, api.ErrValidation("change_timeline requires against_activation and cannot be combined with a source cursor"))
		return
	}
	var changeScope projectReleaseChangeCursor
	var changeBefore projectReleaseChangeKey
	var diff api.ProjectReleaseActivationDiff
	if against == "" {
		if rawBefore != "" {
			api.WriteProblem(w, api.ErrValidation("intervening_before requires against_activation"))
			return
		}
		diff, err = history.ProjectReleaseActivationDiff(r.Context(), acct.ID, project.ID, environment, id.String())
	} else {
		baseline, parseErr := uuid.Parse(against)
		if parseErr != nil {
			api.WriteProblem(w, api.ErrValidation("against_activation must be a UUID"))
			return
		}
		before, parseErr := parseProjectActivationHistoryCursor(rawBefore)
		if parseErr != nil {
			api.WriteProblem(w, api.ErrValidation("intervening_before must be an opaque cursor returned as intervening.next_before"))
			return
		}
		if changeTimeline {
			changeScope = projectReleaseChangeCursor{
				Version: 1, Project: project.ID, Environment: environment,
				Baseline: baseline.String(), Target: id.String(), Filter: changeKind,
			}
			changeBefore, parseErr = decodeProjectReleaseChangeCursor(rawChangeBefore, changeScope)
			if parseErr != nil {
				api.WriteProblem(w, api.ErrValidation(parseErr.Error()))
				return
			}
			before = changeBefore.beforeUUID(api.ProjectReleaseChangeActivation)
		}
		diff, err = history.CompareProjectReleaseActivations(r.Context(), acct.ID, project.ID, environment, id.String(), baseline.String(), before)
	}
	if errors.Is(err, state.ErrNotFound) {
		s.notFound(w, "no such activation for this project environment")
		return
	}
	if errors.Is(err, state.ErrInvalidArgument) {
		api.WriteProblem(w, api.ErrValidation("choose a baseline activation earlier than the target activation"))
		return
	}
	if err != nil {
		logCustomerFailure(s.log, "read project activation diff", err)
		api.WriteProblem(w, api.ErrCapacity("could not read project activation diff"))
		return
	}
	diff.Project, diff.Environment = project.Slug, environment
	if impact == "true" {
		diff.Impact = s.projectReleaseImpact(r, acct, project, diff)
	}
	if changeTimeline {
		if !changeBefore.At.IsZero() && (changeBefore.At.Before(diff.AgainstActivation.RecordedAt) || changeBefore.At.After(diff.Activation.RecordedAt)) {
			api.WriteProblem(w, api.ErrValidation("change_before is outside the selected activation interval"))
			return
		}
		diff.ChangeTimeline = s.projectReleaseChangeTimeline(r, acct, project, history, diff, changeScope, changeBefore, time.Time{}, nil)
		diff.Intervening = nil
		writeJSON(w, http.StatusOK, diff)
		return
	}
	includeActivations := flagBefore == 0 && gatewayBefore.IsZero() && configBefore == 0 && sealedBefore.IsZero()
	firstPage := rawBefore == "" && includeActivations
	if impactTimeline == "true" {
		diff.ImpactTimeline = s.projectReleaseImpactTimeline(r, acct, project, history, diff, firstPage, includeActivations)
	}
	includeFlagPage := firstPage || flagBefore > 0
	if diff.AgainstActivation != nil && (impact == "true" || diff.ImpactTimeline != nil && includeFlagPage) {
		s.loadProjectReleaseFlagEvidence(r, acct, project, &diff, diff.AgainstActivation.RecordedAt, diff.Activation.RecordedAt, includeFlagPage, flagBefore)
	}
	if diff.ImpactTimeline != nil && (firstPage || !gatewayBefore.IsZero()) {
		diff.ImpactTimeline.GatewayEdits = s.projectReleaseGatewayEdits(r, acct, project, diff, gatewayBefore, gatewayBeforeID, diff.Activation.RecordedAt)
	}
	includeConfigPage := diff.ImpactTimeline != nil && (firstPage || configBefore > 0)
	includeNetConfig := impact == "true" || includeConfigPage && configBefore == 0
	if diff.AgainstActivation != nil && (includeNetConfig || includeConfigPage) {
		s.loadProjectReleaseConfigEvidence(r, acct, project, &diff, diff.AgainstActivation.RecordedAt, diff.Activation.RecordedAt, includeNetConfig, includeConfigPage, configBefore)
	}
	if diff.ImpactTimeline != nil && (firstPage || !sealedBefore.IsZero()) {
		// This route uses the same MFA, read scope and project action as
		// the project environment secret metadata listing.
		diff.ImpactTimeline.SealedVariableChanges = s.projectReleaseSealedVariableChanges(r, acct, project, diff, sealedBefore, diff.Activation.RecordedAt)
	}
	writeJSON(w, http.StatusOK, diff)
}

func parseProjectActivationHistoryCursor(raw string) (cursor.Key, error) {
	key, err := cursor.Decode(raw)
	if err != nil || key.IsZero() {
		return key, err
	}
	id, err := uuid.Parse(key.ID)
	if err != nil {
		return cursor.Key{}, err
	}
	key.ID = id.String()
	return key, nil
}
