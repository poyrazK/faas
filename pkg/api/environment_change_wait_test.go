package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// A call answered environment_change_approval_required waits for the held
// change and repeats once it is approved (ADR-20261205155648 amendment 6);
// a rejection ends the wait with the approver's comment.
func TestWaitForEnvironmentChange(t *testing.T) {
	for _, final := range []string{EnvironmentChangeApproved, EnvironmentChangeRejected} {
		t.Run(final, func(t *testing.T) {
			var puts, polls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodPut && puts.Add(1) == 1:
					change := EnvironmentChange{ID: "chg-1", Project: "shop", Environment: "production", Kind: "config",
						State: EnvironmentChangePending, ExpiresAt: time.Now().Add(time.Minute)}
					WriteProblem(w, ErrEnvironmentChangeApprovalRequired(change, "/v1/orgs/acme/projects/shop/environments/production/changes/chg-1"))
				case r.Method == http.MethodPut:
					_ = json.NewEncoder(w).Encode(map[string]string{"key": "API_URL"})
				case r.URL.Path == "/v1/orgs/acme/projects/shop/environments/production/changes/chg-1":
					state := EnvironmentChangePending
					if polls.Add(1) > 1 {
						state = final
					}
					_ = json.NewEncoder(w).Encode(EnvironmentChange{ID: "chg-1", State: state, Comment: "not now"})
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			var told atomic.Bool
			client := NewClient(server.URL, "dev-key").WaitForApproval(nil).WaitForEnvironmentChange(func(EnvironmentChange) { told.Store(true) })
			client.approvalPoll = time.Millisecond
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			err := client.do(ctx, http.MethodPut, "/v1/apps/shop-api/env/API_URL", map[string]string{"value": "x"}, nil)
			if !told.Load() || polls.Load() != 2 {
				t.Fatalf("told=%v polls=%d", told.Load(), polls.Load())
			}
			if final == EnvironmentChangeApproved {
				if err != nil || puts.Load() != 2 {
					t.Fatalf("approved: err=%v puts=%d, want the request repeated once", err, puts.Load())
				}
				return
			}
			var apiErr *APIError
			if !errors.As(err, &apiErr) || apiErr.Problem.Code != CodeEnvironmentChangeNotPending || puts.Load() != 1 {
				t.Fatalf("rejected: err=%v puts=%d", err, puts.Load())
			}
		})
	}
}
