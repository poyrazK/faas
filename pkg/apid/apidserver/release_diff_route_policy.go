package apidserver

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/routepolicydiff"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) releaseDiffRoutePolicy(ctx context.Context, app state.App, baseline, target state.Deployment) *api.ReleaseDiffRoutePolicy {
	out := &api.ReleaseDiffRoutePolicy{
		Status:  api.ReleaseDiffRoutePolicyUnavailable,
		Changes: []api.ReleaseDiffRoutePolicyChange{},
	}
	store, ok := s.store.(state.DeploymentRoutePolicySnapshotStore)
	if !ok {
		return out
	}
	before, baseEvidence := s.releaseRoutePolicySnapshot(ctx, store, app.ID, baseline)
	after, targetEvidence := s.releaseRoutePolicySnapshot(ctx, store, app.ID, target)
	out.Baseline, out.Target = baseEvidence, targetEvidence
	if before != nil && after != nil {
		routepolicydiff.Compare(before, after, out)
	}
	return out
}

func (s *server) releaseRoutePolicySnapshot(ctx context.Context, store state.DeploymentRoutePolicySnapshotStore, appID string, deployment state.Deployment) ([]api.EdgeRuleResponse, api.ReleaseDiffRoutePolicyEvidence) {
	var missing api.ReleaseDiffRoutePolicyEvidence
	snap, err := store.DeploymentRoutePolicySnapshotByDeployment(ctx, deployment.ID)
	if err != nil {
		if !errors.Is(err, state.ErrNotFound) {
			logCustomerFailure(s.log, "read deployment gateway policy for release diff", err)
		}
		return nil, missing
	}
	scope := deployment.Scope
	if scope == "" {
		scope = state.DefaultEnvScope
	}
	if snap.AppID != appID || snap.DeploymentID != deployment.ID || snap.Scope != scope || snap.CapturedAt.IsZero() {
		return nil, missing
	}
	rules, err := state.UnmarshalDeploymentRoutePolicySnapshot(snap)
	if err != nil {
		logCustomerFailure(s.log, "decode deployment gateway policy for release diff", err)
		return nil, missing
	}
	if !validReleaseRoutePolicyRules(rules, appID, "") {
		return nil, missing
	}
	return rules, api.ReleaseDiffRoutePolicyEvidence{CapturedAt: snap.CapturedAt.UTC().Format(time.RFC3339Nano)}
}

// The account check is required for editable rule sets, which may have
// been captured before the app was transferred to another owner.
func validReleaseRoutePolicyRules(rules []api.EdgeRuleResponse, appID, accountID string) bool {
	ids := make(map[string]bool, len(rules))
	for _, rule := range rules {
		if rule.AppID != appID || accountID != "" && rule.AccountID != accountID || rule.ID == "" || ids[rule.ID] || !state.EdgeRuleKind(rule.Kind).IsValid() ||
			strings.IndexFunc(rule.ID+rule.MatchPath+strings.Join(rule.MatchMethods, ""), unicode.IsControl) >= 0 {
			return false
		}
		ids[rule.ID] = true
	}
	return true
}
