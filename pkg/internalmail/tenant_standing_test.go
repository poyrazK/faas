package internalmail

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20261209094951

type standingFixture struct {
	*pgFixture
	tenant *Service
	ns     string
}

func newStandingFixture(t *testing.T, policy string) standingFixture {
	t.Helper()
	f := fixture(t)
	f.service.TenantsEnabled = func() bool { return true }
	f.service.TenantDomains = testTenantPolicy(f.resolver)
	f.service.OperationsEnabled = func() bool { return true }
	f.service.OperationsToken = operatorToken
	f.service.Policy = &PolicyValue{}
	if err := f.service.Policy.Apply(json.RawMessage(policy)); err != nil {
		t.Fatal(err)
	}
	ns := "t-0000000000000000000000000000000a"
	a, err := f.service.Tenant(t.Context(), ns)
	if err != nil {
		t.Fatal(err)
	}
	domain, err := a.RegisterDomain(t.Context(), "customer.test")
	if err != nil {
		t.Fatal(err)
	}
	f.resolver.publish(domain.Records)
	if _, err := a.VerifyDomain(t.Context(), domain.ID); err != nil {
		t.Fatal(err)
	}
	return standingFixture{pgFixture: f, tenant: a, ns: ns}
}

func (f standingFixture) send(t *testing.T, key string, to ...string) (MessageResponse, error) {
	t.Helper()
	return f.tenant.Submit(t.Context(), key, SendRequest{From: "orders@customer.test", To: to, Subject: "Order", Text: "Shipped"})
}

func (f standingFixture) deliverAll(t *testing.T) {
	t.Helper()
	f.delivery.Store(true)
	for range 50 {
		if !f.service.workerPass(t.Context(), 0, func(err error) { t.Fatal(err) }) {
			return
		}
	}
}

func (f standingFixture) bounce(t *testing.T, r Recipient) {
	t.Helper()
	report := Report{EventID: "bounce-" + r.ID, RecipientID: r.ID, Kind: "bounced", Code: "dsn_5.1.1"}
	if err := f.service.recordReport(t.Context(), report); err != nil {
		t.Fatal(err)
	}
}

func (f standingFixture) standing(t *testing.T) TenantStanding {
	t.Helper()
	st, err := f.store.standing(t.Context(), f.store.pool, f.ns)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func addresses(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("user%d@example.net", i)
	}
	return out
}

// Hard bounces past the warn level warn a tenant; past the pause level they
// pause it: new sends are refused and queued mail waits until an operator
// resumes the tenant at the revision they reviewed.
func TestPGTenantBouncesWarnThenPause(t *testing.T) {
	f := newStandingFixture(t, `{"abuse":{"min_recipients":10,"warn_bounce_bp":1000,"pause_bounce_bp":2000}}`)
	m, err := f.send(t, "batch", addresses(10)...)
	if err != nil {
		t.Fatal(err)
	}
	f.deliverAll(t)
	if st := f.standing(t); st.State != "ok" {
		t.Fatal("clean tenant not ok", st)
	}
	// A soft (4.x.x) bounce is not counted.
	soft := Report{EventID: "soft", RecipientID: m.Recipients[9].ID, Kind: "bounced", Code: "dsn_4.4.7"}
	if err := f.service.recordReport(t.Context(), soft); err != nil {
		t.Fatal(err)
	}
	if st := f.standing(t); st.State != "ok" {
		t.Fatal("soft bounce changed standing", st)
	}
	f.bounce(t, m.Recipients[0])
	if st := f.standing(t); st.State != api.CustomerEmailStandingWarned || st.Reason != "bounce_rate" || st.Bounces != 1 || st.Samples != 10 {
		t.Fatal("10% hard bounces not warned", st)
	}
	// A warned tenant still sends.
	if _, err := f.send(t, "warned", "late@example.net"); err != nil {
		t.Fatal("warned tenant refused", err)
	}
	f.deliverAll(t)
	f.bounce(t, m.Recipients[1])
	f.bounce(t, m.Recipients[2])
	st := f.standing(t)
	if st.State != api.CustomerEmailStandingPaused || st.Reason != "bounce_rate" {
		t.Fatal("27% hard bounces not paused", st)
	}
	if _, err := f.send(t, "paused", "more@example.net"); !errors.Is(err, ErrTenantPaused) {
		t.Fatal("paused tenant admitted a send", err)
	}
	// Further reports never lower a pause.
	f.bounce(t, m.Recipients[3])
	if got := f.standing(t); got.State != api.CustomerEmailStandingPaused {
		t.Fatal("pause lowered automatically", got)
	}

	// Mail queued before the pause waits.
	if _, err := f.store.pool.Exec(t.Context(), `DELETE FROM internal_mail_tenant_standing WHERE namespace=$1`, f.ns); err != nil {
		t.Fatal(err)
	}
	held, err := f.send(t, "queued", "queued@example.net")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.SuspendTenant(t.Context(), f.ns, auditInput()); err != nil {
		t.Fatal(err)
	}
	f.deliverAll(t)
	if got, _ := f.tenant.Store.Message(t.Context(), held.ID); got.Recipients[0].Status != "queued" {
		t.Fatal("suspended tenant's mail was delivered", got.Recipients[0].Status)
	}
	st = f.standing(t)
	if st.State != api.CustomerEmailStandingSuspended || st.Reason != "operator" {
		t.Fatal("kill switch not suspended", st)
	}
	stale := st.Revision + 1
	if _, err := f.service.ResumeTenant(t.Context(), f.ns, TenantResumeRequest{OperatorAuditInput: auditInput(), ExpectedRevision: &stale, ConfirmedReviewed: true}); !errors.Is(err, ErrStandingRevision) {
		t.Fatal("resume at a stale revision", err)
	}
	if _, err := f.service.ResumeTenant(t.Context(), f.ns, TenantResumeRequest{OperatorAuditInput: auditInput(), ExpectedRevision: &st.Revision}); !errors.Is(err, ErrInvalid) {
		t.Fatal("resume without confirmed review", err)
	}
	if _, err := f.service.ResumeTenant(t.Context(), f.ns, TenantResumeRequest{OperatorAuditInput: auditInput(), ExpectedRevision: &st.Revision, ConfirmedReviewed: true}); err != nil {
		t.Fatal(err)
	}
	f.deliverAll(t)
	if got, _ := f.tenant.Store.Message(t.Context(), held.ID); got.Recipients[0].Status == "queued" {
		t.Fatal("resumed tenant's mail still waits")
	}
}

// A new sender's daily cap starts at ramp.first_day and doubles on its next
// sending day, unless the tenant is warned.
func TestPGTenantRamp(t *testing.T) {
	f := newStandingFixture(t, `{"ramp":{"first_day":2},"abuse":{"min_recipients":1,"warn_bounce_bp":1000,"pause_bounce_bp":10000}}`)
	if _, err := f.send(t, "one", addresses(2)...); err != nil {
		t.Fatal(err)
	}
	if _, err := f.send(t, "two", "third@example.net"); !errors.Is(err, ErrRampLimit) {
		t.Fatal("send past the first-day cap", err)
	}
	yesterday := func() {
		t.Helper()
		// Move both the ramp day and today's sends to yesterday.
		if _, err := f.store.pool.Exec(t.Context(), `UPDATE internal_mail_tenant_ramp SET day=day-1 WHERE namespace=$1`, f.ns); err != nil {
			t.Fatal(err)
		}
		if _, err := f.store.pool.Exec(t.Context(), `UPDATE internal_mail_messages SET created_at=created_at-interval '1 day' WHERE namespace=$1`, f.ns); err != nil {
			t.Fatal(err)
		}
	}
	yesterday()
	usage := f.usage(t)
	if usage.DailyLimit != 4 {
		t.Fatal("projected day-2 cap", usage.DailyLimit)
	}
	m, err := f.send(t, "day2", addresses(4)...)
	if err != nil {
		t.Fatal("day-2 cap not doubled", err)
	}
	if _, err := f.send(t, "day2-over", "over@example.net"); !errors.Is(err, ErrRampLimit) {
		t.Fatal("send past the day-2 cap", err)
	}
	f.deliverAll(t)
	f.bounce(t, m.Recipients[0])
	if st := f.standing(t); st.State != api.CustomerEmailStandingWarned {
		t.Fatal("not warned", st)
	}
	yesterday()
	if usage := f.usage(t); usage.DailyLimit != 4 || usage.Standing.State != api.CustomerEmailStandingWarned {
		t.Fatal("warned tenant's cap grew", usage)
	}
	if _, err := f.send(t, "day3", addresses(4)...); err != nil {
		t.Fatal(err)
	}
	if _, err := f.send(t, "day3-over", "over@example.net"); !errors.Is(err, ErrRampLimit) {
		t.Fatal("warned tenant's cap doubled", err)
	}
}

func (f standingFixture) usage(t *testing.T) TenantUsage {
	t.Helper()
	f.service.TenantToken = tenantToken
	h, err := Handler(f.service, testToken)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, TenantPath+"/"+f.ns+"/usage", nil)
	req.Header.Set("Authorization", "Bearer "+tenantToken)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	var usage TenantUsage
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &usage) != nil {
		t.Fatal("usage", w.Code, w.Body.String())
	}
	return usage
}

// Operators list, read, suspend and resume tenants over the operations API;
// the tenant token cannot reach these routes.
func TestPGTenantStandingOperatorRoutes(t *testing.T) {
	f := newStandingFixture(t, `{}`)
	f.service.TenantToken = tenantToken
	h, err := Handler(f.service, testToken)
	if err != nil {
		t.Fatal(err)
	}
	call := func(token, method, path string, body any) (int, []byte) {
		var raw []byte
		if body != nil {
			raw, _ = json.Marshal(body)
		}
		req := httptest.NewRequest(method, path, bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+token)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code, w.Body.Bytes()
	}
	root := TenantStandingPath + "/" + f.ns
	if code, _ := call(tenantToken, http.MethodPost, root+"/suspend", auditInput()); code != http.StatusUnauthorized {
		t.Fatal("tenant token reached the kill switch", code)
	}
	if code, body := call(operatorToken, http.MethodPost, root+"/suspend", auditInput()); code != http.StatusOK {
		t.Fatal("suspend", code, string(body))
	}
	if _, err := f.send(t, "after", "one@example.net"); !errors.Is(err, ErrTenantPaused) {
		t.Fatal("suspended tenant admitted a send", err)
	}
	code, body := call(operatorToken, http.MethodGet, TenantStandingPath+"?limit=10", nil)
	var page OperatorPage[TenantStanding]
	if code != http.StatusOK || json.Unmarshal(body, &page) != nil || len(page.Items) != 1 || page.Items[0].Namespace != f.ns {
		t.Fatal("standings list", code, string(body))
	}
	code, body = call(operatorToken, http.MethodGet, root+"/standing", nil)
	var st TenantStanding
	if code != http.StatusOK || json.Unmarshal(body, &st) != nil || st.State != api.CustomerEmailStandingSuspended {
		t.Fatal("standing", code, string(body))
	}
	resume := TenantResumeRequest{OperatorAuditInput: auditInput(), ExpectedRevision: &st.Revision, ConfirmedReviewed: true}
	if code, body := call(operatorToken, http.MethodPost, root+"/resume", resume); code != http.StatusOK {
		t.Fatal("resume", code, string(body))
	}
	if code, _ := call(operatorToken, http.MethodGet, TenantStandingPath+"/not-a-tenant/standing", nil); code != http.StatusBadRequest {
		t.Fatal("invalid namespace", code)
	}
	if _, err := f.send(t, "resumed", "one@example.net"); err != nil {
		t.Fatal("resumed tenant refused", err)
	}
	// A resumed standing keeps its row in state ok, so revisions only rise:
	// a retried resume of the old revision cannot lift a later suspension,
	// and the list shows only blocked tenants.
	code, body = call(operatorToken, http.MethodGet, root+"/standing", nil)
	var resumed TenantStanding
	if code != http.StatusOK || json.Unmarshal(body, &resumed) != nil || resumed.State != "ok" || resumed.Revision <= st.Revision || resumed.Reason != "" {
		t.Fatal("resumed standing", code, string(body))
	}
	if code, body := call(operatorToken, http.MethodGet, TenantStandingPath+"?limit=10", nil); code != http.StatusOK || json.Unmarshal(body, &page) != nil || len(page.Items) != 0 {
		t.Fatal("ok standing listed", code, string(body))
	}
	if code, body := call(operatorToken, http.MethodPost, root+"/suspend", auditInput()); code != http.StatusOK {
		t.Fatal("second suspend", code, string(body))
	}
	stale := TenantResumeRequest{OperatorAuditInput: auditInput(), ExpectedRevision: &st.Revision, ConfirmedReviewed: true}
	if code, _ := call(operatorToken, http.MethodPost, root+"/resume", stale); code == http.StatusOK {
		t.Fatal("a resume of the old revision lifted a new suspension")
	}
	// An account abuse hold never replaces an operator suspension.
	store := f.service.Store.(*PGStore)
	if _, err := store.holdStanding(t.Context(), store.pool, f.ns, api.CustomerEmailStandingHeld, "account_abuse"); err != nil {
		t.Fatal(err)
	}
	if got, err := store.standing(t.Context(), store.pool, f.ns); err != nil || got.State != api.CustomerEmailStandingSuspended || got.Revision <= resumed.Revision {
		t.Fatal("suspension after hold", got, err)
	}
}

func TestCustomerEmailAbuseStanding(t *testing.T) {
	a := api.DefaultCustomerEmailPolicy().Abuse
	for _, tc := range []struct {
		samples, bounces, complaints int64
		state, reason                string
	}{
		{99, 50, 50, "", ""},
		{1000, 39, 0, "", ""},
		{1000, 40, 0, "warned", "bounce_rate"},
		{1000, 80, 0, "paused", "bounce_rate"},
		{10000, 0, 7, "", ""},
		{10000, 0, 8, "warned", "complaint_rate"},
		{10000, 0, 30, "paused", "complaint_rate"},
		{1000, 80, 3, "paused", "complaint_rate"},
	} {
		if state, reason := a.Standing(tc.samples, tc.bounces, tc.complaints); state != tc.state || reason != tc.reason {
			t.Errorf("%+v: got %s %s", tc, state, reason)
		}
	}
}

// apid holds a tenant for an account abuse signal, lists standings whose
// owner it has not told, and marks the revision it told them about.
func TestPGTenantHoldAndNotices(t *testing.T) {
	f := newStandingFixture(t, `{"abuse":{"min_recipients":2,"warn_bounce_bp":1000,"pause_bounce_bp":10000}}`)
	f.service.TenantToken = tenantToken
	h, err := Handler(f.service, testToken)
	if err != nil {
		t.Fatal(err)
	}
	call := func(method, path, body string) (int, []byte) {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+tenantToken)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code, w.Body.Bytes()
	}
	pending := func() []TenantStanding {
		t.Helper()
		code, body := call(http.MethodGet, TenantStandingsPath, "")
		var out struct{ Items []TenantStanding }
		if code != http.StatusOK || json.Unmarshal(body, &out) != nil {
			t.Fatal("standings", code, string(body))
		}
		return out.Items
	}
	m, err := f.send(t, "batch", addresses(2)...)
	if err != nil {
		t.Fatal(err)
	}
	f.deliverAll(t)
	f.bounce(t, m.Recipients[0])
	items := pending()
	if len(items) != 1 || items[0].Namespace != f.ns || items[0].State != api.CustomerEmailStandingWarned {
		t.Fatal("warned tenant not pending notice", items)
	}
	root := TenantPath + "/" + f.ns
	if code, _ := call(http.MethodPost, root+"/standing/notified", `{"revision":9}`); code != http.StatusConflict {
		t.Fatal("stale revision marked", code)
	}
	if code, body := call(http.MethodPost, root+"/standing/notified", fmt.Sprintf(`{"revision":%d}`, items[0].Revision)); code != http.StatusOK {
		t.Fatal("mark notified", code, string(body))
	}
	if items := pending(); len(items) != 0 {
		t.Fatal("notified standing still pending", items)
	}

	code, body := call(http.MethodPost, root+"/hold", `{}`)
	var st TenantStanding
	if code != http.StatusOK || json.Unmarshal(body, &st) != nil || st.State != api.CustomerEmailStandingHeld || st.Reason != "account_abuse" {
		t.Fatal("hold", code, string(body))
	}
	if _, err := f.send(t, "held", "one@example.net"); !errors.Is(err, ErrTenantPaused) {
		t.Fatal("held tenant admitted a send", err)
	}
	if items := pending(); len(items) != 0 {
		t.Fatal("apid's own hold listed for a notice", items)
	}
	// Holding again is a no-op; an operator suspension is not downgraded.
	if _, body := call(http.MethodPost, root+"/hold", `{}`); !strings.Contains(string(body), `"revision":`+fmt.Sprint(st.Revision)) {
		t.Fatal("repeat hold changed the revision", string(body))
	}
	if _, err := f.service.SuspendTenant(t.Context(), f.ns, auditInput()); err != nil {
		t.Fatal(err)
	}
	if _, body := call(http.MethodPost, root+"/hold", `{}`); !strings.Contains(string(body), `"state":"suspended"`) {
		t.Fatal("hold replaced a suspension", string(body))
	}
}
