package state

// ADR-20261214201500. A work item indexes a native invocation. The
// submitting thread can also grant a dependent worker access to the
// JSON result for the duration of its claim (ADR-20261215125900).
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

var (
	ErrAgentWorkMissing  = errors.New("work unavailable for this queue and submitting thread")
	ErrAgentWorkArtifact = errors.New("use live artifact IDs owned by the calling thread")
)

type AgentWorkItem struct {
	MessageID         string          `json:"message_id"`
	Position          int             `json:"position"`
	Status            string          `json:"status"`
	Attempt           int             `json:"attempt"`
	Result            json.RawMessage `json:"result,omitempty"`
	ArtifactIDs       []string        `json:"artifact_ids,omitempty"`
	SharedArtifactIDs []string        `json:"shared_artifact_ids,omitempty"`
	FinishedAt        *time.Time      `json:"finished_at,omitempty"`
}

type AgentWorkSummary struct {
	Total       int `json:"total"`
	Terminal    int `json:"terminal"`
	Pending     int `json:"pending"`
	Blocked     int `json:"blocked,omitempty"`
	InFlight    int `json:"in_flight"`
	Completed   int `json:"completed"`
	DeadLetter  int `json:"dead_letter"`
	Failed      int `json:"failed"`
	Cancelled   int `json:"cancelled"`
	Unavailable int `json:"unavailable"`
}

func validateAgentEnqueue(in AgentQueueRequest) error {
	if in.InputArtifactIDs != nil && len(in.InputArtifactIDs) != max(1, len(in.Items)) {
		return ErrInvalidArgument
	}
	if in.Operation == AgentEnqueueAfter {
		if len(in.MessageIDs) == 0 || in.BatchID != "" || in.Wait != 0 || in.ResumeID != "" {
			return ErrInvalidArgument
		}
		if _, err := agentWorkIDs(in.MessageIDs, api.AgentWorkMaxDependencies); err != nil {
			return err
		}
	}
	if in.Operation == AgentEnqueue || in.Operation == AgentEnqueueAfter {
		if len(in.Items) != 0 || !json.Valid(in.Payload) {
			return ErrInvalidArgument
		}
		return nil
	}
	if len(in.Items) == 0 || len(in.Items) > api.AgentWorkBatchSize || in.Payload != nil {
		return ErrInvalidArgument
	}
	total := 0
	for _, item := range in.Items {
		total += len(item)
		if len(item) > api.AgentQueuePayloadBytes || total > api.AgentWorkBatchBytes || !json.Valid(item) {
			return ErrAgentQueuePayload
		}
	}
	return nil
}

// Admission counts see earlier inserts in this transaction. Any rejected
// member rolls back the enqueue receipt and every invocation in the batch.
func enqueueAgentWork(ctx context.Context, tx pgx.Tx, in AgentQueueRequest, r sqlc.AgentQueueRouteRow, limits api.Limits, inv Invocation, now time.Time, producer pgtype.UUID) (AgentQueueResult, error) {
	payloads := in.Items
	if in.Operation == AgentEnqueue {
		payloads = []json.RawMessage{in.Payload}
	}
	out := AgentQueueResult{Queue: in.Queue, Status: "queued", BatchID: producer.String()}
	for i, body := range payloads {
		inv.Payload = body
		job, err := enqueueAgentMessage(ctx, tx, r, limits, inv, now)
		if err != nil {
			return AgentQueueResult{}, err
		}
		err = sqlc.New().InsertAgentWorkItem(ctx, tx, sqlc.InsertAgentWorkItemParams{
			MessageID: mustPgUUID(job.MessageID), ProducerID: producer, PositionIndex: int32(i + 1)})
		if err != nil {
			return AgentQueueResult{}, err
		}
		if in.InputArtifactIDs != nil {
			if err := attachAgentWorkInputs(ctx, tx, in, r, job.MessageID, in.InputArtifactIDs[i]); err != nil {
				return AgentQueueResult{}, err
			}
		}
		if in.ResultSchema != nil || len(in.RequiredArtifacts) > 0 {
			schema, err := in.payloads.Seal("result-schema", in.ResultSchema, api.AgentWorkSchemaBytes, in.AccountID, job.MessageID)
			if err != nil {
				return AgentQueueResult{}, err
			}
			err = sqlc.New().InsertAgentWorkContract(ctx, tx, sqlc.InsertAgentWorkContractParams{
				MessageID: mustPgUUID(job.MessageID), ResultSchema: schema, RequiredArtifacts: in.RequiredArtifacts})
			if err != nil {
				return AgentQueueResult{}, err
			}
		}
		if in.Operation == AgentEnqueue {
			return job, nil
		}
		out.MessageIDs = append(out.MessageIDs, job.MessageID)
	}
	return out, nil
}

func agentWorkIDs(ids []string, limit int) ([]pgtype.UUID, error) {
	if len(ids) > limit {
		return nil, ErrInvalidArgument
	}
	values := make([]pgtype.UUID, 0, len(ids))
	seen := make(map[pgtype.UUID]bool, len(ids))
	for _, id := range ids {
		if !canonicalStateUUID(id) {
			return nil, ErrInvalidArgument
		}
		value := mustPgUUID(id)
		if seen[value] {
			return nil, ErrInvalidArgument
		}
		seen[value] = true
		values = append(values, value)
	}
	return values, nil
}

func finishAgentWork(ctx context.Context, tx pgx.Tx, in AgentQueueRequest, r sqlc.AgentQueueRouteRow, id string) error {
	if len(in.Result) > api.AgentWorkResultBytes || in.Result != nil && !json.Valid(in.Result) || in.ShareArtifacts && len(in.ArtifactIDs) == 0 {
		return ErrInvalidArgument
	}
	refs, err := ownedAgentWorkFiles(ctx, tx, in, r, in.ArtifactIDs, api.AgentWorkResultArtifacts)
	if err != nil {
		return err
	}
	q := sqlc.New()
	result, err := in.payloads.Seal("work-result", in.Result, api.AgentWorkResultBytes, in.AccountID, id)
	if err != nil {
		return err
	}
	n, err := q.FinishAgentWork(ctx, tx, sqlc.FinishAgentWorkParams{MessageID: mustPgUUID(id),
		AccountID: mustPgUUID(in.AccountID), AppID: r.AppID, BindingID: r.BindingID, OrgID: r.OrgID,
		ResultData: result, ArtifactIds: refs})
	// Preserve plain acks for native producers and pre-migration messages.
	if err == nil && n == 0 && (in.Result != nil || len(refs) > 0) {
		return ErrAgentWorkMissing
	}
	if err == nil && n > 0 {
		valid, e := q.PublishAgentWorkArtifacts(ctx, tx, sqlc.PublishAgentWorkArtifactsParams{
			MessageID: mustPgUUID(id), ClaimID: mustPgUUID(in.ClaimID)})
		if e != nil {
			return e
		}
		if !valid {
			return ErrAgentPublicationMissing
		}
	}
	if err == nil && in.ShareArtifacts {
		return shareAgentWorkOutputs(ctx, tx, id, refs)
	}
	return err
}

func workSelector(in AgentQueueRequest, r sqlc.AgentQueueRouteRow) (sqlc.AgentWorkRowsParams, error) {
	p := sqlc.AgentWorkRowsParams{AccountID: mustPgUUID(in.AccountID), AppID: r.AppID, OrgID: r.OrgID,
		BindingID: r.BindingID, QueueName: in.Queue, EndpointID: mustPgUUID(in.EndpointID), ThreadID: in.ThreadID}
	if (in.BatchID == "") == (len(in.MessageIDs) == 0) || in.After < 0 || in.After > api.AgentWorkBatchSize {
		return p, ErrInvalidArgument
	}
	p.WithProgress = in.Operation == AgentGetWorkProgress
	p.RequireLive = p.WithProgress || in.Operation == AgentEnqueueAfter || in.Operation == AgentGetWorkDependencies ||
		in.Operation == AgentGetDependencyResults || in.Operation == AgentCancelWork || in.Operation == AgentGetArtifactLineage
	if (in.Operation == AgentGetWorkResult || p.WithProgress || in.Operation == AgentCancelWork) && len(in.MessageIDs) != 1 ||
		(in.Operation == AgentGetBatch || in.Operation == AgentCancelBatch) && in.BatchID == "" {
		return p, ErrInvalidArgument
	}
	if in.BatchID != "" {
		if !canonicalStateUUID(in.BatchID) {
			return p, ErrInvalidArgument
		}
		p.BatchID = mustPgUUID(in.BatchID)
	}
	ids, err := agentWorkIDs(in.MessageIDs, api.AgentWorkBatchSize)
	p.Ids = ids
	return p, err
}

func ownedAgentWorkRows(ctx context.Context, tx pgx.Tx, in AgentQueueRequest, r sqlc.AgentQueueRouteRow) ([]sqlc.AgentWorkRowsRow, error) {
	p, err := workSelector(in, r)
	if err != nil {
		return nil, err
	}
	rows, err := sqlc.New().AgentWorkRows(ctx, tx, p)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 || len(in.MessageIDs) > 0 && len(rows) != len(in.MessageIDs) {
		return nil, ErrAgentWorkMissing
	}
	for _, row := range rows {
		var owner AgentQueueRequest
		if !row.IssuedAt.Time.After(in.RevokedBefore) || json.Unmarshal(row.Routing, &owner) != nil ||
			owner.IssuerAccount != in.IssuerAccount || owner.IssuerOrg != in.IssuerOrg || owner.IssuerRevision != in.IssuerRevision {
			return nil, ErrAgentWorkMissing
		}
	}
	return rows, nil
}

func readAgentWork(ctx context.Context, tx pgx.Tx, in AgentQueueRequest, r sqlc.AgentQueueRouteRow) (AgentQueueResult, error) {
	rows, err := ownedAgentWorkRows(ctx, tx, in, r)
	if err != nil {
		return AgentQueueResult{}, err
	}
	out := AgentQueueResult{Queue: in.Queue, Status: "pending", BatchID: in.BatchID, Summary: &AgentWorkSummary{Total: len(rows)}}
	for _, row := range rows {
		if in.Operation == AgentGetWorkProgress {
			return producerWorkProgress(in.Queue, row), nil
		}
		item := agentWorkItem(row)
		if out.Summary.add(item.Status) && in.Operation == AgentWaitForResults {
			out.MessageIDs = append(out.MessageIDs, item.MessageID)
		}
		if in.Operation == AgentGetWorkResult || in.Operation == AgentGetBatch && item.Position > in.After {
			item.Result, err = in.payloads.Open(ctx, "work-result", row.ResultData, in.AccountID, item.MessageID)
			if err != nil {
				return AgentQueueResult{}, err
			}
			out.Items = append(out.Items, item)
		}
	}
	if out.Summary.Terminal == len(rows) {
		out.Status = "ready"
	}
	if in.Operation == AgentGetWorkResult {
		out.MessageID, out.Status = out.Items[0].MessageID, out.Items[0].Status
		out.Summary = nil
	}
	return out, listAgentWorkOutputs(ctx, tx, in, out.Items)
}

func agentWorkItem(row sqlc.AgentWorkRowsRow) AgentWorkItem {
	item := AgentWorkItem{MessageID: row.MessageID.String(), Position: int(row.PositionIndex), Status: row.JobState, Attempt: int(row.Attempts)}
	// Successful worker outputs survive normal invocation history cleanup.
	if row.FinishedAt.Valid {
		t := row.FinishedAt.Time.UTC()
		item.Status, item.FinishedAt = "completed", &t
		for _, ref := range row.ArtifactIds {
			item.ArtifactIDs = append(item.ArtifactIDs, ref.String())
		}
	}
	return item
}

func (s *AgentWorkSummary) add(status string) bool {
	switch status {
	case "blocked":
		s.Blocked++
		s.Pending++
		return false
	case "pending":
		s.Pending++
		return false
	case "dispatching", "running":
		s.InFlight++
		return false
	case "completed":
		s.Completed++
	case "dead_letter":
		s.DeadLetter++
	case "cancelled":
		s.Cancelled++
	case "unavailable":
		s.Unavailable++
	default:
		s.Failed++
	}
	s.Terminal++
	return true
}
