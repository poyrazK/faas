package mcpmanagement

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
)

func testScopedRecoveryHandoffCredential(t *testing.T, backend *httptest.Server, opts Options, record recoveryHandoffReleaseRecord,
	otherEnvironment string, original environmentPromotionBackupHandoff,
) {
	t.Helper()
	var handler http.Handler
	bridge := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { handler.ServeHTTP(w, r) }))
	t.Cleanup(bridge.Close)
	service, err := NewHTTPService(HTTPOptions{
		APIBase: backend.URL, ResourceURL: bridge.URL + "/mcp", RedirectURIs: []string{testRedirect},
	})
	if err != nil {
		t.Fatal(err)
	}
	handler = service.Handler()
	opts.Toolsets = []string{ToolsetAll}
	client := api.NewClient(backend.URL, testToken)
	server, manager, err := newManagementServer(client, opts)
	if err != nil {
		t.Fatal(err)
	}
	const parent = "gmcp_at_fixture_original_parent"
	grant := &oauthGrant{
		id: "original", accountID: "account-one", approved: true, server: server, management: manager, client: client,
		lastUsed: time.Now(), expires: time.Now().Add(time.Hour), accessExpires: time.Now().Add(time.Minute),
		accessHash: tokenHash(parent),
	}
	r := service.remote
	r.mu.Lock()
	r.grants[grant.id], r.access[grant.accessHash] = grant, grant
	r.mu.Unlock()
	f := &remoteFixture{t: t, server: bridge, client: bridge.Client(), resource: bridge.URL + "/mcp"}
	t.Run("github oidc", func(t *testing.T) {
		oidcFixture := &remoteFixture{t: t, server: f.server, client: f.client, resource: f.resource}
		testRecoveryHandoffOIDC(t, oidcFixture, r, grant, parent, record)
	})
	issue := func(bearer string, input recoveryHandoffReleaseRecord, want int) map[string]json.RawMessage {
		t.Helper()
		data, _ := json.Marshal(input)
		res := f.request(http.MethodPost, "/mcp/recovery-handoff-credentials", bytes.NewReader(data), "application/json", bearer)
		defer res.Body.Close()
		var result map[string]json.RawMessage
		decodeResponse(t, res, &result)
		if res.StatusCode != want || res.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("issue got HTTP %d, want %d", res.StatusCode, want)
		}
		return result
	}
	wrong := record
	wrong.OperationID = uuid.NewString()
	if result := issue(parent, wrong, http.StatusBadRequest); string(result["error"]) != `"recovery_scope_mismatch"` || result["access_token"] != nil {
		t.Fatalf("issued a credential for another operation")
	}
	wrong = record
	wrong.EnvironmentID = otherEnvironment
	if result := issue(parent, wrong, http.StatusBadRequest); result["access_token"] != nil {
		t.Fatalf("issued a credential for another destination")
	}
	issueValid := func() string {
		t.Helper()
		result := issue(parent, record, http.StatusCreated)
		var token string
		var expiry time.Time
		if json.Unmarshal(result["access_token"], &token) != nil || token == "" || token == parent ||
			json.Unmarshal(result["expires_at"], &expiry) != nil || !time.Now().Before(expiry) || expiry.After(grant.accessExpires) {
			t.Fatal("invalid delegated access token or expiry")
		}
		return token
	}
	bearer := issueValid()
	t.Run("one read tool", func(t *testing.T) {
		cs, ctx := f.connect(tokenResponse{AccessToken: bearer}, "2026-07-28")
		tools, err := cs.ListTools(ctx, nil)
		if err != nil || len(tools.Tools) != 1 || tools.Tools[0].Name != projectBackupScheduleRecoveryStatusTool {
			t.Fatalf("delegated tool catalog: %v (%v)", tools, err)
		}
		args := map[string]any{
			"project": "shop", "plan_id": record.SchedulePlanID, "database": record.DatabaseID,
			"promotion_plan_id": record.PromotionPlanID, "promotion_environment_id": record.EnvironmentID,
		}
		read := callTool(t, ctx, cs, projectBackupScheduleRecoveryStatusTool, args, false)
		var handoff environmentPromotionBackupHandoff
		var recheck api.BackupSchedulePromotionRecheck
		if json.Unmarshal(read["promotion_handoff"], &handoff) != nil || !reflect.DeepEqual(handoff, original) ||
			json.Unmarshal(read["promotion_recheck"], &recheck) != nil || len(recheck.Environments) != 1 ||
			recheck.Environments[0].EnvironmentID != record.EnvironmentID || strings.Contains(string(read["promotion_recheck"]), otherEnvironment) ||
			read["first_run"] != nil || read["environments"] != nil {
			t.Fatalf("read did not preserve a destination-only handoff: %v", read)
		}
		args["promotion_environment_id"] = otherEnvironment
		denied := callTool(t, ctx, cs, projectBackupScheduleRecoveryStatusTool, args, true)
		if string(denied["code"]) != `"recovery_scope_mismatch"` {
			t.Fatalf("a read for another destination was not denied: %v", denied)
		}
		args["promotion_environment_id"], args["database"] = record.EnvironmentID, uuid.NewString()
		denied = callTool(t, ctx, cs, projectBackupScheduleRecoveryStatusTool, args, true)
		if string(denied["code"]) != `"recovery_scope_mismatch"` {
			t.Fatalf("a read for another database was not denied: %v", denied)
		}
		result, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: applyEnvironmentPromotionTool, Arguments: original.Arguments})
		if err == nil && (result == nil || !result.IsError) {
			t.Fatal("delegated bearer invoked the environment promotion apply tool")
		}
	})
	issue(bearer, record, http.StatusUnauthorized)

	expectUnauthorized := func(token string) {
		t.Helper()
		response := f.request(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`), "application/json", token)
		defer response.Body.Close()
		if response.StatusCode != http.StatusUnauthorized {
			t.Fatalf("delegated bearer remained usable: HTTP %d", response.StatusCode)
		}
	}
	r.mu.Lock()
	expired := r.recoveryCredentials[tokenHash(bearer)]
	expired.expiresAt = time.Now().Add(-time.Second)
	r.recoveryCredentials[tokenHash(bearer)] = expired
	r.mu.Unlock()
	expectUnauthorized(bearer)

	bearer = issueValid()
	r.mu.Lock()
	delete(r.access, grant.accessHash)
	r.mu.Unlock()
	expectUnauthorized(bearer)
}

func TestRecoveryHandoffCredentialBoundsPolling(t *testing.T) {
	now := time.Now()
	originalWindow := now.Add(5 * time.Minute)
	receipt := backupScheduleRecoveryWithHandoff{
		ProjectBackupScheduleRecoveryStatus: api.ProjectBackupScheduleRecoveryStatus{
			PromotionRecheck: &api.BackupSchedulePromotionRecheck{
				Environments: []api.BackupSchedulePromotionEnvironmentCheck{{EnvironmentID: "production-id"}},
			},
		},
		PromotionHandoff: environmentPromotionBackupHandoff{
			EnvironmentID: "production-id", Action: "wait", PollUntil: &originalWindow, PollAfterSeconds: 10,
		},
	}
	for _, tc := range []struct {
		lease         time.Time
		pollAvailable bool
	}{
		{now.Add(time.Minute), true},
		{now.Add(3 * time.Second), false},
	} {
		projected, err := recoveryHandoffReadProjection(receipt, tc.lease)
		if err != nil {
			t.Fatal(err)
		}
		handoff := projected["promotion_handoff"].(environmentPromotionBackupHandoff)
		if tc.pollAvailable {
			if handoff.PollUntil == nil || !handoff.PollUntil.Equal(tc.lease) || handoff.PollAfterSeconds != 10 {
				t.Fatalf("polling did not honor the credential lease: %+v", handoff)
			}
		} else if handoff.PollUntil != nil || handoff.PollAfterSeconds != 0 {
			t.Fatalf("polling was offered after the last safe polling time: %+v", handoff)
		}
	}
}
