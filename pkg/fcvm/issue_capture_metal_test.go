//go:build metal

// adr: 20261223211542 — automatic issue capture in a real microVM: guest-init
// preloads the hook into a customer's Node or Python process, the unprivileged
// app stores its error in the bounded spool, and the event reaches the host
// over vsock when it happens, after the host was busy, after a snapshot
// restore, and before the VM of an app that died powers off.
package fcvm

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/wire"
)

// issueMetalNodeApp needs Express next to it. /state shows what the app's own
// user sees of the capture setup.
const issueMetalNodeApp = `
const fs = require('fs');
const express = require('express');
const app = express();
const spool = '/run/guest-init/issue-spool';
app.get('/', (req, res) => res.send('ok'));
app.get('/state', (req, res) => {
  let list = 'listed';
  try { fs.readdirSync(spool); } catch (error) { list = error.code; }
  res.json({
    uid: process.getuid(), list,
    capture: process.env.GREGALE_ISSUE_CAPTURE || '',
    options: process.env.NODE_OPTIONS || '',
    mount: fs.readFileSync('/proc/mounts', 'utf8').split('\n').find((line) => line.split(' ')[1] === spool) || '',
  });
});
app.get('/orders/:id', (req, res) => { throw new TypeError('order lookup failed'); });
app.get('/crash', (req, res) => {
  res.send('dying');
  setTimeout(() => { throw new RangeError('app died'); }, 100);
});
app.listen(8080, '0.0.0.0');
`

const issueMetalPythonApp = `
import http.server, os, threading

class Handler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(200)
        self.end_headers()
        self.wfile.write(os.environ.get("PYTHONPATH", "").encode())
        if self.path == "/crash":
            dying.set()

    def log_message(self, *args):
        pass

dying = threading.Event()
server = http.server.ThreadingHTTPServer(("0.0.0.0", 8080), Handler)
threading.Thread(target=server.serve_forever, daemon=True).start()
dying.wait()
raise LookupError("app died")
`

// issueMetalLinkDest is where a symlink points in debugfs stat output.
var issueMetalLinkDest = regexp.MustCompile(`Fast link dest: "([^"]+)"`)

type issueMetalEvent struct {
	EventID       string `json:"event_id"`
	ExceptionType string `json:"exception_type"`
	Message       string `json:"message"`
	Route         string `json:"route"`
	HTTPStatus    int    `json:"http_status"`
	RequestID     string `json:"request_id"`

	instance string
	codec    byte
	ack      byte
}

// issueMetalHost stands in for vmmd's trace receiver.
type issueMetalHost struct {
	mu     sync.Mutex
	ack    byte
	events []issueMetalEvent
	seen   chan struct{}
	// spans, when set, takes every frame instead: the tracing tests share
	// this receiver's vsock port.
	spans func(instance string, codec byte, body []byte)
}

func (h *issueMetalHost) handle(instance string, conn net.Conn) (string, error) {
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	var size [4]byte
	if _, err := io.ReadFull(conn, size[:]); err != nil {
		return "read", err
	}
	n := binary.BigEndian.Uint32(size[:])
	limit := uint32(api.IssueEventMaxBytes + 1)
	if h.spans != nil {
		limit = api.TraceMaxFrameBytes + 1
	}
	if n < 2 || n > limit {
		return "read", fmt.Errorf("frame of %d bytes", n)
	}
	frame := make([]byte, n)
	if _, err := io.ReadFull(conn, frame); err != nil {
		return "read", err
	}
	if h.spans != nil {
		h.spans(instance, frame[0], frame[1:])
		_, err := conn.Write([]byte{api.TraceAckAccepted})
		return "write", err
	}
	event := issueMetalEvent{instance: instance, codec: frame[0]}
	if err := json.Unmarshal(frame[1:], &event); err != nil {
		return "decode", err
	}
	h.mu.Lock()
	event.ack = h.ack
	h.events = append(h.events, event)
	h.mu.Unlock()
	select {
	case h.seen <- struct{}{}:
	default:
	}
	_, err := conn.Write([]byte{event.ack})
	return "write", err
}

func (h *issueMetalHost) answer(ack byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.ack = ack
}

func (h *issueMetalHost) from(instance string) []issueMetalEvent {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []issueMetalEvent
	for _, event := range h.events {
		if event.instance == instance {
			out = append(out, event)
		}
	}
	return out
}

// wait returns instance's events once done accepts them.
func (h *issueMetalHost) wait(t *testing.T, instance, what string, within time.Duration, done func([]issueMetalEvent) bool) []issueMetalEvent {
	t.Helper()
	deadline := time.After(within)
	for {
		events := h.from(instance)
		if done(events) {
			return events
		}
		select {
		case <-h.seen:
		case <-deadline:
			t.Fatalf("%s: no %s within %s; got %+v", instance, what, within, events)
		}
	}
}

func issueMetalAccepted(exceptionTypes ...string) func([]issueMetalEvent) bool {
	return func(events []issueMetalEvent) bool {
		for _, want := range exceptionTypes {
			found := false
			for _, event := range events {
				found = found || (event.ExceptionType == want && event.ack == api.TraceAckAccepted)
			}
			if !found {
				return false
			}
		}
		return true
	}
}

type issueMetalRig struct {
	m    *Manager
	host *issueMetalHost
	base string
	dir  string
}

// newIssueMetalRig copies the runner base named by baseEnv and gives it this
// checkout's guest-init.
func newIssueMetalRig(t *testing.T, baseEnv string) *issueMetalRig {
	t.Helper()
	kernel, runnerBase := os.Getenv("FAAS_TEST_KERNEL"), os.Getenv(baseEnv)
	if kernel == "" || runnerBase == "" {
		t.Skipf("set FAAS_TEST_KERNEL and %s (a runner base ext4)", baseEnv)
	}
	dir := t.TempDir()
	base := filepath.Join(dir, "base.ext4")
	mustRun(t, "cp", "--reflink=auto", "--sparse=always", runnerBase, base)
	guestInit := os.Getenv("FAAS_TEST_GUEST_INIT_BIN")
	if guestInit == "" {
		guestInit = filepath.Join(dir, "guest-init")
		build := exec.Command("go", "build", "-trimpath", "-buildvcs=false", "-o", guestInit, "./guest/init")
		build.Dir = repoRoot(t)
		build.Env = append(os.Environ(), "CGO_ENABLED=0")
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("build guest-init: %v\n%s", err, out)
		}
	}
	body, err := os.ReadFile(guestInit)
	if err != nil {
		t.Fatal(err)
	}
	// debugfs corrupts the directory when it removes a file through a link,
	// and a merged-usr base links /sbin to usr/sbin (Debian) or usr/bin (Wolfi).
	target := "/sbin/init"
	out, err := exec.Command("debugfs", "-R", "stat /sbin", base).CombinedOutput()
	if err != nil {
		t.Fatalf("inspect %s: %v\n%s", base, err, out)
	}
	if strings.Contains(string(out), "Type: symlink") {
		link := issueMetalLinkDest.FindSubmatch(out)
		if link == nil {
			t.Fatalf("%s: /sbin is a link without a readable target:\n%s", base, out)
		}
		target = filepath.Join("/", string(link[1]), "init")
	}
	writeImageReadinessFixtureFile(t, base, target, string(body), "0100755", true)
	if err := os.MkdirAll(filepath.Join(dir, "storage", "snap"), 0o2770); err != nil {
		t.Fatal(err)
	}
	store, err := storage.NewLocalStorageBackend(filepath.Join(dir, "storage"))
	if err != nil {
		t.Fatal(err)
	}
	vmm := newMetalVMM(t, 30*time.Second).WithStorage(store)
	host := &issueMetalHost{ack: api.TraceAckAccepted, seen: make(chan struct{}, 1)}
	if err := vmm.RegisterGuestVsockStreamHandler(api.TraceVsockPort, host.handle); err != nil {
		t.Fatal(err)
	}
	m := withMetalFlatTenantCgroups(NewManager(wire.ExecRunner{}, vmm, Paths{Kernel: kernel}, os.Getenv("FAAS_TEST_FC_VERSION"), nil, nil))
	withCgroupRootAt(t, "/sys/fs/cgroup")
	return &issueMetalRig{m: m, host: host, base: base, dir: dir}
}

// layer builds an app layer from files (path under /app → content), with
// nodeModules copied beside them when set.
func (r *issueMetalRig) layer(t *testing.T, manifest api.AppManifest, files map[string]string, nodeModules string) string {
	t.Helper()
	root := t.TempDir()
	app := filepath.Join(root, "upper/app")
	for _, dir := range []string{app, filepath.Join(root, "upper/etc/faas")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(app, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if nodeModules != "" {
		mustRun(t, "cp", "-r", nodeModules, filepath.Join(app, "node_modules"))
	}
	f, err := os.Create(filepath.Join(root, "upper", api.AppManifestPath))
	if err != nil {
		t.Fatal(err)
	}
	if err := api.WriteManifest(f, manifest); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	image := filepath.Join(t.TempDir(), "layer.ext4")
	mustRun(t, "truncate", "-s", "96M", image)
	mustRun(t, "mkfs.ext4", "-q", "-O", "^has_journal", "-d", root, "-L", "faas-layer", "-F", image)
	if err := os.Chmod(image, 0o644); err != nil {
		t.Fatal(err)
	}
	return image
}

func (r *issueMetalRig) boot(t *testing.T, ctx context.Context, req ColdBootRequest) *Instance {
	t.Helper()
	req.Plan, req.BaseKey, req.VcpuCount, req.MemSizeMiB = "hobby", r.base, 2, 256
	inst, err := r.m.ColdBoot(ctx, req)
	if err != nil {
		t.Fatalf("cold boot %s: %v", req.Instance, err)
	}
	t.Cleanup(func() { _ = r.m.Destroy(context.Background(), req.Instance) })
	return inst
}

func issueMetalGet(t *testing.T, inst *Instance, path string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, "http://"+inst.Lease.HostIP.String()+":8080"+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Faas-Request-Id", "metal-request")
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		t.Fatalf("%s: GET %s: %v", inst.Lease.Instance, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(body)
}

func issueMetalNodeManifest(capture string) api.AppManifest {
	return api.AppManifest{
		Entrypoint: []string{"node", "/app/server.js"}, WorkingDir: "/app", Port: 8080,
		RestartPolicy: api.RestartPolicyNo, IssueCapture: capture,
	}
}

func TestMetalIssueCaptureNode(t *testing.T) {
	nodeModules := os.Getenv("FAAS_TEST_ISSUE_NODE_MODULES")
	if nodeModules == "" {
		t.Skip("set FAAS_TEST_ISSUE_NODE_MODULES to a node_modules directory with Express")
	}
	rig := newIssueMetalRig(t, "FAAS_TEST_ISSUE_NODE_BASE")
	files := map[string]string{"server.js": issueMetalNodeApp}
	auto := rig.layer(t, issueMetalNodeManifest(api.IssueCaptureAuto), files, nodeModules)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	t.Run("request error, busy host and restore", func(t *testing.T) {
		rig.requestErrors(t, ctx, auto)
	})
	t.Run("last send before poweroff", func(t *testing.T) {
		rig.lastSend(t, ctx, ColdBootRequest{Instance: "issue-crash", LayerKey: auto})
	})
	t.Run("last send before poweroff with a sidecar", func(t *testing.T) {
		rig.lastSend(t, ctx, ColdBootRequest{
			Instance: "issue-crash-side", LayerKey: auto, Port: 8080,
			Sidecars: []WorkloadSpec{{
				Name: "metrics", Type: "sidecar", StorageKey: ensureSidecarExt4(t, t.TempDir(), "metrics", 9090),
				DriveID: "layer-sidecar-0", RamMB: 64, Port: 9090, Essential: true,
			}},
		})
	})
	t.Run("off leaves the app alone", func(t *testing.T) {
		off := rig.layer(t, issueMetalNodeManifest(api.IssueCaptureOff), files, nodeModules)
		inst := rig.boot(t, ctx, ColdBootRequest{Instance: "issue-off", LayerKey: off})
		var state map[string]any
		_, body := issueMetalGet(t, inst, "/state")
		if err := json.Unmarshal([]byte(body), &state); err != nil {
			t.Fatalf("%v: %s", err, body)
		}
		if state["capture"] != "" || state["mount"] != "" || strings.Contains(fmt.Sprint(state["options"]), "node-issues") {
			t.Errorf("capture is off, but the app sees %s", body)
		}
		if status, _ := issueMetalGet(t, inst, "/orders/42"); status != http.StatusInternalServerError {
			t.Errorf("GET /orders/42 = %d", status)
		}
		time.Sleep(2 * time.Second)
		if events := rig.host.from("issue-off"); len(events) != 0 {
			t.Errorf("sent %+v", events)
		}
	})
}

func (r *issueMetalRig) requestErrors(t *testing.T, ctx context.Context, layer string) {
	const name, restored = "issue-prime", "issue-restored"
	inst := r.boot(t, ctx, ColdBootRequest{Instance: name, LayerKey: layer})
	_, body := issueMetalGet(t, inst, "/state")
	t.Logf("app sees %s", body)
	var state struct {
		UID                           int
		List, Capture, Options, Mount string
	}
	if err := json.Unmarshal([]byte(body), &state); err != nil {
		t.Fatal(err)
	}
	if state.UID == 0 || state.List != "EACCES" || state.Capture != "1" || !strings.Contains(state.Options, "node-issues.cjs") {
		t.Errorf("app sees %s", body)
	}
	for _, option := range []string{"tmpfs", "nosuid", "nodev", "noexec", "mode=1733",
		fmt.Sprintf("size=%dk", api.IssueSpoolMaxBytes>>10), fmt.Sprintf("nr_inodes=%d", api.IssueSpoolMaxInodes)} {
		if !strings.Contains(state.Mount, option) {
			t.Errorf("spool mount lacks %s: %q", option, state.Mount)
		}
	}

	if status, _ := issueMetalGet(t, inst, "/orders/42"); status != http.StatusInternalServerError {
		t.Fatalf("GET /orders/42 = %d", status)
	}
	event := r.host.wait(t, name, "request error", 5*time.Second, issueMetalAccepted("TypeError"))[0]
	if event.codec != api.TraceCodecJSON|api.TraceCodecIssuesSignal || event.EventID == "" || event.Message != "order lookup failed" ||
		event.Route != "/orders/:id" || event.HTTPStatus != 500 || event.RequestID != "metal-request" {
		t.Errorf("event = %+v", event)
	}

	// A busy host gets the same event again.
	r.host.answer(api.TraceAckUnavailable)
	issueMetalGet(t, inst, "/orders/43")
	refused := r.host.wait(t, name, "second error", 5*time.Second, func(events []issueMetalEvent) bool { return len(events) >= 2 })[1]
	r.host.answer(api.TraceAckAccepted)
	retried := r.host.wait(t, name, "retry", 10*time.Second, func(events []issueMetalEvent) bool {
		return events[len(events)-1].ack == api.TraceAckAccepted && len(events) >= 3
	})
	if last := retried[len(retried)-1]; last.EventID != refused.EventID || last.EventID == event.EventID {
		t.Errorf("retried %q, refused %q, first %q", last.EventID, refused.EventID, event.EventID)
	}

	// The spool, its watch and the preloaded hook live on in a snapshot.
	snap := &Snapshot{
		FCVersion:  os.Getenv("FAAS_TEST_FC_VERSION"),
		StorageKey: "snap/issue/mem", VMStateStorageKey: "snap/issue/vmstate",
		VMStatePath: filepath.Join(t.TempDir(), "vmstate"),
	}
	if _, err := r.m.Park(ctx, name, SnapshotSpec{VMStatePath: snap.VMStatePath, StorageKey: snap.StorageKey, VMStateStorageKey: snap.VMStateStorageKey}); err != nil {
		t.Fatalf("park: %v", err)
	}
	woken, err := r.m.Wake(ctx, WakeRequest{
		Instance: restored, Plan: "hobby", BaseKey: r.base, LayerKey: layer, VcpuCount: 2, MemSizeMiB: 256, Snapshot: snap,
	})
	if err != nil {
		t.Fatalf("wake: %v", err)
	}
	t.Cleanup(func() { _ = r.m.Destroy(context.Background(), restored) })
	if woken.Method != WakeRestore {
		t.Fatalf("came up via %s, not a restore: %s", woken.Method, woken.RestoreError)
	}
	issueMetalGet(t, woken, "/orders/44")
	r.host.wait(t, restored, "request error after a restore", 5*time.Second, issueMetalAccepted("TypeError"))
}

// lastSend crashes an app while an earlier event waits out its retry pause.
// Only the flush before poweroff can deliver both that soon.
func (r *issueMetalRig) lastSend(t *testing.T, ctx context.Context, req ColdBootRequest) {
	inst := r.boot(t, ctx, req)
	r.host.answer(api.TraceAckUnavailable)
	defer r.host.answer(api.TraceAckAccepted)
	issueMetalGet(t, inst, "/orders/42")
	// Sent at 0, 1 and 3 s; the next try is due at 7 s.
	r.host.wait(t, req.Instance, "third try", 15*time.Second, func(events []issueMetalEvent) bool { return len(events) >= 3 })
	r.host.answer(api.TraceAckAccepted)
	died := time.Now()
	issueMetalGet(t, inst, "/crash")
	r.host.wait(t, req.Instance, "last send", 3*time.Second, issueMetalAccepted("TypeError", "RangeError"))
	t.Logf("both events arrived %s after the crash request", time.Since(died).Round(time.Millisecond))
}

func TestMetalIssueCapturePython(t *testing.T) {
	rig := newIssueMetalRig(t, "FAAS_TEST_ISSUE_PYTHON_BASE")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	layer := rig.layer(t, api.AppManifest{
		Entrypoint: []string{"python3", "/app/server.py"}, WorkingDir: "/app", Port: 8080,
		RestartPolicy: api.RestartPolicyNo, IssueCapture: api.IssueCaptureAuto,
	}, map[string]string{"server.py": issueMetalPythonApp}, "")
	inst := rig.boot(t, ctx, ColdBootRequest{Instance: "issue-python", LayerKey: layer})
	if _, path := issueMetalGet(t, inst, "/"); !strings.Contains(path, "/run/guest-init/issues/site-packages") {
		t.Errorf("PYTHONPATH = %q", path)
	}
	issueMetalGet(t, inst, "/crash")
	events := rig.host.wait(t, "issue-python", "crash", 5*time.Second, issueMetalAccepted("builtins.LookupError"))
	if len(events) != 1 || events[0].Message != "app died" {
		t.Errorf("events = %+v", events)
	}
}
