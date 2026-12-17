package apidserver

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/routeprobe"
	"github.com/onebox-faas/faas/pkg/state"
)

type preparedRollbackSender struct {
	check func(string, string, string, string, string) (int, bool, error)
}

func (preparedRollbackSender) Configured() bool { return true }
func (preparedRollbackSender) Probe(context.Context, string, string, string, string, string) (routeprobe.Outcome, error) {
	return routeprobe.Unattributed, nil
}
func (s preparedRollbackSender) ProbeStatus(_ context.Context, slug, id, token, method, path string) (int, bool, error) {
	return s.check(slug, id, token, method, path)
}

func TestCheckedRollbackSweepReservesTimeForProbeAndWrite(t *testing.T) {
	probe := api.RollbackProbeRoundTimeout(api.ReleaseProbePathsMax)
	if checkedRollbackSweepTimeout()-probe < 2*checkedRollbackCheckTimeout {
		t.Fatalf("sweep budget %s leaves too little time around a %s probe round", checkedRollbackSweepTimeout(), probe)
	}
}

func TestCheckedRollbackProbesLeaveOtherOperationsRunnable(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	probes := checkedRollbackPool{timeout: checkedRollbackSweepTimeout()}
	defer probes.workers.Wait()
	defer cancel()
	slowStarted := make(chan struct{})
	probes.start(ctx, api.RollbackOperation{ID: "slow"}, func(_ context.Context, ctx context.Context, _ api.RollbackOperation) {
		close(slowStarted)
		<-ctx.Done()
	})
	select {
	case <-slowStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("first probe never started")
	}

	fastDone := make(chan struct{})
	probes.start(ctx, api.RollbackOperation{ID: "slow"}, func(context.Context, context.Context, api.RollbackOperation) {
		t.Error("started a second probe for the same operation")
	})
	probes.start(ctx, api.RollbackOperation{ID: "fast"}, func(context.Context, context.Context, api.RollbackOperation) {
		close(fastDone)
	})
	select {
	case <-fastDone:
	case <-time.After(5 * time.Second):
		t.Fatal("unrelated probe was blocked by the first operation")
	}
}

func TestCodeRollbackHealthPrepared(t *testing.T) {
	old := routeProbeChallengeDelay
	routeProbeChallengeDelay = 0
	t.Cleanup(func() { routeProbeChallengeDelay = old })
	for _, tc := range []struct {
		name       string
		status     int
		attributed bool
		failure    string
	}{
		{"pass", 204, true, ""},
		{"unattributed", 200, false, "rollback_pre_cutover_unavailable"},
		{"redirect", 302, true, "rollback_pre_cutover_http_error"},
		{"unhealthy", 503, true, "rollback_pre_cutover_http_error"},
		{"superseded", 200, true, ""},
		{"changed_visibility", 204, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, app, deploy := codeRollbackHealthFixture(t, []string{"/ready", "/orders"})
			target, current := deploy(), deploy()
			ctx := t.Context()
			path := "/v1/apps/" + app.Slug + "/rollback"
			req := api.RollbackRequest{VerifyBeforeCutover: true, TargetDeploymentID: &target.ID, ExpectedCurrentDeploymentID: &current.ID}
			if r := e.do(t, http.MethodPost, path, req, nil); r.Code != 400 {
				t.Fatalf("missing --verify: %d %s", r.Code, r.Body)
			}
			req.Verify = true
			if r := e.do(t, http.MethodPost, path, req, nil); r.Code != 503 {
				t.Fatalf("missing probe client: %d %s", r.Code, r.Body)
			}
			var seen []string
			e.s.WithRouteProbes(preparedRollbackSender{check: func(slug, id, token, method, path string) (int, bool, error) {
				if slug != app.Slug || id != target.ID || token == "" || method != http.MethodGet {
					t.Errorf("incorrect deployment probe %q %q %q", slug, id, method)
				}
				d, err := e.store.DeploymentByID(ctx, target.ID)
				if err != nil || d.TrafficPercent != 0 {
					t.Errorf("probed with customer traffic: %d %v", d.TrafficPercent, err)
				}
				seen = append(seen, path)
				if path == "/ready" {
					return 200, true, nil
				}
				return tc.status, tc.attributed, nil
			}})
			response := e.do(t, http.MethodPost, path, req, nil)
			var result api.DeploymentResponse
			if response.Code != 202 || json.Unmarshal(response.Body.Bytes(), &result) != nil || result.RollbackOperation == nil || result.RollbackOperation.PreCutoverHealth == nil || result.RollbackOperation.PreCutoverHealth.Status != "pending" {
				t.Fatalf("admit %d %s", response.Code, response.Body)
			}
			read := func() api.RollbackOperation {
				t.Helper()
				resp := e.do(t, http.MethodGet, path+"s/"+result.RollbackOperation.ID, nil, nil)
				var op api.RollbackOperation
				if resp.Code != 200 || json.Unmarshal(resp.Body.Bytes(), &op) != nil || op.PreCutoverHealth == nil {
					t.Fatalf("read %d %s", resp.Code, resp.Body)
				}
				return op
			}
			sweep := func() api.RollbackOperation {
				t.Helper()
				if err := e.s.checkedRollbackSweep(ctx); err != nil {
					t.Fatal(err)
				}
				return read()
			}
			if err := e.store.MarkDeploymentLive(ctx, target.ID); err != nil {
				t.Fatal(err)
			}
			prepared := sweep()
			h := prepared.PreCutoverHealth
			assertPromotionWeights(t, e, target, current, 100)
			if !slices.Equal(seen, []string{"/ready", "/orders"}) || len(h.Probes) != 2 || prepared.AuditID != "" || prepared.Verification.Current != nil {
				t.Fatalf("prepared %+v, paths %v", prepared, seen)
			}
			if tc.failure != "" {
				if prepared.Code != tc.failure || prepared.Status != "failed" || h.Status != "failed" || prepared.PassedPreCutover() {
					t.Fatalf("failure %+v %+v", prepared, h)
				}
				if !tc.attributed && h.Probes[1].ObservedDeploymentID != "" {
					t.Fatal("accepted unattributed response")
				}
				sweep()
				assertPromotionWeights(t, e, target, current, 100)
				return
			}
			if !prepared.PassedPreCutover() {
				t.Fatalf("unverified target %+v", h)
			}
			switch tc.name {
			case "pass":
				// A lost worker and an expired success must both stop before routing.
				for _, phase := range []string{"checking", "passed"} {
					stale, oldCheck := prepared, *h
					expired := time.Now().UTC().Add(-state.RollbackPreCutoverWindow - time.Second)
					oldCheck.Status, oldCheck.StartedAt = phase, &expired
					stale.PreCutoverHealth = &oldCheck
					status, code, _, err := e.s.checkedRollbackCheck(ctx, stale)
					if err != nil || status != "failed" || code != "rollback_pre_cutover_timeout" {
						t.Fatalf("expired %s check returned %q %q %v", phase, status, code, err)
					}
				}
				assertPromotionWeights(t, e, target, current, 100)
				work, cancel := context.WithTimeout(ctx, 5*time.Second)
				workers := newCheckedRollbackWorkers()
				defer workers.wait()
				defer cancel()
				workers.probes.start(work, api.RollbackOperation{ID: "other app"}, func(_ context.Context, ctx context.Context, _ api.RollbackOperation) {
					<-ctx.Done()
				})
				if err := e.s.sweepCheckedRollbacks(work, work, workers); err != nil || work.Err() != nil {
					t.Fatalf("passed operation waited on an unrelated probe: %v (%v)", err, work.Err())
				}
				got := read()
				if got.Status != "complete" || !got.PassedPreCutover() || got.Verification.Current == nil || got.Verification.Current.Status != "checking" || got.VerifiedProduction() || len(seen) != 2 {
					t.Fatalf("cutover %+v, paths %v", got, seen)
				}
				assertPromotionWeights(t, e, target, current, 0)
			case "superseded":
				newest := deploy()
				if got := sweep(); got.Status != "failed" || got.AuditID != "" {
					t.Fatalf("replaced %+v", got)
				}
				assertPromotionWeights(t, e, newest, target, 0)
			case "changed_visibility":
				private := api.AppVisibilityInternal
				if _, err := e.store.UpdateApp(ctx, app.ID, state.UpdateAppParams{SetVisibility: true, Visibility: &private}); err != nil {
					t.Fatal(err)
				}
				if got := sweep(); got.Status != "failed" || got.Code != "rollback_pre_cutover_changed" {
					t.Fatalf("visibility %+v", got)
				}
				assertPromotionWeights(t, e, target, current, 100)
			}
		})
	}
}
