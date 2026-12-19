package state

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func resultCallByKey(ctx context.Context, tx pgx.Tx, in AgentQueueRequest) (sqlc.AgentResultCall, error) {
	return sqlc.New().AgentResultCallByKey(ctx, tx, sqlc.AgentResultCallByKeyParams{
		EndpointID: mustPgUUID(in.EndpointID), ThreadID: in.ThreadID, ToolCallID: in.CallID})
}

// Both call tables share the account admission lock and the same RAP key
// namespace. Include the live binding in the digest so replay cannot follow
// a queue name to a replacement binding.
func loadResultCall(ctx context.Context, tx pgx.Tx, in AgentQueueRequest, r sqlc.AgentQueueRouteRow, now time.Time) (sqlc.AgentResultCall, error) {
	var call sqlc.AgentResultCall
	// Payload is a non-omitempty RawMessage. A parked wait writes nil as
	// JSON null and the waiter reads it back as the four bytes "null".
	if bytes.Equal(in.Payload, []byte("null")) {
		in.Payload = nil
	}
	// This routing record is replayed as a wait, cancellation or recovery
	// selector. Reject content even from callers outside the tool decoder.
	if in.Payload != nil || in.Items != nil || in.Result != nil || in.Checkpoint != nil || in.ResultSchema != nil ||
		in.Reason != "" || in.OutputName != "" || in.RequiredArtifacts != nil || in.InputArtifactIDs != nil || in.ArtifactIDs != nil {
		return call, ErrInvalidArgument
	}
	raw, err := json.Marshal(in)
	if err != nil || len(raw) > 4096 {
		return call, ErrInvalidArgument
	}
	// AgentQueueRoute matches this digest against routing and uuid_send(b.id)
	// before we verify the caller's actual request here.
	hash := sha256.Sum256(append(raw, r.BindingID.Bytes[:]...))
	call, err = resultCallByKey(ctx, tx, in)
	if err == nil {
		if !call.IssuedAt.Time.After(in.RevokedBefore) || !bytes.Equal(hash[:], call.RequestHash) {
			return call, ErrAgentQueueCall
		}
		if in.ResumeID != "" && (call.ID.String() != in.ResumeID || !call.NextAttemptAt.Valid) {
			return call, ErrNotFound
		}
		return call, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return call, err
	}
	// A receipt swept between route lookup and row lock cannot authorize
	// a new mutation against a queue chosen by the old receipt.
	if in.ResumeID != "" || r.ReceiptReplay {
		return call, ErrNotFound
	}
	q := sqlc.New()
	if _, e := poolCall(ctx, tx, in); e == nil {
		return call, ErrAgentQueueCall
	} else if !errors.Is(e, pgx.ErrNoRows) {
		return call, e
	}
	_, err = q.AgentQueueCallByKey(ctx, tx, sqlc.AgentQueueCallByKeyParams{EndpointID: mustPgUUID(in.EndpointID), ThreadID: in.ThreadID, ToolCallID: in.CallID})
	if err == nil {
		return call, ErrAgentQueueCall
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return call, err
	}
	deadline, err := agentQueueDeadline(ctx, tx, in, now)
	if err != nil {
		return call, err
	}
	return q.InsertAgentResultCall(ctx, tx, sqlc.InsertAgentResultCallParams{
		AccountID: mustPgUUID(in.AccountID), EndpointID: mustPgUUID(in.EndpointID), ThreadID: in.ThreadID,
		ToolCallID: in.CallID, Operation: in.Operation, IssuedAt: agentQueueTime(in.IssuedAt),
		RequestHash: hash[:], Routing: raw, WaitUntil: deadline})
}

func agentResultWrite(ctx context.Context, tx pgx.Tx, in AgentQueueRequest, r sqlc.AgentQueueRouteRow) (AgentQueueResult, error) {
	var out AgentQueueResult
	if in.Wait < 0 || in.Wait > api.AgentQueueWaitMaxSeconds || in.Operation != AgentWaitForResults && in.Wait != 0 ||
		in.Mode != "" && in.Mode != "all" && in.Mode != "any" {
		return out, ErrInvalidArgument
	}
	clock, err := sqlc.New().QueueLeaseClock(ctx, tx)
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
	if call.NextAttemptAt.Valid && in.ResumeID == "" {
		return AgentQueueResult{Status: "waiting"}, nil
	}
	out, err = readAgentWork(ctx, tx, in, r)
	if err != nil {
		return out, err
	}
	switch {
	case in.Operation == AgentCancelBatch || in.Operation == AgentCancelWork:
		out, err = cancelAgentWork(ctx, tx, in, r)
		if err != nil {
			return out, err
		}
	case out.Summary.Terminal == out.Summary.Total || in.Mode == "any" && out.Summary.Terminal > 0:
		out.Status = "ready"
	case call.WaitUntil.Valid && now.Before(call.WaitUntil.Time):
		out.Status = "waiting"
	default:
		out.Status = "timeout"
	}
	return out, saveResultCall(ctx, tx, call, out, now)
}

func cancelAgentWork(ctx context.Context, tx pgx.Tx, in AgentQueueRequest, r sqlc.AgentQueueRouteRow) (AgentQueueResult, error) {
	q := sqlc.New()
	p := sqlc.CancelAgentWorkParams{AccountID: mustPgUUID(in.AccountID), AppID: r.AppID, BindingID: r.BindingID}
	if in.Operation == AgentCancelWork {
		p.MessageID = mustPgUUID(in.MessageIDs[0])
	} else {
		p.BatchID = mustPgUUID(in.BatchID)
	}
	if err := q.LockAgentCancellationHolds(ctx, tx, sqlc.LockAgentCancellationHoldsParams{
		BatchID: p.BatchID, MessageID: p.MessageID}); err != nil {
		return AgentQueueResult{}, err
	}
	ids, err := q.CancelAgentWork(ctx, tx, p)
	if err != nil {
		return AgentQueueResult{}, err
	}
	for _, id := range ids {
		if err := q.DeleteQueueLeaseReceipt(ctx, tx, id); err != nil {
			return AgentQueueResult{}, err
		}
	}
	if in.Operation == AgentCancelWork {
		out := AgentQueueResult{Queue: in.Queue, MessageID: in.MessageIDs[0], Status: "unchanged"}
		if len(ids) > 0 {
			out.Status = "cancelled"
		}
		return out, nil
	}
	out, err := readAgentWork(ctx, tx, in, r)
	out.Status = "cancelled"
	return out, err
}

// A wake carries terminal IDs and counts only. Retain its exact receipt
// until inbox delivery is acknowledged, even if more jobs finish meanwhile.
func saveResultCall(ctx context.Context, tx pgx.Tx, call sqlc.AgentResultCall, out AgentQueueResult, now time.Time) error {
	p := sqlc.SaveAgentResultCallParams{ID: call.ID}
	if out.Status == "waiting" {
		next, err := nextAgentQueueWait(ctx, tx, call.AccountID, call.NextAttemptAt.Valid, now, call.WaitUntil.Time)
		if err != nil {
			return err
		}
		p.NextAttemptAt = next
	} else {
		raw, err := json.Marshal(out)
		if err != nil {
			return err
		}
		p.Receipt = raw
		if call.NextAttemptAt.Valid {
			p.NextAttemptAt = agentQueueTime(now.Add(10 * time.Second))
		}
	}
	return sqlc.New().SaveAgentResultCall(ctx, tx, p)
}
