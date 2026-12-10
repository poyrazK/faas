package promotion

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/postgresschema"
	"github.com/onebox-faas/faas/pkg/state"
)

type postgresSchemaInventoryFixture func(context.Context, state.AppResourceInventoryRequest) (state.AppResourceInventoryPage, error)

func (f postgresSchemaInventoryFixture) ResourceInventory(ctx context.Context, request state.AppResourceInventoryRequest) (state.AppResourceInventoryPage, error) {
	return f(ctx, request)
}

type postgresSchemaReaderFixture struct {
	owner managedpostgres.Database
	raw   managedpostgres.ReadOnlyQueryResult
	reads atomic.Int32
}

func (f *postgresSchemaReaderFixture) DatabaseOwnership(context.Context, string) (managedpostgres.Database, error) {
	return f.owner, nil
}

func (f *postgresSchemaReaderFixture) ReadSchema(context.Context, managedpostgres.Database) (managedpostgres.ReadOnlyQueryResult, error) {
	f.reads.Add(1)
	return f.raw, nil
}

func TestCheckPostgresSchemaUsesExactDestinationInventory(t *testing.T) {
	const dbID = "11111111-1111-4111-8111-111111111111"
	const otherDB = "22222222-2222-4222-8222-222222222222"
	target := PostgresRecoveryTarget{
		AccountID: "account", OrganizationID: "org", OrganizationSlug: "team", Environment: "production",
		ReleaseGraphMode: true, Apps: map[string]state.App{
			"api":    {ID: "api", AccountID: "account", OrgID: "org"},
			"worker": {ID: "worker", AccountID: "account", OrgID: "org"},
		},
	}
	manifest := api.ProjectPromotionPostgresSchemaManifest{
		SchemaVersion: 1, ProjectID: otherDB, EnvironmentID: otherDB,
		Databases: []api.ProjectPromotionPostgresSchemaBaseline{{DatabaseID: dbID,
			SHA256: postgresschema.Digest([]postgresschema.Object{
				{ObjectKey: postgresschema.ObjectKey{Kind: "relation", Relation: "orders"}, Definition: "r"},
				{ObjectKey: postgresschema.ObjectKey{Kind: "column", Relation: "orders", Name: "id"}, Definition: "bigint"},
			}),
		}},
	}
	for _, tc := range []struct {
		name, inventoryDB, column, org, want string
		truncated, moves, otherUnavailable   bool
		reads                                int32
	}{
		{name: "one catalog read for shared database", inventoryDB: dbID, column: "bigint", org: "org", want: "match", reads: 1},
		{name: "catalog drift", inventoryDB: dbID, column: "private-catalog-literal", org: "org", want: "drift", reads: 1},
		{name: "catalog drift with another unavailable database", inventoryDB: dbID, column: "private-catalog-literal", org: "org", want: "drift", otherUnavailable: true, reads: 1},
		{name: "partial catalog", inventoryDB: dbID, column: "bigint", org: "org", want: "unknown", truncated: true, reads: 1},
		{name: "mismatched bindings", inventoryDB: otherDB, column: "bigint", org: "org", want: "unknown"},
		{name: "wrong database owner", inventoryDB: dbID, column: "bigint", org: "other", want: "unknown"},
		{name: "binding changed while checking", inventoryDB: dbID, column: "bigint", org: "org", want: "unknown", moves: true, reads: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			baselines := manifest
			if tc.otherUnavailable {
				baselines.Databases = append([]api.ProjectPromotionPostgresSchemaBaseline(nil), manifest.Databases...)
				baselines.Databases = append(baselines.Databases, api.ProjectPromotionPostgresSchemaBaseline{
					DatabaseID: otherDB, SHA256: manifest.Databases[0].SHA256,
				})
			}
			lookups := 0
			inventory := postgresSchemaInventoryFixture(func(_ context.Context, request state.AppResourceInventoryRequest) (state.AppResourceInventoryPage, error) {
				if request.Scope != "production" || request.Kind != "databases" || request.OrgID != "org" {
					t.Fatalf("wrong inventory scope: %+v", request)
				}
				lookups++
				id := tc.inventoryDB
				if tc.otherUnavailable && request.AppID == "worker" {
					id = otherDB
				}
				if tc.moves && lookups > len(target.Apps) {
					id = otherDB
				}
				return state.AppResourceInventoryPage{Items: []api.AppResourceInventoryItem{{
					ID: id, AppID: request.AppID, Scope: request.Scope,
					Binding: &api.AppResourceInventoryBinding{
						ID: request.AppID + "-binding", DatabaseID: id, AppID: request.AppID, Scope: request.Scope, State: "ready",
					},
				}}}, nil
			})
			reader := &postgresSchemaReaderFixture{
				owner: managedpostgres.Database{ID: dbID, AccountID: "account", OrgID: tc.org},
				raw:   schemaCatalogFixture(tc.column, tc.truncated),
			}
			got := CheckPostgresSchema(t.Context(), target, nil, inventory, reader, baselines)
			if tc.otherUnavailable && (!got.RequiresReview() || got.Code != "postgres_schema_drift" ||
				len(got.Databases) != 2 || got.Databases[0].Status != "drift" ||
				got.Databases[1].Code != "postgres_schema_catalog_unavailable") {
				t.Fatalf("confirmed drift must require review while preserving the unavailable result: %+v", got)
			}
			if tc.truncated && (got.Code != api.CodePostgresSchemaCatalogLimit || !got.RequiresReview()) {
				t.Fatalf("truncated catalog must require review: %+v", got)
			}
			raw, err := json.Marshal(got)
			if err != nil || got.Status != tc.want || reader.reads.Load() != tc.reads ||
				strings.Contains(string(raw), "private-catalog-literal") || strings.Contains(string(raw), manifest.Databases[0].SHA256) {
				t.Fatalf("gate = %s, reads = %d, err = %v", raw, reader.reads.Load(), err)
			}
		})
	}
}

func schemaCatalogFixture(column string, truncated bool) managedpostgres.ReadOnlyQueryResult {
	records := [][]string{{"schema", "", "public", ""}, {"relation", "orders", "", "r"}, {"column", "orders", "id", column}}
	result := managedpostgres.ReadOnlyQueryResult{RowCount: len(records), Truncated: truncated}
	for _, name := range []string{"kind", "relation", "name", "definition"} {
		result.Columns = append(result.Columns, managedpostgres.QueryColumn{Name: name, Type: "text"})
	}
	for _, record := range records {
		row := make([]*string, len(record))
		for i := range record {
			row[i] = &record[i]
		}
		result.Rows = append(result.Rows, row)
	}
	return result
}
