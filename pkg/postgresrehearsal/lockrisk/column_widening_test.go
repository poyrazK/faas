package lockrisk

import "testing"

func TestReviewColumnWidening(t *testing.T) {
	const candidate = "-- widen the quantity\nALTER TABLE sales.orders ALTER COLUMN quantity TYPE bigint;"
	const base = "CREATE TABLE sales.orders (id integer, quantity integer NULL, PRIMARY KEY (id));"
	draft, line, code := ReviewColumnWidening(candidate, []string{base})
	if code != "" || line != 2 || draft.Schema != "sales" || draft.Table != "orders" ||
		draft.Column != "quantity" || draft.Shadow != "quantity_bigint" || draft.PrimaryKey != "id" {
		t.Fatalf("unexpected staged target: %+v, line %d, code %q", draft, line, code)
	}
	for _, tc := range []struct{ name, candidate, base, code string }{
		{"narrowing", "ALTER TABLE sales.orders ALTER COLUMN quantity TYPE smallint", base, "column_widening_statement_unsupported"},
		{"using expression", "ALTER TABLE sales.orders ALTER COLUMN quantity TYPE bigint USING quantity::bigint", base, "column_widening_statement_unsupported"},
		{"compound migration", candidate + " SELECT 1;", base, "column_widening_statement_unsupported"},
		{"missing primary key", candidate, "CREATE TABLE sales.orders (id integer, quantity integer);", "column_widening_primary_key_required"},
		{"partitioned table", candidate, base[:len(base)-1] + " PARTITION BY RANGE (id);", "column_widening_base_schema_unavailable"},
		{"indexed quantity", candidate, base + " CREATE INDEX quantity_idx ON sales.orders(quantity);", "column_widening_column_dependencies"},
		{"shadow collision", candidate, "CREATE TABLE sales.orders (id integer PRIMARY KEY, quantity integer, quantity_bigint bigint);", "column_widening_shadow_unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, code := ReviewColumnWidening(tc.candidate, []string{tc.base}); code != tc.code {
				t.Fatalf("wanted %q, got %q", tc.code, code)
			}
		})
	}
}
