package main_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func testPostgresSchemaOfflineReview(t *testing.T, run func(*testing.T, ...string) (int, string, string), bundle, manifest, first, second string,
	approved, proposed api.ProjectPromotionPostgresSchemaManifest, changedDB, unchangedDB string) {
	t.Helper()
	// Saved display paths still point to the original directory after this move.
	moved := filepath.Join(filepath.Dir(bundle), "transferred")
	if err := os.Rename(bundle, moved); err != nil {
		t.Fatal(err)
	}
	type review struct {
		Status, Code            string
		ApprovedManifestSHA256  string   `json:"approved_manifest_sha256"`
		ReviewedApprovedSHA256  string   `json:"reviewed_approved_manifest_sha256"`
		CandidateManifestSHA256 string   `json:"candidate_manifest_sha256"`
		ProposedManifestSHA256  string   `json:"proposed_manifest_sha256"`
		AffectedDatabaseIDs     []string `json:"affected_database_ids"`
		Databases               []struct {
			DatabaseID string `json:"database_id"`
			Status     string
			Changes    []struct{ Action, Kind, Relation, Name string }
		}
	}
	invoke := func(t *testing.T, baseline, firstSnapshot string, wantExit int, wantCode string, extra ...string) review {
		t.Helper()
		args := []string{"postgres", "schema", "review", moved, "--manifest", baseline, firstSnapshot, second, "--json"}
		exit, stdout, stderr := run(t, append(args, extra...)...)
		var result review
		if exit != wantExit || json.Unmarshal([]byte(stdout), &result) != nil || result.Code != wantCode ||
			strings.Contains(stdout, "PRIVATE_DEFINITION") {
			t.Fatalf("review exit=%d stdout=%s stderr=%s", exit, stdout, stderr)
		}
		return result
	}
	for _, pins := range [][]string{nil, {"--expected-candidate-sha256", proposed.Fingerprint()}} {
		result := invoke(t, manifest, first, 0, "schema_candidate_verified", pins...)
		if result.Status != "ready_for_review" || result.ApprovedManifestSHA256 != approved.Fingerprint() ||
			result.CandidateManifestSHA256 != proposed.Fingerprint() || !slices.Equal(result.AffectedDatabaseIDs, []string{changedDB}) ||
			len(result.Databases) != 2 || result.Databases[0].DatabaseID != changedDB || result.Databases[0].Status != "drift" ||
			result.Databases[1].DatabaseID != unchangedDB || result.Databases[1].Status != "match" {
			t.Fatalf("unexpected review %+v", result)
		}
		changes := result.Databases[0].Changes
		if len(changes) != 3 || changes[0].Name != "id" || changes[0].Action != "changed" ||
			changes[1].Name != "label" || changes[1].Action != "added" || changes[2].Action != "removed" {
			t.Fatalf("review did not recompute the object differences: %+v", changes)
		}
	}
	invoke(t, manifest, first, 2, "candidate_fingerprint_invalid", "--expected-candidate-sha256", "bad")
	invoke(t, manifest, first, 2, "candidate_fingerprint_mismatch", "--expected-candidate-sha256", strings.Repeat("f", 64))
	t.Run("verify proposed manifest", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "proposed.json")
		proposal := proposed
		proposal.Databases = slices.Clone(proposed.Databases)
		slices.Reverse(proposal.Databases)
		writeSchemaReviewTestJSON(t, path, proposal)
		args := []string{"--expected-candidate-sha256", proposed.Fingerprint(), "--proposed-manifest", path}
		result := invoke(t, manifest, first, 0, "schema_proposal_verified", args...)
		if result.Status != "proposal_verified" || result.ProposedManifestSHA256 != proposed.Fingerprint() ||
			!slices.Equal(result.AffectedDatabaseIDs, []string{changedDB}) {
			t.Fatalf("unexpected proposal verification %+v", result)
		}
		writeSchemaReviewTestJSON(t, path, approved)
		result = invoke(t, manifest, first, 2, "proposed_manifest_mismatch", args...)
		if result.Status != "blocked" || result.ProposedManifestSHA256 != approved.Fingerprint() {
			t.Fatalf("unexpected proposal mismatch %+v", result)
		}
		writeSchemaReviewTestJSON(t, path, struct{}{})
		invoke(t, manifest, first, 2, "proposed_manifest_invalid", args...)
		if exit, stdout, stderr := run(t, "postgres", "schema", "review", moved, "--manifest", manifest, first, second,
			"--proposed-manifest", path, "--json"); exit != 1 {
			t.Fatalf("proposal check accepted a missing pin: exit=%d stdout=%s stderr=%s", exit, stdout, stderr)
		}
	})
	t.Run("adopt verified candidate", func(t *testing.T) {
		output := filepath.Join(t.TempDir(), "approved v2")
		args := []string{"postgres", "schema", "adopt", moved, "--manifest", manifest, second, first, "--out", output, "--json"}
		if exit, stdout, stderr := run(t, args...); exit != 1 {
			t.Fatalf("adoption accepted a missing pin: exit=%d stdout=%s stderr=%s", exit, stdout, stderr)
		}
		args = append(args, "--expected-candidate-sha256", proposed.Fingerprint())
		exit, stdout, stderr := run(t, args...)
		var receipt struct {
			Status, Code            string
			ApprovedManifestSHA256  string   `json:"approved_manifest_sha256"`
			CandidateManifestSHA256 string   `json:"candidate_manifest_sha256"`
			AffectedDatabaseIDs     []string `json:"affected_database_ids"`
			ManifestPath            string   `json:"manifest_path"`
			ReceiptPath             string   `json:"receipt_path"`
			PreflightArgs           []string `json:"preflight_args"`
		}
		if exit != 0 || json.Unmarshal([]byte(stdout), &receipt) != nil || receipt.Status != "adopted" || receipt.Code != "schema_baseline_adopted" ||
			receipt.ApprovedManifestSHA256 != approved.Fingerprint() || receipt.CandidateManifestSHA256 != proposed.Fingerprint() ||
			!slices.Equal(receipt.AffectedDatabaseIDs, []string{changedDB}) || receipt.ManifestPath != filepath.Join(output, "postgres-schema.json") ||
			receipt.ReceiptPath != filepath.Join(output, "adoption.json") || !slices.Contains(receipt.PreflightArgs, receipt.ManifestPath) || strings.Contains(stdout, "PRIVATE_DEFINITION") {
			t.Fatalf("adopt: exit=%d stdout=%s stderr=%s", exit, stdout, stderr)
		}
		var stored api.ProjectPromotionPostgresSchemaManifest
		if json.Unmarshal(readSchemaCandidateTestFile(t, receipt.ManifestPath, 0600), &stored) != nil || stored.Fingerprint() != proposed.Fingerprint() {
			t.Fatalf("adopted manifest differs from the verified candidate: %+v", stored)
		}
		if !bytes.Equal(bytes.TrimSpace(readSchemaCandidateTestFile(t, receipt.ReceiptPath, 0600)), bytes.TrimSpace([]byte(stdout))) {
			t.Fatal("saved adoption receipt differs from stdout")
		}
		for _, databaseID := range []string{changedDB, unchangedDB} {
			name := filepath.Join("snapshots", databaseID+".json")
			if !bytes.Equal(readSchemaCandidateTestFile(t, filepath.Join(output, name), 0600), readSchemaCandidateTestFile(t, filepath.Join(moved, name), 0600)) {
				t.Fatalf("adopted snapshot differs for %s", databaseID)
			}
		}
		if json.Unmarshal(readSchemaCandidateTestFile(t, manifest, 0600), &stored) != nil || stored.Fingerprint() != approved.Fingerprint() {
			t.Fatal("adoption changed the previous approved manifest")
		}
		if exit, stdout, stderr := run(t, args...); exit != 2 || !strings.Contains(stdout, `"code": "adoption_directory_unavailable"`) {
			t.Fatalf("adoption replaced an existing baseline: exit=%d stdout=%s stderr=%s", exit, stdout, stderr)
		}
	})
	t.Run("approved baseline moved", func(t *testing.T) {
		current := approved
		current.Databases = slices.Clone(approved.Databases)
		current.Databases[0].SHA256 = strings.Repeat("a", 64)
		file := filepath.Join(t.TempDir(), "current.json")
		writeSchemaReviewTestJSON(t, file, current)
		result := invoke(t, file, first, 2, "approved_baseline_changed")
		if result.Status != "blocked" || result.ApprovedManifestSHA256 != current.Fingerprint() ||
			result.ReviewedApprovedSHA256 != approved.Fingerprint() {
			t.Fatalf("missing baseline identity conflict: %+v", result)
		}
		output := filepath.Join(t.TempDir(), "stale")
		exit, stdout, stderr := run(t, "postgres", "schema", "adopt", moved, "--manifest", file, first, second,
			"--expected-candidate-sha256", proposed.Fingerprint(), "--out", output, "--json")
		if exit != 2 || !strings.Contains(stdout, `"code": "approved_baseline_changed"`) {
			t.Fatalf("stale adoption: exit=%d stdout=%s stderr=%s", exit, stdout, stderr)
		}
		if _, err := os.Lstat(output); !os.IsNotExist(err) {
			t.Fatalf("stale adoption created an output directory: %v", err)
		}
	})
	t.Run("approved snapshot changed", func(t *testing.T) {
		body := readSchemaCandidateTestFile(t, first, 0600)
		file := filepath.Join(t.TempDir(), "approved.json")
		if err := os.WriteFile(file, bytes.Replace(body, []byte("bigint"), []byte("uuid"), 1), 0600); err != nil {
			t.Fatal(err)
		}
		invoke(t, manifest, file, 2, "approved_snapshot_mismatch")
	})
	snapshotPath := filepath.Join(moved, "snapshots", changedDB+".json")
	reviewPath := filepath.Join(moved, "review.json")
	t.Run("candidate snapshot digest changed", func(t *testing.T) {
		replaceSchemaReviewTestFile(t, snapshotPath, []byte(`"definition": "text"`), []byte(`"definition": "uuid"`))
		invoke(t, manifest, first, 2, "candidate_snapshot_mismatch")
	})
	t.Run("candidate binding changed with the same digest", func(t *testing.T) {
		replaceSchemaReviewTestFile(t, snapshotPath, []byte(`"app_id": "app-checkout"`), []byte(`"app_id": "other-app"`))
		invoke(t, manifest, first, 2, "candidate_snapshot_mismatch")
	})
	t.Run("candidate contains an extra snapshot", func(t *testing.T) {
		file := filepath.Join(moved, "snapshots", "extra.json")
		if err := os.WriteFile(file, readSchemaCandidateTestFile(t, snapshotPath, 0600), 0600); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Remove(file) })
		invoke(t, manifest, first, 2, "candidate_snapshot_mismatch")
	})
	t.Run("saved change summary tampered", func(t *testing.T) {
		replaceSchemaReviewTestFile(t, reviewPath, []byte(`"name": "label"`), []byte(`"name": "forged_label"`))
		invoke(t, manifest, first, 2, "candidate_review_mismatch")
	})
	t.Run("candidate inventory changed", func(t *testing.T) {
		candidatePath := filepath.Join(moved, "postgres-schema.json")
		original := readSchemaCandidateTestFile(t, candidatePath, 0600)
		t.Cleanup(func() {
			if err := os.WriteFile(candidatePath, original, 0600); err != nil {
				t.Error(err)
			}
		})
		different := proposed
		different.Databases = different.Databases[:1]
		writeSchemaReviewTestJSON(t, candidatePath, different)
		replaceSchemaReviewTestFile(t, reviewPath, []byte(proposed.Fingerprint()), []byte(different.Fingerprint()))
		invoke(t, manifest, first, 2, "candidate_inventory_mismatch")
	})
}

func replaceSchemaReviewTestFile(t *testing.T, path string, before, after []byte) {
	t.Helper()
	body := readSchemaCandidateTestFile(t, path, 0600)
	changed := bytes.Replace(body, before, after, 1)
	if bytes.Equal(body, changed) {
		t.Fatalf("test evidence %s is missing %q", path, before)
	}
	if err := os.WriteFile(path, changed, 0600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.WriteFile(path, body, 0600); err != nil {
			t.Error(err)
		}
	})
}

func writeSchemaReviewTestJSON(t *testing.T, path string, value any) {
	t.Helper()
	body, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, body, 0600); err != nil {
		t.Fatal(err)
	}
}
