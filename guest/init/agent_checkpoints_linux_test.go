//go:build linux

package main

// adr: 20261224211500

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
)

// checkpointed is a run's checkpoints with a harness that is only a counter
// of how often it was frozen.
type checkpointed struct {
	*agentCheckpoints
	work, spool string
	sent        []agentrunproto.Checkpoint
	frozen      atomic.Int32
	freezeErr   error
}

func checkpointRun(t *testing.T, asked agentrunproto.Checkpoints) *checkpointed {
	t.Helper()
	dir := t.TempDir()
	c := &checkpointed{work: filepath.Join(dir, "work"), spool: filepath.Join(dir, "spool")}
	c.write(t, "a", "start")
	req := agentrunproto.Request{Checkpoints: &asked,
		KeepWorkspace: &agentrunproto.KeepWorkspace{MaxBytes: 1 << 20, MaxExtractedBytes: 1 << 20, MaxEntries: 100, HomePaths: []string{".s"}},
		SendCheckpoint: func(_ context.Context, cp agentrunproto.Checkpoint, archive io.Reader) error {
			if n, _ := io.Copy(io.Discard, archive); n != cp.Bytes {
				t.Errorf("checkpoint %d: %d bytes, announced %d", cp.Step, n, cp.Bytes)
			}
			c.sent = append(c.sent, cp)
			return nil
		}}
	c.agentCheckpoints = startAgentCheckpoints(context.Background(), slog.New(slog.DiscardHandler), req,
		agentrunproto.WorkspaceDirs{Work: c.work, Repo: filepath.Join(dir, "repo"), Home: filepath.Join(dir, "home")}, c.spool,
		func(time.Time) (func(), error) {
			if c.freezeErr != nil {
				return nil, c.freezeErr
			}
			c.frozen.Add(1)
			return func() { c.frozen.Add(-1) }, nil
		})
	return c
}

func (c *checkpointed) write(t *testing.T, name, content string) {
	t.Helper()
	if err := os.MkdirAll(c.work, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(c.work, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// done ends the run and returns why checkpoints stopped and which were sent.
func (c *checkpointed) done(t *testing.T) (reason string, steps []int) {
	t.Helper()
	reason = c.finish(5 * time.Second)
	for _, cp := range c.sent {
		steps = append(steps, cp.Step)
	}
	if c.frozen.Load() != 0 {
		t.Error("the harness is still frozen")
	}
	if left, err := os.ReadDir(c.spool); err != nil || len(left) != 0 {
		t.Errorf("the spool holds %d files, %v", len(left), err)
	}
	c.beforeModelCall(modelCall("{}"))() // a call that outlives the harness changes nothing
	return reason, steps
}

func modelCall(body string) *http.Request {
	return httptest.NewRequest(http.MethodPost, "/i/x/v1/messages", strings.NewReader(body))
}

// A checkpoint waits for the results a call carries to reach the session,
// and is left out, once, when they do not.
func TestAgentCheckpointsWaitForTheSession(t *testing.T) {
	c := checkpointRun(t, agentrunproto.Checkpoints{MaxBytes: 1 << 20, MaxSteps: 10, SessionResultKey: "tool_use_id"})
	log := filepath.Join(c.dirs.Home, ".s", "deep", "log.jsonl")
	if err := os.MkdirAll(filepath.Dir(log), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(lines string) {
		f, err := os.OpenFile(log, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err == nil {
			_, err = f.WriteString(lines)
			_ = f.Close()
		}
		if err != nil {
			t.Error(err)
		}
	}
	const one, two, three = `{"tool_use_id":"one"}`, `{"tool_use_id": "two"}`, `{"tool_use_id":"three"}`
	call := func(body string) time.Duration {
		r, begun := modelCall(body), time.Now()
		c.beforeModelCall(r)()
		if got, err := io.ReadAll(r.Body); err != nil || string(got) != body {
			t.Errorf("the call goes on with %q, %v; want %q", got, err, body)
		}
		return time.Since(begun)
	}
	call(`no results`)
	time.AfterFunc(100*time.Millisecond, func() { write(`{"id":"one"}` + "\n" + `{"tool_use_`); write(`id":"one"}` + "\n") })
	if took := call(one); took < 100*time.Millisecond {
		t.Errorf("went on after %s, before the session was written", took)
	}
	call(one + two) // two is never in time
	write(two + three)
	if took := call(one + two + three); took > 500*time.Millisecond {
		t.Errorf("a written session took %s", took)
	}
	if reason, steps := c.done(t); reason != "" || !slices.Equal(steps, []int{0, 1, 2, 4}) {
		t.Fatalf("stopped %q, steps %v", reason, steps)
	}
}

func TestAgentCheckpointsSkipOverlappingCalls(t *testing.T) {
	c := checkpointRun(t, agentrunproto.Checkpoints{MaxBytes: 1 << 20, MaxSteps: 10})
	first := c.beforeModelCall(modelCall("{}"))
	second := c.beforeModelCall(modelCall("{}")) // while the first is open
	first()
	third := c.beforeModelCall(modelCall("{}")) // while the second is open
	second()
	third()
	fourth := modelCall("{}")
	fourth.Header.Set(api.AgentRunStepHeader, "1") // the harness's own is replaced
	c.beforeModelCall(fourth)()
	if got := fourth.Header.Values(api.AgentRunStepHeader); !slices.Equal(got, []string{"4"}) {
		t.Errorf("the call is labelled %v", got)
	}
	if reason, steps := c.done(t); reason != "" || !slices.Equal(steps, []int{0, 1, 4}) {
		t.Fatalf("stopped %q, steps %v", reason, steps)
	}
}

// A harness may make its next call before the relay is done with the last.
func TestAgentCheckpointsWaitForACallThatIsEnding(t *testing.T) {
	c := checkpointRun(t, agentrunproto.Checkpoints{MaxBytes: 1 << 20, MaxSteps: 10})
	for range 5 {
		after := c.beforeModelCall(modelCall("{}"))
		time.AfterFunc(10*time.Millisecond, after)
	}
	time.Sleep(50 * time.Millisecond)
	if reason, steps := c.done(t); reason != "" || !slices.Equal(steps, []int{0, 1, 2, 3, 4, 5}) {
		t.Fatalf("stopped %q, steps %v", reason, steps)
	}
}

func TestAgentCheckpointsStopAtTheirLimits(t *testing.T) {
	c := checkpointRun(t, agentrunproto.Checkpoints{MaxBytes: 1 << 20, MaxSteps: 2})
	for range 4 {
		c.beforeModelCall(modelCall("{}"))()
	}
	if reason, steps := c.done(t); reason != agentrunproto.CheckpointsMaxSteps || !slices.Equal(steps, []int{0, 1, 2}) {
		t.Errorf("max steps: stopped %q, steps %v", reason, steps)
	}

	c = checkpointRun(t, agentrunproto.Checkpoints{MaxBytes: 1 << 10, MaxSteps: 10})
	c.beforeModelCall(modelCall("{}"))()
	random := make([]byte, 4<<10)
	f, err := os.Open("/dev/urandom")
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.ReadFull(f, random)
	_ = f.Close()
	if err != nil {
		t.Fatal(err)
	}
	c.write(t, "big", string(random))
	c.beforeModelCall(modelCall("{}"))()
	c.beforeModelCall(modelCall("{}"))()
	if reason, steps := c.done(t); reason != agentrunproto.CheckpointsTooLarge || !slices.Equal(steps, []int{0, 1}) {
		t.Errorf("too large: stopped %q, steps %v", reason, steps)
	}

	c = checkpointRun(t, agentrunproto.Checkpoints{MaxBytes: 1 << 20, MaxSteps: 10})
	c.freezeErr = agentrunproto.ErrWorkspaceTimeout
	c.beforeModelCall(modelCall("{}"))()
	if reason, steps := c.done(t); reason != agentrunproto.CheckpointsTimeout || !slices.Equal(steps, []int{0}) {
		t.Errorf("freeze timeout: stopped %q, steps %v", reason, steps)
	}
}
