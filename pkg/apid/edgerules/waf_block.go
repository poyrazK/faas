package edgerules

// ADR-20261020105000 amendment 2: switch a WAF rule whose false-positive
// review is clean to block (the dashboard's "Switch to block").

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// SwitchWAFToBlock switches one of the account's kind=waf rules on appID to
// block at paranoia level 1 and changes nothing else. The action is built
// from the rule as read; under the mutation lock the write is refused with
// a conflict when the rule's action or mode has changed since, so an
// exclusion added meanwhile is never overwritten. A log-mode rule is
// refused: it was never scored, so nothing shows it is safe to block. The
// update takes the same path as PATCH, release gate (edge_waf_blocking)
// included.
func (s *Service) SwitchWAFToBlock(ctx context.Context, acct state.Account, appID, ruleID string) (api.EdgeRuleResponse, *api.Problem) {
	row, prob := s.ruleForUpdate(ctx, acct, ruleID)
	if prob != nil {
		return api.EdgeRuleResponse{}, prob
	}
	if row.AppID != appID || row.Kind != state.EdgeRuleKindWAF || row.Action.WAF == nil {
		return api.EdgeRuleResponse{}, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "no such WAF rule")
	}
	if row.Mode == state.EdgeRuleModeLog {
		return api.EdgeRuleResponse{}, api.ErrValidation("this WAF rule is in log mode and has never been scored; enforce it in observe mode and review its detections before blocking")
	}
	update, prob := wafBlockUpdate(row)
	if prob != nil {
		return api.EdgeRuleResponse{}, prob
	}
	read := wafBlockFingerprint(row)
	m, prob := s.updateRule(ctx, acct, row, update, func(ctx context.Context) (string, *api.Problem) {
		cur, err := s.Host.Store().GetEdgeRuleByID(ctx, row.ID)
		if err != nil {
			return "", api.ErrCapacity("could not re-read the WAF rule")
		}
		if !bytes.Equal(wafBlockFingerprint(cur), read) {
			return "", api.ErrEdgeRuleConflict("the WAF rule changed while switching it to block; reload and review it again")
		}
		return "", nil
	})
	if prob != nil {
		return api.EdgeRuleResponse{}, prob
	}
	return s.RuleResponse(acct, m.row), nil
}

// wafBlockUpdate is the update that sets a kind=waf rule's action to block
// at paranoia level 1, keeping its exclusions and other settings.
func wafBlockUpdate(row state.EdgeRule) (api.UpdateEdgeRuleRequest, *api.Problem) {
	cur := row.Action.WAF
	a := api.EdgeRuleWAFAction{Mode: api.EdgeWAFModeBlock, ParanoiaLevel: 1,
		AnomalyThreshold: cur.AnomalyThreshold, InspectBodyBytes: cur.InspectBodyBytes,
		ExcludeRuleIDs: append([]int(nil), cur.ExcludeRuleIDs...), GraphQLPaths: append([]string(nil), cur.GraphQLPaths...),
		ExcludeFields: slices.Clone(cur.ExcludeFields)}
	if prob := a.Validate(); prob != nil {
		return api.UpdateEdgeRuleRequest{}, prob
	}
	raw, err := json.Marshal(a)
	if err != nil {
		return api.UpdateEdgeRuleRequest{}, api.ErrCapacity("could not encode the waf action")
	}
	action := json.RawMessage(raw)
	return api.UpdateEdgeRuleRequest{Action: &action}, nil
}

// wafBlockFingerprint is what SwitchWAFToBlock must find unchanged before
// it writes: the rule's mode and WAF action.
func wafBlockFingerprint(row state.EdgeRule) []byte {
	raw, _ := json.Marshal(struct {
		Mode string
		WAF  *state.EdgeRuleWAFAction
	}{string(row.Mode), row.Action.WAF})
	return raw
}
