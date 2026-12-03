package apidserver

import (
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) loadProjectReleaseConfigEvidence(r *http.Request, acct state.Account, project state.Project,
	diff *api.ProjectReleaseActivationDiff, fromTime, toTime time.Time, includeNet, includePage bool, before int64) *projectReleasePlainConfigWindow {
	if includeNet {
		diff.EnvironmentConfig = &api.ProjectReleaseEnvironmentConfigDiff{
			Coverage: api.ProjectReleaseImpactUnavailable,
			Changes:  []api.ProjectReleaseEnvironmentConfigChange{},
		}
	}
	var page *api.ProjectReleaseConfigPublicationPage
	if includePage {
		page = &api.ProjectReleaseConfigPublicationPage{
			Coverage: api.ProjectReleaseImpactUnavailable,
			Items:    []api.ProjectReleaseConfigPublication{},
		}
		diff.ImpactTimeline.ConfigPublications = page
	}
	reader, ok := s.store.(state.ProjectEnvironmentConfigReleaseHistoryReader)
	if !ok {
		return nil
	}
	ctx := r.Context()
	env, err := s.store.ProjectEnvironmentBySlug(ctx, acct.ID, project.ID, diff.Environment)
	if err != nil {
		logCustomerFailure(s.log, "read environment for release configuration", err)
		return nil
	}
	baseline, err := reader.ProjectEnvironmentConfigAt(ctx, env, fromTime)
	if err != nil {
		logCustomerFailure(s.log, "read configuration at release diff baseline", err)
		return nil
	}
	target, err := reader.ProjectEnvironmentConfigAt(ctx, env, toTime)
	if err != nil {
		logCustomerFailure(s.log, "read configuration at release diff target", err)
		return nil
	}
	if target.Version < baseline.Version {
		return nil
	}
	var window *projectReleasePlainConfigWindow
	if net := diff.EnvironmentConfig; net != nil {
		net.Baseline, net.Target = projectReleaseConfigVersion(baseline), projectReleaseConfigVersion(target)
		before, beforeErr := api.ProjectEnvironmentConfigEnv(baseline.Values)
		after, afterErr := api.ProjectEnvironmentConfigEnv(target.Values)
		if beforeErr == nil && afterErr == nil {
			net.Coverage = api.ProjectReleaseImpactComplete
			net.Changes = api.ComparePlainVariableKeys(before, after)
			window = &projectReleasePlainConfigWindow{before: before, after: after, changes: net.Changes, environment: env}
		}
	}
	if page == nil {
		return window
	}
	through := target.Version
	if before > 0 {
		through = min(through, before-1)
	}
	if through <= baseline.Version {
		page.Coverage = api.ProjectReleaseImpactComplete
		return window
	}
	versions, err := reader.ProjectEnvironmentConfigReleaseVersions(ctx, env, baseline.Version, through, api.ProjectActivationInterveningPageSize+1)
	if err != nil {
		logCustomerFailure(s.log, "read configuration publications for activation interval", err)
		return window
	}
	fillProjectReleaseConfigPage(page, baseline, versions, through, fromTime, toTime)
	return window
}

func fillProjectReleaseConfigPage(page *api.ProjectReleaseConfigPublicationPage, baseline state.ProjectEnvironmentConfig, versions []state.ProjectEnvironmentConfig, through int64, fromTime, toTime time.Time) {
	page.Coverage = api.ProjectReleaseImpactComplete
	limit := min(len(versions), api.ProjectActivationInterveningPageSize)
	if len(versions) > limit {
		page.NextBefore = versions[limit-1].Version
	}
	expected := through
	for i, version := range versions[:limit] {
		if version.Version != expected {
			page.Coverage = api.ProjectReleaseImpactPartial
		}
		expected = version.Version - 1
		if !version.CreatedAt.After(fromTime) || version.CreatedAt.After(toTime) {
			page.Coverage = api.ProjectReleaseImpactPartial
			continue
		}
		previous := baseline
		if i+1 < len(versions) {
			previous = versions[i+1]
		}
		item := api.ProjectReleaseConfigPublication{
			Version: version.Version, PublishedAt: version.CreatedAt.UTC(),
			Coverage: api.ProjectReleaseImpactUnavailable, Changes: []api.ProjectReleaseEnvironmentConfigChange{},
		}
		if previous.Version+1 == version.Version && !previous.CreatedAt.After(version.CreatedAt) {
			item.Changes, item.Coverage = api.CompareProjectReleaseConfigEnv(previous.Values, version.Values)
		}
		if item.Coverage != api.ProjectReleaseImpactComplete {
			page.Coverage = api.ProjectReleaseImpactPartial
		}
		page.Items = append(page.Items, item)
	}
	if page.NextBefore == 0 && expected > baseline.Version {
		page.Coverage = api.ProjectReleaseImpactPartial
	}
}

func projectReleaseConfigVersion(config state.ProjectEnvironmentConfig) *api.ProjectReleaseConfigVersion {
	ref := &api.ProjectReleaseConfigVersion{Version: config.Version}
	if !config.CreatedAt.IsZero() {
		at := config.CreatedAt.UTC()
		ref.PublishedAt = &at
	}
	return ref
}
