// adr: 650 — schema-generated APIs reuse durable app, binding and task lifecycles.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/onebox-faas/faas/pkg/api"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestDataAPITypesAtomicWriteAndCheck(t *testing.T) {
	file := filepath.Join(t.TempDir(), "database.types.ts")
	if err := writeDataAPITypes(file, false, "first"); err != nil {
		t.Fatal(err)
	}
	if err := writeDataAPITypes(file, true, "first"); err != nil {
		t.Fatal(err)
	}
	if err := writeDataAPITypes(file, true, "changed"); err == nil {
		t.Fatal("stale contract accepted")
	}
	current, _ := os.ReadFile(file)
	if string(current) != "first" {
		t.Fatal("check modified the source")
	}
	if err := writeDataAPITypes(file, false, "changed"); err != nil {
		t.Fatal(err)
	}
	current, _ = os.ReadFile(file)
	if string(current) != "changed" {
		t.Fatal("generation did not replace the file")
	}
}

func TestDataAPICreateDeploysRuntimeAfterScopedConfiguration(t *testing.T) {
	for _, tc := range []struct {
		name, mode string
		resume     bool
		readOnly   bool
		separate   bool
		bindings   string
	}{
		// New APIs are single-app (ADR-20261129120500): the serving login
		// plus the release-only migration credential.
		{name: "create", bindings: "data_api:DATABASE_URL,migration:MIGRATION_DATABASE_URL"},
		{name: "separate-migrations", separate: true, bindings: "data_api:DATABASE_URL"},
		{name: "read-only", readOnly: true, bindings: "read_only:DATABASE_URL"},
		{name: "resume-bearer", resume: true, mode: "bearer", bindings: "data_api:DATABASE_URL"},
		{name: "resume-ip-allowlist", resume: true, mode: "ip_allowlist", bindings: "data_api:DATABASE_URL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testDataAPICreateDeploysRuntime(t, tc.resume, tc.mode, tc.readOnly, tc.separate, tc.bindings)
		})
	}
}

func testDataAPICreateDeploysRuntime(t *testing.T, resume bool, mode string, readOnly, separate bool, wantBindings string) {
	resetJSONOut(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FAAS_TOKEN", "test-token")
	t.Chdir(t.TempDir())
	const database = "00000000-0000-0000-0000-000000000001"
	var dockerfile, source int32
	base := zeroConfigDeployServer(t, "notes-data", &dockerfile, &source, nil)
	defer base.Close()
	settings, publishable := 0, false
	storedKey := ""
	if resume {
		storedKey = "gpk_" + strings.Repeat("A", 43)
	}
	created := 0
	// The CLI deploys the runtime the control plane serves, not its own copy.
	served := servedDataAPIRuntime(t, "served-by-the-control-plane")
	var uploaded map[string]string
	var bindings []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET" && r.URL.Path == "/v1/apps/notes-data/data-api/runtime":
			writeJSONTest(w, served)
		case r.Method == "GET" && r.URL.Path == "/v1/postgres/databases":
			writeJSONTest(w, api.ManagedPostgresDatabaseList{Items: []api.ManagedPostgresDatabase{{ID: database, State: "ready"}}})
		case r.Method == "POST" && r.URL.Path == "/v1/apps":
			var body api.CreateAppRequest
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if body.RequireAuthn == nil || *body.RequireAuthn {
				t.Error("application JWTs would be blocked by the paid-plan owner-key default")
			}
			created++
			writeJSONTest(w, api.AppResponse{ID: "a1", Slug: "notes-data", Type: "app"})
		case r.Method == "GET" && r.URL.Path == "/v1/apps/notes-data/env":
			// A resumed create reuses the key it already stored.
			items := []map[string]any{}
			if storedKey != "" {
				items = append(items, map[string]any{"key": "DATA_API_PUBLISHABLE_KEY", "value": storedKey})
			}
			writeJSONTest(w, map[string]any{"env": items})
		case r.Method == "GET" && r.URL.Path == "/v1/apps/notes-data":
			writeJSONTest(w, map[string]any{"id": "a1", "slug": "notes-data", "type": "app", "require_authn": true, "public_auth": map[string]string{"mode": mode}})
		case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/bindings"):
			var req api.CreateManagedPostgresBindingRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
			}
			bindings = append(bindings, req.Access+":"+req.EnvironmentKey)
			writeJSONTest(w, api.ManagedPostgresBinding{ID: "binding", State: "ready"})
		case r.Method == "PATCH" || r.Method == "PUT":
			if r.Method == "PATCH" && r.URL.Path == "/v1/apps/notes-data" {
				var body api.UpdateAppRequest
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				if body.RequireAuthn == nil || *body.RequireAuthn {
					t.Error("application JWTs would be blocked by inherited edge authentication")
				}
				if mode == "ip_allowlist" {
					if body.PublicAuth != nil {
						t.Error("resume removed an explicit ingress restriction")
					}
				} else if body.PublicAuth == nil || body.PublicAuth.Mode != "open" {
					t.Error("application JWTs would be blocked by owner-key public authentication")
				}
			}
			// ChronoLake finding 21: --origins is optional; an empty secret
			// write failed the create after the app and binding existed.
			if strings.HasSuffix(r.URL.Path, "/DATA_API_ALLOWED_ORIGINS") {
				t.Error("create wrote DATA_API_ALLOWED_ORIGINS without --origins")
			}
			// The publishable key is a readable variable, not a sealed secret.
			if r.URL.Path == "/v1/apps/notes-data/env/DATA_API_PUBLISHABLE_KEY" {
				publishable = true
				var body struct {
					Value string `json:"value"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				storedKey = body.Value
			}
			settings++
			writeJSONTest(w, map[string]any{})
		case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/deployments"):
			// Eight settings: the six configured ones, query shapes (on for
			// new Data APIs, ADR-20261130200000) and the publishable key
			// (ADR-20261208120000).
			if settings != 8 || !publishable {
				t.Errorf("deployment preceded configuration: %d writes", settings)
			}
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
			}
			uploaded = uploadedSourceFiles(t, r.Header.Get("Content-Type"), body)
			r.Body = io.NopCloser(strings.NewReader(string(body)))
			base.Config.Handler.ServeHTTP(w, r)
		default:
			base.Config.Handler.ServeHTTP(w, r)
		}
	}))
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	args := []string{"create", "notes-data", "--database", database, "--issuer", "https://issuer.example", "--jwks-url", "https://issuer.example/jwks", "--audience", "notes"}
	if readOnly {
		args = append(args, "--read-only")
	}
	if resume {
		args = append(args, "--resume")
	}
	if separate {
		args = append(args, "--separate-migrations")
	}
	if code := cmdDataAPI(args); code != 0 {
		t.Fatal("create failed", code)
	}
	if got := strings.Join(bindings, ","); got != wantBindings {
		t.Fatalf("bindings %s, want %s", got, wantBindings)
	}
	wantCreated := 1
	if resume {
		wantCreated = 0
		if storedKey != "gpk_"+strings.Repeat("A", 43) {
			t.Fatalf("a resumed create replaced the publishable key clients use: %q", storedKey)
		}
	}
	if created != wantCreated || atomic.LoadInt32(&dockerfile) != 1 || atomic.LoadInt32(&source) != 1 {
		t.Fatalf("incomplete create: created=%d dockerfile=%d source=%d", created, dockerfile, source)
	}
	if !uploadedServerHas(uploaded, "served-by-the-control-plane") || !strings.Contains(uploaded["data-api/runtime-version.json"], servedRuntimeVersion) {
		t.Fatal("create did not deploy the runtime the control plane serves")
	}
	for name := range uploaded {
		// Runtime tests stay out of deployments. Vendored dependencies may
		// include their own test files in the control plane's runtime bundle.
		if strings.HasPrefix(name, "data-api/test/") || strings.Contains(name, "/.") {
			t.Fatalf("create uploaded %s", name)
		}
	}
}

func TestDataAPIRefreshUsesFreshLifecycle(t *testing.T) {
	resetJSONOut(t)
	f := authedFakeAPI(t, `{"app_id":"id","wake_id":"wake"}`, http.StatusOK)
	if code := cmdDataAPI([]string{"refresh", "notes"}); code != 0 {
		t.Fatal("refresh failed", code)
	}
	if f.sawMethod != "POST" || f.sawPath != "/v1/apps/notes/restart" || f.sawQuery != "fresh=true" {
		t.Fatalf("wrong restart: %s %s?%s", f.sawMethod, f.sawPath, f.sawQuery)
	}
}

// ADR-20261129120500: qualification and recovery verbs run under
// `data-api advanced`, and their earlier names keep working.
func TestDataAPIAdvancedVerbsKeepTheirEarlierNames(t *testing.T) {
	for _, args := range [][]string{{"advanced", "refresh", "notes"}, {"refresh", "notes"}} {
		resetJSONOut(t)
		f := authedFakeAPI(t, `{"app_id":"id","wake_id":"wake"}`, http.StatusOK)
		if code := cmdDataAPI(args); code != 0 {
			t.Fatalf("%v failed: %d", args, code)
		}
		if f.sawPath != "/v1/apps/notes/restart" {
			t.Fatalf("%v ran %s", args, f.sawPath)
		}
	}
	// Earlier tree spellings still reach their command: write readiness
	// without a collection fails its own usage check, not "unknown command".
	for _, args := range [][]string{{"write", "readiness"}, {"advanced", "write", "readiness"}} {
		resetJSONOut(t)
		var stderr strings.Builder
		old := osStderr
		osStderr = &stderr
		_ = cmdDataAPI(args)
		osStderr = old
		if strings.Contains(stderr.String(), "Unknown Data API command") {
			t.Fatalf("%v is no longer a command: %s", args, stderr.String())
		}
	}
	resetJSONOut(t)
	for _, args := range [][]string{{"advanced"}, {"advanced", "create", "notes"}, {"advanced", "nope"}} {
		if code := cmdDataAPI(args); code == 0 {
			t.Fatalf("%v accepted", args)
		}
	}
}

func TestDataAPIRefreshJSON(t *testing.T) {
	resetJSONOut(t)
	jsonOutput = true
	authedFakeAPI(t, `{"app_id":"id","wake_id":"wake"}`, http.StatusOK)
	if code := cmdDataAPI([]string{"refresh", "notes"}); code != 0 {
		t.Fatal("JSON refresh failed", code)
	}
}

func TestDataAPITypesUsesBoundedPrivateTaskAndRejectsTruncation(t *testing.T) {
	for _, truncated := range []bool{false, true} {
		t.Run(fmt.Sprint(truncated), func(t *testing.T) {
			resetJSONOut(t)
			content := "// Generated by gregale data-api types. Do not edit.\n// Schema fingerprint: " + strings.Repeat("a", 64) + "\nexport type Database = {}\n"
			response, _ := json.Marshal(map[string]any{"id": "task", "status": "succeeded", "stdout_tail": content, "output_truncated": truncated, "deployment_id": "deploy"})
			f := authedFakeAPI(t, string(response), http.StatusCreated)
			path := filepath.Join(t.TempDir(), "types.ts")
			_ = os.WriteFile(path, []byte("original"), 0600)
			code := cmdDataAPI([]string{"types", "notes", "--output", path})
			if (code != 0) != truncated {
				t.Fatalf("exit=%d truncated=%v", code, truncated)
			}
			if f.sawMethod != "POST" || f.sawPath != "/v1/apps/notes/data-api/contract-tasks" {
				t.Fatalf("wrong task endpoint %s %s", f.sawMethod, f.sawPath)
			}
			var contract api.CreateDataAPIContractTaskRequest
			if err := json.Unmarshal(f.sawBody, &contract); err != nil || contract.Kind != api.DataAPIContractTypes {
				t.Fatalf("contract task %s: %v", f.sawBody, err)
			}
			if request := contract.Kind.Request(); strings.Join(request.Command, " ") != "node /app/types.mjs" || request.MaxOutputBytes != api.DataAPIMaxOutputBytes || request.TimeoutSeconds != 60 {
				t.Fatalf("unbounded task: %+v", request)
			}
			got, _ := os.ReadFile(path)
			want := content
			if truncated {
				want = "original"
			}
			if string(got) != want {
				t.Fatal("invalid task output replaced the contract")
			}
		})
	}
}

func TestDataAPIConfiguresBindingEgressAndScopedSecrets(t *testing.T) {
	var writes []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writes = append(writes, r.Method+" "+r.URL.Path)
		switch {
		case r.URL.Path == "/v1/postgres/databases/db/bindings":
			var body api.CreateManagedPostgresBindingRequest
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body.AppID != "app" || body.Scope != "staging" || body.Access != "data_api" || body.EnvironmentKey != "DATABASE_URL" || r.Header.Get("Idempotency-Key") == "" {
				t.Errorf("wrong binding: %+v", body)
			}
			writeJSONTest(w, api.ManagedPostgresBinding{ID: "binding", State: "ready"})
		case r.Method == "PATCH":
			var body api.UpdateAppRequest
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body.EgressPorts == nil || len(*body.EgressPorts) != 1 || (*body.EgressPorts)[0] != 5432 {
				t.Error("missing plan-gated egress")
			}
			if body.RequireAuthn == nil || *body.RequireAuthn || body.PublicAuth == nil || body.PublicAuth.Mode != "open" {
				t.Error("application JWT authentication was not configured")
			}
			// The hooks must name the runtime's own lifecycle routes.
			engine, err := os.ReadFile("templates/data-api/engine.mjs")
			if err != nil || body.BeforeCheckpoint == nil || body.AfterRestore == nil {
				t.Errorf("lifecycle hooks missing: %v", err)
			} else {
				for _, hook := range []struct {
					path    string
					timeout int
					route   string
				}{{body.BeforeCheckpoint.Path, body.BeforeCheckpoint.TimeoutMS, "beforeCheckpoint: '"}, {body.AfterRestore.Path, body.AfterRestore.TimeoutMS, "afterRestore: '"}} {
					if hook.timeout != api.AfterRestoreHookMaxTimeoutMS || !strings.Contains(string(engine), hook.route+hook.path+"'") {
						t.Errorf("lifecycle hook %s (%d ms) is not the runtime's route", hook.path, hook.timeout)
					}
				}
			}
			writeJSONTest(w, api.AppResponse{ID: "app", Slug: "notes"})
		case r.Method == "PUT":
			if r.URL.Query().Get("scope") != "staging" {
				t.Error("secret scope lost")
			}
			writeJSONTest(w, map[string]any{})
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(400)
		}
	}))
	defer server.Close()
	err := configureDataAPI(context.Background(), api.NewClient(server.URL, "token"), api.AppResponse{ID: "app", Slug: "notes"}, "db", "staging", map[string]string{"DATA_API_SCHEMAS": "api"})
	if err != nil {
		t.Fatal(err)
	}
	// Seven writes: no empty DATA_API_ALLOWED_ORIGINS (ChronoLake finding 21).
	if len(writes) != 7 || !strings.HasSuffix(writes[0], "/bindings") || writes[1] != "PATCH /v1/apps/notes" {
		t.Fatalf("wrong configuration order: %v", writes)
	}
}

// ADR-20261026150000: a plan without extra egress ports keeps the other
// settings and relies on the binding's own database egress.
func TestDataAPIConfigureWithoutExtraEgressPorts(t *testing.T) {
	var patches []api.UpdateAppRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/bindings"):
			writeJSONTest(w, api.ManagedPostgresBinding{ID: "binding", State: "ready"})
		case r.Method == "PATCH":
			var body api.UpdateAppRequest
			_ = json.NewDecoder(r.Body).Decode(&body)
			patches = append(patches, body)
			if body.EgressPorts != nil {
				w.Header().Set("Content-Type", "application/problem+json")
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"status":403,"code":"` + api.CodePlanEgressPortsNotAllowed + `","title":"Plan doesn't allow extra egress ports"}`))
				return
			}
			writeJSONTest(w, api.AppResponse{ID: "app", Slug: "notes"})
		default:
			writeJSONTest(w, map[string]any{})
		}
	}))
	defer server.Close()
	if err := configureDataAPI(context.Background(), api.NewClient(server.URL, "token"), api.AppResponse{ID: "app", Slug: "notes"}, "db", "production", map[string]string{"DATA_API_SCHEMAS": "api"}); err != nil {
		t.Fatal(err)
	}
	if len(patches) != 2 || patches[1].EgressPorts != nil || patches[1].BeforeCheckpoint == nil || patches[1].AfterRestore == nil || patches[1].RequireAuthn == nil {
		t.Fatalf("patches = %+v, want one retry without egress ports that keeps the other settings", patches)
	}
}

func TestDataAPIRuntimeBounds(t *testing.T) {
	config, err := os.ReadFile("templates/data-api/config.mjs")
	if err != nil {
		t.Fatal(err)
	}
	for name, bound := range map[string]int{"sharedBudgetMs": int(api.DataAPISharedBudgetTimeout.Milliseconds()), "sharedBudgetMaxRequests": api.DataAPISharedBudgetMaxRequests, "sharedBudgetMaxWindowSeconds": api.DataAPISharedBudgetMaxWindowSeconds, "storageChunkBytes": api.DataAPIStorageChunkBytes, "storageSessionMaxActive": api.DataAPIStorageSessionMaxActive, "storageSessionHours": int(api.DataAPIStorageSessionTTL.Hours()), "changeEventsOwnerRequests": api.DataAPIChangeEventsOwnerRequests, "userConcurrencyMaxSubjects": api.DataAPIUserConcurrencyMaxSubjects, "userConcurrencyCooldownMs": api.DataAPIUserConcurrencyCooldownMS, "connectionReportMs": int(api.DataAPIRuntimeConnectionReportTimeout.Milliseconds()), "connectionReportIntervalMs": int(api.DataAPIRuntimeConnectionReportInterval.Milliseconds()), "connectionReportBytes": api.DataAPIRuntimeConnectionReportMaxBytes, "pool": api.DataAPIDefaultPoolConnections, "poolLarge": api.DataAPILargeDefaultPoolConnections, "poolLargeMinMemoryBytes": api.DataAPILargeDefaultPoolMinMemoryBytes, "poolMax": api.DataAPIMaxPoolConnections, "rows": api.DataAPIMaxRows, "bodyBytes": api.DataAPIMaxRequestBytes, "responseBytes": api.DataAPIMaxResponseBytes, "outputBytes": api.DataAPIMaxOutputBytes, "queryMs": api.DataAPIQueryTimeoutMS, "lockMs": api.DataAPILockTimeoutMS, "relations": api.DataAPIMaxRelations, "columns": api.DataAPIMaxColumns, "types": api.DataAPIMaxTypes, "queuedRequests": api.DataAPIMaxQueuedRequests, "admissionWaitMs": api.DataAPIAdmissionWaitMS, "overloadRetrySeconds": api.DataAPIOverloadRetrySeconds, "healthProbeMs": api.DataAPIHealthProbeMS, "healthBytes": api.DataAPIHealthMaxBytes, "rateLimitDefaultPerSecond": api.DataAPIRateLimitDefaultPerSecond, "rateLimitDefaultBurst": api.DataAPIRateLimitDefaultBurst, "rateLimitMaxPerSecond": api.DataAPIRateLimitMaxPerSecond, "rateLimitMaxBurst": api.DataAPIRateLimitMaxBurst, "rateLimitMaxSubjects": api.DataAPIRateLimitMaxSubjects, "rateLimitSweepMs": api.DataAPIRateLimitSweepMS, "anonymousCoarseSubjects": api.DataAPIAnonymousCoarseSubjects, "publicReadMaxRelations": api.DataAPIPublicReadMaxRelations, "publicRpcMaxFunctions": api.DataAPIPublicRPCMaxFunctions, "usageReportMs": int(api.DataAPIUsageReportTimeout.Milliseconds()), "usageReportIntervalMs": int(api.DataAPIUsageReportInterval.Milliseconds()), "usageReportMaxHours": api.DataAPIUsageReportMaxHours, "usageMonthlyCapMax": api.DataAPIUsageMonthlyCapMax, "usageRestoreJumpMs": int(api.DataAPIUsageRestoreJump.Milliseconds()), "serverKeySubjectMaxBytes": api.DataAPIServerKeySubjectMaxBytes, "publicReadMaxAgeSeconds": api.DataAPIPublicReadMaxAgeSeconds, "cacheTagMaxBytes": api.CacheTagMaxBytes, "cacheTagsMax": api.CacheTagMaxCount, "serverKeyPermissionsBytes": api.DataAPIServerKeyPermissionsMaxBytes, "serverKeyPermissionsEntries": api.DataAPIServerKeyPermissionsMaxEntries, "storageObjectDefaultBytes": api.DataAPIStorageObjectDefaultBytes, "storageObjectMaxBytes": api.DataAPIStorageObjectMaxBytes, "storageTransfers": api.DataAPIStorageTransfers, "storageTransferMs": int(api.DataAPIStorageTransferTimeout.Milliseconds()), "storageSignSeconds": int(api.DataAPIStorageSignedURLTTL.Seconds()), "storageSignMaxSeconds": int(api.DataAPIStorageSignedURLMaxTTL.Seconds()), "storageSignBodyBytes": api.DataAPIStorageSignBodyMaxBytes, "storageDownloadNameBytes": api.DataAPIStorageDownloadNameMaxBytes, "changeEventsBatch": api.DataAPIChangeEventsBatchMaxEvents, "changeEventsBatchBytes": api.DataAPIChangeEventsBatchMaxBytes, "changeEventDataBytes": api.DataAPIChangeEventDataMaxBytes, "changeEventsLeaseMs": int(api.DataAPIChangeEventsLease.Milliseconds()), "changeEventsPublishMs": int(api.DataAPIChangeEventsPublishTimeout.Milliseconds()), "changeEventsIdleMinMs": int(api.DataAPIChangeEventsIdleMin.Milliseconds()), "changeEventsIdleMaxMs": int(api.DataAPIChangeEventsIdleMax.Milliseconds()), "changeHookReportBytes": api.DataAPIChangeHookReportMaxBytes, "changeHookReportIntervalMs": int(api.DataAPIChangeHookReportInterval.Milliseconds()), "changeHookReportHeartbeatMs": int(api.DataAPIChangeHookReportHeartbeat.Milliseconds()), "changeHooksDrainWaitMs": int(api.DataAPIChangeHooksDrainWait.Milliseconds()), "accessRecheckMs": int(api.DataAPIAccessRecheckInterval.Milliseconds()), "storageTransfersPerClient": api.DataAPIStorageTransfersPerClient, "healthCacheMs": int(api.DataAPIHealthCache.Milliseconds()), "sqlDeadlineClockSkewMs": int(api.DataAPISQLDeadlineClockSkew.Milliseconds()),
		"embedBatch": api.DataAPIEmbedBatch, "embedLeaseMs": int(api.DataAPIEmbedLease.Milliseconds()), "embedRequestMs": int(api.DataAPIEmbedRequestTimeout.Milliseconds()),
		"embedIdleMinMs": int(api.DataAPIEmbedIdleMin.Milliseconds()), "embedIdleMaxMs": int(api.DataAPIEmbedIdleMax.Milliseconds()), "embedRowsPerMinute": api.DataAPIEmbedRowsPerMinute,
		"embedTextMaxChars": api.DataAPIEmbedTextMaxChars, "embedQueryMaxChars": api.DataAPIEmbedQueryMaxChars, "embedResponseBytes": api.DataAPIEmbedResponseMaxBytes,
		"embedTargetsRefreshMs": int(api.DataAPIEmbedTargetsRefresh.Milliseconds()), "embedQueryCacheEntries": api.DataAPIEmbedQueryCacheEntries, "embedQueryCacheMs": int(api.DataAPIEmbedQueryCacheTTL.Milliseconds()),
		"embedReportIntervalMs": int(api.DataAPIEmbeddingReportInterval.Milliseconds()), "embedReportHeartbeatMs": int(api.DataAPIEmbeddingReportHeartbeat.Milliseconds()),
		"embedReportBytes": api.DataAPIEmbeddingReportMaxBytes, "embedReportTables": api.DataAPIEmbeddingReportTablesMax,
		"jobDefinitionBytes": api.DataAPIJobDefinitionMaxBytes, "jobArgsBytes": api.DataAPIJobArgsMaxBytes, "jobResultBytes": api.DataAPIJobResultMaxBytes,
		"indexesMaxTables": api.DataAPIIndexesMaxTables, "authProxyBodyBytes": api.DataAPIAuthProxyMaxBodyBytes, "authProxyMs": int(api.DataAPIAuthProxyTimeout.Milliseconds()),
		"storageBatchNames": api.DataAPIStorageBatchMaxNames, "storageMultipartOverheadBytes": api.DataAPIStorageMultipartOverheadBytes} {
		if !strings.Contains(string(config), fmt.Sprintf("%s: %d", name, bound)) {
			t.Fatalf("runtime %s differs from canonical limit", name)
		}
	}
	changes, err := os.ReadFile("templates/data-api/changes.mjs")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(changes), fmt.Sprintf("changeHooksDrainPath = '%s'", api.DataAPIChangeHooksDrainPath)) {
		t.Fatal("the runtime drain path differs from the one drain schedules call")
	}
}

func TestDataAPIRejectsInvalidIssuerConfiguration(t *testing.T) {
	for _, value := range []string{"http://issuer.example", "https://user:password@issuer.example", "https:///missing", "https://issuer.example/#fragment"} {
		if dataAPIHTTPS(value) {
			t.Fatalf("accepted %q", value)
		}
	}
	if !dataAPIHTTPS("https://issuer.example/jwks") {
		t.Fatal("valid issuer rejected")
	}
	for _, value := range []string{"*", "https://app.example/path", "https://app.example?token=x"} {
		if dataAPIOrigin(value) {
			t.Fatalf("accepted origin %q", value)
		}
	}
}

func TestDataAPITypesInputValidators(t *testing.T) {
	for _, supported := range []bool{false, true} {
		t.Run(fmt.Sprint(supported), func(t *testing.T) {
			resetJSONOut(t)
			content := "// Generated by gregale data-api types. Do not edit.\n// Schema fingerprint: " + strings.Repeat("a", 64) + "\nexport type Database = {}\n"
			content += "export const inputValidators = {\n}\n"
			if supported {
				content += "export const rpcValidators = {\n}\n"
			}
			response, _ := json.Marshal(map[string]any{"id": "task", "status": "succeeded", "stdout_tail": content})
			f := authedFakeAPI(t, string(response), http.StatusCreated)
			output := filepath.Join(t.TempDir(), "database.ts")
			if err := os.WriteFile(output, []byte("original"), 0600); err != nil {
				t.Fatal(err)
			}
			code := cmdDataAPI([]string{"types", "notes", "--validators", "--output", output})
			if (code == 0) != supported {
				t.Fatalf("code=%d supported=%v", code, supported)
			}
			var contract api.CreateDataAPIContractTaskRequest
			if err := json.Unmarshal(f.sawBody, &contract); err != nil {
				t.Fatal(err)
			}
			if request := contract.Kind.Request(); f.sawPath != "/v1/apps/notes/data-api/contract-tasks" || strings.Join(request.Command, " ") != "node /app/types.mjs --validators" || request.TimeoutSeconds != 60 || request.MaxOutputBytes != api.AppTaskDefaultMaxOutputBytes {
				t.Fatalf("unexpected task: %s %+v", f.sawPath, request)
			}
			got, _ := os.ReadFile(output)
			want := "original"
			if supported {
				want = content
			}
			if string(got) != want {
				t.Fatal("unsupported runtime replaced the file")
			}
		})
	}
	resetJSONOut(t)
	if code := cmdDataAPI([]string{"types", "notes", "--validators", "--snapshot"}); code == 0 {
		t.Fatal("accepted incompatible outputs")
	}
}
