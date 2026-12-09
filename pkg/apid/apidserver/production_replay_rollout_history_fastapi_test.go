//go:build !no_pg

package apidserver

import (
	"context"
	"encoding/json"
	"html"
	"net/http"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/previewrepro"
	"github.com/onebox-faas/faas/pkg/state"
)

type mcpRolloutHistory struct {
	api.ProductionRolloutHistory
	Items []struct {
		api.ProductionRolloutHistoryEntry
		RollbackPlan *struct {
			Tool      string            `json:"tool"`
			Arguments map[string]string `json:"arguments"`
		} `json:"rollback_plan"`
	} `json:"items"`
}

func runRolloutHistoryCLI(t *testing.T, f productionDiagnosisFixture, args ...string) api.ProductionRolloutHistory {
	t.Helper()
	raw, stderr, err := f.runCLI(append([]string{"rollouts", "history", f.app.Slug}, args...)...)
	var history api.ProductionRolloutHistory
	if err != nil || json.Unmarshal(raw, &history) != nil {
		t.Fatalf("CLI rollout history: %s %s (%v)", raw, stderr, err)
	}
	return history
}

func requireRolloutHistoryEntry(t *testing.T, page api.ProductionRolloutHistory, want api.ProductionRolloutOutcome, serving string) api.ProductionRolloutHistoryEntry {
	t.Helper()
	if len(page.Items) != 1 || soleReleaseEvidenceTarget(page.CurrentTraffic) != serving ||
		!reflect.DeepEqual(page.Items[0].ProductionRolloutOutcome, want) || page.Items[0].AttemptPath == "" {
		t.Fatalf("history selected the wrong attempt or traffic: %+v, want %+v to show %s serving", page, want, serving)
	}
	return page.Items[0]
}

func requireHistoryPanel(ctx context.Context, t *testing.T, browser *comparisonApprovalBrowser, path string, entry api.ProductionRolloutHistoryEntry, serving string) string {
	t.Helper()
	path, _, _ = strings.Cut(path, "#")
	page := browser.getPage(ctx, path)
	if page.Code != http.StatusOK {
		t.Fatalf("rollout history dashboard returned %d", page.Code)
	}
	_, panel, found := strings.Cut(page.Body.String(), `<section id="production-rollout-history"`)
	panel, _, closed := strings.Cut(panel, "</section>")
	if !found || !closed || strings.Count(panel, "<article>") != 1 ||
		!strings.Contains(panel, entry.PromotionAttemptID) || !strings.Contains(panel, entry.DeploymentID) ||
		!strings.Contains(panel, entry.Status+" · <time") ||
		!strings.Contains(panel, "HTTP "+strconv.Itoa(entry.Verification.HTTPStatus)+" from <code>"+entry.Verification.ObservedDeploymentID) ||
		!strings.Contains(panel, "100% of production traffic to <code>"+serving) ||
		strings.Contains(panel, "Review guarded rollback") != entry.RollbackAvailable {
		t.Fatalf("rollout history dashboard returned a different entry: %s", panel)
	}
	return panel
}

func assertProductionRolloutHistoryAttempt(ctx context.Context, t *testing.T, f productionDiagnosisFixture, browser *comparisonApprovalBrowser, want api.ProductionRolloutOutcome, serving string) {
	t.Helper()
	page := runRolloutHistoryCLI(t, f, "--status", want.Status, "--attempt", want.PromotionAttemptID)
	entry := requireRolloutHistoryEntry(t, page, want, serving)
	var mcp mcpRolloutHistory
	f.call("gregale_list_rollout_outcomes", map[string]any{"app": f.app.Slug, "attempt_id": want.PromotionAttemptID}, &mcp)
	if len(mcp.Items) != 1 || soleReleaseEvidenceTarget(mcp.CurrentTraffic) != serving || !reflect.DeepEqual(mcp.Items[0].ProductionRolloutHistoryEntry, entry) ||
		(mcp.Items[0].RollbackPlan != nil) != want.RollbackAvailable {
		t.Fatalf("MCP history did not recover the exact CLI outcome: %+v", mcp)
	}
	if p := mcp.Items[0].RollbackPlan; p != nil && (p.Tool != "gregale_plan_rollback" || p.Arguments["comparison_id"] != want.ComparisonID) {
		t.Fatalf("MCP history offered a different guarded rollback: %+v", p)
	}
	requireHistoryPanel(ctx, t, browser, entry.AttemptPath, entry, serving)
}

func testProductionRolloutHistoryPages(ctx context.Context, t *testing.T, f productionDiagnosisFixture, fixture *comparisonRolloutOutcomeFixture, failed previewrepro.ProductionFixRelease, serving string) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var check state.IncidentRepairCheck
	var raw []byte
	must(fixture.pool.QueryRow(ctx, `SELECT incident_repair_check FROM deployment_promotion_receipts
		WHERE app_id=$1 AND attempt_id=$2`, f.app.ID, failed.PromotionAttemptID).Scan(&raw))
	must(json.Unmarshal(raw, &check))

	// Add earlier transitions on this app using the same candidate twice.
	// Use the real private-preview artifacts for observed HTTP evidence.
	earlier := fixture.stageHistory()
	runtime := startPreviewRepairRuntime(ctx, t, fixture.workload, "FIXTURE_DEPLOYMENT_ID="+earlier.ID)
	now := time.Now().UTC()
	older := make([]string, 0, 2)
	for index, status := range []string{api.ReleaseGitHubCheckVerified, api.ReleaseGitHubCheckAborted} {
		targetID, observedRuntime, phase := earlier.ID, runtime, "complete"
		if status == api.ReleaseGitHubCheckAborted {
			targetID, observedRuntime, phase = failed.Rollout.PredecessorDeploymentID, fixture.predecessorRuntime, "aborted"
		}
		code, _, err := fetchProductionReplayRuntime(ctx, observedRuntime, "/catalog", targetID, "release-4")
		must(err)
		if code != http.StatusOK {
			t.Fatalf("expected exact passing history evidence from %s, got HTTP %d", targetID, code)
		}
		attempt, err := api.NewDeploymentPromotionAttemptID()
		must(err)
		older = append(older, attempt)
		check.Target.FromComparison = uuid.NewString()
		finished := now.Add(time.Duration(index-2) * time.Minute).Truncate(time.Microsecond)
		proof := api.PromotionServingVerification{
			Status: api.PromotionServingVerified, URL: "https://" + f.app.Slug + ".gregale.app/catalog",
			ExpectedDeploymentID: targetID, ObservedDeploymentID: targetID, HTTPStatus: code, CheckedAt: time.Now().UTC(),
		}
		evidence := api.PromotionServingVerifications{ComparisonCanary: &api.ComparisonCanaryVerification{Status: api.PromotionServingVerified}}
		if phase == "aborted" {
			evidence.ComparisonCanary.Restoration = &proof
		} else {
			evidence.Repairs = map[string]api.PromotionServingVerification{check.Target.FromComparison: proof}
		}
		checkJSON, err := json.Marshal(check)
		must(err)
		evidenceJSON, err := json.Marshal(evidence)
		must(err)
		_, err = fixture.pool.Exec(ctx, `INSERT INTO deployment_promotion_receipts
			(app_id, attempt_id, request_hash, deployment_id, expected_serving_deployment_id, scope, project_id, environment_id, accepted_at, serving_verification, incident_repair_check)
			VALUES ($1,$2,repeat('a',64),$3,$4,'default','','',$5,$6,$7)`, f.app.ID, attempt, earlier.ID, failed.Rollout.PredecessorDeploymentID, finished.Add(-time.Second), evidenceJSON, checkJSON)
		must(err)
		_, err = fixture.pool.Exec(ctx, `UPDATE deployments SET stage_state=jsonb_set(stage_state,'{comparison_canary_attempt}',to_jsonb($2::text)),
			rollout_state='pending',rollout_completed_at=NULL,rollout_aborted_at=NULL WHERE id=$1`, earlier.ID, attempt)
		must(err)
		_, err = fixture.pool.Exec(ctx, `UPDATE deployments SET rollout_state=$2,
			rollout_completed_at=CASE WHEN $2='complete' THEN $3::timestamptz END,
			rollout_aborted_at=CASE WHEN $2='aborted' THEN $3::timestamptz END WHERE id=$1`, earlier.ID, phase, finished)
		must(err)
	}
	// A later reuse may reset the failed candidate's stage and timestamps.
	_, err := fixture.pool.Exec(ctx, `UPDATE deployments SET stage_state=stage_state-'comparison_canary_attempt',
		rollout_state='pending',rollout_completed_at=NULL WHERE id=$1`, failed.DeploymentID)
	must(err)

	f.reconnect()
	browser := newComparisonApprovalBrowser(ctx, t, fixture.browser.server, fixture.browser.handler, f.app.AccountID)
	dashboardPath := "/dashboard/apps/" + f.app.Slug + "?rollout_history=1&rollout_limit=1"
	var before string
	wantAttempts := []string{failed.PromotionAttemptID, older[1], older[0]}
	wantStatuses := []string{"failed", "aborted", "verified"}
	wantObserved := []string{failed.DeploymentID, failed.Rollout.PredecessorDeploymentID, earlier.ID}
	for index, attempt := range wantAttempts {
		query := map[string]any{"app": f.app.Slug, "limit": 1}
		args := []string{"--limit", "1"}
		if before != "" {
			query["before"] = before
			args = append(args, "--before", before)
		}
		cli := runRolloutHistoryCLI(t, f, args...)
		var mcp mcpRolloutHistory
		f.call("gregale_list_rollout_outcomes", query, &mcp)
		if len(cli.Items) != 1 || len(mcp.Items) != 1 || mcp.NextBefore != cli.NextBefore ||
			!reflect.DeepEqual(mcp.Items[0].ProductionRolloutHistoryEntry, cli.Items[0]) ||
			soleReleaseEvidenceTarget(cli.CurrentTraffic) != serving || soleReleaseEvidenceTarget(mcp.CurrentTraffic) != serving {
			t.Fatalf("history page %d disagreed across CLI and MCP: %+v %+v", index, cli, mcp)
		}
		entry := cli.Items[0]
		code := http.StatusOK
		if index == 0 {
			code = http.StatusInternalServerError
		}
		if entry.PromotionAttemptID != attempt || entry.Status != wantStatuses[index] || entry.Verification == nil ||
			entry.Verification.ObservedDeploymentID != wantObserved[index] || entry.Verification.HTTPStatus != code ||
			entry.Verification.ProductionVerificationPath() != "/catalog" || entry.RollbackAvailable || mcp.Items[0].RollbackPlan != nil {
			t.Fatalf("page %d returned an incorrect or actionable historical attempt: %+v", index, entry)
		}
		panel := requireHistoryPanel(ctx, t, browser, dashboardPath, entry, serving)
		next := regexp.MustCompile(`href="([^"]+)" rel="next"`).FindStringSubmatch(panel)
		if index < len(wantAttempts)-1 {
			if len(next) != 2 || cli.NextBefore == "" || cli.NextBefore == before {
				t.Fatalf("page %d omitted a new cursor", index)
			}
			dashboardPath = html.UnescapeString(next[1])
		} else if len(next) != 0 || cli.NextBefore != "" {
			t.Fatalf("last page offered another cursor")
		}
		before = cli.NextBefore
	}
	filtered := runRolloutHistoryCLI(t, f, "--status", "aborted", "--limit", "1")
	if len(filtered.Items) != 1 || filtered.Items[0].PromotionAttemptID != older[1] || filtered.NextBefore != "" {
		t.Fatalf("aborted history filter returned a different page: %+v", filtered)
	}
	t.Logf("Fresh sessions paged failed %s, aborted %s, and verified %s from %s after %s replaced the failed deployment. The original HTTP 500 and both HTTP 200 responses retained exact IDs, and history survived resetting the old deployment state.",
		wantAttempts[0], wantAttempts[1], wantAttempts[2], f.app.Slug, serving)
}
