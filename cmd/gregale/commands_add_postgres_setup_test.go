package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgressetup"
)

func TestAddPostgresMigrationSetup(t *testing.T) {
	const (
		appID      = "app-1"
		databaseID = "3f1c2a9e-8b7d-4c6e-9a1b-0d2e4f6a8c10"
		runtimeKey = "ORDERS_DATABASE_URL"
	)
	scope := "staging"
	app := api.AppResponse{ID: appID, Slug: "checkout", Type: "app", ProjectID: "project-1"}
	database := api.ManagedPostgresDatabase{ID: databaseID, Name: "checkout-postgres", Region: "eu-central-1", State: "ready"}
	capabilities := api.ManagedPostgresCapabilities{
		ContractVersion: 1, Region: database.Region, ProvisioningEnabled: true, DatabaseLimit: 3,
		ServiceClasses: []string{"development"}, Availability: []string{"single_zone"},
		CredentialAccess: []string{"read_write", "migration", "replica_only"}, ScaleToZero: true,
	}
	var mu sync.Mutex
	var databaseCreates, runtimeCreates, migrationCreates int
	var allowWrites, allowMigration, provisioned bool
	var conflictingKey string
	var bindings []api.ManagedPostgresBinding
	catalogPath := "/v1/orgs/acme/postgres/databases"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if req.Method != http.MethodGet && (!allowWrites || req.Method != http.MethodPost || req.Header.Get("Idempotency-Key") == "") {
			t.Errorf("unexpected write or missing idempotency key on %s %s", req.Method, req.URL)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		response := json.NewEncoder(w)
		switch req.URL.Path {
		case "/v1/apps/checkout":
			if environment := req.URL.Query().Get("environment"); environment != "" && environment != scope {
				t.Errorf("unexpected environment %q", environment)
			}
			_ = response.Encode(app)
		case "/v1/orgs/acme/postgres/capabilities":
			wantRegion := ""
			if provisioned {
				wantRegion = database.Region
			}
			if req.URL.Query().Get("region") != wantRegion {
				t.Errorf("capabilities path %s, want region %q", req.URL, wantRegion)
			}
			_ = response.Encode(capabilities)
		case catalogPath:
			if req.Method == http.MethodPost {
				var create api.CreateManagedPostgresDatabaseRequest
				if err := json.NewDecoder(req.Body).Decode(&create); err != nil || create.Region != database.Region {
					t.Errorf("create request region = %q, want %q (%v)", create.Region, database.Region, err)
				}
				databaseCreates++
				provisioned = true
				_ = response.Encode(database)
				return
			}
			var list api.ManagedPostgresDatabaseList
			if provisioned {
				list.Items = []api.ManagedPostgresDatabase{database}
			}
			_ = response.Encode(list)
		case "/v1/apps/checkout/postgres-bindings":
			var list api.AppPostgresBindingList
			for _, binding := range bindings {
				list.Items = append(list.Items, api.AppPostgresBinding{ID: binding.ID, Database: database.Name, Scope: scope,
					EnvironmentKey: binding.EnvironmentKey, Access: binding.Access, State: binding.State})
			}
			_ = response.Encode(list)
		case "/v1/apps/checkout/secrets":
			if req.URL.Query().Get("scope") != scope {
				t.Errorf("unexpected secret scope %s", req.URL)
			}
			var list api.AppSecretListResponse
			if conflictingKey != "" {
				list.Secrets = append(list.Secrets, api.AppSecretResponse{Key: conflictingKey, Scope: scope})
			}
			_ = response.Encode(list)
		case catalogPath + "/" + databaseID + "/bindings":
			if req.Method == http.MethodGet {
				_ = response.Encode(api.ManagedPostgresBindingList{Items: bindings})
				return
			}
			var create api.CreateManagedPostgresBindingRequest
			if err := json.NewDecoder(req.Body).Decode(&create); err != nil || create.AppID != appID || create.Scope != scope {
				t.Errorf("binding request = %+v, %v", create, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			switch create.EnvironmentKey {
			case runtimeKey:
				runtimeCreates++
				if create.Access != "read_write" {
					t.Errorf("runtime access = %s", create.Access)
				}
			case postgressetup.MigrationKey:
				migrationCreates++
				if create.Access != "migration" {
					t.Errorf("migration access = %s", create.Access)
				}
				if !allowMigration {
					w.WriteHeader(http.StatusServiceUnavailable)
					_ = response.Encode(map[string]any{"status": 503, "code": "migration_unavailable", "detail": "private-provider-message"})
					return
				}
			default:
				t.Errorf("unexpected key %q", create.EnvironmentKey)
			}
			binding := api.ManagedPostgresBinding{ID: create.EnvironmentKey + "-id", DatabaseID: databaseID, AppID: appID,
				Scope: scope, EnvironmentKey: create.EnvironmentKey, Access: create.Access, State: "ready"}
			bindings = append(bindings, binding)
			_ = response.Encode(binding)
		default:
			t.Errorf("unexpected request %s %s", req.Method, req.URL)
			http.NotFound(w, req)
		}
	}))
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	var output bytes.Buffer
	previousOut := osStdout
	osStdout = &output
	t.Cleanup(func() { osStdout = previousOut })
	args := []string{"--org", "acme", "add", "postgres", "--app", "checkout", "--scope", scope,
		"--environment-key", runtimeKey, "--with-migrations", "--wait-timeout", "0s", "--json"}
	runSetup := func(wantExit int, extra ...string) addPostgresSetupReport {
		t.Helper()
		output.Reset()
		if code := run(append(slices.Clone(args), extra...)); code != wantExit {
			t.Fatalf("exit = %d, want %d\n%s", code, wantExit, &output)
		}
		var report addPostgresSetupReport
		if err := json.Unmarshal(output.Bytes(), &report); err != nil {
			t.Fatalf("decode report: %v\n%s", err, &output)
		}
		if strings.Contains(output.String(), "private-provider-message") || report.Scope != scope || report.Organization != "acme" || len(report.Bindings) != 2 {
			t.Fatalf("unexpected report: %s", &output)
		}
		return report
	}

	plan := runSetup(0, "--dry-run")
	if plan.Status != "planned" || plan.DatabaseAction != "create" || plan.Database.Region != database.Region || plan.Bindings[1].Key != postgressetup.MigrationKey {
		t.Fatalf("unexpected dry run: %+v", plan)
	}
	output.Reset()
	replicaArgs := slices.DeleteFunc(slices.Clone(args), func(arg string) bool { return arg == "--with-migrations" })
	if code := run(append(replicaArgs, "--dry-run", "--class", "development", "--access", "replica_only")); code != 1 {
		t.Fatalf("replica-only development preview returned %d: %s", code, &output)
	}
	var replicaPlan addPostgresSetupReport
	if err := json.Unmarshal(output.Bytes(), &replicaPlan); err != nil || replicaPlan.Status != "blocked" ||
		!slices.ContainsFunc(replicaPlan.Issues, func(issue postgressetup.Issue) bool {
			return issue.Code == "access_unavailable" && strings.Contains(issue.Detail, "--class production")
		}) {
		t.Fatalf("preview did not report the creation rule: %+v, %v", replicaPlan, err)
	}
	mu.Lock()
	conflictingKey = postgressetup.MigrationKey
	mu.Unlock()
	blocked := runSetup(1, "--dry-run")
	if blocked.Status != "blocked" || !slices.ContainsFunc(blocked.Issues, func(issue postgressetup.Issue) bool { return issue.Code == "secret_key_conflict" }) {
		t.Fatalf("expected key conflict: %+v", blocked)
	}
	mu.Lock()
	conflictingKey = ""
	allowWrites = true
	mu.Unlock()
	incomplete := runSetup(1)
	if incomplete.Status != "incomplete" || incomplete.Database.ID != databaseID ||
		incomplete.Bindings[0].State != "ready" || incomplete.Bindings[0].ID == "" || incomplete.Bindings[1].State != "planned" {
		t.Fatalf("expected durable partial progress: %+v", incomplete)
	}
	mu.Lock()
	allowMigration = true
	mu.Unlock()
	completed := runSetup(0)
	wantDoctor := []string{"gregale", "--org", "acme", "postgres", "doctor", databaseID, "--app", "checkout", "--scope", scope, "--env", runtimeKey}
	if completed.Status != "ready" || completed.DatabaseAction != "reuse" || completed.Bindings[0].Action != "reuse" ||
		completed.Bindings[1].State != "ready" || !slices.Equal(completed.DoctorArgv, wantDoctor) {
		t.Fatalf("expected resumed setup: %+v", completed)
	}
	mu.Lock()
	defer mu.Unlock()
	if databaseCreates != 1 || runtimeCreates != 1 || migrationCreates < 2 {
		t.Errorf("creates: database=%d runtime=%d migration attempts=%d", databaseCreates, runtimeCreates, migrationCreates)
	}
}
