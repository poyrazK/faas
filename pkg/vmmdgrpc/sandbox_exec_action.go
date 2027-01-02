package vmmdgrpc

// Exec session actions (ADR-20261207200000 §2). gregale_sandbox's exec,
// file_read, file_write and file_list run over the guest's sandbox protocol,
// like a data-plane call, so they work on any image a session boots. Each
// answers JSON with exit code 0; an action that could not run ends with exit
// code -1 and the reason.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"time"
	"unicode/utf8"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// execActionSlack is the time past an exec action's own timeout vmmd waits
// for the guest's answer.
const execActionSlack = 15 * time.Second

// execActionInput is an exec action's fields as api.ValidateSandboxExecAction
// checks them.
func execActionInput(a *vmmdpb.RunSandboxAction) api.SandboxExecAction {
	e := a.GetExec()
	return api.SandboxExecAction{Argv: e.GetArgv(), Shell: e.GetShell(), Workdir: e.GetWorkdir(), Env: e.GetEnv(),
		TimeoutS: int(e.GetTimeoutS()), Path: e.GetPath(), Content: e.GetContent(), Mode: e.GetMode(), Depth: int(e.GetDepth())}
}

// execActionCheck refuses an exec action vmmd cannot run, or answers "".
func execActionCheck(a *vmmdpb.RunSandboxAction, wake fcvm.SandboxWakeRequest) string {
	if a.GetExec() == nil {
		return "the action carries no exec fields"
	}
	return api.ValidateSandboxExecAction(wake.Plan, a.GetKind(), execActionInput(a))
}

// runExecAction runs one exec session action in the session's guest and
// returns its JSON answer, or why it could not run.
func (s *Server) runExecAction(ctx context.Context, wake fcvm.SandboxWakeRequest, a *vmmdpb.RunSandboxAction) ([]byte, error) {
	sessions, ok := s.vmm.(sandboxSessions)
	if !ok {
		return nil, errors.New("this node cannot reach sandbox sessions")
	}
	in := execActionInput(a)
	timeout := time.Duration(api.SandboxExecTimeout(wake.Plan, a.GetKind(), in.TimeoutS)) * time.Second
	conn, err := dialSessionGuest(ctx, sessions, wake.Instance, wake.SandboxID)
	if err != nil {
		return nil, errors.New("the session's VM did not answer")
	}
	defer func() { _ = conn.Close() }()
	// The action's own time starts once the guest is connected.
	ctx, cancel := context.WithTimeout(ctx, timeout+execActionSlack)
	defer cancel()
	if api.IsArtifactTransfer(a.GetKind()) {
		return s.transferAgentArtifact(ctx, conn, wake.AccountID, a)
	}
	switch a.GetKind() {
	case api.SandboxExecActionExec:
		return execCommand(ctx, conn, in, timeout)
	case api.SandboxExecActionFileRead:
		return execFileRead(ctx, conn, in)
	case api.SandboxExecActionFileWrite:
		return execFileWrite(ctx, conn, in)
	case api.SandboxExecActionFileList:
		return execFileList(ctx, conn, in)
	}
	return nil, fmt.Errorf("unknown exec session action %s", a.GetKind())
}

// guestError is the guest's refusal as the agent reads it.
func guestError(err error) error {
	var p *sandboxproto.GuestError
	if errors.As(err, &p) {
		return fmt.Errorf("%s: %s", p.Code, p.Message)
	}
	return err
}

func execCommand(ctx context.Context, conn net.Conn, in api.SandboxExecAction, timeout time.Duration) ([]byte, error) {
	req := sandboxproto.Request{Op: sandboxproto.OpExec, Argv: in.Command(), Workdir: in.Workdir, Env: in.Env,
		TimeoutMillis: timeout.Milliseconds(), MaxOutputBytes: sandboxproto.MaxOutputBytes}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	stdout, stderr := newHeadTail(), newHeadTail()
	var res sandboxproto.ExecResult
	err := sandboxproto.Do(ctx, conn, req, func(stream uint32, data []byte) error {
		switch stream {
		case sandboxproto.FrameStdout:
			stdout.Write(data)
		case sandboxproto.FrameStderr:
			stderr.Write(data)
		}
		return nil
	}, &res)
	if err != nil {
		return nil, guestError(err)
	}
	out := api.SandboxExecResult{ExitCode: res.ExitCode, Signal: res.Signal, TimedOut: res.TimedOut, WallTimeMillis: res.WallTimeMillis}
	outText, _ := stdout.String()
	errText, _ := stderr.String()
	out.Hint = api.SandboxCommandHint(api.SandboxCommandEnd{SandboxCommandTermination: res.SandboxCommandTermination,
		ExitCode: res.ExitCode, TimedOut: res.TimedOut, Stdout: outText, Stderr: errText})
	return fitExecResult(out, stdout, stderr), nil
}

// fitExecResult keeps as much of each stream as fits the action's output
// cap, dropping the middle of the larger stream first.
func fitExecResult(out api.SandboxExecResult, stdout, stderr *headTail) []byte {
	for {
		out.Stdout, out.StdoutDropped = stdout.String()
		out.Stderr, out.StderrDropped = stderr.String()
		raw, _ := json.Marshal(out)
		if len(raw) <= api.SandboxTaskOutputMaxBytes {
			return raw
		}
		if stdout.Len() >= stderr.Len() {
			stdout.Shrink()
		} else {
			stderr.Shrink()
		}
	}
}

func execFileRead(ctx context.Context, conn net.Conn, in api.SandboxExecAction) ([]byte, error) {
	req := sandboxproto.Request{Op: sandboxproto.OpFileRead, Path: in.Path, MaxBytes: api.SandboxExecFileReadMaxBytes}
	var body bytes.Buffer
	var res sandboxproto.TransferResult
	err := sandboxproto.Do(ctx, conn, req, func(_ uint32, data []byte) error {
		body.Write(data)
		return nil
	}, &res)
	if err != nil {
		return nil, guestError(err)
	}
	content := body.Bytes()
	for {
		out := api.SandboxExecFileRead{Path: in.Path, Bytes: res.Bytes, Truncated: res.Truncated || len(content) < body.Len()}
		if utf8.Valid(content) {
			out.Content = string(content)
		} else {
			out.Content, out.Encoding = base64.StdEncoding.EncodeToString(content), "base64"
		}
		raw, _ := json.Marshal(out)
		if len(raw) <= api.SandboxTaskOutputMaxBytes || len(content) == 0 {
			return raw, nil
		}
		content = cutRunes(content, len(content)/2)
	}
}

// cutRunes is b's first n bytes, backed up to a rune boundary so UTF-8
// text stays text.
func cutRunes(b []byte, n int) []byte {
	for n > 0 && n < len(b) && !utf8.RuneStart(b[n]) {
		n--
	}
	return b[:n]
}

func execFileWrite(ctx context.Context, conn net.Conn, in api.SandboxExecAction) ([]byte, error) {
	return execWriteBounded(ctx, conn, in, api.SandboxExecWriteMaxBytes)
}

func execWriteBounded(ctx context.Context, conn net.Conn, in api.SandboxExecAction, limit int64) ([]byte, error) {
	req := sandboxproto.Request{Op: sandboxproto.OpFileWrite, Path: in.Path, Mode: in.Mode, Parents: true,
		MaxBytes: limit}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	c, err := sandboxproto.Start(ctx, conn, req)
	if err != nil {
		return nil, guestError(err)
	}
	defer func() { _ = c.Close() }()
	// The guest's reads ignore ctx: closing the call ends a stalled one,
	// as sandboxproto.Do does.
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	if err := c.Upload(ctx, bytes.NewReader(in.Content)); err != nil {
		return nil, guestError(err)
	}
	raw, err := c.Wait(ctx, func(uint32, []byte) error { return nil })
	if err != nil {
		return nil, guestError(err)
	}
	var res sandboxproto.TransferResult
	if err := sandboxproto.DecodeStrict(raw, &res); err != nil {
		return nil, err
	}
	return json.Marshal(api.SandboxExecFileWritten{Path: in.Path, Bytes: res.Bytes})
}

func execFileList(ctx context.Context, conn net.Conn, in api.SandboxExecAction) ([]byte, error) {
	path := in.Path
	if path == "" {
		path = "."
	}
	req := sandboxproto.Request{Op: sandboxproto.OpFileList, Path: path, Depth: in.Depth}
	var res sandboxproto.FileList
	if err := sandboxproto.Do(ctx, conn, req, func(uint32, []byte) error { return nil }, &res); err != nil {
		return nil, guestError(err)
	}
	if len(res.Entries) > api.SandboxExecListEntriesMax {
		res.Entries, res.Truncated = res.Entries[:api.SandboxExecListEntriesMax], true
	}
	for {
		raw, _ := json.Marshal(res)
		if len(raw) <= api.SandboxTaskOutputMaxBytes || len(res.Entries) == 0 {
			return raw, nil
		}
		res.Entries, res.Truncated = res.Entries[:len(res.Entries)/2], true
	}
}

// headTail keeps a stream's first api.SandboxExecStreamHeadBytes and its
// last bytes up to tailCap, and counts the bytes between that it dropped.
type headTail struct {
	head    []byte
	tail    []byte
	tailCap int
	dropped int64
}

func newHeadTail() *headTail {
	return &headTail{tailCap: api.SandboxTaskOutputMaxBytes/2 - api.SandboxExecStreamHeadBytes}
}

func (h *headTail) Write(p []byte) {
	if room := api.SandboxExecStreamHeadBytes - len(h.head); room > 0 {
		n := min(room, len(p))
		h.head, p = append(h.head, p[:n]...), p[n:]
	}
	h.tail = append(h.tail, p...)
	// Trimming at twice the cap keeps appends amortized.
	if len(h.tail) > 2*h.tailCap {
		h.trim()
	}
}

func (h *headTail) trim() {
	if over := len(h.tail) - h.tailCap; over > 0 {
		h.dropped += int64(over)
		h.tail = append(h.tail[:0], h.tail[over:]...)
	}
}

// Len is the bytes kept.
func (h *headTail) Len() int {
	h.trim()
	return len(h.head) + len(h.tail)
}

// Shrink halves what the stream keeps: its tail, then its head.
func (h *headTail) Shrink() {
	h.trim()
	switch {
	case len(h.tail) > 0:
		h.tailCap = len(h.tail) / 2
		h.trim()
	case len(h.head) > 0:
		h.dropped += int64(len(h.head) - len(h.head)/2)
		h.head = h.head[:len(h.head)/2]
	}
}

// String is the kept bytes, with a marker where bytes were dropped, and
// how many were.
func (h *headTail) String() (string, int64) {
	h.trim()
	if h.dropped == 0 {
		return string(h.head) + string(h.tail), 0
	}
	// The cuts fall on rune boundaries: a split rune's bytes go with the
	// dropped ones, so the answer's JSON keeps no U+FFFD at the marker.
	head, tail := wholeRunesHead(h.head), h.tail
	for i := 0; i < utf8.UTFMax && len(tail) > 0 && !utf8.RuneStart(tail[0]); i++ {
		tail = tail[1:]
	}
	dropped := h.dropped + int64(len(h.head)-len(head)+len(h.tail)-len(tail))
	return string(head) + fmt.Sprintf("\n[... %d bytes dropped ...]\n", dropped) + string(tail), dropped
}

// wholeRunesHead is b without a rune its end cuts short.
func wholeRunesHead(b []byte) []byte {
	for i := len(b) - 1; i >= 0 && i >= len(b)-utf8.UTFMax; i-- {
		if utf8.RuneStart(b[i]) {
			if utf8.FullRune(b[i:]) {
				return b
			}
			return b[:i]
		}
	}
	return b
}
