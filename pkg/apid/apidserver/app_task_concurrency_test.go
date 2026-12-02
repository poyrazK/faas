package apidserver_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
)

func setAppTaskConcurrency(t *testing.T, e apidserver.TestEnv, value string) {
	t.Helper()
	if err := (*(*e.S()).RuntimeConfig()).Apply(apidserver.RuntimeConfigAppTaskConcurrency, json.RawMessage(value)); err != nil {
		t.Fatalf("apply app_task_concurrency: %v", err)
	}
}

func setAppTaskQueueDepth(t *testing.T, e apidserver.TestEnv, value string) {
	t.Helper()
	if err := (*(*e.S()).RuntimeConfig()).Apply(apidserver.RuntimeConfigAppTaskQueueDepth, json.RawMessage(value)); err != nil {
		t.Fatalf("apply app_task_queue_depth: %v", err)
	}
}

// Past the plan's cap a batch command waits queued, up to the queue depth;
// beyond that it gets a 429 naming the limit and how to free a slot, and an
// operator 0 pauses the plan.
func TestAppTaskConcurrencyCap(t *testing.T) {
	e := apidserver.Setup(t, api.PlanHobby)
	apidserver.EnableAppTaskAPIForTest(&e)
	apidserver.SeedAppTaskDeployment(t, e, "task-cap")
	setAppTaskConcurrency(t, e, `{"hobby": 1}`)
	setAppTaskQueueDepth(t, e, `{"hobby": 1}`)

	for _, command := range []string{"bin/one", "bin/two"} {
		rec := e.Do(t, http.MethodPost, "/v1/apps/task-cap/tasks", api.CreateAppTaskRequest{Command: []string{command}}, nil)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("%s = %d, want 202 (running, then queued); body=%s", command, rec.Code, rec.Body.String())
		}
	}
	rec := e.Do(t, http.MethodPost, "/v1/apps/task-cap/tasks", api.CreateAppTaskRequest{Command: []string{"bin/three"}}, nil)
	apidserver.AssertProblem(t, rec, http.StatusTooManyRequests, api.CodePlanLimitAppTasks)
	var problem api.Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil {
		t.Fatal(err)
	}
	if problem.Limit == nil || *problem.Limit != 2 || problem.Observed == nil || *problem.Observed != 2 {
		t.Fatalf("limit/observed = %v/%v, want 2/2", problem.Limit, problem.Observed)
	}
	if !strings.Contains(problem.Detail, "gregale app tasks cancel task-cap") {
		t.Fatalf("detail does not name the fix: %s", problem.Detail)
	}

	setAppTaskConcurrency(t, e, `{"hobby": 0}`)
	rec = e.Do(t, http.MethodPost, "/v1/apps/task-cap/tasks", api.CreateAppTaskRequest{Command: []string{"bin/four"}}, nil)
	apidserver.AssertProblem(t, rec, http.StatusTooManyRequests, api.CodePlanLimitAppTasks)
	if !strings.Contains(rec.Body.String(), "paused") {
		t.Fatalf("a 0 cap should read as paused: %s", rec.Body.String())
	}
}

func TestAppTaskConcurrencyConfigValidation(t *testing.T) {
	e := apidserver.Setup(t, api.PlanHobby)
	for _, key := range []string{apidserver.RuntimeConfigAppTaskConcurrency, apidserver.RuntimeConfigAppTaskQueueDepth} {
		for _, bad := range []string{`{"enterprise": 1}`, `{"pro": -1}`, `3`} {
			if err := (*(*e.S()).RuntimeConfig()).Apply(key, json.RawMessage(bad)); err == nil {
				t.Errorf("%s: %s was accepted", key, bad)
			}
		}
	}
}
