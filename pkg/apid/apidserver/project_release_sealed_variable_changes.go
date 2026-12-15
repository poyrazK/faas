package apidserver

import (
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/cursor"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) projectReleaseSealedVariableSummary(r *http.Request, acct state.Account, project state.Project, diff api.ProjectReleaseActivationDiff, through time.Time) *api.ProjectReleaseSealedVariableSummary {
	unavailable := &api.ProjectReleaseSealedVariableSummary{
		Coverage: api.ProjectReleaseImpactUnavailable,
		Items:    []api.ProjectReleaseSealedVariableActivity{},
	}
	reader, ok := s.store.(state.ProjectEnvironmentSecretReleaseSummaryReader)
	if !ok {
		return unavailable
	}
	ctx := r.Context()
	env, err := s.store.ProjectEnvironmentBySlug(ctx, acct.ID, project.ID, diff.Environment)
	if err != nil {
		logCustomerFailure(s.log, "read environment for sealed variable summary", err)
		return unavailable
	}
	summary, err := reader.ProjectEnvironmentSecretReleaseSummary(ctx, env, diff.Activation.RecordedAt, through)
	if err != nil {
		logCustomerFailure(s.log, "read sealed variable summary", err)
		return unavailable
	}
	return &summary
}

func (s *server) projectReleaseSealedVariableChanges(r *http.Request, acct state.Account, project state.Project, diff api.ProjectReleaseActivationDiff, before cursor.Key, through time.Time) *api.ProjectReleaseSealedVariableChangePage {
	page := &api.ProjectReleaseSealedVariableChangePage{
		Coverage: api.ProjectReleaseImpactUnavailable,
		Items:    []api.ProjectReleaseSealedVariableChange{},
	}
	reader, ok := s.store.(state.ProjectEnvironmentSecretReleaseHistoryReader)
	if !ok {
		return page
	}
	ctx := r.Context()
	env, err := s.store.ProjectEnvironmentBySlug(ctx, acct.ID, project.ID, diff.Environment)
	if err != nil {
		logCustomerFailure(s.log, "read environment for sealed variable review", err)
		return page
	}

	baseline := projectReleaseChangeBaseline(diff).RecordedAt
	startedAt, rows, err := reader.ListProjectEnvironmentSecretChanges(ctx, env, baseline, through, before, api.ProjectActivationInterveningPageSize+1)
	if err != nil {
		logCustomerFailure(s.log, "read sealed variable changes", err)
		return page
	}
	page.Coverage = api.ProjectReleaseImpactComplete
	page.RecordingStartedAt = &startedAt
	if baseline.Before(startedAt) {
		page.Coverage = api.ProjectReleaseImpactPartial
	}
	limit := min(len(rows), api.ProjectActivationInterveningPageSize)
	page.Items = append(page.Items, rows[:limit]...)
	if len(rows) > limit {
		tail := page.Items[limit-1]
		page.NextBefore = cursor.Encode(cursor.Key{CreatedAt: tail.RecordedAt, ID: tail.ID})
	}
	return page
}
