package apidserver_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/canary"
	"github.com/onebox-faas/faas/pkg/state"
)

// guardCutTelemetry answers windows starting at or after cutoff from after,
// so a test can tell whether the watch judged the requests before a config
// guard closed.
type guardCutTelemetry struct {
	*postReleaseTelemetry
	cutoff time.Time
	after  map[string]canary.HealthWindow
}

func (f *guardCutTelemetry) RequestTelemetryCircuitBreakerSummary(ctx context.Context, appID, deploymentID string, since, until time.Time) (int64, int64, float64, int64, float64, int64, int64, error) {
	if w, ok := f.after[deploymentID]; ok && !f.cutoff.IsZero() && !since.Before(f.cutoff) {
		f.reads++
		return w.Requests, w.ServerErrors, w.P95LatencyMS, w.ColdBootRequests, w.ColdBootP95LatencyMS, 0, 0, nil
	}
	return f.postReleaseTelemetry.RequestTelemetryCircuitBreakerSummary(ctx, appID, deploymentID, since, until)
}

// setCrashingVariable writes a guarded variable after the fixture's release
// was created (its CreatedAt is a second ahead) and returns the guard.
func setCrashingVariable(t *testing.T, f postReleaseFixture, slug string) state.ConfigGuard {
	t.Helper()
	time.Sleep(time.Until(f.release.CreatedAt) + 10*time.Millisecond)
	if rec := f.e.Do(t, http.MethodPut, "/v1/apps/"+slug+"/env/CRASH", api.PutAppEnvRequest{Value: "1"}, nil); rec.Code != http.StatusOK {
		t.Fatalf("guarded env write = %d %s", rec.Code, rec.Body)
	}
	guard, err := (*f.e.Store()).LatestConfigGuard(context.Background(), f.release.AppID, "default")
	if err != nil || !guard.LastChangeAt.After(f.release.CreatedAt) {
		t.Fatalf("guard after the write = %+v, %v; want one changed after the release (%s)", guard, err, f.release.CreatedAt)
	}
	return guard
}

// Prod hunt r85, rechecked on rc.391: the config guard restored a crashing
// variable, then the post-release watch rolled back the innocent code on the
// 5xx the variable caused. A watching guard owns the failure.
func TestPostReleaseWatchLeavesAConfigChangeToItsGuard(t *testing.T) {
	f := newPostReleaseFixture(t, "prw-guard", true, time.Minute)
	guard := setCrashingVariable(t, f, "prw-guard")
	if guard.Status != state.ConfigGuardWatching {
		t.Fatalf("guard status = %s, want watching", guard.Status)
	}
	f.telemetry.windows[f.release.ID] = canary.HealthWindow{Requests: 40, ServerErrors: 38, P95LatencyMS: 45}
	f.sweep(t)
	if got := f.read(t, f.release.ID); got.Status != state.DeployLive || got.LastAutoRollbackReason != "" {
		t.Fatalf("release under a watching config guard = %s %q, want it left live", got.Status, got.LastAutoRollbackReason)
	}
}

// After the guard restored the config, only the requests served since are
// the code's: healthy ones keep the release, failing ones still roll it back.
func TestPostReleaseWatchJudgesOnlyRequestsAfterARestoredGuard(t *testing.T) {
	for _, tc := range []struct {
		name       string
		after      canary.HealthWindow
		rolledBack bool
	}{
		{"recovered", canary.HealthWindow{Requests: 300, ServerErrors: 0, P95LatencyMS: 45}, false},
		{"still failing", canary.HealthWindow{Requests: 300, ServerErrors: 280, P95LatencyMS: 45}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPostReleaseFixture(t, "prw-restored", true, 3*time.Minute)
			guard := setCrashingVariable(t, f, "prw-restored")
			closedAt := time.Now().UTC().Add(-90 * time.Second)
			if closed, err := (*f.e.Store()).CloseConfigGuard(context.Background(), guard.ID, state.ConfigGuardRestored, []byte(`{}`), 0, closedAt); err != nil || !closed {
				t.Fatalf("close guard = %v, %v", closed, err)
			}
			f.telemetry.windows[f.release.ID] = canary.HealthWindow{Requests: 40, ServerErrors: 38, P95LatencyMS: 45}
			cut := &guardCutTelemetry{postReleaseTelemetry: f.telemetry, cutoff: closedAt.Add(-time.Second),
				after: map[string]canary.HealthWindow{f.release.ID: tc.after}}
			(*f.e.S()).SetPostReleaseTelemetry(cut)
			f.sweep(t)
			got := f.read(t, f.release.ID)
			if rolled := got.LastAutoRollbackReason != ""; rolled != tc.rolledBack {
				t.Fatalf("release after a restored guard = %s %q, want rolled back %v", got.Status, got.LastAutoRollbackReason, tc.rolledBack)
			}
		})
	}
}
