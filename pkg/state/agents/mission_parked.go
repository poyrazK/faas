package agents

// ADR-20261218143724 slice 1d (D2): a member's call refused because the
// mission's budget is used up waits for a person. It stays unanswered here
// until the budget is raised or the mission ends; the callback worker then
// runs it again through the ordinary tool path.
import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// MissionID is the mission that refused, or "" for a refusal without one.
func (e *MissionRefusal) MissionID() string {
	if !e.mission.Valid {
		return ""
	}
	return e.mission.String()
}

// Parkable reports whether a refused call may wait for a person: only a
// member's own call refused for the budget.
func (e *MissionRefusal) Parkable() bool {
	return e.Code == MissionBudgetReached && e.mission.Valid && !e.outside
}

// ParkedCall is a call waiting for a budget decision. Invocation is the RAP
// invocation as it arrived.
type ParkedCall struct {
	ID, MissionID, AccountID, EndpointID, ThreadID, CallID, Operation string
	Invocation                                                        []byte
	ParkedAt                                                          time.Time
	// Attempts counts resumes since it parked, this one included.
	Attempts   int
	leaseToken string
}

const parkedField = "mission-parked-call"

// ParkMissionCall parks a member's call. It reports false when the mission
// ended or already holds AgentMissionParkedCallsMax calls; the caller then
// answers the refusal at once. The call waits on the budget its refusal
// saw, so a raise that came in between resumes it.
func (s *Store) ParkMissionCall(ctx context.Context, o EventOwner, refusal *MissionRefusal, callID, operation string, invocation []byte, now time.Time) (bool, error) {
	sealed, err := s.payloads.Seal(parkedField, invocation, 1<<20, o.AccountID, o.EndpointID, o.ThreadID, callID)
	if err != nil {
		return false, err
	}
	_, err = s.q.ParkAgentMissionCall(ctx, s.pool, sqlc.ParkAgentMissionCallParams{EndpointID: eventID(o.EndpointID), ThreadID: o.ThreadID,
		CallID: callID, Operation: operation, Invocation: sealed, ParkedAt: eventTime(now), MissionID: refusal.mission,
		ParkBudgetCents: int64(refusal.Max), BudgetFull: refusal.full, MaxParked: api.AgentMissionParkedCallsMax})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// ClaimParkedMissionCalls leases calls ready to run again: their mission's
// budget was raised since they parked or has room again, or the mission
// ended. A call that cannot be read is in the error, the others are returned
// with it; after AgentMissionParkedAttempts tries it is dropped, since the
// address of its answer cannot be read either.
func (s *Store) ClaimParkedMissionCalls(ctx context.Context, now time.Time) ([]ParkedCall, error) {
	rows, err := s.q.ClaimAgentMissionParkedCalls(ctx, s.pool, sqlc.ClaimAgentMissionParkedCallsParams{
		LeaseUntil: eventTime(now.Add(api.AgentMissionParkedLeaseSeconds * time.Second)), AsOf: eventTime(now),
		MaxRows: api.AgentMissionParkedResumeBatch})
	if err != nil {
		return nil, err
	}
	out := make([]ParkedCall, 0, len(rows))
	var failures []error
	for _, r := range rows {
		c := ParkedCall{ID: r.ID.String(), MissionID: r.MissionID.String(), AccountID: r.AccountID.String(), EndpointID: r.EndpointID.String(),
			ThreadID: r.ThreadID, CallID: r.CallID, Operation: r.Operation, ParkedAt: r.ParkedAt.Time.UTC(), Attempts: int(r.Attempts), leaseToken: r.LeaseToken.String()}
		if c.Invocation, err = s.payloads.Open(ctx, parkedField, r.Invocation, c.AccountID, c.EndpointID, c.ThreadID, c.CallID); err != nil {
			failures = append(failures, fmt.Errorf("parked call %s: %w", c.ID, err))
			if c.Attempts >= api.AgentMissionParkedAttempts {
				failures = append(failures, s.FinishParkedMissionCall(ctx, c))
			}
			continue
		}
		out = append(out, c)
	}
	return out, errors.Join(failures...)
}

// FinishParkedMissionCall drops a call after its resume attempt. A call
// that parked again meanwhile has a new lease and stays.
func (s *Store) FinishParkedMissionCall(ctx context.Context, c ParkedCall) error {
	return s.q.DeleteAgentMissionParkedCall(ctx, s.pool, sqlc.DeleteAgentMissionParkedCallParams{ID: eventID(c.ID), LeaseToken: eventID(c.leaseToken)})
}
