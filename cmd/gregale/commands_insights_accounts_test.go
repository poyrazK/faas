package main_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

const insightTestCustomer = "7b0c6f0e-3c0e-4f0e-9a53-0e6f6f2f4f11"

// insightAccountsAPI answers the customer reads and keeps what was asked.
type insightAccountsAPI struct {
	now      time.Time
	funnel   []api.InsightFunnelStep
	funnels  int
	lost     map[int]int // step: customers lost for good; 40 when unset
	asked    []int       // steps read
	query    api.InsightFunnelRequest
	dropOff  api.InsightFunnelDropOffRequest
	paths    api.InsightEventPathsRequest
	branch   api.InsightEventPathAccountsRequest
	accounts api.InsightEventAccountsRequest
	activity string
}

func (f *insightAccountsAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	base := "/v1/projects/shop/environments/production/insights"
	from := f.now.AddDate(0, 0, -7)
	send := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	switch r.Method + " " + r.URL.Path {
	case "POST " + base + "/funnel":
		f.funnels++
		f.query = api.InsightFunnelRequest{}
		_ = json.NewDecoder(r.Body).Decode(&f.query)
		send(api.InsightFunnel{From: from, Until: f.now, Steps: f.funnel})
	case "POST " + base + "/funnel/drop-off":
		f.dropOff = api.InsightFunnelDropOffRequest{}
		_ = json.NewDecoder(r.Body).Decode(&f.dropOff)
		out := api.InsightFunnelDropOffResult{From: from, Until: f.now, Total: 40, OpenWindows: 3,
			Paths: []api.InsightFunnelDropOffPath{{Event: "help_opened", Accounts: 30}, {Event: "", Accounts: 10}}}
		f.asked = append(f.asked, f.dropOff.Step)
		if lost, ok := f.lost[f.dropOff.Step]; ok {
			out.Total = lost
		}
		if f.dropOff.AccountsFor != nil {
			out.AccountPage = &api.InsightFunnelAccountsPage{Total: 30, NextCursor: insightTestCustomer, Accounts: []api.InsightFunnelAccount{{
				CustomerID: insightTestCustomer, Name: "Acme\x1b[2J", Events: []api.InsightFunnelAccountEvent{{Step: 1, Event: "signup", At: from}},
				NextEvent: &api.InsightFunnelFollowingEvent{Event: "help_opened", At: f.now}}}}
		}
		send(out)
	case "POST " + base + "/paths":
		_ = json.NewDecoder(r.Body).Decode(&f.paths)
		// The server clips the range; a branch must be read over its answer.
		f.paths.Until = f.now
		send(api.InsightEventPaths{Query: f.paths, OpenWindows: 2, Root: api.InsightEventPathBranch{Event: "signup", Accounts: 10, StoppedAccounts: 4,
			Children: []api.InsightEventPathBranch{{Event: "import_started", Accounts: 5, StoppedAccounts: 5}}, OtherAccounts: 1}})
	case "POST " + base + "/paths/accounts":
		_ = json.NewDecoder(r.Body).Decode(&f.branch)
		send(api.InsightEventPathAccountsPage{From: from, Until: f.now, Total: 5, Accounts: []api.InsightEventPathAccount{{CustomerID: insightTestCustomer, ExternalRef: "acct_42", StartedAt: from, Events: []string{"import_started"}}}})
	case "GET " + base + "/events":
		send(api.InsightEventSeries{From: from.Add(-time.Second), Until: f.now})
	case "POST " + base + "/events/accounts":
		_ = json.NewDecoder(r.Body).Decode(&f.accounts)
		send(api.InsightEventAccountsPage{From: f.accounts.From, Until: f.accounts.Until, Total: 1, Events: 12, Accounts: []api.InsightEventAccount{{CustomerID: insightTestCustomer, Name: "Acme", Events: 12, FirstAt: from, LastAt: f.now}}})
	case "GET " + base + "/accounts/" + insightTestCustomer + "/activity":
		f.activity = r.URL.RawQuery
		send(api.InsightAccountActivityPage{From: from, Until: f.now, NextCursor: "older", Events: []api.InsightAccountActivityEvent{{ID: "9", Event: "order_completed", At: f.now, Properties: map[string]string{"plan": "pro", "note": "\x1b]0;x\x07"}}}})
	default:
		http.NotFound(w, r)
	}
}

func newInsightAccountsAPI(t *testing.T) (*insightAccountsAPI, func(args ...string) (int, string, string)) {
	t.Helper()
	f := &insightAccountsAPI{now: time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC), funnel: []api.InsightFunnelStep{
		{Event: "signup", Units: 100}, {Event: "add_to_cart", Units: 90}, {Event: "order_completed", Units: 50}}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "test-token")
	return f, func(args ...string) (int, string, string) {
		main.ResetJSONOut(t)
		stdout, stderr, restore := main.SwapIO(t)
		code := main.Run(append(args, "--project", "shop"))
		restore()
		return code, stdout.String(), stderr()
	}
}

func TestInsightFunnelExplain(t *testing.T) {
	f, run := newInsightAccountsAPI(t)
	steps := []string{"insight", "funnel", "explain", "signup", "add_to_cart", "order_completed"}

	// Without --step it explains the largest loss, the second here.
	code, out, errOut := run(steps...)
	if code != 0 || f.dropOff.Step != 2 || f.dropOff.AccountsFor != nil || !strings.Contains(out, "40 customers did add_to_cart (step 2) but not order_completed") ||
		!strings.Contains(out, "75.0%") || !strings.Contains(out, "none") || !strings.Contains(out, "3 more") || !strings.Contains(out, "--step 2 --next EVENT") {
		t.Fatalf("explain = %d %q %q; request %+v", code, out, errOut, f.dropOff)
	}

	// --step skips the funnel read; "none" is the API's empty event.
	f.funnels = 0
	code, out, _ = run(append(steps, "--step", "1", "--next", "none")...)
	if code != 0 || f.funnels != 0 || f.dropOff.Step != 1 || f.dropOff.AccountsFor == nil || *f.dropOff.AccountsFor != "" ||
		!strings.Contains(out, insightTestCustomer) || !strings.Contains(out, "--cursor "+insightTestCustomer+" --from 2026-12-25T12:00:00Z --until 2027-01-01T12:00:00Z") || strings.Contains(out, "\x1b") {
		t.Fatalf("accounts = %d %q; request %+v", code, out, f.dropOff)
	}

	code, out, _ = run(append(steps, "--json")...)
	var got struct {
		Step  int                            `json:"step"`
		Paths []api.InsightFunnelDropOffPath `json:"paths"`
	}
	if err := json.Unmarshal([]byte(out), &got); code != 0 || err != nil || got.Step != 2 || len(got.Paths) != 2 {
		t.Fatalf("json = %d %v %q", code, err, out)
	}

	f.funnel, f.dropOff = []api.InsightFunnelStep{{Event: "signup"}, {Event: "add_to_cart"}, {Event: "order_completed"}}, api.InsightFunnelDropOffRequest{}
	if code, out, _ = run(steps...); code != 0 || !strings.Contains(out, "No customer was lost") || f.dropOff.Step != 0 {
		t.Fatalf("no loss = %d %q; request %+v", code, out, f.dropOff)
	}

	for _, bad := range [][]string{{"--step", "3"}, {"--step", "0"}, {"--after", insightTestCustomer}, {"--after", insightTestCustomer, "--next", "x"}} {
		if code, _, _ := run(append(steps, bad...)...); code != 1 {
			t.Errorf("%v = %d; want a usage error", bad, code)
		}
	}
}

func TestInsightFunnelExplainPicksWhoIsLostForGood(t *testing.T) {
	f, run := newInsightAccountsAPI(t)
	f.funnel = []api.InsightFunnelStep{{Event: "signup", Units: 100}, {Event: "add_to_cart", Units: 40}, {Event: "order_completed", Units: 10}}
	steps := []string{"insight", "funnel", "explain", "signup", "add_to_cart", "order_completed"}

	// Step 1 misses 60, but 55 of them still have time.
	f.lost = map[int]int{1: 5, 2: 25}
	code, out, errOut := run(steps...)
	if code != 0 || len(f.asked) != 2 || !strings.Contains(out, "25 customers did add_to_cart (step 2)") {
		t.Fatalf("explain = %d %q %q; steps read %v", code, out, errOut, f.asked)
	}
	// The default range holds 7 days of customers whose 7-day window closed.
	if f.query.From == nil || time.Since(*f.query.From).Round(time.Hour) != 14*24*time.Hour {
		t.Fatalf("funnel from = %v; want 14 days ago", f.query.From)
	}
	if code, _, _ = run(append(steps, "--window", "24h", "--step", "1")...); code != 0 || f.dropOff.Funnel.From == nil || time.Since(*f.dropOff.Funnel.From).Round(time.Hour) != 8*24*time.Hour {
		t.Fatalf("from with a day's window = %d %v; want 8 days ago", code, f.dropOff.Funnel.From)
	}
	if code, _, _ = run(append(steps, "--from", "3d", "--step", "1")...); code != 0 || time.Since(*f.dropOff.Funnel.From).Round(time.Hour) != 3*24*time.Hour {
		t.Fatalf("--from = %d %v; want it kept", code, f.dropOff.Funnel.From)
	}

	f.lost = map[int]int{1: 0, 2: 0}
	if code, out, _ = run(steps...); code != 0 || !strings.Contains(out, "3 more have not done it yet") || !strings.Contains(out, "shorten --window") {
		t.Fatalf("all still open = %d %q", code, out)
	}
}

func TestInsightPathGet(t *testing.T) {
	f, run := newInsightAccountsAPI(t)
	code, out, errOut := run("insight", "path", "get", "signup")
	if code != 0 || f.paths.Until.Sub(f.paths.From) <= 0 || !strings.Contains(out, "within 30 minutes of their first signup") ||
		!strings.Contains(out, "  import_started") || !strings.Contains(out, "50.0%") || !strings.Contains(out, "(stopped)") || !strings.Contains(out, "(other)") || !strings.Contains(out, "2 more") {
		t.Fatalf("paths = %d %q %q", code, out, errOut)
	}
	code, out, _ = run("insight", "path", "get", "signup", "--then", "import_started", "--stopped", "--json")
	var page api.InsightEventPathAccountsPage
	if err := json.Unmarshal([]byte(out), &page); code != 0 || err != nil || page.Total != 5 || !f.branch.Terminal || len(f.branch.Prefix) != 1 || !f.branch.Query.Until.Equal(f.now) {
		t.Fatalf("branch = %d %v %q; request %+v", code, err, out, f.branch)
	}
	// --stopped alone: who did nothing after the first event.
	if code, out, _ = run("insight", "path", "get", "signup", "--stopped"); code != 0 || f.branch.Prefix == nil || !strings.Contains(out, "acct_42") {
		t.Fatalf("stopped = %d %q; request %+v", code, out, f.branch)
	}
	if code, _, _ = run("insight", "path", "get", "signup", "--after", insightTestCustomer); code != 1 {
		t.Fatalf("--after without a branch = %d", code)
	}
}

func TestInsightAccounts(t *testing.T) {
	f, run := newInsightAccountsAPI(t)
	// The default range is the server's, cut to the 7 days it allows.
	code, out, errOut := run("insight", "account", "list", "order_completed", "--where", "plan:pro")
	if code != 0 || !f.accounts.Until.Equal(f.now) || f.accounts.Until.Sub(f.accounts.From) != api.InsightEventAccountsMaxRange || f.accounts.Where["plan"] != "pro" ||
		!strings.Contains(out, "1 customers sent order_completed 12 times") {
		t.Fatalf("list = %d %q %q; request %+v", code, out, errOut, f.accounts)
	}
	code, out, _ = run("insight", "account", "list", "order_completed", "--json")
	var page api.InsightEventAccountsPage
	if err := json.Unmarshal([]byte(out), &page); code != 0 || err != nil || page.Events != 12 {
		t.Fatalf("list json = %d %v %q", code, err, out)
	}
	if code, _, _ = run("insight", "account", "list", "order_completed", "--from", "14d", "--until", "1d"); code != 1 {
		t.Fatalf("a 13 day range = %d", code)
	}

	code, out, _ = run("insight", "account", "get", insightTestCustomer, "--event", "order_completed", "--after", "newer")
	if code != 0 || !strings.Contains(f.activity, "event=order_completed") || !strings.Contains(f.activity, "cursor=newer") || !strings.Contains(f.activity, "from=") ||
		!strings.Contains(out, "plan=pro") || !strings.Contains(out, "--cursor older") || strings.Contains(out, "\x1b") {
		t.Fatalf("get = %d %q; query %s", code, out, f.activity)
	}
	code, out, _ = run("insight", "account", "get", insightTestCustomer, "--json")
	var activity api.InsightAccountActivityPage
	if err := json.Unmarshal([]byte(out), &activity); code != 0 || err != nil || len(activity.Events) != 1 {
		t.Fatalf("get json = %d %v %q", code, err, out)
	}
}
