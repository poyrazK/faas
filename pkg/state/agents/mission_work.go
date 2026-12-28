package agents

// ADR-20261218143724 slice 1b. Work a member thread starts outside
// handoffs (queued jobs, Run tasks, pipelines and sandbox sessions) counts
// against its mission. A tool call reserves units before it runs and
// settles them after: started with the IDs it created, or released. A
// worker thread that claims a member's job joins the mission one level
// below the thread that queued it. When a mission ends, the callback worker
// stops the work it started.
import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// Kinds of mission work.
const (
	MissionWorkJob      = "job"
	MissionWorkRun      = "run"
	MissionWorkTask     = "task"
	MissionWorkPipeline = "pipeline"
	MissionWorkSandbox  = "sandbox"
	// MissionWorkMarket is a paid call to a marketplace service.
	MissionWorkMarket = "market"
)

// MissionWork is one tool call that may start mission work.
type MissionWork struct {
	Owner    EventOwner
	IssuedAt time.Time
	CallID   string
	Kind     string
	Queue    string // jobs only
	Units    int
	// MarketCallID names a marketplace call before it is made, and
	// MaxMillicents is the most it can cost.
	MarketCallID  string
	MaxMillicents int64
}

// MissionWorkCancel is started work of an ended mission, with the identity
// of the thread that started it.
type MissionWorkCancel struct {
	ID, MissionID, Kind, Queue string
	Refs                       []string
	Owner                      EventOwner
	IssuedAt                   time.Time
}

// ReserveMissionWork admits a member thread's work against its mission and
// returns the reservation ID. A thread outside any mission gets an empty
// ID and no error. A retry with the same call ID returns the same
// reservation.
func (s *Store) ReserveMissionWork(ctx context.Context, w MissionWork, now time.Time) (string, error) {
	if w.Units < 1 || w.Units > api.AgentMissionWorkUnitsMax {
		return "", errors.New("agents: mission work units out of range")
	}
	var id string
	var refusal *MissionRefusal
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		o := w.Owner
		if err := s.q.LockAgentHandoffs(ctx, tx, o.AccountID); err != nil {
			return err
		}
		member, err := s.activeMember(ctx, tx, eventID(o.EndpointID), o.ThreadID, now)
		// Slice 3b: an outside member's jobs, runs and sandboxes are its
		// own account's work, billed and cancelled there; only its handoffs
		// count toward the mission.
		if errors.Is(err, pgx.ErrNoRows) || err == nil && member.Outside {
			return nil
		}
		if err != nil {
			return err
		}
		prior, err := s.q.AgentMissionWorkByCall(ctx, tx, sqlc.AgentMissionWorkByCallParams{EndpointID: member.EndpointID,
			ThreadID: member.ThreadID, CallID: w.CallID})
		switch {
		case err == nil && prior.State != "released":
			id = prior.ID.String()
			return nil
		case err != nil && !errors.Is(err, pgx.ErrNoRows):
			return err
		}
		app, err := s.q.AgentMissionRootApp(ctx, tx, sqlc.AgentMissionRootAppParams{EndpointID: member.EndpointID, AccountID: eventID(o.AccountID)})
		if err != nil {
			return err
		}
		if err := s.admitMissionWork(ctx, tx, member, app.Slug, w, now); err != nil {
			errors.As(err, &refusal)
			return err
		}
		var r sqlc.AgentMissionWork
		if prior.ID.Valid {
			r, err = s.q.ReserveAgentMissionWorkAgain(ctx, tx, sqlc.ReserveAgentMissionWorkAgainParams{ID: prior.ID,
				Units: int32(w.Units), MaxMillicents: w.MaxMillicents, CreatedAt: eventTime(now)})
		} else {
			r, err = s.q.InsertAgentMissionWork(ctx, tx, sqlc.InsertAgentMissionWorkParams{MissionID: member.MissionID, Kind: w.Kind,
				EndpointID: member.EndpointID, ThreadID: member.ThreadID, CallID: w.CallID, AppID: member.AppID, App: app.Slug,
				Depth: member.Depth, Lineage: member.Lineage, Units: int32(w.Units), Queue: w.Queue, IssuedAt: eventTime(w.IssuedAt),
				IssuerOrg: o.IssuerOrg, IssuerAccount: o.IssuerAccount, IssuerRevision: o.IssuerRevision, CreatedAt: eventTime(now),
				MarketCallID: eventID(w.MarketCallID), MaxMillicents: w.MaxMillicents})
		}
		id = r.ID.String()
		return err
	})
	if refusal != nil {
		s.recordRefusal(ctx, refusal, now)
	}
	if err != nil {
		return "", err
	}
	return id, nil
}

// admitMissionWork checks work against the mission under its row lock.
func (s *Store) admitMissionWork(ctx context.Context, tx pgx.Tx, member sqlc.AgentMissionThread, app string, w MissionWork, now time.Time) error {
	m, err := s.q.LockAgentMission(ctx, tx, member.MissionID)
	if err != nil {
		return err
	}
	if missionRow(m, now).State != MissionOpen {
		return ErrMissionClosed
	}
	refuse := func(code, limit string, max, observed int) *MissionRefusal {
		return &MissionRefusal{Code: code, Limit: limit, Max: max, Observed: observed,
			mission: m.ID, app: app, thread: member.ThreadID, depth: member.Depth, peer: w.Kind}
	}
	if m.BudgetReachedAt.Valid {
		r := refuse(MissionBudgetReached, "budget_cents", int(m.BudgetCents), int(m.SpentMillicents/api.MillicentsPerCent))
		r.full = true
		return r
	}
	// As a paid handoff: recorded spend plus every price reserved or charged
	// and this one must fit the budget.
	if w.MaxMillicents > 0 && m.BudgetCents > 0 {
		priced, err := s.missionPriceMillicents(ctx, tx, m.ID, now)
		if err != nil {
			return err
		}
		if after := saturatingAdd(saturatingAdd(m.SpentMillicents, priced), w.MaxMillicents); after > m.BudgetCents*api.MillicentsPerCent {
			return refuse(MissionBudgetReached, "budget_cents", int(m.BudgetCents), int(after/api.MillicentsPerCent))
		}
	}
	// A worker that claims the job joins one level down.
	if depth := int(member.Depth) + 1; w.Kind == MissionWorkJob && depth > int(m.MaxDepth) {
		return refuse("mission_depth_exceeded", "max_depth", int(m.MaxDepth), depth)
	}
	c, err := s.q.AgentMissionWorkCounts(ctx, tx, sqlc.AgentMissionWorkCountsParams{MissionID: m.ID, RecentSince: eventTime(now.Add(-time.Minute))})
	if err != nil {
		return err
	}
	switch {
	case int(c.Units)+w.Units > int(m.MaxJobs):
		return refuse("mission_job_limit", "max_jobs", int(m.MaxJobs), int(c.Units)+w.Units)
	case int(c.RecentUnits)+w.Units > api.AgentMissionWorkPerMinute:
		return refuse("mission_rate_limited", "work_per_minute", api.AgentMissionWorkPerMinute, int(c.RecentUnits)+w.Units)
	}
	return nil
}

// SettleMissionWork records what a reserved call created. No refs releases
// the reservation. Settling twice is harmless.
func (s *Store) SettleMissionWork(ctx context.Context, id string, refs []string, now time.Time) error {
	if len(refs) == 0 {
		return s.q.ReleaseAgentMissionWork(ctx, s.pool, eventID(id))
	}
	refs = slices.Clip(refs[:min(len(refs), api.AgentMissionWorkUnitsMax)])
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		r, err := s.q.StartAgentMissionWork(ctx, tx, sqlc.StartAgentMissionWorkParams{ID: eventID(id), Refs: refs})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		return s.workEvent(ctx, tx, r, "work_started", r.ThreadID, r.Depth, r.App, refs[0], now)
	})
}

func (s *Store) workEvent(ctx context.Context, tx sqlc.DBTX, r sqlc.AgentMissionWork, kind, thread string, depth int32, app, ref string, now time.Time) error {
	if len(ref) > 64 {
		ref = ref[:64]
	}
	return s.q.InsertAgentMissionEvent(ctx, tx, sqlc.InsertAgentMissionEventParams{MissionID: r.MissionID, At: eventTime(now),
		Kind: kind, App: app, ThreadID: thread, Depth: depth, Reason: r.Kind, Ref: ref})
}

// JoinMissionByJob adds the thread that claimed a job to the mission of
// the thread that queued it. A job outside any mission, a thread already in
// an open mission and an ended mission change nothing; the cancel worker stops
// work of an ended mission.
func (s *Store) JoinMissionByJob(ctx context.Context, worker EventOwner, messageID string, now time.Time) error {
	if messageID == "" {
		return nil
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.q.LockAgentHandoffs(ctx, tx, worker.AccountID); err != nil {
			return err
		}
		w, err := s.q.AgentMissionJobByRef(ctx, tx, sqlc.AgentMissionJobByRefParams{Ref: messageID, AccountID: eventID(worker.AccountID)})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		endpoint := eventID(worker.EndpointID)
		if _, err := s.activeMember(ctx, tx, endpoint, worker.ThreadID, now); err == nil {
			return nil
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		m, err := s.q.LockAgentMission(ctx, tx, w.MissionID)
		if err != nil {
			return err
		}
		if missionRow(m, now).State != MissionOpen {
			return nil
		}
		app, err := s.q.AgentMissionRootApp(ctx, tx, sqlc.AgentMissionRootAppParams{EndpointID: endpoint, AccountID: eventID(worker.AccountID)})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := s.q.InsertAgentMissionThread(ctx, tx, sqlc.InsertAgentMissionThreadParams{EndpointID: endpoint, ThreadID: worker.ThreadID,
			MissionID: w.MissionID, AppID: app.ID, Depth: w.Depth + 1, Lineage: append(slices.Clone(w.Lineage), w.AppID),
			WorkID: w.ID, JoinedAt: eventTime(now)}); err != nil {
			return err
		}
		return s.workEvent(ctx, tx, w, "job_claimed", worker.ThreadID, w.Depth+1, app.Slug, messageID, now)
	})
}

// ClaimMissionCancellations leases started work of ended missions for 30
// seconds. The caller stops each item and then marks it cancelled.
func (s *Store) ClaimMissionCancellations(ctx context.Context, now time.Time) ([]MissionWorkCancel, error) {
	rows, err := s.q.ClaimAgentMissionCancellations(ctx, s.pool, sqlc.ClaimAgentMissionCancellationsParams{AsOf: eventTime(now),
		MaxRows: api.AgentMissionCancelBatch})
	if err != nil {
		return nil, err
	}
	accounts := map[pgtype.UUID]string{}
	out := make([]MissionWorkCancel, 0, len(rows))
	for _, r := range rows {
		acct, ok := accounts[r.MissionID]
		if !ok {
			m, err := s.q.AgentMission(ctx, s.pool, r.MissionID)
			if err != nil {
				return out, err
			}
			acct = m.AccountID.String()
			accounts[r.MissionID] = acct
		}
		out = append(out, MissionWorkCancel{ID: r.ID.String(), MissionID: r.MissionID.String(), Kind: r.Kind, Queue: r.Queue, Refs: r.Refs,
			IssuedAt: r.IssuedAt.Time.UTC(),
			Owner: EventOwner{AccountID: acct, EndpointID: r.EndpointID.String(), ThreadID: r.ThreadID,
				IssuerOrg: r.IssuerOrg, IssuerAccount: r.IssuerAccount, IssuerRevision: r.IssuerRevision}})
	}
	return out, nil
}

// MarkMissionWorkCancelled records that the work was stopped.
func (s *Store) MarkMissionWorkCancelled(ctx context.Context, id string, now time.Time) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		r, err := s.q.MarkAgentMissionWorkCancelled(ctx, tx, sqlc.MarkAgentMissionWorkCancelledParams{ID: eventID(id), AsOf: eventTime(now)})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		ref := ""
		if len(r.Refs) > 0 {
			ref = r.Refs[0]
		}
		return s.workEvent(ctx, tx, r, "work_cancelled", r.ThreadID, r.Depth, r.App, ref, now)
	})
}
