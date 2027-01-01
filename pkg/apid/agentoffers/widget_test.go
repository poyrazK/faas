package agentoffers_test

// adr: 20261231165000: only the seller's sites show the widget and get links
// back; its session and the full page's never stand in for each other; and a
// visitor who has not signed in reaches its own conversation only.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agentoffers"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const (
	shopSite  = "https://shop.example"
	widgetID  = "wgt_aaaaaaaaaaaaaaaaaaaaaaaa"
	widgetURL = agentoffers.PagePath + "/widget"
)

func (s fakeStore) Widget(context.Context, string) (agentstore.Widget, error) {
	if s.f.widget == nil {
		return agentstore.Widget{}, agentstore.ErrWidgetNotFound
	}
	return *s.f.widget, nil
}

func (s fakeStore) WidgetByKey(ctx context.Context, key string) (agentstore.Widget, error) {
	if key != widgetID {
		return agentstore.Widget{}, agentstore.ErrWidgetNotFound
	}
	return s.Widget(ctx, "")
}

func (s fakeStore) PutWidget(_ context.Context, w agentstore.Widget) (agentstore.Widget, error) {
	s.f.widget = &w
	return w, nil
}

func (s fakeStore) CloseWidget(context.Context, string) error {
	s.f.widget = nil
	return nil
}

func (s fakeStore) VisitorAgents(context.Context, string, string) ([]string, error) {
	return []string{"triage"}, nil
}

func (s fakeStore) StartVisitorSession(_ context.Context, v agentstore.VisitorSession) (agentstore.PageSession, error) {
	s.f.visited = v
	return agentstore.PageSession{ID: "v1", AccountID: "seller", TenantID: "visitors", Site: v.Site, Visitor: true, VisitorMessages: 2, Scopes: v.Scopes}, nil
}

func widgetFake() *fake {
	f := publicFake()
	f.widget = &agentstore.Widget{AccountID: "seller", Key: widgetID, Sites: []string{shopSite, "https://www.shop.example"}, VisitorMessages: 2, VisitorMessagesPerDay: 100}
	return f
}

func TestPutWidget(t *testing.T) {
	for name, tc := range map[string]struct {
		body, want string
		f          *fake
	}{
		"open":              {`{"sites":["https://Shop.example/"]}`, `"sites":["https://shop.example"],"visitor_messages":0,"visitor_messages_per_day":100,"script":"\u003cscript src=\"https://api.example/v1/customer-agents/widget.js\" data-widget=\"wgt_`, publicFake()},
		"default port":      {`{"sites":["https://shop.example:443","https://shop.example"]}`, `"sites":["https://shop.example"]`, publicFake()},
		"development":       {`{"sites":["http://localhost:3000"]}`, `"sites":["http://localhost:3000"]`, publicFake()},
		"no public page":    {`{"sites":["https://shop.example"]}`, api.AgentWarningWidgetNoSignIn, &fake{}},
		"no sites":          {`{}`, "sites must name", publicFake()},
		"plain http":        {`{"sites":["http://shop.example"]}`, "not a site", publicFake()},
		"wildcard":          {`{"sites":["https://*.shop.example"]}`, "not a site", publicFake()},
		"any site":          {`{"sites":["https:"]}`, "not a site", publicFake()},
		"another directive": {`{"sites":["https://shop.example; script-src *"]}`, "not a site", publicFake()},
		"path":              {`{"sites":["https://shop.example/a"]}`, "not a site", publicFake()},
		"visitors":          {`{"sites":["https://shop.example"],"visitor_messages":2}`, `"visitor_messages":2`, publicFake()},
		"visitors closed":   {`{"sites":["https://shop.example"],"visitor_messages":2}`, api.CodeAgentWidgetVisitors, &fake{}},
		"too many messages": {`{"sites":["https://shop.example"],"visitor_messages":4}`, "visitor_messages must be", publicFake()},
		"too many a day":    {`{"sites":["https://shop.example"],"visitor_messages_per_day":1001}`, "visitor_messages_per_day", publicFake()},
	} {
		t.Run(name, func(t *testing.T) {
			if rec := call(publicService(tc.f).PutWidget, "/", tc.body); !strings.Contains(rec.Body.String(), tc.want) {
				t.Fatalf("got %d %s, want %q", rec.Code, rec.Body, tc.want)
			}
		})
	}
	// Another sign-up plan moves the visitors to its agents.
	f := widgetFake()
	call(publicService(f).PutSellerPage, "/", `{"public":{"slug":"acme","signup_plan_id":"`+signupPlan+`"}}`)
	if f.created != "Website visitors" || f.widget.VisitorTenantID != "new-tenant" {
		t.Fatalf("created %q, widget %+v", f.created, f.widget)
	}
}

func TestVisitorsTenantRefusals(t *testing.T) {
	quota := fmt.Errorf("create: %w", &state.PlatformTenantQuotaError{Limit: 250, Observed: 250})
	page := `{"public":{"slug":"acme","signup_plan_id":"` + signupPlan + `"}}`
	f := widgetFake()
	f.createErr = quota
	for what, rec := range map[string]*httptest.ResponseRecorder{
		"widget": call(publicService(f).PutWidget, "/", `{"sites":["https://shop.example"],"visitor_messages":2}`),
		"page":   call(publicService(f).PutSellerPage, "/", page),
	} {
		if body := rec.Body.String(); rec.Code != http.StatusForbidden || !strings.Contains(body, "platform_tenant_quota") || !strings.Contains(body, `"limit":250`) {
			t.Errorf("%s without room for the tenant = %d %s", what, rec.Code, body)
		}
	}
	// Visitors the seller suspended do not keep it from saving its page, and
	// nobody is told they may write.
	f = widgetFake()
	f.widget.VisitorTenantID, f.widget.VisitorsSuspended = "new-tenant", true
	s := publicService(f)
	if rec := call(s.PutSellerPage, "/", page); rec.Code != http.StatusOK || !f.widget.VisitorsSuspended {
		t.Errorf("page = %d %s, widget %+v", rec.Code, rec.Body, f.widget)
	}
	if rec := call(s.GetWidget, "/", ""); !strings.Contains(rec.Body.String(), api.AgentWarningVisitorsSuspended) {
		t.Errorf("widget = %d %s", rec.Code, rec.Body)
	}
	if rec := stranger(s.WidgetView, http.MethodGet, widgetURL+"/public?key="+widgetID, ""); !strings.Contains(rec.Body.String(), `"visitor_messages":0`) {
		t.Errorf("the site shows %d %s", rec.Code, rec.Body)
	}
}

func TestWidgetFrameIsForTheSellersSites(t *testing.T) {
	f := widgetFake()
	s := publicService(f)
	rec := stranger(s.Widget, http.MethodGet, widgetURL+"?key="+widgetID, "")
	csp := rec.Header().Get("Content-Security-Policy")
	if rec.Code != http.StatusOK || !strings.Contains(csp, "frame-ancestors "+shopSite+" https://www.shop.example;") || rec.Header().Get("X-Frame-Options") != "" ||
		!strings.Contains(rec.Body.String(), `<html lang="en" data-widget>`) {
		t.Fatalf("frame = %d %v", rec.Code, rec.Header())
	}
	if rec := stranger(s.Page, http.MethodGet, agentoffers.PagePath, ""); !strings.Contains(rec.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") ||
		rec.Header().Get("X-Frame-Options") != "DENY" || strings.Contains(rec.Body.String(), "data-widget") {
		t.Fatalf("the full page can be framed: %v", rec.Header())
	}
	for name, get := range map[string]func() *httptest.ResponseRecorder{
		"no key": func() *httptest.ResponseRecorder { return stranger(s.Widget, http.MethodGet, widgetURL, "") },
		"bad key": func() *httptest.ResponseRecorder {
			return stranger(s.Widget, http.MethodGet, widgetURL+"?key=wgt_x", "")
		},
		"off": func() *httptest.ResponseRecorder {
			f.off = true
			defer func() { f.off = false }()
			return stranger(s.Widget, http.MethodGet, widgetURL+"?key="+widgetID, "")
		},
		"closed": func() *httptest.ResponseRecorder {
			f.widget = nil
			return stranger(s.Widget, http.MethodGet, widgetURL+"?key="+widgetID, "")
		},
	} {
		if rec := get(); rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "<html") {
			t.Errorf("%s = %d %s", name, rec.Code, rec.Body)
		}
	}
}

func TestWidgetSignupComesBackToTheSite(t *testing.T) {
	f := widgetFake()
	s := publicService(f)
	ask := func(page string) *httptest.ResponseRecorder {
		return stranger(s.WidgetSignup, http.MethodPost, widgetURL+"/signup", `{"key":"`+widgetID+`","email":"ada@example.com","page_url":"`+page+`"}`)
	}
	if rec := ask(shopSite + "/help/a%20b?next=https://evil.example#x"); rec.Code != http.StatusAccepted || len(f.mail) != 1 ||
		!strings.Contains(f.mail[0].Text, shopSite+"/help/a%20b#gregale-agents="+f.signup.Secret+"\n") {
		t.Fatalf("= %d %s, mail %+v", rec.Code, rec.Body, f.mail)
	}
	for _, page := range []string{"https://evil.example/", "https://shop.example.evil.example/", "https://user@shop.example/", "http://shop.example/", "javascript:alert(1)", ""} {
		if rec := ask(page); rec.Code != http.StatusForbidden && rec.Code != http.StatusTooManyRequests || len(f.mail) != 1 {
			t.Errorf("%q = %d %s, %d emails", page, rec.Code, rec.Body, len(f.mail))
		}
	}
}

func TestWidgetSessionIsNotACookie(t *testing.T) {
	f := widgetFake()
	f.pending = agentstore.PendingSignup{AccountID: "seller", Email: "ada@example.com", TenantID: "old-tenant"}
	f.signup.Secret = strings.Repeat("A", 43)
	s := publicService(f)
	open := func(site, who string) *httptest.ResponseRecorder {
		return stranger(s.OpenWidget, http.MethodPost, widgetURL+"/session", `{"key":"`+widgetID+`","site":"`+site+`",`+who+`}`)
	}
	signup := `"signup":"` + f.signup.Secret + `"`
	if rec := open("https://evil.example", signup); rec.Code != http.StatusForbidden || f.used.TenantID != "" {
		t.Fatalf("another site = %d, used %+v", rec.Code, f.used)
	}
	rec := open(shopSite, signup)
	if f.used.Site != shopSite {
		t.Fatalf("used %+v", f.used)
	}
	var session api.AgentPageSession
	if err := json.Unmarshal(rec.Body.Bytes(), &session); err != nil || rec.Code != http.StatusCreated || len(rec.Result().Cookies()) != 0 || session.Token != f.used.Secret {
		t.Fatalf("session = %d %s, %v", rec.Code, rec.Body, err)
	}
	rec = open(shopSite, `"visitor":true`)
	if err := json.Unmarshal(rec.Body.Bytes(), &session); err != nil || !session.Visitor || session.CustomerName != "" || len(f.visited.Scopes) != 2 || len(rec.Result().Cookies()) != 0 {
		t.Fatalf("visitor = %d %s, %v", rec.Code, rec.Body, err)
	}

	// Neither kind of session works in the other's place.
	secret := strings.Repeat("A", 43)
	try := func(with func(func(http.ResponseWriter, *http.Request, state.Account)) http.HandlerFunc, header, value, site string) int {
		f.session = agentstore.PageSession{ID: "s", AccountID: "seller", TenantID: "t", Site: site}
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set(header, value)
		rec := httptest.NewRecorder()
		with(func(w http.ResponseWriter, _ *http.Request, _ state.Account) { w.WriteHeader(http.StatusOK) })(rec, req)
		return rec.Code
	}
	cookie := "__Host-gregale_agents=" + secret
	for name, tc := range map[string]struct{ got, want int }{
		"widget":                 {try(s.WithWidgetSession, "X-Gregale-Widget", secret, shopSite), http.StatusOK},
		"page":                   {try(s.WithPageSession, "Cookie", cookie, ""), http.StatusOK},
		"widget session, cookie": {try(s.WithPageSession, "Cookie", cookie, shopSite), http.StatusUnauthorized},
		"page session, header":   {try(s.WithWidgetSession, "X-Gregale-Widget", secret, ""), http.StatusUnauthorized},
		"the page's cookie":      {try(s.WithWidgetSession, "Cookie", cookie, shopSite), http.StatusUnauthorized},
		"not a secret":           {try(s.WithWidgetSession, "X-Gregale-Widget", "x", shopSite), http.StatusUnauthorized},
	} {
		if tc.got != tc.want {
			t.Errorf("%s = %d, want %d", name, tc.got, tc.want)
		}
	}
}

func TestWidgetLeavesOutWhatNeedsTheFullPage(t *testing.T) {
	f := widgetFake()
	s := publicService(f)
	do := func(session agentstore.PageSession, method, path string) *httptest.ResponseRecorder {
		f.session = session
		body := `{"message":"hi"}`
		if strings.HasSuffix(path, "/runs") {
			body = `{"inputs":{}}`
		}
		req := httptest.NewRequest(method, widgetURL+"/self"+path, strings.NewReader(body))
		req.Header.Set("X-Gregale-Widget", strings.Repeat("A", 43))
		rec := httptest.NewRecorder()
		s.WithWidgetSession(s.WidgetCall)(rec, req)
		return rec
	}
	customer := agentstore.PageSession{ID: "s", AccountID: "seller", TenantID: "tenant", Site: shopSite, Scopes: []string{api.ScopePlatformTenantAgentsRead,
		api.ScopePlatformTenantAgentsRun, api.ScopePlatformTenantAgentsApprove, api.ScopePlatformTenantAgentKeysManage, api.ScopePlatformTenantAgentsConnect}}
	const id = "00000000-0000-0000-0000-00000000000a"
	for _, out := range []string{"POST /agent-runs/" + id + "/approvals/" + id, "POST /agent-runs/" + id + "/dispute", "POST /payment", "GET /agent-schedules",
		"POST /agents/triage/schedules", "GET /agent-model-keys", "GET /agent-webhook", "PUT /agent-email", "POST /agent-connections/github", "GET /agent-usage"} {
		method, path, _ := strings.Cut(out, " ")
		if rec := do(customer, method, path); rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("the widget may %s: %d %s", out, rec.Code, rec.Body)
		}
	}
	if rec := do(customer, http.MethodGet, "/agents"); rec.Code != http.StatusOK {
		t.Errorf("agents = %d %s", rec.Code, rec.Body)
	}
	visitor := agentstore.PageSession{ID: "v", AccountID: "seller", TenantID: "visitors", Site: shopSite, Visitor: true, VisitorMessages: 2, ConversationID: id,
		Scopes: []string{api.ScopePlatformTenantAgentsRead, api.ScopePlatformTenantAgentsRun}}
	// Visitors share a tenant, so everything that lists or names another's is out.
	const others = "00000000-0000-0000-0000-00000000000b"
	f.conv.ID = others
	for _, out := range []string{"GET /agents", "GET /agent-runs", "GET /agent-conversations", "POST /agents/triage/runs", "GET /agent-runs/" + others, "GET /agent-runs/" + others + "/outputs",
		"POST /agents/triage/files", "DELETE /agent-conversations/" + id, "GET /agent-conversations/" + others, "GET /agent-conversations/" + others + "/messages",
		"POST /agent-conversations/" + others + "/messages", "POST /agent-conversations/" + others + "/stop"} {
		method, path, _ := strings.Cut(out, " ")
		if rec := do(visitor, method, path); rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("a visitor may %s: %d %s", out, rec.Code, rec.Body)
		}
	}
	link := func(session agentstore.PageSession) int {
		f.session = session
		req := httptest.NewRequest(http.MethodPost, widgetURL+"/page-link", strings.NewReader("{}"))
		req.Header.Set("X-Gregale-Widget", strings.Repeat("A", 43))
		rec := httptest.NewRecorder()
		s.WithWidgetSession(s.WidgetPageLink)(rec, req)
		return rec.Code
	}
	if got := link(visitor); got != http.StatusForbidden {
		t.Errorf("a visitor's link to the full page = %d", got)
	}
}
