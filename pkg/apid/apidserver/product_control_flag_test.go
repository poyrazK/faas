package apidserver_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/platformflags"
)

// adr: 20261215133653 — the product_control platform flag releases Product
// Control per app owner account. While it reaches no account every route
// answers 404 before authentication; once some account has it, the routes of
// an account outside it still answer 404 and a listed account reaches them.
func TestProductControlReleasedByPlatformFlag(t *testing.T) {
	t.Setenv("FAAS_PRODUCT_CONTROL_ENABLED", "")
	e := apidserver.Setup(t, api.PlanPro)
	apidserver.MustSeedApp(t, e, "shop")
	const hidden = "the requested resource is unavailable"
	anonymous := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		(*e.H()).ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		return w
	}
	owner := func() *httptest.ResponseRecorder {
		return e.Do(t, http.MethodGet, "/v1/apps/shop/product", nil, nil)
	}
	unreleased := func(w *httptest.ResponseRecorder) bool {
		return w.Code == http.StatusNotFound && strings.Contains(w.Body.String(), hidden) && w.Header().Get("Cache-Control") == "no-store"
	}

	for name, def := range map[string]platformflags.Definition{
		"kill switch off": {},
		"reaches nobody":  {Enabled: true},
	} {
		(*e.S()).SeedPlatformFlag(platformflags.ProductControl, def)
		if w := anonymous("/v1/product-control/portal.js"); !unreleased(w) {
			t.Fatalf("%s: portal asset %d %s", name, w.Code, w.Body)
		}
		if w := owner(); !unreleased(w) {
			t.Fatalf("%s: owner route %d %s", name, w.Code, w.Body)
		}
	}

	(*e.S()).SeedPlatformFlag(platformflags.ProductControl, platformflags.FromAccountList(true, false, []string{uuid.NewString()}))
	if w := anonymous("/v1/product-control/portal.js"); w.Code != http.StatusOK {
		t.Fatalf("portal asset once some account has the flag: %d", w.Code)
	}
	if w := owner(); !unreleased(w) {
		t.Fatalf("owner route of an account outside the flag: %d %s", w.Code, w.Body)
	}

	(*e.S()).SeedPlatformFlag(platformflags.ProductControl, platformflags.FromAccountList(true, false, []string{(*e.Acct()).ID}))
	if w := owner(); unreleased(w) {
		t.Fatalf("owner route of a listed account: %d %s", w.Code, w.Body)
	}
}
