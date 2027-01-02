package apidserver_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

// Prod hunt r201, r202: PostgreSQL stores no NUL, so such a request failed as
// a 500 or 503, or a secret was stored that no process can be given.
func TestNULIsTheCallersMistake(t *testing.T) {
	e := apidserver.Setup(t, api.PlanHobby)
	if _, err := (*e.Store()).CreateApp(t.Context(), state.App{AccountID: (*e.Acct()).ID, Slug: "nul-worker", Type: state.AppTypeApp, WorkloadClass: state.WorkloadClassWorker}); err != nil {
		t.Fatal(err)
	}
	job := api.CreateJobRequest{Name: "nul-job", Kind: "batch", ImageRef: "alpine:latest", Command: []string{"/bin/true"}}
	command, env := job, job
	command.Command = []string{"echo", "a\x00b"}
	env.EnvOverrides = map[string]string{"A": "a\x00b"}
	if rec := e.Do(t, http.MethodPost, "/v1/jobs", job, nil); rec.Code != http.StatusCreated {
		t.Fatalf("create job = %d %s", rec.Code, rec.Body)
	}
	payload := json.RawMessage(`{"a":"\u0000"}`)
	for _, tc := range []struct {
		name, method, path string
		body               any
	}{
		{"query", http.MethodGet, "/v1/apps?q=%00", nil},
		{"path", http.MethodGet, "/v1/apps/a%00b", nil},
		{"job command", http.MethodPost, "/v1/jobs", command},
		{"job env", http.MethodPost, "/v1/jobs", env},
		{"job command update", http.MethodPatch, "/v1/jobs/nul-job", map[string]any{"command": command.Command}},
		{"secret", http.MethodPut, "/v1/apps/nul-worker/secrets/TOKEN", api.PutAppSecretRequest{Value: "a\x00b"}},
		{"queue message", http.MethodPost, "/v1/apps/nul-worker/queues/send", api.QueueSendRequest{Payload: payload}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := e.Do(t, tc.method, tc.path, tc.body, nil)
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "NUL") {
				t.Fatalf("%d %s, want a 400 naming the NUL byte", rec.Code, rec.Body)
			}
		})
	}
	rec := e.Do(t, http.MethodPost, "/v1/apps/nul-worker/queues/send-batch", api.QueueSendBatchRequest{Messages: []api.QueueSendBatchMessage{
		{Payload: json.RawMessage(`{"n":0}`)}, {Payload: payload}, {Payload: json.RawMessage(`{"n":2}`)}}}, nil)
	var batch api.QueueSendBatchResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &batch); err != nil || len(batch.Results) != 3 {
		t.Fatalf("batch = %d %s", rec.Code, rec.Body)
	}
	if batch.Results[0].Status != "accepted" || batch.Results[1].Status != "rejected" || batch.Results[2].Status != "not_attempted" {
		t.Fatalf("batch results = %+v", batch.Results)
	}
}

// Prod hunt r204: an API client got a redirect to the sign-in page.
func TestSessionRouteAnswersAPIKeysWithAProblem(t *testing.T) {
	e := apidserver.Setup(t, api.PlanHobby)
	rec := e.Do(t, http.MethodGet, "/v1/install/connections", nil, nil)
	if rec.Code != http.StatusUnauthorized || !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/problem+json") {
		t.Fatalf("with a key: %d %s", rec.Code, rec.Header())
	}
	browser := httptest.NewRecorder()
	(*e.H()).ServeHTTP(browser, httptest.NewRequest(http.MethodGet, "/v1/install/connections", nil))
	if browser.Code != http.StatusFound || !strings.HasPrefix(browser.Header().Get("Location"), "/login") {
		t.Fatalf("browser without a session: %d %s", browser.Code, browser.Header())
	}
}
