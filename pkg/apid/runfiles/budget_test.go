package runfiles_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/apid/runfiles"
	"github.com/onebox-faas/faas/pkg/reqbudget"
)

func TestStoredFileTransfersOutliveOrdinaryRequestBudget(t *testing.T) {
	const path = "/v1/execution-files/5f3ac0e9-5335-4874-8450-92d715aa16c7/content"
	for _, tc := range []struct {
		method, path string
		transfer     bool
	}{
		{http.MethodPut, path, true},
		{http.MethodGet, path, true},
		{http.MethodPost, path, false},
		{http.MethodGet, path + "/extra", false},
		{http.MethodGet, "/v1/execution-files//content", false},
		{http.MethodGet, "/v1/execution-files/a/b/content", false},
		{http.MethodGet, "/v1/execution-files/file-id", false},
		{http.MethodPost, "/v2/executions", false},
		{http.MethodPost, "/v1/sandbox-snapshots/source", true},
		{http.MethodGet, "/v1/sandbox-snapshots/snapshot/archive", true},
		{http.MethodHead, "/v1/sandbox-snapshots/snapshot/archive", true},
		{http.MethodPost, "/v1/sandbox-jobs/job/workspace-source", true},
		{http.MethodPost, "/v1/sandboxes/session/checkout", true},
		{http.MethodGet, "/v1/sandbox-jobs/job/patch", true},
		{http.MethodGet, "/v1/sandbox-snapshots/source/lookup", false},
		{http.MethodGet, "/v1/sandbox-snapshots/snapshot/archive-link", false},
		{http.MethodPost, "/v1/sandbox-jobs/job/rerun-workspace", false},
		{http.MethodPost, "/v1/sandboxes/session/checkout/extra", false},
		{http.MethodPost, "/v1/sandboxes//checkout", false},
		{http.MethodPost, "/v1/apps/reports/run-artifact-deliveries/reports", true},
		{http.MethodPost, "/v1/agent-conversations/id/files", true},
		{http.MethodGet, "/v1/agent-conversations/id/messages/2/files/out/a.csv", true},
		{http.MethodPost, "/v1/agent-chat/files", true},
		{http.MethodGet, "/v1/agent-chat/messages/2/files/a.csv", true},
		{http.MethodPost, "/v1/agent-conversations/id/messages", false},
		{http.MethodGet, "/v1/agent-conversations/id/messages", false},
		{http.MethodPost, "/v1/agent-chat/messages", false},
		{http.MethodGet, "/v1/agent-chat/messages/2/files/", false},
		{http.MethodGet, "/v1/apps/reports/run-artifact-deliveries/reports/id", false},
		{http.MethodPost, "/v1/apps/reports/run-artifact-deliveries/reports/id/download-url", false},
	} {
		t.Run(tc.method+tc.path, func(t *testing.T) {
			handler, err := runfiles.BudgetedHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !tc.transfer {
					select {
					case <-r.Context().Done():
					case <-time.After(time.Second):
						t.Fatal("ordinary request lost its short deadline")
					}
					return
				}
				if deadline, ok := r.Context().Deadline(); !ok || time.Until(deadline) < time.Minute {
					t.Fatal("transfer inherited the ordinary request deadline")
				}
				select {
				case <-r.Context().Done():
					t.Fatal("transfer ended at the ordinary request budget")
				case <-time.After(30 * time.Millisecond):
				}
				w.WriteHeader(http.StatusNoContent)
			}), reqbudget.MiddlewareConfig{Default: 10 * time.Millisecond, Max: 10 * time.Millisecond, Route: "admin"})
			if err != nil {
				t.Fatal(err)
			}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, httptest.NewRequest(tc.method, tc.path, nil))
			want := http.StatusGatewayTimeout
			if tc.transfer {
				want = http.StatusNoContent
			}
			if response.Code != want {
				t.Fatalf("status = %d, want %d", response.Code, want)
			}
		})
	}
}

func TestStoredFileTransferBudgetKeepsCallerLifetime(t *testing.T) {
	for _, deadline := range []bool{false, true} {
		t.Run(map[bool]string{false: "cancellation", true: "earlier_deadline"}[deadline], func(t *testing.T) {
			parent, cancel := context.WithCancel(t.Context())
			defer cancel()
			wantErr := context.Canceled
			if deadline {
				var stop context.CancelFunc
				parent, stop = context.WithTimeout(parent, 20*time.Millisecond)
				defer stop()
				wantErr = context.DeadlineExceeded
			}
			handler, err := runfiles.BudgetedHandler(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				if deadline {
					want, _ := parent.Deadline()
					got, ok := r.Context().Deadline()
					if !ok || !got.Equal(want) {
						t.Fatal("transfer extended its caller's earlier deadline")
					}
				} else {
					cancel()
				}
				select {
				case <-r.Context().Done():
					if !errors.Is(r.Context().Err(), wantErr) {
						t.Fatal("transfer lost its caller cancellation cause")
					}
				case <-time.After(time.Second):
					t.Fatal("transfer ignored its caller lifetime")
				}
			}), reqbudget.MiddlewareConfig{Default: time.Second, Max: time.Second, Route: "admin"})
			if err != nil {
				t.Fatal(err)
			}
			request := httptest.NewRequest(http.MethodPut, "/v1/execution-files/file-id/content", nil).WithContext(parent)
			handler.ServeHTTP(httptest.NewRecorder(), request)
		})
	}
}

func TestSandboxUploadExtendsHTTPServerDeadlines(t *testing.T) {
	const socketTimeout = 75 * time.Millisecond
	handler, err := runfiles.BudgetedHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil || string(raw) != "archive" {
			t.Errorf("upload body = %q, %v", raw, err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, "saved")
	}), reqbudget.MiddlewareConfig{Default: 10 * time.Millisecond, Max: 10 * time.Millisecond, Route: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(handler)
	server.Config.ReadTimeout, server.Config.WriteTimeout = socketTimeout, socketTimeout
	server.Start()
	defer server.Close()

	body, writer := io.Pipe()
	defer body.Close()
	go func() {
		defer writer.Close()
		time.Sleep(2 * socketTimeout)
		_, _ = io.Copy(writer, strings.NewReader("archive"))
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+"/v1/sandbox-snapshots/source", body)
	if err != nil {
		t.Fatal(err)
	}
	req.ContentLength = int64(len("archive"))
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK || string(raw) != "saved" {
		t.Fatalf("upload response = %d, %q, %v", resp.StatusCode, raw, err)
	}
}
