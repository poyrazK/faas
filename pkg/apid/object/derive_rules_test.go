// adr: 20261207225454 — derive rules need the preview capability and a plan
// that runs app code.
package object

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestDeriveRulesNeedTheCapabilityAndAPaidPlan(t *testing.T) {
	app := state.App{ID: "app"}
	for name, tc := range map[string]struct {
		host Host
		plan api.Plan
		code string
	}{
		"unreleased":      {&keyScopeHost{}, api.PlanPro, "object_storage_derive_unavailable"},
		"no capabilities": {hostWithoutCapabilities{}, api.PlanPro, "object_storage_derive_unavailable"},
		"free":            {&keyScopeHost{released: true}, api.PlanFree, ""},
		"released":        {&keyScopeHost{released: true}, api.PlanPro, "-"},
	} {
		t.Run(name, func(t *testing.T) {
			res := httptest.NewRecorder()
			refused := (&Service{Host: tc.host}).deriveUnavailable(res, state.Account{ID: "acct", Plan: tc.plan}, app)
			if tc.code == "-" {
				if refused {
					t.Fatalf("refused: %s", res.Body.String())
				}
				return
			}
			if !refused {
				t.Fatal("admitted")
			}
			var problem struct {
				Code string `json:"code"`
			}
			_ = json.Unmarshal(res.Body.Bytes(), &problem)
			if tc.code != "" && problem.Code != tc.code {
				t.Fatalf("code = %q (%d)", problem.Code, res.Code)
			}
			if tc.code == "" && res.Code != http.StatusPaymentRequired && res.Code != http.StatusForbidden {
				t.Fatalf("free = %d %s", res.Code, res.Body.String())
			}
		})
	}
	if h := (&keyScopeHost{}); true {
		(&Service{Host: h}).deriveUnavailable(httptest.NewRecorder(), state.Account{Plan: api.PlanPro}, app)
		if len(h.asked) != 1 || h.asked[0] != api.ObjectStorageDeriveCapability {
			t.Fatalf("asked = %v", h.asked)
		}
	}
}
