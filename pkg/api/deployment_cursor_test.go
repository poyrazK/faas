package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestDeploymentCursorProgress(t *testing.T) {
	at := time.Date(2026, 12, 15, 3, 4, 5, 123456789, time.UTC)
	first := "99999999-9999-4999-8999-999999999999"
	second := "11111111-1111-4111-8111-111111111111"
	before := DeploymentCursor(at, first)
	key, err := ParseDeploymentCursor(before)
	if err != nil || key.CreatedAt != at || key.ID != first {
		t.Fatalf("bad round trip: %v, %v", key, err)
	}
	for _, raw := range []string{"d1.", "d1.invalid", before + "\n", strings.Repeat("x", 257), DeploymentCursor(at, "bad"), DeploymentCursor(time.Time{}, first), "not-a-time"} {
		if _, err := ParseDeploymentCursor(raw); err == nil {
			t.Errorf("invalid cursor accepted %q", raw)
		}
	}
	for _, tc := range []struct {
		name  string
		at    time.Time
		id    string
		valid bool
	}{
		{"lower_tie", at, second, true}, {"repeated", at, first, false}, {"higher_tie", at, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", false},
		{"newer", at.Add(time.Nanosecond), second, false}, {"older", at.Add(-time.Nanosecond), first, true},
		{"wrong_id", at, second, false}, {"wrong_timestamp", at, second, false}, {"missing_items", at, second, false}, {"downgrade", at, second, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page := DeploymentListResponse{Items: []DeploymentResponse{{ID: tc.id}}, NextBefore: tc.at.Format(time.RFC3339Nano), NextCursor: DeploymentCursor(tc.at, tc.id)}
			switch tc.name {
			case "wrong_id":
				page.Items[0].ID = first
			case "wrong_timestamp":
				page.NextBefore = at.Format(time.RFC3339)
			case "missing_items":
				page.Items = nil
			case "downgrade":
				page.NextCursor = ""
			}
			got, err := page.Continuation(before)
			if tc.valid != (err == nil) || tc.valid && got != page.NextCursor {
				t.Fatalf("continuation %q, %v", got, err)
			}
		})
	}
}

func TestDeploymentCursorLegacyProgress(t *testing.T) {
	const before = "2026-12-17T00:00:00Z"
	for _, next := range []string{before, "2026-12-17T01:00:00+01:00", "2026-12-17T00:00:00.000Z", "2026-12-17T00:00:00.000000001Z"} {
		if _, err := (DeploymentListResponse{NextBefore: next}).Continuation(before); !errors.Is(err, errDeploymentCursor) {
			t.Errorf("accepted non-decreasing legacy cursor %q: %v", next, err)
		}
	}
	const older = "2026-12-17T00:59:59.999999999+01:00"
	if got, err := (DeploymentListResponse{NextBefore: older}).Continuation(before); err != nil || got != older {
		t.Fatalf("lost older boundary: %q, %v", got, err)
	}
}

func TestDeploymentCursorWalkersRejectCycles(t *testing.T) {
	for _, tc := range []struct{ name, first, second string }{
		{"timestamps", "2026-12-17T00:00:00Z", "2026-12-16T00:00:00Z"},
		{"opaque", "page-a", "page-b"},
	} {
		for _, endpoint := range []string{"account", "app"} {
			t.Run(tc.name+"/"+endpoint, func(t *testing.T) {
				var calls atomic.Int32
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if calls.Add(1) > 3 {
						t.Error("walk followed a cycle")
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					next := tc.first
					if r.URL.Query().Get("before") == tc.first {
						next = tc.second
					}
					_ = json.NewEncoder(w).Encode(DeploymentListResponse{
						Items: []DeploymentResponse{{ID: next}}, NextBefore: next,
					})
				}))
				defer server.Close()
				client := NewClient(server.URL, "fp_test")
				var rows []DeploymentResponse
				var err error
				if endpoint == "account" {
					rows, err = client.ListDeploymentsAll(t.Context())
				} else {
					rows, err = client.ListAppDeploymentsAll(t.Context(), "alpha")
				}
				if !errors.Is(err, errDeploymentCursor) || calls.Load() != 3 || len(rows) != 2 {
					t.Fatalf("calls=%d rows=%d err=%v", calls.Load(), len(rows), err)
				}
			})
		}
	}
}

func TestDeploymentCursorWalkers(t *testing.T) {
	stamp := time.Date(2026, 12, 2, 3, 4, 5, 123456789, time.UTC)
	ids := []string{strings.Repeat("b", 32), strings.Repeat("a", 32)}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p DeploymentListResponse
		switch r.URL.Query().Get("before") {
		case "":
			p.Items = []DeploymentResponse{{ID: ids[0]}}
			p.NextBefore = stamp.Format(time.RFC3339Nano)
			p.NextCursor = DeploymentCursor(stamp, ids[0])
		case DeploymentCursor(stamp, ids[0]):
			p.Items = []DeploymentResponse{{ID: ids[1]}}
		default:
			t.Error("walker lost the tie-breaker")
			w.WriteHeader(400)
			return
		}
		_ = json.NewEncoder(w).Encode(p)
	}))
	defer server.Close()
	c := NewClient(server.URL, "fp_test")
	for _, account := range []bool{true, false} {
		var rows []DeploymentResponse
		var err error
		if account {
			rows, err = c.ListDeploymentsAll(t.Context())
		} else {
			rows, err = c.ListAppDeploymentsAll(t.Context(), "alpha")
		}
		if err != nil || len(rows) != 2 || rows[0].ID != ids[0] || rows[1].ID != ids[1] {
			t.Fatalf("account=%v: %v, %v", account, rows, err)
		}
	}
}

func TestDeploymentCursorCommitRequest(t *testing.T) {
	sha := strings.Repeat("a", 40)
	before := DeploymentCursor(time.Now(), strings.Repeat("c", 32))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/v1/apps/alpha/deployments" || q.Get("commit_sha") != sha || q.Get("before") != before || q.Get("snapshot") != "ds1.example" || q.Get("limit") != "25" || len(q) != 4 {
			t.Error("wrong app, filter or continuation")
		}
		_ = json.NewEncoder(w).Encode(DeploymentListResponse{Items: []DeploymentResponse{}, Snapshot: "ds1.example"})
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "fp_test")
	if p, err := c.ListAppDeploymentHistoryByCommit(t.Context(), "alpha", sha, before, "ds1.example", 25); err != nil || p.Snapshot != "ds1.example" {
		t.Fatalf("unexpected response: %v", err)
	}
	for _, invalid := range []string{"", sha[:7], strings.ToUpper(sha)} {
		if _, err := c.ListAppDeploymentHistoryByCommit(t.Context(), "alpha", invalid, "", "", 25); err == nil {
			t.Fatal("invalid SHA accepted")
		}
	}
}

func TestDeploymentHistoryFilters(t *testing.T) {
	const low = "2026-12-16T12:00:00.123456789+03:00"
	const utc = "2026-12-16T09:00:00.123456789Z"
	for _, bad := range []string{"yesterday", low + " ", "2026-12-16T09:00:00", utc[:29] + "1Z", "2026-12-16T00:00:00+24:00", "2026-12-16T09:00:00.123456790Z"} {
		if _, err := NewDeploymentHistoryFilter("", "", "", bad, utc); err == nil {
			t.Fatalf("accepted invalid or reversed since %q", bad)
		}
	}
	for _, status := range []string{"pending", "building", "imaging", "snapshotting", "live", "failed", "superseded", "cancelled", "built"} {
		if _, err := NewDeploymentHistoryFilter("", status, "default", "", ""); err != nil {
			t.Fatal(err)
		}
	}
	for _, bad := range []DeploymentHistoryFilter{{Status: "FAILED"}, {Environment: "__all__"}, {Environment: " production"}, {CommitSHA: "abc"}} {
		if bad.Validate() == nil {
			t.Fatal("invalid selector accepted")
		}
	}
	sha := strings.Repeat("a", 40)
	f, err := NewDeploymentHistoryFilter(sha, "failed", "production", low, utc)
	if err != nil || f.Since != f.Until {
		t.Fatalf("inclusive point filter: %v", err)
	}
	if (DeploymentHistoryFilter{CommitSHA: sha}).Binding() != sha || (DeploymentHistoryFilter{}).Binding() != "" {
		t.Fatal("legacy snapshot binding changed")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("since") != utc || q.Get("until") != utc || q.Get("environment") != "production" || q.Get("status") != "failed" || q.Get("commit_sha") != sha || q.Get("limit") != "2" || q.Get("snapshot") != "start" {
			t.Error("lost filter or pagination")
		}
		_ = json.NewEncoder(w).Encode(DeploymentListResponse{Items: []DeploymentResponse{}, FiltersApplied: q.Get("before") == ""})
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "fp_test")
	if _, err := c.ListFilteredAppDeploymentHistory(t.Context(), "alpha", f, "", "start", 2); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ListFilteredAppDeploymentHistory(t.Context(), "alpha", f, utc, "start", 2); !errors.Is(err, ErrDeploymentFiltersUnsupported) {
		t.Fatalf("silent downgrade: %v", err)
	}
}
