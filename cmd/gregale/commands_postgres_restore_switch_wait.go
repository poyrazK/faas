package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type postgresRestoreSwitchWaitResult struct {
	App               string                         `json:"app"`
	SwitchID          string                         `json:"switch_id"`
	SwitchPhase       string                         `json:"switch_phase,omitempty"`
	PreviousAttemptID string                         `json:"previous_attempt_id,omitempty"`
	ResumeCommand     string                         `json:"resume_command"`
	Verification      api.PostgresRestoreSwitchProbe `json:"verification"`
}

func verifyPostgresRestoreSwitchAfterWait(ctx context.Context, client *api.Client, app, id string, timeout, interval time.Duration) int {
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	last, err := pollPostgresRestoreSwitch(waitCtx, client, app, id, interval)
	waitErr := waitCtx.Err()
	cancel()
	if err == nil {
		err = ctx.Err()
	}

	report := func(exit int, status, code, detail string) int {
		args := recoveryCLIArgs()
		if org := client.ProjectOrganization(); org != "" {
			args = append(args, "--org", org)
		}
		args = append(args, "postgres", "restore-switch", "status", id, "--app", app)
		out := postgresRestoreSwitchWaitResult{
			App: app, SwitchID: id, SwitchPhase: last.Switch.Phase, ResumeCommand: devSetupShellCommand(args),
			Verification: api.PostgresRestoreSwitchProbe{Status: status, Code: code, Detail: detail, NextAction: "read_switch_status"},
		}
		if last.LatestAttempt != nil {
			out.PreviousAttemptID = last.LatestAttempt.AttemptID
		}
		if jsonOutput {
			if code := jsonOut(writeJSON(out)); code != 0 {
				return code
			}
		} else {
			_, _ = fmt.Fprintf(osStderr, "Restore switch %s for %s", id, app)
			if out.SwitchPhase != "" {
				_, _ = fmt.Fprintf(osStderr, " (%s)", out.SwitchPhase)
			}
			_, _ = fmt.Fprintf(osStderr, "\n%s\nRead saved receipts with %s\n", detail, out.ResumeCommand)
		}
		return exit
	}

	switch {
	case errors.Is(err, context.Canceled):
		return report(130, api.RestoreSwitchVerificationUnavailable, "restore_switch_wait_cancelled", "The local verification wait was interrupted.")
	// A poll that already returned the final status wins over a deadline
	// that passed afterwards.
	case err != nil && errors.Is(waitErr, context.DeadlineExceeded):
		return report(3, api.RestoreSwitchVerificationPending, "restore_switch_wait_timeout", "The deadline passed while waiting for the switch.")
	case err != nil:
		return report(1, api.RestoreSwitchVerificationUnavailable, "restore_switch_status_unavailable", fmt.Sprintf("Reading the switch status failed (%v).", err))
	case last.Switch.Phase != "completed":
		detail := last.Switch.FailureDetail
		if detail == "" {
			detail = "The switch ended before the restored database took over."
		}
		return report(3, api.RestoreSwitchVerificationUnavailable, "restore_switch_incomplete", detail)
	}

	out, err := client.VerifyPostgresRestoreSwitch(ctx, app, id)
	if err == nil {
		return renderPostgresRestoreSwitchVerification(out)
	}
	var problem *api.APIError
	if errors.As(err, &problem) && problem.Problem.Status >= 400 && problem.Problem.Status < 500 && problem.Problem.Status != http.StatusRequestTimeout {
		return printErr("Could not verify the restore switch", err)
	}
	exit := 1
	if errors.Is(err, context.Canceled) {
		exit = 130
	}
	return report(exit, api.RestoreSwitchVerificationUnavailable, "restore_switch_verification_outcome_unknown",
		"The verification response could not be confirmed. Read the saved receipts before deciding whether to retry.")
}

func pollPostgresRestoreSwitch(ctx context.Context, client *api.Client, app, id string, interval time.Duration) (api.PostgresRestoreSwitchStatus, error) {
	var last api.PostgresRestoreSwitchStatus
	previousLine := ""
	for ctx.Err() == nil {
		out, err := client.GetPostgresRestoreSwitchStatus(ctx, app, id)
		if err == nil {
			last = out
			// A read that saw the final phase wins over a deadline that
			// passed after it returned.
			if api.DatabaseSwitchFinished(out.Switch.Phase) {
				return last, nil
			}
		}
		if ctx.Err() != nil {
			return last, ctx.Err()
		}
		if err != nil {
			return last, err
		}
		if !jsonOutput {
			if line := databaseSwitchLine(app, out.Switch); line != previousLine {
				_, _ = fmt.Fprintln(osStderr, line)
				previousLine = line
			}
		}
		select {
		case <-ctx.Done():
			return last, ctx.Err()
		case <-time.After(interval):
		}
	}
	return last, ctx.Err()
}
