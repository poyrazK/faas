package apidserver

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestPersistSandboxJobWorkspaceFailsOverBeforeDispatch(t *testing.T) {
	const attempt = "cc9e83d0-f35a-423f-b616-849119e5d0df"
	closed := httptest.NewServer(http.NotFoundHandler())
	closedURL := closed.URL
	closed.Close()
	older := httptest.NewServer(http.NotFoundHandler())
	defer older.Close()
	var calls atomic.Int32
	ready := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodPost || r.URL.Path != "/v1/sandboxes/session/workspace:persist" ||
			r.Header.Get("Authorization") != "Bearer fixture" || r.Header.Get(api.SandboxJobArchiveAttemptHeader) != attempt {
			t.Errorf("unexpected archive request %s %s", r.Method, r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(api.PersistSandboxWorkspaceResponse{SnapshotID: "ready"})
	}))
	defer ready.Close()
	out, err := persistSandboxJobWorkspace(t.Context(), []string{closedURL, older.URL, ready.URL}, nil, "session", "fixture", "report", attempt)
	if err != nil || out.SnapshotID != "ready" || calls.Load() != 1 {
		t.Fatalf("archive = %+v, err = %v, successful calls = %d", out, err, calls.Load())
	}

	uncertain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer uncertain.Close()
	_, err = persistSandboxJobWorkspace(t.Context(), []string{uncertain.URL, ready.URL}, nil, "session", "fixture", "report", attempt)
	if err == nil || calls.Load() != 1 {
		t.Fatalf("uncertain archive dispatch = %v, successful calls = %d", err, calls.Load())
	}
}
