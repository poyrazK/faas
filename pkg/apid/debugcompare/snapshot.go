package debugcompare

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

const (
	SnapshotMaxEvidenceBytes = 768 << 10
	SnapshotMaxRequestBytes  = 2 << 20
	snapshotSettledSuffix    = "-settled"
)

// SnapshotProof binds the comparison, its observation time and whether raw
// delivery was verified before the statistics were read.
// Saving requires current app write authority in addition to this proof.
func SnapshotProof(key []byte, out api.DebugCompareResponse, now time.Time, settled bool) string {
	if len(key) == 0 || out.AppID == "" || out.Source == out.Mirror {
		return ""
	}
	if _, _, ok := SnapshotWindows(out); !ok {
		return ""
	}
	raw, err := snapshotComparisonJSON(out)
	if err != nil || len(raw) > SnapshotMaxEvidenceBytes {
		return ""
	}
	stamp := strconv.FormatInt(now.Unix(), 10)
	if settled {
		stamp += snapshotSettledSuffix
	}
	return stamp + "." + base64.RawURLEncoding.EncodeToString(snapshotMAC(key, stamp, raw))
}

func PrepareSnapshot(key []byte, appID string, req api.SaveReleasePerformanceSnapshotRequest, now time.Time) (api.ReleasePerformanceSnapshotSummary, []byte, error) {
	out := req.Comparison
	appUUID, appErr := uuid.Parse(appID)
	observed, settled, ok := verifySnapshotProof(key, out, now)
	if appErr != nil || !ok || out.AppID != appID || out.Source == out.Mirror || out.TraceBreakdown != nil {
		return api.ReleasePerformanceSnapshotSummary{}, nil, errors.New("save a verified performance comparison for this app")
	}
	baseline, target, ok := SnapshotWindows(out)
	if !ok {
		return api.ReleasePerformanceSnapshotSummary{}, nil, errors.New("the comparison has no verified windows")
	}
	out.SnapshotProof = ""
	evidence := api.ReleasePerformanceSnapshotEvidence{Comparison: out, TraceBreakdowns: []api.DebugCompareTraceBreakdown{}}
	routes := make(map[string]api.DebugCompareRouteStats, len(out.Routes))
	for _, row := range out.Routes {
		routes[row.Route] = row
	}
	for _, trace := range req.TraceComparisons {
		if _, _, ok := verifySnapshotProof(key, trace, now); !ok ||
			!snapshotTraceMatches(out, trace, baseline, target) {
			return api.ReleasePerformanceSnapshotSummary{}, nil, errors.New("trace breakdown must come from the same comparison windows and traffic cohort")
		}
		route, ok := routes[trace.RouteFilter]
		if !ok {
			return api.ReleasePerformanceSnapshotSummary{}, nil, errors.New("trace breakdown route is outside the comparison or was included more than once")
		}
		breakdown := *trace.TraceBreakdown
		if breakdown.Baseline.RetainedSlowRequests != slowRequestCount(route.SourceSlowRequests) ||
			breakdown.Target.RetainedSlowRequests != slowRequestCount(route.MirrorSlowRequests) {
			return api.ReleasePerformanceSnapshotSummary{}, nil, errors.New("trace breakdown slow-request counts differ from the comparison. Reload the comparison and trace breakdown before saving")
		}
		delete(routes, trace.RouteFilter)
		evidence.TraceBreakdowns = append(evidence.TraceBreakdowns, breakdown)
	}
	sort.Slice(evidence.TraceBreakdowns, func(i, j int) bool { return evidence.TraceBreakdowns[i].Route < evidence.TraceBreakdowns[j].Route })
	raw, err := json.Marshal(evidence)
	if err != nil || len(raw) > SnapshotMaxEvidenceBytes {
		return api.ReleasePerformanceSnapshotSummary{}, nil, errors.New("the performance snapshot exceeds the evidence size limit")
	}
	digest := sha256.Sum256(raw)
	identity := digest[:]
	status := api.ReleasePerformanceEvidenceInsufficient
	minimum := int64(1)
	if out.RolloutStage != nil {
		minimum = max(minimum, out.RolloutStage.MinimumRequests)
	}
	if settled && hasComparableRoute(out.Routes, minimum) {
		status = api.ReleasePerformanceEvidenceAvailable
		// Identical statistics can be observed again after delivery settles.
		// The verified observation can be saved alongside the earlier one.
		identity = append([]byte("settled\x00"), identity...)
	}
	return api.ReleasePerformanceSnapshotSummary{
		ID: uuid.NewSHA1(appUUID, identity).String(), BaselineDeploymentID: out.Source,
		TargetDeploymentID: out.Mirror, ObservedAt: observed, EvidenceStatus: status,
	}, raw, nil
}

func slowRequestCount(count *int64) int64 {
	if count == nil {
		return 0
	}
	return *count
}

func snapshotTraceMatches(base, trace api.DebugCompareResponse, before, after api.DebugCompareInterval) bool {
	tb, ta, ok := SnapshotWindows(trace)
	return ok && trace.AppID == base.AppID && trace.Source == base.Source && trace.Mirror == base.Mirror &&
		trace.TraceBreakdown != nil && trace.RouteFilter != "" && trace.TraceBreakdown.Route == trace.RouteFilter &&
		trace.TraceBreakdown.SlowRequestThresholdMS == base.SlowRequestThresholdMS &&
		tb == before && ta == after && snapshotCohort(base) == snapshotCohort(trace)
}

func snapshotCohort(out api.DebugCompareResponse) string {
	if out.RolloutStage != nil && out.RolloutStage.Stage != nil {
		return "rollout:" + out.RolloutStage.Stage.ID
	}
	if out.BeforeAfter != nil {
		return out.BeforeAfter.Source + ":" + out.BeforeAfter.CutoverAt
	}
	return "shared"
}

func SnapshotWindows(out api.DebugCompareResponse) (api.DebugCompareInterval, api.DebugCompareInterval, bool) {
	before := api.DebugCompareInterval{Start: out.WindowStart, End: out.WindowEnd}
	after := before
	switch {
	case out.RolloutStage != nil:
		if out.RolloutStage.Stage == nil || out.RolloutStage.Stage.ID == "" || out.RolloutStage.Window == nil {
			return before, after, false
		}
		window := out.RolloutStage.Window
		before = api.DebugCompareInterval{Start: window.Start, End: window.End}
		after = before
	case out.BeforeAfter != nil:
		pair := out.BeforeAfter
		before = api.DebugCompareInterval{Start: pair.BaselineWindow.Start, End: pair.BaselineWindow.End}
		after = api.DebugCompareInterval{Start: pair.TargetWindow.Start, End: pair.TargetWindow.End}
	}
	for _, window := range []api.DebugCompareInterval{before, after} {
		start, startErr := time.Parse(time.RFC3339Nano, window.Start)
		end, endErr := time.Parse(time.RFC3339Nano, window.End)
		if startErr != nil || endErr != nil || !start.Before(end) {
			return before, after, false
		}
	}
	return before, after, true
}

func verifySnapshotProof(key []byte, out api.DebugCompareResponse, now time.Time) (time.Time, bool, bool) {
	stamp, proof, found := strings.Cut(out.SnapshotProof, ".")
	timestamp, settled := strings.CutSuffix(stamp, snapshotSettledSuffix)
	seconds, timeErr := strconv.ParseInt(timestamp, 10, 64)
	observed := time.Unix(seconds, 0).UTC()
	signature, signatureErr := base64.RawURLEncoding.DecodeString(proof)
	if len(key) == 0 || !found || timeErr != nil || signatureErr != nil || seconds <= 0 || observed.After(now.Add(time.Minute)) {
		return time.Time{}, false, false
	}
	raw, err := snapshotComparisonJSON(out)
	return observed, settled, err == nil && hmac.Equal(signature, snapshotMAC(key, stamp, raw))
}

func snapshotComparisonJSON(out api.DebugCompareResponse) ([]byte, error) {
	out.SnapshotProof = ""
	return json.Marshal(out)
}

func snapshotMAC(key []byte, stamp string, raw []byte) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte("gregale.release-performance-snapshot.v1\x00" + stamp + "\x00"))
	_, _ = mac.Write(raw)
	return mac.Sum(nil)
}
