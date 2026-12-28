package agents

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/onebox-faas/faas/pkg/agentinbox"
	"github.com/onebox-faas/faas/pkg/agentmcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/operations"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type deferredStore interface {
	ReserveAgentDeferredReply(context.Context, state.AgentDeferredReply) (state.AgentDeferredReply, error)
	AgentDeferredReply(context.Context, string, string, string) (state.AgentDeferredReply, error)
	ReleaseAgentInboxDispatch(context.Context, state.AgentDeferredReply) error
}

// A transactional inbox registers human inputs and locks when it records
// their answer. An alternate inbox may use a separate reservation store.
func (h *Handler) registersInboxReceipts() bool {
	_, ok := h.Inbox.(deferredStore)
	return ok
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
		toolSaveArtifact, toolGetArtifact, toolImportDependencyArtifact, importObject, toolListMCPTools, toolCallMCPTool:
		return true
	}
	return false
}

// Queue and worker-pool mutations claim the same key in their own database
// transaction. Other mutating handlers must reserve before making any change,
// even if their reply is immediate.
func needsInboxReservation(tool string) bool {
	switch tool {
	case toolCreateSchedule, toolCancelSchedule,
		toolCreateWebhook, toolSubscribeEvent, toolCancelSubscription,
		toolHandoff, toolAcceptHandoff, toolCompleteHandoff, toolCancelHandoff, toolDeclineHandoff, toolRequestInput, toolAnswerHandoff, toolMissionPost, toolMissionSubscribe,
		toolTaskCreate, toolTaskClaim, toolTaskUpdate, toolTaskSubscribe,
		toolAskHuman, toolCancelInput, toolAcquireLock, toolRenewLock, toolReleaseLock,
		toolRemember, toolForget, toolShareArtifact, toolDeleteArtifact,
		requestRollback, requestDeployment, requestScaling, requestEnv, requestResponse, requestPromotion,
		pgRequest, pgExport, jobRequest, storedWorkflowAsk,
		requestObjectUpload, requestArtifactUpload, requestObjectDeletion, importObjects, createDownloadLink,
		agentmcp.Propose, watchHostedApproval, toolMarketCall:
		return true
	}
	return deferredTool(tool)
}

// Keep the original envelope format so previously sorted arguments retain
// their digest. Never convert large JSON numbers through float64.
func toolRequestDigest(inv rapInvocation) (string, error) {
	raw, err := json.Marshal([]any{inv.Operation, inv.ID, inv.CallID, inv.Arguments})
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256(raw)
	return hex.EncodeToString(hash[:]), nil
}

// The reservation commits before any external action. Bound the request by
// a deadline shorter than its lease, without holding a database connection.
func (h *Handler) dispatchTool(ctx context.Context, g CallbackToken, inv rapInvocation, caller *CallbackCaller, handle toolHandler) *api.Problem {
	store := h.deferredStore()
	if store == nil || !needsInboxReservation(inv.Operation) || (caller == nil && inv.Operation != toolSleep) {
		return handle(ctx, g, inv, caller)
	}
	if !inv.validToolCallIDs() {
		return api.ErrValidation("invalid tool call IDs")
	}
	original := inv
	legacy, err := toolRequestDigest(original)
	if err != nil {
		return api.ErrValidation("invalid tool invocation")
	}
	if len(inv.Arguments) != 0 {
		// Use the same representation for the reservation and any downstream
		// receipts, including nested objects in a retried memory write.
		inv.Arguments, err = operations.CanonicalJSON(inv.Arguments)
		if err != nil {
			return api.ErrValidation("invalid tool arguments")
		}
	}
	digest, err := toolRequestDigest(inv)
	if err != nil {
		return api.ErrValidation("invalid tool invocation")
	}
	ctx, cancel := context.WithTimeout(ctx, state.AgentDispatchTimeout)
	defer cancel()
	call, err := store.ReserveAgentDeferredReply(ctx, state.AgentDeferredReply{
		Grant: inboxGrant(g), EndpointID: g.EndpointID, ThreadID: g.ThreadID, CallID: inv.ID,
		Operation: inv.Operation, Digest: digest, LegacyDigest: legacy})
	switch {
	case errors.Is(err, state.ErrAgentQueueCall):
		return toolCallConflict()
	case errors.Is(err, state.ErrAgentDispatchBusy):
		return api.ErrCapacity("this tool call is being dispatched; retry with the same call ID")
	case err != nil:
		return api.ErrCapacity("could not reserve the tool result")
	}
	if !call.Answered && !call.Pending {
		defer func() {
			// An immediate answer releases the lease in the append transaction.
			if obs := observingTool(ctx); obs != nil && obs.answered {
				return
			}
			release, done := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer done()
			if err := store.ReleaseAgentInboxDispatch(release, call); err != nil && h.Log != nil {
				h.Log.WarnContext(release, "agent dispatch lease release failed", "tool", inv.Operation)
			}
		}()
	}
	if !call.Grant.IssuedAt.Equal(g.IssuedAt) {
		// A newly issued URL cannot revive a revoked operation.
		g.IssuedAt = call.Grant.IssuedAt
		live, err := h.threadExists(ctx, g)
		if err != nil {
			return api.ErrCapacity("could not check original callback")
		}
		if !live {
			return errCallbackGone
		}
	}
	if call.Answered || call.Pending {
		if obs := observingTool(ctx); obs != nil {
			obs.answered = call.Answered
		}
		return nil
	}
	if call.Digest == legacy && legacy != digest {
		// The old handler might already have persisted a byte-sensitive receipt.
		inv = original
	}
	return handle(state.WithAgentDeferredReply(ctx, call), g, inv, caller)
}

// AuthorizeAgentSleep checks the stored call each time a wake is due. The
// schedule contains the RAP call ID even when its message ID is a digest.
// ErrNotFound cancels this version. Lookup errors leave it retryable.
func (h *Handler) AuthorizeAgentSleep(ctx context.Context, row state.ManagedRealtimeSchedule) (state.AgentDeferredReply, error) {
	var call state.AgentDeferredReply
	if !h.callbacksConfigured() || h.AgentsEnabled == nil {
		return call, errors.New("agent callbacks unavailable")
	}
	var result rapToolResultMessage
	thread := row.Metadata["thread_id"]
	if !row.IsAgentSleep() || row.IntervalSeconds != 0 || row.Metadata["kind"] != api.AgentCallbackKindToolResult ||
		json.Unmarshal(row.Data, &result) != nil || result.Type != rapToolResult || result.ID == "" || result.GroupID != thread ||
		row.ID != agentinbox.SleepID(thread, result.ID) || row.Metadata["message_id"] != agentinbox.MessageID(agentinbox.ResultPrefix, result.ID) {
		return call, state.ErrNotFound
	}
	store := h.deferredStore()
	if store == nil {
		return call, errors.New("agent sleep reservations unavailable")
	}
	call, err := store.AgentDeferredReply(ctx, row.EndpointID, thread, result.ID)
	if errors.Is(err, state.ErrNotFound) {
		// A pre-reservation sleep has no saved issuer. Bound this fallback like
		// other legacy callbacks, and still check the endpoint and revocation.
		if !row.CreatedAt.After(h.now().Add(-32 * 24 * time.Hour)) {
			return call, state.ErrNotFound
		}
		ep, err := h.Inbox.ManagedRealtimeEndpointByID(ctx, row.EndpointID)
		if err != nil {
			return call, err
		}
		call = state.AgentDeferredReply{EndpointID: row.EndpointID, ThreadID: thread, CallID: result.ID, Operation: toolSleep,
			Grant: state.AgentInboxGrant{AccountID: ep.AccountID, IssuedAt: row.CreatedAt}}
	} else if err != nil {
		return call, err
	}
	if call.Answered || call.Operation != toolSleep || call.CallID != result.ID {
		return call, state.ErrNotFound
	}
	_, err = h.liveDeferredOwner(ctx, call)
	return call, err
}

// Run-backed MCP calls and artifact transfers share delivery workers with
// other RAP tools while keeping their own request identity at admission.
func matchingDeferredTool(reserved, delivering string) bool {
	return reserved == delivering ||
		delivering == toolTask && (reserved == toolListMCPTools || reserved == toolCallMCPTool) ||
		delivering == toolSandbox &&
			(reserved == toolSaveArtifact || reserved == toolGetArtifact || reserved == toolImportDependencyArtifact || reserved == importObject)
}

// The original grant travels with the durable call, independently of the
// run, sandbox or execution store. Check it again before sealing a reply.
// A deployment can also drain older callbacks created before reservations.
func (h *Handler) deferredOwner(ctx context.Context, g CallbackToken, operation, id string, allowLegacy bool) (context.Context, CallbackToken, error) {
	store := h.deferredStore()
	if store == nil {
		return ctx, g, nil
	}
	call, err := store.AgentDeferredReply(ctx, g.EndpointID, g.ThreadID, id)
	if allowLegacy && errors.Is(err, state.ErrNotFound) {
		// Only drain legacy links within the reservation retention window.
		// A missing record after cleanup must never strip an issuer.
		if !g.IssuedAt.After(h.now().Add(-32 * 24 * time.Hour)) {
			return ctx, g, state.ErrNotFound
		}
		// Only a callback worker can supply this proof. The append transaction
		// checks it against the legacy link under the same lock as admission.
		return state.WithAgentDeferredReply(ctx, state.AgentDeferredReply{
			EndpointID: g.EndpointID, ThreadID: g.ThreadID, CallID: id, Operation: operation,
		}), g, nil
	}
	if err != nil {
		return ctx, g, err
	}
	a := call.Grant
	if call.CallID != id || !matchingDeferredTool(call.Operation, operation) || a.AccountID != g.AccountID ||
		!a.IssuedAt.Truncate(time.Microsecond).Equal(g.IssuedAt.Truncate(time.Microsecond)) {
		return ctx, g, state.ErrConflict
	}
	original, err := h.liveDeferredOwner(ctx, call)
	if err != nil {
		return ctx, g, err
	}
	original.Kinds = g.Kinds
	return state.WithAgentDeferredReply(ctx, call), original, nil
}

func (h *Handler) liveDeferredOwner(ctx context.Context, call state.AgentDeferredReply) (CallbackToken, error) {
	a := call.Grant
	original, err := h.liveToolOwner(ctx, agentstore.EventOwner{AccountID: a.AccountID, EndpointID: call.EndpointID, ThreadID: call.ThreadID,
		IssuerOrg: a.IssuerOrg, IssuerAccount: a.IssuerAccount, IssuerRevision: a.IssuerRevision}, a.IssuedAt)
	if errors.Is(err, agentstore.ErrNotFound) {
		err = state.ErrNotFound
	}
	return original, err
}
