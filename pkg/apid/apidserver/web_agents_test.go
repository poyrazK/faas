//go:build !no_pg

package apidserver_test

// adr: 20261223163000

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/workloadidentity"
)

// The API is there only for accounts it is released to.
func TestWebAgentsHiddenUntilReleased(t *testing.T) {
	e := entityAPISetup(t)
	if err := e.s.InstallCapabilityGate(); err != nil {
		t.Fatal(err)
	}
	flag := capabilityFlag(t, "web-agents")
	e.s.SeedPlatformFlag(flag, platformflags.Definition{Enabled: true, Default: false})
	for path, method := range map[string]string{
		"/v1/web-agents":                                http.MethodPost,
		"/v1/apps/reports/web-agent":                    http.MethodGet,
		"/v1/apps/reports/web-agent/versions":           http.MethodGet,
		"/v1/apps/reports/web-agent/versions/1/restore": http.MethodPost,
		"/v1/apps/reports/web-agent/site":               http.MethodPost,
		"/v1/apps/reports/web-agent/site/pages":         http.MethodGet,
		"/v1/apps/reports/web-agent/update":             http.MethodPost,
		"/v1/apps/reports/web-agent/tests":              http.MethodGet,
		"/v1/apps/reports/web-agent/test-runs":          http.MethodPost,
		"/v1/apps/reports/web-agent/services/inspect":   http.MethodPost,
		"/v1/apps/reports/web-agent/services/shop":      http.MethodPut,
		"/v1/apps/reports/web-agent/test-runs/x":        http.MethodGet,
		"/v1/apps/reports/web-agent/key-requests":       http.MethodPost,
	} {
		assertUnregisteredRoute(t, e.do(t, method, path, nil, nil))
	}
	// Agents that visitors use still read their settings: the route answers and asks for
	// the agent's token.
	_, *e.s.WorkloadVerifier() = webAgentSigner(t)
	if res := e.do(t, http.MethodGet, "/v1/runtime/web-agent", nil, nil); res.Code != http.StatusUnauthorized {
		t.Fatalf("live settings while hidden: %d %s", res.Code, res.Body)
	}
	allow := true
	e.s.SeedPlatformFlag(flag, platformflags.Definition{Enabled: true, Rules: []platformflags.Rule{{ID: "t", Accounts: []string{e.acct.ID}, Value: &allow}}})
	if res := e.do(t, http.MethodPost, "/v1/web-agents", api.CreateWebAgentRequest{}, nil); res.Code != http.StatusServiceUnavailable {
		t.Fatalf("released, without Postgres: %d %s", res.Code, res.Body)
	}
}

func webAgentSigner(t *testing.T) (*workloadidentity.Signer, *workloadidentity.Verifier) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := workloadidentity.NewSigner(key, workloadidentity.DefaultIssuer, "web-agents-test", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := workloadidentity.NewVerifier(signer.JWKS(), workloadidentity.DefaultIssuer)
	if err != nil {
		t.Fatal(err)
	}
	return signer, verifier
}

// An owner's change reaches the running agent, which reads only its own app's
// settings, with its own identity.
func TestWebAgentSettingsReachTheRunningAgent(t *testing.T) {
	e := apidserver.SetupPGHandler(t, api.PlanHobby).WithWebAgentsForTest()
	store, acct, ctx := *e.Store(), *e.Acct(), t.Context()
	app, other := apidserver.SeedPGApp(t, e, "shop-agent"), apidserver.SeedPGApp(t, e, "other-app")
	node, err := store.ComputeNodeByName(ctx, state.DefaultLocalNodeName)
	if err != nil {
		t.Fatal(err)
	}
	running := func(app state.App) state.Instance {
		t.Helper()
		dep, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage,
			ImageDigest: "sha256:" + uuid.NewString(), Status: state.DeployLive, CreatedAt: time.Now().UTC()})
		if err != nil {
			t.Fatal(err)
		}
		in, err := store.CreateInstance(ctx, app.ID, dep.ID, string(state.StateRunning), app.RAMMB, node.ID, "")
		if err != nil {
			t.Fatal(err)
		}
		return in
	}
	signer, verifier := webAgentSigner(t)
	*(*e.S()).WorkloadVerifier() = verifier
	bearer := func(app state.App, in state.Instance, audience string) map[string]string {
		t.Helper()
		token, err := signer.MintEnvironment(time.Now(), acct.ID, app.ID, in.ID, "", audience)
		if err != nil {
			t.Fatal(err)
		}
		return map[string]string{"Authorization": "Bearer " + token.AccessToken}
	}
	const live = "/v1/runtime/web-agent"
	mine := running(app)
	agent := bearer(app, mine, workloadidentity.WebAgentsAudience)
	if r := e.Do(t, http.MethodGet, live, nil, agent); r.Code != http.StatusNotFound {
		t.Fatalf("nothing is set yet: %d %s", r.Code, r.Body)
	}

	greeting := "Ahoy!"
	if r := e.Do(t, http.MethodPatch, "/v1/apps/"+app.Slug+"/web-agent", api.WebAgentSettingsChange{Greeting: &greeting}, nil); r.Code != http.StatusOK {
		t.Fatalf("change: %d %s", r.Code, r.Body)
	}
	r := e.Do(t, http.MethodGet, live, nil, agent)
	var got api.WebAgentLive
	if err := json.Unmarshal(r.Body.Bytes(), &got); err != nil || r.Code != http.StatusOK || got.Settings.Greeting != greeting {
		t.Fatalf("the agent reads its settings: %d %s %v", r.Code, r.Body, err)
	}
	testWithSettings(t, e.Do, app, agent, bearer(other, running(other), workloadidentity.WebAgentsAudience))
	agent["If-None-Match"] = r.Header().Get("ETag")
	if r := e.Do(t, http.MethodGet, live, nil, agent); r.Code != http.StatusNotModified {
		t.Fatalf("tests that failed changed nothing, so nothing is new: %d %s", r.Code, r.Body)
	}
	if r := e.Do(t, http.MethodGet, live, nil, bearer(other, running(other), workloadidentity.WebAgentsAudience)); r.Code != http.StatusNotFound {
		t.Fatalf("another app reads only its own: %d %s", r.Code, r.Body)
	}
	for name, auth := range map[string]map[string]string{
		"another audience": bearer(app, mine, workloadidentity.QueuesAudience),
		"an API key":       nil,
	} {
		if r := e.Do(t, http.MethodGet, live, nil, auth); r.Code != http.StatusUnauthorized {
			t.Errorf("%s: %d %s", name, r.Code, r.Body)
		}
	}
}

// A connected service reaches the running agent through the gateway, with its
// key stored as an integration that only this app may use.
func TestWebAgentServiceReachesTheRunningAgent(t *testing.T) {
	e := apidserver.SetupPGHandler(t, api.PlanHobby).WithWebAgentsForTest()
	app := apidserver.SeedPGApp(t, e, "shop-agent")
	path := "/v1/apps/" + app.Slug + "/web-agent/services/shop"
	// No key: nothing of the gateway is involved, and nothing is looked up.
	document := `{"openapi":"3.1.0","servers":[{"url":"https://api.shop.test/v1"}],"paths":{"/orders":{"get":{"operationId":"list_orders"}}}}`
	req := api.ConnectWebAgentServiceRequest{WebAgentServiceSource: api.WebAgentServiceSource{OpenAPI: document}, Actions: []api.WebAgentServiceChoice{{Name: "list_orders"}}}
	r := e.Do(t, http.MethodPut, path, req, nil)
	var agent api.WebAgent
	if err := json.Unmarshal(r.Body.Bytes(), &agent); err != nil || r.Code != http.StatusOK || len(agent.Services) != 1 || agent.Services[0].URL != "https://api.shop.test/v1" {
		t.Fatalf("connect: %d %s %v", r.Code, r.Body, err)
	}
	// An address inside the platform is refused before anything is read.
	for _, address := range []string{"https://127.0.0.1/mcp", "https://10.0.0.2/mcp", "https://[::1]/mcp"} {
		if r := e.Do(t, http.MethodPost, "/v1/apps/"+app.Slug+"/web-agent/services/inspect", api.WebAgentServiceSource{MCP: address}, nil); r.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d %s", address, r.Code, r.Body)
		}
	}
	if r := e.Do(t, http.MethodDelete, path, nil, nil); r.Code != http.StatusNoContent {
		t.Fatalf("disconnect: %d %s", r.Code, r.Body)
	}
	if r := e.Do(t, http.MethodDelete, path, nil, nil); r.Code != http.StatusNotFound {
		t.Fatalf("disconnect again: %d %s", r.Code, r.Body)
	}
}

// testWithSettings runs the agent's tests with a change that one of them
// fails, all through the public routes. Another app cannot touch the run.
func testWithSettings(t *testing.T, do func(*testing.T, string, string, any, map[string]string) *httptest.ResponseRecorder, app state.App, agent, other map[string]string) {
	t.Helper()
	path := "/v1/apps/" + app.Slug + "/web-agent"
	if r := do(t, http.MethodPut, path+"/tests", api.WebAgentTestList{Items: []api.WebAgentTest{{Question: "Do you ship?", Expect: "Two days"}}}, nil); r.Code != http.StatusOK {
		t.Fatalf("set tests: %d %s", r.Code, r.Body)
	}
	greeting := "Welcome"
	r := do(t, http.MethodPost, path+"/test-runs", api.StartWebAgentTestRequest{Settings: api.WebAgentSettingsChange{Greeting: &greeting}, Publish: true}, nil)
	var run api.WebAgentTestRun
	if err := json.Unmarshal(r.Body.Bytes(), &run); err != nil || r.Code != http.StatusAccepted {
		t.Fatalf("start: %d %s %v", r.Code, r.Body, err)
	}
	runtime := "/v1/runtime/web-agent/test-runs/" + run.ID
	if r := do(t, http.MethodPost, runtime+"/start", nil, other); r.Code != http.StatusNotFound {
		t.Fatalf("another app took the run: %d %s", r.Code, r.Body)
	}
	r = do(t, http.MethodPost, runtime+"/start", nil, agent)
	var job api.WebAgentTestJob
	if err := json.Unmarshal(r.Body.Bytes(), &job); err != nil || r.Code != http.StatusOK || job.Settings.Greeting != greeting || job.URL == "" || job.Tests[0].Expect != "Two days" {
		t.Fatalf("take the run: %d %s %v", r.Code, r.Body, err)
	}
	report := api.WebAgentTestReport{State: api.WebAgentTestFailed, Answer: "Maybe", Reason: "No time given."}
	if r := do(t, http.MethodPost, runtime+"/results", report, other); r.Code != http.StatusNotFound {
		t.Fatalf("another app reported: %d %s", r.Code, r.Body)
	}
	if r := do(t, http.MethodPost, runtime+"/results", report, agent); r.Code != http.StatusNoContent {
		t.Fatalf("report: %d %s", r.Code, r.Body)
	}
	r = do(t, http.MethodGet, path+"/test-runs/"+run.ID, nil, nil)
	if err := json.Unmarshal(r.Body.Bytes(), &run); err != nil || run.State != api.WebAgentTestFailed || run.PublishedRevision != 0 || run.Results[0].Reason != "No time given." || run.FinishedAt == nil {
		t.Fatalf("finished: %d %s %v", r.Code, r.Body, err)
	}
}
