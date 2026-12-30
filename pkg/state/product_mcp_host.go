package state

import (
	"context"
	"strings"

	"github.com/onebox-faas/faas/pkg/productcontrol"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// ProductMCPRoute is a product app whose current catalog serves the customer
// MCP server (ADR-20261223083954), and the path it takes on the app's domains.
type ProductMCPRoute struct {
	Slug string
	Path string
	// AccountID is the account that owns the app: the subject of the
	// product_control flag.
	AccountID string
}

// ProductMCPHostReader resolves a public host to the product whose customer
// MCP server it serves: the app named slug (the label of a host under the
// apps domain; empty for any other host) or the app that owns the verified
// custom domain host. ErrNotFound when the host serves none.
type ProductMCPHostReader interface {
	ProductMCPRoute(ctx context.Context, slug, host string) (ProductMCPRoute, error)
}

func (s *pgCore) ProductMCPRoute(ctx context.Context, slug, host string) (ProductMCPRoute, error) {
	row, err := sqlc.New().ReadPublicHostProductMCP(ctx, s.pool, sqlc.ReadPublicHostProductMCPParams{Slug: slug, Host: host})
	if err != nil {
		return ProductMCPRoute{}, mapErr(err)
	}
	return ProductMCPRoute{Slug: row.Slug, Path: row.Path, AccountID: row.AccountID}, nil
}

func (m *MemStore) ProductMCPRoute(_ context.Context, slug, host string) (ProductMCPRoute, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.productLocked()
	for _, app := range m.apps {
		owned := slug != "" && app.Slug == slug
		for _, domain := range m.domains {
			owned = owned || host != "" && domain.AppID == app.ID && domain.EnvironmentID == "" && !domain.VerifiedAt.IsZero() && strings.EqualFold(domain.Domain, host)
		}
		catalog, ok := d.revisions[app.ID+"/"+d.heads[app.ID]]
		if !owned || !ok || app.Status == AppDeleted || !productcontrol.UsesCustomerMCP(catalog.Spec) || catalog.Spec.AuthApp == "" {
			continue
		}
		return ProductMCPRoute{Slug: app.Slug, Path: productcontrol.MCPPath(catalog.Spec.MCP), AccountID: app.AccountID}, nil
	}
	return ProductMCPRoute{}, ErrNotFound
}

var (
	_ ProductMCPHostReader = (*EdgeStore)(nil)
	_ ProductMCPHostReader = (*PgStore)(nil)
	_ ProductMCPHostReader = (*MemStore)(nil)
)
