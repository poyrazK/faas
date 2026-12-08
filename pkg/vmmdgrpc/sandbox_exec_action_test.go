// adr: 20261207200000 §2 — exec session actions run over the guest's
// sandbox protocol: exec keeps both streams with their ends, file actions
// read, write and list the workspace, and every answer fits the action's
// output cap.
package vmmdgrpc

import (
	"context"
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// execGuest serves handler on one end of a pipe and returns the other.
func execGuest(t *testing.T, handler sandboxproto.Handler) net.Conn {
	t.Helper()
	host, guest := net.Pipe()
	go func() { _ = sandboxproto.Serve(context.Background(), guest, handler) }()
	t.Cleanup(func() { _ = host.Close() })
	return host
}

func TestExecCommandKeepsBothStreamsAndTheirEnds(t *testing.T) {
	var got sandboxproto.Request
	conn := execGuest(t, func(_ context.Context, req sandboxproto.Request, call *sandboxproto.Call) (any, error) {
		got = req
		_, _ = call.Stdout().Write([]byte(strings.Repeat("o", 300<<10) + "OUT-END"))
		_, _ = call.Stderr().Write([]byte("warning\n"))
		return sandboxproto.ExecResult{ExitCode: 3, WallTimeMillis: 12}, nil
	})
	in := api.SandboxExecAction{Shell: "make test", Workdir: "/workspace/app", Env: map[string]string{"CI": "1"}}
	raw, err := execCommand(context.Background(), conn, in, 90*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if got.Op != sandboxproto.OpExec || strings.Join(got.Argv, " ") != "sh -c make test" || got.Workdir != "/workspace/app" ||
		got.Env["CI"] != "1" || got.TimeoutMillis != 90_000 {
		t.Fatalf("guest request %+v", got)
	}
	if len(raw) > api.SandboxTaskOutputMaxBytes {
		t.Fatalf("answer is %d bytes", len(raw))
	}
	var res api.SandboxExecResult
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 3 || res.WallTimeMillis != 12 || res.Stderr != "warning\n" || !strings.HasSuffix(res.Stdout, "OUT-END") ||
		!strings.HasPrefix(res.Stdout, strings.Repeat("o", api.SandboxExecStreamHeadBytes)) || res.StdoutDropped == 0 ||
		!strings.Contains(res.Stdout, "bytes dropped ...]") {
		t.Fatalf("result exit %d, stdout %d bytes dropped %d, stderr %q", res.ExitCode, len(res.Stdout), res.StdoutDropped, res.Stderr)
	}
}

func TestExecFileActions(t *testing.T) {
	files := map[string][]byte{"notes.txt": []byte("hello"), "bin.dat": {0xff, 0xfe, 0x00}}
	var wrote sandboxproto.Request
	handler := func(_ context.Context, req sandboxproto.Request, call *sandboxproto.Call) (any, error) {
		switch req.Op {
		case sandboxproto.OpFileRead:
			b, ok := files[req.Path]
			if !ok {
				return nil, &sandboxproto.GuestError{Code: sandboxproto.CodeNotFound, Message: "no such file"}
			}
			_, _ = call.Data().Write(b)
			return sandboxproto.TransferResult{Bytes: int64(len(b))}, nil
		case sandboxproto.OpFileWrite:
			wrote = req
			var sb strings.Builder
			n, err := call.ReadUpload(&sb, req.MaxBytes)
			files[req.Path] = []byte(sb.String())
			return sandboxproto.TransferResult{Bytes: n}, err
		case sandboxproto.OpFileList:
			return sandboxproto.FileList{Entries: []sandboxproto.FileInfo{{Path: "notes.txt", Type: sandboxproto.TypeFile, Size: 5}}}, nil
		}
		return nil, &sandboxproto.GuestError{Code: "bad_request"}
	}
	ctx := context.Background()
	raw, err := execFileRead(ctx, execGuest(t, handler), api.SandboxExecAction{Path: "notes.txt"})
	var read api.SandboxExecFileRead
	if err != nil || json.Unmarshal(raw, &read) != nil || read.Content != "hello" || read.Encoding != "" || read.Bytes != 5 {
		t.Fatalf("read text %s %v", raw, err)
	}
	raw, _ = execFileRead(ctx, execGuest(t, handler), api.SandboxExecAction{Path: "bin.dat"})
	if json.Unmarshal(raw, &read) != nil || read.Encoding != "base64" || read.Content != "//4A" {
		t.Fatalf("read bytes %s", raw)
	}
	if _, err := execFileRead(ctx, execGuest(t, handler), api.SandboxExecAction{Path: "none"}); err == nil ||
		!strings.Contains(err.Error(), "no such file") {
		t.Fatalf("missing file: %v", err)
	}
	raw, err = execFileWrite(ctx, execGuest(t, handler), api.SandboxExecAction{Path: "dir/new.sh", Content: []byte("echo hi\n"), Mode: 0o755})
	var written api.SandboxExecFileWritten
	if err != nil || json.Unmarshal(raw, &written) != nil || written.Bytes != 8 || string(files["dir/new.sh"]) != "echo hi\n" ||
		!wrote.Parents || wrote.Mode != 0o755 {
		t.Fatalf("write %s %v %+v", raw, err, wrote)
	}
	raw, err = execFileList(ctx, execGuest(t, handler), api.SandboxExecAction{})
	if err != nil || !strings.Contains(string(raw), `"path":"notes.txt"`) {
		t.Fatalf("list %s %v", raw, err)
	}
}

func TestExecActionCheck(t *testing.T) {
	wake := fcvm.SandboxWakeRequest{Plan: api.PlanPro}
	if p := execActionCheck(&vmmdpb.RunSandboxAction{Kind: "exec"}, wake); p == "" {
		t.Fatal("an exec action without its fields was accepted")
	}
	ok := &vmmdpb.RunSandboxAction{Kind: "exec", Exec: &vmmdpb.RunSandboxExecAction{Argv: []string{"true"}}}
	if p := execActionCheck(ok, wake); p != "" {
		t.Fatal(p)
	}
	over := &vmmdpb.RunSandboxAction{Kind: "exec", Exec: &vmmdpb.RunSandboxExecAction{Argv: []string{"true"},
		TimeoutS: int32(api.SandboxExecActionTimeoutSec[api.PlanPro.PlanIndex()] + 1)}}
	if p := execActionCheck(over, wake); !strings.Contains(p, "timeout_s") {
		t.Fatalf("timeout over the plan: %q", p)
	}
}

func TestHeadTailShrinksToFit(t *testing.T) {
	h := newHeadTail()
	for range 100 {
		h.Write([]byte(strings.Repeat("x", 10_000)))
	}
	h.Write([]byte("END"))
	s, dropped := h.String()
	if dropped != int64(100*10_000+3-h.Len()) || !strings.HasSuffix(s, "END") {
		t.Fatalf("kept %d, dropped %d", h.Len(), dropped)
	}
	before := h.Len()
	h.Shrink()
	if s, _ := h.String(); h.Len() >= before || !strings.HasSuffix(s, "END") {
		t.Fatalf("shrink kept %d of %d", h.Len(), before)
	}
	// Multi-byte text keeps whole runes on both sides of the marker.
	wide := newHeadTail()
	for range 50 {
		wide.Write([]byte(strings.Repeat("€", 3_333)))
	}
	if s, dropped := wide.String(); !utf8.ValidString(s) || dropped <= 0 {
		t.Fatalf("wide text split a rune: valid %v, dropped %d", utf8.ValidString(s), dropped)
	}
	small := newHeadTail()
	small.Write([]byte("ok"))
	if s, d := small.String(); s != "ok" || d != 0 {
		t.Fatalf("small %q %d", s, d)
	}
}
