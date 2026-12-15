// Package routepolicydiff compares captured edge rules without returning
// configuration values that do not belong in shareable reports.
package routepolicydiff

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// Compare compares snapshots from the same app, where rule IDs are stable.
// The caller validates the snapshot identities and unique rule IDs.
func Compare(before, after []api.EdgeRuleResponse, out *api.ReleaseDiffRoutePolicy) {
	left, right := ruleIndex(before), ruleIndex(after)
	ids := make([]string, 0, len(left)+len(right))
	for id := range left {
		ids = append(ids, id)
	}
	for id := range right {
		if _, exists := left[id]; !exists {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	out.Status = api.ReleaseDiffRoutePolicyComplete
	for _, id := range ids {
		old, hasOld := left[id]
		next, hasNext := right[id]
		change := api.ReleaseDiffRoutePolicyChange{RuleID: id}
		switch {
		case !hasOld:
			change.Change, change.After = api.ReleaseDiffAdded, ruleSummary(next)
		case !hasNext:
			change.Change, change.Before = api.ReleaseDiffRemoved, ruleSummary(old)
		default:
			fields, complete := changedFields(old, next)
			if !complete {
				out.UnknownCount++
				out.Status = api.ReleaseDiffRoutePolicyPartial
			}
			if len(fields) == 0 {
				continue
			}
			change.Change, change.ChangedFields = api.ReleaseDiffChanged, fields
			change.Before, change.After = ruleSummary(old), ruleSummary(next)
		}
		out.ChangeCount++
		if len(out.Changes) < api.ReleaseDiffRoutePolicyChangesMax {
			out.Changes = append(out.Changes, change)
		}
	}
	out.Truncated = out.ChangeCount > len(out.Changes)
}

func ruleIndex(rules []api.EdgeRuleResponse) map[string]api.EdgeRuleResponse {
	index := make(map[string]api.EdgeRuleResponse, len(rules))
	for _, rule := range rules {
		index[rule.ID] = rule
	}
	return index
}

func changedFields(before, after api.EdgeRuleResponse) ([]string, bool) {
	oldAction, oldOK := ActionDigest(before.Action)
	newAction, newOK := ActionDigest(after.Action)
	complete := oldOK && newOK
	var fields []string
	for _, check := range []struct {
		field   string
		changed bool
	}{
		{"kind", before.Kind != after.Kind},
		{"priority", before.Priority != after.Priority},
		{"enabled", before.Enabled != after.Enabled},
		{"path_match", before.MatchPath != after.MatchPath},
		{"methods", !slices.Equal(methods(before.MatchMethods), methods(after.MatchMethods))},
		{"host_match", !strings.EqualFold(before.MatchHost, after.MatchHost)},
		{"header_conditions", !slices.Equal(headerConditions(before.MatchHeaders), headerConditions(after.MatchHeaders))},
		{"validation_mode", before.ValidateMode != after.ValidateMode},
		{"mode", cmp.Or(before.Mode, api.EdgeRuleModeEnforce) != cmp.Or(after.Mode, api.EdgeRuleModeEnforce)},
		{"expires_at", !equalExpiry(before.ExpiresAt, after.ExpiresAt)},
		{"match_expression", !equalMatchExpression(before.Match, after.Match)},
		{"action", complete && oldAction != newAction},
	} {
		if check.changed {
			fields = append(fields, check.field)
		}
	}
	return fields, complete
}

func equalMatchExpression(before, after *api.EdgeRuleMatchExpr) bool {
	if before == nil || after == nil {
		return before == after
	}
	return before.Field == after.Field && before.Op == after.Op && before.List == after.List &&
		equalMatchValues(before, after) &&
		equalMatchExpression(before.Not, after.Not) &&
		equalMatchChildren(before.All, after.All) && equalMatchChildren(before.Any, after.Any)
}

func equalMatchValues(before, after *api.EdgeRuleMatchExpr) bool {
	if before.Op != "in" && before.Op != "not_in" {
		return before.Value == after.Value && slices.Equal(before.Values, after.Values)
	}
	values := func(expr *api.EdgeRuleMatchExpr) []string {
		if expr.Value != "" {
			return []string{expr.Value}
		}
		return expr.Values
	}
	left, right := values(before), values(after)
	return !slices.ContainsFunc(left, func(value string) bool { return !slices.Contains(right, value) }) &&
		!slices.ContainsFunc(right, func(value string) bool { return !slices.Contains(left, value) })
}

// Both all and any match independently of the order of their children.
func equalMatchChildren(before, after []api.EdgeRuleMatchExpr) bool {
	if len(before) != len(after) {
		return false
	}
	for i := range before {
		if !equalMatchExpression(&before[i], &after[i]) {
			remaining := slices.Clone(after[i:])
			for j := i; j < len(before); j++ {
				pos := slices.IndexFunc(remaining, func(candidate api.EdgeRuleMatchExpr) bool {
					return equalMatchExpression(&before[j], &candidate)
				})
				if pos < 0 {
					return false
				}
				last := len(remaining) - 1
				remaining[pos] = remaining[last]
				remaining = remaining[:last]
			}
			return true
		}
	}
	return true
}

func equalExpiry(before, after *time.Time) bool {
	if before == nil || after == nil {
		return before == after
	}
	return before.Equal(*after)
}

func headerConditions(headers map[string]string) []string {
	conditions := make([]string, 0, len(headers))
	for name, value := range headers {
		conditions = append(conditions, strings.ToLower(name)+"\x00"+value)
	}
	slices.Sort(conditions)
	return conditions
}

func ruleSummary(rule api.EdgeRuleResponse) *api.ReleaseDiffRouteRule {
	out := &api.ReleaseDiffRouteRule{
		Kind: rule.Kind, MatchPath: rule.MatchPath, MatchMethods: methods(rule.MatchMethods),
		HostScoped:           rule.MatchHost != "" && rule.MatchHost != "*" && rule.MatchHost != api.EdgeRuleAppHosts,
		HeaderConditionCount: len(rule.MatchHeaders), Priority: rule.Priority, Enabled: rule.Enabled,
	}
	switch rule.ValidateMode {
	case "observe", "warn", "block":
		if rule.Kind == "validate" {
			out.ValidationMode = rule.ValidateMode
		}
	}
	if rule.Kind == "throttle" {
		var action struct {
			Throttle *api.EdgeRuleThrottleAction `json:"throttle"`
		}
		if json.Unmarshal(rule.Action, &action) == nil && action.Throttle != nil && action.Throttle.RequestsPerSecond > 0 {
			out.RequestsPerSecond = &action.Throttle.RequestsPerSecond
		}
	}
	return out
}

func methods(values []string) []string {
	out := make([]string, 0, len(values))
	for _, method := range values {
		if normalized := strings.ToUpper(strings.TrimSpace(method)); normalized != "" {
			out = append(out, normalized)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// ActionDigest fingerprints a recipe with canonical object ordering while
// preserving numeric precision. The fingerprint stays inside the comparison.
func ActionDigest(action json.RawMessage) ([32]byte, bool) {
	decoder := json.NewDecoder(bytes.NewReader(action))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return [32]byte{}, false
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return [32]byte{}, false
	}
	canonical, err := json.Marshal(value)
	if err != nil {
		return [32]byte{}, false
	}
	return sha256.Sum256(canonical), true
}
