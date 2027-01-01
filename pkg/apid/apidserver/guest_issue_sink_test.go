//go:build !no_pg

package apidserver

// adr: 20261223211542 — captured events are recorded like SDK events, and
// only while the setting, plan and flag all allow it.

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/receivers"
	"github.com/onebox-faas/faas/pkg/platformflags"
)

func releaseIssueAutoCapture(t *testing.T, s *server, on bool) {
	t.Helper()
	if s.runtimeConfig == nil {
		s.runtimeConfig = newRuntimeConfigManager(nil)
	}
	value, err := json.Marshal(platformflags.Definition{Enabled: on, Default: on})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.platformFlags().Apply(platformflags.ConfigKey(platformflags.IssueAutoCapture), value, time.Now().UnixNano()); err != nil {
		t.Fatal(err)
	}
}

func TestGuestIssueSink(t *testing.T) {
	e := setupPGHandler(t, api.PlanHobby)
	ctx := t.Context()
	app := seedPGApp(t, e, "auto-capture")
	dep := issueSeedDeployment(t, e, app, 1)
	sink := guestIssueSink{s: e.s}
	from := receivers.GuestIssueIdentity{AccountID: e.acct.ID, AppID: app.ID, DeploymentID: dep.ID}
	event := func() api.IssueEvent {
		return api.IssueEvent{EventID: uuid.NewString(), OccurredAt: time.Now().UTC(), ExceptionType: "TypeError", Message: "boom",
			Route: "/items/:id", HTTPStatus: 500, RequestID: "req-1", SourceKind: "exception", GroupingStrategy: "cause-chain-v1", FrameOrder: "newest-first",
			Frames: []api.IssueFrame{{File: "/app/server.js", Function: "handler", Line: 3, InApp: true}}}
	}
	setCapture := func(value string) {
		t.Helper()
		if r := e.do(t, http.MethodPatch, "/v1/apps/"+app.Slug, map[string]any{"issue_capture": value}, nil); r.Code != http.StatusOK {
			t.Fatalf("set issue_capture %q: %d %s", value, r.Code, r.Body)
		}
	}
	refuses := func(name string, from receivers.GuestIssueIdentity, in api.IssueEvent, want error) {
		t.Helper()
		if err := sink.RecordGuestIssue(ctx, from, in); !errors.Is(err, want) {
			t.Fatalf("%s: %v, want %v", name, err, want)
		}
	}

	releaseIssueAutoCapture(t, e.s, true)
	refuses("never chosen", from, event(), receivers.ErrGuestIssueDisabled)
	if r := e.do(t, http.MethodPatch, "/v1/apps/"+app.Slug, map[string]any{"issue_capture": "maybe"}, nil); r.Code/100 != 4 {
		t.Fatalf("unknown value accepted: %d", r.Code)
	}
	setCapture(api.IssueCaptureAuto)

	in := event()
	for range 2 { // a restored snapshot sends its events again
		if err := sink.RecordGuestIssue(ctx, from, in); err != nil {
			t.Fatal(err)
		}
	}
	var events int
	var deployment string
	if err := e.pool.QueryRow(ctx, `SELECT count(*), min(deployment_id::text) FROM issue_events WHERE app_id = $1`, app.ID).Scan(&events, &deployment); err != nil {
		t.Fatal(err)
	}
	if events != 1 || deployment != dep.ID {
		t.Fatalf("recorded %d events under %s", events, deployment)
	}

	other := seedPGApp(t, e, "auto-capture-other")
	refuses("another account", receivers.GuestIssueIdentity{AccountID: uuid.NewString(), AppID: app.ID, DeploymentID: dep.ID}, event(), receivers.ErrGuestIssueDisabled)
	refuses("another app's deployment", receivers.GuestIssueIdentity{AccountID: e.acct.ID, AppID: app.ID, DeploymentID: issueSeedDeployment(t, e, other, 2).ID}, event(), receivers.ErrGuestIssueInvalid)
	forged := event()
	forged.SourceKind = "runtime"
	refuses("platform source kind", from, forged, receivers.ErrGuestIssueInvalid)
	releaseIssueAutoCapture(t, e.s, false)
	refuses("flag off", from, event(), receivers.ErrGuestIssueDisabled)
	releaseIssueAutoCapture(t, e.s, true)
	setCapture(api.IssueCaptureOff)
	refuses("turned off", from, event(), receivers.ErrGuestIssueDisabled)
}

func TestNewAppsStartWithIssueCapture(t *testing.T) {
	for _, tc := range []struct {
		name     string
		plan     api.Plan
		released bool
		body     map[string]any
		want     string
	}{
		{"released", api.PlanHobby, true, map[string]any{}, api.IssueCaptureAuto},
		{"chosen off", api.PlanHobby, true, map[string]any{"issue_capture": "off"}, api.IssueCaptureOff},
		{"dark", api.PlanHobby, false, map[string]any{}, ""},
		{"Free has no Issues", api.PlanFree, true, map[string]any{}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := setupPGHandler(t, tc.plan)
			releaseIssueAutoCapture(t, e.s, tc.released)
			tc.body["slug"] = "capture-default"
			r := e.do(t, http.MethodPost, "/v1/apps", tc.body, nil)
			if r.Code != http.StatusCreated {
				t.Fatalf("create: %d %s", r.Code, r.Body)
			}
			var created api.AppResponse
			if err := json.Unmarshal(r.Body.Bytes(), &created); err != nil {
				t.Fatal(err)
			}
			stored, err := e.store.AppBySlug(t.Context(), "capture-default")
			if err != nil {
				t.Fatal(err)
			}
			if got := created.EffectiveLimits.IssueCapture; got != tc.want || stored.Manifest.IssueCapture != tc.want {
				t.Fatalf("issue_capture = %q, stored %q, want %q", got, stored.Manifest.IssueCapture, tc.want)
			}
		})
	}
}

// The issue list suggests capture only to an owner who never chose and has an
// open HTTP 5xx issue.
func TestIssueListSuggestsCapture(t *testing.T) {
	e := setupPGHandler(t, api.PlanHobby)
	app := seedPGApp(t, e, "capture-suggest")
	open5xx := api.Issue{State: "open", Title: "HTTP 500 on GET /orders"}
	auto, off := api.IssueCaptureAuto, api.IssueCaptureOff
	releaseIssueAutoCapture(t, e.s, true)
	for name, tc := range map[string]struct {
		setting string
		issues  []api.Issue
		want    bool
	}{
		"never chose": {"", []api.Issue{open5xx}, true},
		"auto":        {auto, []api.Issue{open5xx}, false},
		"off":         {off, []api.Issue{open5xx}, false},
		"no issues":   {"", nil, false},
		"resolved":    {"", []api.Issue{{State: "resolved", Title: open5xx.Title}}, false},
		"exception":   {"", []api.Issue{{State: "open", Title: "TypeError: boom"}}, false},
	} {
		app.Manifest.IssueCapture = tc.setting
		if got := e.s.issueAutomaticCapture(app, e.acct, tc.issues); got == nil || got.Setting != tc.setting || got.Suggested != tc.want {
			t.Errorf("%s: %+v", name, got)
		}
	}
	list := func() api.ListIssuesResponse {
		t.Helper()
		r := e.do(t, http.MethodGet, "/v1/apps/"+app.Slug+"/issues", nil, nil)
		var out api.ListIssuesResponse
		if err := json.Unmarshal(r.Body.Bytes(), &out); r.Code != http.StatusOK || err != nil {
			t.Fatalf("list: %d %s", r.Code, r.Body)
		}
		return out
	}
	if got := list().AutomaticCapture; got == nil || got.Setting != "" || got.Suggested {
		t.Fatalf("released: %+v", got)
	}
	releaseIssueAutoCapture(t, e.s, false)
	if got := list().AutomaticCapture; got != nil {
		t.Fatalf("not released: %+v", got)
	}
}

// A route app carries its source app's choice: splitting a route off an app
// that never opted in must not start sending its errors.
func TestRouteSplitKeepsIssueCaptureChoice(t *testing.T) {
	e := setupPGHandler(t, api.PlanPro)
	releaseIssueAutoCapture(t, e.s, true)
	for _, tc := range []struct{ name, chosen, want string }{
		{"never", "", api.IssueCaptureOff},
		{"off", api.IssueCaptureOff, api.IssueCaptureOff},
		{"auto", api.IssueCaptureAuto, api.IssueCaptureAuto},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := seedPGApp(t, e, "split-source-"+tc.name)
			source.Manifest.IssueCapture = tc.chosen
			app, problem := routeSplitHost{s: e.s}.CreateApp(t.Context(), e.acct, source, "split-route-"+tc.name, 256)
			if problem != nil {
				t.Fatalf("create route app: %+v", problem)
			}
			if app.Manifest.IssueCapture != tc.want {
				t.Fatalf("issue_capture = %q, want %q", app.Manifest.IssueCapture, tc.want)
			}
		})
	}
}
