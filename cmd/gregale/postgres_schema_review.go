package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
)

type postgresSchemaReviewResult struct {
	SchemaVersion                  int                            `json:"schema_version"`
	Status                         string                         `json:"status"`
	Code                           string                         `json:"code"`
	Detail                         string                         `json:"detail"`
	ProjectID                      string                         `json:"project_id,omitempty"`
	EnvironmentID                  string                         `json:"environment_id,omitempty"`
	ApprovedManifestSHA256         string                         `json:"approved_manifest_sha256,omitempty"`
	ReviewedApprovedManifestSHA256 string                         `json:"reviewed_approved_manifest_sha256,omitempty"`
	CandidateManifestSHA256        string                         `json:"candidate_manifest_sha256,omitempty"`
	ProposedManifestSHA256         string                         `json:"proposed_manifest_sha256,omitempty"`
	AffectedDatabaseIDs            []string                       `json:"affected_database_ids"`
	Databases                      []postgresSchemaReviewDatabase `json:"databases"`
	Handoff                        *postgresSchemaHandoffRef      `json:"handoff,omitempty"`
}

type postgresSchemaReviewDatabase struct {
	DatabaseID string                         `json:"database_id"`
	Status     string                         `json:"status"`
	Changes    []postgresSchemaManifestChange `json:"changes"`
}

type postgresSchemaVerification struct {
	postgresSchemaReviewResult
	manifest  *api.ProjectPromotionPostgresSchemaManifest
	approved  []postgresSchemaSnapshot
	snapshots []postgresSchemaSnapshot
}

type postgresSchemaReviewSources struct {
	approvedPaths          []string
	readApprovedSnapshot   func(string) (postgresSchemaSnapshot, error)
	readCandidateFile      func(string, int64) ([]byte, error)
	readCandidateSnapshots func(api.ProjectPromotionPostgresSchemaManifest) ([]postgresSchemaSnapshot, *postgresSchemaProblem)
}

func cmdPostgresSchemaReview(args []string) int {
	fs := newFlagSet("postgres schema review", flag.ContinueOnError)
	manifestPath := fs.String("manifest", "", "current approved PostgreSQL schema manifest")
	expected := fs.String("expected-candidate-sha256", "", "candidate manifest fingerprint recorded at generation")
	proposed := fs.String("proposed-manifest", "", "proposed manifest to verify against the pinned candidate")
	handoffOut := fs.String("handoff-out", "", "new directory for the verified private review handoff")
	handoff := fs.String("handoff", "", "private review handoff directory")
	handoffPin := fs.String("expected-handoff-sha256", "", "checksum of handoff.json supplied by the trusted reviewer")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	fromHandoff := flagWasSet(fs, "handoff") || flagWasSet(fs, "expected-handoff-sha256")
	if *manifestPath == "" || (!fromHandoff && fs.NArg() < 2) {
		PrintUsage(os.Stderr, "usage: gregale postgres schema review CANDIDATE_DIR --manifest FILE APPROVED_SNAPSHOT... [--expected-candidate-sha256 SHA256] [--proposed-manifest FILE] [--handoff-out DIR] [--json]", "postgres")
		return 1
	}
	var pin *string
	if flagWasSet(fs, "expected-candidate-sha256") {
		pin = expected
	}
	checkProposal := flagWasSet(fs, "proposed-manifest")
	if fromHandoff && (*handoff == "" || !flagWasSet(fs, "expected-handoff-sha256") || fs.NArg() != 0 || pin != nil || flagWasSet(fs, "handoff-out")) {
		PrintUsage(os.Stderr, "usage: gregale postgres schema review --handoff DIR --expected-handoff-sha256 SHA256 --manifest FILE [--proposed-manifest FILE] [--json]", "postgres")
		return 1
	}
	if checkProposal && pin == nil && !fromHandoff {
		PrintUsage(os.Stderr, "--proposed-manifest requires --expected-candidate-sha256", "postgres")
		return 1
	}
	var result postgresSchemaVerification
	if fromHandoff {
		result = verifyPostgresSchemaHandoff(*handoff, *manifestPath, *handoffPin)
	} else {
		result = verifyPostgresSchemaCandidate(fs.Arg(0), *manifestPath, fs.Args()[1:], pin)
	}
	if checkProposal && result.Status == "ready_for_review" {
		result = result.verifyProposal(*proposed)
	}
	if flagWasSet(fs, "handoff-out") && result.Status != "blocked" {
		result = result.exportHandoff(*handoffOut)
	}
	return result.render()
}

func (result postgresSchemaVerification) verifyProposal(path string) postgresSchemaVerification {
	proposed, err := readPromotionPostgresSchemaManifest(path)
	if err != nil {
		return result.blocked("proposed_manifest_invalid", "Supply a complete version 1 PostgreSQL schema manifest from the proposed commit.")
	}
	result.ProposedManifestSHA256 = proposed.Fingerprint()
	if result.ProposedManifestSHA256 != result.CandidateManifestSHA256 {
		return result.blocked("proposed_manifest_mismatch", "The proposed manifest differs from the verified candidate. Use the digest manifest produced by adoption.")
	}
	result.Status, result.Code = "proposal_verified", "schema_proposal_verified"
	result.Detail = "The proposed manifest matches the pinned candidate and its verified schema changes."
	return result
}

func verifyPostgresSchemaCandidate(directory, approvedPath string, approvedPaths []string, expected *string) postgresSchemaVerification {
	result := newPostgresSchemaVerification()
	if expected != nil && !validPostgresSchemaReviewFingerprint(*expected) {
		return result.blocked("candidate_fingerprint_invalid", "Use a 64-character lowercase SHA-256 fingerprint from candidate generation.")
	}
	approved, err := readPromotionPostgresSchemaManifest(approvedPath)
	if err != nil {
		return result.blocked("approved_manifest_invalid", "Supply the current approved version 1 schema manifest.")
	}
	result.ProjectID, result.EnvironmentID = approved.ProjectID, approved.EnvironmentID
	result.ApprovedManifestSHA256 = approved.Fingerprint()
	bundle, err := os.OpenRoot(directory)
	if err != nil {
		return result.blocked("candidate_directory_unavailable", "Open the directory containing the generated candidate bundle.")
	}
	defer func() { _ = bundle.Close() }()
	return result.verify(*approved, expected, postgresSchemaReviewSources{
		approvedPaths: approvedPaths, readApprovedSnapshot: readPostgresSchemaSnapshot,
		readCandidateFile: func(name string, limit int64) ([]byte, error) {
			return readCustomerOperationSourceFile(bundle, name, limit)
		},
		readCandidateSnapshots: func(manifest api.ProjectPromotionPostgresSchemaManifest) ([]postgresSchemaSnapshot, *postgresSchemaProblem) {
			return readPostgresSchemaCandidateSnapshots(bundle, manifest)
		},
	})
}

func newPostgresSchemaVerification() postgresSchemaVerification {
	return postgresSchemaVerification{postgresSchemaReviewResult: postgresSchemaReviewResult{
		SchemaVersion: 1, AffectedDatabaseIDs: []string{}, Databases: []postgresSchemaReviewDatabase{},
	}}
}

func (result postgresSchemaVerification) verify(approved api.ProjectPromotionPostgresSchemaManifest, expected *string, source postgresSchemaReviewSources) postgresSchemaVerification {
	body, err := source.readCandidateFile(postgresSchemaCandidateManifest, api.MaxPromotionPostgresSchemaManifestBytes)
	if err != nil {
		return result.blocked("candidate_manifest_invalid", "The candidate directory requires a complete version 1 manifest.")
	}
	candidate, err := decodePromotionPostgresSchemaManifest(string(body))
	if err != nil {
		return result.blocked("candidate_manifest_invalid", "The candidate directory requires a complete version 1 manifest.")
	}
	result.CandidateManifestSHA256 = candidate.Fingerprint()
	if expected != nil && result.CandidateManifestSHA256 != *expected {
		return result.blocked("candidate_fingerprint_mismatch", "The candidate manifest differs from the fingerprint supplied for this review.")
	}
	record, err := readPostgresSchemaCandidateReview(source.readCandidateFile)
	if err != nil || record.Candidate.CandidateManifestSHA256 != result.CandidateManifestSHA256 ||
		record.ProjectID != candidate.ProjectID || record.EnvironmentID != candidate.EnvironmentID {
		return result.blocked("candidate_review_mismatch", "The saved review must identify the candidate manifest and its destination.")
	}
	result.ReviewedApprovedManifestSHA256 = record.ManifestSHA256
	if result.ApprovedManifestSHA256 != record.ManifestSHA256 {
		return result.blocked("approved_baseline_changed", "The current approved manifest differs from the baseline used to generate the candidate.")
	}
	if approved.ProjectID != candidate.ProjectID || approved.EnvironmentID != candidate.EnvironmentID {
		return result.blocked("candidate_target_mismatch", "The candidate and approved manifest must identify the same destination.")
	}
	if !samePostgresSchemaReviewInventory(approved.Databases, candidate.Databases) {
		return result.blocked("candidate_inventory_mismatch", "The candidate and approved manifest must cover the same database IDs.")
	}

	before, problem := readManifestSchemaSnapshots(approved, source.approvedPaths, source.readApprovedSnapshot)
	if problem != nil {
		return result.blocked("approved_snapshot_mismatch", problem.detail)
	}
	after, problem := source.readCandidateSnapshots(*candidate)
	if problem != nil {
		return result.blocked("candidate_snapshot_mismatch", problem.detail)
	}
	result = result.verifyChanges(record, before, after)
	if result.Status == "ready_for_review" {
		result.manifest, result.approved, result.snapshots = candidate, before, after
	}
	return result
}

func validPostgresSchemaReviewFingerprint(value string) bool {
	raw, err := hex.DecodeString(value)
	return err == nil && len(raw) == sha256.Size && hex.EncodeToString(raw) == value
}

func samePostgresSchemaReviewInventory(approved, candidate []api.ProjectPromotionPostgresSchemaBaseline) bool {
	if len(approved) != len(candidate) {
		return false
	}
	expected := make(map[string]bool, len(approved))
	for _, database := range approved {
		expected[database.DatabaseID] = true
	}
	for _, database := range candidate {
		if !expected[database.DatabaseID] {
			return false
		}
	}
	return true
}

func readPostgresSchemaCandidateReview(readFile func(string, int64) ([]byte, error)) (postgresSchemaManifestCheck, error) {
	var review postgresSchemaManifestCheck
	body, err := readFile(postgresSchemaCandidateReview, maxPostgresSchemaReviewBytes)
	if err != nil {
		return review, err
	}
	if json.Unmarshal(body, &review) != nil || review.SchemaVersion != 1 || review.Status != "drift" ||
		review.Candidate == nil || review.Candidate.Status != "review_required" ||
		!validPostgresSchemaReviewFingerprint(review.ManifestSHA256) || review.ManifestSHA256 != review.Candidate.ApprovedManifestSHA256 {
		return review, errors.New("invalid saved PostgreSQL candidate review")
	}
	return review, nil
}

func readPostgresSchemaCandidateSnapshots(bundle *os.Root, manifest api.ProjectPromotionPostgresSchemaManifest) ([]postgresSchemaSnapshot, *postgresSchemaProblem) {
	inventoryProblem := &postgresSchemaProblem{detail: "The candidate snapshots directory must contain exactly one snapshot for each candidate database."}
	info, err := bundle.Lstat(postgresSchemaCandidateSnaps)
	if err != nil || !info.IsDir() {
		return nil, inventoryProblem
	}
	dir, err := bundle.OpenRoot(postgresSchemaCandidateSnaps)
	if err != nil {
		return nil, inventoryProblem
	}
	defer func() { _ = dir.Close() }()
	directory, err := dir.Open(".")
	if err != nil {
		return nil, inventoryProblem
	}
	defer func() { _ = directory.Close() }()
	opened, err := directory.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return nil, inventoryProblem
	}
	entries, err := directory.ReadDir(len(manifest.Databases) + 1)
	if (err != nil && !errors.Is(err, io.EOF)) || len(entries) != len(manifest.Databases) {
		return nil, inventoryProblem
	}
	paths := make([]string, 0, len(manifest.Databases))
	for _, database := range manifest.Databases {
		paths = append(paths, database.DatabaseID+".json")
	}
	return readManifestSchemaSnapshots(manifest, paths, func(name string) (postgresSchemaSnapshot, error) {
		data, err := readCustomerOperationSourceFile(dir, name, maxPostgresSchemaBaselineBytes)
		if err != nil {
			return postgresSchemaSnapshot{}, err
		}
		snapshot, err := decodePostgresSchemaSnapshot(string(data))
		if err != nil || name != snapshot.Target.DatabaseID+".json" {
			return postgresSchemaSnapshot{}, errors.New("invalid candidate snapshot identity")
		}
		return snapshot, nil
	})
}

func (result postgresSchemaVerification) verifyChanges(record postgresSchemaManifestCheck, before, after []postgresSchemaSnapshot) postgresSchemaVerification {
	recordedRows := make(map[string]postgresSchemaManifestEntry, len(record.Databases))
	for _, row := range record.Databases {
		recordedRows[row.DatabaseID] = row
	}
	if len(record.Databases) != len(after) || len(recordedRows) != len(after) {
		return result.blocked("candidate_review_mismatch", "The saved review must include one change summary per candidate database.")
	}
	rows := make([]postgresSchemaReviewDatabase, 0, len(after))
	affected := make([]string, 0, len(after))
	for i, snapshot := range after {
		if before[i].Target != snapshot.Target {
			return result.blocked("candidate_snapshot_mismatch", fmt.Sprintf("Candidate snapshot for %s differs from the approved app, database, or environment identity.", snapshot.Target.DatabaseID))
		}
		row := postgresSchemaReviewDatabase{
			DatabaseID: snapshot.Target.DatabaseID, Status: "match",
			Changes: summarizePostgresSchemaChanges(before[i].Objects, snapshot.Objects),
		}
		if len(row.Changes) > 0 {
			row.Status = "drift"
			affected = append(affected, row.DatabaseID)
		}
		recorded, exists := recordedRows[row.DatabaseID]
		if !exists || recorded.Status != row.Status || !slices.Equal(recorded.Changes, row.Changes) {
			return result.blocked("candidate_review_mismatch", fmt.Sprintf("The saved change summary for database %s differs from the verified snapshots.", row.DatabaseID))
		}
		rows = append(rows, row)
	}
	recordedAffected := slices.Clone(record.Candidate.AffectedDatabaseIDs)
	slices.Sort(recordedAffected)
	if len(affected) == 0 || !slices.Equal(recordedAffected, affected) {
		return result.blocked("candidate_review_mismatch", "The saved affected database list differs from the verified changes.")
	}
	result.Status, result.Code = "ready_for_review", "schema_candidate_verified"
	result.Detail = "The candidate and approved snapshots match their manifests. Review the verified changes before adopting the candidate."
	result.Databases, result.AffectedDatabaseIDs = rows, affected
	return result
}

func (result postgresSchemaVerification) blocked(code, detail string) postgresSchemaVerification {
	result.Status, result.Code, result.Detail = "blocked", code, detail
	return result
}

func (result postgresSchemaReviewResult) render() int {
	exit := 0
	if result.Status == "blocked" {
		exit = 2
	}
	if jsonOutput {
		if err := writeJSON(result); err != nil {
			return printErr("Could not write schema review", err)
		}
		return exit
	}
	_, _ = fmt.Fprintf(osStdout, "PostgreSQL schema review %s (%s)\n%s\n", result.Status, result.Code, result.Detail)
	if result.ApprovedManifestSHA256 != "" {
		_, _ = fmt.Fprintf(osStdout, "Approved manifest fingerprint %s\n", result.ApprovedManifestSHA256)
	}
	if result.CandidateManifestSHA256 != "" {
		_, _ = fmt.Fprintf(osStdout, "Candidate manifest fingerprint %s\n", result.CandidateManifestSHA256)
	}
	if result.ProposedManifestSHA256 != "" {
		_, _ = fmt.Fprintf(osStdout, "Proposed manifest fingerprint %s\n", result.ProposedManifestSHA256)
	}
	if result.Handoff != nil {
		if result.Handoff.Directory != "" {
			_, _ = fmt.Fprintf(osStdout, "Private schema handoff %q\n", filepath.Join(result.Handoff.Directory, postgresSchemaHandoffReceiptFile))
		}
		_, _ = fmt.Fprintf(osStdout, "Handoff checksum %s\n", result.Handoff.SHA256)
	}
	for _, database := range result.Databases {
		_, _ = fmt.Fprintf(osStdout, "\n%s %s\n", database.DatabaseID, database.Status)
		for _, change := range database.Changes {
			_, _ = fmt.Fprintf(osStdout, "  %s %s %q", change.Action, change.Kind, change.Relation)
			if change.Name != "" {
				_, _ = fmt.Fprintf(osStdout, " %q", change.Name)
			}
			_, _ = fmt.Fprintln(osStdout)
		}
	}
	return exit
}
