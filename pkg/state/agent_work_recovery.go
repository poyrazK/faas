package state

// ADR-20261215085200. The enqueue receipt authorizes failure inspection
// and replay. Neither a claim nor a pool gives access to a producer's jobs.
import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var ErrAgentReplayUnavailable = errors.New("replay unavailable or failure changed. Inspect the current failure and replay_generation")

type AgentWorkFailure struct {
	MessageID        string     `json:"message_id"`
	BatchID          string     `json:"batch_id,omitempty"`
	Position         int32      `json:"position"`
	Status           string     `json:"status"`
	Attempts         int32      `json:"attempts"`
	ReplayGeneration int64      `json:"replay_generation"`
	FailedAt         *time.Time `json:"failed_at,omitempty"`
	Reason           string     `json:"reason"`
	Replayable       bool       `json:"replayable"`
	Blocked          string     `json:"blocked,omitempty"`
}

type AgentWorkFailureAttempt struct {
	ID               int64     `json:"id"`
	ReplayGeneration int64     `json:"replay_generation"`
	Attempt          int32     `json:"attempt"`
	FailedAt         time.Time `json:"failed_at"`
	Outcome          string    `json:"outcome"`
	Reason           string    `json:"reason"`
}

func agentFailureScope(in AgentQueueRequest, r sqlc.AgentQueueRouteRow) (sqlc.AgentFailedWorkParams, error) {
	p := sqlc.AgentFailedWorkParams{AccountID: mustPgUUID(in.AccountID), AppID: r.AppID, OrgID: r.OrgID,
		EndpointID: mustPgUUID(in.EndpointID), ThreadID: in.ThreadID, BindingID: r.BindingID,
		IssuerAccount: in.IssuerAccount, IssuerOrg: in.IssuerOrg, IssuerRevision: in.IssuerRevision,
		RevokedBefore: agentQueueTime(in.RevokedBefore), MaxReplays: api.AgentWorkMaxReplays, PageSize: api.AgentWorkFailurePageSize + 1}
	if in.BatchID != "" && !canonicalStateUUID(in.BatchID) || in.BeforeMessageID != "" && !canonicalStateUUID(in.BeforeMessageID) ||
		in.BeforeMessageID != "" && in.Operation != AgentListFailedWork || in.BeforeAttemptID < 0 ||
		in.BeforeAttemptID != 0 && in.Operation != AgentGetWorkFailure || in.Wait != 0 || in.ResumeID != "" ||
		(in.Operation == AgentReplayWork) != (in.ReplayGeneration != nil) || in.ReplayGeneration != nil && *in.ReplayGeneration < 0 {
		return p, ErrInvalidArgument
	}
	switch in.Operation {
	case AgentGetWorkFailure, AgentReplayWork:
		if len(in.MessageIDs) != 1 || !canonicalStateUUID(in.MessageIDs[0]) || in.BatchID != "" {
			return p, ErrInvalidArgument
		}
		p.MessageID = mustPgUUID(in.MessageIDs[0])
	case AgentListFailedWork, AgentReplayFailedBatch:
		if len(in.MessageIDs) > 0 || in.Operation == AgentReplayFailedBatch && in.BatchID == "" {
			return p, ErrInvalidArgument
		}
		p.BatchID = mustPgUUID(in.BatchID)
		p.BeforeMessageID = mustPgUUID(in.BeforeMessageID)
		if in.Operation == AgentReplayFailedBatch {
			p.PageSize = api.AgentWorkBatchSize
		}
	default:
		return p, ErrInvalidArgument
	}
	return p, nil
}

func readAgentFailures(ctx context.Context, tx pgx.Tx, in AgentQueueRequest, r sqlc.AgentQueueRouteRow) (AgentQueueResult, error) {
	var out AgentQueueResult
	p, err := agentFailureScope(in, r)
	if err != nil {
		return out, err
	}
	if in.BatchID != "" {
		if _, err = readAgentWork(ctx, tx, in, r); err != nil {
			return out, err
		}
	}
	q := sqlc.New()
	rows, err := q.AgentFailedWork(ctx, tx, p)
	if err != nil {
		return out, err
	}
	out = AgentQueueResult{Queue: in.Queue, Status: "listed", BatchID: in.BatchID}
	for n, row := range rows {
		if n == api.AgentWorkFailurePageSize {
			out.NextBeforeMessageID = out.Failures[n-1].MessageID
			break
		}
		f := AgentWorkFailure{MessageID: row.MessageID.String(), BatchID: row.BatchID, Position: row.PositionIndex,
			Status: row.State, Attempts: row.Attempts, ReplayGeneration: row.ReplayGeneration, Reason: row.Reason,
			Replayable: row.Blocked == "", Blocked: row.Blocked}
		if row.CompletedAt.Valid {
			t := row.CompletedAt.Time.UTC()
			f.FailedAt = &t
		}
		out.Failures = append(out.Failures, f)
	}
	if in.Operation == AgentListFailedWork {
		return out, nil
	}
	if len(rows) != 1 {
		return AgentQueueResult{}, ErrAgentWorkMissing
	}
	out.Status, out.MessageID = rows[0].State, rows[0].MessageID.String()
	history, err := q.AgentWorkFailureHistory(ctx, tx, sqlc.AgentWorkFailureHistoryParams{
		MessageID: p.MessageID, BeforeID: in.BeforeAttemptID, PageSize: api.AgentWorkFailurePageSize + 1})
	if err != nil {
		return AgentQueueResult{}, err
	}
	for n, h := range history {
		if n == api.AgentWorkFailurePageSize {
			out.NextBeforeAttemptID = out.History[n-1].ID
			break
		}
		out.History = append(out.History, AgentWorkFailureAttempt{ID: h.ID, ReplayGeneration: h.ReplayGeneration,
			Attempt: h.Attempt, Outcome: h.Outcome, Reason: h.Reason, FailedAt: h.FailedAt.Time.UTC()})
	}
	return out, nil
}

// Use the existing result-call ledger for both the daily admission budget
// and transport retries. A retry returns its original set of message IDs,
// even if new members of the batch have since failed.
func replayAgentFailures(ctx context.Context, tx pgx.Tx, in AgentQueueRequest, r sqlc.AgentQueueRouteRow, account Account) (AgentQueueResult, error) {
	var out AgentQueueResult
	p, err := agentFailureScope(in, r)
	if err != nil {
		return out, err
	}
	q := sqlc.New()
	clock, err := q.QueueLeaseClock(ctx, tx)
	if err != nil {
		return out, err
	}
	now := clock.Time.UTC()
	call, err := loadResultCall(ctx, tx, in, r, now)
	if err != nil {
		return out, err
	}
	if len(call.Receipt) > 0 {
		err = json.Unmarshal(call.Receipt, &out)
		return out, err
	}
	if in.BatchID != "" {
		if _, err = readAgentWork(ctx, tx, in, r); err != nil {
			return out, err
		}
	}
	rows, err := q.AgentFailedWork(ctx, tx, p)
	if err != nil {
		return out, err
	}
	if in.Operation == AgentReplayWork {
		if len(rows) != 1 {
			return out, ErrAgentWorkMissing
		}
		if *in.ReplayGeneration != rows[0].ReplayGeneration || rows[0].Blocked != "" {
			return out, ErrAgentReplayUnavailable
		}
	}
	out = AgentQueueResult{Queue: in.Queue, BatchID: in.BatchID, Status: "nothing_to_replay"}
	for _, row := range rows {
		if row.Blocked != "" {
			out.Skipped++
			continue
		}
		if err = replayAgentJob(ctx, tx, p, row, account); err != nil {
			return AgentQueueResult{}, err
		}
		out.MessageIDs = append(out.MessageIDs, row.MessageID.String())
		out.Status = "replayed"
	}
	if in.Operation == AgentReplayWork {
		out.MessageID = in.MessageIDs[0]
	}
	return out, saveResultCall(ctx, tx, call, out, now)
}

// Lock the source before its ledger row, as failure capture does. The
// eligible rows are plain agent submissions with no work-policy lanes.
func replayAgentJob(ctx context.Context, tx pgx.Tx, p sqlc.AgentFailedWorkParams, row sqlc.AgentFailedWorkRow, account Account) error {
	q := sqlc.New()
	i, err := q.LockQueueLeaseInvocation(ctx, tx, row.MessageID)
	if err != nil {
		return mapErr(err)
	}
	if i.State != row.State || i.AccountID != p.AccountID || i.AppID != p.AppID || i.QueueBindingID != p.BindingID ||
		i.Source != "queue" || i.ReplayGeneration != row.ReplayGeneration || i.WorkPolicyName.Valid || i.OperationID.Valid ||
		i.QuotaReserved || i.ReplayGeneration >= api.AgentWorkMaxReplays {
		return ErrAgentReplayUnavailable
	}
	clock, err := q.QueueLeaseClock(ctx, tx)
	if err != nil {
		return err
	}
	if i.DeadlineAt.Valid && !i.DeadlineAt.Time.After(clock.Time) || i.StartDeadlineAt.Valid && !i.StartDeadlineAt.Time.After(clock.Time) {
		return ErrAgentReplayUnavailable
	}
	// Check the actual bytes joining the backlog as well as the native cap.
	admission, ok := queueReplayAdmission(i.AppID.String(), i.AccountID.String(), account.Plan)
	if !ok {
		return ErrConflict
	}
	admission.Payload, admission.Headers = i.Payload, i.Headers
	if err = checkInvocationAdmissionDepthDB(ctx, tx, admission); err != nil {
		return err
	}
	if i.State == "failed" {
		n, err := q.StageFailedAgentWork(ctx, tx, sqlc.StageFailedAgentWorkParams{ID: i.ID, AccountID: i.AccountID, AppID: i.AppID,
			QueueBindingID: i.QueueBindingID, ReplayGeneration: i.ReplayGeneration})
		if err != nil {
			return err
		}
		if n != 1 {
			return ErrAgentReplayUnavailable
		}
	}
	ev, err := q.LockAgentFailureEvent(ctx, tx, sqlc.LockAgentFailureEventParams{SourceID: i.ID, AccountID: i.AccountID, AppID: i.AppID})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrAgentReplayUnavailable
	}
	if err != nil {
		return err
	}
	_, err = replayDeadLetterEventTx(ctx, tx, i.AccountID.String(), i.AppID.String(), deadLetterEventFromSQLC(ev),
		pgtype.Int8{Int64: row.ReplayGeneration, Valid: true})
	if errors.Is(err, ErrNotFound) {
		return ErrAgentReplayUnavailable
	}
	return err
}
