package state

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

type productMCPHostTestStore interface {
	productPlanTestStore
	ProductMCPHostReader
	CreateCustomDomain(ctx context.Context, domain, appID, token string) (CustomDomain, error)
	AppByID(ctx context.Context, id string) (App, error)
}

func TestProductMCPRouteMemory(t *testing.T) {
	s := NewMemStore()
	productMCPRouteContract(t, s, func(domain string) {
		s.mu.Lock()
		defer s.mu.Unlock()
		d := s.domains[domain]
		d.VerifiedAt = time.Now()
		s.domains[domain] = d
	})
}

// adr: 20261223083954 — a custom domain bound to one project environment is
// not the product's own address, verified or not.
func TestProductMCPRouteSkipsEnvironmentDomain(t *testing.T) {
	s, ctx := NewMemStore(), t.Context()
	f := newProductPlanFixture(ctx, t, s)
	f.spec.MCP, f.spec.AuthApp = &api.ProductMCPPolicy{}, "product-auth"
	if _, err := s.PutProductCatalog(ctx, f.scope.AccountID, f.scope.AppID, f.spec); err != nil {
		t.Fatal(err)
	}
	domain := "preview-" + strings.ToLower(uuid.NewString()[:8]) + ".example.com"
	if _, err := s.CreateCustomDomain(ctx, domain, f.scope.AppID, "token-"+uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	bind := func(environment string) {
		s.mu.Lock()
		defer s.mu.Unlock()
		d := s.domains[domain]
		d.VerifiedAt, d.EnvironmentID = time.Now(), environment
		s.domains[domain] = d
	}
	bind("")
	if _, err := s.ProductMCPRoute(ctx, "", domain); err != nil {
		t.Fatalf("the app's verified domain: %v", err)
	}
	bind(uuid.NewString())
	if got, err := s.ProductMCPRoute(ctx, "", domain); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a domain bound to an environment = %+v %v; want not found", got, err)
	}
}

// adr: 20261223083954 — a public host serves a product's customer MCP
// server when it is the app's own host or a verified custom domain of it,
// and the app's current catalog has an mcp block.
func productMCPRouteContract(t *testing.T, s productMCPHostTestStore, verify func(domain string)) {
	t.Helper()
	ctx := t.Context()
	f := newProductPlanFixture(ctx, t, s)
	app, err := s.AppByID(ctx, f.scope.AppID)
	if err != nil {
		t.Fatal(err)
	}
	domain := "tools-" + strings.ToLower(uuid.NewString()[:8]) + ".example.com"
	route := func(slug, host string) (ProductMCPRoute, error) { return s.ProductMCPRoute(ctx, slug, host) }
	if _, err := route(app.Slug, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a catalog without mcp: %v", err)
	}
	f.spec.MCP = &api.ProductMCPPolicy{}
	if f.spec.AuthApp == "" {
		f.spec.AuthApp = "product-auth"
	}
	if _, err := s.PutProductCatalog(ctx, f.scope.AccountID, f.scope.AppID, f.spec); err != nil {
		t.Fatal(err)
	}
	if got, err := route(app.Slug, app.Slug+".gregale.dev"); err != nil || got != (ProductMCPRoute{Slug: app.Slug, Path: "/mcp", AccountID: app.AccountID}) {
		t.Fatalf("the app's own host = %+v %v", got, err)
	}
	for _, tc := range [][2]string{{"", ""}, {"missing-" + uuid.NewString()[:8], ""}, {"", domain}, {"", app.Slug + ".gregale.dev"}} {
		if got, err := route(tc[0], tc[1]); !errors.Is(err, ErrNotFound) {
			t.Fatalf("route(%q, %q) = %+v %v; want not found", tc[0], tc[1], got, err)
		}
	}
	if _, err := s.CreateCustomDomain(ctx, domain, f.scope.AppID, "token-"+uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	if got, err := route("", domain); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an unverified custom domain = %+v %v", got, err)
	}
	verify(domain)
	f.spec.MCP = &api.ProductMCPPolicy{Path: "/agents/mcp"}
	if _, err := s.PutProductCatalog(ctx, f.scope.AccountID, f.scope.AppID, f.spec); err != nil {
		t.Fatal(err)
	}
	for _, host := range []string{domain, strings.ToUpper(domain)} {
		if got, err := route("", host); err != nil || got != (ProductMCPRoute{Slug: app.Slug, Path: "/agents/mcp", AccountID: app.AccountID}) {
			t.Fatalf("verified custom domain %s = %+v %v", host, got, err)
		}
	}
	f.spec.MCP = nil
	if _, err := s.PutProductCatalog(ctx, f.scope.AccountID, f.scope.AppID, f.spec); err != nil {
		t.Fatal(err)
	}
	if got, err := route(app.Slug, domain); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after the catalog drops mcp = %+v %v", got, err)
	}
}
