package apidserver

import (
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/flags"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) loadProjectReleaseFlagEvidence(r *http.Request, acct state.Account, project state.Project,
	diff *api.ProjectReleaseActivationDiff, fromTime, toTime time.Time, includePublications bool, before int64) {
	// This uses the same project read action and feature gate as flag history.
	if !s.platformFlagFor(platformflags.CustomerFlags, flagSubject(r, acct)) {
		return
	}
	ctx := r.Context()
	diff.FeatureFlags = newProjectReleaseFlagDiff()
	if includePublications && diff.ImpactTimeline != nil {
		diff.ImpactTimeline.FlagPublications = &api.ProjectReleaseFlagPublicationPage{
			Coverage: api.ProjectReleaseImpactUnavailable,
			Items:    make([]api.ProjectReleaseFlagPublication, 0),
		}
	}
	reader, ok := s.store.(state.FeatureFlagReleaseHistoryReader)
	if !ok {
		return
	}
	env, err := s.store.ProjectEnvironmentBySlug(ctx, acct.ID, project.ID, diff.Environment)
	if err != nil {
		logCustomerFailure(s.log, "read environment for project release flags", err)
		return
	}
	scope := state.FeatureFlagScope{AccountID: acct.ID, ProjectID: project.ID, EnvironmentID: env.ID}
	baseline, baseErr := reader.FeatureFlagVersionAt(ctx, scope, fromTime)
	target, targetErr := reader.FeatureFlagVersionAt(ctx, scope, toTime)
	if baseErr == nil {
		diff.FeatureFlags.Baseline = projectFlagVersionEvidence(baseline)
	} else {
		logCustomerFailure(s.log, "read flag version at release diff baseline", baseErr)
	}
	if targetErr == nil {
		diff.FeatureFlags.Target = projectFlagVersionEvidence(target)
	} else {
		logCustomerFailure(s.log, "read flag version at release diff target", targetErr)
	}
	if baseErr != nil || targetErr != nil || target.Version < baseline.Version {
		return
	}

	flags.CompareReleasedFlags(&baseline.Config, &target.Config, diff.FeatureFlags)
	if diff.ImpactTimeline == nil || diff.ImpactTimeline.FlagPublications == nil {
		return
	}
	page := diff.ImpactTimeline.FlagPublications
	through := target.Version
	if before > 0 {
		through = min(through, before-1)
	}
	if through <= baseline.Version {
		page.Coverage = api.ProjectReleaseImpactComplete
		return
	}
	versions, err := reader.FeatureFlagReleaseVersions(ctx, scope, baseline.Version, through, api.ProjectActivationInterveningPageSize+1)
	if err != nil {
		logCustomerFailure(s.log, "read flag publications for activation interval", err)
		return
	}
	fillProjectFlagPublicationPage(page, baseline, versions, through, fromTime, toTime)
}

func fillProjectFlagPublicationPage(page *api.ProjectReleaseFlagPublicationPage, baseline state.FeatureFlagVersion, versions []state.FeatureFlagVersion, through int64, fromTime, toTime time.Time) {
	page.Coverage = api.ProjectReleaseImpactComplete
	limit := min(len(versions), api.ProjectActivationInterveningPageSize)
	if len(versions) > limit {
		page.NextBefore = versions[limit-1].Version
	}
	expected := through
	for i, event := range versions[:limit] {
		if event.Version != expected {
			page.Coverage = api.ProjectReleaseImpactPartial
		}
		expected = event.Version - 1
		if !event.CreatedAt.After(fromTime) || event.CreatedAt.After(toTime) {
			page.Coverage = api.ProjectReleaseImpactPartial
			continue
		}
		previous := baseline
		if i+1 < len(versions) {
			previous = versions[i+1]
		}
		delta := newProjectReleaseFlagDiff()
		delta.Target = projectFlagVersionEvidence(event)
		if previous.Version+1 == event.Version && !previous.CreatedAt.After(event.CreatedAt) {
			delta.Baseline = projectFlagVersionEvidence(previous)
			flags.CompareReleasedFlags(&previous.Config, &event.Config, delta)
		} else {
			page.Coverage = api.ProjectReleaseImpactPartial
		}
		page.Items = append(page.Items, api.ProjectReleaseFlagPublication{
			Version: event.Version, PublishedAt: event.CreatedAt.UTC(), RestoredFrom: event.RestoredFrom, Diff: *delta,
		})
	}
	if page.NextBefore == 0 && expected > baseline.Version {
		page.Coverage = api.ProjectReleaseImpactPartial
	}
}

func newProjectReleaseFlagDiff() *api.ReleaseDiffFeatureFlags {
	return &api.ReleaseDiffFeatureFlags{
		Status: api.ReleaseDiffFeatureFlagsUnavailable, Changes: []api.ReleaseDiffFeatureFlagChange{},
	}
}

func projectFlagVersionEvidence(v state.FeatureFlagVersion) api.ReleaseDiffFeatureFlagEvidence {
	evidence := api.ReleaseDiffFeatureFlagEvidence{Version: &v.Version}
	if !v.CreatedAt.IsZero() {
		evidence.CapturedAt = v.CreatedAt.UTC().Format(time.RFC3339Nano)
	}
	return evidence
}
