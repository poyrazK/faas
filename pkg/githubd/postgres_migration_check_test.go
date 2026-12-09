package githubd

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"

	githubdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/githubd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/state"
)

type changingMigrationPR struct {
	state    githubdgrpc.CIPullRequest
	baseHead string
}

func (p *changingMigrationPR) CIPullRequest(context.Context, int64, string, int64) (githubdgrpc.CIPullRequest, error) {
	return p.state, nil
}

func (p *changingMigrationPR) BranchHead(context.Context, int64, string, string) (string, error) {
	return p.baseHead, nil
}

func TestPostgresMigrationCheckUpdatesSameHeadAndRejectsOldBase(t *testing.T) {
	const binding = "3226f622-5923-4b47-b5f6-b1a645274070"
	const run = "baa2b114-8a85-4dbd-89d5-01ce8a6d4de5"
	installs := newMemStoreInstalls()
	if err := installs.Upsert(t.Context(), state.GitHubInstall{AccountID: "owner", InstallationID: 41, AuditGithubLogin: "owner"}); err != nil {
		t.Fatal(err)
	}
	live, _ := decodeCIPullRequest([]byte(ciPullRequestJSON()), 42)
	provider := &changingMigrationPR{state: live, baseHead: live.BaseSHA}
	var remote checkRunRequest
	writer := executionCICheckWriter(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			if remote.Name == "" {
				_, _ = w.Write([]byte(`{"check_runs":[]}`))
				return
			}
			// A different GitHub App cannot claim this Check Run identity.
			_, _ = fmt.Fprintf(w, `{"check_runs":[{"id":98,"name":%q,"head_sha":%q,"external_id":%q,"app":{"id":2}},{"id":99,"name":%q,"head_sha":%q,"external_id":%q,"app":{"id":7}}]}`,
				remote.Name, live.HeadSHA, remote.ExternalID, remote.Name, live.HeadSHA, remote.ExternalID)
			return
		}
		var update checkRunRequest
		if err := json.NewDecoder(r.Body).Decode(&update); err != nil {
			t.Error(err)
		}
		if remote.Name == "" {
			if r.Method != http.MethodPost || update.HeadSHA != live.HeadSHA || update.Conclusion != "success" || !strings.HasSuffix(update.DetailsURL, "/postgres/rehearsals/"+run) {
				t.Errorf("first check: %s %+v", r.Method, update)
			}
		} else if r.Method != http.MethodPatch || !strings.HasSuffix(r.URL.Path, "/99") || update.HeadSHA != "" || update.Conclusion != "neutral" || update.ExternalID != remote.ExternalID {
			t.Errorf("same head check: %s %s %+v", r.Method, r.URL.Path, update)
		}
		remote = update
		_, _ = w.Write([]byte(`{"id":99}`))
	})
	writer.AppID = 7
	service := NewRecoveryService(&RealService{Installs: installs, CIPullRequests: provider, BranchHeads: provider, Checks: writer}, nil, nil)
	req := &githubdpb.WritePostgresMigrationCheckRequest{AccountId: "owner", InstallationId: 41, RepoFullName: live.BaseRepository, RepoId: live.BaseRepositoryID,
		PrNumber: live.Number, BaseBranch: live.BaseBranch, BaseSha: live.BaseSHA, HeadSha: live.HeadSHA, BindingId: binding, AppSlug: "orders", Status: "passed", RunId: run}
	if err := service.WritePostgresMigrationCheck(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	provider.baseHead = strings.Repeat("d", 40)
	if err := service.WritePostgresMigrationCheck(t.Context(), req); api.AsProblem(err) == nil || api.AsProblem(err).Code != "rehearsal_stale" {
		t.Fatalf("old verdict was accepted: %v", err)
	}
	req.BaseSha, req.Status, req.Code, req.RunId = provider.baseHead, "stale", "commit_pair_changed", ""
	if err := service.WritePostgresMigrationCheck(t.Context(), req); err != nil {
		t.Fatal(err)
	}
}

func TestPostgresMigrationCheckAnnotatesVerifiedPairOnce(t *testing.T) {
	installs := newMemStoreInstalls()
	if err := installs.Upsert(t.Context(), state.GitHubInstall{AccountID: "owner", InstallationID: 41, AuditGithubLogin: "owner"}); err != nil {
		t.Fatal(err)
	}
	live, _ := decodeCIPullRequest([]byte(ciPullRequestJSON()), 42)
	provider := &changingMigrationPR{state: live, baseHead: live.BaseSHA}
	var posted, updated []checkRunRequest
	writer := executionCICheckWriter(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			if r.URL.Query().Get("filter") != "latest" || r.URL.Query().Get("app_id") != "7" {
				t.Errorf("wrong check query: %s", r.URL)
			}
			if len(posted) == 0 {
				_, _ = w.Write([]byte(`{"check_runs":[]}`))
				return
			}
			latest := posted[len(posted)-1]
			_, _ = fmt.Fprintf(w, `{"check_runs":[{"id":%d,"name":%q,"head_sha":%q,"external_id":%q,"app":{"id":7}}]}`,
				len(posted), latest.Name, latest.HeadSHA, latest.ExternalID)
			return
		}
		var payload checkRunRequest
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
			return
		}
		switch r.Method {
		case http.MethodPost:
			posted = append(posted, payload)
		case http.MethodPatch:
			if !strings.HasSuffix(r.URL.Path, "/"+strconv.Itoa(len(posted))) {
				t.Errorf("patched the wrong check: %s", r.URL.Path)
			}
			updated = append(updated, payload)
		default:
			t.Errorf("unexpected check write: %s %s", r.Method, r.URL.Path)
		}
		_, _ = fmt.Fprintf(w, `{"id":%d}`, len(posted))
	})
	writer.AppID = 7
	service := &RealService{Installs: installs, CIPullRequests: provider, BranchHeads: provider, Checks: writer}
	req := &githubdpb.WritePostgresMigrationCheckRequest{
		AccountId: "owner", InstallationId: 41, RepoFullName: live.BaseRepository, RepoId: live.BaseRepositoryID,
		PrNumber: live.Number, BaseBranch: live.BaseBranch, BaseSha: live.BaseSHA, HeadSha: live.HeadSHA,
		BindingId: "3226f622-5923-4b47-b5f6-b1a645274070", AppSlug: "orders", Status: "queued",
		AppRootSha256: strings.Repeat("c", 64), LockRisksAnalyzed: true,
		TrafficSetup: &githubdpb.PostgresMigrationTrafficSetup{
			Status: api.PostgresMigrationTrafficSetupEnabled, Code: "traffic_workload_enabled",
			Path: "apps/orders/.gregale/postgres-migration-traffic.json", Revision: "base",
			MeasurementStatus: api.PostgresMigrationTrafficWaitingForRehearsal, MeasurementCode: "traffic_measurement_waiting",
		},
		TrafficBudget: &githubdpb.PostgresMigrationTrafficBudget{Code: api.PostgresMigrationTrafficBudgetPending},
		LockRisks: []*githubdpb.PostgresMigrationLockRisk{{
			Code: api.PostgresMigrationIndexBuildBlocksWrites, Path: "apps/orders/migrations/002.sql", Line: 2,
		}},
	}
	write := func() {
		t.Helper()
		if err := service.WritePostgresMigrationCheck(t.Context(), req); err != nil {
			t.Fatal(err)
		}
	}
	write()
	write()
	req.Status = "passed"
	req.TrafficSetup.MeasurementStatus, req.TrafficSetup.MeasurementCode = api.PostgresMigrationTrafficMeasured, "traffic_measurement_recorded"
	req.LockProbe = &githubdpb.PostgresMigrationLockProbe{
		Outcome: api.PostgresMigrationContentionObserved, Path: req.LockRisks[0].Path, Line: 2,
		Schema: "public", Table: "orders", LockBudgetMs: api.PostgresMigrationLockBudgetMS,
	}
	req.Traffic = &githubdpb.PostgresMigrationTraffic{
		Outcome: api.PostgresMigrationTrafficMeasured, Path: req.LockProbe.Path,
		LockBudgetMs: api.PostgresMigrationTrafficLockBudgetMS,
		Baseline: &githubdpb.PostgresMigrationTrafficPhase{
			Read:  &githubdpb.PostgresMigrationTrafficSample{Status: "completed", DurationMs: 2},
			Write: &githubdpb.PostgresMigrationTrafficSample{Status: "completed", DurationMs: 2},
		},
		During: &githubdpb.PostgresMigrationTrafficPhase{
			Read:  &githubdpb.PostgresMigrationTrafficSample{Status: "completed", DurationMs: 2},
			Write: &githubdpb.PostgresMigrationTrafficSample{Status: "lock_timeout", DurationMs: 502, LockWaitObserved: true, BlockedByMigration: true},
		},
	}
	var limit int64 = api.PostgresMigrationTrafficLockBudgetMS
	req.TrafficBudget = &githubdpb.PostgresMigrationTrafficBudget{Code: api.PostgresMigrationTrafficLockTimeout,
		Path: req.Traffic.Path, Operation: "write", LimitMs: &limit}
	req.TrafficCoverage = &githubdpb.PostgresMigrationTrafficCoverage{ProbeLimit: api.MaxPostgresMigrationTrafficProbes,
		Files: []*githubdpb.PostgresMigrationTrafficFile{
			{Path: "apps/orders/migrations/001.sql", Status: "passed", Code: api.PostgresMigrationTrafficBudgetPassed},
			{Path: req.Traffic.Path, Status: "failed", Code: req.TrafficBudget.Code, Budget: req.TrafficBudget},
		}}
	write()
	if len(posted) != 1 || len(updated) != 2 || updated[1].Conclusion != "success" {
		t.Fatalf("unexpected check lifecycle: %d creates, %d updates", len(posted), len(updated))
	}
	if !strings.Contains(posted[0].Output.Summary, "Traffic budget: **pending**") ||
		!strings.Contains(updated[1].Output.Summary, "Traffic budget: **failed** (`traffic_lock_timeout`)") ||
		!strings.Contains(updated[1].Output.Summary, "blocked the synthetic write until its 500 ms lock timeout") {
		t.Fatalf("check did not carry the traffic decision: %+v", updated[1].Output)
	}
	if summary := updated[1].Output.Summary; !strings.Contains(summary, `passed "apps/orders/migrations/001.sql"`) ||
		!strings.Contains(summary, `failed "apps/orders/migrations/002.sql" (traffic_lock_timeout), write limit 500 ms`) {
		t.Fatalf("missing per-file traffic coverage: %s", summary)
	}
	annotations := posted[0].Output.Annotations
	if len(annotations) != 1 || annotations[0].Path != req.LockRisks[0].Path || annotations[0].StartLine != 2 ||
		annotations[0].EndLine != 2 || annotations[0].Level != "warning" || annotations[0].Message != api.PostgresMigrationLockRiskAction(req.LockRisks[0].Code) {
		t.Fatalf("wrong inline warning: %+v", annotations)
	}
	for _, payload := range updated {
		if len(payload.Output.Annotations) != 0 || payload.ExternalID != posted[0].ExternalID {
			t.Fatalf("update tried to append annotations or change identity: %+v", payload)
		}
	}
	if summary := updated[1].Output.Summary; !strings.Contains(summary, "contention observed") ||
		!strings.Contains(summary, req.LockProbe.Path) || !strings.Contains(summary, "Lock budget 1000 ms") ||
		!strings.Contains(summary, `"public"."orders"`) {
		t.Fatalf("missing lock evidence in updated check: %s", summary)
	}
	if summary := updated[1].Output.Summary; !strings.Contains(summary, "Migration traffic rehearsal: **measured**") ||
		!strings.Contains(summary, "During read: completed") || !strings.Contains(summary, "During write: lock_timeout (502 ms), blocked by migration") {
		t.Fatalf("missing traffic evidence in updated check: %s", summary)
	}
	if summary := posted[0].Output.Summary; !strings.Contains(summary, "Traffic setup: **enabled**") ||
		!strings.Contains(summary, "Traffic measurement: **waiting for rehearsal**") ||
		!strings.Contains(summary, "Wait for the current rehearsal") {
		t.Fatalf("missing queued traffic setup guidance: %s", summary)
	}

	provider.baseHead = strings.Repeat("d", 40)
	if err := service.WritePostgresMigrationCheck(t.Context(), req); api.AsProblem(err) == nil || api.AsProblem(err).Code != "rehearsal_stale" {
		t.Fatalf("accepted superseded pair: %v", err)
	}
	provider.state.Draft = true
	req.BaseSha, req.Status, req.LockRisks, req.LockRisksAnalyzed = provider.baseHead, "inactive", nil, false
	req.LockProbe = nil
	req.Traffic = nil
	req.TrafficSetup = nil
	write()
	if len(posted) != 2 || len(updated) != 2 || posted[0].ExternalID == posted[1].ExternalID ||
		len(posted[1].Output.Annotations) != 0 || posted[1].Conclusion != "neutral" {
		t.Fatalf("new pair did not get a separate check: %+v", posted)
	}
	provider.state.Draft = false
	req.Status, req.LockRisksAnalyzed = "queued", true
	req.TrafficSetup = &githubdpb.PostgresMigrationTrafficSetup{Status: api.PostgresMigrationTrafficSetupPendingBaseMerge,
		Code: "traffic_workload_pending_base_merge", Path: "apps/orders/.gregale/postgres-migration-traffic.json", Revision: "head"}
	write()
	if len(posted) != 2 || len(updated) != 3 || len(updated[2].Output.Annotations) != 0 ||
		!strings.Contains(updated[2].Output.Summary, "Lock-risk advisories: 0") {
		t.Fatalf("analyzed pair without findings should update its check: %+v", updated)
	}
	if summary := updated[2].Output.Summary; !strings.Contains(summary, "Merge the workload into the linked production branch") ||
		strings.Contains(summary, "traffic_measurement_recorded") {
		t.Fatalf("new pair should publish setup guidance without prior measurement: %s", summary)
	}
}

func TestPostgresMigrationCheckNamedWorkloadSummary(t *testing.T) {
	const file = "apps/orders/migrations/042.sql"
	limit := int64(api.PostgresMigrationTrafficLockBudgetMS)
	cases := []*githubdpb.PostgresMigrationTrafficWorkload{
		{Name: "checkout", Status: "passed", Budget: &githubdpb.PostgresMigrationTrafficBudget{Code: api.PostgresMigrationTrafficBudgetPassed}},
		{Name: "inventory-sync", Status: "failed", Path: file, Budget: &githubdpb.PostgresMigrationTrafficBudget{
			Code: api.PostgresMigrationTrafficLockTimeout, Path: file, Operation: "write", LimitMs: &limit,
		}},
	}
	summary, err := postgresMigrationTrafficWorkloadSummary(cases)
	if err != nil || !strings.Contains(summary, "Workload `checkout`: **passed**") ||
		!strings.Contains(summary, "Workload `inventory-sync`: **failed**") ||
		!strings.Contains(summary, file) || !strings.Contains(summary, "synthetic write") {
		t.Fatalf("workload evidence not rendered: %s (%v)", summary, err)
	}
}

func TestPostgresMigrationCheckWriterAdvisory(t *testing.T) {
	writers := &githubdpb.PostgresMigrationWriterCompatibility{
		Status: "failed", Code: "writer_cases_failed", Path: "apps/orders/migrations/042.sql",
		FixturePath: "apps/orders/rehearsal/writers/042.json",
		Cases: []*githubdpb.PostgresMigrationWriterCase{
			{Name: "legacy-writer", Status: "failed", Code: "writer_parity_mismatch", Check: "parity"},
		},
	}
	req := &githubdpb.WritePostgresMigrationCheckRequest{
		RepoFullName: "acme/orders", RepoId: 9, PrNumber: 42, AppSlug: "orders",
		BindingId: "9926f622-5923-4b47-b5f6-b1a645274070", BaseSha: strings.Repeat("a", 40),
		HeadSha: strings.Repeat("b", 40), Status: "passed", WriterCompatibility: writers,
	}
	payload, err := postgresMigrationCheckPayload(req)
	if err != nil || payload.Conclusion != "success" || !strings.Contains(payload.Output.Summary, "Staged writer compatibility (advisory)") ||
		!strings.Contains(payload.Output.Summary, "`legacy-writer` **failed** (`writer_parity_mismatch`) · `parity`") {
		t.Fatalf("writer advisory changed or lost the smoke verdict: %+v (%v)", payload, err)
	}
	writers.Cases[0].Code = "unsafe\nmarkdown"
	if _, err := postgresMigrationCheckPayload(req); err == nil {
		t.Fatal("accepted an invalid writer case code")
	}
}
