package agents

// ADR-20261225073835 slice 2. Hosted threads work on mission tasks as their
// app. An app takes part once a person invited it, or from its first write
// when the thread is already a member of the mission. A thread can follow
// tasks and is woken when one it follows changes.
import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// TaskFollowStates are the states a thread can be woken for.
var TaskFollowStates = []string{TaskReady, TaskBlocked, TaskDone, TaskFailed, TaskCancelled}

// ThreadMission is the open mission a hosted thread belongs to. Threads of
// other accounts have no part in its tasks.
func (s *Store) ThreadMission(ctx context.Context, endpointID, threadID string, now time.Time) (string, error) {
	t, err := s.activeMember(ctx, s.pool, eventID(endpointID), threadID, now)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && t.Outside {
		return "", ErrNotFound
	}
	return t.MissionID.String(), err
}

// appAccess is access for a hosted thread.
func (s *Store) appAccess(ctx context.Context, db sqlc.DBTX, m sqlc.AgentMission, a MissionActor, out *missionAccess) error {
	app := eventID(a.AppID)
	out.self = out.find(func(p sqlc.AgentMissionParticipant) bool { return p.Kind == ParticipantApp && p.AppID == app })
	if out.self != nil {
		out.read, out.write = true, true
		return nil
	}
	t, err := s.q.AgentMissionThread(ctx, db, sqlc.AgentMissionThreadParams{EndpointID: eventID(a.EndpointID), ThreadID: a.ThreadID})
	if errors.Is(err, pgx.ErrNoRows) || err == nil && (t.MissionID != m.ID || t.Outside) {
		return nil
	}
	if err != nil {
		return err
	}
	st, err := s.q.AgentMissionAppState(ctx, db, sqlc.AgentMissionAppStateParams{MissionID: m.ID, AppID: app})
	if err != nil {
		return err
	}
	out.read, out.write = true, !st.Removed
	return nil
}

// joinApp makes a member thread's app a participant on its first write.
func (t *missionTx) joinApp(ctx context.Context) error {
	app := eventID(t.a.AppID)
	st, err := t.s.q.AgentMissionAppState(ctx, t.tx, sqlc.AgentMissionAppStateParams{MissionID: t.m.ID, AppID: app})
	if err != nil {
		return err
	}
	p, err := t.add(ctx, sqlc.InsertAgentMissionParticipantParams{Name: t.freeName(st.Slug), Kind: ParticipantApp, AccountID: st.AccountID, AppID: app})
	if err != nil {
		return err
	}
	t.acc.self = &p
	return nil
}

// joinThread puts a thread that claims a task into the mission, so its runs,
// jobs and sandboxes count toward the budget and stop with it. Like a job's
// worker, it is free again once the mission ends.
func (t *missionTx) joinThread(ctx context.Context) error {
	if t.a.ThreadID == "" {
		return nil
	}
	endpoint := eventID(t.a.EndpointID)
	member, err := t.s.activeMember(ctx, t.tx, endpoint, t.a.ThreadID, t.now)
	switch {
	case err == nil && member.MissionID != t.m.ID:
		return fmt.Errorf("%w: this thread already belongs to another mission; claim the task from a new thread", ErrMissionInput)
	case err == nil:
		return nil
	case !errors.Is(err, pgx.ErrNoRows):
		return err
	}
	app := eventID(t.a.AppID)
	return t.s.q.InsertAgentMissionThread(ctx, t.tx, sqlc.InsertAgentMissionThreadParams{EndpointID: endpoint, ThreadID: t.a.ThreadID,
		MissionID: t.m.ID, AppID: app, Depth: 1, Lineage: []pgtype.UUID{app}, WorkID: t.m.ID, JoinedAt: eventTime(t.now)})
}

// changed wakes the threads that follow the task whose state just changed.
func (t *missionTx) changed(ctx context.Context, number int32, state string, seq int64) error {
	if !slices.Contains(TaskFollowStates, state) {
		return nil
	}
	p := sqlc.DueAgentMissionTaskSubscriptionsParams{MissionID: t.m.ID, Number: number, State: state, Seq: seq, AsOf: eventTime(t.now), ThreadID: t.a.ThreadID}
	if t.a.ThreadID != "" {
		p.EndpointID = eventID(t.a.EndpointID)
	}
	return t.s.q.DueAgentMissionTaskSubscriptions(ctx, t.tx, p)
}

// TaskFollow asks to wake the calling thread when a task with every label
// enters one of the states. No states stop it.
type TaskFollow struct {
	Owner          EventOwner
	IssuedAt       time.Time
	CallID         string
	States, Labels []string
}

// FollowMissionTasks sets which task changes wake the calling thread.
func (s *Store) FollowMissionTasks(ctx context.Context, id string, a MissionActor, in TaskFollow, now time.Time) error {
	if err := checkLabels(in.Labels); err != nil {
		return err
	}
	var states []string
	for _, st := range in.States {
		if !slices.Contains(TaskFollowStates, st) {
			return fmt.Errorf("%w: states are ready, blocked, done, failed and cancelled", ErrMissionInput)
		}
		if !slices.Contains(states, st) {
			states = append(states, st)
		}
	}
	return s.workOn(ctx, id, a, now, func(t *missionTx) error {
		o := in.Owner
		if len(states) == 0 {
			return s.q.DeleteAgentMissionTaskSubscription(ctx, t.tx, sqlc.DeleteAgentMissionTaskSubscriptionParams{MissionID: t.m.ID,
				EndpointID: eventID(o.EndpointID), ThreadID: o.ThreadID})
		}
		// The counter is read under the row lock workOn holds.
		m, err := s.q.LockAgentMission(ctx, t.tx, t.m.ID)
		if err != nil {
			return err
		}
		return s.q.UpsertAgentMissionTaskSubscription(ctx, t.tx, sqlc.UpsertAgentMissionTaskSubscriptionParams{MissionID: m.ID,
			EndpointID: eventID(o.EndpointID), ThreadID: o.ThreadID, AppID: eventID(a.AppID), AccountID: eventID(o.AccountID),
			IssuerOrg: o.IssuerOrg, IssuerAccount: o.IssuerAccount, IssuerRevision: o.IssuerRevision, IssuedAt: eventTime(in.IssuedAt),
			ToolCallID: in.CallID, States: states, Labels: nonNil(in.Labels), LastSeq: m.TaskSeq, At: eventTime(now)})
	})
}

// TaskWakeup is a due wake-up: the thread, and the latest change to a task
// it follows. Allowed is false once the app no longer takes part.
type TaskWakeup struct {
	MissionID  string
	Owner      EventOwner
	IssuedAt   time.Time
	ToolCallID string
	Seq        int64
	Task       int
	State      string
	Allowed    bool
}

// ClaimTaskWakeups leases due wake-ups for delivery.
func (s *Store) ClaimTaskWakeups(ctx context.Context, now time.Time) ([]TaskWakeup, error) {
	rows, err := s.q.ClaimAgentMissionTaskWakeups(ctx, s.pool, sqlc.ClaimAgentMissionTaskWakeupsParams{AsOf: eventTime(now), MaxRows: api.AgentMissionWakeupBatch})
	if err != nil {
		return nil, err
	}
	out := make([]TaskWakeup, 0, len(rows))
	for _, r := range rows {
		out = append(out, TaskWakeup{MissionID: r.MissionID.String(), IssuedAt: r.IssuedAt.Time.UTC(), ToolCallID: r.ToolCallID, Seq: r.DueSeq,
			Task: int(r.DueTask), State: r.DueState, Allowed: r.Participates,
			Owner: EventOwner{AccountID: r.AccountID.String(), EndpointID: r.EndpointID.String(), ThreadID: r.ThreadID,
				IssuerOrg: r.IssuerOrg, IssuerAccount: r.IssuerAccount, IssuerRevision: r.IssuerRevision}})
	}
	return out, nil
}

// MarkTaskWakeup records a delivered wake-up. drop removes a subscription
// whose thread can no longer receive.
func (s *Store) MarkTaskWakeup(ctx context.Context, w TaskWakeup, drop bool, now time.Time) error {
	if drop {
		return s.q.DeleteAgentMissionTaskSubscription(ctx, s.pool, sqlc.DeleteAgentMissionTaskSubscriptionParams{MissionID: eventID(w.MissionID),
			EndpointID: eventID(w.Owner.EndpointID), ThreadID: w.Owner.ThreadID})
	}
	return s.q.MarkAgentMissionTaskWakeup(ctx, s.pool, sqlc.MarkAgentMissionTaskWakeupParams{Seq: w.Seq, AsOf: eventTime(now),
		MissionID: eventID(w.MissionID), EndpointID: eventID(w.Owner.EndpointID), ThreadID: w.Owner.ThreadID})
}
