package main_test

import (
	"bytes"
	"encoding/json"
	"github.com/onebox-faas/faas/cmd/gregale"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestLinkedContextDefaultsAcrossAppScopedReads(t *testing.T) {
	main.ResetJSONOut(t)
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := main.SaveProjectContext(root, main.LocalProjectContext{
		Version: main.ProjectContextVersion,
		Project: "shop",
		App:     "demo",
	}); err != nil {
		t.Fatal(err)
	}
	documentPath := filepath.Join(root, "openapi.json")
	if err := os.WriteFile(documentPath, []byte(`{"openapi":"3.1.0","paths":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)

	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		switch r.URL.Path {
		case "/v1/apps/demo/openapi":
			_, _ = w.Write([]byte(`{"openapi":"3.1.0","paths":{}}`))
		case "/v1/apps/demo/edge-rules", "/v1/apps/demo/instances":
			_, _ = w.Write([]byte(`[]`))
		case "/v1/apps/demo/invoke", "/v1/apps/demo/invoke/async":
			_, _ = w.Write([]byte(`{"id":"inv-1","status":"completed"}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "test-token")

	oldOut := (*main.OsStdout)
	(*main.OsStdout) = &bytes.Buffer{}
	t.Cleanup(func() { (*main.OsStdout) = oldOut })
	(*main.JsonOutput) = true

	tests := []struct {
		name string
		run  func() int
		path string
	}{
		{"inspect", func() int { return main.CmdInspect([]string{"--upstreams"}) }, "/v1/apps/demo/upstreams"},
		{"deployments", func() int { return main.CmdDeployments(nil) }, "/v1/apps/demo/deployments"},
		{"analytics", func() int { return main.CmdAnalytics(nil) }, "/v1/apps/demo/analytics"},
		{"invoke", func() int { return main.CmdInvoke([]string{"--async"}) }, "/v1/apps/demo/invoke/async"},
		{"slo", func() int { return main.CmdSLO(nil) }, "/v1/apps/demo/slo"},
		{"ps", func() int { return main.CmdPS(nil) }, "/v1/apps/demo/instances"},
		{"wake timeline", func() int { return main.CmdWakeTimeline([]string{"6f1c2d3e-4b5a-4c6d-8e7f-90a1b2c3d4e5"}) }, "/v1/apps/demo/wakes/6f1c2d3e-4b5a-4c6d-8e7f-90a1b2c3d4e5/timeline"},
		{"cors ls", func() int { return main.CmdCorsLs(nil) }, "/v1/apps/demo/edge-rules"},
		{"cors show", func() int { return main.CmdCorsShow(nil) }, "/v1/apps/demo/edge-rules"},
		{"openapi get", func() int { return main.CmdOpenapiGet(nil) }, "/v1/apps/demo/openapi"},
		{"openapi preview", func() int { return main.CmdOpenapiPreview(nil) }, "/v1/apps/demo/openapi/diff"},
		{"openapi dry-run", func() int { return main.CmdOpenapiDryRun([]string{documentPath}) }, "/v1/apps/demo/openapi/dry-run"},
		// tail reconnects until Ctrl-C: TestLinkedContextScopesTail.
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := len(paths)
			if code := tt.run(); code != 0 {
				t.Fatalf("exit = %d, want 0", code)
			}
			if len(paths) == before {
				t.Fatal("command made no request")
			}
			if got := paths[len(paths)-1]; got != tt.path {
				t.Errorf("last request path = %q, want %q", got, tt.path)
			}
		})
	}
}

func TestLinkedContextRequiredCommandExplainsHowToRecover(t *testing.T) {
	main.ResetJSONOut(t)
	root := t.TempDir()
	t.Chdir(root)
	_, readStderr, restore := main.SwapIO(t)
	defer restore()

	if code := main.CmdAnalytics(nil); code != 1 {
		t.Fatalf("analytics without slug or context = %d, want 1", code)
	}
	if stderr := readStderr(); !strings.Contains(stderr, "gregale link <project-slug>") {
		t.Fatalf("stderr missing recovery hint: %s", stderr)
	}
}

// `gregale tail` in a linked checkout resolves the linked app before it
// attaches, then streams until Ctrl-C.
func TestLinkedContextScopesTailJSON(t *testing.T) {
	main.ResetJSONOut(t)
	(*main.JsonOutput) = true
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := main.SaveProjectContext(root, main.LocalProjectContext{Version: main.ProjectContextVersion, Project: "shop", App: "demo"}); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	var resolved, attached atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/apps":
			_, _ = w.Write([]byte(`[]`))
		case "/v1/apps/demo":
			resolved.Store(true)
			_, _ = w.Write([]byte(`{"id":"app-demo","slug":"demo"}`))
		case "/v1/events":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("event: invocation_done\ndata: {\"invocation_id\":\"inv-other\",\"app_id\":\"app-other\",\"state\":\"completed\"}\n\n"))
			_, _ = w.Write([]byte("event: invocation_done\ndata: {\"invocation_id\":\"inv-linked\",\"app_id\":\"app-demo\",\"state\":\"completed\"}\n\n"))
			w.(http.Flusher).Flush()
			attached.Store(true)
			<-r.Context().Done()
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "test-token")
	stdout, restore := main.CaptureStdout(t)
	defer restore()

	done := make(chan int, 1)
	go func() { done <- main.CmdTail(nil) }()
	deadline := time.Now().Add(3 * time.Second)
	for !strings.Contains(stdout.String(), "inv-linked") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !resolved.Load() || !attached.Load() {
		t.Fatalf("resolved linked app = %t, attached = %t", resolved.Load(), attached.Load())
	}
	for attempt := 0; attempt < 3; attempt++ {
		if err := syscall.Kill(syscall.Getpid(), syscall.SIGINT); err != nil {
			t.Fatal(err)
		}
		select {
		case code := <-done:
			if code != 130 {
				t.Fatalf("cmdTail exit = %d, want 130", code)
			}
			var frame struct {
				Event        string `json:"event"`
				InvocationID string `json:"invocation_id"`
				AppID        string `json:"app_id"`
			}
			if err := json.Unmarshal([]byte(stdout.String()), &frame); err != nil || frame.Event != "invocation_done" || frame.InvocationID != "inv-linked" || frame.AppID != "app-demo" {
				t.Fatalf("tail frame=%+v err=%v stdout=%s", frame, err, stdout.String())
			}
			return
		case <-time.After(200 * time.Millisecond):
		}
	}
	t.Fatal("cmdTail did not exit on SIGINT")
}
