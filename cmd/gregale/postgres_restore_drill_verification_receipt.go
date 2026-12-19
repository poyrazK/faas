package main

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/operations"
)

const maxRestoreDrillVerificationReceiptBytes = 64 << 10

func readVerifiedRestoreDrillReceipt(path string) (restoreDrillVerifyReceipt, error) {
	raw, err := readHostingSetupFile(path, maxRestoreDrillVerificationReceiptBytes)
	if err != nil {
		return restoreDrillVerifyReceipt{}, invalidRestoreDrillVerificationReceipt("Use a readable regular receipt file saved by schedule verify --receipt-out.")
	}
	receipt, err := decodeRestoreDrillVerificationReceipt([]byte(raw))
	if err != nil {
		return receipt, err
	}
	return receipt, receipt.validatePassing()
}

func decodeRestoreDrillVerificationReceipt(raw []byte) (restoreDrillVerifyReceipt, error) {
	var receipt restoreDrillVerifyReceipt
	data, err := operations.CanonicalJSON(raw)
	if err != nil || json.Unmarshal(data, &receipt) != nil || receipt.SchemaVersion != 1 {
		return receipt, invalidRestoreDrillVerificationReceipt("Provide a single version 1 schedule verification receipt.")
	}
	if !validPostgresRestoreDrillRunID(receipt.SourceDatabaseID) || !validPostgresRestoreDrillRunID(receipt.ScheduleRevision) {
		return receipt, invalidRestoreDrillVerificationReceipt("The database and reviewed revision must have canonical UUIDs.")
	}
	return receipt, nil
}

func (receipt restoreDrillVerifyReceipt) validatePassing() error {
	evidence := receipt.Evidence
	if !validPostgresRestoreDrillRunID(receipt.RunID) || !receipt.Passed || receipt.Status != "passed" || receipt.ReceiptWriteFailed ||
		!verificationReceiptMatchesRun(receipt, receipt.Run) || !restoreDrillCleanupConfirmed(*receipt.Run) ||
		evidence == nil || !evidence.Passed || evidence.Status != "passed" || !evidence.RequireScheduledChecks ||
		!strings.EqualFold(evidence.SourceDatabaseID, receipt.SourceDatabaseID) ||
		evidence.ScheduleRevision != receipt.ScheduleRevision || evidence.ExpectedScheduleRevision != receipt.ScheduleRevision ||
		evidence.ObservedScheduleRevision == nil || *evidence.ObservedScheduleRevision != receipt.ScheduleRevision ||
		!verificationReceiptMatchesRun(receipt, evidence.LatestAttempt) {
		return invalidRestoreDrillVerificationReceipt("Use a completed receipt with confirmed copy cleanup and passing row evidence for the reviewed revision and run.")
	}
	return nil
}

func verificationReceiptMatchesRun(receipt restoreDrillVerifyReceipt, run *api.ManagedPostgresRestoreDrillRun) bool {
	return run != nil && run.RunID == receipt.RunID && strings.EqualFold(run.SourceDatabaseID, receipt.SourceDatabaseID) &&
		run.ScheduleRevision == receipt.ScheduleRevision && run.Status == "passed" &&
		len(run.CheckResults) > 0 && run.RestoreDrillRowChecksConsistent()
}

func (r restoreDrillVerifyReceipt) checkOrganization(org string) error {
	if r.Organization != org {
		return restoreDrillVerificationReceiptTargetMismatch("Select the same organization or personal context used to verify the schedule.")
	}
	return nil
}

func (r restoreDrillVerifyReceipt) checkDatabase(id string) (string, error) {
	target, err := uuid.Parse(id)
	if err != nil || target.String() != r.SourceDatabaseID {
		return "", restoreDrillVerificationReceiptTargetMismatch("The selected database does not match the database in the verification receipt.")
	}
	return target.String(), nil
}

func invalidRestoreDrillVerificationReceipt(detail string) error {
	return &api.APIError{Problem: *api.NewProblem(http.StatusBadRequest, "restore_drill_verification_receipt_invalid",
		"Invalid restore drill verification receipt", detail)}
}

func restoreDrillVerificationReceiptTargetMismatch(detail string) error {
	return &api.APIError{Problem: *api.NewProblem(http.StatusBadRequest, "restore_drill_verification_receipt_target_mismatch",
		"Restore drill verification receipt target mismatch", detail)}
}
