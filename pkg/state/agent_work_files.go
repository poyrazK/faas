package state

// ADR-20261215071800. Only file owners can offer work inputs or outputs.
// Recipients are derived from a live claim or the original enqueue receipt.
import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func ownedAgentWorkFiles(ctx context.Context, tx pgx.Tx, in AgentQueueRequest, r sqlc.AgentQueueRouteRow, ids []string, limit int) ([]pgtype.UUID, error) {
	refs, err := agentWorkIDs(ids, limit)
	if err != nil {
		return nil, err
	}
	for _, ref := range refs {
		ok, err := sqlc.New().AgentWorkArtifactOwned(ctx, tx, sqlc.AgentWorkArtifactOwnedParams{
			ID: ref, AccountID: mustPgUUID(in.AccountID), AppID: r.AppID, EndpointID: mustPgUUID(in.EndpointID),
			ThreadID: in.ThreadID, IssuerOrg: in.IssuerOrg, IssuerAccount: in.IssuerAccount, IssuerRevision: in.IssuerRevision})
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, ErrAgentWorkArtifact
		}
	}
	return refs, nil
}

func attachAgentWorkInputs(ctx context.Context, tx pgx.Tx, in AgentQueueRequest, r sqlc.AgentQueueRouteRow, id string, ids []string) error {
	refs, err := ownedAgentWorkFiles(ctx, tx, in, r, ids, api.AgentWorkInputArtifacts)
	if err != nil {
		return err
	}
	return insertAgentWorkFiles(ctx, tx, refs, sqlc.InsertAgentWorkFileParams{MessageID: mustPgUUID(id), Direction: "input"})
}

func insertAgentWorkFiles(ctx context.Context, tx pgx.Tx, refs []pgtype.UUID, p sqlc.InsertAgentWorkFileParams) error {
	for i, ref := range refs {
		p.ArtifactID, p.PositionIndex = ref, int32(i+1)
		if err := sqlc.New().InsertAgentWorkFile(ctx, tx, p); err != nil {
			return err
		}
	}
	return nil
}

// The reader view matches the current native attempt and receipt. Rebinding
// on redelivery never revives sandbox actions queued by an earlier claim.
func bindAgentWorkInputs(ctx context.Context, tx pgx.Tx, in AgentQueueRequest, c sqlc.AgentQueueCall, id string) ([]string, error) {
	refs, err := sqlc.New().BindAgentWorkInputs(ctx, tx, sqlc.BindAgentWorkInputsParams{
		MessageID: mustPgUUID(id), AccountID: c.AccountID, AppID: c.AppID, OrgID: c.OrgID, BindingID: c.BindingID, ClaimID: c.ID,
		IssuerOrg: in.IssuerOrg, IssuerAccount: in.IssuerAccount, IssuerRevision: in.IssuerRevision})
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, ref := range refs {
		ids = append(ids, ref.String())
	}
	return ids, nil
}

func shareAgentWorkOutputs(ctx context.Context, tx pgx.Tx, id string, refs []pgtype.UUID) error {
	producer, err := sqlc.New().AgentWorkProducer(ctx, tx, mustPgUUID(id))
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrAgentWorkMissing
	}
	if err != nil {
		return err
	}
	var owner AgentQueueRequest
	if err = json.Unmarshal(producer.Routing, &owner); err != nil {
		return err
	}
	return insertAgentWorkFiles(ctx, tx, refs, sqlc.InsertAgentWorkFileParams{
		MessageID: mustPgUUID(id), Direction: "output", ReaderCallID: producer.ID,
		IssuerOrg: owner.IssuerOrg, IssuerAccount: owner.IssuerAccount, IssuerRevision: owner.IssuerRevision})
}

// Historical references stay in artifact_ids. Report currently readable
// outputs separately so deletion or expiry is visible to the producer.
func listAgentWorkOutputs(ctx context.Context, tx pgx.Tx, in AgentQueueRequest, items []AgentWorkItem) error {
	var ids []pgtype.UUID
	byID := make(map[pgtype.UUID]*AgentWorkItem, len(items))
	for i := range items {
		if len(items[i].ArtifactIDs) == 0 {
			continue
		}
		id := mustPgUUID(items[i].MessageID)
		ids = append(ids, id)
		byID[id] = &items[i]
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := sqlc.New().AgentSharedWorkOutputs(ctx, tx, sqlc.AgentSharedWorkOutputsParams{
		MessageIds: ids, EndpointID: mustPgUUID(in.EndpointID), ThreadID: in.ThreadID,
		IssuerOrg: in.IssuerOrg, IssuerAccount: in.IssuerAccount, IssuerRevision: in.IssuerRevision})
	if err != nil {
		return err
	}
	for _, row := range rows {
		item := byID[row.MessageID]
		item.SharedArtifactIDs = append(item.SharedArtifactIDs, row.ArtifactID.String())
	}
	return nil
}
