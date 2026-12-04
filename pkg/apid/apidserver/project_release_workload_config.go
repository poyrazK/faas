package apidserver

import (
	"cmp"
	"maps"
	"net/http"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/releasediff"
	"github.com/onebox-faas/faas/pkg/state"
)

const projectReleaseWorkloadConfigMaxKeys = 20

type projectReleaseWorkloadConfigReview struct {
	saved     api.ProjectReleaseWorkloadConfigSummary
	effective api.ProjectReleaseEffectiveConfigSummary
	events    []api.ProjectReleaseChangeEvent
	targets   []state.ProjectReleaseWorkloadConfigTarget
}

func (s *server) projectReleaseWorkloadConfig(r *http.Request, acct state.Account, project state.Project,
	history state.ProjectReleaseActivationEventStore, diff api.ProjectReleaseActivationDiff, before projectReleaseChangeKey, through time.Time,
	window *projectReleasePlainConfigWindow, includeSaved bool,
) projectReleaseWorkloadConfigReview {
	review := projectReleaseWorkloadConfigReview{
		saved:     api.ProjectReleaseWorkloadConfigSummary{Coverage: api.ProjectReleaseImpactUnavailable, Workloads: []api.ProjectReleaseWorkloadConfigDiff{}},
		effective: api.ProjectReleaseEffectiveConfigSummary{Coverage: api.ProjectReleaseImpactUnavailable, Workloads: []api.ProjectReleaseEffectiveConfigDiff{}},
	}
	reader, ok := s.store.(state.ConfigRevisionStore)
	if !ok {
		return review
	}
	ctx := r.Context()
	members, err := history.ProjectReleaseActivationMembers(ctx, acct.ID, project.ID, diff.Environment, diff.Activation.ID)
	if err != nil || members == nil {
		return review
	}
	apps, err := s.projectReleaseAppsForRead(r, acct, project, members, "GET /v1/apps/{slug}/config/revisions")
	if err != nil {
		return review
	}
	slices.SortFunc(apps, func(a, b state.App) int { return cmp.Compare(a.Slug, b.Slug) })
	var pins map[string]bool
	if pinReader, ok := s.store.(state.ProjectReleaseEffectiveConfigPinReader); ok && window != nil && len(apps) != 0 {
		deploymentIDs := make([]string, 0, len(apps))
		for _, app := range apps {
			deploymentIDs = append(deploymentIDs, members[app.ID])
		}
		pins, err = pinReader.ProjectReleasePinnedDeploymentInputs(ctx, acct.ID, project.ID, deploymentIDs)
		if err != nil {
			logCustomerFailure(s.log, "read deployment input pins for effective config comparison", err)
			pins = nil
		}
	}
	if sealedReader, ok := s.store.(state.ProjectEnvironmentSealedPresenceReader); ok && len(pins) != 0 {
		sealed, err := sealedReader.ProjectEnvironmentSealedPresence(ctx, window.environment, diff.Activation.RecordedAt, through)
		if err != nil {
			logCustomerFailure(s.log, "read sealed key presence for effective config comparison", err)
		} else {
			window.sealed = sealed
		}
	}
	groupReader, _ := s.store.(state.SecretGroupReleasePresenceReader)
	intentReader, _ := s.store.(state.ProjectReleaseSecretIntentReader)
	savedComplete, effectiveComplete, effectiveAvailable := 0, 0, 0
	for _, app := range apps {
		identity := api.ProjectReleaseWorkloadConfigDiff{AppID: app.ID, AppSlug: app.Slug,
			Coverage: api.ProjectReleaseImpactUnavailable, Changes: []api.ProjectReleaseEnvironmentConfigChange{}}
		effective := api.ProjectReleaseEffectiveConfigDiff{AppID: app.ID, AppSlug: app.Slug,
			Coverage: api.ProjectReleaseImpactUnavailable, Keys: []api.ProjectReleaseEffectiveConfigKey{}}
		review.effective.Workloads = append(review.effective.Workloads, effective)
		if includeSaved {
			review.saved.Workloads = append(review.saved.Workloads, identity)
		}
		deploymentID := members[app.ID]
		pinned, verified := pins[deploymentID]
		compareEffective := verified && !pinned && app.PreviewOfSlug == ""
		if !includeSaved && !compareEffective {
			continue
		}
		// Use the captured deployment's lane. In production the current graph
		// can occupy a different lane from the pinned activation.
		deployment, err := s.store.DeploymentByID(ctx, deploymentID)
		if err != nil || deployment.AppID != app.ID {
			continue
		}
		identity.Scope = deploymentScope(deployment.Scope)
		if identity.Scope != diff.Environment && (diff.Environment != "production" || identity.Scope != api.DefaultEnvScope) {
			continue
		}
		if includeSaved {
			review.saved.Workloads[len(review.saved.Workloads)-1] = identity
		}
		revisions, err := reader.ListConfigRevisions(ctx, app.ID, identity.Scope, api.ConfigRevisionsListMax)
		if err != nil {
			continue
		}
		if compareEffective {
			old, _ := releasediff.ConfigAt(revisions, diff.Activation.RecordedAt)
			current, _ := releasediff.ConfigAt(revisions, through)
			var groups state.ProjectEnvironmentSealedPresence
			if groupReader != nil {
				presence, err := groupReader.ReadSecretGroupReleasePresence(ctx, window.environment, app.ID, identity.Scope)
				if err != nil {
					logCustomerFailure(s.log, "read secret group presence for effective config comparison", err)
				} else if !presence.KnownFrom.IsZero() {
					groups = state.ProjectEnvironmentSealedPresence{
						Before: presence.Keys, After: presence.Keys,
						BeforeKnown: !diff.Activation.RecordedAt.Before(presence.KnownFrom),
						AfterKnown:  !through.Before(presence.KnownFrom),
					}
				}
			}
			// Scoped secret references use the catalog slug. The reserved
			// default storage lane has no catalog entry or scoped intent.
			var intent projectReleaseSecretIntentWindow
			if identity.Scope == api.DefaultEnvScope {
				intent.beforeKnown, intent.afterKnown = true, true
			} else if intentReader != nil {
				presence, err := intentReader.ReadProjectReleaseSecretIntent(ctx, window.environment, app.ID)
				if err != nil {
					logCustomerFailure(s.log, "read secret intent for effective config comparison", err)
				} else if !presence.KnownFrom.IsZero() {
					intent = projectReleaseSecretIntentWindow{
						ProjectReleaseSecretIntent: presence,
						beforeKnown:                !diff.Activation.RecordedAt.Before(presence.KnownFrom),
						afterKnown:                 !through.Before(presence.KnownFrom),
					}
				}
			}
			effective = compareReleaseEffectiveConfig(effective, window, old, current, deployment.OverrideEnvSecrets, groups, intent)
			review.effective.Workloads[len(review.effective.Workloads)-1] = effective
			if effective.Coverage == api.ProjectReleaseImpactComplete {
				effectiveComplete++
			}
			if effective.Coverage != api.ProjectReleaseImpactUnavailable {
				effectiveAvailable++
			}
		}
		if includeSaved {
			net, rows, keys := compareWorkloadConfigWindow(identity, revisions, diff.Activation.RecordedAt, through, before)
			review.saved.Workloads[len(review.saved.Workloads)-1] = net
			if len(keys) > 0 {
				review.targets = append(review.targets, state.ProjectReleaseWorkloadConfigTarget{
					AppID: app.ID, AppSlug: app.Slug, DeploymentID: deployment.ID,
					Keys: keys[:min(len(keys), projectReleaseWorkloadConfigMaxKeys)], KeyCount: len(keys),
				})
			}
			if net.Coverage == api.ProjectReleaseImpactComplete {
				savedComplete++
			}
			review.events = append(review.events, rows...)
			slices.SortFunc(review.events, func(a, b api.ProjectReleaseChangeEvent) int {
				return compareReleaseChangeKeys(releaseChangeKey(b), releaseChangeKey(a))
			})
			review.events = review.events[:min(len(review.events), api.ProjectActivationInterveningPageSize+1)]
		}
	}
	switch {
	case savedComplete == len(members):
		review.saved.Coverage = api.ProjectReleaseImpactComplete
	case slices.ContainsFunc(review.saved.Workloads, func(workload api.ProjectReleaseWorkloadConfigDiff) bool {
		return workload.ToRevision != 0
	}):
		review.saved.Coverage = api.ProjectReleaseImpactPartial
	}
	switch {
	case effectiveComplete == len(members):
		review.effective.Coverage = api.ProjectReleaseImpactComplete
	case effectiveAvailable > 0:
		review.effective.Coverage = api.ProjectReleaseImpactPartial
	}
	return review
}

func (s *server) observeProjectReleaseWorkloadConfig(r *http.Request, acct state.Account, project state.Project,
	diff api.ProjectReleaseActivationDiff, targets []state.ProjectReleaseWorkloadConfigTarget,
) *api.ProjectReleaseWorkloadConfigAdoption {
	if len(targets) == 0 {
		return nil
	}
	reader, ok := s.store.(state.ProjectReleaseWorkloadConfigAdoptionReader)
	if ok {
		observation, err := reader.ProjectReleaseWorkloadConfigAdoption(r.Context(), acct.ID, project.ID, diff.Environment, diff.Activation.ReleaseID, targets)
		if err == nil {
			return &observation
		}
		logCustomerFailure(s.log, "read workload configuration adoption", err)
	}
	return &api.ProjectReleaseWorkloadConfigAdoption{
		Status: api.ProjectReleaseConfigAdoptionUnavailable, Workloads: []api.ProjectReleaseWorkloadConfigAdoptionCounts{},
	}
}

// Config revisions are newest first by revision number. Compare successive
// snapshots and retain the distinction between an edit and a captured baseline.
func compareWorkloadConfigWindow(identity api.ProjectReleaseWorkloadConfigDiff, revisions []state.ConfigRevision,
	after, through time.Time, before projectReleaseChangeKey,
) (api.ProjectReleaseWorkloadConfigDiff, []api.ProjectReleaseChangeEvent, []string) {
	old, _ := releasediff.ConfigAt(revisions, after)
	current, _ := releasediff.ConfigAt(revisions, through)
	net := compareWorkloadConfigRevisions(identity, old, current)
	net.Changes = net.Changes[:min(len(net.Changes), projectReleaseWorkloadConfigMaxKeys)]
	var events []api.ProjectReleaseChangeEvent
	editedKeys := map[string]struct{}{}
	partial := false
	for i := range revisions {
		revision := &revisions[i]
		if !revision.CreatedAt.After(after) || revision.CreatedAt.After(through) {
			continue
		}
		var prev *state.ConfigRevision
		if i+1 < len(revisions) && revisions[i+1].Revision == revision.Revision-1 && !revisions[i+1].CreatedAt.After(revision.CreatedAt) {
			prev = &revisions[i+1]
		}
		if revision.Source == state.ConfigSourceBaseline {
			partial = partial || prev == nil || !maps.Equal(prev.Variables, revision.Variables)
			continue
		}
		partial = partial || prev == nil
		change := compareWorkloadConfigRevisions(identity, prev, revision)
		if change.ChangeCount == 0 && (prev != nil || !recordsPlainWorkloadConfig(revision.Source)) {
			continue
		}
		for _, key := range change.Changes {
			editedKeys[key.Key] = struct{}{}
		}
		change.Changes = change.Changes[:min(len(change.Changes), projectReleaseWorkloadConfigMaxKeys)]
		row := api.ProjectReleaseChangeEvent{ID: revision.ID, Kind: api.ProjectReleaseChangeWorkloadConfig, RecordedAt: revision.CreatedAt.UTC(), WorkloadConfig: &change}
		if before.At.IsZero() || compareReleaseChangeKeys(releaseChangeKey(row), before) < 0 {
			events = append(events, row)
		}
	}
	if partial && net.Coverage == api.ProjectReleaseImpactComplete {
		net.Coverage = api.ProjectReleaseImpactPartial
	}
	return net, events, slices.Sorted(maps.Keys(editedKeys))
}

func recordsPlainWorkloadConfig(source string) bool {
	switch source {
	case state.ConfigSourceEnvSet, state.ConfigSourceEnvDelete, state.ConfigSourceEnvBatch, state.ConfigSourceRollback, state.ConfigSourceGuardRestore:
		return true
	default:
		return false
	}
}

func compareWorkloadConfigRevisions(diff api.ProjectReleaseWorkloadConfigDiff, from, to *state.ConfigRevision) api.ProjectReleaseWorkloadConfigDiff {
	if to != nil {
		diff.ToRevision = to.Revision
	}
	if from == nil || to == nil {
		return diff
	}
	diff.FromRevision = from.Revision
	diff.Coverage = api.ProjectReleaseImpactComplete
	diff.Changes = api.ComparePlainVariableKeys(from.Variables, to.Variables)
	diff.ChangeCount = len(diff.Changes)
	return diff
}
