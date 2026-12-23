package main

import (
	"context"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"golang.org/x/sync/errgroup"
)

type restoreDrillPolicyPreflight struct {
	SchemaVersion       int                              `json:"schema_version"`
	Organization        string                           `json:"organization,omitempty"`
	DryRun              bool                             `json:"dry_run"`
	RecoveryOnly        bool                             `json:"recovery_only,omitempty"`
	Status              string                           `json:"status"`
	Code                string                           `json:"code"`
	MaxNewDrills        int                              `json:"max_new_drills"`
	AdmissionsNeeded    int                              `json:"admissions_needed"`
	AdmissionsAttempted int                              `json:"admissions_attempted"`
	Databases           []restoreDrillPolicyPreflightRow `json:"databases"`
}

type restoreDrillPolicyPreflightRow struct {
	DatabaseID               string   `json:"database_id"`
	ScheduleRevision         string   `json:"schedule_revision,omitempty"`
	ObservedScheduleRevision *string  `json:"observed_schedule_revision,omitempty"`
	ReceiptPath              string   `json:"receipt_path"`
	Decision                 string   `json:"decision"`
	Code                     string   `json:"code"`
	EvidenceCode             string   `json:"evidence_code,omitempty"`
	RunID                    string   `json:"run_id,omitempty"`
	WithinAdmissionLimit     *bool    `json:"within_admission_limit,omitempty"`
	FollowUpCommandArgs      []string `json:"follow_up_command_args"`
}

func preflightRestoreDrillPolicy(ctx context.Context, client *api.Client, plan restoreDrillPolicyPlan, policy restoreDrillPolicy, options restoreDrillPolicyVerifyOptions, limit int) restoreDrillPolicyPreflight {
	report := restoreDrillPolicyPreflight{
		SchemaVersion: 1, Organization: client.ProjectOrganization(), DryRun: true, RecoveryOnly: options.recover,
		Status: "ready", Code: "restore_drill_policy_preflight_ready",
		MaxNewDrills: limit, Databases: make([]restoreDrillPolicyPreflightRow, len(policy.Databases)),
	}
	var reads errgroup.Group
	// Preflight keeps a zero admission budget even when the projected cap is positive.
	var batch restoreDrillPolicyBatch
	reads.SetLimit(4)
	for i, target := range policy.Databases {
		reads.Go(func() error {
			readCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			receipt := runRestoreDrillPolicyTarget(readCtx, client, target, plan.Databases[i], options, &batch)
			report.Databases[i] = restoreDrillPreflightRow(target, receipt)
			return nil
		})
	}
	_ = reads.Wait()

	for i := range report.Databases {
		row := &report.Databases[i]
		switch row.Decision {
		case "start", "replay":
			report.AdmissionsNeeded++
			withinLimit := report.AdmissionsNeeded <= limit
			row.WithinAdmissionLimit = &withinLimit
		case "review", "unavailable":
			report.Status, report.Code = "blocked", "restore_drill_policy_preflight_blocked"
		}
	}
	if report.Status == "ready" && report.AdmissionsNeeded > limit {
		report.Status, report.Code = "blocked", "restore_drill_policy_preflight_admission_limit_exceeded"
	}
	return report
}

func restoreDrillPreflightRow(target restoreDrillPolicyTarget, receipt restoreDrillVerifyReceipt) restoreDrillPolicyPreflightRow {
	row := restoreDrillPolicyPreflightRow{
		DatabaseID: target.DatabaseID, ScheduleRevision: receipt.ScheduleRevision, ReceiptPath: target.VerificationReceipt,
		Code: receipt.Code, RunID: receipt.RunID, FollowUpCommandArgs: receipt.CheckCommandArgs,
	}
	if receipt.Evidence != nil {
		row.EvidenceCode = receipt.Evidence.Code
		row.ObservedScheduleRevision = receipt.Evidence.ObservedScheduleRevision
	}
	switch {
	case receipt.Passed:
		row.Decision = "reuse"
	case receipt.Code == "restore_drill_verify_wait_interrupted":
		row.Decision = "wait"
		row.FollowUpCommandArgs = append(restoreDrillCommandPrefix(receipt.Organization), "status", target.DatabaseID, receipt.RunID, "--json")
	case receipt.Code == "restore_drill_preflight_start_required":
		row.Decision = "start"
	case receipt.Code == "restore_drill_preflight_replay_required":
		row.Decision = "replay"
	case receipt.Evidence != nil && receipt.Evidence.Status == "unavailable",
		receipt.Code == "restore_drill_verify_evidence_unavailable",
		receipt.Code == "restore_drill_verify_run_unavailable",
		receipt.Code == "restore_drill_recovery_run_unavailable",
		receipt.Code == "restore_drill_policy_verification_interrupted":
		row.Decision = "unavailable"
	default:
		row.Decision, row.FollowUpCommandArgs = "review", receipt.InspectCommandArgs
	}
	return row
}

func printRestoreDrillPolicyPreflight(report restoreDrillPolicyPreflight) int {
	if jsonOutput {
		if code := jsonOut(writeJSON(report)); code != 0 {
			return code
		}
	} else {
		_, _ = fmt.Fprintf(osStdout, "Restore drill preflight %s (%d admission requests needed, limit %d)\n",
			report.Status, report.AdmissionsNeeded, report.MaxNewDrills)
		for _, row := range report.Databases {
			_, _ = fmt.Fprintf(osStdout, "  %s  %s (%s)", row.DatabaseID, row.Decision, row.Code)
			if row.WithinAdmissionLimit != nil && !*row.WithinAdmissionLimit {
				_, _ = fmt.Fprint(osStdout, "  beyond admission limit")
			}
			_, _ = fmt.Fprintln(osStdout)
		}
	}
	if report.Status != "ready" {
		return 1
	}
	return 0
}
