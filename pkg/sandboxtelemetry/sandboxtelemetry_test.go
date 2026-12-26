package sandboxtelemetry

// adr: 20261226103000 §4 — deliveries are gzip OTLP/HTTP protobuf with the
// customer's headers; accepted rows leave the queue, refused ones are
// dropped and counted, failures are kept for a retry that slows down, and a
// redirect is never followed.

import (
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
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
	"github.com/onebox-faas/faas/pkg/secretbox"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type fakeStore struct {
	mu      sync.Mutex
	claims  []agentstore.SandboxTelemetryClaim
	rows    []agentstore.SandboxTelemetryRow
	settled []agentstore.SandboxTelemetrySettle
	expired time.Time
}

func (f *fakeStore) ExpireSandboxTelemetry(_ context.Context, before time.Time) error {
	f.expired = before
	return nil
}

func (f *fakeStore) ClaimSandboxTelemetryDestinations(context.Context, time.Duration, int) ([]agentstore.SandboxTelemetryClaim, error) {
	out := f.claims
	f.claims = nil
	return out, nil
}

func (f *fakeStore) SandboxTelemetryRows(context.Context, string, int) ([]agentstore.SandboxTelemetryRow, error) {
	return f.rows, nil
}

func (f *fakeStore) SettleSandboxTelemetryDestination(_ context.Context, _ agentstore.SandboxTelemetryClaim, in agentstore.SandboxTelemetrySettle) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.settled = append(f.settled, in)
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
		StartedTotal: 5, Running: 2, CreatedAt: now.Add(-24 * time.Hour)}
}

func pass(t *testing.T, r *receiver, c agentstore.SandboxTelemetryClaim, ids ...*agekey.Identity) agentstore.SandboxTelemetrySettle {
	t.Helper()
	st := &fakeStore{claims: []agentstore.SandboxTelemetryClaim{c}, rows: sampleRows()}
	run := &Runner{Store: st, HTTPClient: r.Client(), Now: func() time.Time { return now }, Identities: func() []*agekey.Identity { return ids }}
	run.Pass(context.Background())
	if len(st.settled) != 1 || !st.expired.Equal(now.Add(-time.Hour)) {
		t.Fatalf("settled %d times, expired before %v", len(st.settled), st.expired)
	}
	return st.settled[0]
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
	got := pass(t, r, c, id)
	if !got.Succeeded || got.LastError != "" || got.Started != 1 || got.Dropped != 0 || !sameIDs(got.Done, 1, 2, 3, 4) || got.RetryAfter != Interval-earlyBy {
		t.Errorf("settle = %+v", got)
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
		t.Errorf("started = %d, want the 5 counted and the new one", v)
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
		name            string
		signals         []string
		metrics, logs   int
		metricsBody     []byte
		failing         *time.Time
		plan            string
		ok              bool
		done            []int64
		started, droppd int64
		retry           time.Duration
		says            string
	}{
		{name: "metrics only sends no events but counts starts", signals: []string{"metrics"}, logs: 500, ok: true, done: []int64{1, 2, 3, 4}, started: 1, retry: Interval - earlyBy},
		{name: "logs only", signals: []string{"logs"}, metrics: 500, ok: true, done: []int64{1, 2, 3, 4}, started: 1, retry: Interval - earlyBy},
		{name: "a failed signal keeps only its rows", signals: []string{"metrics", "logs"}, logs: 503, done: []int64{1}, retry: Interval - earlyBy, says: "/v1/logs: the endpoint answered 503"},
		{name: "unauthorized is retried", signals: []string{"metrics"}, metrics: 401, done: []int64{2, 3, 4}, started: 1, retry: Interval - earlyBy, says: "401"},
		{name: "long failing slows down", signals: []string{"metrics", "logs"}, metrics: 503, logs: 503, failing: &old, retry: slowRetry, says: "503"},
		{name: "bad request drops", signals: []string{"metrics", "logs"}, metrics: 400, done: []int64{1, 2, 3, 4}, started: 1, droppd: 1, retry: Interval - earlyBy, says: "dropped"},
		{name: "partial success is capped at the rows", signals: []string{"metrics"}, metricsBody: rejected, done: []int64{1, 2, 3, 4}, started: 1, droppd: 1, retry: Interval - earlyBy, says: "rejected 1"},
		{name: "a redirect is not followed", signals: []string{"metrics"}, metrics: 307, done: []int64{2, 3, 4}, started: 1, retry: Interval - earlyBy, says: "307"},
		{name: "a plan without export", signals: []string{"metrics", "logs"}, plan: "free", done: []int64{1, 2, 3, 4}, retry: Interval - earlyBy, says: "plan"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newReceiver(t)
			r.status["/v1/metrics"], r.status["/v1/logs"], r.body["/v1/metrics"] = tc.metrics, tc.logs, tc.metricsBody
			c := claimFor(r.URL, tc.signals...)
			c.FailingSince = tc.failing
			if tc.plan != "" {
				c.Plan = tc.plan
			}
			got := pass(t, r, c)
			if got.Succeeded != tc.ok || !sameIDs(got.Done, tc.done...) || got.Started != tc.started || got.Dropped != tc.droppd || got.RetryAfter != tc.retry ||
				!strings.Contains(got.LastError, tc.says) || tc.ok != (got.LastError == "") {
				t.Errorf("settle = %+v", got)
			}
			if strings.Contains(got.LastError, r.URL) {
				t.Errorf("the error shows the URL: %s", got.LastError)
			}
		})
	}
}

func TestDeliverHeadersNotOpened(t *testing.T) {
	r := newReceiver(t)
	c := claimFor(r.URL, "metrics")
	c.HeadersSealed = []byte("junk")
	got := pass(t, r, c)
	if got.Succeeded || len(got.Done) != 0 || r.metrics != nil || !strings.Contains(got.LastError, "set them again") {
		t.Errorf("settle = %+v, sent %v", got, r.metrics)
	}
}
