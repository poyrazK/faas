package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"
)

// Every stop logs what its final drain shipped and lost: the process exits
// before the next metrics scrape, so the counters cannot tell it.
func TestRequestTelemetryFinalDrainLogsItsOutcome(t *testing.T) {
	for _, tc := range []struct {
		name    string
		fail    bool
		shipped float64
		lost    float64
		clean   bool
	}{
		{name: "delivered", shipped: 6, clean: true},
		{name: "apid unreachable", fail: true, lost: 6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			log := slog.New(slog.NewJSONHandler(&buf, nil))
			recorder := NewRequestTelemetryRecorder(RequestTelemetryConfig{Enabled: true, RingSize: 32}, nopLog())
			pub := NewRequestTelemetryPublisher(RequestTelemetryPublisherConfig{
				Enabled: true, FlushInterval: time.Hour, FlushBatchSize: 2, MaxRetries: 1, ShutdownTimeout: time.Second,
			}, recorder, func(ctx context.Context, rows []RequestTelemetryRow) error {
				if tc.fail {
					return errors.New("apid unavailable")
				}
				return ctx.Err()
			}, log)
			pub.Start(t.Context())
			for i := range 3 {
				row := makeRow()
				row.Count = i + 1
				recorder.RecordFromObserve(row)
			}
			pub.Stop()

			var line map[string]any
			for _, raw := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
				var entry map[string]any
				if json.Unmarshal([]byte(raw), &entry) == nil && entry["msg"] == "request telemetry final drain" {
					line = entry
				}
			}
			if line == nil {
				t.Fatalf("no final drain line in the log:\n%s", buf.String())
			}
			if line["shipped_requests"] != tc.shipped || line["lost_requests"] != tc.lost || line["refused_requests"] != float64(0) || line["clean"] != tc.clean {
				t.Fatalf("final drain line = %v, want shipped %v lost %v refused 0 clean %v", line, tc.shipped, tc.lost, tc.clean)
			}
		})
	}
}
