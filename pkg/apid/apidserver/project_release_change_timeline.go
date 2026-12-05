package apidserver

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/cursor"
	"github.com/onebox-faas/faas/pkg/flags"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) projectReleaseChangeTimeline(r *http.Request, acct state.Account, project state.Project, history state.ProjectReleaseActivationEventStore, diff api.ProjectReleaseActivationDiff,
	scope projectReleaseChangeCursor, before projectReleaseChangeKey, through time.Time, configWindow *projectReleasePlainConfigWindow) *api.ProjectReleaseChangeTimeline {
	page := &api.ProjectReleaseChangeTimeline{Items: []api.ProjectReleaseChangeEvent{}, Sources: []api.ProjectReleaseChangeSource{}}
	since := !through.IsZero()
	if since {
		page.Through = &through
	} else {
		through = diff.Activation.RecordedAt
	}
	more := false
	var batches map[string]api.ProjectReleaseGatewayEditBatch
	allows := func(kind api.ProjectReleaseChangeKind) bool {
		if since && kind == api.ProjectReleaseChangeActivation {
			return false
		}
		return scope.Filter == "" || scope.Filter == kind
	}
	if allows(api.ProjectReleaseChangeActivation) {
		page.Sources = append(page.Sources, api.ProjectReleaseChangeSource{Kind: api.ProjectReleaseChangeActivation, Coverage: api.ProjectReleaseImpactEvidence(diff.Membership)})
		target := projectReleaseActivationChangeEvent(diff.Activation)
		if before.At.IsZero() || compareReleaseChangeKeys(releaseChangeKey(target), before) < 0 {
			page.Items = append(page.Items, target)
		}
		for _, activation := range diff.Intervening.Items {
			page.Items = append(page.Items, projectReleaseActivationChangeEvent(activation))
		}
		more = diff.Intervening.NextBefore != ""
	}
	if allows(api.ProjectReleaseChangeConfig) || allows(api.ProjectReleaseChangeFlag) {
		more = s.appendReleaseChangePublications(r, acct, project, diff, page, allows, before, through) || more
	}
	if allows(api.ProjectReleaseChangeGateway) {
		// Complete endpoint membership means the captured baseline graph is
		// available for the gateway reader's historical membership check.
		diff.ImpactTimeline = &api.ProjectReleaseImpactTimeline{BaselineMembership: api.ProjectReleaseImpactEvidence(diff.Membership)}
		older := cursor.Key{CreatedAt: before.At}
		edits := s.projectReleaseGatewayEdits(r, acct, project, diff, older, before.beforeNumber(api.ProjectReleaseChangeGateway), through)
		page.Sources = append(page.Sources, api.ProjectReleaseChangeSource{
			Kind: api.ProjectReleaseChangeGateway, Coverage: edits.Coverage, AvailableFrom: edits.RetentionCutoff,
		})
		batches = make(map[string]api.ProjectReleaseGatewayEditBatch, len(edits.PolicyBatches))
		for _, batch := range edits.PolicyBatches {
			batches[batch.ID] = batch
		}
		for i := range edits.Items {
			edit := &edits.Items[i]
			page.Items = append(page.Items, api.ProjectReleaseChangeEvent{
				ID: edit.ID, Kind: api.ProjectReleaseChangeGateway, RecordedAt: edit.RecordedAt, Gateway: edit,
			})
		}
		more = more || edits.NextBefore != ""
	}
	if allows(api.ProjectReleaseChangeSealed) {
		// This route uses the project secret metadata listing's MFA and read access.
		changes := s.projectReleaseSealedVariableChanges(r, acct, project, diff, before.beforeUUID(api.ProjectReleaseChangeSealed), through)
		page.Sources = append(page.Sources, api.ProjectReleaseChangeSource{
			Kind: api.ProjectReleaseChangeSealed, Coverage: changes.Coverage, AvailableFrom: changes.RecordingStartedAt,
		})
		for i := range changes.Items {
			change := &changes.Items[i]
			page.Items = append(page.Items, api.ProjectReleaseChangeEvent{
				ID: change.ID, Kind: api.ProjectReleaseChangeSealed, RecordedAt: change.RecordedAt, Sealed: change,
			})
		}
		more = more || changes.NextBefore != ""
	}
	if includeWorkload := since && allows(api.ProjectReleaseChangeWorkloadConfig); includeWorkload || since && allows(api.ProjectReleaseChangeConfig) {
		review := s.projectReleaseWorkloadConfig(r, acct, project, history, diff, before, through, configWindow, includeWorkload)
		page.EffectiveConfig = &review.effective
		if includeWorkload {
			page.WorkloadConfig = &review.saved
			page.WorkloadConfigAdoption = s.observeProjectReleaseWorkloadConfig(r, acct, project, diff, review.targets)
			page.Sources = append(page.Sources, api.ProjectReleaseChangeSource{Kind: api.ProjectReleaseChangeWorkloadConfig, Coverage: review.saved.Coverage})
			page.Items = append(page.Items, review.events...)
		}
	}

	slices.SortFunc(page.Items, func(a, b api.ProjectReleaseChangeEvent) int {
		return compareReleaseChangeKeys(releaseChangeKey(b), releaseChangeKey(a))
	})
	limit := min(len(page.Items), api.ProjectActivationInterveningPageSize)
	if limit > 0 && (len(page.Items) > limit || more) {
		page.NextBefore = scope.encode(releaseChangeKey(page.Items[limit-1]))
	}
	page.Items = page.Items[:limit]
	for _, row := range page.Items {
		if row.Gateway == nil {
			continue
		}
		id := row.Gateway.PolicyBatchID
		if batch, ok := batches[id]; ok && batch.AppID == row.Gateway.AppID {
			page.GatewayPolicies = append(page.GatewayPolicies, batch)
			delete(batches, id)
		}
	}
	s.fillProjectReleaseChangeActivations(r, acct, project, history, diff, page)
	configFilter := scope.Filter
	if since && allows(api.ProjectReleaseChangeConfig) {
		configFilter = api.ProjectReleaseChangeConfig
	}
	s.fillProjectReleaseConfigAdoption(r, acct, project, diff, configFilter, page)
	return page
}

func projectReleaseChangeBaseline(diff api.ProjectReleaseActivationDiff) api.ProjectReleaseActivation {
	if diff.AgainstActivation != nil {
		return *diff.AgainstActivation
	}
	return diff.Activation
}

func projectReleaseActivationChangeEvent(activation api.ProjectReleaseActivation) api.ProjectReleaseChangeEvent {
	return api.ProjectReleaseChangeEvent{ID: activation.ID, Kind: api.ProjectReleaseChangeActivation, RecordedAt: activation.RecordedAt,
		Activation: &api.ProjectReleaseImpactTimelineTransition{Activation: activation},
	}
}

func (s *server) fillProjectReleaseChangeActivations(r *http.Request, acct state.Account, project state.Project, history state.ProjectReleaseActivationEventStore, diff api.ProjectReleaseActivationDiff, page *api.ProjectReleaseChangeTimeline) {
	var events []api.ProjectReleaseActivation
	var positions []int
	for i, row := range page.Items {
		if row.Activation != nil {
			positions = append(positions, i)
			events = append(events, row.Activation.Activation)
		}
	}
	if len(events) == 0 {
		return
	}
	review := s.reviewProjectReleaseTransitions(r, acct, project, history, diff, events)
	// Activation coverage is first in Sources whenever activations are selected.
	source := &page.Sources[0]
	for i, position := range positions {
		transition := &review.Items[i]
		page.Items[position].Activation = transition
		if transition.Membership != api.ProjectReleaseImpactComplete || review.BaselineMembership != api.ProjectReleaseImpactComplete {
			source.Coverage = api.ProjectReleaseImpactPartial
		}
	}
}

func (s *server) appendReleaseChangePublications(r *http.Request, acct state.Account, project state.Project, diff api.ProjectReleaseActivationDiff,
	page *api.ProjectReleaseChangeTimeline, allows func(api.ProjectReleaseChangeKind) bool, before projectReleaseChangeKey, through time.Time) bool {
	ctx := r.Context()
	reader, hasReader := s.store.(state.ProjectReleasePublicationReader)
	env, err := s.store.ProjectEnvironmentBySlug(ctx, acct.ID, project.ID, diff.Environment)
	if err != nil {
		logCustomerFailure(s.log, "read environment for change timeline publications", err)
	}
	more := false
	for _, kind := range []api.ProjectReleaseChangeKind{api.ProjectReleaseChangeConfig, api.ProjectReleaseChangeFlag} {
		if !allows(kind) {
			continue
		}
		source := api.ProjectReleaseChangeSource{Kind: kind, Coverage: api.ProjectReleaseImpactUnavailable}
		if kind == api.ProjectReleaseChangeFlag && !s.platformFlagFor(platformflags.CustomerFlags, flagSubject(r, acct)) {
			source.Coverage = api.ProjectReleaseImpactNotApplicable
		} else if hasReader && err == nil {
			list := reader.ListProjectReleaseConfigPublications
			if kind == api.ProjectReleaseChangeFlag {
				list = reader.ListProjectReleaseFlagPublications
			}
			rows, readErr := list(ctx, env, state.ProjectReleasePublicationRange{
				After: projectReleaseChangeBaseline(diff).RecordedAt, Through: through,
				BeforeAt: before.At, BeforeVersion: before.beforeNumber(kind),
				Limit: api.ProjectActivationInterveningPageSize + 1,
			})
			if readErr != nil {
				logCustomerFailure(s.log, "read publications for change timeline", readErr)
			} else {
				source.Coverage = api.ProjectReleaseImpactComplete
				for _, v := range rows[:min(len(rows), api.ProjectActivationInterveningPageSize)] {
					row, complete := projectReleasePublicationChange(kind, v)
					page.Items = append(page.Items, row)
					if !complete {
						source.Coverage = api.ProjectReleaseImpactPartial
					}
				}
				more = more || len(rows) > api.ProjectActivationInterveningPageSize
			}
		}
		page.Sources = append(page.Sources, source)
	}
	return more
}

func projectReleasePublicationChange(kind api.ProjectReleaseChangeKind, publication state.ProjectReleasePublication) (api.ProjectReleaseChangeEvent, bool) {
	row := api.ProjectReleaseChangeEvent{ID: strconv.FormatInt(publication.Version, 10), Kind: kind, RecordedAt: publication.RecordedAt.UTC()}
	hasPrevious := len(publication.Previous) != 0 && !publication.PreviousAt.After(publication.RecordedAt)
	if kind == api.ProjectReleaseChangeConfig {
		item := &api.ProjectReleaseConfigPublication{Version: publication.Version, PublishedAt: row.RecordedAt,
			Coverage: api.ProjectReleaseImpactUnavailable, Changes: []api.ProjectReleaseEnvironmentConfigChange{},
		}
		if hasPrevious {
			item.Changes, item.Coverage = api.CompareProjectReleaseConfigEnv(publication.Previous, publication.Document)
		}
		row.Config = item
		return row, item.Coverage == api.ProjectReleaseImpactComplete
	}
	delta := newProjectReleaseFlagDiff()
	delta.Target = projectFlagVersionEvidence(state.FeatureFlagVersion{CreatedAt: publication.RecordedAt})
	delta.Target.Version = &publication.Version
	if hasPrevious {
		var previous, current flags.Config
		if json.Unmarshal(publication.Previous, &previous) == nil && json.Unmarshal(publication.Document, &current) == nil {
			version := publication.Version - 1
			delta.Baseline = projectFlagVersionEvidence(state.FeatureFlagVersion{CreatedAt: publication.PreviousAt})
			delta.Baseline.Version = &version
			flags.CompareReleasedFlags(&previous, &current, delta)
		}
	}
	row.Flag = &api.ProjectReleaseFlagPublication{
		Version: publication.Version, PublishedAt: row.RecordedAt, RestoredFrom: publication.RestoredFrom, Diff: *delta,
	}
	return row, delta.Status == api.ReleaseDiffFeatureFlagsComplete
}
