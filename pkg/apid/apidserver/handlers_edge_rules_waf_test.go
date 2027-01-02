package apidserver_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

func wafEdgeRuleRequest(action string) api.CreateEdgeRuleRequest {
	return api.CreateEdgeRuleRequest{
		MatchHost: "api.example.com",
		MatchPath: "/api/*",
		Kind:      string(state.EdgeRuleKindWAF),
		Action:    json.RawMessage(action),
	}
}

func TestCreateEdgeRuleWAFStoresEffectiveDefaults(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	slug := apidserver.MustSeedEdgeRuleApp(t, e, "waf-defaults")
	rec := e.Do(t, http.MethodPost, "/v1/apps/"+slug+"/edge-rules", wafEdgeRuleRequest(`{"exclude_rule_ids":[942100,920350]}`), nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201; body = %s", rec.Code, rec.Body.String())
	}
	var response api.EdgeRuleResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	want := `{"kind":"waf","waf":{"mode":"observe","paranoia_level":1,"anomaly_threshold":5,"exclude_rule_ids":[920350,942100],"inspect_body_bytes":8192}}`
	if string(response.Action) != want {
		t.Errorf("action = %s, want %s", response.Action, want)
	}
}

func TestCreateEdgeRuleWAFRejections(t *testing.T) {
	for _, tc := range []struct {
		name     string
		plan     api.Plan
		action   string
		wantCode string
	}{
		{name: "paranoia level 2 on Free", plan: api.PlanFree, action: `{"paranoia_level":2}`, wantCode: api.CodeValidation},
		{name: "paranoia level 2 on Hobby", plan: api.PlanHobby, action: `{"paranoia_level":2}`, wantCode: api.CodeValidation},
		{name: "block at paranoia level 2", plan: api.PlanPro, action: `{"mode":"block","paranoia_level":2}`, wantCode: api.CodeValidation},
		{name: "unknown mode", plan: api.PlanPro, action: `{"mode":"deny"}`, wantCode: api.CodeValidation},
		{name: "paranoia level 3", plan: api.PlanPro, action: `{"paranoia_level":3}`, wantCode: api.CodeValidation},
		{name: "non-CRS exclusion", plan: api.PlanPro, action: `{"exclude_rule_ids":[42]}`, wantCode: api.CodeValidation},
		{name: "body cap too large", plan: api.PlanPro, action: `{"inspect_body_bytes":65537}`, wantCode: api.CodeValidation},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := apidserver.Setup(t, tc.plan)
			slug := apidserver.MustSeedEdgeRuleApp(t, e, "waf-reject")
			rec := e.Do(t, http.MethodPost, "/v1/apps/"+slug+"/edge-rules", wafEdgeRuleRequest(tc.action), nil)
			if rec.Code == http.StatusCreated || !strings.Contains(rec.Body.String(), `"code":"`+tc.wantCode+`"`) {
				t.Fatalf("status = %d, body = %s; want code %s", rec.Code, rec.Body.String(), tc.wantCode)
			}
		})
	}
}

// adr: 831 amendment 31 — every plan has WAF rules, up to its own count.
func TestCreateEdgeRuleWAFPerPlanCount(t *testing.T) {
	for plan, limit := range map[api.Plan]int{api.PlanFree: 1, api.PlanHobby: 2} {
		t.Run(string(plan), func(t *testing.T) {
			e := apidserver.Setup(t, plan)
			slug := apidserver.MustSeedEdgeRuleApp(t, e, "waf-count")
			for n := range limit + 1 {
				rec := e.Do(t, http.MethodPost, "/v1/apps/"+slug+"/edge-rules", wafEdgeRuleRequest(`{}`), nil)
				if n < limit && rec.Code != http.StatusCreated {
					t.Fatalf("rule %d: status = %d, want 201; body = %s", n+1, rec.Code, rec.Body.String())
				}
				if n == limit && !strings.Contains(rec.Body.String(), `"code":"`+api.CodePlanEdgeRuleKindQuotaReached+`"`) {
					t.Fatalf("rule %d: status = %d, body = %s; want the kind quota", n+1, rec.Code, rec.Body.String())
				}
			}
		})
	}
}

func TestCreateEdgeRuleWAFBlockMode(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	slug := apidserver.MustSeedEdgeRuleApp(t, e, "waf-block")
	releaseEdgeFeatures(e)
	rec := e.Do(t, http.MethodPost, "/v1/apps/"+slug+"/edge-rules", wafEdgeRuleRequest(`{"mode":"block"}`), nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201; body = %s", rec.Code, rec.Body.String())
	}
	var response api.EdgeRuleResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	want := `{"kind":"waf","waf":{"mode":"block","paranoia_level":1,"anomaly_threshold":5,"inspect_body_bytes":8192}}`
	if string(response.Action) != want {
		t.Errorf("action = %s, want %s", response.Action, want)
	}
}
