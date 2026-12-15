// adr: 20261116192126 — `gregale redis connect` sessions (amendment 6).
package rediscache_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/apid/rediscache"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestSessionReadOnly(t *testing.T) {
	for _, tc := range []struct {
		name                       string
		requested, mayWrite, gated bool
		want                       bool
		wantStatus                 int
	}{
		{name: "writer full", mayWrite: true, want: false},
		{name: "writer full while gated off", mayWrite: true, gated: true, want: false},
		{name: "writer asks read-only", requested: true, mayWrite: true, want: true},
		{name: "reader gets read-only", want: true},
		{name: "writer asks read-only while gated off", requested: true, mayWrite: true, gated: true, wantStatus: http.StatusConflict},
		{name: "reader refused while gated off", gated: true, wantStatus: http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, problem := rediscache.SessionReadOnly(tc.requested, tc.mayWrite, !tc.gated)
			if tc.wantStatus != 0 {
				if problem == nil || problem.Status != tc.wantStatus {
					t.Fatalf("problem = %+v, want status %d", problem, tc.wantStatus)
				}
				return
			}
			if problem != nil || got != tc.want {
				t.Fatalf("read-only = %v, %+v; want %v", got, problem, tc.want)
			}
		})
	}
}

func TestReadOnlySessionsFromEnv(t *testing.T) {
	for value, want := range map[string]bool{
		"": true, "1": true, " 1 ": true, "true": true, "on": true,
		"0": false, " 0 ": false, "false": false, "FALSE": false, "off": false, " Off ": false, "no": false,
	} {
		if got := rediscache.ReadOnlySessionsFromEnv(func(string) string { return value }); got != want {
			t.Errorf("FAAS_REDIS_READ_ONLY_SESSIONS=%q = %v, want %v", value, got, want)
		}
	}
}

func TestSessionCarrier(t *testing.T) {
	rows := []state.ManagedValkeyCacheGrant{
		{AppSlug: "worker"}, {AppSlug: "api"}, {AppSlug: "web", Scope: "staging"},
	}
	if got, problem := rediscache.SessionCarriers(rows, "c", "", ""); problem != nil || len(got) != 2 || got[0].AppSlug != "api" || got[1].AppSlug != "worker" {
		t.Fatalf("production carriers = %+v, %+v; want api, worker by name", got, problem)
	}
	if got, problem := rediscache.SessionCarriers(rows, "c", "worker", ""); problem != nil || len(got) != 1 || got[0].AppSlug != "worker" {
		t.Fatalf("named carrier = %+v, %+v", got, problem)
	}
	if got, problem := rediscache.SessionCarriers(rows, "c", "", "staging"); problem != nil || len(got) != 1 || got[0].AppSlug != "web" {
		t.Fatalf("staging carrier = %+v, %+v", got, problem)
	}
	_, problem := rediscache.SessionCarriers(rows, "c", "web", "")
	if problem == nil || problem.Code != "redis_not_bound" || !strings.Contains(problem.Hint, "gregale redis bind c --app web") {
		t.Fatalf("unbound app = %+v", problem)
	}
}
