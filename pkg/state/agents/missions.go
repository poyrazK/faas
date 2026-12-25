package agents

// ADR-20261218143724 slice 1a. A mission groups hosted agent threads under
// one goal. Callers never name a mission: membership follows the thread, and
// a handoff from a member thread puts the receiving thread in the same
// mission. Mission writes take the account's handoff lock, so admission
// checks and the handoffs they admit serialize per account.
import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

const (
	MissionOpen      = "open"
	MissionFinished  = "finished"
	MissionCancelled = "cancelled"
	MissionExpired   = "expired"

	missionRetention = api.AgentMissionRetentionSeconds * time.Second
)

var (
	// ErrMissionMember refuses a second mission for a thread.
	ErrMissionMember = errors.New("this thread already belongs to a mission; a thread belongs to at most one")
	// ErrMissionNotRoot refuses control calls from other member threads.
	ErrMissionNotRoot = errors.New("only the thread that started the mission can finish, cancel or read its timeline")
	// ErrMissionClosed refuses work in a mission that has ended.
	ErrMissionClosed = errors.New("mission_closed: the mission has ended and admits no more work")
	// ErrMissionConflict is a start retried with the same call ID and
	// different arguments.
	ErrMissionConflict = errors.New("mission call ID reused with different arguments")
)

// MissionRefusal is a mission limit that refused a handoff.
type MissionRefusal struct {
	Code, Limit   string
	Max, Observed int

	mission pgtype.UUID
	app     string
	thread  string
	depth   int32
	peer    string
	outside bool
	// full is a mission that had reached its budget, rather than one price
	// that did not fit what was left.
	full bool
}

func (e *MissionRefusal) Error() string {
	switch e.Code {
	case "mission_cycle":
		return "mission_cycle: the receiving agent already worked earlier in this chain; start the mission with allow_revisits to permit it"
	case MissionBudgetReached:
		return fmt.Sprintf("%s: the mission's recorded spend reached its budget of %d cents (spent %d); new work waits until a person raises the budget or cancels the mission. Work already running continues.",
			e.Code, e.Max, e.Observed)
	}
	return fmt.Sprintf("%s: the mission's %s is %d, observed %d", e.Code, e.Limit, e.Max, e.Observed)
}

// MissionLimits bound what a mission admits.
type MissionLimits struct {
	MaxDepth, MaxThreads, MaxHandoffs, MaxJobs int
	AllowRevisits                              bool
}

// MissionStart starts a mission with the calling thread as its root.
type MissionStart struct {
	Owner       EventOwner
	CallID      string
	Title       string
	Limits      MissionLimits
	Lifetime    time.Duration
	BudgetCents int64
}

// Mission is the shared record. State reads "expired" once the deadline
// passes, even before the sweep closes it.
type Mission struct {
	ID, Title, State, RootApp, RootThread string
	Limits                                MissionLimits
	CreatedAt, DeadlineAt, FinishedAt     time.Time
	// Budget (slice 1c): SpentMillicents is the spend the callback worker
	// last recorded; BudgetReached stops new work until a person raises the
	// budget.
	BudgetCents, SpentMillicents int64
	SpendCheckedAt               time.Time
	BudgetReached                bool
	// StartedBy names who started a mission without a hosted root thread
	// (ADR-20261225073835). Empty for one a thread started.
	StartedBy string
}

// MissionView is a mission as one member thread sees it. An outside
// member (slice 3b) sees only Ref, State and Depth.
type MissionView struct {
	Mission
	Depth                       int
	Root                        bool
	LiveThreads, Handoffs, Jobs int
	// ReportedMillicents is the part of the spend agents outside Gregale
	// reported for their tasks; UnreportedClaims ended without a report.
	ReportedMillicents int64
	UnreportedClaims   int
	// WaitingCalls are member calls parked for a budget decision (slice 1d).
	WaitingCalls int
	Outside      bool
	Ref          string
}

// MissionEvent is one timeline entry.
type MissionEvent struct {
	Seq       int64     `json:"seq"`
	At        time.Time `json:"at"`
	Kind      string    `json:"kind"`
	App       string    `json:"app,omitempty"`
	Thread    string    `json:"thread,omitempty"`
	Depth     int       `json:"depth"`
	HandoffID string    `json:"handoff_id,omitempty"`
	PeerApp   string    `json:"peer_app,omitempty"`
	Reason    string    `json:"reason,omitempty"`
	Ref       string    `json:"ref,omitempty"`
}

func missionRow(r sqlc.AgentMission, now time.Time) Mission {
	m := Mission{ID: r.ID.String(), Title: r.Title, State: r.State, RootApp: r.RootApp, RootThread: r.RootThread,
		Limits: MissionLimits{MaxDepth: int(r.MaxDepth), MaxThreads: int(r.MaxThreads), MaxHandoffs: int(r.MaxHandoffs),
			MaxJobs: int(r.MaxJobs), AllowRevisits: r.AllowRevisits},
		CreatedAt: r.CreatedAt.Time.UTC(), DeadlineAt: r.DeadlineAt.Time.UTC(), FinishedAt: r.FinishedAt.Time.UTC(),
		BudgetCents: r.BudgetCents, SpentMillicents: r.SpentMillicents, SpendCheckedAt: r.SpendCheckedAt.Time.UTC(),
		BudgetReached: r.BudgetReachedAt.Valid, StartedBy: r.StartedName}
	if !r.RootEndpoint.Valid {
		m.RootThread = ""
	}
	if m.State == MissionOpen && !now.Before(m.DeadlineAt) {
		m.State, m.FinishedAt = MissionExpired, m.DeadlineAt
	}
	return m
}

// StartMission makes the calling thread the root of a new mission. A retry
// with the same call ID and arguments returns the same mission.
func (s *Store) StartMission(ctx context.Context, in MissionStart, now time.Time) (MissionView, error) {
	var out MissionView
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		o := in.Owner
		if err := s.q.LockAgentHandoffs(ctx, tx, o.AccountID); err != nil {
			return err
		}
		t, err := s.activeMember(ctx, tx, eventID(o.EndpointID), o.ThreadID, now)
		if err == nil {
			out, err = s.retryStart(ctx, tx, t, in, now)
			return err
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		out, err = s.insertMission(ctx, tx, in, now)
		return err
	})
	return out, err
}

func (s *Store) retryStart(ctx context.Context, tx pgx.Tx, t sqlc.AgentMissionThread, in MissionStart, now time.Time) (MissionView, error) {
	m, err := s.q.AgentMission(ctx, tx, t.MissionID)
	if err != nil {
		return MissionView{}, err
	}
	if t.Depth != 0 || m.RootCall != in.CallID {
		return MissionView{}, ErrMissionMember
	}
	l := in.Limits
	if m.Title != in.Title || int(m.MaxDepth) != l.MaxDepth || int(m.MaxThreads) != l.MaxThreads ||
		int(m.MaxHandoffs) != l.MaxHandoffs || int(m.MaxJobs) != l.MaxJobs || m.AllowRevisits != l.AllowRevisits ||
		m.DeadlineAt.Time.Sub(m.CreatedAt.Time) != in.Lifetime || m.BudgetCents != in.BudgetCents || !rootMatches(m, in.Owner) {
		return MissionView{}, ErrMissionConflict
	}
	return s.missionView(ctx, tx, m, t, now)
}

func (s *Store) insertMission(ctx context.Context, tx pgx.Tx, in MissionStart, now time.Time) (MissionView, error) {
	o := in.Owner
	app, err := s.q.AgentMissionRootApp(ctx, tx, sqlc.AgentMissionRootAppParams{EndpointID: eventID(o.EndpointID), AccountID: eventID(o.AccountID)})
	if errors.Is(err, pgx.ErrNoRows) {
		return MissionView{}, ErrNotFound
	}
	if err != nil {
		return MissionView{}, err
	}
	open, err := s.q.CountOpenAgentMissions(ctx, tx, eventID(o.AccountID))
	if err != nil {
		return MissionView{}, err
	}
	if open >= api.AgentMissionsOpenPerAccount {
		return MissionView{}, &LimitError{Limit: "AgentMissionsOpenPerAccount", Max: api.AgentMissionsOpenPerAccount, Observed: int(open)}
	}
	l := in.Limits
	m, err := s.q.InsertAgentMission(ctx, tx, sqlc.InsertAgentMissionParams{
		AccountID: eventID(o.AccountID), OrgID: app.OrgID, RootAppID: app.ID, RootApp: app.Slug,
		RootEndpoint: eventID(o.EndpointID), RootThread: o.ThreadID, RootCall: in.CallID,
		RootOrg: o.IssuerOrg, RootAccount: o.IssuerAccount, Title: in.Title,
		MaxDepth: int32(l.MaxDepth), MaxThreads: int32(l.MaxThreads), MaxHandoffs: int32(l.MaxHandoffs), MaxJobs: int32(l.MaxJobs), AllowRevisits: l.AllowRevisits,
		CreatedAt: eventTime(now), DeadlineAt: eventTime(now.Add(in.Lifetime)), BudgetCents: in.BudgetCents})
	if err != nil {
		return MissionView{}, err
	}
	t := sqlc.AgentMissionThread{EndpointID: m.RootEndpoint, ThreadID: o.ThreadID, MissionID: m.ID, AppID: app.ID,
		Lineage: []pgtype.UUID{}, JoinedAt: eventTime(now)}
	if err := s.q.InsertAgentMissionThread(ctx, tx, sqlc.InsertAgentMissionThreadParams{EndpointID: t.EndpointID,
		ThreadID: t.ThreadID, MissionID: t.MissionID, AppID: t.AppID, Lineage: t.Lineage, JoinedAt: t.JoinedAt}); err != nil {
		return MissionView{}, err
	}
	if err := s.q.InsertAgentMissionEvent(ctx, tx, sqlc.InsertAgentMissionEventParams{MissionID: m.ID, At: eventTime(now),
		Kind: "started", App: m.RootApp, ThreadID: o.ThreadID}); err != nil {
		return MissionView{}, err
	}
	return MissionView{Mission: missionRow(m, now), Root: true, LiveThreads: 1}, nil
}

// The root issuer is pinned like a handoff's: a different organization
// issuing callbacks for the same thread cannot take over the mission.
func rootMatches(m sqlc.AgentMission, o EventOwner) bool {
	return m.RootOrg == o.IssuerOrg && m.RootAccount == o.IssuerAccount
}

func (s *Store) missionView(ctx context.Context, db sqlc.DBTX, m sqlc.AgentMission, t sqlc.AgentMissionThread, now time.Time) (MissionView, error) {
	v := MissionView{Mission: missionRow(m, now), Depth: int(t.Depth), Root: t.Depth == 0, Outside: t.Outside, Ref: t.MemberRef.String()}
	c, err := s.q.AgentMissionCounts(ctx, db, sqlc.AgentMissionCountsParams{MissionID: m.ID, AsOf: eventTime(now), RecentSince: eventTime(now)})
	if err != nil {
		return MissionView{}, err
	}
	w, err := s.q.AgentMissionWorkCounts(ctx, db, sqlc.AgentMissionWorkCountsParams{MissionID: m.ID, RecentSince: eventTime(now)})
	if err != nil {
		return MissionView{}, err
	}
	v.LiveThreads, v.Handoffs, v.Jobs = int(c.LiveThreads), int(c.Handoffs), int(w.Units)
	waiting, err := s.q.CountAgentMissionParkedCalls(ctx, db, m.ID)
	if err != nil {
		return MissionView{}, err
	}
	v.WaitingCalls = int(waiting)
	priced, err := s.missionPriceMillicents(ctx, db, m.ID, now)
	if err != nil {
		return MissionView{}, err
	}
	v.SpentMillicents = saturatingAdd(v.SpentMillicents, priced)
	reported, err := s.q.AgentMissionReportedCosts(ctx, db, m.ID)
	if err != nil {
		return MissionView{}, err
	}
	for _, r := range reported {
		v.ReportedMillicents = saturatingAdd(v.ReportedMillicents, r.Millicents)
		v.UnreportedClaims += int(r.Unreported)
	}
	if v.State != MissionOpen {
		v.LiveThreads = 0
	}
	return v, nil
}

// MissionFor returns the calling thread's mission, or ErrNotFound.
func (s *Store) MissionFor(ctx context.Context, o EventOwner, now time.Time) (MissionView, error) {
	t, err := s.q.AgentMissionThread(ctx, s.pool, sqlc.AgentMissionThreadParams{EndpointID: eventID(o.EndpointID), ThreadID: o.ThreadID})
	if errors.Is(err, pgx.ErrNoRows) {
		return MissionView{}, ErrNotFound
	}
	if err != nil {
		return MissionView{}, err
	}
	m, err := s.q.AgentMission(ctx, s.pool, t.MissionID)
	if err != nil {
		return MissionView{}, err
	}
	return s.missionView(ctx, s.pool, m, t, now)
}

// activeMember is the thread's membership. A worker that joined by claiming
// a job is not a member any more once that mission ended: it serves its
// queue, not the mission, and takes other work next.
func (s *Store) activeMember(ctx context.Context, db sqlc.DBTX, endpoint pgtype.UUID, thread string, now time.Time) (sqlc.AgentMissionThread, error) {
	t, err := s.q.AgentMissionThread(ctx, db, sqlc.AgentMissionThreadParams{EndpointID: endpoint, ThreadID: thread})
	if err != nil || !t.WorkID.Valid {
		return t, err
	}
	m, err := s.q.AgentMission(ctx, db, t.MissionID)
	if err == nil && missionRow(m, now).State != MissionOpen {
		return sqlc.AgentMissionThread{}, pgx.ErrNoRows
	}
	return t, err
}

// MissionThreadOpen reports whether a thread belongs to a mission and
// whether that mission is still open. See activeMember for job workers.
func (s *Store) MissionThreadOpen(ctx context.Context, endpointID, threadID string, now time.Time) (member, open bool, err error) {
	r, err := s.q.AgentMissionThreadState(ctx, s.pool, sqlc.AgentMissionThreadStateParams{EndpointID: eventID(endpointID), ThreadID: threadID})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	open = r.State == MissionOpen && now.Before(r.DeadlineAt.Time)
	return open || !r.ByJob, open, nil
}

// CloseMission finishes or cancels the root thread's mission. Both cancel
// every open handoff the mission's threads sent; the delivery worker then
// tells each participant. Repeating the same close returns the mission.
func (s *Store) CloseMission(ctx context.Context, o EventOwner, final string, now time.Time) (MissionView, error) {
	if final != MissionFinished && final != MissionCancelled {
		return MissionView{}, fmt.Errorf("agents: invalid mission close state %q", final)
	}
	var out MissionView
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.q.LockAgentHandoffs(ctx, tx, o.AccountID); err != nil {
			return err
		}
		t, m, err := s.rootMission(ctx, tx, o)
		if err != nil {
			return err
		}
		switch view := missionRow(m, now); {
		case m.State == final:
			out, err = s.missionView(ctx, tx, m, t, now)
			return err
		case m.State != MissionOpen:
			return ErrMissionClosed
		case view.State == MissionExpired:
			final = MissionExpired
		}
		if m, err = s.closeMission(ctx, tx, m, final, now); err != nil {
			return err
		}
		out, err = s.missionView(ctx, tx, m, t, now)
		return err
	})
	if err == nil && out.State == MissionExpired {
		return out, ErrMissionClosed
	}
	return out, err
}

func (s *Store) rootMission(ctx context.Context, tx pgx.Tx, o EventOwner) (sqlc.AgentMissionThread, sqlc.AgentMission, error) {
	t, err := s.q.AgentMissionThread(ctx, tx, sqlc.AgentMissionThreadParams{EndpointID: eventID(o.EndpointID), ThreadID: o.ThreadID})
	if errors.Is(err, pgx.ErrNoRows) {
		return t, sqlc.AgentMission{}, ErrNotFound
	}
	if err != nil {
		return t, sqlc.AgentMission{}, err
	}
	m, err := s.q.LockAgentMission(ctx, tx, t.MissionID)
	if err != nil {
		return t, m, err
	}
	if t.Depth != 0 || !rootMatches(m, o) {
		return t, m, ErrMissionNotRoot
	}
	return t, m, nil
}

func (s *Store) closeMission(ctx context.Context, tx pgx.Tx, m sqlc.AgentMission, final string, now time.Time) (sqlc.AgentMission, error) {
	cancelled, err := s.q.CancelAgentMissionHandoffs(ctx, tx, sqlc.CancelAgentMissionHandoffsParams{AsOf: eventTime(now), MissionID: m.ID})
	if err != nil {
		return m, err
	}
	for _, h := range cancelled {
		if err := s.q.InsertAgentMissionHandoffEvent(ctx, tx, sqlc.InsertAgentMissionHandoffEventParams{
			At: eventTime(now), Kind: "handoff_cancelled", HandoffID: h.ID, Reason: "mission_" + final}); err != nil {
			return m, err
		}
	}
	if err := s.q.CancelOpenAgentMissionTasks(ctx, tx, sqlc.CancelOpenAgentMissionTasksParams{MissionID: m.ID, AsOf: eventTime(now),
		Reason: "mission_" + final}); err != nil {
		return m, err
	}
	closed, err := s.q.CloseAgentMission(ctx, tx, sqlc.CloseAgentMissionParams{FinalState: final, AsOf: eventTime(now), ID: m.ID})
	if err != nil {
		return m, err
	}
	return closed, s.q.InsertAgentMissionEvent(ctx, tx, sqlc.InsertAgentMissionEventParams{MissionID: m.ID, At: eventTime(now),
		Kind: final, App: m.RootApp, ThreadID: missionRow(m, now).RootThread})
}

// MissionTimeline pages the root thread's mission events after a sequence.
func (s *Store) MissionTimeline(ctx context.Context, o EventOwner, after int64, limit int) ([]MissionEvent, error) {
	var out []MissionEvent
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		_, m, err := s.rootMission(ctx, tx, o)
		if err != nil {
			return err
		}
		out, err = s.missionEvents(ctx, tx, m.ID, after, limit)
		return err
	})
	return out, err
}

func (s *Store) missionEvents(ctx context.Context, db sqlc.DBTX, mission pgtype.UUID, after int64, limit int) ([]MissionEvent, error) {
	rows, err := s.q.AgentMissionEvents(ctx, db, sqlc.AgentMissionEventsParams{MissionID: mission, AfterID: after, MaxRows: int32(limit)})
	if err != nil {
		return nil, err
	}
	return missionEventRows(rows), nil
}

func missionEventRows(rows []sqlc.AgentMissionEvent) []MissionEvent {
	out := make([]MissionEvent, 0, len(rows))
	for _, r := range rows {
		e := MissionEvent{Seq: r.ID, At: r.At.Time.UTC(), Kind: r.Kind, App: r.App, Thread: r.ThreadID, Depth: int(r.Depth),
			PeerApp: r.PeerApp, Reason: r.Reason, Ref: r.Ref}
		if r.HandoffID.Valid {
			e.HandoffID = r.HandoffID.String()
		}
		out = append(out, e)
	}
	return out
}

// SweepMissions closes missions past their deadline and deletes missions
// closed longer than the retention window. The callback worker runs it
// before delivering handoffs, so cancellations it causes go out at once.
func (s *Store) SweepMissions(ctx context.Context, now time.Time) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		due, err := s.q.DueAgentMissions(ctx, tx, eventTime(now))
		if err != nil {
			return err
		}
		for _, id := range due {
			m, err := s.q.LockAgentMission(ctx, tx, id)
			if err != nil {
				return err
			}
			if _, err := s.closeMission(ctx, tx, m, MissionExpired, now); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := s.sweepMissionTasks(ctx, now); err != nil {
		return err
	}
	if err := s.q.ReleaseStaleAgentMissionWork(ctx, s.pool, eventTime(now)); err != nil {
		return err
	}
	if err := s.finishIdleA2AMissions(ctx, now); err != nil {
		return err
	}
	if err := s.refreshMissionSpend(ctx, now); err != nil {
		return err
	}
	return s.q.DeleteOldAgentMissions(ctx, s.pool, eventTime(now.Add(-missionRetention)))
}

// admitMissionHandoff checks a member thread's handoff against its
// mission, under the account handoff lock and the mission row lock.
func (s *Store) admitMissionHandoff(ctx context.Context, tx pgx.Tx, member sqlc.AgentMissionThread, route sqlc.AgentHandoffRouteRow, recipient string, priceCents int64, now time.Time) error {
	m, err := s.q.LockAgentMission(ctx, tx, member.MissionID)
	if err != nil {
		return err
	}
	if missionRow(m, now).State != MissionOpen {
		return ErrMissionClosed
	}
	refuse := func(code, limit string, max, observed int) *MissionRefusal {
		return &MissionRefusal{Code: code, Limit: limit, Max: max, Observed: observed,
			mission: m.ID, app: route.SenderApp, thread: member.ThreadID, depth: member.Depth, peer: recipient, outside: member.Outside}
	}
	// An outside member's own handoffs are paid by its account, so the
	// owner's budget does not stop them; depth, loops and counts still do.
	if m.BudgetReachedAt.Valid && !member.Outside {
		r := refuse(MissionBudgetReached, "budget_cents", int(m.BudgetCents), int(m.SpentMillicents/api.MillicentsPerCent))
		r.full = true
		return r
	}
	// A paid handoff reserves its price now (slice 3c): recorded spend
	// plus every open or charged price plus this one must fit the budget.
	if priceCents > 0 && !member.Outside && m.BudgetCents > 0 {
		priced, err := s.missionPriceMillicents(ctx, tx, m.ID, now)
		if err != nil {
			return err
		}
		if after := saturatingAdd(saturatingAdd(m.SpentMillicents, priced), priceCents*api.MillicentsPerCent); after > m.BudgetCents*api.MillicentsPerCent {
			return refuse(MissionBudgetReached, "budget_cents", int(m.BudgetCents), int(after/api.MillicentsPerCent))
		}
	}
	if depth := int(member.Depth) + 1; depth > int(m.MaxDepth) {
		return refuse("mission_depth_exceeded", "max_depth", int(m.MaxDepth), depth)
	}
	// An outside A2A agent (slice 5c) is outside the chain; its nominal
	// recipient is the sending app itself.
	outside := strings.HasPrefix(recipient, A2ARemotePrefix)
	// Lineage may hold keyed hashes of apps above an inbound A2A task
	// (slice 5d).
	if !m.AllowRevisits && !outside && (route.RecipientID == member.AppID || s.inChain(member.Lineage, route.RecipientID)) {
		return refuse("mission_cycle", "allow_revisits", 0, 1)
	}
	c, err := s.q.AgentMissionCounts(ctx, tx, sqlc.AgentMissionCountsParams{MissionID: m.ID, AsOf: eventTime(now),
		RecentSince: eventTime(now.Add(-time.Minute))})
	if err != nil {
		return err
	}
	switch {
	case int(c.LiveThreads) >= int(m.MaxThreads):
		return refuse("mission_thread_limit", "max_threads", int(m.MaxThreads), int(c.LiveThreads))
	case int(c.Handoffs) >= int(m.MaxHandoffs):
		return refuse("mission_handoff_limit", "max_handoffs", int(m.MaxHandoffs), int(c.Handoffs))
	case int(c.RecentHandoffs) >= api.AgentMissionHandoffsPerMinute:
		return refuse("mission_rate_limited", "handoffs_per_minute", api.AgentMissionHandoffsPerMinute, int(c.RecentHandoffs))
	}
	return nil
}

// joinMission adds the handoff's receiving thread to the sender's mission.
// A thread in another account, or started by one, joins as an outside
// member (slice 3b).
func (s *Store) joinMission(ctx context.Context, tx pgx.Tx, member sqlc.AgentMissionThread, r sqlc.AgentHandoff, now time.Time) error {
	lineage := append(slices.Clone(member.Lineage), member.AppID)
	cross := r.ListingID.Valid
	if err := s.q.InsertAgentMissionThread(ctx, tx, sqlc.InsertAgentMissionThreadParams{EndpointID: r.RecipientEndpoint,
		ThreadID: "handoff-" + r.ID.String(), MissionID: member.MissionID, AppID: r.RecipientAppID, Depth: member.Depth + 1,
		Lineage: lineage, HandoffID: r.ID, JoinedAt: eventTime(now), Outside: member.Outside || cross}); err != nil {
		return err
	}
	reason := ""
	if cross {
		reason = "other_account"
	}
	return s.q.InsertAgentMissionHandoffEvent(ctx, tx, sqlc.InsertAgentMissionHandoffEventParams{At: eventTime(now),
		Kind: "handoff_offered", HandoffID: r.ID, Reason: reason})
}

// recordRefusal keeps a refused handoff on the timeline. It runs after the
// refused transaction rolled back. It is best effort: the refusal itself is
// what the agent must see.
func (s *Store) recordRefusal(ctx context.Context, e *MissionRefusal, now time.Time) {
	_ = s.q.InsertAgentMissionRefusal(ctx, s.pool, sqlc.InsertAgentMissionRefusalParams{MissionID: e.mission, At: eventTime(now),
		App: e.app, ThreadID: e.thread, Depth: e.depth, PeerApp: e.peer, Reason: e.Code, MaxEvents: api.AgentMissionEventsMax,
		Outside: e.outside})
}
