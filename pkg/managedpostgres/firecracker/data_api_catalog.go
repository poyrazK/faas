package firecracker

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
)

var _ managedpostgres.DataAPICatalogPreviewer = (*Provider)(nil)
var _ managedpostgres.SchemaReader = (*Provider)(nil)
var _ managedpostgres.RelationSchemaReader = (*Provider)(nil)
var _ managedpostgres.MigrationSchemaReader = (*Provider)(nil)

// PreviewDataAPICatalog runs only the fixed metadata query.
func (p *Provider) PreviewDataAPICatalog(ctx context.Context, databaseID string) (managedpostgres.ReadOnlyQueryResult, error) {
	return p.readFixedCatalog(ctx, databaseID, api.DataAPICatalogPreviewSQL)
}

func (p *Provider) ReadSchema(ctx context.Context, databaseID string) (managedpostgres.ReadOnlyQueryResult, error) {
	return p.readFixedCatalog(ctx, databaseID, api.ManagedPostgresSchemaSQL)
}

func (p *Provider) ReadRelationSchema(ctx context.Context, databaseID, relation string) (managedpostgres.ReadOnlyQueryResult, error) {
	return p.readFixedCatalog(ctx, databaseID, api.ManagedPostgresRelationSchemaSQL, relation)
}

func (p *Provider) ReadMigrationSchema(ctx context.Context, databaseID string) (managedpostgres.ReadOnlyQueryResult, error) {
	return p.readFixedCatalog(ctx, databaseID, api.ManagedPostgresMigrationSchemaSQL)
}

func (p *Provider) readFixedCatalog(ctx context.Context, databaseID, sql string, args ...any) (managedpostgres.ReadOnlyQueryResult, error) {
	conn, _, err := p.connectAgentQuery(ctx, databaseID)
	if err != nil {
		return managedpostgres.ReadOnlyQueryResult{}, err
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	result, err := managedpostgres.RunReadOnlyStatement(ctx, conn, managedpostgres.ReadOnlyQueryRequest{SQL: sql, Args: args, MaxRows: managedpostgres.QueryMaxRows, MaxBytes: managedpostgres.QueryMaxValueBytes})
	if err != nil {
		return managedpostgres.ReadOnlyQueryResult{}, managedpostgres.ErrUnavailable
	}
	return result, nil
}
