package main_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func devPostgresSession(state string) api.DevSessionResponse {
	return api.DevSessionResponse{Postgres: &api.DevPostgresResponse{Name: "dev-db", BindingState: state}}
}

// The first sync waits for the developer database's bindings: a release
// command that ran before MIGRATION_DATABASE_URL existed left a new
// environment with nothing to serve.
func TestWaitForDevPostgres(t *testing.T) {
	for _, tc := range []struct {
		name      string
		start     string
		reads     []string
		readErr   error
		want      string
		wantErr   string
		wantReads int
	}{
		{name: "already ready", start: "ready", want: "ready"},
		{name: "waits until ready", start: "provisioning", reads: []string{"provisioning", "ready"}, want: "ready", wantReads: 2},
		{name: "failed binding stops", start: "provisioning", reads: []string{"failed"}, want: "failed", wantErr: "binding is failed", wantReads: 1},
		{name: "read errors keep waiting until the deadline", start: "provisioning", readErr: errors.New("boom"), want: "provisioning"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reads := 0
			get := func(context.Context) (api.DevSessionResponse, error) {
				reads++
				if tc.readErr != nil {
					return api.DevSessionResponse{}, tc.readErr
				}
				return devPostgresSession(tc.reads[min(reads, len(tc.reads))-1]), nil
			}
			got, err := main.WaitForDevPostgres(t.Context(), devPostgresSession(tc.start), 50*time.Millisecond, time.Millisecond, get, nil)
			if tc.wantErr == "" && err != nil || tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("err = %v, want %q", err, tc.wantErr)
			}
			if got.Postgres.BindingState != tc.want {
				t.Fatalf("state = %q, want %q", got.Postgres.BindingState, tc.want)
			}
			if tc.wantReads != 0 && reads != tc.wantReads {
				t.Fatalf("reads = %d, want %d", reads, tc.wantReads)
			}
		})
	}
}

func TestWaitForDevPostgresWithoutDatabaseNeverReads(t *testing.T) {
	_, err := main.WaitForDevPostgres(t.Context(), api.DevSessionResponse{}, time.Second, time.Millisecond, func(context.Context) (api.DevSessionResponse, error) {
		t.Fatal("read a session without a database")
		return api.DevSessionResponse{}, nil
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
}

// A `gregale test` workload with `postgres: true` deploys only once its
// bindings are ready: its release command raced MIGRATION_DATABASE_URL on
// production and failed. Bindings that stay provisioning fail the run
// instead of deploying into a release that cannot migrate.
func TestWaitForTestWorkloadPostgres(t *testing.T) {
	for _, tc := range []struct {
		name    string
		states  []string
		wantErr string
		reads   int
	}{
		{name: "becomes ready", states: []string{"provisioning", "ready"}, reads: 2},
		{name: "stays provisioning", states: []string{"provisioning"}, wantErr: "still provisioning"},
		{name: "binding failed", states: []string{"failed"}, wantErr: "binding is failed", reads: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var reads atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/v1/dev/sessions/shop" || r.URL.Query().Get("workspace_id") != "run-1" {
					t.Errorf("unexpected request %s %s", r.Method, r.URL)
				}
				n := int(reads.Add(1)) - 1
				state := tc.states[min(n, len(tc.states)-1)]
				_ = json.NewEncoder(w).Encode(devPostgresSession(state))
			}))
			defer server.Close()
			got, err := main.WaitForTestWorkloadPostgres(context.Background(), api.NewClient(server.URL, "key"), "shop", "run-1", devPostgresSession("provisioning"), 50*time.Millisecond, time.Millisecond)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil || got.Postgres.BindingState != "ready" {
				t.Fatalf("got %+v, %v; want ready", got.Postgres, err)
			}
			if int(reads.Load()) != tc.reads {
				t.Fatalf("reads = %d, want %d", reads.Load(), tc.reads)
			}
		})
	}
	// A workload without a database does not read the session.
	got, err := main.WaitForTestWorkloadPostgres(context.Background(), api.NewClient("http://127.0.0.1:1", "key"), "shop", "run-1", api.DevSessionResponse{}, time.Second, time.Millisecond)
	if err != nil || got.Postgres != nil {
		t.Fatalf("no-database workload: %+v, %v", got, err)
	}
}
