package main_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// A database that is still starting answers its first credential issue with
// 503 managed_postgres_unavailable; the create is repeated with the same
// idempotency key until the binding exists. A conflict after that 503 means
// apid's background retry still holds the binding; other errors, and a
// conflict on the first attempt, are not retried.
func TestCreateDataAPIBindingRetriesWhileTheDatabaseStarts(t *testing.T) {
	for _, tc := range []struct {
		name     string
		failures int32
		code     string
		status   int
		// then answers these attempts after the first failure with 409
		// managed_postgres_conflict, as apid does while the binding waits
		// for its background retry.
		then      int32
		budget    time.Duration
		wantCalls int32
		wantErr   bool
	}{
		{name: "starting database", failures: 2, code: "managed_postgres_unavailable", status: http.StatusServiceUnavailable, budget: time.Second, wantCalls: 3},
		{name: "budget spent", failures: 100, code: "managed_postgres_unavailable", status: http.StatusServiceUnavailable, budget: 50 * time.Millisecond, wantErr: true},
		{name: "other unavailable", failures: 1, code: "capacity_unavailable", status: http.StatusServiceUnavailable, budget: time.Second, wantCalls: 1, wantErr: true},
		{name: "conflict", failures: 1, code: "managed_postgres_conflict", status: http.StatusConflict, budget: time.Second, wantCalls: 1, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			keys := make(chan string, 200)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/v1/postgres/databases/db-1/bindings" {
					http.NotFound(w, r)
					return
				}
				keys <- r.Header.Get("Idempotency-Key")
				n := calls.Add(1)
				if n > tc.failures && n <= tc.failures+tc.then {
					w.Header().Set("Content-Type", "application/problem+json")
					w.WriteHeader(http.StatusConflict)
					_, _ = w.Write([]byte(`{"type":"about:blank","title":"x","status":409,"code":"managed_postgres_conflict"}`))
					return
				}
				if n <= tc.failures {
					w.Header().Set("Content-Type", "application/problem+json")
					w.WriteHeader(tc.status)
					_, _ = w.Write([]byte(`{"type":"about:blank","title":"x","status":` + strconv.Itoa(tc.status) + `,"code":"` + tc.code + `"}`))
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte(`{"id":"b-1","database_id":"db-1","access":"data_api","state":"ready"}`))
			}))
			defer srv.Close()
			client := api.NewClient(srv.URL, "token")
			b, err := main.CreateDataAPIBinding(context.Background(), client, "db-1", "key-1", api.CreateManagedPostgresBindingRequest{AppID: "app-1", Access: "data_api"}, tc.budget, 5*time.Millisecond)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if !tc.wantErr && b.ID != "b-1" {
				t.Fatalf("binding = %+v", b)
			}
			if tc.wantCalls > 0 && calls.Load() != tc.wantCalls {
				t.Fatalf("calls = %d, want %d", calls.Load(), tc.wantCalls)
			}
			close(keys)
			for key := range keys {
				if key != "key-1" {
					t.Fatalf("Idempotency-Key = %q, want key-1 on every attempt", key)
				}
			}
		})
	}
}
