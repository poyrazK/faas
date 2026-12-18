package state

// ADR-20261215125900. A producer can link a new job to existing jobs.
// Links cannot be edited. An edge always points to an earlier submission.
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

var ErrAgentDependency = errors.New("prerequisite unavailable for this job. Use earlier jobs on this queue from the same submitting thread")

func enqueueAfter(ctx context.Context, tx pgx.Tx, in AgentQueueRequest, r sqlc.AgentQueueRouteRow, limits api.Limits, inv Invocation, now time.Time, producer pgtype.UUID) (AgentQueueResult, error) {
	var out AgentQueueResult
	ids, err := agentWorkIDs(in.MessageIDs, api.AgentWorkMaxDependencies)
	if err != nil || len(ids) == 0 {
		return out, ErrInvalidArgument
	}
	q := sqlc.New()
	locked, err := q.LockAgentPrerequisites(ctx, tx, sqlc.LockAgentPrerequisitesParams{
		Ids: ids, AccountID: mustPgUUID(in.AccountID), AppID: r.AppID, BindingID: r.BindingID})
	if err != nil {
		return out, err
	}
	parents, err := ownedAgentWorkRows(ctx, tx, in, r)
	if err != nil {
		return out, err
	}
	counts := make(map[pgtype.UUID]int32, len(locked))
	for _, row := range locked {
		counts[row.ID] = row.Dependents
	}
	links := sqlc.InsertAgentWorkDependenciesParams{PrerequisiteIds: ids, RemainingIds: []pgtype.UUID{}}
	for _, parent := range parents {
		expires := parent.CreatedAt.Time.Add(api.AgentQueueReplaySeconds * time.Second)
		if !links.ExpiresAt.Valid || expires.Before(links.ExpiresAt.Time) {
			links.ExpiresAt = agentQueueTime(expires)
		}
		if parent.FinishedAt.Valid || parent.JobState == "completed" {
			continue
		}
		switch parent.JobState {
		case "pending", "blocked", "dispatching", "failed", "dead_letter":
		default:
			return out, ErrAgentDependency
		}
		n, ok := counts[parent.MessageID]
		if !ok {
			return out, ErrAgentDependency
		}
		if n >= api.AgentWorkMaxDependents {
			return out, ErrQuotaExceeded
		}
		links.RemainingIds = append(links.RemainingIds, parent.MessageID)
	}
	// Reserve capacity just once, including the payload bytes. No lease
	// or attempt is consumed until the last prerequisite succeeds.
	in.Operation, in.MessageIDs = AgentEnqueue, nil
	job, err := enqueueAgentWork(ctx, tx, in, r, limits, inv, now, producer)
	if err != nil {
		return out, err
	}
	links.MessageID = mustPgUUID(job.MessageID)
	if err = q.InsertAgentWorkDependencies(ctx, tx, links); err != nil {
		return out, err
	}
	if len(links.RemainingIds) > 0 {
		n, err := q.HoldAgentWork(ctx, tx, links.MessageID)
		if err != nil {
			return out, err
		}
		if n != 1 {
			return out, ErrAgentDependency
		}
	}
	return job, nil
}

// Derive the producer from the current claim. Workers cannot request
// arbitrary parents, sibling jobs, artifact grants or transitive results.
func readClaimDependencies(ctx context.Context, tx pgx.Tx, in AgentQueueRequest, r sqlc.AgentQueueRouteRow) (AgentQueueResult, error) {
	var out AgentQueueResult
	if in.BatchID != "" || len(in.MessageIDs) != 0 || in.Wait != 0 || in.ResumeID != "" {
		return out, ErrInvalidArgument
	}
	inv, err := liveAgentWorkClaim(ctx, tx, in, r)
	if err != nil {
		return out, err
	}
	q := sqlc.New()
	submission, err := q.AgentWorkProducer(ctx, tx, mustPgUUID(inv.ID))
	if errors.Is(err, pgx.ErrNoRows) {
		return out, ErrAgentWorkMissing
	}
	if err != nil {
		return out, err
	}
	var owner AgentQueueRequest
	if err = json.Unmarshal(submission.Routing, &owner); err != nil {
		return out, err
	}
	if owner.AccountID != in.AccountID || owner.Operation != AgentEnqueue {
		return out, ErrAgentWorkMissing
	}
	// readWorkDependencies checks the binding ID on the child and parents.
	owner.Queue, owner.payloads = in.Queue, in.payloads
	owner.Operation, owner.MessageIDs, owner.After = AgentGetDependencyResults, []string{inv.ID}, in.After
	result, err := readWorkDependencies(ctx, tx, owner, r)
	if err != nil {
		return out, err
	}
	clock, err := q.QueueLeaseClock(ctx, tx)
	if err != nil {
		return out, err
	}
	if !inv.LeaseExpiresAt.After(clock.Time) {
		return out, ErrAgentQueueStale
	}
	return result, nil
}

func readWorkDependencies(ctx context.Context, tx pgx.Tx, in AgentQueueRequest, r sqlc.AgentQueueRouteRow) (AgentQueueResult, error) {
	var out AgentQueueResult
	if len(in.MessageIDs) != 1 || in.BatchID != "" || in.After < 0 || in.After > api.AgentWorkMaxDependencies {
		return out, ErrInvalidArgument
	}
	rows, err := ownedAgentWorkRows(ctx, tx, in, r)
	if err != nil {
		return out, err
	}
	child := rows[0]
	out = AgentQueueResult{Queue: in.Queue, MessageID: child.MessageID.String(), Status: agentWorkItem(child).Status}
	if len(child.PrerequisiteIds) == 0 {
		return out, nil
	}
	in.MessageIDs = make([]string, len(child.PrerequisiteIds))
	for i, id := range child.PrerequisiteIds {
		in.MessageIDs[i] = id.String()
	}
	parents, err := ownedAgentWorkRows(ctx, tx, in, r)
	if err != nil {
		return AgentQueueResult{}, err
	}
	for n, parent := range parents {
		if n < in.After {
			continue
		}
		item := AgentWorkItem{MessageID: parent.MessageID.String(), Position: n + 1, Status: parent.JobState, Attempt: int(parent.Attempts)}
		if parent.FinishedAt.Valid {
			item.Status = "completed"
		}
		if in.Operation == AgentGetDependencyResults {
			if item.Status != "completed" {
				return AgentQueueResult{}, ErrAgentDependency
			}
			item.Result, err = in.payloads.Open(ctx, "work-result", parent.ResultData, in.AccountID, item.MessageID)
			if err != nil {
				return AgentQueueResult{}, err
			}
		}
		out.Dependencies = append(out.Dependencies, item)
	}
	return out, nil
}
