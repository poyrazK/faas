package canary

import (
	"errors"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestProgressionWaitsForCutoverGatesWithoutWorkerError(t *testing.T) {
	now := time.Now()
	for _, code := range []string{
		api.CodeRouteGateBlocked, api.CodeRouteHealthBlocked,
		api.CodeEventLossBudgetExceeded, api.CodeEventLossScanEmpty, api.CodeEventLossScanTruncated, "",
		api.CodeEventLossMinimumSamples, api.CodeEventLossObservationStale,
	} {
		store := &stubStore{rows: []CanaryRow{mirrorCleanRow(t, now)}, mirrorSummary: MirrorSummary{TotalInvocations: 2}}
		var advanceErr error = errors.New("unexpected transport failure")
		if code != "" {
			advanceErr = api.NewProblem(http.StatusConflict, code, "Cutover held", "")
		}
		apid := &stubAPID{err: advanceErr}
		prog := NewProgression(store, apid, nil, slog.Default())
		prog.Now = func() time.Time { return now }
		stats, err := prog.Once(t.Context())
		if err != nil || stats.Advanced != 0 {
			t.Fatalf("advance: %+v %v", stats, err)
		}
		switch code {
		case api.CodeRouteGateBlocked, api.CodeRouteHealthBlocked:
			if stats.SkippedRouteGate != 1 || stats.Errors != 0 {
				t.Fatalf("route gate %s counted as worker failure: %+v", code, stats)
			}
		case "":
			if stats.Errors != 1 {
				t.Fatalf("unexpected failure suppressed: %+v", stats)
			}
		default:
			if stats.SkippedEventLoss != 1 || stats.Errors != 0 {
				t.Fatalf("event loss hold %s counted as worker failure: %+v", code, stats)
			}
		}
	}
}
