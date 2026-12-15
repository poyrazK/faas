package apidserver

import (
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) projectReleaseImpactTimeline(r *http.Request, acct state.Account, project state.Project,
	history state.ProjectReleaseActivationEventStore, diff api.ProjectReleaseActivationDiff, firstPage, includeActivations bool) *api.ProjectReleaseImpactTimeline {
	var events []api.ProjectReleaseActivation
	if includeActivations {
		events = diff.Intervening.Items
		if firstPage {
			events = append([]api.ProjectReleaseActivation{diff.Activation}, events...)
		}
	}
	timeline := s.reviewProjectReleaseTransitions(r, acct, project, history, diff, events)
	if includeActivations {
		timeline.NextBefore = diff.Intervening.NextBefore
	}
	return timeline
}

func (s *server) reviewProjectReleaseTransitions(r *http.Request, acct state.Account, project state.Project,
	history state.ProjectReleaseActivationEventStore, diff api.ProjectReleaseActivationDiff, events []api.ProjectReleaseActivation) *api.ProjectReleaseImpactTimeline {
	ctx := r.Context()
	timeline := &api.ProjectReleaseImpactTimeline{
		BaselineMembership: api.ProjectReleaseImpactUnavailable,
		Items:              make([]api.ProjectReleaseImpactTimelineTransition, 0, len(events)),
	}
	baseline, err := history.ProjectReleaseActivationMembers(ctx, acct.ID, project.ID, diff.Environment, diff.AgainstActivation.ID)
	if err != nil {
		logCustomerFailure(s.log, "read baseline membership for impact timeline", err)
	} else if baseline != nil {
		timeline.BaselineMembership = api.ProjectReleaseImpactComplete
	}
	if len(events) == 0 {
		return timeline
	}
	var rows []api.ProjectReleaseActivationChange
	workloads := make([]api.ProjectReleaseImpactWorkload, 0)
	for _, event := range events {
		transition := api.ProjectReleaseImpactTimelineTransition{
			Activation: event, Membership: api.ProjectReleaseImpactUnavailable, Workloads: make([]api.ProjectReleaseActivationChange, 0),
		}
		// Read this activation's own switch. Its previous graph stays correct
		// across page boundaries and activations backed only by legacy receipts.
		step, err := history.ProjectReleaseActivationDiff(ctx, acct.ID, project.ID, diff.Environment, event.ID)
		if err != nil {
			logCustomerFailure(s.log, "read transition for impact timeline", err)
		} else {
			transition.Membership = api.ProjectReleaseImpactEvidence(step.Membership)
			transition.Workloads = step.Workloads
			for _, row := range step.Workloads {
				if row.To == nil || baseline[row.AppID] != row.To.DeploymentID {
					continue
				}
				if row.From != nil && row.From.DeploymentID != row.To.DeploymentID ||
					row.From == nil && step.Membership == api.ProjectActivationMembershipComplete {
					transition.RestoredWorkloads = append(transition.RestoredWorkloads,
						api.ProjectReleaseActivationRestoredWorkload{AppID: row.AppID, AppSlug: row.AppSlug, Release: *row.To})
				}
			}
			rows = append(rows, step.Workloads...)
			workloads = append(workloads, initializeProjectWorkloadImpacts(step.Workloads, step.Membership)...)
		}
		timeline.Items = append(timeline.Items, transition)
	}
	s.readProjectWorkloadImpacts(r, acct, project, rows, workloads)
	for i := range timeline.Items {
		item := &timeline.Items[i]
		count := len(item.Workloads)
		item.Impact = projectReleaseImpactSummary(string(item.Membership), workloads[:count])
		workloads = workloads[count:]
	}
	return timeline
}
