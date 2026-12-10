package main_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// scaleOutAPI fakes the app read and the policy write setDataAPIScaleOut makes.
type scaleOutAPI struct {
	mu     sync.Mutex
	stored int
	ramMB  int
	// poolSet lists DATA_API_POOL among the app's secrets.
	poolSet bool
	refuse  bool
	writes  []int
}

func newScaleOutClient(t *testing.T, s *scaleOutAPI) *api.Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/secrets"):
			list := api.AppSecretListResponse{}
			if s.poolSet {
				list.Secrets = []api.AppSecretResponse{{Key: "DATA_API_POOL", Scope: "default"}}
			}
			main.WriteJSONTest(w, list)
		case r.Method == http.MethodGet:
			main.WriteJSONTest(w, api.AppResponse{Slug: "notes", RAMMB: s.ramMB, ScalingPolicy: &api.ScalingPolicy{ScaleOutCooldownS: 5, ScaleInCooldownS: 60, MaxQueueDepth: 16, PerInstanceConcurrency: s.stored}})
		case r.Method == http.MethodPatch:
			if s.refuse {
				w.Header().Set("Content-Type", "application/problem+json")
				w.WriteHeader(http.StatusUnprocessableEntity)
				_, _ = w.Write([]byte(`{"type":"about:blank","title":"Invalid scaling policy","status":422,"code":"validation_error","detail":"unknown field(s): per_instance_concurrency"}`))
				return
			}
			var req api.UpdateAppRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ScalingPolicy == nil {
				t.Errorf("policy write: %v %+v", err, req)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if req.ScalingPolicy.MaxQueueDepth != 16 {
				t.Errorf("the write dropped the app's other policy fields: %+v", req.ScalingPolicy)
			}
			s.stored = req.ScalingPolicy.PerInstanceConcurrency
			s.writes = append(s.writes, s.stored)
			main.WriteJSONTest(w, api.AppResponse{Slug: "notes"})
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	t.Cleanup(server.Close)
	return api.NewClient(server.URL, "owner-test-token")
}

func TestSetDataAPIScaleOut(t *testing.T) {
	for _, tc := range []struct {
		name         string
		stored, pool int
		ramMB        int
		keepExisting bool
		poolSet      bool
		want         int
		wantWrites   int
	}{
		{name: "new API gets pool plus headroom", pool: 0, keepExisting: true, want: api.DataAPIDefaultPoolConnections + api.DataAPIPerInstanceHeadroom, wantWrites: 1},
		{name: "a 512 MB API follows its larger default pool", ramMB: 512, keepExisting: true, want: api.DataAPILargeDefaultPoolConnections + api.DataAPIPerInstanceHeadroom, wantWrites: 1},
		{name: "an owner's value stays on create", stored: 12, keepExisting: true, want: 12},
		{name: "an old default on a 512 MB API moves to its larger pool", stored: 4, ramMB: 512, keepExisting: true, want: 6, wantWrites: 1},
		{name: "an old default beside DATA_API_POOL stays", stored: 4, ramMB: 512, keepExisting: true, poolSet: true, want: 4},
		{name: "a large default follows a smaller app down", stored: 6, ramMB: 256, keepExisting: true, want: 4, wantWrites: 1},
		{name: "a pool change moves it", stored: 4, pool: 6, want: 8, wantWrites: 1},
		{name: "already right writes nothing", stored: 8, pool: 6, want: 8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := &scaleOutAPI{stored: tc.stored, ramMB: tc.ramMB, poolSet: tc.poolSet}
			got, err := main.SetDataAPIScaleOut(context.Background(), newScaleOutClient(t, fake), "notes", tc.pool, tc.keepExisting)
			if err != nil || got != tc.want || len(fake.writes) != tc.wantWrites {
				t.Fatalf("got %d, %v after %v writes; want %d after %d", got, err, fake.writes, tc.want, tc.wantWrites)
			}
		})
	}
}

// An older control plane refuses the field; the API still works, so the CLI
// warns and goes on.
func TestSetDataAPIScaleOutOlderControlPlaneWarns(t *testing.T) {
	_, err := main.SetDataAPIScaleOut(context.Background(), newScaleOutClient(t, &scaleOutAPI{refuse: true}), "notes", 0, true)
	if !errors.Is(err, main.ErrDataAPIScaleOutUnavailable) {
		t.Fatalf("err = %v, want the unavailable sentinel", err)
	}
	var warning bytes.Buffer
	if rerr := main.ReportDataAPIScaleOut(&warning, "notes", err); rerr != nil {
		t.Fatalf("a refused field must only warn: %v", rerr)
	}
	if !strings.Contains(warning.String(), "data_api_overloaded") {
		t.Fatalf("warning = %q", warning.String())
	}
	other := errors.New("boom")
	if rerr := main.ReportDataAPIScaleOut(&warning, "notes", other); !errors.Is(rerr, other) {
		t.Fatalf("another failure must be returned: %v", rerr)
	}
}
