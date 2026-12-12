package main_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/authsettings"
)

// TestAuthTemplateSettingsContract keeps the template's provider names and
// password character classes in step with pkg/authsettings.
func TestAuthTemplateSettingsContract(t *testing.T) {
	config, err := os.ReadFile("templates/auth/config.mjs")
	if err != nil {
		t.Fatal(err)
	}
	list := regexp.MustCompile(`export const providers = Object\.freeze\(\[([^\]]*)\]\)`).FindSubmatch(config)
	if list == nil {
		t.Fatal("providers not found in config.mjs")
	}
	var providers []string
	for _, quoted := range regexp.MustCompile(`'([a-z_]+)'`).FindAllSubmatch(list[1], -1) {
		providers = append(providers, string(quoted[1]))
	}
	if !reflect.DeepEqual(providers, authsettings.Providers) {
		t.Fatalf("template providers %v, Go providers %v", providers, authsettings.Providers)
	}
	captcha := regexp.MustCompile(`(?s)export const captchaProviders = Object\.freeze\(\{(.*?)\n\}\)`).FindSubmatch(config)
	if captcha == nil {
		t.Fatal("captchaProviders not found in config.mjs")
	}
	var captchaNames []string
	for _, m := range regexp.MustCompile(`(?m)^  ([a-z]+): \{`).FindAllSubmatch(captcha[1], -1) {
		captchaNames = append(captchaNames, string(m[1]))
	}
	if !reflect.DeepEqual(captchaNames, authsettings.CaptchaProviders) {
		t.Fatalf("template CAPTCHA providers %v, Go %v", captchaNames, authsettings.CaptchaProviders)
	}
	sms := regexp.MustCompile(`export const smsProviders = Object\.freeze\(\[([^\]]*)\]\)`).FindSubmatch(config)
	if sms == nil {
		t.Fatal("smsProviders not found in config.mjs")
	}
	var smsNames []string
	for _, quoted := range regexp.MustCompile(`'([a-z_]+)'`).FindAllSubmatch(sms[1], -1) {
		smsNames = append(smsNames, string(quoted[1]))
	}
	if !reflect.DeepEqual(smsNames, authsettings.SMSProviders) {
		t.Fatalf("template SMS providers %v, Go %v", smsNames, authsettings.SMSProviders)
	}
	if !strings.Contains(string(config), "/"+authsettings.EmailFromPattern+"/.test(from)") {
		t.Error("the email sender rule differs from the template's AUTH_EMAIL_FROM check")
	}
	for _, class := range authsettings.ClassOrder {
		// The template writes the symbol class's single quote escaped.
		literal := strings.ReplaceAll(authsettings.CharacterClasses[class], `'`, `\'`)
		if !strings.Contains(string(config), class+": '"+literal+"'") {
			t.Errorf("character class %s differs from the template", class)
		}
	}
}

// authEmailBindings records the email bindings authSettingsWorld was asked
// for.
var authEmailBindings []string

// authSettingsWorld records secret writes and serves a running app's
// public settings.
func authSettingsWorld(t *testing.T, existing []string, running map[string]any) (map[string]string, *[]string, *int) {
	t.Helper()
	sealed, removed, restarts := map[string]string{}, []string{}, 0
	authIssuerServer(t, func(w http.ResponseWriter, r *http.Request) bool {
		const prefix = "/v1/apps/shop-auth/secrets"
		switch {
		case r.Method == "GET" && r.URL.Path == prefix:
			list := api.AppSecretListResponse{}
			for _, name := range existing {
				list.Secrets = append(list.Secrets, api.AppSecretResponse{Key: name, Scope: api.DefaultEnvScope})
			}
			main.WriteJSONTest(w, list)
		case r.Method == "PUT" && strings.HasPrefix(r.URL.Path, prefix+"/"):
			var body api.PutAppSecretRequest
			_ = json.NewDecoder(r.Body).Decode(&body)
			sealed[strings.TrimPrefix(r.URL.Path, prefix+"/")] = body.Value
			main.WriteJSONTest(w, map[string]any{})
		case r.Method == "DELETE" && strings.HasPrefix(r.URL.Path, prefix+"/"):
			name := strings.TrimPrefix(r.URL.Path, prefix+"/")
			removed = append(removed, name)
			// apid answers a removal of a secret the app lacks with 400.
			if !slices.Contains(existing, name) {
				w.WriteHeader(http.StatusBadRequest)
				main.WriteJSONTest(w, map[string]any{"status": 400, "code": "secret_not_found"})
				return true
			}
			w.WriteHeader(http.StatusNoContent)
		case r.Method == "PUT" && strings.HasPrefix(r.URL.Path, "/v1/email/bindings/"):
			authEmailBindings = append(authEmailBindings, r.URL.Path)
			main.WriteJSONTest(w, api.EmailBinding{App: "shop-auth", Environment: "production"})
		case r.Method == "POST" && r.URL.Path == "/v1/apps/shop-auth/restart":
			restarts++
			main.WriteJSONTest(w, map[string]any{"app_id": "auth-app", "wake_id": "w1"})
		default:
			return false
		}
		return true
	})
	old := (*main.AuthAdminHTTPClient)
	(*main.AuthAdminHTTPClient) = &http.Client{Transport: authRoundTrip(func(r *http.Request) (*http.Response, error) {
		recorder := httptest.NewRecorder()
		if r.URL.String() != "https://shop-auth.gregale.app/settings/v1" {
			t.Errorf("unexpected Auth app request %s", r.URL)
		}
		main.WriteJSONTest(recorder, running)
		return recorder.Result(), nil
	})}
	t.Cleanup(func() { (*main.AuthAdminHTTPClient) = old })
	return sealed, &removed, &restarts
}

// adr: 20261209094951 — the gregale provider takes no API key, removes a
// stored one and binds Gregale email to the Auth app.
func TestAuthConfigGregaleEmailBindsAndTakesNoKey(t *testing.T) {
	resetJSONEnv(t)
	authEmailBindings = nil
	sealed, removed, restarts := authSettingsWorld(t, []string{"AUTH_EMAIL_API_KEY"}, nil)
	captureAuthStdout(t)
	if code := main.CmdAuth([]string{"config", "shop-auth", "--email-provider", "gregale", "--email-from", "Shop <auth@shop.example.com>"}); code != 0 {
		t.Fatalf("config = %d", code)
	}
	if want := map[string]string{"AUTH_EMAIL_PROVIDER": "gregale", "AUTH_EMAIL_FROM": "Shop <auth@shop.example.com>"}; !reflect.DeepEqual(sealed, want) {
		t.Fatalf("sealed = %v", sealed)
	}
	if !reflect.DeepEqual(*removed, []string{"AUTH_EMAIL_API_KEY"}) || *restarts != 1 {
		t.Fatalf("removed = %v restarts = %d", *removed, *restarts)
	}
	if !reflect.DeepEqual(authEmailBindings, []string{"/v1/email/bindings/shop-auth/production"}) {
		t.Fatalf("bindings = %v", authEmailBindings)
	}
	if code := main.CmdAuth([]string{"config", "shop-auth", "--email-provider", "gregale", "--email-from", "auth@shop.example.com", "--email-api-key-stdin"}); code == 0 {
		t.Fatal("gregale accepted an API key")
	}
}

func TestAuthConfigWritesTypedSettingsAndRestarts(t *testing.T) {
	resetJSONEnv(t)
	sealed, removed, restarts := authSettingsWorld(t, nil, nil)
	captureAuthStdout(t)
	args := []string{"config", "shop-auth", "--signup", "off", "--password-min-length", "12", "--password-require", "lower,digit", "--mfa", "off", "--leaked-password-check", "on", "--redirect-urls", "none", "--email-provider", "none"}
	if code := main.CmdAuth(args); code != 0 {
		t.Fatalf("config = %d", code)
	}
	want := map[string]string{
		"AUTH_DISABLE_SIGNUP":                 "1",
		"AUTH_REDIRECT_URLS":                  "",
		"GOTRUE_PASSWORD_MIN_LENGTH":          "12",
		"GOTRUE_PASSWORD_REQUIRED_CHARACTERS": authsettings.CharacterClasses["lower"] + ":" + authsettings.CharacterClasses["digit"],
		"GOTRUE_PASSWORD_HIBP_ENABLED":        "true",
		"GOTRUE_MFA_TOTP_ENROLL_ENABLED":      "false",
		"GOTRUE_MFA_TOTP_VERIFY_ENABLED":      "true",
	}
	if !reflect.DeepEqual(sealed, want) {
		t.Fatalf("sealed = %v", sealed)
	}
	sort.Strings(*removed)
	// A missing secret is not an error when removing it.
	if !reflect.DeepEqual(*removed, []string{"AUTH_EMAIL_API_KEY", "AUTH_EMAIL_FROM", "AUTH_EMAIL_PROVIDER"}) || *restarts != 1 {
		t.Fatalf("removed = %v restarts = %d", *removed, *restarts)
	}
	for _, bad := range [][]string{
		{"config", "shop-auth", "--signup", "maybe"},
		{"config", "shop-auth", "--password-min-length", "4"},
		{"config", "shop-auth", "--password-require", "lower,emoji"},
		{"config", "shop-auth", "--site-url", "http://shop.example.com"},
		{"config", "shop-auth", "--email-provider", "none", "--email-from", "a@example.com"},
	} {
		if code := main.CmdAuth(bad); code == 0 {
			t.Errorf("%v accepted", bad)
		}
	}
	if len(sealed) != len(want) || *restarts != 1 {
		t.Fatal("an invalid change wrote settings")
	}
}

func TestAuthConfigShowsTheRunningSettings(t *testing.T) {
	resetJSONEnv(t)
	running := map[string]any{
		"app":           "shop.example.com",
		"site_url":      "https://shop.example.com",
		"redirect_urls": []string{},
		"signup":        map[string]any{"enabled": true, "autoconfirm": false},
		"providers":     []string{"google"},
		"password":      map[string]any{"min_length": 12, "required": []string{"lower"}, "leaked_password_check": true},
		"mfa":           map[string]any{"totp": true},
		"email":         map[string]any{"configured": false},
		"keys":          map[string]any{"signing": "0A1B2C3D", "verifying": []string{"FFFF0001"}},
	}
	sealed, _, restarts := authSettingsWorld(t, nil, running)
	out := captureAuthStdout(t)
	var warnings bytes.Buffer
	oldErr := (*main.OsStderr)
	(*main.OsStderr) = &warnings
	t.Cleanup(func() { (*main.OsStderr) = oldErr })
	if code := main.CmdAuth([]string{"config", "shop-auth"}); code != 0 || len(sealed) != 0 || *restarts != 0 {
		t.Fatalf("show = %d, wrote %v", code, sealed)
	}
	// Open sign-up without CAPTCHA is warned about; the leaked-password
	// check is on here, so it is not.
	if !strings.Contains(warnings.String(), "CAPTCHA is off") || strings.Contains(warnings.String(), "leaked-password check is off") {
		t.Errorf("warnings = %q", warnings.String())
	}
	// Sign-ups must confirm their address and nothing can send it.
	if !strings.Contains(warnings.String(), "no email provider") {
		t.Errorf("warnings lack the missing email provider: %q", warnings.String())
	}
	for _, line := range []string{"sign-in methods: email, google", "at least 12 characters; must include lower; leaked-password check on", "email delivery:  not configured", "signing key:     0A1B2C3D (1 more verifying)"} {
		if !strings.Contains(out.String(), line) {
			t.Errorf("output lacks %q:\n%s", line, out)
		}
	}
	out.Reset()
	(*main.JsonOutput) = true
	t.Cleanup(main.ResetJSONOutput) // later tests expect text output
	if code := main.CmdAuth([]string{"config", "shop-auth"}); code != 0 {
		t.Fatal("show --json failed")
	}
	var shown main.AuthPublicSettings
	if err := json.Unmarshal(out.Bytes(), &shown); err != nil || shown.Password.MinLength != 12 || shown.Keys.Signing != "0A1B2C3D" {
		t.Fatalf("json = %s %v", out, err)
	}
}

func TestAuthProvidersEnableReplacesAndDisableRemoves(t *testing.T) {
	resetJSONEnv(t)
	existing := []string{"GOTRUE_EXTERNAL_GITLAB_URL", "GOTRUE_EXTERNAL_GITLAB_SECRET", "GOTRUE_EXTERNAL_GOOGLE_SECRET", "AUTH_SITE_URL"}
	sealed, removed, restarts := authSettingsWorld(t, existing, nil)
	out := captureAuthStdout(t)
	oldIn := (*main.OsStdin)
	(*main.OsStdin) = strings.NewReader("gitlab-secret\n")
	t.Cleanup(func() { (*main.OsStdin) = oldIn })
	if code := main.CmdAuth([]string{"providers", "enable", "shop-auth", "gitlab", "--client-id", "app-id", "--client-secret-stdin"}); code != 0 {
		t.Fatalf("enable = %d", code)
	}
	want := map[string]string{"GOTRUE_EXTERNAL_GITLAB_ENABLED": "true", "GOTRUE_EXTERNAL_GITLAB_CLIENT_ID": "app-id", "GOTRUE_EXTERNAL_GITLAB_SECRET": "gitlab-secret"}
	if !reflect.DeepEqual(sealed, want) || !reflect.DeepEqual(*removed, []string{"GOTRUE_EXTERNAL_GITLAB_URL"}) || *restarts != 1 {
		t.Fatalf("sealed = %v removed = %v", sealed, *removed)
	}
	if !strings.Contains(out.String(), "https://shop-auth.gregale.app/auth/v1/callback") || strings.Contains(out.String(), "gitlab-secret") {
		t.Fatalf("output = %s", out)
	}
	*removed = nil
	if code := main.CmdAuth([]string{"providers", "disable", "shop-auth", "gitlab"}); code != 0 {
		t.Fatal("disable failed")
	}
	sort.Strings(*removed)
	if !reflect.DeepEqual(*removed, []string{"GOTRUE_EXTERNAL_GITLAB_SECRET", "GOTRUE_EXTERNAL_GITLAB_URL"}) {
		t.Fatalf("disable removed %v", *removed)
	}
	if code := main.CmdAuth([]string{"providers", "enable", "shop-auth", "myspace", "--client-id", "x"}); code == 0 {
		t.Fatal("enabled an unknown provider")
	}
}

func TestAuthConfigEventsMintsThePublishOnlyKeyOnce(t *testing.T) {
	for _, existing := range []bool{false, true} {
		resetJSONEnv(t)
		sealed, minted, restarts := map[string]string{}, 0, 0
		authIssuerServer(t, func(w http.ResponseWriter, r *http.Request) bool {
			switch {
			case r.Method == "GET" && r.URL.Path == "/v1/apps/shop-auth/secrets":
				list := api.AppSecretListResponse{}
				if existing {
					list.Secrets = []api.AppSecretResponse{{Key: main.AuthEventsKeyName, Scope: api.DefaultEnvScope}}
				}
				main.WriteJSONTest(w, list)
			case r.Method == "POST" && r.URL.Path == "/v1/keys":
				var body api.CreateKeyRequest
				_ = json.NewDecoder(r.Body).Decode(&body)
				if !reflect.DeepEqual(body.Scopes, []string{api.ScopeEventsPublish}) {
					t.Errorf("events key scopes = %v", body.Scopes)
				}
				minted++
				main.WriteJSONTest(w, api.APIKeyResponse{ID: "key-1", Plaintext: "fp_live_events_only"})
			case r.Method == "PUT" && strings.HasPrefix(r.URL.Path, "/v1/apps/shop-auth/secrets/"):
				var body api.PutAppSecretRequest
				_ = json.NewDecoder(r.Body).Decode(&body)
				sealed[strings.TrimPrefix(r.URL.Path, "/v1/apps/shop-auth/secrets/")] = body.Value
				main.WriteJSONTest(w, map[string]any{})
			case r.Method == "POST" && r.URL.Path == "/v1/apps/shop-auth/restart":
				restarts++
				main.WriteJSONTest(w, map[string]any{"app_id": "auth-app", "wake_id": "w1"})
			default:
				return false
			}
			return true
		})
		captureAuthStdout(t)
		if code := main.CmdAuth([]string{"config", "shop-auth", "--events", "on"}); code != 0 {
			t.Fatalf("events on = %d", code)
		}
		wantMinted := map[bool]int{false: 1, true: 0}[existing]
		if minted != wantMinted || sealed["AUTH_LIFECYCLE_EVENTS"] != "1" || restarts != 1 || (wantMinted == 1) != (sealed[main.AuthEventsKeyName] == "fp_live_events_only") {
			t.Fatalf("existing=%v: minted %d, sealed %v", existing, minted, sealed)
		}
		if code := main.CmdAuth([]string{"config", "shop-auth", "--events", "off"}); code != 0 || sealed["AUTH_LIFECYCLE_EVENTS"] != "0" || minted != wantMinted {
			t.Fatalf("events off = %d, minted %d", code, minted)
		}
	}
}

// adr: 20261209093623 — linking organizations turns on organization and
// lifecycle events and links the app before it restarts; off unlinks.
func TestAuthConfigLinkCustomers(t *testing.T) {
	resetJSONEnv(t)
	sealed, calls := map[string]string{}, []string{}
	authIssuerServer(t, func(w http.ResponseWriter, r *http.Request) bool {
		switch {
		case r.Method == "GET" && r.URL.Path == "/v1/apps/shop-auth/secrets":
			main.WriteJSONTest(w, api.AppSecretListResponse{Secrets: []api.AppSecretResponse{{Key: main.AuthEventsKeyName, Scope: api.DefaultEnvScope}}})
		case r.URL.Path == "/v1/apps/shop-auth/auth-customers":
			calls = append(calls, r.Method)
			main.WriteJSONTest(w, api.AuthCustomersResponse{App: "shop-auth", Linked: r.Method == "PUT"})
		case r.Method == "PUT" && strings.HasPrefix(r.URL.Path, "/v1/apps/shop-auth/secrets/"):
			var body api.PutAppSecretRequest
			_ = json.NewDecoder(r.Body).Decode(&body)
			sealed[strings.TrimPrefix(r.URL.Path, "/v1/apps/shop-auth/secrets/")] = body.Value
			main.WriteJSONTest(w, map[string]any{})
		case r.Method == "POST" && r.URL.Path == "/v1/apps/shop-auth/restart":
			calls = append(calls, "restart")
			main.WriteJSONTest(w, map[string]any{"app_id": "auth-app", "wake_id": "w1"})
		default:
			return false
		}
		return true
	})
	captureAuthStdout(t)
	if code := main.CmdAuth([]string{"config", "shop-auth", "--link-customers", "on"}); code != 0 {
		t.Fatalf("link on = %d", code)
	}
	if sealed["AUTH_ORG_EVENTS"] != "1" || sealed["AUTH_LIFECYCLE_EVENTS"] != "1" || !reflect.DeepEqual(calls, []string{"PUT", "restart"}) {
		t.Fatalf("on: sealed %v calls %v", sealed, calls)
	}
	calls = nil
	if code := main.CmdAuth([]string{"config", "shop-auth", "--link-customers", "off"}); code != 0 || sealed["AUTH_ORG_EVENTS"] != "0" || sealed["AUTH_LIFECYCLE_EVENTS"] != "1" || !reflect.DeepEqual(calls, []string{"DELETE", "restart"}) {
		t.Fatalf("off = %d: sealed %v calls %v", code, sealed, calls)
	}
	// Lifecycle events off takes organization events with them.
	sealed["AUTH_ORG_EVENTS"] = "1"
	if code := main.CmdAuth([]string{"config", "shop-auth", "--events", "off"}); code != 0 || sealed["AUTH_ORG_EVENTS"] != "0" {
		t.Fatalf("events off = %d: sealed %v", code, sealed)
	}
	if code := main.CmdAuth([]string{"config", "shop-auth", "--link-customers", "on", "--events", "off"}); code == 0 {
		t.Fatal("linked with lifecycle events off")
	}
}

func TestApplyEdgeRuleCustomers(t *testing.T) {
	claim, unresolved := "", ""
	if err := main.ApplyEdgeRuleCustomers("auth-orgs", "shop-auth", &claim, &unresolved); err != nil || claim != "org_id" || unresolved != api.EdgeRuleTenantUnresolvedPass {
		t.Fatalf("auth-orgs = %q %q %v", claim, unresolved, err)
	}
	for _, tt := range []struct{ mode, jwtAuth, claim string }{
		{"auth-orgs", "", ""},
		{"auth-orgs", "shop-auth", "customer"},
		{"users", "shop-auth", ""},
	} {
		claim, unresolved := tt.claim, ""
		if err := main.ApplyEdgeRuleCustomers(tt.mode, tt.jwtAuth, &claim, &unresolved); err == nil {
			t.Errorf("%+v accepted", tt)
		}
	}
	claim, unresolved = "customer", ""
	if err := main.ApplyEdgeRuleCustomers("", "", &claim, &unresolved); err != nil || claim != "customer" {
		t.Fatalf("no mode changed the rule: %q %v", claim, err)
	}
}

func TestAuthCustomersSummary(t *testing.T) {
	line, warnings := main.AuthCustomersSummary(api.AuthCustomersResponse{App: "shop-auth"})
	if !strings.Contains(line, "--link-customers on") || warnings != nil {
		t.Fatalf("unlinked = %q %v", line, warnings)
	}
	line, warnings = main.AuthCustomersSummary(api.AuthCustomersResponse{App: "shop-auth", Linked: true,
		Counts: map[string]int64{"linked": 3, "over_limit": 1},
		Orgs:   []api.AuthCustomerOrgResponse{{Slug: "gamma", Status: "over_limit"}, {Slug: "acme", Status: "linked"}}})
	if line != "linked; 3 linked, 1 over limit" || len(warnings) != 1 || !strings.Contains(warnings[0], "gamma") {
		t.Fatalf("linked = %q %v", line, warnings)
	}
}

func TestAuthConfigPasskeys(t *testing.T) {
	resetJSONEnv(t)
	sealed, removed, restarts := authSettingsWorld(t, nil, nil)
	captureAuthStdout(t)
	if code := main.CmdAuth([]string{"config", "shop-auth", "--passkeys", "on", "--passkey-rp-id", "example.com"}); code != 0 {
		t.Fatalf("config = %d", code)
	}
	if !reflect.DeepEqual(sealed, map[string]string{"GOTRUE_PASSKEY_ENABLED": "true", "AUTH_PASSKEY_RP_ID": "example.com"}) || *restarts != 1 {
		t.Fatalf("sealed = %v", sealed)
	}
	if code := main.CmdAuth([]string{"config", "shop-auth", "--passkey-rp-id", "none"}); code != 0 || !reflect.DeepEqual(*removed, []string{"AUTH_PASSKEY_RP_ID"}) {
		t.Fatalf("none = %d, removed %v", code, *removed)
	}
	for _, bad := range [][]string{{"config", "shop-auth", "--passkeys", "yes"}, {"config", "shop-auth", "--passkey-rp-id", "https://example.com"}} {
		if code := main.CmdAuth(bad); code == 0 {
			t.Errorf("%v accepted", bad)
		}
	}
}

func TestAuthConfigBrandingCaptchaAndRetention(t *testing.T) {
	resetJSONEnv(t)
	sealed, removed, restarts := authSettingsWorld(t, nil, nil)
	captureAuthStdout(t)
	oldIn := (*main.OsStdin)
	(*main.OsStdin) = strings.NewReader("1x0000000000000000000000000000000AA\n")
	t.Cleanup(func() { (*main.OsStdin) = oldIn })
	args := []string{"config", "shop-auth", "--brand-name", "Shop", "--brand-color", "#4F46E5", "--brand-logo-url", "https://cdn.example.com/logo.svg",
		"--captcha", "turnstile", "--captcha-site-key", "1x00000000000000000000AA", "--captcha-secret-stdin", "--activity-retention", "90"}
	if code := main.CmdAuth(args); code != 0 {
		t.Fatalf("config = %d", code)
	}
	want := map[string]string{
		"AUTH_UI_NAME": "Shop", "AUTH_UI_COLOR": "#4f46e5", "AUTH_UI_LOGO_URL": "https://cdn.example.com/logo.svg",
		"GOTRUE_SECURITY_CAPTCHA_ENABLED": "true", "GOTRUE_SECURITY_CAPTCHA_PROVIDER": "turnstile",
		"GOTRUE_SECURITY_CAPTCHA_SECRET": "1x0000000000000000000000000000000AA", "AUTH_CAPTCHA_SITE_KEY": "1x00000000000000000000AA",
		"AUTH_AUDIT_RETENTION_DAYS": "90",
	}
	if !reflect.DeepEqual(sealed, want) || *restarts != 1 {
		t.Fatalf("sealed = %v", sealed)
	}
	*removed = nil
	if code := main.CmdAuth([]string{"config", "shop-auth", "--brand-logo-url", "none", "--captcha", "off", "--activity-retention", "forever"}); code != 0 {
		t.Fatal("clearing failed")
	}
	sort.Strings(*removed)
	if !reflect.DeepEqual(*removed, []string{"AUTH_AUDIT_RETENTION_DAYS", "AUTH_CAPTCHA_SITE_KEY", "AUTH_UI_LOGO_URL", "GOTRUE_SECURITY_CAPTCHA_PROVIDER", "GOTRUE_SECURITY_CAPTCHA_SECRET"}) || sealed["GOTRUE_SECURITY_CAPTCHA_ENABLED"] != "false" {
		t.Fatalf("removed = %v, enabled = %q", *removed, sealed["GOTRUE_SECURITY_CAPTCHA_ENABLED"])
	}
	for _, bad := range [][]string{
		{"config", "shop-auth", "--captcha", "off", "--captcha-site-key", "x"},
		{"config", "shop-auth", "--captcha-site-key", "1x00000000000000000000AA"},
		{"config", "shop-auth", "--activity-retention", "90d"},
		{"config", "shop-auth", "--brand-color", "blue"},
	} {
		if code := main.CmdAuth(bad); code == 0 {
			t.Errorf("%v accepted", bad)
		}
	}
}

func TestAuthConfigPhoneSignIn(t *testing.T) {
	resetJSONEnv(t)
	sealed, removed, restarts := authSettingsWorld(t, nil, nil)
	captureAuthStdout(t)
	oldIn := (*main.OsStdin)
	(*main.OsStdin) = strings.NewReader("vonage-api-secret\n")
	t.Cleanup(func() { (*main.OsStdin) = oldIn })
	if code := main.CmdAuth([]string{"config", "shop-auth", "--sms", "vonage", "--sms-account", "vonage-key", "--sms-sender", "Shop", "--sms-secret-stdin"}); code != 0 {
		t.Fatalf("config = %d", code)
	}
	want := map[string]string{"GOTRUE_EXTERNAL_PHONE_ENABLED": "true", "GOTRUE_SMS_PROVIDER": "vonage", "GOTRUE_SMS_VONAGE_API_KEY": "vonage-key", "GOTRUE_SMS_VONAGE_FROM": "Shop", "GOTRUE_SMS_VONAGE_API_SECRET": "vonage-api-secret"}
	if !reflect.DeepEqual(sealed, want) || *restarts != 1 || !slices.Contains(*removed, "GOTRUE_SMS_TWILIO_AUTH_TOKEN") || slices.Contains(*removed, "GOTRUE_SMS_VONAGE_API_SECRET") {
		t.Fatalf("sealed = %v, removed = %v", sealed, *removed)
	}
	*removed = nil
	if code := main.CmdAuth([]string{"config", "shop-auth", "--sms", "off"}); code != 0 || sealed["GOTRUE_EXTERNAL_PHONE_ENABLED"] != "false" || !slices.Contains(*removed, "GOTRUE_SMS_VONAGE_API_SECRET") || !slices.Contains(*removed, "GOTRUE_SMS_PROVIDER") {
		t.Fatalf("off = %d, removed %v", code, *removed)
	}
	for _, bad := range [][]string{
		{"config", "shop-auth", "--sms", "off", "--sms-sender", "Shop"},
		{"config", "shop-auth", "--sms-sender", "Shop"},
		{"config", "shop-auth", "--sms", "sinch", "--sms-sender", "Shop", "--sms-secret-stdin"},
	} {
		(*main.OsStdin) = strings.NewReader("secret-value\n")
		if code := main.CmdAuth(bad); code == 0 {
			t.Errorf("%v accepted", bad)
		}
	}
}

func TestAuthConfigSMSCountries(t *testing.T) {
	resetJSONEnv(t)
	sealed, removed, _ := authSettingsWorld(t, nil, nil)
	captureAuthStdout(t)
	if code := main.CmdAuth([]string{"config", "shop-auth", "--sms-countries", "+44,1"}); code != 0 || sealed["AUTH_SMS_COUNTRIES"] != "44,1" {
		t.Fatalf("countries = %d, sealed %v", code, sealed)
	}
	if code := main.CmdAuth([]string{"config", "shop-auth", "--sms-countries", "all"}); code != 0 || !slices.Contains(*removed, "AUTH_SMS_COUNTRIES") {
		t.Fatalf("all = %d, removed %v", code, *removed)
	}
	if code := main.CmdAuth([]string{"config", "shop-auth", "--sms-countries", "uk"}); code == 0 {
		t.Fatal("accepted a country name")
	}
}

func TestAuthConfigSignInProtection(t *testing.T) {
	resetJSONEnv(t)
	sealed, removed, _ := authSettingsWorld(t, nil, nil)
	captureAuthStdout(t)
	if code := main.CmdAuth([]string{"config", "shop-auth", "--new-device-alerts", "off", "--messages-per-recipient", "3", "--messages-per-network", "off"}); code != 0 || sealed["AUTH_NEW_DEVICE_ALERTS"] != "0" || sealed["AUTH_MESSAGES_PER_RECIPIENT"] != "3" || !slices.Contains(*removed, "AUTH_MESSAGES_PER_NETWORK") {
		t.Fatalf("code %d, sealed %v, removed %v", code, sealed, *removed)
	}
	if code := main.CmdAuth([]string{"config", "shop-auth", "--security-log-days", "90"}); code != 0 || sealed["AUTH_SECURITY_LOG_DAYS"] != "90" {
		t.Fatalf("log days: code %d, sealed %v", code, sealed)
	}
	if code := main.CmdAuth([]string{"config", "shop-auth", "--security-log-days", "default"}); code != 0 || !slices.Contains(*removed, "AUTH_SECURITY_LOG_DAYS") {
		t.Fatalf("log days default: code %d, removed %v", code, *removed)
	}
	for _, args := range [][]string{{"--messages-per-recipient", "0"}, {"--messages-per-network", "lots"}, {"--messages-per-recipient", "51"}, {"--new-device-alerts", "maybe"}, {"--security-log-days", "0"}, {"--security-log-days", "366"}, {"--security-log-days", "forever"}} {
		if code := main.CmdAuth(append([]string{"config", "shop-auth"}, args...)); code == 0 {
			t.Errorf("accepted %v", args)
		}
	}
}

func TestAuthConfigMoreMFA(t *testing.T) {
	resetJSONEnv(t)
	sealed, _, _ := authSettingsWorld(t, nil, nil)
	captureAuthStdout(t)
	if code := main.CmdAuth([]string{"config", "shop-auth", "--mfa-phone", "on", "--recovery-codes", "on"}); code != 0 {
		t.Fatalf("config = %d", code)
	}
	for _, key := range []string{"GOTRUE_MFA_PHONE_ENROLL_ENABLED", "GOTRUE_MFA_PHONE_VERIFY_ENABLED", "GOTRUE_MFA_RECOVERY_CODES_ENROLL_ENABLED", "GOTRUE_MFA_RECOVERY_CODES_VERIFY_ENABLED"} {
		if sealed[key] != "true" {
			t.Fatalf("%s = %q", key, sealed[key])
		}
	}
	if code := main.CmdAuth([]string{"config", "shop-auth", "--mfa-phone", "maybe"}); code == 0 {
		t.Fatal("accepted a value other than on or off")
	}
	if got := main.AuthMFASummary(main.AuthPublicSettings{}); got != "off (enrolled users keep verifying)" {
		t.Fatalf("summary = %q", got)
	}
}
