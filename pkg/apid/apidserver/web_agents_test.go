//go:build !no_pg

package apidserver_test

// adr: 20261223163000

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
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
	agent["If-None-Match"] = r.Header().Get("ETag")
	if r := e.Do(t, http.MethodGet, live, nil, agent); r.Code != http.StatusNotModified {
		t.Fatalf("nothing is new: %d %s", r.Code, r.Body)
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
