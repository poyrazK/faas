package sandboxtelemetry

import (
	"fmt"
	"sort"
	"time"

	collogspb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	colmetricspb "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	metricspb "go.opentelemetry.io/proto/otlp/metrics/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"

	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const (
	serviceName = "gregale-sandbox"
	scopeName   = "gregale.sandbox"
)

func strAttr(key, value string) *commonpb.KeyValue {
	return &commonpb.KeyValue{Key: key, Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: value}}}
}

func resource() *resourcepb.Resource {
	return &resourcepb.Resource{Attributes: []*commonpb.KeyValue{strAttr("service.name", serviceName)}}
}

func nanos(t time.Time) uint64 { return uint64(max(t.UnixNano(), 0)) }

// account is what a metrics request says about the whole account.
type account struct {
	running, started int64
	since, now       time.Time
}

// metricSet collects data points under their metric, in first-use order.
type metricSet struct {
	order []*metricspb.Metric
	byKey map[string]*metricspb.Metric
}

func (s *metricSet) metric(name, unit, description string, sum bool) *metricspb.Metric {
	if m := s.byKey[name]; m != nil {
		return m
	}
	m := &metricspb.Metric{Name: name, Unit: unit, Description: description, Data: &metricspb.Metric_Gauge{Gauge: &metricspb.Gauge{}}}
	if sum {
		m.Data = &metricspb.Metric_Sum{Sum: &metricspb.Sum{IsMonotonic: true,
			AggregationTemporality: metricspb.AggregationTemporality_AGGREGATION_TEMPORALITY_CUMULATIVE}}
	}
	if s.byKey == nil {
		s.byKey = map[string]*metricspb.Metric{}
	}
	s.byKey[name] = m
	s.order = append(s.order, m)
	return m
}

func (s *metricSet) gauge(name, unit, description string, p *metricspb.NumberDataPoint) {
	g := s.metric(name, unit, description, false).GetGauge()
	g.DataPoints = append(g.DataPoints, p)
}

func (s *metricSet) sum(name, unit, description string, since time.Time, p *metricspb.NumberDataPoint) {
	p.StartTimeUnixNano = nanos(since)
	d := s.metric(name, unit, description, true).GetSum()
	d.DataPoints = append(d.DataPoints, p)
}

// metricsRequest renders readings and, unless acct is nil, the account's own
// two metrics.
func metricsRequest(readings []*agentstore.SandboxTelemetryMetric, acct *account) *colmetricspb.ExportMetricsServiceRequest {
	var set metricSet
	for _, r := range readings {
		attrs := append([]*commonpb.KeyValue{strAttr("sandbox_id", r.SandboxID), strAttr("sandbox_kind", r.Kind), strAttr("sandbox_preset", r.Preset)},
			labelAttrs(r.Labels)...)
		at := nanos(r.At)
		num := func(v int64) *metricspb.NumberDataPoint {
			return &metricspb.NumberDataPoint{TimeUnixNano: at, Attributes: attrs, Value: &metricspb.NumberDataPoint_AsInt{AsInt: v}}
		}
		dbl := func(v float64) *metricspb.NumberDataPoint {
			return &metricspb.NumberDataPoint{TimeUnixNano: at, Attributes: attrs, Value: &metricspb.NumberDataPoint_AsDouble{AsDouble: v}}
		}
		if !r.CPUMissing {
			set.gauge("gregale.sandbox.cpu.used", "%", "Average CPU use since the last point, as a share of the sandbox's vCPUs.", dbl(r.CPUPercent))
			set.gauge("gregale.sandbox.cpu.peak", "%", "Highest 5-second CPU use since the last point.", dbl(r.CPUPeakPercent))
		}
		set.gauge("gregale.sandbox.cpu.total", "{vcpu}", "vCPUs of the sandbox.", num(int64(r.VCPUs)))
		if !r.MemoryMissing {
			set.gauge("gregale.sandbox.ram.used", "By", "Memory the sandbox uses.", num(r.MemoryBytes))
		}
		set.gauge("gregale.sandbox.ram.total", "By", "Memory the sandbox may use.", num(r.MemoryLimitBytes))
		if r.DiskTotalBytes > 0 {
			set.gauge("gregale.sandbox.disk.used", "By", "Disk space used on the filesystem of /workspace.", num(r.DiskUsedBytes))
			set.gauge("gregale.sandbox.disk.total", "By", "Size of the filesystem of /workspace.", num(r.DiskTotalBytes))
		}
		set.sum("gregale.sandbox.network.received", "By", "Bytes received since the sandbox last started or resumed.", r.StartedAt, num(r.ReceivedBytes))
		set.sum("gregale.sandbox.network.sent", "By", "Bytes sent since the sandbox last started or resumed.", r.StartedAt, num(r.SentBytes))
	}
	if acct != nil {
		accountMetrics(&set, *acct)
	}
	return &colmetricspb.ExportMetricsServiceRequest{ResourceMetrics: []*metricspb.ResourceMetrics{{Resource: resource(),
		ScopeMetrics: []*metricspb.ScopeMetrics{{Scope: &commonpb.InstrumentationScope{Name: scopeName}, Metrics: set.order}}}}}
}

func accountMetrics(set *metricSet, acct account) {
	whole := func(v int64) *metricspb.NumberDataPoint {
		return &metricspb.NumberDataPoint{TimeUnixNano: nanos(acct.now), Value: &metricspb.NumberDataPoint_AsInt{AsInt: v}}
	}
	set.gauge("gregale.sandbox.running", "{sandbox}", "Sandboxes of the account running now.", whole(acct.running))
	set.sum("gregale.sandbox.started", "{sandbox}", "Sandboxes started since this destination was added.", acct.since, whole(acct.started))
}

func labelAttrs(labels map[string]string) []*commonpb.KeyValue {
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]*commonpb.KeyValue, 0, len(keys))
	for _, k := range keys {
		out = append(out, strAttr("label."+k, labels[k]))
	}
	return out
}

// logsRequest renders lifecycle events as log records.
func logsRequest(rows []agentstore.SandboxTelemetryRow) *collogspb.ExportLogsServiceRequest {
	records := make([]*logspb.LogRecord, 0, len(rows))
	for _, row := range rows {
		e := row.Event
		rec := &logspb.LogRecord{TimeUnixNano: nanos(row.ObservedAt), ObservedTimeUnixNano: nanos(row.ObservedAt), EventName: e.Type,
			SeverityNumber: logspb.SeverityNumber_SEVERITY_NUMBER_INFO, SeverityText: "INFO", Body: strAttr("", e.Type).Value,
			Attributes: append([]*commonpb.KeyValue{strAttr("event.name", e.Type), strAttr("event.id", e.EventID)}, dataAttrs(e.Data)...)}
		if e.Data["state"] == "failed" {
			rec.SeverityNumber, rec.SeverityText = logspb.SeverityNumber_SEVERITY_NUMBER_ERROR, "ERROR"
		}
		records = append(records, rec)
	}
	return &collogspb.ExportLogsServiceRequest{ResourceLogs: []*logspb.ResourceLogs{{Resource: resource(),
		ScopeLogs: []*logspb.ScopeLogs{{Scope: &commonpb.InstrumentationScope{Name: scopeName}, LogRecords: records}}}}}
}

// dataAttrs flattens an event's data in key order: labels become
// label.<key> and other nested keys <outer>.<inner>.
func dataAttrs(data map[string]any) []*commonpb.KeyValue {
	keys := make([]string, 0, len(data))
	for k := range data {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out []*commonpb.KeyValue
	for _, k := range keys {
		switch v := data[k].(type) {
		case string:
			out = append(out, strAttr(k, v))
		case bool:
			out = append(out, &commonpb.KeyValue{Key: k, Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_BoolValue{BoolValue: v}}})
		case float64:
			val := &commonpb.AnyValue{Value: &commonpb.AnyValue_DoubleValue{DoubleValue: v}}
			if v == float64(int64(v)) {
				val.Value = &commonpb.AnyValue_IntValue{IntValue: int64(v)}
			}
			out = append(out, &commonpb.KeyValue{Key: k, Value: val})
		case map[string]any:
			prefix := k + "."
			if k == "labels" {
				prefix = "label."
			}
			for _, kv := range dataAttrs(v) {
				kv.Key = prefix + kv.Key
				out = append(out, kv)
			}
		case nil:
		default:
			out = append(out, strAttr(k, fmt.Sprint(v)))
		}
	}
	return out
}
