package apidserver_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestSourceRef_BuildSecretPreflight(t *testing.T) {
	e := apidserver.NewSourceRefTestServer(t, api.PlanPro, "build-check", 7777)
	archive := writeSourceArchive(t, map[string]string{
		"repo/Dockerfile":   "FROM node:24\nCMD [\"node\",\"index.js\"]\n",
		"repo/index.js":     "console.log('ok')\n",
		"repo/gregale.yaml": "build:\n  dockerfile: Dockerfile\n  secrets:\n    - {id: npmrc, secret: NPM_TOKEN}\n",
	})
	raw, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	post := func(id string) (int, string) {
		t.Helper()
		*(*e.Gh()).StreamBody() = apidserver.NopReadCloser{Reader: bytes.NewReader(raw)}
		rec := e.PostWithIdempotency(t, "/v1/apps/build-check/deployments/source-ref", api.SourceRefDeployRequest{
			Repo: "onebox-faas/hello", Ref: strings.Repeat("a", 40),
		}, id)
		return rec.Code, rec.Body.String()
	}
	code, body := post("missing-build-secret")
	var problem api.Problem
	if code != http.StatusConflict || json.Unmarshal([]byte(body), &problem) != nil ||
		problem.Code != "build_secret_unavailable" || !strings.Contains(problem.Detail, "NPM_TOKEN") {
		t.Fatalf("missing secret: %d %s", code, body)
	}
	store := *e.Store()
	checkRate := func(want int) {
		t.Helper()
		rate, err := store.ReadAccountDeployRate(t.Context(), *e.AcctID(), api.PlanPro.DeploysPerHour(), time.Now().UTC())
		if err != nil || rate.Used != want {
			t.Fatalf("source-ref deploy rate = %+v, %v, want %d", rate, err, want)
		}
	}
	checkRate(0)
	if deps, err := store.ListDeploymentsForApp(t.Context(), *e.AppID(), 10, 0); err != nil || len(deps) != 0 {
		t.Fatalf("preflight created a deployment: %d, %v", len(deps), err)
	}
	if err := store.UpsertAppSecretInScope(t.Context(), *e.AcctID(), *e.AppID(), api.DefaultEnvScope, "NPM_TOKEN", []byte("sealed-fixture")); err != nil {
		t.Fatal(err)
	}
	code, body = post("configured-build-secret")
	var accepted api.DeploymentResponse
	if code != http.StatusAccepted || json.Unmarshal([]byte(body), &accepted) != nil || accepted.BuildID == "" || strings.Contains(body, "sealed-fixture") {
		t.Fatalf("configured secret: %d %s", code, body)
	}
	checkRate(1)
}

func TestSourceConfigurationBuildSecretsFollowReviewedSettings(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	app, err := (*e.Store()).CreateApp(t.Context(), state.App{
		AccountID: e.Acct().ID, Slug: "inline-build", Type: state.AppTypeApp, Status: state.AppActive,
		Manifest: state.AppManifest{DockerfileBuild: &api.DockerfileBuildOptions{
			Inline: "FROM node:24\n", Secrets: []api.DockerfileBuildSecret{{ID: "npm", Secret: "NPM_TOKEN"}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	archive := writeSourceArchive(t, map[string]string{
		"repo/index.js":     "console.log('ok')\n",
		"repo/gregale.yaml": "build:\n  secrets:\n    - {id: other, secret: NEW_SECRET}\n",
	})
	commit := strings.Repeat("a", 40)
	check := func(want string) {
		t.Helper()
		report := apidserver.CheckSourceConfiguration(*e.S(), t.Context(), app, commit, archive)
		if !report.Matches(app.Slug, app.ID, commit) || report.Status != want || len(report.Checks) != 1 ||
			report.Checks[0].Kind != "build_secret" || report.Checks[0].Key != "NPM_TOKEN" {
			t.Fatalf("preflight for reviewed build: %+v", report)
		}
	}
	check(api.SourceConfigurationBlocked)
	if err := (*e.Store()).UpsertAppSecretInScope(t.Context(), app.AccountID, app.ID, api.DefaultEnvScope, "NPM_TOKEN", []byte("sealed-fixture")); err != nil {
		t.Fatal(err)
	}
	check(api.SourceConfigurationReady)
	if err := (*e.Store()).DeleteAppSecretInScope(t.Context(), app.AccountID, app.ID, api.DefaultEnvScope, "NPM_TOKEN"); err != nil {
		t.Fatal(err)
	}
	check(api.SourceConfigurationBlocked)
}

func TestReviewedBuildSecretsFollowDetectedPipeline(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	app, err := (*e.Store()).CreateApp(t.Context(), state.App{
		AccountID: e.Acct().ID, Slug: "saved-build", Type: state.AppTypeApp, Status: state.AppActive,
		Manifest: state.AppManifest{DockerfileBuild: &api.DockerfileBuildOptions{
			Secrets: []api.DockerfileBuildSecret{{ID: "npm", Secret: "NPM_TOKEN"}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	check := func(files map[string]string) api.SourceConfigurationPreflight {
		return apidserver.CheckSourceConfiguration(*e.S(), t.Context(), app, strings.Repeat("a", 40), writeSourceArchive(t, files))
	}
	docker := check(map[string]string{"repo/Dockerfile": "FROM node:24\n"})
	if docker.Status != api.SourceConfigurationBlocked || len(docker.Checks) != 1 || docker.Checks[0].Key != "NPM_TOKEN" {
		t.Fatalf("missing saved Docker build secret: %+v", docker)
	}
	node := check(map[string]string{"repo/package.json": "{}"})
	if node.Status != api.SourceConfigurationReady || len(node.Checks) != 0 {
		t.Fatalf("irrelevant Docker settings blocked source: %+v", node)
	}
}
