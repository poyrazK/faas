package agents

// ADR-20261218143724 slice 1b. The account owner lists, reads and cancels
// the account's missions without a thread's callback URL.
import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// AccountMissions pages the account's missions, newest first. stateFilter
// is empty or one mission state; before is the last ID of the prior page.
func (s *Store) AccountMissions(ctx context.Context, accountID, stateFilter, before string, limit int, now time.Time) ([]MissionView, error) {
	p := sqlc.ListAgentMissionsParams{AccountID: eventID(accountID), StateFilter: stateFilter, AsOf: eventTime(now), MaxRows: int32(limit)}
	if before != "" {
		if p.Before = eventID(before); !p.Before.Valid {
			return nil, ErrNotFound
		}
	}
	rows, err := s.q.ListAgentMissions(ctx, s.pool, p)
	if err != nil {
		return nil, err
	}
	out := make([]MissionView, 0, len(rows))
	for _, m := range rows {
		v, err := s.missionView(ctx, s.pool, m, sqlc.AgentMissionThread{}, now)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

func (s *Store) accountMission(ctx context.Context, db sqlc.DBTX, accountID, id string) (sqlc.AgentMission, error) {
	m, err := s.q.AccountAgentMission(ctx, db, sqlc.AccountAgentMissionParams{ID: eventID(id), AccountID: eventID(accountID)})
	if errors.Is(err, pgx.ErrNoRows) {
		return m, ErrNotFound
	}
	return m, err
}

// AccountMission reads one of the account's missions.
func (s *Store) AccountMission(ctx context.Context, accountID, id string, now time.Time) (MissionView, error) {
	m, err := s.accountMission(ctx, s.pool, accountID, id)
	if err != nil {
		return MissionView{}, err
	}
	return s.missionView(ctx, s.pool, m, sqlc.AgentMissionThread{}, now)
}

// AccountMissionTimeline pages one of the account's mission events.
func (s *Store) AccountMissionTimeline(ctx context.Context, accountID, id string, after int64, limit int) ([]MissionEvent, error) {
	m, err := s.accountMission(ctx, s.pool, accountID, id)
	if err != nil {
		return nil, err
	}
	return s.missionEvents(ctx, s.pool, m.ID, after, limit)
}

// CancelAccountMission cancels one of the account's missions as its owner,
// as the root's gregale_cancel_mission would. Cancelling twice returns the
// mission; a finished or expired mission answers ErrMissionClosed.
func (s *Store) CancelAccountMission(ctx context.Context, accountID, id string, now time.Time) (MissionView, error) {
	return s.closeAccountMission(ctx, accountID, id, MissionCancelled, now)
}

func (s *Store) closeAccountMission(ctx context.Context, accountID, id, want string, now time.Time) (MissionView, error) {
	var out MissionView
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.q.LockAgentHandoffs(ctx, tx, accountID); err != nil {
			return err
		}
		m, err := s.q.LockAccountAgentMission(ctx, tx, sqlc.LockAccountAgentMissionParams{ID: eventID(id), AccountID: eventID(accountID)})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		final := want
		switch view := missionRow(m, now); {
		case m.State == want:
			out, err = s.missionView(ctx, tx, m, sqlc.AgentMissionThread{}, now)
			return err
		case m.State != MissionOpen:
			return ErrMissionClosed
		case view.State == MissionExpired:
			final = MissionExpired
		}
		if m, err = s.closeMission(ctx, tx, m, final, now); err != nil {
			return err
		}
		out, err = s.missionView(ctx, tx, m, sqlc.AgentMissionThread{}, now)
		return err
	})
	if err == nil && out.State == MissionExpired {
		return out, ErrMissionClosed
	}
	return out, err
}
