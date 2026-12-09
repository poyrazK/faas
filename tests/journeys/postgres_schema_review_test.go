package journeys

import (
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
	"github.com/onebox-faas/faas/pkg/postgresschema"
)

// Review and adopt a transferred candidate with the CLI and a private copy
// of the approved baseline. Both a valid bundle and a tampered snapshot stay offline.
func TestPostgresSchemaReviewIsolatedCLI(t *testing.T) {
	cli := os.Getenv("GREGALE_JOURNEY_TEST_CLI")
	if tgt != nil {
		cli = tgt.cli
	}
	if cli == "" {
		t.Skip("set GREGALE_JOURNEY_TEST_CLI or configure a journey target")
	}
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		http.Error(w, "schema review must stay offline", http.StatusServiceUnavailable)
	}))
	t.Cleanup(server.Close)
	tg := &target{api: server.URL, cli: cli, home: t.TempDir(), appsDomain: "apps.example.test"}

	const databaseID = "11111111-1111-4111-8111-111111111111"
	const projectID = "22222222-2222-4222-8222-222222222222"
	const environmentID = "33333333-3333-4333-8333-333333333333"
	root := t.TempDir()
	bundle := filepath.Join(root, "transferred-candidate")
	snapshots := filepath.Join(bundle, "snapshots")
	if err := os.MkdirAll(snapshots, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(path string, value any) {
		t.Helper()
		body, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	baselineObjects := []postgresschema.Object{
		{ObjectKey: postgresschema.ObjectKey{Kind: "relation", Relation: "orders"}, Definition: "r"},
		{ObjectKey: postgresschema.ObjectKey{Kind: "column", Relation: "orders", Name: "id"}, Definition: "bigint private_before_marker"},
	}
	candidateObjects := append([]postgresschema.Object(nil), baselineObjects...)
	candidateObjects[1].Definition = "text private_after_marker"
	manifest := func(objects []postgresschema.Object) api.ProjectPromotionPostgresSchemaManifest {
		return api.ProjectPromotionPostgresSchemaManifest{
			SchemaVersion: 1, ProjectID: projectID, EnvironmentID: environmentID,
			Databases: []api.ProjectPromotionPostgresSchemaBaseline{{DatabaseID: databaseID, SHA256: postgresschema.Digest(objects)}},
		}
	}
	snapshot := func(objects []postgresschema.Object) map[string]any {
		return map[string]any{
			"schema_version": 1, "captured_at": "2026-12-01T01:02:03Z", "objects": objects,
			"target": map[string]string{"database_id": databaseID, "project_id": projectID, "environment_id": environmentID, "app_id": "app-checkout", "scope": "production", "schema": "public"},
		}
	}
	approved, candidate := manifest(baselineObjects), manifest(candidateObjects)
	approvedPath, approvedSnapshot := filepath.Join(root, "approved.json"), filepath.Join(root, "approved-snapshot.json")
	candidateSnapshot := filepath.Join(snapshots, databaseID+".json")
	write(approvedPath, approved)
	write(approvedSnapshot, snapshot(baselineObjects))
	write(filepath.Join(bundle, "postgres-schema.json"), candidate)
	write(candidateSnapshot, snapshot(candidateObjects))
	write(filepath.Join(bundle, "review.json"), map[string]any{
		"schema_version": 1, "status": "drift", "project_id": projectID, "environment_id": environmentID,
		"manifest_sha256": approved.Fingerprint(),
		"databases": []map[string]any{{"database_id": databaseID, "status": "drift",
			"changes": []map[string]string{{"kind": "column", "relation": "orders", "name": "id", "action": "changed"}}}},
		"candidate": map[string]any{
			"status": "review_required", "approved_manifest_sha256": approved.Fingerprint(), "candidate_manifest_sha256": candidate.Fingerprint(),
			"affected_database_ids": []string{databaseID},
		},
	})
	args := []string{"postgres", "schema", "review", bundle, "--manifest", approvedPath, approvedSnapshot, "--expected-candidate-sha256", candidate.Fingerprint()}
	handoff := filepath.Join(root, "schema-handoff")
	verified := tg.exec(t, "", root, time.Minute, append(args, "--handoff-out", handoff)...)
	var report struct {
		Status                  string
		CandidateManifestSHA256 string   `json:"candidate_manifest_sha256"`
		AffectedDatabaseIDs     []string `json:"affected_database_ids"`
		Handoff                 struct {
			SHA256 string `json:"sha256"`
		}
	}
	if verified.exit != 0 || json.Unmarshal(verified.stdout, &report) != nil || report.Status != "ready_for_review" ||
		report.CandidateManifestSHA256 != candidate.Fingerprint() || len(report.AffectedDatabaseIDs) != 1 ||
		report.AffectedDatabaseIDs[0] != databaseID || len(report.Handoff.SHA256) != 64 || strings.Contains(string(verified.stdout), "private_after_marker") {
		t.Fatalf("review: exit=%d stdout=%s stderr=%s", verified.exit, verified.stdout, verified.stderr)
	}
	output := filepath.Join(root, "approved-v2")
	adoptArgs := append([]string{"postgres", "schema", "adopt"}, args[3:]...)
	adopted := tg.exec(t, "", root, time.Minute, append(adoptArgs, "--out", output)...)
	var receipt struct {
		Status                  string
		CandidateManifestSHA256 string `json:"candidate_manifest_sha256"`
		ManifestPath            string `json:"manifest_path"`
	}
	if adopted.exit != 0 || json.Unmarshal(adopted.stdout, &receipt) != nil || receipt.Status != "adopted" ||
		receipt.CandidateManifestSHA256 != candidate.Fingerprint() || receipt.ManifestPath != filepath.Join(output, "postgres-schema.json") ||
		strings.Contains(string(adopted.stdout), "private_after_marker") {
		t.Fatalf("adopt: exit=%d stdout=%s stderr=%s", adopted.exit, adopted.stdout, adopted.stderr)
	}
	var installed api.ProjectPromotionPostgresSchemaManifest
	data, err := os.ReadFile(receipt.ManifestPath)
	if err != nil || json.Unmarshal(data, &installed) != nil || installed.Fingerprint() != candidate.Fingerprint() {
		t.Fatalf("adopted manifest differs from the reviewed candidate: %v", err)
	}
	proposal := tg.exec(t, "", root, time.Minute, append(args, "--proposed-manifest", receipt.ManifestPath)...)
	var proposalReport struct {
		Status                 string
		ProposedManifestSHA256 string `json:"proposed_manifest_sha256"`
	}
	if proposal.exit != 0 || json.Unmarshal(proposal.stdout, &proposalReport) != nil ||
		proposalReport.Status != "proposal_verified" || proposalReport.ProposedManifestSHA256 != candidate.Fingerprint() {
		t.Fatalf("proposed manifest: exit=%d stdout=%s stderr=%s", proposal.exit, proposal.stdout, proposal.stderr)
	}
	received := filepath.Join(root, "received-handoff")
	if err := os.Rename(handoff, received); err != nil {
		t.Fatal(err)
	}
	handoffArgs := []string{"postgres", "schema", "review", "--handoff", received, "--expected-handoff-sha256", report.Handoff.SHA256,
		"--manifest", approvedPath, "--proposed-manifest", receipt.ManifestPath}
	handoffReview := tg.exec(t, "", root, time.Minute, handoffArgs...)
	if handoffReview.exit != 0 || json.Unmarshal(handoffReview.stdout, &proposalReport) != nil ||
		proposalReport.Status != "proposal_verified" || proposalReport.ProposedManifestSHA256 != candidate.Fingerprint() {
		t.Fatalf("handoff proposal: exit=%d stdout=%s stderr=%s", handoffReview.exit, handoffReview.stdout, handoffReview.stderr)
	}
	t.Run("retrieve a private handoff from its GitHub artifact", func(t *testing.T) {
		testPostgresSchemaArtifactFetch(t, tg, received, report.Handoff.SHA256, approvedPath, receipt.ManifestPath)
	})
	t.Run("verify the reviewed manifest in a release checkout", func(t *testing.T) {
		testPostgresSchemaReleaseReview(t, tg, receipt.ManifestPath, approved.Fingerprint(), candidate.Fingerprint())
	})
	write(filepath.Join(received, "candidate", "snapshots", databaseID+".json"), snapshot(candidateObjects))
	modifiedHandoff := tg.exec(t, "", root, time.Minute, handoffArgs...)
	var modified struct{ Status, Code string }
	if modifiedHandoff.exit != 2 || json.Unmarshal(modifiedHandoff.stdout, &modified) != nil ||
		modified.Status != "blocked" || modified.Code != "handoff_file_mismatch" {
		t.Fatalf("changed handoff bytes: exit=%d stdout=%s stderr=%s", modifiedHandoff.exit, modifiedHandoff.stdout, modifiedHandoff.stderr)
	}
	write(candidateSnapshot, snapshot(baselineObjects))
	tampered := tg.exec(t, "", root, time.Minute, args...)
	var blocked struct{ Status, Code string }
	if tampered.exit != 2 || json.Unmarshal(tampered.stdout, &blocked) != nil ||
		blocked.Status != "blocked" || blocked.Code != "candidate_snapshot_mismatch" || requests.Load() != 0 {
		t.Fatalf("tampered review: exit=%d requests=%d stdout=%s stderr=%s", tampered.exit, requests.Load(), tampered.stdout, tampered.stderr)
	}
	tamperedOutput := filepath.Join(root, "tampered")
	tamperedAdopt := tg.exec(t, "", root, time.Minute, append(adoptArgs, "--out", tamperedOutput)...)
	if tamperedAdopt.exit != 2 || json.Unmarshal(tamperedAdopt.stdout, &blocked) != nil ||
		blocked.Status != "blocked" || blocked.Code != "candidate_snapshot_mismatch" || requests.Load() != 0 {
		t.Fatalf("tampered adoption: exit=%d requests=%d stdout=%s stderr=%s", tamperedAdopt.exit, requests.Load(), tamperedAdopt.stdout, tamperedAdopt.stderr)
	}
	if _, err := os.Lstat(tamperedOutput); !os.IsNotExist(err) {
		t.Fatalf("tampered adoption created an output directory: %v", err)
	}
}
