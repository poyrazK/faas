// adr: 20261231200000
package main_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// insightSetupServer is a project API that starts without the project.
type insightSetupServer struct {
	created    []string
	registered api.RegisterInsightEventNamesRequest
	keys       []api.AnalyticsIngestKey
	catalogs   int
	units      map[string]map[string]int64 // unit, event
	funnel     api.InsightFunnelRequest
	saved      []api.SavedInsightRequest
	failFrom   int    // event catalog call that starts to fail
	refuse     string // request answered 402
}

func (s *insightSetupServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	const base = "/v1/projects/my-site/environments/production/insights"
	w.Header().Set("Content-Type", "application/json")
	reply := func(code int, v any) {
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	if s.refuse == r.Method+" "+r.URL.Path {
		reply(http.StatusPaymentRequired, api.Problem{Status: http.StatusPaymentRequired, Code: "plan_feature_gated"})
		return
	}
	switch r.Method + " " + r.URL.Path {
	case "GET /v1/projects/my-site":
		if len(s.created) == 0 {
			reply(http.StatusNotFound, api.Problem{Status: http.StatusNotFound, Code: api.CodeNotFound})
			return
		}
		reply(http.StatusOK, map[string]any{"slug": "my-site"})
	case "POST /v1/projects/create":
		var req api.CreateProjectRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		s.created = append(s.created, req.Slug)
		reply(http.StatusCreated, map[string]any{"slug": req.Slug})
	case "POST " + base + "/event-names":
		_ = json.NewDecoder(r.Body).Decode(&s.registered)
		reply(http.StatusOK, api.InsightEventNamesRegistered(s.registered))
	case "GET " + base + "/keys":
		reply(http.StatusOK, api.AnalyticsIngestKeyList{Keys: s.keys})
	case "POST " + base + "/keys":
		var req api.CreateAnalyticsIngestKeyRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		key := api.AnalyticsIngestKey{ID: "k1", Kind: req.Kind, Name: req.Name, KeyPrefix: "gik_p_abc", AllowedOrigins: req.AllowedOrigins}
		s.keys = append(s.keys, key)
		key.Key = "gik_p_abcdef"
		reply(http.StatusCreated, key)
	case "GET " + base + "/event-catalog":
		s.catalogs++
		if s.failFrom > 0 && s.catalogs >= s.failFrom {
			reply(http.StatusBadRequest, api.Problem{Status: http.StatusBadRequest, Detail: "catalog down"})
			return
		}
		catalog := api.InsightEventCatalog{Events: []api.InsightEventName{{Name: "old", LastSeen: time.Unix(1, 0)}}}
		// Nothing before the snippet is pasted, the first event after.
		if s.units == nil && s.catalogs > 2 {
			catalog.Events = append(catalog.Events, api.InsightEventName{Name: "page_viewed", LastSeen: time.Now()})
		}
		seen := map[string]bool{}
		for _, events := range s.units {
			for event := range events {
				seen[event] = true
			}
		}
		for event := range seen {
			catalog.Events = append(catalog.Events, api.InsightEventName{Name: event, LastSeen: time.Now()})
		}
		reply(http.StatusOK, catalog)
	case "GET " + base + "/events":
		q, out := r.URL.Query(), api.InsightEventSeries{}
		if n := s.units[q.Get("unit")][q.Get("event")]; n > 0 {
			out.Points = []api.InsightEventPoint{{Events: n, Units: n}}
		}
		reply(http.StatusOK, out)
	case "POST " + base + "/funnel":
		_ = json.NewDecoder(r.Body).Decode(&s.funnel)
		reply(http.StatusOK, api.InsightFunnel{Unit: s.funnel.Unit})
	case "POST " + base + "/retention":
		reply(http.StatusOK, api.InsightRetention{Period: "week", Periods: 4})
	case "POST " + base + "/saved":
		var req api.SavedInsightRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		for _, have := range s.saved {
			if have.Key == req.Key {
				reply(http.StatusConflict, api.Problem{Status: http.StatusConflict, Code: api.CodeConflict})
				return
			}
		}
		s.saved = append(s.saved, req)
		reply(http.StatusCreated, api.SavedInsight{SavedInsightRequest: req})
	default:
		reply(http.StatusNotFound, api.Problem{Status: http.StatusNotFound, Detail: r.Method + " " + r.URL.Path})
	}
}

func runInsightCLI(t *testing.T, s http.Handler, args ...string) (int, string, string) {
	t.Helper()
	srv := httptest.NewServer(s)
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "test-token")
	main.ResetJSONOut(t)
	stdout, stderr, restore := main.SwapIO(t)
	code := main.Run(args)
	restore()
	return code, stdout.String(), stderr()
}

func TestInsightSetup(t *testing.T) {
	t.Cleanup(main.SetInsightSetupPoll(time.Millisecond))
	s := &insightSetupServer{}
	setup := []string{"insight", "setup", "--project", "my-site", "--origin", "https://shop.example", "--event", "signup", "--property", "plan"}
	code, out, errOut := runInsightCLI(t, s, append(setup, "--wait", "5s")...)
	if code != 0 || !slices.Equal(s.created, []string{"my-site"}) || !slices.Equal(s.registered.Events, []string{"page_viewed", "signup"}) ||
		!slices.Equal(s.registered.Properties, []string{"path", "referrer", "utm_source", "utm_medium", "utm_campaign", "plan"}) || len(s.keys) != 1 || s.keys[0].Kind != "browser" {
		t.Fatalf("setup = %d %q %q; server %+v", code, out, errOut, s)
	}
	for _, want := range []string{`("gik_p_abcdef")`, "/v1/events", `{ path: location.pathname }`, `gregaleVisit("page_viewed", view)`, "view.referrer", "utm_source", `"back_forward"`, `replace(/^www\./, "")`, `/@|%(25)*40/i`, "Send signup", "First event arrived: page_viewed"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}

	// Again: the project and key are reused, and the key's text is not shown.
	code, out, _ = runInsightCLI(t, s, append(setup, "--json")...)
	var receipt struct {
		ProjectCreated bool   `json:"project_created"`
		KeyReused      bool   `json:"key_reused"`
		Snippet        string `json:"snippet"`
	}
	if err := json.Unmarshal([]byte(out), &receipt); err != nil || code != 0 || receipt.ProjectCreated || !receipt.KeyReused ||
		len(s.created) != 1 || len(s.keys) != 1 || !strings.Contains(receipt.Snippet, "gik_p_abc_YOUR_KEY") {
		t.Fatalf("second setup = %d %s (%v)", code, out, err)
	}

	setup[5] = "https://other.example"
	if code, _, errOut = runInsightCLI(t, s, setup...); code == 0 || !strings.Contains(errOut, "--key-name") {
		t.Fatalf("setup for another origin = %d %q; want a refusal that names --key-name", code, errOut)
	}
	if code, _, _ = runInsightCLI(t, s, "insight", "setup", "--project", "my-site"); code == 0 {
		t.Fatal("setup without --origin accepted")
	}
}

// The key's text is shown once, so no later failure may hide it.
func TestInsightSetupKeepsTheKey(t *testing.T) {
	t.Cleanup(main.SetInsightSetupPoll(time.Millisecond))
	setup := []string{"insight", "setup", "--project", "my-site", "--origin", "https://shop.example"}
	for _, extra := range [][]string{{"--wait", "5s"}, {"--wait", "5s", "--json"}} {
		code, out, errOut := runInsightCLI(t, &insightSetupServer{failFrom: 2}, append(slices.Clone(setup), extra...)...)
		asJSON := slices.Contains(extra, "--json")
		if code == 0 || !strings.Contains(out, "gik_p_abcdef") || strings.Contains(errOut, "setup is complete") == asJSON {
			t.Errorf("failed wait %v = %d %q %q; want the key", extra, code, out, errOut)
		}
	}
	// The events are read before the key exists, not after.
	s := &insightSetupServer{failFrom: 1}
	if code, _, _ := runInsightCLI(t, s, setup...); code == 0 || len(s.keys) != 0 {
		t.Errorf("failed read = %d, keys %+v; want no key", code, s.keys)
	}
}

func TestInsightSetupChecksFirst(t *testing.T) {
	for _, args := range [][]string{
		{"--origin", "shop.example"}, {"--origin", "http://shop.example"}, {"--origin", "https://shop.example", "--event", "Bad Name"},
		{"--origin", "https://shop.example", "--property", "Bad"}, {"--origin", "https://shop.example", "--key-name", "Bad Name"},
		{"--origin", "https://shop.example", "--environment", "staging"},
	} {
		s := &insightSetupServer{}
		if code, _, _ := runInsightCLI(t, s, append([]string{"insight", "setup", "--project", "my-site"}, args...)...); code == 0 || len(s.created) != 0 {
			t.Errorf("%v = %d, created %v; want a refusal before the project", args, code, s.created)
		}
	}
	// What only the API can refuse leaves a project: say so.
	s := &insightSetupServer{refuse: "POST /v1/projects/my-site/environments/production/insights/event-names"}
	if code, _, errOut := runInsightCLI(t, s, "insight", "setup", "--project", "my-site", "--origin", "https://shop.example"); code == 0 || !strings.Contains(errOut, "gregale project rm my-site") {
		t.Errorf("refused plan = %d %q; want how to delete the project", code, errOut)
	}
}

func TestInsightSetupOriginForms(t *testing.T) {
	s := &insightSetupServer{created: []string{"my-site"}, keys: []api.AnalyticsIngestKey{{ID: "k1", Kind: "browser", Name: "website",
		KeyPrefix: "gik_p_abc", AllowedOrigins: []string{"https://shop.example", "https://xn--bcher-kva.example"}}}}
	code, out, errOut := runInsightCLI(t, s, "insight", "setup", "--project", "my-site", "--origin", "https://Shop.example:443/", "--origin", "https://bücher.example")
	if code != 0 || len(s.keys) != 1 {
		t.Fatalf("setup = %d %q %q; want the key reused", code, out, errOut)
	}
	if strings.Contains(out, "toISOString") {
		t.Error("the page script sends the device's clock")
	}
}

func TestInsightSuggestUnit(t *testing.T) {
	s := &insightSetupServer{units: map[string]map[string]int64{
		"subject": {"page_viewed": 1000, "signup": 5}, "customer": {"page_viewed": 5, "signup": 5}}}
	if code, _, _ := runInsightCLI(t, s, "insight", "suggest", "--project", "my-site"); code != 0 || s.funnel.Unit != "subject" {
		t.Errorf("unit = %q; want the visitors", s.funnel.Unit)
	}
	s = &insightSetupServer{units: map[string]map[string]int64{
		"subject": {"page_viewed": 1000}, "customer": {"page_viewed": 5, "order": 2}}}
	if code, _, _ := runInsightCLI(t, s, "insight", "suggest", "--project", "my-site"); code != 0 || s.funnel.Unit != "customer" {
		t.Errorf("unit = %q; want customers, who have two events", s.funnel.Unit)
	}
}

func TestInsightSuggestSaveAgain(t *testing.T) {
	s := &insightSetupServer{units: map[string]map[string]int64{"subject": {"page_viewed": 9}}}
	save := []string{"insight", "suggest", "--project", "my-site", "--save"}
	if code, _, errOut := runInsightCLI(t, s, save...); code != 0 || len(s.saved) != 1 {
		t.Fatalf("first save = %d %q %+v", code, errOut, s.saved)
	}
	s.units["subject"]["signup"] = 3
	code, out, errOut := runInsightCLI(t, s, save...)
	if code != 0 || len(s.saved) != 2 || s.saved[1].Key != "starter-funnel" || !strings.Contains(out, "gregale insight saved delete starter-retention --project my-site") {
		t.Fatalf("second save = %d %q %q %+v", code, out, errOut, s.saved)
	}
}

func TestInsightSuggest(t *testing.T) {
	s := &insightSetupServer{units: map[string]map[string]int64{
		"subject":  {"order": 3, "page_viewed": 90, "signup": 12, "gregale.request": 500, "pricing_viewed": 30},
		"customer": {"order": 3},
	}}
	code, out, errOut := runInsightCLI(t, s, "insight", "suggest", "--project", "my-site", "--save")
	steps := []string{}
	for _, step := range s.funnel.Steps {
		steps = append(steps, step.Event)
	}
	if code != 0 || s.funnel.Unit != "subject" || !slices.Equal(steps, []string{"page_viewed", "pricing_viewed", "signup"}) {
		t.Fatalf("suggest = %d %q %q; funnel %+v", code, out, errOut, s.funnel)
	}
	if len(s.saved) != 2 || s.saved[0].Key != "starter-funnel" || s.saved[1].Retention == nil || s.saved[1].Retention.Start.Event != "page_viewed" {
		t.Fatalf("saved = %+v", s.saved)
	}

	s = &insightSetupServer{units: map[string]map[string]int64{"subject": {"page_viewed": 4}}}
	if code, out, _ = runInsightCLI(t, s, "insight", "suggest", "--project", "my-site"); code != 0 || !strings.Contains(out, "No funnel: a funnel needs a second event") || len(s.saved) != 0 {
		t.Fatalf("one event = %d %q", code, out)
	}
	s = &insightSetupServer{units: map[string]map[string]int64{}}
	if code, out, _ = runInsightCLI(t, s, "insight", "suggest", "--project", "my-site"); code != 0 || !strings.Contains(out, "no events in the last 7 days") {
		t.Fatalf("no events = %d %q", code, out)
	}
}

func TestProjectCreate(t *testing.T) {
	s := &insightSetupServer{}
	code, out, errOut := runInsightCLI(t, s, "project", "create", "my-site")
	if code != 0 || !slices.Equal(s.created, []string{"my-site"}) || !strings.Contains(out, "gregale link my-site") {
		t.Fatalf("create = %d %q %q", code, out, errOut)
	}
	for _, args := range [][]string{{"project", "create"}, {"project", "create", "Bad_Slug"}} {
		if code, _, _ := runInsightCLI(t, s, args...); code == 0 || len(s.created) != 1 {
			t.Errorf("%v accepted", args)
		}
	}
}
