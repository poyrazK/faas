package promotion

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/postgresschema"
	"github.com/onebox-faas/faas/pkg/state"
	"golang.org/x/sync/errgroup"
)

type postgresSchemaReader interface {
	DatabaseOwnership(context.Context, string) (managedpostgres.Database, error)
	ReadSchema(context.Context, managedpostgres.Database) (managedpostgres.ReadOnlyQueryResult, error)
}

func UnknownPostgresSchema(code, nextStep string) api.ProjectPromotionPostgresSchemaGate {
	return api.ProjectPromotionPostgresSchemaGate{
		Status: "unknown", Code: code, NextStep: nextStep, Databases: []api.ProjectPromotionPostgresSchemaRow{},
	}
}

// CheckPostgresSchema evaluates a reviewed manifest against the destination
// inventory. The preview response carries verdicts and database IDs only.
func CheckPostgresSchema(ctx context.Context, target PostgresRecoveryTarget, store state.Store, inventory postgresRecoveryInventory, reader postgresSchemaReader, manifest api.ProjectPromotionPostgresSchemaManifest) api.ProjectPromotionPostgresSchemaGate {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	bindings, incomplete := readPostgresRecoveryBindings(ctx, target, store, inventory)
	unavailable := UnknownPostgresSchema("postgres_schema_inventory_unavailable", "Verify the destination PostgreSQL bindings and retry preflight.")
	if incomplete {
		return unavailable
	}
	expected := make(map[string]string, len(manifest.Databases))
	for _, baseline := range manifest.Databases {
		expected[baseline.DatabaseID] = baseline.SHA256
	}
	rows := schemaInventoryRows(bindings, expected)
	if slices.ContainsFunc(rows, func(row api.ProjectPromotionPostgresSchemaRow) bool { return row.Code != "" }) {
		result := UnknownPostgresSchema("postgres_schema_inventory_mismatch", "Review the destination bindings and rebuild the manifest from approved snapshots.")
		for i := range rows {
			if rows[i].Code == "" {
				rows[i].Code = "postgres_schema_unchecked"
			}
		}
		result.Databases = rows
		return result
	}

	var checks errgroup.Group
	checks.SetLimit(4)
	for i := range rows {
		id := rows[i].DatabaseID
		checks.Go(func() error {
			rows[i] = checkPostgresSchemaDatabase(ctx, target, reader, id, expected[id], bindings[id])
			return nil
		})
	}
	_ = checks.Wait()
	if slices.ContainsFunc(rows, func(row api.ProjectPromotionPostgresSchemaRow) bool {
		return row.Code == api.CodePostgresSchemaCatalogLimit
	}) {
		result := UnknownPostgresSchema(api.CodePostgresSchemaCatalogLimit, "A destination schema exceeds the catalog size limit. Review the affected database before preparing a new plan.")
		result.Databases = rows
		return result
	}
	if slices.ContainsFunc(rows, func(row api.ProjectPromotionPostgresSchemaRow) bool { return row.Status == "unknown" }) {
		result := UnknownPostgresSchema("postgres_schema_evidence_unavailable", "Verify the affected database and retry preflight.")
		result.Databases = rows
		return result
	}
	if slices.ContainsFunc(rows, func(row api.ProjectPromotionPostgresSchemaRow) bool { return row.Status == "drift" }) {
		return api.ProjectPromotionPostgresSchemaGate{
			Status: "drift", Code: "postgres_schema_drift", Databases: rows,
			NextStep: "Run postgres schema check on the affected database and review the drift.",
		}
	}
	current, incomplete := readPostgresRecoveryBindings(ctx, target, store, inventory)
	if incomplete || !maps.EqualFunc(bindings, current, slices.Equal[[]api.ProjectPromotionRecoveryBinding]) {
		return unavailable
	}
	return api.ProjectPromotionPostgresSchemaGate{
		Status: "match", Code: "postgres_schema_matches_baselines", Databases: rows,
		NextStep: "Continue with the normal promotion approval and execution.",
	}
}

func schemaInventoryRows(bindings map[string][]api.ProjectPromotionRecoveryBinding, expected map[string]string) []api.ProjectPromotionPostgresSchemaRow {
	rows := make([]api.ProjectPromotionPostgresSchemaRow, 0, len(bindings))
	for id := range bindings {
		row := api.ProjectPromotionPostgresSchemaRow{DatabaseID: id, Status: "unknown"}
		if _, present := expected[id]; !present {
			row.Code = "postgres_schema_baseline_missing"
		}
		rows = append(rows, row)
	}
	for id := range expected {
		if _, bound := bindings[id]; !bound {
			rows = append(rows, api.ProjectPromotionPostgresSchemaRow{
				DatabaseID: id, Status: "unknown", Code: "postgres_schema_database_not_bound",
			})
		}
	}
	slices.SortFunc(rows, func(a, b api.ProjectPromotionPostgresSchemaRow) int {
		return cmp.Compare(a.DatabaseID, b.DatabaseID)
	})
	return rows
}

func checkPostgresSchemaDatabase(ctx context.Context, target PostgresRecoveryTarget, reader postgresSchemaReader, id, digest string, bindings []api.ProjectPromotionRecoveryBinding) api.ProjectPromotionPostgresSchemaRow {
	row := api.ProjectPromotionPostgresSchemaRow{DatabaseID: id, Status: "unknown", Code: "postgres_schema_catalog_unavailable"}
	if slices.ContainsFunc(bindings, func(binding api.ProjectPromotionRecoveryBinding) bool { return binding.State != "ready" }) {
		row.Code = "postgres_schema_binding_not_ready"
		return row
	}
	db, err := reader.DatabaseOwnership(ctx, id)
	if err != nil || db.ID != id || !ownsPostgresRecoveryDatabase(target, db) {
		return row
	}
	raw, err := reader.ReadSchema(ctx, db)
	if err != nil {
		return row
	}
	if raw.Truncated {
		row.Code = api.CodePostgresSchemaCatalogLimit
		return row
	}
	catalog := api.ManagedPostgresQueryResponse{DatabaseID: id, Rows: raw.Rows, RowCount: raw.RowCount}
	for _, column := range raw.Columns {
		catalog.Columns = append(catalog.Columns, api.ManagedPostgresQueryColumn{Name: column.Name, Type: column.Type})
	}
	objects, err := postgresschema.ParseCatalog(id, catalog)
	if err != nil {
		row.Code = "postgres_schema_catalog_incomplete"
		return row
	}
	if postgresschema.Digest(objects) != digest {
		row.Status, row.Code = "drift", "postgres_schema_drift"
		return row
	}
	row.Status, row.Code = "match", "postgres_schema_matches_baseline"
	return row
}
