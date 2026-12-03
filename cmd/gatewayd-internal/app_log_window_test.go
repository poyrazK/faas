package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	basemw "github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/scheddgrpc"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestAppLogWindowRequiresExactBoundedRange(t *testing.T) {
	now := time.Date(2026, 12, 3, 8, 0, 0, 0, time.UTC)
	instance := uuid.NewString()
	base := url.Values{"window": {"1"}, "instance": {instance}, "start": {"2026-12-03T07:58:00Z"}, "end": {"2026-12-03T08:00:00Z"}}
	for _, tc := range []struct {
		key   string
		value []string
		want  bool
	}{
		{"limit", []string{"2"}, true},
		{"start", nil, false},
		{"start", []string{"2026-12-03T06:59:00Z"}, false},
		{"end", []string{"2026-12-03T08:01:00Z"}, false},
		{"end", []string{"2026-12-03T07:58:00Z"}, false},
		{"instance", []string{"not-an-id"}, false},
		{"archive", []string{"1"}, false},
		{"follow", []string{"1"}, false},
		{"limit", []string{"501"}, false},
		{"limit", []string{"2", "3"}, false},
	} {
		t.Run(tc.key+strings.Join(tc.value, ","), func(t *testing.T) {
			q := url.Values{}
			for k, v := range base {
				q[k] = v
			}
			q[tc.key] = tc.value
			_, ok := parseAppLogWindow(httptest.NewRequest(http.MethodGet, "/?"+q.Encode(), nil), now)
			if ok != tc.want {
				t.Fatalf("accepted %v: %v, want %v", q, ok, tc.want)
			}
		})
	}
}

func TestAppLogWindowReturnsOnlyTargetAndHalfOpenInterval(t *testing.T) {
	start := time.Now().Add(-time.Minute).UTC()
	id := uuid.New()
	window := appLogWindow{instance: id, start: start, end: start.Add(30 * time.Second), limit: 2}
	rows := []scheddgrpc.LogFrame{
		{InstanceID: id.String(), WrittenAt: start.Add(-time.Nanosecond), Line: "before"},
		{InstanceID: id.String(), WrittenAt: start, Line: "start", Level: "error"},
		{InstanceID: uuid.NewString(), WrittenAt: start, Line: "other"},
		{InstanceID: id.String(), WrittenAt: start.Add(time.Second), Line: "inside"},
		{InstanceID: id.String(), WrittenAt: window.end, Line: "end"},
	}
	for _, tc := range []struct {
		name, reason string
		limit, count int
		add          []scheddgrpc.LogFrame
		complete     bool
	}{
		{"exact", "retained_snapshot_read", 2, 2, nil, true},
		{"truncated", "line_limit", 1, 1, nil, false},
		{"gap", "target_log_gap", 2, 2, []scheddgrpc.LogFrame{{InstanceID: id.String(), IsGap: true}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := window
			w.limit = tc.limit
			out := newLogWindowReceipt(w)
			collectLogWindow(&replayLogStream{frames: append(append([]scheddgrpc.LogFrame{}, rows...), tc.add...)}, w, &out)
			if out.Complete != tc.complete || out.Reason != tc.reason || len(out.Lines) != tc.count ||
				out.Lines[0].Message != "start" || out.Counts["error"] != 1 {
				t.Fatalf("unexpected receipt: %+v", out)
			}
			if tc.count > 1 && (out.Lines[1].Message != "inside" || out.Counts["unknown"] != 1) {
				t.Fatalf("unexpected second line: %+v", out)
			}
		})
	}
	out := newLogWindowReceipt(window)
	collectLogWindow(&replayLogStream{}, window, &out)
	if out.Complete || out.Reason != "target_coverage_unknown" {
		t.Fatalf("unknown coverage reported as complete: %+v", out)
	}
}

func TestAppLogWindowOIDCBoundaries(t *testing.T) {
	store := state.NewMemStore()
	acct, err := store.CreateAccount(t.Context(), "ci-window@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	newApp := func(slug string) state.App {
		t.Helper()
		app, err := store.CreateApp(t.Context(), state.App{AccountID: acct.ID, Slug: slug, Type: state.AppTypeApp, Status: state.AppActive})
		if err != nil {
			t.Fatal(err)
		}
		return app
	}
	app, other := newApp("window-app"), newApp("other-window-app")
	plain, hash, err := api.GenerateOIDCKey()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.InsertOIDCExchangedToken(t.Context(), &state.OIDCExchangedToken{
		AccountID: acct.ID, AppID: app.ID, TokenHash: hash, ExpiresAt: time.Now().Add(time.Minute),
		Scopes: []string{api.ScopeLogsWindowRead},
	}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	target := uuid.NewString()
	otherInstance := uuid.NewString()
	logs := &AppLogsHandler{
		Auth: authmw.New(store, nil, nil, nil, nil, basemw.NewLimiter(basemw.AuthLimitConfig{}), nil),
		Store: windowInstanceFixture{Store: store, rows: map[string]state.Instance{
			target:        {ID: target, AppID: app.ID, State: "running", NodeID: "node"},
			otherInstance: {ID: otherInstance, AppID: other.ID, State: "running", NodeID: "node"},
		}},
		ScheddFor: &fixedScheddResolver{c: &controllableScheddClient{stream: &replayLogStream{
			frames: []scheddgrpc.LogFrame{
				{InstanceID: otherInstance, WrittenAt: now.Add(-3 * time.Second), Line: "private sibling"},
				{InstanceID: target, WrittenAt: now.Add(-3 * time.Second), Line: "expected marker"},
			},
		}}},
	}
	mux := http.NewServeMux()
	mux.Handle("GET /v1/apps/{slug}/logs", &appLogsDispatcher{live: logs})
	mux.HandleFunc("POST /v1/apps/{slug}/deployments", logs.Auth.RequireSession(func(w http.ResponseWriter, _ *http.Request, _ state.Account) {
		t.Error("log token entered deployment handler")
		w.WriteHeader(http.StatusNoContent)
	}))
	for _, tc := range []struct {
		name, method, slug, instance, suffix string
		code                                 int
	}{
		{"own window", http.MethodGet, app.Slug, target, "", 200},
		{"other app", http.MethodGet, other.Slug, target, "", 404},
		{"other instance", http.MethodGet, app.Slug, otherInstance, "", 404},
		{"mixed mode", http.MethodGet, app.Slug, target, "&archive=1", 400},
		{"tail", http.MethodGet, app.Slug, "", "?follow=1", 403},
		{"deploy", http.MethodPost, app.Slug, "", "", 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := "/v1/apps/" + tc.slug + "/logs" + tc.suffix
			if tc.instance != "" {
				q := url.Values{"window": {"1"}, "instance": {tc.instance},
					"start": {now.Add(-5 * time.Second).Format(time.RFC3339Nano)},
					"end":   {now.Add(-time.Second).Format(time.RFC3339Nano)}}
				path = "/v1/apps/" + tc.slug + "/logs?" + q.Encode() + tc.suffix
			} else if tc.method == http.MethodPost {
				path = "/v1/apps/" + tc.slug + "/deployments"
			}
			req := httptest.NewRequest(tc.method, path, nil)
			req.Header.Set("Authorization", "Bearer "+plain)
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)
			if w.Code != tc.code {
				t.Fatalf("status %d, want %d: %s", w.Code, tc.code, w.Body)
			}
			if tc.code == http.StatusOK {
				var out logWindowReceipt
				if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || !out.Complete ||
					len(out.Lines) != 1 || out.Lines[0].Message != "expected marker" {
					t.Fatalf("bad window: %+v, err=%v", out, err)
				}
			}
		})
	}
}

type windowInstanceFixture struct {
	state.Store
	rows map[string]state.Instance
}

func (s windowInstanceFixture) InstanceByID(_ context.Context, id string) (state.Instance, error) {
	if row, ok := s.rows[id]; ok {
		return row, nil
	}
	return state.Instance{}, state.ErrNotFound
}
