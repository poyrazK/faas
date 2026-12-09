//go:build !no_pg

package apidserver

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/previewrepro"
	"github.com/onebox-faas/faas/pkg/productionregression"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
)

func TestProductionReplayComparisonFastAPI(t *testing.T) {
	testPreviewProductionHandoffFastAPI(t, true, false, previewProductionReplayComparison)
}

func TestProductionReplayComparisonRollbackFastAPI(t *testing.T) {
	t.Run("cutover_recovery", func(t *testing.T) {
		testPreviewProductionHandoffFastAPI(t, true, false, previewProductionReplayComparisonRollback)
	})
	t.Run("stale_approval", func(t *testing.T) {
		testPreviewProductionHandoffFastAPI(t, false, true, previewProductionReplayComparisonRollback)
	})
}

type productionReplayComparisonArtifacts map[string]productionReplayTestArtifact

func (artifacts productionReplayComparisonArtifacts) CheckPresent(ctx context.Context, key, signature string) error {
	for _, artifact := range artifacts {
		if key == artifact.key {
			return artifact.CheckPresent(ctx, key, signature)
		}
	}
	return storage.ErrNotFound
}

func testProductionReplayComparison(ctx context.Context, t *testing.T, f productionDiagnosisFixture, server *server, releases [4]string, attempt, repo string,
	slot *atomic.Pointer[productionReplayProbe], artifacts productionReplayComparisonArtifacts, removeCheck func(string), deploy func(state.Deployment) state.Deployment, release productionRepairReleaseFixture) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	baseline, candidate := releases[1], releases[2]
	probe := &productionReplayProbe{server: server, store: f.store, parent: f.app, serving: releases[3],
		sources: map[string]productionReplayFixtureRelease{}}
	for id, artifact := range artifacts {
		release, err := f.store.DeploymentByID(ctx, id)
		must(err)
		probe.sources[id] = productionReplayFixtureRelease{Deployment: release, artifact: artifact}
	}
	server.WithRollbackArtifactVerifier(artifacts)
	slot.Store(probe)
	must(f.store.UpsertAppEnvInScope(ctx, f.app.AccountID, f.app.ID, api.DefaultEnvScope, "PRODUCTION_ONLY", "fixture"))
	removeCheck(candidate)

	diagnose := []string{"release", "diagnose", "--app", f.app.Slug, "--from-promotion", attempt}
	type action struct {
		Tool      string         `json:"tool"`
		Arguments map[string]any `json:"arguments"`
	}
	type diagnosis struct {
		Regression productionregression.Result `json:"production_regression"`
		Command    string                      `json:"replay_comparison_command"`
		Comparison *action                     `json:"replay_comparison"`
		Rollback   json.RawMessage             `json:"rollback_review"`
	}
	readDiagnosis := func() *action {
		t.Helper()
		raw, stderr, err := f.runCLI(diagnose...)
		if err != nil {
			t.Fatalf("CLI diagnosis failed: %s (%v)", stderr, err)
		}
		var cli, hosted diagnosis
		must(json.Unmarshal(raw, &cli))
		f.call("gregale_get_incident_bundle", map[string]any{"app": f.app.Slug, "promotion_attempt_id": attempt}, &hosted)
		if cli.Regression.Outcome != "inconclusive" || hosted.Regression.Outcome != "inconclusive" || hosted.Rollback != nil ||
			!strings.HasSuffix(cli.Command, "--recheck "+candidate+" --compare-with "+baseline) ||
			hosted.Comparison == nil || hosted.Comparison.Tool != "gregale_compare_production_replays" ||
			hosted.Comparison.Arguments["deployment_id"] != candidate || hosted.Comparison.Arguments["baseline_deployment_id"] != baseline {
			t.Fatalf("diagnosis did not pin the isolated comparison: CLI %+v, MCP %+v", cli, hosted)
		}
		return hosted.Comparison
	}
	start := readDiagnosis()
	id, ok := start.Arguments["comparison_id"].(string)
	if !ok || !canonicalSandboxComparisonID(id) {
		t.Fatalf("MCP action has no resumable comparison ID: %+v", start)
	}
	const fixture = `{"catalog_failure":true,"order_id":9007199254740993}`
	seed := map[string]any{"catalog_failure": true, "order_id": json.Number("9007199254740993")}
	fixturePath := filepath.Join(t.TempDir(), "fixture.json")
	must(os.WriteFile(fixturePath, []byte(fixture), 0600))

	type commandResult struct {
		raw    []byte
		stderr string
		err    error
	}
	done := make(chan commandResult, 1)
	go func() {
		raw, stderr, err := f.runCLI(append(append([]string{}, diagnose...), "--recheck", candidate, "--compare-with", baseline,
			"--comparison-id", id, "--fixture-file", fixturePath)...)
		done <- commandResult{raw, stderr, err}
	}()
	var queued api.ProductionReplayComparison
	for deadline := time.Now().Add(15 * time.Second); ; {
		out, err := f.admin.GetProductionReplayComparison(ctx, f.app.Slug, attempt, id)
		if err == nil {
			queued = out
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("CLI never reserved the comparison: %v", err)
		}
		select {
		case result := <-done:
			t.Fatalf("CLI comparison failed to start: %s %s (%v)", result.raw, result.stderr, result.err)
		case <-time.After(50 * time.Millisecond):
		}
	}
	start.Arguments["fixture"] = seed
	type startedComparison struct {
		api.ProductionReplayComparison
		Lookup action `json:"lookup"`
	}
	var accepted startedComparison
	f.call(start.Tool, start.Arguments, &accepted)
	if queued.ID != id || queued.Status != "pending" || queued.Baseline.ID == queued.Candidate.ID ||
		accepted.Lookup.Tool != "gregale_get_production_replay_comparison" ||
		!reflect.DeepEqual(accepted.ProductionReplayComparison, queued) {
		t.Fatalf("MCP retry did not recover the CLI's pair: got %+v, want %+v", accepted, queued)
	}
	start.Arguments["fixture"] = map[string]any{"catalog_failure": false, "order_id": json.Number("9007199254740993")}
	conflict := f.callRaw(start.Tool, start.Arguments)
	if raw, err := json.Marshal(conflict.StructuredContent); err != nil || !conflict.IsError ||
		!strings.Contains(string(raw), "production_replay_comparison_id_conflict") {
		t.Fatalf("comparison ID accepted a different fixture: %s (%v)", raw, err)
	}

	probe.drive(t, queued.Baseline.ID, queued.Candidate.ID)
	result := <-done
	if result.err != nil {
		t.Fatalf("CLI comparison failed: %s %s (%v)", result.raw, result.stderr, result.err)
	}
	var cli api.ProductionReplayComparison
	must(json.Unmarshal(result.raw, &cli))
	assertSide := func(side api.ProductionReplay, release string, status int) {
		t.Helper()
		if side.DeploymentID != release || side.ArtifactPin != state.APISandboxArtifactPin(probe.sources[release].Deployment) ||
			side.IsolatedDeploymentID == "" || side.IsolatedDeploymentID == release || side.Kind != "replay" ||
			side.Status != "replayed" || side.HTTPStatus != status || side.Method != http.MethodGet || side.Path != "/catalog" || side.CheckedAt == nil {
			t.Fatalf("incorrect receipt for %s: %+v", release, side)
		}
	}
	assertSide(cli.Baseline, baseline, 200)
	assertSide(cli.Candidate, candidate, 500)
	if cli.Status != "compared" || cli.ID != id || cli.FixtureSHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(fixture))) ||
		cli.Baseline.IsolatedDeploymentID == cli.Candidate.IsolatedDeploymentID ||
		cli.ReleaseDiffPath != "/v1/deployments/"+candidate+"/diff?against="+baseline {
		t.Fatalf("comparison did not bind both observations to the same fixture: %+v", cli)
	}
	f.reconnect()
	var resumed struct {
		api.ProductionReplayComparison
		Repair *action `json:"repair"`
	}
	f.call(accepted.Lookup.Tool, accepted.Lookup.Arguments, &resumed)
	raw, stderr, err := f.runCLI(append(diagnose, "--comparison-id", id)...)
	if err != nil {
		t.Fatalf("CLI comparison lookup failed: %s (%v)", stderr, err)
	}
	var reopened struct {
		api.ProductionReplayComparison
		RepairCommand string `json:"start_repair_command"`
	}
	must(json.Unmarshal(raw, &reopened))
	serving, err := server.soleProductionDeployment(ctx, f.app.ID)
	must(err)
	if !reflect.DeepEqual(cli, resumed.ProductionReplayComparison) || !reflect.DeepEqual(cli, reopened.ProductionReplayComparison) ||
		probe.calls.Load() != 2 || serving != releases[3] {
		t.Fatalf("comparison lookup changed evidence or serving state: CLI %+v, MCP %+v, serving %s", reopened, resumed, serving)
	}
	t.Logf("One paired GET compared %s (HTTP 200) and %s (HTTP 500). CLI and MCP reopened both exact receipts while %s served production.", baseline, candidate, serving)
	if resumed.Repair == nil || resumed.Repair.Tool != "gregale_get_production_comparison_repair" ||
		resumed.Repair.Arguments["comparison_id"] != id || !strings.Contains(reopened.RepairCommand, "--from-comparison "+id) {
		t.Fatalf("the CLI and MCP did not offer repair for comparison %s: %+v, %q", id, resumed.Repair, reopened.RepairCommand)
	}
	checkout, localEnv := testReplayComparisonRepairCheckout(t, f, repo, cli, probe.sources[candidate].Deployment, resumed.Repair.Tool, resumed.Repair.Arguments)
	serving, err = server.soleProductionDeployment(ctx, f.app.ID)
	must(err)
	if serving != releases[3] || probe.calls.Load() != 2 {
		t.Fatalf("local repair changed serving traffic or reran isolated probes: %s (%d probes)", serving, probe.calls.Load())
	}
	readDiagnosis()
	draft := testReplayComparisonDraft(t, f, probe, artifacts, cli, repo, checkout, localEnv, deploy)

	must(os.Remove(filepath.Join(artifacts[candidate].workload, "main.py")))
	start.Arguments["comparison_id"], start.Arguments["fixture"] = uuid.NewString(), seed
	var missing startedComparison
	f.call(start.Tool, start.Arguments, &missing)
	probe.drive(t, missing.Baseline.ID, missing.Candidate.ID)
	var blocked api.ProductionReplayComparison
	f.call(missing.Lookup.Tool, missing.Lookup.Arguments, &blocked)
	assertSide(blocked.Baseline, baseline, 200)
	if blocked.Status != "unavailable" || blocked.Candidate.DeploymentID != candidate ||
		blocked.Candidate.Blocker != productionReplayArtifactUnavailable || blocked.Candidate.IsolatedDeploymentID != "" ||
		blocked.FixtureSHA256 != cli.FixtureSHA256 || probe.calls.Load() != 5 {
		t.Fatalf("missing candidate did not preserve the baseline receipt: %+v", blocked)
	}
	raw, stderr, err = f.runCLI(append(diagnose, "--comparison-id", blocked.ID)...)
	var cliBlocked api.ProductionReplayComparison
	if err == nil || json.Unmarshal(raw, &cliBlocked) != nil || !reflect.DeepEqual(cliBlocked, blocked) {
		t.Fatalf("CLI did not recover the same unavailable candidate and observed baseline: %s %s (%v)", raw, stderr, err)
	}
	refused := f.callRaw(resumed.Repair.Tool, map[string]any{"app": f.app.Slug, "comparison_id": blocked.ID})
	raw, err = json.Marshal(refused.StructuredContent)
	must(err)
	if !refused.IsError || !strings.Contains(string(raw), "production_replay_repair_unavailable") {
		t.Fatalf("the blocked comparison offered a repair: %s", raw)
	}
	t.Log("Both interfaces reported the missing candidate artifact alongside the baseline HTTP 200.")
	testMergedComparisonRepair(t, f, release, draft, cli, artifacts[baseline], repo, checkout, serving)

}

func testReplayComparisonRepairCheckout(t *testing.T, f productionDiagnosisFixture, repo string, comparison api.ProductionReplayComparison,
	candidate state.Deployment, tool string, arguments map[string]any) (string, string) {
	t.Helper()
	var handoff struct {
		previewrepro.ProductionRepairHandoff
		Fixture json.RawMessage `json:"fixture"`
	}
	f.call(tool, arguments, &handoff)
	expected := previewrepro.ProductionRepair{
		App: f.app.Slug, AppID: f.app.ID, ComparisonID: comparison.ID, FixtureSHA256: comparison.FixtureSHA256,
		DeploymentID: candidate.ID, Repository: "octo/fastapi", CommitSHA: candidate.CommitSHA, SourceRoot: productionRepairWorkload,
		Method: http.MethodGet, Path: "/catalog", RecordedHTTPStatus: http.StatusInternalServerError,
	}
	if handoff.ProductionRepair != expected || handoff.StartRepairCommand != expected.Handoff().StartRepairCommand || len(handoff.Fixture) != 0 {
		t.Fatalf("MCP repair did not return the pinned source handoff: %+v", handoff.ProductionRepairHandoff)
	}
	originalHead := browserRepairGitHead(t.Context(), t, repo, "HEAD")
	if originalHead == candidate.CommitSHA {
		t.Fatal("source checkout should already be on the newer release")
	}
	checkout := filepath.Join(t.TempDir(), "comparison repair")
	env := filepath.Join(t.TempDir(), "local.env")
	// The pinned fixture must win over test values supplied for this checkout.
	if err := os.WriteFile(env, []byte("GREGALE_API_SANDBOX=0\nGREGALE_API_SANDBOX_SEED={}\nPYTHONDONTWRITEBYTECODE=1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"release", "repair", "--app", f.app.Slug, "--from-comparison", handoff.ComparisonID, "--path", checkout, "--env-file", env}
	type localResult struct {
		previewrepro.ProductionRepair
		Status  string `json:"status"`
		HTTP    int    `json:"local_http_status"`
		Tree    string `json:"tested_source_tree"`
		Command string `json:"check_fix_command"`
	}
	run := func(args ...string) localResult {
		t.Helper()
		raw, stderr, err := f.runCLI(args...)
		if err != nil {
			t.Fatalf("comparison repair failed: %s %s (%v)", raw, stderr, err)
		}
		var result localResult
		if err := json.Unmarshal(raw, &result); err != nil {
			t.Fatalf("invalid repair result: %s (%v)", raw, err)
		}
		return result
	}
	broken := run(append(args, "--source", repo)...)
	if broken.ProductionRepair != expected || broken.Status != "matched" || broken.HTTP != 500 ||
		browserRepairGitHead(t.Context(), t, checkout, "HEAD") != candidate.CommitSHA ||
		broken.Tree != previewRepairGit(t.Context(), t, checkout, "rev-parse", "HEAD^{tree}") ||
		!strings.Contains(broken.Command, "--from-comparison "+comparison.ID) {
		t.Fatalf("repair did not reproduce release 3 at its exact Git commit: %+v", broken)
	}
	source := filepath.Join(checkout, productionRepairWorkload, "main.py")
	raw, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	fixedSource := strings.Replace(string(raw), "status = 500 if True", "status = 500 if False", 1)
	if fixedSource == string(raw) {
		t.Fatal("the candidate checkout did not contain the intended bug")
	}
	if err := os.WriteFile(source, []byte(fixedSource), 0600); err != nil {
		t.Fatal(err)
	}
	fixed := run(append(args, "--check-fix")...)
	if fixed.ProductionRepair != expected || fixed.Status != "passed" || fixed.HTTP != 200 ||
		fixed.Tree == broken.Tree || browserRepairGitHead(t.Context(), t, repo, "HEAD") != originalHead ||
		previewRepairGit(t.Context(), t, checkout, "diff", "--cached", "--name-only") != "" {
		t.Fatalf("comparison fix did not pass on its edited tree: %+v", fixed)
	}
	previewRepairGit(t.Context(), t, checkout, "add", productionRepairWorkload+"/main.py")
	if want := previewRepairGit(t.Context(), t, checkout, "write-tree"); fixed.Tree != want {
		t.Fatalf("tested tree = %s, edited Git tree = %s", fixed.Tree, want)
	}
	t.Logf("MCP and CLI repair pinned %s at %s. GET /catalog reproduced HTTP 500 and the same fixture returned HTTP 200 on edited Git tree %s.", candidate.ID, candidate.CommitSHA, fixed.Tree)
	return checkout, env
}
