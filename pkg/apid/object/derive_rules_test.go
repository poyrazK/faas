// adr: 20261207225454 — derive rules need the preview capability and a plan
// that runs app code.
package object

import (
	"context"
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
			prob := (&Service{Host: tc.host}).deriveProblem(state.Account{ID: "acct", Plan: tc.plan}, app)
			refused := prob != nil
			if refused {
				api.WriteProblem(res, prob)
			}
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
	h := &keyScopeHost{}
	(&Service{Host: h}).deriveProblem(state.Account{Plan: api.PlanPro}, app)
	if len(h.asked) != 1 || h.asked[0] != api.ObjectStorageDeriveCapability {
		t.Fatalf("asked = %v", h.asked)
	}
}

func TestFilterDeriveReceiptsBySource(t *testing.T) {
	rule := state.ObjectDeriveRule{Pattern: "w{w}/{key...}", Source: "{key}"}
	page := []state.ObjectDeriveReceipt{{Key: "w100/cat.png"}, {Key: "w200/cat.png"}, {Key: "w100/dog.png"}}
	got, err := filterDeriveReceipts(page, rule, "cat.png")
	if err != nil || len(got) != 2 || got[0].Key != "w100/cat.png" || got[1].Key != "w200/cat.png" {
		t.Fatalf("cat.png = %+v %v", got, err)
	}
	if got, _ := filterDeriveReceipts(page, rule, ""); len(got) != 3 {
		t.Fatalf("no source = %+v", got)
	}
	if got, _ := filterDeriveReceipts(page, state.ObjectDeriveRule{Pattern: rule.Pattern}, "cat.png"); len(got) != 0 {
		t.Fatalf("rule without source = %+v", got)
	}
}

func TestSameObjectETag(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want bool
	}{{`"abc"`, "abc", true}, {`W/"abc"`, `"abc"`, true}, {`"abc"`, `"abd"`, false}, {"", "", false}} {
		if got := sameObjectETag(tc.a, tc.b); got != tc.want {
			t.Errorf("sameObjectETag(%q, %q) = %v", tc.a, tc.b, got)
		}
	}
}

func TestDeriveRulesOverTheLimitAnswerTheLimitProblem(t *testing.T) {
	in := make([]api.ObjectDeriveRule, api.MaxObjectDeriveRulesPerBucket+1)
	_, prob, err := (&Service{}).applyDeriveRules(context.Background(), state.Account{}, state.App{}, state.ObjectBucket{}, nil, api.ObjectDeriveManagedByAPI, in)
	if err != nil || prob == nil {
		t.Fatalf("prob = %v, err = %v", prob, err)
	}
	res := httptest.NewRecorder()
	api.WriteProblem(res, prob)
	var problem struct {
		Code     string `json:"code"`
		Limit    int64  `json:"limit"`
		Observed int64  `json:"observed"`
	}
	_ = json.Unmarshal(res.Body.Bytes(), &problem)
	if problem.Code != "object_derive_rule_limit" || problem.Limit != api.MaxObjectDeriveRulesPerBucket || problem.Observed != int64(len(in)) {
		t.Fatalf("problem = %s", res.Body.String())
	}
}
