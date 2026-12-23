// adr: 1190 — application Auth reuses the app, binding and deploy lifecycles.
package main_test

import (
	"bytes"
	"crypto/ecdh"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestAuthCreateDeploysRuntimeAfterConfiguration(t *testing.T) {
	t.Setenv("FAAS_APPLICATION_AUTH_ENABLED", "1")
	for _, tc := range []struct {
		name                           string
		resume, workflows, noRedirects bool
	}{
		{name: "create"}, {name: "resume-keeps-keys", resume: true}, {name: "workflows", workflows: true}, {name: "resume-keeps-events-key", resume: true, workflows: true},
		{name: "no-redirect-urls", noRedirects: true}, {name: "resume-clears-redirect-urls", resume: true, noRedirects: true},
	} {
		t.Run(tc.name, func(t *testing.T) { testAuthCreateDeploysRuntime(t, tc.resume, tc.workflows, tc.noRedirects) })
	}
}

func testAuthCreateDeploysRuntime(t *testing.T, resume, workflows, noRedirects bool) {
	main.ResetJSONOut(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FAAS_TOKEN", "test-token")
	t.Chdir(t.TempDir())
	const database = "00000000-0000-0000-0000-000000000001"
	var dockerfile, source int32
	base := main.ZeroConfigDeployServer(t, "shop-auth", &dockerfile, &source, nil)
	defer base.Close()
	secrets := map[string]string{}
	var unset []string
	created, patched, minted := 0, 0, 0
	var bindingAccess string
	app := map[string]any{"id": "a1", "slug": "shop-auth", "type": "app", "url": "https://shop-auth.gregale.app", "require_authn": true, "public_auth": map[string]string{"mode": "bearer"}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET" && r.URL.Path == "/v1/postgres/databases":
			main.WriteJSONTest(w, api.ManagedPostgresDatabaseList{Items: []api.ManagedPostgresDatabase{{ID: database, State: "ready"}}})
		case r.Method == "POST" && r.URL.Path == "/v1/apps":
			var body api.CreateAppRequest
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.RequireAuthn == nil || *body.RequireAuthn {
				t.Error("end-user sign-in would be blocked by the paid-plan owner-key default", err)
			}
			if body.ManagedKind != "auth" {
				// ADR-20261206194000: the Auth app runs outside the deployed apps.
				t.Errorf("managed_kind = %q, want auth", body.ManagedKind)
			}
			created++
			main.WriteJSONTest(w, app)
		case r.Method == "GET" && r.URL.Path == "/v1/apps/shop-auth":
			main.WriteJSONTest(w, app)
		case r.Method == "GET" && r.URL.Path == "/v1/apps/shop-auth/secrets":
			list := api.AppSecretListResponse{}
			if resume {
				list.Secrets = []api.AppSecretResponse{{Key: main.AuthSigningKeyPrefix + "0A1B2C3D"}, {Key: main.AuthSignerPrefix + "0A1B2C3D"}, {Key: main.AuthJWTSecretName}, {Key: main.AuthEventsKeyName}, {Key: "AUTH_REDIRECT_URLS"}}
			}
			main.WriteJSONTest(w, list)
		case r.Method == "POST" && r.URL.Path == "/v1/keys":
			var body api.CreateKeyRequest
			_ = json.NewDecoder(r.Body).Decode(&body)
			if len(body.Scopes) != 1 || body.Scopes[0] != api.ScopeEventsPublish {
				t.Errorf("workflow key scopes = %v, want only events:publish", body.Scopes)
			}
			minted++
			main.WriteJSONTest(w, api.APIKeyResponse{ID: "key-1", Plaintext: "fp_live_events_only"})
		case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/bindings"):
			var body api.CreateManagedPostgresBindingRequest
			_ = json.NewDecoder(r.Body).Decode(&body)
			bindingAccess = body.Access
			main.WriteJSONTest(w, api.ManagedPostgresBinding{ID: "binding", State: "ready"})
		case r.Method == "PATCH" && r.URL.Path == "/v1/apps/shop-auth":
			var body api.UpdateAppRequest
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.RequireAuthn == nil || *body.RequireAuthn || body.PublicAuth == nil || body.PublicAuth.Mode != "open" {
				t.Error("end-user sign-in would be blocked by inherited edge authentication", err)
			}
			patched++
			main.WriteJSONTest(w, map[string]any{})
		case r.Method == "PUT" && strings.HasPrefix(r.URL.Path, "/v1/apps/shop-auth/secrets/"):
			var body api.PutAppSecretRequest
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body.Value == "" {
				// As production does (pkg/api/secrets.go).
				w.Header().Set("Content-Type", "application/problem+json")
				w.WriteHeader(http.StatusUnprocessableEntity)
				_, _ = w.Write([]byte(`{"title":"Validation failed","status":422,"code":"validation_failed","detail":"secret value must not be empty"}`))
				return
			}
			secrets[strings.TrimPrefix(r.URL.Path, "/v1/apps/shop-auth/secrets/")] = body.Value
			main.WriteJSONTest(w, map[string]any{})
		case r.Method == "DELETE" && strings.HasPrefix(r.URL.Path, "/v1/apps/shop-auth/secrets/"):
			unset = append(unset, strings.TrimPrefix(r.URL.Path, "/v1/apps/shop-auth/secrets/"))
			w.WriteHeader(http.StatusNoContent)
		case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/deployments"):
			if patched != 1 || secrets["AUTH_SITE_URL"] == "" {
				t.Errorf("deployment preceded configuration: patched=%d secrets=%d", patched, len(secrets))
			}
			base.Config.Handler.ServeHTTP(w, r)
		default:
			base.Config.Handler.ServeHTTP(w, r)
		}
	}))
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	args := []string{"create", "shop-auth", "--database", database, "--site-url", "https://shop.example.com"}
	if !noRedirects {
		args = append(args, "--redirect-urls", "https://shop.example.com/cb, http://localhost:3000/cb")
	}
	if resume {
		args = append(args, "--resume")
	}
	if workflows {
		args = append(args, "--workflows")
	}
	if code := main.CmdAuth(args); code != 0 {
		t.Fatal("create failed", code)
	}
	if bindingAccess != "auth" {
		t.Fatalf("binding access = %q, want auth", bindingAccess)
	}
	wantCreated := 1
	if resume {
		wantCreated = 0
	}
	if created != wantCreated || atomic.LoadInt32(&dockerfile) != 1 || atomic.LoadInt32(&source) != 1 {
		t.Fatalf("incomplete create: created=%d dockerfile=%d source=%d", created, dockerfile, source)
	}
	wantRedirects := "https://shop.example.com/cb,http://localhost:3000/cb"
	if noRedirects {
		wantRedirects = ""
	}
	if secrets["AUTH_EXTERNAL_URL"] != "https://shop-auth.gregale.app" || secrets["AUTH_REDIRECT_URLS"] != wantRedirects || secrets["AUTH_AUTOCONFIRM"] != "0" || secrets["AUTH_DISABLE_SIGNUP"] != "0" {
		t.Fatalf("unexpected settings: %v", secrets)
	}
	// Without --redirect-urls nothing empty is written; a resumed app that
	// had redirect URLs has them removed.
	if wantUnset := noRedirects && resume; (len(unset) == 1 && unset[0] == "AUTH_REDIRECT_URLS") != wantUnset || len(unset) > 1 {
		t.Fatalf("unset %v, want AUTH_REDIRECT_URLS only when resuming without --redirect-urls", unset)
	}
	if secrets["AUTH_APP_SLUG"] != "shop-auth" || secrets["AUTH_GREGALE_API_URL"] != strings.TrimRight(os.Getenv("FAAS_API"), "/") {
		t.Fatalf("app identity not sealed: %q %q", secrets["AUTH_APP_SLUG"], secrets["AUTH_GREGALE_API_URL"])
	}
	wantMinted := 0
	if workflows && !resume {
		wantMinted = 1
		if secrets[main.AuthEventsKeyName] != "fp_live_events_only" {
			t.Fatal("workflow key not sealed in the Auth app")
		}
	}
	if minted != wantMinted {
		t.Fatalf("minted %d workflow keys, want %d", minted, wantMinted)
	}
	// A new app gets one key and the marker that makes it sign.
	keys, signers := 0, 0
	for name := range secrets {
		if (*main.AuthSigningKeyName).MatchString(name) {
			keys++
			if _, ok := secrets[main.AuthSignerPrefix+strings.TrimPrefix(name, main.AuthSigningKeyPrefix)]; ok {
				signers++
			}
		}
	}
	_, secret := secrets[main.AuthJWTSecretName]
	if resume && (keys != 0 || secret) {
		t.Fatal("resume replaced signing material that already signed sessions")
	}
	if !resume && (keys != 1 || signers != 1 || !secret) {
		t.Fatalf("create sealed %d keys and %d signer markers", keys, signers)
	}
}

func TestAuthCreateRejectsUnsafeURLs(t *testing.T) {
	main.ResetJSONOut(t)
	for _, args := range [][]string{
		{"create", "shop-auth", "--database", "db", "--site-url", "http://shop.example.com"},
		{"create", "shop-auth", "--database", "db", "--site-url", "https://user:pw@shop.example.com"},
		{"create", "shop-auth", "--database", "db", "--site-url", "https://shop.example.com", "--redirect-urls", "javascript:alert(1)"},
		{"create", "shop-auth", "--site-url", "https://shop.example.com"},
	} {
		if code := main.CmdAuth(args); code == 0 {
			t.Fatalf("accepted %v", args)
		}
	}
	for value, want := range map[string]bool{"https://a.example/cb": true, "http://localhost:3000/cb": true, "http://127.0.0.1/cb": true, "http://[::1]:8080/": true, "http://a.example": false, "https://a.example/#x": false, "ftp://a.example": false, "https:///x": false} {
		if main.AuthRedirectURL(value) != want {
			t.Errorf("authRedirectURL(%q) = %v", value, !want)
		}
	}
}

func TestAuthAccountVerbsPointToLogin(t *testing.T) {
	main.ResetJSONOut(t)
	for _, verb := range []string{"login", "logout", "whoami", "token"} {
		if code := main.CmdAuth([]string{verb}); code == 0 {
			t.Fatalf("%s treated as an application Auth command", verb)
		}
	}
}

func TestNewAuthSigningKeyIsConsistentES256(t *testing.T) {
	id, value, err := main.NewAuthSigningKey()
	if err != nil {
		t.Fatal(err)
	}
	var key map[string]any
	if err := json.Unmarshal([]byte(value), &key); err != nil {
		t.Fatalf("key = %s: %v", value, err)
	}
	if !(*main.AuthAdminKeyID).MatchString(id) || key["kty"] != "EC" || key["crv"] != "P-256" || key["alg"] != "ES256" || key["kid"] != "gregale-"+strings.ToLower(id) {
		t.Fatalf("unexpected key header %s: %v", id, key)
	}
	// The Auth app assigns key_ops from the signer marker.
	if _, ok := key["key_ops"]; ok {
		t.Fatalf("key_ops stored with the key: %v", key["key_ops"])
	}
	decode := func(name string) []byte {
		b, err := base64.RawURLEncoding.DecodeString(fmt.Sprint(key[name]))
		if err != nil || len(b) != 32 {
			t.Fatalf("%s: %v (%d bytes)", name, err, len(b))
		}
		return b
	}
	private, err := ecdh.P256().NewPrivateKey(decode("d"))
	if err != nil {
		t.Fatal(err)
	}
	point := private.PublicKey().Bytes()
	if string(point[1:33]) != string(decode("x")) || string(point[33:65]) != string(decode("y")) {
		t.Fatal("public coordinates do not match the private scalar")
	}
	otherID, other, _ := main.NewAuthSigningKey()
	if other == value || otherID == id {
		t.Fatal("key generation repeated")
	}
	if secret, err := main.RandomAuthSecret(); err != nil || len(secret) < 32 {
		t.Fatalf("JWT secret too short: %d %v", len(secret), err)
	}
}

func TestAuthTemplateRuntimeBounds(t *testing.T) {
	config, err := os.ReadFile("templates/auth/config.mjs")
	if err != nil {
		t.Fatal(err)
	}
	for name, bound := range map[string]int{"accessTokenSeconds": api.AuthAccessTokenTTLSeconds, "testCodeMinDigits": api.AuthTestCodeMinDigits, "testCodeMaxDigits": api.AuthTestCodeMaxDigits, "pool": api.AuthMaxPoolConnections, "frontPool": api.AuthFrontPoolConnections,
		"bodyBytes": api.AuthMaxRequestBytes, "authzBodyBytes": api.AuthAuthzBodyBytes, "authzConfigBytes": api.AuthAuthzConfigBytes, "redirectURLs": api.AuthMaxRedirectURLs,
		"migrationStatementMs": api.AuthMigrationStatementTimeoutMS, "invitationSeconds": api.AuthInvitationTTLSeconds,
		"emailTimeoutMs": api.AuthEmailTimeoutMs, "hookBodyBytes": api.AuthHookBodyBytes, "storageURLSeconds": api.AuthStorageURLSeconds,
		"adminBodyBytes": api.AuthAdminBodyBytes, "importBatch": api.AuthImportBatch, "legacyDigestBytes": api.AuthLegacyDigestMaxBytes, "legacyPBKDF2MaxIterations": api.AuthLegacyPBKDF2MaxIterations, "legacyScryptMaxBytes": api.AuthLegacyScryptMaxBytes, "legacyCheckTimeoutMs": api.AuthLegacyCheckTimeoutMs, "legacyClientSecretBytes": api.AuthLegacyClientSecretMaxBytes, "legacyResetBatch": api.AuthLegacyResetBatch, "legacyResetWorkers": api.AuthLegacyResetWorkers, "legacyChecksConcurrent": api.AuthLegacyChecksConcurrent, "legacyCheckWaitMs": api.AuthLegacyCheckWaitMs, "legacyRetryTimeoutMs": api.AuthLegacyRetryTimeoutMs, "legacyRemoteConcurrent": api.AuthLegacyRemoteConcurrent, "legacyRemoteFailures": api.AuthLegacyRemoteFailuresMax, "legacyRemoteTracked": api.AuthLegacyRemoteTracked, "legacyProviderDownMs": api.AuthLegacyProviderDownMs, "legacyNoRowsCacheMs": api.AuthLegacyNoRowsCacheMs, "legacyRedirectBytes": api.AuthLegacyRedirectMaxBytes, "importIdentities": api.AuthImportIdentitiesMax, "orgImportMembers": api.AuthOrgImportMembersMax, "orgImportRoleChars": api.AuthOrgImportRoleMaxChars, "roleNameChars": api.AuthRoleNameMaxChars, "notifyRoles": api.AuthNotifyRolesMax, "importTOTPMinChars": api.AuthImportTOTPSecretMinChars, "importTOTPMaxChars": api.AuthImportTOTPSecretMaxChars, "importProviderIDChars": api.AuthImportProviderIDMaxChars, "orgNameChars": api.AuthOrgNameMaxChars, "adminPageSize": api.AuthAdminPageSize, "customClaimsBytes": api.AuthCustomClaimsMaxBytes, "signupDomains": api.AuthSignupDomainsMax, "waitlistPending": api.AuthWaitlistMaxPending, "signupApproveBatch": api.AuthSignupApproveBatch, "impersonationDefaultMinutes": api.AuthImpersonationDefaultMinutes, "impersonationMaxMinutes": api.AuthImpersonationMaxMinutes, "reauthenticationSeconds": api.AuthReauthenticationSeconds, "sessionMinMinutes": api.AuthSessionMinMinutes, "sessionMaxMinutes": api.AuthSessionMaxMinutes, "emailSubjectChars": api.AuthEmailSubjectMaxChars, "emailBodyBytes": api.AuthEmailBodyMaxBytes, "signingKeys": api.AuthMaxSigningKeys,
		"emailGrantSeconds": api.ProductControlEmailGrantSeconds,
		"teamMembers":       api.ProductControlTeamMaxMembers, "teamInvitations": api.ProductControlTeamMaxInvitations,
		"teamEmailBytes": api.ProductControlTeamEmailMaxBytes, "teamContextBytes": api.ProductControlTeamContextMaxBytes,
		"teamInvitationMinSeconds": api.ProductControlTeamInvitationMinSeconds, "teamInvitationMaxSeconds": api.ProductControlTeamInvitationMaxSeconds,
		"teamHistoryPageSize": api.ProductControlTeamHistoryPageSize, "teamCursorBytes": api.ProductControlOwnerCursorMaxBytes,
		"uiNameChars": api.AuthUINameMaxChars, "auditRetentionMaxDays": api.AuthAuditRetentionMaxDays, "auditPruneBatch": api.AuthAuditPruneBatch,
		"auditPruneBatches": api.AuthAuditPruneBatches, "auditPruneIntervalSeconds": api.AuthAuditPruneIntervalSeconds,
		"eventBatch": api.AuthEventBatch, "eventLeaseSeconds": api.AuthEventLeaseSeconds, "eventMaxBackoffSeconds": api.AuthEventMaxBackoffSeconds, "eventRetentionSeconds": api.AuthEventRetentionSeconds, "smsCodeSeconds": api.AuthSMSCodeSeconds,
		"ssoMetadataBytes": api.AuthSSOMetadataBytes, "ssoDomains": api.AuthSSOMaxDomains, "smsCountries": api.AuthSMSMaxCountries,
		"scimPageSize": api.AuthSCIMPageSize, "scimBodyBytes": api.AuthSCIMBodyBytes, "oauthClients": api.AuthOAuthMaxClients, "oauthOrgResources": api.AuthMaxOAuthOrgResources, "anonymousRetentionMaxDays": api.AuthAnonymousRetentionMaxDays,
		"serviceAccountsPerOrg": api.AuthServiceAccountsPerOrg, "serviceAccountSecrets": api.AuthServiceAccountSecrets, "serviceAccountSecretMaxDays": api.AuthServiceAccountSecretMaxDays, "serviceAccountTokensPerMinute": api.AuthServiceAccountTokensPerMinute, "passwordMinLength": api.AuthPasswordMinLengthFloor,
		"passwordFailuresPerAddress": api.AuthPasswordFailuresPerAddress, "passwordFailuresPerAccount": api.AuthPasswordFailuresPerAccount, "secondStepFailuresPerUser": api.AuthSecondStepFailuresPerUser, "attemptWindowSeconds": api.AuthAttemptWindowSeconds, "oauthRegistrationsPerAddress": api.AuthOAuthRegistrationsPerAddress, "oauthRegistrationWindowSeconds": api.AuthOAuthRegistrationWindowSeconds, "oauthUnusedClientHours": api.AuthOAuthUnusedClientHours, "oauthUnusedClients": api.AuthOAuthUnusedClients, "adminKeyLookupsPerAddress": api.AuthAdminKeyLookupsPerAddress, "trustedNetworkDays": api.AuthTrustedNetworkDays, "trustedNetworkMaxAccounts": api.AuthTrustedNetworkMaxAccounts, "trustedBudgetMultiplier": api.AuthTrustedBudgetMultiplier, "newDeviceDays": api.AuthNewDeviceDays, "signInSeenRefreshSeconds": api.AuthSignInSeenRefreshSeconds, "messagesPerRecipientDefault": api.AuthMessagesPerRecipientDefault, "messagesPerRecipientMax": api.AuthMessagesPerRecipientMax, "messagesPerNetworkMax": api.AuthMessagesPerNetworkMax, "messageWindowSeconds": api.AuthMessageWindowSeconds, "securityLogDaysDefault": api.AuthSecurityLogDaysDefault, "securityLogMaxDays": api.AuthSecurityLogMaxDays, "securityEventsQueued": api.AuthSecurityEventsQueued, "storageUploadDefaultBytes": api.AuthStorageUploadDefaultBytes, "storageUploadMaxBytes": int(api.AuthStorageUploadMaxBytes), "forwardedClientSeconds": api.AuthForwardedClientMaxAgeSeconds} {
		if !strings.Contains(string(config), fmt.Sprintf("%s: %d", name, bound)) {
			t.Fatalf("runtime %s differs from canonical limit", name)
		}
	}
	authorization, err := os.ReadFile("templates/auth/sql/0001_authorization.sql")
	if err != nil {
		t.Fatal(err)
	}
	templates, err := os.ReadFile("templates/auth/sql/0014_email_templates.sql")
	if err != nil || !strings.Contains(string(templates), fmt.Sprintf("char_length(subject) BETWEEN 1 AND %d", api.AuthEmailSubjectMaxChars)) || !strings.Contains(string(templates), fmt.Sprintf("octet_length(body) BETWEEN 1 AND %d", api.AuthEmailBodyMaxBytes)) {
		t.Fatalf("email template SQL differs from the canonical limits: %v", err)
	}
	accounts, err := os.ReadFile("templates/auth/sql/0021_service_accounts.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, bound := range []string{
		fmt.Sprintf("WHERE a.org_id = org) >= %d", api.AuthServiceAccountsPerOrg),
		fmt.Sprintf("(expires_at IS NULL OR expires_at > now())) >= %d", api.AuthServiceAccountSecrets),
		fmt.Sprintf("lifetime_days NOT BETWEEN 1 AND %d", api.AuthServiceAccountSecretMaxDays),
	} {
		if !strings.Contains(string(accounts), bound) {
			t.Fatalf("service account SQL differs from canonical limit: %q", bound)
		}
	}
	// 0009 replaces create_organization; both must keep the bound.
	anonymous, err := os.ReadFile("templates/auth/sql/0009_anonymous_users.sql")
	if err != nil || !strings.Contains(string(anonymous), fmt.Sprintf("WHERE created_by = caller) >= %d", api.AuthMaxOrganizationsPerUser)) {
		t.Fatalf("anonymous-user SQL differs from the canonical organization limit: %v", err)
	}
	for _, bound := range []string{
		fmt.Sprintf("WHERE created_by = caller) >= %d", api.AuthMaxOrganizationsPerUser),
		fmt.Sprintf("expires_at > now()) >= %d", api.AuthMaxPendingInvitationsPerOrg),
		fmt.Sprintf("ttl_seconds NOT BETWEEN 300 AND %d", api.AuthMaxInvitationTTLSeconds),
	} {
		if !strings.Contains(string(authorization), bound) {
			t.Fatalf("authorization SQL differs from canonical limit: %q", bound)
		}
	}
	// 0022 replaces invite(); it keeps the bounds above and adds the rates.
	grants, err := os.ReadFile("templates/auth/sql/0022_role_grants_and_invitation_limits.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, bound := range []string{
		fmt.Sprintf("expires_at > now()) >= %d", api.AuthMaxPendingInvitationsPerOrg),
		fmt.Sprintf("ttl_seconds NOT BETWEEN 300 AND %d", api.AuthMaxInvitationTTLSeconds),
		fmt.Sprintf("created_at > now() - interval '1 hour') >= %d", api.AuthInvitationsPerInviterPerHour),
		fmt.Sprintf("created_at > now() - interval '1 day') >= %d", api.AuthInvitationsPerAddressPerDay),
	} {
		if !strings.Contains(string(grants), bound) {
			t.Fatalf("invitation SQL differs from canonical limit: %q", bound)
		}
	}
}

func TestReadAuthzFileAcceptsOnlyRolesAndPolicies(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		path := dir + "/" + name
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	got, err := main.ReadAuthzFile(write("ok.json", `{"roles": {"editor": ["doc:write"]}, "policies": [{"action": "write", "resource": "doc", "permission": "doc:write"}]}`))
	if err != nil || !strings.Contains(got, `"editor":["doc:write"]`) {
		t.Fatalf("valid document rejected: %q %v", got, err)
	}
	for name, body := range map[string]string{"array.json": `[]`, "null.json": `null`, "extra.json": `{"roles": {}, "admins": []}`, "broken.json": `{`} {
		if _, err := main.ReadAuthzFile(write(name, body)); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
	if _, err := main.ReadAuthzFile(write("large.json", `{"roles":{"r":["`+strings.Repeat("x", api.AuthAuthzConfigBytes)+`"]}}`)); err == nil {
		t.Fatal("oversized document accepted")
	}
}

// authIssuerServer serves the Auth app lookup that --auth and --jwt-auth
// resolve, and records what the command then writes.
func authIssuerServer(t *testing.T, handle func(w http.ResponseWriter, r *http.Request) bool) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if main.ServeCompletedRestart(w, r) {
			return
		}
		if r.Method == "GET" && r.URL.Path == "/v1/apps/shop-auth" {
			main.WriteJSONTest(w, map[string]any{"id": "auth-app", "slug": "shop-auth", "type": "app", "url": "https://shop-auth.gregale.app"})
			return
		}
		if !handle(w, r) {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")
}

func TestEdgeRuleJWTAuthUsesTheAuthAppIssuer(t *testing.T) {
	t.Setenv("FAAS_APPLICATION_AUTH_ENABLED", "1")
	resetJSONEnv(t)
	var action map[string]any
	authIssuerServer(t, func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != "POST" || !strings.HasSuffix(r.URL.Path, "/edge-rules") {
			return false
		}
		var body struct {
			Action map[string]any `json:"action"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		action = body.Action
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(sampleEdgeRuleResponse(edgeRuleTestID))
		return true
	})
	if code := main.CmdEdgeRulesCreate([]string{"--app", "shop", "--kind", "jwt", "--match-host", "shop.example.com", "--jwt-auth", "shop-auth"}); code != 0 {
		t.Fatalf("create = %d", code)
	}
	encoded, _ := json.Marshal(action)
	for _, want := range []string{`"https://shop-auth.gregale.app/auth/v1"`, `"https://shop-auth.gregale.app/auth/v1/.well-known/jwks.json"`, `"authenticated"`, `"ES256"`} {
		if !strings.Contains(string(encoded), want) {
			t.Fatalf("action %s lacks %s", encoded, want)
		}
	}
	if code := main.CmdEdgeRulesCreate([]string{"--app", "shop", "--kind", "jwt", "--match-host", "shop.example.com", "--jwt-auth", "shop-auth", "--jwt-issuer", "https://other.example"}); code == 0 {
		t.Fatal("--jwt-auth combined with an explicit issuer")
	}
	if code := main.CmdEdgeRulesCreate([]string{"--app", "shop", "--kind", "cors", "--match-host", "shop.example.com", "--jwt-auth", "shop-auth"}); code == 0 {
		t.Fatal("--jwt-auth accepted for a non-JWT rule")
	}
}

func TestDataAPIAuthFlagReplacesManualIssuer(t *testing.T) {
	t.Setenv("FAAS_APPLICATION_AUTH_ENABLED", "1")
	main.ResetJSONOut(t)
	if code := main.CmdDataAPI([]string{"create", "notes-data", "--database", "db", "--auth", "shop-auth", "--issuer", "https://other.example"}); code == 0 {
		t.Fatal("--auth combined with an explicit issuer")
	}
	if code := main.CmdDataAPI([]string{"create", "notes-data", "--database", "db", "--issuer", "https://id.example"}); code == 0 {
		t.Fatal("create accepted a partial issuer without --jwks-url and --audience")
	}
	t.Setenv("HOME", t.TempDir())
	resolved := false
	authIssuerServer(t, func(w http.ResponseWriter, r *http.Request) bool {
		// Stop after the lookup: the remaining create flow is covered by
		// the Data API create tests.
		if r.Method == "GET" && r.URL.Path == "/v1/postgres/databases" {
			resolved = true
			w.WriteHeader(http.StatusServiceUnavailable)
			return true
		}
		return false
	})
	_ = main.CmdDataAPI([]string{"create", "notes-data", "--database", "db", "--auth", "shop-auth"})
	if !resolved {
		t.Fatal("create did not continue after resolving the Auth app")
	}
}

// The image build verifies these pins; this keeps the repository side honest:
// a digest-pinned GoTrue stage, one hash per upstream migration, and an
// overlay only for a file the manifest pins.
func TestAuthTemplatePinsVerifiedMigrations(t *testing.T) {
	dockerfile, err := os.ReadFile("templates/auth/Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`(?m)^FROM supabase/gotrue@sha256:[0-9a-f]{64} AS gotrue$`).Match(dockerfile) || !strings.Contains(string(dockerfile), "sha256sum --check --strict") {
		t.Fatal("GoTrue stage is not digest-pinned and migration-verified")
	}
	manifest, err := os.ReadFile("templates/auth/migrations.sha256")
	if err != nil {
		t.Fatal(err)
	}
	line := regexp.MustCompile(`^[0-9a-f]{64}  ([0-9a-z_]+(\.postgres)?\.up\.sql)$`)
	pinned := map[string]bool{}
	for _, text := range strings.Split(strings.TrimRight(string(manifest), "\n"), "\n") {
		m := line.FindStringSubmatch(text)
		if m == nil || pinned[m[1]] {
			t.Fatalf("invalid or duplicate manifest line %q", text)
		}
		pinned[m[1]] = true
	}
	if len(pinned) != 75 {
		t.Fatalf("manifest pins %d migrations, want the 75 in v2.197.0", len(pinned))
	}
	overlays, err := os.ReadDir("templates/auth/overlay")
	if err != nil {
		t.Fatal(err)
	}
	for _, overlay := range overlays {
		if !pinned[overlay.Name()] {
			t.Fatalf("overlay %s replaces no pinned upstream migration", overlay.Name())
		}
		body, _ := os.ReadFile("templates/auth/overlay/" + overlay.Name())
		if !strings.Contains(string(body), "Gregale overlay (ADR-1190)") {
			t.Fatalf("overlay %s does not explain its change", overlay.Name())
		}
	}
}

func TestAuthEmailSettingsTakeTheKeyOnlyFromStdin(t *testing.T) {
	withStdin := func(value string) {
		previous := (*main.OsStdin)
		(*main.OsStdin) = strings.NewReader(value)
		t.Cleanup(func() { (*main.OsStdin) = previous })
	}
	withStdin("re_test_key_123\n")
	var opts main.AuthCreateOptions
	if err := main.AuthEmailSettings(&opts, "resend", "Shop <auth@shop.example.com>", true); err != nil {
		t.Fatal(err)
	}
	if (*opts.EmailProvider()) != "resend" || (*opts.EmailFrom()) != "Shop <auth@shop.example.com>" || (*opts.EmailAPIKey()) != "re_test_key_123" {
		t.Fatalf("unexpected settings: %+v", opts)
	}
	for _, tc := range []struct{ provider, from, key string }{
		{"smtp", "auth@shop.example.com", "re_test_key_123"},
		{"resend", "not an address", "re_test_key_123"},
		{"resend", "auth@localhost", "re_test_key_123"},
		{"postmark", "Shop <auth@shop.example.com>\r\nBcc: x@y.z", "re_test_key_123"},
		{"postmark", "auth@shop.example.com", "short"},
		{"postmark", "auth@shop.example.com", "has space key"},
		{"postmark", "auth@shop.example.com", ""},
	} {
		withStdin(tc.key)
		if err := main.AuthEmailSettings(&main.AuthCreateOptions{}, tc.provider, tc.from, true); err == nil {
			t.Fatalf("accepted %+v", tc)
		}
	}
	if code := main.CmdAuth([]string{"create", "shop-auth", "--database", "db", "--site-url", "https://shop.example.com", "--email-from", "auth@shop.example.com"}); code == 0 {
		t.Fatal("--email-from accepted without --email-provider")
	}
}

// Node tests import modules from the template directory, so a module the
// Dockerfile forgets to copy passes every unit test and breaks the image.
func TestAuthTemplateImageCopiesEveryRuntimeFile(t *testing.T) {
	dockerfile, err := os.ReadFile("templates/auth/Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir("templates/auth")
	if err != nil {
		t.Fatal(err)
	}
	copyLine := regexp.MustCompile(`(?m)^COPY ([^\n]+) \./$`)
	copied := map[string]bool{}
	for _, m := range copyLine.FindAllStringSubmatch(string(dockerfile), -1) {
		for _, name := range strings.Fields(m[1]) {
			copied[name] = true
		}
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".mjs") && !copied[entry.Name()] {
			t.Errorf("Dockerfile does not copy %s into the image", entry.Name())
		}
	}
	for _, dir := range []string{"sql/", "ui/"} {
		if !strings.Contains(string(dockerfile), "COPY "+dir+" ./"+dir) {
			t.Errorf("Dockerfile does not copy %s", dir)
		}
	}
}

func TestRealtimeCreateWithAuthWiresCallbackAndOIDC(t *testing.T) {
	t.Setenv("FAAS_APPLICATION_AUTH_ENABLED", "1")
	resetJSONEnv(t)
	sealed := map[string]string{}
	var endpoint api.CreateManagedRealtimeEndpointRequest
	restarted, unset := 0, 0
	fail := false
	authIssuerServer(t, func(w http.ResponseWriter, r *http.Request) bool {
		switch {
		case r.Method == "PUT" && strings.HasPrefix(r.URL.Path, "/v1/apps/shop-auth/secrets/AUTH_REALTIME_CALLBACK_TOKEN_"):
			var body api.PutAppSecretRequest
			_ = json.NewDecoder(r.Body).Decode(&body)
			sealed[strings.TrimPrefix(r.URL.Path, "/v1/apps/shop-auth/secrets/")] = body.Value
			main.WriteJSONTest(w, map[string]any{})
		case r.Method == "DELETE" && strings.HasPrefix(r.URL.Path, "/v1/apps/shop-auth/secrets/AUTH_REALTIME_CALLBACK_TOKEN_"):
			unset++
			w.WriteHeader(http.StatusNoContent)
		case r.Method == "POST" && r.URL.Path == "/v1/apps/shop/realtime/endpoints":
			if fail {
				w.WriteHeader(http.StatusUnprocessableEntity)
				main.WriteJSONTest(w, map[string]any{"code": "invalid"})
				return true
			}
			_ = json.NewDecoder(r.Body).Decode(&endpoint)
			main.WriteJSONTest(w, map[string]any{"id": "ep1", "app_slug": "shop", "enabled": true})
		case r.Method == "GET" && r.URL.Path == "/v1/apps/shop":
			// The created endpoint's client URL is read from the app.
			main.WriteJSONTest(w, map[string]any{"id": "shop-app", "slug": "shop", "url": "https://shop.gregale.app"})
		case r.Method == "POST" && r.URL.Path == "/v1/apps/shop-auth/restart":
			restarted++
			main.WriteJSONTest(w, map[string]any{"app_id": "auth-app", "wake_id": "w1"})
		default:
			return false
		}
		return true
	})
	if code := main.CmdRealtimeCreate([]string{"shop", "--auth", "shop-auth", "--allowed-origin", "https://shop.example.com"}); code != 0 {
		t.Fatalf("create = %d", code)
	}
	if len(sealed) != 1 {
		t.Fatalf("sealed %d callback tokens", len(sealed))
	}
	for name, token := range sealed {
		if !regexp.MustCompile(`^AUTH_REALTIME_CALLBACK_TOKEN_[0-9A-F]{8}$`).MatchString(name) || len(token) != 64 || endpoint.CallbackAuthToken != token {
			t.Fatalf("callback token %s not wired to the endpoint", name)
		}
	}
	if endpoint.CallbackURL != "https://shop-auth.gregale.app" || endpoint.AuthMode != "oidc_jwt" || endpoint.AuthIssuer != "https://shop-auth.gregale.app/auth/v1" ||
		endpoint.AuthJWKSURL != "https://shop-auth.gregale.app/auth/v1/.well-known/jwks.json" || strings.Join(endpoint.AuthAudience, ",") != "authenticated" || strings.Join(endpoint.AuthAlgorithms, ",") != "ES256" ||
		endpoint.ConnectPath != "" || endpoint.MessagePath != "" || endpoint.DisconnectPath != "" {
		t.Fatalf("unexpected endpoint request: %+v", endpoint)
	}
	if restarted != 1 {
		t.Fatal("the Auth app was not restarted to load the token")
	}
	fail = true
	if code := main.CmdRealtimeCreate([]string{"shop", "--auth", "shop-auth"}); code == 0 || unset != 1 {
		t.Fatalf("failed create left the sealed token behind: code=%d unset=%d", code, unset)
	}
	for _, extra := range [][]string{{"--callback-url", "https://x.example"}, {"--auth-mode", "none"}, {"--message-path", "/m"}} {
		if code := main.CmdRealtimeCreate(append([]string{"shop", "--auth", "shop-auth"}, extra...)); code == 0 {
			t.Fatalf("--auth accepted with %v", extra)
		}
	}
}

func TestAuthConfigAnonymousUsersAndLinking(t *testing.T) {
	resetJSONEnv(t)
	sealed, removed, _ := authSettingsWorld(t, nil, nil)
	captureAuthStdout(t)
	var stderr bytes.Buffer
	oldErr := (*main.OsStderr)
	(*main.OsStderr) = &stderr
	t.Cleanup(func() { (*main.OsStderr) = oldErr })
	if code := main.CmdAuth([]string{"config", "shop-auth", "--anonymous", "on", "--anonymous-retention", "30", "--identity-linking", "on", "--self-deletion", "on", "--org-claims", "on", "--org-domains", "on", "--session-max-age", "30d", "--session-idle", "off", "--single-session", "on"}); code != 0 ||
		sealed["GOTRUE_EXTERNAL_ANONYMOUS_USERS_ENABLED"] != "true" || sealed["AUTH_ANONYMOUS_RETENTION_DAYS"] != "30" || sealed["AUTH_IDENTITY_LINKING"] != "1" || sealed["AUTH_SELF_DELETION"] != "1" || sealed["AUTH_ORG_CLAIMS"] != "1" || sealed["AUTH_SESSION_MAX_AGE_MINUTES"] != "43200" || sealed["AUTH_SINGLE_SESSION"] != "1" || sealed["AUTH_ORG_DOMAINS"] != "1" {
		t.Fatalf("config = %d, sealed %v", code, main.SortedKeys(sealed))
	}
	if !strings.Contains(stderr.String(), "turn on CAPTCHA") {
		t.Fatalf("no CAPTCHA advice: %q", stderr.String())
	}
	if code := main.CmdAuth([]string{"config", "shop-auth", "--anonymous-retention", "forever"}); code != 0 {
		t.Fatalf("forever = %d", code)
	}
	if !slices.Contains(*removed, "AUTH_ANONYMOUS_RETENTION_DAYS") {
		t.Fatalf("forever kept the retention secret; removed %v", *removed)
	}
	if code := main.CmdAuth([]string{"config", "shop-auth", "--anonymous-retention", "0"}); code == 0 {
		t.Fatal("accepted zero days")
	}
	if code := main.CmdAuth([]string{"config", "shop-auth", "--web3", "ethereum,solana"}); code != 0 ||
		sealed["GOTRUE_EXTERNAL_WEB3_ETHEREUM_ENABLED"] != "true" || sealed["GOTRUE_EXTERNAL_WEB3_SOLANA_ENABLED"] != "true" {
		t.Fatalf("web3 = %d, sealed %v", code, sealed)
	}
	if code := main.CmdAuth([]string{"config", "shop-auth", "--web3", "off"}); code != 0 ||
		sealed["GOTRUE_EXTERNAL_WEB3_ETHEREUM_ENABLED"] != "false" || sealed["GOTRUE_EXTERNAL_WEB3_SOLANA_ENABLED"] != "false" {
		t.Fatalf("web3 off = %d, sealed %v", code, sealed)
	}
	if code := main.CmdAuth([]string{"config", "shop-auth", "--web3", "bitcoin"}); code == 0 {
		t.Fatal("accepted an unknown chain")
	}
}

// auth init does not run auth config, so email flags for an app that exists
// are refused with the command that sets them, not dropped.
func TestAuthInitRefusesEmailFlagsForAnExistingApp(t *testing.T) {
	t.Setenv("FAAS_APPLICATION_AUTH_ENABLED", "1")
	resetJSONEnv(t)
	authIssuerServer(t, func(http.ResponseWriter, *http.Request) bool { return false })
	dir := writeAuthProject(t, map[string]string{"package.json": "{\n  \"dependencies\": {\n    \"next\": \"^15.0.0\"\n  }\n}\n", "app/page.tsx": ""})
	previous := (*main.OsStdin)
	(*main.OsStdin) = strings.NewReader("re_test_key_123\n")
	t.Cleanup(func() { (*main.OsStdin) = previous })
	_, stderr, restore := main.SwapIO(t)
	defer restore()
	code := main.Run([]string{"auth", "init", "shop-auth", "--dir", dir, "--yes", "--email-provider", "resend", "--email-from", "auth@shop.example.com", "--email-api-key-stdin"})
	if code == 0 || !strings.Contains(stderr(), "init does not change its email provider") || !strings.Contains(stderr(), "gregale auth config shop-auth --email-provider resend") {
		t.Fatalf("auth init = %d: %s", code, stderr())
	}
}

// Verifiers must use the issuer the app signs with, which a custom domain
// added later does not change.
func TestAuthSigningIssuer(t *testing.T) {
	var settings main.AuthPublicSettings
	if got := main.AuthSigningIssuer(settings, "https://shop-auth.gregale.app/auth/v1"); got != "https://shop-auth.gregale.app/auth/v1" {
		t.Errorf("without the field = %q", got)
	}
	settings.Issuer = "https://shop-auth.gregale.app/auth/v1"
	if got := main.AuthSigningIssuer(settings, "https://auth.shop.example/auth/v1"); got != settings.Issuer {
		t.Errorf("moved = %q", got)
	}
}

// An Auth flag registered before the account's view is known is checked
// only when passed: unknown for an account without Auth and never offered
// as a suggestion.
func TestUnreleasedFlagIsCheckedOnlyWhenPassed(t *testing.T) {
	resetJSONEnv(t)
	_, stderr, restore := main.SwapIO(t)
	defer restore()
	if code := main.Run([]string{"data-api", "create", "notes", "--database", "db", "--auht", "shop-auth"}); code == 0 || strings.Contains(stderr(), "--auth") {
		t.Fatalf("a typo suggested the hidden flag: %d: %s", code, stderr())
	}
	before := len(stderr())
	if code := main.Run([]string{"data-api", "create", "notes", "--database", "db", "--auth", "shop-auth"}); code == 0 || !strings.Contains(stderr()[before:], "unknown flag --auth") || strings.Contains(stderr()[before:], "Did you mean") {
		t.Fatalf("hidden flag = %d: %s", code, stderr()[before:])
	}
}
