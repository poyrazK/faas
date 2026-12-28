package agents

// ADR-20261218143724 slice 1b. Tools that start work outside handoffs
// reserve it against the calling thread's mission before they run, and
// settle it after with the IDs they created. A worker that claims a
// member's job joins the mission. When a mission ends, its started jobs,
// runs and sandbox sessions are stopped.
import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type missionWorkStore interface {
	ReserveMissionWork(context.Context, agentstore.MissionWork, time.Time) (string, error)
	SettleMissionWork(ctx context.Context, id string, refs []string, now time.Time) error
	JoinMissionByJob(ctx context.Context, worker agentstore.EventOwner, messageID string, now time.Time) error
	ClaimMissionCancellations(context.Context, time.Time) ([]agentstore.MissionWorkCancel, error)
	MarkMissionWorkCancelled(ctx context.Context, id string, now time.Time) error
}

var _ missionWorkStore = (*agentstore.Store)(nil)

func (h *Handler) missionWorkStore() missionWorkStore {
	if h.MissionsReleased == nil {
		return nil
	}
	s, _ := h.Store.(missionWorkStore)
	return s
}

type missionWorkKey struct{}

type missionWorkNote struct {
	id   string
	refs []string
}

// missionWorkID is the reservation the dispatch holds, or "".
func missionWorkID(ctx context.Context) string {
	if n, ok := ctx.Value(missionWorkKey{}).(*missionWorkNote); ok {
		return n.id
	}
	return ""
}

// noteMissionWork records IDs of work a tool created, for the reservation
// the dispatch holds. Without one it does nothing.
func noteMissionWork(ctx context.Context, refs ...string) {
	n, ok := ctx.Value(missionWorkKey{}).(*missionWorkNote)
	if !ok {
		return
	}
	for _, r := range refs {
		if r != "" {
			n.refs = append(n.refs, r)
		}
	}
}

// missionWorkFor classifies a call that may start mission work. Arguments
// the tool would refuse start nothing and reserve nothing.
func missionWorkFor(inv rapInvocation) (kind string, units int, queue string) {
	var args struct {
		Queue  string            `json:"queue"`
		Items  []json.RawMessage `json:"items"`
		Action string            `json:"action"`
	}
	switch inv.Operation {
	case toolEnqueue, toolEnqueueAfter, toolEnqueueBatch, toolSandbox:
		if json.Unmarshal(inv.Arguments, &args) != nil {
			return "", 0, ""
		}
	}
	switch inv.Operation {
	case toolEnqueue, toolEnqueueAfter:
		return agentstore.MissionWorkJob, 1, args.Queue
	case toolEnqueueBatch:
		if len(args.Items) == 0 || len(args.Items) > api.AgentMissionWorkUnitsMax {
			return "", 0, ""
		}
		return agentstore.MissionWorkJob, len(args.Items), args.Queue
	case toolRun:
		return agentstore.MissionWorkRun, 1, ""
	case toolTask, toolListMCPTools, toolCallMCPTool:
		// The MCP tools run the connection's generated Run task.
		return agentstore.MissionWorkTask, 1, ""
	case toolPipeline:
		return agentstore.MissionWorkPipeline, 1, ""
	case toolMarketCall:
		return agentstore.MissionWorkMarket, 1, ""
	case toolSandbox:
		if args.Action == "open" || args.Action == "restore" || args.Action == "fork" {
			return agentstore.MissionWorkSandbox, 1, ""
		}
	}
	return "", 0, ""
}

// missionWorkHandle reserves the call's work against the thread's mission
// and wraps the handler to settle it. A refusal becomes the tool result.
func (h *Handler) missionWorkHandle(ctx context.Context, g CallbackToken, inv rapInvocation, caller *CallbackCaller, handle toolHandler) (toolHandler, *api.Problem) {
	store := h.missionWorkStore()
	kind, units, queue := missionWorkFor(inv)
	if store == nil || kind == "" || !inv.validToolCallIDs() {
		return handle, nil
	}
	owner := agentstore.EventOwner{AccountID: g.AccountID, EndpointID: g.EndpointID, ThreadID: g.ThreadID,
		IssuerOrg: g.IssuerOrgID, IssuerAccount: g.IssuerAccountID, IssuerRevision: g.IssuerOrgVersion}
	most, call := int64(0), ""
	if kind == agentstore.MissionWorkMarket {
		var ok bool
		var err error
		if most, ok, err = h.marketMost(ctx, g, inv, caller); err != nil {
			return nil, api.ErrCapacity("could not read the service's price")
		} else if !ok {
			return handle, nil // the tool refuses it, so nothing starts
		}
		call = marketCallID(g, inv)
	}
	id, err := store.ReserveMissionWork(ctx, agentstore.MissionWork{Owner: owner, IssuedAt: g.IssuedAt, CallID: inv.ID,
		Kind: kind, Queue: queue, Units: units, MarketCallID: call, MaxMillicents: most}, h.now())
	var refusal *agentstore.MissionRefusal
	switch {
	case errors.As(err, &refusal):
		return func(ctx context.Context, g CallbackToken, inv rapInvocation, _ *CallbackCaller) *api.Problem {
			return h.refuseOrPark(ctx, g, inv, err)
		}, nil
	case errors.Is(err, agentstore.ErrMissionClosed):
		return func(ctx context.Context, g CallbackToken, inv rapInvocation, _ *CallbackCaller) *api.Problem {
			return h.answerTool(ctx, g, inv, err.Error())
		}, nil
	case err != nil:
		return nil, api.ErrCapacity("could not check the thread's mission")
	case id == "":
		return handle, nil
	}
	return func(ctx context.Context, g CallbackToken, inv rapInvocation, caller *CallbackCaller) *api.Problem {
		note := &missionWorkNote{id: id}
		problem := handle(context.WithValue(ctx, missionWorkKey{}, note), g, inv, caller)
		// Settle even if the request ended: the work exists either way.
		if err := store.SettleMissionWork(context.WithoutCancel(ctx), id, note.refs, h.now()); err != nil {
			h.warn("settle mission work", "err", err, "work_id", id)
		}
		return problem
	}, nil
}

// joinMissionByClaim puts a worker thread that claimed a job into the
// mission of the thread that queued it. Best effort: the claim stands.
func (h *Handler) joinMissionByClaim(ctx context.Context, in state.AgentQueueRequest, out state.AgentQueueResult) {
	store := h.missionWorkStore()
	if store == nil || in.Operation != state.AgentClaimWork || out.ClaimID == "" || out.MessageID == "" {
		return
	}
	worker := agentstore.EventOwner{AccountID: in.AccountID, EndpointID: in.EndpointID, ThreadID: in.ThreadID}
	if err := store.JoinMissionByJob(ctx, worker, out.MessageID, h.now()); err != nil {
		h.warn("join mission by claim", "err", err, "message_id", out.MessageID)
	}
}

// CancelMissionWork stops started work of ended missions. Tasks and
// pipelines have no stop and end within their own timeouts; they are only
// marked.
func (h *Handler) CancelMissionWork(ctx context.Context) error {
	store := h.missionWorkStore()
	if store == nil {
		return nil
	}
	items, err := store.ClaimMissionCancellations(ctx, h.now())
	if err != nil {
		return err
	}
	var failures []error
	for _, w := range items {
		if err := h.stopMissionWork(ctx, w); err != nil {
			failures = append(failures, fmt.Errorf("stop mission %s %s: %w", w.Kind, w.ID, err))
			continue
		}
		if err := store.MarkMissionWorkCancelled(ctx, w.ID, h.now()); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

func (h *Handler) stopMissionWork(ctx context.Context, w agentstore.MissionWorkCancel) error {
	switch w.Kind {
	case agentstore.MissionWorkJob:
		return h.cancelMissionJobs(ctx, w)
	case agentstore.MissionWorkRun:
		for _, id := range w.Refs {
			if h.Store == nil {
				return nil
			}
			_, err := h.Store.CancelRun(ctx, w.Owner.AccountID, id)
			if err != nil && !errors.Is(err, agentstore.ErrNotFound) && !errors.Is(err, agentstore.ErrFinished) {
				return err
			}
		}
	case agentstore.MissionWorkSandbox:
		for _, id := range w.Refs {
			if h.BrowserSessions == nil {
				return nil
			}
			if _, err := h.BrowserSessions.CloseSandbox(ctx, w.Owner.AccountID, id); err != nil && !errors.Is(err, agentstore.ErrNotFound) {
				return err
			}
		}
	}
	return nil
}

// cancelMissionJobs cancels each job as the thread that queued it, through
// the same queue operation that thread could call.
func (h *Handler) cancelMissionJobs(ctx context.Context, w agentstore.MissionWorkCancel) error {
	if h.WorkQueues == nil {
		return nil
	}
	o := w.Owner
	for _, id := range w.Refs {
		in := state.AgentQueueRequest{AccountID: o.AccountID, EndpointID: o.EndpointID, ThreadID: o.ThreadID,
			IssuerOrg: o.IssuerOrg, IssuerAccount: o.IssuerAccount, IssuerRevision: o.IssuerRevision, IssuedAt: w.IssuedAt,
			CallID: "mission-cancel-" + w.ID + "-" + id, Operation: state.AgentCancelWork, Queue: w.Queue, MessageIDs: []string{id}}
		_, err := h.WorkQueues.AgentQueue(ctx, in)
		// A job that finished, a queue that is gone and a call already
		// made all leave nothing more to stop.
		if err != nil && queueToolError(err) == "" && !errors.Is(err, state.ErrAgentQueueCall) {
			return err
		}
	}
	return nil
}

func (h *Handler) warn(msg string, args ...any) {
	if h.Log != nil {
		h.Log.Warn(msg, args...)
	}
}
