package main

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
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	basemw "github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/statetest"
	"github.com/onebox-faas/faas/pkg/wire"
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
	rows := []*vmmdpb.LogsResponse{
		{WrittenAt: timestamppb.New(start.Add(-time.Nanosecond)), Line: "before"},
		{WrittenAt: timestamppb.New(start), Line: "start", Level: "error"},
		{WrittenAt: timestamppb.New(start.Add(time.Second)), Line: "inside"},
		{WrittenAt: timestamppb.New(window.end), Line: "end"},
	}
	for _, tc := range []struct {
		name, reason string
		limit, count int
		add          []*vmmdpb.LogsResponse
		complete     bool
	}{
		{"exact", "retained_snapshot_read", 2, 2, nil, true},
		{"truncated", "line_limit", 1, 1, nil, false},
		{"gap", "target_log_gap", 2, 2, []*vmmdpb.LogsResponse{{IsGap: true}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := window
			w.limit = tc.limit
			out := newLogWindowReceipt(w)
			collectLogWindow(&fakeLogStream{lines: append(append([]*vmmdpb.LogsResponse{}, rows...), tc.add...)}, w, &out)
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
	collectLogWindow(&fakeLogStream{}, window, &out)
	if !out.Complete || len(out.Lines) != 0 {
		t.Fatalf("empty ring was not complete: %+v", out)
	}
	out = newLogWindowReceipt(window)
	collectLogWindow(&fakeLogStream{end: status.Error(codes.NotFound, "missing ring")}, window, &out)
	if out.Complete || out.Reason != "target_coverage_unknown" {
		t.Fatalf("missing ring reported as complete: %+v", out)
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
	now := time.Unix(1700000000, 0).UTC()
	target := uuid.NewString()
	otherInstance := uuid.NewString()
	vmmd := &logWindowTestNode{profile: wire.LogWindowProfile, frames: []*vmmdpb.LogsResponse{{WrittenAt: timestamppb.New(now), Line: "expected marker"}}}
	logs := &AppLogsHandler{
		Auth: authmw.New(store, nil, nil, nil, nil, basemw.NewLimiter(basemw.AuthLimitConfig{}), nil),
		Store: statetest.NewStore(windowInstanceFixture{Store: store, rows: map[string]state.Instance{
			target:        {ID: target, AppID: app.ID, State: "running", NodeID: "node"},
			otherInstance: {ID: otherInstance, AppID: other.ID, State: "running", NodeID: "node"},
		}}),
		WindowNodes: vmmd,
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
					"end":   {now.Add(time.Second).Format(time.RFC3339Nano)}}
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
	if len(vmmd.requests) != 1 {
		t.Fatalf("expected one vmmd read for the authorized instance, got %d", len(vmmd.requests))
	}
	req := vmmd.requests[0]
	if req.GetInstance() != target || req.Follow == nil || req.GetFollow() ||
		req.GetSinceSeq() != 0 || !req.GetSinceWrittenAt().AsTime().Equal(now.Add(-5*time.Second)) || vmmd.end != now.Add(time.Second).Format(time.RFC3339Nano) {
		t.Fatalf("unexpected vmmd request: %+v", req)
	}
}

type windowInstanceFixture struct {
	Store state.Store
	rows  map[string]state.Instance
}

func (s windowInstanceFixture) InstanceByID(_ context.Context, id string) (state.Instance, error) {
	if row, ok := s.rows[id]; ok {
		return row, nil
	}
	return state.Instance{}, state.ErrNotFound
}

type logWindowTestNode struct {
	vmmdpb.VmmdClient
	requests     []*vmmdpb.LogsRequest
	end, profile string
	frames       []*vmmdpb.LogsResponse
}

func (n *logWindowTestNode) ClientFor(context.Context, string) (vmmdpb.VmmdClient, io.Closer, bool) {
	return n, io.NopCloser(strings.NewReader("")), true
}
func (n *logWindowTestNode) Logs(ctx context.Context, req *vmmdpb.LogsRequest, _ ...grpc.CallOption) (vmmdpb.Vmmd_LogsClient, error) {
	n.requests = append(n.requests, req)
	if md, ok := metadata.FromOutgoingContext(ctx); ok {
		if ends := md.Get(wire.LogWindowEndMetadata); len(ends) == 1 {
			n.end = ends[0]
		}
	}
	return &logWindowTestStream{fakeLogStream: fakeLogStream{lines: n.frames}, profile: n.profile}, nil
}

type logWindowTestStream struct {
	fakeLogStream
	profile string
}

func (s *logWindowTestStream) Header() (metadata.MD, error) {
	if s.profile == "" {
		return nil, nil
	}
	return metadata.Pairs(wire.LogWindowProfileMetadata, s.profile), nil
}

func TestAppLogWindowCannotTrustOldNodeEOF(t *testing.T) {
	now := time.Now()
	id := uuid.New()
	window := appLogWindow{instance: id, start: now.Add(-time.Minute), end: now, limit: 10}
	for _, tc := range []struct {
		name, profile, want string
		frames              []*vmmdpb.LogsResponse
	}{
		{name: "old node", want: "upstream_window_unsupported"},
		{name: "replacement ring", profile: wire.LogWindowProfile, want: "ring_coverage_unknown", frames: []*vmmdpb.LogsResponse{{IsGap: true, GapReason: "ring_coverage_unknown"}}},
		{name: "worker clock behind", profile: wire.LogWindowProfile, want: "window_not_closed", frames: []*vmmdpb.LogsResponse{{IsGap: true, GapReason: "window_not_closed"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := newLogWindowReceipt(window)
			h := AppLogsHandler{WindowNodes: &logWindowTestNode{profile: tc.profile, frames: tc.frames}}
			h.readLogWindow(t.Context(), state.Instance{ID: id.String(), NodeID: "node"}, window, &out)
			if out.Complete || out.Reason != tc.want {
				t.Fatalf("unexpected receipt: %+v", out)
			}
		})
	}
}
