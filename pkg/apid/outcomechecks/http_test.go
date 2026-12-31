// adr: 20261225110748
package outcomechecks

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type fakeApps struct {
	app         state.App
	err         error
	deployments []state.Deployment
	liveErr     error
}

func (f fakeApps) AppByID(context.Context, string) (state.App, error) { return f.app, f.err }
func (f fakeApps) LiveDeployments(context.Context, string) ([]state.Deployment, error) {
	return f.deployments, f.liveErr
}
func (f fakeApps) DeploymentByID(context.Context, string) (state.Deployment, error) {
	return state.Deployment{}, state.ErrNotFound
}

// liveApp is app-1 with a stage beside its production release dep-1.
func liveApp() fakeApps {
	return fakeApps{app: state.App{ID: "app-1", Slug: "shop", Status: state.AppActive}, deployments: []state.Deployment{
		{ID: "dep-stage", AppID: "app-1", Scope: "staging", Status: state.DeployLive, TrafficPercent: 100},
		{ID: "dep-1", AppID: "app-1", Scope: "default", Status: state.DeployLive, TrafficPercent: 100}}}
}

func httpClaim(method, path string, expect api.AgentOutcomeHTTPExpect) agentstore.OutcomeCheckClaim {
	return agentstore.OutcomeCheckClaim{ID: "check-1", AccountID: "acct-1", AppID: "app-1", Open: 5 * time.Second, Params: []string{path},
		Check: api.AgentOutcomeCheck{Name: "published", WithinSec: 60, HTTP: &api.AgentOutcomeHTTPCheck{Method: method, Path: "/reports/{{inputs.day}}", Expect: expect}}}
}

// gateway answers for the app only when the request carries the challenge it
// was told about, as gatewayd does.
type gateway struct {
	app      http.HandlerFunc
	token    string
	expires  time.Time
	unproven bool
	requests []string
}

func (g *gateway) authorize(_ context.Context, appID, deploymentID, token string, expires time.Time) error {
	if appID != "app-1" || deploymentID != "dep-1" {
		return errors.New("a challenge for " + appID + " " + deploymentID)
	}
	g.token, g.expires = token, expires
	return nil
}

func (g *gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.requests = append(g.requests, r.Method+" "+r.URL.RequestURI())
	if r.Header.Get(apihostingreceipt.PlatformSmokeTokenHeader) != g.token || !time.Now().Before(g.expires) {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	w.Header().Set(apihostingreceipt.ServedDeploymentHeader, "dep-1")
	if !g.unproven {
		w.Header().Set(apihostingreceipt.ServedResponseHeader, apihostingreceipt.CandidateResponseProof("dep-1", g.token))
	}
	g.app(w, r)
}

func (g *gateway) check(t *testing.T, apps Apps, c agentstore.OutcomeCheckClaim) agentstore.OutcomeCheckVerdict {
	t.Helper()
	server := httptest.NewServer(g)
	defer server.Close()
	return only(t, Worker{HTTP: &HTTP{Apps: apps, Authorize: g.authorize, URL: func(string) string { return server.URL }}}, c)
}

func answer(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

func TestHTTPVerdicts(t *testing.T) {
	const text = "alice@example.com"
	published := api.AgentOutcomeHTTPExpect{Status: []int{200}, JSON: map[string]json.RawMessage{"/state": json.RawMessage(`"published"`)}}
	with := func(edit func(*fakeApps)) fakeApps {
		apps := liveApp()
		edit(&apps)
		return apps
	}
	pending := func(code string) agentstore.OutcomeCheckVerdict {
		return agentstore.OutcomeCheckVerdict{State: "pending", Code: code, Retry: 5 * time.Second}
	}
	for name, tc := range map[string]struct {
		gateway gateway
		apps    fakeApps
		last    bool
		want    agentstore.OutcomeCheckVerdict
		message string
		sent    bool
	}{
		"holds":         {gateway: gateway{app: answer(200, `{"state":"published"}`)}, apps: liveApp(), want: agentstore.OutcomeCheckVerdict{State: "passed"}, sent: true},
		"not yet":       {gateway: gateway{app: answer(200, `{"state":"`+text+`"}`)}, apps: liveApp(), want: pending("not_met"), message: `json "/state" is a different string`, sent: true},
		"not in time":   {gateway: gateway{app: answer(404, text)}, apps: liveApp(), last: true, want: agentstore.OutcomeCheckVerdict{State: "failed", Code: "not_met"}, message: "status 404 is not one of [200]", sent: true},
		"a redirect":    {gateway: gateway{app: func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/login", http.StatusFound) }}, apps: liveApp(), want: pending("not_met"), message: "status 302", sent: true},
		"a huge answer": {gateway: gateway{app: answer(200, `"`+strings.Repeat("a", 1<<20)+`"`)}, apps: liveApp(), want: pending("not_met"), message: "body exceeds", sent: true},
		"another answer": {gateway: gateway{app: answer(200, `{"state":"published"}`), unproven: true}, apps: liveApp(), last: true, want: pending("check_unavailable"),
			message: "could not be reached", sent: true},
		"no release":      {apps: with(func(a *fakeApps) { a.deployments = a.deployments[:1] }), want: pending("not_met"), message: "no live deployment"},
		"a deleted app":   {apps: with(func(a *fakeApps) { a.app.Status = state.AppDeleted }), last: true, want: agentstore.OutcomeCheckVerdict{State: "failed", Code: "not_met"}, message: "no live deployment"},
		"an unknown app":  {apps: fakeApps{err: state.ErrNotFound}, want: pending("not_met"), message: "no live deployment"},
		"an internal app": {apps: with(func(a *fakeApps) { a.app.Visibility = api.AppVisibilityInternal }), want: agentstore.OutcomeCheckVerdict{State: "failed", Code: "app_not_public"}, message: "internal"},
		"lookup fails":    {apps: fakeApps{err: errors.New("down")}, last: true, want: pending("check_unavailable"), message: "the app could not be looked up"},
		"releases fail":   {apps: with(func(a *fakeApps) { a.liveErr = errors.New("down") }), last: true, want: pending("check_unavailable"), message: "live deployment could not be looked up"},
	} {
		t.Run(name, func(t *testing.T) {
			c := httpClaim("", "/reports/26%20dec?full=1", published)
			c.LastTry = tc.last
			got := tc.gateway.check(t, tc.apps, c)
			if !strings.Contains(got.Message, tc.message) || strings.Contains(got.Message, text) {
				t.Errorf("message %q, want %q without response text", got.Message, tc.message)
			}
			got.Message = ""
			if got != tc.want {
				t.Errorf("verdict %+v, want %+v", got, tc.want)
			}
			// One request per try: the app is asked for nothing else.
			if sent := strings.Join(tc.gateway.requests, ", "); tc.sent && sent != "GET /reports/26%20dec?full=1" || !tc.sent && sent != "" {
				t.Errorf("sent %q", sent)
			}
		})
	}
}

func TestHTTPChecksCanSendHEAD(t *testing.T) {
	g := gateway{app: answer(204, "")}
	if got := g.check(t, liveApp(), httpClaim("head", "/", api.AgentOutcomeHTTPExpect{})); got.State != api.AgentOutcomeCheckPassed || g.requests[0] != "HEAD /" {
		t.Fatalf("%v: %+v", g.requests, got)
	}
}

func TestUnpublishedChallengeIsUnavailable(t *testing.T) {
	h := &HTTP{Apps: liveApp(), URL: func(string) string { return "http://127.0.0.1:1" },
		Authorize: func(context.Context, string, string, string, time.Time) error { return errors.New("down") }}
	if got := only(t, Worker{HTTP: h}, httpClaim("", "/", api.AgentOutcomeHTTPExpect{})); got.Code != api.AgentOutcomeCodeUnavailable {
		t.Fatalf("%+v", got)
	}
}

// An app that is too slow does not hold yet; a gateway that never let the
// request through says nothing about the app.
func TestSlowAppAndRefusingGateway(t *testing.T) {
	for name, tc := range map[string]struct {
		transport http.RoundTripper
		code      string
	}{
		"slow app": {roundTrip(func(r *http.Request) (*http.Response, error) { <-r.Context().Done(); return nil, r.Context().Err() }), api.AgentOutcomeCodeNotMet},
		"refusing gateway": {roundTrip(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusServiceUnavailable, Header: http.Header{}, Body: http.NoBody}, nil
		}), api.AgentOutcomeCodeUnavailable},
		"lost gateway": {roundTrip(func(*http.Request) (*http.Response, error) { return nil, errors.New("connection refused") }), api.AgentOutcomeCodeUnavailable},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				g := &gateway{}
				h := &HTTP{Apps: liveApp(), Authorize: g.authorize, URL: func(string) string { return "http://shop.test" }, transport: tc.transport}
				started := time.Now()
				got := only(t, Worker{HTTP: h}, httpClaim("", "/", api.AgentOutcomeHTTPExpect{}))
				if got.State != api.AgentOutcomeCheckPending || got.Code != tc.code || time.Since(started) > httpTimeout {
					t.Fatalf("after %s: %+v", time.Since(started), got)
				}
			})
		})
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
