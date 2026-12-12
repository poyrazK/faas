package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/mcpmanagement"
)

func TestCmdDebugIncidentsCompareSelectsOriginalCapture(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	t.Setenv("FAAS_TOKEN", "")
	t.Setenv("FAAS_API", "http://offline.example.invalid")
	var out, stderr bytes.Buffer
	oldOut, oldErr := osStdout, osStderr
	osStdout, osStderr = &out, &stderr
	t.Cleanup(func() { osStdout, osStderr = oldOut, oldErr })

	data, err := json.Marshal(map[string]any{
		"schema_version": mcpmanagement.ScopedIncidentBundleSchema, "generated_at": time.Now().UTC(),
		"app": "checkout", "scope": "staging", "status": "partial",
	})
	if err != nil {
		t.Fatal(err)
	}
	makeArchive := func(data []byte) debugIncidentArchive {
		return debugIncidentArchive{
			SchemaVersion: debugIncidentArchiveSchema,
			Files: []debugIncidentArchiveFile{{
				Name: debugIncidentBundleName, SHA256: debugVerificationIncidentDigest(data), Data: data,
			}},
		}
	}
	archive := makeArchive(data)
	path := filepath.Join(root, "checkout updated.incident.json")
	if err := archive.write(path); err != nil {
		t.Fatal(err)
	}
	differentCapture := makeArchive(append(bytes.Clone(data), '\n'))
	if err := differentCapture.restore(filepath.Join(root, "same app and environment")); err != nil {
		t.Fatal(err)
	}
	parent := filepath.Join(root, "other incidents")
	if err := os.Mkdir(parent, 0o700); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(parent, "saved incident")
	if err := archive.restore(nested); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(nested, filepath.Join(root, "shortcut")); err != nil {
		t.Fatal(err)
	}

	args := []string{"debug", "incidents", "compare", "--archive", filepath.Base(path)}
	runJSON := func(args []string, exit int, into any) {
		t.Helper()
		out.Reset()
		stderr.Reset()
		code := Run(append([]string{"--json"}, args...))
		if err := json.Unmarshal(out.Bytes(), into); err != nil || code != exit || stderr.Len() != 0 {
			t.Fatalf("compare exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
		}
	}
	var unresolved debugIncidentComparisonSelectionResult
	runJSON(args, 1, &unresolved)
	destination := filepath.Join(root, "checkout updated-archive")
	importCommand := " debug incidents import " + recoveryArgument(path) + " --incident-dir " + recoveryArgument(destination)
	if unresolved.SchemaVersion != debugIncidentComparisonSelectionSchema || unresolved.Archive.Path != path ||
		unresolved.Selection.Status != "no_match" || unresolved.Selection.Root != root ||
		unresolved.Selection.OriginalCaptureFingerprint != archive.Files[0].SHA256 ||
		unresolved.Selection.Candidates == nil || len(unresolved.Selection.Candidates) != 0 ||
		unresolved.Next.Kind != "import" || !strings.HasSuffix(unresolved.Next.Command, importCommand) {
		t.Fatalf("expected an import suggestion for the unmatched archive: %s", &out)
	}
	if _, err := os.Lstat(destination); !os.IsNotExist(err) {
		t.Fatalf("comparison should leave the suggested destination unused: %v", err)
	}

	var comparison debugIncidentComparison
	runJSON(append(args, "--root", nested), 0, &comparison)
	if comparison.Selection == nil || comparison.Selection.Status != "matched" ||
		comparison.Selection.Root != nested || comparison.Directory.Path != nested {
		t.Fatalf("expected to match the root itself: %s", &out)
	}
	local := filepath.Join(root, "original incident")
	if err := archive.restore(local); err != nil {
		t.Fatal(err)
	}
	comparison = debugIncidentComparison{}
	runJSON(args, 0, &comparison)
	if comparison.SchemaVersion != debugIncidentComparisonSchema || comparison.Selection == nil ||
		comparison.Selection.Status != "matched" || !slices.Equal(comparison.Selection.Candidates, []string{local}) ||
		comparison.Directory.Path != local || !comparison.SameCapture || comparison.Next.Kind != "up_to_date" {
		t.Fatalf("expected the comparison for the unique match: %s", &out)
	}

	peer := filepath.Join(root, "returned incident")
	if err := archive.restore(peer); err != nil {
		t.Fatal(err)
	}
	unresolved = debugIncidentComparisonSelectionResult{}
	runJSON(args, 1, &unresolved)
	if unresolved.Selection.Status != "multiple_matches" || !slices.Equal(unresolved.Selection.Candidates, []string{local, peer}) ||
		unresolved.Next.Kind != "choose_incident" {
		t.Fatalf("expected both candidates and a choice: %s", &out)
	}
	out.Reset()
	if code := Run(args); code != 1 || stderr.Len() != 0 ||
		!strings.Contains(out.String(), "Multiple saved incidents match") ||
		!strings.Contains(out.String(), local) || !strings.Contains(out.String(), peer) ||
		!strings.Contains(out.String(), "--incident-dir") {
		t.Fatalf("expected candidate paths in the terminal: exit=%d stdout=%s stderr=%s", code, &out, &stderr)
	}
	comparison = debugIncidentComparison{}
	runJSON(append(args, "--incident-dir", peer), 0, &comparison)
	if comparison.Selection != nil || comparison.Directory.Path != peer {
		t.Fatalf("expected the explicit directory: %s", &out)
	}
}

func TestDebugIncidentComparisonUsesCompatibleMeasurements(t *testing.T) {
	at := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
	localCheck := debugHandoffCheck{
		artifactFingerprint: "directory-check",
		debugVerificationComparisonSide: debugVerificationComparisonSide{
			App: "checkout", AppID: "app-one", Scope: "staging", EnvironmentID: "stage-one",
			Route: &api.DebugRouteSelector{Method: "POST", Path: "/checkout"}, Signal: "errors",
			Verdict: "still_failing", CheckedAt: at, ErrorRatePct: new(5.0),
			Window: &debugVerificationComparisonWindow{Start: at.Add(-5 * time.Minute), End: at},
		},
	}
	archiveCheck := localCheck
	archiveCheck.artifactFingerprint = "archive-check"
	archiveCheck.CheckedAt = at.Add(time.Minute)
	archiveCheck.Verdict, archiveCheck.ErrorRatePct = "recovered", new(2.0)
	archiveCheck.Window = &debugVerificationComparisonWindow{Start: at.Add(-4 * time.Minute), End: at.Add(time.Minute)}
	local := debugHandoffReport{Timeline: []debugHandoffCheck{localCheck}, Latest: &localCheck}
	archive := debugHandoffReport{Timeline: []debugHandoffCheck{archiveCheck}, Latest: &archiveCheck}
	result := compareDebugIncidentHandoffs(local, archive)
	if !result.Comparable || result.Delta == nil || result.Delta.ErrorRatePercentagePoints == nil ||
		*result.Delta.ErrorRatePercentagePoints != -3 || result.FirstDifference == nil ||
		result.FirstDifference.Position != 1 || result.FirstDifference.Directory == nil || result.FirstDifference.Archive == nil {
		t.Fatalf("expected 5xx delta and both divergent checks: %+v", result)
	}

	archiveCheck.Scope, archiveCheck.EnvironmentID = "production", "prod-one"
	archive.Timeline[0] = archiveCheck
	result = compareDebugIncidentHandoffs(local, archive)
	if result.Comparable || result.Delta != nil || result.Reason != "scope_mismatch" ||
		result.Directory.Latest.Verdict != "still_failing" || result.Archive.Latest.Verdict != "recovered" {
		t.Fatalf("expected both verdicts with a scope mismatch: %+v", result)
	}
}
