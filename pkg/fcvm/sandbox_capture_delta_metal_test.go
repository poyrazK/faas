//go:build metal

package fcvm

// adr: 20261122132055 memory delta amendment, evidence — a desktop paused and
// resumed in a chain: the first pause uploads its whole memory image, each
// later pause (a Diff over the capture it was restored from) uploads a delta
// against that capture, and another node's cache rebuilds the newest capture
// through the chain byte for byte. Logs upload bytes and times.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/wire"
)

func TestMetalSandboxCaptureDeltaChain(t *testing.T) {
	kernel := os.Getenv("FAAS_TEST_KERNEL")
	staged := os.Getenv("FAAS_TEST_SANDBOX_DESKTOP_BASE")
	if kernel == "" || staged == "" || os.Getenv("FAAS_TEST_SANDBOX_DIFF") != "1" || os.Getenv("FAAS_TEST_CAPTURE_DELTA_CHAIN") != "1" {
		t.Skip("set FAAS_TEST_KERNEL, FAAS_TEST_SANDBOX_DESKTOP_BASE, FAAS_TEST_SANDBOX_DIFF=1 and FAAS_TEST_CAPTURE_DELTA_CHAIN=1")
	}
	withCgroupRootAt(t, "/sys/fs/cgroup")
	snapRoot := t.TempDir()
	if err := os.Mkdir(filepath.Join(snapRoot, "snap"), 0o2770); err != nil {
		t.Fatal(err)
	}
	shared, err := storage.NewLocalStorageBackend(snapRoot)
	if err != nil {
		t.Fatal(err)
	}
	base := desktopBase(t, staged, shared, snapRoot)
	cache, err := storage.NewLocalCacheBackend(shared, filepath.Join(t.TempDir(), "cache"), 0)
	if err != nil {
		t.Fatal(err)
	}
	var uploads []string
	cache.SetDeltaObserver(storage.DeltaObserver{CaptureUpload: func(sent int64, delta bool) {
		kind := "whole"
		if delta {
			kind = "delta"
		}
		uploads = append(uploads, kind)
	}})
	m := NewManager(wire.ExecRunner{}, newMetalVMM(t, 180*time.Second).WithStorage(cache).WithSandboxCaptureDeltas(true),
		Paths{Kernel: kernel}, os.Getenv("FAAS_TEST_FC_VERSION"), slog.Default(), nil)
	m.WithStorage(cache)
	ctx := context.Background()
	const account = "acct-capture-delta"

	req := SandboxWakeRequest{Instance: "sbx-delta-0", SandboxID: "sbx-delta", AccountID: account, Plan: api.PlanPro,
		BaseKey: base, LayerKey: sandboxRootLayer(t), VcpuCount: 2, MemSizeMiB: 2048, CPUMillicores: 2000,
		Network: api.SandboxNetworkNone, StartCmd: "gregale-desktop start --resolution 1280x800", ReadyCmd: "gregale-desktop wait",
		ReadyTimeout: time.Duration(api.SandboxDesktopReadyTimeoutSec) * time.Second}
	if _, err := m.WakeSandbox(ctx, req); err != nil {
		t.Fatalf("wake: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), req.Instance) })
	desktopRun(t, m, req.Instance, req.SandboxID, "launch", "chromium", "--", "about:blank")
	time.Sleep(10 * time.Second)

	var memKeys []string
	prevBase := ""
	for i := 1; i <= 3; i++ {
		at := time.Now()
		paused, _, err := m.PauseSandbox(ctx, SandboxPause{Instance: req.Instance, SandboxID: req.SandboxID, AccountID: account,
			CaptureID: uuid.NewString(), DeltaBaseKey: prevBase})
		if err != nil {
			t.Fatalf("pause %d: %v", i, err)
		}
		pauseMs := time.Since(at).Milliseconds()
		key := paused.Snapshot.StorageKey
		at = time.Now()
		if ok, err := storage.PublishLocal(ctx, cache, key); err != nil || !ok {
			t.Fatalf("publish %d: %v %v", i, ok, err)
		}
		publishMs := time.Since(at).Milliseconds()
		sent, delta := parentObject(t, shared, key)
		t.Logf("pause %d: answered %d ms (%d MB image), base used %q, upload %d ms, %d MB sent (delta %v)",
			i, pauseMs, paused.Info.MemBytes>>20, paused.MemDeltaBase, publishMs, sent>>20, delta)
		if want := i > 1; delta != want || (paused.MemDeltaBase != "") != want {
			t.Fatalf("pause %d: delta %v, base %q", i, delta, paused.MemDeltaBase)
		}
		memKeys = append(memKeys, key)
		prevBase = key

		// Resume from the capture, as a resume on this node does, and use it.
		next := req
		next.Instance = "sbx-delta-" + string(rune('0'+i))
		next.Snapshot, next.SessionCapture = paused.Snapshot, true
		at = time.Now()
		inst, err := m.WakeSandbox(ctx, next)
		if err != nil {
			t.Fatalf("resume %d: %v", i, err)
		}
		t.Cleanup(func() { _ = m.Destroy(context.Background(), next.Instance) })
		if inst.Method != WakeRestore {
			t.Fatalf("resume %d cold-booted", i)
		}
		desktopRun(t, m, next.Instance, next.SandboxID, "wait")
		t.Logf("resume %d: working desktop in %d ms", i, time.Since(at).Milliseconds())
		desktopUse(t, m, next.Instance, next.SandboxID)
		req = next
	}
	if len(uploads) != 3 || uploads[0] != "whole" || uploads[1] != "delta" || uploads[2] != "delta" {
		t.Fatalf("uploads %v", uploads)
	}

	// Another node rebuilds the newest capture through the chain.
	other, err := storage.NewLocalCacheBackend(shared, filepath.Join(t.TempDir(), "other-cache"), 0)
	if err != nil {
		t.Fatal(err)
	}
	newest := memKeys[len(memKeys)-1]
	at := time.Now()
	got := digestOf(t, other, newest)
	t.Logf("rebuild of a chain of %d on another node: %d ms", len(memKeys), time.Since(at).Milliseconds())
	if want := digestOf(t, cache, newest); !bytes.Equal(got, want) {
		t.Fatal("the capture rebuilt on another node differs from the capturing node's")
	}
}

// parentObject is the size of key's object in the shared store and whether
// it is a delta.
func parentObject(t *testing.T, shared storage.StorageBackend, key string) (int64, bool) {
	t.Helper()
	rc, err := shared.Get(context.Background(), key)
	if err != nil {
		t.Fatalf("shared %s: %v", key, err)
	}
	defer rc.Close()
	head := make([]byte, 8)
	n, _ := io.ReadFull(rc, head)
	rest, err := io.Copy(io.Discard, rc)
	if err != nil {
		t.Fatal(err)
	}
	return int64(n) + rest, string(head[:n]) == "GRGDLT1\n"
}

func digestOf(t *testing.T, b storage.StorageBackend, key string) []byte {
	t.Helper()
	rc, err := b.Get(context.Background(), key)
	if err != nil {
		t.Fatalf("get %s: %v", key, err)
	}
	defer rc.Close()
	h := sha256.New()
	if _, err := io.Copy(h, rc); err != nil {
		t.Fatal(err)
	}
	return h.Sum(nil)
}
