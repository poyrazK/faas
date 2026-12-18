package main_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// switchServer answers a rollback that restores the database
// (ADR-20261023181931): unacknowledged requests get the crossing refusal,
// acknowledged ones a switch that then reports each phase in turn.
type switchServer struct {
	mu        sync.Mutex
	planHash  string
	rollbacks []api.RollbackRequest
	cancels   int
	phases    []string
	reads     int
}

func (s *switchServer) switchAt(phase string) api.DatabaseSwitch {
	sw := api.DatabaseSwitch{ID: "sw-1", AppID: "app-1", Scope: "default", Phase: phase, FromDeploymentID: "d42", FromRevision: 42,
		TargetDeploymentID: "d41", TargetRevision: 41, UndoneDeploymentIDs: []string{"d42"}, SourceDatabaseID: "db-1",
		SourceDatabaseName: "orders", TargetName: "orders-before-v42", RestorePoint: "2026-10-23T12:03:10Z",
		Drain: api.DatabaseSwitchDrain{Retired: 3, Parked: 1}}
	if phase == "failed" {
		sw.FailureCode, sw.FailureDetail, sw.TargetDatabaseID = "drain_blocked", "1 instances could not be drained.", "db-2"
	}
	switch phase {
	case "checking_health":
		sw.HealthStatus = "checking"
	case "completed":
		sw.HealthStatus = "passed"
	case "health_failed":
		sw.HealthStatus, sw.FailureCode, sw.TargetDatabaseID = "failed", "health_http_error", "db-2"
		sw.ActivatedAt = "2026-10-23T12:05:10Z"
	}
	return sw
}

func (s *switchServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/v1/apps/shop/rollback":
		var req api.RollbackRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		s.rollbacks = append(s.rollbacks, req)
		if !req.AcknowledgeReleases {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(api.Problem{Status: 409, Code: api.CodeRollbackCrossesRelease, Title: "Rollback crosses release commands",
				RestorePlanHash: s.planHash,
				CrossedReleases: []api.RollbackCrossedRelease{{DeploymentID: "d42", Revision: 42, Status: "succeeded", StartedAt: "2026-10-23T12:03:10Z"}},
				RestorePoints:   []api.ReleaseRestorePoint{{DatabaseID: "db-1", DatabaseName: "orders", PointInTime: "2026-10-23T12:03:10Z"}}})
			return
		}
		sw := s.switchAt("restoring")
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(api.DeploymentResponse{ID: "d41", DatabaseSwitch: &sw})
	case r.Method == http.MethodGet && r.URL.Path == "/v1/apps/shop/database-switches/sw-1":
		phase := s.phases[min(s.reads, len(s.phases)-1)]
		s.reads++
		_ = json.NewEncoder(w).Encode(s.switchAt(phase))
	case r.Method == http.MethodPost && r.URL.Path == "/v1/apps/shop/database-switches/sw-1/cancel":
		s.cancels++
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(s.switchAt("draining"))
	case r.Method == http.MethodGet && r.URL.Path == "/v1/apps/shop/database-switches":
		_ = json.NewEncoder(w).Encode(api.DatabaseSwitchList{Items: []api.DatabaseSwitch{s.switchAt("completed")}})
	default:
		http.NotFound(w, r)
	}
}

func runSwitchCLI(t *testing.T, s http.Handler, args ...string) (int, string, string) {
	t.Helper()
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
	var stdout, stderr bytes.Buffer
	oldOut, oldErr := (*main.OsStdout), (*main.OsStderr)
	(*main.OsStdout), (*main.OsStderr) = &stdout, &stderr
	t.Cleanup(func() { (*main.OsStdout), (*main.OsStderr) = oldOut, oldErr })
	code := main.Run(args)
	return code, stdout.String(), stderr.String()
}

func TestRollbackRestoreDatabasesFollowsTheSwitchToTheEnd(t *testing.T) {
	s := &switchServer{phases: []string{"draining", "switching", "checking_health", "completed"}}
	code, out, errOut := runSwitchCLI(t, s, "rollback", "shop", "--to", "v41", "--restore-databases", "--acknowledge-releases", "--poll-interval", "1ms")
	if code != 0 {
		t.Fatalf("exit %d\nstdout:\n%s\nstderr:\n%s", code, out, errOut)
	}
	if len(s.rollbacks) != 1 || !s.rollbacks[0].RestoreDatabases || !s.rollbacks[0].AcknowledgeReleases ||
		s.rollbacks[0].TargetDeploymentID == nil || *s.rollbacks[0].TargetDeploymentID != "v41" {
		t.Fatalf("rollback requests %+v", s.rollbacks)
	}
	for _, want := range []string{"restoring orders to 2026-10-23T12:03:10Z as orders-before-v42", "draining shop: 3 retired, 1 parked, 0 pending",
		"switching shop to v41 and orders-before-v42", "checking production HTTP health", "Verified production HTTP health on v41", "Rolled back to v41 on orders-before-v42"} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
}

func TestRollbackRestoreDatabasesExplainsAndStopsWithoutConfirmation(t *testing.T) {
	setStdinTTY(t, false)
	s := &switchServer{phases: []string{"completed"}, planHash: strings.Repeat("c", 64)}
	code, _, errOut := runSwitchCLI(t, s, "rollback", "shop", "--to", "v41", "--restore-databases")
	if code == 0 || len(s.rollbacks) != 1 {
		t.Fatalf("exit %d after %d requests; a script without --acknowledge-releases must stop", code, len(s.rollbacks))
	}
	for _, want := range []string{"v42  succeeded", "The restore point for orders is 2026-10-23T12:03:10Z",
		"stay only in orders", "shop stops serving while it switches", "--acknowledge-releases --restore-plan-hash " + s.planHash} {
		if !strings.Contains(errOut, want) {
			t.Errorf("stderr lacks %q:\n%s", want, errOut)
		}
	}
}

func TestRollbackRestoreDatabasesPinsTypedConfirmation(t *testing.T) {
	for _, hash := range []string{strings.Repeat("a", 64), "", "malformed"} {
		t.Run("hash-"+hash, func(t *testing.T) {
			s := &switchServer{phases: []string{"completed"}, planHash: hash}
			setStdinTTY(t, true)
			main.PipeStdin(t, "shop\n")
			code, _, stderr := runSwitchCLI(t, s, "rollback", "shop", "--restore-databases", "--no-wait")
			if !api.ValidRollbackPlanHash(hash) {
				if code == 0 || len(s.rollbacks) != 1 || !strings.Contains(stderr, "verifiable restore plan") {
					t.Fatalf("unverifiable review: exit %d requests %+v stderr %s", code, s.rollbacks, stderr)
				}
				return
			}
			if code != 0 || len(s.rollbacks) != 2 || s.rollbacks[0].RestorePlanHash != nil ||
				!s.rollbacks[1].AcknowledgeReleases || s.rollbacks[1].RestorePlanHash == nil || *s.rollbacks[1].RestorePlanHash != hash {
				t.Fatalf("typed confirmation: exit %d requests %+v stderr %s", code, s.rollbacks, stderr)
			}
		})
	}
}

func TestRollbackRestoreDatabasesDeclinedReviewStops(t *testing.T) {
	s := &switchServer{phases: []string{"completed"}, planHash: strings.Repeat("d", 64)}
	setStdinTTY(t, true)
	main.PipeStdin(t, "different-app\n")
	code, _, stderr := runSwitchCLI(t, s, "rollback", "shop", "--restore-databases", "--no-wait")
	if code == 0 || len(s.rollbacks) != 1 || s.rollbacks[0].AcknowledgeReleases || !strings.Contains(stderr, "cancelled") {
		t.Fatalf("declined review: exit %d requests %+v stderr %s", code, s.rollbacks, stderr)
	}
}

func TestRollbackRestoreDatabasesReviewedScript(t *testing.T) {
	hash := strings.Repeat("b", 64)
	for _, flags := range [][]string{{"--restore-plan-hash", hash}, {"--restore-plan-hash=" + hash}} {
		s := &switchServer{phases: []string{"completed"}}
		args := append([]string{"rollback"}, flags...)
		args = append(args, "shop", "--to", "v41", "--restore-databases", "--acknowledge-releases", "--no-wait")
		code, _, stderr := runSwitchCLI(t, s, args...)
		if code != 0 || len(s.rollbacks) != 1 || s.rollbacks[0].RestorePlanHash == nil || *s.rollbacks[0].RestorePlanHash != hash {
			t.Fatalf("reviewed request: exit %d requests %+v stderr %s", code, s.rollbacks, stderr)
		}
	}
}

func TestRollbackRestoreDatabasesRejectsInvalidReviewFlags(t *testing.T) {
	hash := strings.Repeat("b", 64)
	for _, flags := range [][]string{
		{"--restore-plan-hash", hash, "--acknowledge-releases"},
		{"--restore-plan-hash", hash, "--restore-databases"},
		{"--restore-databases", "--acknowledge-releases", "--restore-plan-hash="},
		{"--restore-databases", "--acknowledge-releases", "--restore-plan-hash", strings.ToUpper(hash)},
		{"--restore-databases", "--acknowledge-releases", "--restore-plan-hash", hash, "--restore-plan-hash", hash},
	} {
		s := &switchServer{phases: []string{"completed"}}
		code, _, stderr := runSwitchCLI(t, s, append([]string{"rollback", "shop"}, flags...)...)
		if code == 0 || len(s.rollbacks) != 0 || !strings.Contains(stderr, "--restore-plan-hash") {
			t.Fatalf("flags %v: exit %d requests %+v stderr %s", flags, code, s.rollbacks, stderr)
		}
	}
}

func TestRollbackRestoreDatabasesReportsAFailedSwitch(t *testing.T) {
	s := &switchServer{phases: []string{"aborting", "failed"}}
	code, _, errOut := runSwitchCLI(t, s, "rollback", "shop", "--restore-databases", "--acknowledge-releases", "--poll-interval", "1ms")
	if code == 0 || !strings.Contains(errOut, "drain_blocked") || !strings.Contains(errOut, "still serves v42 on orders") ||
		strings.Contains(errOut, "was kept") || strings.Contains(errOut, "gregale postgres delete") {
		t.Fatalf("exit %d\nstderr:\n%s", code, errOut)
	}
}

func TestRollbackRestoreDatabasesHealthFailed(t *testing.T) {
	for _, asJSON := range []bool{false, true} {
		s := &switchServer{phases: []string{"checking_health", "health_failed"}}
		args := []string{"rollback", "switch", "shop", "sw-1", "--wait", "--poll-interval", "1ms"}
		if asJSON {
			args = append(args, "--json")
		}
		code, out, errOut := runSwitchCLI(t, s, args...)
		if code == 0 || s.reads != 2 || strings.Contains(out+errOut, "still serves") || strings.Contains(out+errOut, "postgres delete") {
			t.Fatalf("wrong post-activation outcome: exit %d %s %s", code, out, errOut)
		}
		if asJSON {
			var sw api.DatabaseSwitch
			if json.Unmarshal([]byte(out), &sw) != nil || sw.Phase != "health_failed" || sw.HealthStatus != "failed" {
				t.Fatalf("unexpected health result: %s %s", out, errOut)
			}
		} else if !strings.Contains(errOut, "Keep both") || !strings.Contains(errOut, "health_http_error") {
			t.Fatalf("no recovery guidance: %s", errOut)
		}
	}
}

func TestRollbackSwitchSubcommands(t *testing.T) {
	s := &switchServer{phases: []string{"draining"}}
	if code, out, errOut := runSwitchCLI(t, s, "rollback", "switch", "shop", "sw-1", "--cancel"); code != 0 || s.cancels != 1 ||
		!strings.Contains(out, "Cancellation requested") {
		t.Fatalf("cancel exit %d cancels %d\n%s%s", code, s.cancels, out, errOut)
	}
	if code, out, _ := runSwitchCLI(t, s, "rollback", "switch", "shop", "sw-1"); code != 0 || !strings.Contains(out, "orders -> orders-before-v42") {
		t.Fatalf("show exit %d\n%s", code, out)
	}
	if code, out, _ := runSwitchCLI(t, s, "rollback", "switches", "shop"); code != 0 || !strings.Contains(out, "sw-1") || !strings.Contains(out, "v42 -> v41") {
		t.Fatalf("list exit %d\n%s", code, out)
	}
}
