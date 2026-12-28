package apidserver

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/cursor"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/optional"
)

func parseProjectGatewayCursor(raw string) (cursor.Key, int64, error) {
	key, err := cursor.Decode(raw)
	if err != nil || key.IsZero() {
		return key, 0, err
	}
	id, err := strconv.ParseInt(key.ID, 10, 64)
	if err != nil || id <= 0 {
		return cursor.Key{}, 0, fmt.Errorf("invalid gateway history position")
	}
	return key, id, nil
}

func (s *server) projectReleaseGatewayEdits(r *http.Request, acct state.Account, project state.Project, diff api.ProjectReleaseActivationDiff, before cursor.Key, beforeID int64, through time.Time) *api.ProjectReleaseGatewayEditPage {
	page := &api.ProjectReleaseGatewayEditPage{
		Coverage: api.ProjectReleaseImpactUnavailable,
		Items:    make([]api.ProjectReleaseGatewayEdit, 0),
	}
	reader, ok := optional.As[state.ProjectReleaseGatewayEditReader](s.store)
	if !ok {
		return page
	}
	ctx := r.Context()
	env, err := s.store.ProjectEnvironmentBySlug(ctx, acct.ID, project.ID, diff.Environment)
	if err != nil {
		logCustomerFailure(s.log, "read environment for gateway edit review", err)
		return page
	}
	apps, err := s.projectGatewayPolicyApps(r, acct, project, nil)
	if err != nil {
		logCustomerFailure(s.log, "read workloads for gateway edit review", err)
		return page
	}
	slugs := make(map[string]string, len(apps))
	ids := make([]string, 0, len(apps))
	for _, app := range apps {
		ids = append(ids, app.ID)
		slugs[app.ID] = app.Slug
	}
	q := state.ProjectReleaseGatewayEditQuery{
		AccountID: acct.ID, ProjectID: project.ID, EnvironmentID: env.ID, AppIDs: ids,
		Baseline: projectReleaseChangeBaseline(diff), Target: diff.Activation, Through: through, BeforeAt: before.CreatedAt, BeforeID: beforeID,
	}
	history, err := reader.ListProjectReleaseGatewayEdits(ctx, q)
	if err != nil {
		logCustomerFailure(s.log, "read gateway edits for activation interval", err)
		return page
	}
	page.Coverage = history.Coverage
	fillProjectGatewayEditPage(page, history.Edits, slugs, diff, time.Now().UTC())
	visibleEdits := history.Edits[:len(page.Items)]
	s.loadGatewayEditBatches(ctx, acct.ID, page, visibleEdits)
	s.loadProjectGatewayRollout(ctx, page.Items, visibleEdits)
	return page
}

func (s *server) projectGatewayPolicyApps(r *http.Request, acct state.Account, project state.Project, members map[string]string) ([]state.App, error) {
	return s.projectReleaseAppsForRead(r, acct, project, members, "GET /v1/apps/{slug}/edge-rules")
}

func (s *server) projectReleaseAppsForRead(r *http.Request, acct state.Account, project state.Project, members map[string]string, route string) ([]state.App, error) {
	ctx := r.Context()
	apps, err := s.store.AppsForProject(ctx, acct.ID, project.ID)
	if err != nil {
		return nil, err
	}
	actor := actorAccount(r, acct)
	var authorized []state.App
	for _, app := range apps {
		if app.AccountID != acct.ID || app.ProjectID != project.ID || app.DeletedAt != nil || app.Status == state.AppDeleted {
			continue
		}
		if _, member := members[app.ID]; members != nil && !member {
			continue
		}
		request := r.Clone(ctx)
		request.SetPathValue("slug", app.Slug)
		if _, problem := appaccess.AuthorizeRoute(request, s.store, loadOrgAuditFrom(s.audit), actor, app, route); problem == nil {
			authorized = append(authorized, app)
		}
	}
	return authorized, nil
}

func (s *server) loadProjectGatewayRollout(ctx context.Context, items []api.ProjectReleaseGatewayEdit, edits []state.EdgeRuleChange) {
	if len(items) == 0 {
		return
	}
	unavailable := &api.ProjectReleaseGatewayRollout{Status: api.ProjectReleaseGatewayRolloutUnavailable}
	for i := range items {
		items[i].Rollout = unavailable
	}
	reader, ok := optional.As[interface {
		ListServingGatewayControlPlaneStates(context.Context) ([]state.ServingGatewayControlPlaneState, error)
	}](s.store)
	if !ok {
		return
	}
	gateways, err := reader.ListServingGatewayControlPlaneStates(ctx)
	if err != nil {
		logCustomerFailure(s.log, "read gateway rollout for release history", err)
		return
	}
	if len(gateways) == 0 {
		return
	}
	now := gateways[0].DatabaseNow.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	for i, edit := range edits {
		counts := summarizeRuntimePolicyComponent("app", edit.ID, gateways, now,
			func(g state.ServingGatewayControlPlaneState) int64 { return g.LastEdgeRuleChangeID },
			func(g state.ServingGatewayControlPlaneState) time.Time { return g.EdgeRulesObservedAt })
		items[i].Rollout = &api.ProjectReleaseGatewayRollout{
			Status:     api.ProjectReleaseGatewayRolloutObserved,
			ObservedAt: &now,
			Serving:    counts.ServingGateways,
			CaughtUp:   counts.AppliedGateways,
			Behind:     counts.PendingGateways - counts.StaleGateways,
			Unknown:    counts.StaleGateways,
		}
	}
}

func fillProjectGatewayEditPage(page *api.ProjectReleaseGatewayEditPage, edits []state.EdgeRuleChange, slugs map[string]string, diff api.ProjectReleaseActivationDiff, now time.Time) {
	if page.Coverage == api.ProjectReleaseImpactComplete &&
		(diff.ImpactTimeline.BaselineMembership != api.ProjectReleaseImpactComplete || diff.Membership != api.ProjectActivationMembershipComplete) {
		page.Coverage = api.ProjectReleaseImpactPartial
	}
	if cutoff := now.Add(-state.EdgeRuleChangeLogRetention); projectReleaseChangeBaseline(diff).RecordedAt.Before(cutoff) {
		page.RetentionCutoff = &cutoff
		if page.Coverage == api.ProjectReleaseImpactComplete {
			page.Coverage = api.ProjectReleaseImpactPartial
		}
	}
	limit := min(len(edits), api.ProjectActivationInterveningPageSize)
	for _, edit := range edits[:limit] {
		page.Items = append(page.Items, api.ProjectReleaseGatewayEdit{
			ID: strconv.FormatInt(edit.ID, 10), AppID: edit.AppID, AppSlug: slugs[edit.AppID], RuleID: edit.RuleID,
			Operation: edit.Operation, RecordedAt: edit.CreatedAt.UTC(),
		})
	}
	if len(edits) > limit {
		tail := page.Items[len(page.Items)-1]
		page.NextBefore = cursor.Encode(cursor.Key{CreatedAt: tail.RecordedAt, ID: tail.ID})
	}
}
