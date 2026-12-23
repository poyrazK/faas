package main_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const restoreSwitchDB = "0b9b1a3e-6a8d-4c39-9d8a-2f9f6a1b0c11"

// restoreSwitchServer answers `gregale postgres restore --switch`
// (ADR-20261023181931 amendment 3): a switch that keeps the live release.
type restoreSwitchServer struct {
	mu           sync.Mutex
	requests     []api.CreateDatabaseSwitchRequest
	previewReads int
	phases       []string
	reads        int
}

func (s *restoreSwitchServer) switchAt(phase string) api.DatabaseSwitch {
	return api.DatabaseSwitch{ID: "sw-1", AppID: "app-1", Scope: "default", Phase: phase, FromDeploymentID: "d42", FromRevision: 42,
		TargetDeploymentID: "d42", TargetRevision: 42, UndoneDeploymentIDs: []string{}, KeepsRelease: true, SourceDatabaseID: restoreSwitchDB,
		SourceDatabaseName: "orders", TargetName: "orders-0900", RestorePoint: "2026-10-30T09:00:00Z"}
}

func (s *restoreSwitchServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/v1/apps/shop/database-switches/restore-preview":
		s.previewReads++
		expires := time.Unix(1800000000, 0).UTC()
		query := r.URL.Query()
		preview := api.DatabaseRestoreSwitchPreview{
			App: "shop", AppID: "d76aea69-12a6-4bee-92ed-1222909fbe52", Scope: api.DefaultEnvScope,
			ServingDeploymentID: "35e30ab5-f627-475d-9a25-11d2cf252961",
			SourceDatabase:      api.ReleaseDatabaseRef{ID: query.Get("database_id"), Name: "orders"},
			TargetName:          query.Get("name"), PointInTime: query.Get("point_in_time"),
			Status: "ready", Code: "restore_switch_ready", Detail: "Checks passed.",
			Bindings: []api.DatabaseRestoreSwitchBinding{{ID: "7174f87d-8061-4129-81df-9c6d650a141c", EnvironmentKey: "DATABASE_URL"}},
			PlanHash: "v1.1800000000." + strings.Repeat("a", 64), PlanExpiresAt: &expires,
		}
		if id := query.Get("rehearsal_run_id"); id != "" {
			matched := true
			preview.Rehearsal = &api.DatabaseRestoreSwitchRehearsal{RunID: id,
				Status: "matched", Code: "restore_rehearsal_matched", Detail: "The selected rehearsal passed.",
				RunStatus: "passed", HTTPStatus: http.StatusOK, BodyMatched: &matched, Cleanup: "complete", FinishedAt: &expires,
			}
		}
		_ = json.NewEncoder(w).Encode(preview)
	case r.Method == http.MethodPost && r.URL.Path == "/v1/apps/shop/database-switches":
		var req api.CreateDatabaseSwitchRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		s.requests = append(s.requests, req)
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(s.switchAt("restoring"))
	case r.Method == http.MethodGet && r.URL.Path == "/v1/apps/shop/database-switches/sw-1":
		phase := s.phases[min(s.reads, len(s.phases)-1)]
		s.reads++
		_ = json.NewEncoder(w).Encode(s.switchAt(phase))
	default:
		http.NotFound(w, r)
	}
}

func TestPostgresRestoreSwitchFollowsTheSwitchAndKeepsTheRelease(t *testing.T) {
	s := &restoreSwitchServer{phases: []string{"draining", "switching", "completed"}}
	code, out, errOut := runSwitchCLI(t, s, "postgres", "restore", restoreSwitchDB, "--name", "orders-0900",
		"--point-in-time", "2026-10-30T09:00:00Z", "--switch", "shop", "--yes", "--poll-interval", "1ms")
	if code != 0 {
		t.Fatalf("exit %d\nstdout:\n%s\nstderr:\n%s", code, out, errOut)
	}
	if len(s.requests) != 1 || s.requests[0] != (api.CreateDatabaseSwitchRequest{DatabaseID: restoreSwitchDB, Name: "orders-0900", PointInTime: "2026-10-30T09:00:00Z"}) {
		t.Fatalf("requests %+v", s.requests)
	}
	for _, want := range []string{"restoring orders to 2026-10-30T09:00:00Z as orders-0900", "switching shop to orders-0900",
		"Switched shop to orders-0900. orders keeps every write"} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Rolled back") {
		t.Errorf("a restore switch reports a rollback:\n%s", out)
	}
}

func TestPostgresRestoreSwitchNeedsConfirmationInScripts(t *testing.T) {
	s := &restoreSwitchServer{phases: []string{"completed"}}
	code, out, errOut := runSwitchCLI(t, s, "--json", "postgres", "restore", restoreSwitchDB, "--name", "orders-0900",
		"--point-in-time", "2026-10-30T09:00:00Z", "--switch", "shop")
	if code == 0 || len(s.requests) != 0 {
		t.Fatalf("exit %d after %d requests; stdout:\n%s\nstderr:\n%s", code, len(s.requests), out, errOut)
	}
}

func TestPostgresRestoreSwitchFlagsNeedSwitch(t *testing.T) {
	s := &restoreSwitchServer{phases: []string{"completed"}}
	code, _, _ := runSwitchCLI(t, s, "postgres", "restore", restoreSwitchDB, "--name", "orders-0900",
		"--point-in-time", "2026-10-30T09:00:00Z", "--env", "staging")
	if code == 0 || len(s.requests) != 0 {
		t.Fatalf("--env without --switch = exit %d after %d requests", code, len(s.requests))
	}
}

func TestPostgresRestoreSwitchDryRunAndReviewedApply(t *testing.T) {
	s := &restoreSwitchServer{}
	args := []string{"--json", "postgres", "restore", restoreSwitchDB, "--name", "orders-0900",
		"--point-in-time", "2026-10-30T09:00:00Z", "--switch", "shop"}
	code, out, errOut := runSwitchCLI(t, s, append(append([]string{}, args...), "--dry-run")...)
	var preview api.DatabaseRestoreSwitchPreview
	if code != 0 || json.Unmarshal([]byte(out), &preview) != nil || preview.PlanHash == "" ||
		s.previewReads != 1 || len(s.requests) != 0 {
		t.Fatalf("dry run exit %d, reads %d, writes %d: %s %s", code, s.previewReads, len(s.requests), out, errOut)
	}
	code, out, errOut = runSwitchCLI(t, s, append(args, "--plan-hash", preview.PlanHash, "--yes", "--no-wait")...)
	if code != 0 || s.previewReads != 1 || len(s.requests) != 1 || s.requests[0].ExpectedPlanHash != preview.PlanHash {
		t.Fatalf("apply exit %d: %s %s, requests %+v", code, out, errOut, s.requests)
	}
}

func TestPostgresRestoreSwitchRehearsalCLI(t *testing.T) {
	const run = "bbf30ee2-c460-4971-a4c8-ecb375cdfe9a"
	s := &restoreSwitchServer{}
	args := []string{"--json", "postgres", "restore", restoreSwitchDB, "--name", "orders-0900",
		"--point-in-time", "2026-10-30T09:00:00Z", "--switch", "shop", "--rehearsal-run", run}
	if exit, _, _ := runSwitchCLI(t, s, append(append([]string{}, args...), "--yes")...); exit == 0 || len(s.requests) != 0 {
		t.Fatal("a rehearsal-backed switch requires the reviewed hash")
	}
	exit, out, errOut := runSwitchCLI(t, s, append(append([]string{}, args...), "--dry-run")...)
	var preview api.DatabaseRestoreSwitchPreview
	if err := json.Unmarshal([]byte(out), &preview); err != nil || exit != 0 ||
		preview.Rehearsal == nil || preview.Rehearsal.RunID != run || preview.Rehearsal.Status != "matched" {
		t.Fatalf("preview exit=%d, output=%s stderr=%s (%v)", exit, out, errOut, err)
	}
	exit, out, errOut = runSwitchCLI(t, s, append(args, "--plan-hash", preview.PlanHash, "--yes", "--no-wait")...)
	if exit != 0 || len(s.requests) != 1 || s.requests[0].RehearsalRunID != run || s.requests[0].ExpectedPlanHash != preview.PlanHash {
		t.Fatalf("apply exit=%d, output=%s stderr=%s, requests=%+v", exit, out, errOut, s.requests)
	}
}
