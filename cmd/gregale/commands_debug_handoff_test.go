package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/mcpmanagement"
)

func TestCmdDebugHandoffTimeline(t *testing.T) {
	dir := t.TempDir()
	captured := time.Now().UTC().Truncate(time.Second).Add(-30 * time.Minute)
	appHealth := api.AppHealthResponse{
		AppID: "app-1", ProjectID: "project-1", EnvironmentID: "stage-1", Scope: "staging",
		EvaluatedAt: captured.Format(time.RFC3339), MetricsAsOf: captured.Format(time.RFC3339),
		ValidForSeconds: 120, ServingDeploymentIDs: []string{"original-release"},
		Requests: &api.AppHealthRequests{
			Known: true, Coverage: "serving_deployments", DeploymentIDs: []string{"original-release"},
			WindowSeconds: 300, RequestCount: 100, ServerErrors: 20,
		},
	}
	raw, err := json.Marshal(map[string]any{
		"schema_version": mcpmanagement.ScopedIncidentBundleSchema, "generated_at": captured,
		"app": "checkout", "app_id": appHealth.AppID, "project_id": appHealth.ProjectID,
		"environment_id": appHealth.EnvironmentID, "scope": appHealth.Scope, "status": "partial",
		"triage":   api.AppHealthTriage{Code: api.AppHealthTriageRequestErrors, Summary: "Recurring 5xx | [example](https://example.test) <tag>"},
		"health":   map[string]any{"status": "ok", "result": appHealth, "read_finished_at": captured.Format(time.RFC3339)},
		"evidence": map[string]any{"status": "unavailable", "error": map[string]string{"code": "retained_sample_expired"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	incidentPath := filepath.Join(dir, "private incident.json")
	if err := os.WriteFile(incidentPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	baseline, err := mcpmanagement.ScopedIncidentRecoveryBaseline(raw)
	if err != nil {
		t.Fatal(err)
	}
	first := newDebugVerificationReport(baseline, true, "")
	first.CheckedAt = captured.Add(8 * time.Minute)
	first.Verdict, first.Reason, first.Summary = "inconclusive", "insufficient_traffic", "More traffic is required."
	first.IncidentSHA256 = debugVerificationIncidentDigest(raw)
	first.Resume = &debugVerificationResume{
		IncidentSHA256: first.IncidentSHA256,
		Rollout:        &mcpmanagement.RecoveryRolloutReference{DeploymentID: "tracked-release"},
	}
	first.NextCommand = "creator-local-command " + incidentPath
	firstPath := filepath.Join(dir, "first-check.json")
	if err := writeDebugVerificationReport(firstPath, first); err != nil {
		t.Fatal(err)
	}
	latest := newDebugVerificationReport(baseline, false, "")
	latest.CheckedAt = captured.Add(15 * time.Minute)
	latest.Verdict, latest.Reason, latest.Summary = "recovered", "http_5xx_below_threshold", "Enough requests were observed below the 5xx threshold."
	measurement := latest.Baseline
	measurement.RequestCount, measurement.ServerErrors, measurement.ErrorRatePct = 200, 1, new(0.5)
	measurement.MetricsAsOf = latest.CheckedAt.Add(-time.Minute)
	measurement.ServingDeploymentIDs = []string{"fixed-release"}
	latest.Current = &measurement
	latestPath := filepath.Join(dir, "legacy-retry.json")
	if err := writeDebugVerificationReport(latestPath, latest); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAAS_TOKEN", "")
	t.Setenv("FAAS_API", "http://127.0.0.1:1")
	var out, stderr bytes.Buffer
	oldOut, oldErr := osStdout, osStderr
	osStdout, osStderr = &out, &stderr
	t.Cleanup(func() { osStdout, osStderr = oldOut, oldErr })

	args := []string{"debug", "handoff", "--from", incidentPath, "--verification", latestPath, "--verification", firstPath}
	if code := Run(args); code != 0 {
		t.Fatalf("handoff exit=%d stderr=%s", code, &stderr)
	}
	text := out.String()
	for _, want := range []string{"# Incident handoff for checkout (staging)", "Recurring 5xx \\| \\[example\\]", "&lt;tag&gt;",
		"retained sample expired", "**recovered**", "1/200 5xx (0.50%)", "fixed-release", "inconclusive · wait expired",
		"Verification target", "tracked-release", "Since previous check",
		"inconclusive → recovered · A metric delta requires two conclusive verification checks."} {
		if !strings.Contains(text, want) {
			t.Errorf("handoff missing %q: %s", want, text)
		}
	}
	firstRow := strings.Index(text, "| "+first.CheckedAt.Format(time.RFC3339Nano)+" |")
	latestRow := strings.Index(text, "| "+latest.CheckedAt.Format(time.RFC3339Nano)+" |")
	if firstRow < 0 || latestRow <= firstRow || strings.Contains(text, dir) || strings.Contains(text, "creator-local-command") {
		t.Fatalf("handoff has an invalid timeline or local command: %s", text)
	}
	out.Reset()
	exit := Run(append([]string{"--json"}, args...))
	var handoff debugHandoffReport
	if err := json.Unmarshal(out.Bytes(), &handoff); err != nil || exit != 0 ||
		handoff.SchemaVersion != debugHandoffSchema || handoff.Latest == nil || handoff.Latest.Verdict != "recovered" ||
		len(handoff.Timeline) != 2 || handoff.Timeline[0].Association != "bundle_digest" || handoff.Timeline[1].Association != "saved_baseline" ||
		handoff.Timeline[0].VerificationTarget == nil || handoff.Timeline[0].VerificationTarget.DeploymentID != "tracked-release" ||
		handoff.Latest.VerificationTarget != nil || handoff.Timeline[0].Comparison != nil ||
		handoff.Latest.Comparison == nil || handoff.Latest.Comparison.Comparable || handoff.Latest.Comparison.Delta != nil ||
		handoff.Latest.Comparison.Reason != "inconclusive_check" || handoff.Latest.Comparison.Command != "" ||
		handoff.Latest.RecoveryComparison != nil ||
		handoff.Incident.Verification.NextCommand != "" || strings.Contains(out.String(), dir) {
		t.Fatalf("unexpected JSON handoff exit=%d error=%v output=%s", exit, err, &out)
	}

	for _, tc := range []struct {
		report debugVerificationReport
		want   string
	}{
		{first, "incident fingerprint mismatch"},
		{latest, "no incident fingerprint or matching saved baseline"},
	} {
		changed := *tc.report.RecoveryVerification
		foreign := tc.report
		foreign.RecoveryVerification = &changed
		foreign.Baseline.RequestCount++
		if foreign.IncidentSHA256 != "" {
			foreign.IncidentSHA256 = debugVerificationIncidentDigest(append(bytes.Clone(raw), '\n'))
			if foreign.Resume != nil {
				saved := *foreign.Resume
				saved.IncidentSHA256 = foreign.IncidentSHA256
				foreign.Resume = &saved
			}
		}
		foreignPath := filepath.Join(t.TempDir(), "foreign.json")
		if err := writeDebugVerificationReport(foreignPath, foreign); err != nil {
			t.Fatal(err)
		}
		out.Reset()
		stderr.Reset()
		if code := Run(append(args, "--verification", foreignPath)); code != 1 || out.Len() != 0 ||
			!strings.Contains(stderr.String(), tc.want) || !strings.Contains(stderr.String(), "foreign.json") {
			t.Fatalf("mismatched report exit=%d stdout=%s stderr=%s", code, &out, &stderr)
		}
	}
	out.Reset()
	if code := Run([]string{"debug", "handoff", "--from", incidentPath}); code != 0 ||
		!strings.Contains(out.String(), "usable verification baseline") {
		t.Fatalf("capture-only handoff exit=%d stdout=%s stderr=%s", code, &out, &stderr)
	}

	for _, flags := range [][]string{
		{"--from", incidentPath, "--latest"},
		{"--latest", "--incident-dir", dir},
		{"--latest", "--verification", latestPath},
		{"--archive", incidentPath, "--from", incidentPath},
		{"--archive", incidentPath, "--incident-dir", dir},
		{"--archive", incidentPath, "--latest"},
		{"--archive", incidentPath, "--verification", latestPath},
		{"--archive", ""},
	} {
		out.Reset()
		stderr.Reset()
		if code := Run(append([]string{"debug", "handoff"}, flags...)); code != 1 || out.Len() != 0 ||
			!strings.Contains(stderr.String(), "Invalid handoff options") {
			t.Fatalf("mixed selectors %v exit=%d stdout=%s stderr=%s", flags, code, &out, &stderr)
		}
	}

	t.Run("compare saved checks by fingerprint", func(t *testing.T) {
		const failedRelease = "00000000-0000-4000-8000-000000000611"
		const recoveredRelease = "00000000-0000-4000-8000-000000000612"
		path := filepath.Join(dir, "saved incident")
		saved, err := openDebugIncidentDirectory(path, true)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = saved.root.Close() }()
		if err := writeNewDebugArtifact(saved.root, debugIncidentBundleName, raw); err != nil {
			t.Fatal(err)
		}
		failed := newDebugVerificationReport(baseline, false, "")
		failed.CheckedAt = first.CheckedAt
		failed.Verdict, failed.Reason, failed.Summary = "still_failing", "http_5xx_above_threshold", "The first check still failed."
		failed.IncidentSHA256 = first.IncidentSHA256
		failedMeasurement := measurement
		failedMeasurement.RequestCount, failedMeasurement.ServerErrors, failedMeasurement.ErrorRatePct = 100, 10, new(10.0)
		failedMeasurement.MetricsAsOf = failed.CheckedAt.Add(-time.Minute)
		failedMeasurement.ServingDeploymentIDs = []string{failedRelease}
		failed.Current = &failedMeasurement
		measuredRecovery := latest
		measuredRecoveryCheck := *latest.RecoveryVerification
		measuredRecovery.RecoveryVerification = &measuredRecoveryCheck
		recoveredMeasurement := measurement
		recoveredMeasurement.ServingDeploymentIDs = []string{recoveredRelease}
		measuredRecovery.Current = &recoveredMeasurement
		save := func(report debugVerificationReport) debugVerificationReport {
			t.Helper()
			reportPath, err := saved.appendReport(report)
			if err != nil {
				t.Fatal(err)
			}
			report, err = saved.readReport(filepath.Base(reportPath))
			if err != nil {
				t.Fatal(err)
			}
			return report
		}
		previous, current := save(failed), save(measuredRecovery)
		releaseCommand := " release diff " + recoveredRelease + " --against " + failedRelease + " --app checkout"
		expectCommand := func(flag, path string) string {
			return "gregale debug verify " + flag + " " + recoveryArgument(path) + " --verification-sha256 " +
				current.artifactFingerprint + " --against-sha256 " + previous.artifactFingerprint
		}
		readHandoff := func(flag, path string) debugHandoffReport {
			t.Helper()
			out.Reset()
			stderr.Reset()
			code := Run([]string{"--json", "debug", "handoff", flag, path})
			var got debugHandoffReport
			if err := json.Unmarshal(out.Bytes(), &got); err != nil || code != 0 ||
				len(got.Timeline) < 2 || got.Latest == nil || got.Timeline[0].Comparison != nil {
				t.Fatalf("handoff exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
			}
			return got
		}
		pinned := readHandoff("--incident-dir", path)
		if pinned.Latest.Comparison == nil || pinned.Latest.Comparison.Command != expectCommand("--incident-dir", path) {
			t.Fatalf("latest check has no pinned comparison: %+v", pinned.Latest)
		}
		if recovery := pinned.Latest.RecoveryComparison; recovery == nil || recovery.SkippedChecks != 0 ||
			recovery.Command != pinned.Latest.Comparison.Command {
			t.Fatalf("adjacent recovery did not reuse the pinned pair: %+v", recovery)
		}

		gap := newDebugVerificationReport(baseline, false, "")
		gap.CheckedAt = previous.CheckedAt.Add(time.Minute)
		gap.Verdict, gap.Reason, gap.Summary = "inconclusive", "insufficient_traffic", "More traffic is required."
		gap.IncidentSHA256 = first.IncidentSHA256
		intervening := save(gap)
		later := newDebugVerificationReport(baseline, false, "")
		later.CheckedAt = current.CheckedAt.Add(time.Minute)
		later.Verdict, later.Reason, later.Summary = "inconclusive", "insufficient_traffic", "More traffic is required."
		later.IncidentSHA256 = first.IncidentSHA256
		save(later)
		archive, err := saved.readIncidentArchive()
		if err != nil {
			t.Fatal(err)
		}
		archivePath := filepath.Join(dir, "shared checkout.incident.json")
		if err := archive.write(archivePath); err != nil {
			t.Fatal(err)
		}

		for _, input := range [][2]string{{"--incident-dir", path}, {"--archive", archivePath}} {
			flag, location := input[0], input[1]
			got := readHandoff(flag, location)
			if len(got.Timeline) != 4 {
				t.Fatalf("expected failure, inconclusive, recovery, and a later check, got %d", len(got.Timeline))
			}
			row := got.Timeline[2]
			check := row.RecoveryComparison
			if check == nil || !check.Comparable || check.Command != expectCommand(flag, location) ||
				check.CurrentSHA256 != current.artifactFingerprint || check.PreviousSHA256 != previous.artifactFingerprint ||
				check.SkippedChecks != 1 || check.SkippedInconclusiveChecks != 1 ||
				check.ReleaseDiff.CurrentDeploymentID != recoveredRelease || check.ReleaseDiff.PreviousDeploymentID != failedRelease ||
				check.ReleaseDiff.Reason != "" || !strings.HasSuffix(check.ReleaseDiff.Command, releaseCommand) ||
				row.Comparison == nil || row.Comparison.Comparable || row.Comparison.PreviousSHA256 != intervening.artifactFingerprint ||
				got.Latest.Comparison == nil || got.Latest.Comparison.Reason != "inconclusive_check" {
				t.Fatalf("wrong comparison after saving another check: %+v", check)
			}
			saveCommand := " debug investigate --incident-dir " + recoveryArgument(path) + " --verification-sha256 " +
				current.artifactFingerprint + " --against-sha256 " + previous.artifactFingerprint + " --save"
			if (flag == "--incident-dir" && !strings.HasSuffix(check.ReleaseDiff.SaveCommand, saveCommand)) ||
				(flag == "--archive" && check.ReleaseDiff.SaveCommand != "") {
				t.Fatalf("unexpected recovery diff save action: %+v", check.ReleaseDiff)
			}
			out.Reset()
			code := Run([]string{"debug", "handoff", flag, location})
			for _, want := range []string{"**Recovered since last failure** · 5xx 10.00% → 0.50% (-9.50 pp) · 100 → 200 requests",
				"1 intervening check (1 inconclusive)", "**Compare with last failure**", check.Command,
				"**What changed before recovery?** · **Compare serving releases** (live)", releaseCommand,
				"inconclusive → recovered · A metric delta requires two conclusive verification checks."} {
				if code != 0 || !strings.Contains(out.String(), want) {
					t.Fatalf("handoff missing %q exit=%d stdout=%s stderr=%s", want, code, &out, &stderr)
				}
			}
			out.Reset()
			args := []string{"--json", "debug", "verify", flag, location, "--against-sha256", previous.artifactFingerprint, "--verification-sha256"}
			code = Run(append(args, strings.ToUpper(current.artifactFingerprint)))
			var comparison debugVerificationComparison
			if err := json.Unmarshal(out.Bytes(), &comparison); err != nil || code != 0 ||
				comparison.CurrentSHA256 != check.CurrentSHA256 || comparison.PreviousSHA256 != check.PreviousSHA256 ||
				!comparison.Current.CheckedAt.Equal(current.CheckedAt) || !comparison.Previous.CheckedAt.Equal(previous.CheckedAt) ||
				!comparison.Comparable || comparison.Delta == nil || comparison.Delta.ErrorRatePercentagePoints == nil ||
				*comparison.Delta.ErrorRatePercentagePoints != -9.5 {
				t.Fatalf("pinned comparison exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
			}
			out.Reset()
			stderr.Reset()
			if code := Run(append(args[1:], strings.Repeat("0", 64))); code != 1 || out.Len() != 0 ||
				!strings.Contains(stderr.String(), "no readable current verification") {
				t.Fatalf("missing pin exit=%d stdout=%s stderr=%s", code, &out, &stderr)
			}
			for _, test := range []struct {
				saved debugVerificationReport
				exit  int
			}{{previous, 1}, {intervening, 2}, {current, 0}} {
				out.Reset()
				stderr.Reset()
				code := Run([]string{"--json", "debug", "verify", flag, location,
					"--verification-sha256", strings.ToUpper(test.saved.artifactFingerprint)})
				var report debugVerificationReport
				if err := json.Unmarshal(out.Bytes(), &report); err != nil || code != test.exit || report.Verdict != test.saved.Verdict ||
					!report.CheckedAt.Equal(test.saved.CheckedAt) || report.Summary != test.saved.Summary {
					t.Fatalf("open pinned check exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
				}
			}
			out.Reset()
			stderr.Reset()
			if code := Run([]string{"debug", "verify", flag, location, "--verification-sha256", strings.Repeat("0", 64)}); code != 1 ||
				out.Len() != 0 || !strings.Contains(stderr.String(), "no readable verification") {
				t.Fatalf("missing verification exit=%d stdout=%s stderr=%s", code, &out, &stderr)
			}
		}

		for _, test := range []struct {
			flags []string
			error string
		}{
			{[]string{"--archive", archivePath, "--incident-dir", ""}, "choose one"},
			{[]string{"--verification-sha256", current.artifactFingerprint, "--wait", "0s"}, "cannot be used with --wait"},
			{[]string{"--verification-sha256", current.artifactFingerprint, "--against-sha256", ""}, "--against-sha256 requires"},
			{[]string{"--against-sha256", previous.artifactFingerprint}, "--verification-sha256 requires"},
			{[]string{"--verification-sha256", "", "--against-sha256", previous.artifactFingerprint}, "--verification-sha256 requires"},
		} {
			out.Reset()
			stderr.Reset()
			args := append([]string{"debug", "verify", "--incident-dir", path}, test.flags...)
			if code := Run(args); code != 1 || out.Len() != 0 || !strings.Contains(stderr.String(), test.error) {
				t.Fatalf("invalid comparison flags %v exit=%d stdout=%s stderr=%s", test.flags, code, &out, &stderr)
			}
		}

		for i := range archive.Files {
			if archive.Files[i].SHA256 == previous.artifactFingerprint {
				archive.Files[i].Data = append(bytes.Clone(archive.Files[i].Data), '\n')
			}
		}
		damaged := filepath.Join(dir, "damaged.incident.json")
		if err := archive.write(damaged); err != nil {
			t.Fatal(err)
		}
		out.Reset()
		stderr.Reset()
		if code := Run([]string{"debug", "verify", "--archive", damaged, "--verification-sha256", current.artifactFingerprint,
			"--against-sha256", previous.artifactFingerprint}); code != 1 || out.Len() != 0 ||
			!strings.Contains(stderr.String(), "previous verification") || !strings.Contains(stderr.String(), "fingerprint mismatch") {
			t.Fatalf("damaged pin exit=%d stdout=%s stderr=%s", code, &out, &stderr)
		}
		out.Reset()
		stderr.Reset()
		if code := Run([]string{"debug", "verify", "--archive", damaged, "--verification-sha256", previous.artifactFingerprint}); code != 1 ||
			out.Len() != 0 || !strings.Contains(stderr.String(), "fingerprint mismatch") {
			t.Fatalf("damaged saved verification exit=%d stdout=%s stderr=%s", code, &out, &stderr)
		}

		t.Run("save and reopen the recovery diff", func(t *testing.T) {
			var reads atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reads.Add(1)
				if r.Method != http.MethodGet {
					t.Errorf("unexpected request %s %s", r.Method, r.URL)
				}
				w.Header().Set("Content-Type", "application/json")
				enc := json.NewEncoder(w)
				switch r.URL.Path {
				case "/v1/apps/checkout":
					_ = enc.Encode(api.AppResponse{ID: appHealth.AppID, Slug: "checkout", ProjectID: appHealth.ProjectID})
				case "/v1/deployments/" + failedRelease, "/v1/deployments/" + recoveredRelease:
					_ = enc.Encode(api.DeploymentResponse{ID: strings.TrimPrefix(r.URL.Path, "/v1/deployments/"),
						AppID: appHealth.AppID, Scope: "staging"})
				case "/v1/deployments/" + recoveredRelease + "/diff":
					if r.URL.Query().Get("against") != failedRelease {
						t.Errorf("diff used the wrong comparison release: %s", r.URL)
					}
					_ = enc.Encode(api.ReleaseDiff{
						App: "checkout", From: &api.ReleaseDiffSide{DeploymentID: failedRelease, DeployedBy: "internal identity"},
						To: api.ReleaseDiffSide{DeploymentID: recoveredRelease}, Summary: "Recovery package updated",
						Code:   api.ReleaseDiffCode{CompareURL: "https://private.example.test/compare"},
						Config: api.ReleaseDiffConfig{Known: true, Variables: []api.ReleaseDiffKey{{Key: "TIMEOUT_MS", Change: "changed"}}},
						Dependencies: api.ReleaseDiffDependencies{
							Known: true, Changed: []api.ReleaseDiffPackage{{Name: "pg", From: "1.0.0", To: "2.0.0"}},
						},
					})
				default:
					t.Errorf("unexpected evidence read %s", r.URL)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			t.Setenv("FAAS_API", server.URL)
			t.Setenv("FAAS_TOKEN", "fp_live_test")

			saveArgs := []string{"debug", "investigate", "--incident-dir", path,
				"--verification-sha256", current.artifactFingerprint, "--against-sha256", previous.artifactFingerprint, "--save"}
			out.Reset()
			stderr.Reset()
			wrongPair := []string{"debug", "investigate", "--incident-dir", path,
				"--verification-sha256", previous.artifactFingerprint, "--against-sha256", current.artifactFingerprint, "--save"}
			if code := Run(wrongPair); code != 1 || out.Len() != 0 || reads.Load() != 0 ||
				!strings.Contains(stderr.String(), "choose a recovered check and an earlier failed check") {
				t.Fatalf("incorrectly ordered pin attempted collection: exit=%d stderr=%s", code, &stderr)
			}
			out.Reset()
			stderr.Reset()
			saveJSON := append([]string{"--json"}, saveArgs...)
			code := Run(saveJSON)
			var receipt debugInvestigateReceipt
			if err := json.Unmarshal(out.Bytes(), &receipt); err != nil || code != 0 || receipt.SavedArtifact == "" ||
				receipt.VerificationSHA256 != current.artifactFingerprint || receipt.AgainstSHA256 != previous.artifactFingerprint ||
				receipt.Result.Status != "available" || reads.Load() != 4 {
				t.Fatalf("save recovery diff exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
			}
			data, err := os.ReadFile(receipt.SavedArtifact)
			if err != nil || bytes.Contains(data, []byte("private.example.test")) || bytes.Contains(data, []byte("internal identity")) {
				t.Fatalf("saved recovery diff included live-only fields or could not be read: %v", err)
			}

			t.Setenv("FAAS_TOKEN", "")
			out.Reset()
			code = Run(saveJSON)
			var repeated debugInvestigateReceipt
			if err := json.Unmarshal(out.Bytes(), &repeated); err != nil || code != 0 ||
				repeated.Result.Status != "saved_only" || repeated.SavedArtifact != receipt.SavedArtifact || reads.Load() != 4 {
				t.Fatalf("repeated collection did not reuse the saved diff: exit=%d decode=%v stdout=%s", code, err, &out)
			}
			withDiffPath := filepath.Join(dir, "saved recovery diff.incident.json")
			out.Reset()
			if code := Run([]string{"debug", "incidents", "export", "--incident-dir", path, "--output", withDiffPath}); code != 0 {
				t.Fatalf("export saved recovery diff exit=%d stderr=%s", code, &stderr)
			}
			for _, source := range [][2]string{{"--incident-dir", path}, {"--archive", withDiffPath}} {
				handoff := readHandoff(source[0], source[1])
				release := handoff.Timeline[2].RecoveryComparison.ReleaseDiff
				if release.SavedSource == nil || release.SavedSource.Kind != debugRecoveryDiffEvidenceKind ||
					release.SavedSource.Artifact != filepath.Base(receipt.SavedArtifact) ||
					release.SavedSource.SHA256 != debugVerificationIncidentDigest(data) ||
					release.SaveCommand != "" || release.ViewCommand != release.SavedSource.reopenCommand(source[0], source[1]) {
					t.Fatalf("handoff lost recovery diff provenance: %+v", release)
				}
				if len(handoff.SavedRecoveryDiffs) != 1 || handoff.SavedRecoveryDiffs[0].Source != *release.SavedSource {
					t.Fatalf("handoff did not list the saved pair: %+v", handoff.SavedRecoveryDiffs)
				}
				out.Reset()
				code := Run([]string{"debug", "handoff", source[0], source[1]})
				if code != 0 || !strings.Contains(out.String(), "**View saved recovery diff**") ||
					!strings.Contains(out.String(), "Package pg 1.0.0 → 2.0.0") || reads.Load() != 4 {
					t.Fatalf("saved recovery diff was not rendered offline: exit=%d stderr=%s", code, &stderr)
				}
				reference, err := json.Marshal(release.SavedSource)
				if err != nil {
					t.Fatal(err)
				}
				out.Reset()
				code = Run([]string{"debug", "evidence", source[0], source[1], "--source", string(reference)})
				var verified api.ReleaseDiff
				if err := json.Unmarshal(out.Bytes(), &verified); err != nil || code != 0 || reads.Load() != 4 ||
					verified.From == nil || verified.From.DeploymentID != failedRelease || verified.To.DeploymentID != recoveredRelease ||
					len(verified.Dependencies.Changed) != 1 || verified.Dependencies.Changed[0].Name != "pg" {
					t.Fatalf("reopen recovery diff exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
				}
			}
			invalid, err := readDebugIncidentArchive(withDiffPath)
			if err != nil {
				t.Fatal(err)
			}
			for i := range invalid.Files {
				file := &invalid.Files[i]
				if file.Name != filepath.Base(receipt.SavedArtifact) {
					continue
				}
				var item debugSavedRecoveryDiff
				if err := json.Unmarshal(file.Data, &item); err != nil {
					t.Fatal(err)
				}
				item.ReleaseDiff.To.DeploymentID = failedRelease
				file.Data, err = json.Marshal(item)
				if err != nil {
					t.Fatal(err)
				}
				file.SHA256 = debugVerificationIncidentDigest(file.Data)
			}
			if _, err := invalid.handoff(); err == nil || !strings.Contains(err.Error(), "does not match the measured serving releases") {
				t.Fatalf("archive accepted a substituted release pair: %v", err)
			}

			importedFailure := failed
			importedCheck := *failed.RecoveryVerification
			importedFailure.RecoveryVerification = &importedCheck
			importedFailure.CheckedAt = intervening.CheckedAt.Add(time.Minute)
			imported := save(importedFailure)
			handoff := readHandoff("--incident-dir", path)
			recovery := handoff.Timeline[3].RecoveryComparison
			if recovery == nil || recovery.PreviousSHA256 != imported.artifactFingerprint || recovery.ReleaseDiff.SavedSource != nil ||
				len(handoff.SavedRecoveryDiffs) != 1 || handoff.SavedRecoveryDiffs[0].PreviousSHA256 != previous.artifactFingerprint {
				t.Fatalf("a closer failure changed the original saved diff association")
			}
		})
	})
}

func TestDebugHandoffRecoveryUsesComparableFailure(t *testing.T) {
	end := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	base := debugVerificationComparisonSide{
		AppID: "checkout", Scope: "staging", EnvironmentID: "stage-1", Signal: "latency", StartupGroup: "cold-start",
		Route: &api.DebugRouteSelector{Method: "POST", Path: "/checkout"}, RequestCount: new(int64(200)),
		Window:  &debugVerificationComparisonWindow{Start: end.Add(-5 * time.Minute), End: end},
		Verdict: "still_failing", P95MS: new(900),
	}
	failed := debugHandoffCheck{debugVerificationComparisonSide: base, artifactFingerprint: "failed"}
	recovered := failed
	recovered.Verdict, recovered.P95MS = "recovered", new(400)
	recovered.artifactFingerprint = "recovered"
	incompatible := failed
	incompatible.StartupGroup, incompatible.artifactFingerprint = "warm", "warm-failure"
	incomplete := failed
	incomplete.Verdict, incomplete.Reason = "inconclusive", debugVerifyWaitExpired
	older := failed
	older.P95MS, older.artifactFingerprint = new(1200), "older-failure"
	got := compareDebugHandoffRecovery([]debugHandoffCheck{older, failed, incompatible, incomplete}, &recovered, "", "")
	if got == nil || got.PreviousSHA256 != "failed" || got.Delta == nil || got.Delta.P95MS == nil || *got.Delta.P95MS != -500 ||
		got.SkippedChecks != 2 || got.SkippedInconclusiveChecks != 1 {
		t.Fatalf("expected the nearest comparable failed cold-start check, got %+v", got)
	}
	earlierRecovery := recovered
	earlierRecovery.Window = nil
	if got := compareDebugHandoffRecovery([]debugHandoffCheck{failed, earlierRecovery, incompatible, incomplete}, &recovered, "", ""); got != nil {
		t.Fatalf("comparison reused a failure from before the previous recovery: %+v", got)
	}
}

func TestDebugHandoffRecoveryServingReleaseDiff(t *testing.T) {
	const beforeID = "a1230000-0000-4000-8000-000000000611"
	const afterID = "b1230000-0000-4000-8000-000000000612"
	observe := func(measured ...string) debugVerificationComparisonSide {
		verification := &mcpmanagement.RecoveryVerification{App: "checkout", ServingDeploymentIDs: []string{afterID}}
		measurement := verification.Baseline
		measurement.ServingDeploymentIDs = measured
		verification.Current = &measurement
		return summarizeDebugVerificationReport(newDebugVerificationReport(verification, false, ""))
	}
	latency := func(measured string) debugVerificationComparisonSide {
		verification := &mcpmanagement.RecoveryVerification{
			App: "checkout", ServingDeploymentIDs: []string{afterID},
			Latency: &mcpmanagement.RecoveryLatencyVerification{
				Current: &api.DebugRouteLatencyWindow{DeploymentID: measured, RequestCount: 200, P95MS: 500},
			},
		}
		return summarizeDebugVerificationReport(newDebugVerificationReport(verification, false, ""))
	}
	for _, test := range []struct {
		name       string
		before     debugVerificationComparisonSide
		after      debugVerificationComparisonSide
		wantBefore string
		wantAfter  string
		reason     string
	}{
		{"exact request windows", observe(beforeID), observe(afterID), beforeID, afterID, ""},
		{"exact latency windows", latency(beforeID), latency(afterID), beforeID, afterID, ""},
		{"same release with different UUID spelling", observe(beforeID), observe(strings.ToUpper(strings.ReplaceAll(beforeID, "-", ""))), beforeID, beforeID, "same_release"},
		{"mixed traffic", observe(beforeID, afterID), observe(afterID), "", afterID, "mixed_serving_releases"},
		{"request window lacks attribution", observe(), observe(afterID), "", afterID, "serving_release_unavailable"},
		{"latency window lacks attribution", latency(beforeID), latency(""), beforeID, "", "serving_release_unavailable"},
		{"invalid observation ID", observe("rolling"), observe(afterID), "", afterID, "serving_release_unavailable"},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := recoveryServingReleaseDiff(test.before, test.after)
			if got.PreviousDeploymentID != test.wantBefore || got.CurrentDeploymentID != test.wantAfter || got.Reason != test.reason {
				t.Fatalf("unexpected serving release pair: %+v", got)
			}
			if test.reason != "" {
				if got.Command != "" || got.Summary == "" {
					t.Fatalf("unavailable release diff requires an explanation and no command: %+v", got)
				}
				return
			}
			want := " release diff " + test.wantAfter + " --against " + test.wantBefore + " --app checkout"
			if !strings.HasSuffix(got.Command, want) {
				t.Fatalf("the command must pin both measured deployments: %q", got.Command)
			}
		})
	}
}
