package main_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestRollbackVerification(t *testing.T) {
	for _, outcome := range []string{"diagnose", "passed", "failed", "changed"} {
		t.Run(outcome, func(t *testing.T) {
			var posts, reads atomic.Int32
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				sw := (&switchServer{}).switchAt("health_failed")
				sw.Verification = &api.DatabaseSwitchVerification{
					Policy:  api.DefaultDatabaseSwitchHealthPolicy(),
					History: []api.DatabaseSwitchVerificationRun{{ID: sw.ID, Status: "failed", Code: "health_http_error", Probes: []api.DatabaseSwitchProbe{{Path: "/ready", Status: "failed", HTTPStatus: 503, ObservedDeploymentID: "d41", DurationMS: 17}}}},
					Current: &api.DatabaseSwitchVerificationRun{ID: "attempt", Status: "checking"},
				}
				w.Header().Set("Content-Type", "application/json")
				switch r.Method + " " + r.URL.Path {
				case "POST /v1/apps/shop/database-switches/sw-1/verify":
					posts.Add(1)
					w.WriteHeader(http.StatusAccepted)
				case "GET /v1/apps/shop/database-switches/sw-1":
					reads.Add(1)
					switch outcome {
					case "changed":
						sw.Verification.Current.ID = "unrelated"
						sw.Verification.Current.Status = "passed"
					case "passed", "failed":
						sw.Verification.Current.Status = outcome
					}
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL)
					http.NotFound(w, r)
					return
				}
				_ = json.NewEncoder(w).Encode(sw)
			})
			if outcome == "diagnose" {
				code, out, errOut := runSwitchCLI(t, handler, "rollback", "diagnose", "shop", "sw-1")
				if code != 0 || posts.Load() != 0 || reads.Load() != 1 || !strings.Contains(out, "GET /ready") || !strings.Contains(out, "503") || !strings.Contains(out, "17ms") || !strings.Contains(out, "d41") {
					t.Fatalf("diagnose %d %s %s", code, out, errOut)
				}
				return
			}
			code, out, errOut := runSwitchCLI(t, handler, "rollback", "verify", "shop", "sw-1", "--poll-interval", "1ms", "--timeout", "2s", "--json")
			if (code == 0) != (outcome == "passed") || posts.Load() != 1 || reads.Load() != 1 {
				t.Fatalf("verify %d %s %s", code, out, errOut)
			}
			if outcome != "changed" {
				var sw api.DatabaseSwitch
				if json.Unmarshal([]byte(out), &sw) != nil || sw.Phase != "health_failed" || sw.Verification == nil || sw.Verification.Current == nil || sw.Verification.Current.Status != outcome {
					t.Fatalf("incorrect receipt: %s", out)
				}
			}
		})
	}
}

func TestRollbackVerificationFlags(t *testing.T) {
	s := &switchServer{phases: []string{"completed"}}
	code, out, errOut := runSwitchCLI(t, s, "rollback", "shop", "--to", "v41", "--restore-databases", "--acknowledge-releases", "--health-timeout=3m", "--stabilize-for", "45s", "--consecutive-successes", "4", "--no-wait")
	if code != 0 || len(s.rollbacks) != 1 || s.rollbacks[0].HealthPolicy == nil || *s.rollbacks[0].HealthPolicy != (api.DatabaseSwitchHealthPolicy{TimeoutSeconds: 180, StabilizeSeconds: 45, ConsecutiveSuccesses: 4}) {
		t.Fatalf("policy %d %s %s %+v", code, out, errOut, s.rollbacks)
	}
	for _, args := range [][]string{{"--health-timeout", "2m"}, {"--restore-databases", "--consecutive-successes", "1"}, {"--restore-databases", "--stabilize-for", "1.5s"}, {"--restore-databases", "--stabilize-for", "2m", "--health-timeout", "2m"}} {
		if code, _, _ := runSwitchCLI(t, s, append([]string{"rollback", "shop"}, args...)...); code == 0 || len(s.rollbacks) != 1 {
			t.Fatalf("accepted %v", args)
		}
	}
}
