package mcpmanagement

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"math/big"
	"slices"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// Transient, per management grant. Never persist request evidence or actions.
// Published frames are immutable. Native reads run outside the history lock.
const (
	incidentHistoryTTL   = 15 * time.Minute
	incidentScopeLimit   = 64
	incidentTrackLimit   = 2 * (api.DebugRouteDiscoveryLimit + 2)
	incidentRecheckLimit = 2
)

type incidentScope struct {
	AppID, ProjectID, EnvironmentID, Scope string
}

type incidentMeasurement struct {
	WindowEnd    time.Time `json:"window_end"`
	RequestCount int64     `json:"request_count"`
	ServerErrors int64     `json:"server_errors,omitempty"`
	P95MS        int       `json:"p95_ms,omitempty"`
}

// impact is only used for measurements with sufficient request volume.
func (m incidentMeasurement) impact(latency bool) float64 {
	if latency {
		return float64(m.P95MS)
	}
	return 100 * float64(m.ServerErrors) / float64(m.RequestCount)
}

// Use exact request fractions so that a change of precisely five percentage
// points survives subtraction. Request totals may differ or overflow int64
// when multiplied together. Both measurements have sufficient traffic.
func (m incidentMeasurement) materialRateChange(ref incidentMeasurement) bool {
	var current, previous, threshold big.Rat
	current.SetFrac64(m.ServerErrors, m.RequestCount)
	previous.SetFrac64(ref.ServerErrors, ref.RequestCount)
	threshold.SetFrac64(api.AppHealthWarningErrorRatePct, 100)
	current.Sub(&current, &previous)
	return current.Abs(&current).Cmp(&threshold) >= 0
}

// Keep the last material change distinct from the rolling comparison
// reference. A later escalation can return to exactly the same impact.
type incidentChange struct {
	WindowEnd time.Time
	Impact    float64
}

type incidentTrack struct {
	kind        string
	route       api.DebugRouteSelector
	last        incidentMeasurement // most recent confirmed signal, including low-volume outages
	quantified  incidentMeasurement // latest sample large enough to compare rates or latency
	reference   incidentMeasurement
	baselineP95 int
	anchor      incidentChange
	checked     time.Time
}

type incidentFrame struct {
	scope             incidentScope
	end, previousEnd  time.Time
	seq, previousSeq  uint64
	samples           []incidentSignal // direct measurements without capture actions or derived history
	releases          []string
	previous, current map[string]incidentTrack
	followUp          []incidentSignal
	healthCheck       string
}

type incidentHistory struct {
	mu     sync.Mutex
	seq    uint64
	frames map[incidentScope]*incidentFrame
}

// Order observations when they read history, before the asynchronous
// authorization check. Two reads of a closed minute may have different counts.
func (h *incidentHistory) begin(f *incidentFrame) *incidentFrame {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.seq++
	f.seq = h.seq
	return h.frames[f.scope]
}

// Reconcile an authorized response before delivery. A later commit can
// correct cached history but cannot change an already delivered response.
func (h *incidentHistory) commitScan(frame *incidentFrame, out *incidentSignals) {
	if frame == nil {
		return
	}
	h.reconcile(frame, out)
	out.FollowUp = frame.followUp
	for _, s := range out.FollowUp {
		if s.Trend == "inconclusive" {
			out.Partial = true
			if out.Status == "no_signals" {
				out.Status = "inconclusive"
			}
		} else if s.Trend != "resolved" {
			out.Status = "detected"
		}
	}
}

func (f *incidentFrame) newerThanBaseline(gap *incidentFrame) bool {
	return f.end.After(gap.previousEnd) || f.end.Equal(gap.previousEnd) && f.seq > gap.previousSeq
}

func (h *incidentHistory) reconcile(frame *incidentFrame, pending *incidentSignals) {
	if frame == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.frames == nil {
		h.frames = make(map[incidentScope]*incidentFrame)
	}
	if prior := h.frames[frame.scope]; prior != nil {
		sameRelease := slices.Equal(prior.releases, frame.releases)
		if prior.end.After(frame.end) || prior.end.Equal(frame.end) && prior.seq > frame.seq {
			// A late read may fill a gap or establish an intervening release
			// change. Never rewind the latest minute or edit a published frame.
			if !frame.newerThanBaseline(prior) {
				return
			}
			newer := *prior
			prior, frame = frame, &newer
			pending = nil // The newer response was already delivered.
		}
		switch {
		case !sameRelease:
			// A pending A scan may still carry A's old measurements after
			// another reader confirmed B. Keep only what this scan observed.
			frame.previous, frame.previousEnd, frame.previousSeq = nil, prior.end, prior.seq
			frame.current = make(map[string]incidentTrack)
			frame.followUp = nil
			frame.replaySamples(pending)
		case prior.end.Equal(frame.end) || prior.newerThanBaseline(frame):
			frame.mergeOverlap(prior, pending)
		}
	}
	if len(h.frames) >= incidentScopeLimit && h.frames[frame.scope] == nil {
		var oldest *incidentFrame
		for _, f := range h.frames {
			if oldest == nil || f.end.Before(oldest.end) {
				oldest = f
			}
		}
		delete(h.frames, oldest.scope)
	}
	h.frames[frame.scope] = frame
}

// Refresh the pending response and cache together. Replaying an already
// published minute uses detached samples and never edits a reader's findings.
func (f *incidentFrame) replaySamples(pending *incidentSignals) {
	if pending != nil {
		for i := range pending.Findings {
			f.observe(&pending.Findings[i], true)
		}
		return
	}
	for _, sample := range f.samples {
		f.observe(&sample, true)
	}
}

// During reconciliation two bounded frames can briefly exceed the track
// limit. Keep the latest reader's direct evidence, then the most recent
// retained measurements. Break ties by ID independently of map iteration.
func (f *incidentFrame) trimHistory() {
	if len(f.current) <= incidentTrackLimit {
		return
	}
	direct := make(map[string]bool, len(f.samples))
	for _, sample := range f.samples {
		direct[sample.IncidentID] = true
	}
	ids := slices.Collect(maps.Keys(f.current))
	slices.SortFunc(ids, func(a, b string) int {
		if direct[a] != direct[b] {
			if direct[a] {
				return -1
			}
			return 1
		}
		return cmp.Or(f.current[b].last.WindowEnd.Compare(f.current[a].last.WindowEnd), cmp.Compare(a, b))
	})
	for _, id := range ids[incidentTrackLimit:] {
		delete(f.current, id)
	}
}

// A scan can finish after another scan has committed a newer baseline.
// Even a complete ranking cannot resolve a route the reader did not yet
// know to recheck. Never mutate a previously published response.
func (f *incidentFrame) mergeOverlap(prior *incidentFrame, pending *incidentSignals) {
	if prior.end.Equal(f.end) {
		f.previous, f.previousEnd, f.previousSeq = prior.previous, prior.previousEnd, prior.previousSeq
		if pending == nil && len(f.followUp) == 0 {
			f.followUp = prior.followUp
		}
	} else {
		f.previous, f.previousEnd, f.previousSeq = prior.current, prior.end, prior.seq
	}
	current := maps.Clone(prior.current)
	maps.DeleteFunc(current, func(_ string, t incidentTrack) bool {
		return f.end.Sub(t.last.WindowEnd) > incidentHistoryTTL ||
			t.route.Method == "" && f.healthCheck == "clear"
	})
	// A late failure may have moved the start of the recovery window.
	// Reconcile on a copy: a prior reader may still be using its response.
	f.followUp = slices.Clone(f.followUp)
	if pending == nil {
		// A late commit replays the already published frame on a private map.
		f.current = maps.Clone(f.current)
	}
	for i, s := range f.followUp {
		if s.activeRecheck() {
			// An exact read is a measurement too. Use the reconciled preceding
			// minute, never this minute's cached result, as its comparison.
			t, known := f.previous[s.IncidentID]
			if known && (f.end.Sub(t.last.WindowEnd) < api.AppHealthMetricsWindow ||
				t.kind == "route_latency" && s.BeforeP95MS != t.baselineP95) {
				f.followUp[i] = f.deferredRoute(s.IncidentID, t)
				f.current[s.IncidentID] = t
			} else {
				f.observeRecheck(&f.followUp[i])
			}
			continue
		}
		t, known := current[s.IncidentID]
		if fresh, ok := f.current[s.IncidentID]; ok && fresh.last.WindowEnd.Equal(f.end) {
			t, known = fresh, true
		}
		if !known {
			continue
		}
		if s.Previous != nil && *s.Previous == t.last {
			if s.Trend == "inconclusive" {
				continue
			}
			if f.end.Sub(t.last.WindowEnd) >= api.AppHealthMetricsWindow &&
				(t.kind != "route_latency" || s.BeforeP95MS == t.baselineP95) {
				delete(current, s.IncidentID)
				continue
			}
		}
		f.followUp[i] = f.deferredRoute(s.IncidentID, t)
	}
	for id, track := range f.current {
		prev, known := current[id]
		if track.last.WindowEnd.Equal(f.end) {
			current[id] = track
		} else if known && track.checked.After(prev.checked) {
			prev.checked = track.checked
			current[id] = prev
		}
	}
	collected := f.current
	f.current = current
	f.replaySamples(pending)
	f.trimHistory()
	if pending == nil || len(f.releases) != 1 {
		return
	}
	// The scan could not check a route that became known while it was
	// in flight. Do not report a clean scan or do network I/O under the lock.
	for _, id := range slices.Sorted(maps.Keys(f.current)) {
		t := f.current[id]
		if _, known := collected[id]; known || t.route.Method == "" || !pending.canRecheck(t) {
			continue
		}
		if !slices.ContainsFunc(f.followUp, func(s incidentSignal) bool { return s.IncidentID == id }) {
			f.followUp = append(f.followUp, f.deferredRoute(id, t))
		}
	}
}

func (out *incidentSignals) canRecheck(t incidentTrack) bool {
	return !out.Partial || t.kind == "route_5xx" && out.recheckErrors && !out.sparseErrors[t.route] ||
		t.kind == "route_latency" && out.recheckLatency
}

func (f *incidentFrame) deferredRoute(id string, t incidentTrack) incidentSignal {
	reason := "awaiting_full_window"
	if f.end.Sub(t.last.WindowEnd) >= api.AppHealthMetricsWindow {
		reason = "recheck_deferred"
	}
	return incidentSignal{IncidentID: id, Kind: t.kind, Route: &t.route,
		Trend: "inconclusive", Severity: "unknown", NextAction: "rescan", Previous: &t.last, Reason: reason}
}

func (f *incidentFrame) id(s incidentSignal) string {
	// Only fixed strings and validated selectors enter this correlation key.
	b, _ := json.Marshal([]any{f.scope, f.releases, s.Kind, s.Route, s.DeploymentID})
	sum := sha256.Sum256(b)
	return fmt.Sprintf("sig_%x", sum[:16])
}

func (s incidentSignal) activeRecheck() bool {
	return s.Reason == "http_5xx_threshold_met" || s.Reason == "p95_above_recovery_target"
}

func (f *incidentFrame) observeRecheck(s *incidentSignal) {
	f.observe(s, true)
	s.NextAction = "verify_recovery"
}

// A total outage can meet the native failure threshold before the route
// has enough traffic for a rate comparison.
func (s incidentSignal) sparseOutage() bool {
	return s.Kind == "route_5xx" && s.RequestCount < api.AppHealthMinRequests &&
		s.ServerErrors == s.RequestCount && s.ServerErrors >= api.AppHealthMinServerErrors
}

// Compare rates rather than raw volumes. Keep an anchor across small movements
// so gradual deterioration is visible without alerting on every counter change.
func (f *incidentFrame) observe(s *incidentSignal, comparable bool) {
	s.IncidentID = f.id(*s)
	s.Previous, s.anchor = nil, incidentChange{}
	s.Severity, s.Trend, s.NextAction = "unknown", "new", "capture"
	prev, known := f.previous[s.IncidentID]
	if f.end.Sub(prev.last.WindowEnd) > incidentHistoryTTL {
		known = false
	}
	t := incidentTrack{kind: s.Kind, baselineP95: s.BeforeP95MS,
		last: incidentMeasurement{WindowEnd: f.end, RequestCount: s.RequestCount, ServerErrors: s.ServerErrors, P95MS: s.P95MS}}
	if s.Route != nil {
		t.route = *s.Route
	}
	minimum := int64(api.AppHealthMinRequests)
	if s.Kind == "route_latency" {
		minimum = api.RouteHealthMinLatencyRequests
	}
	quantified := s.RequestCount >= minimum
	if !comparable || len(f.releases) != 1 || (s.Route != nil || s.Kind == api.AppHealthTriageRequestErrors) && !quantified {
		s.Trend = "inconclusive"
		if comparable && len(f.releases) == 1 && s.sparseOutage() {
			// Restart the recovery window without moving or renewing the
			// comparison sample. The first observation may itself be sparse.
			if known {
				t.quantified, t.reference, t.anchor = prev.quantified, prev.reference, prev.anchor
			}
			f.current[s.IncidentID] = t
		} else if known {
			f.current[s.IncidentID] = prev
		}
		return
	}
	if quantified && f.end.Sub(prev.quantified.WindowEnd) > incidentHistoryTTL {
		known = false
	}
	if known {
		s.Trend = "stable"
	}
	if quantified {
		latency := s.Kind == "route_latency"
		value := t.last.impact(latency)
		critical := value >= api.AppHealthUnhealthyErrorRatePct
		if latency {
			if known {
				t.baselineP95 = prev.baselineP95
			}
			critical = s.P95MS >= 2*t.baselineP95 && s.P95MS-t.baselineP95 >= api.RouteHealthLatencyDeltaMS
		}
		s.Severity = "warning"
		if critical {
			s.Severity = "critical"
		}
		t.anchor = incidentChange{WindowEnd: f.end, Impact: value}
		t.quantified, t.reference = t.last, t.last
		if known && prev.quantified.RequestCount >= minimum {
			// Continuous reads keep last fresh, but small movements can
			// leave the comparison reference much older than the TTL.
			ref := prev.reference
			if f.end.Sub(ref.WindowEnd) > incidentHistoryTTL {
				ref = prev.quantified
			}
			prior := ref.impact(latency)
			var changed bool
			if latency {
				changed = math.Abs(value-prior) >= max(api.RouteHealthLatencyDeltaMS, prior*0.2)
			} else {
				changed = t.last.materialRateChange(ref)
			}
			switch {
			case !changed:
				t.anchor = prev.anchor // rebasing alone should not notify
				t.reference = ref
			case value > prior:
				s.Trend = "worsening"
			default:
				s.Trend = "improving"
			}
			s.Previous = &ref
		}
		if critical || s.Trend == "worsening" {
			s.NextAction = "capture_now"
		}
	}
	s.anchor = t.anchor
	f.current[s.IncidentID] = t
}

func (m *management) trackIncidentSignals(ctx context.Context, out *incidentSignals, args appArgs) (*incidentFrame, error) {
	key := incidentScope{out.AppID, out.ProjectID, out.EnvironmentID, out.Scope}
	f := &incidentFrame{scope: key, end: out.WindowEnd, releases: slices.Clone(out.ServingDeploymentIDs), current: make(map[string]incidentTrack)}
	last := m.incidentHistory.begin(f)
	stale := last != nil && last.end.After(f.end)
	same := false
	if last != nil && !stale {
		f.previousEnd, f.previousSeq = last.end, last.seq
	}
	if last != nil && !stale && slices.Equal(last.releases, f.releases) {
		f.previous = last.current
		same = last.end.Equal(f.end)
		if same {
			// A poll, per-recipient authorization recheck and resource reread
			// can all see this minute. Use the same preceding window for each.
			f.previous, f.previousEnd, f.previousSeq = last.previous, last.previousEnd, last.previousSeq
		}
	}
	for i := range out.Findings {
		f.observe(&out.Findings[i], !stale)
		if out.Findings[i].Trend == "inconclusive" {
			out.Partial = true
			if !out.Findings[i].sparseOutage() {
				continue
			}
		}
		s := out.Findings[i]
		f.samples = append(f.samples, incidentSignal{
			IncidentID: s.IncidentID, Kind: s.Kind, Route: s.Route, DeploymentID: s.DeploymentID,
			RequestCount: s.RequestCount, ServerErrors: s.ServerErrors, P95MS: s.P95MS, BeforeP95MS: s.BeforeP95MS,
		})
	}
	// An expired or unverifiable health result cannot establish a
	// release change. Keep the last confirmed frame and its original TTL.
	if stale || len(f.releases) == 0 {
		return nil, nil
	}
	for _, check := range out.Checks {
		if check.Signal == "health" {
			f.healthCheck = check.Status
			break
		}
	}
	if len(f.releases) != 1 {
		return f, nil
	}
	type missing struct {
		id    string
		track incidentTrack
	}
	var absent []missing
	for id, t := range f.previous {
		if _, ok := f.current[id]; ok || f.end.Sub(t.last.WindowEnd) > incidentHistoryTTL {
			continue
		}
		if t.route.Method == "" {
			// The release can be known while its health metrics are missing.
			// Keep the original sample silently, without renewing its TTL.
			if f.healthCheck == "inconclusive" && len(f.current) < incidentTrackLimit {
				f.current[id] = t
			}
			continue
		}
		absent = append(absent, missing{id, t})
	}
	// Rotate a bounded set of exact reads, oldest attempt first. Never fan out
	// across every route on a single scan.
	slices.SortFunc(absent, func(a, b missing) int {
		if n := a.track.checked.Compare(b.track.checked); n != 0 {
			return n
		}
		return cmp.Compare(a.id, b.id)
	})
	rechecks := 0
	readCtx, cancel := context.WithTimeout(ctx, api.MCPIncidentSectionTimeout)
	defer cancel()
	for _, a := range absent {
		if len(f.current) >= incidentTrackLimit {
			break
		}
		t := a.track
		if !out.canRecheck(t) {
			// Keep unverified history silent on gaps, backoff and denials.
			f.current[a.id] = t
			continue
		}
		if same {
			if i := slices.IndexFunc(last.followUp, func(s incidentSignal) bool { return s.IncidentID == a.id }); i >= 0 {
				f.followUp = append(f.followUp, last.followUp[i])
				if kept, ok := last.current[a.id]; ok {
					f.current[a.id] = kept
				}
				continue
			}
		}
		s := f.deferredRoute(a.id, t)
		if s.Reason == "recheck_deferred" {
			if rechecks < incidentRecheckLimit && readCtx.Err() == nil {
				rechecks++
				t.checked = f.end
				if err := m.recheckIncident(readCtx, args, out, &s, t); err != nil {
					if recoveryReadBlocked(err) {
						return nil, err
					}
					rechecks = incidentRecheckLimit // Honor transient read backoff.
				}
			}
		}
		if s.activeRecheck() {
			// A top-route scan may have selected another route. A direct
			// measurement can still establish deterioration of the original.
			f.observeRecheck(&s)
		} else if s.Trend != "resolved" {
			f.current[a.id] = t
		}
		f.followUp = append(f.followUp, s)
	}
	out.FollowUp = f.followUp
	return f, nil
}

// Disappearing from a ranked list is not recovery. Check the same release,
// route and environment in a non-overlapping window using aggregate reads.
func (m *management) recheckIncident(ctx context.Context, args appArgs, out *incidentSignals, s *incidentSignal, t incidentTrack) error {
	opts := api.DebugRouteRecoveryOptions{}
	if t.kind == "route_latency" {
		opts.Signal = "latency"
	}
	s.Reason = "evidence_unavailable"
	e, err := m.client.GetAppDebugRouteRecoveryWithOptions(ctx, args.App, args.Environment, t.route, out.WindowEnd, opts)
	if err != nil {
		return err
	}
	if !routeEvidenceMatches(e, out.AppID, out.Scope, out.ProjectID, out.EnvironmentID, t.route, out.WindowEnd, out.ServingDeploymentIDs) {
		return nil
	}
	o := observeRecoveryRoute(e)
	if o == nil {
		return nil
	}
	s.RequestCount = o.RequestCount
	if t.kind == "route_latency" {
		if !validRecoveryLatencyMeasurement(e) || t.baselineP95 <= 0 {
			return nil
		}
		s.P95MS, s.BeforeP95MS = e.Latency.P95MS, t.baselineP95
		if o.RequestCount < api.RouteHealthMinLatencyRequests {
			s.Reason = "insufficient_traffic"
			return nil
		}
		if s.P95MS > routeLatencyTarget(t.baselineP95) {
			s.Reason = "p95_above_recovery_target"
			return nil
		}
		s.Reason = "p95_within_recovery_target"
	} else {
		s.ServerErrors = o.ServerErrors
		check := RecoveryVerification{Current: o}
		check.assessCounts()
		s.Reason = check.Reason
		if check.Verdict != "recovered" {
			return nil
		}
	}
	s.Trend, s.Severity, s.NextAction = "resolved", "clear", "verify_recovery"
	return nil
}
