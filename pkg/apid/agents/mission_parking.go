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
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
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
	ParkMissionCall(ctx context.Context, o agentstore.EventOwner, refusal *agentstore.MissionRefusal, callID, operation string, invocation []byte, now time.Time) (bool, error)
	ClaimParkedMissionCalls(ctx context.Context, now time.Time) ([]agentstore.ParkedCall, error)
	FinishParkedMissionCall(ctx context.Context, c agentstore.ParkedCall) error
}

var _ missionParkStore = (*agentstore.Store)(nil)

// ResumeCallerFunc rebuilds the app credential a resumed call runs with:
// the app that owns the thread's endpoint, as a workload caller of its own
// account. ErrResumeCallerGone answers the call; any other error is retried.
type ResumeCallerFunc func(ctx context.Context, accountID, appID string) (*CallbackCaller, error)

// ErrResumeCallerGone is a thread whose app or its owner is gone or inactive.
var ErrResumeCallerGone = errors.New("the thread's app is no longer available")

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
			parked, perr := store.ParkMissionCall(ctx, owner, refusal, inv.ID, inv.Operation, raw, h.now())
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
// raised or freed, or whose mission ended. A call refused again parks again.
func (h *Handler) resumeParkedMissionCalls(ctx context.Context) error {
	store := h.missionParkStore()
	if store == nil {
		return nil
	}
	calls, claimErr := store.ClaimParkedMissionCalls(ctx, h.now())
	for _, c := range calls {
		if err := h.resumeParkedCall(ctx, c); err != nil {
			h.warn("resume parked mission call", "err", err, "call_id", c.CallID, "attempt", c.Attempts)
			if c.Attempts < api.AgentMissionParkedAttempts {
				continue // tried again once the lease ends
			}
			h.answerParkedCall(ctx, c, "the call waited for its mission's budget and could not run afterwards; try it again")
		}
		if err := store.FinishParkedMissionCall(context.WithoutCancel(ctx), c); err != nil {
			h.warn("finish parked mission call", "err", err, "call_id", c.CallID)
		}
	}
	return claimErr
}

// parkedGrant reads a parked call back. ok is false when nobody can take
// its answer any more.
func (h *Handler) parkedGrant(ctx context.Context, c agentstore.ParkedCall) (grant CallbackToken, inv rapInvocation, ok bool, err error) {
	if json.Unmarshal(c.Invocation, &inv) != nil {
		return grant, inv, false, nil //nolint:nilerr // ok is false: nobody can take the answer
	}
	token, found := strings.CutPrefix(inv.CallbackURL, h.CallbackBaseURL+"/v1/agent-callbacks/")
	if !found {
		return grant, inv, false, nil
	}
	// The URL was good when the call parked; a thread whose callbacks were
	// revoked since then is gone and gets nothing.
	grant, err = h.Callbacks.Verify(token, c.ParkedAt)
	if err != nil || grant.AccountID != c.AccountID || grant.EndpointID != c.EndpointID || grant.ThreadID != c.ThreadID {
		return grant, inv, false, nil //nolint:nilerr // ok is false: nobody can take the answer
	}
	revokedAt, revoked, err := h.Revocations.CallbacksRevokedAt(ctx, grant.EndpointID, grant.ThreadID)
	if err != nil {
		return grant, inv, false, fmt.Errorf("read callback revocation: %w", err)
	}
	return grant, inv, !revoked || grant.IssuedAt.After(revokedAt), nil
}

func (h *Handler) answerParkedCall(ctx context.Context, c agentstore.ParkedCall, text string) {
	grant, inv, ok, err := h.parkedGrant(ctx, c)
	if err != nil || !ok {
		return
	}
	if problem := h.answerTool(ctx, grant, inv, text); problem != nil {
		h.warn("answer parked mission call", "status", problem.Status, "detail", problem.Detail, "call_id", c.CallID)
	}
}

// resumeParkedCall runs the call again. An error is one worth retrying: the
// call has not been answered.
func (h *Handler) resumeParkedCall(ctx context.Context, c agentstore.ParkedCall) error {
	grant, inv, ok, err := h.parkedGrant(ctx, c)
	if err != nil || !ok {
		return err
	}
	var caller *CallbackCaller
	if h.ResumeCaller != nil {
		endpoint, err := h.Inbox.ManagedRealtimeEndpointByID(ctx, grant.EndpointID)
		if err == nil {
			caller, err = h.ResumeCaller(ctx, grant.AccountID, endpoint.AppID)
		}
		if errors.Is(err, state.ErrNotFound) || errors.Is(err, ErrResumeCallerGone) {
			h.warn("resume parked mission call", "err", err, "call_id", c.CallID)
			if problem := h.answerTool(ctx, grant, inv, "the call waited for its mission's budget and could not run afterwards: its app is no longer available"); problem != nil && retryableProblem(problem) {
				return errors.New(problem.Title)
			}
			return nil
		}
		if err != nil {
			return fmt.Errorf("resume caller: %w", err)
		}
	}
	problem := h.invokeObserved(ctx, grant, inv, caller)
	switch {
	case problem == nil:
		return nil
	case retryableProblem(problem):
		return fmt.Errorf("%s: %s", problem.Title, problem.Detail)
	}
	h.warn("resume parked mission call", "status", problem.Status, "detail", problem.Detail, "call_id", c.CallID)
	return nil
}

func retryableProblem(p *api.Problem) bool {
	return p.Status >= 500 || p.Status == http.StatusTooManyRequests
}
