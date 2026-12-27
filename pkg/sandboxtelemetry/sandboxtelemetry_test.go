package sandboxtelemetry

// adr: 20261226103000 §4 — deliveries are gzip OTLP/HTTP protobuf with the
// customer's headers; accepted rows leave the queue, refused ones are
// dropped and counted, failures are kept for a retry that slows down, a
// redirect is never followed, a signal that fails holds back no other, a
// request that is too large is halved, and a slow endpoint delays only itself.

import (
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	collogspb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	colmetricspb "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	metricspb "go.opentelemetry.io/proto/otlp/metrics/v1"
	"google.golang.org/protobuf/proto"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/oci"
	"github.com/onebox-faas/faas/pkg/secretbox"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type fakeStore struct {
	mu      sync.Mutex
	claims  []agentstore.SandboxTelemetryClaim
	rows    []agentstore.SandboxTelemetryRow
	started int64
	done    []int64
	dropped int64
	// edited makes every ack say the owner changed the destination.
	edited  bool
	settled map[string]agentstore.SandboxTelemetrySettle
	expired time.Time
}

func (f *fakeStore) ExpireSandboxTelemetry(_ context.Context, before time.Time) error {
	f.expired = before
	return nil
}

func (f *fakeStore) ClaimSandboxTelemetryDestinations(_ context.Context, failing bool, _ time.Duration, _ int) ([]agentstore.SandboxTelemetryClaim, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, c := range f.claims {
		if (c.FailingSince != nil) == failing {
			f.claims = slices.Delete(f.claims, i, i+1)
			return []agentstore.SandboxTelemetryClaim{c}, nil
		}
	}
	return nil, nil
}

func (f *fakeStore) CountSandboxTelemetryStarts(context.Context, string) (int64, error) {
	return f.started, nil
}

func (f *fakeStore) SandboxTelemetryRows(_ context.Context, _, kind string, limit int) ([]agentstore.SandboxTelemetryRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []agentstore.SandboxTelemetryRow
	for _, row := range f.rows {
		event := row.Event != nil || row.Metric == nil // the row that does not decode is an event
		if event == (kind == agentstore.SandboxTelemetryEventRows) && !slices.Contains(f.done, row.ID) && len(out) < limit {
			out = append(out, row)
		}
	}
	return out, nil
}

func (f *fakeStore) AckSandboxTelemetryRows(_ context.Context, _ agentstore.SandboxTelemetryClaim, ids []int64, dropped int64) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.done, f.dropped = append(f.done, ids...), f.dropped+dropped
	return !f.edited, nil
}

func (f *fakeStore) SettleSandboxTelemetryDestination(_ context.Context, c agentstore.SandboxTelemetryClaim, in agentstore.SandboxTelemetrySettle) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.settled == nil {
		f.settled = map[string]agentstore.SandboxTelemetrySettle{}
	}
	f.settled[c.ID] = in
	return true, nil
}

// receiver is an OTLP endpoint that answers status and body by path.
type receiver struct {
	*httptest.Server
	metrics *colmetricspb.ExportMetricsServiceRequest
	logs    *collogspb.ExportLogsServiceRequest
	header  http.Header
	status  map[string]int
	body    map[string][]byte
	// maxPoints answers 413 to a request with more records.
	maxPoints int
	requests  int
}

func newReceiver(t *testing.T) *receiver {
	t.Helper()
	r := &receiver{status: map[string]int{}, body: map[string][]byte{}}
	r.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		zr, err := gzip.NewReader(req.Body)
		if err != nil {
			t.Errorf("body is not gzip: %v", err)
			return
		}
		raw, _ := io.ReadAll(zr)
		r.header = req.Header
		path := strings.TrimPrefix(req.URL.Path, "/otlp")
		switch path {
		case "/v1/metrics":
			r.metrics = &colmetricspb.ExportMetricsServiceRequest{}
			err = proto.Unmarshal(raw, r.metrics)
		case "/v1/logs":
			r.logs = &collogspb.ExportLogsServiceRequest{}
			err = proto.Unmarshal(raw, r.logs)
		default:
			t.Errorf("unexpected path %s", req.URL.Path)
		}
		if err != nil {
			t.Errorf("%s: %v", path, err)
		}
		r.requests++
		if r.maxPoints > 0 && records(r, path) > r.maxPoints {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		if s := r.status[path]; s != 0 {
			if s/100 == 3 {
				w.Header().Set("Location", r.URL+"/stolen")
			}
			w.WriteHeader(s)
		}
		_, _ = w.Write(r.body[path])
	}))
	t.Cleanup(r.Close)
	return r
}

// records counts a request's events, or its readings by one of their metrics.
func records(r *receiver, path string) int {
	if path == "/v1/logs" {
		return len(r.logs.GetResourceLogs()[0].GetScopeLogs()[0].GetLogRecords())
	}
	for _, m := range r.metrics.GetResourceMetrics()[0].GetScopeMetrics()[0].GetMetrics() {
		if m.GetName() == "gregale.sandbox.cpu.total" {
			return len(m.GetGauge().GetDataPoints())
		}
	}
	return 0
}

var now = time.Unix(1_800_000_000, 0).UTC()

func sampleRows() []agentstore.SandboxTelemetryRow {
	return []agentstore.SandboxTelemetryRow{
		{ID: 1, ObservedAt: now, Metric: &agentstore.SandboxTelemetryMetric{SandboxID: "sb-1", Kind: "ephemeral", Preset: "codex", Labels: map[string]string{"team": "a"},
			SandboxReading: agentstore.SandboxReading{At: now, StartedAt: now.Add(-time.Hour), CPUPercent: 12.5, CPUPeakPercent: 80, VCPUs: 2,
				MemoryBytes: 100, MemoryLimitBytes: 1000, ReceivedBytes: 7, SentBytes: 9}}},
		{ID: 2, ObservedAt: now, Event: &agentstore.SandboxTelemetryEvent{Type: "sandbox.ready", EventID: "ev-1", Data: map[string]any{"sandbox_id": "sb-1", "labels": map[string]any{"team": "a"}}}},
		{ID: 3, ObservedAt: now, Event: &agentstore.SandboxTelemetryEvent{Type: "sandbox.ended", EventID: "ev-2", Data: map[string]any{"state": "failed", "running_ms": float64(1200), "billed": true}}},
		{ID: 4, ObservedAt: now},
	}
}

func claimFor(url string, signals ...string) agentstore.SandboxTelemetryClaim {
	return agentstore.SandboxTelemetryClaim{ID: "11111111-1111-1111-1111-111111111111", Plan: "pro", Endpoint: url + "/otlp/", Signals: signals,
		Running: 2, CreatedAt: now.Add(-24 * time.Hour)}
}

func pass(t *testing.T, r *receiver, c agentstore.SandboxTelemetryClaim, st *fakeStore, ids ...*agekey.Identity) agentstore.SandboxTelemetrySettle {
	t.Helper()
	st.claims = []agentstore.SandboxTelemetryClaim{c}
	run := &Runner{Store: st, HTTPClient: r.Client(), Now: func() time.Time { return now }, Identities: func() []*agekey.Identity { return ids }}
	run.Pass(context.Background())
	if len(st.settled) != 1 || !st.expired.Equal(now.Add(-time.Hour)) {
		t.Fatalf("settled %d, expired before %v", len(st.settled), st.expired)
	}
	return st.settled[c.ID]
}

func sameIDs(got []int64, want ...int64) bool {
	seen := map[int64]bool{}
	for _, id := range got {
		seen[id] = true
	}
	for _, id := range want {
		if !seen[id] {
			return false
		}
	}
	return len(got) == len(want)
}

func TestDeliver(t *testing.T) {
	r := newReceiver(t)
	id, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	c := claimFor(r.URL, "metrics", "logs")
	c.HeadersSealed, err = secretbox.SealBytesTo([]*agekey.Recipient{id.Recipient()}, api.SandboxTelemetryNamespace(c.ID),
		[]byte(`{"Authorization":"Bearer k"}`), api.SandboxTelemetryHeadersMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	st := &fakeStore{rows: sampleRows(), started: 6}
	got := pass(t, r, c, st, id)
	if !got.Succeeded || got.LastError != "" || st.dropped != 1 || !sameIDs(st.done, 1, 2, 3, 4) || got.RetryAfter != Interval-earlyBy {
		t.Errorf("settle = %+v, done %v, dropped %d; want only the row that does not decode dropped", got, st.done, st.dropped)
	}
	if r.header.Get("Authorization") != "Bearer k" || r.header.Get("Content-Type") != "application/x-protobuf" {
		t.Errorf("headers = %v", r.header)
	}
	byName := map[string]*metricspb.Metric{}
	for _, m := range r.metrics.GetResourceMetrics()[0].GetScopeMetrics()[0].GetMetrics() {
		byName[m.GetName()] = m
	}
	cpu := byName["gregale.sandbox.cpu.used"].GetGauge().GetDataPoints()[0]
	attrs := map[string]string{}
	for _, a := range cpu.GetAttributes() {
		attrs[a.GetKey()] = a.GetValue().GetStringValue()
	}
	if cpu.GetAsDouble() != 12.5 || attrs["sandbox_id"] != "sb-1" || attrs["label.team"] != "a" || attrs["sandbox_kind"] != "ephemeral" {
		t.Errorf("cpu point = %+v", cpu)
	}
	if byName["gregale.sandbox.disk.used"] != nil {
		t.Error("a sandbox without a disk reading reported one")
	}
	rx := byName["gregale.sandbox.network.received"].GetSum()
	if !rx.GetIsMonotonic() || rx.GetDataPoints()[0].GetAsInt() != 7 || rx.GetDataPoints()[0].GetStartTimeUnixNano() != uint64(now.Add(-time.Hour).UnixNano()) {
		t.Errorf("received = %+v", rx)
	}
	if v := byName["gregale.sandbox.running"].GetGauge().GetDataPoints()[0].GetAsInt(); v != 2 {
		t.Errorf("running = %d", v)
	}
	if v := byName["gregale.sandbox.started"].GetSum().GetDataPoints()[0].GetAsInt(); v != 6 {
		t.Errorf("started = %d", v)
	}
	records := r.logs.GetResourceLogs()[0].GetScopeLogs()[0].GetLogRecords()
	if len(records) != 2 || records[0].GetEventName() != "sandbox.ready" || records[0].GetSeverityText() != "INFO" || records[1].GetSeverityText() != "ERROR" {
		t.Fatalf("records = %+v", records)
	}
	ended := map[string]string{}
	for _, a := range records[1].GetAttributes() {
		ended[a.GetKey()] = a.GetValue().String()
	}
	if !strings.Contains(ended["running_ms"], "int_value:1200") || !strings.Contains(ended["billed"], "true") {
		t.Errorf("ended attributes = %v", ended)
	}
}

func TestDeliverAnswers(t *testing.T) {
	rejected, err := proto.Marshal(&colmetricspb.ExportMetricsServiceResponse{PartialSuccess: &colmetricspb.ExportMetricsPartialSuccess{RejectedDataPoints: 50}})
	if err != nil {
		t.Fatal(err)
	}
	old := now.Add(-time.Hour)
	for _, tc := range []struct {
		name          string
		signals       []string
		metrics, logs int
		metricsBody   []byte
		failing       *time.Time
		plan          string
		ok            bool
		done          []int64
		dropped       int64
		retry         time.Duration
		says          string
	}{
		{name: "metrics only sends no events", signals: []string{"metrics"}, logs: 500, ok: true, done: []int64{1}},
		{name: "logs only", signals: []string{"logs"}, metrics: 500, ok: true, done: []int64{2, 3, 4}, dropped: 1},
		{name: "a failed signal keeps only its rows", signals: []string{"metrics", "logs"}, logs: 503, ok: true, done: []int64{1}, says: "/v1/logs: the endpoint answered 503"},
		{name: "a failed signal does not slow the other", signals: []string{"metrics", "logs"}, metrics: 404, failing: &old, ok: true, done: []int64{2, 3, 4}, dropped: 1, says: "/v1/metrics: the endpoint answered 404"},
		{name: "unauthorized is retried", signals: []string{"metrics"}, metrics: 401, says: "401"},
		{name: "long failing slows down", signals: []string{"metrics", "logs"}, metrics: 503, logs: 503, failing: &old, retry: slowRetry, says: "503"},
		{name: "bad request drops", signals: []string{"metrics"}, metrics: 400, done: []int64{1}, dropped: 1, says: "dropped"},
		{name: "a partial success is a success", signals: []string{"metrics"}, metricsBody: rejected, failing: &old, ok: true, done: []int64{1}, dropped: 1, says: "rejected 1"},
		{name: "a redirect is not followed", signals: []string{"metrics"}, metrics: 307, says: "307"},
		{name: "a plan without export", signals: []string{"metrics", "logs"}, plan: "free", says: "plan"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newReceiver(t)
			r.status["/v1/metrics"], r.status["/v1/logs"], r.body["/v1/metrics"] = tc.metrics, tc.logs, tc.metricsBody
			c := claimFor(r.URL, tc.signals...)
			c.FailingSince = tc.failing
			if tc.plan != "" {
				c.Plan = tc.plan
			}
			if tc.retry == 0 {
				tc.retry = Interval - earlyBy
			}
			st := &fakeStore{rows: sampleRows()}
			got := pass(t, r, c, st)
			if got.Succeeded != tc.ok || !sameIDs(st.done, tc.done...) || st.dropped != tc.dropped || got.RetryAfter != tc.retry ||
				!strings.Contains(got.LastError, tc.says) || (tc.says == "") != (got.LastError == "") {
				t.Errorf("settle = %+v, done %v, dropped %d", got, st.done, st.dropped)
			}
			if strings.Contains(got.LastError, r.URL) {
				t.Errorf("the error shows the URL: %s", got.LastError)
			}
		})
	}
}

func readings(n int) []agentstore.SandboxTelemetryRow {
	rows := make([]agentstore.SandboxTelemetryRow, n)
	for i := range rows {
		rows[i] = agentstore.SandboxTelemetryRow{ID: int64(i + 1), Metric: &agentstore.SandboxTelemetryMetric{SandboxID: fmt.Sprint("sb-", i)}}
	}
	return rows
}

func TestDeliverQueue(t *testing.T) {
	event := agentstore.SandboxTelemetryRow{ID: 9000, Event: &agentstore.SandboxTelemetryEvent{Type: "sandbox.ended", EventID: "e"}}
	for _, tc := range []struct {
		name      string
		rows      []agentstore.SandboxTelemetryRow
		maxPoints int
		edited    bool
		done      int
		requests  int
	}{
		{name: "a long queue goes in one delivery, and events do not wait behind it", rows: append(readings(2*rowsPerRequest+5), event), done: 2*rowsPerRequest + 6, requests: 4},
		{name: "a request that is too large is halved", rows: readings(1000), maxPoints: 300, done: 1000, requests: 6},
		{name: "an edit stops the delivery", rows: append(readings(2*rowsPerRequest+5), event), edited: true, done: rowsPerRequest, requests: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newReceiver(t)
			r.maxPoints = tc.maxPoints
			st := &fakeStore{rows: tc.rows, edited: tc.edited}
			got := pass(t, r, claimFor(r.URL, "metrics", "logs"), st)
			if !got.Succeeded || got.LastError != "" || len(st.done) != tc.done || st.dropped != 0 || r.requests != tc.requests {
				t.Errorf("settle = %+v, %d done, %d dropped, %d requests", got, len(st.done), st.dropped, r.requests)
			}
		})
	}
}

// Only the record that fits no request is dropped.
func TestDeliverDropsTheRecordThatIsTooLarge(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		zr, _ := gzip.NewReader(req.Body)
		if raw, _ := io.ReadAll(zr); strings.Contains(string(raw), "huge") {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
		}
	}))
	defer srv.Close()
	rows := readings(8)
	rows[3].Metric.SandboxID = "huge"
	st := &fakeStore{rows: rows}
	got := pass(t, &receiver{Server: srv}, claimFor(srv.URL, "metrics"), st)
	if !got.Succeeded || len(st.done) != 8 || st.dropped != 1 || !strings.Contains(got.LastError, "single record") {
		t.Errorf("settle = %+v, done %v, dropped %d", got, st.done, st.dropped)
	}
}

// An endpoint that never answers holds its own worker, not the others.
func TestPassDoesNotWaitForSlowEndpoints(t *testing.T) {
	release := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) { <-release }))
	defer slow.Close()
	fast := newReceiver(t)
	st := &fakeStore{}
	claim := func(id, url string) agentstore.SandboxTelemetryClaim {
		c := claimFor(url, "metrics")
		c.ID = id
		return c
	}
	for i := range workers - 1 {
		st.claims = append(st.claims, claim(fmt.Sprint("slow-", i), slow.URL))
	}
	for i := range 20 {
		st.claims = append(st.claims, claim(fmt.Sprint("fast-", i), fast.URL))
	}
	run := &Runner{Store: st, HTTPClient: http.DefaultClient, Now: func() time.Time { return now }}
	ended := make(chan struct{})
	go func() { defer close(ended); run.Pass(context.Background()) }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		st.mu.Lock()
		n := len(st.settled)
		st.mu.Unlock()
		if n == 20 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d of the 20 working destinations were sent to while others hung", n)
		}
		time.Sleep(5 * time.Millisecond)
	}
	close(release)
	<-ended
}

func TestTransportErrorNamesNoAddress(t *testing.T) {
	for want, err := range map[string]error{
		"not a public one":                  fmt.Errorf("%w: otel.internal (10.1.2.3)", oci.ErrEgressDenied),
		"could not be resolved":             &net.OpError{Op: "dial", Err: &net.DNSError{Err: "no such host", Name: "x", Server: "10.1.2.3:53"}},
		"did not answer":                    context.DeadlineExceeded,
		"connection to the endpoint failed": errors.New("dial tcp 10.1.2.3:443: connection refused"),
	} {
		if got := transportError(err).Error(); !strings.Contains(got, want) || strings.Contains(got, "10.1.2.3") {
			t.Errorf("%v is shown as %q, want %q", err, got, want)
		}
	}
}

func TestMetricsLeaveOutWhatWasNotRead(t *testing.T) {
	req := metricsRequest([]*agentstore.SandboxTelemetryMetric{{SandboxID: "a", SandboxReading: agentstore.SandboxReading{CPUMissing: true, MemoryMissing: true}}}, nil)
	for _, m := range req.GetResourceMetrics()[0].GetScopeMetrics()[0].GetMetrics() {
		switch m.GetName() {
		case "gregale.sandbox.cpu.used", "gregale.sandbox.cpu.peak", "gregale.sandbox.ram.used", "gregale.sandbox.running", "gregale.sandbox.started":
			t.Errorf("sent %s", m.GetName())
		}
	}
}

func TestDeliverHeadersNotOpened(t *testing.T) {
	r := newReceiver(t)
	c := claimFor(r.URL, "metrics")
	c.HeadersSealed = []byte("junk")
	st := &fakeStore{rows: sampleRows()}
	got := pass(t, r, c, st)
	if got.Succeeded || len(st.done) != 0 || r.metrics != nil || !strings.Contains(got.LastError, "set them again") {
		t.Errorf("settle = %+v, sent %v", got, r.metrics)
	}
}
