package apidserver

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/routepolicydiff"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) loadGatewayEditBatches(ctx context.Context, accountID string, page *api.ProjectReleaseGatewayEditPage, edits []state.EdgeRuleChange) {
	versions, _ := s.store.(state.EdgeRuleSetVersionStore)
	type snapshotKey struct {
		appID   string
		version int
	}
	type snapshot struct {
		rules    []api.EdgeRuleResponse
		evidence api.ReleaseDiffRoutePolicyEvidence
	}
	cache := make(map[snapshotKey]snapshot)
	read := func(appID string, version int) snapshot {
		if versions == nil || version <= 0 {
			return snapshot{}
		}
		key := snapshotKey{appID, version}
		if saved, ok := cache[key]; ok {
			return saved
		}
		rules, evidence := s.gatewayEditVersion(ctx, versions, accountID, appID, version)
		saved := snapshot{rules, evidence}
		cache[key] = saved
		return saved
	}

	seen := make(map[int64]bool)
	for i, edit := range edits {
		if edit.PolicyBatchID <= 0 || edit.PolicyAfterVersion <= 0 {
			continue
		}
		id := strconv.FormatInt(edit.PolicyBatchID, 10)
		page.Items[i].PolicyBatchID = id
		if seen[edit.PolicyBatchID] {
			continue
		}
		seen[edit.PolicyBatchID] = true
		before, after := read(edit.AppID, edit.PolicyBeforeVersion), read(edit.AppID, edit.PolicyAfterVersion)
		out := api.ReleaseDiffRoutePolicy{
			Status: api.ReleaseDiffRoutePolicyUnavailable, Baseline: before.evidence, Target: after.evidence,
			Changes: make([]api.ReleaseDiffRoutePolicyChange, 0),
		}
		if before.rules != nil && after.rules != nil {
			routepolicydiff.Compare(before.rules, after.rules, &out)
		}
		page.PolicyBatches = append(page.PolicyBatches, api.ProjectReleaseGatewayEditBatch{
			ID: id, AppID: edit.AppID, BeforeVersion: edit.PolicyBeforeVersion,
			AfterVersion: edit.PolicyAfterVersion, Diff: out,
		})
	}
}

func (s *server) gatewayEditVersion(ctx context.Context, store state.EdgeRuleSetVersionStore, accountID, appID string, version int) ([]api.EdgeRuleResponse, api.ReleaseDiffRoutePolicyEvidence) {
	var missing api.ReleaseDiffRoutePolicyEvidence
	snapshot, err := store.GetEdgeRuleSetVersion(ctx, appID, version)
	if err != nil {
		if !errors.Is(err, state.ErrNotFound) {
			logCustomerFailure(s.log, "read rule-set version for gateway history", err)
		}
		return nil, missing
	}
	if snapshot.AppID != appID || snapshot.Version != version || snapshot.CreatedAt.IsZero() || snapshot.RuleCount != len(snapshot.Rules) {
		return nil, missing
	}
	rules, err := snapshot.RoutePolicyRules()
	if err != nil {
		logCustomerFailure(s.log, "decode rule-set version for gateway history", err)
		return nil, missing
	}
	if !validReleaseRoutePolicyRules(rules, appID, accountID) {
		return nil, missing
	}
	return rules, api.ReleaseDiffRoutePolicyEvidence{CapturedAt: snapshot.CreatedAt.UTC().Format(time.RFC3339Nano)}
}
