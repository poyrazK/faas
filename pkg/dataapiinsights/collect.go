package dataapiinsights

import (
	"math"
	"sort"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// Sorts for Collector.Shapes.
const (
	SortTime     = "time"     // total database time (gateway time when unobserved): what costs most
	SortP95      = "p95"      // database p95, else gateway p95: the slowest single calls
	SortRequests = "requests" // most frequent
)

// Percentiles in milliseconds; nil without samples.
type Percentiles struct {
	P50 *float64 `json:"p50"`
	P95 *float64 `json:"p95"`
	P99 *float64 `json:"p99"`
}

// ShapeStats is one query shape's traffic in the window.
type ShapeStats struct {
	Operation        string      `json:"operation"`
	Kind             string      `json:"operation_kind"`
	Method           string      `json:"method"`
	ShapeID          string      `json:"query_shape_id"`
	Shape            Shape       `json:"query_shape"`
	Requests         int         `json:"requests"`
	Errors           int         `json:"errors"`
	LatencyMS        Percentiles `json:"latency_ms"`
	DatabaseMS       Percentiles `json:"database_ms"`
	DatabaseObserved int         `json:"database_observed"`
	TotalMS          float64     `json:"total_ms"`
	SampleRequestIDs []string    `json:"sample_request_ids"`
	// Previous is the same shape in the compared deployment, when asked.
	Previous *ShapeStats `json:"previous,omitempty"`
	// ChangePercent is the p95 change against Previous (database time when
	// both have it, else gateway time).
	ChangePercent *float64 `json:"change_percent,omitempty"`
	Advice        *Advice  `json:"advice,omitempty"`

	durations, transactions []float64
}

// Key names a shape across deployments: the shape id already hashes the
// method, operation and structure.
func (s ShapeStats) Key() string { return s.ShapeID }

// P95 is the shape's database p95, or its gateway p95 without database
// timings.
func (s ShapeStats) P95() *float64 {
	if s.DatabaseMS.P95 != nil {
		return s.DatabaseMS.P95
	}
	return s.LatencyMS.P95
}

// Collector aggregates records by shape.
type Collector struct {
	Records  int `json:"records"`
	Shaped   int `json:"shaped_requests"`
	Unshaped int `json:"unshaped_requests"`
	Partial  string
	since    time.Time
	seen     map[string]bool
	shapes   map[string]*ShapeStats
}

// NewCollector keeps records at or after since (zero keeps all).
func NewCollector(since time.Time) *Collector {
	return &Collector{since: since, seen: map[string]bool{}, shapes: map[string]*ShapeStats{}}
}

// Observe adds one log line; false stops the read at the record bound.
func (c *Collector) Observe(content string) bool {
	if c.Records >= api.DataAPIDiagnosticsMaxRecords {
		return false
	}
	c.Records++
	record, ok, unshaped := ParseLine(content)
	if unshaped {
		c.Unshaped++
	}
	if !ok || record.Time.Before(c.since) || c.seen[record.RequestID] {
		return true
	}
	c.seen[record.RequestID] = true
	c.Add(record)
	return true
}

// Add counts one shaped record.
func (c *Collector) Add(r Record) {
	c.Shaped++
	stats := c.shapes[r.ShapeID]
	if stats == nil {
		stats = &ShapeStats{Operation: r.Operation, Kind: r.Kind, Method: r.Method, ShapeID: r.ShapeID, Shape: r.Shape, SampleRequestIDs: []string{}}
		c.shapes[r.ShapeID] = stats
	}
	stats.Requests++
	if r.Failed {
		stats.Errors++
	}
	stats.durations = append(stats.durations, r.DurationMS)
	if r.TransactionMS != nil {
		stats.transactions = append(stats.transactions, *r.TransactionMS)
		stats.DatabaseObserved++
		stats.TotalMS += *r.TransactionMS
	} else {
		stats.TotalMS += r.DurationMS
	}
	if len(stats.SampleRequestIDs) < 3 {
		stats.SampleRequestIDs = append(stats.SampleRequestIDs, r.RequestID)
	}
}

// Shapes returns every shape, ranked by order (SortTime by default).
func (c *Collector) Shapes(order string) []ShapeStats {
	out := make([]ShapeStats, 0, len(c.shapes))
	for _, stats := range c.shapes {
		s := *stats
		s.LatencyMS, s.DatabaseMS = percentiles(s.durations), percentiles(s.transactions)
		s.TotalMS = math.Round(s.TotalMS*1000) / 1000
		s.durations, s.transactions = nil, nil
		out = append(out, s)
	}
	Rank(out, order)
	return out
}

// Rank sorts shapes by order, then by shape id for a stable result.
func Rank(shapes []ShapeStats, order string) {
	value := func(s ShapeStats) float64 {
		switch order {
		case SortP95:
			if p := s.P95(); p != nil {
				return *p
			}
			return -1
		case SortRequests:
			return float64(s.Requests)
		}
		return s.TotalMS
	}
	sort.SliceStable(shapes, func(i, j int) bool {
		a, b := value(shapes[i]), value(shapes[j])
		if a != b {
			return a > b
		}
		return shapes[i].ShapeID < shapes[j].ShapeID
	})
}

// Compare attaches each shape's figures from an earlier deployment and the
// p95 change. Shapes new since then keep Previous nil.
func Compare(current, previous []ShapeStats) {
	before := map[string]ShapeStats{}
	for _, s := range previous {
		before[s.Key()] = s
	}
	for i := range current {
		prev, ok := before[current[i].Key()]
		if !ok {
			continue
		}
		prev.Previous, prev.Advice, prev.SampleRequestIDs = nil, nil, nil
		current[i].Previous = &prev
		now, then := current[i].DatabaseMS.P95, prev.DatabaseMS.P95
		if now == nil || then == nil {
			now, then = current[i].LatencyMS.P95, prev.LatencyMS.P95
		}
		if now != nil && then != nil && *then > 0 {
			change := math.Round((*now-*then)*1000 / *then) / 10
			current[i].ChangePercent = &change
		}
	}
}

func percentiles(samples []float64) Percentiles {
	if len(samples) == 0 {
		return Percentiles{}
	}
	sorted := append([]float64(nil), samples...)
	sort.Float64s(sorted)
	rank := func(p float64) *float64 {
		v := sorted[int(math.Ceil(p*float64(len(sorted))))-1]
		return &v
	}
	return Percentiles{P50: rank(.50), P95: rank(.95), P99: rank(.99)}
}
