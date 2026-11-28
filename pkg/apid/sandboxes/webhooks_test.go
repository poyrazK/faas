package sandboxes_test

// adr: 20261129090000 — a session's own webhook: checked like an account
// webhook's URL, every sandbox event by default, a generated secret shown
// once, and refused where session webhooks are off.

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
)

func withWebhooks(f *fixture) *[]string {
	var sealed []string
	f.h.Webhooks = &sandboxes.Webhooks{
		CheckTarget: func(_ context.Context, url string) *api.Problem {
			if strings.Contains(url, "internal") {
				return api.ErrAppWebhookInvalid("target_url resolves to a private address")
			}
			return nil
		},
		SealSecret: func(plaintext string) ([]byte, *api.Problem) {
			sealed = append(sealed, plaintext)
			return []byte("sealed:" + plaintext), nil
		},
	}
	return &sealed
}

func TestCreateWithASessionWebhook(t *testing.T) {
	f := newFixture(t)
	sealed := withWebhooks(f)
	sb, code := f.create(t, pro(), `{"preset":"codex","webhook":{"url":"https://hooks.example/sbx"}}`)
	if code != http.StatusCreated || sb.Webhook == nil {
		t.Fatalf("create = %d %+v", code, sb)
	}
	if !strings.HasPrefix(sb.Webhook.Secret, "whsec_") || len(sb.Webhook.Secret) != len("whsec_")+64 ||
		!slices.Equal(sb.Webhook.Events, api.AllowedSandboxWebhookEvents) || sb.Webhook.URL != "https://hooks.example/sbx" {
		t.Fatalf("webhook view = %+v", sb.Webhook)
	}
	hook := f.store.admitted.Webhook
	if hook == nil || hook.URL != "https://hooks.example/sbx" || string(hook.SecretSealed) != "sealed:"+sb.Webhook.Secret ||
		len(*sealed) != 1 {
		t.Fatalf("admitted webhook = %+v", hook)
	}

	sb, code = f.create(t, pro(), `{"preset":"codex","webhook":{"url":"https://hooks.example/b","events":["sandbox.ready","sandbox.failed"],"secret":"mine"}}`)
	if code != http.StatusCreated || sb.Webhook.Secret != "" || !slices.Equal(sb.Webhook.Events, []string{"sandbox.ready", "sandbox.failed"}) {
		t.Fatalf("create with own secret = %d %+v", code, sb.Webhook)
	}
	if got := string(f.store.admitted.Webhook.SecretSealed); got != "sealed:mine" {
		t.Fatalf("sealed secret = %q", got)
	}
}

func TestCreateRefusesABadSessionWebhook(t *testing.T) {
	f := newFixture(t)
	for _, tc := range []struct{ name, body, code string }{
		{"unknown event", `{"url":"https://hooks.example/x","events":["deployment.live"]}`, api.CodeValidation},
		{"repeated event", `{"url":"https://hooks.example/x","events":["sandbox.ready","sandbox.ready"]}`, api.CodeValidation},
		{"private target", `{"url":"https://internal.example/x"}`, api.CodeAppWebhookInvalid},
	} {
		withWebhooks(f)
		var p api.Problem
		if code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", `{"preset":"codex","webhook":`+tc.body+`}`, "", &p); code/100 != 4 || p.Code != tc.code {
			t.Errorf("%s: create = %d %+v, want %s", tc.name, code, p, tc.code)
		}
	}
	f.h.Webhooks = nil
	var p api.Problem
	if code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", `{"preset":"codex","webhook":{"url":"https://hooks.example/x"}}`, "", &p); code/100 != 4 ||
		p.Code != api.CodeSandboxUnsupported {
		t.Fatalf("webhook while off = %d %+v", code, p)
	}
}
