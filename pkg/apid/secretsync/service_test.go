// adr: 20261218082208
package secretsync_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/secretsync"
	"github.com/onebox-faas/faas/pkg/state"
)

type call struct {
	status int
	body   map[string]any
	raw    string
}

func (f *fixture) serve(t *testing.T, h func(http.ResponseWriter, *http.Request, state.Account), method, path, id, body string) call {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body)).WithContext(t.Context())
	if id != "" {
		req.SetPathValue("id", id)
	}
	rec := httptest.NewRecorder()
	h(rec, req, f.account)
	out := call{status: rec.Code, raw: rec.Body.String()}
	_ = json.Unmarshal(rec.Body.Bytes(), &out.body)
	return out
}

func (f *fixture) service() secretsync.Service {
	return secretsync.Service{Host: f.host, Runner: f.runner}
}

func createBody(token string, extra string) string {
	return `{"source":"doppler:shop/prd","target":{"kind":"app","app":"shop"},"token":"` + token + `"` + extra + `}`
}

func TestCreateChecksTheTokenAndAppliesTheFirstRun(t *testing.T) {
	f := newFixture(t, api.PlanPro)
	svc := f.service()
	f.host.source = pairs("A", "1", "B", "2")

	if c := f.serve(t, svc.Create, "POST", "/v1/secret-syncs", "", createBody("dp.pt.personal", "")); c.status != 400 || c.body["code"] != api.CodeSecretSyncTokenRefused {
		t.Fatalf("personal token = %d %s", c.status, c.raw)
	}
	if c := f.serve(t, svc.Create, "POST", "/v1/secret-syncs", "", createBody("dp.st.wrong", "")); c.status != 400 || c.body["code"] != api.CodeSecretSyncSourceUnreadable {
		t.Fatalf("refused token = %d %s", c.status, c.raw)
	}
	c := f.serve(t, svc.Create, "POST", "/v1/secret-syncs", "", createBody("dp.st.good", `,"dry_run":true`))
	if c.status != 200 || c.body["dry_run"] != true || len(f.host.secrets) != 0 {
		t.Fatalf("dry run = %d %s, secrets %v", c.status, c.raw, f.host.secrets)
	}
	if list, _ := f.host.mem.ListSecretSyncs(t.Context(), f.account.ID); len(list) != 0 {
		t.Fatalf("a dry run saved a sync: %+v", list)
	}

	c = f.serve(t, svc.Create, "POST", "/v1/secret-syncs", "", createBody("dp.st.good", ""))
	if c.status != 201 {
		t.Fatalf("create = %d %s", c.status, c.raw)
	}
	var resp api.SecretSyncResponse
	if err := json.Unmarshal([]byte(c.raw), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Sync == nil || resp.Sync.Status != state.SecretSyncActive || !reflect.DeepEqual(resp.Sync.Keys, []string{"A", "B"}) ||
		resp.Sync.Target.App != "shop" || resp.Plan == nil || !reflect.DeepEqual(resp.Plan.Create, []string{"A", "B"}) {
		t.Fatalf("create response = %s", c.raw)
	}
	if strings.Contains(c.raw, "dp.st.") {
		t.Fatal("the response carries the token")
	}
}

func TestCreateOnAPlanWithoutSyncsIsTheLimitError(t *testing.T) {
	f := newFixture(t, api.PlanFree)
	f.host.source = pairs("A", "1")
	c := f.serve(t, f.service().Create, "POST", "/v1/secret-syncs", "", createBody("dp.st.good", ""))
	if c.status != 403 || c.body["code"] != api.CodePlanLimitSecretSyncs || c.body["limit"] == nil {
		t.Fatalf("free plan create = %d %s", c.status, c.raw)
	}
}

func TestRunDetachAndDelete(t *testing.T) {
	f := newFixture(t, api.PlanPro)
	svc := f.service()
	sync := f.create(t, false)
	f.host.source = pairs("A", "1", "B", "2")

	if _, err := f.host.mem.ClaimSecretSync(t.Context(), f.account.ID, sync.ID, "other-apid", time.Now().UTC(), time.Minute); err != nil {
		t.Fatal(err)
	}
	if c := f.serve(t, svc.Run, "POST", "/run", sync.ID, ""); c.status != 409 || c.body["code"] != api.CodeSecretSyncRunInProgress {
		t.Fatalf("run while leased = %d %s", c.status, c.raw)
	}
	if err := f.host.mem.RecordSecretSyncRun(t.Context(), state.SecretSyncRun{SyncID: sync.ID, LeaseOwner: "other-apid", Status: state.SecretSyncActive,
		ChangedKeys: []string{}, At: time.Now().UTC(), NextRunAt: time.Now().UTC().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if c := f.serve(t, svc.Run, "POST", "/run", sync.ID, ""); c.status != 200 || f.host.secrets["B"] != "2" {
		t.Fatalf("run = %d %s", c.status, c.raw)
	}

	if c := f.serve(t, svc.Detach, "POST", "/detach", sync.ID, `{"key":"NOPE"}`); c.status != 404 || c.body["code"] != api.CodeSecretSyncKeyNotOwned {
		t.Fatalf("detach of a key not owned = %d %s", c.status, c.raw)
	}
	if c := f.serve(t, svc.Detach, "POST", "/detach", sync.ID, `{"key":"A"}`); c.status != 200 || !reflect.DeepEqual(f.owned(t, sync.ID), []string{"B"}) {
		t.Fatalf("detach = %d %s owned %v", c.status, c.raw, f.owned(t, sync.ID))
	}
	// A detached key is left alone even when the source drops it.
	f.host.source = pairs("B", "2")
	if c := f.serve(t, svc.Run, "POST", "/run", sync.ID, `{}`); c.status != 200 || f.host.secrets["A"] != "1" {
		t.Fatalf("run after detach = %d %s, secrets %v", c.status, c.raw, f.host.secrets)
	}

	if c := f.serve(t, svc.Delete, "DELETE", "/", sync.ID, ""); c.status != 204 || f.host.secrets["B"] != "2" {
		t.Fatalf("delete = %d, secrets %v", c.status, f.host.secrets)
	}
	if c := f.serve(t, svc.Get, "GET", "/", sync.ID, ""); c.status != 404 {
		t.Fatalf("get after delete = %d", c.status)
	}
}

func TestSetTokenReadsBeforeSavingAndReenables(t *testing.T) {
	f := newFixture(t, api.PlanPro)
	svc := f.service()
	sync := f.create(t, false)
	f.host.source = pairs("A", "1")
	if c := f.serve(t, svc.SetToken, "PUT", "/token", sync.ID, `{"token":"dp.st.wrong"}`); c.status != 400 {
		t.Fatalf("set a refused token = %d %s", c.status, c.raw)
	}
	if got := f.get(t, sync.ID); string(got.TokenSealed) != f.account.ID+"|dp.st.good" {
		t.Fatal("a refused token replaced the stored one")
	}
	if c := f.serve(t, svc.SetToken, "PUT", "/token", sync.ID, `{"token":"dp.st.good"}`); c.status != 200 {
		t.Fatalf("set token = %d %s", c.status, c.raw)
	}
}

// A 1Password source wants a service account token, has no webhook and
// runs on its schedule.
func TestCreateOnePasswordSync(t *testing.T) {
	f := newFixture(t, api.PlanPro)
	svc := f.service()
	f.host.source = pairs("STRIPE_KEY", "sk")
	body := func(token string) string {
		return `{"source":"op://Production/stripe","target":{"kind":"app","app":"shop"},"token":"` + token + `"}`
	}
	if c := f.serve(t, svc.Create, "POST", "/v1/secret-syncs", "", body("dp.st.good")); c.status != 400 || c.body["code"] != api.CodeSecretSyncTokenRefused {
		t.Fatalf("Doppler token on a 1Password source = %d %s", c.status, c.raw)
	}
	c := f.serve(t, svc.Create, "POST", "/v1/secret-syncs", "", body("ops_good"))
	if c.status != 201 {
		t.Fatalf("create = %d %s", c.status, c.raw)
	}
	var resp api.SecretSyncResponse
	if err := json.Unmarshal([]byte(c.raw), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Sync == nil || resp.Sync.Provider != state.SecretSyncProviderOnePasswd || resp.Webhook != nil || resp.Sync.WebhookConfigured ||
		!reflect.DeepEqual(resp.Sync.Keys, []string{"STRIPE_KEY"}) {
		t.Fatalf("create response = %s", c.raw)
	}
	if strings.Contains(c.raw, "ops_good") {
		t.Fatal("the response carries the token")
	}
	if c := f.serve(t, svc.RotateWebhook, "POST", "/webhook-secret", resp.Sync.ID, ""); c.status != 400 || c.body["code"] != api.CodeSecretSyncWebhookUnsupported {
		t.Fatalf("webhook on a 1Password sync = %d %s", c.status, c.raw)
	}
}

// adr: 20261223170000 — a sync saved for default just after the project's first
// production release started would write secrets no deployment reads.
func TestCreateDuringAReleaseStart(t *testing.T) {
	f := newFixture(t, api.PlanPro)
	f.host.source = pairs("A", "1")
	f.host.onRead = func() { f.host.scope = "production" }
	c := f.serve(t, f.service().Create, "POST", "/v1/secret-syncs", "", createBody("dp.st.good", ""))
	if c.status != http.StatusConflict || c.body["code"] != api.CodeConflict {
		t.Fatalf("create during a start = %d %s", c.status, c.raw)
	}
	if list, err := f.host.mem.ListSecretSyncs(t.Context(), f.account.ID); err != nil || len(list) != 0 || len(f.host.secrets) != 0 {
		t.Fatalf("left syncs %+v (%v), secrets %v", list, err, f.host.secrets)
	}
	if c := f.serve(t, f.service().Create, "POST", "/v1/secret-syncs", "", createBody("dp.st.good", "")); c.status != http.StatusCreated {
		t.Fatalf("create after the start = %d %s", c.status, c.raw)
	}
}

// A sync whose environment cannot be confirmed is removed, so a retry makes
// one sync, and a caller that hung up leaves none behind.
func TestCreateRemovesAnUnconfirmedSync(t *testing.T) {
	for _, tc := range []struct {
		name   string
		hangUp bool
		status int
	}{{"lookup failed", false, http.StatusServiceUnavailable}, {"caller hung up", true, http.StatusConflict}} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, api.PlanPro)
			f.host.source = pairs("A", "1")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			lookups := 0
			f.host.scopeErr = func(ctx context.Context) *api.Problem {
				if lookups++; lookups == 1 {
					return nil
				}
				if !tc.hangUp {
					return api.ErrCapacity("lookup failed")
				}
				cancel()
				f.host.scope = "production"
				if ctx.Err() != nil {
					return api.ErrCapacity("canceled")
				}
				return nil
			}
			req := httptest.NewRequest("POST", "/v1/secret-syncs", strings.NewReader(createBody("dp.st.good", ""))).WithContext(ctx)
			rec := httptest.NewRecorder()
			f.service().Create(rec, req, f.account)
			if rec.Code != tc.status {
				t.Fatalf("create = %d %s, want %d", rec.Code, rec.Body, tc.status)
			}
			if list, err := f.host.mem.ListSecretSyncs(t.Context(), f.account.ID); err != nil || len(list) != 0 {
				t.Fatalf("left syncs %+v (%v)", list, err)
			}
		})
	}
}
