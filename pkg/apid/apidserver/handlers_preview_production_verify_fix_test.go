//go:build !no_pg

package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/previewrepro"
	"github.com/onebox-faas/faas/pkg/routeprobe"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPreviewProductionVerifyFixFastAPI(t *testing.T) {
	t.Run("cli", func(t *testing.T) { testPreviewProductionHandoffFastAPI(t, true, false, previewVerifyFix) })
	t.Run("hosted_mcp", func(t *testing.T) { testPreviewProductionHandoffFastAPI(t, false, false, previewVerifyFix) })
}

func TestProductionRegressionVerifyFixFastAPI(t *testing.T) {
	t.Run("cli", func(t *testing.T) { testPreviewProductionHandoffFastAPI(t, true, false, previewRegressionVerifyFix) })
	t.Run("hosted_mcp", func(t *testing.T) { testPreviewProductionHandoffFastAPI(t, false, false, previewRegressionVerifyFix) })
	t.Run("superseded", func(t *testing.T) {
		testPreviewProductionHandoffFastAPI(t, false, false, previewRegressionVerifyFixSuperseded)
	})
}

type productionRepairReleaseFixture struct {
	store               *state.PgStore
	accountID           string
	stage               func(commit, branch, predecessor, path string) state.Deployment
	probe               *atomic.Pointer[productionDraftProbe]
	callRaw             func(string, map[string]any) *mcp.CallToolResult
	removePreview       func()
	useDefaultCore      func()
	interrupt           func()
	restore             func() bool
	runVerifier         func()
	releaseLease        func(attempt string)
	supersede           bool
	onComparisonFailure func(comparison, promotion string, failed state.Deployment)
	canary              *comparisonCanaryFixture
}

func runFreshPromotionVerifier(ctx context.Context, apiServer *server, store *state.PgStore) {
	verifier := &server{store: store, log: apiServer.log, notif: apiServer.notif, servingPromotionProbe: apiServer.servingPromotionProbe, routeProbes: apiServer.routeProbes}
	verifier.runPromotionCheckPass(ctx, store)
}

func (p productionDraftProbe) observeProduction(ctx context.Context, slug, path string) (routeprobe.ServingResult, error) {
	if p.observeServing != nil {
		return p.observeServing(ctx, slug, path)
	}
	result := routeprobe.ServingResult{URL: "https://" + slug + ".gregale.app" + path, DeploymentID: p.DeploymentID}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.Runtime+path, nil)
	if err != nil {
		return result, err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return result, err
	}
	defer func() { _ = res.Body.Close() }()
	result.HTTPStatus = res.StatusCode
	if path == "/catalog" && p.useOtherDeploymentOnce != nil && p.useOtherDeploymentOnce.Swap(false) {
		result.DeploymentID = p.otherDeploymentID
	}
	return result, nil
}

func testMergedProductionRepair(ctx context.Context, t *testing.T, in productionDraftTestInput, draft confirmedProductionDraft, f productionRepairReleaseFixture, useCLI bool) {
	t.Helper()
	fixture := in.fixture
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	git := func(dir string, args ...string) string {
		t.Helper()
		return previewRepairGit(ctx, t, dir, append([]string{"-c", "user.name=Fixture", "-c", "user.email=fixture@example.test"}, args...)...)
	}
	git(fixture.source, "fetch", "--no-tags", "--quiet", in.checkout, draft.FixCommit)
	git(fixture.source, "merge", "--squash", "FETCH_HEAD")
	must(os.WriteFile(filepath.Join(fixture.source, "merge-note.txt"), []byte("Integrated after the verified draft"), 0600))
	git(fixture.source, "add", "merge-note.txt")
	git(fixture.source, "commit", "-qm", "Squash merge the verified repair")
	merge := git(fixture.source, "rev-parse", "HEAD")
	if merge == draft.FixCommit || git(fixture.source, "rev-parse", "HEAD^{tree}") == git(in.checkout, "rev-parse", draft.FixCommit+"^{tree}") {
		t.Fatal("the merge fixture must have a new commit and tree")
	}
	_, err := f.store.RecordPreviewProductionMerge(ctx, state.PreviewProductionMerge{AppID: fixture.app.ID,
		PreviewSlug: draft.App.Slug, Repository: draft.Set.RepoFullName, Branch: "main", HeadSHA: draft.FixCommit,
		MergeSHA: merge, InstallationID: draft.Set.InstallationID, RepositoryID: 123, PRNumber: draft.Set.PRNumber})
	must(err)
	must(f.store.ClosePRPreviewSet(ctx, draft.Set.InstallationID, draft.Set.RepoFullName, draft.Set.PRNumber))
	_, err = f.store.ClosePRPreview(ctx, draft.App.ID, time.Now().Add(state.PRPreviewClosedGrace))
	must(err)
	f.removePreview()
	if _, err := f.store.PRPreviewEnvironmentByRoot(ctx, draft.App.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("expected archived preview: %v", err)
	}

	if in.incident != "" {
		exact, err := fixture.agent.GetPreviewProductionForVerificationPath(ctx, draft.App.Slug, draft.Set.RepoFullName, "/catalog")
		must(err)
		different, err := fixture.agent.GetPreviewProductionForVerificationPath(ctx, draft.App.Slug, draft.Set.RepoFullName, "/health")
		must(err)
		if !exact.PreviewRetired || !exact.PreviewVerificationPathMatches || different.PreviewVerificationPathMatches {
			t.Fatalf("archived preview verification did not distinguish the original GET: %+v %+v", exact, different)
		}
	}

	candidate := f.stage(merge, "main", in.newer.ID, "/health")
	var stagedGETs atomic.Int32
	var otherDeployment atomic.Bool
	otherDeployment.Store(useCLI || in.incident != "")
	runtime := startPreviewRepairRuntime(ctx, t, filepath.Join(fixture.source, productionRepairWorkload))
	f.probe.Store(&productionDraftProbe{AppID: fixture.app.ID, DeploymentID: candidate.ID, Runtime: runtime, stagedGETs: &stagedGETs,
		otherDeploymentID: in.newer.ID, useOtherDeploymentOnce: &otherDeployment})
	args := []string{"release", "verify-fix", "--from-promotion", in.attempt, "--tracking-url", draft.TrackingURL}
	incidentArgs := map[string]any{"app": fixture.app.Slug, "promotion_attempt_id": in.attempt, "repair_tracking_url": draft.TrackingURL}
	if in.incident != "" {
		args = []string{"release", "verify-fix", "--from-incident", in.incident}
		incidentArgs = map[string]any{"incident_id": in.incident}
		f.useDefaultCore()
	}
	type cliProgress struct {
		previewrepro.IncidentRepairStatus
		NextCommand string `json:"next_command"`
	}
	readIncidentCLI := func() cliProgress {
		t.Helper()
		raw, stderr, err := fixture.runCLI("incidents", "show", in.incident)
		if err != nil {
			t.Fatalf("could not recover repair from CLI incident: %s %s (%v)", raw, stderr, err)
		}
		var out struct {
			Repair cliProgress `json:"repair_progress"`
		}
		must(json.Unmarshal(raw, &out))
		if out.Repair.IncidentID != in.incident || out.Repair.Production == nil {
			t.Fatalf("incident has no matching repair progress: %+v", out.Repair)
		}
		return out.Repair
	}
	readCLI := func() previewrepro.ProductionFixRelease {
		t.Helper()
		if in.incident != "" {
			return *readIncidentCLI().Production
		}
		raw, stderr, err := fixture.runCLI(args...)
		if err != nil {
			t.Fatalf("could not read repair from fresh CLI: %s %s (%v)", raw, stderr, err)
		}
		var out previewrepro.ProductionFixRelease
		must(json.Unmarshal(raw, &out))
		return out
	}
	type follow struct {
		Tool      string         `json:"tool"`
		Arguments map[string]any `json:"arguments"`
	}
	readMCP := func() (previewrepro.ProductionFixRelease, follow, follow, string) {
		t.Helper()
		if in.incident != "" {
			var out struct {
				previewrepro.IncidentRepairStatus
				Next follow `json:"next"`
			}
			fixture.call("gregale_get_incident_repair", incidentArgs, &out)
			if out.Production == nil || out.IncidentID != in.incident {
				t.Fatalf("default MCP lookup lost the incident repair: %+v", out)
			}
			return *out.Production, out.Next, out.Next, out.Status
		}
		var out struct {
			Tracking struct {
				Status     string                            `json:"status"`
				Plan       follow                            `json:"plan_promotion"`
				Verify     follow                            `json:"verify_production"`
				Production previewrepro.ProductionFixRelease `json:"production"`
			} `json:"repair_tracking"`
			Error any `json:"repair_tracking_error"`
		}
		fixture.call("gregale_get_incident_bundle", incidentArgs, &out)
		if out.Error != nil {
			t.Fatalf("MCP repair tracking failed: %+v", out.Error)
		}
		return out.Tracking.Production, out.Tracking.Plan, out.Tracking.Verify, out.Tracking.Status
	}
	checkReady := func(r previewrepro.ProductionFixRelease) {
		t.Helper()
		if r.Status != "awaiting_promotion" || r.IncidentID != in.incident || r.MergeCommitSHA != merge || r.DeploymentID != candidate.ID || r.Path != "/catalog" || r.Verification != nil {
			t.Fatalf("repair merge was not pinned: %+v", r)
		}
	}
	checkReady(readCLI())
	if in.incident != "" && !strings.HasSuffix(readIncidentCLI().NextCommand, "--from-incident "+in.incident+" --promote") {
		t.Fatal("CLI no longer offers the exact incident promotion command")
	}
	native, next, _, _ := readMCP()
	checkReady(native)
	if next.Tool != "gregale_plan_promotion" || next.Arguments["repair_tracking_url"] != draft.TrackingURL {
		t.Fatalf("the staged candidate has no repair promotion handoff: %+v", next)
	}
	var planID string
	if useCLI {
		_, stderr, err := fixture.runCLI(append(args, "--promote", "--yes")...)
		if err == nil || !strings.Contains(stderr, api.CodeApprovalRequired) {
			t.Fatalf("repair promotion did not request approval: %s (%v)", stderr, err)
		}
		for _, line := range strings.Split(stderr, "\n") {
			if id, ok := strings.CutPrefix(line, "PR promotion plan "); ok && api.ValidDeploymentAttemptID(id) {
				planID = id
			}
		}
	} else {
		var plan struct {
			ID        string                                  `json:"plan_id"`
			Candidate string                                  `json:"target_deployment_id"`
			Repair    *api.ProductionRepairVerificationTarget `json:"repair_verification"`
		}
		fixture.call(next.Tool, next.Arguments, &plan)
		if plan.Candidate != candidate.ID || plan.Repair == nil || plan.Repair.FromPromotion != in.attempt ||
			plan.Repair.FromIncident != in.incident || plan.Repair.FixCommitSHA != draft.FixCommit {
			t.Fatalf("MCP planned a different repair: %+v", plan)
		}
		planID = plan.ID
		blocked := f.callRaw("gregale_promote_deployment", map[string]any{"plan_id": planID})
		raw, err := json.Marshal(blocked.StructuredContent)
		must(err)
		if !blocked.IsError || !strings.Contains(string(raw), api.CodeApprovalRequired) {
			t.Fatalf("repair promotion did not require approval: %s", raw)
		}
	}
	var approvalID string
	approvals, err := fixture.agent.ListAgentApprovals(ctx)
	must(err)
	for _, approval := range approvals.Items {
		if approval.Path == "/v1/deployments/"+candidate.ID+"/traffic" && approval.Status == api.AgentApprovalPending {
			approvalID = approval.ID
		}
	}
	if approvalID == "" || planID == "" || stagedGETs.Load() == 0 {
		t.Fatalf("the original GET did not run on the exact staged candidate before approval: plan %q approval %q GETs %d", planID, approvalID, stagedGETs.Load())
	}
	serving, err := fixture.admin.GetDeployment(ctx, in.newer.ID)
	must(err)
	if serving.TrafficPercent != 100 {
		t.Fatal("approval was bypassed")
	}
	if in.incident != "" {
		fixture.reconnect()
		if useCLI {
			pending := readIncidentCLI()
			if pending.Status != "awaiting_approval" || !strings.HasSuffix(pending.NextCommand, "--resume "+planID) {
				t.Fatalf("CLI lost the original pending approval: %+v", pending)
			}
		} else {
			_, pending, _, status := readMCP()
			if status != "awaiting_approval" || pending.Tool != "gregale_wait_for_approval" ||
				pending.Arguments["approval_id"] != approvalID {
				t.Fatalf("default MCP did not recover approval %s: %s %+v", approvalID, status, pending)
			}
		}
	}
	must(f.store.DecideAgentApproval(ctx, approvalID, true, f.accountID, "Reviewed the exact staged repair"))
	fixture.reconnect()
	var promoted struct {
		Proof api.PromotionServingVerification `json:"serving_verification"`
	}
	if in.incident != "" {
		f.interrupt()
		if useCLI {
			approved := readIncidentCLI()
			if approved.Status != "promotion_approved" || !strings.HasSuffix(approved.NextCommand, "--resume "+planID) {
				t.Fatalf("CLI lost the approved promotion: %+v", approved)
			}
			if raw, stderr, err := fixture.runCLI("release", "traffic", "promote", "--resume", planID); err == nil {
				t.Fatalf("CLI survived the lost promotion response and disabled receipt connection: %s %s", raw, stderr)
			}
		} else {
			_, next, _, status := readMCP()
			if status != "promotion_approved" || next.Tool != "gregale_promote_deployment" || next.Arguments["plan_id"] != planID {
				t.Fatalf("default MCP lost the approved plan: %s %+v", status, next)
			}
			if out := f.callRaw(next.Tool, next.Arguments); !out.IsError {
				t.Fatalf("MCP accepted the promotion without its receipt: %+v", out)
			}
		}
		if !f.restore() || !otherDeployment.Load() {
			t.Fatal("the promotion connection must drop after acceptance and before any client-started GET")
		}
		fixture.reconnect()
		pending := readCLI()
		if pending.Status != "verification_pending" || pending.Verification != nil || pending.DeploymentID != candidate.ID ||
			!api.ValidDeploymentAttemptID(pending.PromotionAttemptID) {
			t.Fatalf("the accepted repair did not retain its queued proof: %+v", pending)
		}
		if f.supersede {
			git(fixture.source, "commit", "--allow-empty", "-qm", "Supersede the queued repair")
			newer := f.stage(git(fixture.source, "rev-parse", "HEAD"), "main", candidate.ID, "/catalog")
			_, err := fixture.admin.PatchDeploymentTrafficIfServing(ctx, newer.ID, 100, candidate.ID)
			must(err)
			f.runVerifier()
			mcpStatus, _, _, _ := readMCP()
			if status := readCLI(); status.Status != "superseded" || mcpStatus.Status != "superseded" ||
				status.DeploymentID != candidate.ID || status.Verification != nil || !otherDeployment.Load() {
				t.Fatalf("superseded repair should finish without probing: CLI %+v MCP %+v", status, mcpStatus)
			}
			t.Logf("A fresh verifier marked %s superseded after %s took traffic.", candidate.ID, newer.ID)
			return
		}
		// A fresh verifier gets a 200 attributed to the predecessor. The
		// leased attempt stays pending and a later worker retries it.
		f.runVerifier()
		if rejected := readCLI(); otherDeployment.Load() || rejected.Status != "verification_pending" || rejected.Verification != nil {
			t.Fatalf("wrong-release HTTP 200 should keep verification pending: %+v", rejected)
		}
		receiptProof, err := fixture.agent.VerifyDeploymentPromotion(ctx, fixture.app.Slug, pending.PromotionAttemptID,
			api.PromotionServingVerificationRequest{Repair: &api.ProductionRepairVerificationTarget{
				FromIncident: in.incident, PRNumber: draft.Set.PRNumber, FixCommitSHA: draft.FixCommit,
			}})
		must(err)
		if receiptProof.Status != api.PromotionServingPending || receiptProof.HTTPStatus != 0 {
			t.Fatalf("checking a queued job must report its pending state: %+v", receiptProof)
		}
		f.releaseLease(pending.PromotionAttemptID)
		f.runVerifier()
		observed := readCLI()
		if observed.Verification == nil {
			t.Fatalf("a restarted verifier did not retain the exact proof: %+v", observed)
		}
		promoted.Proof = *observed.Verification
		t.Logf("The promotion response was lost. Fresh verifiers rejected the predecessor's HTTP 200 and verified %s from the queue.", candidate.ID)
	} else if useCLI {
		raw, stderr, err := fixture.runCLI("release", "traffic", "promote", "--resume", planID)
		must(json.Unmarshal(raw, &promoted))
		if err == nil || promoted.Proof.Status != api.PromotionServingUnavailable ||
			promoted.Proof.HTTPStatus != http.StatusOK || promoted.Proof.ObservedDeploymentID != in.newer.ID || readCLI().Status != "awaiting_verification" {
			t.Fatalf("a response from the previous release should leave only verification pending: %s %s (%v)", raw, stderr, err)
		}
		raw, stderr, err = fixture.runCLI(append(args, "--check")...)
		if err != nil {
			t.Fatalf("could not resume verification from the original selector: %s %s (%v)", raw, stderr, err)
		}
		must(json.Unmarshal(raw, &promoted))
	} else {
		fixture.call("gregale_promote_deployment", map[string]any{"plan_id": planID}, &promoted)
	}
	if promoted.Proof.Status != api.PromotionServingVerified || promoted.Proof.HTTPStatus != 200 ||
		!promoted.Proof.MatchesExpectedDeployment(candidate.ID) || promoted.Proof.ProductionVerificationPath() != "/catalog" {
		t.Fatalf("missing exact production GET: %+v", promoted.Proof)
	}
	verified := readCLI()
	f.runVerifier()
	health, err := fixture.agent.VerifyDeploymentPromotion(ctx, fixture.app.Slug, verified.PromotionAttemptID, api.PromotionServingVerificationRequest{})
	must(err)
	if !health.VerifiesExpectedDeployment() || health.ProductionVerificationPath() != "/health" {
		t.Fatalf("normal and repair proof should retain their own paths: %+v", health)
	}
	git(fixture.source, "commit", "--allow-empty", "-qm", "Another production release")
	newer := f.stage(git(fixture.source, "rev-parse", "HEAD"), "main", candidate.ID, "/catalog")
	_, err = fixture.admin.PatchDeploymentTrafficIfServing(ctx, newer.ID, 100, candidate.ID)
	must(err)
	fixture.reconnect()
	mcpProof, _, _, mcpStatus := readMCP()
	for _, result := range []previewrepro.ProductionFixRelease{readCLI(), mcpProof} {
		if result.Status != "verified" || result.IncidentID != in.incident || result.MergeCommitSHA != merge || result.DeploymentID != candidate.ID ||
			result.Verification == nil || *result.Verification != promoted.Proof || result.PromotionAttemptID != verified.PromotionAttemptID ||
			result.CurrentTraffic == nil || len(result.CurrentTraffic.Deployments) != 1 ||
			result.CurrentTraffic.Deployments[0] != (api.ReleaseTrafficDeployment{DeploymentID: newer.ID, TrafficPercent: 100}) {
			t.Fatalf("historical proof was replaced by current traffic: %+v", result)
		}
	}
	wantStatus := "production_verified"
	if in.incident != "" {
		wantStatus = "verified"
	}
	if mcpStatus != wantStatus {
		t.Fatalf("MCP marked the wrong repair status: %s", mcpStatus)
	}
	t.Logf("Squash merge %s changed the reviewed tree. Both fresh entry points retained GET /catalog HTTP 200 from %s while %s served 100%%.", merge, candidate.ID, newer.ID)
}
