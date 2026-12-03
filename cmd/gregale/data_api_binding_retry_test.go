package main_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// A database that is still starting answers its first credential issue with
// 503 managed_postgres_unavailable and keeps the reserved binding; the CLI
// then waits for that binding to become ready instead of repeating the create
// (apid replays a 409 for the key). Other errors are returned at once.
func TestCreateDataAPIBindingWaitsWhileTheDatabaseStarts(t *testing.T) {
	const reserved = `{"id":"b-1","database_id":"db-1","app_id":"app-1","access":"data_api","state":%q}`
	for _, tc := range []struct {
		name    string
		code    string
		status  int
		states  []string // successive list answers; "" lists nothing
		budget  time.Duration
		wantErr bool
	}{
		{name: "ready at once", status: http.StatusCreated, budget: time.Second},
		{name: "starting database", code: "managed_postgres_unavailable", status: http.StatusServiceUnavailable, states: []string{"failed", "provisioning", "ready"}, budget: time.Second},
		{name: "budget spent", code: "managed_postgres_unavailable", status: http.StatusServiceUnavailable, states: []string{"failed"}, budget: 50 * time.Millisecond, wantErr: true},
		{name: "reservation gone", code: "managed_postgres_unavailable", status: http.StatusServiceUnavailable, states: []string{""}, budget: time.Second, wantErr: true},
		{name: "other unavailable", code: "capacity_unavailable", status: http.StatusServiceUnavailable, budget: time.Second, wantErr: true},
		{name: "conflict", code: "managed_postgres_conflict", status: http.StatusConflict, budget: time.Second, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var creates, lists atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/postgres/databases/db-1/bindings" {
					http.NotFound(w, r)
					return
				}
				if r.Method == http.MethodGet {
					state := tc.states[min(int(lists.Add(1))-1, len(tc.states)-1)]
					w.Header().Set("Content-Type", "application/json")
					if state == "" {
						_, _ = w.Write([]byte(`{"items":[]}`))
						return
					}
					_, _ = fmt.Fprintf(w, `{"items":[`+reserved+`]}`, state)
					return
				}
				creates.Add(1)
				if got := r.Header.Get("Idempotency-Key"); got != "key-1" {
					t.Errorf("Idempotency-Key = %q, want key-1", got)
				}
				if tc.status != http.StatusCreated {
					w.Header().Set("Content-Type", "application/problem+json")
					w.WriteHeader(tc.status)
					_, _ = fmt.Fprintf(w, `{"type":"about:blank","title":"x","status":%d,"code":%q}`, tc.status, tc.code)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusCreated)
				_, _ = fmt.Fprintf(w, reserved, "ready")
			}))
			defer srv.Close()
			client := api.NewClient(srv.URL, "token")
			b, err := main.CreateDataAPIBinding(context.Background(), client, "db-1", "key-1", api.CreateManagedPostgresBindingRequest{AppID: "app-1", Access: "data_api"}, tc.budget, 5*time.Millisecond)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if !tc.wantErr && (b.ID != "b-1" || b.State != "ready") {
				t.Fatalf("binding = %+v", b)
			}
			if creates.Load() != 1 {
				t.Fatalf("creates = %d, want exactly 1 (a repeat would hit the replayed 409)", creates.Load())
			}
		})
	}
}
