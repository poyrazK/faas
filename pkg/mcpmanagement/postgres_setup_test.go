package mcpmanagement

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgressetup"
)

func TestPostgresSetupNamedEnvironmentResumesAfterLostBindingResponse(t *testing.T) {
	env, _ := newEnvironmentFixture(t)
	db := api.ManagedPostgresDatabase{ID: "orders-id", Name: "orders", Region: "us-east-1", State: "ready"}
	runtime := api.ManagedPostgresBinding{
		ID: "stage-runtime-id", AppID: env.appID, DatabaseID: db.ID, Scope: "staging",
		Access: "read_write", EnvironmentKey: postgressetup.RuntimeKey, State: "ready",
	}
	production := api.ManagedPostgresBinding{
		ID: "prod-migration-id", AppID: env.appID, DatabaseID: db.ID, Scope: "production",
		Access: "migration", EnvironmentKey: postgressetup.MigrationKey, State: "ready",
	}
	var mu sync.Mutex
	var migration api.ManagedPostgresBinding
	var writes []api.CreateManagedPostgresBindingRequest
	var writeKeys []string
	var secretConflict bool
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		write := func(v any) { _ = json.NewEncoder(w).Encode(v) }
		switch r.URL.Path {
		case "/v1/postgres/capabilities":
			write(api.ManagedPostgresCapabilities{Region: db.Region, CredentialAccess: []string{"read_write", "migration"}})
		case "/v1/postgres/databases":
			if r.Method == http.MethodPost {
				t.Error("explicit database reuse attempted to create a database")
				w.WriteHeader(http.StatusConflict)
				return
			}
			write(api.ManagedPostgresDatabaseList{Items: []api.ManagedPostgresDatabase{db}})
		case "/v1/postgres/databases/orders-id":
			write(db)
		case "/v1/apps/alpha/postgres-bindings":
			items := []api.AppPostgresBinding{}
			for _, b := range []api.ManagedPostgresBinding{runtime, production, migration} {
				if b.ID != "" {
					items = append(items, api.AppPostgresBinding{ID: b.ID, Database: db.Name, Scope: b.Scope, Access: b.Access, EnvironmentKey: b.EnvironmentKey, State: b.State})
				}
			}
			write(api.AppPostgresBindingList{Items: items})
		case "/v1/apps/alpha/secrets":
			if r.URL.Query().Get("scope") != "staging" {
				t.Errorf("unexpected secret scope: %s", r.URL.RawQuery)
			}
			keys := []api.AppSecretResponse{}
			if secretConflict {
				keys = append(keys, api.AppSecretResponse{Key: postgressetup.MigrationKey, Scope: "staging"})
			}
			write(api.AppSecretListResponse{Secrets: keys})
		case "/v1/postgres/databases/orders-id/bindings":
			if r.Method == http.MethodGet {
				bindings := []api.ManagedPostgresBinding{runtime, production}
				if migration.ID != "" {
					bindings = append(bindings, migration)
				}
				write(api.ManagedPostgresBindingList{Items: bindings})
				return
			}
			var req api.CreateManagedPostgresBindingRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("decode binding request: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			writes = append(writes, req)
			writeKeys = append(writeKeys, r.Header.Get("Idempotency-Key"))
			if migration.ID != "" {
				t.Error("retry attempted to replace an already-committed binding")
				write(migration)
				return
			}
			migration = api.ManagedPostgresBinding{
				ID: "stage-migration-id", AppID: req.AppID, DatabaseID: db.ID, Scope: req.Scope,
				Access: req.Access, EnvironmentKey: req.EnvironmentKey, State: "ready",
			}
			api.WriteProblem(w, api.NewProblem(503, "unavailable", "Interrupted", "response lost after commit"))
		case "/v1/postgres/bindings/stage-runtime-id":
			write(runtime)
		case "/v1/postgres/bindings/stage-migration-id":
			write(migration)
		default:
			env.serve(w, r)
		}
	}))
	t.Cleanup(backend.Close)
	store, path, key := testStateStore(t)
	opts := environmentTestOptions(backend, false)
	grant := opts.Environments.Named["shop/staging"]
	grant.Write = true
	opts.Environments.Named["shop/staging"] = grant
	opts.Capabilities = []string{api.ScopeManagedPostgresRead, api.ScopeManagedPostgresManage}
	opts.planStore, opts.planNamespace = store, "staging-postgres-setup"
	cs, ctx := connectConfiguredTestServer(t, backend, opts, "2026-07-28")
	args := map[string]any{"app": "alpha", "project": "shop", "environment": "staging", "database": "orders", "with_migrations": true, "reason": "add release-task migration credentials"}
	planTool := "gregale_plan_postgres"
	applyTool := "gregale_apply_provision"
	getTool := "gregale_get_provision"
	decodeSetup := func(result map[string]json.RawMessage) postgressetup.Plan {
		t.Helper()
		var provision struct {
			Setup postgressetup.Plan `json:"postgres_setup"`
		}
		if err := json.Unmarshal(result["provision"], &provision); err != nil {
			t.Fatal(err)
		}
		return provision.Setup
	}
	readOpts := opts
	readConsent := *opts.Environments
	readConsent.Named = maps.Clone(readConsent.Named)
	grant.Write = false
	readConsent.Named["shop/staging"] = grant
	readOpts.Environments, readOpts.planStore = &readConsent, nil
	readOpts.LocalCLI = newProvisionCLI().cli
	readCS, readCtx := connectConfiguredTestServer(t, backend, readOpts, "2026-07-28")
	readPlan := callTool(t, readCtx, readCS, planTool, args, false)
	denied := callTool(t, readCtx, readCS, applyTool, map[string]any{"plan_id": environmentPlanID(t, readPlan)}, true)
	if string(denied["code"]) != `"environment_access_denied"` {
		t.Fatalf("read consent admitted provisioning: %v", denied)
	}

	mu.Lock()
	secretConflict = true
	mu.Unlock()
	blocked := callTool(t, ctx, cs, planTool, args, false)
	setup := decodeSetup(blocked)
	if setup.Status != "blocked" || !slices.ContainsFunc(setup.Issues, func(issue postgressetup.Issue) bool { return issue.Code == "secret_key_conflict" }) {
		t.Fatalf("conflicting migration key was not planned as blocked: %+v", setup)
	}
	blockedArgs := map[string]any{"plan_id": environmentPlanID(t, blocked)}
	callTool(t, ctx, cs, applyTool, blockedArgs, true)
	blockedStatus := callTool(t, ctx, cs, getTool, blockedArgs, false)
	if string(blockedStatus["status"]) != `"failed"` || !strings.Contains(string(blockedStatus["recovery"]), `"action":"replan"`) {
		t.Fatalf("blocked plan did not tell the agent to replan: %v", blockedStatus)
	}
	mu.Lock()
	secretConflict = false
	if len(writes) != 0 {
		t.Fatalf("blocked plan wrote bindings: %+v", writes)
	}
	mu.Unlock()

	plan := callTool(t, ctx, cs, planTool, args, false)
	setup = decodeSetup(plan)
	if setup.Status != "planned" || setup.Scope != "staging" || setup.Database.ID != db.ID || setup.DatabaseAction != "reuse" ||
		len(setup.Bindings) != 2 || setup.Bindings[0].Action != "reuse" || setup.Bindings[0].ID != runtime.ID ||
		setup.Bindings[1].Action != "create" || setup.Bindings[1].Key != postgressetup.MigrationKey || setup.Bindings[1].Access != "migration" {
		t.Fatalf("unexpected setup preview: %+v", setup)
	}
	apply := map[string]any{"plan_id": environmentPlanID(t, plan)}
	callTool(t, ctx, cs, applyTool, apply, true)
	if err := opts.planStore.Close(); err != nil {
		t.Fatal(err)
	}
	restored, err := OpenStateStore(path, key)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	opts.planStore = restored
	cs, ctx = connectConfiguredTestServer(t, backend, opts, "2026-07-28")
	status := callTool(t, ctx, cs, getTool, apply, false)
	if string(status["status"]) != `"interrupted"` {
		t.Fatalf("missing interrupted receipt: %v", status)
	}
	for range 2 {
		result := callTool(t, ctx, cs, applyTool, apply, false)
		var receipt struct {
			Database api.ManagedPostgresDatabase  `json:"database"`
			Bindings []api.ManagedPostgresBinding `json:"bindings"`
			Scope    string                       `json:"scope"`
		}
		if err := json.Unmarshal(result["result"], &receipt); err != nil {
			t.Fatal(err)
		}
		if receipt.Database.ID != db.ID || receipt.Scope != "staging" || len(receipt.Bindings) != 2 ||
			receipt.Bindings[0].ID != runtime.ID || receipt.Bindings[1].ID != "stage-migration-id" ||
			!strings.Contains(string(result["next"]), postgressetup.MigrationKey) {
			t.Fatalf("unexpected setup receipt: %+v", result)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(writes) != 1 || writes[0].Scope != "staging" || writes[0].AppID != env.appID || writes[0].EnvironmentKey != postgressetup.MigrationKey ||
		writes[0].Access != "migration" || len(writeKeys) != 1 || writeKeys[0] == "" {
		t.Fatalf("unexpected writes: %+v with keys %v", writes, writeKeys)
	}
}

func TestPostgresSetupCreatesInNamedEnvironment(t *testing.T) {
	env, _ := newEnvironmentFixture(t)
	fixture := &nativeProvisionFixture{base: newLocalFixture(t, true, ""), ready: true}
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/postgres/capabilities":
			_ = json.NewEncoder(w).Encode(api.ManagedPostgresCapabilities{Region: "us-east-1", ProvisioningEnabled: true})
		case "/v1/apps/alpha/postgres-bindings":
			_ = json.NewEncoder(w).Encode(api.AppPostgresBindingList{Items: []api.AppPostgresBinding{}})
		case "/v1/apps/alpha/secrets":
			_ = json.NewEncoder(w).Encode(api.AppSecretListResponse{Secrets: []api.AppSecretResponse{}})
		default:
			if strings.HasPrefix(r.URL.Path, "/v1/postgres/") {
				fixture.serveHTTP(w, r)
				return
			}
			env.serve(w, r)
		}
	}))
	t.Cleanup(backend.Close)
	opts := environmentTestOptions(backend, false)
	grant := opts.Environments.Named["shop/staging"]
	grant.Write = true
	opts.Environments.Named["shop/staging"] = grant
	opts.Capabilities = []string{api.ScopeManagedPostgresRead, api.ScopeManagedPostgresManage}
	opts.LocalCLI = newProvisionCLI().cli
	cs, ctx := connectConfiguredTestServer(t, backend, opts, "2026-07-28")
	plan := callTool(t, ctx, cs, "gregale_plan_postgres", map[string]any{
		"app": "alpha", "project": "shop", "environment": "staging", "reason": "add a staging database",
	}, false)
	fixture.mu.Lock()
	if fixture.writes != 0 {
		t.Error("preview wrote resources")
	}
	fixture.mu.Unlock()
	result := callTool(t, ctx, cs, "gregale_apply_provision", map[string]any{"plan_id": environmentPlanID(t, plan)}, false)
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	if fixture.creates != 1 || fixture.binds != 1 || fixture.database.Name != "alpha-staging-postgres" ||
		fixture.binding.Scope != "staging" || fixture.binding.DatabaseID != fixture.database.ID ||
		!strings.Contains(string(result["result"]), fixture.binding.ID) {
		t.Fatalf("unexpected named create: database=%+v binding=%+v receipt=%v", fixture.database, fixture.binding, result)
	}
}
