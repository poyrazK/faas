package agents

// ADR-20261218143724 slice 5d: A2A tasks in missions. An inbound task
// joins the receiving account's mission for its caller's A2A context,
// started on the context's first task. A Gregale caller's signed extension
// (verified by apid) carries the chain above the task: the depth of the
// receiving thread and keyed hashes of the apps above it. The receiving
// thread starts at that depth and loops back to any of those apps are
// refused. The caller's mission and this one stay separate records.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// A2AChain is the chain a Gregale caller's extension carried.
type A2AChain struct {
	// Depth is the receiving thread's depth: the caller's depth plus one.
	Depth int
	// Ancestors are the keyed hashes (version 8 UUIDs) of the apps above
	// the receiving thread, nearest last; len(Ancestors) == Depth.
	Ancestors []string
	// Revisits is the caller mission's allow_revisits.
	Revisits bool
	// Ref is the caller mission's opaque reference, kept on the timeline.
	Ref string
}

// WithA2AChainHash sets the keyed hash that turns an app ID into the
// ancestor form an extension carries. Every apid uses the same key, so a
// receiving apid can recognize its own apps in a chain. Startup only.
func (s *Store) WithA2AChainHash(f func(appID string) string) *Store {
	s.chainHash = f
	return s
}

// chainHashed reports whether a lineage entry is an ancestor hash rather
// than an app or consumer ID (both random, version 4).
func chainHashed(id pgtype.UUID) bool { return id.Valid && id.Bytes[6]>>4 == 8 }

// inChain reports whether app is among lineage, as an ID or as its hash.
func (s *Store) inChain(lineage []pgtype.UUID, app pgtype.UUID) bool {
	if slices.Contains(lineage, app) {
		return true
	}
	if s.chainHash == nil || !app.Valid {
		return false
	}
	h := eventID(s.chainHash(app.String()))
	return h.Valid && slices.Contains(lineage, h)
}

// A2AChainOut is the chain an outbound task from a thread passes on.
type A2AChainOut struct {
	// Depth is the outside receiving thread's depth; Ancestors (hashed)
	// are the apps above it, the sending app last.
	Depth     int
	Ancestors []string
	Revisits  bool
	// Mission is the sending thread's mission ID, or "".
	Mission string
}

// A2AChainFor is the chain above an outbound task (slice 5c) its sending
// thread passes on: the thread's mission lineage when it is a member, else
// the chain its own inbound A2A task carried, else just its app.
func (s *Store) A2AChainFor(ctx context.Context, taskID string) (A2AChainOut, error) {
	if s.chainHash == nil {
		return A2AChainOut{}, errors.New("agents: A2A chain hash not configured")
	}
	task, err := s.q.AgentHandoffByID(ctx, s.pool, eventID(taskID))
	if err != nil {
		return A2AChainOut{}, err
	}
	endpointID, threadID, appID := task.SenderEndpoint.String(), task.SenderThread, task.SenderAppID.String()
	var lineage []pgtype.UUID
	out := A2AChainOut{}
	t, err := s.q.AgentMissionThread(ctx, s.pool, sqlc.AgentMissionThreadParams{EndpointID: task.SenderEndpoint, ThreadID: threadID})
	switch {
	case err == nil:
		m, err := s.q.AgentMission(ctx, s.pool, t.MissionID)
		if err != nil {
			return out, err
		}
		lineage, out.Revisits, out.Mission = t.Lineage, m.AllowRevisits, m.ID.String()
	case errors.Is(err, pgx.ErrNoRows):
		if id, ok := strings.CutPrefix(threadID, "handoff-"); ok && eventID(id).Valid {
			h, err := s.q.AgentHandoffByID(ctx, s.pool, eventID(id))
			if err == nil && h.A2aConsumerID.Valid && h.RecipientEndpoint == eventID(endpointID) {
				lineage = h.A2aAncestors
			} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return out, err
			}
		}
	default:
		return out, err
	}
	for _, id := range append(slices.Clone(lineage), eventID(appID)) {
		if chainHashed(id) {
			out.Ancestors = append(out.Ancestors, id.String())
		} else {
			out.Ancestors = append(out.Ancestors, s.chainHash(id.String()))
		}
	}
	out.Depth = len(out.Ancestors)
	return out, nil
}

// checkA2AChain refuses a task whose chain is too deep or loops back to
// the receiving app, with or without a mission.
func (s *Store) checkA2AChain(route sqlc.AgentA2ARouteRow, c *A2AChain) error {
	if c == nil {
		return nil
	}
	if c.Depth > api.AgentMissionMaxDepth {
		return &MissionRefusal{Code: "mission_depth_exceeded", Limit: "max_depth", Max: api.AgentMissionMaxDepth, Observed: c.Depth}
	}
	if !c.Revisits && s.chainHash != nil && slices.Contains(c.Ancestors, s.chainHash(route.RecipientID.String())) {
		return &MissionRefusal{Code: "mission_cycle", Limit: "allow_revisits", Max: 0, Observed: 1}
	}
	return nil
}

func chainUUIDs(c *A2AChain) []pgtype.UUID {
	out := []pgtype.UUID{}
	if c != nil {
		for _, a := range c.Ancestors {
			out = append(out, eventID(a))
		}
	}
	return out
}

// ValidA2AChain checks an extension's chain shape before it is trusted.
func ValidA2AChain(c A2AChain) bool {
	// One past the deepest thread is well formed: checkA2AChain refuses it
	// as too deep rather than treating it as no chain.
	if c.Depth < 1 || c.Depth > api.AgentMissionMaxDepth+1 || len(c.Ancestors) != c.Depth || len(c.Ref) > 64 {
		return false
	}
	for _, a := range c.Ancestors {
		u, err := uuid.Parse(a)
		if err != nil || u.Version() != 8 {
			return false
		}
	}
	return true
}

// a2aContextMission returns the open inbound mission of the caller's
// context, starting one if there is none. A mission past its deadline is
// closed first, so the context starts over.
func (s *Store) a2aContextMission(ctx context.Context, tx pgx.Tx, route sqlc.AgentA2ARouteRow, consumer string, in A2AOffer, now time.Time) (sqlc.AgentMission, error) {
	m, err := s.q.AgentA2AContextMission(ctx, tx, sqlc.AgentA2AContextMissionParams{EndpointID: route.RecipientEndpoint,
		ConsumerID: eventID(consumer), ContextID: in.ContextID})
	if err == nil {
		if missionRow(m, now).State == MissionOpen {
			return m, nil
		}
		if _, err := s.closeMission(ctx, tx, m, MissionExpired, now); err != nil {
			return m, err
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return m, err
	}
	title := "A2A context " + in.ContextID
	if len(title) > api.AgentMissionTitleMaxBytes {
		title = title[:api.AgentMissionTitleMaxBytes]
	}
	m, err = s.q.InsertAgentA2AMission(ctx, tx, sqlc.InsertAgentA2AMissionParams{AccountID: route.RecipientAccount, OrgID: route.OrgID,
		RootAppID: route.RecipientID, RootApp: route.RecipientApp, RootEndpoint: route.RecipientEndpoint, Title: title,
		MaxDepth: api.AgentMissionDefaultDepth, MaxThreads: api.AgentMissionDefaultThreads, MaxHandoffs: api.AgentMissionDefaultHandoffs,
		MaxJobs: api.AgentMissionDefaultJobs, CreatedAt: eventTime(now), DeadlineAt: eventTime(now.Add(api.AgentMissionDefaultSeconds * time.Second)),
		BudgetCents: route.MissionBudgetCents, ConsumerID: eventID(consumer), ContextID: in.ContextID})
	if err != nil {
		return m, err
	}
	return m, s.q.InsertAgentMissionEvent(ctx, tx, sqlc.InsertAgentMissionEventParams{MissionID: m.ID, At: eventTime(now),
		Kind: "started", App: m.RootApp, ThreadID: m.RootThread, Reason: "a2a"})
}

// admitA2AMission checks an inbound task against its context's mission:
// the mission's depth and counts, and its budget, which the receiving
// account pays.
func (s *Store) admitA2AMission(ctx context.Context, tx pgx.Tx, m sqlc.AgentMission, route sqlc.AgentA2ARouteRow, depth int, now time.Time) error {
	refuse := func(code, limit string, max, observed int) *MissionRefusal {
		return &MissionRefusal{Code: code, Limit: limit, Max: max, Observed: observed, mission: m.ID, app: "a2a", peer: route.RecipientApp}
	}
	if m.BudgetReachedAt.Valid {
		r := refuse(MissionBudgetReached, "budget_cents", int(m.BudgetCents), int(m.SpentMillicents/api.MillicentsPerCent))
		r.full = true
		return r
	}
	if depth > int(m.MaxDepth) {
		return refuse("mission_depth_exceeded", "max_depth", int(m.MaxDepth), depth)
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

// joinA2AMission makes the task's receiving thread a member. Without a
// chain the caller stands at depth 0, so the thread is at depth 1 with the
// consumer as its one ancestor.
func (s *Store) joinA2AMission(ctx context.Context, tx pgx.Tx, m sqlc.AgentMission, r sqlc.AgentHandoff, c *A2AChain, now time.Time) error {
	depth, lineage, ref := int32(1), []pgtype.UUID{r.A2aConsumerID}, ""
	if c != nil {
		depth, lineage, ref = int32(c.Depth), chainUUIDs(c), c.Ref
	}
	thread := "handoff-" + r.ID.String()
	if err := s.q.InsertAgentMissionThread(ctx, tx, sqlc.InsertAgentMissionThreadParams{EndpointID: r.RecipientEndpoint,
		ThreadID: thread, MissionID: m.ID, AppID: r.RecipientAppID, Depth: depth, Lineage: lineage, HandoffID: r.ID,
		JoinedAt: eventTime(now)}); err != nil {
		return err
	}
	return s.q.InsertAgentMissionEvent(ctx, tx, sqlc.InsertAgentMissionEventParams{MissionID: m.ID, At: eventTime(now),
		Kind: "handoff_offered", App: "a2a", ThreadID: thread, Depth: depth, HandoffID: r.ID, PeerApp: r.RecipientApp,
		Reason: "a2a", Ref: ref})
}

// finishIdleA2AMissions finishes inbound missions with nothing left to do,
// so a quiet context does not hold a mission open until its deadline. A
// later task in the context starts a new one.
func (s *Store) finishIdleA2AMissions(ctx context.Context, now time.Time) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		idle := sqlc.IdleAgentA2AMissionsParams{
			Cutoff: eventTime(now.Add(-api.AgentA2AMissionIdleSeconds * time.Second)), AsOf: eventTime(now)}
		ids, err := s.q.IdleAgentA2AMissions(ctx, tx, idle)
		if err != nil {
			return err
		}
		for _, id := range ids {
			m, err := s.q.LockAgentMission(ctx, tx, id)
			if err != nil {
				return err
			}
			if m.State != MissionOpen {
				continue
			}
			// A task may have arrived while this waited for the lock.
			still, err := s.q.IdleAgentA2AMissions(ctx, tx, sqlc.IdleAgentA2AMissionsParams{Cutoff: idle.Cutoff, AsOf: idle.AsOf, MissionID: id})
			if err != nil {
				return err
			}
			if len(still) == 0 {
				continue
			}
			if _, err := s.closeMission(ctx, tx, m, MissionFinished, now); err != nil {
				return err
			}
		}
		return nil
	})
}
