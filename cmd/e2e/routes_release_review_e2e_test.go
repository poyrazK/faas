//go:build !no_pg

package e2e_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/e2etest"
)

// TestE2E_Routes_ReleaseReviewAndSavedVerdict reads the advisory release
// verdicts from real gateway traffic and checks that the CLI, the Action
// artifact and the candidate's saved evidence agree with the budgeted review.
func TestE2E_Routes_ReleaseReviewAndSavedVerdict(t *testing.T) {
	// Build before starting the fixture's serving and idle timers.
	cli := buildGregaleCLI(t)
	f := newRoutesFixture(t, "routes-release-review")
	if f == nil {
		return
	}
	client := api.NewClient(f.h.APIDURL, f.key)
	canary := startRouteHealthCanary(t, f, f.app.Slug, f.app.ID, f.instance.DeploymentID, f.instance.ID, http.StatusInternalServerError)
	f.respond("/sparse", http.StatusOK, "sparse:stable")
	f.vmmd.SetResponseForPath(canary.candidateInstance, "/sparse", e2etest.FakeResponse{Status: http.StatusOK, Body: []byte("sparse:candidate")})

	// Keep enough samples in each minute even if its traffic weight dominates.
	measuredSamples := int(api.RouteHealthMinRequests)
	routes := []struct {
		path, status, reason string
		candidateStatus      int
		samplesPerMinute     int
	}{
		{"/checkout", "regressed", "candidate_exceeds_budget_and_worsened", http.StatusInternalServerError, measuredSamples},
		{"/health", "within_policy", "within_budget", http.StatusOK, measuredSamples},
		{"/sparse", "unknown", "insufficient_requests", http.StatusOK, 1},
	}
	budget := int64(100) // 1% 5xx
	budgets := make([]api.RouteMonitorRoute, 0, len(routes))
	for _, route := range routes {
		budgets = append(budgets, api.RouteMonitorRoute{Method: http.MethodGet, Path: route.path, Max5xxRateBPS: &budget})
	}
	zero := int64(0)
	if _, err := client.SetEnvironmentRouteBudgets(t.Context(), canary.slug, "", api.SetEnvironmentRouteBudgetsRequest{
		AppID: canary.appID, RequestID: uuid.NewString(), Enabled: true, Routes: budgets,
		ExpectedRevision: &zero, ExpectedAppRevision: &zero,
	}); err != nil {
		t.Fatalf("set route budgets: %v", err)
	}

	// Start after both deployments are serving and the gateway is shipping.
	// The overlap query counts UTC minutes wholly inside both serving periods.
	f.waitTelemetry(t, http.MethodGet, "/health", 2)
	from := time.Now().UTC().Add(10 * time.Second).Truncate(time.Minute).Add(time.Minute)
	until := from.Add(api.RouteHealthWindows * time.Minute)
	for minute := from; minute.Before(until); minute = minute.Add(time.Minute) {
		time.Sleep(time.Until(minute))
		for _, route := range routes {
			collectRouteReleaseSamples(t, f, route.path, route.candidateStatus, route.samplesPerMinute, minute.Add(time.Minute))
		}
	}

	time.Sleep(time.Until(until.Add(api.RequestAnalyticsSettleLag)))
	// Replay the actual gateway rows at a settled historic window. This exercises
	// the full request envelope without waiting for it in the live capture test.
	const shift = time.Hour
	shiftedFrom, shiftedUntil := from.Add(-shift), until.Add(-shift)
	if _, err := f.h.Pool.Exec(t.Context(), `UPDATE request_telemetry
		SET received_at=received_at - $4::bigint * interval '1 second', admitted_minute=admitted_minute - $4::bigint * interval '1 second'
		WHERE app_id=$1 AND admitted_minute>=$2 AND admitted_minute<$3`, f.app.ID, from, until, int64(shift/time.Second)); err != nil {
		t.Fatalf("replay captured request admissions: %v", err)
	}
	if _, err := f.h.Pool.Exec(t.Context(), `UPDATE deployments SET created_at=least(created_at,$3) WHERE id IN ($1,$2)`,
		canary.stable.ID, canary.candidate.ID, shiftedFrom); err != nil {
		t.Fatalf("place both live releases before replayed admissions: %v", err)
	}
	if _, err := f.h.Pool.Exec(t.Context(), `INSERT INTO request_analytics_coverage_intervals(node_name,source_kind,covered_since,covered_until)
		SELECT name,'raw',$1::timestamptz,$2::timestamptz FROM compute_nodes WHERE active AND created_at < $2
		UNION ALL SELECT 'routes-replay-fixture','raw',$1,$2`, shiftedFrom, shiftedUntil.Add(api.CustomerRequestEnvelopeTimeout)); err != nil {
		t.Fatalf("seed the replayed completion coverage: %v", err)
	}
	from, until = shiftedFrom, shiftedUntil
	since, end := from.Format(time.RFC3339), until.Format(time.RFC3339)
	options := api.RouteReleaseReviewOptions{Scope: "default", Since: since, Until: end, BaselineDeployment: canary.stable.ID}
	review := settledRouteReleaseReview(t, client, canary, options)
	if review.AppID != canary.appID || review.Scope != options.Scope || review.EnvironmentID != "" ||
		review.BaselineDeployment != canary.stable.ID || review.CandidateDeployment != canary.candidate.ID ||
		!review.From.Equal(from) || !review.Until.Equal(until) || review.Reason != "" || len(review.Routes) != len(routes) {
		t.Fatalf("release review identity or route count did not match the canary: %+v", review)
	}
	verdicts := make(map[string]api.RouteReleaseVerdict, len(review.Routes))
	for _, row := range review.Routes {
		if row.Method != http.MethodGet {
			t.Fatalf("unexpected method in release review: %+v", row)
		}
		verdicts[row.Path] = row.Verdict
	}
	for _, route := range routes {
		verdict, found := verdicts[route.path]
		if !found {
			t.Fatalf("review missing GET %s: %+v", route.path, review.Routes)
		}
		if verdict.Status != route.status || verdict.Reason != route.reason || verdict.SharedMinutes != api.RouteHealthWindows {
			t.Fatalf("GET %s verdict = %+v, want %s/%s after %d shared minutes", route.path, verdict, route.status, route.reason, api.RouteHealthWindows)
		}
	}

	args := []string{"api", "route", "compare", canary.slug, "--scope", options.Scope,
		"--baseline", canary.stable.ID, "--candidate", canary.candidate.ID, "--since", since, "--until", end}
	for _, check := range []struct {
		flag string
		code int
	}{
		{"", 0},
		{"--fail-on-regression", 1},
		{"--fail-on-incomplete", 1},
	} {
		reviewArgs := append(slices.Clone(args), "--budgeted")
		if check.flag != "" {
			reviewArgs = append(reviewArgs, check.flag)
		}
		got := runRouteReleaseCLI[api.RouteReleaseReview](t, f, cli, check.code, reviewArgs...)
		if !reflect.DeepEqual(got, review) {
			t.Fatalf("CLI review with %q = %+v, want API review %+v", check.flag, got, review)
		}
	}

	snapshot := runRouteReleaseReviewAction(t, f.h.APIDURL, f.key, cli, canary, routeReviewActionCase{
		environment: "default", mode: "strict", from: since, until: end, wantExit: 1,
		wantRows: []string{"GET /checkout | Regressed |", "GET /health | Within policy |", "GET /sparse | Unknown | insufficient requests"},
	})
	if snapshot.EvidenceSHA256 == "" || snapshot.EvidenceSHA256 != review.EvidenceSHA256 ||
		snapshot.SavedAt.IsZero() || !reflect.DeepEqual(snapshot.Evidence, review.Evidence()) {
		t.Fatalf("saved review did not retain all verdicts and evidence: %+v", snapshot)
	}
	saveReview := append(slices.Clone(args), "--budgeted", "--save-review")
	for _, gate := range []string{"--fail-on-regression", "--fail-on-incomplete"} {
		retry := runRouteReleaseCLI[api.RouteReleaseReviewSnapshot](t, f, cli, 1, append(slices.Clone(saveReview), gate)...)
		if !reflect.DeepEqual(retry, snapshot) {
			t.Fatalf("repeated review save with %s = %+v, want original review %+v", gate, retry, snapshot)
		}
	}
	reviews, err := client.ListAppRouteReleaseReviews(t.Context(), canary.slug, canary.candidate.ID, "", options.Scope, "")
	if err != nil || len(reviews.Items) != 1 || reviews.NextBefore != "" || !reflect.DeepEqual(reviews.Items[0], snapshot) {
		t.Fatalf("candidate's saved reviews = %+v, err = %v, want one copy of %+v", reviews, err, snapshot)
	}
	savedReviewArgs := []string{canary.slug, "--candidate", canary.candidate.ID, "--scope", options.Scope}
	listArgs := append([]string{"api", "route", "reviews", "list"}, savedReviewArgs...)
	if got := runRouteReleaseCLI[api.RouteReleaseReviewSnapshotPage](t, f, cli, 0, listArgs...); !reflect.DeepEqual(got, reviews) {
		t.Fatalf("CLI saved review list = %+v, want %+v", got, reviews)
	}
	showArgs := append([]string{"api", "route", "reviews", "show"}, savedReviewArgs...)
	showArgs = append(showArgs, "--digest", snapshot.EvidenceSHA256)
	if got := runRouteReleaseCLI[api.RouteReleaseReviewSnapshot](t, f, cli, 0, showArgs...); !reflect.DeepEqual(got, snapshot) {
		t.Fatalf("CLI saved review = %+v, want Action artifact %+v", got, snapshot)
	}

	saveArgs := append(slices.Clone(args), "--route", "GET /checkout", "--save-verdict", "--fail-on-incomplete")
	saved := runRouteReleaseCLI[api.RouteReleaseVerdictSnapshot](t, f, cli, 0, saveArgs...)
	evidence := saved.Evidence
	if saved.EvidenceSHA256 == "" || saved.SavedAt.IsZero() || evidence.AppID != canary.appID ||
		evidence.Scope != options.Scope || evidence.EnvironmentID != "" || evidence.Method != http.MethodGet ||
		evidence.Path != "/checkout" || !evidence.From.Equal(from) || !evidence.Until.Equal(until) ||
		evidence.Comparison.BaselineDeployment != canary.stable.ID || evidence.Comparison.CandidateDeployment != canary.candidate.ID ||
		evidence.Comparison.Verdict == nil || !reflect.DeepEqual(*evidence.Comparison.Verdict, verdicts["/checkout"]) {
		t.Fatalf("saved verdict did not match the reviewed evidence: %+v", saved)
	}
	if repeated := runRouteReleaseCLI[api.RouteReleaseVerdictSnapshot](t, f, cli, 0, saveArgs...); !reflect.DeepEqual(repeated, saved) {
		t.Fatalf("repeated save = %+v, want original snapshot %+v", repeated, saved)
	}
	page, err := client.ListAppRouteReleaseVerdicts(t.Context(), canary.slug, canary.candidate.ID, "")
	if err != nil || len(page.Items) != 1 || page.NextBefore != "" || !reflect.DeepEqual(page.Items[0], saved) {
		t.Fatalf("candidate's saved verdicts = %+v, err = %v, want one copy of %+v", page, err, saved)
	}
	if _, err := f.h.Pool.Exec(t.Context(), `UPDATE deployments SET deleted_at=now() WHERE id=$1`, canary.candidate.ID); err != nil {
		t.Fatalf("soft-clear candidate: %v", err)
	}
	archived, err := client.ListAppRouteReleaseVerdicts(t.Context(), canary.slug, canary.candidate.ID, "")
	if err != nil || !reflect.DeepEqual(archived, page) {
		t.Fatalf("soft-clearing the candidate changed saved verdict access: %+v (%v)", archived, err)
	}
}

type routeReviewActionCase struct {
	environment, mode, from, until string
	wantExit                       int
	wantRows                       []string
}

func runRouteReleaseReviewAction(t *testing.T, apiURL, key, cli string, canary routeHealthCanary, check routeReviewActionCase) api.RouteReleaseReviewSnapshot {
	t.Helper()
	cmd, outputPath, summaryPath := routeReviewActionCommand(t, apiURL, key, cli, canary.slug, check.environment, canary.candidate.ID)
	cmd.Env = append(cmd.Env, "REVIEW_BASELINE="+canary.stable.ID,
		"REVIEW_FROM="+check.from, "REVIEW_UNTIL="+check.until, "REVIEW_MODE="+check.mode,
	)
	output, err := cmd.CombinedOutput()
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != check.wantExit {
		summary, _ := os.ReadFile(summaryPath)
		t.Fatalf("route review Action %s should exit %d: %v\n%s\n%s", check.mode, check.wantExit, err, output, summary)
	}
	summary := string(readRouteReviewActionFile(t, summaryPath))
	outputs := readRouteReviewActionOutputs(t, outputPath)
	wantStatus, wantLabel := "passed", "**Passed**"
	switch {
	case check.wantExit == 1:
		wantStatus, wantLabel = "blocked", "**Blocked**"
	case check.mode == "report-only":
		wantLabel = "**Reported**"
	}
	wantURL := strings.TrimRight(apiURL, "/") + "/dashboard/releases/" + canary.candidate.ID
	if outputs["status"] != wantStatus || outputs["evidence-path"] == "" || outputs["release-url"] != wantURL {
		t.Fatalf("Action did not preserve the %s review: %v\n%s", wantStatus, outputs, summary)
	}
	var snapshot api.RouteReleaseReviewSnapshot
	if err := json.Unmarshal(readRouteReviewActionFile(t, outputs["evidence-path"]), &snapshot); err != nil {
		t.Fatalf("decode Action artifact: %v", err)
	}
	if outputs["evidence-sha256"] != snapshot.EvidenceSHA256 {
		t.Fatalf("Action digest output %q differs from its JSON artifact %q", outputs["evidence-sha256"], snapshot.EvidenceSHA256)
	}
	for _, want := range append([]string{wantLabel, wantURL, snapshot.EvidenceSHA256, "Mode `" + check.mode + "`"}, check.wantRows...) {
		if !strings.Contains(summary, want) {
			t.Errorf("Action summary missing %q\n%s", want, summary)
		}
	}
	return snapshot
}

func routeReviewActionCommand(t *testing.T, apiURL, key, cli, app, environment, candidate string, args ...string) (*exec.Cmd, string, string) {
	t.Helper()
	dir := t.TempDir()
	outputPath, summaryPath := filepath.Join(dir, "outputs"), filepath.Join(dir, "summary.md")
	script := filepath.Join(repoRoot(), ".github", "actions", "route-release-review", "src", "review.py")
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Minute)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, "python3", append([]string{"-B", script}, args...)...)
	cmd.Env = append(os.Environ(),
		"GREGALE_API_URL="+apiURL, "GREGALE_TOKEN="+key,
		"HOME="+dir, "XDG_CONFIG_HOME="+dir, "RUNNER_TEMP="+dir,
		"GITHUB_OUTPUT="+outputPath, "GITHUB_STEP_SUMMARY="+summaryPath,
		"REVIEW_CLI="+cli, "REVIEW_APP="+app, "REVIEW_ENVIRONMENT="+environment, "REVIEW_CANDIDATE="+candidate,
	)
	return cmd, outputPath, summaryPath
}

func readRouteReviewActionFile(t *testing.T, path string) []byte {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func readRouteReviewActionOutputs(t *testing.T, path string) map[string]string {
	t.Helper()
	outputs := make(map[string]string)
	for line := range strings.SplitSeq(string(readRouteReviewActionFile(t, path)), "\n") {
		if key, value, ok := strings.Cut(line, "="); ok {
			outputs[key] = value
		}
	}
	return outputs
}

func collectRouteReleaseSamples(t *testing.T, f *routesFixture, path string, candidateStatus, samples int, until time.Time) {
	t.Helper()
	var stable, candidate int
	label := strings.TrimPrefix(path, "/")
	for time.Now().Before(until) && (stable < samples || candidate < samples) {
		_, body, status := f.get(t, path)
		switch {
		case status == http.StatusOK && string(body) == label+":stable":
			stable++
		case status == candidateStatus && string(body) == label+":candidate":
			candidate++
		default:
			t.Fatalf("GET %s: status=%d body=%q, want a response from the baseline or candidate", path, status, body)
		}
	}
	if stable < samples || candidate < samples || time.Now().After(until) {
		t.Fatalf("GET %s samples by %s: baseline=%d candidate=%d, want at least %d each within the minute", path, until, stable, candidate, samples)
	}
}

func settledRouteReleaseReview(t *testing.T, client *api.Client, canary routeHealthCanary, options api.RouteReleaseReviewOptions) api.RouteReleaseReview {
	t.Helper()
	deadline := time.Now().Add(45 * time.Second)
	for {
		report, err := client.GetAppRouteReleaseReview(t.Context(), canary.slug, canary.candidate.ID, options)
		if err != nil {
			t.Fatalf("read route release review: %v", err)
		}
		if !slices.ContainsFunc(report.Routes, func(row api.RouteReleaseReviewRow) bool {
			return row.Verdict.Reason == "telemetry_unavailable"
		}) {
			return report
		}
		if time.Now().After(deadline) {
			t.Fatalf("telemetry coverage did not settle for the release review: %+v", report.Routes)
		}
		time.Sleep(2 * time.Second)
	}
}

func runRouteReleaseCLI[T any](t *testing.T, f *routesFixture, bin string, wantCode int, args ...string) T {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, append([]string{"--json"}, args...)...)
	home := t.TempDir()
	cmd.Env = append(os.Environ(), "GREGALE_API_URL="+f.h.APIDURL, "GREGALE_TOKEN="+f.key,
		"HOME="+home, "XDG_CONFIG_HOME="+home)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	code := 0
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			t.Fatalf("gregale %s: %v\n%s", strings.Join(args, " "), err, stderr.String())
		}
		code = exitErr.ExitCode()
	}
	if code != wantCode {
		t.Fatalf("gregale %s exited %d, want %d\nstdout: %s\nstderr: %s", strings.Join(args, " "), code, wantCode, output, stderr.String())
	}
	var result T
	if err := json.Unmarshal(output, &result); err != nil {
		t.Fatalf("gregale %s JSON: %v\nstdout: %s\nstderr: %s", strings.Join(args, " "), err, output, stderr.String())
	}
	return result
}
