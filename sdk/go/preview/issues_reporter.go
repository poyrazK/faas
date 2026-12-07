package preview

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	faas "github.com/gregale-dev/gregale-go"
)

const (
	issueReporterDefaultQueue = 100
	issueReporterMaxQueue     = 1000
	issueReporterMaxFrames    = 32
	issueReporterFrameBytes   = 512
	issueReporterTypeBytes    = 256
	issueReporterMessageBytes = 2048
	issueReporterStackBytes   = 16 << 10
	issueReporterMaxPayload   = 64 << 10
)

// IssueContext contains the bounded correlation fields accepted by the issue
// ingestion endpoint. It deliberately has no arbitrary tags or customer
// identity fields. Operational tags use a fixed allowlist.
type IssueContext struct {
	Breadcrumbs         []faas.IssueBreadcrumb
	BreadcrumbsDropped  int
	Tags                map[string]string
	TraceID             string
	SpanID              string
	RequestID           string
	InvocationID        string
	Route               string
	SourceKind          string
	HTTPStatus          int
	FingerprintOverride string
	// ErrorCode is a stable application code used by failure-site-v1 grouping.
	ErrorCode string
}

// IssueReporterOptions configures a deployment-bound issue reporter. Token,
// or GREGALE_ISSUE_TOKEN when it is empty, is a g_issue_ token for reporters
// outside Gregale, never an account API key. Without either, a reporter inside
// a Gregale VM authenticates with the instance's gregale:issues workload token
// (ADR-20261206120000), which names the running deployment and needs no rotation.
type IssueReporterOptions struct {
	BaseURL string
	App     string
	Token   string
	// IdentityEndpoint defaults to FAAS_WORKLOAD_IDENTITY_ENDPOINT.
	IdentityEndpoint string
	MaxQueue         int
	Timeout          time.Duration
	RetryDelay       time.Duration
	HTTPClient       *http.Client
	// GroupingStrategy is empty/legacy by default, or "failure-site-v1"/"cause-chain-v1".
	// Opting in creates version 2 or 3 groups without migrating existing history.
	GroupingStrategy      string
	SymbolicationStrategy string
}

// IssueReporterStats reports the current in-memory queue and settled delivery
// outcomes. The queue is best-effort and is lost if the process crashes.
type IssueReporterStats struct {
	Queued   int
	Accepted int64
	Dropped  int64
}

// ErrIssueReporterStopped indicates that Flush was called after the reporter's
// delivery worker stopped with events still queued.
var ErrIssueReporterStopped = errors.New("gregale issue reporter stopped with events queued")

// ErrIssueReporterDropped indicates that the reporter discarded at least one
// event, including a local overflow or a permanent server rejection.
var ErrIssueReporterDropped = errors.New("gregale issue reporter dropped events")

type issueReport struct {
	body []byte
	// refreshedToken records one retry with a fresh workload token after 401.
	refreshedToken bool
}

type issueDelivery int

const (
	issueDeliveryRetry issueDelivery = iota
	issueDeliveryAccepted
	issueDeliveryDropped
)

// IssueReporter sends bounded exception evidence to Gregale independently of
// trace sampling. Capture methods never return application errors; an empty
// event ID means the event was not queued.
type IssueReporter struct {
	endpoint              string
	token                 string
	workloadTokens        *issueWorkloadTokens
	client                *http.Client
	timeout               time.Duration
	retryDelay            time.Duration
	retryAfter            time.Duration // owned by the delivery worker
	maxQueue              int
	groupingStrategy      string
	symbolicationStrategy string

	ctx        context.Context
	cancel     context.CancelFunc
	workerDone chan struct{}

	mu       sync.Mutex
	queue    []*issueReport
	changed  chan struct{}
	closing  bool
	accepted int64
	dropped  int64
}

// NewIssueReporter creates a reporter for one Gregale app. Delivery uses a
// bounded in-memory queue, retries network errors/429/5xx with the same event
// payload, and rejects redirects so the ingest token is never forwarded to a
// different host.
func NewIssueReporter(options IssueReporterOptions) (*IssueReporter, error) {
	base, err := url.Parse(options.BaseURL)
	if err != nil || base == nil || (base.Scheme != "https" && base.Scheme != "http") || base.Host == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" || (base.Path != "" && base.Path != "/") {
		return nil, errors.New("issue base URL must be an HTTP(S) origin without credentials")
	}
	if strings.TrimSpace(options.App) == "" {
		return nil, errors.New("issue app slug is required")
	}
	if options.Token == "" {
		options.Token = os.Getenv("GREGALE_ISSUE_TOKEN")
	}
	if options.Token != "" && !strings.HasPrefix(options.Token, "g_issue_") {
		return nil, errors.New("a Gregale issue ingest token is required")
	}
	switch options.GroupingStrategy {
	case "", "legacy", "failure-site-v1", "cause-chain-v1":
	default:
		return nil, errors.New("invalid issue grouping strategy")
	}

	if options.SymbolicationStrategy != "" && (options.SymbolicationStrategy != "deployment-source-maps-v1" || (options.GroupingStrategy != "failure-site-v1" && options.GroupingStrategy != "cause-chain-v1")) {
		return nil, errors.New("server symbolication requires failure-site-v1 or cause-chain-v1")
	}
	maxQueue := options.MaxQueue
	if maxQueue == 0 {
		maxQueue = issueReporterDefaultQueue
	}
	if maxQueue < 1 {
		maxQueue = 1
	}
	if maxQueue > issueReporterMaxQueue {
		maxQueue = issueReporterMaxQueue
	}
	timeout := options.Timeout
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	if timeout < 100*time.Millisecond {
		timeout = 100 * time.Millisecond
	}
	if timeout > 10*time.Second {
		timeout = 10 * time.Second
	}
	retryDelay := options.RetryDelay
	if retryDelay <= 0 {
		retryDelay = time.Second
	}
	if retryDelay < 10*time.Millisecond {
		retryDelay = 10 * time.Millisecond
	}
	if retryDelay > 30*time.Second {
		retryDelay = 30 * time.Second
	}

	client := options.HTTPClient
	if client == nil {
		client = &http.Client{}
	}
	// Copy the client so the reporter does not mutate caller-owned transport
	// configuration. Ingest requests must not follow redirects with a bearer
	// credential, regardless of the caller's general redirect policy.
	clientCopy := *client
	clientCopy.Jar = nil
	clientCopy.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	var workloadTokens *issueWorkloadTokens
	if options.Token == "" {
		var err error
		if workloadTokens, err = newIssueWorkloadTokens(options.IdentityEndpoint, &clientCopy); err != nil {
			return nil, err
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	reporter := &IssueReporter{
		endpoint:              base.Scheme + "://" + base.Host + "/v1/apps/" + url.PathEscape(options.App) + "/issue-events",
		token:                 options.Token,
		workloadTokens:        workloadTokens,
		client:                &clientCopy,
		timeout:               timeout,
		retryDelay:            retryDelay,
		maxQueue:              maxQueue,
		groupingStrategy:      options.GroupingStrategy,
		symbolicationStrategy: options.SymbolicationStrategy,
		ctx:                   ctx,
		cancel:                cancel,
		workerDone:            make(chan struct{}),
		changed:               make(chan struct{}),
	}
	go reporter.run()
	return reporter, nil
}

// CaptureException queues an exception with its current goroutine stack and
// optional correlation context. Standard Go errors do not carry creation-time
// stacks, so frames identify the reporting call site. Pass at most one context.
func (r *IssueReporter) CaptureException(err error, issueContext ...IssueContext) (eventID string) {
	if err == nil || r == nil {
		return ""
	}
	defer r.recoverCapturePanic(&eventID)
	ctx := firstIssueContext(issueContext)
	return r.capture(reflect.TypeOf(err).String(), err.Error(), ctx, 4, err)
}

// CapturePanic queues a panic value. Errors keep their concrete Go type;
// other values are reported with exception_type "panic".
func (r *IssueReporter) CapturePanic(value any, issueContext ...IssueContext) (eventID string) {
	if value == nil || r == nil {
		return ""
	}
	defer r.recoverCapturePanic(&eventID)
	ctx := firstIssueContext(issueContext)
	if err, ok := value.(error); ok {
		return r.capture(reflect.TypeOf(err).String(), err.Error(), ctx, 4, err)
	}
	return r.capture("panic", fmt.Sprint(value), ctx, 4)
}

// RecoverAndRepanic can be used directly in a defer. It captures the panic
// best-effort and then re-panics with the original value, preserving normal
// Go panic behavior.
//
//	defer issues.RecoverAndRepanic(faas.IssueContext{RequestID: requestID})
func (r *IssueReporter) RecoverAndRepanic(issueContext ...IssueContext) {
	value := recover()
	if value == nil {
		return
	}
	func() {
		defer func() { _ = recover() }()
		if r == nil {
			return
		}
		ctx := firstIssueContext(issueContext)
		if err, ok := value.(error); ok {
			r.capture(reflect.TypeOf(err).String(), err.Error(), ctx, 5, err)
		} else {
			r.capture("panic", fmt.Sprint(value), ctx, 5)
		}
	}()
	panic(value)
}

// Flush waits until all queued events settle. It reports ErrIssueReporterDropped
// if any event has been dropped during this reporter's lifetime, and ctx.Err
// when delivery cannot settle before ctx ends.
func (r *IssueReporter) Flush(ctx context.Context) error {
	if r == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	for {
		r.mu.Lock()
		if len(r.queue) == 0 {
			dropped := r.dropped
			r.mu.Unlock()
			if dropped != 0 {
				return ErrIssueReporterDropped
			}
			return nil
		}
		changed := r.changed
		r.mu.Unlock()

		select {
		case <-changed:
		case <-r.workerDone:
			return ErrIssueReporterStopped
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// Close stops accepting events, flushes the queue, and shuts down the worker.
// A deadline or cancellation stops retries; inspect Stats to see any events
// left queued or dropped. Repeated calls are safe.
func (r *IssueReporter) Close(ctx context.Context) error {
	if r == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	r.mu.Lock()
	r.closing = true
	r.signalLocked()
	r.mu.Unlock()

	err := r.Flush(ctx)
	r.cancel()
	if err == nil {
		<-r.workerDone
		return nil
	}
	select {
	case <-r.workerDone:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Stats returns a concurrency-safe snapshot of reporter delivery counters.
func (r *IssueReporter) Stats() IssueReporterStats {
	if r == nil {
		return IssueReporterStats{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return IssueReporterStats{Queued: len(r.queue), Accepted: r.accepted, Dropped: r.dropped}
}

func firstIssueContext(contexts []IssueContext) IssueContext {
	if len(contexts) == 0 {
		return IssueContext{}
	}
	return contexts[0]
}

func (r *IssueReporter) capture(exceptionType, message string, ctx IssueContext, stackSkip int, original ...error) (eventID string) {
	defer func() {
		if recover() != nil {
			r.recordDrop()
			eventID = ""
		}
	}()

	r.mu.Lock()
	if r.closing || len(r.queue) >= r.maxQueue {
		r.dropped++
		r.mu.Unlock()
		return ""
	}
	r.mu.Unlock()

	sourceKind := ctx.SourceKind
	if sourceKind == "" {
		sourceKind = "exception"
	}
	if sourceKind != "exception" && sourceKind != "worker" {
		r.recordDrop()
		return ""
	}
	id, err := issueEventID()
	if err != nil {
		r.recordDrop()
		return ""
	}
	frames, stack := issueStack(stackSkip)
	status := ctx.HTTPStatus
	if status < 400 || status > 599 {
		status = 0
	}
	event := faas.IssueEvent{
		EventID:             id,
		OccurredAt:          time.Now().UTC(),
		ExceptionType:       boundedIssueString(exceptionType, issueReporterTypeBytes),
		Message:             boundedIssueString(message, issueReporterMessageBytes),
		StackTrace:          boundedIssueString(stack, issueReporterStackBytes),
		Frames:              frames,
		FingerprintOverride: boundedIssueString(ctx.FingerprintOverride, issueReporterTypeBytes),
		ErrorCode:           boundedIssueString(ctx.ErrorCode, issueReporterTypeBytes),
		TraceID:             validIssueCorrelationID(ctx.TraceID, 32),
		SpanID:              validIssueCorrelationID(ctx.SpanID, 16),
		RequestID:           boundedIssueString(ctx.RequestID, issueReporterTypeBytes),
		InvocationID:        validIssueInvocationID(ctx.InvocationID),
		Route:               boundedIssueString(ctx.Route, issueReporterTypeBytes),
		HTTPStatus:          status,
		SourceKind:          sourceKind,
	}
	event.SymbolicationStrategy = r.symbolicationStrategy
	event.Breadcrumbs, event.BreadcrumbsDropped, event.Tags = boundedIssueContext(ctx, event.OccurredAt)
	if r.groupingStrategy == "failure-site-v1" || r.groupingStrategy == "cause-chain-v1" {
		event.GroupingStrategy = r.groupingStrategy
		event.FrameOrder = "newest-first"
	}
	if r.groupingStrategy == "cause-chain-v1" && len(original) > 0 {
		event.Causes, event.CausesIncomplete = issueErrorCauses(original[0])
	}
	body, err := marshalBoundedIssueEvent(event)
	if err != nil {
		r.recordDrop()
		return ""
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closing || len(r.queue) >= r.maxQueue {
		r.dropped++
		return ""
	}
	r.queue = append(r.queue, &issueReport{body: body})
	r.signalLocked()
	return id
}

func validIssueCorrelationID(value string, length int) string {
	value = strings.ToLower(value)
	if len(value) != length || strings.Trim(value, "0") == "" {
		return ""
	}
	if _, err := hex.DecodeString(value); err != nil {
		return ""
	}
	return value
}

func validIssueInvocationID(value string) string {
	original := strings.ToLower(value)
	if len(value) == 36 {
		if value[8] != '-' || value[13] != '-' || value[18] != '-' || value[23] != '-' {
			return ""
		}
		value = strings.ReplaceAll(value, "-", "")
	}
	if validIssueCorrelationID(value, 32) == "" {
		return ""
	}
	return original
}

// Keep grouping evidence independent of optional context before making room
// for breadcrumbs and tags within the ingress limit.
func marshalBoundedIssueEvent(event faas.IssueEvent) ([]byte, error) {
	occurredAt := event.OccurredAt
	// RFC3339Nano omits trailing zeroes. Use a fixed-width timestamp while
	// trimming so the capture instant cannot alter the grouping evidence.
	event.OccurredAt = time.Date(2000, 1, 1, 0, 0, 0, 123456789, time.UTC)
	optionalBreadcrumbs, optionalDropped, optionalTags := event.Breadcrumbs, event.BreadcrumbsDropped, event.Tags
	request, trace, span, invocation := event.RequestID, event.TraceID, event.SpanID, event.InvocationID
	route, status := event.Route, event.HTTPStatus
	event.Breadcrumbs, event.BreadcrumbsDropped, event.Tags = nil, 0, nil
	event.RequestID, event.TraceID, event.SpanID, event.InvocationID = "", "", "", ""
	event.Route, event.HTTPStatus = "", 0
	body, err := json.Marshal(event)
	for err == nil && len(body) > issueReporterMaxPayload-4096 && len(event.Causes) > 0 {
		event.Causes = event.Causes[:len(event.Causes)-1]
		event.CausesIncomplete = true
		body, err = json.Marshal(event)
	}
	if err == nil && len(body) > issueReporterMaxPayload-4096 {
		event.StackTrace = ""
		body, err = json.Marshal(event)
	}
	for err == nil && len(body) > issueReporterMaxPayload-4096 && len(event.Frames) > 1 {
		event.Frames = event.Frames[:len(event.Frames)-1]
		body, err = json.Marshal(event)
	}
	if err != nil || len(body) > issueReporterMaxPayload-4096 {
		return nil, errors.New("issue grouping evidence exceeds payload limit")
	}
	event.OccurredAt = occurredAt
	event.Breadcrumbs, event.BreadcrumbsDropped, event.Tags = optionalBreadcrumbs, optionalDropped, optionalTags
	event.RequestID, event.TraceID, event.SpanID, event.InvocationID = request, trace, span, invocation
	event.Route, event.HTTPStatus = route, status
	body, err = json.Marshal(event)
	for err == nil && len(body) > issueReporterMaxPayload && len(event.Breadcrumbs) > 0 {
		event.Breadcrumbs = event.Breadcrumbs[1:]
		if event.BreadcrumbsDropped < 2147483647 {
			event.BreadcrumbsDropped++
		}
		body, err = json.Marshal(event)
	}
	if err == nil && len(body) > issueReporterMaxPayload {
		event.Tags = nil
		body, err = json.Marshal(event)
	}
	if err != nil || len(body) > issueReporterMaxPayload {
		return nil, errors.New("issue event exceeds payload limit")
	}
	return body, nil
}

func (r *IssueReporter) recoverCapturePanic(eventID *string) {
	if recover() != nil {
		r.recordDrop()
		*eventID = ""
	}
}

func (r *IssueReporter) run() {
	defer close(r.workerDone)
	for {
		r.mu.Lock()
		if len(r.queue) == 0 {
			if r.closing {
				r.mu.Unlock()
				return
			}
			changed := r.changed
			r.mu.Unlock()
			select {
			case <-changed:
			case <-r.ctx.Done():
				return
			}
			continue
		}
		item := r.queue[0]
		r.mu.Unlock()

		r.retryAfter = 0
		outcome := r.deliver(item)
		if outcome == issueDeliveryRetry {
			delay := max(r.retryDelay, r.retryAfter)
			timer := time.NewTimer(delay)
			select {
			case <-timer.C:
			case <-r.ctx.Done():
				timer.Stop()
				return
			}
			continue
		}

		r.mu.Lock()
		if len(r.queue) > 0 && r.queue[0] == item {
			r.queue = r.queue[1:]
			if outcome == issueDeliveryAccepted {
				r.accepted++
			} else {
				r.dropped++
			}
			r.signalLocked()
		}
		r.mu.Unlock()
	}
}

func (r *IssueReporter) deliver(item *issueReport) (outcome issueDelivery) {
	defer func() {
		if recover() != nil {
			// A caller-supplied RoundTripper is outside the reporter's control.
			// Keep its panic from taking down the application's process.
			outcome = issueDeliveryDropped
		}
	}()
	ctx, cancel := context.WithTimeout(r.ctx, r.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.endpoint, bytes.NewReader(item.body))
	if err != nil {
		return issueDeliveryDropped
	}
	req.Header.Set("Content-Type", "application/json")
	token := r.token
	if r.workloadTokens != nil {
		if token, err = r.workloadTokens.get(ctx); err != nil {
			return issueDeliveryRetry
		}
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := r.client.Do(req)
	if err != nil {
		return issueDeliveryRetry
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 16<<10))
	_ = resp.Body.Close()
	if resp.StatusCode == http.StatusAccepted {
		return issueDeliveryAccepted
	}
	if resp.StatusCode == http.StatusUnauthorized && r.workloadTokens != nil && !item.refreshedToken {
		// A workload token can lapse between fetch and use: retry the event
		// once with a fresh token before treating the refusal as final.
		r.workloadTokens.invalidate()
		item.refreshedToken = true
		return issueDeliveryRetry
	}
	if resp.StatusCode == http.StatusTooManyRequests || (resp.StatusCode == http.StatusServiceUnavailable && resp.Header.Get("Retry-After") != "") {
		r.retryAfter = issueRetryAfter(resp.Header.Get("Retry-After"), time.Now())
		return issueDeliveryRetry
	}
	if resp.StatusCode >= 500 {
		return issueDeliveryRetry
	}
	return issueDeliveryDropped
}

func issueRetryAfter(value string, now time.Time) time.Duration {
	delay := time.Minute
	if seconds, err := strconv.ParseUint(strings.TrimSpace(value), 10, 32); err == nil {
		delay = time.Duration(seconds) * time.Second
	} else if date, err := http.ParseTime(value); err == nil {
		delay = date.Sub(now)
	}
	return min(24*time.Hour, max(time.Second, delay))
}

func (r *IssueReporter) signalLocked() {
	close(r.changed)
	r.changed = make(chan struct{})
}

func (r *IssueReporter) recordDrop() {
	r.mu.Lock()
	r.dropped++
	r.mu.Unlock()
}

func issueEventID() (string, error) {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", err
	}
	value[6] = (value[6] & 0x0f) | 0x40
	value[8] = (value[8] & 0x3f) | 0x80
	encoded := hex.EncodeToString(value[:])
	return encoded[:8] + "-" + encoded[8:12] + "-" + encoded[12:16] + "-" + encoded[16:20] + "-" + encoded[20:], nil
}

func issueStack(skip int) ([]faas.IssueFrame, string) {
	var pcs [64]uintptr
	// skip counts runtime.Callers itself as frame zero. The capture methods
	// supply a value that begins with their application caller.
	n := runtime.Callers(skip, pcs[:])
	frames := make([]faas.IssueFrame, 0, issueReporterMaxFrames)
	var stack strings.Builder
	iterator := runtime.CallersFrames(pcs[:n])
	for len(frames) < issueReporterMaxFrames {
		frame, more := iterator.Next()
		if frame.Function != "" && frame.File != "" {
			file := boundedIssueString(filepath.ToSlash(frame.File), issueReporterFrameBytes)
			function := boundedIssueString(frame.Function, issueReporterFrameBytes)
			inApp := !strings.HasPrefix(file, filepath.ToSlash(runtime.GOROOT())+"/")
			frames = append(frames, faas.IssueFrame{File: file, Function: function, Line: frame.Line, InApp: inApp})
			if stack.Len() > 0 {
				stack.WriteByte('\n')
			}
			stack.WriteString(function)
			stack.WriteString("\n\t")
			stack.WriteString(file)
			stack.WriteByte(':')
			stack.WriteString(fmt.Sprint(frame.Line))
		}
		if !more {
			break
		}
	}
	return frames, stack.String()
}

func boundedIssueString(value string, limit int) string {
	if limit <= 0 || len(value) <= limit {
		return value
	}
	value = value[:limit]
	for !utf8.ValidString(value) {
		value = value[:len(value)-1]
	}
	return value
}

// Standard errors have no throw-site frames. Bound traversal even for non-comparable errors.
func issueErrorCauses(err error) (causes []faas.IssueCause, incomplete bool) {
	defer func() {
		if recover() != nil {
			incomplete = true
		}
	}()
	seen := make(map[error]bool)
	for err != nil {
		if reflect.TypeOf(err).Comparable() {
			if seen[err] {
				return causes, true
			}
			seen[err] = true
		}
		if _, multi := err.(interface{ Unwrap() []error }); multi {
			return causes, true
		}
		next := errors.Unwrap(err)
		if next == nil {
			return causes, false
		}
		if len(causes) == 8 {
			return causes, true
		}
		if reflect.TypeOf(next).Comparable() && seen[next] {
			return causes, true
		}
		causes = append(causes, faas.IssueCause{ExceptionType: boundedIssueString(reflect.TypeOf(next).String(), issueReporterTypeBytes), Message: boundedIssueString(next.Error(), issueReporterMessageBytes)})
		err = next
	}
	return causes, false
}
