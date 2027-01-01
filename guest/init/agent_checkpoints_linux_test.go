//go:build linux

package main

// adr: 20261224211500

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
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
	send        func(context.Context, int) error // nil: all are sent
}

func checkpointRun(t *testing.T, asked agentrunproto.Checkpoints) *checkpointed {
	t.Helper()
	return checkpointRunSending(t, asked, nil)
}

func checkpointRunSending(t *testing.T, asked agentrunproto.Checkpoints, send func(context.Context, int) error) *checkpointed {
	t.Helper()
	return checkpointRunIn(t, t.TempDir(), asked, send, "start")
}

// checkpointRunIn starts with start in the file a, and with the checkout in
// dir's repo if there is one.
func checkpointRunIn(t *testing.T, dir string, asked agentrunproto.Checkpoints, send func(context.Context, int) error, start string) *checkpointed {
	t.Helper()
	c := &checkpointed{send: send, work: filepath.Join(dir, "work"), spool: filepath.Join(dir, "spool")}
	c.write(t, "a", start)
	req := agentrunproto.Request{Checkpoints: &asked,
		KeepWorkspace: &agentrunproto.KeepWorkspace{MaxBytes: 1 << 20, MaxExtractedBytes: 1 << 20, MaxEntries: 100, HomePaths: []string{".s"}},
		SendCheckpoint: func(ctx context.Context, cp agentrunproto.Checkpoint, archive io.Reader) error {
			if c.send != nil {
				if err := c.send(ctx, cp.Step); err != nil {
					return err
				}
			}
			if n, _ := io.Copy(io.Discard, archive); n != cp.Bytes {
				t.Errorf("checkpoint %d: %d bytes, announced %d", cp.Step, n, cp.Bytes)
			}
			c.sent = append(c.sent, cp)
			return nil
		}}
	dirs := agentrunproto.WorkspaceDirs{Work: c.work, Repo: filepath.Join(dir, "repo"), Home: filepath.Join(dir, "home")}
	var checkout *agentrunproto.WorkspaceState
	if _, err := os.Stat(dirs.Repo); err == nil {
		if checkout, err = agentrunproto.ScanCheckout(dirs, *req.KeepWorkspace, agentWorkspaceSkip, time.Now().Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	c.agentCheckpoints = startAgentCheckpoints(context.Background(), slog.New(slog.DiscardHandler), req,
		dirs, checkout, c.spool,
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
	c.beforeModelCall(modelCall("{}")) // a call that outlives the harness changes nothing
	return reason, steps
}

func modelCall(body string) *http.Request {
	return httptest.NewRequest(http.MethodPost, "/i/x/v1/messages", strings.NewReader(body))
}

// What is written just before the first checkpoint, as a run's checkout is,
// is not stored again by the next one.
func TestAgentCheckpointsStoreTheStartOnce(t *testing.T) {
	dir := t.TempDir()
	checkout := make([]byte, 200<<10)
	_, _ = rand.Read(checkout)
	c := checkpointRunIn(t, dir, agentrunproto.Checkpoints{MaxBytes: 1 << 20, MaxSteps: 10}, nil, string(checkout))
	c.beforeModelCall(modelCall("{}"))
	if reason, steps := c.done(t); reason != "" || !slices.Equal(steps, []int{0, 1}) {
		t.Fatalf("%q, %v", reason, steps)
	}
	if c.sent[0].Bytes < 200<<10 || c.sent[1].Bytes > 10<<10 {
		t.Errorf("checkpoints of %d and %d bytes; want the checkout only in the first", c.sent[0].Bytes, c.sent[1].Bytes)
	}
}

// A checkout the run did not change is in no checkpoint, however large it is.
func TestAgentCheckpointsLeaveOutTheCheckout(t *testing.T) {
	dir := t.TempDir()
	checkout := make([]byte, 200<<10)
	_, _ = rand.Read(checkout)
	if err := errors.Join(os.Mkdir(filepath.Join(dir, "repo"), 0o755), os.WriteFile(filepath.Join(dir, "repo", "big"), checkout, 0o644)); err != nil {
		t.Fatal(err)
	}
	c := checkpointRunIn(t, dir, agentrunproto.Checkpoints{MaxBytes: 20 << 10, MaxSteps: 10}, nil, "start")
	if err := os.WriteFile(filepath.Join(dir, "repo", "new"), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	c.beforeModelCall(modelCall("{}"))
	if reason, steps := c.done(t); reason != "" || !slices.Equal(steps, []int{0, 1}) {
		t.Fatalf("%q, %v", reason, steps)
	}
	if !c.sent[0].FromCheckout || c.sent[1].FromCheckout {
		t.Errorf("sent %+v; want only the first to say it starts from the checkout", c.sent)
	}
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
		c.beforeModelCall(r)
		_, ms, _ := strings.Cut(r.Header.Get(api.AgentRunStepHeader), ";")
		if held, err := strconv.Atoi(ms); err != nil || time.Duration(held)*time.Millisecond > time.Since(begun) || time.Since(begun)-time.Duration(held)*time.Millisecond > 100*time.Millisecond {
			t.Errorf("held for %s and says %q", time.Since(begun), ms)
		}
		if got, err := io.ReadAll(r.Body); err != nil || string(got) != body {
			t.Errorf("the call goes on with %q, %v; want %q", got, err, body)
		}
		return time.Since(begun)
	}
	call(`no results`)
	write(`{"id":"one"}` + "\n" + `{"tool_use_id":"one","content":"the first`) // the line is not whole yet
	time.AfterFunc(100*time.Millisecond, func() { write(` and the rest"}` + "\n") })
	if took := call(one); took < 100*time.Millisecond {
		t.Errorf("went on after %s, before the session was written", took)
	}
	call(one + two) // two is never in time
	if took := call(one + two); took > 500*time.Millisecond {
		t.Errorf("waited %s again for a result given up on", took)
	}
	write(two + three + "\n")
	if took := call(one + two + three); took > 500*time.Millisecond {
		t.Errorf("a written session took %s", took)
	}
	if reason, steps := c.done(t); reason != "" || !slices.Equal(steps, []int{0, 1, 2, 4, 5}) {
		t.Fatalf("stopped %q, steps %v", reason, steps)
	}
}

// A call whose body never ends holds up neither the others nor the end.
func TestAgentCheckpointsAreNotHeldByAnUnfinishedCall(t *testing.T) {
	c := checkpointRun(t, agentrunproto.Checkpoints{MaxBytes: 1 << 20, MaxSteps: 10, SessionResultKey: "tool_use_id"})
	body, sender := io.Pipe()
	stuck, reading, over := modelCall(""), make(chan struct{}), make(chan struct{})
	stuck.Body = body
	go func() {
		defer close(over)
		c.beforeModelCall(stuck)
	}()
	go func() {
		_, _ = sender.Write([]byte("{")) // returns once the call is being read
		close(reading)
	}()
	<-reading
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		c.beforeModelCall(modelCall("{}"))
		if reason, steps := c.done(t); reason != "" || !slices.Equal(steps, []int{0, 1}) {
			t.Errorf("stopped %q, steps %v", reason, steps)
		}
	}()
	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		t.Error("the run waits for the unfinished call")
	}
	_ = sender.Close()
	<-over
	<-ended
}

// Checkpoints that were taken and not sent have a reason too.
func TestAgentCheckpointsSayWhySomeWereNotSent(t *testing.T) {
	c := checkpointRunSending(t, agentrunproto.Checkpoints{MaxBytes: 1 << 20, MaxSteps: 2}, func(_ context.Context, step int) error {
		if step == 1 {
			return io.ErrClosedPipe
		}
		return nil
	})
	for range 4 { // past its count as well
		c.beforeModelCall(modelCall("{}"))
	}
	if reason, steps := c.done(t); reason != agentrunproto.CheckpointsFailed || !slices.Equal(steps, []int{0}) {
		t.Errorf("a failed send: stopped %q, steps %v", reason, steps)
	}

	c = checkpointRunSending(t, agentrunproto.Checkpoints{MaxBytes: 1 << 20, MaxSteps: 10}, func(ctx context.Context, step int) error {
		if step == 0 {
			return nil
		}
		<-ctx.Done()
		return ctx.Err()
	})
	c.beforeModelCall(modelCall("{}"))
	if reason := c.finish(20 * time.Millisecond); reason != agentrunproto.CheckpointsTimeout || len(c.sent) != 1 {
		t.Errorf("a slow send: stopped %q, sent %d", reason, len(c.sent))
	}
}

// Only calls of the first conversation are steps to go back to, whatever else
// is under way: a resumed harness goes on with that conversation.
func TestAgentCheckpointsFollowTheMainConversation(t *testing.T) {
	c := checkpointRun(t, agentrunproto.Checkpoints{MaxBytes: 1 << 20, MaxSteps: 10, SessionResultKey: "tool_use_id",
		ConversationHeaders: []string{"X-Session", "X-Agent"}})
	for i, call := range [][3]string{{"main", "", "{}"}, {"main", "sub1", `{"tool_use_id":"unwritten"}`}, {"main", "sub2", "{}"}, {"main", "", "{}"},
		{"another harness", "", "{}"}, {"main", "", "{}"}} {
		r := modelCall(call[2])
		r.Header.Set("X-Session", call[0])
		if call[1] != "" {
			r.Header.Set("X-Agent", call[1])
		}
		r.Header.Set(api.AgentRunStepHeader, "9") // the harness's own is replaced
		c.write(t, strconv.Itoa(i), "x")
		c.beforeModelCall(r)
		if got := r.Header.Values(api.AgentRunStepHeader); len(got) != 1 || !strings.HasPrefix(got[0], strconv.Itoa(i+1)+";") {
			t.Errorf("call %d is labelled %v", i+1, got)
		}
	}
	if reason, steps := c.done(t); reason != "" || !slices.Equal(steps, []int{0, 1, 4, 6}) {
		t.Fatalf("stopped %q, steps %v", reason, steps)
	}
}

func TestAgentCheckpointsStopAtTheirLimits(t *testing.T) {
	c := checkpointRun(t, agentrunproto.Checkpoints{MaxBytes: 1 << 20, MaxSteps: 2})
	for range 4 {
		c.beforeModelCall(modelCall("{}"))
	}
	if reason, steps := c.done(t); reason != agentrunproto.CheckpointsMaxSteps || !slices.Equal(steps, []int{0, 1, 2}) {
		t.Errorf("max steps: stopped %q, steps %v", reason, steps)
	}

	c = checkpointRun(t, agentrunproto.Checkpoints{MaxBytes: 1 << 10, MaxSteps: 10})
	c.beforeModelCall(modelCall("{}"))
	random := make([]byte, 4<<10)
	if _, err := rand.Read(random); err != nil {
		t.Fatal(err)
	}
	c.write(t, "big", string(random))
	c.beforeModelCall(modelCall("{}"))
	c.beforeModelCall(modelCall("{}"))
	if reason, steps := c.done(t); reason != agentrunproto.CheckpointsTooLarge || !slices.Equal(steps, []int{0, 1}) {
		t.Errorf("too large: stopped %q, steps %v", reason, steps)
	}

	c = checkpointRun(t, agentrunproto.Checkpoints{MaxBytes: 1 << 20, MaxSteps: 10})
	c.freezeErr = agentrunproto.ErrWorkspaceTimeout
	c.beforeModelCall(modelCall("{}"))
	if reason, steps := c.done(t); reason != agentrunproto.CheckpointsTimeout || !slices.Equal(steps, []int{0}) {
		t.Errorf("freeze timeout: stopped %q, steps %v", reason, steps)
	}
}
