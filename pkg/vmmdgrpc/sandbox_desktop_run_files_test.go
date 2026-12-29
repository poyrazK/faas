// adr: 20261215080439 amendment 8 — vmmd makes a one-call desktop run's
// output folder and stores what the run left in it, over the real guest
// protocol and a local artifact store.
package vmmdgrpc

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/agentartifacts"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

// runFilesVMM reaches a guest that answers with handler.
type runFilesVMM struct {
	VmmdAPI
	t       *testing.T
	handler sandboxproto.Handler
}

func (v runFilesVMM) DialSandboxSession(context.Context, string, string) (net.Conn, error) {
	return execGuest(v.t, v.handler), nil //nolint:contextcheck // the fake guest lives as long as the test, not the dial
}

func runFilesServer(t *testing.T, handler sandboxproto.Handler) (*Server, *storage.LocalStorageBackend) {
	t.Helper()
	store, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return &Server{vmm: runFilesVMM{t: t, handler: handler}, sandboxStorage: store, log: slog.New(slog.NewTextHandler(t.Output(), nil))}, store
}

func runFilesWake() fcvm.SandboxWakeRequest {
	return fcvm.SandboxWakeRequest{Instance: "vm", SandboxID: uuid.NewString(), AccountID: uuid.NewString(), Plan: api.PlanPro,
		BaseKey: storagekey.BaseForArch(storagekey.SandboxDesktopBaseRuntime, "amd64")}
}

func runFilesOp(op string) *vmmdpb.RunSandboxAction {
	return &vmmdpb.RunSandboxAction{ActionId: uuid.NewString(), Kind: api.SandboxDesktopActionRunFiles, Text: op}
}

// folderGuest lists entries and serves contents by path; a path in lying
// ends its read early while it claims more.
func folderGuest(entries []sandboxproto.FileInfo, contents map[string]string, lying string) sandboxproto.Handler {
	return func(_ context.Context, r sandboxproto.Request, c *sandboxproto.Call) (any, error) {
		switch r.Op {
		case sandboxproto.OpFileList:
			if r.Path != api.SandboxDesktopRunFilesDir {
				return nil, errors.New("listed " + r.Path)
			}
			return sandboxproto.FileList{Entries: entries}, nil
		case sandboxproto.OpFileRead:
			body := contents[r.Path]
			n, err := c.Data().Write([]byte(body))
			if r.Path == lying {
				n += 10
			}
			return sandboxproto.TransferResult{Bytes: int64(n)}, err
		}
		return nil, errors.New("unexpected guest operation")
	}
}

func collectedRunFiles(t *testing.T, s *Server, wake fcvm.SandboxWakeRequest, a *vmmdpb.RunSandboxAction) (api.SandboxDesktopRunCollected, string) {
	t.Helper()
	done := s.runFilesAction(t.Context(), wake, a).GetActionDone()
	var got api.SandboxDesktopRunCollected
	if done.GetExitCode() == 0 {
		if err := json.Unmarshal(done.GetOutput(), &got); err != nil {
			t.Fatalf("collect answered %s: %v", done.GetOutput(), err)
		}
		return got, ""
	}
	return got, done.GetError()
}

func TestRunFilesCollect(t *testing.T) {
	big := int64(api.SandboxDesktopRunFilesMaxMB[api.PlanPro.PlanIndex()])<<20 + 1
	file := func(name string, size int64) sandboxproto.FileInfo {
		return sandboxproto.FileInfo{Path: "outputs/" + name, Type: sandboxproto.TypeFile, Size: size}
	}
	contents := map[string]string{"outputs/leads.csv": "name\nAda\n", "outputs/q4/report 1.txt": "fine", "outputs/lies.bin": "short"}
	entries := []sandboxproto.FileInfo{file("leads.csv", 9), {Path: "outputs/q4", Type: sandboxproto.TypeDir}, file("q4/report 1.txt", 4),
		{Path: "outputs/passwd", Type: sandboxproto.TypeSymlink, LinkTarget: "/etc/passwd", Size: 11},
		file("empty.txt", 0), file("video.mp4.crdownload", 5), file("huge.iso", big), file("bad\nname", 3), file("lies.bin", 5),
		{Path: "elsewhere/x", Type: sandboxproto.TypeFile, Size: 1}}
	s, store := runFilesServer(t, folderGuest(entries, contents, "outputs/lies.bin"))
	wake, a := runFilesWake(), runFilesOp(api.SandboxDesktopRunFilesCollect)
	got, problem := collectedRunFiles(t, s, wake, a)
	if problem != "" || len(got.Files) != 2 || got.LeftOut != 7 {
		t.Fatalf("collected %+v, %q; want two files and seven left out", got, problem)
	}
	for i, name := range []string{"leads.csv", "q4/report 1.txt"} {
		f, want := got.Files[i], contents["outputs/"+name]
		if f.Name != name || f.N != i+1 || f.Size != int64(len(want)) || f.SHA256 != "sha256:"+agentartifacts.Digest([]byte(want)) {
			t.Errorf("file %d = %+v", i, f)
		}
		r, err := store.Get(t.Context(), storagekey.SandboxRunFile(wake.AccountID, wake.SandboxID, a.GetActionId(), f.N))
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(r)
		_ = r.Close()
		if string(raw) != want {
			t.Errorf("%s is stored as %q", name, raw)
		}
	}
	if _, err := store.Get(t.Context(), storagekey.SandboxRunFile(wake.AccountID, wake.SandboxID, a.GetActionId(), 3)); !errors.Is(err, storage.ErrNotFound) {
		t.Errorf("a file whose read was cut short is stored: %v", err)
	}
}

func TestRunFilesCollectLimits(t *testing.T) {
	var many []sandboxproto.FileInfo
	contents := map[string]string{}
	for i := range api.SandboxDesktopRunFilesMax + 3 {
		path := "outputs/" + strings.Repeat("a", i+1)
		many = append(many, sandboxproto.FileInfo{Path: path, Type: sandboxproto.TypeFile, Size: 1})
		contents[path] = "x"
	}
	s, _ := runFilesServer(t, folderGuest(many, contents, ""))
	if got, problem := collectedRunFiles(t, s, runFilesWake(), runFilesOp(api.SandboxDesktopRunFilesCollect)); problem != "" ||
		len(got.Files) != api.SandboxDesktopRunFilesMax || got.LeftOut != 3 {
		t.Errorf("%d files, %d left out, %q", len(got.Files), got.LeftOut, problem)
	}

	gone, _ := runFilesServer(t, func(context.Context, sandboxproto.Request, *sandboxproto.Call) (any, error) {
		return nil, &sandboxproto.GuestError{Code: sandboxproto.CodeNotFound, Message: "no such folder"}
	})
	if got, problem := collectedRunFiles(t, gone, runFilesWake(), runFilesOp(api.SandboxDesktopRunFilesCollect)); problem != "" || len(got.Files)+got.LeftOut != 0 {
		t.Errorf("a deleted folder = %+v, %q", got, problem)
	}
	// Every file lost is a failure, not a run without files.
	lost, _ := runFilesServer(t, folderGuest(many[:1], contents, many[0].Path))
	if _, problem := collectedRunFiles(t, lost, runFilesWake(), runFilesOp(api.SandboxDesktopRunFilesCollect)); !strings.Contains(problem, "could not be stored") {
		t.Errorf("no file stored = %q", problem)
	}
}

func TestRunFilesPrepare(t *testing.T) {
	for op, want := range map[string][]string{
		api.SandboxDesktopRunFilesPrepare:          {sandboxproto.OpFileRemove, sandboxproto.OpFileMkdir},
		api.SandboxDesktopRunFilesPrepareDownloads: {sandboxproto.OpFileRemove, sandboxproto.OpFileMkdir, sandboxproto.OpExec},
	} {
		var ops []string
		s, _ := runFilesServer(t, func(_ context.Context, r sandboxproto.Request, _ *sandboxproto.Call) (any, error) {
			ops = append(ops, r.Op)
			if r.Op == sandboxproto.OpExec {
				if !strings.Contains(strings.Join(r.Argv, " "), `ln -sT "$out" "$HOME/Downloads"`) {
					return nil, errors.New("ran something else")
				}
				return sandboxproto.ExecResult{}, nil
			}
			if r.Op == sandboxproto.OpFileRemove && r.Path == api.SandboxDesktopRunFilesDir && r.Recursive {
				if op == api.SandboxDesktopRunFilesPrepare { // A workspace without the folder.
					return nil, &sandboxproto.GuestError{Code: sandboxproto.CodeNotFound, Message: "no such folder"}
				}
				return struct{}{}, nil
			}
			if r.Path != api.SandboxDesktopRunFilesDir || !r.Parents {
				return nil, errors.New("made " + r.Path)
			}
			return struct{}{}, nil
		})
		if _, problem := collectedRunFiles(t, s, runFilesWake(), runFilesOp(op)); problem != "" || !slices.Equal(ops, want) {
			t.Errorf("%s ran %q: %q", op, ops, problem)
		}
	}
}

func TestRunFilesCheck(t *testing.T) {
	wake := runFilesWake()
	if p := runFilesCheck(runFilesOp(api.SandboxDesktopRunFilesCollect), wake); p != "" {
		t.Errorf("collect refused: %s", p)
	}
	if p := runFilesCheck(runFilesOp("rm"), wake); p == "" {
		t.Error("took an unknown operation")
	}
	wake.BaseKey = ""
	if p := runFilesCheck(runFilesOp(api.SandboxDesktopRunFilesCollect), wake); p == "" {
		t.Error("took a session that is no desktop")
	}
}

// adr: 20261215080439 amendment 8 — the link command itself, in a shell: it
// can run again, takes the place of an empty folder and fails on a full one.
func TestRunFilesLinkDownloads(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("ln -T is GNU's")
	}
	run := func(home string) error {
		cmd := exec.CommandContext(t.Context(), "sh", "-c", linkDownloads)
		cmd.Env = append(os.Environ(), "HOME="+home)
		return cmd.Run()
	}
	home := t.TempDir()
	downloads := filepath.Join(home, "Downloads")
	if err := os.Mkdir(downloads, 0o755); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := run(home); err != nil {
			t.Fatal(err)
		}
		if to, err := os.Readlink(downloads); err != nil || to != "/workspace/"+api.SandboxDesktopRunFilesDir {
			t.Fatalf("~/Downloads -> %q, %v", to, err)
		}
	}
	full := t.TempDir()
	if err := os.MkdirAll(filepath.Join(full, "Downloads", "mine"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := run(full); err == nil {
		t.Error("a folder with files in it was taken for the link")
	}
}
