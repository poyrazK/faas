//go:build !no_pg

package apidserver

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apisandbox"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/productionregression"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
)

func TestProductionCheckReplayFastAPI(t *testing.T) {
	testPreviewProductionHandoffFastAPI(t, true, false, previewProductionCheckReplay)
}

func enableProductionReplayFixture(server *server) {
	// Use the normal worker gate. A replay must never call either provisioner.
	server.managedPostgres = new(managedpostgres.Service)
	server.managedPostgresBindings = new(managedpostgres.BindingService)
}

type dueProductionReplayOperations struct{ state.APISandboxOperationStore }

func (o dueProductionReplayOperations) ClaimAPISandboxOperation(ctx context.Context, now time.Time, lease time.Duration) (state.APISandboxOperation, error) {
	return o.APISandboxOperationStore.ClaimAPISandboxOperation(ctx, now.Add(apiSandboxRetryInterval), lease)
}

type productionReplayTestArtifact struct {
	key      string
	workload string
	broken   bool
	marker   string
}

func (a productionReplayTestArtifact) CheckPresent(_ context.Context, key, signature string) error {
	if key != a.key || signature != "sigs/"+a.key+".sig" {
		return storage.ErrNotFound
	}
	_, err := os.Stat(filepath.Join(a.workload, "main.py"))
	if os.IsNotExist(err) {
		return storage.ErrNotFound
	}
	return err
}

func writeProductionReplayTestArtifact(t *testing.T, release string, broken bool) productionReplayTestArtifact {
	t.Helper()
	artifact := productionReplayTestArtifact{key: "fixture/" + release + ".ext4", workload: t.TempDir(), broken: broken, marker: release}
	writeProductionReplaySource(t, artifact.workload, release, broken)
	return artifact
}

func writeProductionReplaySource(t *testing.T, workload, marker string, broken bool) {
	t.Helper()
	brokenLiteral := "False"
	if broken {
		brokenLiteral = "True"
	}
	source := fmt.Sprintf(`import json
import os
from fastapi import FastAPI
from fastapi.responses import JSONResponse

app = FastAPI()

@app.get("/health")
def health():
    return {"ready": True}

@app.get("/health-sample")
def health_sample():
    return JSONResponse(status_code=500 if os.environ.get("FIXTURE_FAIL_HEALTH_SAMPLE") == "1" else 200, content={
        "artifact_release": %q,
        "release": os.environ.get("FIXTURE_DEPLOYMENT_ID", "local"),
    })

@app.get("/catalog")
def catalog():
    seed = json.loads(os.environ.get("GREGALE_API_SANDBOX_SEED", "{}"))
    if (os.environ.get("GREGALE_LOCAL") == "1" or os.environ.get("FIXTURE_REQUIRE_SEED") == "1") and (
        os.environ.get("GREGALE_API_SANDBOX") != "1"
        or seed != {"catalog_failure": True, "order_id": 9007199254740993}
    ):
        return JSONResponse(status_code=422, content={"error": "fixture changed"})
    status = 500 if %s and seed.get("catalog_failure") is True or os.environ.get("FIXTURE_FAIL_PRODUCTION") == "1" else 200
    return JSONResponse(status_code=status, content={
        "error_class": "http_5xx",
        "artifact_release": %q,
        "release": os.environ.get("FIXTURE_DEPLOYMENT_ID", "local"),
    })
`, marker, brokenLiteral, marker)
	if err := os.MkdirAll(workload, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workload, "main.py"), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workload, "requirements.txt"), []byte("fastapi\nuvicorn\n"), 0600); err != nil {
		t.Fatal(err)
	}
}

func archiveProductionReplaySource(t *testing.T, repo, release, marker string, broken bool) productionReplayTestArtifact {
	t.Helper()
	artifact := productionReplayTestArtifact{key: "fixture/" + release + ".ext4", workload: t.TempDir(), broken: broken, marker: marker}
	source, err := os.ReadFile(filepath.Join(repo, productionRepairWorkload, "main.py"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(artifact.workload, "main.py"), source, 0600); err != nil {
		t.Fatal(err)
	}
	return artifact
}

type productionReplayFixtureRelease struct {
	state.Deployment
	artifact productionReplayTestArtifact
}

type productionReplayProbe struct {
	server   *server
	store    *state.PgStore
	parent   state.App
	sources  map[string]productionReplayFixtureRelease
	serving  string
	runtimes sync.Map
	calls    atomic.Int32
}

func (p *productionReplayProbe) serve(t *testing.T, w http.ResponseWriter, r *http.Request, check api.DeploymentResponseCheckRequest, deployment string) bool {
	ctx := r.Context()
	app, err := p.store.AppByID(ctx, check.AppID)
	if err != nil || app.Manifest.APISandboxReplay == nil {
		return false
	}
	target, targetErr := p.store.DeploymentByID(ctx, deployment)
	source, pinned := p.sources[app.Manifest.APISandboxSourceDeploymentID]
	serving, servingErr := p.server.soleProductionDeployment(ctx, p.parent.ID)
	env, envErr := p.store.ListAppEnvInScope(ctx, app.AccountID, app.ID, api.DefaultEnvScope)
	if err := validateReplayFixtureEnv(env, envErr); err != nil || targetErr != nil || servingErr != nil ||
		serving != p.serving || check.Path != "/catalog" || check.Method != http.MethodGet ||
		app.ID == p.parent.ID || !pinned || target.AppID != app.ID ||
		target.ID == source.ID || target.RootfsKey != source.RootfsKey || target.ImageDigest != source.ImageDigest {
		t.Errorf("replay probe did not use the configured isolated copy: %s %s %v %v %v", check.AppID, deployment, err, targetErr, servingErr)
		w.WriteHeader(http.StatusConflict)
		return true
	}
	runtime, ok := p.runtimes.Load(deployment)
	if !ok {
		t.Error("isolated release has no runtime")
		w.WriteHeader(http.StatusBadGateway)
		return true
	}
	status, body, err := fetchProductionReplayRuntime(ctx, runtime.(string), check.Path, deployment, source.artifact.marker)
	wantStatus := http.StatusOK
	if source.artifact.broken {
		wantStatus = http.StatusInternalServerError
	}
	if err != nil || status != wantStatus {
		t.Errorf("isolated FastAPI response: %d from %s, %v", status, deployment, err)
		w.WriteHeader(http.StatusBadGateway)
		return true
	}
	p.calls.Add(1)
	_ = json.NewEncoder(w).Encode(api.DeploymentResponseCheckResult{
		AppID: app.ID, DeploymentID: deployment, InstanceID: uuid.NewString(), Scope: api.DefaultEnvScope,
		Method: check.Method, HTTPStatus: status, Body: body,
	})
	return true
}

func (p *productionReplayProbe) drive(ctx context.Context, t *testing.T, runIDs ...string) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for pass := 0; ; pass++ {
		ready := 0
		for _, id := range runIDs {
			app, err := p.store.AppBySlug(ctx, apiSandboxSlug(id))
			must(err)
			op, err := p.store.GetAPISandboxOperation(ctx, app.ID)
			must(err)
			if op.Phase == state.APISandboxLive || op.Phase == state.APISandboxFailed {
				ready++
				continue
			}
			if op.DeploymentID == "" {
				continue
			}
			clone, err := p.store.DeploymentByID(ctx, op.DeploymentID)
			must(err)
			if clone.Status == state.DeployLive {
				continue
			}
			source, pinned := p.sources[app.Manifest.APISandboxSourceDeploymentID]
			if !pinned || clone.RootfsKey != source.RootfsKey || clone.RootfsBytes != source.RootfsBytes ||
				clone.RootfsKey != source.artifact.key || clone.ID == source.ID || !state.IsAPISandboxDeployment(clone) {
				t.Fatalf("worker selected a different artifact: %+v", clone)
			}
			env, err := p.store.ListAppEnvInScope(ctx, app.AccountID, app.ID, api.DefaultEnvScope)
			must(validateReplayFixtureEnv(env, err))
			bootEnv := []string{"FIXTURE_DEPLOYMENT_ID=" + clone.ID}
			if app.Manifest.APISandboxReplay.PreviewAppID != "" {
				bootEnv = append(bootEnv, "FIXTURE_REQUIRE_SEED=1")
			}
			for _, entry := range env {
				bootEnv = append(bootEnv, entry.Key+"="+entry.Value)
			}
			// The local fixture supplies the VM boot acknowledgement after
			// starting FastAPI from the pinned artifact.
			p.runtimes.Store(clone.ID, startPreviewRepairRuntime(ctx, t, source.artifact.workload, bootEnv...))
			must(p.store.MarkDeploymentLive(ctx, clone.ID))
		}
		if ready == len(runIDs) {
			break
		}
		if pass >= 2*len(runIDs)+2 {
			t.Fatal("isolated deployments did not reach a terminal provisioning phase")
		}
		must(p.server.processAPISandboxOperation(ctx, dueProductionReplayOperations{p.store}))
	}
	for range runIDs {
		must(p.server.processAPISandboxRun(ctx, p.store))
	}
}

func fetchProductionReplayRuntime(ctx context.Context, runtime, path, deployment, marker string) (int, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, runtime+path, nil)
	if err != nil {
		return 0, "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1024))
	if err != nil {
		return resp.StatusCode, "", err
	}
	var payload struct {
		Deployment string `json:"release"`
		Source     string `json:"artifact_release"`
	}
	if json.Unmarshal(body, &payload) != nil || payload.Deployment != deployment || payload.Source != marker {
		return resp.StatusCode, "", fmt.Errorf("FastAPI response did not identify artifact %s running as %s", marker, deployment)
	}
	return resp.StatusCode, string(body), nil
}

func validateReplayFixtureEnv(env []state.AppEnv, err error) error {
	if err != nil {
		return err
	}
	fixture := false
	for _, entry := range env {
		switch entry.Key {
		case "PRODUCTION_ONLY":
			return fmt.Errorf("production configuration reached the replay")
		case apisandbox.SeedEnvironmentKey:
			var seed struct {
				CatalogFailure bool `json:"catalog_failure"`
			}
			fixture = json.Unmarshal([]byte(entry.Value), &seed) == nil && seed.CatalogFailure
		}
	}
	if !fixture {
		return fmt.Errorf("expected the explicit replay fixture")
	}
	return nil
}

func testProductionCheckReplay(ctx context.Context, t *testing.T, f productionDiagnosisFixture, server *server, releases [4]string, attempt string,
	slot *atomic.Pointer[productionReplayProbe], artifact productionReplayTestArtifact, removeCheck func(string)) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	source, err := f.store.DeploymentByID(ctx, releases[2])
	must(err)
	server.WithRollbackArtifactVerifier(artifact)
	probe := &productionReplayProbe{server: server, store: f.store, parent: f.app, serving: releases[3],
		sources: map[string]productionReplayFixtureRelease{source.ID: {Deployment: source, artifact: artifact}}}
	slot.Store(probe)
	must(f.store.UpsertAppEnvInScope(ctx, f.app.AccountID, f.app.ID, api.DefaultEnvScope, "PRODUCTION_ONLY", "fixture"))
	removeCheck(source.ID)
	diagnose := []string{"release", "diagnose", "--app", f.app.Slug, "--from-promotion", attempt}
	type diagnosis struct {
		Regression    productionregression.Result `json:"production_regression"`
		ReplayCommand string                      `json:"replay_check_command"`
		Replay        *struct {
			Tool      string         `json:"tool"`
			Arguments map[string]any `json:"arguments"`
		} `json:"replay_check"`
		Rollback json.RawMessage `json:"rollback_review"`
	}
	readDiagnosis := func() diagnosis {
		t.Helper()
		raw, stderr, err := f.runCLI(diagnose...)
		if err != nil {
			t.Fatalf("CLI diagnosis failed: %s (%v)", stderr, err)
		}
		var cli, hosted diagnosis
		must(json.Unmarshal(raw, &cli))
		f.call("gregale_get_incident_bundle", map[string]any{"app": f.app.Slug, "promotion_attempt_id": attempt}, &hosted)
		if cli.Regression.Outcome != "inconclusive" || hosted.Regression.Outcome != "inconclusive" ||
			!strings.HasSuffix(cli.ReplayCommand, "--recheck "+source.ID) ||
			hosted.Replay == nil || hosted.Replay.Tool != "gregale_recheck_production_release" ||
			hosted.Replay.Arguments["deployment_id"] != source.ID || hosted.Rollback != nil {
			t.Fatalf("missing check did not offer an exact replay: CLI %+v, MCP %+v", cli, hosted)
		}
		return hosted
	}
	action := readDiagnosis().Replay
	fixture := filepath.Join(t.TempDir(), "fixture.json")
	must(os.WriteFile(fixture, []byte(`{"catalog_failure":true}`), 0600))

	assertReplay := func(out api.ProductionReplay) {
		t.Helper()
		if out.Kind != "replay" || out.Status != "replayed" || out.App != f.app.Slug || out.PromotionAttemptID != attempt ||
			out.DeploymentID != source.ID || out.ArtifactPin != state.APISandboxArtifactPin(source) ||
			out.IsolatedDeploymentID == "" || out.IsolatedDeploymentID == source.ID || out.Path != "/catalog" ||
			out.Method != http.MethodGet || out.HTTPStatus != 500 || out.CheckedAt == nil {
			t.Fatalf("wrong exact replay evidence: %+v", out)
		}
	}
	cliID := uuid.NewString()
	type cliResult struct {
		raw    []byte
		stderr string
		err    error
	}
	done := make(chan cliResult, 1)
	go func() {
		raw, stderr, err := f.runCLI(append(diagnose, "--recheck", source.ID, "--replay-id", cliID, "--fixture-file", fixture)...)
		done <- cliResult{raw, stderr, err}
	}()
	for deadline := time.Now().Add(15 * time.Second); ; {
		if _, err := f.store.AppBySlug(ctx, apiSandboxSlug(cliID)); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("CLI never reserved the isolated replay")
		}
		select {
		case failed := <-done:
			t.Fatalf("CLI replay failed to start: %s %s (%v)", failed.raw, failed.stderr, failed.err)
		case <-time.After(50 * time.Millisecond):
		}
	}
	probe.drive(ctx, t, cliID)
	res := <-done
	if res.err != nil {
		t.Fatalf("CLI replay failed: %s %s (%v)", res.raw, res.stderr, res.err)
	}
	var cli api.ProductionReplay
	must(json.Unmarshal(res.raw, &cli))
	assertReplay(cli)
	raw, stderr, err := f.runCLI(append(diagnose, "--replay-id", cliID)...)
	if err != nil {
		t.Fatalf("CLI replay lookup failed: %s (%v)", stderr, err)
	}
	var resumed api.ProductionReplay
	must(json.Unmarshal(raw, &resumed))
	assertReplay(resumed)
	if resumed.ID != cli.ID || resumed.IsolatedDeploymentID != cli.IsolatedDeploymentID || !resumed.CheckedAt.Equal(*cli.CheckedAt) {
		t.Fatalf("CLI lookup changed the original replay evidence: %+v", resumed)
	}
	f.reconnect()
	action.Arguments["fixture"] = map[string]bool{"catalog_failure": true}
	var accepted struct {
		api.ProductionReplay
		Lookup struct {
			Tool      string         `json:"tool"`
			Arguments map[string]any `json:"arguments"`
		} `json:"lookup"`
	}
	f.call(action.Tool, action.Arguments, &accepted)
	if accepted.ID == "" || accepted.ID == cliID || accepted.Status != "pending" || accepted.Lookup.Tool != "gregale_get_production_replay" {
		t.Fatalf("MCP did not launch a distinct replay: %+v", accepted)
	}
	probe.drive(ctx, t, accepted.ID)
	f.reconnect()
	var hosted api.ProductionReplay
	f.call(accepted.Lookup.Tool, accepted.Lookup.Arguments, &hosted)
	assertReplay(hosted)
	serving, err := server.soleProductionDeployment(ctx, f.app.ID)
	must(err)
	if serving != releases[3] || probe.calls.Load() != 2 || hosted.IsolatedDeploymentID == cli.IsolatedDeploymentID {
		t.Fatalf("replays did not use independent isolated copies while release 4 served: %s", serving)
	}
	t.Logf("CLI and MCP replayed GET /catalog and recorded HTTP 500 from retained release %s using two isolated copies. Release %s served production throughout.", source.ID, serving)
	readDiagnosis()

	must(os.Remove(filepath.Join(artifact.workload, "main.py")))
	_, stderr, err = f.runCLI(append(diagnose, "--recheck", source.ID)...)
	if err == nil || !strings.Contains(stderr, productionReplayArtifactUnavailable) {
		t.Fatalf("CLI did not report the missing artifact: %s (%v)", stderr, err)
	}
	refused := f.callRaw(action.Tool, action.Arguments)
	raw, err = json.Marshal(refused.StructuredContent)
	must(err)
	if !refused.IsError || !strings.Contains(string(raw), productionReplayArtifactUnavailable) || probe.calls.Load() != 2 {
		t.Fatalf("MCP did not report the missing artifact: %s", raw)
	}
	t.Log("Both entry points reported the missing artifact without starting another probe.")
}
