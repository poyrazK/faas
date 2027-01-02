//go:build metal && linux

// adr: 20261231182920 — a bucket shown as a folder on a real VM: names, reads,
// a replaced object, a pause in the middle of a read, and how fast it is. The
// gateway side is a bucket in memory.
package fcvm_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/bucketmount/bucketmounttest"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/gateway/sandboxcalls"
	"github.com/onebox-faas/faas/pkg/sandboxprivate"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func TestMetalSandboxBucketFolder(t *testing.T) {
	kernel, base := os.Getenv("FAAS_TEST_KERNEL"), os.Getenv("FAAS_TEST_AGENT_RUN_BASE")
	if kernel == "" || base == "" {
		t.Skip("set FAAS_TEST_KERNEL and FAAS_TEST_AGENT_RUN_BASE")
	}
	fcvm.WithCgroupRootAtForTest(t, "/sys/fs/cgroup")
	m, vmm := pausableManager(t, kernel, base)
	ctx := context.Background()
	account, sandboxID := uuid.NewString(), uuid.NewString()
	const instance = "sbx-bucket"

	big := make([]byte, 400<<20)
	_, _ = rand.NewChaCha8([32]byte{7}).Read(big)
	sum := sha256.Sum256(big)
	bigSum := hex.EncodeToString(sum[:])
	bucket := &bucketmounttest.Gateway{Prefix: "a prefix/"}
	bucket.Put("dir/hello.txt", []byte("hello\n"))
	bucket.Put("dir/empty", nil)
	bucket.Put("cold/x", nil)
	// Storage never lists this directory.
	bucket.Before = func(w http.ResponseWriter, r *http.Request) bool {
		down := strings.HasSuffix(r.URL.Path, "/list") && r.URL.Query().Get("prefix") == "cold/"
		if down {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		return down
	}
	bucket.Put("big", big)
	bucket.Put("versioned", []byte(strings.Repeat("a", 5<<20)))
	const many = 100_000
	for i := range many {
		bucket.Put(fmt.Sprintf("many/%06d", i), []byte("x"))
	}
	second := &bucketmounttest.Gateway{}
	second.Put("other", []byte("the second bucket"))
	var mu sync.Mutex
	callers := map[sandboxprivate.Header]bool{}
	socket := servePrivateCalls(t, &sandboxcalls.Server{Bucket: func(w http.ResponseWriter, r *http.Request, h sandboxprivate.Header) {
		mu.Lock()
		callers[h] = true
		mu.Unlock()
		if strings.HasPrefix(r.URL.Path, "/1/") {
			second.ServeHTTP(w, r)
			return
		}
		bucket.ServeHTTP(w, r)
	}})
	if err := m.RegisterSandboxBucketRelay(ctx, vmm, "node-1", func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}); err != nil {
		t.Fatal(err)
	}
	spec := fcvm.SandboxWakeRequest{Instance: instance, SandboxID: sandboxID, AccountID: account, Plan: api.PlanPro, BaseKey: base,
		LayerKey: fcvm.SandboxRootLayerForTest(t), VcpuCount: 2, MemSizeMiB: 1024, CPUMillicores: 2000, Network: api.SandboxNetworkNone,
		BucketMounts: []sandboxproto.BucketMount{{Position: 0, MountPath: "/data"}, {Position: 1, MountPath: "/second"}}}
	begun := time.Now()
	if _, err := m.WakeSandbox(ctx, spec); err != nil {
		t.Fatalf("boot: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), instance) })
	t.Logf("ready with two bucket folders in %d ms", time.Since(begun).Milliseconds())

	run := func(t *testing.T, script string) (string, int) {
		t.Helper()
		out, code := fcvm.SandboxRootExecForTest(t, m, instance, sandboxID, script)
		return strings.TrimSpace(out), code
	}
	expect := func(t *testing.T, script, want string) {
		t.Helper()
		if out, code := run(t, script); code != 0 || out != want {
			t.Fatalf("%s: exit %d %q, want %q", script, code, out, want)
		}
	}
	python := func(body string) string { return "python3 - <<'PY'\n" + body + "\nPY" }

	t.Run("names and small files", func(t *testing.T) {
		expect(t, `ls /data/dir && cat /data/dir/hello.txt && stat -c %s /data/dir/empty && cat /data/dir/empty`, "empty\nhello.txt\nhello\n0")
		expect(t, `cat /second/other`, "the second bucket")
		expect(t, `ls /data/dir/none 2>/dev/null; test $? -ne 0 && echo gone`, "gone")
		expect(t, python(`import errno, os
for f in (lambda: open("/data/new", "w"), lambda: os.unlink("/data/big"), lambda: os.mkdir("/data/d")):
    try:
        f(); print("written")
    except OSError as e:
        print(errno.errorcode[e.errno])`), "EROFS\nEROFS\nEROFS")
		mu.Lock()
		defer mu.Unlock()
		if want := (sandboxprivate.Header{SandboxID: sandboxID, AccountID: account, NodeID: "node-1", Instance: instance, Bucket: true}); len(callers) != 1 || !callers[want] {
			t.Errorf("callers: %+v", callers)
		}
	})
	t.Run("a directory is read twice", func(t *testing.T) {
		expect(t, python(`import os
fd = os.open("/data/dir", os.O_RDONLY)
print(sorted(os.listdir(fd)) == sorted(os.listdir(fd)) == ["empty", "hello.txt"])`), "True")
	})
	t.Run("a listing can be killed", func(t *testing.T) {
		expect(t, `begun=$(date +%s); (timeout -s KILL 2 ls /data/cold; true) 2>/dev/null; test $(($(date +%s) - begun)) -lt 15 && echo ended`, "ended")
	})
	t.Run("looking at a header", func(t *testing.T) {
		bucket.Requests()
		if _, code := run(t, `head -c 16 /data/big >/dev/null`); code != 0 {
			t.Fatalf("exit %d", code)
		}
		objects := 0
		for _, r := range bucket.Requests() {
			if strings.HasPrefix(r, "object ") {
				objects++
			}
		}
		if objects > 1 {
			t.Errorf("16 bytes took %d requests", objects)
		}
	})
	t.Run("sequential read", func(t *testing.T) {
		out, code := run(t, python(`import hashlib, time
h, t, n = hashlib.sha256(), time.time(), 0
with open("/data/big", "rb", buffering=0) as f:
    while True:
        b = f.read(1 << 20)
        if not b: break
        n += len(b)
print(int(n / (time.time() - t) / 1e6))
with open("/data/big", "rb") as f:
    for b in iter(lambda: f.read(1 << 20), b""): h.update(b)
print(h.hexdigest())`))
		speed, got, _ := strings.Cut(out, "\n")
		if code != 0 || got != bigSum {
			t.Fatalf("exit %d %q, want sum %s", code, out, bigSum)
		}
		mb, _ := strconv.Atoi(speed)
		t.Logf("MEASURED sequential %d MB/s", mb)
		if mb < 100 {
			t.Errorf("sequential read %d MB/s, the design needs 100", mb)
		}
	})
	t.Run("random reads", func(t *testing.T) {
		out, code := run(t, `echo 3 > /proc/sys/vm/drop_caches; `+python(`import os, random, time
random.seed(1)
f = os.open("/data/big", os.O_RDONLY)
t = time.time()
for _ in range(200): assert len(os.pread(f, 4096, random.randrange(0, 399 << 20))) == 4096
print(int((time.time() - t) / 200 * 1e6))`))
		if code != 0 {
			t.Fatalf("exit %d %q", code, out)
		}
		t.Logf("MEASURED random 4 KiB read %s us", out)
	})
	t.Run("a large directory", func(t *testing.T) {
		out, code := run(t, python(fmt.Sprintf(`import os, time
t = time.time()
n = sum(e.stat().st_size for e in os.scandir("/data/many"))
print(n == %d, int((time.time() - t) * 1000))`, many))+`
for p in $(pidof gregale-bucket-mount || pgrep -f gregale-bucket-mount); do grep VmHWM /proc/$p/status; done`)
		if code != 0 || !strings.HasPrefix(out, "True") {
			t.Fatalf("exit %d %q", code, out)
		}
		t.Logf("MEASURED %d names with sizes: %s", many, strings.ReplaceAll(out, "\n", " "))
	})
	t.Run("a replaced object", func(t *testing.T) {
		expect(t, `head -c 1 /data/versioned`, "a")
		bucket.Put("versioned", []byte(strings.Repeat("b", 5<<20)))
		// The name is remembered for up to a minute; opening finds the new
		// version once the last check is as old.
		time.Sleep(61 * time.Second)
		expect(t, `head -c 1 /data/versioned; tail -c 1 /data/versioned`, "bb")
	})
	t.Run("a pause in the middle of a read", func(t *testing.T) {
		if out, code := run(t, `echo 3 > /proc/sys/vm/drop_caches; cat > /tmp/slow.py <<'PY'
import hashlib, time
h = hashlib.sha256()
with open("/data/big", "rb", buffering=0) as f:
    for i, b in enumerate(iter(lambda: f.read(1 << 20), b"")):
        h.update(b)
        if i % 10 == 0: time.sleep(.2)
open("/tmp/slow.sum", "w").write(h.hexdigest())
PY
setsid python3 /tmp/slow.py >/tmp/slow.log 2>&1 < /dev/null & sleep 2; ls /data/dir >/dev/null; test ! -e /tmp/slow.sum`); code != 0 {
			t.Fatalf("start: exit %d %q", code, out)
		}
		paused, kept, err := m.PauseSandbox(ctx, fcvm.SandboxPause{Instance: instance, SandboxID: sandboxID, AccountID: account, CaptureID: uuid.NewString()})
		if err != nil || kept {
			t.Fatalf("pause: %v (vm kept %v)", err, kept)
		}
		bucket.Put("dir/after", []byte("new"))
		resume := spec
		resume.Snapshot, resume.SessionCapture = paused.Snapshot, true
		// The second bucket was deleted during the pause.
		resume.BucketMounts = spec.BucketMounts[:1]
		got, err := m.WakeSandbox(ctx, resume)
		if err != nil || got.Method != fcvm.WakeRestore {
			t.Fatalf("resume: %+v, %v", got, err)
		}
		expect(t, `cat /data/dir/after`, "new")
		expect(t, `for i in $(seq 250); do test -s /tmp/slow.sum && break; sleep .1; done; cat /tmp/slow.log /tmp/slow.sum`, bigSum)
	})
	t.Run("the folder comes back when its process dies", func(t *testing.T) {
		expect(t, `kill -9 $(pgrep -f '[g]regale-bucket-mount'); for i in $(seq 100); do sleep .1; out=$(cat /data/dir/hello.txt 2>/dev/null) && break; done; echo "$out"`, "hello")
	})
}
