package dataapievents

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

var dataAPIChangeTypeSuffix = map[string]string{"insert": ".inserted", "update": ".updated", "delete": ".deleted"}

// SamplePayload is the body of a test data_api.change delivery
// (ADR-20261130140000): a change of the rule's table that the rule matches,
// marked "test". It never describes a real row.
func SamplePayload(hook state.AppWebhook, req api.DataAPIChangeWebhookTestRequest, id string, now time.Time) (json.RawMessage, error) {
	if hook.DataChange == nil || len(hook.DataChange.Rules) == 0 {
		return nil, errors.New("this webhook has no data change rules; add one with `gregale data-api hooks subscribe`")
	}
	rule := hook.DataChange.Rules[0]
	if req.Table != "" {
		i := slices.IndexFunc(hook.DataChange.Rules, func(r api.AppWebhookDataChangeRule) bool { return r.Table == req.Table })
		if i < 0 {
			return nil, fmt.Errorf("this webhook has no rule for %s", req.Table)
		}
		rule = hook.DataChange.Rules[i]
	}
	op := req.Op
	switch {
	case op == "" && len(rule.Ops) > 0:
		op = rule.Ops[0]
	case op == "":
		op = "insert"
	case !slices.Contains(api.DataAPIChangeOps, op):
		return nil, errors.New("op must be insert, update or delete")
	case len(rule.Ops) > 0 && !slices.Contains(rule.Ops, op):
		return nil, fmt.Errorf("the rule for %s does not deliver %s", rule.Table, op)
	}
	schema, table, _ := strings.Cut(rule.Table, ".")
	row := map[string]json.RawMessage{"id": json.RawMessage(`0`)}
	for column, value := range rule.When {
		row[column] = value
	}
	data := map[string]any{"schema": schema, "table": table, "op": op, "key": map[string]int{"id": 0},
		"changed": []string{}, "sequence": 0, "txid": 0, "new": row, "old": nil}
	switch op {
	case "update":
		data["old"] = map[string]json.RawMessage{"id": json.RawMessage(`0`)}
		if len(rule.Changed) > 0 {
			data["changed"] = rule.Changed
		}
	case "delete":
		data["new"], data["old"] = nil, row
	}
	return json.Marshal(api.DataAPIChangeWebhookPayload{ID: id, Type: rule.Table + dataAPIChangeTypeSuffix[op],
		Time: now.UTC().Format(time.RFC3339Nano), Data: data, Test: true})
}
