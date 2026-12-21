package agents

// ADR-20261218143724 slice 1d (D2): a member's call that the mission's
// budget refuses waits for a person instead of being answered at once.
// The acknowledged invocation stays unanswered until the budget is raised,
// when the callback worker runs it again through invokeObserved, or until
// the mission ends, when that same path answers mission_closed.
import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type missionNoticeStore interface {
	QueueMissionBudgetNotices(ctx context.Context, reviewBase string, now time.Time) error
}

// queueMissionBudgetNotices tells meterd which missions now wait for a
// budget decision.
func (h *Handler) queueMissionBudgetNotices(ctx context.Context) error {
	s, ok := h.Store.(missionNoticeStore)
	if !ok || h.MissionsReleased == nil || h.MissionReviewBase == "" {
		return nil
	}
	return s.QueueMissionBudgetNotices(ctx, h.MissionReviewBase, h.now())
}

type missionParkStore interface {
	ParkMissionCall(ctx context.Context, o agentstore.EventOwner, mission, callID, operation string, invocation []byte, now time.Time) (bool, error)
	ClaimParkedMissionCalls(ctx context.Context, now time.Time) ([]agentstore.ParkedCall, error)
	FinishParkedMissionCall(ctx context.Context, c agentstore.ParkedCall) error
}

var _ missionParkStore = (*agentstore.Store)(nil)

// ResumeCallerFunc rebuilds the app credential a resumed call runs with:
// the app that owns the thread's endpoint, as a workload caller of its own
// account. An error drops the call's resume to an answer.
type ResumeCallerFunc func(ctx context.Context, accountID, appID string) (*CallbackCaller, error)

func (h *Handler) missionParkStore() missionParkStore {
	if h.MissionsReleased == nil {
		return nil
	}
	s, _ := h.Store.(missionParkStore)
	return s
}

// refuseOrPark answers a mission refusal, or parks the call when the
// refusal is the mission's budget and the mission can hold it.
func (h *Handler) refuseOrPark(ctx context.Context, g CallbackToken, inv rapInvocation, err error) *api.Problem {
	var refusal *agentstore.MissionRefusal
	if store := h.missionParkStore(); store != nil && errors.As(err, &refusal) && refusal.Parkable() && inv.validToolCallIDs() {
		raw, merr := json.Marshal(inv)
		owner := agentstore.EventOwner{AccountID: g.AccountID, EndpointID: g.EndpointID, ThreadID: g.ThreadID}
		if merr == nil {
			parked, perr := store.ParkMissionCall(ctx, owner, refusal.MissionID(), inv.ID, inv.Operation, raw, h.now())
			switch {
			case perr != nil:
				h.warn("park mission call", "err", perr, "mission_id", refusal.MissionID())
			case parked:
				return nil // answered when a person decides
			}
		}
	}
	return h.answerTool(ctx, g, inv, err.Error())
}

// resumeParkedMissionCalls runs parked calls whose mission's budget was
// raised or whose mission ended. A call refused again parks again.
func (h *Handler) resumeParkedMissionCalls(ctx context.Context) error {
	store := h.missionParkStore()
	if store == nil {
		return nil
	}
	calls, err := store.ClaimParkedMissionCalls(ctx, h.now())
	if err != nil {
		return err
	}
	for _, c := range calls {
		h.resumeParkedCall(ctx, c)
		if err := store.FinishParkedMissionCall(context.WithoutCancel(ctx), c); err != nil {
			h.warn("finish parked mission call", "err", err, "call_id", c.CallID)
		}
	}
	return nil
}

func (h *Handler) resumeParkedCall(ctx context.Context, c agentstore.ParkedCall) {
	var inv rapInvocation
	if json.Unmarshal(c.Invocation, &inv) != nil {
		return
	}
	token, ok := strings.CutPrefix(inv.CallbackURL, h.CallbackBaseURL+"/v1/agent-callbacks/")
	if !ok {
		return
	}
	// The URL was good when the call parked; a thread whose callbacks were
	// revoked since then is gone and gets nothing.
	grant, err := h.Callbacks.Verify(token, c.ParkedAt)
	if err != nil || grant.AccountID != c.AccountID || grant.EndpointID != c.EndpointID || grant.ThreadID != c.ThreadID {
		return
	}
	if revokedAt, revoked, err := h.Revocations.CallbacksRevokedAt(ctx, grant.EndpointID, grant.ThreadID); err != nil ||
		revoked && !grant.IssuedAt.After(revokedAt) {
		return
	}
	var caller *CallbackCaller
	if h.ResumeCaller != nil {
		endpoint, err := h.Inbox.ManagedRealtimeEndpointByID(ctx, grant.EndpointID)
		if err == nil {
			caller, err = h.ResumeCaller(ctx, grant.AccountID, endpoint.AppID)
		}
		if err != nil {
			h.warn("resume parked mission call", "err", err, "call_id", c.CallID)
			_ = h.answerTool(ctx, grant, inv, "the call waited for its mission's budget and could not run afterwards: its app is no longer available")
			return
		}
	}
	if problem := h.invokeObserved(ctx, grant, inv, caller); problem != nil {
		h.warn("resume parked mission call", "status", problem.Status, "detail", problem.Detail, "call_id", c.CallID)
	}
}
