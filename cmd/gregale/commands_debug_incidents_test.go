package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/mcpmanagement"
)

func TestCmdDebugIncidentsOffline(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	t.Setenv("FAAS_TOKEN", "")
	t.Setenv("FAAS_API", "http://offline.example.invalid")
	var out, stderr bytes.Buffer
	oldOut, oldErr := osStdout, osStderr
	osStdout, osStderr = &out, &stderr
	t.Cleanup(func() { osStdout, osStderr = oldOut, oldErr })

	captured := time.Now().UTC().Truncate(time.Second).Add(-30 * time.Minute)
	saveBundle := func(path, app, scope string, at time.Time) []byte {
		t.Helper()
		health := api.AppHealthResponse{
			AppID: app + "-id", ProjectID: "project-one", EnvironmentID: scope + "-id", Scope: scope,
			EvaluatedAt: at.Format(time.RFC3339), MetricsAsOf: at.Format(time.RFC3339),
			ValidForSeconds: 120, ServingDeploymentIDs: []string{"original-release"},
			Requests: &api.AppHealthRequests{
				Known: true, Coverage: "serving_deployments", DeploymentIDs: []string{"original-release"},
				WindowSeconds: 300, RequestCount: 100, ServerErrors: 20,
			},
		}
		data, err := json.Marshal(map[string]any{
			"schema_version": mcpmanagement.ScopedIncidentBundleSchema, "generated_at": at,
			"app": app, "app_id": health.AppID, "project_id": health.ProjectID, "environment_id": health.EnvironmentID,
			"scope": scope, "status": "partial",
			"triage": api.AppHealthTriage{Code: api.AppHealthTriageRequestErrors},
			"health": map[string]any{"status": "ok", "result": health, "read_finished_at": at.Format(time.RFC3339)},
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, debugIncidentBundleName), data, 0o600); err != nil {
			t.Fatal(err)
		}
		return data
	}
	activePath := filepath.Join(root, "checkout's older capture")
	raw := saveBundle(activePath, "checkout", "staging", captured)
	newerPath := filepath.Join(root, "newer capture")
	saveBundle(newerPath, "checkout", "staging", captured.Add(5*time.Minute))
	saveBundle(filepath.Join(root, "billing capture"), "billing", "staging", captured.Add(24*time.Minute))
	saveBundle(filepath.Join(root, "production capture"), "checkout", "production", captured.Add(25*time.Minute))
	outside := filepath.Join(t.TempDir(), "outside capture")
	saveBundle(outside, "checkout", "staging", captured)
	if err := os.Symlink(outside, filepath.Join(root, "shortcut")); err != nil {
		t.Fatal(err)
	}
	saveBundle(filepath.Join(root, "parent", "nested capture"), "checkout", "staging", captured)
	broken := filepath.Join(root, "broken")
	if err := os.Mkdir(broken, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(broken, debugIncidentBundleName), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	public := filepath.Join(root, "public incident")
	saveBundle(public, "checkout", "staging", captured)
	if err := os.Chmod(public, 0o755); err != nil {
		t.Fatal(err)
	}

	baseline, err := mcpmanagement.ScopedIncidentRecoveryBaseline(raw)
	if err != nil {
		t.Fatal(err)
	}
	latest := newDebugVerificationReport(baseline, false, "")
	latest.CheckedAt = captured.Add(20 * time.Minute)
	latest.RetryAt = new(captured.Add(45 * time.Minute))
	latest.Verdict, latest.Reason, latest.Summary = "inconclusive", "insufficient_traffic", "More traffic is required."
	latest.IncidentSHA256 = debugVerificationIncidentDigest(raw)
	latest.Resume = &debugVerificationResume{IncidentSHA256: latest.IncidentSHA256, After: new(captured.Add(time.Minute))}
	dir, err := openDebugIncidentDirectory(activePath, false)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dir.root.Close() }()
	verificationPath, err := dir.appendReport(latest)
	if err != nil {
		t.Fatal(err)
	}

	args := []string{"debug", "incidents", "--app", "checkout", "--env", "staging"}
	readList := func(args ...string) debugIncidentList {
		t.Helper()
		out.Reset()
		code := Run(append([]string{"--json"}, args...))
		var report debugIncidentList
		if err := json.Unmarshal(out.Bytes(), &report); err != nil || code != 0 || report.SchemaVersion != debugIncidentListSchema {
			t.Fatalf("incidents exit=%d decode=%v stdout=%s", code, err, &out)
		}
		return report
	}
	readActivity := func(args ...string) debugIncidentFollowUpActivityList {
		t.Helper()
		out.Reset()
		stderr.Reset()
		code := Run(append([]string{"--json", "debug", "incidents", "--follow-ups", "--activity"}, args...))
		var report debugIncidentFollowUpActivityList
		if err := json.Unmarshal(out.Bytes(), &report); err != nil || code != 0 || report.SchemaVersion != debugIncidentFollowUpListSchema ||
			report.Activity == nil {
			t.Fatalf("list follow-up activity exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
		}
		return report
	}
	readActivitySummary := func(args ...string) debugIncidentFollowUpActivitySummary {
		t.Helper()
		out.Reset()
		stderr.Reset()
		code := Run(append([]string{"--json", "debug", "incidents", "--follow-ups", "--activity", "--summary"}, args...))
		var report debugIncidentFollowUpActivitySummary
		if err := json.Unmarshal(out.Bytes(), &report); err != nil || code != 0 || report.SchemaVersion != debugIncidentFollowUpListSchema ||
			report.FollowUps == nil || strings.Contains(out.String(), "\"activity\"") {
			t.Fatalf("summarize follow-up activity exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
		}
		return report
	}
	report := readList(args...)
	if report.Root != root || len(report.Incidents) != 2 || len(report.Skipped) != 2 ||
		report.Skipped[0].IncidentDir != broken || report.Skipped[1].IncidentDir != public ||
		report.Incidents[0].IncidentDir != activePath || report.Incidents[1].IncidentDir != newerPath {
		t.Fatalf("unexpected incident paths or ordering: %+v", report)
	}
	first := report.Incidents[0]
	if first.App != "checkout" || first.Scope != "staging" || first.State != "inconclusive" || !first.RecordedAt.Equal(latest.CheckedAt) ||
		first.Next.Kind != "resume_verification" || first.Next.RetryAt == nil || !first.Next.RetryAt.Equal(*latest.RetryAt) ||
		!strings.HasSuffix(first.Next.Command, " debug verify --incident-dir "+recoveryArgument(activePath)+" --resume-latest") {
		t.Fatalf("listed incident lost its verification state: %+v", first)
	}
	out.Reset()
	if exit := Run(args); exit != 0 ||
		!strings.Contains(out.String(), "checkout (staging) — inconclusive") ||
		!strings.Contains(out.String(), "Eligible at "+latest.RetryAt.Format(time.RFC3339Nano)) ||
		!strings.Contains(out.String(), "Skipped") || strings.Contains(out.String(), outside) {
		t.Fatalf("unexpected incident list text exit=%d stdout=%s", exit, &out)
	}
	if single := readList("debug", "incidents", "--root", newerPath); single.Root != newerPath ||
		len(single.Incidents) != 1 || single.Incidents[0].State != "baseline_ready" || len(single.Skipped) != 0 {
		t.Fatalf("could not list an explicitly selected incident directory: %+v", single)
	}
	if empty := readList("debug", "incidents", "--app", "missing"); empty.Incidents == nil || len(empty.Incidents) != 0 {
		t.Fatalf("empty incident list must be an array: %+v", empty)
	}

	if _, err := saveProjectContext(root, localProjectContext{
		Version: projectContextVersion, Project: "shop", App: "checkout", Environment: "staging",
	}); err != nil {
		t.Fatal(err)
	}
	readStatus := func(args ...string) {
		t.Helper()
		out.Reset()
		stderr.Reset()
		code := Run(append([]string{"--profile", "missing-offline-profile", "--json", "debug", "status"}, args...))
		var status debugIncidentStatusReceipt
		if err := json.Unmarshal(out.Bytes(), &status); err != nil || code != 0 || stderr.Len() != 0 ||
			status.SchemaVersion != debugIncidentStatusSchema || status.IncidentDir != activePath ||
			status.App != "checkout" || status.Scope != "staging" || status.Verdict != "inconclusive" ||
			status.Next.Kind != "resume_verification" || status.Next.RetryAt == nil || !status.Next.RetryAt.Equal(*latest.RetryAt) ||
			!strings.HasSuffix(status.Next.Command, " debug verify --incident-dir "+recoveryArgument(activePath)+" --resume-latest") {
			t.Fatalf("saved status exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
		}
	}
	readStatus("--latest")
	readStatus("--incident-dir", filepath.Base(activePath))

	t.Chdir(t.TempDir())
	readStatus("--app", "checkout", "--env", "staging", "--root", root, "--latest")
	out.Reset()
	stderr.Reset()
	if code := Run([]string{"debug", "status", "--latest", "--app", "checkout", "--environment", "staging", "--root", root}); code != 0 ||
		!strings.Contains(out.String(), "Incident directory \""+activePath+"\"") ||
		!strings.Contains(out.String(), "Eligible at "+latest.RetryAt.Format(time.RFC3339Nano)) {
		t.Fatalf("latest status omitted the selected directory or retry time: exit=%d stdout=%s stderr=%s", code, &out, &stderr)
	}
	for _, tc := range []struct {
		flags []string
		want  string
	}{
		{[]string{"--latest", "--incident-dir", activePath}, "choose one incident"},
		{[]string{"--latest", "--since", "30m"}, "--since is only available for live app status"},
		{[]string{"--latest", "--app", "checkout", "--root", root}, `no readable saved incidents for app "checkout" in environment "default"`},
	} {
		out.Reset()
		stderr.Reset()
		if code := Run(append([]string{"debug", "status"}, tc.flags...)); code != 1 || out.Len() != 0 ||
			!strings.Contains(stderr.String(), tc.want) {
			t.Fatalf("unexpected status for %v: exit=%d stdout=%s stderr=%s", tc.flags, code, &out, &stderr)
		}
	}
	resume := []string{"debug", "continue", "--latest", "--root", root, "--app", "checkout"}
	out.Reset()
	code := Run(append([]string{"--json"}, append(resume, "--env", "staging")...))
	var selected debugIncidentContinuation
	if err := json.Unmarshal(out.Bytes(), &selected); err != nil || code != 0 || selected.IncidentDir != first.IncidentDir ||
		selected.App != "checkout" || selected.Scope != "staging" || selected.ActionTaken != "none" ||
		selected.State != "inconclusive" || selected.Next.RetryAt == nil || !selected.Next.RetryAt.Equal(*latest.RetryAt) {
		t.Fatalf("latest scoped continuation exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
	}
	out.Reset()
	if code := Run(append(resume, "--env", "staging")); code != 0 ||
		!strings.Contains(out.String(), "Incident directory \""+activePath+"\"") {
		t.Fatalf("latest continuation omitted the selected directory: exit=%d stdout=%s stderr=%s", code, &out, &stderr)
	}
	stderr.Reset()
	if code := Run(resume); code != 1 || !strings.Contains(stderr.String(), `no readable saved incidents for app "checkout" in environment "default"`) {
		t.Fatalf("latest continuation crossed environments: exit=%d stderr=%s", code, &stderr)
	}
	stderr.Reset()
	if code := Run(append(resume, "--incident-dir", activePath)); code != 1 ||
		!strings.Contains(stderr.String(), "choose one incident with --incident-dir DIR or --latest") {
		t.Fatalf("continue accepted two incident selectors: exit=%d stderr=%s", code, &stderr)
	}
	stderr.Reset()
	if code := Run([]string{"debug", "continue", "--incident-dir", activePath, "--root", root}); code != 1 ||
		!strings.Contains(stderr.String(), "--root requires --latest") {
		t.Fatalf("continue accepted search flags with an explicit incident directory: exit=%d stderr=%s", code, &stderr)
	}

	transferRoot := t.TempDir()
	archive := filepath.Join(transferRoot, "saved incident.json")
	out.Reset()
	stderr.Reset()
	if code := Run([]string{"debug", "incidents", "export", "--incident-dir", activePath, "--output", archive}); code != 0 {
		t.Fatalf("export exit=%d stdout=%s stderr=%s", code, &out, &stderr)
	}
	restored := filepath.Join(transferRoot, "restored incident")
	out.Reset()
	if code := Run([]string{"debug", "incidents", "import", archive, "--incident-dir", restored}); code != 0 ||
		!strings.Contains(out.String(), "checkout (staging) — inconclusive") ||
		!strings.Contains(out.String(), "Eligible at "+latest.RetryAt.Format(time.RFC3339Nano)) ||
		!strings.Contains(out.String(), "debug verify --incident-dir "+recoveryArgument(restored)+" --resume-latest") {
		t.Fatalf("import should show the retry time and resume command: exit=%d stdout=%s stderr=%s", code, &out, &stderr)
	}

	duePath := filepath.Join(root, "retry due")
	recoveredPath := filepath.Join(root, "recovered")
	for _, fixture := range []struct {
		path, scope string
		retryAt     *time.Time
	}{
		{duePath, "staging", new(captured.Add(25 * time.Minute))},
		{filepath.Join(root, "retry later"), "staging", new(latest.RetryAt.Add(5 * time.Minute))},
		{filepath.Join(root, "retry in another environment"), "production", new(captured.Add(35 * time.Minute))},
		{recoveredPath, "staging", nil},
	} {
		data := saveBundle(fixture.path, "checkout", fixture.scope, captured)
		verification, err := mcpmanagement.ScopedIncidentRecoveryBaseline(data)
		if err != nil {
			t.Fatal(err)
		}
		saved := newDebugVerificationReport(verification, false, "")
		saved.CheckedAt = latest.CheckedAt.Add(time.Minute)
		saved.IncidentSHA256 = debugVerificationIncidentDigest(data)
		if fixture.retryAt != nil {
			saved.Verdict, saved.Reason, saved.Summary = latest.Verdict, latest.Reason, latest.Summary
			saved.RetryAt = fixture.retryAt
			saved.Resume = &debugVerificationResume{IncidentSHA256: saved.IncidentSHA256, After: latest.Resume.After}
		} else {
			saved.Verdict, saved.Reason, saved.Summary = "recovered", "http_5xx_below_threshold", "The error rate recovered."
		}
		target, err := openDebugIncidentDirectory(fixture.path, false)
		if err != nil {
			t.Fatal(err)
		}
		_, err = target.appendReport(saved)
		_ = target.root.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
	actionable := readList(append(args, "--root", root, "--actionable")...)
	if !actionable.Actionable || len(actionable.Incidents) != 2 || len(actionable.Skipped) != 2 ||
		actionable.Incidents[0].IncidentDir != duePath || actionable.Incidents[0].Next.Kind != "resume_verification" ||
		actionable.Incidents[1].IncidentDir != newerPath || actionable.Incidents[1].Next.Kind != "verify" ||
		actionable.WaitingCount != 2 || actionable.EarliestRetryAt == nil || !actionable.EarliestRetryAt.Equal(*latest.RetryAt) {
		t.Fatalf("expected due and manual actions with the scoped retry summary: %s", &out)
	}
	waiting := []string{"debug", "incidents", "--root", activePath, "--actionable"}
	if onlyWaiting := readList(waiting...); onlyWaiting.Incidents == nil || len(onlyWaiting.Incidents) != 0 ||
		onlyWaiting.WaitingCount != 1 || onlyWaiting.EarliestRetryAt == nil || !onlyWaiting.EarliestRetryAt.Equal(*latest.RetryAt) {
		t.Fatalf("expected an empty list with the future retry: %s", &out)
	}
	out.Reset()
	if code := Run(waiting); code != 0 || !strings.Contains(out.String(), "No actionable saved incidents") ||
		!strings.Contains(out.String(), "Earliest retry "+latest.RetryAt.Format(time.RFC3339Nano)) {
		t.Fatalf("expected a waiting summary in the terminal: exit=%d stdout=%s stderr=%s", code, &out, &stderr)
	}
	continueActionable := []string{"debug", "continue", "--latest", "--actionable", "--app", "checkout", "--environment", "staging"}
	for _, path := range []string{activePath, recoveredPath} {
		out.Reset()
		stderr.Reset()
		argv := append([]string{"--json"}, continueActionable...)
		code := Run(append(argv, "--root", path, "--wait", "1h"))
		var result debugIncidentContinuationNoAction
		if err := json.Unmarshal(out.Bytes(), &result); err != nil || code != 0 || stderr.Len() != 0 ||
			result.SchemaVersion != debugIncidentContinuationSchema || result.ActionTaken != "none" ||
			result.State != "no_actionable_incident" || result.App != "checkout" || result.Scope != "staging" ||
			result.Root != path || strings.Contains(out.String(), `"incident_dir"`) {
			t.Fatalf("expected actionable continuation to return immediately: exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
		}
		if path == activePath {
			if result.WaitingCount != 1 || result.EarliestRetryAt == nil || !result.EarliestRetryAt.Equal(*latest.RetryAt) {
				t.Fatalf("expected actionable continuation to report the pending retry: %s", &out)
			}
		} else if result.WaitingCount != 0 || result.EarliestRetryAt != nil {
			t.Fatalf("recovered incident should leave no waiting work: %s", &out)
		}
	}
	out.Reset()
	stderr.Reset()
	if code := Run(append(continueActionable, "--root", activePath)); code != 0 || stderr.Len() != 0 ||
		!strings.Contains(out.String(), "checkout (staging) — No actionable saved incidents") ||
		!strings.Contains(out.String(), "Earliest retry "+latest.RetryAt.Format(time.RFC3339Nano)) {
		t.Fatalf("expected waiting details in the continuation summary: exit=%d stdout=%s stderr=%s", code, &out, &stderr)
	}
	out.Reset()
	code = Run(append(append([]string{"--json"}, continueActionable...), "--root", activePath, "--dry-run"))
	var noPlan debugIncidentContinuationNoAction
	if err := json.Unmarshal(out.Bytes(), &noPlan); err != nil || code != 0 ||
		noPlan.State != "no_actionable_incident" || noPlan.ActionTaken != "none" || noPlan.PlannedAction != "none" ||
		noPlan.EarliestRetryAt == nil || !noPlan.EarliestRetryAt.Equal(*latest.RetryAt) {
		t.Fatalf("preview should show when work becomes available: exit=%d decode=%v stdout=%s", code, err, &out)
	}
	out.Reset()
	stderr.Reset()
	if code := Run([]string{"debug", "continue", "--incident-dir", activePath, "--actionable"}); code != 1 ||
		!strings.Contains(stderr.String(), "--actionable requires --latest") {
		t.Fatalf("actionable continuation accepted an explicit directory: exit=%d stderr=%s", code, &stderr)
	}

	t.Run("investigation notes follow the incident offline", func(t *testing.T) {
		verificationBytes, err := os.ReadFile(verificationPath)
		if err != nil {
			t.Fatal(err)
		}
		sha := debugVerificationIncidentDigest(verificationBytes)
		source := debugVerificationEvidenceSource{
			debugVerificationArtifact: debugVerificationArtifact{Artifact: filepath.Base(verificationPath), SHA256: sha},
			Kind:                      "verification_report",
			JSONPointer:               "/summary",
		}
		sourceJSON, err := json.Marshal(source)
		if err != nil {
			t.Fatal(err)
		}
		noteArgs := []string{"debug", "incidents", "note", "--incident-dir", activePath}
		for _, test := range []struct {
			flags []string
			want  string
		}{
			{[]string{"--kind", "unknown", "--text", "ignored"}, "Invalid incident note options"},
			{[]string{"--kind", "hypothesis", "--text", "   "}, "Invalid incident note options"},
			{[]string{"--kind", "hypothesis", "--text", "ignored", "--verification-sha256", strings.Repeat("0", 64)}, "no readable verification"},
			{[]string{"--kind", "hypothesis", "--text", "ignored", "--source", strings.Replace(string(sourceJSON), sha, strings.Repeat("0", 64), 1)}, "fingerprint mismatch"},
		} {
			out.Reset()
			stderr.Reset()
			if code := Run(append(noteArgs, test.flags...)); code != 1 || out.Len() != 0 || !strings.Contains(stderr.String(), test.want) {
				t.Fatalf("invalid note exit=%d stdout=%s stderr=%s", code, &out, &stderr)
			}
		}
		if names, err := dir.artifactNames(debugIncidentNotePrefix); err != nil || len(names) != 0 {
			t.Fatalf("invalid notes created files: %v %v", names, err)
		}
		for _, note := range [][2]string{
			{"hypothesis", "Earliest investigation note"},
			{"test_result", "The request sample is too small to draw a conclusion"},
			{"next_step", "Check timeout errors on /checkout"},
		} {
			out.Reset()
			if code := Run(append(noteArgs, "--kind", note[0], "--text", note[1])); code != 0 {
				t.Fatalf("save note exit=%d stderr=%s", code, &stderr)
			}
		}
		out.Reset()
		stderr.Reset()
		pinnedText := "Review [the sample] and <TIMEOUT_MS>.\nThe cause is still open."
		code := Run(append(append([]string{"--json"}, noteArgs...), "--kind", "hypothesis", "--text", pinnedText,
			"--verification-sha256", strings.ToUpper(sha), "--source", string(sourceJSON)))
		var receipt struct {
			debugIncidentNote
			SavedArtifact string `json:"saved_artifact"`
		}
		if err := json.Unmarshal(out.Bytes(), &receipt); err != nil || code != 0 || receipt.Text != pinnedText ||
			receipt.VerificationSHA256 != sha || receipt.IncidentSHA256 != latest.IncidentSHA256 || receipt.Source == nil || *receipt.Source != source {
			t.Fatalf("save pinned note exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
		}
		info, err := os.Stat(receipt.SavedArtifact)
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("note is not a private file: %v %v", info, err)
		}

		notedArchive := filepath.Join(transferRoot, "incident with notes.json")
		out.Reset()
		if code := Run([]string{"debug", "incidents", "export", "--incident-dir", activePath, "--output", notedArchive}); code != 0 {
			t.Fatalf("export notes exit=%d stderr=%s", code, &stderr)
		}
		inspect := func(flag, location, expectedArtifact string) {
			t.Helper()
			out.Reset()
			stderr.Reset()
			args := []string{"debug", "handoff", flag, location}
			code := Run(append([]string{"--json"}, args...))
			var handoff debugHandoffReport
			if err := json.Unmarshal(out.Bytes(), &handoff); err != nil || code != 0 || len(handoff.Notes) != 4 ||
				handoff.Notes[0].Text != pinnedText || handoff.Notes[3].Text != "Earliest investigation note" {
				t.Fatalf("handoff notes exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
			}
			pinned := handoff.Notes[0]
			if pinned.Verification == nil || pinned.Source == nil || pinned.Verification.Artifact != expectedArtifact ||
				pinned.Source.Artifact != expectedArtifact || pinned.Source.SHA256 != sha || pinned.EvidenceUnavailable != "" ||
				pinned.VerificationCommand != pinned.Verification.reopenCommand(flag, location) ||
				pinned.EvidenceCommand != pinned.Source.reopenCommand(flag, location) {
				t.Fatalf("note lost its exact evidence links: %+v", pinned)
			}
			out.Reset()
			code = Run(args)
			if text := out.String(); code != 0 || !strings.Contains(text, "## Investigation notes") ||
				strings.Index(text, "## Investigation notes") > strings.Index(text, "## Verification timeline") ||
				!strings.Contains(text, "Review \\[the sample\\] and &lt;TIMEOUT\\_MS&gt;. The cause is still open.") ||
				!strings.Contains(text, "**Open saved evidence**") || !strings.Contains(text, "1 earlier note in the JSON handoff.") ||
				strings.Contains(text, "Earliest investigation note") {
				t.Fatalf("Markdown notes exit=%d stdout=%s stderr=%s", code, &out, &stderr)
			}
			pinJSON, err := json.Marshal(pinned.Source)
			if err != nil {
				t.Fatal(err)
			}
			out.Reset()
			if code := Run([]string{"debug", "evidence", flag, location, "--source", string(pinJSON)}); code != 0 ||
				strings.TrimSpace(out.String()) != "\"More traffic is required.\"" {
				t.Fatalf("note's saved evidence could not be opened: exit=%d stdout=%s stderr=%s", code, &out, &stderr)
			}
		}
		inspect("--incident-dir", activePath, source.Artifact)
		inspect("--archive", notedArchive, source.Artifact)

		alias := debugIncidentVerificationPrefix + "merged-alias.json"
		if err := os.Rename(filepath.Join(restored, source.Artifact), filepath.Join(restored, alias)); err != nil {
			t.Fatal(err)
		}
		out.Reset()
		if code := Run([]string{"debug", "incidents", "merge", notedArchive, "--incident-dir", restored}); code != 0 {
			t.Fatalf("merge notes exit=%d stderr=%s", code, &stderr)
		}
		inspect("--incident-dir", restored, alias)
		out.Reset()
		stderr.Reset()
		if code := Run([]string{"debug", "incidents", "merge", notedArchive, "--incident-dir", newerPath}); code != 1 ||
			!strings.Contains(stderr.String(), "the note needs the same original incident capture") {
			t.Fatalf("merge into a different incident exit=%d stdout=%s stderr=%s", code, &out, &stderr)
		}

		t.Run("follow-ups close only through an exact saved result", func(t *testing.T) {
			readHandoff := func(flag, location string) debugHandoffReport {
				t.Helper()
				out.Reset()
				stderr.Reset()
				code := Run([]string{"--json", "debug", "handoff", flag, location})
				var handoff debugHandoffReport
				if err := json.Unmarshal(out.Bytes(), &handoff); err != nil || code != 0 {
					t.Fatalf("read follow-ups exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
				}
				return handoff
			}
			readReview := func(flag, location, noteID string, options ...string) debugFollowUpReview {
				t.Helper()
				out.Reset()
				stderr.Reset()
				code := Run(append([]string{"--json", "debug", "handoff", flag, location, "--follow-up", noteID}, options...))
				var review debugFollowUpReview
				if err := json.Unmarshal(out.Bytes(), &review); err != nil || code != 0 ||
					review.SchemaVersion != debugFollowUpReviewSchema || review.App != "checkout" || review.Scope != "staging" ||
					review.FollowUp.NoteID != strings.ToLower(noteID) || strings.Contains(out.String(), `"timeline"`) {
					t.Fatalf("follow-up review exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
				}
				return review
			}
			initial := readHandoff("--incident-dir", activePath)
			if len(initial.OpenFollowUps) != 1 || initial.OpenFollowUps[0].Text != "Check timeout errors on /checkout" ||
				len(initial.OpenFollowUps[0].NoteID) != 64 {
				t.Fatalf("saved next step did not get a stable follow-up ID: %+v", initial.OpenFollowUps)
			}
			step := initial.OpenFollowUps[0]
			openReview := readReview("--incident-dir", activePath, strings.ToUpper(step.NoteID))
			if openReview.Status != "open" || openReview.Results == nil || len(openReview.Results) != 0 ||
				openReview.IncidentDir != activePath || openReview.FollowUp.Text != step.Text || len(openReview.Actions) != 2 ||
				openReview.Actions[0].Kind != "record_progress" || openReview.Actions[1].Kind != "complete_follow_up" {
				t.Fatalf("unexpected open follow-up review: %+v", openReview)
			}
			out.Reset()
			stderr.Reset()
			if code := Run([]string{"debug", "handoff", "--incident-dir", activePath, "--follow-up", step.NoteID}); code != 0 {
				t.Fatalf("read open follow-up Markdown exit=%d stderr=%s", code, &stderr)
			}
			noteCommand := "gregale debug incidents note --incident-dir " + recoveryArgument(activePath) + " --kind test_result"
			for _, action := range []struct{ label, flag string }{
				{"Record progress", "--for-follow-up"},
				{"Complete follow-up", "--completes"},
			} {
				command := noteCommand + " " + action.flag + " " + step.NoteID + ` --text="$RESULT"`
				if !strings.Contains(out.String(), "**"+action.label+"** "+debugHandoffEvidenceCommand(command)) {
					t.Fatalf("open follow-up did not offer %s: %s", action.label, &out)
				}
			}
			if review := readReview("--archive", notedArchive, step.NoteID); review.Status != "open" || len(review.Actions) != 0 {
				t.Fatalf("unexpected open follow-up review from an archive: %+v", review)
			}
			for _, invalid := range []struct {
				flags []string
				want  string
			}{
				{[]string{"--incident-dir", activePath, "--follow-up", ""}, "--follow-up requires a 64-character hexadecimal fingerprint"},
				{[]string{"--incident-dir", activePath, "--follow-up", strings.Repeat("0", 64)}, "no next-step note with ID"},
				{[]string{"--incident-dir", activePath, "--follow-up", initial.Notes[0].NoteID}, "no next-step note with ID"},
				{[]string{"--from", filepath.Join(activePath, debugIncidentBundleName), "--follow-up", step.NoteID}, "--follow-up requires a saved incident directory or archive"},
				{[]string{"--incident-dir", activePath, "--until", step.RecordedAt.Format(time.RFC3339Nano)}, "--until requires --follow-up"},
				{[]string{"--incident-dir", activePath, "--follow-up", step.NoteID, "--until", "24h"}, "--until requires an RFC3339 timestamp"},
				{[]string{"--incident-dir", activePath, "--follow-up", step.NoteID, "--until", ""}, "--until requires an RFC3339 timestamp"},
				{[]string{"--incident-dir", activePath, "--follow-up", step.NoteID, "--until", step.RecordedAt.Format(time.RFC3339Nano)}, "no next-step note with ID"},
			} {
				out.Reset()
				stderr.Reset()
				if code := Run(append([]string{"debug", "handoff"}, invalid.flags...)); code != 1 || out.Len() != 0 ||
					!strings.Contains(stderr.String(), invalid.want) {
					t.Fatalf("invalid follow-up review exit=%d stdout=%s stderr=%s", code, &out, &stderr)
				}
			}
			out.Reset()
			if code := Run(append(noteArgs, "--kind", "next_step", "--text", "Check the worker queue",
				"--verification-sha256", sha)); code != 0 || !strings.Contains(out.String(), "Follow-up ID") {
				t.Fatalf("save follow-up exit=%d stdout=%s stderr=%s", code, &out, &stderr)
			}
			for _, msg := range []string{"Checked the window", "Checked the app", "Checked the scope"} {
				out.Reset()
				if code := Run(append(noteArgs, "--kind", "test_result", "--text", msg)); code != 0 {
					t.Fatalf("save test result exit=%d stderr=%s", code, &stderr)
				}
			}
			out.Reset()
			if code := Run([]string{"debug", "handoff", "--incident-dir", activePath}); code != 0 {
				t.Fatalf("read open follow-ups exit=%d stderr=%s", code, &stderr)
			}
			openText, _, found := strings.Cut(out.String(), "## Investigation notes")
			if !found || !strings.Contains(openText, "## Open follow-ups") || !strings.Contains(openText, step.Text) ||
				!strings.Contains(openText, step.NoteID) || !strings.Contains(openText, "Check the worker queue") {
				t.Fatalf("older pending work disappeared from the handoff: %s", &out)
			}

			for _, test := range []struct{ kind, id, want string }{
				{"hypothesis", step.NoteID, "--completes requires --kind test_result"},
				{"test_result", "", "--completes requires a 64-character hexadecimal fingerprint"},
				{"test_result", strings.Repeat("0", 64), "no next-step note with ID"},
				{"test_result", initial.Notes[0].NoteID, "the selected note is not a next step"},
			} {
				out.Reset()
				stderr.Reset()
				if code := Run(append(noteArgs, "--kind", test.kind, "--text", "Invalid completion", "--completes", test.id)); code != 1 ||
					out.Len() != 0 || !strings.Contains(stderr.String(), test.want) {
					t.Fatalf("invalid completion exit=%d stdout=%s stderr=%s", code, &out, &stderr)
				}
			}
			for _, invalid := range []struct {
				flags []string
				want  string
			}{
				{[]string{"--kind", "hypothesis", "--for-follow-up", step.NoteID}, "--for-follow-up requires --kind test_result"},
				{[]string{"--kind", "test_result", "--for-follow-up", ""}, "--for-follow-up requires a 64-character hexadecimal fingerprint"},
				{[]string{"--kind", "test_result", "--for-follow-up", strings.Repeat("0", 64)}, "no next-step note with ID"},
				{[]string{"--kind", "test_result", "--for-follow-up", initial.Notes[0].NoteID}, "the selected note is not a next step"},
				{[]string{"--kind", "test_result", "--for-follow-up", step.NoteID, "--completes", step.NoteID}, "choose either --for-follow-up or --completes"},
			} {
				out.Reset()
				stderr.Reset()
				if code := Run(append(append(noteArgs, "--text", "Invalid progress result"), invalid.flags...)); code != 1 ||
					out.Len() != 0 || !strings.Contains(stderr.String(), invalid.want) {
					t.Fatalf("invalid progress result exit=%d stdout=%s stderr=%s", code, &out, &stderr)
				}
			}
			progressText := "--json=false preserves the worker's $TIMEOUT in the output."
			out.Reset()
			stderr.Reset()
			code := Run(append(append([]string{"--json"}, openReview.Actions[0].Args...), "--text="+progressText,
				"--verification-sha256", sha, "--source", string(sourceJSON)))
			var progress debugHandoffNote
			if err := json.Unmarshal(out.Bytes(), &progress); err != nil || code != 0 || progress.ForFollowUp != step.NoteID ||
				progress.Text != progressText || progress.Completes != "" || progress.NoteID == "" || progress.VerificationSHA256 != sha ||
				progress.Source == nil || *progress.Source != source {
				t.Fatalf("save progress result exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
			}
			handoff := readHandoff("--incident-dir", activePath)
			if len(handoff.OpenFollowUps) != 2 ||
				(handoff.OpenFollowUps[0].NoteID != step.NoteID && handoff.OpenFollowUps[1].NoteID != step.NoteID) {
				t.Fatalf("progress changed the open follow-ups: %+v", handoff.OpenFollowUps)
			}
			otherStepID := handoff.OpenFollowUps[0].NoteID
			if otherStepID == step.NoteID {
				otherStepID = handoff.OpenFollowUps[1].NoteID
			}
			review := readReview("--incident-dir", activePath, step.NoteID)
			if review.Status != "open" || len(review.Actions) != 2 || review.Actions[1].Kind != "complete_follow_up" ||
				len(review.Results) != 1 || review.Results[0].NoteID != progress.NoteID ||
				review.Results[0].CompleteAction == nil || review.Results[0].CompleteAction.Kind != "complete_from_result" ||
				review.Results[0].EvidenceCommand != source.reopenCommand("--incident-dir", activePath) {
				t.Fatalf("open follow-up review lost the progress result or evidence: %+v", review)
			}
			out.Reset()
			stderr.Reset()
			completeCommand := "gregale debug incidents note --incident-dir " + recoveryArgument(activePath) +
				" --completes " + step.NoteID + " --from-result " + progress.NoteID
			if code := Run([]string{"debug", "handoff", "--incident-dir", activePath, "--follow-up", step.NoteID}); code != 0 ||
				!strings.Contains(out.String(), "**Complete using this result** "+debugHandoffEvidenceCommand(completeCommand)) {
				t.Fatalf("missing completion action in Markdown: exit=%d stdout=%s stderr=%s", code, &out, &stderr)
			}
			for _, invalid := range []struct {
				flags []string
				want  string
			}{
				{[]string{"--from-result", progress.NoteID}, "--from-result requires --completes"},
				{[]string{"--completes", step.NoteID, "--from-result", ""}, "--from-result requires a 64-character hexadecimal fingerprint"},
				{[]string{"--completes", step.NoteID, "--from-result", progress.NoteID, "--text", "Override the result"}, "--from-result supplies the text and evidence"},
				{[]string{"--completes", step.NoteID, "--from-result", initial.Notes[0].NoteID}, "no saved progress result"},
				{[]string{"--completes", otherStepID, "--from-result", progress.NoteID}, "no saved progress result"},
			} {
				out.Reset()
				stderr.Reset()
				if code := Run(append(noteArgs, invalid.flags...)); code != 1 || out.Len() != 0 ||
					!strings.Contains(stderr.String(), invalid.want) {
					t.Fatalf("invalid saved result completion: exit=%d stdout=%s stderr=%s", code, &out, &stderr)
				}
			}
			openArchive := filepath.Join(transferRoot, "incident with saved progress.json")
			out.Reset()
			if code := Run([]string{"debug", "incidents", "export", "--incident-dir", activePath, "--output", openArchive}); code != 0 {
				t.Fatalf("export open follow-up exit=%d stderr=%s", code, &stderr)
			}
			if fromArchive := readReview("--archive", openArchive, step.NoteID); fromArchive.Status != "open" ||
				len(fromArchive.Results) != 1 || fromArchive.Results[0].CompleteAction != nil {
				t.Fatalf("unexpected completion action in an open archive: %+v", fromArchive)
			}
			out.Reset()
			stderr.Reset()
			code = Run(append([]string{"--json"}, review.Results[0].CompleteAction.Args...))
			var result debugHandoffNote
			if err := json.Unmarshal(out.Bytes(), &result); err != nil || code != 0 || result.Completes != step.NoteID ||
				result.FromResult != progress.NoteID || result.Text != progress.Text || result.Kind != "test_result" ||
				result.NoteID == "" || result.VerificationSHA256 != sha || result.Source == nil || *result.Source != source {
				t.Fatalf("complete follow-up exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
			}
			out.Reset()
			stderr.Reset()
			if code := Run(review.Results[0].CompleteAction.Args); code != 1 || out.Len() != 0 ||
				!strings.Contains(stderr.String(), "the follow-up is already completed") {
				t.Fatalf("stale completion action exit=%d stdout=%s stderr=%s", code, &out, &stderr)
			}

			checkCompletion := func(flag, location string) {
				t.Helper()
				handoff := readHandoff(flag, location)
				if len(handoff.OpenFollowUps) != 1 || handoff.OpenFollowUps[0].Text != "Check the worker queue" ||
					handoff.OpenFollowUps[0].VerificationCommand == "" || len(handoff.Notes) != 10 ||
					handoff.Notes[0].NoteID != result.NoteID || handoff.Notes[0].Completes != step.NoteID ||
					handoff.Notes[0].FromResult != progress.NoteID ||
					handoff.Notes[0].EvidenceCommand == "" {
					t.Fatalf("completion or original notes were lost: %+v", handoff.OpenFollowUps)
				}
				out.Reset()
				if code := Run([]string{"debug", "handoff", flag, location}); code != 0 ||
					!strings.Contains(out.String(), "Completed follow-up "+step.Text) ||
					!strings.Contains(out.String(), "Progress on follow-up "+step.Text) ||
					!strings.Contains(out.String(), progressText) {
					t.Fatalf("handoff lost completed step and result: exit=%d stdout=%s stderr=%s", code, &out, &stderr)
				}
				review := readReview(flag, location, strings.ToUpper(step.NoteID))
				validActions := len(review.Actions) == 0
				if flag == "--incident-dir" {
					validActions = len(review.Actions) == 1 && review.Actions[0].Kind == "reopen_follow_up" &&
						strings.HasSuffix(review.Actions[0].command(), " --reopens "+result.NoteID)
				}
				if review.Status != "completed" || !validActions || len(review.Results) != 2 ||
					review.Results[0].NoteID != result.NoteID || review.Results[0].Source == nil ||
					review.Results[0].FromResult != progress.NoteID ||
					review.Results[0].EvidenceCommand != review.Results[0].Source.reopenCommand(flag, location) ||
					review.Results[1].NoteID != progress.NoteID || review.Results[1].ForFollowUp != step.NoteID ||
					review.Results[1].Source == nil || review.Results[1].CompleteAction != nil ||
					review.Results[1].EvidenceCommand != review.Results[1].Source.reopenCommand(flag, location) ||
					(flag == "--archive" && review.Archive != location) ||
					(flag == "--incident-dir" && review.IncidentDir != location) {
					t.Fatalf("follow-up review lost the linked result or evidence: %+v", review)
				}
				out.Reset()
				if code := Run([]string{"debug", "handoff", flag, location, "--follow-up", step.NoteID}); code != 0 ||
					!strings.Contains(out.String(), "**Status** completed") || !strings.Contains(out.String(), step.Text) ||
					!strings.Contains(out.String(), "**Progress**") || !strings.Contains(out.String(), progressText) ||
					!strings.Contains(out.String(), "**Completion**") ||
					!strings.Contains(out.String(), "Used saved result `"+progress.NoteID+"`") ||
					!strings.Contains(out.String(), "**Open saved evidence**") ||
					(strings.Contains(out.String(), "**Reopen follow-up**") != (flag == "--incident-dir")) ||
					strings.Contains(out.String(), "## Record a result") ||
					strings.Contains(out.String(), "Check the worker queue") || strings.Contains(out.String(), "Checked the window") {
					t.Fatalf("focused Markdown did not show the selected step with its progress and completion: exit=%d stdout=%s stderr=%s", code, &out, &stderr)
				}
			}
			checkCompletion("--incident-dir", activePath)
			completionArchive := filepath.Join(transferRoot, "incident with completed follow-up.json")
			out.Reset()
			if code := Run([]string{"debug", "incidents", "export", "--incident-dir", activePath, "--output", completionArchive}); code != 0 {
				t.Fatalf("export completed follow-up exit=%d stderr=%s", code, &stderr)
			}
			checkCompletion("--archive", completionArchive)
			out.Reset()
			if code := Run([]string{"debug", "incidents", "merge", completionArchive, "--incident-dir", restored}); code != 0 {
				t.Fatalf("merge completed follow-up exit=%d stderr=%s", code, &stderr)
			}
			checkCompletion("--incident-dir", restored)

			damaged, err := readDebugIncidentArchive(completionArchive)
			if err != nil {
				t.Fatal(err)
			}
			for i, file := range damaged.Files {
				if file.SHA256 == progress.NoteID {
					damaged.Files = append(damaged.Files[:i], damaged.Files[i+1:]...)
					break
				}
			}
			damagedPath := filepath.Join(transferRoot, "incident missing the completion result.json")
			if err := damaged.write(damagedPath); err != nil {
				t.Fatal(err)
			}
			out.Reset()
			stderr.Reset()
			if code := Run([]string{"debug", "handoff", "--archive", damagedPath, "--follow-up", step.NoteID}); code != 1 ||
				out.Len() != 0 || !strings.Contains(stderr.String(), "needs progress result "+progress.NoteID) {
				t.Fatalf("completion with a missing source was accepted: exit=%d stdout=%s stderr=%s", code, &out, &stderr)
			}

			t.Run("reopen the exact completion and close the step again", func(t *testing.T) {
				closed := readReview("--incident-dir", restored, step.NoteID)
				reason := "Timeouts returned after the rollout."
				args := append(append([]string{"--json"}, closed.Actions[0].Args...), "--text="+reason, "--verification-sha256", sha)
				out.Reset()
				stderr.Reset()
				code := Run(args)
				var reopening debugIncidentNoteReceipt
				if err := json.Unmarshal(out.Bytes(), &reopening); err != nil || code != 0 || reopening.Kind != "reopen" ||
					reopening.NoteID == "" || reopening.Reopens != result.NoteID || reopening.Text != reason {
					t.Fatalf("reopen follow-up exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
				}
				out.Reset()
				stderr.Reset()
				if code := Run(args[1:]); code != 1 || out.Len() != 0 || !strings.Contains(stderr.String(), "the follow-up is already open") {
					t.Fatalf("repeated reopen exit=%d stdout=%s stderr=%s", code, &out, &stderr)
				}
				checkReopening := func(flag, path string) debugFollowUpReview {
					t.Helper()
					review := readReview(flag, path, step.NoteID)
					if review.Status != "open" || len(review.Results) != 3 ||
						review.Results[0].NoteID != reopening.NoteID || review.Results[0].Reopens != result.NoteID ||
						review.Results[0].Text != reason || review.Results[0].VerificationCommand == "" ||
						review.Results[1].NoteID != result.NoteID || review.Results[1].EvidenceCommand == "" ||
						review.Results[0].CompleteAction != nil || review.Results[1].CompleteAction != nil ||
						(flag == "--archive" && (len(review.Actions) != 0 || review.Results[2].CompleteAction != nil)) ||
						(flag == "--incident-dir" && (len(review.Actions) != 2 || review.Results[2].CompleteAction == nil)) {
						t.Fatalf("reopened follow-up lost its history or evidence: %+v", review)
					}
					return review
				}
				reopened := checkReopening("--incident-dir", restored)
				handoff := readActivitySummary("--root", restored, "--since", reopening.RecordedAt.Format(time.RFC3339Nano))
				if len(handoff.FollowUps) != 1 || handoff.FollowUps[0].Status != "open" || handoff.FollowUps[0].EventCount != 1 ||
					handoff.FollowUps[0].LatestEvent.NoteID != reopening.NoteID {
					t.Fatalf("summary lost an open follow-up after reopening: %+v", handoff)
				}
				out.Reset()
				if code := Run([]string{"debug", "handoff", "--incident-dir", restored, "--follow-up", step.NoteID}); code != 0 ||
					!strings.Contains(out.String(), "**Status** open") || !strings.Contains(out.String(), "**Reopened**") ||
					!strings.Contains(out.String(), reason) || !strings.Contains(out.String(), "**Completion**") {
					t.Fatalf("reopened Markdown exit=%d stdout=%s stderr=%s", code, &out, &stderr)
				}
				out.Reset()
				code = Run([]string{"--json", "debug", "incidents", "--follow-ups", "--root", restored})
				var open debugIncidentFollowUpList
				if err := json.Unmarshal(out.Bytes(), &open); err != nil || code != 0 || len(open.OpenFollowUps) != 2 ||
					open.OpenFollowUps[0].NoteID != step.NoteID || open.OpenFollowUps[0].Reopening == nil ||
					open.OpenFollowUps[0].Reopening.Reopens != result.NoteID || open.OpenFollowUps[0].Reopening.Text != reason {
					t.Fatalf("open queue lost the reopening: exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
				}
				out.Reset()
				code = Run([]string{"--json", "debug", "incidents", "--follow-ups", "--completed", "--root", restored})
				var completed debugIncidentCompletedFollowUpList
				if err := json.Unmarshal(out.Bytes(), &completed); err != nil || code != 0 ||
					completed.CompletedFollowUps == nil || len(completed.CompletedFollowUps) != 0 {
					t.Fatalf("completed view kept the reopened step: exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
				}
				reopenedArchive := filepath.Join(transferRoot, "reopened follow-up.json")
				peer := filepath.Join(transferRoot, "reopened peer incident")
				for _, command := range [][]string{
					{"export", "--incident-dir", restored, "--output", reopenedArchive},
					{"import", notedArchive, "--incident-dir", peer},
					{"merge", reopenedArchive, "--incident-dir", peer},
				} {
					out.Reset()
					stderr.Reset()
					if code := Run(append([]string{"debug", "incidents"}, command...)); code != 0 {
						t.Fatalf("%s reopened incident exit=%d stdout=%s stderr=%s", command[0], code, &out, &stderr)
					}
				}
				checkReopening("--archive", reopenedArchive)
				checkReopening("--incident-dir", peer)
				shiftEnd := time.Now().UTC().Format(time.RFC3339Nano)
				boundedArgs := []string{"--root", restored, "--since", reopening.RecordedAt.Format(time.RFC3339Nano), "--until", shiftEnd}
				bounded := readActivitySummary(boundedArgs...)
				if len(bounded.FollowUps) != 1 || bounded.FollowUps[0].Status != "open" || bounded.FollowUps[0].EventCount != 1 ||
					bounded.FollowUps[0].LatestEvent.NoteID != reopening.NoteID ||
					!strings.HasSuffix(bounded.FollowUps[0].LatestEvent.ReviewCommand, " --until "+shiftEnd) {
					t.Fatalf("bounded handoff missed the open step: %+v", bounded)
				}
				handoffJSON := out.String()
				snapshot := readReview("--incident-dir", restored, step.NoteID, "--until", shiftEnd)
				if snapshot.Status != "open" || len(snapshot.Actions) != 0 || len(snapshot.Results) != 3 ||
					snapshot.Results[2].CompleteAction != nil || snapshot.Until == nil || snapshot.Until.Format(time.RFC3339Nano) != shiftEnd {
					t.Fatalf("bounded review lost its cutoff or offered a write action: %+v", snapshot)
				}
				reviewJSON := out.String()
				out.Reset()
				stderr.Reset()
				code = Run(append([]string{"--json"}, reopened.Results[2].CompleteAction.Args...))
				var second debugIncidentNoteReceipt
				if err := json.Unmarshal(out.Bytes(), &second); err != nil || code != 0 || second.NoteID == "" || second.NoteID == result.NoteID {
					t.Fatalf("close reopened step exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
				}
				out.Reset()
				stderr.Reset()
				if code := Run(args[1:]); code != 1 || out.Len() != 0 ||
					!strings.Contains(stderr.String(), "newer completion with ID "+second.NoteID) {
					t.Fatalf("stale reopening exit=%d stdout=%s stderr=%s", code, &out, &stderr)
				}
				if review := readReview("--incident-dir", restored, step.NoteID); review.Status != "completed" ||
					len(review.Results) != 4 || len(review.Actions) != 1 ||
					!strings.HasSuffix(review.Actions[0].command(), " --reopens "+second.NoteID) {
					t.Fatalf("older reopening affected the new completion: %+v", review)
				}
				readActivitySummary(boundedArgs...)
				if out.String() != handoffJSON {
					t.Fatalf("rerunning a fixed shift after a later closure changed the handoff: %s", &out)
				}
				readReview("--incident-dir", restored, step.NoteID, "--until", shiftEnd)
				if out.String() != reviewJSON {
					t.Fatalf("rerunning a fixed review after a later closure changed its history: %s", &out)
				}

				firstShiftEnd := reopening.RecordedAt.Format(time.RFC3339Nano)
				secondShiftEnd := second.RecordedAt.In(time.FixedZone("shift", 3*3600)).Format(time.RFC3339Nano)
				asCompleted := readActivitySummary("--root", restored, "--since", progress.RecordedAt.Format(time.RFC3339Nano), "--until", firstShiftEnd)
				if asCompleted.Until == nil || !asCompleted.Until.Equal(reopening.RecordedAt) ||
					len(asCompleted.FollowUps) != 1 || asCompleted.FollowUps[0].Status != "completed" ||
					asCompleted.FollowUps[0].EventCount != 2 || asCompleted.FollowUps[0].LatestEvent.NoteID != result.NoteID {
					t.Fatalf("first shift included the reopening at its exclusive end: %+v", asCompleted)
				}
				completedReview := readReview("--archive", reopenedArchive, step.NoteID, "--until", firstShiftEnd)
				if completedReview.Status != asCompleted.FollowUps[0].Status || completedReview.Until == nil ||
					!completedReview.Until.Equal(reopening.RecordedAt) || len(completedReview.Actions) != 0 ||
					len(completedReview.Results) != 2 || completedReview.Results[0].NoteID != result.NoteID ||
					completedReview.Results[0].Source == nil ||
					completedReview.Results[0].EvidenceCommand != completedReview.Results[0].Source.reopenCommand("--archive", reopenedArchive) {
					t.Fatalf("historical archive review lost its completion or evidence: %+v", completedReview)
				}
				asReopened := readActivitySummary("--root", restored, "--since", firstShiftEnd, "--until", secondShiftEnd)
				if asReopened.Since == nil || !asReopened.Since.Equal(reopening.RecordedAt) ||
					asReopened.Until == nil || !asReopened.Until.Equal(second.RecordedAt) ||
					len(asReopened.FollowUps) != 1 || asReopened.FollowUps[0].Status != "open" ||
					asReopened.FollowUps[0].EventCount != 1 || asReopened.FollowUps[0].LatestEvent.NoteID != reopening.NoteID {
					t.Fatalf("adjacent shift missed its first event or included the second completion: %+v", asReopened)
				}
				events := readActivity("--root", restored, "--since", firstShiftEnd, "--until", secondShiftEnd)
				pinnedReviewCommand := "gregale debug handoff --incident-dir " + recoveryArgument(restored) + " --follow-up " + step.NoteID +
					" --until " + second.RecordedAt.UTC().Format(time.RFC3339Nano)
				if events.Until == nil || !events.Until.Equal(second.RecordedAt) || len(events.Activity) != 1 ||
					events.Activity[0].NoteID != reopening.NoteID || events.Activity[0].ReviewCommand != pinnedReviewCommand ||
					asReopened.FollowUps[0].LatestEvent.ReviewCommand != pinnedReviewCommand {
					t.Fatalf("bounded activity and summary disagree: %+v", events)
				}
				historical := readReview("--incident-dir", restored, step.NoteID, "--until", secondShiftEnd)
				if historical.Status != asReopened.FollowUps[0].Status || historical.Until == nil ||
					!historical.Until.Equal(second.RecordedAt) || len(historical.Results) != 3 || historical.Results[0].NoteID != reopening.NoteID ||
					historical.Results[0].VerificationCommand == "" || len(historical.Actions) != 0 || historical.Results[2].CompleteAction != nil {
					t.Fatalf("historical review disagreed with the handoff or offered write actions: %+v", historical)
				}
				out.Reset()
				stderr.Reset()
				if code := Run([]string{"debug", "handoff", "--incident-dir", restored, "--follow-up", step.NoteID, "--until", secondShiftEnd}); code != 0 ||
					!strings.Contains(out.String(), "**Historical review** before "+second.RecordedAt.UTC().Format(time.RFC3339Nano)) ||
					!strings.Contains(out.String(), "**Status** open") || !strings.Contains(out.String(), "**Open saved evidence**") ||
					strings.Contains(out.String(), "**Record progress**") || strings.Contains(out.String(), "**Complete using this result**") {
					t.Fatalf("historical Markdown lost its status or evidence: exit=%d stdout=%s stderr=%s", code, &out, &stderr)
				}
				t.Run("move a portable handoff and open its evidence", func(t *testing.T) {
					destination := filepath.Join(transferRoot, "shift's handoff")
					exportArgs := []string{"debug", "incidents", "--follow-ups", "--activity", "--summary",
						"--root", restored, "--since", firstShiftEnd, "--until", secondShiftEnd, "--export"}
					out.Reset()
					stderr.Reset()
					code := Run(append(append([]string{"--json"}, exportArgs...), destination))
					var receipt debugFollowUpExportReceipt
					if err := json.Unmarshal(out.Bytes(), &receipt); err != nil || code != 0 || receipt.SchemaVersion != debugFollowUpExportSchema ||
						receipt.Directory != destination || receipt.IncidentCount != 1 || receipt.FollowUpCount != 1 {
						t.Fatalf("export shift handoff exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
					}
					jsonData, err := os.ReadFile(receipt.SummaryJSON)
					if err != nil {
						t.Fatal(err)
					}
					var exported debugFollowUpExportSummary
					if err := json.Unmarshal(jsonData, &exported); err != nil || exported.Root != "." || exported.Until == nil ||
						!exported.Until.Equal(second.RecordedAt) || exported.Since == nil || !exported.Since.Equal(reopening.RecordedAt) ||
						len(exported.FollowUps) != 1 || strings.Contains(string(jsonData), restored) {
						t.Fatalf("portable summary lost its window or retained a local path: %v, %s", err, jsonData)
					}
					row := exported.FollowUps[0]
					archiveName := row.LatestEvent.Archive
					if row.Status != "open" || row.EventCount != 1 || row.LatestEvent.NoteID != reopening.NoteID ||
						archiveName == "" || filepath.IsAbs(archiveName) || row.LatestEvent.IncidentDir != "" ||
						row.LatestEvent.ReviewCommand != "gregale debug handoff --archive "+archiveName+" --follow-up "+step.NoteID+
							" --until "+second.RecordedAt.UTC().Format(time.RFC3339Nano) ||
						row.VerificationCommand != "gregale debug verify --archive "+archiveName+" --verification-sha256 "+sha {
						t.Fatalf("portable summary lost its relative review or verification commands: %+v", row)
					}
					markdown, err := os.ReadFile(receipt.SummaryMarkdown)
					if err != nil || !strings.Contains(string(markdown), "# Shift handoff") ||
						!strings.Contains(string(markdown), row.LatestEvent.ReviewCommand) ||
						!strings.Contains(string(markdown), row.VerificationCommand) || strings.Contains(string(markdown), restored) {
						t.Fatalf("portable Markdown lost its archive commands: %v, %s", err, markdown)
					}
					out.Reset()
					stderr.Reset()
					if code := Run(append(exportArgs, destination)); code != 1 || out.Len() != 0 ||
						!strings.Contains(stderr.String(), "Could not export the follow-up handoff") {
						t.Fatalf("export reused an existing destination: exit=%d stdout=%s stderr=%s", code, &out, &stderr)
					}
					moved := filepath.Join(t.TempDir(), "moved handoff's copy")
					if err := os.Rename(destination, moved); err != nil {
						t.Fatal(err)
					}
					t.Chdir(filepath.Dir(moved))
					out.Reset()
					stderr.Reset()
					code = Run([]string{"--json", "debug", "handoff", "--package", "./" + filepath.Base(moved)})
					var opened debugFollowUpPackageReport
					if err := json.Unmarshal(out.Bytes(), &opened); err != nil || code != 0 ||
						opened.SchemaVersion != debugFollowUpPackageSchema || opened.Root != moved || opened.Since == nil ||
						!opened.Since.Equal(reopening.RecordedAt) || opened.Until == nil || !opened.Until.Equal(second.RecordedAt) ||
						len(opened.FollowUps) != 1 || len(opened.ArchiveIssues) != 0 {
						t.Fatalf("open moved package exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
					}
					openedRow := opened.FollowUps[0]
					archivePath := filepath.Join(moved, archiveName)
					if openedRow.Status != row.Status || openedRow.EventCount != row.EventCount ||
						openedRow.LatestEvent.Archive != archivePath || openedRow.LatestEvent.NoteID != reopening.NoteID ||
						openedRow.LatestEvent.ReviewCommand != "gregale debug handoff --archive "+recoveryArgument(archivePath)+
							" --follow-up "+step.NoteID+" --until "+second.RecordedAt.UTC().Format(time.RFC3339Nano) ||
						openedRow.VerificationCommand != "gregale debug verify --archive "+recoveryArgument(archivePath)+" --verification-sha256 "+sha {
						t.Fatalf("rebuilt summary lost its status, cutoff, or absolute commands: %+v", openedRow)
					}
					outsideReview := readReview("--archive", archivePath, step.NoteID, "--until", secondShiftEnd)
					if outsideReview.Status != row.Status || len(outsideReview.Results) != 3 {
						t.Fatalf("package review command failed outside the folder: %+v", outsideReview)
					}
					out.Reset()
					stderr.Reset()
					code = Run([]string{"--json", "debug", "verify", "--archive", archivePath, "--verification-sha256", sha})
					var outsideCheck debugVerificationReport
					if err := json.Unmarshal(out.Bytes(), &outsideCheck); err != nil || code != 2 || outsideCheck.Verdict != "inconclusive" {
						t.Fatalf("package verification command exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
					}
					for _, args := range [][]string{
						{"--package", ""},
						{"--package", moved, "--archive", archivePath},
						{"--package", moved, "--latest=false"},
						{"--package", moved, "--until", secondShiftEnd},
						{"--package", moved, "--verification", ""},
					} {
						out.Reset()
						stderr.Reset()
						code := Run(append([]string{"debug", "handoff"}, args...))
						if code != 1 || out.Len() != 0 || !strings.Contains(stderr.String(), "use --package DIR on its own") {
							t.Fatalf("conflicting package options %q exit=%d stdout=%s stderr=%s", args, code, &out, &stderr)
						}
					}
					t.Chdir(moved)
					movedReview := readReview("--archive", archiveName, step.NoteID, "--until", secondShiftEnd)
					if movedReview.Status != row.Status || len(movedReview.Actions) != 0 || len(movedReview.Results) != 3 ||
						movedReview.Results[0].NoteID != reopening.NoteID || movedReview.Results[1].EvidenceCommand == "" {
						t.Fatalf("moved archive lost the historical follow-up: %+v", movedReview)
					}
					out.Reset()
					stderr.Reset()
					code = Run([]string{"--json", "debug", "verify", "--archive", archiveName, "--verification-sha256", sha})
					var saved debugVerificationReport
					if err := json.Unmarshal(out.Bytes(), &saved); err != nil || code != 2 || saved.Verdict != "inconclusive" {
						t.Fatalf("open verification from moved archive exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
					}
					out.Reset()
					stderr.Reset()
					if code := Run([]string{"debug", "verify", "--incident-dir", restored}); code != 1 ||
						out.Len() != 0 || !strings.Contains(stderr.String(), "Insecure API connection") {
						t.Fatalf("live verification bypassed connection preflight: exit=%d stdout=%s stderr=%s", code, &out, &stderr)
					}
				})
				relative := readActivity("--root", restored, "--since", "24h", "--until", secondShiftEnd)
				if relative.Since == nil || !relative.Since.Equal(second.RecordedAt.Add(-24*time.Hour)) || len(relative.Activity) != 5 ||
					relative.Activity[0].NoteID != reopening.NoteID {
					t.Fatalf("relative start was not anchored to the fixed end: %+v", relative)
				}
				if before := readActivity("--root", restored, "--until", firstShiftEnd); before.Since != nil ||
					len(before.Activity) != 4 || before.Activity[0].NoteID != result.NoteID {
					t.Fatalf("end-only activity omitted earlier notes: %+v", before)
				}
				out.Reset()
				stderr.Reset()
				if code := Run([]string{"debug", "incidents", "--follow-ups", "--activity", "--summary", "--root", restored,
					"--since", firstShiftEnd, "--until", secondShiftEnd}); code != 0 ||
					!strings.Contains(out.String(), "before "+second.RecordedAt.UTC().Format(time.RFC3339Nano)) ||
					!strings.Contains(out.String(), "· open · 1 change") || !strings.Contains(out.String(), "· Reopened") {
					t.Fatalf("terminal handoff lost its historical status or end time: exit=%d stdout=%s stderr=%s", code, &out, &stderr)
				}

				cutoff := progress.RecordedAt.In(time.FixedZone("shift", 3*3600)).Format(time.RFC3339Nano)
				activity := readActivity("--root", restored, "--since", cutoff)
				wantEvents := []struct {
					id, kind string
				}{{second.NoteID, "completed"}, {reopening.NoteID, "reopened"}, {result.NoteID, "completed"}, {progress.NoteID, "progress"}}
				if activity.Root != restored || activity.Since == nil || !activity.Since.Equal(progress.RecordedAt) ||
					len(activity.Activity) != len(wantEvents) {
					t.Fatalf("activity lost events at the cutoff: %+v", activity)
				}
				reviewCommand := "gregale debug handoff --incident-dir " + recoveryArgument(restored) + " --follow-up " + step.NoteID
				verificationCommand := "gregale debug verify --incident-dir " + recoveryArgument(restored) + " --verification-sha256 " + sha
				for i, want := range wantEvents {
					event := activity.Activity[i]
					if event.NoteID != want.id || event.Kind != want.kind || event.FollowUpNoteID != step.NoteID ||
						event.FollowUpText != step.Text || event.ReviewCommand != reviewCommand || event.VerificationCommand != verificationCommand {
						t.Fatalf("activity event %d lost its identity or evidence: %+v", i, event)
					}
				}
				if activity.Activity[0].FromResult != progress.NoteID || activity.Activity[1].Reopens != result.NoteID ||
					activity.Activity[1].Text != reason {
					t.Fatalf("activity lost completion or reopening provenance: %+v", activity.Activity)
				}
				if recent := readActivity("--root", restored, "--since", "24h"); recent.Since == nil ||
					len(recent.Activity) != 6 || recent.Activity[5].Kind != "opened" || recent.Activity[5].NoteID != step.NoteID {
					t.Fatalf("relative lookback missed follow-up activity: %+v", recent)
				}
				if empty := readActivity("--root", restored, "--since", second.RecordedAt.Add(time.Nanosecond).Format(time.RFC3339Nano)); len(empty.Activity) != 0 {
					t.Fatalf("activity ignored a cutoff after the last event: %+v", empty)
				}
				out.Reset()
				stderr.Reset()
				if code := Run([]string{"debug", "incidents", "--follow-ups", "--activity", "--root", restored, "--since", cutoff}); code != 0 ||
					!strings.Contains(out.String(), "· Reopened") || !strings.Contains(out.String(), reason) ||
					!strings.Contains(out.String(), "Open verification  "+verificationCommand) ||
					!strings.Contains(out.String(), "Review follow-up  "+reviewCommand) ||
					strings.Contains(out.String(), "Check the worker queue") {
					t.Fatalf("terminal activity ignored scope or links: exit=%d stdout=%s stderr=%s", code, &out, &stderr)
				}
				summary := readActivitySummary("--root", restored, "--since", cutoff)
				if summary.Root != restored || summary.Since == nil || !summary.Since.Equal(progress.RecordedAt) ||
					len(summary.FollowUps) != 1 || summary.FollowUps[0].Status != "completed" || summary.FollowUps[0].EventCount != 4 ||
					summary.FollowUps[0].LatestEvent.NoteID != second.NoteID || summary.FollowUps[0].LatestEvent.ReviewCommand != reviewCommand ||
					summary.FollowUps[0].VerificationCommand != verificationCommand {
					t.Fatalf("summary lost the current status or latest update: %+v", summary)
				}
				out.Reset()
				stderr.Reset()
				if code := Run([]string{"debug", "incidents", "--follow-ups", "--activity", "--summary", "--root", restored, "--since", cutoff}); code != 0 ||
					!strings.Contains(out.String(), "· completed · 4 changes") ||
					!strings.Contains(out.String(), "Review follow-up  "+reviewCommand) ||
					!strings.Contains(out.String(), "Open verification  "+verificationCommand) ||
					strings.Count(out.String(), step.Text) != 1 || strings.Contains(out.String(), "Check the worker queue") {
					t.Fatalf("terminal summary lost its rollup or links: exit=%d stdout=%s stderr=%s", code, &out, &stderr)
				}
				out.Reset()
				stderr.Reset()
				code = Run([]string{"--json", "debug", "incidents", "note", "--incident-dir", restored,
					"--kind", "test_result", "--text", "Later observation", "--for-follow-up", step.NoteID})
				var later debugIncidentNoteReceipt
				if err := json.Unmarshal(out.Bytes(), &later); err != nil || code != 0 {
					t.Fatalf("save a later observation exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
				}
				summary = readActivitySummary("--root", restored, "--since", second.RecordedAt.Format(time.RFC3339Nano))
				if len(summary.FollowUps) != 1 || summary.FollowUps[0].EventCount != 2 || summary.FollowUps[0].Status != "completed" ||
					summary.FollowUps[0].LatestEvent.NoteID != later.NoteID || summary.FollowUps[0].VerificationCommand != verificationCommand {
					t.Fatalf("summary lost a verification attached to an earlier change: %+v", summary)
				}
				summary = readActivitySummary("--root", restored, "--since", later.RecordedAt.Format(time.RFC3339Nano))
				if len(summary.FollowUps) != 1 || summary.FollowUps[0].EventCount != 1 || summary.FollowUps[0].Status != "completed" ||
					summary.FollowUps[0].LatestEvent.Kind != "progress" || summary.FollowUps[0].VerificationCommand != "" {
					t.Fatalf("summary inferred status or evidence from only the latest event: %+v", summary)
				}
				if empty := readActivitySummary("--root", restored, "--since", later.RecordedAt.Add(time.Nanosecond).Format(time.RFC3339Nano)); len(empty.FollowUps) != 0 {
					t.Fatalf("summary ignored a cutoff after the last change: %+v", empty)
				}
			})
		})
	})

	t.Run("list open follow-ups across incidents offline", func(t *testing.T) {
		var recoveredNoteID string
		for _, fixture := range []struct{ path, text string }{
			{recoveredPath, "Review latency after recovery"},
			{filepath.Join(root, "production capture"), "Review the production logs"},
			{filepath.Join(root, "billing capture"), "Review the billing logs"},
		} {
			out.Reset()
			stderr.Reset()
			code := Run([]string{"--json", "debug", "incidents", "note", "--incident-dir", fixture.path,
				"--kind", "next_step", "--text", fixture.text})
			var note debugHandoffNote
			if err := json.Unmarshal(out.Bytes(), &note); err != nil || code != 0 || len(note.NoteID) != 64 {
				t.Fatalf("save follow-up exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
			}
			if fixture.path == recoveredPath {
				recoveredNoteID = note.NoteID
			}
		}
		if err := os.WriteFile(filepath.Join(newerPath, debugIncidentNotePrefix+"unreadable.json"), []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
		readFollowUps := func(args ...string) debugIncidentFollowUpList {
			t.Helper()
			out.Reset()
			stderr.Reset()
			code := Run(append([]string{"--json", "debug", "incidents", "--follow-ups"}, args...))
			var report debugIncidentFollowUpList
			if err := json.Unmarshal(out.Bytes(), &report); err != nil || code != 0 || report.SchemaVersion != debugIncidentFollowUpListSchema {
				t.Fatalf("list follow-ups exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
			}
			return report
		}
		list := readFollowUps("--root", root, "--app", "checkout", "--env", "staging")
		if list.Root != root || len(list.OpenFollowUps) != 2 || len(list.Skipped) != 3 ||
			list.Skipped[1].IncidentDir != newerPath || !strings.Contains(list.Skipped[1].Reason, "read note") {
			t.Fatalf("follow-up search lost its scope or skipped directories: %+v", list)
		}
		oldest, recovered := list.OpenFollowUps[0], list.OpenFollowUps[1]
		if oldest.IncidentDir != activePath || oldest.Text != "Check the worker queue" || !oldest.RecordedAt.Before(recovered.RecordedAt) ||
			recovered.IncidentDir != recoveredPath || recovered.Text != "Review latency after recovery" ||
			recovered.App != "checkout" || recovered.Scope != "staging" || recovered.NoteID != recoveredNoteID ||
			recovered.HandoffCommand != "gregale debug handoff --incident-dir "+recoveryArgument(recoveredPath) ||
			recovered.ReviewCommand != recovered.HandoffCommand+" --follow-up "+recoveredNoteID ||
			oldest.ProgressCount != 0 || oldest.LatestProgress != nil || recovered.ProgressCount != 0 || recovered.LatestProgress != nil {
			t.Fatalf("follow-up rows had the wrong order, status, or handoff: %+v", list.OpenFollowUps)
		}
		check, err := dir.readReport(filepath.Base(verificationPath))
		if err != nil {
			t.Fatal(err)
		}
		var latest debugHandoffNote
		for _, progress := range []struct{ text, sha string }{
			{"Checked the queue depth", ""},
			{"The worker queue has drained", check.artifactFingerprint},
		} {
			out.Reset()
			stderr.Reset()
			args := []string{"--json", "debug", "incidents", "note", "--incident-dir", activePath,
				"--kind", "test_result", "--text", progress.text, "--for-follow-up", oldest.NoteID}
			if progress.sha != "" {
				args = append(args, "--verification-sha256", progress.sha)
			}
			code := Run(args)
			if err := json.Unmarshal(out.Bytes(), &latest); err != nil || code != 0 {
				t.Fatalf("save queue progress exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
			}
		}
		list = readFollowUps("--root", root, "--app", "checkout", "--env", "staging")
		if len(list.OpenFollowUps) != 2 || list.OpenFollowUps[0].NoteID != oldest.NoteID ||
			list.OpenFollowUps[1].NoteID != recovered.NoteID ||
			list.OpenFollowUps[1].ProgressCount != 0 || list.OpenFollowUps[1].LatestProgress != nil {
			t.Fatalf("progress changed the queue order or updated another step: %+v", list.OpenFollowUps)
		}
		update := list.OpenFollowUps[0]
		verificationCommand := "gregale debug verify --incident-dir " + recoveryArgument(activePath) + " --verification-sha256 " + check.artifactFingerprint
		if update.ProgressCount != 2 || update.LatestProgress == nil || update.LatestProgress.NoteID != latest.NoteID ||
			update.LatestProgress.Text != latest.Text || !update.LatestProgress.RecordedAt.Equal(latest.RecordedAt) ||
			update.LatestProgress.VerificationSHA256 != check.artifactFingerprint || update.LatestProgress.VerificationCommand != verificationCommand {
			t.Fatalf("queue did not show the latest progress and count: %+v (%+v)", update, update.LatestProgress)
		}
		if empty := readFollowUps("--root", recoveredPath, "--environment", "production"); empty.OpenFollowUps == nil || len(empty.OpenFollowUps) != 0 {
			t.Fatalf("empty follow-up list must be an array: %+v", empty)
		}
		out.Reset()
		stderr.Reset()
		if code := Run([]string{"debug", "incidents", "--follow-ups", "--root", root, "--app", "checkout", "--environment", "staging"}); code != 0 ||
			!strings.Contains(out.String(), "Review follow-up  "+recovered.ReviewCommand) || !strings.Contains(out.String(), recoveredNoteID) ||
			!strings.Contains(out.String(), "Latest progress  "+latest.RecordedAt.Format(time.RFC3339Nano)+" · "+latest.Text) ||
			!strings.Contains(out.String(), "Open verification  "+verificationCommand) ||
			!strings.Contains(out.String(), "No progress recorded") || strings.Contains(out.String(), "Checked the queue depth") ||
			strings.Contains(out.String(), "Check timeout errors on /checkout") || strings.Contains(out.String(), "Review the billing logs") {
			t.Fatalf("terminal follow-up list exit=%d stdout=%s stderr=%s", code, &out, &stderr)
		}
		out.Reset()
		stderr.Reset()
		if code := Run([]string{"debug", "incidents", "--follow-ups", "--actionable", "--root", root}); code != 1 ||
			!strings.Contains(stderr.String(), "choose either --actionable or --follow-ups") {
			t.Fatalf("mixed incident views exit=%d stdout=%s stderr=%s", code, &out, &stderr)
		}

		t.Run("list completed follow-ups by completion time", func(t *testing.T) {
			out.Reset()
			stderr.Reset()
			if code := Run([]string{"debug", "incidents", "--completed", "--root", root}); code != 1 ||
				out.Len() != 0 || !strings.Contains(stderr.String(), "--completed requires --follow-ups") {
				t.Fatalf("missing follow-up mode exit=%d stdout=%s stderr=%s", code, &out, &stderr)
			}
			completionArgs := func(text string) []string {
				return []string{"debug", "incidents", "note", "--incident-dir", recoveredPath,
					"--kind", "test_result", "--text", text, "--completes", recovered.NoteID}
			}
			saveCompletion := func(text string) debugIncidentNoteReceipt {
				t.Helper()
				out.Reset()
				stderr.Reset()
				code := Run(append([]string{"--json"}, completionArgs(text)...))
				var completion debugIncidentNoteReceipt
				if err := json.Unmarshal(out.Bytes(), &completion); err != nil || code != 0 {
					t.Fatalf("save manual completion exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
				}
				return completion
			}
			previous := saveCompletion("Checked latency before stabilization")
			out.Reset()
			stderr.Reset()
			if code := Run(completionArgs("Latency stayed within budget")); code != 1 ||
				out.Len() != 0 || !strings.Contains(stderr.String(), "the follow-up is already completed") {
				t.Fatalf("repeat completion exit=%d stdout=%s stderr=%s", code, &out, &stderr)
			}
			out.Reset()
			stderr.Reset()
			if code := Run([]string{"debug", "incidents", "note", "--incident-dir", recoveredPath,
				"--reopens", previous.NoteID, "--text", "Latency briefly exceeded budget again"}); code != 0 {
				t.Fatalf("reopen latency follow-up exit=%d stdout=%s stderr=%s", code, &out, &stderr)
			}
			saveCompletion("Latency stayed within budget")
			out.Reset()
			stderr.Reset()
			code := Run([]string{"--json", "debug", "incidents", "note", "--incident-dir", activePath,
				"--completes", oldest.NoteID, "--from-result", latest.NoteID})
			var receipt debugIncidentNoteReceipt
			if err := json.Unmarshal(out.Bytes(), &receipt); err != nil || code != 0 {
				t.Fatalf("complete with saved result exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
			}

			readCompleted := func(args ...string) debugIncidentCompletedFollowUpList {
				t.Helper()
				out.Reset()
				stderr.Reset()
				code := Run(append([]string{"--json", "debug", "incidents", "--follow-ups", "--completed"}, args...))
				var report debugIncidentCompletedFollowUpList
				if err := json.Unmarshal(out.Bytes(), &report); err != nil || code != 0 ||
					report.SchemaVersion != debugIncidentFollowUpListSchema || strings.Contains(out.String(), "\"open_follow_ups\"") {
					t.Fatalf("list completed follow-ups exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
				}
				return report
			}
			scope := []string{"--root", root, "--app", "checkout", "--env", "staging"}
			closed := readCompleted(scope...)
			if closed.Root != root || len(closed.CompletedFollowUps) != 3 || len(closed.Skipped) != 3 ||
				closed.Skipped[1].IncidentDir != newerPath {
				t.Fatalf("completed view lost its scope or skipped directories: %+v", closed)
			}
			first, second := closed.CompletedFollowUps[0], closed.CompletedFollowUps[1]
			if first.IncidentDir != activePath || first.App != "checkout" || first.Scope != "staging" ||
				first.NoteID != oldest.NoteID || first.Text != oldest.Text || first.ReviewCommand != oldest.ReviewCommand ||
				first.Completion.NoteID != receipt.NoteID || first.Completion.Text != latest.Text ||
				first.Completion.FromResult != latest.NoteID || !first.Completion.RecordedAt.Equal(receipt.RecordedAt) ||
				first.Completion.VerificationSHA256 != check.artifactFingerprint || first.Completion.VerificationCommand != verificationCommand ||
				second.IncidentDir != recoveredPath || second.NoteID != recovered.NoteID || second.Completion.Text != "Latency stayed within budget" ||
				second.Completion.FromResult != "" || second.Completion.VerificationCommand != "" ||
				!first.RecordedAt.Before(second.RecordedAt) || !first.Completion.RecordedAt.After(second.Completion.RecordedAt) ||
				!second.Completion.RecordedAt.After(closed.CompletedFollowUps[2].Completion.RecordedAt) {
				t.Fatalf("wrong completed follow-ups or ordering: %+v", closed.CompletedFollowUps)
			}
			out.Reset()
			stderr.Reset()
			if code := Run(append([]string{"debug", "incidents", "--follow-ups", "--completed"}, scope...)); code != 0 ||
				!strings.Contains(out.String(), first.Completion.RecordedAt.Format(time.RFC3339Nano)) ||
				!strings.Contains(out.String(), "Completion  "+latest.Text) ||
				!strings.Contains(out.String(), "Open verification  "+verificationCommand) ||
				!strings.Contains(out.String(), "Review follow-up  "+oldest.ReviewCommand) ||
				strings.Contains(out.String(), "Checked latency before stabilization") ||
				strings.Contains(out.String(), "Review the production logs") {
				t.Fatalf("terminal completed follow-ups exit=%d stdout=%s stderr=%s", code, &out, &stderr)
			}
			if empty := readCompleted("--root", activePath, "--environment", "production"); empty.CompletedFollowUps == nil ||
				len(empty.CompletedFollowUps) != 0 {
				t.Fatalf("empty completed follow-up list must be an array: %+v", empty)
			}
			if open := readFollowUps(scope...); len(open.OpenFollowUps) != 0 {
				t.Fatalf("the open queue contains completed steps: %+v", open.OpenFollowUps)
			}
		})

		t.Run("scope follow-up activity across incidents", func(t *testing.T) {
			report := readActivity("--root", root, "--app", "checkout", "--environment", "staging")
			if report.Since != nil || len(report.Skipped) != 3 || report.Skipped[1].IncidentDir != newerPath {
				t.Fatalf("unbounded activity lost its search scope or skipped directories: %+v", report)
			}
			paths := make(map[string]bool)
			counts := make(map[[2]string]int)
			for i, event := range report.Activity {
				if event.App != "checkout" || event.Scope != "staging" || (i > 0 && event.RecordedAt.After(report.Activity[i-1].RecordedAt)) {
					t.Fatalf("activity includes an out-of-scope or out-of-order event: %+v", event)
				}
				paths[event.IncidentDir] = true
				counts[[2]string{event.IncidentDir, event.FollowUpNoteID}]++
			}
			if len(paths) != 2 || !paths[activePath] || !paths[recoveredPath] {
				t.Fatalf("activity missed one of the saved incidents: %+v", report.Activity)
			}
			summary := readActivitySummary("--root", root, "--app", "checkout", "--environment", "staging")
			if len(summary.FollowUps) != len(counts) || len(summary.Skipped) != len(report.Skipped) {
				t.Fatalf("summary lost scoped follow-ups or skipped directories: %+v", summary)
			}
			for i, row := range summary.FollowUps {
				key := [2]string{row.LatestEvent.IncidentDir, row.LatestEvent.FollowUpNoteID}
				if row.EventCount != counts[key] || (i > 0 && row.LatestEvent.RecordedAt.After(summary.FollowUps[i-1].LatestEvent.RecordedAt)) {
					t.Fatalf("summary returned a duplicate, miscounted, or out-of-order row: %+v", row)
				}
				delete(counts, key)
			}
			t.Run("export one archive per scoped incident and clean up a failed export", func(t *testing.T) {
				commands := []string{"debug", "incidents", "--follow-ups", "--activity", "--summary",
					"--root", root, "--app", "checkout", "--environment", "staging", "--export"}
				destination := filepath.Join(transferRoot, "scoped handoff")
				out.Reset()
				stderr.Reset()
				code := Run(append(append([]string{"--json"}, commands...), destination))
				var receipt debugFollowUpExportReceipt
				if err := json.Unmarshal(out.Bytes(), &receipt); err != nil || code != 0 ||
					receipt.IncidentCount != 2 || receipt.FollowUpCount != len(summary.FollowUps) || len(receipt.Skipped) != len(summary.Skipped) {
					t.Fatalf("export scoped handoff exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
				}
				files, err := os.ReadDir(destination)
				if err != nil || len(files) != 4 {
					t.Fatalf("expected two archives and two summaries: %v, %v", files, err)
				}
				t.Run("report broken package archives and keep the other rows", func(t *testing.T) {
					const brokenName = "incident-001.incident.json"
					brokenPath := filepath.Join(destination, brokenName)
					archive, err := readDebugIncidentArchive(brokenPath)
					if err != nil {
						t.Fatal(err)
					}
					manifestData, err := os.ReadFile(receipt.SummaryJSON)
					if err != nil {
						t.Fatal(err)
					}
					var manifest debugFollowUpExportSummary
					if err := json.Unmarshal(manifestData, &manifest); err != nil {
						t.Fatal(err)
					}
					wantRows := 0
					for i := range manifest.FollowUps {
						row := &manifest.FollowUps[i]
						if row.LatestEvent.Archive != brokenName {
							wantRows++
						}
						row.LatestEvent.ReviewCommand = "untrusted manifest command"
						row.VerificationCommand = "untrusted manifest command"
					}
					modified, err := json.Marshal(manifest)
					if err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(receipt.SummaryJSON, modified, 0o600); err != nil {
						t.Fatal(err)
					}
					check := func(reason string) {
						t.Helper()
						out.Reset()
						stderr.Reset()
						code := Run([]string{"--json", "debug", "handoff", "--package", destination})
						var opened debugFollowUpPackageReport
						if err := json.Unmarshal(out.Bytes(), &opened); err != nil || code != 1 ||
							len(opened.FollowUps) != wantRows || opened.SkippedCount != len(summary.Skipped) ||
							len(opened.ArchiveIssues) != 1 || opened.ArchiveIssues[0].Archive != brokenName ||
							!strings.Contains(opened.ArchiveIssues[0].Reason, reason) || strings.Contains(out.String(), "untrusted manifest command") {
							t.Fatalf("open damaged package exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
						}
					}
					external := filepath.Join(t.TempDir(), brokenName)
					if err := os.Rename(brokenPath, external); err != nil {
						t.Fatal(err)
					}
					check("no such file")
					if err := os.Symlink(external, brokenPath); err != nil {
						t.Fatal(err)
					}
					check("open")
					if err := os.Remove(brokenPath); err != nil {
						t.Fatal(err)
					}
					archive.Files[0].SHA256 = strings.Repeat("0", 64)
					damaged, err := json.Marshal(archive)
					if err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(brokenPath, damaged, 0o600); err != nil {
						t.Fatal(err)
					}
					check("fingerprint mismatch")
					out.Reset()
					stderr.Reset()
					if code := Run([]string{"debug", "handoff", "--package", destination}); code != 1 ||
						!strings.Contains(out.String(), "## Archive issues") || !strings.Contains(out.String(), brokenName) ||
						!strings.Contains(out.String(), "**Review follow-up**") || strings.Contains(out.String(), "untrusted manifest command") {
						t.Fatalf("human output lost archive issues or usable review commands: exit=%d stdout=%s stderr=%s", code, &out, &stderr)
					}
					if err := os.Rename(external, brokenPath); err != nil {
						t.Fatal(err)
					}
					for i := range manifest.FollowUps {
						if manifest.FollowUps[i].LatestEvent.Archive == brokenName {
							manifest.FollowUps[i].EventCount++
						}
					}
					mismatch, err := json.Marshal(manifest)
					if err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(receipt.SummaryJSON, mismatch, 0o600); err != nil {
						t.Fatal(err)
					}
					check("follow-up history does not match")
				})
				corrupt := filepath.Join(recoveredPath, debugIncidentVerificationPrefix+"invalid-export.json")
				if err := os.WriteFile(corrupt, []byte("{"), 0o600); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Remove(corrupt) })
				failed := filepath.Join(transferRoot, "failed handoff")
				out.Reset()
				stderr.Reset()
				if code := Run(append(commands, failed)); code != 1 || out.Len() != 0 ||
					!strings.Contains(stderr.String(), "export incident") || !strings.Contains(stderr.String(), recoveredPath) {
					t.Fatalf("invalid archive export exit=%d stdout=%s stderr=%s", code, &out, &stderr)
				}
				if _, err := os.Lstat(failed); !os.IsNotExist(err) {
					t.Fatalf("failed export left a partial directory: %v", err)
				}
			})
			for _, invalid := range []struct {
				flags []string
				want  string
			}{
				{[]string{"--activity"}, "--activity requires --follow-ups"},
				{[]string{"--follow-ups", "--activity", "--completed"}, "choose either --activity or --completed"},
				{[]string{"--follow-ups", "--since", "24h"}, "--since requires --activity"},
				{[]string{"--follow-ups", "--summary"}, "--summary requires --activity"},
				{[]string{"--follow-ups", "--activity", "--export", "handoff"}, "--export requires --summary"},
				{[]string{"--follow-ups", "--until", captured.Format(time.RFC3339)}, "--until requires --activity"},
				{[]string{"--follow-ups", "--activity", "--until", "24h"}, "--until requires an RFC3339 timestamp"},
				{[]string{"--follow-ups", "--activity", "--since", captured.Format(time.RFC3339), "--until", captured.Add(-time.Hour).Format(time.RFC3339)}, "--until must be at or after --since"},
				{[]string{"--follow-ups", "--activity", "--since", "-1h"}, "--since requires a positive duration"},
				{[]string{"--follow-ups", "--activity", "--since", ""}, "--since requires a positive duration"},
			} {
				out.Reset()
				stderr.Reset()
				if code := Run(append([]string{"debug", "incidents", "--root", root}, invalid.flags...)); code != 1 ||
					out.Len() != 0 || !strings.Contains(stderr.String(), invalid.want) {
					t.Fatalf("invalid activity options exit=%d stdout=%s stderr=%s", code, &out, &stderr)
				}
			}
		})

		requestPath := filepath.Join(transferRoot, "exact request")
		if err := os.Mkdir(requestPath, 0o700); err != nil {
			t.Fatal(err)
		}
		requestBundle, err := json.Marshal(debugIncidentBundle{
			SchemaVersion: debugIncidentBundleSchema, GeneratedAt: captured.Format(time.RFC3339), AppSlug: "checkout",
			Request: api.DebugTelemetryRequestItem{RequestID: "request-1"},
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(requestPath, debugIncidentBundleName), requestBundle, 0o600); err != nil {
			t.Fatal(err)
		}
		legacy, err := json.Marshal(debugIncidentNote{
			SchemaVersion: debugIncidentNoteSchema, RecordedAt: captured, Kind: "next_step", Text: "Review the captured request",
		})
		if err != nil {
			t.Fatal(err)
		}
		legacyID := debugVerificationIncidentDigest(legacy)
		if err := os.WriteFile(filepath.Join(requestPath, debugIncidentNotePrefix+"legacy.json"), legacy, 0o600); err != nil {
			t.Fatal(err)
		}
		out.Reset()
		stderr.Reset()
		code := Run([]string{"--json", "debug", "incidents", "note", "--incident-dir", requestPath,
			"--kind", "next_step", "--text", "Find a matching request"})
		var requestNote debugHandoffNote
		if err := json.Unmarshal(out.Bytes(), &requestNote); err != nil || code != 0 ||
			requestNote.IncidentSHA256 != debugVerificationIncidentDigest(requestBundle) {
			t.Fatalf("exact-request note exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
		}
		requestList := readFollowUps("--root", requestPath)
		if len(requestList.OpenFollowUps) != 2 || len(requestList.Skipped) != 0 ||
			requestList.OpenFollowUps[0].NoteID != legacyID || requestList.OpenFollowUps[1].NoteID != requestNote.NoteID {
			t.Fatalf("exact-request follow-ups were lost: %+v", requestList)
		}
		out.Reset()
		if code := Run([]string{"debug", "incidents", "note", "--incident-dir", requestPath, "--kind", "test_result",
			"--text", "Reviewed the request", "--completes", legacyID}); code != 0 {
			t.Fatalf("complete legacy follow-up exit=%d stderr=%s", code, &stderr)
		}
		if list := readFollowUps("--root", requestPath); len(list.OpenFollowUps) != 1 ||
			list.OpenFollowUps[0].NoteID != requestNote.NoteID {
			t.Fatalf("legacy completion did not close the original step: %+v", list)
		}
	})
}
