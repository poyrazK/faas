package outreach_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/outreach"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

// authApp stands in for an owner's Auth app and keeps what it was sent.
type authApp struct {
	status  int
	answer  string
	paths   []string
	bodies  []string
	headers []string
}

func (a *authApp) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	a.paths, a.bodies, a.headers = append(a.paths, r.URL.Path), append(a.bodies, string(body)), append(a.headers, r.Header.Get("Authorization"))
	w.WriteHeader(a.status)
	_, _ = io.WriteString(w, a.answer)
}

type sendEnv struct {
	t      *testing.T
	ctx    context.Context
	pool   *pgxpool.Pool
	store  *state.PgStore
	acct   state.Account
	app    string
	auth   *authApp
	host   *passHost
	svc    *outreach.Service
	tenant string
	org    string
	ends   time.Time
}

func newSendEnv(t *testing.T) *sendEnv {
	t.Helper()
	e := &sendEnv{t: t, ctx: context.Background(), pool: pgtest.OpenMigrated(t), app: uuid.NewString(), org: uuid.NewString(),
		auth: &authApp{status: http.StatusOK, answer: `{"sent": 2}`}, ends: time.Now().UTC().Truncate(time.Minute).Add(48 * time.Hour)}
	if err := db.MigrateUp(e.ctx, e.pool); err != nil {
		t.Fatal(err)
	}
	e.store = state.NewPgStore(e.pool)
	var err error
	if e.acct, err = e.store.CreateAccount(e.ctx, "outreach-send@example.com", api.PlanPro); err != nil {
		t.Fatal(err)
	}
	e.exec(`INSERT INTO apps (id, account_id, slug, ram_mb) VALUES ($1, $2, 'send-auth', 128)`, e.app, e.acct.ID)
	if _, _, err := e.store.LinkAuthCustomers(e.ctx, e.acct.ID, e.app); err != nil {
		t.Fatal(err)
	}
	linked, err := e.store.ApplyAuthCustomerOrg(e.ctx, state.AuthCustomerOrgChange{AccountID: e.acct.ID, AppID: e.app, OrgID: e.org,
		Slug: "acme", TenantLimit: 100})
	if err != nil {
		t.Fatal(err)
	}
	e.tenant = linked.Tenant.ID
	server := httptest.NewServer(e.auth)
	t.Cleanup(server.Close)
	identity, err := agekey.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	e.host = &passHost{store: e.store, health: true, upgrade: true, origin: server.URL, identity: identity}
	e.svc = &outreach.Service{Host: e.host}
	e.saveKey("admin-key")
	if err := e.store.SaveCustomerOutreachSetting(e.ctx, e.acct.ID, state.CustomerOutreachSetting{Trigger: state.CustomerOutreachTrialEnding,
		Mode: state.CustomerOutreachAuto}, time.Now()); err != nil {
		t.Fatal(err)
	}
	e.trial(e.ends)
	return e
}

func (e *sendEnv) exec(sql string, args ...any) {
	e.t.Helper()
	if _, err := e.pool.Exec(e.ctx, sql, args...); err != nil {
		e.t.Fatal(err)
	}
}

func (e *sendEnv) saveKey(key string) {
	e.t.Helper()
	sealed, err := e.svc.SealKey(e.app, key)
	if err != nil {
		e.t.Fatal(err)
	}
	if err := e.store.SaveCustomerOutreachKey(e.ctx, e.acct.ID, e.app, sealed, time.Now()); err != nil {
		e.t.Fatal(err)
	}
}

func (e *sendEnv) trial(ends time.Time) {
	e.t.Helper()
	if _, err := e.store.PutPlatformTenantTrial(e.ctx, state.PlatformTenantTrial{TenantID: e.tenant, AccountID: e.acct.ID,
		StartsAt: time.Now().UTC().Truncate(time.Minute).Add(-24 * time.Hour), EndsAt: ends}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *sendEnv) draft(want int) {
	e.t.Helper()
	if n, err := e.svc.DraftAccount(e.ctx, e.acct, time.Now()); err != nil || n != want {
		e.t.Fatalf("created %d, %v; want %d", n, err, want)
	}
}

func (e *sendEnv) send(want int) {
	e.t.Helper()
	if n := e.svc.SendDue(e.ctx); n != want {
		e.t.Fatalf("sent %d, want %d", n, want)
	}
}

// last is the newest message, checked for its status and reason.
func (e *sendEnv) last(status, reason string) state.CustomerOutreachMessage {
	e.t.Helper()
	got, err := e.store.ListCustomerOutreachMessages(e.ctx, e.acct.ID, state.CustomerOutreachFilter{Limit: 1})
	if err != nil || len(got) != 1 || got[0].Status != status || got[0].Reason != reason {
		e.t.Fatalf("message = %+v, %v; want %s %q", got, err, status, reason)
	}
	return got[0]
}

// adr: 20261224150000 — §2, §5, §7: the message reaches the organization
// through the owner's Auth app, once, and its stop link stops the emails.
func TestSendAndStopPG(t *testing.T) {
	e := newSendEnv(t)
	e.draft(1)
	e.host.off = true
	e.send(0) // the capability is off
	e.host.off = false
	e.send(1)
	e.send(0)
	msg := e.last(state.CustomerOutreachStatusSent, "")
	if len(e.auth.paths) != 1 || e.auth.paths[0] != "/admin/v1/orgs/"+e.org+"/notify" || e.auth.headers[0] != "Bearer admin-key" {
		t.Fatalf("calls = %v %v", e.auth.paths, e.auth.headers)
	}
	var note struct {
		Title string `json:"title"`
		Body  string `json:"body"`
		Key   string `json:"idempotency_key"`
	}
	if err := json.Unmarshal([]byte(e.auth.bodies[0]), &note); err != nil {
		t.Fatal(err)
	}
	if note.Key != msg.ID || !strings.Contains(note.Title, e.ends.Format("January 2, 2006")) ||
		!strings.Contains(note.Body, "https://plans.example/"+e.tenant+"/168h0m0s") {
		t.Fatalf("message = %+v", note)
	}
	_, link, found := strings.Cut(note.Body, "To stop these emails: https://gregale.example")
	if !found {
		t.Fatalf("no stop link in %q", note.Body)
	}
	var kept bool
	if err := e.pool.QueryRow(e.ctx, `SELECT payload_sealed IS NOT NULL FROM customer_outreach_messages WHERE id = $1`, msg.ID).Scan(&kept); err != nil || kept {
		t.Fatalf("bytes kept = %v, %v", kept, err)
	}

	page := func(method, target string, form url.Values, status int, want string) {
		t.Helper()
		r := httptest.NewRequest(method, target, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		if method == http.MethodPost {
			e.svc.Stop(w, r)
		} else {
			e.svc.StopPage(w, r)
		}
		if w.Code != status || !strings.Contains(w.Body.String(), want) {
			t.Fatalf("%s %s = %d %s; want %d %q", method, target, w.Code, w.Body, status, want)
		}
	}
	stopped := func(want int) {
		t.Helper()
		if got, err := e.store.CustomerOutreachOptOuts(e.ctx, e.acct.ID, e.tenant); err != nil || len(got) != want {
			t.Fatalf("stops = %+v, %v; want %d", got, err, want)
		}
	}
	page(http.MethodGet, outreach.StopPath+"?t=nope", nil, http.StatusNotFound, "not valid")
	page(http.MethodPost, outreach.StopPath+"?t="+strings.Repeat("A", 43), nil, http.StatusNotFound, "not valid")
	page(http.MethodGet, link, nil, http.StatusOK, "Stop these emails?")
	stopped(0) // a mail scanner follows links
	token := strings.TrimPrefix(link, outreach.StopPath+"?t=")
	page(http.MethodPost, outreach.StopPath, url.Values{"t": {token}}, http.StatusOK, "These emails are stopped")
	stopped(1)
	page(http.MethodGet, link, nil, http.StatusOK, "These emails are stopped")
	if len(e.host.audits) != 1 || e.host.audits[0] != "platform_tenant.outreach_stopped" {
		t.Fatalf("audits = %v", e.host.audits)
	}
}

// adr: 20261224150000 — §3: a customer whose trial was extended meanwhile is
// not mailed.
func TestSendChecksTheCauseAgainPG(t *testing.T) {
	e := newSendEnv(t)
	e.draft(1)
	e.trial(e.ends.Add(30 * 24 * time.Hour))
	e.send(0)
	e.last(state.CustomerOutreachStatusCanceled, state.CustomerOutreachReasonCauseGone)
	if len(e.auth.paths) != 0 {
		t.Fatalf("calls = %v", e.auth.paths)
	}
}

// adr: 20261224150000 — §3: a draft about a health drop approved days later
// is sent while the score is still low, and not once it recovered.
func TestSendHealthDropWhileStillLowPG(t *testing.T) {
	for _, tc := range []struct {
		name   string
		score  int
		sent   int
		status string
		reason string
	}{
		{"still low", 60, 1, state.CustomerOutreachStatusSent, ""},
		{"recovered", 85, 0, state.CustomerOutreachStatusCanceled, state.CustomerOutreachReasonCauseGone},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newSendEnv(t)
			e.exec(`DELETE FROM platform_tenant_trials`)
			if err := e.store.SaveCustomerOutreachSetting(e.ctx, e.acct.ID, state.CustomerOutreachSetting{
				Trigger: state.CustomerOutreachHealthDrop, Mode: state.CustomerOutreachDraft}, time.Now()); err != nil {
				t.Fatal(err)
			}
			health := func(score int, at time.Time, drop *time.Time) {
				t.Helper()
				h := api.CustomerHealth{Score: score, Band: api.CustomerHealthHealthy}
				if err := e.store.SavePlatformTenantHealth(e.ctx, state.PlatformTenantHealth{AccountID: e.acct.ID, TenantID: e.tenant,
					Owner: h, Tenant: h, ComputedAt: at, DropEventDay: drop}); err != nil {
					t.Fatal(err)
				}
			}
			now := time.Now().UTC()
			dropped := now.AddDate(0, 0, -3)
			day := dropped.Truncate(24 * time.Hour)
			health(95, dropped.AddDate(0, 0, -1), nil)
			health(60, dropped, &day)
			if n, err := e.svc.DraftAccount(e.ctx, e.acct, dropped); err != nil || n != 1 {
				t.Fatalf("created %d, %v", n, err)
			}
			health(tc.score, now, nil)
			msg := e.last(state.CustomerOutreachStatusDraft, "")
			if _, err := e.store.ApproveCustomerOutreach(e.ctx, e.acct.ID, msg.ID, now); err != nil {
				t.Fatal(err)
			}
			e.send(tc.sent)
			e.last(tc.status, tc.reason)
		})
	}
}

// adr: 20261224150000 — §7: an attempt that may have reached somebody is
// repeated with the same bytes; a refused key fails at once and waits for a
// new one.
func TestSendRetriesAndRefusalsPG(t *testing.T) {
	e := newSendEnv(t)
	e.draft(1)
	e.auth.status = http.StatusBadGateway
	e.send(0)
	msg := e.last(state.CustomerOutreachStatusQueued, "")
	if msg.Attempts != 1 || msg.ContactedAt == nil {
		t.Fatalf("after a 502 = %+v; want one attempt that may have arrived", msg)
	}
	e.send(0)
	if len(e.auth.bodies) != 1 {
		t.Fatalf("%d calls before the wait is over", len(e.auth.bodies))
	}
	due := func() {
		e.exec(`UPDATE customer_outreach_messages SET next_attempt_at = now() - interval '1 second' WHERE finished_at IS NULL`)
	}
	due()
	e.auth.status = http.StatusUnauthorized
	e.send(0)
	e.last(state.CustomerOutreachStatusFailed, state.CustomerOutreachReasonKeyRefused)
	if len(e.auth.bodies) != 2 || e.auth.bodies[0] != e.auth.bodies[1] {
		t.Fatalf("bodies = %q", e.auth.bodies)
	}

	// Forget that the first attempt may have arrived: only the failure holds
	// the trigger back now.
	e.exec(`UPDATE customer_outreach_messages SET contacted_at = NULL`)
	e.draft(0)
	e.saveKey("new-key")
	e.draft(1)
	e.auth.status = http.StatusServiceUnavailable
	for range api.CustomerOutreachMaxAttempts {
		due()
		e.send(0)
	}
	e.last(state.CustomerOutreachStatusFailed, state.CustomerOutreachReasonRetryExhausted)
	if got := len(e.auth.bodies) - 2; got != api.CustomerOutreachMaxAttempts || e.auth.headers[2] != "Bearer new-key" {
		t.Fatalf("%d attempts with %q", got, e.auth.headers[2])
	}
}

// adr: 20261224150000 — §7: a message that failed because there was no key
// has no app yet, and still waits only until the owner saves one.
func TestSendWithoutKeyWaitsForOnePG(t *testing.T) {
	e := newSendEnv(t)
	e.draft(1)
	if removed, err := e.store.DeleteCustomerOutreachKey(e.ctx, e.acct.ID, e.app); err != nil || !removed {
		t.Fatalf("removed = %v, %v", removed, err)
	}
	e.send(0)
	e.last(state.CustomerOutreachStatusFailed, state.CustomerOutreachReasonNoKey)
	e.draft(0)
	e.saveKey("new-key")
	e.draft(1)
	e.send(1)
	e.last(state.CustomerOutreachStatusSent, "")
}

// An organization with nobody to mail is not counted as mailed.
func TestSendToNobodyPG(t *testing.T) {
	e := newSendEnv(t)
	e.draft(1)
	e.auth.answer = `{"sent": 0}`
	e.send(0)
	if msg := e.last(state.CustomerOutreachStatusFailed, state.CustomerOutreachReasonNoOrganization); msg.ContactedAt != nil {
		t.Fatalf("message = %+v", msg)
	}
}
