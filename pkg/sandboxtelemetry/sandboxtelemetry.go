// Package sandboxtelemetry sends sandbox metrics and lifecycle events to
// customers' OpenTelemetry endpoints (ADR-20261226103000 §4). meterd runs it.
package sandboxtelemetry

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	collogspb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	colmetricspb "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	"google.golang.org/protobuf/proto"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/secretbox"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/webhookout"
)

const (
	// Interval is how often a destination is sent to, and how often the
	// runner looks for due ones.
	Interval = time.Minute
	// slowRetryAfter is how long a destination fails before it is tried
	// every slowRetry instead of every Interval.
	slowRetryAfter = 10 * time.Minute
	slowRetry      = 5 * time.Minute
	// lease outlives a claimed batch: claimLimit destinations, workers at a
	// time, two requests of requestTimeout each.
	lease          = 5 * time.Minute
	claimLimit     = 40
	workers        = 8
	requestTimeout = 10 * time.Second
	// rowsPerPass bounds one delivery; a longer queue is sent again at once.
	rowsPerPass = 2000
	// responseMax bounds what is read of an answer.
	responseMax = 64 << 10
	// earlyBy keeps a destination on the minute though the ticker and the
	// delivery take time.
	earlyBy = 5 * time.Second
)

// Store is what the runner needs; *agentstore.Store implements it.
type Store interface {
	ExpireSandboxTelemetry(ctx context.Context, before time.Time) error
	ClaimSandboxTelemetryDestinations(ctx context.Context, lease time.Duration, limit int) ([]agentstore.SandboxTelemetryClaim, error)
	SandboxTelemetryRows(ctx context.Context, destinationID string, limit int) ([]agentstore.SandboxTelemetryRow, error)
	SettleSandboxTelemetryDestination(ctx context.Context, c agentstore.SandboxTelemetryClaim, in agentstore.SandboxTelemetrySettle) (bool, error)
}

// Runner delivers to due destinations.
type Runner struct {
	Store Store
	// Identities open sealed headers (the alerting domain).
	Identities func() []*agekey.Identity
	Log        *slog.Logger
	Now        func() time.Time
	// HTTPClient sends; nil uses the egress-guarded client.
	HTTPClient *http.Client
}

// Run delivers every Interval until ctx ends.
func (r *Runner) Run(ctx context.Context) {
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

// Pass drops expired rows and delivers to every due destination.
func (r *Runner) Pass(ctx context.Context) {
	if err := r.Store.ExpireSandboxTelemetry(ctx, r.now().Add(-api.SandboxTelemetryRetentionSec*time.Second)); err != nil {
		r.log().WarnContext(ctx, "sandbox telemetry: expire", "err", err)
	}
	for ctx.Err() == nil {
		due, err := r.Store.ClaimSandboxTelemetryDestinations(ctx, lease, claimLimit)
		if err != nil {
			r.log().WarnContext(ctx, "sandbox telemetry: claim", "err", err)
			return
		}
		r.deliverAll(ctx, due)
		if len(due) < claimLimit {
			return
		}
	}
}

func (r *Runner) deliverAll(ctx context.Context, due []agentstore.SandboxTelemetryClaim) {
	slots := make(chan struct{}, workers)
	var wg sync.WaitGroup
	for _, c := range due {
		slots <- struct{}{}
		wg.Add(1)
		go func() {
			defer func() { <-slots; wg.Done() }()
			settle := r.deliver(ctx, c)
			if _, err := r.Store.SettleSandboxTelemetryDestination(context.WithoutCancel(ctx), c, settle); err != nil {
				r.log().WarnContext(ctx, "sandbox telemetry: settle", "err", err, "destination", c.ID)
			}
		}()
	}
	wg.Wait()
}

// batch is what one pass read of a destination's queue.
type batch struct {
	metrics           []*agentstore.SandboxTelemetryMetric
	events            []agentstore.SandboxTelemetryRow
	metricIDs, logIDs []int64
	started           int64
	full              bool
}

func (r *Runner) deliver(ctx context.Context, c agentstore.SandboxTelemetryClaim) agentstore.SandboxTelemetrySettle {
	out := agentstore.SandboxTelemetrySettle{RetryAfter: Interval - earlyBy}
	fail := func(err error) agentstore.SandboxTelemetrySettle {
		out.Succeeded, out.LastError = false, clip(err.Error())
		if c.FailingSince != nil && r.now().Sub(*c.FailingSince) >= slowRetryAfter {
			out.RetryAfter = slowRetry
		}
		return out
	}
	rows, err := r.Store.SandboxTelemetryRows(ctx, c.ID, rowsPerPass)
	if err != nil {
		r.log().WarnContext(ctx, "sandbox telemetry: rows", "err", err, "destination", c.ID)
		return fail(errors.New("the queued telemetry could not be read; Gregale retries"))
	}
	b := split(rows, slices.Contains(c.Signals, api.SandboxTelemetryLogs))
	plan := api.Plan(c.Plan)
	if !plan.Valid() || api.SandboxTelemetryDestinationsMax[plan.PlanIndex()] == 0 {
		out.Done = append(b.metricIDs, b.logIDs...)
		return fail(errors.New("the account's plan does not include sandbox telemetry export"))
	}
	headers, err := r.headers(c)
	if err != nil {
		return fail(err)
	}
	var errs []error
	if slices.Contains(c.Signals, api.SandboxTelemetryMetrics) {
		req := metricsRequest(b.metrics, account{running: c.Running, started: c.StartedTotal + b.started, since: c.CreatedAt, now: r.now()})
		dropped, done, err := r.send(ctx, c.Endpoint, "/v1/metrics", headers, req, len(b.metricIDs), func(raw []byte) int64 {
			var resp colmetricspb.ExportMetricsServiceResponse
			if proto.Unmarshal(raw, &resp) != nil {
				return 0
			}
			return resp.GetPartialSuccess().GetRejectedDataPoints()
		})
		if done {
			out.Done = append(out.Done, b.metricIDs...)
			out.Dropped += dropped
		}
		errs = append(errs, err)
	} else {
		out.Done = append(out.Done, b.metricIDs...) // the owner turned metrics off
	}
	logsDone := true
	if len(b.events) > 0 {
		var dropped int64
		dropped, logsDone, err = r.send(ctx, c.Endpoint, "/v1/logs", headers, logsRequest(b.events), len(b.events), func(raw []byte) int64 {
			var resp collogspb.ExportLogsServiceResponse
			if proto.Unmarshal(raw, &resp) != nil {
				return 0
			}
			return resp.GetPartialSuccess().GetRejectedLogRecords()
		})
		if logsDone {
			out.Dropped += dropped
		}
		errs = append(errs, err)
	}
	if logsDone {
		// A started sandbox is counted once its event leaves the queue.
		out.Done, out.Started = append(out.Done, b.logIDs...), b.started
	}
	if err := errors.Join(errs...); err != nil {
		return fail(err)
	}
	out.Succeeded = true
	if b.full {
		out.RetryAfter = 0
	}
	return out
}

// split sorts a queue into signals. A row that does not decode leaves the
// queue unsent.
func split(rows []agentstore.SandboxTelemetryRow, logs bool) batch {
	b := batch{full: len(rows) == rowsPerPass}
	for _, row := range rows {
		switch {
		case row.Metric != nil:
			b.metrics, b.metricIDs = append(b.metrics, row.Metric), append(b.metricIDs, row.ID)
		case row.Event != nil:
			b.logIDs = append(b.logIDs, row.ID)
			if row.Event.Type == "sandbox.ready" {
				b.started++
			}
			if logs {
				b.events = append(b.events, row)
			}
		default:
			b.logIDs = append(b.logIDs, row.ID)
		}
	}
	return b
}

func (r *Runner) headers(c agentstore.SandboxTelemetryClaim) (map[string]string, error) {
	if len(c.HeadersSealed) == 0 {
		return nil, nil
	}
	ns, raw, err := secretbox.OpenBytesMulti(r.Identities(), c.HeadersSealed)
	var headers map[string]string
	if err != nil || ns != api.SandboxTelemetryNamespace(c.ID) || json.Unmarshal(raw, &headers) != nil {
		return nil, errors.New("the headers could not be opened; set them again")
	}
	return headers, nil
}

// send posts one OTLP request. done reports whether its records leave the
// queue: they were accepted, or never can be. dropped counts those that were
// not accepted, of n.
func (r *Runner) send(ctx context.Context, endpoint, path string, headers map[string]string, msg proto.Message, n int, rejected func([]byte) int64) (dropped int64, done bool, err error) {
	raw, err := proto.Marshal(msg)
	if err != nil {
		return int64(n), true, fmt.Errorf("%s: the records could not be encoded", path)
	}
	var body bytes.Buffer
	zw := gzip.NewWriter(&body)
	_, _ = zw.Write(raw)
	_ = zw.Close()
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(endpoint, "/")+path, &body)
	if err != nil {
		return 0, false, fmt.Errorf("%s: the endpoint is not a usable URL", path)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("Content-Type", "application/x-protobuf")
	req.Header.Set("Content-Encoding", "gzip")
	req.Header.Set("User-Agent", "gregale-sandbox-telemetry/1")
	resp, err := r.client().Do(req)
	if err != nil {
		var uerr *url.Error
		if errors.As(err, &uerr) {
			err = uerr.Err // without the URL
		}
		return 0, false, fmt.Errorf("%s: %w", path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	answer, _ := io.ReadAll(io.LimitReader(resp.Body, responseMax))
	switch {
	case resp.StatusCode/100 == 2:
		if bad := min(rejected(answer), int64(n)); bad > 0 {
			return bad, true, fmt.Errorf("%s: the endpoint rejected %d records", path, bad)
		}
		return 0, true, nil
	case resp.StatusCode == http.StatusBadRequest, resp.StatusCode == http.StatusRequestEntityTooLarge, resp.StatusCode == http.StatusUnprocessableEntity:
		return int64(n), true, fmt.Errorf("%s: the endpoint answered %d; the records were dropped", path, resp.StatusCode)
	}
	return 0, false, fmt.Errorf("%s: the endpoint answered %d", path, resp.StatusCode)
}

// client copies the shared guarded client without redirects: a redirect
// would carry the customer's headers to another host.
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
	return strings.ToValidUTF8(s[:min(len(s), api.SandboxTelemetryErrorMaxBytes)], "")
}

func (r *Runner) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *Runner) log() *slog.Logger {
	if r.Log != nil {
		return r.Log
	}
	return slog.Default()
}
