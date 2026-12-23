// adr: 20261218082208
package mail_test

import (
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/mail"
)

func failingNotice() mail.SecretSyncFailingNotice {
	return mail.SecretSyncFailingNotice{SyncID: "0b6f5c1e-8a4d-4c1e-9f3a-2d7b8e9c0a11", Provider: "doppler", Source: "doppler:shop/prd",
		Kind: "app", Target: "api", Where: "production", ErrorCode: "provider_unavailable",
		Since: time.Date(2026, 12, 20, 9, 30, 0, 0, time.UTC)}
}

func TestSecretSyncFailingBodyV1(t *testing.T) {
	subject, body, ok := mail.SecretSyncFailingBodyV1("one@example.net", failingNotice())
	if !ok || subject != "A secret sync from Doppler is failing" {
		t.Fatalf("ok = %v, subject = %q", ok, subject)
	}
	for _, want := range []string{"doppler:shop/prd", "app api (production)", "failing since 2026-12-20 09:30 UTC",
		"provider_unavailable", "gregale env sync run 0b6f5c1e-8a4d-4c1e-9f3a-2d7b8e9c0a11", "keeps its last good values"} {
		if !strings.Contains(body, want) {
			t.Fatalf("body lacks %q:\n%s", want, body)
		}
	}

	n := failingNotice()
	n.Disabled, n.ErrorCode, n.Provider, n.Org = true, "provider_auth_failed", "1password", "acme"
	n.Source, n.Kind, n.Target, n.Where = "op://Prod <script>/stripe", "group", "payments", ""
	subject, body, ok = mail.SecretSyncFailingBodyV1("one@example.net", n)
	if !ok || subject != "A secret sync from 1Password is disabled" {
		t.Fatalf("disabled: ok = %v, subject = %q", ok, subject)
	}
	for _, want := range []string{"organization acme", "secret group payments", "is disabled", "set-token 0b6f5c1e-8a4d-4c1e-9f3a-2d7b8e9c0a11 --org acme", "gregale env sync list --org acme", "a 1Password source"} {
		if !strings.Contains(body, want) {
			t.Fatalf("disabled body lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "<script>") {
		t.Fatalf("a non-plain source reached the body:\n%s", body)
	}
}

func TestSecretSyncFailingBodyV1Refuses(t *testing.T) {
	for name, change := range map[string]func(*mail.SecretSyncFailingNotice){
		"bad id":       func(n *mail.SecretSyncFailingNotice) { n.SyncID = "x" },
		"bad code":     func(n *mail.SecretSyncFailingNotice) { n.ErrorCode = "" },
		"bad provider": func(n *mail.SecretSyncFailingNotice) { n.Provider = "vault" },
		"bad target":   func(n *mail.SecretSyncFailingNotice) { n.Target = "Api Prod" },
		"group where":  func(n *mail.SecretSyncFailingNotice) { n.Kind = "group" },
		"no since":     func(n *mail.SecretSyncFailingNotice) { n.Since = time.Time{} },
		"bad org":      func(n *mail.SecretSyncFailingNotice) { n.Org = "Acme Inc" },
	} {
		n := failingNotice()
		change(&n)
		if _, _, ok := mail.SecretSyncFailingBodyV1("one@example.net", n); ok {
			t.Fatalf("%s: rendered", name)
		}
	}
}
