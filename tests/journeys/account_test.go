package journeys

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

// accountSecuritySurface covers the account self-service commands of ADR
// 20261107103000: display name, sign-in providers, browser sessions and
// email verification status. The journey account is verified, so a resend
// reports already_verified and mails nothing.
func accountSecuritySurface(t *testing.T, tg *target) {
	name := "Journey " + tg.slug("name")
	tg.ok(t, time.Minute, "account", "update", "--name", name)
	t.Cleanup(func() { tg.run(t, time.Minute, "account", "update", "--clear-name") })
	if who := object(t, tg.ok(t, time.Minute, "whoami").stdout); str(who, "display_name") != name {
		t.Fatalf("whoami display_name = %q, want %q", str(who, "display_name"), name)
	}
	providers := object(t, tg.ok(t, time.Minute, "account", "provider", "list").stdout)
	if _, ok := providers["providers"]; !ok {
		t.Fatalf("account provider list has no providers field: %s", compact(providers))
	}
	tg.ok(t, time.Minute, "account", "sessions", "list")
	if status := str(object(t, tg.ok(t, time.Minute, "account", "email", "verify").stdout), "status"); status != "already_verified" {
		t.Fatalf("account email verify on a verified account = %q", status)
	}
}

// accountEmailVerifyLink drives `account email verify LINK` against the
// deployed POST /v1/auth/verify-email/confirm. The run has no inbox, so it
// cannot spend a real link: on the verified e2e account the route answers
// already_verified before it reads the token, which proves the CLI parses
// the link and the route is served with this key. A link without a host
// is refused before anything is sent.
func accountEmailVerifyLink(t *testing.T, tg *target) {
	link := "/v1/auth/verify-email?token=" + strings.Repeat("A", 43)
	if status := str(object(t, tg.ok(t, time.Minute, "account", "email", "verify", link).stdout), "status"); status != "already_verified" {
		t.Fatalf("account email verify LINK on a verified account = %q", status)
	}
	if res := tg.run(t, time.Minute, "account", "email", "verify", "https://"+link); res.exit == 0 {
		t.Fatal("a link without a host was accepted")
	}
}

// TestAccountAndKeys covers the signed-in account surface: identity, plan
// limits, scoped API keys end to end, usage, invoices and the audit log
// (inventory rows 138, 140, 142, 144, 151).
func TestAccountAndKeys(t *testing.T) {
	tg := needs(t, tierSmoke, true)
	t.Parallel()
	s := newStory(t)

	s.step("whoami", func(t *testing.T) {
		who := object(t, tg.ok(t, time.Minute, "whoami").stdout)
		if str(who, "email") == "" || str(who, "plan") == "" || str(who, "status") != "active" {
			t.Fatalf("whoami: %s", compact(map[string]any{"plan": field(who, "plan"), "status": field(who, "status")}))
		}
		if num(who, "limits.deployed_apps") <= 0 {
			t.Fatalf("whoami has no limits.deployed_apps")
		}
	})
	s.check("capabilities", func(t *testing.T) {
		if docs := objects(t, tg.ok(t, time.Minute, "feature", "list").stdout); len(docs) == 0 {
			t.Fatal("gregale feature list printed nothing")
		}
	})
	s.check("usage_and_invoices", func(t *testing.T) {
		objects(t, tg.ok(t, time.Minute, "billing", "usage").stdout)
		objects(t, tg.ok(t, time.Minute, "billing", "invoices").stdout)
	})

	var keyID, key string
	label := tg.slug("key")
	s.step("mint_scoped_key", func(t *testing.T) {
		res := tg.ok(t, time.Minute, "key", "create", label, "--scopes", "apps:read")
		doc := object(t, res.stdout)
		keyID = str(doc, "id")
		key = apiKeyRe.FindString(string(res.stdout))
		if keyID == "" || key == "" {
			t.Fatalf("key create printed no id or key: %s", tg.redact(compact(doc)))
		}
	})
	// Registered on the journey, not the step: a step's cleanup runs when
	// the step ends, which would revoke the key before it is used.
	t.Cleanup(func() {
		if keyID != "" {
			tg.run(t, time.Minute, "key", "delete", keyID)
		}
	})
	s.step("scoped_key_reads", func(t *testing.T) {
		if res := tg.runAs(t, key, time.Minute, "app", "list"); res.exit != 0 {
			t.Fatalf("apps:read key cannot list apps: %s", res.problem())
		}
	})
	s.check("scoped_key_cannot_admin", func(t *testing.T) {
		res := tg.runAs(t, key, time.Minute, "key", "create", tg.slug("escalate"), "--scopes", "admin")
		if res.exit == 0 {
			if leaked := apiKeyRe.FindString(string(res.stdout)); leaked != "" {
				id := str(object(t, res.stdout), "id")
				tg.run(t, time.Minute, "key", "delete", id)
			}
			t.Fatal("an apps:read key minted an admin key")
		}
		if p := res.problem(); !strings.Contains(p, "forbidden") && !strings.Contains(p, "scope") {
			t.Fatalf("want a scope/forbidden error, got: %s", p)
		}
	})
	s.check("audit_log_records_key", func(t *testing.T) {
		eventually(t, "key creation in the audit log", 2*time.Minute, 5*time.Second, func() (bool, string) {
			res := tg.run(t, time.Minute, "audit", "list", "--limit", "100")
			if res.exit != 0 {
				return false, res.problem()
			}
			return strings.Contains(string(res.stdout), keyID), "no audit event mentions key " + keyID
		})
	})
	s.check("account_security_surface", func(t *testing.T) {
		accountSecuritySurface(t, tg)
	})
	s.check("email_verify_link", func(t *testing.T) {
		accountEmailVerifyLink(t, tg)
	})
	s.step("revoke_key", func(t *testing.T) {
		tg.ok(t, time.Minute, "key", "delete", keyID)
		revoked := keyID
		keyID = ""
		eventually(t, "revoked key rejected", time.Minute, 3*time.Second, func() (bool, string) {
			res := tg.runAs(t, key, time.Minute, "app", "list")
			p := res.problem()
			return res.exit != 0 && (strings.Contains(p, "api_key_revoked") || strings.Contains(p, "unauthorized")),
				"key " + revoked + " not rejected as revoked: exit " + strconv.Itoa(res.exit) + " " + p
		})
	})
}
