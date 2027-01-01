package agents

// adr: 20270101112000

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// RunSummaryFilter picks a page of summaries, latest first. BeforeEnded and
// BeforeID are the last row of the page before.
type RunSummaryFilter struct {
	Kind, Name, Result, FailureReason string
	BeforeEnded                       time.Time
	BeforeID                          string
	KeepDays, Limit                   int
}

// SummariseRuns writes the summaries of one batch of each kind of ended run.
// It returns how many it wrote: 0 when none is due or another replica writes.
func (s *Store) SummariseRuns(ctx context.Context) (int64, error) {
	var total int64
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		locked, err := s.q.TryLockRunSummaries(ctx, tx)
		if err != nil || !locked {
			return err
		}
		for _, list := range []func(context.Context, pgx.Tx) ([]sqlc.InsertRunSummaryParams, error){
			s.endedAgentRuns, s.endedSandboxJobs, s.endedSandboxes, s.endedTraces} {
			rows, err := list(ctx, tx)
			if err != nil {
				return err
			}
			for _, row := range rows {
				n, err := s.insertRunSummary(ctx, tx, row)
				if err != nil {
					return err
				}
				total += n
			}
		}
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("summarise runs: %w", err)
	}
	return total, nil
}

// insertRunSummary leaves out a run whose agent or tenant was deleted since
// it was read: its summary would be deleted too.
func (s *Store) insertRunSummary(ctx context.Context, tx pgx.Tx, row sqlc.InsertRunSummaryParams) (n int64, err error) {
	row.Name, row.Harness, row.EndCode = clipUTF8(row.Name, 256), clipUTF8(row.Harness, 256), clipUTF8(row.EndCode, 128)
	if row.Hosts == nil {
		row.Hosts = []string{}
	}
	err = pgx.BeginFunc(ctx, tx, func(tx pgx.Tx) error {
		n, err = s.q.InsertRunSummary(ctx, tx, row)
		return err
	})
	var refused *pgconn.PgError
	if errors.As(err, &refused) && refused.Code == "23503" {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("insert %s %s: %w", row.Kind, row.SourceID, err)
	}
	return n, nil
}

func clipUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "")
}

func (s *Store) endedAgentRuns(ctx context.Context, tx pgx.Tx) ([]sqlc.InsertRunSummaryParams, error) {
	rows, err := s.q.ListUnsummarisedAgentRuns(ctx, tx, sqlc.ListUnsummarisedAgentRunsParams{WindowSeconds: api.RunSummaryWindow.Seconds(),
		SettleSeconds: api.RunSummarySettle.Seconds(), MaxRows: api.RunSummaryBatch})
	if err != nil {
		return nil, fmt.Errorf("list ended runs: %w", err)
	}
	out := make([]sqlc.InsertRunSummaryParams, 0, len(rows))
	for _, r := range rows {
		result, reason := AgentRunResult(r.State, r.OutcomeCode, r.ExitCode.Valid)
		out = append(out, sqlc.InsertRunSummaryParams{AccountID: r.AccountID, Kind: api.RunSummaryAgentRun, SourceID: r.ID, TenantID: r.TenantID,
			AgentID: r.AgentID, Name: r.Name, AgentVersion: pgtype.Int4{Int32: r.AgentVersion, Valid: true}, Harness: r.Harness,
			StartedAt: r.StartedAt, EndedAt: r.FinishedAt, Result: result, FailureReason: reason, EndCode: r.OutcomeCode, ExitCode: r.ExitCode,
			RamMb: r.RamMb, PeakMemoryMb: r.PeakPrivateMb, MeasuredMs: r.MeasuredMs, PausedMs: r.PausedMs, BootMs: r.BootMs,
			ModelCalls: r.ModelCalls, ToolCalls: r.ToolCalls, AiSpendMillicents: r.SpentMillicents})
	}
	return out, nil
}

func (s *Store) endedSandboxes(ctx context.Context, tx pgx.Tx) ([]sqlc.InsertRunSummaryParams, error) {
	rows, err := s.q.ListUnsummarisedSandboxes(ctx, tx, sqlc.ListUnsummarisedSandboxesParams{MaxHosts: api.RunSummaryHostsMax,
		WindowSeconds: api.RunSummaryWindow.Seconds(), SettleSeconds: api.RunSummarySettle.Seconds(), MaxRows: api.RunSummaryBatch})
	if err != nil {
		return nil, fmt.Errorf("list ended sandboxes: %w", err)
	}
	out := make([]sqlc.InsertRunSummaryParams, 0, len(rows))
	for _, r := range rows {
		result, reason := SandboxResult(r.State, r.OutcomeCode)
		out = append(out, sqlc.InsertRunSummaryParams{AccountID: r.AccountID, Kind: api.RunSummarySandbox, SourceID: r.ID, TenantID: r.TenantID,
			ParentRunID: r.ParentRunID, Name: r.Preset, StartedAt: r.CreatedAt, EndedAt: r.ClosedAt, Result: result, FailureReason: reason,
			EndCode: r.OutcomeCode, ExitCode: r.TaskExitCode, RamMb: pgtype.Int4{Int32: r.RamMb, Valid: true}, PeakMemoryMb: r.PeakPrivateMb,
			MeasuredMs: r.MeasuredMs, PausedMs: r.PausedMs, Hosts: r.Hosts, HostsReached: pgtype.Int4{Int32: r.HostsReached, Valid: true},
			HostsRefused: pgtype.Int4{Int32: r.HostsRefused, Valid: true}})
	}
	return out, nil
}

func (s *Store) endedSandboxJobs(ctx context.Context, tx pgx.Tx) ([]sqlc.InsertRunSummaryParams, error) {
	rows, err := s.q.ListUnsummarisedSandboxJobs(ctx, tx, sqlc.ListUnsummarisedSandboxJobsParams{MaxHosts: api.RunSummaryHostsMax,
		WindowSeconds: api.RunSummaryWindow.Seconds(), SettleSeconds: api.RunSummarySettle.Seconds(), MaxRows: api.RunSummaryBatch})
	if err != nil {
		return nil, fmt.Errorf("list ended jobs: %w", err)
	}
	out := make([]sqlc.InsertRunSummaryParams, 0, len(rows))
	for _, r := range rows {
		job, err := decodeSandboxJob(r.SandboxJob, nil)
		if err != nil {
			continue // one unreadable job must not hold up every other run
		}
		view := job.View()
		row := sqlc.InsertRunSummaryParams{AccountID: job.AccountID, Kind: api.RunSummarySandboxJob, SourceID: job.ID,
			StartedAt: pgTime(job.CreatedAt), EndedAt: pgTime(job.UpdatedAt), PeakMemoryMb: r.PeakPrivateMb, MeasuredMs: r.MeasuredMs,
			PausedMs: r.PausedMs, Hosts: r.Hosts, HostsReached: pgtype.Int4{Int32: r.HostsReached, Valid: true},
			HostsRefused: pgtype.Int4{Int32: r.HostsRefused, Valid: true}}
		if view.Definition != nil {
			row.Name = view.Definition.Name
		}
		if view.Failure != nil {
			row.EndCode = view.Failure.Code
		}
		if view.ExitCode != nil {
			row.ExitCode = pgtype.Int4{Int32: int32(*view.ExitCode), Valid: true}
		}
		if view.RAMMB > 0 {
			row.RamMb = pgtype.Int4{Int32: int32(view.RAMMB), Valid: true}
		}
		row.Result, row.FailureReason = sandboxJobResult(job.State, job.diagnose(view))
		out = append(out, row)
	}
	return out, nil
}

func (s *Store) endedTraces(ctx context.Context, tx pgx.Tx) ([]sqlc.InsertRunSummaryParams, error) {
	rows, err := s.q.ListUnsummarisedAgentTraces(ctx, tx, sqlc.ListUnsummarisedAgentTracesParams{WindowSeconds: api.RunSummaryWindow.Seconds(),
		SettleSeconds: api.RunSummaryTraceSettle.Seconds(), MaxRows: api.RunSummaryBatch})
	if err != nil {
		return nil, fmt.Errorf("list ended traces: %w", err)
	}
	out := make([]sqlc.InsertRunSummaryParams, 0, len(rows))
	for _, r := range rows {
		row := sqlc.InsertRunSummaryParams{AccountID: r.AccountID, Kind: api.RunSummaryAgentTrace, SourceID: r.ID, Name: r.Name,
			// A sender's clock may be wrong, and retention goes by the end.
			StartedAt: r.StartedAt, EndedAt: r.CreatedAt, Result: api.RunResultSucceeded,
			ModelCalls: pgtype.Int8{Int64: int64(r.ModelCalls), Valid: true}, ToolCalls: pgtype.Int4{Int32: r.ToolCalls, Valid: true},
			InputTokens: pgtype.Int8{Int64: r.InputTokens, Valid: true}, OutputTokens: pgtype.Int8{Int64: r.OutputTokens, Valid: true}}
		if r.Failed {
			row.Result, row.FailureReason = api.RunResultFailed, api.RunFailureOther
		}
		out = append(out, row)
	}
	return out, nil
}

// AgentRunResult puts a hosted run's end in the words of summaries. exited
// says that the run's machine returned a result.
func AgentRunResult(state, code string, exited bool) (result, reason string) {
	switch state {
	case "succeeded":
		return api.RunResultSucceeded, ""
	case "cancelled":
		return api.RunResultStopped, ""
	case "timed_out":
		return api.RunResultFailed, api.RunFailureTimeout
	case "out_of_memory":
		return api.RunResultFailed, api.RunFailureOutOfMemory
	}
	switch code {
	case "":
		if exited {
			return api.RunResultFailed, api.RunFailureCommand
		}
		return api.RunResultFailed, api.RunFailureOther
	case "checkout_failed", "checkout_too_large", "context_unavailable", "image_unavailable", "agent_image_unsupported", "invalid_run":
		return api.RunResultFailed, api.RunFailureSetup
	case api.AgentOutcomeBudgetExhausted, api.AgentOutcomeLoopStopped, "output_limit":
		return api.RunResultFailed, api.RunFailureLimit
	case api.AgentOutcomeCheckFailedCode, api.AgentOutcomeResultSchema, "no_candidate_passed":
		return api.RunResultFailed, api.RunFailureCheck
	case "tenant_suspended", api.AgentOutcomeMissionClosed, "cancelled":
		return api.RunResultStopped, ""
	}
	if api.AgentRunPlatformFault(code, exited) {
		return api.RunResultFailed, api.RunFailurePlatform
	}
	if code == "invalid_result" {
		return api.RunResultFailed, api.RunFailureCheck
	}
	return api.RunResultFailed, api.RunFailureOther
}

// SandboxResult puts a sandbox's end in the words of summaries.
func SandboxResult(state, code string) (result, reason string) {
	switch code {
	case "task_done":
		return api.RunResultSucceeded, ""
	case "task_failed":
		return api.RunResultFailed, api.RunFailureCommand
	case SandboxOutcomeBudgetExceeded, SandboxOutcomeAllowanceExhausted, SandboxOutcomeSpendCapReached, SandboxOutcomeKeyRevoked,
		SandboxOutcomeOperatorClosed, SandboxOutcomeAccountSuspended, SandboxOutcomeAccountHeld, SandboxOutcomeAccountDeleted:
		return api.RunResultStopped, ""
	}
	if state != "failed" {
		return api.RunResultUnknown, ""
	}
	switch code {
	case "vm_lost", "node_evacuated", "rejected", "lease_lost", "unsupported_node", "base_unsupported", "egress_policy_unsupported":
		return api.RunResultFailed, api.RunFailurePlatform
	case "image_unavailable", "workspace_unavailable", "egress_proxy_unavailable", "docker_unavailable", "private_unavailable", "plan_has_no_sessions":
		return api.RunResultFailed, api.RunFailureSetup
	}
	return api.RunResultFailed, api.RunFailureOther
}

// sandboxJobResult puts a job's end and diagnostic in the words of summaries.
// A quality gate may fail a job whose command succeeded.
func sandboxJobResult(state string, d *api.SandboxJobDiagnostic) (result, reason string) {
	if state == api.SandboxJobCancelled {
		return api.RunResultStopped, ""
	}
	if d == nil {
		if state == api.SandboxJobSucceeded {
			return api.RunResultSucceeded, ""
		}
		return api.RunResultStopped, "" // a job asked to cancel has no diagnostic
	}
	switch d.Category {
	case "timeout":
		return api.RunResultFailed, api.RunFailureTimeout
	case "memory_pressure":
		return api.RunResultFailed, api.RunFailureOutOfMemory
	case "missing_dependency":
		return api.RunResultFailed, api.RunFailureMissingDependency
	case "command":
		return api.RunResultFailed, api.RunFailureCommand
	case "infrastructure":
		return api.RunResultFailed, api.RunFailurePlatform
	case "quality_gate", "output":
		return api.RunResultFailed, api.RunFailureCheck
	case "setup", "checkout", "workspace", "artifact_capture":
		return api.RunResultFailed, api.RunFailureSetup
	}
	return api.RunResultFailed, api.RunFailureOther
}

// RunSummaries lists a page of an account's summaries.
func (s *Store) RunSummaries(ctx context.Context, accountID string, f RunSummaryFilter) ([]api.RunSummary, error) {
	p := sqlc.ListRunSummariesParams{AccountID: accountID, Kind: f.Kind, Name: f.Name, Result: f.Result, FailureReason: f.FailureReason,
		RetentionDays: int32(f.KeepDays), MaxRows: int32(f.Limit), BeforeID: "00000000-0000-0000-0000-000000000000"}
	if f.BeforeID != "" {
		p.BeforeEnded, p.BeforeID = pgTime(f.BeforeEnded), f.BeforeID
	}
	rows, err := s.q.ListRunSummaries(ctx, s.pool, p)
	if err != nil {
		return nil, fmt.Errorf("list run summaries: %w", err)
	}
	out := make([]api.RunSummary, 0, len(rows))
	for _, r := range rows {
		out = append(out, api.RunSummary{Kind: r.Kind, ID: r.SourceID, TenantID: r.TenantID, ParentRunID: r.ParentRunID, Name: r.Name,
			AgentVersion: int4Ptr(r.AgentVersion), Harness: r.Harness, StartedAt: r.StartedAt.Time, EndedAt: r.EndedAt.Time, Result: r.Result,
			FailureReason: r.FailureReason, EndCode: r.EndCode, ExitCode: int4Ptr(r.ExitCode), RAMMB: int4Ptr(r.RamMb),
			PeakMemoryMB: int8Ptr(r.PeakMemoryMb), MeasuredMS: int8Ptr(r.MeasuredMs), PausedMS: int8Ptr(r.PausedMs), BootMS: int4Ptr(r.BootMs),
			ModelCalls: int8Ptr(r.ModelCalls), ToolCalls: int4Ptr(r.ToolCalls), AISpendMillicents: int8Ptr(r.AiSpendMillicents),
			InputTokens: int8Ptr(r.InputTokens), OutputTokens: int8Ptr(r.OutputTokens), Hosts: r.Hosts, HostsReached: int4Ptr(r.HostsReached),
			HostsRefused: int4Ptr(r.HostsRefused)})
	}
	return out, nil
}

// PruneRunSummaries deletes one batch of summaries past their account's
// retention, and returns how many.
func (s *Store) PruneRunSummaries(ctx context.Context) (int64, error) {
	var plans []string
	var days []int32
	for _, plan := range api.Plans {
		plans = append(plans, string(plan))
		days = append(days, int32(api.RunSummaryKeepDays(plan)))
	}
	n, err := s.q.PruneRunSummaries(ctx, s.pool, sqlc.PruneRunSummariesParams{RetentionDays: days, Plans: plans, MaxRows: api.RunSummaryPruneBatch})
	if err != nil {
		return 0, fmt.Errorf("prune run summaries: %w", err)
	}
	return n, nil
}
