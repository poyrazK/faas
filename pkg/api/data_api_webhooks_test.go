package api_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestAppWebhookDataChangeValidate(t *testing.T) {
	rule := func(table string, ops, changed []string) api.AppWebhookDataChange {
		return api.AppWebhookDataChange{Rules: []api.AppWebhookDataChangeRule{{Table: table, Ops: ops, Changed: changed}}}
	}
	many := api.AppWebhookDataChange{}
	for range api.AppWebhookDataChangeRulesMax + 1 {
		many.Rules = append(many.Rules, api.AppWebhookDataChangeRule{Table: "api.orders"})
	}
	columns := make([]string, api.AppWebhookDataChangeColumnsMax+1)
	for i := range columns {
		columns[i] = "c" + strings.Repeat("x", i)
	}
	for _, tc := range []struct {
		name string
		in   api.AppWebhookDataChange
		want string
	}{
		{"one table, every op", rule("api.orders", nil, nil), ""},
		{"updates of a column", rule("api.orders", []string{"update"}, []string{"status"}), ""},
		{"changed without ops limits updates", rule("api.orders", nil, []string{"status"}), ""},
		{"no rules", api.AppWebhookDataChange{}, "1–16 rules"},
		{"too many rules", many, "1–16 rules"},
		{"unqualified table", rule("orders", nil, nil), "SCHEMA.TABLE"},
		{"injection in table", rule("api.orders;drop", nil, nil), "SCHEMA.TABLE"},
		{"unknown op", rule("api.orders", []string{"truncate"}, nil), "insert, update or delete"},
		{"repeated op", rule("api.orders", []string{"insert", "insert"}, nil), "repeats an operation"},
		{"changed without update", rule("api.orders", []string{"insert"}, []string{"status"}), "add update to ops"},
		{"bad column", rule("api.orders", nil, []string{"a b"}), "invalid column"},
		{"repeated column", rule("api.orders", nil, []string{"a", "a"}), "repeats a column"},
		{"too many columns", rule("api.orders", nil, columns), "at most 32 columns"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.in.Validate()
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("Validate() = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestAppWebhookDataChangeMatches(t *testing.T) {
	d := api.AppWebhookDataChange{Rules: []api.AppWebhookDataChangeRule{
		{Table: "api.orders", Ops: []string{"update", "delete"}, Changed: []string{"status", "total"}},
		{Table: "api.users", Ops: []string{"insert"}},
		{Table: "audit.log"},
	}}
	for _, tc := range []struct {
		typ     string
		changed []string
		want    bool
	}{
		{"api.orders.updated", []string{"status"}, true},
		{"api.orders.updated", []string{"note", "total"}, true},
		{"api.orders.updated", []string{"note"}, false},
		{"api.orders.updated", nil, false},
		{"api.orders.deleted", nil, true}, // changed limits updates only
		{"api.orders.inserted", nil, false},
		{"api.users.inserted", nil, true},
		{"api.users.updated", []string{"email"}, false},
		{"audit.log.deleted", nil, true},
		{"api.other.inserted", nil, false},
		{"api.orders", nil, false},
		{".inserted", nil, false},
	} {
		if got := d.Matches(tc.typ, tc.changed); got != tc.want {
			t.Errorf("Matches(%q, %v) = %v, want %v", tc.typ, tc.changed, got, tc.want)
		}
	}
}

func TestDataAPIChangeWebhookEventIsSelectableAndReserved(t *testing.T) {
	if !slices.Contains(api.AllowedAppWebhookEvents, api.DataAPIChangeWebhookEvent) {
		t.Fatal("data_api.change is not a selectable app webhook event")
	}
	if !api.ReservedAppWebhookEvent(api.DataAPIChangeWebhookEvent) {
		t.Fatal("an app's own outbox events must not use data_api.change")
	}
}
