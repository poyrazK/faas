package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path"
	"path/filepath"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	postgresSchemaHandoffReceiptFile = "handoff.json"
	postgresSchemaHandoffApproved    = "approved-snapshots"
	postgresSchemaHandoffCandidate   = "candidate"
	maxPostgresSchemaHandoffBytes    = 32 << 10
)

type postgresSchemaHandoffRef struct {
	Directory string `json:"directory,omitempty"`
	SHA256    string `json:"sha256"`
}

type postgresSchemaHandoffReceipt struct {
	SchemaVersion           int               `json:"schema_version"`
	ProjectID               string            `json:"project_id"`
	EnvironmentID           string            `json:"environment_id"`
	ApprovedManifestSHA256  string            `json:"approved_manifest_sha256"`
	CandidateManifestSHA256 string            `json:"candidate_manifest_sha256"`
	Files                   map[string]string `json:"files"`
}

func postgresSchemaFileSHA256(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

func (result postgresSchemaVerification) exportHandoff(output string) postgresSchemaVerification {
	directory, err := resolvePostgresSchemaBundleDirectory(output)
	if err != nil {
		return result.blocked("handoff_directory_unavailable", err.Error())
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	var checksum string
	err = publishPostgresSchemaBundle(ctx, directory, func(dir *os.Root) ([]string, error) {
		created, digest, err := result.writeHandoff(ctx, dir)
		checksum = digest
		return created, err
	})
	if errors.Is(err, os.ErrExist) {
		return result.blocked("handoff_directory_unavailable", "Choose a new directory for the private schema handoff.")
	}
	if err != nil {
		return result.blocked("handoff_write_failed", "Could not save the complete private schema handoff. Check the output directory and retry.")
	}
	result.Handoff = &postgresSchemaHandoffRef{Directory: directory, SHA256: checksum}
	return result
}

func (result postgresSchemaVerification) writeHandoff(ctx context.Context, dir *os.Root) ([]string, string, error) {
	receipt := postgresSchemaHandoffReceipt{
		SchemaVersion: 1, ProjectID: result.ProjectID, EnvironmentID: result.EnvironmentID,
		ApprovedManifestSHA256: result.ApprovedManifestSHA256, CandidateManifestSHA256: result.CandidateManifestSHA256,
		Files: make(map[string]string, 2*len(result.snapshots)+2),
	}
	candidateSnapshots := path.Join(postgresSchemaHandoffCandidate, postgresSchemaCandidateSnaps)
	created := make([]string, 0, 2*len(result.snapshots)+6)
	for _, name := range []string{postgresSchemaHandoffApproved, postgresSchemaHandoffCandidate, candidateSnapshots} {
		local := filepath.FromSlash(name)
		if err := dir.Mkdir(local, 0700); err != nil {
			return created, "", err
		}
		created = append(created, local)
	}
	write := func(name string, value any, limit int) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		body, err := marshalPostgresSchemaBundleFile(name, value, limit)
		if err != nil {
			return err
		}
		local := filepath.FromSlash(name)
		if err := linkPrivateReceiptAt(dir, local, body); err != nil {
			return err
		}
		created = append(created, local)
		receipt.Files[name] = postgresSchemaFileSHA256(body)
		return nil
	}
	for i, snapshot := range result.snapshots {
		name := snapshot.Target.DatabaseID + ".json"
		if err := write(path.Join(candidateSnapshots, name), snapshot, maxPostgresSchemaBaselineBytes); err != nil {
			return created, "", err
		}
		if err := write(path.Join(postgresSchemaHandoffApproved, name), result.approved[i], maxPostgresSchemaBaselineBytes); err != nil {
			return created, "", err
		}
	}
	if err := write(path.Join(postgresSchemaHandoffCandidate, postgresSchemaCandidateManifest), result.manifest, api.MaxPromotionPostgresSchemaManifestBytes); err != nil {
		return created, "", err
	}
	if err := write(path.Join(postgresSchemaHandoffCandidate, postgresSchemaCandidateReview), result.handoffCandidateReview(), maxPostgresSchemaReviewBytes); err != nil {
		return created, "", err
	}
	for _, name := range []string{postgresSchemaHandoffApproved, candidateSnapshots, postgresSchemaHandoffCandidate} {
		child, err := dir.OpenRoot(filepath.FromSlash(name))
		if err != nil {
			return created, "", err
		}
		err = syncPrivateReceiptDirectory(child)
		_ = child.Close()
		if err != nil {
			return created, "", err
		}
	}
	if err := syncPrivateReceiptDirectory(dir); err != nil {
		return created, "", err
	}
	// Publish the receipt after all evidence can be read from its final paths.
	if err := write(postgresSchemaHandoffReceiptFile, receipt, maxPostgresSchemaHandoffBytes); err != nil {
		return created, "", err
	}
	return created, receipt.Files[postgresSchemaHandoffReceiptFile], syncPrivateReceiptDirectory(dir)
}

func (result postgresSchemaVerification) handoffCandidateReview() postgresSchemaManifestCheck {
	record := postgresSchemaManifestCheck{
		SchemaVersion: 1, Status: "drift", ProjectID: result.ProjectID, EnvironmentID: result.EnvironmentID,
		ManifestSHA256: result.ApprovedManifestSHA256,
		Databases:      make([]postgresSchemaManifestEntry, 0, len(result.Databases)),
		Candidate: &postgresSchemaCandidate{
			Status: "review_required", ApprovedManifestSHA256: result.ApprovedManifestSHA256,
			CandidateManifestSHA256: result.CandidateManifestSHA256, AffectedDatabaseIDs: result.AffectedDatabaseIDs,
		},
	}
	for _, database := range result.Databases {
		record.Databases = append(record.Databases, postgresSchemaManifestEntry{
			DatabaseID: database.DatabaseID, Status: database.Status, Changes: database.Changes,
		})
	}
	return record
}

func verifyPostgresSchemaHandoff(directory, approvedPath, expected string) postgresSchemaVerification {
	result := newPostgresSchemaVerification()
	if !validPostgresSchemaReviewFingerprint(expected) {
		return result.blocked("handoff_fingerprint_invalid", "Supply the handoff checksum from the trusted review output.")
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return result.blocked("handoff_unavailable", "Retrieve the private schema handoff directory.")
	}
	defer func() { _ = root.Close() }()
	body, err := readCustomerOperationSourceFile(root, postgresSchemaHandoffReceiptFile, maxPostgresSchemaHandoffBytes)
	if errors.Is(err, os.ErrNotExist) {
		return result.blocked("handoff_unavailable", "Retrieve the handoff receipt from the private review directory.")
	}
	if err != nil {
		return result.blocked("handoff_invalid", "Use a bounded, regular handoff.json from schema review.")
	}
	receipt, problem := decodePostgresSchemaHandoffReceipt(body, expected)
	if problem != nil {
		return result.blocked(problem.code, problem.detail)
	}
	approved, err := readPromotionPostgresSchemaManifest(approvedPath)
	if err != nil {
		return result.blocked("approved_manifest_invalid", "Supply the current approved version 1 schema manifest.")
	}
	result.ProjectID, result.EnvironmentID = approved.ProjectID, approved.EnvironmentID
	result.ApprovedManifestSHA256 = approved.Fingerprint()
	result.ReviewedApprovedManifestSHA256, result.CandidateManifestSHA256 = receipt.ApprovedManifestSHA256, receipt.CandidateManifestSHA256
	if result.ApprovedManifestSHA256 != receipt.ApprovedManifestSHA256 {
		return result.blocked("approved_baseline_changed", "The current approved manifest differs from the baseline used for the handoff.")
	}
	if receipt.ProjectID != approved.ProjectID || receipt.EnvironmentID != approved.EnvironmentID || !receipt.covers(*approved) {
		return result.blocked("handoff_invalid", "The handoff receipt must identify the destination and cover its entire evidence set.")
	}
	evidence := postgresSchemaHandoffEvidence{root: root, files: receipt.Files}
	result = result.verify(*approved, &receipt.CandidateManifestSHA256, evidence.sources(*approved))
	if evidence.problem != nil {
		return result.blocked(evidence.problem.code, evidence.problem.detail)
	}
	if result.Status != "blocked" {
		result.Handoff = &postgresSchemaHandoffRef{SHA256: expected}
	}
	return result
}

func decodePostgresSchemaHandoffReceipt(body []byte, expected string) (postgresSchemaHandoffReceipt, *postgresSchemaProblem) {
	var receipt postgresSchemaHandoffReceipt
	if postgresSchemaFileSHA256(body) != expected {
		return receipt, &postgresSchemaProblem{code: "handoff_fingerprint_mismatch", detail: "The handoff receipt differs from the checksum supplied by the trusted review job."}
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	var trailing any
	if decoder.Decode(&receipt) != nil || decoder.Decode(&trailing) != io.EOF || receipt.SchemaVersion != 1 ||
		!validPostgresSchemaReviewFingerprint(receipt.ApprovedManifestSHA256) || !validPostgresSchemaReviewFingerprint(receipt.CandidateManifestSHA256) {
		return receipt, &postgresSchemaProblem{code: "handoff_invalid", detail: "Use a version 1 handoff receipt from schema review."}
	}
	return receipt, nil
}

func (receipt postgresSchemaHandoffReceipt) covers(approved api.ProjectPromotionPostgresSchemaManifest) bool {
	if len(receipt.Files) != len(approved.Databases)*2+2 ||
		!validPostgresSchemaReviewFingerprint(receipt.Files[path.Join(postgresSchemaHandoffCandidate, postgresSchemaCandidateManifest)]) ||
		!validPostgresSchemaReviewFingerprint(receipt.Files[path.Join(postgresSchemaHandoffCandidate, postgresSchemaCandidateReview)]) {
		return false
	}
	for _, database := range approved.Databases {
		name := database.DatabaseID + ".json"
		if !validPostgresSchemaReviewFingerprint(receipt.Files[path.Join(postgresSchemaHandoffApproved, name)]) ||
			!validPostgresSchemaReviewFingerprint(receipt.Files[path.Join(postgresSchemaHandoffCandidate, postgresSchemaCandidateSnaps, name)]) {
			return false
		}
	}
	return true
}

type postgresSchemaHandoffEvidence struct {
	root    *os.Root
	files   map[string]string
	problem *postgresSchemaProblem
}

func (evidence *postgresSchemaHandoffEvidence) sources(approved api.ProjectPromotionPostgresSchemaManifest) postgresSchemaReviewSources {
	approvedPaths := postgresSchemaHandoffSnapshotPaths(approved, postgresSchemaHandoffApproved)
	readSnapshot := func(name string) (postgresSchemaSnapshot, error) {
		body, err := evidence.read(name, maxPostgresSchemaBaselineBytes)
		if err != nil {
			return postgresSchemaSnapshot{}, err
		}
		snapshot, err := decodePostgresSchemaSnapshot(string(body))
		if err != nil || path.Base(name) != snapshot.Target.DatabaseID+".json" {
			return postgresSchemaSnapshot{}, errors.New("invalid handoff snapshot identity")
		}
		return snapshot, nil
	}
	return postgresSchemaReviewSources{
		approvedPaths: approvedPaths, readApprovedSnapshot: readSnapshot,
		readCandidateFile: func(name string, limit int64) ([]byte, error) {
			return evidence.read(path.Join(postgresSchemaHandoffCandidate, name), limit)
		},
		readCandidateSnapshots: func(manifest api.ProjectPromotionPostgresSchemaManifest) ([]postgresSchemaSnapshot, *postgresSchemaProblem) {
			paths := postgresSchemaHandoffSnapshotPaths(manifest, path.Join(postgresSchemaHandoffCandidate, postgresSchemaCandidateSnaps))
			return readManifestSchemaSnapshots(manifest, paths, readSnapshot)
		},
	}
}

func postgresSchemaHandoffSnapshotPaths(manifest api.ProjectPromotionPostgresSchemaManifest, directory string) []string {
	paths := make([]string, 0, len(manifest.Databases))
	for _, database := range manifest.Databases {
		paths = append(paths, path.Join(directory, database.DatabaseID+".json"))
	}
	return paths
}

func (evidence *postgresSchemaHandoffEvidence) read(name string, limit int64) ([]byte, error) {
	// Review parses the bytes that were hashed rather than reopening an authenticated path.
	body, err := readCustomerOperationSourceFile(evidence.root, filepath.FromSlash(name), limit)
	if errors.Is(err, os.ErrNotExist) {
		evidence.problem = &postgresSchemaProblem{code: "handoff_unavailable", detail: fmt.Sprintf("Retrieve the missing handoff evidence %q.", name)}
		return nil, err
	}
	if err != nil || postgresSchemaFileSHA256(body) != evidence.files[name] {
		evidence.problem = &postgresSchemaProblem{code: "handoff_file_mismatch", detail: fmt.Sprintf("Handoff evidence %q differs from the pinned receipt.", name)}
		return nil, errors.New("handoff evidence does not match its receipt")
	}
	return body, nil
}
