package api_test

import (
	"encoding/json"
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
	// Every field within its own bound, the whole filter over the byte cap the
	// database CHECK would otherwise refuse with an outage-looking error.
	large := api.AppWebhookDataChange{}
	for range api.AppWebhookDataChangeRulesMax {
		when := map[string]json.RawMessage{}
		for c := range api.AppWebhookDataChangeWhenMax {
			when[string(rune('a'+c))] = json.RawMessage(`"` + strings.Repeat("x", api.AppWebhookDataChangeWhenValueMaxBytes-2) + `"`)
		}
		large.Rules = append(large.Rules, api.AppWebhookDataChangeRule{Table: "api.orders", When: when})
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
		{"when values", whenRule(map[string]string{"status": `"paid"`, "total": `10.5`, "archived": `false`, "note": `null`}), ""},
		{"when an object", whenRule(map[string]string{"meta": `{"a":1}`}), "string, number, boolean or null"},
		{"when an array", whenRule(map[string]string{"tags": `["a"]`}), "string, number, boolean or null"},
		{"when a bad column", whenRule(map[string]string{"a b": `1`}), "invalid column"},
		{"when too many", whenRule(map[string]string{"a": `1`, "b": `1`, "c": `1`, "d": `1`, "e": `1`, "f": `1`, "g": `1`, "h": `1`, "i": `1`}), "at most 8 columns"},
		{"when too long", whenRule(map[string]string{"a": `"` + strings.Repeat("x", 300) + `"`}), "at most 256 bytes"},
		{"a filter over its byte cap", large, "at most 8192 bytes"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.in.Validate()
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("Validate() = %v, want %q", err, tc.want)
			}
		})
	}
}

func whenRule(values map[string]string) api.AppWebhookDataChange {
	when := map[string]json.RawMessage{}
	for k, v := range values {
		when[k] = json.RawMessage(v)
	}
	return api.AppWebhookDataChange{Rules: []api.AppWebhookDataChangeRule{{Table: "api.orders", When: when}}}
}

func change(changed []string, row string) api.DataAPIChangeData {
	data := api.DataAPIChangeData{Changed: changed}
	if row != "" {
		_ = json.Unmarshal([]byte(row), &data.New)
		_ = json.Unmarshal([]byte(row), &data.Old)
	}
	return data
}

func TestAppWebhookDataChangeMatchesValues(t *testing.T) {
	paid := whenRule(map[string]string{"status": `"paid"`, "total": `10`})
	paid.Rules[0].Ops = []string{"update", "delete"}
	paid.Rules[0].Changed = []string{"status"}
	for _, tc := range []struct {
		name string
		typ  string
		data api.DataAPIChangeData
		want bool
	}{
		{"became paid", "api.orders.updated", change([]string{"status"}, `{"status":"paid","total":10.0}`), true},
		{"numbers compare by value", "api.orders.updated", change([]string{"status"}, `{"status":"paid","total":1e1}`), true},
		{"another status", "api.orders.updated", change([]string{"status"}, `{"status":"new","total":10}`), false},
		{"a string is not a number", "api.orders.updated", change([]string{"status"}, `{"status":"paid","total":"10"}`), false},
		{"status unchanged", "api.orders.updated", change([]string{"note"}, `{"status":"paid","total":10}`), false},
		{"keys-only payload", "api.orders.updated", change([]string{"status"}, ""), false},
		{"a paid order deleted", "api.orders.deleted", change(nil, `{"status":"paid","total":10}`), true},
	} {
		if got := paid.Matches(tc.typ, tc.data); got != tc.want {
			t.Errorf("%s: Matches = %v, want %v", tc.name, got, tc.want)
		}
	}
	null := whenRule(map[string]string{"shipped_at": `null`})
	if !null.Matches("api.orders.inserted", change(nil, `{"shipped_at":null}`)) || null.Matches("api.orders.inserted", change(nil, `{}`)) {
		t.Error("null matches a null column, not a missing one")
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
		if got := d.Matches(tc.typ, api.DataAPIChangeData{Changed: tc.changed}); got != tc.want {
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
