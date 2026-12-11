package journeys

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// customerOperationsSDK is the published Node SDK the Operations starters
// install instead of their bundled tarball.
const customerOperationsSDK = "^0.1.0"

// TestCustomerOperations is the Operations beta journey (ADR-20261017102231
// amendment 1, Stage B): for each source-deployed execution kind, deploy the
// starter, start an operation as a platform tenant and wait for its typed
// result. Admission needs the operations flag for the journey account and the
// operator's operations_general_admission switch; the journey skips while the
// flag is off, unless GREGALE_JOURNEY_REQUIRE_OPERATIONS=1 makes that a failure.
func TestCustomerOperations(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	if os.Getenv("GREGALE_JOURNEY_REQUIRE_OPERATIONS") != "1" {
		requireCapabilities(t, tg, "operations")
	}
	for _, kind := range []struct{ name, template string }{
		{"http", "customer-operation-export"},
		{"workflow", "customer-operation-workflow-export"},
	} {
		t.Run(kind.name, func(t *testing.T) {
			t.Parallel()
			testCustomerOperationKind(t, tg, kind.name, kind.template)
		})
	}
}

func testCustomerOperationKind(t *testing.T, tg *target, kind, template string) {
	slug := tg.app(t, "ops-"+kind)
	var definitionID, tenantToken, operationID string
	s := newStory(t)

	s.step("deploy_starter", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "src")
		tg.ok(t, 2*time.Minute, "init", "--template", template, "--path", dir)
		useRegistrySDK(t, dir)
		tg.ok(t, 2*time.Minute, "deploy", "--name", slug, "--create-only", "--yes", "--no-require-authn")
		tg.ok(t, 5*time.Minute, "env", "set", "--app", slug, "GREGALE_API_URL="+tg.api, "GREGALE_EXPORT_SCOPE=default", "HOST=0.0.0.0")
		receipt := tg.deployWith(t, slug, false, "--path", dir, "--platform-tenant-required")
		res := tg.ok(t, time.Minute, "customer-operations", "definitions", "get", "customer-export",
			"--app", slug, "--deployment", str(receipt, "id"))
		definitionID = str(object(t, res.stdout), "id")
		if definitionID == "" {
			t.Fatalf("definition get printed no id: %s", tail(string(res.stdout), 500))
		}
	})

	s.step("tenant_credential", func(t *testing.T) {
		ref := tg.slug("ops-" + kind)
		tenant := object(t, tg.ok(t, time.Minute, "api", "tenant", "create", "--external-ref", ref, "--name", "Operations journey "+kind).stdout)
		tenantID := str(tenant, "id")
		if tenantID == "" {
			t.Fatalf("tenant create printed no id: %s", compact(tenant))
		}
		r := tg.apiCall(http.MethodPost, "/v1/account/platform-tenants/"+tenantID+"/access-tokens", map[string]any{
			"name":   "operations-journey",
			"scopes": []string{"platform_tenant:operations:read", "platform_tenant:operations:manage"},
		}, tg.token)
		if r.status != http.StatusCreated {
			t.Fatalf("mint tenant token: %s", r)
		}
		tenantToken = str(jsonBody(t, r), "token")
		if tenantToken == "" {
			t.Fatal("tenant token response carried no token")
		}
		tg.addSensitive(tenantToken)
	})

	s.step("start_as_tenant", func(t *testing.T) {
		body, _ := json.Marshal(map[string]any{"definition_id": definitionID, "input": map[string]any{"count": 3}})
		r := send(http.MethodPost, tg.api+"/v1/platform-tenant-self/customer-operations", map[string]string{
			"Authorization":   "Bearer " + tenantToken,
			"Content-Type":    "application/json",
			"Idempotency-Key": "journey-" + tg.runID + "-" + kind,
		}, body)
		if r.status == http.StatusServiceUnavailable {
			t.Fatalf("Operations admission is closed for this account: turn on operations_general_admission and the operations flag (ADR-20261017102231 amendment 2): %s", r)
		}
		if r.status != http.StatusAccepted {
			t.Fatalf("start: %s", r)
		}
		operationID = str(jsonBody(t, r), "id")
		if operationID == "" {
			t.Fatalf("start accepted without an id: %s", r)
		}
	})

	s.step("result_succeeds", func(t *testing.T) {
		start := time.Now()
		var last map[string]any
		eventually(t, "the operation succeeds", 5*time.Minute, 3*time.Second, func() (bool, string) {
			r := fetch(http.MethodGet, tg.api+"/v1/platform-tenant-self/customer-operations/"+operationID,
				map[string]string{"Authorization": "Bearer " + tenantToken})
			if r.status != http.StatusOK {
				return false, r.String()
			}
			last = jsonBody(t, r)
			state := str(last, "state")
			if state == "failed" || state == "cancelled" || state == "requires_reconciliation" {
				t.Fatalf("operation ended %s (%s): %s", state, str(last, "failure_code"), compact(last))
			}
			return state == "succeeded", "state " + state
		})
		t.Logf("metric operations_%s_start_to_success_s=%.1f", kind, time.Since(start).Seconds())
		if field(last, "result") == nil {
			t.Fatalf("succeeded without a result: %s", compact(last))
		}
	})

	s.check("owner_sees_success", func(t *testing.T) {
		res := tg.ok(t, time.Minute, "customer-operations", "get", operationID, "--app", slug)
		if doc := object(t, res.stdout); str(doc, "state") != "succeeded" {
			t.Fatalf("owner view = %s; want succeeded", compact(doc))
		}
	})
}

// useRegistrySDK points a starter at the published SDK instead of the tarball
// its README asks developers to build.
func useRegistrySDK(t *testing.T, dir string) {
	t.Helper()
	path := filepath.Join(dir, "package.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	const bundled = `"file:packages/gregale-sdk.tgz"`
	if !strings.Contains(string(raw), bundled) {
		t.Fatalf("starter package.json no longer bundles the SDK tarball; update the journey: %s", raw)
	}
	patched := strings.Replace(string(raw), bundled, `"`+customerOperationsSDK+`"`, 1)
	if err := os.WriteFile(path, []byte(patched), 0o644); err != nil {
		t.Fatal(err)
	}
}
