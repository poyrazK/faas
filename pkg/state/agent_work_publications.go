package state

// ADR-20261215140800. Named publications belong to a particular attempt.
// They become visible with its successful acknowledgement in finishAgentWork.
import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var (
	ErrAgentPublicationConflict = errors.New("this output name already refers to another artifact on this claim")
	ErrAgentPublicationMissing  = errors.New("a staged file is unavailable. Retry the job and publish fresh outputs")
	outputName                  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)
)

type AgentWorkPublication struct {
	PublicationID string                    `json:"publication_id"`
	ProducerID    string                    `json:"producer_id"`
	ArtifactID    string                    `json:"artifact_id"`
	Name          string                    `json:"name"`
	Position      int                       `json:"position"`
	Receipt       *api.AgentArtifactReceipt `json:"receipt,omitempty"`
	ExpiresAt     *time.Time                `json:"expires_at,omitempty"`
	PublishedAt   *time.Time                `json:"published_at,omitempty"`
	ConsumerID    string                    `json:"consumer_id,omitempty"`
	ImportedAt    *time.Time                `json:"imported_at,omitempty"`
}

func ValidAgentOutputName(name string) bool {
	return len(name) <= api.AgentWorkOutputNameBytes && outputName.MatchString(name)
}

func liveAgentWorkClaim(ctx context.Context, tx pgx.Tx, in AgentQueueRequest, r sqlc.AgentQueueRouteRow) (Invocation, error) {
	claim, err := ownedAgentClaim(ctx, tx, in, r)
	if err != nil {
		return Invocation{}, err
	}
	var receipt AgentQueueResult
	if err = json.Unmarshal(claim.Receipt, &receipt); err != nil {
		return Invocation{}, err
	}
	inv, _, err := currentAgentLease(ctx, tx, claim, receipt)
	return inv, err
}

func stageWorkArtifact(ctx context.Context, tx pgx.Tx, in AgentQueueRequest, r sqlc.AgentQueueRouteRow) (AgentQueueResult, error) {
	var out AgentQueueResult
	if !ValidAgentOutputName(in.OutputName) || len(in.ArtifactIDs) != 1 || in.Wait != 0 || in.After != 0 ||
		in.ResumeID != "" || in.BatchID != "" || len(in.MessageIDs) != 0 {
		return out, ErrInvalidArgument
	}
	inv, err := liveAgentWorkClaim(ctx, tx, in, r)
	if err != nil {
		return out, err
	}
	refs, err := ownedAgentWorkFiles(ctx, tx, in, r, in.ArtifactIDs, 1)
	if err != nil {
		return out, err
	}
	q := sqlc.New()
	key := sqlc.StagedAgentWorkArtifactsParams{MessageID: mustPgUUID(inv.ID), ClaimID: mustPgUUID(in.ClaimID)}
	staged, err := q.StagedAgentWorkArtifacts(ctx, tx, key)
	if err != nil {
		return out, err
	}
	out = AgentQueueResult{Queue: in.Queue, MessageID: inv.ID, Status: "staged"}
	for _, file := range staged {
		if file.Name == in.OutputName {
			if file.ArtifactID != refs[0] {
				return AgentQueueResult{}, ErrAgentPublicationConflict
			}
			out.PublicationID = file.ID.String()
			return out, nil
		}
	}
	if len(staged) >= api.AgentWorkMaxPublications {
		return AgentQueueResult{}, ErrQuotaExceeded
	}
	id, err := q.StageAgentWorkArtifact(ctx, tx, sqlc.StageAgentWorkArtifactParams{
		MessageID: key.MessageID, ClaimID: key.ClaimID, ArtifactID: refs[0], Name: in.OutputName, Slot: int32(len(staged) + 1),
		AccountID: mustPgUUID(in.AccountID), AppID: r.AppID, OrgID: r.OrgID, BindingID: r.BindingID})
	if errors.Is(err, pgx.ErrNoRows) {
		return AgentQueueResult{}, ErrAgentWorkMissing
	}
	if err != nil {
		return AgentQueueResult{}, err
	}
	out.PublicationID = id.String()
	return out, nil
}

func listDependencyArtifacts(ctx context.Context, tx pgx.Tx, in AgentQueueRequest, r sqlc.AgentQueueRouteRow) (AgentQueueResult, error) {
	var out AgentQueueResult
	if in.After < 0 || in.After > api.AgentWorkMaxPublications*api.AgentWorkMaxDependencies ||
		in.BatchID != "" || len(in.MessageIDs) != 0 || len(in.ArtifactIDs) != 0 || in.Wait != 0 || in.ResumeID != "" {
		return out, ErrInvalidArgument
	}
	inv, err := liveAgentWorkClaim(ctx, tx, in, r)
	if err != nil {
		return out, err
	}
	q := sqlc.New()
	rows, err := q.ListAgentDependencyArtifacts(ctx, tx, sqlc.ListAgentDependencyArtifactsParams{
		ClaimID: mustPgUUID(in.ClaimID), MessageID: mustPgUUID(inv.ID), AfterSlot: int32(in.After), PageSize: api.AgentArtifactPageSize + 1})
	if err != nil {
		return out, err
	}
	out = AgentQueueResult{Queue: in.Queue, MessageID: inv.ID, Status: "ready"}
	for _, row := range rows {
		if len(out.Artifacts) == api.AgentArtifactPageSize {
			out.NextAfter = out.Artifacts[len(out.Artifacts)-1].Position
			break
		}
		var receipt api.AgentArtifactReceipt
		if err = json.Unmarshal(row.Receipt, &receipt); err != nil {
			return AgentQueueResult{}, err
		}
		expires := row.ExpiresAt.Time.UTC()
		out.Artifacts = append(out.Artifacts, AgentWorkPublication{
			PublicationID: row.PublicationID.String(), ProducerID: row.ProducerID.String(), ArtifactID: row.ArtifactID.String(),
			Name: row.Name, Position: int(row.PositionIndex), Receipt: &receipt, ExpiresAt: &expires})
	}
	clock, err := q.QueueLeaseClock(ctx, tx)
	if err != nil {
		return AgentQueueResult{}, err
	}
	if !inv.LeaseExpiresAt.After(clock.Time) {
		return AgentQueueResult{}, ErrAgentQueueStale
	}
	return out, nil
}

// Only the submitting thread can inspect the graph. A worker receives no
// information about siblings, their sandbox paths, or other consumers.
func readArtifactLineage(ctx context.Context, tx pgx.Tx, in AgentQueueRequest, r sqlc.AgentQueueRouteRow) (AgentQueueResult, error) {
	var out AgentQueueResult
	if len(in.MessageIDs) != 1 || in.BatchID != "" || in.After < 0 || in.After > math.MaxInt32 || in.ClaimID != "" {
		return out, ErrInvalidArgument
	}
	ids, err := agentWorkIDs(in.ArtifactIDs, 1)
	if err != nil {
		return out, err
	}
	after := in.After
	in.After = 0
	jobs, err := ownedAgentWorkRows(ctx, tx, in, r)
	if err != nil {
		return out, err
	}
	p := sqlc.AgentWorkArtifactLineageParams{MessageID: jobs[0].MessageID, AfterRow: int32(after), PageSize: api.AgentArtifactPageSize + 1}
	if len(ids) > 0 {
		p.ArtifactID = ids[0]
	}
	rows, err := sqlc.New().AgentWorkArtifactLineage(ctx, tx, p)
	if err != nil {
		return out, err
	}
	out = AgentQueueResult{Queue: in.Queue, MessageID: p.MessageID.String(), Status: agentWorkItem(jobs[0]).Status}
	for i, row := range rows {
		if i == api.AgentArtifactPageSize {
			out.NextAfter = after + i
			break
		}
		published := row.PublishedAt.Time.UTC()
		item := AgentWorkPublication{PublicationID: row.ID.String(), ProducerID: out.MessageID, Name: row.Name,
			ArtifactID: row.ArtifactID.String(), Position: after + i + 1, PublishedAt: &published}
		if row.ConsumerID.Valid {
			imported := row.ImportedAt.Time.UTC()
			item.ConsumerID, item.ImportedAt = row.ConsumerID.String(), &imported
		}
		out.Artifacts = append(out.Artifacts, item)
	}
	return out, nil
}
