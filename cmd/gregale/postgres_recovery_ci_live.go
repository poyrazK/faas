package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"maps"
	"math"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/mcphosting"
)

const recoveryCILiveTool = "gregale_get_project_postgres_backup_schedule_recovery"

type postgresRecoveryCILiveDecision struct {
	Outcome           string                 `json:"outcome"`
	Code              string                 `json:"code"`
	DecisionCode      string                 `json:"decision_code,omitempty"`
	CheckedAt         time.Time              `json:"checked_at"`
	RetryUntil        *time.Time             `json:"retry_until,omitempty"`
	RetryWindow       string                 `json:"retry_window,omitempty"`
	Project           string                 `json:"project,omitempty"`
	OperationID       string                 `json:"operation_id,omitempty"`
	EnvironmentID     string                 `json:"environment_id,omitempty"`
	RecoveryStatus    string                 `json:"recovery_status,omitempty"`
	DestinationStatus string                 `json:"destination_status,omitempty"`
	NextStep          string                 `json:"next_step"`
	Next              postgresRecoveryCINext `json:"next"`
	pollInterval      time.Duration
	pollUntil         time.Time
}

type postgresRecoveryCINext struct {
	Action           string     `json:"action"`
	PromotionPlanID  string     `json:"promotion_plan_id,omitempty"`
	PollAfterSeconds int64      `json:"poll_after_seconds,omitempty"`
	PollUntil        *time.Time `json:"poll_until,omitempty"`
}

type postgresRecoveryCILiveReceipt struct {
	api.ProjectBackupScheduleRecoveryStatus
	Handoff struct {
		PlanID           string          `json:"plan_id"`
		EnvironmentID    string          `json:"environment_id"`
		Action           string          `json:"action"`
		Code             string          `json:"code"`
		Tool             string          `json:"tool"`
		Arguments        json.RawMessage `json:"arguments"`
		PollAfterSeconds int64           `json:"poll_after_seconds"`
		PollUntil        *time.Time      `json:"poll_until"`
		RetryUntil       *time.Time      `json:"retry_until"`
	} `json:"promotion_handoff"`
}

func cmdPostgresRecoveryCICheck(args []string) int {
	fs := newFlagSet("postgres recovery-ci check", flag.ContinueOnError)
	recordPath := fs.String("record", "", "saved version 1 PostgreSQL recovery release record JSON")
	project := fs.String("project", "", "project slug from the original promotion plan")
	endpoint := fs.String("mcp-url", os.Getenv("GREG_MCP_URL"), "management MCP endpoint (defaults to GREG_MCP_URL or the active profile)")
	tokenEnv := fs.String("token-env", "GREG_MCP_ACCESS_TOKEN", "environment variable holding the MCP access token")
	credentialFile := fs.String("credential-file", "", "read-only recovery credential file from issue-credential")
	wait := fs.Duration("wait", 0, "maximum polling time including the first read (0 to 3m, default 0)")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if fs.NArg() != 0 || *recordPath == "" || !api.ValidProjectSlug(*project) {
		return printErr("Recovery CI check", &api.APIError{Problem: api.Problem{
			Status: http.StatusBadRequest, Code: "invalid_recovery_ci_check_arguments", Title: "Could not check the recovery handoff",
			Detail: "Provide --record and the original promotion's project slug with --project.",
		}})
	}
	if *wait < 0 || *wait > postgresRecoveryCIMaxWait {
		return printErr("Recovery CI check", &api.APIError{Problem: api.Problem{
			Status: http.StatusBadRequest, Code: "invalid_recovery_ci_check_wait", Title: "Could not check the recovery handoff",
			Detail: "Use a --wait duration between 0 and 3m.",
		}})
	}
	source, err := resolvePostgresRecoveryCILiveSource(fs, *endpoint, *tokenEnv, *credentialFile)
	if err != nil {
		return printErr("Recovery CI check", err)
	}
	record, err := readPostgresRecoveryCIRecord(*recordPath)
	if err != nil {
		return printErr("Recovery CI check", err)
	}
	result := postgresRecoveryCICheckResult{
		SchemaVersion:                1,
		postgresRecoveryCILiveResult: readPostgresRecoveryCILiveResult(*project, source, record, *wait),
	}
	decision := result.postgresRecoveryCILiveDecision
	if jsonOutput {
		if code := jsonOut(writeJSON(result)); code != 0 {
			return code
		}
	} else {
		if decision.Project != "" {
			_, _ = fmt.Fprintf(osStdout, "Project %s\nRecovery operation %s (%s)\nDestination %s (%s)\n",
				decision.Project, decision.OperationID, decision.RecoveryStatus, decision.EnvironmentID, decision.DestinationStatus)
		}
		result.printText()
	}
	return recoveryCIReportExitCode(decision.Outcome, decision.RetryWindow)
}

func readPostgresRecoveryCIHandoff(ctx context.Context, project string, auth postgresRecoveryCILiveAuth, record postgresRecoveryReleaseRecord) postgresRecoveryCILiveDecision {
	if now := time.Now(); auth.expired(now) {
		return recoveryCILiveCredentialExpired(now)
	}
	client, err := mcphosting.NewClient(auth.endpoint, auth.token, mcphosting.ProtocolVersion)
	if err != nil {
		return recoveryCILiveError(time.Now(), "recovery_ci_live_request_failed", "Check the management endpoint and credential, then check the recovery handoff again.")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if !auth.expiresAt.IsZero() {
		var cancelLease context.CancelFunc
		ctx, cancelLease = context.WithDeadline(ctx, auth.expiresAt)
		defer cancelLease()
	}
	args := map[string]any{
		"project": project, "plan_id": record.SchedulePlanID, "database": record.DatabaseID,
		"promotion_plan_id": record.PromotionPlanID, "promotion_environment_id": record.EnvironmentID,
	}
	tool := mcphosting.Tool{Name: recoveryCILiveTool, InputSchema: map[string]any{"type": "object"}}
	exchange, err := client.Call(ctx, tool, args, false)
	now := time.Now()
	if auth.expired(now) {
		return recoveryCILiveCredentialExpired(now)
	}
	var reply struct {
		IsError           bool            `json:"isError"`
		StructuredContent json.RawMessage `json:"structuredContent"`
	}
	decoded := json.Unmarshal(exchange.Result, &reply) == nil
	switch {
	case exchange.HTTPStatus == http.StatusUnauthorized || exchange.HTTPStatus == http.StatusForbidden:
		return recoveryCILiveError(now, "recovery_ci_live_unauthorized", "Renew the original MCP access token or issue a fresh scoped recovery credential.")
	case decoded && reply.IsError:
		var problem struct {
			Code string `json:"code"`
		}
		if json.Unmarshal(reply.StructuredContent, &problem) != nil || !recoveryCIDecisionCode.MatchString(problem.Code) ||
			strings.Contains(problem.Code, auth.token) {
			problem.Code = "recovery_ci_live_request_failed"
		}
		return recoveryCILiveError(now, problem.Code, recoveryCILiveFailureHint(problem.Code))
	case err != nil:
		if ctx.Err() == context.DeadlineExceeded {
			return recoveryCILiveError(now, "recovery_ci_live_timeout", "Check connectivity to the management endpoint, then check the recovery handoff again.")
		}
		return recoveryCILiveError(now, "recovery_ci_live_request_failed", recoveryCILiveFailureHint(""))
	case !decoded:
		return invalidRecoveryCILiveReceipt(now)
	}
	decision := parseRecoveryCILiveReceipt(reply.StructuredContent, project, record, args, now)
	if strings.Contains(decision.DecisionCode, auth.token) {
		return invalidRecoveryCILiveReceipt(now)
	}
	return decision
}

func recoveryCILiveCredentialExpired(now time.Time) postgresRecoveryCILiveDecision {
	return recoveryCILiveError(now, "recovery_ci_credential_expired", "Issue a fresh recovery credential from the original OAuth connection.")
}

func parseRecoveryCILiveReceipt(raw []byte, project string, record postgresRecoveryReleaseRecord, args map[string]any, now time.Time) postgresRecoveryCILiveDecision {
	var receipt postgresRecoveryCILiveReceipt
	if json.Unmarshal(raw, &receipt) != nil || receipt.PromotionRecheck == nil || !recoveryCIDecisionCode.MatchString(receipt.Handoff.Code) {
		return invalidRecoveryCILiveReceipt(now)
	}
	handoff := receipt.Handoff
	recovery := receipt.Recovery
	if receipt.Project != project || receipt.ProjectID != record.ProjectID || receipt.PlanID != record.SchedulePlanID ||
		receipt.DatabaseID != record.DatabaseID || recovery.OperationID != record.OperationID ||
		handoff.PlanID != record.PromotionPlanID || handoff.EnvironmentID != record.EnvironmentID {
		return recoveryCILiveError(now, "recovery_scope_mismatch", recoveryCILiveFailureHint("recovery_scope_mismatch"))
	}
	rows := receipt.PromotionRecheck.Environments
	matchesDestination := func(row api.BackupSchedulePromotionEnvironmentCheck) bool {
		return row.EnvironmentID == record.EnvironmentID
	}
	index := slices.IndexFunc(rows, matchesDestination)
	if index < 0 || slices.ContainsFunc(rows[index+1:], matchesDestination) {
		return recoveryCILiveError(now, "promotion_destination_mismatch", recoveryCILiveFailureHint("promotion_destination_mismatch"))
	}
	destination := rows[index]
	if !slices.Contains([]string{api.BackupScheduleRecoveryInProgress, api.BackupScheduleRecoveryVerified, api.BackupScheduleRecoveryFailed}, recovery.Status) ||
		!slices.Contains([]string{api.BackupSchedulePromotionReady, api.BackupSchedulePromotionBlocked, api.BackupSchedulePromotionIncomplete, "not_applicable"}, destination.Status) {
		return invalidRecoveryCILiveReceipt(now)
	}
	decision := postgresRecoveryCILiveDecision{
		Outcome: handoff.Action, Code: handoff.Code, DecisionCode: handoff.Code, CheckedAt: now.UTC(),
		Project: project, OperationID: record.OperationID, EnvironmentID: record.EnvironmentID,
		RecoveryStatus: recovery.Status, DestinationStatus: destination.Status, NextStep: recoveryCIDecisionNextStep(handoff.Action),
		Next: postgresRecoveryCINext{Action: handoff.Action},
	}
	switch handoff.Action {
	case "retry":
		if recovery.Status != api.BackupScheduleRecoveryVerified ||
			(destination.Status != api.BackupSchedulePromotionReady && destination.Status != "not_applicable") ||
			handoff.Tool != "gregale_apply_environment_promotion" ||
			!recoveryCILiveArgsMatch(handoff.Arguments, map[string]any{"plan_id": record.PromotionPlanID}) ||
			handoff.RetryUntil == nil || handoff.RetryUntil.IsZero() {
			return invalidRecoveryCILiveReceipt(now)
		}
		decision.RetryUntil = handoff.RetryUntil
		decision.RetryWindow = "open"
		if !handoff.RetryUntil.After(now) {
			decision.Code, decision.RetryWindow = "recovery_ci_live_retry_expired", "expired"
			decision.NextStep = "Refresh the recovery handoff again before retrying the original promotion."
			decision.Next.Action = "check_again"
		} else {
			decision.Next.PromotionPlanID = record.PromotionPlanID
		}
	case "wait":
		if handoff.Tool == "" {
			break
		}
		if handoff.Tool != recoveryCILiveTool || !recoveryCILiveArgsMatch(handoff.Arguments, args) {
			return invalidRecoveryCILiveReceipt(now)
		}
		if handoff.PollUntil != nil && !handoff.PollUntil.IsZero() &&
			handoff.PollAfterSeconds > 0 && handoff.PollAfterSeconds <= math.MaxInt64/int64(time.Second) {
			decision.pollUntil = *handoff.PollUntil
			decision.pollInterval = time.Duration(handoff.PollAfterSeconds) * time.Second
			if decision.pollInterval < decision.pollUntil.Sub(now) {
				decision.Next = postgresRecoveryCINext{Action: "poll", PollAfterSeconds: handoff.PollAfterSeconds, PollUntil: handoff.PollUntil}
			}
		}
	case "renew_approval", "replan":
	default:
		return invalidRecoveryCILiveReceipt(now)
	}
	return decision
}

func recoveryCILiveArgsMatch(raw []byte, expected map[string]any) bool {
	var actual map[string]any
	return json.Unmarshal(raw, &actual) == nil && maps.Equal(actual, expected)
}

func invalidRecoveryCILiveReceipt(now time.Time) postgresRecoveryCILiveDecision {
	return recoveryCILiveError(now, "recovery_ci_live_response_invalid", "Check that the management MCP endpoint supports the exact recovery handoff.")
}

func recoveryCILiveError(now time.Time, code, nextStep string) postgresRecoveryCILiveDecision {
	return postgresRecoveryCILiveDecision{
		Outcome: "error", Code: code, CheckedAt: now.UTC(), NextStep: nextStep,
		Next: postgresRecoveryCINext{Action: "inspect"},
	}
}

func recoveryCILiveFailureHint(code string) string {
	switch code {
	case "invalid_plan":
		return "Use the OAuth connection that owns the original promotion plan. Review a fresh plan if the original plan is unavailable."
	case "invalid_token", "recovery_oidc_binding_revoked":
		return "Renew the original MCP access token or issue a fresh scoped recovery credential."
	case "recovery_scope_mismatch", "promotion_destination_mismatch":
		return "Check the project slug and use the exact saved release record for the linked recovery and destination."
	default:
		return "Check the management MCP connection and the original promotion plan, then check the recovery handoff again."
	}
}

func (d postgresRecoveryCILiveDecision) printText() {
	_, _ = fmt.Fprintf(osStdout, "Live outcome %s (%s)\nLive check %s\n", d.Outcome, d.Code, d.CheckedAt.Format(time.RFC3339))
	if d.RetryUntil != nil {
		_, _ = fmt.Fprintf(osStdout, "Live retry window %s (deadline %s)\n", d.RetryWindow, d.RetryUntil.Format(time.RFC3339))
	}
	if d.Next.PollUntil != nil {
		_, _ = fmt.Fprintf(osStdout, "Poll again after %d seconds and before %s\n", d.Next.PollAfterSeconds, d.Next.PollUntil.Format(time.RFC3339))
	}
	_, _ = fmt.Fprintln(osStdout, d.NextStep)
}
