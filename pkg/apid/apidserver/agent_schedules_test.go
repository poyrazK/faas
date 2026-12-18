package apidserver_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestAgentScheduleToolset(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	s, store := *e.S(), *e.Store()
	s.ConfigureAgentsForTest()
	s.SetAgentCallbackRevocationsForTest(&memCallbackRevocations{at: map[string]time.Time{}})
	for _, enabled := range []bool{false, true} {
		s.WithRealtimeHistoryPreviewEnabled(enabled)
		res := e.Do(t, http.MethodGet, "/v1/agent-tools/.well-known/rap-toolset", nil, nil)
		if res.Code != 200 || strings.Contains(res.Body.String(), "gregale_create_schedule") != enabled {
			t.Fatalf("retained worker enabled=%t, manifest status %d", enabled, res.Code)
		}
	}
	app, err := store.CreateApp(t.Context(), state.App{AccountID: e.Acct().ID, Slug: "scheduled-agent", Type: state.AppTypeApp, Runtime: "node22", RAMMB: 128, Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	ep, err := store.CreateManagedRealtimeEndpointIfUnderQuota(t.Context(), state.ManagedRealtimeEndpoint{
		ID: uuid.NewString(), AccountID: e.Acct().ID, AppID: app.ID, Enabled: true}, 10, 10)
	if err != nil {
		t.Fatal(err)
	}
	issue := e.Do(t, http.MethodPost, "/v1/agent-callbacks", api.CreateAgentCallbackRequest{
		EndpointID: ep.ID, ThreadID: "report", Kinds: []string{api.AgentCallbackKindToolResult, api.AgentCallbackKindEvent}}, nil)
	var callback api.AgentCallbackResponse
	if issue.Code != 201 || json.Unmarshal(issue.Body.Bytes(), &callback) != nil {
		t.Fatalf("callback status %d", issue.Code)
	}
	inv := map[string]any{"operation": "gregale_create_schedule", "id": "call", "group_id": "report", "callback_url": callback.URL,
		"arguments": map[string]any{"every": "15m", "max_runs": 4, "task": "check builds"}}
	if r := e.Do(t, http.MethodPost, "/v1/agent-tools/invoke", inv, nil); r.Code != 200 {
		t.Fatal(r.Code, r.Body.String())
	}
	rows, err := store.ListManagedRealtimeSchedules(t.Context(), ep.ID, api.AgentInboxChannel)
	if err != nil || len(rows) != 1 || !rows[0].IsAgentSchedule() || rows[0].MaxOccurrences != 4 || rows[0].IntervalSeconds != 900 {
		t.Fatalf("schedule %+v %v", rows, err)
	}
}
