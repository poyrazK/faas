package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestPostgresBackupRefreshMCPApprovalAndReplay(t *testing.T) {
	fixture := &queryFixture{operationFixture: &operationFixture{base: newLocalFixture(t, true, "release-base"), revision: 1, values: map[string]string{}}}
	appID := fixture.base.app.ID
	databaseID, bucketID := uuid.NewString(), uuid.NewString()
	const app = "alpha"
	digest := strings.Repeat("a", 64)
	prefix := "/v1/postgres/databases/" + databaseID + "/backup-refreshes/"
	var writes atomic.Int32
	var approved, bindingRemoved atomic.Bool
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/apps/alpha/resource-inventory":
			items := []api.AppResourceInventoryItem{}
			if !bindingRemoved.Load() {
				items = []api.AppResourceInventoryItem{{ID: databaseID, AppID: appID, Scope: api.DefaultEnvScope, Name: "orders", Region: "test", State: "ready", PostgresMajor: 17,
					Binding: &api.AppResourceInventoryBinding{ID: "binding-1", DatabaseID: databaseID, AppID: appID, Scope: api.DefaultEnvScope, Access: "read_write", State: "ready", EnvironmentKey: "DATABASE_URL"}}}
			}
			_ = json.NewEncoder(w).Encode(api.AppResourceInventoryResponse{SchemaVersion: 1, AppID: appID, Scope: api.DefaultEnvScope, Kind: "databases", Limit: 100,
				Total: int64(len(items)), GeneratedAt: time.Now(), Items: items})
		case r.URL.Path == prefix+"plan":
			_ = json.NewEncoder(w).Encode(api.ManagedPostgresBackupRefreshPlan{
				DatabaseID: databaseID, BucketAppID: appID, BucketID: bucketID, DailyAtUTC: "03:00",
				NextRunAt: time.Now().Add(time.Hour), PlanDigest: digest,
			})
		case strings.HasPrefix(r.URL.Path, prefix):
			id := strings.TrimPrefix(r.URL.Path, prefix)
			if r.Method == http.MethodPost {
				var req api.StartManagedPostgresBackupRefreshRequest
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.PlanDigest != digest {
					t.Errorf("apply did not send the reviewed digest: %+v (%v)", req, err)
				}
				writes.Add(1)
				if !approved.Load() {
					p := api.NewProblem(http.StatusPreconditionRequired, api.CodeApprovalRequired, "Approval required", "A person must approve this backup refresh.")
					p.AgentApproval = &api.AgentApprovalPendingInfo{ID: "backup-approval", Category: api.AgentApprovalProduction, ReviewURL: "https://gregale.dev/cli-auth?agent_approval=backup-approval"}
					api.WriteProblem(w, p)
					return
				}
			} else if writes.Load() < 2 {
				api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "No admitted refresh."))
				return
			}
			_ = json.NewEncoder(w).Encode(api.ManagedPostgresBackupRefresh{OperationID: id, DatabaseID: databaseID, State: "exporting", CreatedAt: time.Now()})
		default:
			fixture.serve(w, r)
		}
	}))
	defer backend.Close()
	opts := Options{APIBase: backend.URL, Token: testToken, Toolsets: []string{ToolsetCore, ToolsetOperate}, agentKey: true, AllowWrites: true,
		AllowedApps: map[string]string{app: appID}, Environments: &EnvironmentConsent{DefaultWrite: true},
		Capabilities: []string{api.ScopeManagedPostgresRead, api.ScopeManagedPostgresManage, api.ScopeStorageManage}}
	client, ctx := connectSelectedTestServer(t, backend, opts, "2026-07-28")
	args := postgresRestoreDrillScheduleArgs{App: app, Database: "orders"}
	out := callTool(t, ctx, client, planPostgresBackupRefreshTool, args, false)
	var id string
	if err := json.Unmarshal(out["operation_id"], &id); err != nil || uuid.Validate(id) != nil || string(out["bucket_id"]) != `"`+bucketID+`"` {
		t.Fatalf("refresh plan is missing its operation or destination: %v (%v)", out, err)
	}
	runArgs := postgresBackupRefreshRunArgs{postgresRestoreDrillScheduleArgs: args, OperationID: id}
	apply := postgresBackupRefreshApplyArgs{postgresBackupRefreshRunArgs: runArgs, PlanDigest: digest}
	out = callTool(t, ctx, client, applyPostgresBackupRefreshTool, apply, true)
	var recovery Recovery
	if err := json.Unmarshal(out["recovery"], &recovery); err != nil || recovery.Tool != waitForApprovalTool || !recovery.ReuseInputs {
		t.Fatalf("missing approval recovery: %v (%v)", out, err)
	}
	approved.Store(true)
	for range 2 {
		out = callTool(t, ctx, client, applyPostgresBackupRefreshTool, apply, false)
		if string(out["operation_id"]) != `"`+id+`"` {
			t.Fatalf("apply changed the operation identity: %v", out)
		}
	}
	callTool(t, ctx, client, getPostgresBackupRefreshTool, runArgs, false)
	bindingRemoved.Store(true)
	callTool(t, ctx, client, applyPostgresBackupRefreshTool, apply, true)
	callTool(t, ctx, client, getPostgresBackupRefreshTool, runArgs, true)
	if writes.Load() != 3 {
		t.Fatalf("wrong number of attempts, or lost consent reached apply: %d", writes.Load())
	}
}
