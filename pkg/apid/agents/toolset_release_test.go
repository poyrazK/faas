package agents_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/agentmcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
)

// Exercise the real discovery response. These stores advertise capabilities
// through their method sets. No live services are needed for discovery.
func TestAgentToolsetRelease(t *testing.T) {
	data, err := os.ReadFile("../../../scripts/agent-tools/inventory.json")
	if err != nil {
		t.Fatal(err)
	}
	var groups map[string][]string
	if err := json.Unmarshal(data, &groups); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile("../../../scripts/agent-tools/required.json")
	if err != nil {
		t.Fatal(err)
	}
	var required map[string][]string
	if err := json.Unmarshal(data, &required); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile("../../../scripts/agent-tools/types.json")
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	f, _, _ := newSandboxFixture(t)
	h := f.h
	files, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h.Store = agentstore.New(nil)
	h.EventSubscriptions = agentstore.New(nil)
	h.Files = files
	h.DesktopOpen = (&fakeDesktop{}).admit
	pg := state.NewPgStore(nil)
	h.Sleeps = pg
	h.SchedulesEnabled = func() bool { return true }
	h.WorkQueues = pg
	h.PipelineToolEnabled, h.TaskToolEnabled = true, true
	check := func(t *testing.T, off ...string) {
		t.Helper()
		if h.ApprovalInbox == nil {
			off = append(off, "approval-inbox")
		}
		if h.MissionsReleased == nil {
			off = append(off, "missions")
		}
		if h.MissionsReleased == nil || h.MissionChannelReleased == nil {
			off = append(off, "mission-channel")
		}
		if h.MissionsReleased == nil || h.MissionTaskToolsReleased == nil {
			off = append(off, "mission-tasks")
		}
		if h.DirectoryReleased == nil {
			off = append(off, "directory")
		}
		if h.Market == nil || !h.Market.InUse() {
			off = append(off, "market")
		}
		if !h.Observations.StorageReady() {
			off = append(off, "storage")
		}
		if !h.Observations.StorageReady() || !h.Observations.StorageLinks {
			off = append(off, "storage-links")
		}
		if !h.Observations.StorageReady() || !h.Observations.StorageWrites {
			off = append(off, "storage-writes")
		}
		if slices.Contains(off, "storage-writes") || slices.Contains(off, "artifacts") {
			off = append(off, "storage-artifact-uploads")
		}
		if !h.Observations.StorageReady() || slices.Contains(off, "artifacts") {
			off = append(off, "storage-object-imports", "storage-batch-imports")
		}
		if h.Observations == nil || !h.Observations.PostgresEnabled {
			off = append(off, "postgres")
		}
		if h.Observations == nil || !h.Observations.PostgresEnabled || !h.Observations.PostgresMigrations {
			off = append(off, "postgres-migrations")
		}
		if h.Observations == nil || !h.Observations.PostgresEnabled || !h.Observations.PostgresExports || slices.Contains(off, "artifacts") {
			off = append(off, "postgres-exports")
		}
		if h.Observations == nil || !h.Observations.JobsEnabled {
			off = append(off, "jobs")
		}
		if h.Observations == nil || !h.Observations.JobsEnabled || !h.Observations.JobRunsEnabled {
			off = append(off, "job-runs")
		}
		if h.Observations == nil || !h.Observations.StoredWorkflowsEnabled {
			off = append(off, "stored-workflows")
		}
		if h.Observations == nil || !h.Observations.StoredWorkflowsEnabled || !h.Observations.WorkflowResumeEnabled {
			off = append(off, "workflow-resume")
		}
		if h.Observations == nil || !h.Observations.InfrastructureEnabled {
			off = append(off, "infrastructure")
		}
		if h.Observations == nil || !h.Observations.CostsEnabled {
			off = append(off, "costs")
		}
		rec := httptest.NewRecorder()
		h.Toolset(rec, httptest.NewRequest(http.MethodGet, "/v1/agent-tools/.well-known/rap-toolset", nil))
		var manifest struct {
			Name, Endpoint string
			Tools          []struct {
				Name, Description string
				InputSchema       struct {
					Type       string
					Properties map[string]json.RawMessage
					Required   []string
				}
			}
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &manifest); err != nil || rec.Code != 200 || manifest.Name != "gregale" || manifest.Endpoint != h.CallbackBaseURL+"/v1/agent-tools/invoke" {
			t.Fatalf("discovery HTTP %d: %v", rec.Code, err)
		}
		var expected, got []string
		for group, names := range groups {
			if !slices.Contains(off, group) {
				expected = append(expected, names...)
			}
		}
		for _, tool := range manifest.Tools {
			if !h.HasToolHandler(tool.Name) {
				t.Errorf("advertised tool %q has no dispatch route", tool.Name)
			}
			if tool.Description == "" || tool.InputSchema.Type != "object" || tool.InputSchema.Properties == nil {
				t.Errorf("incomplete schema for %s", tool.Name)
			}
			want, ok := required[tool.Name]
			slices.Sort(want)
			slices.Sort(tool.InputSchema.Required)
			if !ok || !slices.Equal(want, tool.InputSchema.Required) {
				t.Errorf("%s requires %v, expected %v", tool.Name, tool.InputSchema.Required, want)
			}
			for _, p := range tool.InputSchema.Required {
				if _, ok := tool.InputSchema.Properties[p]; !ok {
					t.Errorf("%s requires undeclared field %s", tool.Name, p)
				}
			}
			for field := range fields[tool.Name] {
				if field == "required_artifacts" && slices.Contains(off, "publications") {
					continue
				}
				if _, present := tool.InputSchema.Properties[field]; !present {
					t.Errorf("%s omitted %s with disabled groups %v", tool.Name, field, off)
				}
			}
			switch tool.Name {
			case "gregale_enqueue", "gregale_enqueue_batch", "gregale_enqueue_after":
				props := tool.InputSchema.Properties
				_, files := props["required_artifacts"]
				if props["result_schema"] == nil || files != slices.Contains(expected, "gregale_publish_work_artifact") {
					t.Errorf("%s output contract fields do not match available tools", tool.Name)
				}
			}
			if slices.Contains(got, tool.Name) {
				t.Errorf("duplicate tool %s", tool.Name)
			}
			got = append(got, tool.Name)
		}
		slices.Sort(got)
		slices.Sort(expected)
		if !slices.Equal(expected, got) {
			t.Fatalf("expected %v, got %v", expected, got)
		}
		if path := os.Getenv("GREGALE_TEST_AGENT_MANIFEST"); path != "" && len(off) == 0 {
			if err := os.WriteFile(path, rec.Body.Bytes(), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	check(t, "mcp", "mcp-oauth", "observability", "log-search", "release-recovery", "app-changes", "env-changes", "releases")
	h.MCPConnections = pg
	check(t, "mcp-oauth", "observability", "log-search", "release-recovery", "app-changes", "env-changes", "releases")
	h.InvokeMCP = func(context.Context, agentmcp.Thread, agentmcp.Request) (any, error) { return nil, nil }
	check(t, "observability", "log-search", "release-recovery", "app-changes", "env-changes", "releases")
	h.Observations = &agents.Observations{Store: pg,
		Health: func(context.Context, state.Account, state.App) api.AppHealthResponse { return api.AppHealthResponse{} },
		Metrics: func(context.Context, string, string) (api.AppMetricsResponse, string) {
			return api.AppMetricsResponse{}, ""
		},
		Previous: func(context.Context, string, state.Deployment) (*state.Deployment, error) { return nil, nil },
	}
	check(t, "log-search", "release-recovery", "app-changes", "env-changes", "releases")
	h.Observations.InfrastructureEnabled = true
	check(t, "log-search", "release-recovery", "app-changes", "env-changes", "releases")
	h.Observations.InfrastructureEnabled = false
	h.Observations.CostsEnabled = true
	check(t, "log-search", "release-recovery", "app-changes", "env-changes", "releases")
	h.Observations.InfrastructureEnabled = true
	h.Observations.PostgresEnabled = true
	check(t, "log-search", "release-recovery", "app-changes", "env-changes", "releases")
	h.Observations.PostgresExports = true
	h.Observations.JobsEnabled = true
	check(t, "log-search", "release-recovery", "app-changes", "env-changes", "releases")
	h.Observations.JobRunsEnabled = true
	h.Observations.StoredWorkflowsEnabled = true
	check(t, "log-search", "release-recovery", "app-changes", "env-changes", "releases")
	h.Observations.WorkflowResumeEnabled = true
	h.Observations.PostgresMigrations = true
	check(t, "log-search", "release-recovery", "app-changes", "env-changes", "releases")
	storageOnline := false
	h.Observations.StorageEnabled = func() bool { return storageOnline }
	check(t, "log-search", "release-recovery", "app-changes", "env-changes", "releases")
	storageOnline = true
	check(t, "log-search", "release-recovery", "app-changes", "env-changes", "releases")
	h.Observations.StorageWrites = true
	check(t, "log-search", "release-recovery", "app-changes", "env-changes", "releases")
	h.Files = nil
	check(t, "log-search", "release-recovery", "app-changes", "env-changes", "releases", "artifacts", "publications")
	h.Files = files
	h.Observations.StorageLinks = true
	check(t, "log-search", "release-recovery", "app-changes", "env-changes", "releases")
	h.Observations.RecoveryEnabled = true
	check(t, "log-search", "app-changes", "env-changes", "releases")
	h.Observations.Changes = &agents.AppChanges{Store: pg}
	check(t, "log-search", "env-changes", "releases")
	h.Observations.Changes.Releases = &agents.ReleaseTools{Store: pg}
	check(t, "log-search", "env-changes")
	h.Observations.Changes.PublicKeys = map[string]bool{"LOG_LEVEL": true}
	check(t, "log-search")
	h.Observations.Logs = func() state.LogEventStore { return pg }
	h.ApprovalInbox = pg
	check(t)
	released := func(context.Context, state.Account, string) bool { return true }
	h.MissionChannelReleased = released // needs missions
	check(t)
	h.MissionsReleased = released
	check(t)
	h.DirectoryReleased = released
	shop := &fakeMarket{}
	h.Market = shop // hidden until a service is listed
	check(t)
	shop.inUse = true
	check(t)
	h.WorkQueues = nil
	check(t, "queues", "pools", "publications")
	h.WorkQueues = pg
	h.ExecOpen = nil
	check(t, "sandbox", "artifacts", "publications")
	h.SchedulesEnabled = func() bool { return false }
	h.TaskToolEnabled, h.PipelineToolEnabled = false, false
	check(t, "sandbox", "artifacts", "publications", "schedules", "task", "pipeline", "mcp")
}
