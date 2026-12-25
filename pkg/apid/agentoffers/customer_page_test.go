package agentoffers_test

// adr: 20261222164500 — amendment 8: a customer connects its accounts,
// schedules runs and hears about them by email, on a page that looks like
// its seller's and shares its host with nothing.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agentoffers"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	connectionstore "github.com/onebox-faas/faas/pkg/state/tenantconnections"
)

// extras is what the fake host has besides offers.
type extras struct {
	offers    []agentstore.Offer
	agents    []agentstore.CustomerAgent
	clients   []connectionstore.Client
	connected []connectionstore.Connection
	started   api.StartTenantConnectionRequest
	noConnect bool
	off       bool // the capability

	due      []agentstore.DueSchedule
	admit    error
	admitted []string
	outcome  agentstore.ScheduleOutcome
	schedule agentstore.NewSchedule

	email   agentstore.CustomerEmail
	put     agentstore.NewCustomerEmail
	confirm bool
	notices []agentstore.RunNotice
	settled []string
	full    bool // the day's emails are used
	mail    []agentoffers.Mail
	mailErr error

	page  state.AgentSellerPage
	hosts map[string]string
	logo  []byte
}

func (f *fake) PlatformHost(host string) bool { return host == "example.com" || host == "api.example" }
func (f *fake) OffersOn(state.Account) bool   { return !f.off }
func (f *fake) SendMail(_ context.Context, m agentoffers.Mail) error {
	f.mail = append(f.mail, m)
	return f.mailErr
}
func (f *fake) SellerPages() state.AgentSellerPageStore { return fakePages{f} }
func (f *fake) Connections() agentoffers.Connections {
	if f.noConnect {
		return nil
	}
	return fakeConnections{f}
}

type fakeConnections struct{ f *fake }

func (c fakeConnections) Clients(context.Context, string) ([]connectionstore.Client, error) {
	return c.f.clients, nil
}
func (c fakeConnections) Current(context.Context, string, string) ([]connectionstore.Connection, error) {
	return c.f.connected, nil
}
func (c fakeConnections) Start(_ context.Context, _ state.Account, in api.StartTenantConnectionRequest) (api.StartedTenantConnection, *api.Problem) {
	c.f.started = in
	return api.StartedTenantConnection{URL: "https://api.example/connect"}, nil
}
func (c fakeConnections) End(context.Context, string, string, string) (int, error) { return 1, nil }

type fakePages struct{ f *fake }

func (p fakePages) AgentSellerPage(context.Context, string) (state.AgentSellerPage, error) {
	return p.f.page, nil
}
func (p fakePages) PutAgentSellerPage(_ context.Context, _ string, page state.AgentSellerPage) (state.AgentSellerPage, error) {
	if page.Domain == "taken.example" {
		return page, state.ErrNotFound
	}
	page.DomainLive = page.Domain != ""
	return page, nil
}
func (p fakePages) PutAgentSellerPageLogo(_ context.Context, _ string, logo []byte, _ string) error {
	p.f.logo = logo
	return nil
}
func (p fakePages) AgentSellerPageLogo(context.Context, string) ([]byte, string, error) {
	return p.f.logo, "image/png", nil
}
func (p fakePages) AgentPageHosts(context.Context, string) (map[string]string, error) {
	return p.f.hosts, nil
}

func (s fakeStore) Offers(context.Context, string) ([]agentstore.Offer, error) {
	return s.f.offers, nil
}
func (s fakeStore) CustomerAgents(context.Context, string, string) ([]agentstore.CustomerAgent, error) {
	return s.f.agents, nil
}
func (s fakeStore) CreateCustomerSchedule(_ context.Context, _, _ string, in agentstore.NewSchedule) (agentstore.Schedule, error) {
	s.f.schedule = in
	return agentstore.Schedule{ID: "s", AgentName: in.Agent, Cron: in.Cron, Timezone: in.Timezone, State: agentstore.ScheduleActive, NextAt: in.FirstAt}, in.CheckInputs(testSchema)
}
func (s fakeStore) ClaimDueSchedules(context.Context, int, time.Duration) ([]agentstore.DueSchedule, error) {
	due := s.f.due
	s.f.due = nil
	return due, nil
}
func (s fakeStore) FinishDueSchedule(_ context.Context, _ agentstore.DueSchedule, o agentstore.ScheduleOutcome) (bool, error) {
	s.f.outcome = o
	return true, nil
}
func (s fakeStore) AdmitScheduledRun(_ context.Context, d agentstore.DueSchedule, _ api.Plan, _ func(string) error) (string, error) {
	if s.f.admit != nil {
		return "", s.f.admit
	}
	s.f.admitted = append(s.f.admitted, d.ID)
	return "run", nil
}
func (s fakeStore) CustomerEmail(context.Context, string, string) (agentstore.CustomerEmail, error) {
	if s.f.email.Email == "" {
		return s.f.email, agentstore.ErrEmailNotFound
	}
	return s.f.email, nil
}
func (s fakeStore) PutCustomerEmail(_ context.Context, _, _ string, in agentstore.NewCustomerEmail) (bool, error) {
	s.f.put, s.f.email = in, agentstore.CustomerEmail{Email: in.Email, Runs: in.Runs, StopToken: in.StopToken}
	return s.f.confirm, nil
}
func (s fakeStore) ClaimRunNotices(context.Context, int) ([]agentstore.RunNotice, error) {
	notices := s.f.notices
	s.f.notices = nil
	return notices, nil
}
func (s fakeStore) TakeCustomerEmail(context.Context, string, int) (bool, error) {
	return !s.f.full, nil
}
func (s fakeStore) SettleRunNotice(_ context.Context, id string) error {
	s.f.settled = append(s.f.settled, id)
	return nil
}

func TestOfferConnections(t *testing.T) {
	needs := func(list string) agentstore.Offer {
		return agentstore.Offer{AgentName: "other", OfferSpec: agentstore.OfferSpec{Connections: list}}
	}
	const pricing = `"title":"Triage","pricing":{"model":"per_run","price_millicents":100}`
	for name, tc := range map[string]struct {
		body    string
		others  []agentstore.Offer
		off     bool
		want    string // part of the problem
		stored  string
		warning bool
	}{
		"kept in one order": {body: `"connections":[{"provider":"slack","scopes":["chat:write"]},{"provider":"linear","scopes":["write","read"]}],"trial_runs":3`,
			stored: `[{"provider":"linear","scopes":["read","write"]},{"provider":"slack","scopes":["chat:write"]}]`, warning: true},
		"unknown provider":  {body: `"connections":[{"provider":"myspace","scopes":["x"]}]`, want: "provider must be one of"},
		"unknown scope":     {body: `"connections":[{"provider":"linear","scopes":["root"]}]`, want: "scopes"},
		"named twice":       {body: `"connections":[{"provider":"linear","scopes":["read"]},{"provider":"linear","scopes":["read"]}]`, want: "twice"},
		"not available yet": {body: `"connections":[{"provider":"linear","scopes":["read"]}]`, off: true, want: "not available"},
		"cannot combine with another offer": {body: `"connections":[{"provider":"github","scopes":["app_permissions"]}]`,
			others: []agentstore.Offer{needs(`[{"provider":"github","scopes":["repo"]}]`)}, want: "cannot be combined"},
		"too many trials": {body: `"trial_runs":1001`, want: "trial_runs"},
		"fewer than none": {body: `"trial_runs":-1`, want: "trial_runs"},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fake{extras: extras{offers: tc.others, noConnect: tc.off}, budget: 1}
			f.clients = []connectionstore.Client{{Provider: "linear"}}
			rec := call((&agentoffers.Service{Host: f}).PutOffer, "/", "{"+pricing+","+tc.body+"}")
			if tc.want != "" {
				if rec.Code < 400 || !strings.Contains(rec.Body.String(), tc.want) {
					t.Fatalf("got %d %s, want %q", rec.Code, rec.Body, tc.want)
				}
				return
			}
			if rec.Code != http.StatusOK || f.spec.Connections != tc.stored || strings.Contains(rec.Body.String(), api.AgentWarningOAuthClientMissing) != tc.warning {
				t.Fatalf("got %d %s; stored %s", rec.Code, rec.Body, f.spec.Connections)
			}
		})
	}
}

func agentFor(title, connections string) agentstore.CustomerAgent {
	return agentstore.CustomerAgent{Title: title, OfferSpec: agentstore.OfferSpec{Title: title, Connections: connections}}
}

func TestCustomerConnections(t *testing.T) {
	now := time.Now()
	f := &fake{}
	f.agents = []agentstore.CustomerAgent{agentFor("Triage", `[{"provider":"linear","scopes":["read"]}]`),
		agentFor("Writer", `[{"provider":"linear","scopes":["read","write"]},{"provider":"slack","scopes":["chat:write"]}]`)}
	f.clients = []connectionstore.Client{{Provider: "linear"}, {Provider: "slack", TenantID: "another"}}
	f.connected = []connectionstore.Connection{{ID: "1", Provider: "linear", State: "active", Scopes: []string{"read"}, ConnectedAt: &now},
		{ID: "2", Provider: "notion", State: "active", Scopes: []string{"read"}, ConnectedAt: &now}}
	rec := asCustomer(f, func(s *agentoffers.Service) func(http.ResponseWriter, *http.Request, state.Account) {
		return s.ListSelfConnections
	}, "/", "")
	var list api.CustomerAgentConnectionList
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("list = %d %s, %v", rec.Code, rec.Body, err)
	}
	got := map[string]string{}
	for _, c := range list.Items {
		got[c.Provider] = c.State + " " + strings.Join(c.Agents, "+")
		if c.CanConnect != (c.Provider == "linear") {
			t.Errorf("%s: can_connect = %v", c.Provider, c.CanConnect)
		}
	}
	if len(got) != 3 || got["linear"] != "more_access Triage+Writer" || got["slack"] != "not_connected Writer" || got["notion"] != "connected " {
		t.Fatalf("connections = %v", got)
	}

	// One sign-in asks for what every agent needs, and returns to the page
	// the customer left.
	f.hosts = map[string]string{"agents.acme.example": "a"}
	start := func(host, provider string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "https://"+host+"/", nil)
		req.SetPathValue("provider", provider)
		req = req.WithContext(authmw.WithPrincipal(req.Context(), state.Account{ID: "a"}, &state.APIKey{PlatformTenantID: "tenant-1"}, nil))
		rec := httptest.NewRecorder()
		(&agentoffers.Service{Host: f}).StartSelfConnection(rec, req, state.Account{ID: "a"})
		return rec
	}
	for host, origin := range map[string]string{"example.com": "https://api.example", "agents.acme.example": "https://agents.acme.example"} {
		rec := start(host, "linear")
		if rec.Code != http.StatusCreated || f.started.Tenant != "tenant-1" || f.started.ReturnURL != origin+agentoffers.PagePath ||
			!slices.Equal(slices.Sorted(slices.Values(f.started.Scopes)), []string{"read", "write"}) {
			t.Errorf("start on %s = %d %s; asked %+v", host, rec.Code, rec.Body, f.started)
		}
	}
	if rec := start("example.com", "github"); rec.Code != http.StatusNotFound {
		t.Errorf("a provider no agent works on = %d", rec.Code)
	}

	// The list of agents says which connection is missing.
	rec = asCustomer(f, func(s *agentoffers.Service) func(http.ResponseWriter, *http.Request, state.Account) {
		return s.ListSelfAgents
	}, "/", "")
	if body := rec.Body.String(); strings.Count(body, "needs_connections") != 1 || !strings.Contains(body, `"needs_connections":["linear","slack"]`) {
		t.Fatalf("agents = %s", body)
	}
}

func TestCreateScheduleInput(t *testing.T) {
	for name, tc := range map[string]struct{ body, want string }{
		"weekly":       {`{"schedule":" 0  9 * * 1 ","timezone":"Europe/Istanbul","inputs":{"url":"x"}}`, ""},
		"twice hourly": {`{"schedule":"0,30 * * * *","inputs":{"url":"x"}}`, "once an hour"},
		"every minute": {`{"schedule":"* * * * *","inputs":{"url":"x"}}`, "once an hour"},
		"not cron":     {`{"schedule":"mondays","inputs":{"url":"x"}}`, "five-field"},
		"never":        {`{"schedule":"0 0 30 2 *","inputs":{"url":"x"}}`, "five-field"},
		"zone":         {`{"schedule":"0 9 * * 1","timezone":"Local","inputs":{"url":"x"}}`, "timezone"},
		"inputs":       {`{"schedule":"0 9 * * 1","inputs":{}}`, "input_schema"},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fake{}
			rec := asCustomer(f, func(s *agentoffers.Service) func(http.ResponseWriter, *http.Request, state.Account) {
				return s.CreateSelfSchedule
			}, "/", tc.body)
			if tc.want != "" {
				if rec.Code < 400 || !strings.Contains(rec.Body.String(), tc.want) {
					t.Fatalf("got %d %s, want %q", rec.Code, rec.Body, tc.want)
				}
				return
			}
			zone, _ := time.LoadLocation("Europe/Istanbul")
			if at := f.schedule.FirstAt.In(zone); rec.Code != http.StatusCreated || f.schedule.Cron != "0 9 * * 1" || at.Weekday() != time.Monday || at.Hour() != 9 || !at.After(time.Now()) {
				t.Fatalf("got %d %s; first at %s", rec.Code, rec.Body, at)
			}
		})
	}
}

func TestDueSchedules(t *testing.T) {
	now := time.Date(2026, 12, 28, 9, 0, 30, 0, time.UTC) // a Monday
	due, week := now.Truncate(time.Minute), 7*24*time.Hour
	base := agentstore.DueSchedule{ID: "s", AccountID: "acct", TenantID: "t", AgentName: "triage", Cron: "0 9 * * 1", Timezone: "UTC", DueAt: due}
	limit := func(name string) error { return &agentstore.CustomerLimitError{Limit: name, Max: 1, Observed: 2} }
	for name, tc := range map[string]struct {
		change func(*agentstore.DueSchedule)
		admit  error
		off    bool
		status state.AccountStatus
		want   agentstore.ScheduleOutcome // NextDue and NextTry default to a week later
	}{
		"starts": {change: func(d *agentstore.DueSchedule) { d.Refusals, d.Failures = 2, 2; d.LastRunState = "succeeded" },
			want: agentstore.ScheduleOutcome{RunID: "run"}},
		"counts a failed run": {change: func(d *agentstore.DueSchedule) { d.Failures = 1; d.LastRunState = "failed" },
			want: agentstore.ScheduleOutcome{RunID: "run", Failures: 2}},
		"a failed delivery is the seller's": {change: func(d *agentstore.DueSchedule) {
			d.Failures, d.LastRunState, d.LastRunOutcome = 1, "failed", "delivery_failed"
		},
			want: agentstore.ScheduleOutcome{RunID: "run"}},
		"pauses after five failures": {change: func(d *agentstore.DueSchedule) { d.Failures, d.LastRunState = 4, "timed_out" },
			want: agentstore.ScheduleOutcome{PausedReason: agentstore.SchedulePausedFailing}},
		"busy": {admit: agentstore.ErrCustomerShareFull,
			want: agentstore.ScheduleOutcome{Refusal: api.CodeAgentStartsBusy, NextDue: due, NextTry: now.Add(10 * time.Minute)}},
		"concurrent limit": {admit: limit(agentstore.CustomerLimitAgentConcurrent),
			want: agentstore.ScheduleOutcome{Refusal: api.CodeAgentCustomerLimit, NextDue: due, NextTry: now.Add(10 * time.Minute)}},
		"the last run goes on": {change: func(d *agentstore.DueSchedule) { d.LastRunState = "running" },
			want: agentstore.ScheduleOutcome{Refusal: api.CodeAgentScheduleOverlap, NextDue: due, NextTry: now.Add(10 * time.Minute)}},
		"busy for an hour": {change: func(d *agentstore.DueSchedule) { d.DueAt = due.Add(-55 * time.Minute) }, admit: agentstore.ErrCustomerShareFull,
			want: agentstore.ScheduleOutcome{Refusal: api.CodeAgentStartsBusy}},
		"an unknown error": {admit: errors.New("database gone"),
			want: agentstore.ScheduleOutcome{Refusal: api.CodeInternal, NextDue: due, NextTry: now.Add(10 * time.Minute)}},
		"daily limit": {change: func(d *agentstore.DueSchedule) { d.Refusals = 2 }, admit: limit(agentstore.CustomerLimitAgentPerDay),
			want: agentstore.ScheduleOutcome{Refusal: api.CodeAgentCustomerLimit, Refusals: 2}},
		"spend held":       {admit: agentstore.ErrTenantSpendHeld, want: agentstore.ScheduleOutcome{Refusal: api.CodeAgentSpendHeld}},
		"capability off":   {off: true, want: agentstore.ScheduleOutcome{Refusal: api.CodeAgentUnavailable}},
		"seller suspended": {status: state.AccountSuspended, want: agentstore.ScheduleOutcome{Refusal: api.CodeAgentUnavailable}},
		"withdrawn":        {admit: agentstore.ErrCustomerStartOff, want: agentstore.ScheduleOutcome{Refusal: api.CodeAgentOfferNotFound, Refusals: 1}},
		"withdrawn for long": {change: func(d *agentstore.DueSchedule) { d.Refusals = 2 }, admit: agentstore.ErrCustomerStartOff,
			want: agentstore.ScheduleOutcome{Refusal: api.CodeAgentOfferNotFound, Refusals: 3, PausedReason: agentstore.SchedulePausedRefused}},
		"not connected": {admit: &agentstore.CustomerConnectionError{Providers: []string{"slack"}},
			want: agentstore.ScheduleOutcome{Refusal: api.CodeAgentConnectionRequired, Refusals: 1}},
		"days late runs once": {change: func(d *agentstore.DueSchedule) { d.DueAt = due.Add(-3 * week) }, want: agentstore.ScheduleOutcome{RunID: "run"}},
	} {
		t.Run(name, func(t *testing.T) {
			d := base
			if tc.change != nil {
				tc.change(&d)
			}
			if tc.want.NextDue.IsZero() {
				tc.want.NextDue, tc.want.NextTry = due.Add(week), due.Add(week)
			}
			if tc.status == "" {
				tc.status = state.AccountActive
			}
			f := &fake{status: tc.status, extras: extras{due: []agentstore.DueSchedule{d}, admit: tc.admit, off: tc.off,
				email: agentstore.CustomerEmail{Email: "a@example.com", Confirmed: true, StopToken: "stop"}}}
			if n := (&agentoffers.Service{Host: f}).RunDueSchedules(t.Context(), func() time.Time { return now }); n != 1 {
				t.Fatalf("handled %d", n)
			}
			if got := f.outcome; !got.NextDue.Equal(tc.want.NextDue) || !got.NextTry.Equal(tc.want.NextTry) {
				t.Errorf("next due %s, try %s; want %s, %s", got.NextDue, got.NextTry, tc.want.NextDue, tc.want.NextTry)
			}
			f.outcome.NextDue, f.outcome.NextTry = tc.want.NextDue, tc.want.NextTry
			if f.outcome != tc.want {
				t.Errorf("outcome = %+v, want %+v", f.outcome, tc.want)
			}
			if (len(f.mail) == 1) != (tc.want.PausedReason != "") {
				t.Errorf("emails = %+v", f.mail)
			}
		})
	}
}

func TestCustomerEmailRequests(t *testing.T) {
	put := func(s *agentoffers.Service) func(http.ResponseWriter, *http.Request, state.Account) {
		return s.PutSelfEmail
	}
	for _, bad := range []string{`{"email":""}`, `{"email":"Bob <a@example.com>"}`, `{"email":"a@example.com, b@example.com"}`, `{"email":"a@example.com","runs":"none"}`,
		`{"email":"a@example.com\r\nBcc: b@example.com"}`} {
		f := &fake{extras: extras{confirm: true}}
		if rec := asCustomer(f, put, "/", bad); rec.Code < 400 || len(f.mail) != 0 {
			t.Errorf("%s = %d, sent %v", bad, rec.Code, f.mail)
		}
	}
	f := &fake{extras: extras{confirm: true, page: state.AgentSellerPage{SellerName: "Acme", Domain: "agents.acme.example", DomainLive: true}}}
	rec := asCustomer(f, put, "/", `{"email":" a@example.com "}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"confirmed":false`) || strings.Contains(rec.Body.String(), f.put.ConfirmSecret) {
		t.Fatalf("put = %d %s", rec.Code, rec.Body)
	}
	if len(f.mail) != 1 || f.mail[0].To != "a@example.com" || !strings.Contains(f.mail[0].Subject, "Acme") ||
		!strings.Contains(f.mail[0].Text, "https://agents.acme.example"+agentoffers.PagePath+"#confirm="+f.put.ConfirmSecret) {
		t.Fatalf("confirmation = %+v", f.mail)
	}
	if f.put.Runs != agentstore.EmailRunsScheduled || f.put.ConfirmSecret == f.put.StopToken {
		t.Fatalf("stored = %+v", f.put)
	}
	f = &fake{extras: extras{confirm: true, mailErr: errors.New("refused")}}
	if rec := asCustomer(f, put, "/", `{"email":"a@example.com"}`); rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), api.CodeAgentEmailFailed) {
		t.Fatalf("a confirmation that was not sent = %d %s", rec.Code, rec.Body)
	}
	f = &fake{}
	if rec := asCustomer(f, put, "/", `{"email":"a@example.com","runs":"all"}`); rec.Code != http.StatusOK || len(f.mail) != 0 {
		t.Fatalf("a confirmed address = %d, sent %v", rec.Code, f.mail)
	}
}

func TestRunNotices(t *testing.T) {
	confirmed := agentstore.CustomerEmail{Email: "a@example.com", Confirmed: true, StopToken: "stop"}
	notice := agentstore.RunNotice{RunID: "r1", AccountID: "acct", TenantID: "t", Title: "Triage", State: "failed", OutcomeCode: "delivery_failed",
		FinishedAt: time.Date(2026, 12, 28, 9, 5, 0, 0, time.UTC), Attempts: 1, TenantActive: true}
	for name, tc := range map[string]struct {
		change  func(*agentstore.RunNotice, *extras)
		sent    int
		settled bool
	}{
		"sent":               {sent: 1, settled: true},
		"not confirmed":      {change: func(_ *agentstore.RunNotice, e *extras) { e.email.Confirmed = false }, settled: true},
		"stopped":            {change: func(_ *agentstore.RunNotice, e *extras) { e.email = agentstore.CustomerEmail{} }, settled: true},
		"the day's limit":    {change: func(_ *agentstore.RunNotice, e *extras) { e.full = true }, settled: true},
		"customer suspended": {change: func(n *agentstore.RunNotice, _ *extras) { n.TenantActive = false }, settled: true},
		"capability off":     {change: func(_ *agentstore.RunNotice, e *extras) { e.off = true }, settled: true},
		"mail refused":       {change: func(_ *agentstore.RunNotice, e *extras) { e.mailErr = errors.New("down") }, sent: 1},
		"refused five times": {change: func(n *agentstore.RunNotice, e *extras) { n.Attempts, e.mailErr = 5, errors.New("down") }, sent: 1, settled: true},
	} {
		t.Run(name, func(t *testing.T) {
			n, e := notice, extras{email: confirmed, page: state.AgentSellerPage{SellerName: "Acme", HomeURL: "https://acme.example/agents"}}
			if tc.change != nil {
				tc.change(&n, &e)
			}
			e.notices = []agentstore.RunNotice{n}
			f := &fake{status: state.AccountActive, extras: e}
			(&agentoffers.Service{Host: f}).SendRunNotices(t.Context())
			if len(f.mail) != tc.sent || (len(f.settled) == 1) != tc.settled {
				t.Fatalf("sent %+v, settled %v", f.mail, f.settled)
			}
			if tc.sent == 0 {
				return
			}
			m := f.mail[0]
			for _, want := range []string{"28 Dec 2026 09:05 UTC", agentoffers.PagePath + "#run=r1", "https://acme.example/agents", "for Acme", m.StopURL} {
				if !strings.Contains(m.Text, want) {
					t.Errorf("email lacks %q:\n%s", want, m.Text)
				}
			}
			// A delivery to the seller is no failure of what the customer bought.
			if m.Subject != "Triage: done" || m.ID != "agent-run-notice:r1" || !strings.HasSuffix(m.StopURL, "#stop=stop") {
				t.Errorf("email = %+v", m)
			}
		})
	}
}

func TestSellerPage(t *testing.T) {
	for name, tc := range map[string]struct{ body, want string }{
		"full":            {`{"seller_name":"Acme","home_url":"https://acme.example/agents","accent_color":"#1A73E8","domain":"Agents.Acme.example."}`, ""},
		"empty":           {`{}`, ""},
		"script":          {`{"home_url":"javascript:alert(1)"}`, "home_url"},
		"plain http":      {`{"home_url":"http://acme.example"}`, "home_url"},
		"with a password": {`{"home_url":"https://a:b@acme.example"}`, "home_url"},
		"css":             {`{"accent_color":"red;}"}`, "accent_color"},
		"hidden text":     {`{"seller_name":"Ac\u202eme"}`, "seller_name"},
		"not theirs":      {`{"domain":"taken.example"}`, api.CodeAgentPageDomain},
		"ours":            {`{"domain":"api.example"}`, api.CodeAgentPageDomain},
	} {
		t.Run(name, func(t *testing.T) {
			rec := call((&agentoffers.Service{Host: &fake{}}).PutSellerPage, "/", tc.body)
			if tc.want != "" {
				if rec.Code < 400 || !strings.Contains(rec.Body.String(), tc.want) {
					t.Fatalf("got %d %s, want %q", rec.Code, rec.Body, tc.want)
				}
				return
			}
			if rec.Code != http.StatusOK || name == "full" && (!strings.Contains(rec.Body.String(), `"url":"https://agents.acme.example/v1/customer-agents"`) ||
				!strings.Contains(rec.Body.String(), `"accent_color":"#1a73e8"`)) {
				t.Fatalf("got %d %s", rec.Code, rec.Body)
			}
		})
	}
}

func TestSellerLogo(t *testing.T) {
	picture := func(w, h int) []byte {
		var out bytes.Buffer
		if err := png.Encode(&out, image.NewGray(image.Rect(0, 0, w, h))); err != nil {
			t.Fatal(err)
		}
		return out.Bytes()
	}
	good := picture(64, 32)
	for name, tc := range map[string]struct {
		image []byte
		want  int
	}{
		"png":       {good, http.StatusNoContent},
		"cut short": {good[:len(good)-20], http.StatusBadRequest},
		"svg":       {[]byte(`<svg xmlns="http://www.w3.org/2000/svg"><script/></svg>`), http.StatusBadRequest},
		"empty":     {nil, http.StatusBadRequest},
		"too wide":  {picture(3000, 1), http.StatusBadRequest},
		"too large": {make([]byte, api.AgentSellerPageLogoMaxBytes+1), http.StatusRequestEntityTooLarge},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fake{}
			rec := call((&agentoffers.Service{Host: f}).PutSellerLogo, "/", `{"image":"`+base64.StdEncoding.EncodeToString(tc.image)+`"}`)
			if rec.Code != tc.want && !(tc.want == http.StatusBadRequest && rec.Code == http.StatusUnprocessableEntity) {
				t.Fatalf("got %d %s, want %d", rec.Code, rec.Body, tc.want)
			}
			if (len(f.logo) > 0) != (tc.want == http.StatusNoContent) {
				t.Fatalf("stored %d bytes", len(f.logo))
			}
		})
	}
}

// The page works on Gregale's host for every seller, on a seller's own host
// for that seller alone, and nowhere else.
func TestPageHosts(t *testing.T) {
	for name, tc := range map[string]struct {
		host string
		want int
	}{
		"gregale":            {"api.example", http.StatusOK},
		"the seller's":       {"agents.acme.example", http.StatusOK},
		"with a port":        {"agents.acme.example:443", http.StatusOK},
		"another seller's":   {"agents.globex.example", http.StatusUnauthorized},
		"some app's address": {"app.example.net", http.StatusNotFound},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fake{status: state.AccountActive, extras: extras{hosts: map[string]string{"agents.acme.example": "acct", "agents.globex.example": "other"}}}
			req := httptest.NewRequest(http.MethodGet, "https://"+tc.host+agentoffers.PagePath+"/session", nil)
			req.Header.Set("Cookie", "__Host-gregale_agents="+strings.Repeat("A", 43))
			rec := httptest.NewRecorder()
			(&agentoffers.Service{Host: f}).GetPageSession(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("status = %d %s, want %d", rec.Code, rec.Body, tc.want)
			}
		})
	}
}
