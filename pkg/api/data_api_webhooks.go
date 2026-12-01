package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/lazyregexp"
)

// DataAPIChangeWebhookEvent is the app webhook event for Data API row
// changes (ADR-20261129210000). A subscription selects it together with
// data_change rules; an empty event filter never includes it.
const DataAPIChangeWebhookEvent = "data_api.change"

// DataAPIChangeOps are the operations a data_change rule can select, as the
// change event's data.op names them.
var DataAPIChangeOps = []string{"insert", "update", "delete"}

// AppWebhookDataChange selects which Data API row changes a webhook
// receives. A change is delivered when any rule matches it.
type AppWebhookDataChange struct {
	Rules []AppWebhookDataChangeRule `json:"rules"`
}

// AppWebhookDataChangeRule matches one table's changes. Ops empty matches
// every operation. Changed, when set, limits updates to those that changed
// at least one of the columns; inserts and deletes are unaffected. When,
// when set, requires the row to hold these values: the new row for inserts
// and updates, the old row for deletes (ADR-20261130140000).
type AppWebhookDataChangeRule struct {
	Table   string                     `json:"table"`
	Ops     []string                   `json:"ops,omitempty"`
	Changed []string                   `json:"changed,omitempty"`
	When    map[string]json.RawMessage `json:"when,omitempty"`
}

// DataAPIChangeData is the part of a change event's data the rules read.
type DataAPIChangeData struct {
	Changed []string                   `json:"changed"`
	New     map[string]json.RawMessage `json:"new"`
	Old     map[string]json.RawMessage `json:"old"`
}

var dataAPIChangeRelation = lazyregexp.New(`^[A-Za-z_][A-Za-z0-9_$]{0,62}\.[A-Za-z_][A-Za-z0-9_$]{0,62}$`)
var dataAPIChangeColumn = lazyregexp.New(`^[A-Za-z_][A-Za-z0-9_$]{0,62}$`)

// Validate checks the rules' bounds and vocabulary.
func (d AppWebhookDataChange) Validate() error {
	if len(d.Rules) == 0 || len(d.Rules) > AppWebhookDataChangeRulesMax {
		return fmt.Errorf("data_change holds 1–%d rules, got %d", AppWebhookDataChangeRulesMax, len(d.Rules))
	}
	for i, rule := range d.Rules {
		if !dataAPIChangeRelation.MatchString(rule.Table) {
			return fmt.Errorf("data_change.rules[%d].table must be SCHEMA.TABLE, got %q", i, rule.Table)
		}
		for _, op := range rule.Ops {
			if !slices.Contains(DataAPIChangeOps, op) {
				return fmt.Errorf("data_change.rules[%d].ops must be insert, update or delete, got %q", i, op)
			}
		}
		if hasDuplicate(rule.Ops) {
			return fmt.Errorf("data_change.rules[%d].ops repeats an operation", i)
		}
		if len(rule.Changed) > AppWebhookDataChangeColumnsMax {
			return fmt.Errorf("data_change.rules[%d].changed holds at most %d columns, got %d", i, AppWebhookDataChangeColumnsMax, len(rule.Changed))
		}
		for _, column := range rule.Changed {
			if !dataAPIChangeColumn.MatchString(column) {
				return fmt.Errorf("data_change.rules[%d].changed has an invalid column name %q", i, column)
			}
		}
		if hasDuplicate(rule.Changed) {
			return fmt.Errorf("data_change.rules[%d].changed repeats a column", i)
		}
		if len(rule.Changed) > 0 && len(rule.Ops) > 0 && !slices.Contains(rule.Ops, "update") {
			return fmt.Errorf("data_change.rules[%d].changed applies to updates; add update to ops", i)
		}
		if err := validateDataChangeWhen(rule.When); err != nil {
			return fmt.Errorf("data_change.rules[%d].when %w", i, err)
		}
	}
	encoded, err := json.Marshal(d)
	if err != nil {
		return fmt.Errorf("data_change cannot be encoded: %w", err)
	}
	if len(encoded) > AppWebhookDataChangeMaxBytes {
		return fmt.Errorf("data_change is at most %d bytes of JSON, got %d; split the rules across webhooks", AppWebhookDataChangeMaxBytes, len(encoded))
	}
	return nil
}

func validateDataChangeWhen(when map[string]json.RawMessage) error {
	if len(when) > AppWebhookDataChangeWhenMax {
		return fmt.Errorf("holds at most %d columns, got %d", AppWebhookDataChangeWhenMax, len(when))
	}
	for column, value := range when {
		if !dataAPIChangeColumn.MatchString(column) {
			return fmt.Errorf("has an invalid column name %q", column)
		}
		if len(value) > AppWebhookDataChangeWhenValueMaxBytes || !scalarJSON(value) {
			return fmt.Errorf("%s must be a string, number, boolean or null of at most %d bytes", column, AppWebhookDataChangeWhenValueMaxBytes)
		}
	}
	return nil
}

func scalarJSON(value json.RawMessage) bool {
	var v any
	if err := json.Unmarshal(value, &v); err != nil {
		return false
	}
	switch v.(type) {
	case string, float64, bool, nil:
		return true
	}
	return false
}

// Matches reports whether a change event of this type ("SCHEMA.TABLE.updated")
// with this data matches any rule.
func (d AppWebhookDataChange) Matches(eventType string, data DataAPIChangeData) bool {
	relation, op, ok := DataAPIChangeEventRelationOp(eventType)
	if !ok {
		return false
	}
	for _, rule := range d.Rules {
		if rule.Table != relation || len(rule.Ops) > 0 && !slices.Contains(rule.Ops, op) {
			continue
		}
		if op == "update" && len(rule.Changed) > 0 && !slices.ContainsFunc(rule.Changed, func(c string) bool { return slices.Contains(data.Changed, c) }) {
			continue
		}
		row := data.New
		if op == "delete" {
			row = data.Old
		}
		if rowHolds(row, rule.When) {
			return true
		}
	}
	return false
}

// rowHolds reports whether the row has every value. A row the event left
// out (keys-only payloads, truncated rows) holds none.
func rowHolds(row, when map[string]json.RawMessage) bool {
	for column, want := range when {
		got, ok := row[column]
		if !ok || !sameScalar(got, want) {
			return false
		}
	}
	return true
}

// sameScalar compares JSON scalars: numbers by value, the rest exactly.
func sameScalar(a, b json.RawMessage) bool {
	a, b = bytes.TrimSpace(a), bytes.TrimSpace(b)
	if bytes.Equal(a, b) {
		return true
	}
	var x, y any
	da, db := json.NewDecoder(bytes.NewReader(a)), json.NewDecoder(bytes.NewReader(b))
	da.UseNumber()
	db.UseNumber()
	if da.Decode(&x) != nil || db.Decode(&y) != nil {
		return false
	}
	switch xv := x.(type) {
	case json.Number:
		yv, ok := y.(json.Number)
		if !ok {
			return false
		}
		rx, okx := new(big.Rat).SetString(xv.String())
		ry, oky := new(big.Rat).SetString(yv.String())
		return okx && oky && rx.Cmp(ry) == 0
	case string:
		yv, ok := y.(string)
		return ok && xv == yv
	}
	return false
}

// DataAPIChangeEventRelationOp splits a change event type into its relation
// and operation: "api.orders.updated" is ("api.orders", "update").
func DataAPIChangeEventRelationOp(eventType string) (relation, op string, ok bool) {
	for _, suffix := range [...]struct{ suffix, op string }{{".inserted", "insert"}, {".updated", "update"}, {".deleted", "delete"}} {
		if rest, found := strings.CutSuffix(eventType, suffix.suffix); found {
			return rest, suffix.op, rest != ""
		}
	}
	return "", "", false
}

// ErrAppWebhookDataChangeCoupling explains the pairing of the event and rules.
var ErrAppWebhookDataChangeCoupling = errors.New("data_change rules go with the data_api.change event: select both or neither")

// DataAPIChangeWebhookPayload is a data_api.change delivery's payload: the
// change event the Data API published, so receivers deduplicate by id.
type DataAPIChangeWebhookPayload struct {
	ID   string `json:"id"`
	Type string `json:"type"`
	Time string `json:"time,omitempty"`
	// Data is the change: schema, table, op, key, new, old, changed,
	// sequence, txid (docs/data-api.md "Change hooks").
	Data any `json:"data"`
	// Test marks a sample delivery sent by `data-api hooks test`; it
	// describes no real change.
	Test bool `json:"test,omitempty"`
}

// DataAPIChangeWebhookTestRequest asks for a sample data_api.change
// delivery to one webhook (ADR-20261130140000). Table and op default to the
// webhook's first rule and its first operation.
type DataAPIChangeWebhookTestRequest struct {
	Table string `json:"table,omitempty"`
	Op    string `json:"op,omitempty"`
}

func hasDuplicate(values []string) bool {
	seen := make(map[string]struct{}, len(values))
	for _, v := range values {
		if _, ok := seen[v]; ok {
			return true
		}
		seen[v] = struct{}{}
	}
	return false
}
