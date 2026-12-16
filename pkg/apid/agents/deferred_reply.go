package agents

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type deferredStore interface {
	ReserveAgentDeferredReply(context.Context, state.AgentDeferredReply) (state.AgentDeferredReply, error)
	AgentDeferredReply(context.Context, string, string, string) (state.AgentDeferredReply, error)
}

func (h *Handler) deferredStore() deferredStore {
	if store, ok := h.WorkQueues.(deferredStore); ok {
		return store
	}
	store, _ := h.Inbox.(deferredStore)
	return store
}

func deferredTool(tool string) bool {
	switch tool {
	case toolRun, toolTask, toolPipeline, toolSleep, toolGitHubSubscribe, toolBrowse, toolBrowser, toolDesktop, toolSandbox,
		toolSaveArtifact, toolGetArtifact, toolImportDependencyArtifact:
		return true
	}
	return false
}

// The reservation commits before any external action. Never keep a transaction
// open while dispatching. A crash leaves an idempotent retry, not a free key.
func (h *Handler) reserveDeferred(ctx context.Context, g CallbackToken, inv rapInvocation, caller *CallbackCaller) (context.Context, CallbackToken, bool, *api.Problem) {
	store := h.deferredStore()
	if store == nil || (caller == nil && inv.Operation != toolSleep) {
		return ctx, g, false, nil
	}
	if strings.ContainsRune(inv.ID, 0) {
		return ctx, g, false, api.ErrValidation("invalid tool call ID")
	}
	raw, err := json.Marshal([]any{inv.Operation, inv.ID, inv.CallID, inv.Arguments})
	if err != nil {
		return ctx, g, false, api.ErrValidation("invalid tool invocation")
	}
	hash := sha256.Sum256(raw)
	call, err := store.ReserveAgentDeferredReply(ctx, state.AgentDeferredReply{
		Grant: inboxGrant(g), EndpointID: g.EndpointID, ThreadID: g.ThreadID, CallID: inv.ID, Operation: inv.Operation, Digest: hex.EncodeToString(hash[:])})
	if errors.Is(err, state.ErrAgentQueueCall) {
		return ctx, g, false, toolCallConflict()
	}
	if err != nil {
		return ctx, g, false, api.ErrCapacity("could not reserve the deferred tool result")
	}
	if !call.Grant.IssuedAt.Equal(g.IssuedAt) {
		// A newly issued URL cannot revive a revoked operation.
		g.IssuedAt = call.Grant.IssuedAt
		live, err := h.threadExists(ctx, g)
		if err != nil {
			return ctx, g, false, api.ErrCapacity("could not check original callback")
		}
		if !live {
			return ctx, g, false, errCallbackGone
		}
	}
	if call.Handled {
		return ctx, g, true, nil
	}
	return state.WithAgentDeferredReply(ctx, call), g, false, nil
}

// An artifact transfer is delivered by the sandbox action worker.
func matchingDeferredTool(reserved, delivering string) bool {
	return reserved == delivering || delivering == toolSandbox &&
		(reserved == toolSaveArtifact || reserved == toolGetArtifact || reserved == toolImportDependencyArtifact)
}

// The original grant travels with the durable call, independently of the
// run, sandbox or execution store. Check it again before sealing a reply.
// A deployment can also drain older callbacks created before reservations.
func (h *Handler) deferredOwner(ctx context.Context, g CallbackToken, operation, id string) (context.Context, CallbackToken, error) {
	store := h.deferredStore()
	if store == nil {
		return ctx, g, nil
	}
	call, err := store.AgentDeferredReply(ctx, g.EndpointID, g.ThreadID, id)
	if errors.Is(err, state.ErrNotFound) {
		// Only drain legacy links within the reservation retention window.
		// A missing record after cleanup must never strip an issuer.
		if !g.IssuedAt.After(h.now().Add(-32 * 24 * time.Hour)) {
			return ctx, g, state.ErrNotFound
		}
		return ctx, g, nil
	}
	if err != nil {
		return ctx, g, err
	}
	a := call.Grant
	if call.CallID != id || !matchingDeferredTool(call.Operation, operation) || a.AccountID != g.AccountID ||
		!a.IssuedAt.Truncate(time.Microsecond).Equal(g.IssuedAt.Truncate(time.Microsecond)) {
		return ctx, g, state.ErrConflict
	}
	original, err := h.liveToolOwner(ctx, agentstore.EventOwner{AccountID: g.AccountID, EndpointID: g.EndpointID, ThreadID: g.ThreadID,
		IssuerOrg: a.IssuerOrg, IssuerAccount: a.IssuerAccount, IssuerRevision: a.IssuerRevision}, a.IssuedAt)
	if errors.Is(err, agentstore.ErrNotFound) || errors.Is(err, state.ErrNotFound) {
		return ctx, g, state.ErrNotFound
	}
	if err != nil {
		return ctx, g, err
	}
	original.Kinds = g.Kinds
	return state.WithAgentDeferredReply(ctx, call), original, nil
}
