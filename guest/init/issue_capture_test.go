package main

// adr: 20261223211542 — the guest side of automatic issue capture: env
// stamping, and a spool that treats everything the app wrote as untrusted.

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestStampIssueCaptureEnv(t *testing.T) {
	env := stampIssueCaptureEnv([]string{"NODE_OPTIONS=--max-old-space-size=100", "PYTHONPATH=/app"}, "/assets", "/spool")
	for key, want := range map[string]string{
		"NODE_OPTIONS":          "--max-old-space-size=100 --require=/assets/node_modules/gregale/node-issues.cjs",
		"PYTHONPATH":            "/assets/site-packages:/app",
		"GREGALE_ISSUE_CAPTURE": "1",
		"GREGALE_ISSUE_SPOOL":   "/spool",
	} {
		if got := envValue(env, key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
	off := stampIssueCaptureEnv([]string{"GREGALE_ISSUE_CAPTURE=0"}, "/assets", "/spool")
	if len(off) != 1 {
		t.Errorf("an app's own GREGALE_ISSUE_CAPTURE must win: %v", off)
	}
}

func TestStampIssueCaptureEnvNeedsSettingAndSpool(t *testing.T) {
	auto := api.AppManifest{IssueCapture: api.IssueCaptureAuto}
	if got := StampIssueCaptureEnv(nil, auto); got != nil {
		t.Errorf("stamped without assets in place: %v", got)
	}
	issueCaptureEnabled.Store(true)
	defer issueCaptureEnabled.Store(false)
	if got := StampIssueCaptureEnv(nil, api.AppManifest{IssueCapture: api.IssueCaptureOff}); got != nil {
		t.Errorf("stamped an app with capture off: %v", got)
	}
	if got := StampIssueCaptureEnv(nil, auto); !hasEnvKey(got, issueCaptureSpoolEnv) {
		t.Errorf("not stamped: %v", got)
	}
}

func TestWriteIssueCaptureAssets(t *testing.T) {
	dir := t.TempDir()
	if err := writeIssueCaptureAssets(dir); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{issueCaptureNodeHook, issueCapturePythonDir + "/sitecustomize.py"} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil || info.Size() == 0 || info.Mode().Perm() != 0o444 {
			t.Errorf("%s: %v %v", name, info, err)
		}
	}
}

type fakeIssueHost struct {
	acks   []byte
	err    error
	bodies []string
	codec  byte
}

func (h *fakeIssueHost) send(_ context.Context, frame []byte) (byte, error) {
	if h.err != nil {
		return 0, h.err
	}
	h.codec = frame[4]
	h.bodies = append(h.bodies, string(frame[5:]))
	if len(h.acks) == 0 {
		return api.TraceAckAccepted, nil
	}
	ack := h.acks[0]
	h.acks = h.acks[1:]
	return ack, nil
}

func newTestSpool(t *testing.T, host *fakeIssueHost, files ...string) *issueSpool {
	t.Helper()
	dir := t.TempDir()
	at := time.Now().Add(-time.Hour)
	for i, name := range files {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
		stamp := at.Add(time.Duration(i) * time.Second)
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	return newIssueSpool(dir, host.send, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func spoolFiles(t *testing.T, s *issueSpool) string {
	t.Helper()
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return strings.Join(names, " ")
}

func TestIssueSpoolDrain(t *testing.T) {
	t.Run("delivers oldest first and empties the spool", func(t *testing.T) {
		host := &fakeIssueHost{acks: []byte{api.TraceAckAccepted, api.TraceAckRejected}}
		s := newTestSpool(t, host, "b.json", "a.json", "left.tmp")
		if left := s.drain(context.Background()); left != 0 {
			t.Fatalf("left = %d", left)
		}
		if got := strings.Join(host.bodies, " "); got != "b.json a.json" {
			t.Errorf("order = %q", got)
		}
		if host.codec != api.TraceCodecJSON|api.TraceCodecIssuesSignal {
			t.Errorf("codec = %#x", host.codec)
		}
		if got := spoolFiles(t, s); got != "" {
			t.Errorf("spool still holds %q", got)
		}
	})
	t.Run("stops at a busy host, then gives up on the event it tried", func(t *testing.T) {
		host := &fakeIssueHost{acks: []byte{api.TraceAckLimited}}
		s := newTestSpool(t, host, "a.json", "b.json")
		if left := s.drain(context.Background()); left != 2 || len(host.bodies) != 1 {
			t.Fatalf("left = %d after %d sends", left, len(host.bodies))
		}
		host.err = errors.New("host down")
		for i := 1; i < api.IssueSpoolAttempts; i++ {
			s.drain(context.Background())
		}
		if got := spoolFiles(t, s); got != "b.json" || len(s.attempts) != 0 {
			t.Errorf("kept %q, attempts %v", got, s.attempts)
		}
	})
}

// A burst of new events must not hurry the ones the host could not take.
func TestIssueSpoolRunKeepsItsRetryPause(t *testing.T) {
	sends := make(chan struct{}, 100)
	s := newTestSpool(t, &fakeIssueHost{}, "a.json")
	s.send = func(context.Context, []byte) (byte, error) {
		sends <- struct{}{}
		return api.TraceAckUnavailable, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	wake, stopped := make(chan struct{}, 1), make(chan struct{})
	go func() { s.run(ctx, wake); close(stopped) }()
	<-sends
	wake <- struct{}{}
	time.Sleep(api.IssueSpoolRetryFirst / 4)
	cancel()
	<-stopped
	if len(sends) != 0 || spoolFiles(t, s) != "a.json" {
		t.Errorf("%d early retries, kept %q", len(sends), spoolFiles(t, s))
	}
}

// The last flush must not wait out a slow pass, nor find its budget spent.
func TestIssueSpoolFlushTakesOverFromRun(t *testing.T) {
	s := newTestSpool(t, &fakeIssueHost{}, "a.json", "b.json")
	sending, first := make(chan struct{}), true
	s.send = func(ctx context.Context, _ []byte) (byte, error) {
		if first {
			first = false
			close(sending)
			<-ctx.Done()
			return 0, ctx.Err()
		}
		return api.TraceAckAccepted, ctx.Err()
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.stop = cancel
	stopped := make(chan struct{})
	go func() { s.run(ctx, nil); close(stopped) }()
	<-sending
	s.flush(5 * time.Second)
	<-stopped
	if got := spoolFiles(t, s); got != "" || len(s.attempts) != 0 {
		t.Errorf("kept %q, attempts %v", got, s.attempts)
	}
}

func TestIssueSpoolRefusesHostileFiles(t *testing.T) {
	host := &fakeIssueHost{}
	s := newTestSpool(t, host, "empty.json", "large.json", "good.json")
	secret := filepath.Join(t.TempDir(), "secret")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.WriteFile(secret, []byte("root only"), 0o600))
	must(os.Symlink(secret, filepath.Join(s.dir, "link.json")))
	must(syscall.Mkfifo(filepath.Join(s.dir, "fifo.json"), 0o600))
	must(os.WriteFile(filepath.Join(s.dir, "empty.json"), nil, 0o600))
	must(os.WriteFile(filepath.Join(s.dir, "large.json"), make([]byte, api.IssueEventMaxBytes+1), 0o600))
	finished := make(chan int, 1)
	go func() { finished <- s.drain(context.Background()) }()
	select {
	case left := <-finished:
		if left != 0 {
			t.Errorf("left = %d", left)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a planted FIFO blocked the spool")
	}
	if got := strings.Join(host.bodies, " "); got != "good.json" {
		t.Errorf("sent %q", got)
	}
	if got := spoolFiles(t, s); got != "" {
		t.Errorf("spool still holds %q", got)
	}
	if body, err := os.ReadFile(secret); err != nil || string(body) != "root only" {
		t.Errorf("link target touched: %q %v", body, err)
	}
}

func TestIssueSpoolRunWakesAndStops(t *testing.T) {
	host := &fakeIssueHost{}
	s := newTestSpool(t, host)
	ctx, cancel := context.WithCancel(context.Background())
	wake := make(chan struct{})
	stopped := make(chan struct{})
	go func() { s.run(ctx, wake); close(stopped) }()
	wake <- struct{}{}
	if err := os.WriteFile(filepath.Join(s.dir, "a.json"), []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	wake <- struct{}{} // accepted only once the previous pass finished
	wake <- struct{}{}
	cancel()
	<-stopped
	if got := spoolFiles(t, s); got != "" {
		t.Errorf("spool still holds %q", got)
	}
}
