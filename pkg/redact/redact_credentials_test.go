package redact

import (
	"strings"
	"testing"
)

// The credential shapes below reached Gregale Issues titles verbatim in
// the 2026-12-06 production hunt (r139). Each must lose its secret but
// keep enough text to say what failed.
func TestApply_Credentials(t *testing.T) {
	t.Parallel()
	r := New(2048)
	cases := []struct {
		name, in, want, secret, rule string
	}{
		{"kv password", "login failed password=hunter2", "login failed password=[REDACTED:secret_value]", "hunter2", "secret_value"},
		{"json password", `{"user":"a","password":"hunter2"}`, `{"user":"a","password":"[REDACTED:secret_value]"}`, "hunter2", "secret_value"},
		{"json passphrase with spaces", `{"password": "correct horse battery staple"}`, `{"password": "[REDACTED:secret_value]"}`, "horse", "secret_value"},
		{"colon client secret", "client_secret: abc123def", "client_secret: [REDACTED:secret_value]", "abc123def", "secret_value"},
		{"aws secret", "aws_secret_access_key=wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY", "aws_secret_access_key=[REDACTED:secret_value]", "wJalrXUtnFEMI", "secret_value"},
		{"pg dsn", "connect postgres://admin:Sup3rS3cret@db.internal:5432/app failed", "connect postgres://admin:[REDACTED:url_credentials]@db.internal:5432/app failed", "Sup3rS3cret", "url_credentials"},
		{"redis dsn no user", "redis://:r3dispw@cache:6379/0 refused", "redis://:[REDACTED:url_credentials]@cache:6379/0 refused", "r3dispw", "url_credentials"},
		{"aws key id", "AccessDenied for AKIAIOSFODNN7EXAMPLE", "AccessDenied for [REDACTED:aws_access_key]", "AKIAIOSFODNN7EXAMPLE", "aws_access_key"},
		{"github pat", "push failed ghp_1234567890abcdefghijABCDEFGHIJ123456", "push failed [REDACTED:vendor_token]", "ghp_1234", "vendor_token"},
		{"github fine-grained", "github_pat_11ABCDEFG0123456789_abcdefghijklmnopqrstuvwxyz", "[REDACTED:vendor_token]", "github_pat_11", "vendor_token"},
		{"slack", "post failed xoxb-1234567890-abcdefghij", "post failed [REDACTED:vendor_token]", "xoxb-1234", "vendor_token"},
		{"openai project", "401 from sk-proj-abcdefghijklmnopqrstuvwxyz0123456789ABCD", "401 from [REDACTED:ai_api_key]", "sk-proj-abc", "ai_api_key"},
		{"anthropic", "401 sk-ant-api03-abcdefghijklmnopqrstuvwxyz0123456789", "401 [REDACTED:ai_api_key]", "sk-ant-api03", "ai_api_key"},
		{"gregale issue token", "leak g_issue_CAXEGIfOYAZqK59aZuvB2siW_EA5YOdlg8PjHoKTKPs", "leak [REDACTED:gregale_token]", "g_issue_CAX", "gregale_token"},
		{"gregale account key", "key fp_live_0123456789abcdef0123456789abcdef", "key [REDACTED:gregale_token]", "fp_live_0123", "gregale_token"},
		{"consumer key", "ck_0a1b2c3d_" + strings.Repeat("ab", 32) + " rejected", "[REDACTED:gregale_token] rejected", "ck_0a1b2c3d", "gregale_token"},
		{"pem block", "bad key -----BEGIN RSA PRIVATE KEY-----\nMIIEowIBAAKCAQEA\n-----END RSA PRIVATE KEY----- end", "bad key [REDACTED:private_key] end", "MIIEowIBAAKCAQEA", "private_key"},
		{"pem cut short", "-----BEGIN PRIVATE KEY----- MIIEowIBAAKCAQEA", "[REDACTED:private_key]", "MIIEowIBAAKCAQEA", "private_key"},
		{"phone", "sms to +1 415 555 0100 failed", "sms to [REDACTED:phone] failed", "415 555 0100", "phone"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got, names := r.Apply(c.in)
			if got != c.want {
				t.Fatalf("Apply(%q)\n got %q\nwant %q", c.in, got, c.want)
			}
			if strings.Contains(got, c.secret) {
				t.Fatalf("secret %q survived: %q", c.secret, got)
			}
			if !contains(names, c.rule) {
				t.Fatalf("names %v missing %q", names, c.rule)
			}
		})
	}
}

// Ordinary error text must survive: the new rules may not shred
// constraint names, timestamps, paths or words next to "password".
func TestApply_CredentialRulesLeaveOrdinaryTextAlone(t *testing.T) {
	t.Parallel()
	r := New(2048)
	for _, in := range []string{
		`duplicate key value violates unique constraint "ck_app_issues_state_valid"`,
		"deadline 2026-12-06T10:00:00+00:00 exceeded",
		"password reset failed for account 42",
		"invalid token: expired",
		"open /app/src/secret_store.js: no such file",
		`{"secret_count": 3, "password_changed_at": "2026-01-01"}`,
		"sk-learn import failed",
		"order +12 items",
	} {
		if got, _ := r.Apply(in); got != in {
			t.Errorf("Apply(%q) changed ordinary text to %q", in, got)
		}
	}
}

// A secret value the query rule already replaced is not redacted twice.
func TestApply_SecretValueDoesNotNest(t *testing.T) {
	t.Parallel()
	got, _ := New(2048).Apply("GET /x?password=hunter2&a=1")
	if got != "GET /x?password=[REDACTED:query_secret]&a=1" {
		t.Fatalf("got %q", got)
	}
}

// Prose about a secret is not a secret (code review on #8532).
func TestApply_SecretProseKept(t *testing.T) {
	t.Parallel()
	in := "invalid password: must be 8 chars"
	if out, _ := New(2048).Apply(in); out != in {
		t.Fatalf("prose redacted: %q", out)
	}
	if out, _ := New(2048).Apply("password: hunter2"); strings.Contains(out, "hunter2") {
		t.Fatalf("value kept: %q", out)
	}
}
