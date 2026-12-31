package projectsetup

import (
	"maps"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/reposcan"
)

// microservices-demo: gRPC targets are bare host:port. A mesh sibling's
// address imports as its mesh address without the opt-in; a raw TCP or
// datastore host:port stays a skipped service address.
func TestPlanEnvImportRewritesBareMeshAddress(t *testing.T) {
	value := func(s string) *string { return &s }
	env := reposcan.ComposeEnv{Services: map[string]map[string]*string{
		"frontend": {"PRODUCT_CATALOG_SERVICE_ADDR": value("productcatalogservice:3550"), "REDIS_ADDR": value("redis:6379")}, "redis": {}, "productcatalogservice": {},
	}, Mesh: map[string]bool{"productcatalogservice": true}}
	got := PlanEnvImport(env, "frontend", []string{"frontend", "productcatalogservice", "redis"}, api.MustLimitsFor(api.PlanPro), true)
	if got.Values["PRODUCT_CATALOG_SERVICE_ADDR"] != "productcatalogservice.svc.gregale:10081" {
		t.Fatalf("values %v skipped %v", got.Values, got.Skipped)
	}
	if got.Skipped["REDIS_ADDR"] != EnvSkipServiceAddress {
		t.Fatalf("raw TCP address: skipped %v", got.Skipped)
	}
	if !ValidSiblingAddress("productcatalogservice.svc.gregale:10081") || ValidSiblingAddress("redis:6379") {
		t.Fatal("ValidSiblingAddress bare form wrong")
	}
	if h, ok := reposcan.BareServiceAddressHost("10.0.0.1:80"); ok {
		t.Fatalf("IP accepted as service %q", h)
	}
}

// Prod hunt r149, r187: a bare word that is also a service's name is an
// address only under a key that names one, and `$$` is Compose's escape for a
// literal dollar sign, not a variable.
func TestPlanEnvImportKeepsChoicesAndEscapedDollars(t *testing.T) {
	value := func(s string) *string { return &s }
	env := reposcan.ComposeEnv{Import: true, Services: map[string]map[string]*string{
		"web": {
			"CACHE_DRIVER": value("cache"), "CACHE_HOST": value("cache"), "CACHE": value("cache"), "CACHE_ADDR": value("cache:6379"),
			"PGHOST": value("cache"), "CACHEURL": value("cache"),
			"PRICE": value("$$5"), "GREETING": value("hi ${NAME}"), "MIXED": value("$$5 $NAME"),
		}, "cache": {},
	}}
	got := PlanEnvImport(env, "web", []string{"web"}, api.MustLimitsFor(api.PlanPro), true)
	if want := map[string]string{"CACHE_DRIVER": "cache", "PRICE": "$5"}; !maps.Equal(got.Values, want) {
		t.Fatalf("imported %v, want %v", got.Values, want)
	}
	want := map[string]string{"CACHE_HOST": EnvSkipServiceAddress, "CACHE": EnvSkipServiceAddress, "CACHE_ADDR": EnvSkipServiceAddress,
		"PGHOST": EnvSkipServiceAddress, "CACHEURL": EnvSkipServiceAddress,
		"GREETING": EnvSkipInterpolated, "MIXED": EnvSkipInterpolated}
	if !maps.Equal(got.Skipped, want) {
		t.Fatalf("skipped %v, want %v", got.Skipped, want)
	}
	// Kubernetes values have no Compose escapes.
	env.Kubernetes, env.ImportServices = map[string]bool{"web": true}, map[string]bool{"web": true}
	if k8s := PlanEnvImport(env, "web", []string{"web"}, api.MustLimitsFor(api.PlanPro), true); k8s.Values["PRICE"] == "$5" {
		t.Fatalf("a Kubernetes value lost a dollar sign: %v", k8s.Values)
	}
}
