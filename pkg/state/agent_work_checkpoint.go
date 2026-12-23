package state

// ADR-20261215113800. A checkpoint belongs to the job, not a worker.
// Its bytes are visible only through a current lease on that job.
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

var ErrAgentCheckpointConflict = errors.New("checkpoint changed or already cleared. Read the current checkpoint and use its progress.version")

type AgentWorkProgress struct {
	Version   int64      `json:"version"`
	Completed int32      `json:"completed"`
	Total     int32      `json:"total"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
}

func checkpointProgress(version int64, completed, total int32, at pgtype.Timestamptz) *AgentWorkProgress {
	p := &AgentWorkProgress{Version: version, Completed: completed, Total: total}
	if at.Valid {
		t := at.Time.UTC()
		p.UpdatedAt = &t
	}
	return p
}

func producerWorkProgress(queue string, row sqlc.AgentWorkRowsRow) AgentQueueResult {
	out := AgentQueueResult{Queue: queue, MessageID: row.MessageID.String(), Status: row.JobState, Attempt: int(row.Attempts)}
	if row.FinishedAt.Valid {
		out.Status = "completed"
	}
	out.Progress = checkpointProgress(row.CheckpointVersion, row.CheckpointCompleted, row.CheckpointTotal, row.CheckpointUpdatedAt)
	return out
}

func validateWorkCheckpoint(in AgentQueueRequest) error {
	if in.Wait != 0 || in.ResumeID != "" || in.BatchID != "" || len(in.MessageIDs) != 0 {
		return ErrInvalidArgument
	}
	if in.Operation == AgentGetWorkCheckpoint {
		if in.IfVersion != nil || in.Checkpoint != nil || in.Completed != 0 || in.Total != 0 {
			return ErrInvalidArgument
		}
		return nil
	}
	if in.IfVersion == nil || *in.IfVersion < 0 {
		return ErrInvalidArgument
	}
	if in.Operation == AgentClearWorkCheckpoint {
		if in.Checkpoint != nil || in.Completed != 0 || in.Total != 0 {
			return ErrInvalidArgument
		}
		return nil
	}
	if in.Operation != AgentCheckpointWork || in.Total <= 0 || in.Completed < 0 || in.Completed > in.Total ||
		len(in.Checkpoint) < 2 || len(in.Checkpoint) > api.AgentWorkCheckpointBytes || in.Checkpoint[0] != '{' || !json.Valid(in.Checkpoint) {
		return ErrInvalidArgument
	}
	return nil
}

func agentWorkCheckpoint(ctx context.Context, tx pgx.Tx, in AgentQueueRequest, route sqlc.AgentQueueRouteRow) (AgentQueueResult, error) {
	var out AgentQueueResult
	if err := validateWorkCheckpoint(in); err != nil {
		return out, err
	}
	claim, err := ownedAgentClaim(ctx, tx, in, route)
	if err != nil {
		return out, err
	}
	var receipt AgentQueueResult
	if err = in.decodeReceipt(ctx, claim, &receipt); err != nil {
		return out, err
	}
	inv, _, err := currentAgentLease(ctx, tx, claim, receipt)
	if err != nil {
		return out, err
	}
	q := sqlc.New()
	id := mustPgUUID(inv.ID)
	cur, err := q.LockAgentWorkCheckpoint(ctx, tx, sqlc.LockAgentWorkCheckpointParams{
		MessageID: id, AccountID: claim.AccountID, AppID: route.AppID, OrgID: route.OrgID, BindingID: route.BindingID})
	if errors.Is(err, pgx.ErrNoRows) {
		return out, ErrAgentWorkMissing
	}
	if err != nil {
		return out, err
	}
	out = AgentQueueResult{Queue: in.Queue, MessageID: inv.ID}
	if in.Operation == AgentGetWorkCheckpoint {
		// A wait for the work row can outlast the lease.
		clock, err := q.QueueLeaseClock(ctx, tx)
		if err != nil {
			return AgentQueueResult{}, err
		}
		if !inv.LeaseExpiresAt.After(clock.Time) {
			return AgentQueueResult{}, ErrAgentQueueStale
		}
		out.Progress = checkpointProgress(cur.Version, cur.Completed, cur.Total, cur.UpdatedAt)
		out.Status = "empty"
		if len(cur.StateData) > 0 {
			out.Status = "restored"
			out.Checkpoint, err = in.payloads.Open(ctx, "checkpoint", cur.StateData, in.AccountID, inv.ID)
			if err != nil {
				return AgentQueueResult{}, err
			}
		}
		return out, nil
	}
	if *in.IfVersion != cur.Version || in.Operation == AgentClearWorkCheckpoint && len(cur.StateData) == 0 {
		return AgentQueueResult{}, ErrAgentCheckpointConflict
	}
	checkpoint, err := in.payloads.Seal("checkpoint", in.Checkpoint, 1024, in.AccountID, inv.ID)
	if err != nil {
		return out, err
	}
	saved, err := q.PutAgentWorkCheckpoint(ctx, tx, sqlc.PutAgentWorkCheckpointParams{
		MessageID: id, IfVersion: cur.Version, StateData: checkpoint, Completed: in.Completed, Total: in.Total})
	if errors.Is(err, pgx.ErrNoRows) {
		return AgentQueueResult{}, ErrAgentQueueStale
	}
	if err != nil {
		return AgentQueueResult{}, err
	}
	out.Status = "checkpointed"
	if in.Operation == AgentClearWorkCheckpoint {
		out.Status = "cleared"
	}
	out.Progress = checkpointProgress(saved.Version, in.Completed, in.Total, saved.UpdatedAt)
	return out, nil
}
