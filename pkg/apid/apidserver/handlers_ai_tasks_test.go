package apidserver_test

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/platformflags"
)

// With its switch off a beta feature answers 404 (ADR-20261223120000).
func TestTaskStudiesDark(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	app := apidserver.CreateApp(t, e, "ai-task-study")
	if _, err := (*e.S()).ApplyRuntimeConfig(platformflags.ConfigKey(platformflags.AIGatewayTaskOutcomes), platformflags.Definition{}.Marshal(), 1); err != nil {
		t.Fatal(err)
	}
	path := "/v1/apps/" + app.Slug + "/ai-task-studies"
	study := path + "/" + uuid.NewString()
	task := study + "/tasks/" + uuid.NewString()
	for _, tc := range []struct{ method, path string }{{"GET", path}, {"POST", path}, {"GET", study}, {"PUT", task}, {"PUT", task + "/outcome"}} {
		w := e.Do(t, tc.method, tc.path, nil, nil)
		if w.Code != http.StatusNotFound {
			t.Fatalf("%s %s = %d %s", tc.method, tc.path, w.Code, w.Body)
		}
	}
}

// With its switch off a beta feature answers 404 (ADR-20261223120000).
func TestRolloutDark(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	app := apidserver.CreateApp(t, e, "ai-task-study")
	if _, err := (*e.S()).ApplyRuntimeConfig(platformflags.ConfigKey(platformflags.AIGatewayTaskCanaries), platformflags.Definition{}.Marshal(), 1); err != nil {
		t.Fatal(err)
	}
	path := "/v1/apps/" + app.Slug + "/ai-rollouts"
	study := path + "/" + uuid.NewString()

	for _, tc := range []struct{ method, path string }{{"GET", path}, {"POST", path}, {"GET", study}, {"POST", study + "/decision"}, {"POST", path + "/plan"}, {"POST", path + "/agent-pins"}, {"POST", path + "/trials"}, {"GET", path + "/trials/" + uuid.NewString()}} {
		w := e.Do(t, tc.method, tc.path, nil, nil)
		if w.Code != http.StatusNotFound {
			t.Fatalf("%s %s = %d %s", tc.method, tc.path, w.Code, w.Body)
		}
	}
}
