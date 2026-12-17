package agents

// ADR-20261214104700. A single row holds the immutable question, the
// terminal transition and the outstanding inbox notification.
import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

var ErrInputConflict = errors.New("input request is closed or call ID already used")

const inputRetention = api.AgentInputRetentionSeconds * time.Second

type HumanInput struct {
	definition []byte // exact plaintext for idempotent retries
	Owner      EventOwner
	CallID     string
	IssuedAt   time.Time
	Registered bool
	Input      api.AgentInput
}

type InputRequest struct {
	Owner      EventOwner
	CallID     string
	IssuedAt   time.Time
	Definition []byte
	Lifetime   time.Duration
}

func (s *Store) humanInput(ctx context.Context, r sqlc.AgentHumanInput, now time.Time) (HumanInput, error) {
	q := HumanInput{
		Owner: EventOwner{AccountID: r.AccountID.String(), EndpointID: r.EndpointID.String(), ThreadID: r.ThreadID,
			IssuerOrg: r.IssuerOrg, IssuerAccount: r.IssuerAccount, IssuerRevision: r.IssuerRevision},
		IssuedAt: r.IssuedAt.Time.UTC(), CallID: r.ToolCallID, Registered: r.Registered,
		Input: api.AgentInput{ID: r.ID.String(), App: r.AppSlug, ThreadID: r.ThreadID, State: r.State, Untrusted: true,
			CreatedAt: r.CreatedAt.Time.UTC(), ExpiresAt: r.ExpiresAt.Time.UTC(), ClosedAt: r.ClosedAt.Time.UTC()},
	}
	if q.Input.State == "pending" && !now.Before(q.Input.ExpiresAt) {
		q.Input.State, q.Input.ClosedAt = "expired", q.Input.ExpiresAt
	}
	if !q.Input.ClosedAt.IsZero() && !q.Input.ClosedAt.After(now.Add(-inputRetention)) {
		return HumanInput{}, ErrNotFound
	}
	definition, err := s.payloads.Open(ctx, "input-definition", r.Definition, q.Owner.AccountID, q.Owner.EndpointID, q.Owner.ThreadID, q.CallID)
	if err != nil {
		return HumanInput{}, err
	}
	q.Input.Answer, err = s.payloads.Open(ctx, "input-answer", r.Answer, q.Owner.AccountID, q.Input.ID)
	if err != nil {
		return HumanInput{}, err
	}
	q.definition = definition
	err = json.Unmarshal(definition, &q.Input.AgentQuestion)
	return q, err
}

func (q HumanInput) OwnedBy(o EventOwner) bool {
	if !q.IssuedAt.After(o.RevokedBefore) {
		return false
	}
	o.RevokedBefore = time.Time{}
	return q.Owner == o
}

func (s *Store) CreateInput(ctx context.Context, in InputRequest, now time.Time) (HumanInput, error) {
	var out HumanInput
	o := in.Owner
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.q.LockHumanInputAccount(ctx, tx, o.AccountID); err != nil {
			return err
		}
		r, err := s.q.HumanInputByCall(ctx, tx, sqlc.HumanInputByCallParams{EndpointID: eventID(o.EndpointID), ThreadID: o.ThreadID, ToolCallID: in.CallID})
		if err == nil {
			out, err = s.humanInput(ctx, r, now)
			if err != nil {
				return err
			}
			if !out.OwnedBy(o) || !bytes.Equal(out.definition, in.Definition) || out.Input.ExpiresAt.Sub(out.Input.CreatedAt) != in.Lifetime {
				return ErrInputConflict
			}
			// An old call ID cannot restore a question after an app transfer.
			_, err = s.q.LiveHumanInput(ctx, tx, inputLookup(o.AccountID, out.Input.ID, now))
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err := s.inputCapacity(ctx, tx, o.AccountID, now); err != nil {
			return err
		}
		definition, err := s.payloads.Seal("input-definition", in.Definition, 1600, o.AccountID, o.EndpointID, o.ThreadID, in.CallID)
		if err != nil {
			return err
		}
		r, err = s.q.CreateHumanInput(ctx, tx, sqlc.CreateHumanInputParams{
			AccountID: eventID(o.AccountID), EndpointID: eventID(o.EndpointID), ThreadID: o.ThreadID, CallID: in.CallID,
			IssuedAt: eventTime(in.IssuedAt), IssuerOrg: o.IssuerOrg, IssuerAccount: o.IssuerAccount, Revision: o.IssuerRevision,
			Definition: definition, CreatedAt: eventTime(now), ExpiresAt: eventTime(now.Add(in.Lifetime))})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		out, err = s.humanInput(ctx, r, now)
		return err
	})
	return out, err
}

func (s *Store) inputCapacity(ctx context.Context, tx pgx.Tx, account string, now time.Time) error {
	n, err := s.q.CountHumanInputs(ctx, tx, sqlc.CountHumanInputsParams{AccountID: eventID(account), Since: eventTime(now.Add(-24 * time.Hour)), AsOf: eventTime(now)})
	if err != nil {
		return err
	}
	if n.Pending >= api.AgentInputsPendingPerAccount {
		return &LimitError{Limit: "AgentInputsPendingPerAccount", Max: api.AgentInputsPendingPerAccount, Observed: int(n.Pending)}
	}
	if n.Total >= api.AgentInputsPerAccountPerDay {
		return &LimitError{Limit: "AgentInputsPerAccountPerDay", Max: api.AgentInputsPerAccountPerDay, Observed: int(n.Total)}
	}
	return nil
}

func (s *Store) RegisterInput(ctx context.Context, id string) error {
	return s.q.RegisterHumanInput(ctx, s.pool, eventID(id))
}

func inputLookup(account, id string, now time.Time) sqlc.LiveHumanInputParams {
	return sqlc.LiveHumanInputParams{AccountID: eventID(account), ID: eventID(id), Cutoff: eventTime(now.Add(-inputRetention))}
}

func (s *Store) Input(ctx context.Context, account, id string, now time.Time) (HumanInput, error) {
	row, err := s.q.LiveHumanInput(ctx, s.pool, inputLookup(account, id, now))
	if errors.Is(err, pgx.ErrNoRows) {
		return HumanInput{}, ErrNotFound
	}
	if err != nil {
		return HumanInput{}, err
	}
	return s.humanInput(ctx, row, now)
}

func (s *Store) inputRows(ctx context.Context, rows []sqlc.AgentHumanInput, now time.Time) ([]HumanInput, error) {
	out := make([]HumanInput, 0, len(rows))
	for _, row := range rows {
		q, err := s.humanInput(ctx, row, now)
		if err != nil {
			return nil, err
		}
		out = append(out, q)
	}
	return out, nil
}

func (s *Store) PendingInputs(ctx context.Context, account string, now time.Time) ([]HumanInput, error) {
	rows, err := s.q.PendingHumanInputs(ctx, s.pool, sqlc.PendingHumanInputsParams{AccountID: eventID(account), ExpiresAt: eventTime(now)})
	if err != nil {
		return nil, err
	}
	return s.inputRows(ctx, rows, now)
}

// AnswerInput requires the authenticated human actor. A concurrent cancel
// or answer competes on the same pending row and deadline.
func (s *Store) AnswerInput(ctx context.Context, account, id, actor string, answer []byte, now time.Time) (HumanInput, error) {
	if actor == "" || len(answer) == 0 {
		return HumanInput{}, ErrInputConflict
	}
	sealed, err := s.payloads.Seal("input-answer", answer, 1120, account, id)
	if err != nil {
		return HumanInput{}, err
	}
	return s.closeInput(ctx, sqlc.CloseHumanInputParams{AccountID: eventID(account), ID: eventID(id), FinalState: "answered",
		Answer: sealed, AnsweredBy: pgtype.Text{String: actor, Valid: true}}, now)
}

func (s *Store) CancelInput(ctx context.Context, o EventOwner, id string, now time.Time) (HumanInput, error) {
	q, err := s.Input(ctx, o.AccountID, id, now)
	if err != nil {
		return HumanInput{}, err
	}
	if !q.OwnedBy(o) {
		return HumanInput{}, ErrNotFound
	}
	if q.Input.State == "cancelled" {
		return q, nil
	}
	return s.closeInput(ctx, sqlc.CloseHumanInputParams{AccountID: eventID(o.AccountID), ID: eventID(id), FinalState: "cancelled"}, now)
}

func (s *Store) closeInput(ctx context.Context, args sqlc.CloseHumanInputParams, now time.Time) (HumanInput, error) {
	args.AsOf = eventTime(now)
	r, err := s.q.CloseHumanInput(ctx, s.pool, args)
	if errors.Is(err, pgx.ErrNoRows) {
		return HumanInput{}, ErrInputConflict
	}
	if err != nil {
		return HumanInput{}, err
	}
	return s.humanInput(ctx, r, now)
}

func (s *Store) ClaimInputs(ctx context.Context, now time.Time, limit int32) ([]HumanInput, error) {
	cutoff := eventTime(now.Add(-inputRetention))
	if err := s.q.SweepHumanInputs(ctx, s.pool, sqlc.SweepHumanInputsParams{AsOf: eventTime(now), Cutoff: cutoff}); err != nil {
		return nil, err
	}
	rows, err := s.q.ClaimHumanInputs(ctx, s.pool, sqlc.ClaimHumanInputsParams{AsOf: eventTime(now), Cutoff: cutoff, MaxRows: limit})
	if err != nil {
		return nil, err
	}
	return s.inputRows(ctx, rows, now)
}

func (s *Store) MarkInputDelivered(ctx context.Context, id string) error {
	return s.q.MarkHumanInputDelivered(ctx, s.pool, eventID(id))
}
