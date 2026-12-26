// adr: 20261225120000
package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/safetext"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/trafficdeadline"
)

// A function's map() (ADR-20261225120000) enqueues one durable async
// invocation per input. The guest posts the inputs to the platform host:
//
//	POST /v1/function-maps/{function}?path=/  {"inputs": [...]}
//	POST /v1/invocations/results?wait=N       {"invocation_ids": [...]}
//
// The first route names a function the caller may call and is rewritten to
// that function's private binding, so a map passes every check a call or a
// send passes. A gateway that does not know the route answers 404 instead of
// running the callee on the wrapped inputs.

const (
	functionMapRoutePrefix   = "/v1/function-maps/"
	functionResultsRoutePath = "/v1/invocations/results"
)

// FunctionMapStore names the functions a caller may call and reads back the
// invocations it sent.
type FunctionMapStore interface {
	AppByID(context.Context, string) (state.App, error)
	state.SentInvocationReader
}

// WithFunctionMapAPI serves the guest map routes on the platform host; next
// must reach the service proxy. Every other request passes through.
func WithFunctionMapAPI(next http.Handler, resolve ServiceProxyCallerResolver, store FunctionMapStore) http.Handler {
	if resolve == nil || store == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		function, isMap := strings.CutPrefix(r.URL.Path, functionMapRoutePrefix)
		if r.Method != http.MethodPost || !isPlatformAPIHost(r.Host) || !isMap && r.URL.Path != functionResultsRoutePath {
			next.ServeHTTP(w, r)
			return
		}
		caller, err := resolve(r.Context(), r.RemoteAddr)
		if err != nil || caller == "" {
			api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Caller unknown", "maps are available only to functions"))
			return
		}
		if !isMap {
			serveFunctionResults(w, r, store, caller)
			return
		}
		bound, problem := functionMapBindingRequest(r, store, caller, function)
		if problem != nil {
			api.WriteProblem(w, problem)
			return
		}
		next.ServeHTTP(w, bound)
	})
}

func isPlatformAPIHost(host string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return strings.EqualFold(strings.TrimSuffix(host, "."), api.ScenarioPlatformAPIHost)
}

// functionMapBindingRequest addresses the map to the function's binding.
func functionMapBindingRequest(r *http.Request, store FunctionMapStore, caller, function string) (*http.Request, *api.Problem) {
	app, err := store.AppByID(r.Context(), caller)
	if err != nil {
		return nil, api.ErrCapacity("caller unavailable")
	}
	slug, ok := app.Manifest.FunctionCallables[function]
	if !ok {
		return nil, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Function not callable",
			"function "+function+" is not one this function may call")
	}
	path := r.URL.Query().Get("path")
	if path == "" {
		path = "/"
	}
	target, err := url.ParseRequestURI(path)
	if err != nil || !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") {
		return nil, api.ErrValidation("path must be a request path that starts with /")
	}
	out := r.Clone(r.Context())
	out.Host = slug + ".internal"
	out.URL.Path, out.URL.RawPath, out.URL.RawQuery = target.Path, target.RawPath, target.RawQuery
	out.RequestURI = target.RequestURI()
	out.Header.Set(api.FunctionInvokeHeader, api.FunctionInvokeMap)
	return out, nil
}

// FunctionMapAdmitStore also reads the sends a repeated map request made.
type FunctionMapAdmitStore interface {
	FunctionSendStore
	SentInvocationStates(ctx context.Context, senderAppID string, ids []string) ([]state.SentInvocationState, error)
}

// NewFunctionMapAdmitter admits a service call marked X-Gregale-Invoke: map.
// Like NewFunctionSendAdmitter it runs only after the service proxy
// authorized the caller; each input is stored as that input's own send.
func NewFunctionMapAdmitter(store FunctionMapAdmitStore) ServiceProxyAsyncAdmitter {
	sends := &functionSendRate{}
	return func(w http.ResponseWriter, r *http.Request, caller ServiceCaller, target ServiceTarget, path string) bool {
		if r.Header.Get(api.FunctionInvokeHeader) != api.FunctionInvokeMap {
			return false
		}
		request, inputs, problem := prepareFunctionMap(r, store, sends, caller, target, path)
		if problem != nil {
			api.WriteProblem(w, problem)
			return true
		}
		ids, refused := enqueueFunctionMap(r.Context(), store, request, inputs)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(api.FunctionMapResponse{InvocationIDs: ids, Refused: refused})
		return true
	}
}

// functionMapEnqueue is the request every input shares, and the payload cap
// each input meets on its own. key is the caller's name for the batch.
type functionMapEnqueue struct {
	key          string
	route        AsyncRouteRequest
	payloadLimit int
}

func prepareFunctionMap(r *http.Request, store FunctionSendStore, sends *functionSendRate, caller ServiceCaller, target ServiceTarget, path string) (functionMapEnqueue, []json.RawMessage, *api.Problem) {
	none := functionMapEnqueue{}
	if caller.RehearsalRunID != "" {
		return none, nil, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Function map unavailable", "rehearsal apps cannot map over functions")
	}
	if _, override, _ := serviceDeploymentOverrideFromRequest(r); override || isUpgradeRequest(r) || caller.AppID == "" {
		return none, nil, api.ErrValidation("a map needs a calling function and cannot pin a revision or upgrade the connection")
	}
	app, err := store.AppByID(r.Context(), target.AppID)
	if err != nil {
		return none, nil, api.ErrCapacity("map target unavailable")
	}
	account, err := store.AccountByID(r.Context(), app.AccountID)
	if err != nil {
		return none, nil, api.ErrCapacity("map account unavailable")
	}
	limits, ok := api.LimitsFor(account.Plan)
	if !ok || !limits.AsyncInvokeAllowed {
		return none, nil, api.ErrPlanFeatureGated("function_map", account.Plan)
	}
	if !app.AcceptsRequestInvocations() {
		return none, nil, api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation, "Invocation is incompatible with this workload",
			"this app has no request invocation listener; use a queue binding for workers or the jobs API for run-to-completion work.")
	}
	key, inputs, problem := readFunctionMapInputs(r)
	if problem != nil {
		return none, nil, problem
	}
	if limit, wait, ok := sends.allow(app.ID, account.Plan, len(inputs)); !ok {
		return none, nil, api.ErrFunctionSendRateLimited(limit, wait)
	}
	scope := ""
	if caller.DeploymentID != "" {
		deployment, err := store.DeploymentByID(r.Context(), caller.DeploymentID)
		if err != nil {
			return none, nil, api.ErrCapacity("map caller environment unavailable")
		}
		scope = deployment.Scope
	}
	uri := url.URL{Path: path, RawQuery: r.URL.RawQuery}
	return functionMapEnqueue{key: key, payloadLimit: limits.MaxSourceBytesPerInvocation, route: AsyncRouteRequest{
		AppID: app.ID, AccountID: app.AccountID, Scope: scope, SentByAppID: caller.AppID,
		DeadlineAt: asyncRouteDeadlineAt(time.Now().UTC(), 0, limits.MaxAsyncInvocationDeadlineSeconds),
		Method:     http.MethodPost, Path: uri.RequestURI(), Headers: functionMapHeaders(r.Header),
		MaxPending: limits.MaxQueueDepth, MaxBacklogBytes: limits.MaxQueueBacklogBytesPerAccount,
	}}, inputs, nil
}

// functionMapHeaders are the headers each input's invocation replays: the
// caller's own, minus what belongs to the map request, one async hop on.
func functionMapHeaders(in http.Header) map[string]string {
	h := in.Clone()
	for _, name := range []string{api.FunctionInvokeHeader, api.FunctionOnCompleteHeader, api.ReleaseHeader, trafficdeadline.Header, "Idempotency-Key"} {
		h.Del(name)
	}
	h.Set("Content-Type", "application/json")
	h.Set(api.AsyncHopHeader, strconv.Itoa(api.NextAsyncHop(in.Get(api.AsyncHopHeader))))
	return asyncRouteHeaders(h)
}

func readFunctionMapInputs(r *http.Request) (string, []json.RawMessage, *api.Problem) {
	body, problem := readFunctionMapBody(r, api.FunctionMapBatchMaxBytes)
	if problem != nil {
		return "", nil, problem
	}
	var req api.FunctionMapRequest
	if err := json.Unmarshal(body, &req); err != nil || len(req.Inputs) == 0 {
		return "", nil, api.ErrValidation(`body must be JSON {"inputs": [...]} with at least one input`)
	}
	if len(req.Key) > api.FunctionMapKeyMaxBytes {
		return "", nil, api.ErrValidation("key must be at most " + strconv.Itoa(api.FunctionMapKeyMaxBytes) + " bytes")
	}
	if len(req.Inputs) > api.FunctionMapBatchMaxInputs {
		return "", nil, api.ErrValidation("one map request takes at most "+strconv.Itoa(api.FunctionMapBatchMaxInputs)+" inputs; the SDK splits longer maps").
			WithLimit(api.FunctionMapBatchMaxInputs, int64(len(req.Inputs)))
	}
	return req.Key, req.Inputs, nil
}

func readFunctionMapBody(r *http.Request, limit int64) ([]byte, *api.Problem) {
	if r.Body == nil {
		return nil, nil
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		return nil, api.ErrRequestBodyReadFailed()
	}
	if int64(len(body)) > limit {
		return nil, api.ErrRequestBodyTooLarge(limit, max(r.ContentLength, int64(len(body))))
	}
	return body, nil
}

// enqueueFunctionMap admits inputs in order and stops at the first refusal,
// which it returns beside the ids already admitted.
func enqueueFunctionMap(ctx context.Context, store FunctionMapAdmitStore, req functionMapEnqueue, inputs []json.RawMessage) ([]string, *api.Problem) {
	inputs, refused := admissibleFunctionMapInputs(req, inputs)
	if len(inputs) == 0 {
		return []string{}, refused
	}
	template, _, err := prepareAsyncRouteInvocation(ctx, store, req.route)
	if err != nil {
		return []string{}, functionMapEnqueueProblem(err)
	}
	var ids []string
	if req.key == "" {
		var rows []state.Invocation
		rows, err = enqueueFunctionMapRows(ctx, store, template, inputs, nil)
		ids = make([]string, 0, len(rows))
		for _, row := range rows {
			ids = append(ids, row.ID)
		}
	} else {
		ids, err = enqueueKeyedFunctionMap(ctx, store, req, template, inputs)
	}
	if err != nil {
		return ids, functionMapEnqueueProblem(err)
	}
	return ids, refused
}

// admissibleFunctionMapInputs cuts inputs at the first one that could never be
// stored, and says why: 413 over the plan's size, 422 for text Postgres cannot
// hold. Both are about that input, not the map.
func admissibleFunctionMapInputs(req functionMapEnqueue, inputs []json.RawMessage) ([]json.RawMessage, *api.Problem) {
	for i, input := range inputs {
		if len(input) > req.payloadLimit {
			return inputs[:i], api.ErrPlanSourceBytes(req.payloadLimit, int64(len(input)))
		}
		if err := safetext.StorableJSON(input); err != nil {
			return inputs[:i], api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation, "Input cannot be stored", "the input "+err.Error())
		}
	}
	return inputs, nil
}

var functionMapInvocationNamespace = uuid.NewSHA1(uuid.NameSpaceURL, []byte("gregale.dev/function-map-invocation/v1"))

// functionMapInvocationIDs names a keyed batch's invocations. The input is
// part of the name, so another batch sent under the same key by mistake is new
// work rather than an answer about the first one.
func functionMapInvocationIDs(req functionMapEnqueue, inputs []json.RawMessage) []string {
	batch := strings.Join([]string{req.route.AppID, asyncRouteScopeKey(req.route.Scope), req.route.SentByAppID, req.route.Path, strconv.Itoa(len(req.key)), req.key}, "\x00")
	ids := make([]string, len(inputs))
	for i, input := range inputs {
		ids[i] = uuid.NewSHA1(functionMapInvocationNamespace, append([]byte(batch+"\x00"+strconv.Itoa(i)+"\x00"), input...)).String()
	}
	return ids
}

// enqueueKeyedFunctionMap admits a batch the caller may be repeating. The
// inputs an earlier request stored are answered with their ids and not checked
// against the backlog again. That request may still be running, so the stored
// ones are read again when it could have got there first.
func enqueueKeyedFunctionMap(ctx context.Context, store FunctionMapAdmitStore, req functionMapEnqueue, template state.Invocation, inputs []json.RawMessage) ([]string, error) {
	ids := functionMapInvocationIDs(req, inputs)
	stored := -1
	var failed error
	for {
		n, err := storedFunctionMapInputs(ctx, store, req.route.SentByAppID, ids)
		if err != nil {
			return []string{}, err
		}
		if n == len(ids) {
			return ids, nil
		}
		if n <= stored {
			return ids[:n], failed
		}
		stored = n
		rows, err := enqueueFunctionMapRows(ctx, store, template, inputs[n:], ids[n:])
		if err == nil {
			return ids, nil
		}
		overtaken := errors.Is(err, state.ErrConflict) || errors.Is(err, state.ErrQuotaExceeded) && len(rows) == 0
		if !overtaken {
			return ids[:n+len(rows)], err
		}
		failed = err
	}
}

// storedFunctionMapInputs counts the ids, from the first, that sender has sent.
func storedFunctionMapInputs(ctx context.Context, store FunctionMapAdmitStore, sender string, ids []string) (int, error) {
	states, err := store.SentInvocationStates(ctx, sender, ids)
	if err != nil {
		return 0, err
	}
	_, missing := settledInvocations(states, ids)
	if len(missing) == 0 {
		return len(ids), nil
	}
	return slices.Index(ids, missing[0]), nil
}

// enqueueFunctionMapRows stores one invocation per input, under ids unless
// they are nil.
func enqueueFunctionMapRows(ctx context.Context, store FunctionSendStore, template state.Invocation, inputs []json.RawMessage, ids []string) ([]state.Invocation, error) {
	if batcher, ok := store.(state.InvocationBatchEnqueuer); ok {
		rows, err := batcher.EnqueueInvocationBatch(ctx, template, inputs, ids)
		if !errors.Is(err, state.ErrInvocationBatchUnsupported) {
			return rows, err
		}
	}
	rows := make([]state.Invocation, 0, len(inputs))
	for i, input := range inputs {
		inv := template
		inv.Payload = input
		if ids != nil {
			inv.ID = ids[i]
		}
		row, err := store.EnqueueInvocation(ctx, inv)
		if err != nil {
			return rows, err
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func functionMapEnqueueProblem(err error) *api.Problem {
	var depth *state.InvocationDepthError
	var backlog *state.InvocationBacklogBytesError
	switch {
	case errors.As(err, &depth):
		return api.ErrPlanAsyncBacklog(depth.Limit, depth.Observed)
	case errors.As(err, &backlog):
		return api.ErrPlanQueueBacklogBytes(backlog.Limit, backlog.Observed)
	case errors.Is(err, state.ErrInvocationEnvironmentWorkIsolation):
		return api.NewProblem(http.StatusConflict, "invocation_environment_work_isolation_unavailable",
			"Stage work unavailable", "Work policies, queues, and completion destinations need isolated stage configuration.")
	case errors.Is(err, state.ErrInvalidArgument), errors.Is(err, state.ErrNotFound), errors.Is(err, state.ErrConflict):
		return api.NewProblem(http.StatusConflict, api.CodeValidation, "Function version unavailable",
			"the function has no live release in this environment")
	}
	return api.ErrCapacity("enqueue function map")
}

func serveFunctionResults(w http.ResponseWriter, r *http.Request, store state.SentInvocationReader, caller string) {
	body, problem := readFunctionMapBody(r, 64*api.FunctionMapResultsMaxIDs)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	var req api.FunctionResultsRequest
	if err := json.Unmarshal(body, &req); err != nil || len(req.InvocationIDs) == 0 || len(req.InvocationIDs) > api.FunctionMapResultsMaxIDs {
		api.WriteProblem(w, api.ErrValidation(`body must be JSON {"invocation_ids": [...]} with 1 to `+strconv.Itoa(api.FunctionMapResultsMaxIDs)+" ids"))
		return
	}
	wait, problem := functionInvocationWait(r)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	done, missing, err := waitForSentInvocations(r.Context(), store, caller, req.InvocationIDs, wait)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("invocations unavailable"))
		return
	}
	out := api.FunctionResultsResponse{Results: []api.FunctionInvocationStatus{}, Missing: missing}
	if len(done) > 0 {
		rows, err := store.SentInvocationResults(r.Context(), caller, done)
		if err != nil {
			api.WriteProblem(w, api.ErrCapacity("invocations unavailable"))
			return
		}
		for _, inv := range rows {
			// A replay may have reopened the row since its state was read.
			if invocationTerminal(inv.State) {
				out.Results = append(out.Results, functionInvocationStatus(inv))
			}
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

// functionResultsPoll is how often a wait over count ids reads them again. A
// long list reads less often, so a waiting map costs about 1,000 rows a second
// whatever its length.
func functionResultsPoll(count int) time.Duration {
	return functionInvocationPoll * time.Duration(min(max(1, count/250), 4))
}

// waitForSentInvocations returns once at least one id is finished or missing,
// or when wait has passed. After the first one it reads once more, so inputs
// that finish together share an answer instead of costing the caller a
// request each. The finished ids are cut to what one answer carries; it always
// carries at least one.
func waitForSentInvocations(ctx context.Context, store state.SentInvocationReader, caller string, ids []string, wait time.Duration) ([]string, []string, error) {
	deadline := time.Now().Add(wait)
	for found := false; ; {
		states, err := store.SentInvocationStates(ctx, caller, ids)
		if err != nil {
			return nil, nil, err
		}
		done, missing := settledInvocations(states, ids)
		if found || len(done)+len(missing) == len(ids) || !time.Now().Before(deadline) {
			return done, missing, nil
		}
		found = len(done)+len(missing) > 0
		select {
		case <-ctx.Done():
			return nil, nil, nil
		case <-time.After(functionResultsPoll(len(ids))):
		}
	}
}

func settledInvocations(states []state.SentInvocationState, ids []string) (done, missing []string) {
	known := make(map[string]bool, len(states))
	var size int64
	for _, st := range states {
		known[st.ID] = true
		if !invocationTerminal(st.State) {
			continue
		}
		if size += st.ResultBytes; len(done) > 0 && size > api.FunctionMapResultsMaxBytes {
			size -= st.ResultBytes
			continue
		}
		done = append(done, st.ID)
	}
	for _, id := range ids {
		if !known[id] {
			missing = append(missing, id)
		}
	}
	return done, missing
}
