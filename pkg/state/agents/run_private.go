package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// RunPrivateDial is a private connection or request of the hosted agent run
// vmmd attests on a node and instance (ADR-20261230130000 §2).
type RunPrivateDial struct {
	RunID, AccountID, NodeID, Instance string
	App, Environment                   string
	Service, Connector                 string
}

// RunPrivateAccess is what the dial's run may do now.
type RunPrivateAccess struct {
	AgentName string
	// Private is what the run's version names, never nil.
	Private *api.AgentPrivateAccess
	// Taint is what brought the run outside content, empty for none.
	Taint string
	// Acted says the run may already have changed something.
	Acted bool
	// AppID is the dial's app, empty when the account has none of that name.
	AppID string
}

// RunPrivateAccess reads the access of the dial's run. ErrNotFound means the
// caller is not a live run that may have any.
func (s *Store) RunPrivateAccess(ctx context.Context, d RunPrivateDial) (RunPrivateAccess, error) {
	if !isUUID(d.RunID) || !isUUID(d.AccountID) {
		return RunPrivateAccess{}, ErrNotFound
	}
	row, err := s.q.AgentRunPrivateAccess(ctx, s.pool, sqlc.AgentRunPrivateAccessParams{RunID: d.RunID, AccountID: d.AccountID,
		NodeID: d.NodeID, InstanceID: d.Instance, AppSlug: d.App, TaintInput: api.AgentRunTaintInput, TaintGithub: api.AgentRunTaintGitHub})
	if errors.Is(err, pgx.ErrNoRows) {
		return RunPrivateAccess{}, ErrNotFound
	}
	if err != nil {
		return RunPrivateAccess{}, fmt.Errorf("read agent run private access: %w", err)
	}
	out := RunPrivateAccess{AgentName: row.AgentName, Private: &api.AgentPrivateAccess{}, Taint: row.TaintSource, Acted: row.Acted, AppID: row.AppID}
	if err := json.Unmarshal(row.Private, out.Private); err != nil {
		return RunPrivateAccess{}, fmt.Errorf("decode agent private access: %w", err)
	}
	return out, nil
}

// MarkRunPrivateAccess records that the dial's run is about to act, to read
// outside content from source, or both. It commits before the call is made.
// ErrNotFound means the run no longer runs there.
func (s *Store) MarkRunPrivateAccess(ctx context.Context, d RunPrivateDial, acts bool, source string) error {
	if len(source) > runTaintSourceMaxBytes {
		source = source[:runTaintSourceMaxBytes]
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		first, err := s.q.MarkAgentRunPrivateAccess(ctx, tx, sqlc.MarkAgentRunPrivateAccessParams{RunID: d.RunID, AccountID: d.AccountID,
			NodeID: d.NodeID, InstanceID: d.Instance, Acts: acts, TaintSource: source})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("mark agent run private access: %w", err)
		}
		if !first {
			return nil
		}
		if err := s.q.AppendAgentRunTaintEvent(ctx, tx, sqlc.AppendAgentRunTaintEventParams{RunID: d.RunID, AccountID: d.AccountID,
			Source: source, MaxEvents: api.AgentRunTimelineEventsMax}); err != nil {
			return fmt.Errorf("note agent run taint: %w", err)
		}
		return nil
	})
}

// runTaintSourceMaxBytes is the taint_source column's limit.
const runTaintSourceMaxBytes = 64

// TicketRunConnectorDial writes a ticket for one connection of the dial's run,
// whose access the caller checked. ErrNotFound means the connector is gone.
func (s *Store) TicketRunConnectorDial(ctx context.Context, d RunPrivateDial, ticketSHA256 []byte) error {
	if err := s.q.PruneSandboxConnectorDials(ctx, s.pool); err != nil {
		return fmt.Errorf("prune sandbox connector tickets: %w", err)
	}
	n, err := s.q.InsertAgentRunConnectorDial(ctx, s.pool, sqlc.InsertAgentRunConnectorDialParams{TicketSha256: ticketSHA256,
		TtlSec: api.SandboxConnectorTicketTTLSec, RunID: d.RunID, AccountID: d.AccountID, Connector: d.Connector, Service: d.Service})
	if err != nil {
		return fmt.Errorf("write agent run connector ticket: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}
