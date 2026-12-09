package main

import (
	"encoding/json"
	"errors"
	"flag"
	"net/http"
	"os"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
)

type postgresRecoveryPromotionPlan struct {
	Action        string `json:"action"`
	PlanID        string `json:"plan_id"`
	Project       string `json:"project"`
	ProjectID     string `json:"project_id"`
	Environment   string `json:"environment"`
	EnvironmentID string `json:"environment_id"`
}

type postgresRecoveryReleaseRecord struct {
	SchemaVersion     int    `json:"schema_version"`
	ProjectID         string `json:"project_id"`
	SchedulePlanID    string `json:"schedule_plan_id"`
	DatabaseID        string `json:"database_id"`
	OperationID       string `json:"operation_id"`
	PromotionPlanID   string `json:"promotion_plan_id"`
	EnvironmentID     string `json:"environment_id"`
	ReviewedCommitSHA string `json:"reviewed_commit_sha"`
}

func cmdPostgresRecoveryRecord(args []string) int {
	fs := newFlagSet("postgres recovery-record", flag.ContinueOnError)
	promotionFile := fs.String("promotion-file", "", "saved original MCP environment promotion plan JSON")
	recoveryFile := fs.String("recovery-file", "", "admitted linked schedule recovery receipt JSON")
	commit := fs.String("commit", "", "full reviewed Git commit SHA")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if fs.NArg() != 0 || *promotionFile == "" || *recoveryFile == "" || *commit == "" {
		return postgresRecoveryRecordError("invalid_recovery_record_arguments", "Provide --promotion-file, --recovery-file, and --commit.")
	}
	if !validGitOpsPlanCommit(*commit) {
		return postgresRecoveryRecordError("invalid_reviewed_commit", "Provide the reviewed commit as a full 40-character lowercase Git SHA.")
	}

	promotion, err := readPostgresRecoveryRecordInput[postgresRecoveryPromotionPlan](*promotionFile)
	if err != nil || promotion.Action != "environment_promotion" || !validGitOpsPlanCommitHash(promotion.PlanID) ||
		!api.ValidProjectSlug(promotion.Project) || !validPostgresRestoreDrillRunID(promotion.ProjectID) ||
		!api.ValidProjectEnvironmentSlug(promotion.Environment) || !validPostgresRestoreDrillRunID(promotion.EnvironmentID) {
		return postgresRecoveryRecordError("invalid_promotion_plan", "Provide the original MCP environment promotion plan JSON.")
	}
	receipt, err := readPostgresRecoveryRecordInput[api.ProjectBackupScheduleRecoveryStatus](*recoveryFile)
	if err != nil || !api.ValidProjectSlug(receipt.Project) || !validPostgresRestoreDrillRunID(receipt.ProjectID) ||
		!validPostgresRestoreDrillRunID(receipt.PlanID) || !validPostgresRestoreDrillRunID(receipt.DatabaseID) {
		return postgresRecoveryRecordError("invalid_recovery_receipt", "Provide the linked PostgreSQL schedule recovery status JSON.")
	}
	if promotion.ProjectID != receipt.ProjectID || promotion.Project != receipt.Project {
		return postgresRecoveryRecordError("project_mismatch", "The original promotion and linked recovery must address the same project.")
	}
	if !slices.ContainsFunc(receipt.Environments, func(environment api.ProjectBackupScheduleHistoryEnvironment) bool {
		return environment.EnvironmentID == promotion.EnvironmentID && environment.Environment == promotion.Environment
	}) {
		return postgresRecoveryRecordError("promotion_destination_mismatch", "The promotion destination must be in the recovery's reviewed environments.")
	}
	switch receipt.Recovery.Status {
	case "", api.BackupScheduleRecoveryNotStarted:
		return postgresRecoveryRecordError("recovery_not_admitted", "Approve the exact linked recovery and save its resulting status receipt.")
	case api.BackupScheduleRecoveryInProgress, api.BackupScheduleRecoveryVerified, api.BackupScheduleRecoveryFailed:
		if !validPostgresRestoreDrillRunID(receipt.Recovery.OperationID) {
			return postgresRecoveryRecordError("invalid_recovery_receipt", "The admitted recovery receipt must contain the canonical operation UUID.")
		}
	default:
		return postgresRecoveryRecordError("invalid_recovery_receipt", "The linked recovery receipt has an unknown operation status.")
	}
	return jsonOut(writeJSONSingle(postgresRecoveryReleaseRecord{
		SchemaVersion: 1, ProjectID: promotion.ProjectID, SchedulePlanID: receipt.PlanID,
		DatabaseID: receipt.DatabaseID, OperationID: receipt.Recovery.OperationID,
		PromotionPlanID: promotion.PlanID, EnvironmentID: promotion.EnvironmentID, ReviewedCommitSHA: *commit,
	}))
}

func readPostgresRecoveryRecordInput[T any](path string) (T, error) {
	var value T
	data, err := os.ReadFile(path)
	if err != nil {
		return value, err
	}
	// Accept the saved tool data or the full `gregale mcp call --json` exchange.
	var exchange struct {
		Result *struct {
			IsError           bool            `json:"isError"`
			StructuredContent json.RawMessage `json:"structuredContent"`
		} `json:"result"`
	}
	if err := json.Unmarshal(data, &exchange); err != nil {
		return value, err
	}
	if exchange.Result != nil {
		if exchange.Result.IsError {
			return value, errors.New("the MCP tool returned an error")
		}
		data = exchange.Result.StructuredContent
	}
	err = json.Unmarshal(data, &value)
	return value, err
}

func postgresRecoveryRecordError(code, detail string) int {
	const title = "Could not build PostgreSQL recovery record"
	return printErr(title, &api.APIError{Problem: api.Problem{
		Status: http.StatusBadRequest, Code: code, Title: title, Detail: detail,
	}})
}
