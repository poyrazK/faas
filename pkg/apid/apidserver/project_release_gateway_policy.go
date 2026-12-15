package apidserver

import (
	"cmp"
	"net/http"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/routepolicydiff"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) projectReleaseGatewayPolicy(r *http.Request, acct state.Account, project state.Project,
	history state.ProjectReleaseActivationEventStore, diff api.ProjectReleaseActivationDiff, through time.Time) *api.ProjectReleaseGatewayPolicyDiff {
	out := &api.ProjectReleaseGatewayPolicyDiff{
		Coverage: api.ProjectReleaseImpactUnavailable, Workloads: []api.ProjectReleaseGatewayPolicyWorkload{},
	}
	reader, canReadVersions := s.store.(state.ProjectReleaseGatewayPolicyVersionReader)
	snapshots, canReadRules := s.store.(state.EdgeRuleSetVersionStore)
	if !canReadVersions || !canReadRules {
		return out
	}
	ctx := r.Context()
	members, err := history.ProjectReleaseActivationMembers(ctx, acct.ID, project.ID, diff.Environment, diff.Activation.ID)
	if err != nil {
		logCustomerFailure(s.log, "read activation membership for gateway policy comparison", err)
		return out
	}
	switch {
	case members == nil:
		return out
	case len(members) == 0:
		out.Coverage = api.ProjectReleaseImpactComplete
		return out
	}
	apps, err := s.projectGatewayPolicyApps(r, acct, project, members)
	if err != nil {
		logCustomerFailure(s.log, "read workloads for gateway policy comparison", err)
		return out
	}
	if len(apps) == 0 {
		return out
	}
	ids := make([]string, 0, len(apps))
	for _, app := range apps {
		ids = append(ids, app.ID)
	}
	pairs, err := reader.ProjectReleaseGatewayPolicyVersions(ctx, ids, diff.Activation.RecordedAt, through)
	if err != nil {
		logCustomerFailure(s.log, "read rule-set versions for gateway policy comparison", err)
		return out
	}
	byApp := make(map[string]state.ProjectReleaseGatewayPolicyVersionPair, len(pairs))
	for _, pair := range pairs {
		byApp[pair.AppID] = pair
	}
	out.Coverage = api.ProjectReleaseImpactComplete
	if len(apps) < len(members) {
		out.Coverage = api.ProjectReleaseImpactPartial
	}
	compared := 0
	for _, app := range apps {
		pair := byApp[app.ID]
		if pair.Baseline > 0 && pair.Baseline == pair.Target {
			compared++
			continue
		}
		policy := api.ReleaseDiffRoutePolicy{
			Status: api.ReleaseDiffRoutePolicyUnavailable, Changes: []api.ReleaseDiffRoutePolicyChange{},
		}
		if pair.Baseline > 0 && pair.Target > pair.Baseline {
			baseline, baselineEvidence := s.gatewayEditVersion(ctx, snapshots, acct.ID, app.ID, pair.Baseline)
			target, targetEvidence := s.gatewayEditVersion(ctx, snapshots, acct.ID, app.ID, pair.Target)
			policy.Baseline, policy.Target = baselineEvidence, targetEvidence
			if baseline != nil && target != nil {
				routepolicydiff.Compare(baseline, target, &policy)
				compared++
			}
		}
		if policy.Status == api.ReleaseDiffRoutePolicyComplete && policy.ChangeCount == 0 {
			continue
		}
		if policy.Status != api.ReleaseDiffRoutePolicyComplete {
			out.Coverage = api.ProjectReleaseImpactPartial
		}
		out.Workloads = append(out.Workloads, api.ProjectReleaseGatewayPolicyWorkload{
			AppID: app.ID, AppSlug: app.Slug, BaselineVersion: pair.Baseline, TargetVersion: pair.Target, Diff: policy,
		})
	}
	if compared == 0 {
		out.Coverage = api.ProjectReleaseImpactUnavailable
	}
	slices.SortFunc(out.Workloads, func(a, b api.ProjectReleaseGatewayPolicyWorkload) int {
		return cmp.Or(cmp.Compare(a.AppSlug, b.AppSlug), cmp.Compare(a.AppID, b.AppID))
	})
	return out
}
