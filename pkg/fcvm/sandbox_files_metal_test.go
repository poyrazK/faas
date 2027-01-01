//go:build metal

// adr: 20270101094500 — in a real session the files operations reach the
// whole root filesystem with the permissions of the session's user, or
// root's when asked, large files included, and E2B's home path is there.
package fcvm

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/wire"
)

func TestMetalSandboxFilesAnywhere(t *testing.T) {
	kernel := os.Getenv("FAAS_TEST_KERNEL")
	base := os.Getenv("FAAS_TEST_AGENT_RUN_BASE")
	if kernel == "" || base == "" {
		t.Skip("set FAAS_TEST_KERNEL and FAAS_TEST_AGENT_RUN_BASE (an agent-base ext4 with this checkout's guest-init)")
	}
	withCgroupRootAt(t, "/sys/fs/cgroup")
	m := NewManager(wire.ExecRunner{}, newMetalVMM(t, 120*time.Second), Paths{Kernel: kernel}, os.Getenv("FAAS_TEST_FC_VERSION"), slog.Default(), nil)
	const instance, sandboxID = "sbx-files", "sbx-files-1"
	if _, err := m.WakeSandbox(context.Background(), SandboxWakeRequest{Instance: instance, SandboxID: sandboxID, AccountID: "acct-sandbox",
		Plan: api.PlanPro, BaseKey: base, LayerKey: sandboxRootLayer(t), VcpuCount: 1, MemSizeMiB: 1024, CPUMillicores: 1000,
		Network: api.SandboxNetworkNone}); err != nil {
		t.Fatalf("wake: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), instance) })

	op := func(t *testing.T, req sandboxproto.Request, out any) (string, error) {
		t.Helper()
		req.Filesystem = true
		return sandboxDo(t, m, instance, sandboxID, req, out)
	}
	write := func(t *testing.T, path, runAs string, content []byte) error {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		conn, err := m.DialSandboxSession(ctx, instance, sandboxID)
		if err != nil {
			t.Fatalf("dial sandbox: %v", err)
		}
		c, err := sandboxproto.Start(ctx, conn, sandboxproto.Request{Op: sandboxproto.OpFileWrite, Path: path, Parents: true, RunAs: runAs, Filesystem: true})
		if err != nil {
			t.Fatal(err)
		}
		go func() { _ = c.Upload(ctx, bytes.NewReader(content)) }()
		_, err = c.Wait(ctx, func(uint32, []byte) error { return nil })
		return err
	}
	refusal := func(err error) string {
		var guest *sandboxproto.GuestError
		if errors.As(err, &guest) {
			return guest.Code
		}
		return fmt.Sprint(err)
	}

	t.Run("the user's own home, by E2B's path, with a large file", func(t *testing.T) {
		big := bytes.Repeat([]byte("gregale!"), 2<<20)
		if err := write(t, "/home/user/data/big.bin", "", big); err != nil {
			t.Fatalf("write: %v", err)
		}
		out, code := userExec(t, m, instance, sandboxID, "sha256sum < ~/data/big.bin; stat -c %u /home/user/data/big.bin")
		if want := fmt.Sprintf("%x  -\n1000\n", sha256.Sum256(big)); code != 0 || out != want {
			t.Fatalf("in the session: exit %d, %q, want %q", code, out, want)
		}
		got, err := op(t, sandboxproto.Request{Op: sandboxproto.OpFileRead, Path: "/home/user/data/big.bin"}, &sandboxproto.TransferResult{})
		if err != nil || got != string(big) {
			t.Fatalf("read %d bytes, %v; want %d", len(got), err, len(big))
		}
	})

	t.Run("system files are the user's to read and root's to change", func(t *testing.T) {
		if got, err := op(t, sandboxproto.Request{Op: sandboxproto.OpFileRead, Path: "/etc/passwd"}, &sandboxproto.TransferResult{}); err != nil || !strings.Contains(got, "root:") {
			t.Fatalf("/etc/passwd: %q, %v", got, err)
		}
		if got := refusal(write(t, "/etc/gregale-test", "", []byte("x"))); got != sandboxproto.CodePermission {
			t.Fatalf("writing /etc as the user: %s, want %s", got, sandboxproto.CodePermission)
		}
		if err := write(t, "/etc/gregale-test", sandboxproto.RunAsRoot, []byte("x")); err != nil {
			t.Fatalf("writing /etc as root: %v", err)
		}
		var info sandboxproto.FileInfo
		if _, err := op(t, sandboxproto.Request{Op: sandboxproto.OpFileStat, Path: "/etc/gregale-test"}, &info); err != nil || info.Owner != "root" {
			t.Fatalf("stat %+v, %v", info, err)
		}
	})

	t.Run("a planted link gives the user nothing more", func(t *testing.T) {
		if out, code := rootExec(t, m, instance, sandboxID, "install -m 600 /dev/null /root/secret && echo hidden > /root/secret"); code != 0 {
			t.Fatalf("exit %d: %s", code, out)
		}
		if out, code := userExec(t, m, instance, sandboxID, "ln -s /root/secret /tmp/planted"); code != 0 {
			t.Fatalf("exit %d: %s", code, out)
		}
		got, err := op(t, sandboxproto.Request{Op: sandboxproto.OpFileRead, Path: "/tmp/planted"}, &sandboxproto.TransferResult{})
		if refusal(err) != sandboxproto.CodePermission || got != "" {
			t.Fatalf("read %q, %v", got, err)
		}
		got, err = op(t, sandboxproto.Request{Op: sandboxproto.OpFileRead, Path: "/tmp/planted", RunAs: sandboxproto.RunAsRoot}, &sandboxproto.TransferResult{})
		if err != nil || got != "hidden\n" {
			t.Fatalf("read as root %q, %v", got, err)
		}
	})

	t.Run("list and rename", func(t *testing.T) {
		var list sandboxproto.FileList
		if _, err := op(t, sandboxproto.Request{Op: sandboxproto.OpFileList, Path: "/"}, &list); err != nil || len(list.Entries) < 5 {
			t.Fatalf("list /: %d entries, %v", len(list.Entries), err)
		}
		if err := write(t, "/tmp/from", "", []byte("x")); err != nil {
			t.Fatal(err)
		}
		if _, err := op(t, sandboxproto.Request{Op: sandboxproto.OpFileRename, Path: "/tmp/from", To: "/tmp/to"}, nil); err != nil {
			t.Fatalf("rename: %v", err)
		}
		if out, code := userExec(t, m, instance, sandboxID, "cat /tmp/to"); code != 0 || out != "x" {
			t.Fatalf("exit %d: %s", code, out)
		}
	})
}
