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
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/previewrepro"
	"github.com/onebox-faas/faas/pkg/routeprobe"
	"github.com/onebox-faas/faas/pkg/state"
)

const productionRepairWorkload = "services/catalog"

func TestPreviewProductionRepairFastAPI(t *testing.T) {
	testPreviewProductionHandoffFastAPI(t, true, false, previewRepair)
}

func writeProductionRepairSource(t *testing.T, repo string, broken bool) {
	t.Helper()
	workload := filepath.Join(repo, productionRepairWorkload)
	if err := os.MkdirAll(workload, 0700); err != nil {
		t.Fatal(err)
	}
	const source = `import os
from fastapi import FastAPI
from fastapi.responses import JSONResponse

app = FastAPI()

@app.get("/health")
def health():
    return {"ready": True}

@app.get("/catalog")
def catalog():
    sku = "widget"
    release = os.environ.get("FIXTURE_DEPLOYMENT_ID", "local")
    if os.environ.get("CATALOG_PRODUCTION_TEST") == "1":
        sku = "LOOKUP_SKU"
    try:
        price = {"widget": 7}[sku]
    except KeyError:
        return JSONResponse(status_code=500, content={
            "error_class": "http_5xx",
            "release": release,
        })
    return {"price": price, "release": release}
`
	sku := "widget"
	if broken {
		sku = "missing"
	}
	for name, data := range map[string]string{
		"main.py":          strings.Replace(source, "LOOKUP_SKU", sku, 1),
		"requirements.txt": "fastapi\nuvicorn\n",
	} {
		if err := os.WriteFile(filepath.Join(workload, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func observeProductionRepairRuntime(ctx context.Context, store *state.PgStore, app state.App, runtime, release, path string) (routeprobe.ServingResult, error) {
	result := routeprobe.ServingResult{URL: "https://" + app.Slug + ".gregale.app" + path, DeploymentID: release}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, runtime+path, nil)
	if err != nil {
		return result, err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return result, err
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(res.Body, 1024))
	if err != nil {
		return result, err
	}
	result.HTTPStatus = res.StatusCode
	if result.HTTPStatus == http.StatusInternalServerError {
		result.RequestID, err = recordProductionFailureFixture(ctx, store, app, result, path, string(body))
		return result, err
	}
	var payload struct {
		Release string `json:"release"`
	}
	if err := json.Unmarshal(body, &payload); err != nil || payload.Release != release {
		return result, fmt.Errorf("FastAPI response did not identify deployment %s", release)
	}
	return result, nil
}

type productionRepairFixture struct {
	app                            state.App
	predecessor, candidate, commit string
	source                         string
	admin, agent                   *api.Client
	runCLI                         func(...string) ([]byte, string, error)
	reconnect                      func()
	call                           func(string, map[string]any, any)
	stageNewer                     func() state.Deployment
	submit                         func(productionDraftTestInput)
}

func testProductionRepairFromReceipt(t *testing.T, f productionRepairFixture) {
	t.Helper()
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	attempt, err := api.NewDeploymentPromotionAttemptID()
	must(err)
	_, err = f.admin.PatchDeploymentTrafficIfServing(api.ContextWithDeploymentPromotionAttempt(ctx, attempt), f.candidate, 100, f.predecessor)
	must(err)
	failure, err := f.agent.VerifyDeploymentPromotion(ctx, f.app.Slug, attempt, api.PromotionServingVerificationRequest{})
	must(err)
	if failure.Status != api.PromotionServingFailed || failure.ObservedDeploymentID != f.candidate || failure.HTTPStatus != 500 ||
		!api.ValidPromotionServingRequestID(failure.RequestID) {
		t.Fatalf("the committed production app did not produce the failure: %+v", failure)
	}
	newer := f.stageNewer()
	_, err = f.admin.PatchDeploymentTrafficIfServing(ctx, newer.ID, 100, f.candidate)
	must(err)
	expected, command := productionRepairHandoff(t, f, "promotion_attempt_id", attempt)
	if expected.Repository != "octo/fastapi" || expected.CommitSHA != f.commit || expected.DeploymentID != f.candidate ||
		expected.SourceRoot != productionRepairWorkload || expected.Method != http.MethodGet || expected.Path != "/catalog" ||
		expected.RecordedHTTPStatus != 500 || expected.PromotionAttemptID != attempt || !strings.Contains(command, attempt) {
		t.Fatalf("MCP handoff lost original production provenance: %+v %s", expected, command)
	}
	checkout, testEnv, testedTree := checkLocalProductionRepair(t, f, expected)
	current, err := f.admin.GetDeployment(ctx, newer.ID)
	must(err)
	if current.TrafficPercent != 100 || browserRepairGitHead(ctx, t, f.source, "HEAD") != newer.CommitSHA {
		t.Fatal("local repair changed serving traffic or the source checkout")
	}
	t.Logf("After %s took traffic, promotion %s selected %s at %s. The original checkout returned HTTP 500 and edited Git tree %s returned HTTP 200.", newer.ID, attempt, f.candidate, f.commit, testedTree)
	if f.submit != nil {
		f.submit(productionDraftTestInput{fixture: f, attempt: attempt, checkout: checkout, env: testEnv, newer: newer})
	}
}

func testProductionRepairFromIncident(t *testing.T, f productionRepairFixture, id string) {
	t.Helper()
	current, err := f.admin.GetDeployment(t.Context(), f.predecessor)
	if err != nil || current.TrafficPercent != 100 {
		t.Fatalf("repair must start after the checked rollback: %+v (%v)", current, err)
	}
	sourceHead := browserRepairGitHead(t.Context(), t, f.source, "HEAD")
	if sourceHead == f.commit {
		t.Fatal("the source checkout must point at a different commit")
	}
	expected, command := productionRepairHandoff(t, f, "incident_id", id)
	if expected.IncidentID != id || expected.PromotionAttemptID != "" || expected.AppID != f.app.ID ||
		expected.Repository != "octo/fastapi" || expected.CommitSHA != f.commit || expected.DeploymentID != f.candidate ||
		expected.SourceRoot != productionRepairWorkload || expected.Method != http.MethodGet || expected.Path != "/catalog" ||
		expected.RecordedHTTPStatus != 500 || !strings.Contains(command, "--from-incident "+id) {
		t.Fatalf("MCP handoff selected the wrong incident source: %+v %s", expected, command)
	}
	checkout, testEnv, testedTree := checkLocalProductionRepair(t, f, expected)
	current, err = f.admin.GetDeployment(t.Context(), f.predecessor)
	if err != nil || current.TrafficPercent != 100 || browserRepairGitHead(t.Context(), t, f.source, "HEAD") != sourceHead {
		t.Fatalf("local repair changed the restored release or the source checkout: %+v (%v)", current, err)
	}
	t.Logf("After rollback restored %s, incident %s selected failing release %s at %s. GET /catalog returned HTTP 500 on that commit and HTTP 200 on edited tree %s.", f.predecessor, id, f.candidate, f.commit, testedTree)
	if f.submit != nil {
		f.submit(productionDraftTestInput{fixture: f, incident: id, checkout: checkout, env: testEnv, newer: state.Deployment{ID: f.predecessor}})
	}
}

func testFirstFailingProductionRepair(t *testing.T, f productionRepairFixture, releases [4]string, selectedAttempt string) {
	t.Helper()
	ctx := t.Context()
	commits := map[string]bool{}
	var deployments [4]api.DeploymentResponse
	for i, release := range releases {
		d, err := f.agent.GetDeployment(ctx, release)
		if err != nil || !api.ValidSourceConfigurationCommit(d.CommitSHA) || commits[d.CommitSHA] {
			t.Fatalf("release %d needs its own exact Git commit: %+v (%v)", i+1, d, err)
		}
		commits[d.CommitSHA], deployments[i] = true, d
	}
	if deployments[1].TrafficPercent != 100 || deployments[3].TrafficPercent != 0 {
		t.Fatalf("diagnosis must reopen after rollback from release 4 to release 2: %+v", deployments)
	}
	f.reconnect()
	type diagnosis struct {
		FirstFailing *previewrepro.ProductionRepairHandoff `json:"first_failing_repair"`
		Original     *previewrepro.ProductionRepairHandoff `json:"repair_handoff"`
	}
	var cli, hosted diagnosis
	raw, stderr, err := f.runCLI("release", "diagnose", "--app", f.app.Slug, "--from-promotion", selectedAttempt)
	if err != nil {
		t.Fatalf("fresh CLI diagnosis failed: %s (%v)", stderr, err)
	}
	if err := json.Unmarshal(raw, &cli); err != nil {
		t.Fatal(err)
	}
	f.call("gregale_get_incident_bundle", map[string]any{"app": f.app.Slug, "promotion_attempt_id": selectedAttempt}, &hosted)
	timeline, err := f.agent.GetReleaseTimeline(ctx, releases[2])
	if err != nil || timeline.Evidence == nil || timeline.Evidence.Promotion == nil {
		t.Fatalf("read first failing promotion: %+v (%v)", timeline.Evidence, err)
	}
	f.commit = deployments[2].CommitSHA
	expected := previewrepro.ProductionRepair{
		App: f.app.Slug, AppID: f.app.ID, Repository: "octo/fastapi", CommitSHA: f.commit, DeploymentID: releases[2],
		PromotionAttemptID: timeline.Evidence.Promotion.AttemptID, SourceRoot: productionRepairWorkload,
		Method: http.MethodGet, Path: "/catalog", RecordedHTTPStatus: http.StatusInternalServerError,
	}
	for surface, got := range map[string]*previewrepro.ProductionRepairHandoff{"CLI": cli.FirstFailing, "hosted MCP": hosted.FirstFailing} {
		if !api.ValidDeploymentAttemptID(expected.PromotionAttemptID) || expected.PromotionAttemptID == selectedAttempt ||
			got == nil || got.ProductionRepair != expected ||
			got.StartRepairCommand != expected.Command("../"+expected.App+"-repair")+" --fetch --json" {
			t.Fatalf("%s repair did not pin release 3 after restoring 2: %+v", surface, got)
		}
	}
	if hosted.Original == nil || hosted.Original.DeploymentID != releases[3] || hosted.Original.PromotionAttemptID != selectedAttempt {
		t.Fatalf("lost the original failure handoff for release 4: %+v", hosted.Original)
	}
	checkout, env, fixedTree := checkLocalProductionRepair(t, f, hosted.FirstFailing.ProductionRepair)
	restored, err := f.admin.GetDeployment(ctx, releases[1])
	if err != nil || restored.TrafficPercent != 100 || browserRepairGitHead(ctx, t, f.source, "HEAD") != deployments[3].CommitSHA {
		t.Fatalf("repair changed the restored release or source checkout: %+v (%v)", restored, err)
	}
	t.Logf("After restoring release 2 (%s), fresh CLI and MCP sessions chose release 3 (%s), commit %s. Its checkout reproduced GET /catalog HTTP 500. Editing that checkout returned HTTP 200 on tree %s.", releases[1], releases[2], f.commit, fixedTree)
	f.submit(productionDraftTestInput{
		fixture: f, attempt: expected.PromotionAttemptID, checkout: checkout, env: env, newer: state.Deployment{ID: releases[1]},
	})
}

func productionRepairHandoff(t *testing.T, f productionRepairFixture, selector, id string) (previewrepro.ProductionRepair, string) {
	t.Helper()
	f.reconnect()
	var incident struct {
		Repair struct {
			previewrepro.ProductionRepair
			Command string `json:"start_repair_command"`
		} `json:"repair_handoff"`
	}
	f.call("gregale_get_incident_bundle", map[string]any{"app": f.app.Slug, selector: id}, &incident)
	return incident.Repair.ProductionRepair, incident.Repair.Command
}

func checkLocalProductionRepair(t *testing.T, f productionRepairFixture, expected previewrepro.ProductionRepair) (string, string, string) {
	t.Helper()
	checkout := filepath.Join(t.TempDir(), "repaired catalog")
	testEnv := filepath.Join(t.TempDir(), "local.env")
	if err := os.WriteFile(testEnv, []byte("CATALOG_PRODUCTION_TEST=1\nPYTHONDONTWRITEBYTECODE=1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"release", "repair", "--path", checkout, "--env-file", testEnv}
	if expected.IncidentID != "" {
		args = append(args, "--from-incident", expected.IncidentID)
	} else {
		args = append(args, "--app", f.app.Slug, "--from-promotion", expected.PromotionAttemptID)
	}
	type localResult struct {
		previewrepro.ProductionRepair
		Status   string `json:"status"`
		HTTP     int    `json:"local_http_status"`
		Tree     string `json:"tested_source_tree"`
		Workload string `json:"workload_directory"`
	}
	run := func(args ...string) localResult {
		t.Helper()
		data, stderr, err := f.runCLI(args...)
		if err != nil {
			t.Fatalf("local repair failed: %s %s (%v)", data, stderr, err)
		}
		var read localResult
		if err := json.Unmarshal(data, &read); err != nil {
			t.Fatalf("invalid repair result %s: %v", data, err)
		}
		return read
	}
	reproduced := run(append(args, "--source", f.source)...)
	if reproduced.ProductionRepair != expected || reproduced.Status != "matched" || reproduced.HTTP != 500 ||
		browserRepairGitHead(t.Context(), t, checkout, "HEAD") != f.commit ||
		reproduced.Tree != strings.TrimSpace(previewRepairGit(t.Context(), t, checkout, "rev-parse", "HEAD^{tree}")) {
		t.Fatalf("fresh CLI did not reproduce the original failure: %+v", reproduced)
	}
	writeProductionRepairSource(t, checkout, false)
	fixed := run(append(args, "--check-fix")...)
	if fixed.ProductionRepair != expected || fixed.Status != "passed" || fixed.HTTP != 200 ||
		fixed.Tree == reproduced.Tree || !api.ValidSourceConfigurationCommit(fixed.Tree) {
		t.Fatalf("edited source did not pass the original HTTP check: %+v", fixed)
	}
	if output := previewRepairGit(t.Context(), t, checkout, "diff", "--cached", "--name-only"); output != "" {
		t.Fatalf("checking the fix changed the user's Git index: %s", output)
	}
	previewRepairGit(t.Context(), t, checkout, "add", productionRepairWorkload+"/main.py")
	if expectedTree := previewRepairGit(t.Context(), t, checkout, "write-tree"); fixed.Tree != expectedTree {
		t.Fatalf("tested tree = %s, edited tree = %s", fixed.Tree, expectedTree)
	}
	return checkout, testEnv, fixed.Tree
}
