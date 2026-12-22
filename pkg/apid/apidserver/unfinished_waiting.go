package apidserver

import (
	"errors"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agentconnections"
	"github.com/onebox-faas/faas/pkg/apid/approval"
	"github.com/onebox-faas/faas/pkg/apid/unfinished"
	"github.com/onebox-faas/faas/pkg/state"
)

// unfinishedProjectScan bounds how many projects one read checks for
// environment promotions; more sets Truncated.
const unfinishedProjectScan = 25

// unfinishedWaiting lists the flows that wait on a person, a schedule or
// another environment (ADR-20261219224215 amendment 1). releases are the
// release items already found: a blocked schedule is listed only while its
// release is still staged.
func (s *server) unfinishedWaiting(r *http.Request, acct state.Account, apps []state.App, releases []api.UnfinishedItem, now time.Time) ([]api.UnfinishedItem, bool, *api.Problem) {
	staged := map[string]bool{}
	for _, item := range releases {
		staged[item.DeploymentID] = item.Status == "staged"
	}
	items, problem := s.unfinishedReleaseApprovals(r, acct, apps, now)
	if problem != nil {
		return nil, false, problem
	}
	schedules, cut, problem := s.unfinishedScheduledReleases(r, acct, apps, staged, now)
	if problem != nil {
		return nil, false, problem
	}
	promotions, truncated, problem := s.unfinishedPromotions(r, acct, apps, now)
	if problem != nil {
		return nil, false, problem
	}
	truncated = truncated || cut
	agents, problem := s.unfinishedAgentApprovals(r, acct, now)
	if problem != nil {
		return nil, false, problem
	}
	items = append(append(append(items, schedules...), promotions...), agents...)
	return items, truncated, nil
}

// Every visible app with an approval policy is read, not only the apps with
// a release item: a release can wait for days, behind more deployments than
// the release scan reads, or in a rollout state the release rules skip.
func (s *server) unfinishedReleaseApprovals(r *http.Request, acct state.Account, apps []state.App, now time.Time) ([]api.UnfinishedItem, *api.Problem) {
	store, ok := s.store.(state.ReleaseApprovalStore)
	if !ok {
		return nil, nil
	}
	actor := actorAccount(r, acct)
	var items []api.UnfinishedItem
	for _, app := range apps {
		policy, err := store.ReleaseApprovalPolicy(r.Context(), app.ID)
		if errors.Is(err, state.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, api.ErrCapacity("could not read release approvals")
		}
		waiting, err := s.waitingReleaseApprovals(r.Context(), app)
		if err != nil {
			return nil, api.ErrCapacity("could not read release approvals")
		}
		for _, status := range waiting {
			d, err := s.store.DeploymentByID(r.Context(), status.DeploymentID)
			if err != nil {
				continue
			}
			approver := unfinished.ReleaseApprover{Who: releaseApproversLabel(policy.Approvers), URL: s.releaseApprovalReviewURL(d.ID)}
			_, refused := s.releaseApproverRole(r, app, policy)
			approver.CanDecide = refused == nil && (policy.AllowSelfApproval || !approval.SelfApproval(d, actor.ID))
			if item, ok := unfinished.ReleaseApproval(status, approver, now); ok {
				items = append(items, item)
			}
		}
	}
	return items, nil
}

func releaseApproversLabel(approvers string) string {
	if approvers == api.ReleaseApproversDeveloper {
		return "a developer or admin"
	}
	return "an admin"
}

// A scheduled release is listed while its start is ahead; a blocked one
// only while its release is still staged, since a later release or a hand
// promotion ends it.
//
// The account read is capped before the caller's visible apps are known, so
// a full page may have cut the caller's own schedules: each visible app is
// then read by itself, and the list says it may be incomplete.
func (s *server) unfinishedScheduledReleases(r *http.Request, acct state.Account, apps []state.App, staged map[string]bool, now time.Time) ([]api.UnfinishedItem, bool, *api.Problem) {
	store, ok := s.scheduledReleases()
	if !ok {
		return nil, false, nil
	}
	rows, err := store.ListScheduledReleases(r.Context(), acct.ID, "", api.ScheduledReleaseListMax)
	if err != nil {
		return nil, false, api.ErrCapacity("could not list scheduled releases")
	}
	truncated := len(rows) >= api.ScheduledReleaseListMax
	if truncated {
		rows = rows[:0]
		for _, app := range apps {
			own, err := store.ListScheduledReleases(r.Context(), acct.ID, app.ID, api.ScheduledReleaseListMax)
			if err != nil {
				return nil, false, api.ErrCapacity("could not list scheduled releases")
			}
			rows = append(rows, own...)
		}
	}
	visible := make(map[string]bool, len(apps))
	for _, app := range apps {
		visible[app.ID] = true
	}
	var shown []state.ScheduledRelease
	for _, row := range rows {
		if visible[row.AppID] {
			shown = append(shown, row)
		}
	}
	var items []api.UnfinishedItem
	for _, view := range s.scheduleViews(r.Context(), acct.ID, shown) {
		if view.State == api.ScheduledReleaseStateBlocked && !staged[view.DeploymentID] {
			continue
		}
		if item, ok := unfinished.ScheduledRelease(view, now); ok {
			items = append(items, item)
		}
	}
	return items, truncated, nil
}

// Promotions are read for the projects of the caller's visible apps, and
// only the newest promotion into each environment counts. A key bound to
// one app sees none: a promotion moves every workload of its project.
func (s *server) unfinishedPromotions(r *http.Request, acct state.Account, apps []state.App, now time.Time) ([]api.UnfinishedItem, bool, *api.Problem) {
	lister, ok := s.store.(projectEnvironmentPromotionHistoryLister)
	if !ok {
		return nil, false, nil
	}
	var allowed map[string]bool
	if p, ok := principalFrom(r); ok && p.Key != nil {
		if p.Key.AppID != "" || p.Key.PlatformTenantID != "" || p.Key.HostingSiteID != "" {
			return nil, false, nil
		}
		if p.Key.ProjectLimited {
			allowed = map[string]bool{}
			for _, id := range p.Key.ProjectIDs {
				allowed[id] = true
			}
		}
	}
	seen := map[string]bool{}
	var projects []string
	for _, app := range apps {
		if app.ProjectID == "" || seen[app.ProjectID] || allowed != nil && !allowed[app.ProjectID] {
			continue
		}
		seen[app.ProjectID] = true
		projects = append(projects, app.ProjectID)
	}
	truncated := len(projects) > unfinishedProjectScan
	if truncated {
		projects = projects[:unfinishedProjectScan]
	}
	var items []api.UnfinishedItem
	for _, id := range projects {
		project, err := s.store.ProjectByID(r.Context(), id)
		if err != nil || project.AccountID != acct.ID {
			continue
		}
		environments, err := s.store.ListProjectEnvironments(r.Context(), acct.ID, project.ID)
		if err != nil {
			return nil, false, api.ErrCapacity("could not list project environments")
		}
		for _, environment := range environments {
			rows, err := lister.ListProjectEnvironmentPromotionsBefore(r.Context(), acct.ID, project.Slug, environment.Slug, "", "", time.Time{}, "", 1)
			if err != nil {
				return nil, false, api.ErrCapacity("could not list project environment promotions")
			}
			if len(rows) == 0 {
				continue
			}
			if item, ok := unfinished.EnvironmentPromotion(rows[0], now); ok {
				items = append(items, item)
			}
		}
	}
	return items, truncated, nil
}

// Agent approvals are what GET /v1/agent-approvals lists the caller.
func (s *server) unfinishedAgentApprovals(r *http.Request, acct state.Account, now time.Time) ([]api.UnfinishedItem, *api.Problem) {
	approvals, asAgent, err := agentconnections.CallerApprovals(s.agentConnectionDeps(), r, acct)
	if err != nil {
		return nil, api.ErrCapacity("could not list approval requests")
	}
	var items []api.UnfinishedItem
	for _, a := range approvals {
		if item, ok := unfinished.AgentApproval(a, asAgent, now); ok {
			items = append(items, item)
		}
	}
	return items, nil
}
