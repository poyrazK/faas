package market

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/market"
	"github.com/onebox-faas/faas/pkg/state/market/sqlc"
)

// AttachJob ties a reserved call to the background job that will serve it and
// keeps the reservation until expires. The gateway attaches a job before it
// stores it, so even a job that ends at once finds its call. A buyer that
// repeats its idempotency key names the same job: it stays with the earlier
// call, which JobCall returns.
func (s *Store) AttachJob(ctx context.Context, callID, invocationID string, expires time.Time) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		n, err := s.q.ExtendCall(ctx, tx, sqlc.ExtendCallParams{ID: callID, ExpiresAt: ts(expires)})
		if err != nil {
			return fmt.Errorf("extend market call: %w", err)
		}
		if n == 0 {
			return ErrNotOpen
		}
		if err := s.q.InsertCallJob(ctx, tx, sqlc.InsertCallJobParams{CallID: callID, InvocationID: invocationID}); err != nil {
			return fmt.Errorf("attach market job: %w", err)
		}
		return nil
	})
}

// ServedCall is the call a job serves. Tool is set for an MCP service.
type ServedCall struct{ ID, Tool string }

// JobCall returns the call a job serves, or ErrNotFound for any other job.
func (s *Store) JobCall(ctx context.Context, invocationID string) (ServedCall, error) {
	r, err := s.q.CallOfJob(ctx, s.pool, invocationID)
	if err != nil {
		return ServedCall{}, missing(err, "read market job")
	}
	return ServedCall(r), nil
}

// CallJob returns the background job that serves a call, or ErrNotFound while
// none is stored.
func (s *Store) CallJob(ctx context.Context, callID string) (string, error) {
	id, err := s.q.StoredCallJob(ctx, s.pool, callID)
	if err != nil {
		return "", missing(err, "read the job of a market call")
	}
	return id, nil
}

// toolResultMark is stored beside the meters of a job. A meter's name starts
// with a letter, so none can be called this.
const toolResultMark = "$tool_result"

// ReportJob records the units the app reported when it answered a job. The
// last attempt's report counts. ToolResult tells that the gateway found the
// result of the called tool in the answer: a tool call without it is free, so
// a gateway that cannot read such answers charges nobody.
func (s *Store) ReportJob(ctx context.Context, invocationID string, meters map[string]int64, toolResult bool) error {
	if toolResult {
		if meters = maps.Clone(meters); meters == nil {
			meters = map[string]int64{}
		}
		meters[toolResultMark] = 1
	}
	raw, err := json.Marshal(meters)
	if err != nil {
		return fmt.Errorf("encode market job meters: %w", err)
	}
	n, err := s.q.SetJobMeters(ctx, s.pool, sqlc.SetJobMetersParams{InvocationID: invocationID, Meters: raw})
	return found(n, err, "report market job")
}

// RefuseJob keeps what the app answered to a job that is about to fail, so
// the buyer can read why.
func (s *Store) RefuseJob(ctx context.Context, invocationID string, refusal []byte) error {
	n, err := s.q.SetJobRefusal(ctx, s.pool, sqlc.SetJobRefusalParams{InvocationID: invocationID, Refusal: refusal})
	return found(n, err, "keep the refusal of a market job")
}

// SettleJobs settles up to limit calls whose jobs have ended, and as many
// whose handoffs have, and returns how many.
func (s *Store) SettleJobs(ctx context.Context, now time.Time, limit int) (int, error) {
	return s.settleEnded(ctx, "", now, limit)
}

func (s *Store) settleEnded(ctx context.Context, callID string, now time.Time, limit int) (int, error) {
	jobs, err := s.settleJobs(ctx, callID, now, limit)
	if err != nil {
		return jobs, err
	}
	handoffs, err := s.settleHandoffs(ctx, callID, now, limit)
	return jobs + handoffs, err
}

func (s *Store) settleJobs(ctx context.Context, callID string, now time.Time, limit int) (int, error) {
	jobs, err := s.q.FinishedJobs(ctx, s.pool, sqlc.FinishedJobsParams{CallID: callID, MaxCalls: int32(limit)})
	if err != nil {
		return 0, fmt.Errorf("list finished market jobs: %w", err)
	}
	settled := 0
	for _, j := range jobs {
		res := Result{Outcome: market.Failed}
		if j.State == "completed" {
			var meters map[string]int64
			if err := json.Unmarshal(j.Meters, &meters); err != nil {
				return settled, fmt.Errorf("decode market job meters: %w", err)
			}
			if j.Tool == "" || meters[toolResultMark] == 1 {
				res.Outcome = market.Succeeded
			}
			res.Units, res.Metered = meters[j.Unit]
		}
		switch _, err := s.Settle(ctx, j.ID, res, now); {
		case err == nil:
			settled++
		case !errors.Is(err, ErrNotOpen):
			return settled, err
		}
	}
	return settled, nil
}

// Call is one call as its buyer sees it. Running means it is not settled.
// Result is a background job's answer while the platform keeps it.
type Call struct {
	ID, Outcome, Tool string
	// SubscriptionID is set in a publisher's list only.
	SubscriptionID           string
	Running, Refunded        bool
	Units, ChargedMillicents int64
	CreatedAt                time.Time
	SettledAt                *time.Time
	Result                   []byte
	// Refusal is what the app answered to a call that failed. It is free.
	Refusal []byte
}

// Call returns one of the organization's calls. It first settles a job or a
// handoff that has ended, so a result is never shown before it is paid.
func (s *Store) Call(ctx context.Context, orgID, callID string, now time.Time) (Call, error) {
	read := func() (sqlc.BuyerCallRow, error) {
		r, err := s.q.BuyerCall(ctx, s.pool, sqlc.BuyerCallParams{ID: callID, OrgID: orgID})
		if err != nil {
			return r, missing(err, "read market call")
		}
		return r, nil
	}
	r, err := read()
	if err != nil {
		return Call{}, err
	}
	if r.State == "reserved" {
		if _, err := s.settleEnded(ctx, callID, now, 1); err != nil {
			return Call{}, err
		}
		if r, err = read(); err != nil {
			return Call{}, err
		}
	}
	out := Call{ID: r.ID, Outcome: r.Outcome, Running: r.State == "reserved", Refunded: r.State == "refunded", Units: r.Units,
		ChargedMillicents: r.ChargedMillicents, CreatedAt: r.CreatedAt.Time, SettledAt: timePtr(r.SettledAt)}
	switch r.Outcome {
	case string(market.Succeeded):
		out.Result = r.Result
	case string(market.Failed):
		out.Refusal = r.Result
	}
	return out, nil
}

func timePtr(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	return &t.Time
}
