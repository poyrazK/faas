// adr: 20261216175400
package agents

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func (a *PostgresAccess) binding(ctx context.Context, app state.App, id string, migration bool) (PostgresBinding, error) {
	rows, err := a.Bindings(ctx, app)
	if err != nil {
		return PostgresBinding{}, err
	}
	var found PostgresBinding
	for _, b := range rows {
		if b.ID != id || b.BindingID == "" || migration && b.Access != "migration" {
			continue
		}
		if migration && found.BindingID != "" {
			return PostgresBinding{}, state.ErrConflict
		}
		if found.BindingID == "" || b.BindingID < found.BindingID {
			found = b
		}
	}
	if found.BindingID == "" {
		return PostgresBinding{}, state.ErrNotFound
	}
	return found, nil
}

func (a *PostgresAccess) read(ctx context.Context, g CallbackToken, inv rapInvocation, app state.App, args postgresArgs) (any, error) {
	if inv.Operation == pgList {
		rows, err := a.Bindings(ctx, app)
		if err != nil {
			return nil, err
		}
		slices.SortFunc(rows, func(x, y PostgresBinding) int {
			if n := strings.Compare(x.Name, y.Name); n != 0 {
				return n
			}
			return strings.Compare(x.BindingID, y.BindingID)
		})
		items := []map[string]any{}
		for _, b := range rows {
			items = append(items, map[string]any{"database_id": b.ID, "name": b.Name, "access": b.Access})
		}
		result := inventoryResult("bindings", items, args.Offset)
		result["app"], result["scope"] = app.Slug, api.DefaultEnvScope
		return result, nil
	}
	b, err := a.binding(ctx, app, args.Database, false)
	if err != nil {
		return nil, err
	}
	result, err := a.inspect(ctx, g, inv, args)
	if err != nil {
		return nil, err
	}
	// A binding can be removed while a provider wakes up or runs a query.
	fresh, err := a.binding(ctx, app, args.Database, false)
	if err != nil || b != fresh {
		return nil, state.ErrNotFound
	}
	return result, nil
}

func (a *PostgresAccess) inspect(ctx context.Context, g CallbackToken, inv rapInvocation, args postgresArgs) (any, error) {
	id := args.Database
	switch inv.Operation {
	case pgSchema:
		rows, truncated, err := a.schemaRows(ctx, id)
		if err != nil {
			return nil, err
		}
		if args.Relation != "" {
			rows = slices.DeleteFunc(rows, func(r schemaRow) bool { return r.Relation != args.Relation })
		}
		return schemaPage(g, inv, id, rows, args.Offset, truncated), nil
	case pgQuery:
		if a.Query == nil {
			break
		}
		q, err := a.Query(ctx, id, api.ManagedPostgresQueryRequest{SQL: args.SQL, MaxRows: args.MaxRows})
		if err != nil || q.DatabaseID != id || len(q.Rows) > args.MaxRows || q.RowCount != len(q.Rows) {
			break
		}
		for _, row := range q.Rows {
			if len(row) != len(q.Columns) {
				return nil, state.ErrNotFound
			}
		}
		return queryPage(g, inv, q), nil
	case pgInsights:
		v, err := a.Insights(ctx, id, time.Duration(args.Since)*time.Second)
		if err != nil || v.DatabaseID != id {
			break
		}
		slices.SortStableFunc(v.Queries, func(x, y api.ManagedPostgresQueryInsight) int {
			return cmp.Compare(y.TotalExecutionMS, x.TotalExecutionMS)
		})
		more := len(v.Queries) > inventoryPage
		v.Queries = v.Queries[:min(len(v.Queries), inventoryPage)]
		return map[string]any{"insights": v, "more_queries": more}, nil
	case pgHealth:
		v, err := a.Health(ctx, id, args.Sort)
		if err != nil || v.DatabaseID != id || v.Sample != nil && len(v.Sample.Tables) > 4 {
			break
		}
		return v, nil
	}
	return nil, state.ErrNotFound
}

// Check the actual escaped RAP envelope and never cut a value in half.
// Do not reissue the query to obtain a smaller page.
func postgresFits(g CallbackToken, inv rapInvocation, v any) bool {
	raw, err := json.Marshal(v)
	if err != nil {
		return false
	}
	_, p := toolResultPost(g, inv, string(raw))
	return p == nil
}

func queryPage(g CallbackToken, inv rapInvocation, q api.ManagedPostgresQueryResponse) any {
	for !postgresFits(g, inv, q) {
		if len(q.Rows) == 0 {
			return map[string]any{"status": "columns_too_large", "truncated": true}
		}
		q.Rows = q.Rows[:len(q.Rows)-1]
		q.RowCount = len(q.Rows)
		q.Truncated = true
	}
	return q
}

type schemaRow struct {
	Kind       string `json:"kind"`
	Relation   string `json:"relation"`
	Name       string `json:"name"`
	Definition string `json:"definition"`
}

func (a *PostgresAccess) schemaRows(ctx context.Context, id string) ([]schemaRow, bool, error) {
	if a.Schema == nil {
		return nil, false, state.ErrNotFound
	}
	q, err := a.Schema(ctx, id)
	if err != nil {
		return nil, false, err
	}
	return parsePostgresCatalog(id, q)
}

func parsePostgresCatalog(id string, q api.ManagedPostgresQueryResponse) ([]schemaRow, bool, error) {
	if q.DatabaseID != id || len(q.Columns) != 4 || q.RowCount != len(q.Rows) {
		return nil, false, state.ErrNotFound
	}
	for i, name := range []string{"kind", "relation", "name", "definition"} {
		if q.Columns[i].Name != name {
			return nil, false, state.ErrNotFound
		}
	}
	rows := make([]schemaRow, 0, len(q.Rows))
	for _, r := range q.Rows {
		if len(r) != 4 || slices.Contains(r, nil) {
			return nil, false, state.ErrNotFound
		}
		rows = append(rows, schemaRow{*r[0], *r[1], *r[2], *r[3]})
	}
	// Native catalog reads have no ordering guarantee.
	slices.SortFunc(rows, func(x, y schemaRow) int {
		return cmp.Or(strings.Compare(x.Relation, y.Relation), strings.Compare(x.Kind, y.Kind), strings.Compare(x.Name, y.Name), strings.Compare(x.Definition, y.Definition))
	})
	return rows, q.Truncated, nil
}

func schemaPage(g CallbackToken, inv rapInvocation, id string, rows []schemaRow, offset int, truncated bool) any {
	start := min(offset, len(rows))
	for end := min(start+inventoryPage, len(rows)); end >= start; end-- {
		out := map[string]any{"database_id": id, "items": rows[start:end], "catalog_truncated": truncated}
		if end < len(rows) {
			out["next_offset"] = end
		}
		if end == start && end < len(rows) {
			out["next_offset"] = end + 1
			out["entry_too_large"] = true
		}
		if postgresFits(g, inv, out) {
			return out
		}
	}
	return nil
}
