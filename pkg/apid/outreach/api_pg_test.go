package outreach_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/customers"
	"github.com/onebox-faas/faas/pkg/state"
)

// overviewHost is passHost for the Customer 360 view.
type overviewHost struct {
	customers.Host // not called
	h              *passHost
}

func (o overviewHost) Store() state.Store { return o.h.Store() }
func (o overviewHost) TenantsAllowed(w http.ResponseWriter, acct state.Account) bool {
	return o.h.TenantsAllowed(w, acct)
}
func (o overviewHost) TenantByPath(w http.ResponseWriter, r *http.Request, acct state.Account) (state.PlatformTenant, bool) {
	return o.h.TenantByPath(w, r, acct)
}
func (o overviewHost) AppCosts(context.Context, state.Account, time.Time, time.Time) (customers.AppCosts, error) {
	return customers.AppCosts{}, nil
}
func (o overviewHost) FlagsEnabled(*http.Request, state.Account) bool          { return false }
func (o overviewHost) HealthEnabled(*http.Request, state.Account) bool         { return false }
func (o overviewHost) UpgradeSignalsEnabled(*http.Request, state.Account) bool { return false }
func (o overviewHost) OutreachEnabled(*http.Request, state.Account) bool       { return !o.h.off }

// call serves one request the way apidserver routes it.
func (e *sendEnv) call(method, path, body string, status int, out any) string {
	e.t.Helper()
	const base = "/v1/account/customer-outreach"
	overview := customers.Service{Host: overviewHost{h: e.host}}
	mux := http.NewServeMux()
	for pattern, handler := range map[string]func(http.ResponseWriter, *http.Request, state.Account){
		"GET " + base:                                            e.svc.Get,
		"PUT " + base + "/triggers/{trigger}":                    e.svc.PutTrigger,
		"PUT " + base + "/keys/{app}":                            e.svc.PutKey,
		"DELETE " + base + "/keys/{app}":                         e.svc.DeleteKey,
		"GET " + base + "/messages":                              e.svc.ListMessages,
		"GET " + base + "/messages/{message_id}":                 e.svc.GetMessage,
		"POST " + base + "/messages/{message_id}/approve":        e.svc.Approve,
		"POST " + base + "/messages/{message_id}/dismiss":        e.svc.Dismiss,
		"PUT /v1/account/platform-tenants/{id}/outreach-stop":    e.svc.PutStop,
		"DELETE /v1/account/platform-tenants/{id}/outreach-stop": e.svc.DeleteStop,
		"GET /v1/account/customers/{id}":                         overview.Get,
	} {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) { handler(w, r, e.acct) })
	}
	if !strings.HasPrefix(path, "/v1/") {
		path = base + path
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
	if w.Code != status {
		e.t.Fatalf("%s %s = %d %s, want %d", method, path, w.Code, w.Body, status)
	}
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			e.t.Fatal(err)
		}
	}
	return w.Body.String()
}

// adr: 20261224150000 — §3, §6: the owner sets each trigger and its text; a
// text that could not be sent is refused.
func TestOutreachSettingsAPIPG(t *testing.T) {
	e := newSendEnv(t)
	e.host.health = false
	var got api.CustomerOutreachResponse
	e.call("GET", "", "", http.StatusOK, &got)
	var names, modes []string
	for _, trigger := range got.Triggers {
		names, modes = append(names, trigger.Trigger), append(modes, trigger.Mode)
	}
	if !slices.Equal(names, state.CustomerOutreachTriggers) || !slices.Equal(modes, []string{"auto", "off", "off", "off"}) {
		t.Fatalf("triggers = %v %v", names, modes)
	}
	if first := got.Triggers[0]; !first.Available || first.DefaultTitle == "" || first.DefaultBody == "" || !slices.Contains(first.Variables, "date") || first.UpdatedAt == nil {
		t.Fatalf("trial_ending = %+v", first)
	}
	if last := got.Triggers[3]; last.Available || last.UpdatedAt != nil {
		t.Fatalf("health_drop without its capability = %+v", last)
	}

	var saved api.CustomerOutreachTrigger
	e.call("PUT", "/triggers/upgrade", `{"title":"Need more, {{customer}}?"}`, http.StatusOK, &saved)
	if saved.Mode != "draft" || saved.Title != "Need more, {{customer}}?" || saved.Body != "" {
		t.Fatalf("on without a mode = %+v", saved)
	}
	e.call("GET", "", "", http.StatusOK, &got)
	if got.Triggers[2].Mode != "draft" || got.Triggers[2].Title != saved.Title {
		t.Fatalf("stored = %+v", got.Triggers[2])
	}
	e.call("PUT", "/triggers/upgrade", `{"mode":"always"}`, http.StatusBadRequest, nil)
	e.call("PUT", "/triggers/upgrade", `{"body":"Ends {{date}}"}`, http.StatusBadRequest, nil)
	e.call("PUT", "/triggers/birthday", `{"mode":"auto"}`, http.StatusNotFound, nil)
}

// adr: 20261224150000 — §2: a key is stored for a linked Auth app only and
// never read back.
func TestOutreachKeyAPIPG(t *testing.T) {
	e := newSendEnv(t)
	e.exec(`INSERT INTO apps (id, account_id, slug, ram_mb) VALUES ($1, $2, 'not-linked', 128)`, uuid.NewString(), e.acct.ID)
	e.call("PUT", "/keys/not-linked", `{"key":"k"}`, http.StatusConflict, nil)
	e.call("PUT", "/keys/nothing", `{"key":"k"}`, http.StatusNotFound, nil)
	for _, bad := range []string{"", "two words", strings.Repeat("k", api.CustomerOutreachMaxKeyBytes+1)} {
		e.call("PUT", "/keys/send-auth", `{"key":"`+bad+`"}`, http.StatusBadRequest, nil)
	}
	e.call("PUT", "/keys/send-auth", `{"key":"from-the-api\n"}`, http.StatusNoContent, nil)
	var got api.CustomerOutreachResponse
	if body := e.call("GET", "", "", http.StatusOK, &got); len(got.Keys) != 1 || got.Keys[0].App != "send-auth" || strings.Contains(body, "from-the-api") {
		t.Fatalf("keys = %s", body)
	}
	e.draft(1)
	e.send(1)
	if e.auth.headers[0] != "Bearer from-the-api" {
		t.Fatalf("sent with %q", e.auth.headers[0])
	}
	e.call("DELETE", "/keys/send-auth", "", http.StatusNoContent, nil)
	e.call("DELETE", "/keys/send-auth", "", http.StatusNotFound, nil)
}

// adr: 20261224150000 — §3, §5: the owner reads a draft before it is sent,
// approves it once, and can stop a customer's emails and allow them again.
func TestOutreachMessagesAPIPG(t *testing.T) {
	e := newSendEnv(t)
	e.call("PUT", "/triggers/trial_ending", `{"mode":"draft"}`, http.StatusOK, nil)
	e.draft(1)
	var list api.CustomerOutreachMessageList
	e.call("GET", "/messages?status=draft&tenant_id="+e.tenant, "", http.StatusOK, &list)
	if len(list.Messages) != 1 || list.Messages[0].Customer == "" || list.NextBefore != "" {
		t.Fatalf("drafts = %+v", list)
	}
	id := "/messages/" + list.Messages[0].ID
	var detail api.CustomerOutreachMessageDetail
	body := e.call("GET", id, "", http.StatusOK, &detail)
	if detail.Preview == nil || detail.Blocked != "" || !strings.Contains(detail.Preview.Title, e.ends.Format("January 2, 2006")) ||
		!strings.Contains(detail.Preview.Body, "[link to the customer's plan page]") || !strings.Contains(detail.Preview.Body, "[stop link]") ||
		strings.Contains(body, "plans.example") {
		t.Fatalf("draft = %s", body)
	}
	other := e.acct
	e.acct.ID = uuid.NewString()
	e.call("GET", id, "", http.StatusNotFound, nil)
	e.call("POST", id+"/approve", "", http.StatusNotFound, nil)
	e.acct = other
	e.call("GET", "/messages/nope", "", http.StatusNotFound, nil)

	e.trial(e.ends.Add(30 * 24 * time.Hour))
	detail = api.CustomerOutreachMessageDetail{}
	if e.call("GET", id, "", http.StatusOK, &detail); detail.Preview != nil || detail.Blocked != state.CustomerOutreachReasonCauseGone {
		t.Fatalf("after the trial was extended = %+v", detail)
	}
	e.trial(e.ends)
	var approved api.CustomerOutreachMessage
	if e.call("POST", id+"/approve", "", http.StatusOK, &approved); approved.Status != state.CustomerOutreachStatusQueued || approved.Customer == "" {
		t.Fatalf("approved = %+v", approved)
	}
	e.call("POST", id+"/approve", "", http.StatusConflict, nil)
	e.call("POST", id+"/dismiss", "", http.StatusConflict, nil)
	e.send(1)
	detail = api.CustomerOutreachMessageDetail{}
	if e.call("GET", id, "", http.StatusOK, &detail); detail.Preview != nil || detail.Status != state.CustomerOutreachStatusSent {
		t.Fatalf("sent = %+v", detail)
	}

	overview := func() *api.Customer360Outreach {
		t.Helper()
		var out api.Customer360Response
		e.call("GET", "/v1/account/customers/"+e.tenant, "", http.StatusOK, &out)
		return out.Outreach
	}
	stop := "/v1/account/platform-tenants/" + e.tenant + "/outreach-stop"
	if o := overview(); o == nil || o.Blocked != "" || o.StoppedBy != "" || len(o.Messages) != 1 || o.Messages[0].ID != approved.ID {
		t.Fatalf("overview = %+v", o)
	}
	e.call("PUT", stop, "", http.StatusNoContent, nil)
	if o := overview(); o.StoppedBy != state.CustomerOutreachStopOwner || o.StoppedAt == nil {
		t.Fatalf("stopped overview = %+v", o)
	}
	e.call("DELETE", stop, "", http.StatusNoContent, nil)
	e.call("DELETE", "/keys/send-auth", "", http.StatusNoContent, nil)
	if o := overview(); o.StoppedBy != "" || o.Blocked != state.CustomerOutreachReasonNoKey {
		t.Fatalf("overview without a key = %+v", o)
	}
	e.host.off = true
	if o := overview(); o != nil {
		t.Fatalf("overview with the capability off = %+v", o)
	}
	want := []string{"customer_outreach.trigger_saved", "customer_outreach.approved", "platform_tenant.outreach_stopped", "platform_tenant.outreach_allowed", "customer_outreach.key_deleted"}
	if !slices.Equal(e.host.audits, want) {
		t.Fatalf("audits = %v", e.host.audits)
	}
}

// The list pages newest first and refuses filters it does not know.
func TestOutreachMessagePagesPG(t *testing.T) {
	e := newSendEnv(t)
	for i := range 3 {
		e.exec(`INSERT INTO customer_outreach_messages (account_id, tenant_id, trigger, status, created_at, expires_at, next_attempt_at, finished_at)
			VALUES ($1, $2, 'upgrade', 'dismissed', now() - $3 * interval '1 hour', now() + interval '1 day', now(), now())`, e.acct.ID, e.tenant, i)
	}
	var first, second api.CustomerOutreachMessageList
	e.call("GET", "/messages?limit=2", "", http.StatusOK, &first)
	if len(first.Messages) != 2 || first.NextBefore != first.Messages[1].ID {
		t.Fatalf("first page = %+v", first)
	}
	e.call("GET", "/messages?limit=2&before="+first.NextBefore, "", http.StatusOK, &second)
	if len(second.Messages) != 1 || second.NextBefore != "" || !second.Messages[0].CreatedAt.Before(first.Messages[1].CreatedAt) {
		t.Fatalf("second page = %+v", second)
	}
	for _, bad := range []string{"limit=0", "limit=201", "status=open", "tenant_id=acme", "before=nope"} {
		e.call("GET", "/messages?"+bad, "", http.StatusBadRequest, nil)
	}
}
