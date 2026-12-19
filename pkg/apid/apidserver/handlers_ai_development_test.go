package apidserver_test

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/platformflags"
)

func TestDevelopmentReleaseDark(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	app := apidserver.CreateApp(t, e, "ai-development")
	on := platformflags.Definition{Enabled: true, Default: true}
	for _, flag := range []string{platformflags.AIGateway, platformflags.AIGatewayModelComparisons} {
		if _, err := (*e.S()).ApplyRuntimeConfig(platformflags.ConfigKey(flag), on.Marshal(), 1); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ method, suffix string }{
		{"GET", ""}, {"POST", "/tokens"}, {"DELETE", "/tokens/" + uuid.NewString()}, {"PUT", "/suites"}, {"POST", "/checks"},
	} {
		w := e.Do(t, tc.method, "/v1/apps/"+app.Slug+"/ai-development"+tc.suffix, nil, nil)
		if w.Code != http.StatusNotFound {
			t.Fatalf("%s %s = %d %s", tc.method, tc.suffix, w.Code, w.Body)
		}
	}
}
