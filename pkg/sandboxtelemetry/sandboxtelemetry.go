// Package sandboxtelemetry sends sandbox metrics and lifecycle events to
// customers' OpenTelemetry endpoints (ADR-20261226103000 §4). meterd runs it.
package sandboxtelemetry

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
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
	"github.com/onebox-faas/faas/pkg/oci"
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
	// signalBudget and maxRequests bound what one delivery sends of a signal
	// before the destination waits its turn again; the lease outlives both
	// signals' budgets and their last request.
	signalBudget   = 90 * time.Second
	maxRequests    = 64
	lease          = 5 * time.Minute
	requestTimeout = 10 * time.Second
	// workers deliver to destinations that work, failingWorkers to those that
	// keep failing: their timeouts delay only each other.
	workers        = 8
	failingWorkers = 4
	// rowsPerRequest and requestMaxBytes bound one request, before gzip.
	rowsPerRequest  = 2000
	requestMaxBytes = 3 << 20
	// responseMax bounds what is read of an answer.
	responseMax = 64 << 10
	// earlyBy keeps a destination on the minute though the ticker and the
	// delivery take time.
	earlyBy = 5 * time.Second
)

// Store is what the runner needs; *agentstore.Store implements it.
type Store interface {
	ExpireSandboxTelemetry(ctx context.Context, before time.Time) error
	ClaimSandboxTelemetryDestinations(ctx context.Context, failing bool, lease time.Duration, limit int) ([]agentstore.SandboxTelemetryClaim, error)
	CountSandboxTelemetryStarts(ctx context.Context, destinationID string) (int64, error)
	SandboxTelemetryRows(ctx context.Context, destinationID, kind string, limit int) ([]agentstore.SandboxTelemetryRow, error)
	AckSandboxTelemetryRows(ctx context.Context, c agentstore.SandboxTelemetryClaim, ids []int64, dropped int64) (bool, error)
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

// Run delivers every Interval until ctx ends. Destinations that keep failing
// have a loop of their own.
func (r *Runner) Run(ctx context.Context) {
	var wg sync.WaitGroup
	defer wg.Wait()
	for _, failing := range []bool{false, true} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			t := time.NewTicker(Interval)
			defer t.Stop()
			for {
				r.pass(ctx, failing)
				select {
				case <-ctx.Done():
					return
				case <-t.C:
				}
			}
		}()
	}
}

// Pass drops expired rows and delivers to every due destination.
func (r *Runner) Pass(ctx context.Context) {
	r.pass(ctx, false)
	r.pass(ctx, true)
}

func (r *Runner) pass(ctx context.Context, failing bool) {
	n := failingWorkers
	if !failing {
		n = workers
		if err := r.Store.ExpireSandboxTelemetry(ctx, r.now().Add(-api.SandboxTelemetryRetentionSec*time.Second)); err != nil {
			r.log().WarnContext(ctx, "sandbox telemetry: expire", "err", err)
		}
	}
	var wg sync.WaitGroup
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ctx.Err() == nil && r.deliverNext(ctx, failing) {
			}
		}()
	}
	wg.Wait()
}

// deliverNext claims one due destination and delivers to it, so a slow one
// holds only its own worker. It reports false when none is due.
func (r *Runner) deliverNext(ctx context.Context, failing bool) bool {
	due, err := r.Store.ClaimSandboxTelemetryDestinations(ctx, failing, lease, 1)
	if err != nil {
		r.log().WarnContext(ctx, "sandbox telemetry: claim", "err", err)
		return false
	}
	for _, c := range due {
		settle := r.deliver(ctx, c)
		if _, err := r.Store.SettleSandboxTelemetryDestination(context.WithoutCancel(ctx), c, settle); err != nil {
			r.log().WarnContext(ctx, "sandbox telemetry: settle", "err", err, "destination", c.ID)
			return false
		}
	}
	return len(due) > 0
}

// deliver sends a claimed destination's signals, each on its own: one that
// fails neither holds back nor slows the other.
func (r *Runner) deliver(ctx context.Context, c agentstore.SandboxTelemetryClaim) agentstore.SandboxTelemetrySettle {
	out := agentstore.SandboxTelemetrySettle{RetryAfter: Interval - earlyBy}
	fail := func(err error) agentstore.SandboxTelemetrySettle {
		out.LastError = clip(err.Error())
		if c.FailingSince != nil && r.now().Sub(*c.FailingSince) >= slowRetryAfter {
			out.RetryAfter = slowRetry
		}
		return out
	}
	plan := api.Plan(c.Plan)
	if !plan.Valid() || api.SandboxTelemetryDestinationsMax[plan.PlanIndex()] == 0 {
		return fail(errors.New("the account's plan does not include sandbox telemetry export"))
	}
	headers, err := r.headers(c)
	if err != nil {
		return fail(err)
	}
	started, err := r.Store.CountSandboxTelemetryStarts(ctx, c.ID)
	if err != nil {
		r.log().WarnContext(ctx, "sandbox telemetry: starts", "err", err, "destination", c.ID)
		return fail(errQueue)
	}
	var errs []error
	more, unchanged := false, true
	for _, sig := range []signal{metricsSignal(account{running: c.Running, started: started, since: c.CreatedAt, now: r.now()}), logsSignal()} {
		if !slices.Contains(c.Signals, sig.name) || !unchanged {
			continue
		}
		res := r.deliverSignal(ctx, c, sig, headers)
		out.Succeeded = out.Succeeded || res.err == nil || res.accepted
		more, unchanged = more || res.more, !res.changed
		errs = append(errs, res.err, res.warning)
	}
	if err := errors.Join(errs...); err != nil {
		if !out.Succeeded {
			return fail(err)
		}
		out.LastError = clip(err.Error())
	} else if more {
		out.RetryAfter = 0
	}
	return out
}

// errQueue is a delivery that Gregale's own database failed.
var errQueue = errors.New("the queued telemetry could not be read; Gregale retries")

// signal is how one kind of queued rows becomes requests.
type signal struct {
	name, kind, path string
	// always sends a first request without rows too: the account's metrics.
	always bool
	// build renders rows; first is set until a request was accepted.
	build    func(rows []agentstore.SandboxTelemetryRow, first bool) proto.Message
	rejected func(answer []byte) int64
}

func metricsSignal(acct account) signal {
	return signal{name: api.SandboxTelemetryMetrics, kind: agentstore.SandboxTelemetryMetricRows, path: "/v1/metrics", always: true,
		build: func(rows []agentstore.SandboxTelemetryRow, first bool) proto.Message {
			readings := make([]*agentstore.SandboxTelemetryMetric, 0, len(rows))
			for _, row := range rows {
				readings = append(readings, row.Metric)
			}
			if first {
				return metricsRequest(readings, &acct)
			}
			return metricsRequest(readings, nil)
		},
		rejected: func(raw []byte) int64 {
			var resp colmetricspb.ExportMetricsServiceResponse
			if proto.Unmarshal(raw, &resp) != nil {
				return 0
			}
			return resp.GetPartialSuccess().GetRejectedDataPoints()
		}}
}

func logsSignal() signal {
	return signal{name: api.SandboxTelemetryLogs, kind: agentstore.SandboxTelemetryEventRows, path: "/v1/logs",
		build: func(rows []agentstore.SandboxTelemetryRow, _ bool) proto.Message { return logsRequest(rows) },
		rejected: func(raw []byte) int64 {
			var resp collogspb.ExportLogsServiceResponse
			if proto.Unmarshal(raw, &resp) != nil {
				return 0
			}
			return resp.GetPartialSuccess().GetRejectedLogRecords()
		}}
}

// sent is how a signal's delivery went. more says rows wait that could be
// sent now, changed that the claim must send nothing further.
type sent struct {
	accepted, more, changed bool
	// err ended the delivery; warning is records dropped along the way.
	err, warning error
}

// deliverSignal sends a signal's queue in requests, oldest rows first, until
// it is empty, a request fails or the budget is used. A request the endpoint
// finds too large is halved, down to the one record that does not fit.
func (r *Runner) deliverSignal(ctx context.Context, c agentstore.SandboxTelemetryClaim, sig signal, headers map[string]string) sent {
	var out sent
	size, requests, began := rowsPerRequest, 0, time.Now()
	for {
		if requests >= maxRequests || time.Since(began) >= signalBudget || ctx.Err() != nil {
			out.more = true
			return out
		}
		rows, err := r.Store.SandboxTelemetryRows(ctx, c.ID, sig.kind, size)
		if err != nil {
			r.log().WarnContext(ctx, "sandbox telemetry: rows", "err", err, "destination", c.ID)
			out.err = errQueue
			return out
		}
		ids := make([]int64, 0, len(rows))
		good := make([]agentstore.SandboxTelemetryRow, 0, len(rows))
		for _, row := range rows {
			ids = append(ids, row.ID)
			if row.Metric != nil || row.Event != nil {
				good = append(good, row)
			}
		}
		dropped := int64(len(rows) - len(good)) // rows that do not decode
		if len(good) > 0 || sig.always && !out.accepted {
			raw, err := proto.Marshal(sig.build(good, !out.accepted))
			if err != nil {
				out.err = fmt.Errorf("%s: the records could not be encoded", sig.path)
				return out
			}
			if len(raw) > requestMaxBytes && len(rows) > 1 {
				size = len(rows) / 2
				continue
			}
			requests++
			code, answer, err := r.post(ctx, c, sig.path, headers, raw)
			switch {
			case err != nil:
				out.err = fmt.Errorf("%s: %w", sig.path, err)
				return out
			case code/100 == 2:
				out.accepted = true
				if bad := min(sig.rejected(answer), int64(len(good))); bad > 0 {
					dropped += bad
					out.warning = fmt.Errorf("%s: the endpoint rejected %d records", sig.path, bad)
				}
			case code == http.StatusRequestEntityTooLarge && len(rows) > 1:
				size = len(rows) / 2
				continue
			case code == http.StatusRequestEntityTooLarge && len(rows) == 1:
				dropped = 1
				out.warning = fmt.Errorf("%s: the endpoint answered 413 to a single record, which was dropped", sig.path)
			case code == http.StatusBadRequest || code == http.StatusUnprocessableEntity:
				dropped = int64(len(rows))
				out.err = fmt.Errorf("%s: the endpoint answered %d; the records were dropped", sig.path, code)
			default:
				out.err = fmt.Errorf("%s: the endpoint answered %d", sig.path, code)
				return out
			}
		}
		if len(ids) > 0 {
			unchanged, err := r.Store.AckSandboxTelemetryRows(context.WithoutCancel(ctx), c, ids, dropped)
			if err != nil {
				r.log().WarnContext(ctx, "sandbox telemetry: ack", "err", err, "destination", c.ID)
				out.err = errQueue
				return out
			}
			out.changed = !unchanged
		}
		if out.err != nil || out.changed || len(rows) < size {
			return out
		}
	}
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

// post sends one encoded OTLP request and returns its answer. The error is
// safe to show the destination's owner.
func (r *Runner) post(ctx context.Context, c agentstore.SandboxTelemetryClaim, path string, headers map[string]string, raw []byte) (int, []byte, error) {
	var body bytes.Buffer
	zw := gzip.NewWriter(&body)
	_, _ = zw.Write(raw)
	_ = zw.Close()
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(c.Endpoint, "/")+path, &body)
	if err != nil {
		return 0, nil, errors.New("the endpoint is not a usable URL")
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
		r.log().InfoContext(ctx, "sandbox telemetry: request failed", "err", err, "destination", c.ID)
		return 0, nil, transportError(err)
	}
	defer func() { _ = resp.Body.Close() }()
	answer, _ := io.ReadAll(io.LimitReader(resp.Body, responseMax))
	return resp.StatusCode, answer, nil
}

// transportError says why no answer came without the addresses and resolvers
// the host's own error names.
func transportError(err error) error {
	var (
		dns     *net.DNSError
		timeout net.Error
		cert    *tls.CertificateVerificationError
		record  tls.RecordHeaderError
	)
	switch {
	case errors.Is(err, oci.ErrEgressDenied):
		return errors.New("the endpoint's address is not a public one")
	case errors.As(err, &timeout) && timeout.Timeout():
		return fmt.Errorf("the endpoint did not answer within %d seconds", int(requestTimeout/time.Second))
	case errors.As(err, &dns):
		return errors.New("the endpoint's name could not be resolved")
	case errors.As(err, &cert), errors.As(err, &record):
		return errors.New("the TLS connection to the endpoint failed; check its certificate")
	}
	return errors.New("the connection to the endpoint failed")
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
