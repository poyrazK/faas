package postgresrehearsal

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/postgresrehearsal/lockrisk"
)

func TestParseStagedWriterCases(t *testing.T) {
	table := lockrisk.ColumnWidening{Schema: "shop", Table: "orders"}
	valid := StagedWriterCase{Name: "checkout", WriteSQL: "UPDATE shop.orders SET quantity = 1", ReadSQL: "SELECT true"}
	config := func(items ...StagedWriterCase) string {
		t.Helper()
		data, err := json.Marshal(map[string]any{"cases": items})
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	cases, err := ParseStagedWriterCases([]byte(config(valid)), table)
	if err != nil || len(cases) != 1 || cases[0].Name != valid.Name || cases[0].table.Sanitize() != `"shop"."orders"` {
		t.Fatalf("unexpected writer cases: %+v (%v)", cases, err)
	}
	for _, invalid := range []struct {
		name, config string
	}{
		{"empty", `{"cases":[]}`},
		{"duplicate name", config(valid, valid)},
		{"unknown property", `{"cases":[],"unexpected":true}`},
		{"extra JSON", config(valid) + "{}"},
		{"too large", config(valid) + strings.Repeat(" ", MaxStagedWriterConfigBytes)},
		{"case name", config(StagedWriterCase{Name: "bad name", WriteSQL: valid.WriteSQL, ReadSQL: valid.ReadSQL})},
		{"other table", config(StagedWriterCase{Name: "other", WriteSQL: "UPDATE shop.other SET quantity = 1", ReadSQL: valid.ReadSQL})},
		{"other schema", config(StagedWriterCase{Name: "other", WriteSQL: "UPDATE public.orders SET quantity = 1", ReadSQL: valid.ReadSQL})},
		{"multiple writes", config(StagedWriterCase{Name: "other", WriteSQL: valid.WriteSQL + "; COMMIT;", ReadSQL: valid.ReadSQL})},
		{"transaction control", config(StagedWriterCase{Name: "other", WriteSQL: "COMMIT", ReadSQL: valid.ReadSQL})},
		{"delete", config(StagedWriterCase{Name: "other", WriteSQL: "DELETE FROM shop.orders", ReadSQL: valid.ReadSQL})},
		{"mutating assertion", config(StagedWriterCase{Name: "other", WriteSQL: valid.WriteSQL, ReadSQL: "WITH gone AS (DELETE FROM shop.orders RETURNING id) SELECT true"})},
	} {
		t.Run(invalid.name, func(t *testing.T) {
			if _, err := ParseStagedWriterCases([]byte(invalid.config), table); err == nil {
				t.Fatal("accepted an invalid writer fixture")
			}
		})
	}
}
