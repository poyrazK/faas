// adr: 20261116182615 §1–§2 — a browser session runs vmmd's own browser
// commands through template_start after a cold boot, refuses commands or an
// image of its own, and a capture prewarms Chromium with a plain exec.
package fcvm

import (
	"context"
	"io"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

// browserGuestVMM answers sandbox calls like guest-init and records them.
type browserGuestVMM struct {
	*fakeVMM
	mu       sync.Mutex
	requests []sandboxproto.Request
	exitCode int
	// stdout and stderr are what an exec writes.
	stdout, stderr string
}

func (v *browserGuestVMM) DialSandbox(ctx context.Context, _ string) (net.Conn, error) {
	host, guest := net.Pipe()
	go func() {
		_ = sandboxproto.Serve(context.WithoutCancel(ctx), guest, func(_ context.Context, req sandboxproto.Request, call *sandboxproto.Call) (any, error) {
			v.mu.Lock()
			defer v.mu.Unlock()
			v.requests = append(v.requests, req)
			if req.Op == sandboxproto.OpExec {
				_, _ = io.WriteString(call.Stderr(), v.stderr)
				_, _ = io.WriteString(call.Stdout(), v.stdout)
				return sandboxproto.ExecResult{ExitCode: v.exitCode}, nil
			}
			return struct{}{}, nil
		})
	}()
	return host, nil
}

func (v *browserGuestVMM) ops() []sandboxproto.Request {
	v.mu.Lock()
	defer v.mu.Unlock()
	return slices.Clone(v.requests)
}

func browserWake(instance string) SandboxWakeRequest {
	return SandboxWakeRequest{Instance: instance, SandboxID: "sbx-" + instance, AccountID: "acct", Plan: api.PlanPro,
		BaseKey: "base/runner-agent-amd64.ext4", LayerKey: "base/sandbox-layer-v1-amd64.ext4", VcpuCount: 1, MemSizeMiB: 1024,
		CPUMillicores: 1000, Network: api.SandboxNetworkNone, Browser: true}
}

func TestBrowserSessionStartsTheBrowserAfterAColdBoot(t *testing.T) {
	vmm := &browserGuestVMM{fakeVMM: &fakeVMM{}}
	m := newTestManager(&fakeInputRunner{}, vmm)
	if _, err := m.WakeSandbox(t.Context(), browserWake("sbx-browser")); err != nil {
		t.Fatalf("WakeSandbox: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), "sbx-browser") })
	var starts []sandboxproto.Request
	for _, r := range vmm.ops() {
		if r.Op == sandboxproto.OpTemplateStart {
			starts = append(starts, r)
		}
	}
	if len(starts) != 1 || starts[0].StartCmd != sandboxBrowserStartCommand(browserWake("sbx-browser").Plan, api.SandboxLocaleSettings{}, api.SandboxDeviceSettings{}) || starts[0].ReadyCmd != sandboxBrowserReadyCmd ||
		starts[0].TimeoutMillis != sandboxBrowserReadyTimeout.Milliseconds() {
		t.Fatalf("template starts %+v; want the browser's commands once", starts)
	}
}

func TestBrowserSessionRefusesCommandsAndImages(t *testing.T) {
	m := NewManager(&fakeRunner{}, &browserGuestVMM{fakeVMM: &fakeVMM{}}, Paths{}, "1.0.0", nil, nil)
	for name, edit := range map[string]func(*SandboxWakeRequest){
		"an image":     func(r *SandboxWakeRequest) { r.ImageKey = "jobs/j.ext4" },
		"its commands": func(r *SandboxWakeRequest) { r.ImageKey, r.StartCmd = "jobs/j.ext4", "serve" },
	} {
		req := browserWake("sbx-refused")
		edit(&req)
		if _, err := m.WakeSandbox(t.Context(), req); err == nil || !strings.Contains(err.Error(), "browser") {
			t.Errorf("%s: WakeSandbox = %v, want a refusal naming the browser", name, err)
		}
	}
}

func TestBrowserPrewarmRunsAPlainExec(t *testing.T) {
	vmm := &browserGuestVMM{fakeVMM: &fakeVMM{}}
	if err := prewarmSandboxBrowser(t.Context(), vmm, "sbx-capture"); err != nil {
		t.Fatalf("prewarm: %v", err)
	}
	ops := vmm.ops()
	if len(ops) != 1 || ops[0].Op != sandboxproto.OpExec || !slices.Equal(ops[0].Argv, []string{"gregale-browser", "--prewarm"}) {
		t.Fatalf("prewarm ran %+v; want one exec of gregale-browser --prewarm and no template_start", ops)
	}
	vmm.exitCode = 1
	vmm.stderr = strings.Repeat("x", 2*sandboxPrewarmErrorBytes) + "ENOTEMPTY: directory not empty"
	err := prewarmSandboxBrowser(t.Context(), vmm, "sbx-capture")
	if err == nil {
		t.Fatal("a failed prewarm was accepted")
	}
	if !strings.Contains(err.Error(), "ENOTEMPTY: directory not empty") || len(err.Error()) > sandboxPrewarmErrorBytes+200 {
		t.Fatalf("a failed prewarm's error %q; want the end of its output, bounded", err)
	}
}

// adr: 20261207161113 §13 — a Docker capture reads the engine's binaries with
// a plain exec and starts none of them, after the browser's own prewarm.
func TestCapturePrewarmsDocker(t *testing.T) {
	vmm := &browserGuestVMM{fakeVMM: &fakeVMM{}}
	m := newTestManager(&fakeInputRunner{}, vmm)
	wake := browserWake("sbx-capture")
	wake.Browser, wake.Docker = false, true
	if err := m.prewarmCapture(t.Context(), wake); err != nil {
		t.Fatalf("prewarm: %v", err)
	}
	ops := vmm.ops()
	if len(ops) != 1 || ops[0].Op != sandboxproto.OpExec || !slices.Equal(ops[0].Argv, []string{"/bin/sh", "-c", sandboxDockerPrewarm}) {
		t.Fatalf("docker prewarm ran %+v; want one exec that reads the engine", ops)
	}
	wake.Browser = true
	if err := m.prewarmCapture(t.Context(), wake); err != nil || len(vmm.ops()) != 3 || vmm.ops()[1].Argv[0] != sandboxBrowserStartCmd {
		t.Fatalf("a browser and Docker capture ran %+v, %v; want both prewarms", vmm.ops(), err)
	}
	vmm.exitCode = 1
	wake.Browser = false
	if err := m.prewarmCapture(t.Context(), wake); err == nil {
		t.Fatal("a failed Docker prewarm was accepted")
	}
}

// adr: 20261124075005 §3b, amendments 2 and 5 — a capture of the desktop
// base runs gregale-desktop prewarm as the session's user, then drops the
// guest's page cache as root; other bases' captures run no prewarm.
func TestCapturePrewarmsTheDesktop(t *testing.T) {
	vmm := &browserGuestVMM{fakeVMM: &fakeVMM{}}
	m := newTestManager(&fakeInputRunner{}, vmm)
	wake := browserWake("sbx-capture")
	wake.Browser, wake.BaseKey = false, storagekey.BaseForArch(storagekey.SandboxDesktopBaseRuntime, "amd64")
	if err := m.prewarmCapture(t.Context(), wake); err != nil {
		t.Fatalf("prewarm: %v", err)
	}
	ops := vmm.ops()
	if len(ops) != 2 || ops[0].Op != sandboxproto.OpExec || !slices.Equal(ops[0].Argv, []string{"/usr/local/bin/gregale-desktop", "prewarm"}) ||
		ops[0].RunAs == sandboxproto.RunAsRoot {
		t.Fatalf("desktop prewarm ran %+v; want an exec of gregale-desktop prewarm as the user first", ops)
	}
	// Amendment 5: then the guest's page cache is dropped as root.
	if ops[1].Op != sandboxproto.OpExec || ops[1].RunAs != sandboxproto.RunAsRoot ||
		!slices.Equal(ops[1].Argv, []string{"/bin/sh", "-c", "sync && echo 1 > /proc/sys/vm/drop_caches"}) {
		t.Fatalf("after the prewarm ran %+v; want the guest's page cache dropped as root", ops[1])
	}
	wake.BaseKey = storagekey.BaseForArch(storagekey.SandboxUbuntuBaseRuntime, "amd64")
	if err := m.prewarmCapture(t.Context(), wake); err != nil || len(vmm.ops()) != 2 {
		t.Fatalf("an Ubuntu base capture prewarmed: %v %+v", err, vmm.ops())
	}
	vmm.exitCode = 1
	wake.BaseKey = storagekey.BaseForArch(storagekey.SandboxDesktopBaseRuntime, "amd64")
	if err := m.prewarmCapture(t.Context(), wake); err == nil {
		t.Fatal("a failed desktop prewarm was accepted")
	}
}

// adr: 20261124075005 amendment 2 — a desktop base session has no manifest:
// its start and ready commands run by template_start after the cold boot.
// Another base without an image refuses commands.
func TestDesktopBaseSessionStartsItsCommandsAfterAColdBoot(t *testing.T) {
	vmm := &browserGuestVMM{fakeVMM: &fakeVMM{}}
	m := newTestManager(&fakeInputRunner{}, vmm)
	req := browserWake("sbx-desktop")
	req.Browser, req.BaseKey = false, storagekey.BaseForArch(storagekey.SandboxDesktopBaseRuntime, "amd64")
	req.StartCmd, req.ReadyCmd, req.ReadyTimeout = "gregale-desktop start --resolution 1280x800", "gregale-desktop wait", 45*time.Second
	if _, err := m.WakeSandbox(t.Context(), req); err != nil {
		t.Fatalf("WakeSandbox: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), "sbx-desktop") })
	var starts []sandboxproto.Request
	for _, r := range vmm.ops() {
		if r.Op == sandboxproto.OpTemplateStart {
			starts = append(starts, r)
		}
	}
	if len(starts) != 1 || starts[0].StartCmd != req.StartCmd || starts[0].ReadyCmd != req.ReadyCmd {
		t.Fatalf("template starts %+v; want the desktop's commands once", starts)
	}
	req.Instance, req.BaseKey = "sbx-ubuntu", storagekey.BaseForArch(storagekey.SandboxUbuntuBaseRuntime, "amd64")
	if _, err := m.WakeSandbox(t.Context(), req); err == nil || !strings.Contains(err.Error(), "image drive") {
		t.Fatalf("commands on the Ubuntu base = %v", err)
	}
}

// adr: 20261116182615 §3 — a task's command is one exec in the session; its
// result keeps stdout, at most the task's output cap, and the start of
// stderr apart (ADR-20261124075005 amendment 24).
func TestRunSandboxTaskKeepsStdoutWithinItsCap(t *testing.T) {
	vmm := &browserGuestVMM{fakeVMM: &fakeVMM{}, stdout: `{"title":"Example"}`, stderr: "chromium noise"}
	m := newTestManager(&fakeInputRunner{}, vmm)
	if _, err := m.WakeSandbox(t.Context(), browserWake("sbx-task")); err != nil {
		t.Fatalf("WakeSandbox: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), "sbx-task") })
	argv := []string{"gregale-browser", "fetch", "--", "https://example.com/"}
	res, err := m.RunSandboxTask(t.Context(), "sbx-task", "sbx-sbx-task", argv, time.Minute, 1024)
	if err != nil || res.ExitCode != 0 || string(res.Output) != `{"title":"Example"}` || res.Truncated || string(res.Stderr) != "chromium noise" {
		t.Fatalf("task = %+v, %v", res, err)
	}
	ops := vmm.ops()
	last := ops[len(ops)-1]
	// The connect counts toward the command's time.
	left := time.Duration(last.TimeoutMillis) * time.Millisecond
	if last.Op != sandboxproto.OpExec || !slices.Equal(last.Argv, argv) || left > time.Minute || left < 40*time.Second || last.MaxOutputBytes != 1024 {
		t.Fatalf("ran %+v", last)
	}
	vmm.exitCode = 2
	res, err = m.RunSandboxTask(t.Context(), "sbx-task", "sbx-sbx-task", argv, time.Minute, 5)
	if err != nil || res.ExitCode != 2 || string(res.Output) != `{"tit` || !res.Truncated {
		t.Fatalf("a capped task = %+v, %v", res, err)
	}
	if _, err := m.RunSandboxTask(t.Context(), "sbx-task", "sbx-sbx-task", nil, time.Minute, 5); err == nil {
		t.Fatal("a task without a command ran")
	}
}

func TestBrowserStartCommandNamesThePlansLiveView(t *testing.T) {
	for plan, want := range map[api.Plan]string{
		api.PlanFree:  "GREGALE_BROWSER_DOWNLOAD_MAX_MB=0 gregale-browser --live-viewers 0",
		api.PlanHobby: "GREGALE_BROWSER_DOWNLOAD_MAX_MB=100 gregale-browser --live-viewers 2 --live-fps 5",
		api.PlanScale: "GREGALE_BROWSER_DOWNLOAD_MAX_MB=1024 gregale-browser --live-viewers 10 --live-fps 10",
	} {
		if got := sandboxBrowserStartCommand(plan, api.SandboxLocaleSettings{}, api.SandboxDeviceSettings{}); got != want {
			t.Errorf("%s: start command %q; want %q", plan, got, want)
		}
	}
}

// adr: 20261204171327 §3 — the session's locale, timezone and location ride
// the start command's environment; a value with shell syntax never does.
func TestBrowserStartCommandCarriesLocale(t *testing.T) {
	loc := api.SandboxLocaleSettings{Locale: "de-DE", Timezone: "Europe/Berlin",
		Geo: &api.SandboxGeolocation{Latitude: 52.52, Longitude: 13.405, Accuracy: 100}}
	want := "GREGALE_BROWSER_DOWNLOAD_MAX_MB=0 GREGALE_BROWSER_LOCALE=de-DE GREGALE_BROWSER_TIMEZONE=Europe/Berlin " +
		"GREGALE_BROWSER_GEO=52.52,13.405,100 gregale-browser --live-viewers 0"
	if got := sandboxBrowserStartCommand(api.PlanFree, loc, api.SandboxDeviceSettings{}); got != want {
		t.Errorf("start command %q; want %q", got, want)
	}
	bad := api.SandboxLocaleSettings{Locale: "de;reboot"}
	if got := sandboxBrowserStartCommand(api.PlanFree, bad, api.SandboxDeviceSettings{}); got != "GREGALE_BROWSER_DOWNLOAD_MAX_MB=0 gregale-browser --live-viewers 0" {
		t.Errorf("a bad locale reached the start command: %q", got)
	}
}

// adr: 20261205144118 §3 — the session's device rides the start command's
// environment, the user agent base64-encoded; an invalid device never does.
func TestBrowserStartCommandCarriesDevice(t *testing.T) {
	dev := api.SandboxDeviceSettings{Viewport: &api.SandboxViewport{Width: 393, Height: 852, Scale: 3, Mobile: true}, UserAgent: "UA/{chrome}"}
	want := "GREGALE_BROWSER_DOWNLOAD_MAX_MB=0 GREGALE_BROWSER_VIEWPORT=393x852@3 GREGALE_BROWSER_MOBILE=1 " +
		"GREGALE_BROWSER_USER_AGENT_B64=VUEve2Nocm9tZX0= gregale-browser --live-viewers 0"
	if got := sandboxBrowserStartCommand(api.PlanFree, api.SandboxLocaleSettings{}, dev); got != want {
		t.Errorf("start command %q; want %q", got, want)
	}
	bad := api.SandboxDeviceSettings{Viewport: &api.SandboxViewport{Width: 9999, Height: 852, Scale: 3}}
	if got := sandboxBrowserStartCommand(api.PlanFree, api.SandboxLocaleSettings{}, bad); got != "GREGALE_BROWSER_DOWNLOAD_MAX_MB=0 gregale-browser --live-viewers 0" {
		t.Errorf("an invalid device reached the start command: %q", got)
	}
}

// adr: 20261206083500 §3 — a session that keeps bodies says so, with its
// plan's body budget, in the start command's environment; one that does not
// adds nothing.
func TestBrowserStartCommandCarriesCaptureBodies(t *testing.T) {
	req := sandboxBrowserCommands(SandboxWakeRequest{Plan: api.PlanPro, Browser: true, CaptureBodies: true})
	if !strings.HasPrefix(req.StartCmd, "GREGALE_BROWSER_CAPTURE_BODIES=1 GREGALE_BROWSER_CAPTURE_BODIES_MB=32 GREGALE_BROWSER_DOWNLOAD_MAX_MB=") {
		t.Errorf("start command %q does not keep bodies", req.StartCmd)
	}
	if req := sandboxBrowserCommands(SandboxWakeRequest{Plan: api.PlanPro, Browser: true}); strings.Contains(req.StartCmd, "CAPTURE") {
		t.Errorf("a session that keeps no bodies asks for them: %q", req.StartCmd)
	}
	if got := sandboxCaptureEnv(api.PlanFree, true); got != "" {
		t.Errorf("a plan without a body budget keeps bodies: %q", got)
	}
}

// adr: 20261226130000 — a session that signs its requests says so in the
// start command's environment; others say nothing.
func TestBrowserStartCommandCarriesSignedRequests(t *testing.T) {
	for _, on := range []bool{true, false} {
		req := sandboxBrowserCommands(SandboxWakeRequest{Plan: api.PlanPro, Browser: true, SignedRequests: on})
		if strings.HasPrefix(req.StartCmd, "GREGALE_BROWSER_SIGNED_REQUESTS=1 ") != on {
			t.Errorf("signed %v: start command %q", on, req.StartCmd)
		}
	}
}

// adr: 20261128180713 §4 — a session that lets agents type into payment
// frames says so in the start command's environment; one that does not
// adds nothing.
func TestBrowserStartCommandCarriesPaymentFrames(t *testing.T) {
	req := sandboxBrowserCommands(SandboxWakeRequest{Plan: api.PlanPro, Browser: true, PaymentFrames: true})
	if !strings.HasPrefix(req.StartCmd, "GREGALE_BROWSER_PAYMENT_FRAMES=1 GREGALE_BROWSER_DOWNLOAD_MAX_MB=") {
		t.Errorf("start command %q does not allow payment frames", req.StartCmd)
	}
	if req := sandboxBrowserCommands(SandboxWakeRequest{Plan: api.PlanPro, Browser: true}); strings.Contains(req.StartCmd, "PAYMENT") {
		t.Errorf("a session that does not allow payment frames allows them: %q", req.StartCmd)
	}
}
