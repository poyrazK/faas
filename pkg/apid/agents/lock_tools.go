package agents

// ADR-20261214124000. A lease coordinates cooperating agents. The app's
// permissions, approval policy and ability to write a resource are unchanged.
import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const (
	toolAcquireLock = "gregale_acquire_lock"
	toolRenewLock   = "gregale_renew_lock"
	toolReleaseLock = "gregale_release_lock"
	toolGetLock     = "gregale_get_lock"
)

type lockStore interface {
	ResourceLock(context.Context, agentstore.LockRequest) (agentstore.LockStatus, error)
	RegisterLock(context.Context, string) error
	ClaimLockEvents(context.Context, int32) ([]agentstore.LockEvent, error)
	LockEventCurrent(context.Context, agentstore.LockStatus) (bool, error)
	AckLockEvent(context.Context, agentstore.LockStatus) error
}

var _ lockStore = (*agentstore.Store)(nil)

func (h *Handler) lockStore() lockStore {
	s, _ := h.Store.(lockStore)
	return s
}

var resourceName = regexp.MustCompile(`^[a-z0-9][a-z0-9._:/-]{0,127}$`)

func lockTools() []rapTool {
	resource := map[string]any{"type": "string", "pattern": resourceName.String(), "description": "Shared name within this account and organization. Do not use secrets."}
	ttl := map[string]any{"type": "string", "description": "Duration from 1s to 1h in whole seconds. Default 15m."}
	wait := map[string]any{"type": "string", "description": "How long to wait, up to 24h. Default 1h. Use 0s to return busy immediately."}
	id := map[string]any{"type": "string", "format": "uuid"}
	return []rapTool{
		objectTool(toolAcquireLock, "Reserve a cooperative resource lock. Only work while held and unexpired. For waiting, park until a subscription event. Use the fence with cooperating services. No access is granted.",
			map[string]any{"resource": resource, "ttl": ttl, "wait_for": wait}, "resource"),
		objectTool(toolRenewLock, "Extend this thread's held lock by ttl, up to 24h from grant. Use a fresh call ID for each extension.", map[string]any{"lock_id": id, "ttl": ttl}, "lock_id"),
		objectTool(toolReleaseLock, "Release this thread's held lock or withdraw its queued request.", map[string]any{"lock_id": id}, "lock_id"),
		objectTool(toolGetLock, "Inspect a resource's current holder, or check this thread's request by lock_id. Supply exactly one, using a fresh call ID.", map[string]any{"resource": resource, "lock_id": id}),
	}
}

func lockDuration(raw string, fallback, minSec, maxSec int32) (int32, error) {
	if raw == "" {
		return fallback, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d%time.Second != 0 || d < time.Duration(minSec)*time.Second || d > time.Duration(maxSec)*time.Second {
		return 0, fmt.Errorf("use whole seconds from %ds to %ds", minSec, maxSec)
	}
	return int32(d / time.Second), nil
}

func parseLock(inv rapInvocation) (agentstore.LockRequest, error) {
	in := agentstore.LockRequest{CallID: inv.ID, ProviderCallID: inv.CallID}
	invalid := errors.New("invalid lock arguments: use a lowercase resource name or an owned lock_id as required")
	var err error
	switch inv.Operation {
	case toolAcquireLock:
		var args struct {
			Resource string `json:"resource"`
			TTL      string `json:"ttl"`
			Wait     string `json:"wait_for"`
		}
		if !eventArgs(inv.Arguments, &args) || !resourceName.MatchString(args.Resource) {
			return in, invalid
		}
		in.Resource, in.Operation = args.Resource, agentstore.LockAcquire
		in.Wait, err = lockDuration(args.Wait, api.AgentLockDefaultWaitSeconds, 0, api.AgentLockMaxWaitSeconds)
		if err != nil {
			return in, fmt.Errorf("invalid wait_for: %w", err)
		}
		in.TTL, err = lockDuration(args.TTL, api.AgentLockDefaultSeconds, 1, api.AgentLockMaxSeconds)
	case toolRenewLock:
		var args struct {
			ID  string `json:"lock_id"`
			TTL string `json:"ttl"`
		}
		if !eventArgs(inv.Arguments, &args) || !eventUUID(args.ID) {
			return in, invalid
		}
		in.ID, in.Operation = args.ID, agentstore.LockRenew
		in.TTL, err = lockDuration(args.TTL, api.AgentLockDefaultSeconds, 1, api.AgentLockMaxSeconds)
	case toolReleaseLock:
		var args struct {
			ID string `json:"lock_id"`
		}
		if !eventArgs(inv.Arguments, &args) || !eventUUID(args.ID) {
			return in, invalid
		}
		in.ID, in.Operation = args.ID, agentstore.LockRelease
	case toolGetLock:
		var args struct {
			Resource string `json:"resource"`
			ID       string `json:"lock_id"`
		}
		if !eventArgs(inv.Arguments, &args) {
			return in, invalid
		}
		byName := args.ID == "" && resourceName.MatchString(args.Resource)
		byID := args.Resource == "" && eventUUID(args.ID)
		if !byName && !byID {
			return in, invalid
		}
		in.Resource, in.ID, in.Operation = args.Resource, args.ID, agentstore.LockGet
	default:
		return in, invalid
	}
	if err != nil {
		return in, fmt.Errorf("invalid ttl: %w", err)
	}
	return in, nil
}

func (h *Handler) lockTool(ctx context.Context, g CallbackToken, inv rapInvocation, caller *CallbackCaller) *api.Problem {
	if caller == nil {
		return api.NewProblem(http.StatusUnauthorized, api.CodeUnauthorized, "App credential required", "Resource locks require the owning app credential")
	}
	s := h.lockStore()
	if s == nil {
		return api.ErrCapacity("agent resource locks unavailable")
	}
	ids, _ := json.Marshal([]any{inv.ID, inv.CallID})
	if len(ids) > 512 || strings.ContainsRune(inv.ID, 0) {
		return api.ErrValidation("invalid lock tool call IDs")
	}
	in, err := parseLock(inv)
	if err != nil {
		return h.answerTool(ctx, g, inv, err.Error())
	}
	revoked, _, err := h.Revocations.CallbacksRevokedAt(ctx, g.EndpointID, g.ThreadID)
	if err != nil {
		return api.ErrCapacity("could not check thread revocation")
	}
	if !g.IssuedAt.After(revoked) {
		return errCallbackGone
	}
	in.IssuedAt = g.IssuedAt
	in.Owner = agentstore.EventOwner{EndpointID: g.EndpointID, ThreadID: g.ThreadID, AccountID: g.AccountID, IssuerOrg: g.IssuerOrgID,
		IssuerAccount: g.IssuerAccountID, IssuerRevision: g.IssuerOrgVersion, RevokedBefore: revoked}
	status, err := s.ResourceLock(ctx, in)
	if err != nil {
		var limit *agentstore.LimitError
		switch {
		case errors.Is(err, agentstore.ErrNotFound):
			return h.answerTool(ctx, g, inv, "No such lock for this thread")
		case errors.Is(err, agentstore.ErrLockConflict):
			return h.answerTool(ctx, g, inv, "Lock closed, extension exceeds 24h, or call ID reused. Check gregale_get_lock with a new call ID.")
		case errors.As(err, &limit):
			return h.answerTool(ctx, g, inv, limit.Error())
		default:
			return h.problem(caller.Account, inv.Operation, err)
		}
	}
	return h.lockReply(ctx, g, inv, status)
}

func (h *Handler) lockReply(ctx context.Context, g CallbackToken, inv rapInvocation, status agentstore.LockStatus) *api.Problem {
	body, err := json.Marshal(status)
	if err != nil {
		return api.ErrCapacity("could not encode lock result")
	}
	if inv.Operation != toolAcquireLock || status.ID == "" {
		return h.answerTool(ctx, g, inv, string(body))
	}
	post, problem := subscriptionResultPost(g, inv, string(body))
	if problem != nil {
		return problem
	}
	if _, problem = h.publish(ctx, g, post); problem != nil {
		return problem
	}
	// The callback worker cannot publish a grant before the initial receipt.
	if err = h.lockStore().RegisterLock(ctx, status.ID); err != nil {
		return api.ErrCapacity("could not register lock notification")
	}
	return nil
}

func (h *Handler) DeliverLocks(ctx context.Context) (int, error) {
	s := h.lockStore()
	if s == nil || !h.callbacksConfigured() {
		return 0, nil
	}
	batch, err := s.ClaimLockEvents(ctx, runCallbackBatch)
	if err != nil {
		return 0, err
	}
	var failures []error
	n := 0
	for _, event := range batch {
		if err := h.deliverLock(ctx, event); err != nil {
			if !errors.Is(err, agentstore.ErrNotFound) {
				failures = append(failures, err)
			}
		} else {
			n++
		}
	}
	return n, errors.Join(failures...)
}

func (h *Handler) deliverLock(ctx context.Context, event agentstore.LockEvent) error {
	g, err := h.liveToolOwner(ctx, event.Owner, event.IssuedAt)
	if err != nil {
		return err
	}
	if problem := h.admit(ctx, g); problem != nil {
		return errors.New(problem.Title)
	}
	s := h.lockStore()
	status := event.Status
	current, err := s.LockEventCurrent(ctx, status)
	if err != nil {
		return err
	}
	if !current {
		return agentstore.ErrNotFound
	}
	body, err := json.Marshal(status)
	if err != nil {
		return err
	}
	if problem := h.publishSubscriptionEvent(ctx, g, "lock-"+status.ID, event.CallID, status.State, body); problem != nil {
		return errors.New(problem.Title)
	}
	return s.AckLockEvent(ctx, status)
}
