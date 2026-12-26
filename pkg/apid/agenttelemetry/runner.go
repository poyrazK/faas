// Package agenttelemetry sends an account's finished agent runs to its own
// OpenTelemetry endpoints (ADR-20261222121500 amendment 4). apid serves the
// destinations and runs the sender.
package agenttelemetry

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/protobuf/proto"

	"github.com/onebox-faas/faas/pkg/agenttrace"
	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/webhookout"
)

const (
	// Interval is how often the runner looks for runs to send.
	Interval = 15 * time.Second
	// expireEvery is how often it drops runs past their retention.
	expireEvery = 10 * time.Minute
	// retry is the wait after a failed delivery, and slowRetry the one of a
	// destination that has failed for slowRetryAfter.
	retry          = time.Minute
	slowRetryAfter = 10 * time.Minute
	slowRetry      = 5 * time.Minute
	// lease outlives a delivery: passBudget of sending and the requests of
	// the run that was started last.
	lease          = 5 * time.Minute
	passBudget     = 2 * time.Minute
	requestTimeout = 10 * time.Second
	claimLimit     = 32
	workers        = 8
	// runsPerPass bounds one delivery; a longer queue is sent again at once.
	runsPerPass = 50
	// failuresPerPass ends a delivery: the endpoint is down, not one run bad.
	failuresPerPass = 3
	eventsPage      = 1000
	responseMax     = 64 << 10
)

// SenderStore is what the runner needs; *agentstore.Store implements it.
type SenderStore interface {
	ExpireTraceExports(ctx context.Context, before time.Time) error
	ClaimTraceDestinations(ctx context.Context, lease time.Duration, limit int) ([]agentstore.TraceClaim, error)
	TraceExports(ctx context.Context, destinationID string, limit int) ([]string, error)
	SettleTraceDestination(ctx context.Context, c agentstore.TraceClaim, in agentstore.TraceSettle) (bool, error)
	RunEvents(ctx context.Context, accountID, runID string, after int64, limit int) (agentstore.RunEvents, error)
	RunContents(ctx context.Context, accountID, runID string, maxSeq int64) (map[int64]agentstore.RunEventContent, error)
}

// OpenSecret opens a value of one of an account's secret groups, for one
// destination. A value that cannot be used is a *SecretRefused.
type OpenSecret func(ctx context.Context, accountID, group, key, destinationID string) ([]byte, error)

// SecretRefused is a credential that is missing or cannot be sent.
type SecretRefused struct{ Reason string }

func (e *SecretRefused) Error() string { return e.Reason }

// Runner delivers finished runs.
type Runner struct {
	Store SenderStore
	// Run reads a run with its usage; agentstore.ErrNotFound: it is gone.
	Run        func(ctx context.Context, accountID, runID string) (api.AgentRun, error)
	OpenSecret OpenSecret
	Log        *slog.Logger
	// HTTPClient sends; nil uses the egress-guarded client.
	HTTPClient *http.Client

	expired time.Time
}

// Loop delivers every Interval until ctx ends.
func (r *Runner) Loop(ctx context.Context) {
	t := time.NewTicker(Interval)
	defer t.Stop()
	for {
		r.Pass(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Pass delivers to every destination that has runs to send.
func (r *Runner) Pass(ctx context.Context) {
	if time.Since(r.expired) >= expireEvery {
		r.expired = time.Now()
		if err := r.Store.ExpireTraceExports(ctx, time.Now().Add(-time.Duration(api.AgentTelemetryRetentionSec) * time.Second)); err != nil {
			r.Log.WarnContext(ctx, "agent telemetry: expire", "err", err)
		}
	}
	for ctx.Err() == nil {
		due, err := r.Store.ClaimTraceDestinations(ctx, lease, claimLimit)
		if err != nil {
			r.Log.WarnContext(ctx, "agent telemetry: claim", "err", err)
			return
		}
		r.deliverAll(ctx, due)
		if len(due) < claimLimit {
			return
		}
	}
}

func (r *Runner) deliverAll(ctx context.Context, due []agentstore.TraceClaim) {
	slots := make(chan struct{}, workers)
	var wg sync.WaitGroup
	for _, c := range due {
		slots <- struct{}{}
		wg.Add(1)
		go func() {
			defer func() { <-slots; wg.Done() }()
			settle := r.deliver(ctx, c)
			if _, err := r.Store.SettleTraceDestination(context.WithoutCancel(ctx), c, settle); err != nil {
				r.Log.WarnContext(ctx, "agent telemetry: settle", "err", err, "destination", c.ID)
			}
		}()
	}
	wg.Wait()
}

// deliver sends a destination's waiting runs, oldest first.
func (r *Runner) deliver(ctx context.Context, c agentstore.TraceClaim) (out agentstore.TraceSettle) {
	defer func() {
		out.LastError = clip(out.LastError)
		if len(out.Later) == 0 && out.RetryAfter == 0 {
			return
		}
		out.RetryAfter = retry
		if c.FailingSince != nil && time.Since(*c.FailingSince) >= slowRetryAfter {
			out.RetryAfter = slowRetry
		}
	}()
	runs, err := r.Store.TraceExports(ctx, c.ID, runsPerPass)
	if err != nil {
		r.Log.WarnContext(ctx, "agent telemetry: runs", "err", err, "destination", c.ID)
		return agentstore.TraceSettle{LastError: "the waiting runs could not be read; Gregale retries", RetryAfter: retry}
	}
	plan := api.Plan(c.Plan)
	if !plan.Valid() || api.AgentTelemetryDestinationsMax[plan.PlanIndex()] == 0 {
		return agentstore.TraceSettle{Done: runs, Dropped: int64(len(runs)), LastError: "the account's plan does not include agent telemetry export"}
	}
	headers, err := r.headers(ctx, c)
	if err != nil {
		return agentstore.TraceSettle{LastError: err.Error(), RetryAfter: retry}
	}
	stop := time.Now().Add(passBudget)
	for _, id := range runs {
		if ctx.Err() != nil || len(out.Later) == failuresPerPass || time.Now().After(stop) {
			return out
		}
		switch sent, err := r.sendRun(ctx, c, headers, id); {
		case err == nil && sent:
			out.Done, out.Sent = append(out.Done, id), out.Sent+1
		case err == nil: // the run is gone
			out.Done = append(out.Done, id)
		case errors.As(err, new(*rejected)):
			out.Done, out.Dropped, out.LastError = append(out.Done, id), out.Dropped+1, err.Error()
		default:
			out.Later, out.LastError = append(out.Later, id), err.Error()
		}
	}
	return out
}

// headers are the request's: the destination's own and its credential.
func (r *Runner) headers(ctx context.Context, c agentstore.TraceClaim) (http.Header, error) {
	out := http.Header{}
	for k, v := range c.Headers {
		out.Set(k, v)
	}
	if c.Auth == api.AgentTelemetryAuthNone {
		return out, nil
	}
	value, err := r.OpenSecret(ctx, c.AccountID, c.SecretGroup, c.SecretKey, c.ID)
	var refused *SecretRefused
	switch {
	case errors.As(err, &refused):
		return nil, fmt.Errorf("the secret %s/%s cannot be used: %s", c.SecretGroup, c.SecretKey, refused.Reason)
	case err != nil:
		r.Log.WarnContext(ctx, "agent telemetry: open secret", "err", err, "destination", c.ID)
		return nil, errors.New("the secret could not be opened; Gregale retries")
	}
	name, header := api.AgentTelemetryCredentialHeader(c.Auth, c.AuthHeader, string(value))
	out.Set(name, header)
	return out, nil
}

// rejected is a run the endpoint will never take.
type rejected struct{ reason string }

func (e *rejected) Error() string { return e.reason }

// sendRun sends one run as a trace; false without an error: it no longer
// exists.
func (r *Runner) sendRun(ctx context.Context, c agentstore.TraceClaim, headers http.Header, id string) (bool, error) {
	run, spans, err := r.trace(ctx, c, id)
	if errors.Is(err, agentstore.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		r.Log.WarnContext(ctx, "agent telemetry: read run", "err", err, "run_id", id)
		return false, errors.New("a run could not be read; Gregale retries")
	}
	var refused int64
	for _, req := range requests(run.Agent, spans) {
		n, err := r.post(ctx, c.Endpoint, headers, req)
		if err != nil {
			return false, err
		}
		refused += n
	}
	if refused > 0 {
		return false, &rejected{reason: fmt.Sprintf("the endpoint rejected %d spans of run %s", refused, id)}
	}
	return true, nil
}

func (r *Runner) trace(ctx context.Context, c agentstore.TraceClaim, id string) (api.AgentRun, []agenttrace.Span, error) {
	run, err := r.Run(ctx, c.AccountID, id)
	if err != nil {
		return run, nil, err
	}
	var events []api.AgentRunEvent
	var after int64
	cut := false
	for {
		page, err := r.Store.RunEvents(ctx, c.AccountID, id, after, eventsPage)
		if err != nil {
			return run, nil, err
		}
		for _, e := range page.Items {
			events = append(events, api.AgentRunEvent{Seq: e.Seq, Type: e.Type, At: e.At, Data: e.Data})
			after = e.Seq
		}
		cut = page.Dropped > 0
		if len(page.Items) < eventsPage {
			break
		}
		if len(events) >= api.AgentTelemetryRunEventsMax {
			cut = true
			break
		}
	}
	contents := map[int64]agenttrace.Content{}
	if c.IncludeContent && len(events) > 0 {
		recorded, err := r.Store.RunContents(ctx, c.AccountID, id, after)
		if err != nil {
			return run, nil, err
		}
		for seq, part := range recorded {
			contents[seq] = agenttrace.Content{Input: deref(part.Input), Output: deref(part.Output)}
		}
	}
	spans := agenttrace.BuildWithContent(run, events, contents)
	if cut && len(spans) > 0 {
		spans[0].Attrs = append(spans[0].Attrs, agenttrace.Attr{Key: "gregale.agent_run.steps_truncated", Value: true})
	}
	return run, spans, nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// post sends one OTLP request and returns how many of its spans the endpoint
// rejected. A *rejected error is final; any other can be retried.
func (r *Runner) post(ctx context.Context, endpoint string, headers http.Header, msg *coltracepb.ExportTraceServiceRequest) (int64, error) {
	raw, err := proto.Marshal(msg)
	if err != nil {
		return 0, &rejected{reason: "a run could not be encoded"}
	}
	var body bytes.Buffer
	zw := gzip.NewWriter(&body)
	_, _ = zw.Write(raw)
	_ = zw.Close()
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(endpoint, "/")+"/v1/traces", &body)
	if err != nil {
		return 0, errors.New("the endpoint is not a usable URL")
	}
	req.Header = headers.Clone()
	req.Header.Set("Content-Type", "application/x-protobuf")
	req.Header.Set("Content-Encoding", "gzip")
	req.Header.Set("User-Agent", "gregale-agent-telemetry/1")
	resp, err := r.client().Do(req)
	if err != nil {
		var uerr *url.Error
		if errors.As(err, &uerr) {
			err = uerr.Err // without the URL
		}
		return 0, fmt.Errorf("the endpoint could not be reached: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	answer, _ := io.ReadAll(io.LimitReader(resp.Body, responseMax))
	switch {
	case resp.StatusCode/100 == 2:
		var out coltracepb.ExportTraceServiceResponse
		if proto.Unmarshal(answer, &out) != nil {
			return 0, nil // some endpoints answer in JSON, or with text
		}
		return max(out.GetPartialSuccess().GetRejectedSpans(), 0), nil
	case resp.StatusCode == http.StatusBadRequest, resp.StatusCode == http.StatusRequestEntityTooLarge, resp.StatusCode == http.StatusUnprocessableEntity:
		return 0, &rejected{reason: fmt.Sprintf("the endpoint answered %d; the run was dropped", resp.StatusCode)}
	case resp.StatusCode == http.StatusUnauthorized, resp.StatusCode == http.StatusForbidden:
		return 0, fmt.Errorf("the endpoint answered %d; check the secret", resp.StatusCode)
	}
	return 0, fmt.Errorf("the endpoint answered %d", resp.StatusCode)
}

// client copies the shared guarded client without redirects: a redirect
// would carry the customer's credential to another host.
func (r *Runner) client() *http.Client {
	base := r.HTTPClient
	if base == nil {
		base = webhookout.SharedHTTPClient()
	}
	c := *base
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &c
}

func clip(s string) string {
	return strings.ToValidUTF8(s[:min(len(s), api.AgentTelemetryErrorMaxBytes)], "")
}
