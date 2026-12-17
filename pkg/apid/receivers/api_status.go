package receivers

import (
	"time"

	apidpb "github.com/onebox-faas/faas/api/proto/onebox/faas/apid/v1"
	"github.com/onebox-faas/faas/pkg/apistatus"
)

// APIStatus counts each newly applied consumer usage event into its app's
// call status (ADR-20261209184217 §2). It is a RequestTelemetryOption; nil
// leaves status off.
type APIStatus struct {
	agg *apistatus.Aggregator
}

// NewAPIStatus counts into agg.
func NewAPIStatus(agg *apistatus.Aggregator) *APIStatus { return &APIStatus{agg: agg} }

func (s *APIStatus) applyRequestTelemetry(r *requestTelemetryReceiver) { r.apiStatus = s }

// add counts one applied event. Events from older gateways carry no outcome
// and are not counted, so their calls never read as answered.
func (s *APIStatus) add(req *apidpb.ConsumerUsageEvent) {
	if s == nil || s.agg == nil || req.GetStatusOutcome() == "" {
		return
	}
	s.agg.Add(apistatus.Call{
		AccountID: req.GetAccountId(), AppID: req.GetAppId(),
		At:      time.UnixMilli(req.GetWindowStartUnixMs()).UTC(),
		Outcome: req.GetStatusOutcome(), LatencyMS: int(req.GetLatencyMs()),
	})
}
