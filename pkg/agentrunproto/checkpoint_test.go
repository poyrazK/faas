// adr: 20261224211500
package agentrunproto_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
)

// layers takes checkpoints of one workspace.
type layers struct {
	dirs     agentrunproto.WorkspaceDirs
	state    *agentrunproto.WorkspaceState
	archives [][]byte
}

func (l *layers) take(t *testing.T) {
	t.Helper()
	var out bytes.Buffer
	state, err := agentrunproto.WriteWorkspaceChanges(&out, l.dirs, keep(), map[string]bool{"work/output/result.json": true}, l.state, time.Now().Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	l.state, l.archives = state, append(l.archives, out.Bytes())
}

// restore unpacks the first n checkpoints and lists what they hold.
func (l *layers) restore(t *testing.T, n int) map[string]string {
	t.Helper()
	to := workspaceDirs(t)
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(to.Work, "a/b"), 0o700) }) // so it can be removed
	archive := bytes.Join(l.archives[:n], nil)
	limits := extractLimits(archive)
	limits.Layers = n
	if err := agentrunproto.ExtractWorkspace(bytes.NewReader(archive), to, keepOwner, limits, time.Now().Add(time.Minute)); err != nil {
		t.Fatalf("restore %d checkpoints: %v", n, err)
	}
	return tree(t, to)
}

// tree is every path of a workspace with its type, mode and content.
func tree(t *testing.T, dirs agentrunproto.WorkspaceDirs) map[string]string {
	t.Helper()
	found := map[string]string{}
	for top, dir := range map[string]string{"work": dirs.Work, "repo": dirs.Repo, "home": dirs.Home} {
		err := filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(dir, p)
			content := ""
			switch {
			case rel == ".":
				return nil
			case info.Mode().IsRegular():
				raw, err := os.ReadFile(p)
				if err != nil {
					return err
				}
				content = string(raw)
			case info.Mode()&os.ModeSymlink != 0:
				content, _ = os.Readlink(p)
				found[top+"/"+rel] = "link " + content
				return nil
			}
			at := info.ModTime().UTC().Format(time.RFC3339)
			if top == "home" && rel == ".codex" {
				at = "any time" // only the sessions folder below it is saved
			}
			found[top+"/"+rel] = info.Mode().String() + " " + at + " " + content
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return found
}

func TestCheckpointsRestoreEveryStep(t *testing.T) {
	l := &layers{dirs: workspaceDirs(t)}
	work, home := l.dirs.Work, l.dirs.Home
	do := func(errs ...error) {
		t.Helper()
		if err := errors.Join(errs...); err != nil {
			t.Fatal(err)
		}
	}
	steps := []func(){
		func() {
			put(t, work, "keep.txt", "same", 0o644)
			put(t, work, "a/b/one", "1", 0o644)
			put(t, work, "a/b/two", "2", 0o600)
			put(t, work, "becomes-dir", "file", 0o644)
			put(t, work, "becomes-file/x", "x", 0o644)
			put(t, l.dirs.Repo, "main.go", "package main", 0o644)
			do(os.Symlink("keep.txt", filepath.Join(work, "link")))
		},
		func() { put(t, home, ".codex/sessions/s.jsonl", "call1", 0o600) },
		func() {
			put(t, work, "a/b/one", "one", 0o644)
			do(os.Remove(filepath.Join(l.dirs.Repo, "main.go")), os.Chmod(filepath.Join(work, "a/b/two"), 0o755))
		},
		func() {
			do(os.RemoveAll(filepath.Join(work, "a")), os.Remove(filepath.Join(work, "becomes-dir")), os.RemoveAll(filepath.Join(work, "becomes-file")),
				os.Remove(filepath.Join(work, "link")))
			put(t, work, "becomes-dir/deep/y", "y", 0o644)
			put(t, work, "becomes-file", "now a file", 0o644)
			put(t, work, "link/z", "z", 0o644)
		},
		func() {
			put(t, work, "a/b/one", "back", 0o644)
			put(t, home, ".codex/sessions/s.jsonl", "call1 call2", 0o600)
			do(os.Chmod(filepath.Join(work, "a/b"), 0o500))
			t.Cleanup(func() { _ = os.Chmod(filepath.Join(work, "a/b"), 0o700) })
		},
		func() {},
	}
	var want []map[string]string
	for i, step := range steps {
		step()
		l.take(t)
		want = append(want, tree(t, l.dirs))
		if l.state.Session() != (i > 0) {
			t.Fatalf("step %d: session %v", i, l.state.Session())
		}
	}
	for i := range steps {
		got := l.restore(t, i+1)
		for name, w := range want[i] {
			// .codex only leads to the session files and is not saved itself, so
			// it is as old as the restore.
			if _, saved := got[name]; got[name] != w && (name != "home/.codex" || !saved) {
				t.Errorf("step %d: %s is %q, want %q", i, name, got[name], w)
			}
		}
		for name := range got {
			if _, ok := want[i][name]; !ok {
				t.Errorf("step %d: %s should be gone", i, name)
			}
		}
	}
}

func TestCheckpointHoldsOnlyChanges(t *testing.T) {
	l := &layers{dirs: workspaceDirs(t)}
	put(t, l.dirs.Work, "big", string(bytes.Repeat([]byte("0123456789abcdef"), 1<<14)), 0o644)
	random := sha256.Sum256([]byte("incompressible"))
	put(t, l.dirs.Work, "small", hex.EncodeToString(random[:]), 0o644)
	time.Sleep(50 * time.Millisecond) // past the window in which a change may not show
	l.take(t)
	l.take(t)
	put(t, l.dirs.Work, "output/result.json", `{"left":"out"}`, 0o644)
	l.take(t)
	if base, same := len(l.archives[0]), len(l.archives[1]); same >= base || same > 200 {
		t.Fatalf("an unchanged workspace makes %d bytes after %d", same, base)
	}
	if got := l.restore(t, 3); got["work/output/result.json"] != "" || got["work/big"] == "" {
		t.Fatalf("restored %d entries, result.json %q", len(got), got["work/output/result.json"])
	}
}

// A file changed right after a checkpoint, to the same size and with its
// time set back, still counts as changed.
func TestCheckpointSeesAChangeWithinTheClocksTick(t *testing.T) {
	l := &layers{dirs: workspaceDirs(t)}
	at := time.Now()
	for i, content := range []string{"aaa", "bbb", "ccc", "ddd"} {
		put(t, l.dirs.Work, "f", content, 0o644)
		if err := os.Chtimes(filepath.Join(l.dirs.Work, "f"), at, at); err != nil {
			t.Fatal(err)
		}
		l.take(t)
		got := l.restore(t, i+1)["work/f"]
		if got[len(got)-3:] != content {
			t.Fatalf("checkpoint %d holds %q, want %q", i, got, content)
		}
	}
}

func TestCheckpointLimits(t *testing.T) {
	dirs := workspaceDirs(t)
	put(t, dirs.Work, "a", "aaaa", 0o644)
	put(t, dirs.Work, "b", "bbbb", 0o644)
	small := keep()
	small.MaxExtractedBytes = 7
	few := keep()
	few.MaxEntries = 1
	for _, k := range []agentrunproto.KeepWorkspace{small, few} {
		if _, err := agentrunproto.WriteWorkspaceChanges(io.Discard, dirs, k, nil, nil, time.Now().Add(time.Minute)); !errors.Is(err, agentrunproto.ErrWorkspaceTooLarge) {
			t.Fatalf("%+v: %v", k, err)
		}
	}
	if _, err := agentrunproto.WriteWorkspaceChanges(io.Discard, dirs, keep(), nil, nil, time.Now()); !errors.Is(err, agentrunproto.ErrWorkspaceTimeout) {
		t.Fatalf("past the deadline: %v", err)
	}
}

// Both states are within the limit of 100 entries, and so is what changed,
// though the archive names more files than that.
func TestCheckpointThatReplacesManyFilesIsRestored(t *testing.T) {
	l := &layers{dirs: workspaceDirs(t)}
	for i := range 80 {
		put(t, l.dirs.Work, fmt.Sprintf("old-%d", i), "1", 0o644)
	}
	l.take(t)
	for i := range 80 {
		if err := os.Remove(filepath.Join(l.dirs.Work, fmt.Sprintf("old-%d", i))); err != nil {
			t.Fatal(err)
		}
		put(t, l.dirs.Work, fmt.Sprintf("new-%d", i), "2", 0o644)
	}
	l.take(t)
	got := l.restore(t, 2)
	if len(got) != 80 {
		t.Errorf("restored %d files, want the 80 new ones", len(got))
	}
}

func TestRestoreCountsItsArchives(t *testing.T) {
	l := &layers{dirs: workspaceDirs(t)}
	put(t, l.dirs.Work, "a", "1", 0o644)
	l.take(t)
	put(t, l.dirs.Work, "a", "2", 0o644)
	l.take(t)
	archive := bytes.Join(l.archives, nil)
	for _, n := range []int{0, 1, 3} {
		limits := extractLimits(archive)
		limits.Layers = n
		if err := agentrunproto.ExtractWorkspace(bytes.NewReader(archive), workspaceDirs(t), keepOwner, limits, time.Now().Add(time.Minute)); !errors.Is(err, agentrunproto.ErrInputDrive) {
			t.Errorf("%d archives asked for, 2 there: %v", n, err)
		}
	}
}

func TestCheckpointConversationHeaders(t *testing.T) {
	for want, headers := range map[bool][][]string{
		true:  {nil, {"X-Session-Id"}, {"a", "b", "c", "d"}},
		false: {{""}, {"X Session"}, {"a:b"}, {"a", "b", "c", "d", "e"}},
	} {
		for _, h := range headers {
			req := checkpointRequest()
			req.Checkpoints.ConversationHeaders = h
			if err := req.Validate(); (err == nil) != want {
				t.Errorf("%q: %v", h, err)
			}
		}
	}
}

func checkpointRequest() agentrunproto.Request {
	k := keep()
	return agentrunproto.Request{Version: agentrunproto.Version, RunID: "run", Command: []string{"true"}, TimeoutSec: 60, MaxLogBytes: 1 << 10,
		KeepWorkspace: &k, Checkpoints: &agentrunproto.Checkpoints{MaxBytes: 1 << 20, MaxSteps: 2}}
}

// exchangeCheckpoints runs one request whose handler sends cps.
func exchangeCheckpoints(t *testing.T, req agentrunproto.Request, receive agentrunproto.OutputReceiver,
	send func(context.Context, agentrunproto.Request, io.Writer)) (agentrunproto.Result, error) {
	t.Helper()
	host, guest := net.Pipe()
	defer func() { _ = host.Close() }()
	go func() {
		defer func() { _ = guest.Close() }()
		_ = agentrunproto.Serve(context.Background(), guest, func(ctx context.Context, req agentrunproto.Request, stdout, _ io.Writer, _ <-chan struct{}) (agentrunproto.Result, error) {
			send(ctx, req, stdout)
			return agentrunproto.Result{Status: agentrunproto.StatusSucceeded, CheckpointsStopped: agentrunproto.CheckpointsMaxSteps}, nil
		})
	}()
	ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	return agentrunproto.Run(ctx, host, req, receive, nil)
}

func announce(step int, archive []byte) agentrunproto.Checkpoint {
	sum := sha256.Sum256(archive)
	return agentrunproto.Checkpoint{Step: step, SHA256: hex.EncodeToString(sum[:]), Bytes: int64(len(archive)), Session: step > 0}
}

func TestCheckpointExchange(t *testing.T) {
	base, change := bytes.Repeat([]byte("base"), 200_000), []byte("change")
	got := map[int][]byte{}
	var last agentrunproto.Checkpoint
	result, err := exchangeCheckpoints(t, checkpointRequest(), func(_ context.Context, stream string, chunk []byte) error {
		switch stream {
		case agentrunproto.StreamCheckpoint:
			last = agentrunproto.Checkpoint{}
			return json.Unmarshal(chunk, &last)
		case agentrunproto.StreamCheckpointData:
			got[last.Step] = append(got[last.Step], chunk...)
		}
		return nil
	}, func(ctx context.Context, req agentrunproto.Request, stdout io.Writer) {
		_ = req.SendCheckpoint(ctx, announce(0, base), bytes.NewReader(base))
		_, _ = stdout.Write([]byte("between"))
		_ = req.SendCheckpoint(ctx, announce(3, change), bytes.NewReader(change))
	})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got[0], base) || !bytes.Equal(got[3], change) || !last.Session || string(result.Stdout) != "between" ||
		result.CheckpointsStopped != agentrunproto.CheckpointsMaxSteps {
		t.Fatalf("base %d bytes, change %q, last %+v, result %+v", len(got[0]), got[3], last, result)
	}
}

// A checkpoint cut short by the end of the run does not cost the run its
// result; what the request did not allow does.
func TestCheckpointExchangeRefusals(t *testing.T) {
	x := []byte("x")
	notAsked := checkpointRequest()
	notAsked.Checkpoints = nil
	for _, tc := range []struct {
		name string
		req  agentrunproto.Request
		send []agentrunproto.Checkpoint
		want error
	}{
		{"cut short", checkpointRequest(), []agentrunproto.Checkpoint{{Step: 0, SHA256: announce(0, x).SHA256, Bytes: 5}}, nil},
		{"no base", checkpointRequest(), []agentrunproto.Checkpoint{announce(1, x)}, agentrunproto.ErrInvalidResult},
		{"out of order", checkpointRequest(), []agentrunproto.Checkpoint{announce(0, x), announce(2, x), announce(1, x)}, agentrunproto.ErrInvalidResult},
		{"too many", checkpointRequest(), []agentrunproto.Checkpoint{announce(0, x), announce(1, x), announce(2, x), announce(3, x)}, agentrunproto.ErrOutputLimitExceeded},
		{"too large", checkpointRequest(), []agentrunproto.Checkpoint{{Step: 0, SHA256: announce(0, x).SHA256, Bytes: 2 << 20}}, agentrunproto.ErrOutputLimitExceeded},
	} {
		_, err := exchangeCheckpoints(t, tc.req, nil, func(ctx context.Context, req agentrunproto.Request, _ io.Writer) {
			for _, cp := range tc.send {
				_ = req.SendCheckpoint(ctx, cp, bytes.NewReader(x))
			}
		})
		if !errors.Is(err, tc.want) || (tc.want == nil && err != nil) {
			t.Errorf("%s: %v, want %v", tc.name, err, tc.want)
		}
	}
	if _, err := exchangeCheckpoints(t, notAsked, nil, func(_ context.Context, req agentrunproto.Request, _ io.Writer) {
		if req.SendCheckpoint != nil {
			t.Error("a run without checkpoints can send them")
		}
	}); !errors.Is(err, agentrunproto.ErrGuestFailed) { // the guest refuses to report checkpoints_stopped
		t.Errorf("not asked: %v", err)
	}
}

func TestCheckpointRequests(t *testing.T) {
	for name, change := range map[string]func(*agentrunproto.Request){
		"no workspace":   func(r *agentrunproto.Request) { r.KeepWorkspace = nil },
		"no session":     func(r *agentrunproto.Request) { r.KeepWorkspace.HomePaths = nil },
		"no bytes":       func(r *agentrunproto.Request) { r.Checkpoints.MaxBytes = 0 },
		"past the drive": func(r *agentrunproto.Request) { r.Checkpoints.MaxBytes = agentrunproto.InputDriveBytes },
		"too many":       func(r *agentrunproto.Request) { r.Checkpoints.MaxSteps = api.AgentRunCheckpointsMax + 1 },
	} {
		req := checkpointRequest()
		change(&req)
		if err := req.Validate(); !errors.Is(err, agentrunproto.ErrInvalidRequest) {
			t.Errorf("%s: %v", name, err)
		}
	}
	req := checkpointRequest()
	if err := req.Validate(); err != nil {
		t.Error(err)
	}
}
