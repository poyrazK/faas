//go:build metal

package fcvm

// adr: 20261218140941 — workspace sync against a real guest-init: a push
// lands owned by the sandbox user with only the executable bit, the
// manifest honours ignore patterns, a pull fetches what the sandbox wrote,
// a push over a sandbox edit is a conflict that changes nothing, and a
// watch hears a sandbox write.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/wire"
	"github.com/onebox-faas/faas/pkg/wsync"
)

func TestMetalSandboxWorkspaceSync(t *testing.T) {
	kernel := os.Getenv("FAAS_TEST_KERNEL")
	base := os.Getenv("FAAS_TEST_AGENT_RUN_BASE")
	if base == "" {
		base = os.Getenv("FAAS_TEST_BASE_ROOTFS")
	}
	if kernel == "" || base == "" {
		t.Skip("set FAAS_TEST_KERNEL and a test base containing this checkout's guest-init")
	}
	withCgroupRootAt(t, "/sys/fs/cgroup")
	m := NewManager(wire.ExecRunner{}, newMetalVMM(t, 120*time.Second), Paths{Kernel: kernel}, os.Getenv("FAAS_TEST_FC_VERSION"), slog.Default(), nil)
	const instance, session = "sbx-sync", "sbx-sync-1"
	if _, err := m.WakeSandbox(context.Background(), SandboxWakeRequest{Instance: instance, SandboxID: session, AccountID: "acct-sync",
		Plan: api.PlanPro, BaseKey: base, LayerKey: sandboxRootLayer(t), VcpuCount: 1, MemSizeMiB: 512, CPUMillicores: 1000,
		Network: api.SandboxNetworkNone}); err != nil {
		t.Fatalf("wake: %v", err)
	}
	t.Cleanup(func() {
		if err := m.Destroy(context.Background(), instance); err != nil {
			t.Errorf("destroy sandbox: %v", err)
		}
	})
	call := func(req sandboxproto.Request, upload io.Reader, onData func([]byte), result any) error {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		conn, err := m.DialSandboxSession(ctx, instance, session)
		if err != nil {
			t.Fatalf("dial sandbox: %v", err)
		}
		c, err := sandboxproto.Start(ctx, conn, req)
		if err != nil {
			_ = conn.Close()
			return err
		}
		defer func() { _ = c.Close() }()
		if upload != nil {
			if err := c.Upload(ctx, upload); err != nil {
				return err
			}
		}
		raw, err := c.Wait(ctx, func(frameType uint32, body []byte) error {
			if frameType == sandboxproto.FrameData && onData != nil {
				onData(body)
			}
			return nil
		})
		if err != nil || result == nil {
			return err
		}
		return json.Unmarshal(raw, result)
	}
	manifest := func(ignore []string) wsync.Index {
		t.Helper()
		var data bytes.Buffer
		var end sandboxproto.ManifestResult
		err := call(sandboxproto.Request{Op: sandboxproto.OpFileManifest, Path: "app", Ignore: ignore, MaxEntries: 1000},
			nil, func(b []byte) { data.Write(b) }, &end)
		var ge *sandboxproto.GuestError
		if errors.As(err, &ge) && ge.Code == sandboxproto.CodeNotFound {
			return wsync.Index{}
		}
		if err != nil {
			t.Fatalf("manifest: %v", err)
		}
		var entries []wsync.Entry
		sc := bufio.NewScanner(&data)
		for sc.Scan() {
			var e wsync.Entry
			if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
				t.Fatalf("manifest line %q: %v", sc.Text(), err)
			}
			entries = append(entries, e)
		}
		if len(entries) != end.Entries {
			t.Fatalf("manifest sent %d entries, its end line says %d", len(entries), end.Entries)
		}
		return wsync.NewIndex(entries)
	}
	push := func(root *os.Root, ops []wsync.Op) wsync.ApplyResult {
		t.Helper()
		var stream bytes.Buffer
		if err := wsync.WriteStream(&stream, root, ops, false); err != nil {
			t.Fatal(err)
		}
		var res wsync.ApplyResult
		if err := call(sandboxproto.Request{Op: sandboxproto.OpFileApply, Path: "app", MaxBytes: 1 << 20, MaxEntries: 100},
			&stream, nil, &res); err != nil {
			t.Fatalf("apply: %v", err)
		}
		return res
	}
	sh := func(script string) string {
		t.Helper()
		out, code := userExec(t, m, instance, session, "cd /workspace && "+script)
		if code != 0 {
			t.Fatalf("%s exited %d: %s", script, code, out)
		}
		return strings.TrimSpace(out)
	}

	// The first push: a new directory, an executable, an ignored file.
	local := t.TempDir()
	for name, body := range map[string]string{"a.txt": "a", "run.sh": "#!/bin/sh\necho hi\n", "sub/b.txt": "b",
		".gitignore": "*.log\n", "debug.log": "ignored"} {
		p := filepath.Join(local, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(filepath.Join(local, "run.sh"), 0o777); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(local)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	ignore := []string{"*.log"}
	matcher, err := wsync.NewMatcher(ignore)
	if err != nil {
		t.Fatal(err)
	}
	scanned, err := wsync.Scan(context.Background(), root, ".", wsync.ScanOptions{Matcher: matcher, Limits: wsync.ScanLimits{MaxEntries: 1000}})
	if err != nil {
		t.Fatal(err)
	}
	localIdx := wsync.NewIndex(scanned.Entries)
	if len(manifest(ignore)) != 0 {
		t.Fatal("the sandbox already holds app/")
	}
	plan := wsync.PlanSync(nil, localIdx, wsync.Index{}, wsync.DirectionPush, wsync.OnConflictFail)
	if res := push(root, plan.Push); !res.Applied || res.Written != 4 {
		t.Fatalf("first push = %+v", res)
	}
	if got := sh(`stat -c '%u %a' app/a.txt app/run.sh app/sub/b.txt`); got != "1000 644\n1000 755\n1000 644" {
		t.Fatalf("pushed files' owner and mode = %q", got)
	}
	if got := sh("sh app/run.sh"); got != "hi" {
		t.Fatalf("run.sh = %q", got)
	}
	// The manifest names what was pushed, at the same versions.
	remote := manifest(ignore)
	if len(remote) != len(localIdx) {
		t.Fatalf("manifest = %v, want %v", remote, localIdx)
	}
	for p, e := range localIdx {
		if r := remote[p]; r.Version() != e.Version() {
			t.Fatalf("%s: sandbox %q, local %q", p, r.Version(), e.Version())
		}
	}
	agreed := remote

	// The sandbox writes a file (with a mode no sync should copy) and edits
	// a.txt: a pull fetches the new file, and a push of a stale a.txt is a
	// conflict that changes nothing.
	sh("printf from-sandbox > app/new.txt && chmod 0600 app/new.txt && printf sandbox-edit > app/a.txt && mkdir -p app/.git && printf x > app/.git/HEAD")
	remote = manifest(ignore)
	if _, ok := remote[".git/HEAD"]; ok {
		t.Fatal("the manifest lists .git")
	}
	pull := wsync.PlanSync(agreed, localIdx, remote, wsync.DirectionPull, wsync.OnConflictFail)
	if len(pull.Pull) != 2 || len(pull.Conflicts) != 0 {
		t.Fatalf("pull plan = %+v", pull)
	}
	var fetch []string
	expect := map[string]string{}
	for _, op := range pull.Pull {
		fetch = append(fetch, op.Path)
		expect[op.Path] = op.Base
	}
	var fetched bytes.Buffer
	if err := call(sandboxproto.Request{Op: sandboxproto.OpFileFetch, Path: "app", MaxBytes: 1 << 20, MaxEntries: 100},
		strings.NewReader(strings.Join(fetch, "\n")+"\n"), func(b []byte) { fetched.Write(b) }, nil); err != nil {
		t.Fatalf("fetch: %v", err)
	}
	res, err := wsync.Apply(context.Background(), root, ".", &fetched, wsync.ApplyOptions{StagingDir: wsync.StagingPrefix + "pull",
		MaxEntries: len(fetch), MaxBytes: 1 << 20, Expect: expect, ConfineLinks: true})
	if err != nil || !res.Applied || res.Written != 2 {
		t.Fatalf("pull apply = %+v, %v", res, err)
	}
	if got, _ := os.ReadFile(filepath.Join(local, "new.txt")); string(got) != "from-sandbox" {
		t.Fatalf("new.txt = %q", got)
	}
	if info, err := os.Stat(filepath.Join(local, "new.txt")); err != nil || info.Mode().Perm() != 0o644 {
		t.Fatalf("new.txt mode = %v, %v; want 0644", info.Mode(), err)
	}
	agreedA := agreed["a.txt"]
	stale := wsync.Op{Kind: wsync.OpPut, Path: "a.txt", Base: agreedA.Version(), Entry: localIdx["a.txt"]}
	if err := os.WriteFile(filepath.Join(local, "a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	if res := push(root, []wsync.Op{stale}); res.Applied || len(res.Conflicts) != 1 || res.Conflicts[0].Path != "a.txt" {
		t.Fatalf("stale push = %+v, want one conflict", res)
	}
	if got := sh("cat app/a.txt"); got != "sandbox-edit" {
		t.Fatalf("a refused push changed a.txt to %q", got)
	}

	// A watch hears a sandbox write.
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	conn, err := m.DialSandboxSession(ctx, instance, session)
	if err != nil {
		t.Fatal(err)
	}
	w, err := sandboxproto.Start(ctx, conn, sandboxproto.Request{Op: sandboxproto.OpFileWatch, Path: "app", Recursive: true, TimeoutMillis: 30_000})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Close() }()
	heard := make(chan string, 16)
	ready := make(chan struct{})
	go func() {
		readyOnce := false
		_, _ = w.Wait(ctx, func(frameType uint32, body []byte) error {
			var f sandboxproto.WatchFrame
			if frameType != sandboxproto.FrameEvent || json.Unmarshal(body, &f) != nil {
				return nil
			}
			if f.Ready && !readyOnce {
				readyOnce = true
				close(ready)
			}
			for _, ev := range f.Events {
				heard <- ev.Name
			}
			return nil
		})
	}()
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal("the watch never became ready")
	}
	sh("printf w > app/sub/watched.txt")
	for {
		select {
		case name := <-heard:
			if name == "sub/watched.txt" {
				return
			}
		case <-ctx.Done():
			t.Fatal("the watch never reported sub/watched.txt")
		}
	}
}
