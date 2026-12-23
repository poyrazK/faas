package main_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/routemonitor"
)

const (
	checkCurrentID = "11111111-1111-4111-8111-111111111111"
	checkTargetID  = "22222222-2222-4222-8222-222222222222"
	checkAppID     = "06455c75-3dfa-4edb-ac77-8a9271305b1a"
)

// The newest deployment is not serving, a different scope is serving, and
// the requested release is on page two. Both checks must use the same IDs.
type readinessFixture struct {
	t              *testing.T
	code, database *api.Problem
	split          bool
	preview        api.RollbackDatabaseRestorePreview
	scope          string
	monitor        *api.RouteMonitorReport
	monitorStatus  int
	monitorReads   atomic.Int64
}

func newReadinessFixture(t *testing.T) *readinessFixture {
	used := int64(2)
	return &readinessFixture{t: t, scope: "staging", preview: api.RollbackDatabaseRestorePreview{
		DatabasesUsed: &used, DatabaseLimit: 3, LatestDrillStatus: "failed", LastSuccessfulDrillAt: "2026-11-19T12:00:00Z",
		RestoreReadiness: &api.ManagedPostgresRestoreReadiness{Status: "limited", ObservedAt: "2026-12-01T12:00:00Z",
			Detail: "Recovery history is shorter than configured.", Range: &api.ManagedPostgresRestoreRange{
				Earliest: "2026-12-01T11:00:00Z", Latest: "2026-12-01T12:00:00Z"}},
		CurrentDeploymentID: checkCurrentID, TargetDeploymentID: checkTargetID,
		SourceDatabase: api.ReleaseDatabaseRef{ID: "db", Name: "orders"},
		TargetName:     "orders-before-v42", RestorePoint: "2026-12-01T11:00:00Z", RestorePlanHash: strings.Repeat("a", 64),
		UndoneReleases: []api.RollbackCrossedRelease{{Revision: 42, DeploymentID: "migration", Status: "succeeded", StartedAt: "2026-12-01T11:00:00.9Z"}},
	}}
}

func (s *readinessFixture) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		s.t.Errorf("readiness attempted %s %s", r.Method, r.URL)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	write := json.NewEncoder(w).Encode
	q := r.URL.Query()
	switch r.URL.Path {
	case "/v1/apps/shop/deployments":
		if q.Get("before") == "older" {
			_ = write(api.DeploymentListResponse{Items: []api.DeploymentResponse{
				{ID: checkTargetID, AppID: checkAppID, Revision: 41, Scope: s.scope, Status: "superseded"},
			}})
			return
		}
		current := api.DeploymentResponse{ID: checkCurrentID, AppID: checkAppID, Revision: 43, Scope: s.scope, Status: "live", TrafficPercent: 100}
		if s.split {
			current.TrafficPercent = 80
		}
		_ = write(api.DeploymentListResponse{Items: []api.DeploymentResponse{
			{ID: "failed", AppID: checkAppID, Revision: 45, Scope: s.scope, Status: "failed"},
			{ID: "other", AppID: checkAppID, Revision: 44, Scope: "production", Status: "live", TrafficPercent: 100},
			current,
		}, NextBefore: "older"})
	case "/v1/apps/shop/route-monitor/report":
		s.monitorReads.Add(1)
		if s.monitorStatus != 0 {
			w.WriteHeader(s.monitorStatus)
			return
		}
		if s.monitor == nil {
			s.t.Error("unexpected traffic estimate request")
			http.NotFound(w, r)
			return
		}
		_ = write(s.monitor)
	case "/v1/apps/shop/rollbacks/preflight", "/v1/apps/shop/database-switches/rollback-preview":
		if s.split || q.Get("expected_current_deployment_id") != checkCurrentID || q.Get("target_deployment_id") != checkTargetID {
			s.t.Errorf("wrong pair %s", r.URL)
		}
		if strings.HasSuffix(r.URL.Path, "/preflight") {
			if q.Get("acknowledge_releases") != "false" || len(q) != 3 {
				s.t.Errorf("unexpected preflight query %s", r.URL)
			}
			if s.code != nil {
				api.WriteProblem(w, s.code)
				return
			}
			_ = write([]api.BindingCheckFinding{{Code: "rollback_binding_verification_deferred", Message: "Binding verification is pending."}})
			return
		}
		if len(q) != 2 {
			s.t.Errorf("unexpected preview query %s", r.URL)
		}
		if s.database != nil {
			api.WriteProblem(w, s.database)
			return
		}
		_ = write(s.preview)
	default:
		s.t.Errorf("unexpected read %s", r.URL)
		http.NotFound(w, r)
	}
}

func TestRollbackCheckShowsBothPaths(t *testing.T) {
	s := newReadinessFixture(t)
	code, out, stderr := runSwitchCLI(t, s, "rollback", "check", "shop", "--to", "v41", "--expected-current", "v43")
	if code != 0 {
		t.Fatalf("exit %d: %s %s", code, out, stderr)
	}
	for _, want := range []string{"v43 → v41 in scope staging", "Code rollback: passed", "Binding verification is pending.",
		"Database capacity: 2 of 3 used", "Provider history: limited", "Time since restore point: 1h0m0s",
		"Latest restore drill: failed", "Last successful restore drill: 2026-11-19T12:00:00Z",
		"Database restore: passed", "orders-before-v42", s.preview.RestorePoint, s.preview.RestorePlanHash, "v42 · succeeded", "remain in the original database"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in %s", want, out)
		}
	}
}

func TestRollbackCheckProgressiveTraffic(t *testing.T) {
	for _, tc := range []struct {
		name, reason string
		exit         int
		reads        int64
		options      []string
	}{
		{"estimate", "", 0, 1, []string{"--progressive", "--guard-regressions"}},
		{"long estimate", "", 0, 1, []string{"--progressive", "--guard-regressions", "--traffic-window", "3m"}},
		{"report unavailable", "monitor_report_unavailable", 0, 1, []string{"--progressive"}},
		{"wrong release", "monitor_report_does_not_match_serving_release", 0, 1, []string{"--progressive"}},
		{"staging", "requires_default_production_scope", 0, 0, []string{"--progressive"}},
		{"stale pair", "", 1, 1, []string{"--progressive", "--guard-regressions"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newReadinessFixture(t)
			if tc.name != "staging" {
				fixture.scope = api.DefaultEnvScope
			}
			now := time.Now().UTC()
			report := routemonitor.NewReport(api.RouteMonitorConfig{
				AppID: checkAppID, Enabled: true, Revision: 6,
				Routes: []api.RouteMonitorRoute{{Method: "POST", Path: "/checkout", Max5xxRateBPS: new(int64(500)), MaxP95MS: 500}},
			}, now)
			report.DeploymentID = checkCurrentID
			report.ObservationAnchor = new(report.Routes[0].Windows[0].Start.Add(-time.Minute))
			for i := range report.Routes[0].Windows {
				report.Routes[0].Windows[i].Observed = api.RouteHealthCounts{Requests: 400, P95LatencyMS: new(180.0)}
			}
			routemonitor.Evaluate(&report, "")
			fixture.monitor = &report
			switch tc.name {
			case "report unavailable":
				fixture.monitorStatus = http.StatusNotFound
			case "wrong release":
				report.DeploymentID = checkTargetID
			case "stale pair":
				fixture.database = api.NewProblem(http.StatusConflict, "rollback_deployment_changed", "Serving release changed", "")
			}
			args := append([]string{"rollback", "check", "shop", "--to", "v41", "--expected-current", "v43", "--json"}, tc.options...)
			code, out, stderr := runSwitchCLI(t, fixture, args...)
			if reads := fixture.monitorReads.Load(); code != tc.exit || reads != tc.reads {
				t.Fatalf("exit %d, monitor reads %d: %s %s", code, reads, out, stderr)
			}
			var result struct {
				Status  string `json:"status"`
				Traffic *struct {
					Status           string `json:"status"`
					Reason           string `json:"reason"`
					GuardRegressions bool   `json:"guard_regressions"`
					WindowSeconds    int32  `json:"window_seconds"`
					Stages           []struct {
						TrafficPercent int    `json:"traffic_percent"`
						Status         string `json:"status"`
					} `json:"stages"`
				} `json:"progressive_traffic"`
			}
			if err := json.Unmarshal([]byte(out), &result); err != nil {
				t.Fatalf("invalid JSON %v: %s", err, out)
			}
			switch tc.name {
			case "stale pair":
				if result.Status != "stale" || result.Traffic != nil {
					t.Fatalf("exposed an estimate for a stale pair: %s", out)
				}
			case "estimate":
				p := result.Traffic
				if result.Status != "passed" || p == nil || !p.GuardRegressions || p.Status != "likely_sparse" ||
					len(p.Stages) != 2 || p.Stages[0].TrafficPercent != 10 || p.Stages[1].TrafficPercent != 50 ||
					p.Stages[1].Status != "likely_sufficient" {
					t.Fatalf("missing advisory estimate: %s", out)
				}
			case "long estimate":
				p := result.Traffic
				if result.Status != "passed" || p == nil || !p.GuardRegressions || p.WindowSeconds != 180 ||
					p.Status != "likely_sufficient" || len(p.Stages) != 2 || p.Stages[0].Status != "likely_sufficient" ||
					!strings.Contains(out, `"estimated_target_per_window": 120`) {
					t.Fatalf("missing three-minute estimate: %s", out)
				}
			default:
				if result.Status != "passed" || result.Traffic == nil || result.Traffic.Status != "unavailable" ||
					result.Traffic.Reason != tc.reason || len(result.Traffic.Stages) != 0 {
					t.Fatalf("unexpected unavailable estimate: %s", out)
				}
			}
		})
	}

	for _, option := range []string{"--guard-regressions", "--restore-databases"} {
		t.Run("reject "+option, func(t *testing.T) {
			args := []string{"rollback", "check", "shop", "--to", "v41", option}
			if option == "--restore-databases" {
				args = append(args, "--progressive")
			}
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				t.Errorf("incompatible flags reached the API: %s", r.URL)
			})
			code, _, stderr := runSwitchCLI(t, handler, args...)
			if code == 0 || !strings.Contains(stderr, "--progressive") {
				t.Fatalf("accepted incompatible flags: %s", stderr)
			}
		})
	}
}

func TestRollbackCheckRecoveryCapacity(t *testing.T) {
	for _, tc := range []struct {
		name, mode  string
		used, grace int64
		pass        bool
	}{
		{"replacement", "replacement", 3, 172800, true}, {"missing grace", "replacement", 3, 0, false}, {"over quota", "replacement", 4, 172800, false},
		{"not full", "replacement", 2, 172800, false}, {"wrong mode", "plan", 3, 0, false}, {"unknown", "surprise", 2, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newReadinessFixture(t)
			s.preview.CapacityMode, s.preview.DatabasesUsed, s.preview.SourceGraceSeconds = tc.mode, &tc.used, tc.grace
			code, out, stderr := runSwitchCLI(t, s, "rollback", "check", "shop", "--to", "v41", "--restore-databases")
			if (code == 0) != tc.pass || strings.Contains(out, s.preview.RestorePlanHash) != tc.pass || tc.pass && !strings.Contains(out, "48h0m0s grace period") {
				t.Fatalf("exit %d: %s %s", code, out, stderr)
			}
		})
	}
}

func TestRollbackCheckRequiresEvidenceForNewCopy(t *testing.T) {
	for _, scenario := range []string{"older server", "policy only", "unknown", "after point", "exclusive end", "missing capacity", "full", "reuse", "same database"} {
		t.Run(scenario, func(t *testing.T) {
			s := newReadinessFixture(t)
			p := &s.preview
			switch scenario {
			case "older server":
				p.RestoreReadiness = nil
			case "policy only":
				p.RestoreReadiness.Range = nil
			case "unknown":
				p.RestoreReadiness.Status = "unknown"
			case "after point":
				p.RestoreReadiness.Range.Earliest = "2026-12-01T11:00:00.001Z"
			case "exclusive end":
				p.RestoreReadiness.Range.Latest = p.RestorePoint
			case "missing capacity":
				p.DatabasesUsed = nil
			case "full":
				p.DatabaseLimit = 2
			case "reuse":
				p.RestoreReadiness, p.DatabasesUsed, p.DatabaseLimit, p.ReusedDatabaseID = nil, nil, 0, "copy"
			case "same database":
				p.ReusedDatabaseID = p.SourceDatabase.ID
			}
			exit, out, stderr := runSwitchCLI(t, s, "rollback", "check", "shop", "--to", "v41", "--restore-databases", "--json")
			var got struct {
				Status   string
				Database struct {
					Restore *api.RollbackDatabaseRestorePreview
				}
			}
			if err := json.Unmarshal([]byte(out), &got); err != nil || got.Database.Restore == nil {
				t.Fatalf("missing evidence: %d %s %s", exit, out, stderr)
			}
			if scenario == "reuse" {
				if exit != 0 || got.Status != "passed" || got.Database.Restore.ReusedDatabaseID != "copy" || got.Database.Restore.RestorePlanHash != p.RestorePlanHash {
					t.Fatalf("reuse: %s", out)
				}
			} else if exit == 0 || got.Status != "unavailable" || strings.Contains(out, p.RestorePlanHash) {
				t.Fatalf("unverified plan: %d %s %s", exit, out, stderr)
			}
		})
	}
}

func TestRollbackCheckGatesOnlyTheSelectedMode(t *testing.T) {
	for _, tc := range []struct {
		name, code, database string
		restore              bool
		want                 string
	}{
		{"code independent of quota", "passed", "blocked", false, "passed"},
		{"database quota", "passed", "blocked", true, "blocked"},
		{"crossed releases", "needs_acknowledgement", "passed", false, "needs_acknowledgement"},
		{"restore crosses releases", "needs_acknowledgement", "passed", true, "passed"},
		{"no database access", "passed", "unavailable", true, "unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newReadinessFixture(t)
			if tc.code == "needs_acknowledgement" {
				s.code = api.ErrRollbackCrossesRelease("v41", s.preview.UndoneReleases, nil)
			}
			switch tc.database {
			case "blocked":
				s.database = api.NewProblem(403, "managed_postgres_quota_exceeded", "Quota", "3 of 3 databases").WithLimit(3, 3).WithHint("Free a slot.")
			case "unavailable":
				s.database = api.NewProblem(403, api.CodeForbidden, "Forbidden", "No access")
			}
			args := []string{"release", "rollback", "check", "--to=" + checkTargetID, "--app", "shop", "--json"}
			if tc.restore {
				args = append(args, "--restore-databases")
			}
			exit, out, stderr := runSwitchCLI(t, s, args...)
			var got struct {
				Status, Mode   string
				Code, Database struct {
					Status  string
					Problem *api.Problem
					Restore *api.RollbackDatabaseRestorePreview
				}
			}
			if err := json.Unmarshal([]byte(out), &got); err != nil || (exit == 0) != (tc.want == "passed") ||
				got.Status != tc.want || got.Code.Status != tc.code || got.Database.Status != tc.database || (got.Mode == "database") != tc.restore {
				t.Fatalf("exit %d: %s %s (%v)", exit, out, stderr, err)
			}
			if tc.database == "passed" && (got.Database.Restore == nil || got.Database.Restore.RestorePlanHash != s.preview.RestorePlanHash) {
				t.Fatalf("missing restore review: %s", out)
			}
			if tc.database == "blocked" && (got.Database.Problem == nil || got.Database.Problem.Hint != "Free a slot." || got.Database.Problem.Observed == nil || *got.Database.Problem.Observed != 3) {
				t.Fatalf("missing quota guidance: %s", out)
			}
		})
	}
}

func TestRollbackCheckDoesNotPublishStaleResults(t *testing.T) {
	for _, scenario := range []string{"code", "database", "wrong pair", "expected current"} {
		t.Run(scenario, func(t *testing.T) {
			s := newReadinessFixture(t)
			stale := api.NewProblem(409, "rollback_deployment_changed", "Changed", "")
			args := []string{"rollback", "check", "shop", "--to", "v41", "--json"}
			switch scenario {
			case "code":
				s.code = stale
			case "database":
				s.database = stale
			case "wrong pair":
				s.preview.TargetDeploymentID = checkCurrentID
			case "expected current":
				args = append(args, "--expected-current", "v40")
			}
			exit, out, stderr := runSwitchCLI(t, s, args...)
			if exit == 0 || !strings.Contains(out, "rollback_deployment_changed") || !strings.Contains(out, "stale") ||
				strings.Contains(out, "passed") || strings.Contains(out, s.preview.RestorePlanHash) {
				t.Fatalf("stale report: %d %s %s", exit, out, stderr)
			}
		})
	}
}

func TestRollbackCheckRejectsInvalidSelection(t *testing.T) {
	for _, tc := range []struct{ target, want string }{
		{"v99", api.CodeRollbackTargetNotFound}, {"v43", api.CodeRollbackTargetAlreadyLive}, {"v41", api.CodeRollbackTargetIneligible},
	} {
		t.Run(tc.target, func(t *testing.T) {
			s := newReadinessFixture(t)
			s.split = tc.target == "v41"
			exit, out, stderr := runSwitchCLI(t, s, "rollback", "check", "shop", "--to", tc.target)
			if exit == 0 || !strings.Contains(out, tc.want) {
				t.Fatalf("exit %d: %s %s", exit, out, stderr)
			}
		})
	}
}

func TestRollbackCheckRefusesIncompleteRestorePlan(t *testing.T) {
	s := newReadinessFixture(t)
	s.preview.RestorePlanHash = ""
	exit, out, stderr := runSwitchCLI(t, s, "rollback", "check", "shop", "--to", "v41", "--restore-databases")
	if exit == 0 || !strings.Contains(out, "Database restore: unavailable") || strings.Contains(out, "orders-before-v42") {
		t.Fatalf("exit %d: %s %s", exit, out, stderr)
	}
}

func TestRollbackCheckRejectsWriteFlagsBeforeAnyRead(t *testing.T) {
	for _, args := range [][]string{{"--acknowledge-releases"}, {"--yes"}, {"--wait"}, {"--expected-current="}, {"--app", "other"}} {
		s := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			t.Errorf("invalid check reached API: %s %s", r.Method, r.URL)
			w.WriteHeader(400)
		})
		exit, _, _ := runSwitchCLI(t, s, append([]string{"rollback", "check", "shop", "--to", "v41"}, args...)...)
		if exit == 0 {
			t.Errorf("accepted flags %v", args)
		}
	}
}
