package api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// adr: 20261215080439 amendment 8 — reading a run's file outlasts the client's
// ordinary timeout, unless the caller chose one.
func TestDownloadRunFileOutlastsTheRequestTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "4")
		_, _ = w.Write([]byte("sl"))
		w.(http.Flusher).Flush()
		time.Sleep(400 * time.Millisecond)
		_, _ = w.Write([]byte("ow"))
	}))
	defer srv.Close()
	file := SandboxDesktopRunFile{Name: "slow.bin", Size: 4}
	c := NewClient(srv.URL, "fp_test_x")
	c.http.Timeout = 100 * time.Millisecond
	var got bytes.Buffer
	if n, err := c.DownloadSandboxDesktopRunFile(t.Context(), "sbx", "run", file, &got); err != nil || n != 4 || got.String() != "slow" {
		t.Errorf("= %d %q, %v", n, got.String(), err)
	}
	chosen := NewClientWithRequestTimeout(srv.URL, "fp_test_x", 100*time.Millisecond)
	if _, err := chosen.DownloadSandboxDesktopRunFile(t.Context(), "sbx", "run", file, &bytes.Buffer{}); err == nil {
		t.Error("outlasted the timeout the caller chose")
	}
}
