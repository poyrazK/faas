package apidserver

// Move 2: customer-facing event-driven surface. This file holds the
// nine handlers that put the Move 1 backend (state.Invocation table +
// pkg/sched drain) in front of customers. The shape mirrors the
// existing apid handlers (loadApp → plan cap check → writeJSON or
// ErrPlan*) and reuses every helper from cmd/apid/server.go.
//
// Why a separate file: keeps the diff on handlers_ext.go focused on the
// deleteApp GC rewrite; reviewers can scan this file's nine handlers
// as one logical group.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/events"
	"github.com/onebox-faas/faas/pkg/flags"
	"github.com/onebox-faas/faas/pkg/state"
	pkgtrace "github.com/onebox-faas/faas/pkg/trace"
)

// --- decodeJSONLimit --------------------------------------------------------

// defaultInvokeMethod is the fallback method for async / sync
// invoke requests that omit the body's method field. Lifted to a
// constant so goconst stops flagging the repeated literal across
// the three handlers that default it (issue #315 / tier-2 DX
// added the third occurrence in replayInvocation).
const defaultInvokeMethod = "POST"

// decodeJSONLimit is a facade over httpkit.DecodeJSONLimit (ADR-982): a
// plan-capped decode that writes the 413/422 problem itself and returns false.
func decodeJSONLimit(w http.ResponseWriter, r *http.Request, dst any, maxBytes int64) bool {
	return httpkit.DecodeJSONLimit(w, r, dst, maxBytes)
}

// --- async invoke -----------------------------------------------------------

// invokeAppAsync is the 202-side of the synchronous invoke. Enqueues a
// row, returns the id + status URL; the customer polls
// /v1/invocations/{id} (or stream SSE in a follow-up) for completion.
func (s *server) invokeAppAsync(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	if !app.AcceptsRequestInvocations() {
		api.WriteProblem(w, api.ErrInvocationWorkloadClass(string(app.WorkloadClass), app.Manifest.ExecutionMode))
		return
	}
	limits := api.MustLimitsFor(acct.Plan)
	if !limits.AsyncInvokeAllowed {
		api.WriteProblem(w, api.ErrPlanFeatureGated("async_invoke", acct.Plan))
		return
	}
	var req invokeRequest
	if !decodeJSONLimit(w, r, &req, int64(limits.MaxSourceBytesPerInvocation)) {
		return
	}
	if problem := validateInvokeRequest(req); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if req.Method == "" {
		req.Method = defaultInvokeMethod
	}
	if req.Path == "" {
		req.Path = "/"
	}
	onSuccessDestination, onFailureDestination, destinationProblem := s.resolveInvocationDestinations(r.Context(), app.ID, acct.ID, req.Destinations)
	if destinationProblem != nil {
		api.WriteProblem(w, destinationProblem)
		return
	}
	invocationHeaders, err := pkgtrace.MergeHeaders(r.Context(), req.Headers)
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("headers must be a JSON object of string values"))
		return
	}
	inv, versionProblem := s.enqueueVersionedInvocation(r.Context(), r.Header, state.Invocation{
		AppID:                  app.ID,
		AccountID:              acct.ID,
		Source:                 state.InvocationAsyncInvoke,
		Method:                 req.Method,
		Path:                   req.Path,
		Payload:                req.Payload,
		Headers:                invocationHeaders,
		DueAt:                  time.Now().UTC(),
		RetryPolicyJSON:        effectiveInvocationRetryPolicy(app, req.RetryPolicy, limits.MaxQueueAttempts),
		DeadlineAt:             deadlineForRequest(req.DeadlineAt, acct),
		ResultRetentionUntil:   retentionForRequest(req.RetentionSeconds, acct),
		OnSuccessDestinationID: onSuccessDestination,
		OnFailureDestinationID: onFailureDestination,
		// ADR-20261022105723 amendment 2026-11-13: the queue caps, counted
		// without the app lock so async invokes never serialize.
		AdmissionMaxPending:      limits.MaxQueueDepth,
		AdmissionMaxBacklogBytes: limits.MaxQueueBacklogBytesPerAccount,
		AdmissionUnlocked:        true,
	}, "enqueue async invoke", req.Work)
	if versionProblem != nil {
		api.WriteProblem(w, versionProblem)
		return
	}
	setInvocationVersionResponseHeaders(w, inv)
	writeJSON(w, http.StatusAccepted, api.AsyncInvokeResponse{
		ID:        inv.ID,
		StatusURL: "/v1/invocations/" + inv.ID,
	})
}

// invokeApp is the sync-side. Enqueues a row then long-polls on the
// invocation_done channel scoped to its id; returns the final row
// when the drain drives it to a terminal state, or 504 on timeout.
//
// Free-plan timeout is 5s (a customer on the free tier shouldn't hold a
// connection for the full SLO); paid plans get 30s.
func (s *server) invokeApp(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	if !app.AcceptsRequestInvocations() {
		api.WriteProblem(w, api.ErrInvocationWorkloadClass(string(app.WorkloadClass), app.Manifest.ExecutionMode))
		return
	}
	limits := api.MustLimitsFor(acct.Plan)
	if !limits.AsyncInvokeAllowed {
		api.WriteProblem(w, api.ErrPlanFeatureGated("sync_invoke", acct.Plan))
		return
	}
	var req invokeRequest
	if !decodeJSONLimit(w, r, &req, int64(limits.MaxSourceBytesPerInvocation)) {
		return
	}
	if problem := validateInvokeRequest(req); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if req.Work != nil {
		api.WriteProblem(w, api.ErrValidation("work applies only to asynchronous invocations"))
		return
	}
	if req.Method == "" {
		req.Method = defaultInvokeMethod
	}
	if req.Path == "" {
		req.Path = "/"
	}
	onSuccessDestination, onFailureDestination, destinationProblem := s.resolveInvocationDestinations(r.Context(), app.ID, acct.ID, req.Destinations)
	if destinationProblem != nil {
		api.WriteProblem(w, destinationProblem)
		return
	}
	timeout := time.Duration(api.SyncInvokeWaitSeconds) * time.Second
	if acct.Plan == api.PlanFree {
		timeout = time.Duration(api.SyncInvokeWaitSecondsFree) * time.Second
	}
	invocationHeaders, err := pkgtrace.MergeHeaders(r.Context(), req.Headers)
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("headers must be a JSON object of string values"))
		return
	}
	inv, versionProblem := s.enqueueVersionedInvocation(r.Context(), r.Header, state.Invocation{
		AppID:     app.ID,
		AccountID: acct.ID,
		Source:    state.InvocationAsyncInvoke, // sync reuses the async source; the long-poll is what makes it sync
		Method:    req.Method,
		Path:      req.Path,
		Payload:   req.Payload,
		Headers:   invocationHeaders,
		DueAt:     time.Now().UTC(),
		// PR-B fixup (code-review #1185 findings #7 + #8): wire the
		// customer's deadline / retry-policy / retention overrides
		// into the row. deadlineForRequest / retentionForRequest
		// clamp each field to the plan's ceiling so a customer
		// cannot bypass MaxAsyncInvocationDeadlineSeconds /
		// MaxAsyncResultRetentionSeconds by sending an out-of-range
		// value. RetryPolicy is the typed DTO; marshal to JSON for
		// the JSONB column.
		DeadlineAt: deadlineForRequest(req.DeadlineAt, acct),
		// The caller receives a failure the app returned, so it ends after
		// one attempt; platform failures still retry (Hunt 32 H32-65).
		RetryPolicyJSON:        state.MarkSyncInvokeRetryPolicy(effectiveInvocationRetryPolicy(app, req.RetryPolicy, limits.MaxQueueAttempts)),
		ResultRetentionUntil:   retentionForRequest(req.RetentionSeconds, acct),
		OnSuccessDestinationID: onSuccessDestination,
		OnFailureDestinationID: onFailureDestination,
	}, "enqueue sync invoke")
	if versionProblem != nil {
		api.WriteProblem(w, versionProblem)
		return
	}
	setInvocationVersionResponseHeaders(w, inv)
	var waitErr error
	if s.invocationCompletion != nil {
		waitErr = s.invocationCompletion.Wait(r.Context(), inv.ID, timeout, func(ctx context.Context) bool {
			row, err := s.store.InvocationByID(ctx, inv.ID)
			return err == nil && invocationSettled(row.State)
		})
	} else {
		var payload string
		payload, waitErr = s.notif.WaitFor(r.Context(), db.NotifyInvocationDone,
			func(p string) bool {
				// Canonical match — parse the JSON and compare by id, not
				// by substring. A 32-char id suffix can otherwise match
				// the tail of an unrelated id (review finding on PR #191).
				got, _ := extractNotifyFields(p)
				return got == inv.ID
			},
			timeout)
		_ = payload // payload is the pg_notify JSON; we re-read by id below
	}
	s.writeSyncInvokeResult(w, r, inv, timeout, waitErr)
}

// invocationSettled reports whether an invocation reached a final state.
func invocationSettled(st state.InvocationState) bool {
	return st != state.InvocationPending && st != state.InvocationDispatching
}

// writeSyncInvokeResult answers a sync invoke once its wait ended. A wait that
// timed out still answers with the result when the row settled meanwhile: the
// completion notification can be lost (bug hunt 2026-10-28 B24).
func (s *server) writeSyncInvokeResult(w http.ResponseWriter, r *http.Request, inv state.Invocation, timeout time.Duration, waitErr error) {
	if waitErr != nil && !errors.Is(waitErr, db.ErrWaitTimeout) {
		api.WriteProblem(w, api.ErrCapacity("long-poll"))
		return
	}
	// Pull the post-state row. Drain stamps InstanceID + Result
	// before emitting invocation_done.
	final, ferr := s.store.InvocationByID(r.Context(), inv.ID)
	if waitErr != nil && (ferr != nil || !invocationSettled(final.State)) {
		api.WriteProblem(w, s.syncInvokeTimeoutProblem(r.Context(), inv, timeout))
		return
	}
	if ferr != nil {
		api.WriteProblem(w, api.ErrInvocationNotFound(inv.ID))
		return
	}
	writeJSON(w, http.StatusOK, api.InvokeResponse{
		ID:     final.ID,
		Status: string(final.State),
		Result: final.Result,
		Error:  final.LastError,
	})
}

// syncInvokeTimeoutProblem names the invocation that outlived the sync wait,
// its current state and its last recorded error. production-us hunt #4: a
// wake failing on a scan_critical base surfaced only as a generic 504 (and,
// because the wait equalled the SDK timeout, usually as a client network
// error). The invocation keeps running, so the detail says how to follow it.
func (s *server) syncInvokeTimeoutProblem(ctx context.Context, inv state.Invocation, waited time.Duration) *api.Problem {
	current := inv
	if row, err := s.store.InvocationByID(ctx, inv.ID); err == nil {
		current = row
	}
	p := api.ErrLongPollTimeout()
	p.Detail = fmt.Sprintf("invocation %s is still %s after %s and keeps running; follow it with `gregale invocations get %s`",
		current.ID, current.State, waited, current.ID)
	if current.LastError != "" {
		p.Detail = fmt.Sprintf("invocation %s is still %s after %s; last error: %s. Follow it with `gregale invocations get %s`",
			current.ID, current.State, waited, current.LastError, current.ID)
	}
	return p
}

// invokeRequest is the shared body for sync + async invoke (uses
// api.InvokeRequest so the spec compliance test sees a DTO).
type invokeRequest = api.InvokeRequest

// resolveInvocationDestinations validates the webhook subscriptions named by
// an invocation request before the durable row is created. The IDs are
// intentionally app-scoped: accepting an arbitrary webhook here would make
// a valid app invocation a cross-tenant delivery primitive.
func (s *server) resolveInvocationDestinations(ctx context.Context, appID, accountID string, destinations *api.InvocationDestinations) (string, string, *api.Problem) {
	if destinations == nil {
		return "", "", nil
	}
	resolve := func(field, id string) (string, *api.Problem) {
		if id == "" {
			return "", nil
		}
		hook, err := s.store.AppWebhookByID(ctx, id)
		if err != nil || hook.AppID != appID || hook.AccountID != accountID {
			return "", api.ErrValidation(fmt.Sprintf("destinations.%s must reference a webhook owned by this app", field))
		}
		return hook.ID, nil
	}
	success, prob := resolve("on_success", destinations.OnSuccess)
	if prob != nil {
		return "", "", prob
	}
	failure, prob := resolve("on_failure", destinations.OnFailure)
	if prob != nil {
		return "", "", prob
	}
	return success, failure, nil
}

// --- queues -----------------------------------------------------------------

// queueSend enqueues one row on the per-app queue. Unkeyed rows retain
// legacy FIFO dispatch; keyed rows use the shared work-lane claim gate. The
// per-app MaxQueueDepth cap is re-checked here (the apid gate; the
// drain re-checks at dispatch tick).
func (s *server) queueSend(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !queueBindingProductionRequest(w, r) {
		return
	}
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	limits := api.MustLimitsFor(acct.Plan)
	if limits.MaxQueueDepth == 0 {
		api.WriteProblem(w, api.ErrPlanFeatureGated("queues", acct.Plan))
		return
	}
	var req queueSendRequest
	if !decodeJSONLimit(w, r, &req, int64(limits.MaxSourceBytesPerInvocation)) {
		return
	}
	if problem := bindingQueueAllowed(r, req.QueueName, req.Environment); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	work, problem := s.queueGroupKeyWork(acct, req.GroupKey, req.Work)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	inv, traceID, problem := s.enqueueAppMessage(r.Context(), r.Header, acct, app, req.Payload, req.FlagContext, req.QueueName, req.Environment, req.RetryPolicy, work)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	setInvocationVersionResponseHeaders(w, inv)
	s.warnUnconsumedQueue(r.Context(), w, app, inv)
	writeJSON(w, http.StatusCreated, api.QueueSendResponse{
		Environment: inv.DeploymentScope, QueueBindingID: inv.QueueBindingID,
		ID:      inv.ID,
		TraceID: traceID,
	})
}

// queueSendBatch sends up to QueueSendBatchMaxMessages messages to one queue,
// in order, as one API request against the account's budget
// (ADR-20261018101500 amendment 2026-10-31). Each message passes the same
// admission as queueSend; the first refusal ends the batch, and the messages
// after it are not attempted.
func (s *server) queueSendBatch(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !queueBindingProductionRequest(w, r) {
		return
	}
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	limits := api.MustLimitsFor(acct.Plan)
	if limits.MaxQueueDepth == 0 {
		api.WriteProblem(w, api.ErrPlanFeatureGated("queues", acct.Plan))
		return
	}
	var req api.QueueSendBatchRequest
	if !decodeJSONLimit(w, r, &req, api.QueueSendBatchMaxBytes) {
		return
	}
	if problem := bindingQueueAllowed(r, req.QueueName, req.Environment); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if len(req.Messages) == 0 || len(req.Messages) > api.QueueSendBatchMaxMessages {
		api.WriteProblem(w, api.ErrValidation(fmt.Sprintf("messages must hold 1 to %d messages; got %d", api.QueueSendBatchMaxMessages, len(req.Messages))))
		return
	}
	resp := api.QueueSendBatchResponse{Results: make([]api.QueueSendBatchResult, len(req.Messages))}
	for i := range resp.Results {
		resp.Results[i] = api.QueueSendBatchResult{Index: i, Status: "not_attempted"}
	}
	// A single send's body limit is its message size; a batch checks each,
	// and each group_key (ADR-20261112193306). Messages before the first
	// refused one are still sent, in order.
	payloads := make([]json.RawMessage, 0, len(req.Messages))
	works := make([]*api.InvokeWork, 0, len(req.Messages))
	var oversized *api.Problem
	for _, message := range req.Messages {
		if len(message.Payload) > limits.MaxSourceBytesPerInvocation {
			oversized = api.ErrPlanSourceBytes(limits.MaxSourceBytesPerInvocation, int64(len(message.Payload)))
			break
		}
		if api.JSONHasNUL(message.Payload) {
			oversized = api.ErrNULValue("payload")
			break
		}
		work, problem := s.queueGroupKeyWork(acct, message.GroupKey, nil)
		if problem != nil {
			oversized = problem
			break
		}
		payloads = append(payloads, message.Payload)
		works = append(works, work)
	}
	accepted, traceID, refused := s.sendQueueBatch(r.Context(), r.Header, acct, app, req, payloads, works)
	for i, inv := range accepted {
		resp.Results[i] = api.QueueSendBatchResult{Index: i, Status: "accepted", Message: &api.QueueSendResponse{
			Environment: inv.DeploymentScope, QueueBindingID: inv.QueueBindingID, ID: inv.ID, TraceID: traceID}}
	}
	if refused == nil && len(accepted) == len(payloads) {
		refused = oversized
	}
	if refused != nil && len(accepted) < len(resp.Results) {
		resp.Results[len(accepted)] = api.QueueSendBatchResult{Index: len(accepted), Status: "rejected", Problem: refused}
	}
	if len(accepted) > 0 {
		s.warnUnconsumedQueue(r.Context(), w, app, accepted[0])
	}
	writeJSON(w, http.StatusOK, resp)
}

// warnUnconsumedQueue sets a Warning header when nothing reads the named
// queue a message was accepted into: on an app with no queue binding or
// consumer, a send to any queue name succeeds, but the generic drain takes
// only unnamed messages, so it waits, counts toward the app's queue depth
// and expires after the plan's retention. Only the CLI warned; API and SDK
// callers saw a plain success (ADR-20261112200000).
func (s *server) warnUnconsumedQueue(ctx context.Context, w http.ResponseWriter, app state.App, inv state.Invocation) {
	if inv.QueueName == "" || inv.QueueBindingID != "" {
		return
	}
	names, problem := s.unboundQueueConsumerNames(ctx, app.ID)
	if problem != nil || slices.Contains(names, inv.QueueName) {
		return
	}
	w.Header().Set("Warning", fmt.Sprintf(`199 gregale "no queue binding or consumer reads queue %q; the message waits until one exists and expires after the plan's retention"`, inv.QueueName))
}

// sendQueueBatch admits payloads in order with one queue selection and
// version resolution and, where the store supports it, one transaction under
// one app lock (state.InvocationBatchEnqueuer). It returns the admitted rows
// and, when it stopped early, the problem of the payload after them.
func (s *server) sendQueueBatch(ctx context.Context, requestHeaders http.Header, acct state.Account, app state.App, req api.QueueSendBatchRequest, payloads []json.RawMessage, works []*api.InvokeWork) ([]state.Invocation, string, *api.Problem) {
	if len(payloads) == 0 {
		return nil, "", nil
	}
	// Keyed messages take their work lanes one at a time; the first one's
	// selector checks the queue can hold keyed work at all.
	var keyed *api.InvokeWork
	if i := slices.IndexFunc(works, func(w *api.InvokeWork) bool { return w != nil }); i >= 0 {
		keyed = works[i]
	}
	template, traceID, problem := s.appMessageTemplate(ctx, acct, app, "", req.QueueName, req.Environment, req.RetryPolicy, keyed)
	if problem != nil {
		return nil, "", problem
	}
	template, problem = s.prepareInvocationVersion(ctx, requestHeaders, template)
	if problem != nil {
		return nil, "", problem
	}
	const detail = "enqueue application message"
	if batcher, ok := s.store.(state.InvocationBatchEnqueuer); ok && keyed == nil {
		rows, err := batcher.EnqueueInvocationBatch(ctx, template, payloads, nil)
		if !errors.Is(err, state.ErrInvocationBatchUnsupported) {
			return rows, traceID, s.enqueueProblem(ctx, template, err, detail)
		}
	}
	accepted := make([]state.Invocation, 0, len(payloads))
	for i, payload := range payloads {
		inv := template
		inv.Payload = payload
		var work *api.InvokeWork
		if i < len(works) {
			work = works[i]
		}
		row, problem := s.enqueuePreparedInvocation(ctx, inv, detail, work)
		if problem != nil {
			return accepted, traceID, problem
		}
		accepted = append(accepted, row)
	}
	return accepted, traceID, nil
}

// sendAppMessage is the ergonomic application-inbox facade. It deliberately
// reuses InvocationQueue so queue depth, retry, dead-letter, replay, wake, and
// trace behavior stay identical to `queues/send`.
func (s *server) sendAppMessage(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !queueBindingProductionRequest(w, r) {
		return
	}
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	limits := api.MustLimitsFor(acct.Plan)
	if limits.MaxQueueDepth == 0 {
		api.WriteProblem(w, api.ErrPlanFeatureGated("queues", acct.Plan))
		return
	}
	var req api.SendAppMessageRequest
	if !decodeJSONLimit(w, r, &req, int64(limits.MaxSourceBytesPerInvocation)) {
		return
	}
	envelope, payload, problem := normalizeAppMessage(acct, req)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	inv, traceID, problem := s.enqueueAppMessage(r.Context(), r.Header, acct, app, payload, req.FlagContext, req.QueueName, req.Environment, req.RetryPolicy, req.Work)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	setInvocationVersionResponseHeaders(w, inv)
	s.warnUnconsumedQueue(r.Context(), w, app, inv)
	writeJSON(w, http.StatusAccepted, api.SendAppMessageResponse{
		Environment: inv.DeploymentScope, QueueBindingID: inv.QueueBindingID,
		ID:        inv.ID,
		EventID:   envelope.ID,
		TargetApp: app.Slug,
		Status:    string(inv.State),
		StatusURL: "/v1/invocations/" + inv.ID,
		TraceID:   traceID,
	})
}

func normalizeAppMessage(acct state.Account, req api.SendAppMessageRequest) (events.Envelope, json.RawMessage, *api.Problem) {
	if req.ID == "" {
		req.ID = uuid.NewString()
	}
	if req.Source == "" {
		req.Source = "gregale.send"
	}
	eventTime := time.Time{}
	if req.Time != nil {
		eventTime = *req.Time
	}
	envelope, err := (events.Envelope{
		ID:              req.ID,
		Source:          req.Source,
		Type:            req.Type,
		Time:            eventTime,
		DataContentType: req.DataContentType,
		Data:            req.Data,
	}).Normalize(acct.ID, time.Now().UTC())
	if err != nil {
		return events.Envelope{}, nil, api.ErrValidation(err.Error())
	}
	payload, err := json.Marshal(envelope)
	if err != nil {
		return events.Envelope{}, nil, api.ErrCapacity("encode application message")
	}
	return envelope, payload, nil
}

func (s *server) enqueueAppMessage(ctx context.Context, requestHeaders http.Header, acct state.Account, app state.App, payload json.RawMessage, rawFlagContext, queueName, environment string, retryPolicy *api.RetryPolicyDTO, work *api.InvokeWork) (state.Invocation, string, *api.Problem) {
	template, traceID, problem := s.appMessageTemplate(ctx, acct, app, rawFlagContext, queueName, environment, retryPolicy, work)
	if problem != nil {
		return state.Invocation{}, "", problem
	}
	template.Payload = payload
	inv, versionProblem := s.enqueueVersionedInvocation(ctx, requestHeaders, template, "enqueue application message", work)
	if versionProblem != nil {
		return state.Invocation{}, "", versionProblem
	}
	return inv, traceID, nil
}

// appMessageTemplate is everything about a queue message but its payload:
// the queue selection, flag context, trace headers and caps. send-batch
// builds it once for every message of the request.
func (s *server) appMessageTemplate(ctx context.Context, acct state.Account, app state.App, rawFlagContext, queueName, environment string, retryPolicy *api.RetryPolicyDTO, work *api.InvokeWork) (state.Invocation, string, *api.Problem) {
	limits := api.MustLimitsFor(acct.Plan)
	if limits.MaxQueueDepth == 0 {
		return state.Invocation{}, "", api.ErrPlanFeatureGated("queues", acct.Plan)
	}
	selection, problem := s.resolveQueueSendSelection(ctx, acct, app, queueName, environment)
	if problem != nil {
		return state.Invocation{}, "", problem
	}
	if work != nil && selection.Binding != nil && selection.Binding.DeploymentScope != "" {
		return state.Invocation{}, "", api.NewProblem(http.StatusConflict, "queue_environment_work_policy_unavailable", "Scoped work policy unavailable", "application-shared work policies cannot manage an environment-owned queue")
	}
	if problem := validateInvocationRetryPolicy(retryPolicy); problem != nil {
		return state.Invocation{}, "", problem
	}
	flagContextHeader, platformTenantID, problem := canonicalQueueFlagContext(rawFlagContext)
	if problem != nil {
		return state.Invocation{}, "", problem
	}
	if work != nil && selection.Name != "" {
		// A named keyed row is owned by the queue trigger poller or, on a
		// pull binding, by pull leases (ADR-20261112193306). Require one of
		// them so it cannot be accepted into an arbitrary name that the
		// generic invocation drain deliberately excludes.
		pull := selection.Binding != nil && selection.Binding.Mode == "pull" && selection.Binding.Enabled && selection.Binding.RetiredAt == nil
		if !selection.CanPush && !pull {
			return state.Invocation{}, "", api.ErrValidation("named keyed queue requires an enabled push consumer or pull binding")
		}
	}
	traceHeaders, err := pkgtrace.MergeHeaders(ctx, nil)
	if err != nil {
		return state.Invocation{}, "", api.ErrCapacity("encode queue trace context")
	}
	if flagContextHeader != "" {
		var headers map[string]string
		if err := json.Unmarshal(traceHeaders, &headers); err != nil {
			return state.Invocation{}, "", api.ErrCapacity("encode queue flag context")
		}
		if headers == nil {
			headers = map[string]string{}
		}
		headers[api.FlagContextHeader] = flagContextHeader
		traceHeaders, err = json.Marshal(headers)
		if err != nil {
			return state.Invocation{}, "", api.ErrCapacity("encode queue flag context")
		}
	}
	bindingID := ""
	if selection.Binding != nil {
		bindingID = selection.Binding.ID
	}
	inv := state.Invocation{
		DeploymentScope: selection.Scope, QueueBindingID: bindingID,
		AppID:            app.ID,
		AccountID:        acct.ID,
		PlatformTenantID: platformTenantID,
		Source:           state.InvocationQueue,
		QueueName:        selection.Name,
		Headers:          traceHeaders,
		DueAt:            time.Now().UTC(),
		RetryPolicyJSON:  effectiveQueueRetryPolicy(app, selection.Binding, retryPolicy, limits.MaxQueueAttempts),
		// Counted from the backlog counters without the app's admission
		// lock, so an app's sends never serialize on it (2026-11-12 prod
		// throughput test: ~30 msg/s per app). Concurrent senders may pass
		// the cap by the messages they insert at once (ADR-20261022105723
		// amendment 2026-11-17); keep_latest replacement is net zero.
		AdmissionMaxPending: limits.MaxQueueDepth,
		AdmissionUnlocked:   true,
		// ADR-20261022105723: the account's pending queue bytes. Apps of
		// one account do not share a lock, so concurrent senders to
		// different apps may pass the cap by their own messages.
		AdmissionMaxBacklogBytes: limits.MaxQueueBacklogBytesPerAccount,
	}
	var traceHeaderValues map[string]string
	_ = json.Unmarshal(traceHeaders, &traceHeaderValues)
	return inv, traceHeaderValues[api.TraceIDHeader], nil
}

// canonicalQueueFlagContext accepts only the bounded Flags wire contract.
// The tenant id is persisted separately so invocation admission can enforce
// account ownership and tenant suspension before every attempt.
func canonicalQueueFlagContext(raw string) (header, tenantID string, problem *api.Problem) {
	if raw == "" {
		return "", "", nil
	}
	propagated, err := flags.DecodePropagationHeader(raw)
	if err != nil {
		return "", "", api.ErrValidation("flag_context must be a valid Gregale Flags propagation envelope")
	}
	canonical, err := flags.EncodePropagationHeader(propagated)
	if err != nil {
		return "", "", api.ErrValidation("flag_context must be a valid Gregale Flags propagation envelope")
	}
	return canonical, propagated.CustomerID, nil
}

// queueReceive long-polls on invocation_done scoped to this app; when
// the drain completes a row, returns the row's id + payload. 204 on
// timeout (no event during the wait window — the client retries).
func (s *server) queueReceive(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !queueBindingProductionRequest(w, r) {
		return
	}
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	limits := api.MustLimitsFor(acct.Plan)
	if limits.MaxQueueDepth == 0 {
		api.WriteProblem(w, api.ErrPlanFeatureGated("queues", acct.Plan))
		return
	}
	release, limit, observed, admitted := s.queueReceives.acquire(acct.ID)
	if !admitted {
		api.WriteProblem(w, api.ErrQueueReceiveBusy(limit, observed))
		return
	}
	defer release()
	inv, err := s.receiveProductionQueueInvocation(r, acct, app)
	// The wait is bounded by the request budget as well as its own 30 s, and
	// both often expire together. Either deadline means "nothing arrived":
	// 204, so the client polls again (Hunt 33 H33-12: 5 of 9 receives on an
	// idle queue answered 503). A client that went away gets Canceled.
	if errors.Is(err, db.ErrWaitTimeout) || errors.Is(err, context.DeadlineExceeded) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.ErrInvocationNotFound(inv.ID))
		return
	}
	if err != nil {
		s.log.WarnContext(r.Context(), "queue receive failed", "app_id", app.ID, "err", err)
		api.WriteProblem(w, api.ErrCapacity("queue receive"))
		return
	}
	var headers map[string]string
	_ = json.Unmarshal(inv.Headers, &headers)
	writeJSON(w, http.StatusOK, api.QueueReceiveResponse{ID: inv.ID, Payload: inv.Payload, Result: inv.Result, State: string(inv.State),
		TraceID: headers[api.TraceIDHeader], Traceparent: headers["traceparent"]})
}

func (s *server) receiveProductionQueueInvocation(r *http.Request, acct state.Account, app state.App) (state.Invocation, error) {
	// The notification is an untrusted hint. Recheck ownership after waiting.
	waitCtx, cancel := budgetCtx(r.Context(), 30*time.Second)
	defer cancel()
	if s.invocationCompletion == nil {
		// Only when apid's shared completion listener failed to start, as
		// for sync invokes: this LISTENs on a pooled connection per request.
		return s.receiveQueueInvocationListening(waitCtx, r, acct, app)
	}
	deadline, ok := waitCtx.Deadline()
	if !ok {
		deadline = time.Now().Add(30 * time.Second)
	}
	for {
		id, err := s.invocationCompletion.WaitApp(waitCtx, app.ID, time.Until(deadline))
		if errors.Is(err, context.DeadlineExceeded) && r.Context().Err() == nil {
			err = db.ErrWaitTimeout
		}
		if err != nil {
			return state.Invocation{}, err
		}
		inv, err := s.store.ProductionQueueInvocationByID(waitCtx, id)
		if err == nil && inv.AccountID == acct.ID && inv.AppID == app.ID {
			return inv, nil
		}
	}
}

func (s *server) receiveQueueInvocationListening(waitCtx context.Context, r *http.Request, acct state.Account, app state.App) (state.Invocation, error) {
	payload, err := s.notif.WaitFor(waitCtx, db.NotifyInvocationDone, func(p string) bool {
		id, got := extractNotifyFields(p)
		if got != app.ID || id == "" {
			return false
		}
		inv, err := s.store.ProductionQueueInvocationByID(waitCtx, id)
		return err == nil && inv.AccountID == acct.ID && inv.AppID == app.ID
	}, 30*time.Second)
	if err != nil {
		return state.Invocation{}, err
	}
	id := extractInvocationID(payload)
	// The request's context, not waitCtx: a completion that arrived at the
	// end of the wait budget must still be read.
	inv, err := s.store.ProductionQueueInvocationByID(r.Context(), id) //nolint:contextcheck // waitCtx derives from r.Context()
	if err != nil || inv.AccountID != acct.ID || inv.AppID != app.ID {
		return state.Invocation{ID: id}, state.ErrNotFound
	}
	return inv, nil
}

// queueReceiveSlots counts queue receive long-polls in flight per account and
// in this apid (api.QueueReceiveWaitersPerAccount, ...PerAPID).
type queueReceiveSlots struct {
	mu         sync.Mutex
	perAccount map[string]int
	total      int
}

// acquire takes a slot for accountID, or reports the cap and the count that
// refused it.
func (q *queueReceiveSlots) acquire(accountID string) (release func(), limit, observed int, ok bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if n := q.perAccount[accountID]; n >= api.QueueReceiveWaitersPerAccount {
		return nil, api.QueueReceiveWaitersPerAccount, n, false
	}
	if q.total >= api.QueueReceiveWaitersPerAPID {
		return nil, api.QueueReceiveWaitersPerAPID, q.total, false
	}
	if q.perAccount == nil {
		q.perAccount = map[string]int{}
	}
	q.perAccount[accountID]++
	q.total++
	var once sync.Once
	return func() {
		once.Do(func() {
			q.mu.Lock()
			defer q.mu.Unlock()
			q.total--
			if q.perAccount[accountID]--; q.perAccount[accountID] <= 0 {
				delete(q.perAccount, accountID)
			}
		})
	}, 0, 0, true
}

// queueAck is a no-op state change (the row is already completed when
// invocation_done fires). The handler exists for symmetry with the
// SDK surface and to give a customer a stable place to instrument
// "received + handled". Acknowledgement is informational only.
//
// Idempotent: a re-ack is a 204.
func (s *server) queueAck(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !queueBindingProductionRequest(w, r) {
		return
	}
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	id := r.PathValue("id")
	inv, err := s.store.ProductionQueueInvocationByID(r.Context(), id)
	if err != nil || inv.AccountID != acct.ID || inv.AppID != app.ID || inv.Source != state.InvocationQueue {
		api.WriteProblem(w, api.ErrInvocationNotFound(id))
		return
	}
	// Ack is informational only for a processed message: the drain has
	// already stamped completed_at, so this no-ops. A message still pending
	// is refused instead of reported "acked" while it stays queued (Hunt 32
	// H32-44: ack printed success and the depth stayed 2).
	if inv.State == state.InvocationPending || inv.State == state.InvocationDispatching {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "queue_message_not_processed", "Queue message not processed",
			"this message has not been processed yet; ack confirms a processed message's result (queue receive returns those)"))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type queueSendRequest = api.QueueSendRequest

type delayedTaskRequest = api.DelayedTaskRequest

// extractInvocationID parses {"invocation_id":"<uuid>"} out of a
// pg_notify payload. Defensive against partial / extra-key payloads;
// returns "" if no id is present, in which case the caller surfaces
// ErrInvocationNotFound (which is the right response to a malformed
// notify).
func extractInvocationID(payload string) string {
	// Path-of-least-resistance: pg_notify payloads for invocation_done
	// are produced by drain.emitDone via json.Marshal — guaranteed
	// JSON with `invocation_id`. Use the raw json.Unmarshal path so we
	// don't depend on key order or any extra context.
	var p struct {
		InvocationID string `json:"invocation_id"`
	}
	if err := json.Unmarshal([]byte(payload), &p); err != nil {
		return ""
	}
	return p.InvocationID
}

// extractNotifyFields parses {"invocation_id":"...","app_id":"..."}
// out of a pg_notify payload. Same shape as extractInvocationID but
// surfaces both fields — the long-poll predicates need canonical
// equality (not substring) so a 32-char id can never collide against
// the tail of an unrelated id (review finding on PR #191).
func extractNotifyFields(payload string) (invID, appID string) {
	var p struct {
		InvocationID string `json:"invocation_id"`
		AppID        string `json:"app_id"`
	}
	if err := json.Unmarshal([]byte(payload), &p); err != nil {
		return "", ""
	}
	return p.InvocationID, p.AppID
}

// --- delayed-tasks ----------------------------------------------------------

// delayedTaskCreate enqueues a delayed_task row. Cap-checked against
// the plan's MaxDelayedTasksPerApp; the drain re-checks at dispatch.
func (s *server) delayedTaskCreate(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	if !app.AcceptsRequestInvocations() {
		api.WriteProblem(w, api.ErrInvocationWorkloadClass(string(app.WorkloadClass), app.Manifest.ExecutionMode))
		return
	}
	limits := api.MustLimitsFor(acct.Plan)
	if limits.MaxDelayedTasksPerApp == 0 {
		api.WriteProblem(w, api.ErrPlanFeatureGated("delayed_tasks", acct.Plan))
		return
	}
	n, err := s.store.CountPendingInvocations(r.Context(), app.ID, state.InvocationDelayedTask)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("count delayed tasks"))
		return
	}
	if n >= limits.MaxDelayedTasksPerApp {
		api.WriteProblem(w, api.ErrPlanDelayedTasksCap(limits.MaxDelayedTasksPerApp, n))
		return
	}
	var req delayedTaskRequest
	if !decodeJSONLimit(w, r, &req, int64(limits.MaxSourceBytesPerInvocation)) {
		return
	}
	now := time.Now().UTC()
	sched, problem := delayedTaskSchedule(now, req)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if problem := validateInvocationRetryPolicy(req.RetryPolicy); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if req.RetentionSeconds != nil && *req.RetentionSeconds < 0 {
		api.WriteProblem(w, api.ErrValidation("retention_seconds must be non-negative"))
		return
	}
	if req.Method == "" {
		req.Method = defaultInvokeMethod
	}
	if req.Path == "" {
		req.Path = "/"
	}
	onSuccessDestination, onFailureDestination, destinationProblem := s.resolveInvocationDestinations(r.Context(), app.ID, acct.ID, req.Destinations)
	if destinationProblem != nil {
		api.WriteProblem(w, destinationProblem)
		return
	}
	invocationHeaders, err := pkgtrace.MergeHeaders(r.Context(), req.Headers)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("encode delayed task trace context"))
		return
	}
	inv, versionProblem := s.enqueueVersionedInvocation(r.Context(), r.Header, state.Invocation{
		AppID:                  app.ID,
		AccountID:              acct.ID,
		Source:                 state.InvocationDelayedTask,
		Method:                 req.Method,
		Path:                   req.Path,
		Payload:                req.Payload,
		Headers:                invocationHeaders,
		DueAt:                  sched,
		ScheduledAt:            &sched,
		DeadlineAt:             deadlineForRequestAt(sched, nil, acct),
		RetryPolicyJSON:        effectiveInvocationRetryPolicy(app, req.RetryPolicy, limits.MaxQueueAttempts),
		ResultRetentionUntil:   retentionForRequestAt(sched, req.RetentionSeconds, acct),
		OnSuccessDestinationID: onSuccessDestination,
		OnFailureDestinationID: onFailureDestination,
		// The count above rejects early; the store re-checks under the app
		// lock so concurrent creates cannot overshoot.
		AdmissionMaxPending: limits.MaxDelayedTasksPerApp,
		// ADR-20261022105723 amendment 2026-11-13: delayed tasks share the
		// account backlog bytes with queue messages and async invocations.
		AdmissionMaxBacklogBytes: limits.MaxQueueBacklogBytesPerAccount,
	}, "enqueue delayed task", req.Work)
	if versionProblem != nil {
		api.WriteProblem(w, versionProblem)
		return
	}
	setInvocationVersionResponseHeaders(w, inv)
	writeJSON(w, http.StatusCreated, delayedTaskResponse(inv))
}

// delayedTaskSchedule validates the mutually-exclusive absolute and relative
// scheduling forms and applies the platform's bounded scheduling horizon.
func delayedTaskSchedule(now time.Time, req delayedTaskRequest) (time.Time, *api.Problem) {
	hasAbsolute := !req.ScheduledAt.IsZero()
	hasRelative := req.DelaySeconds != 0
	if hasAbsolute == hasRelative {
		return time.Time{}, api.ErrInvalidScheduledAt("exactly one of scheduled_at or delay_seconds is required")
	}
	if req.DelaySeconds < 0 || req.DelaySeconds > int64(api.MaxDelayedTaskDelaySeconds) {
		return time.Time{}, api.ErrInvalidScheduledAt(fmt.Sprintf("delay_seconds must be between 1 and %d", api.MaxDelayedTaskDelaySeconds))
	}
	sched := req.ScheduledAt.UTC()
	if hasRelative {
		sched = now.Add(time.Duration(req.DelaySeconds) * time.Second)
	}
	if !sched.After(now) {
		return time.Time{}, api.ErrInvalidScheduledAt()
	}
	if sched.After(now.Add(time.Duration(api.MaxDelayedTaskDelaySeconds) * time.Second)) {
		return time.Time{}, api.ErrInvalidScheduledAt(fmt.Sprintf("scheduled_at cannot be more than %d days in the future", api.MaxDelayedTaskDelaySeconds/(24*60*60)))
	}
	return sched, nil
}

// delayedTaskList returns delayed tasks for one app, newest first.
func (s *server) delayedTaskList(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	limit := 20
	if q := r.URL.Query().Get("limit"); q != "" {
		if n, err := strconv.Atoi(q); err == nil && n > 0 && n <= 200 {
			limit = n
		}
	}
	rows, err := s.store.ListDelayedTasksForApp(r.Context(), app.ID, limit, r.URL.Query().Get("before"))
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("list delayed tasks"))
		return
	}
	response := api.ListDelayedTasksResponse{Tasks: make([]api.DelayedTaskResponse, 0, len(rows))}
	for _, inv := range rows {
		response.Tasks = append(response.Tasks, delayedTaskResponse(inv))
	}
	if len(rows) == limit && len(rows) > 0 {
		response.NextBefore = rows[len(rows)-1].ID
	}
	writeJSON(w, http.StatusOK, response)
}

// delayedTaskGet is the read-only counterpart. Restricted to
// delayed_task source so a customer's regular invocation id never
// surfaces here.
func (s *server) delayedTaskGet(w http.ResponseWriter, r *http.Request, acct state.Account) {
	id := r.PathValue("id")
	inv, err := s.store.InvocationByID(r.Context(), id)
	if err != nil || inv.AccountID != acct.ID || inv.Source != state.InvocationDelayedTask {
		api.WriteProblem(w, api.ErrInvocationNotFound(id))
		return
	}
	writeJSON(w, http.StatusOK, delayedTaskResponse(inv))
}

// delayedTaskCancel moves a pending delayed_task row to cancelled and
// returns the resulting state. Dispatching and terminal rows are left
// unchanged so clients can distinguish prevention from observation.
func (s *server) delayedTaskCancel(w http.ResponseWriter, r *http.Request, acct state.Account) {
	id := r.PathValue("id")
	inv, err := s.store.InvocationByID(r.Context(), id)
	if err != nil || inv.AccountID != acct.ID || inv.Source != state.InvocationDelayedTask {
		api.WriteProblem(w, api.ErrInvocationNotFound(id))
		return
	}
	result, err := s.store.CancelPendingInvocation(r.Context(), id)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			api.WriteProblem(w, api.ErrInvocationNotFound(id))
			return
		}
		api.WriteProblem(w, api.ErrCapacity("cancel delayed task"))
		return
	}
	inv.State = result
	writeJSON(w, http.StatusOK, delayedTaskResponse(inv))
}

func delayedTaskResponse(inv state.Invocation) api.DelayedTaskResponse {
	return api.DelayedTaskResponse{
		ID:          inv.ID,
		AppID:       inv.AppID,
		ScheduledAt: ptrTime(inv.ScheduledAt),
		State:       string(inv.State),
		Method:      inv.Method,
		Path:        inv.Path,
		Attempts:    inv.Attempts,
		LastError:   inv.LastError,
		Result:      inv.Result,
		CreatedAt:   inv.CreatedAt,
		CompletedAt: inv.CompletedAt,
	}
}

// ptrTime is a tiny adapter so delayedTaskGet can format *time.Time
// without a nil-check at the call site.
// retentionForRequest (ADR-134 PR-B / ADR-135) clamps the customer's
// requested retention to the plan's MaxAsyncResultRetentionSeconds and
// stamps ResultRetentionUntil for EnqueueInvocation.
//
// PR-B fixup (code-review #1185 finding #7): without this helper, the
// per-plan Limits field is unreachable from production code — the
// spec §17 G-Async-Retention gap closure requires the reaper to
// actually have rows to delete. The "opt-down, never up" rule is
// enforced by clamping: a customer asking for N seconds > plan max
// gets plan max; N seconds <= plan max is honored verbatim; nil
// (no override) defaults to the plan max.
//
// Returns nil only if the customer's plan has zero retention (a
// configuration error — every plan row in limits.go has a positive
// value, so nil is a defensive guard for a future PR that adds a
// no-retention plan).
func retentionForRequest(reqRetentionSeconds *int, acct state.Account) *time.Time {
	return retentionForRequestAt(time.Now().UTC(), reqRetentionSeconds, acct)
}

func retentionForRequestAt(base time.Time, reqRetentionSeconds *int, acct state.Account) *time.Time {
	limits := api.MustLimitsFor(acct.Plan)
	if limits.MaxAsyncResultRetentionSeconds <= 0 {
		return nil
	}
	seconds := limits.MaxAsyncResultRetentionSeconds
	if reqRetentionSeconds != nil && *reqRetentionSeconds > 0 {
		if *reqRetentionSeconds < seconds {
			seconds = *reqRetentionSeconds
		}
	}
	t := base.UTC().Add(time.Duration(seconds) * time.Second)
	return &t
}

// deadlineForRequest (ADR-134 PR-B / ADR-135) clamps the customer's
// requested deadline to the plan's MaxAsyncInvocationDeadlineSeconds.
// An omitted deadline receives the plan default; a requested deadline beyond
// the plan max is clamped to now + plan max.
func deadlineForRequest(reqDeadline *time.Time, acct state.Account) *time.Time {
	return deadlineForRequestAt(time.Now().UTC(), reqDeadline, acct)
}

func deadlineForRequestAt(base time.Time, reqDeadline *time.Time, acct state.Account) *time.Time {
	limits := api.MustLimitsFor(acct.Plan)
	if limits.MaxAsyncInvocationDeadlineSeconds <= 0 {
		return nil
	}
	maxDeadline := base.UTC().Add(time.Duration(limits.MaxAsyncInvocationDeadlineSeconds) * time.Second)
	if reqDeadline == nil {
		return &maxDeadline
	}
	if reqDeadline.After(maxDeadline) {
		return &maxDeadline
	}
	return reqDeadline
}

func validateInvokeRequest(req invokeRequest) *api.Problem {
	if req.DeadlineAt != nil && !req.DeadlineAt.After(time.Now()) {
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation,
			"Invalid invocation deadline", "deadline_at must be in the future")
	}
	if req.RetentionSeconds != nil && *req.RetentionSeconds < 0 {
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation,
			"Invalid invocation retention", "retention_seconds must be non-negative")
	}
	return validateInvocationRetryPolicy(req.RetryPolicy)
}

func validateInvocationRetryPolicy(policy *api.RetryPolicyDTO) *api.Problem {
	return policy.Validate()
}

// marshalRetryPolicy (ADR-134 PR-B) converts the wire DTO into the JSONB blob
// pgstore stores verbatim.
func marshalRetryPolicy(p *api.RetryPolicyDTO) json.RawMessage {
	if p == nil {
		return nil
	}
	raw, err := json.Marshal(p)
	if err != nil {
		// json.Marshal on a typed struct cannot fail at runtime;
		// the closure-form MarshalJSON could but RetryPolicyDTO
		// has none. Defensive nil-return keeps the row consistent.
		return nil
	}
	return raw
}

// effectiveInvocationRetryPolicy applies deterministic precedence for an
// invocation row: an explicit request override wins, followed by the app
// default, followed by the plan default. The materialized row is always
// finite and plan-capped; the scheduler clamps it again at dispatch time so a
// later plan downgrade cannot retain a larger budget.
// effectiveQueueRetryPolicy is a queue message's retry policy: the send's own
// policy, else the selected binding's, else the app's. A pull consumer's
// nacks and lapsed leases are budgeted by the message's policy, so a binding
// policy that only shaped push deliveries left pull messages on the app's
// default budget although the docs promise the binding's (queue review
// 2026-11-12, ADR-20261112200000).
func effectiveQueueRetryPolicy(app state.App, binding *state.QueueBinding, override *api.RetryPolicyDTO, planLimit int) json.RawMessage {
	if override == nil && binding != nil && len(binding.RetryPolicyJSON) > 0 && string(binding.RetryPolicyJSON) != "{}" {
		var policy api.RetryPolicyDTO
		if json.Unmarshal(binding.RetryPolicyJSON, &policy) == nil {
			return effectiveInvocationRetryPolicy(app, &policy, planLimit)
		}
	}
	return effectiveInvocationRetryPolicy(app, override, planLimit)
}

func effectiveInvocationRetryPolicy(app state.App, override *api.RetryPolicyDTO, planLimit int) json.RawMessage {
	policy := api.RetryPolicyDTO{}
	if override != nil {
		policy = *override
	} else if len(app.RetryPolicyJSON) > 0 && string(app.RetryPolicyJSON) != "{}" {
		_ = json.Unmarshal(app.RetryPolicyJSON, &policy)
	}
	policy.MaxAttempts = api.EffectiveRetryMaxAttempts(policy.MaxAttempts, planLimit)
	return marshalRetryPolicy(&policy)
}

func ptrTime(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}

// --- invocation history -----------------------------------------------------

// listInvocations is the unified history read for /v1/invocations.
// Pagination is by `?before=<id>` (an Invocation.ID); defaults to 20,
// capped at 200.
func (s *server) listInvocations(w http.ResponseWriter, r *http.Request, acct state.Account) {
	requestCtx := r.Context()
	limit := 20
	if q := r.URL.Query().Get("limit"); q != "" {
		if n, err := strconv.Atoi(q); err == nil && n > 0 && n <= 200 {
			limit = n
		}
	}
	before := r.URL.Query().Get("before")
	if _, err := uuid.Parse(before); before != "" && err != nil {
		// The cursor is an invocation id; a malformed one reached the store
		// and answered 503 "Briefly at capacity" (Hunt 32 H32-67).
		api.WriteProblem(w, api.ErrValidation("before must be an invocation id from next_before"))
		return
	}
	rows, nextBefore, err := appaccess.VisiblePage(requestCtx, before, limit,
		func(cursor string) ([]state.Invocation, error) {
			return s.store.ListInvocationsForAccount(requestCtx, acct.ID, limit, cursor)
		},
		func(rows []state.Invocation) ([]state.Invocation, error) {
			return appaccess.VisibleResources(r, s.store, actorAccount(r, acct), rows, func(row state.Invocation) string { return row.AppID })
		},
		func(row state.Invocation) string { return row.ID })
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("list invocations"))
		return
	}
	if rows == nil {
		rows = []state.Invocation{}
	}
	writeJSON(w, http.StatusOK, invocationListResponse{Invocations: rows, NextBefore: nextBefore})
}

// invocationListResponse is the handler-local wire shape for GET
// /v1/invocations. Lives here (not pkg/api/dto.go) because pkg/api
// cannot import pkg/state — the cycle would deadlock compilation. The
// wire mirror is 1:1 with what pkg/api would expose; customers see
// the same JSON regardless of where the type lives.
type invocationListResponse struct {
	Invocations []state.Invocation `json:"invocations"`
	NextBefore  string             `json:"next_before,omitempty"`
}

// getInvocation is the single-row read. Account-scoped so a customer
// never sees another tenant's id.
func (s *server) getInvocation(w http.ResponseWriter, r *http.Request, acct state.Account) {
	id := r.PathValue("id")
	inv, err := s.store.InvocationByID(r.Context(), id)
	if err != nil || inv.AccountID != acct.ID {
		api.WriteProblem(w, api.ErrInvocationNotFound(id))
		return
	}
	writeJSON(w, http.StatusOK, inv)
}

// replayInvocation re-issues a failed or dead_letter invocation
// against the original's app + instance (issue #315 / tier-2 DX).
// The replayed row is a fresh async invocation: Source='replay'
// (stamped via the new migration 00159), the original payload +
// headers + method + path are carried verbatim, and the customer
// polls the new id via /v1/invocations/{newID}.
//
// The state allow-list is {failed, dead_letter}. Anything else
// (pending, dispatching, completed, cancelled) returns 409
// ErrInvocationNotReplayable — re-running a successful invocation
// is a customer bug, not a flow we want to enable by accident.
//
// Account-scoped: cross-tenant access returns 404 (same IDOR-safe
// path as getInvocation). Replay carries the customer's auth
// context; the original's AccountID is never reused — we always
// stamp acct.ID on the new row.
//
// IDOR defense (peer review of PR #733, finding F1): the handler
// verifies BOTH that the original invocation belongs to the replayer's
// account AND that the app the original ran against still does. If
// the app has been transferred to a different account (orgs move
// apps, accounts get re-assigned), an old failed invocation retained
// under the original account must NOT be replayable against the
// now-foreign app. The check is `app.AccountID == acct.ID` mirroring
// loadAppAndPreflight (handlers.go:312); any mismatch surfaces 404
// ErrInvocationNotFound, indistinguishable from a missing
// invocation (no information leak about whether the app or the
// invocation was the foreign object).
func (s *server) replayInvocation(w http.ResponseWriter, r *http.Request, acct state.Account) {
	orig, app, problem := s.plainReplayTarget(r, acct)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	s.servePlainReplay(w, r, acct, orig,
		effectiveInvocationRetryPolicy(app, nil, api.MustLimitsFor(acct.Plan).MaxQueueAttempts), "/v1/invocations/")
}
