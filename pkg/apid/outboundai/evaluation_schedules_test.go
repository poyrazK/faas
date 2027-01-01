package outboundai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261223220000 — one schedule per route target, for the route's own
// account, within the interval and sample bounds.
func TestEvaluationScheduleEndpoints(t *testing.T) {
	service, store, acct, _ := newTestService(t)
	ctx := context.Background()
	first, second := aiIntegration(t, store, acct.ID, api.OutboundAIProviderOpenAI), aiIntegration(t, store, acct.ID, api.OutboundAIProviderAnthropic)
	route, err := store.CreateOutboundAIRoute(ctx, state.OutboundAIRoute{ID: uuid.NewString(), AccountID: acct.ID, Name: "chat",
		Format: api.OutboundAIRouteFormatOpenAI, Targets: []state.OutboundAIRouteTarget{{IntegrationID: first}, {IntegrationID: second, Model: "claude-new"}}})
	if err != nil {
		t.Fatal(err)
	}
	other, err := store.CreateAccount(ctx, "other-"+uuid.NewString()+"@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	foreign := aiIntegration(t, store, other.ID, api.OutboundAIProviderOpenAI)
	serve := func(h func(http.ResponseWriter, *http.Request, state.Account), acct state.Account, method, target, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/v1/outbound/ai-routes/"+route.ID+"/evaluation-schedules", strings.NewReader(body))
		r.SetPathValue("route", route.ID)
		r.SetPathValue("target", target)
		w := httptest.NewRecorder()
		h(w, r, acct)
		return w
	}
	judge := `"judge_integration_id":"` + first + `","judge_model":"gpt-5"`
	for _, tc := range [][2]string{{"1", `{` + judge + `}`}, {"3", `{` + judge + `}`}, {"6", `{` + judge + `}`}, {"x", `{` + judge + `}`},
		{"2", `{"judge_model":"gpt-5"}`}, {"2", `{"judge_integration_id":"` + foreign + `","judge_model":"gpt-5"}`},
		{"2", `{` + judge + `,"every_hours":5}`}, {"2", `{` + judge + `,"every_hours":169}`}, {"2", `{` + judge + `,"sample_size":201}`},
		{"2", `{` + judge + `,"canary":{"target":2,"percent":10}}`}} {
		if w := serve(service.PutEvaluationSchedule, acct, http.MethodPut, tc[0], tc[1]); w.Code != http.StatusBadRequest {
			t.Errorf("target %s %s = %d %s", tc[0], tc[1], w.Code, w.Body)
		}
	}
	if w := serve(service.PutEvaluationSchedule, other, http.MethodPut, "2", `{"judge_integration_id":"`+foreign+`","judge_model":"m"}`); w.Code != http.StatusNotFound {
		t.Fatalf("another account's route = %d", w.Code)
	}
	w := serve(service.PutEvaluationSchedule, acct, http.MethodPut, "2", `{`+judge+`,"sample_size":200}`)
	var saved api.OutboundAIEvaluationSchedule
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &saved) != nil || saved.Target != 2 || saved.SampleSize != 200 ||
		saved.EveryHours != api.OutboundAIEvaluationEveryHoursDefault || saved.MaxLossRate != api.OutboundAIEvaluationMaxLossRateDefault ||
		saved.NextRunAt == nil || saved.PausedReason != nil || saved.LastRunAt != nil {
		t.Fatalf("put = %d %s", w.Code, w.Body)
	}
	if w := serve(service.PutEvaluationSchedule, acct, http.MethodPut, "2", `{`+judge+`,"every_hours":48}`); w.Code != http.StatusOK {
		t.Fatalf("replace = %d %s", w.Code, w.Body)
	}
	var list api.OutboundAIEvaluationScheduleList
	if w := serve(service.ListEvaluationSchedules, acct, http.MethodGet, "", ""); w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &list) != nil ||
		len(list.Items) != 1 || list.Items[0].EveryHours != 48 {
		t.Fatalf("list = %d %s", w.Code, w.Body)
	}
	if w := serve(service.ListEvaluationSchedules, other, http.MethodGet, "", ""); w.Code != http.StatusNotFound {
		t.Fatalf("another account's list = %d", w.Code)
	}
	for _, tc := range []struct {
		acct state.Account
		want int
	}{{other, http.StatusNotFound}, {acct, http.StatusNoContent}, {acct, http.StatusNotFound}} {
		if w := serve(service.DeleteEvaluationSchedule, tc.acct, http.MethodDelete, "2", ""); w.Code != tc.want {
			t.Fatalf("delete = %d, want %d", w.Code, tc.want)
		}
	}
}
