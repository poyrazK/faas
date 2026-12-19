package agents

// Agent callbacks (ADR-20261030125501 §3). A stateless agent's handler asks
// for a callback URL for one thread when it dispatches an asynchronous tool
// call; the tool posts its result there; apid publishes the result into that
// thread's lane of the endpoint's agent-inbox channel, which the app's
// realtime trigger delivers as the thread's next slice. The URL's token is
// the only credential, and it cannot address another thread, endpoint or
// account. A repeated message_id lands once. A tool may also post RAP's own
// callback messages (rap_callback.go).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/agentinbox"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

// CallbackInbox is the realtime state callbacks need; *state.PgStore
// implements it.
type CallbackInbox interface {
	ManagedRealtimeEndpointByID(ctx context.Context, id string) (state.ManagedRealtimeEndpoint, error)
	state.ManagedRealtimeMetadataStore
}

// CallbackRevocations records a thread's latest revocation (ADR-20261030125501
// §3); *agentstore.Store implements it. CallbackClock reads the clock a
// revocation is recorded on: a token's issue time comes from it, so the two
// compare on one clock, not apid's against the database's.
type CallbackRevocations interface {
	RevokeCallbacks(ctx context.Context, accountID, endpointID, threadID string) (time.Time, error)
	CallbacksRevokedAt(ctx context.Context, endpointID, threadID string) (time.Time, bool, error)
	CallbackClock(ctx context.Context) (time.Time, error)
}

// callbackRequestMaxBytes bounds an issue request; a post is bounded by its
// payload limit plus room for its envelope.
const (
	callbackRequestMaxBytes  = 4 << 10
	callbackEnvelopeMaxBytes = 1 << 10
)

// CreateCallback handles POST /v1/agent-callbacks.
func (h *Handler) CreateCallback(w http.ResponseWriter, r *http.Request, caller CallbackCaller) {
	if !h.callbacksConfigured() {
		api.WriteProblem(w, api.ErrCapacity("agent callbacks are unavailable on this control-plane host"))
		return
	}
	var req api.CreateAgentCallbackRequest
	if err := httpkit.DecodeJSONSized(r, &req, callbackRequestMaxBytes); err != nil {
		api.WriteProblem(w, api.ErrValidation("the body must be a JSON callback request"))
		return
	}
	grant, problem := h.callbackGrant(r.Context(), caller, req)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	token, err := h.Callbacks.Sign(grant)
	if err != nil {
		api.WriteProblem(w, h.problem(caller.Account, "issue callback", err))
		return
	}
	httpkit.WriteJSON(w, http.StatusCreated, api.AgentCallbackResponse{URL: h.CallbackBaseURL + "/v1/agent-callbacks/" + token,
		ThreadID: grant.ThreadID, Kinds: grant.Kinds, ExpiresAt: grant.ExpiresAt})
}

// callbackGrant checks an issue request against the caller's endpoints and
// returns the token it grants.
func (h *Handler) callbackGrant(ctx context.Context, caller CallbackCaller, req api.CreateAgentCallbackRequest) (CallbackToken, *api.Problem) {
	kinds, ttl := req.Kinds, req.TTLSeconds
	if len(kinds) == 0 {
		kinds = []string{api.AgentCallbackKindToolResult}
	}
	if ttl == 0 {
		ttl = api.AgentCallbackTokenTTLSec
	}
	switch {
	case !ValidCallbackID(req.ThreadID, api.AgentCallbackThreadIDMaxBytes):
		return CallbackToken{}, api.ErrValidation(fmt.Sprintf("thread_id must be 1-%d bytes of letters, digits, '.', '_', ':' and '-'", api.AgentCallbackThreadIDMaxBytes))
	case !ValidCallbackKinds(kinds):
		return CallbackToken{}, api.ErrValidation("kinds must be distinct values of tool_result and event")
	case ttl < 1 || ttl > api.AgentCallbackTokenTTLSec:
		return CallbackToken{}, api.ErrValidation(fmt.Sprintf("ttl_seconds must be 1-%d; got %d", api.AgentCallbackTokenTTLSec, ttl))
	}
	endpoint, problem := caller.endpoint(ctx, h.Inbox, req.EndpointID)
	if problem != nil {
		return CallbackToken{}, problem
	}
	var issuer CallbackIssuer
	if caller.Issuer != nil {
		if issuer, problem = caller.Issuer(endpoint); problem != nil {
			return CallbackToken{}, problem
		}
	}
	// The revocation clock, not apid's: with apid behind the database a URL
	// issued after a revocation compared earlier and never worked, and ahead
	// of it a URL issued before one compared later and outlived it. Not
	// truncated: a token issued just after a revocation must compare later.
	now, err := h.Revocations.CallbackClock(ctx)
	if err != nil {
		return CallbackToken{}, h.problem(caller.Account, "read callback clock", err)
	}
	now = now.UTC()
	return CallbackToken{AccountID: caller.Account.ID, EndpointID: endpoint.ID, ThreadID: req.ThreadID, Kinds: kinds, IssuedAt: now,
		ExpiresAt: now.Add(time.Duration(ttl) * time.Second), IssuerOrgID: issuer.OrgID, IssuerAccountID: issuer.AccountID,
		IssuerOrgVersion: issuer.Revision}, nil
}

// ReceiveCallback handles POST /v1/agent-callbacks/{token}. A token that is
// invalid, expired, for an account without the agents capability or for a
// deleted endpoint answers like an unknown route.
func (h *Handler) ReceiveCallback(w http.ResponseWriter, r *http.Request) {
	if !h.callbacksConfigured() {
		api.WriteProblem(w, api.ErrCapacity("agent callbacks are unavailable on this control-plane host"))
		return
	}
	grant, ok := h.grantFor(w, r, r.PathValue("token"))
	if !ok {
		return
	}
	post, publish, problem := decodeCallbackPost(r, grant)
	if problem == nil && !publish {
		httpkit.WriteJSON(w, http.StatusAccepted, api.AgentCallbackReceipt{ThreadID: grant.ThreadID})
		return
	}
	if problem == nil {
		problem = checkCallbackPost(grant, post)
	}
	if problem == nil {
		problem = h.admit(r.Context(), grant)
	}
	var message state.ManagedRealtimeChannelMessage
	if problem == nil {
		message, problem = h.publish(r.Context(), grant, post)
	}
	if problem != nil {
		writeCallbackProblem(w, r, problem)
		return
	}
	httpkit.WriteJSON(w, http.StatusAccepted, api.AgentCallbackReceipt{Sequence: strconv.FormatInt(message.Sequence, 10), ThreadID: grant.ThreadID})
}

// admit checks that the token's endpoint still belongs to its account and
// that the thread is under its rate limit.
func (h *Handler) admit(ctx context.Context, grant CallbackToken) *api.Problem {
	endpoint, err := h.Inbox.ManagedRealtimeEndpointByID(ctx, grant.EndpointID)
	if errors.Is(err, state.ErrNotFound) || err == nil && endpoint.AccountID != grant.AccountID {
		return errCallbackGone
	}
	if err != nil {
		return api.ErrCapacity("could not check callback endpoint")
	}
	if problem := h.admitIssuer(ctx, grant, endpoint); problem != nil {
		return problem
	}
	if count, ok := h.callbackLimits.allow(grant.EndpointID+"\x00"+grant.ThreadID, h.now()); !ok {
		return api.ErrAgentCallbackRateLimited(api.AgentCallbacksPerMinutePerThread, count)
	}
	return nil
}

// CallbackAccess is the state a callback re-checks when it is used: the
// issuer's organization membership and the app owner's standing.
// *state.PgStore implements it.
type CallbackAccess interface {
	state.AppOwnerReader
	AppByID(ctx context.Context, id string) (state.App, error)
	OrgAccessSnapshot(ctx context.Context, orgID, accountID string) (state.OrgAccessSnapshot, error)
}

// The production store must keep satisfying CallbackAccess: wiring uses a
// type assertion, and a missing method would skip the checks silently.
var _ CallbackAccess = (*state.PgStore)(nil)

// admitIssuer re-checks, each time a URL is used, what issuing it required:
// the issuer's membership in the company app's organization at the version
// it had then, and an app owner in good standing. Without it a URL kept
// publishing into a company agent's inbox for its whole lifetime after its
// issuer was removed or demoted, or the organization was suspended (bug
// hunt 34). Each refusal answers like an unknown route.
func (h *Handler) admitIssuer(ctx context.Context, grant CallbackToken, endpoint state.ManagedRealtimeEndpoint) *api.Problem {
	if h.Access == nil {
		return nil
	}
	if grant.IssuerOrgID != "" {
		snapshot, err := h.Access.OrgAccessSnapshot(ctx, grant.IssuerOrgID, grant.IssuerAccountID)
		if errors.Is(err, state.ErrNotFound) || err == nil && snapshot.Revision != grant.IssuerOrgVersion {
			return errCallbackGone
		}
		if err != nil {
			return h.problem(state.Account{ID: grant.AccountID}, "check callback issuer", err)
		}
	}
	app, err := h.Access.AppByID(ctx, endpoint.AppID)
	if errors.Is(err, state.ErrNotFound) {
		return errCallbackGone
	}
	if err != nil {
		return h.problem(state.Account{ID: grant.AccountID}, "load callback app", err)
	}
	owner, err := state.AppResourceAccount(ctx, h.Access, app)
	if err != nil {
		return h.problem(state.Account{ID: grant.AccountID}, "load callback app owner", err)
	}
	if app.Status == state.AppDeleted || !owner.Active() {
		return errCallbackGone
	}
	return nil
}

// publish puts one message into the thread's lane of the inbox.
func (h *Handler) publish(ctx context.Context, grant CallbackToken, post api.AgentCallbackPost) (state.ManagedRealtimeChannelMessage, *api.Problem) {
	return h.publishCallback(ctx, grant, post, nil)
}

type subscriptionInbox interface {
	AppendAgentInboxSubscription(context.Context, string, []byte, string, map[string]string, func(context.Context, pgx.Tx) error) (state.ManagedRealtimeChannelMessage, error)
}

func (h *Handler) publishCallback(ctx context.Context, grant CallbackToken, post api.AgentCallbackPost, register func(context.Context, pgx.Tx) error) (state.ManagedRealtimeChannelMessage, *api.Problem) {
	key := callbackIdempotencyKey(grant.ThreadID, post.MessageID)
	metadata := callbackMetadata(grant.ThreadID, post)
	var message state.ManagedRealtimeChannelMessage
	var err error
	if register == nil {
		message, err = h.Inbox.AppendManagedRealtimeChannelMetadata(ctx, grant.EndpointID, api.AgentInboxChannel, post.Data, false, key, metadata)
	} else if inbox, ok := h.Inbox.(subscriptionInbox); ok {
		message, err = inbox.AppendAgentInboxSubscription(ctx, grant.EndpointID, post.Data, key, metadata, register)
	} else {
		return message, api.ErrCapacity("subscription inbox unavailable")
	}
	if errors.Is(err, state.ErrAgentQueueAnswered) {
		// The queue already checked the request fingerprint and authority.
		// There need not be a retained message to return on this retry.
		err = nil
	}
	if err != nil {
		return message, h.callbackPublishProblem(grant, err)
	}
	if o := observingTool(ctx); o != nil && post.Kind == api.AgentCallbackKindToolResult && post.MessageID == o.messageID {
		o.answered = true
		o.replyBytes = len(post.Data)
	}
	return message, nil
}

func writeCallbackProblem(w http.ResponseWriter, r *http.Request, problem *api.Problem) {
	if problem == errCallbackGone {
		http.NotFound(w, r)
		return
	}
	api.WriteProblem(w, problem)
}

func (h *Handler) callbacksConfigured() bool {
	return h.Callbacks != nil && h.Inbox != nil && h.Revocations != nil
}

// A disabled account is a definite refusal. A failed lookup must never
// cancel a schedule or acknowledge a pending inbox delivery.
func (h *Handler) checkAgentsEnabled(ctx context.Context, accountID string) (bool, error) {
	if h.AgentsEnabled == nil {
		return false, nil
	}
	return h.AgentsEnabled(ctx, accountID)
}

func (h *Handler) requireAgentsEnabled(w http.ResponseWriter, r *http.Request, accountID string) bool {
	enabled, err := h.checkAgentsEnabled(r.Context(), accountID)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not check agents capability"))
		return false
	}
	if !enabled {
		http.NotFound(w, r)
	}
	return enabled
}

// grantFor verifies a callback token at the moment it is used: its
// signature and expiry, the account's agents capability, and that its
// thread was not revoked after the token was issued. A confirmed refusal
// answers like an unknown route.
func (h *Handler) grantFor(w http.ResponseWriter, r *http.Request, token string) (CallbackToken, bool) {
	grant, err := h.Callbacks.Verify(token, h.now())
	if err != nil {
		http.NotFound(w, r)
		return CallbackToken{}, false
	}
	if !h.requireAgentsEnabled(w, r, grant.AccountID) {
		return CallbackToken{}, false
	}
	revokedAt, revoked, err := h.Revocations.CallbacksRevokedAt(r.Context(), grant.EndpointID, grant.ThreadID)
	if err != nil {
		api.WriteProblem(w, h.problem(state.Account{ID: grant.AccountID}, "check callback revocation", err))
		return CallbackToken{}, false
	}
	if revoked && !grant.IssuedAt.After(revokedAt) {
		http.NotFound(w, r)
		return CallbackToken{}, false
	}
	return grant, true
}

// RevokeCallbacks handles POST /v1/agent-callbacks/revocations: every
// callback URL issued for the thread until now stops working, and the
// thread's sleeps and recurring schedules are cancelled (tools.go). A URL issued later
// works, so a thread can reopen.
func (h *Handler) RevokeCallbacks(w http.ResponseWriter, r *http.Request, caller CallbackCaller) {
	if !h.callbacksConfigured() {
		api.WriteProblem(w, api.ErrCapacity("agent callbacks are unavailable on this control-plane host"))
		return
	}
	var req api.RevokeAgentCallbacksRequest
	if err := httpkit.DecodeJSONSized(r, &req, callbackRequestMaxBytes); err != nil || !ValidCallbackID(req.ThreadID, api.AgentCallbackThreadIDMaxBytes) {
		api.WriteProblem(w, api.ErrValidation("the body must name an endpoint_id and a valid thread_id"))
		return
	}
	endpoint, problem := caller.endpoint(r.Context(), h.Inbox, req.EndpointID)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	at, err := h.Revocations.RevokeCallbacks(r.Context(), caller.Account.ID, endpoint.ID, req.ThreadID)
	if err == nil {
		err = h.cancelSleeps(r.Context(), endpoint.ID, req.ThreadID)
	}
	if err != nil {
		api.WriteProblem(w, h.problem(caller.Account, "revoke callbacks", err))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, api.AgentCallbackRevocation{EndpointID: endpoint.ID, ThreadID: req.ThreadID, RevokedAt: at.UTC()})
}

// checkCallbackPost checks one post against its token.
func checkCallbackPost(grant CallbackToken, post api.AgentCallbackPost) *api.Problem {
	switch {
	case !ValidCallbackID(post.MessageID, api.AgentCallbackMessageIDMaxBytes):
		return api.ErrValidation(fmt.Sprintf("message_id must be 1-%d bytes of letters, digits, '.', '_', ':' and '-'", api.AgentCallbackMessageIDMaxBytes))
	case !grant.Allows(post.Kind):
		return api.NewProblem(http.StatusForbidden, api.CodeValidation, "Kind not allowed", "this callback URL does not carry messages of kind "+strconv.Quote(post.Kind))
	case len(post.Data) == 0 || !json.Valid(post.Data) || string(bytes.TrimSpace(post.Data)) == "null":
		return api.ErrValidation("data must be a JSON value other than null")
	case len(post.Data) > api.AgentCallbackPayloadMaxBytes:
		return api.NewProblem(http.StatusRequestEntityTooLarge, api.CodeValidation, "Callback too large",
			fmt.Sprintf("data is %d bytes; a callback carries at most AgentCallbackPayloadMaxBytes (%d)", len(post.Data), api.AgentCallbackPayloadMaxBytes))
	}
	return nil
}

func callbackIdempotencyKey(threadID, messageID string) string {
	return agentinbox.Key(threadID, messageID)
}

// callbackMetadata is the inbox message's metadata: the thread, which the
// inbox's consumer group orders by, and what the message is.
func callbackMetadata(threadID string, post api.AgentCallbackPost) map[string]string {
	return map[string]string{"thread_id": threadID, "kind": post.Kind, "message_id": post.MessageID}
}

func (h *Handler) callbackPublishProblem(grant CallbackToken, err error) *api.Problem {
	switch {
	case errors.Is(err, state.ErrConflict):
		return api.NewProblem(http.StatusConflict, api.CodeConflict, "Message already posted",
			"this message_id was already posted to the thread with different data")
	case errors.Is(err, state.ErrNotFound):
		return errRealtimeEndpointNotFound()
	}
	return h.problem(state.Account{ID: grant.AccountID}, "publish callback", err)
}

func errRealtimeEndpointNotFound() *api.Problem {
	return api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Realtime endpoint not found", "the account has no such realtime endpoint")
}

func (h *Handler) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now()
}
