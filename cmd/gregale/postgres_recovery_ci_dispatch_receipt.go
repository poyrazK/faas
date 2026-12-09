package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

const maxRecoveryCIDispatchReceipt = 8 << 10

type postgresRecoveryCIDispatchReceipt struct {
	SchemaVersion       int    `json:"schema_version"`
	BindingID           string `json:"binding_id"`
	Repository          string `json:"repository"`
	RepositoryID        string `json:"repository_id"`
	Workflow            string `json:"workflow"`
	ReviewedCommitSHA   string `json:"reviewed_commit_sha"`
	RunID               string `json:"run_id"`
	RunAttempt          string `json:"run_attempt,omitempty"`
	ReleaseRecordSHA256 string `json:"release_record_sha256"`
}

func recoveryCIReleaseRecordDigest(record postgresRecoveryReleaseRecord) string {
	// Hash the validated fields in their canonical struct order, independent of
	// insignificant changes to the release record's JSON formatting.
	body, _ := json.Marshal(record)
	return fmt.Sprintf("%x", sha256.Sum256(body))
}

func readRecoveryCIDispatchReceipt(path string, record postgresRecoveryReleaseRecord) (postgresRecoveryCIDispatchReceipt, error) {
	var receipt postgresRecoveryCIDispatchReceipt
	invalid := recoveryCIReportProblem(http.StatusBadRequest, "invalid_recovery_ci_dispatch_receipt",
		"Provide a version 1 dispatch receipt from recovery-ci dispatch --receipt-out.", "Choose a readable receipt file from the submitted run.")
	data, err := readHostingSetupFile(path, maxRecoveryCIDispatchReceipt)
	if err != nil {
		return receipt, invalid
	}
	decoder := json.NewDecoder(strings.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&receipt) != nil || decoder.Decode(new(any)) != io.EOF ||
		receipt.SchemaVersion != 1 || !validPostgresRestoreDrillRunID(receipt.BindingID) ||
		!validRecoveryCIReportRepo(receipt.Repository) || !validRecoveryCIGitHubNumber(receipt.RepositoryID) ||
		receipt.Workflow == "" || recoveryCIWorkflowPath(receipt.Workflow) != receipt.Workflow ||
		!validGitOpsPlanCommit(receipt.ReviewedCommitSHA) || !validRecoveryCIGitHubNumber(receipt.RunID) ||
		(receipt.RunAttempt != "" && !validRecoveryCIGitHubNumber(receipt.RunAttempt)) ||
		!validGitOpsPlanCommitHash(receipt.ReleaseRecordSHA256) {
		return receipt, invalid
	}
	if receipt.ReviewedCommitSHA != record.ReviewedCommitSHA || receipt.ReleaseRecordSHA256 != recoveryCIReleaseRecordDigest(record) {
		return receipt, recoveryCIReportProblem(http.StatusConflict, "recovery_ci_dispatch_receipt_record_mismatch",
			"The dispatch receipt belongs to a different release record.", "Use the saved release record from the original dispatch.")
	}
	return receipt, nil
}

type recoveryCIDispatchReceiptFile struct {
	output string
	temp   *os.File
	saved  envPullFile
	value  postgresRecoveryCIDispatchReceipt
}

func prepareRecoveryCIDispatchReceipt(path string) (*recoveryCIDispatchReceiptFile, error) {
	unavailable := recoveryCIReportProblem(http.StatusBadRequest, "recovery_ci_dispatch_receipt_unavailable",
		"The dispatch receipt destination could not be prepared.", "Use --receipt-out with a new filename in a writable directory.")
	if path == "" {
		return nil, unavailable
	}
	output, err := filepath.Abs(path)
	if err != nil {
		return nil, unavailable
	}
	if _, err := os.Lstat(output); !errors.Is(err, os.ErrNotExist) {
		return nil, unavailable
	}
	temp, err := os.CreateTemp(filepath.Dir(output), ".gregale-recovery-receipt-*.tmp")
	if err != nil {
		return nil, unavailable
	}
	return &recoveryCIDispatchReceiptFile{output: output, temp: temp}, nil
}

func (f *recoveryCIDispatchReceiptFile) cleanup() {
	_ = f.temp.Close()
	_ = os.Remove(f.temp.Name())
}

func (f *recoveryCIDispatchReceiptFile) publish(r postgresRecoveryCIDispatchResult, record postgresRecoveryReleaseRecord) error {
	f.value = postgresRecoveryCIDispatchReceipt{
		SchemaVersion: 1, BindingID: r.BindingID, Repository: r.Repository, RepositoryID: r.repositoryID,
		Workflow: r.Workflow, ReviewedCommitSHA: r.ReviewedCommitSHA, RunID: r.RunID,
		ReleaseRecordSHA256: recoveryCIReleaseRecordDigest(record),
	}
	body, err := json.MarshalIndent(f.value, "", "  ")
	if err != nil {
		return err
	}
	body = append(body, '\n')
	if _, err := f.temp.Write(body); err != nil {
		return err
	}
	if err := f.temp.Sync(); err != nil {
		return err
	}
	info, err := f.temp.Stat()
	if err != nil {
		return err
	}
	if err := f.temp.Close(); err != nil {
		return err
	}
	if err := os.Link(f.temp.Name(), f.output); err != nil {
		return err
	}
	_ = os.Remove(f.temp.Name())
	f.saved = envPullFile{path: f.output, info: info, data: body}
	return nil
}

func (f *recoveryCIDispatchReceiptFile) pinAttempt(attempt string) error {
	current, err := os.Lstat(f.output)
	if err != nil || !sameEnvPullFile(current, f.saved.info) {
		return errors.New("dispatch receipt changed before the run attempt could be saved")
	}
	f.value.RunAttempt = attempt
	body, err := json.MarshalIndent(f.value, "", "  ")
	if err != nil {
		return err
	}
	staged, err := stageEnvPullFile(f.saved, append(body, '\n'))
	if err != nil {
		return err
	}
	defer staged.cleanup()
	return staged.commit(context.Background())
}
