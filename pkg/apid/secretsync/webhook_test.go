// adr: 20261218082208
package secretsync_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	core "github.com/onebox-faas/faas/pkg/secretsync"
)

// deliver posts a Doppler change notification to the public webhook.
func (f *fixture) deliver(t *testing.T, id, signature string, body string) int {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/v1/secret-syncs/"+id+"/webhook", strings.NewReader(body)).WithContext(t.Context())
	req.SetPathValue("id", id)
	if signature != "" {
		req.Header.Set("X-Doppler-Signature", signature)
	}
	rec := httptest.NewRecorder()
	f.service().Webhook(rec, req)
	return rec.Code
}

// A Doppler create returns the webhook once; a call signed with its secret
// marks the sync due, anything else is 401 and changes nothing; a rotate
// retires the old secret.
func TestDopplerWebhookMarksTheSyncDue(t *testing.T) {
	f := newFixture(t, api.PlanPro)
	svc := f.service()
	f.host.source = pairs("A", "1")
	c := f.serve(t, svc.Create, "POST", "/v1/secret-syncs", "", createBody("dp.st.good", ""))
	var resp api.SecretSyncResponse
	if c.status != 201 || json.Unmarshal([]byte(c.raw), &resp) != nil || resp.Webhook == nil || resp.Sync == nil {
		t.Fatalf("create = %d %s", c.status, c.raw)
	}
	id := resp.Sync.ID
	if !resp.Sync.WebhookConfigured || resp.Webhook.URL != "https://api.example.test/v1/secret-syncs/"+id+"/webhook" || len(resp.Webhook.Secret) != 2*core.WebhookSecretBytes {
		t.Fatalf("webhook = %+v configured %v", resp.Webhook, resp.Sync.WebhookConfigured)
	}
	if get := f.serve(t, svc.Get, "GET", "/v1/secret-syncs/"+id, id, ""); strings.Contains(get.raw, resp.Webhook.Secret) {
		t.Fatal("get returns the webhook secret")
	}

	// Push the next run out, so "due" is visible.
	later := f.now.Add(time.Hour)
	sync := f.get(t, id)
	if !sync.NextRunAt.After(f.now) {
		t.Fatalf("next run %v not after now %v", sync.NextRunAt, f.now)
	}
	body := `{"type":"config.secrets.update"}`
	for _, sig := range []string{"", "sha256=00", core.DopplerSignature("other-secret", []byte(body))} {
		if code := f.deliver(t, id, sig, body); code != http.StatusUnauthorized {
			t.Fatalf("signature %q = %d, want 401", sig, code)
		}
	}
	if code := f.deliver(t, "00000000-0000-4000-8000-000000000000", core.DopplerSignature(resp.Webhook.Secret, []byte(body)), body); code != http.StatusUnauthorized {
		t.Fatalf("unknown sync = %d, want 401", code)
	}
	if got := f.get(t, id); !got.NextRunAt.Equal(sync.NextRunAt) {
		t.Fatalf("a refused call moved next_run_at to %v", got.NextRunAt)
	}
	if code := f.deliver(t, id, core.DopplerSignature(resp.Webhook.Secret, []byte(body)), body); code != http.StatusAccepted {
		t.Fatalf("signed call = %d, want 202", code)
	}
	if got := f.get(t, id); !got.NextRunAt.Before(later) || !got.NextRunAt.Before(sync.NextRunAt) {
		t.Fatalf("a signed call left next_run_at at %v (was %v)", got.NextRunAt, sync.NextRunAt)
	}

	r := f.serve(t, svc.RotateWebhook, "POST", "/v1/secret-syncs/"+id+"/webhook-secret", id, "")
	var rotated api.SecretSyncResponse
	if r.status != 200 || json.Unmarshal([]byte(r.raw), &rotated) != nil || rotated.Webhook == nil || rotated.Webhook.Secret == resp.Webhook.Secret {
		t.Fatalf("rotate = %d %s", r.status, r.raw)
	}
	if code := f.deliver(t, id, core.DopplerSignature(resp.Webhook.Secret, []byte(body)), body); code != http.StatusUnauthorized {
		t.Fatalf("the old secret after a rotate = %d, want 401", code)
	}
	if code := f.deliver(t, id, core.DopplerSignature(rotated.Webhook.Secret, []byte(body)), body); code != http.StatusAccepted {
		t.Fatalf("the new secret = %d, want 202", code)
	}
}

// A sync's secret does not verify another sync's webhook.
func TestWebhookSecretIsPerSync(t *testing.T) {
	f := newFixture(t, api.PlanPro)
	svc := f.service()
	f.host.source = pairs("A", "1")
	var syncs [2]api.SecretSyncResponse
	for i, scope := range []string{"production", "staging"} {
		c := f.serve(t, svc.Create, "POST", "/v1/secret-syncs", "",
			`{"source":"doppler:shop/prd","target":{"kind":"app","app":"shop","scope":"`+scope+`"},"token":"dp.st.good"}`)
		if c.status != 201 || json.Unmarshal([]byte(c.raw), &syncs[i]) != nil || syncs[i].Webhook == nil {
			t.Fatalf("create %s = %d %s", scope, c.status, c.raw)
		}
	}
	body := `{}`
	if code := f.deliver(t, syncs[1].Sync.ID, core.DopplerSignature(syncs[0].Webhook.Secret, []byte(body)), body); code != http.StatusUnauthorized {
		t.Fatalf("another sync's secret = %d, want 401", code)
	}
}
