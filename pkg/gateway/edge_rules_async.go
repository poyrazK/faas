package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/hostidentity"
	"github.com/onebox-faas/faas/pkg/safetext"
	"github.com/onebox-faas/faas/pkg/state"
)

// EdgeRuleAsyncResolved is the compiled kind=async matcher payload. Explicit
// retry and maximum-age controls override the invocation defaults; omitted
// controls preserve the existing behavior.
type EdgeRuleAsyncResolved struct {
	EdgeRuleCondition
	ID               string
	AccountID        string
	AppID            string
	OnSuccessWebhook string
	OnFailureWebhook string
	RetryPolicy      *api.RetryPolicyDTO
	MaxAgeSeconds    int
	Priority         int
	PathGlob         string
	Methods          map[string]bool
	MatchHeaders     map[string]string
}

// PickFirstAsyncMatch returns the first priority-ordered async rule matching
// the public request path and method.
func PickFirstAsyncMatch(rules []EdgeRuleAsyncResolved, requestPath, method string, requestHeaders ...http.Header) *EdgeRuleAsyncResolved {
	for i := range rules {
		rule := &rules[i]
		if len(requestHeaders) > 0 && !RequestHeaderConditionsMatch(rule.MatchHeaders, requestHeaders[0]) {
			continue
		}
		if rule.Methods != nil && !rule.Methods[method] {
			continue
		}
		if rule.PathGlob != "" {
			ok, _ := pathGlobMatch(rule.PathGlob, requestPath)
			if !ok {
				continue
			}
		}
		return rule
	}
	return nil
}

// AsyncEdgeRuleMatcher is optional so existing test and extension matchers do
// not have to grow when the async rule kind is not enabled.
type AsyncEdgeRuleMatcher interface {
	MatchAsync(ctx context.Context, host, path, method string) *EdgeRuleAsyncResolved
}

// AsyncRouteRequest is the durable work envelope emitted by the public edge.
// Headers has already had credentials, hop-by-hop, and platform-owned fields
// removed before it crosses this interface.
type AsyncRouteRequest struct {
	PlatformTenantID string
	AppID            string
	AccountID        string
	// Scope is selected by host routing, never by a customer header.
	Scope            string
	OnSuccessWebhook string
	OnFailureWebhook string
	RetryPolicy      *api.RetryPolicyDTO
	DeadlineAt       *time.Time
	Method           string
	Path             string
	Payload          json.RawMessage
	Headers          map[string]string
	IdempotencyKey   string
	// EdgeJWT is the caller a kind=jwt rule verified (ADR-091 amendment
	// 2026-11-04, round 11); zero when no rule did.
	EdgeJWT EdgeJWTIdentity
	// SentByAppID and OnCompleteAppID record a function send()
	// (ADR-20261112160000); empty for every other producer.
	SentByAppID     string
	OnCompleteAppID string
	// MaxPending and MaxBacklogBytes are the target plan's queue caps
	// (MaxQueueDepth per app, MaxQueueBacklogBytesPerAccount), counted
	// without the app lock (ADR-20261022105723 amendment 2026-11-13).
	MaxPending      int
	MaxBacklogBytes int64
	// BeforeStore is called with the invocation's ID before it is stored, and
	// its error stops the request. It needs an IdempotencyKey, which the ID is
	// made from.
	BeforeStore func(ctx context.Context, invocationID string) error
}

type AsyncRouteAccepted struct {
	ID           string
	ReleaseID    string
	DeploymentID string
}

// AsyncRouteEnqueuer persists a matched request without waking the app.
type AsyncRouteEnqueuer interface {
	EnqueueAsyncRoute(context.Context, AsyncRouteRequest) (AsyncRouteAccepted, error)
}

func (h *Handler) matchAsyncRoute(r *http.Request, sidecarName string) *EdgeRuleAsyncResolved {
	if h.edgeRules == nil || sidecarName != "" || isSyntheticInvocation(r.Context()) || isUpgradeRequest(r) {
		return nil
	}
	matcher, ok := h.edgeRules.(AsyncEdgeRuleMatcher)
	if !ok {
		return nil
	}
	return matcher.MatchAsync(r.Context(), hostname(r.Host), r.URL.Path, r.Method)
}

func (h *Handler) applyEdgeRuleCacheUnlessAsync(w http.ResponseWriter, r *http.Request, app App, rec *statusRecorder, asyncRule *EdgeRuleAsyncResolved, deploymentSmoke bool) (bool, *EdgeRuleCacheResolved) {
	// Reuse the established challenge verdict so a slow policy evaluation or
	// challenge expiry cannot send a candidate probe through customer caches.
	// A marketplace buyer pays for the app's answer, not for a stored one, and
	// its answer is not kept for others.
	if asyncRule != nil || deploymentSmoke || marketCallFrom(r.Context()) != nil {
		return false, nil
	}
	return h.applyEdgeRuleCache(w, r, app, rec)
}

// applyEdgeRuleAsync persists the admitted request and writes the 202 response.
// It runs after authentication and both account/app rate limits, but before
// burst admission or wake, so accepted work never needs a resident VM.
func (h *Handler) applyEdgeRuleAsync(w http.ResponseWriter, r *http.Request, app App, rule *EdgeRuleAsyncResolved) bool {
	if rule == nil {
		return false
	}
	limits, ok := api.LimitsFor(app.Plan)
	if !ok || !limits.AsyncInvokeAllowed {
		api.WriteProblem(w, api.ErrPlanFeatureGated("async_route", app.Plan))
		h.observeAsyncRule(rule, "blocked", "error")
		return true
	}
	if !app.RequestInvocationsEnabled {
		api.WriteProblem(w, api.NewProblem(
			http.StatusUnprocessableEntity,
			api.CodeValidation,
			"Invocation is incompatible with this workload",
			"this app has no request invocation listener; use a queue binding for workers or the jobs API for run-to-completion work.",
		))
		h.observeAsyncRule(rule, "blocked", "error")
		return true
	}
	if h.asyncRoutes == nil {
		api.WriteProblem(w, api.ErrCapacity("async route enqueue is unavailable"))
		h.observeAsyncRule(rule, "failed", "error")
		return true
	}

	var retryPolicy *api.RetryPolicyDTO
	if rule.RetryPolicy != nil {
		policy := *rule.RetryPolicy
		policy.MaxAttempts = api.EffectiveRetryMaxAttempts(policy.MaxAttempts, limits.MaxQueueAttempts)
		retryPolicy = &policy
	}
	payload, problem := readAsyncRoutePayload(r, int64(limits.MaxSourceBytesPerInvocation))
	if problem != nil {
		api.WriteProblem(w, problem)
		h.observeAsyncRule(rule, "blocked", "error")
		return true
	}
	deadlineAt := asyncRouteDeadlineAt(time.Now().UTC(), rule.MaxAgeSeconds, limits.MaxAsyncInvocationDeadlineSeconds)
	// The stored request keeps no Authorization header, so the caller a jwt
	// rule verified travels with the invocation instead.
	edgeJWT, _ := EdgeJWTIdentityFrom(r.Context())
	accepted, err := h.asyncRoutes.EnqueueAsyncRoute(r.Context(), AsyncRouteRequest{
		EdgeJWT:          edgeJWT,
		AppID:            app.ID,
		AccountID:        app.AccountID,
		Scope:            app.Scope,
		PlatformTenantID: authenticatedFrom(r.Context()).PlatformTenantID,
		OnSuccessWebhook: rule.OnSuccessWebhook,
		OnFailureWebhook: rule.OnFailureWebhook,
		RetryPolicy:      retryPolicy,
		DeadlineAt:       deadlineAt,
		Method:           r.Method,
		Path:             r.URL.RequestURI(),
		Payload:          payload,
		Headers:          marketJobHeaders(r, asyncRouteHeaders(r.Header)),
		IdempotencyKey:   marketJobKey(r),
		BeforeStore:      h.attachMarketJob(r, deadlineAt),
		MaxPending:       limits.MaxQueueDepth,
		MaxBacklogBytes:  limits.MaxQueueBacklogBytesPerAccount,
	})
	var depth *state.InvocationDepthError
	if errors.As(err, &depth) {
		api.WriteProblem(w, api.ErrPlanAsyncBacklog(depth.Limit, depth.Observed))
		h.observeAsyncRule(rule, "blocked", "error")
		return true
	}
	var backlog *state.InvocationBacklogBytesError
	if errors.As(err, &backlog) {
		api.WriteProblem(w, api.ErrPlanQueueBacklogBytes(backlog.Limit, backlog.Observed))
		h.observeAsyncRule(rule, "blocked", "error")
		return true
	}
	if err != nil {
		if errors.Is(err, ErrAsyncRouteIdempotencyConflict) {
			api.WriteProblem(w, api.NewProblem(http.StatusConflict, "idempotency_conflict", "Idempotency key conflict", "the key was already accepted for a different request"))
			h.observeAsyncRule(rule, "blocked", "error")
			return true
		}
		if errors.Is(err, state.ErrInvocationEnvironmentWorkIsolation) {
			api.WriteProblem(w, api.NewProblem(http.StatusConflict, "invocation_environment_work_isolation_unavailable",
				"Stage work unavailable", "Work policies, queues, and completion destinations need isolated stage configuration."))
			h.observeAsyncRule(rule, "blocked", "error")
			return true
		}
		status := http.StatusServiceUnavailable
		switch {
		case errors.Is(err, state.ErrPlatformTenantSuspended):
			api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Platform tenant suspended", "resume this customer before accepting new work"))
			h.observeAsyncRule(rule, "blocked", "error")
			return true
		case errors.Is(err, state.ErrInvalidArgument):
			status = http.StatusBadRequest
		case errors.Is(err, state.ErrNotFound):
			status = http.StatusGone
		case errors.Is(err, state.ErrConflict):
			status = http.StatusConflict
		}
		if status != http.StatusServiceUnavailable {
			api.WriteProblem(w, api.NewProblem(status, api.CodeValidation, "Async route version unavailable", "the requested revision or release is invalid, expired, or conflicts with this app"))
			h.observeAsyncRule(rule, "blocked", "error")
			return true
		}
	}
	if err != nil || accepted.ID == "" {
		api.WriteProblem(w, api.ErrCapacity("enqueue async route"))
		h.observeAsyncRule(rule, "failed", "error")
		return true
	}

	if call := marketCallFrom(r.Context()); call != nil {
		h.acceptMarketJob(w, r, call, accepted.ID)
		h.observeAsyncRule(rule, "match", "success")
		return true
	}

	statusPath := "/v1/invocations/" + accepted.ID
	if authenticatedFrom(r.Context()).PlatformTenantID != "" {
		statusPath = "/v1/platform-tenant-self/invocations/" + accepted.ID
	}
	statusURL := asyncRouteStatusURL(hostidentity.Configured().Platform, statusPath)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set(api.InvocationIDHeader, accepted.ID)
	if accepted.ReleaseID != "" {
		w.Header().Set(api.ReleaseHeader, accepted.ReleaseID)
	}
	if accepted.DeploymentID != "" {
		w.Header().Set(api.RevisionHeader, accepted.DeploymentID)
	}
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(api.AsyncInvokeResponse{ID: accepted.ID, StatusURL: statusURL})
	h.observeAsyncRule(rule, "match", "success")
	if h.edgeRuleAudit != nil {
		subject := rule.ID
		h.edgeRuleAudit.Emit(r.Context(), "edge_rule.async_enqueued", &subject, map[string]any{
			"rule_id": rule.ID, "app_id": app.ID, "invocation_id": accepted.ID,
		})
	}
	return true
}

func asyncRouteDeadlineAt(now time.Time, requestedAgeSeconds, planMaxAgeSeconds int) *time.Time {
	if planMaxAgeSeconds <= 0 {
		return nil
	}
	if requestedAgeSeconds <= 0 || requestedAgeSeconds > planMaxAgeSeconds {
		requestedAgeSeconds = planMaxAgeSeconds
	}
	deadline := now.UTC().Add(time.Duration(requestedAgeSeconds) * time.Second)
	return &deadline
}

func (h *Handler) observeAsyncRule(rule *EdgeRuleAsyncResolved, outcome, result string) {
	if h.metrics == nil {
		return
	}
	h.metrics.ObserveEdgeRuleMatch("async", outcome)
	h.metrics.ObserveEdgeRuleApply("async", result)
}

func readAsyncRoutePayload(r *http.Request, limit int64) (json.RawMessage, *api.Problem) {
	if r.ContentLength > limit {
		return nil, api.ErrPlanSourceBytes(int(limit), r.ContentLength)
	}
	if r.Body == nil || r.Body == http.NoBody || r.ContentLength == 0 {
		return json.RawMessage(`{}`), nil
	}
	reader := io.Reader(r.Body)
	var closeBody io.Closer
	if r.GetBody != nil {
		body, err := r.GetBody()
		if err != nil {
			return nil, api.ErrInternal("async route payload is unavailable")
		}
		reader = body
		closeBody = body
	}
	if closeBody != nil {
		defer func() { _ = closeBody.Close() }()
	}
	body, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return nil, api.ErrRequestBodyReadFailed()
	}
	if int64(len(body)) > limit {
		return nil, api.ErrPlanSourceBytes(int(limit), int64(len(body)))
	}
	if len(body) == 0 {
		body = []byte(`{}`)
	}
	if !json.Valid(body) {
		return nil, api.ErrValidation("async routes require a valid JSON request body")
	}
	if err := safetext.StorableJSON(body); err != nil {
		return nil, api.ErrValidation("async routes store the request body, which " + err.Error())
	}
	return append(json.RawMessage(nil), body...), nil
}

// asyncRouteHeaders keeps the request headers a deferred call replays. Spec
// §4.1.2.16: credentials are never persisted, so every header the mirror
// always strips (Authorization, Cookie, X-API-Key, ...) is dropped too.
func asyncRouteHeaders(in http.Header) map[string]string {
	out := make(map[string]string)
	dropped := make(map[string]struct{}, len(alwaysStrippedHeaders))
	for _, name := range alwaysStrippedHeaders {
		dropped[strings.ToLower(name)] = struct{}{}
	}
	for _, value := range in.Values("Connection") {
		for _, token := range strings.Split(value, ",") {
			if token = strings.ToLower(strings.TrimSpace(token)); token != "" {
				dropped[token] = struct{}{}
			}
		}
	}
	for name, values := range in {
		canonical := http.CanonicalHeaderKey(name)
		lower := strings.ToLower(canonical)
		if _, drop := dropped[lower]; drop {
			continue
		}
		if lower == "x-gregale-event-acknowledgment-token" || lower == "authorization" || lower == "cookie" || lower == "content-length" ||
			lower == "host" || api.IsReservedOperationHeader(lower) || (strings.HasPrefix(lower, "x-faas-") && !api.IsOutboundWebhookHeader(lower)) || lower == "x-gregale-dev-session-context" || strings.HasPrefix(lower, "x-gregale-dev-bridge-") || isHopByHopHeader(canonical) {
			continue
		}
		out[canonical] = strings.Join(values, ", ")
	}
	return out
}

// asyncRouteStatusURL makes an async route's status_url absolute on the
// platform API host. The 202 is served on the app's own host, where a
// relative /v1/invocations/{id} path reaches the app instead of the API
// (Hunt 32 H32-53). Without a configured platform domain it stays relative.
func asyncRouteStatusURL(platformDomain, path string) string {
	if platformDomain == "" {
		return path
	}
	return "https://api." + platformDomain + path
}
