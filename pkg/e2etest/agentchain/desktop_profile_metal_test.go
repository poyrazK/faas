//go:build metal

// adr: 20261124075005 — desktop profiles end to end on one host (amendment
// 10, item 7's metal check before FAAS_SANDBOX_DESKTOP_PROFILES goes on): a
// login cookie and a file in ~/Desktop survive from one desktop session to
// the next. The first session takes a cookie from a page in Chromium and
// writes the file; closing it saves the profile; the second session loads
// it, and Chromium sends the cookie back to the page.
package agentchain_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/e2etest"
	"github.com/onebox-faas/faas/pkg/runtimeconfig"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const (
	desktopProfileName = "metal-desktop"
	// profilePage serves on loopback in the VM, logs each request's Cookie
	// header to /tmp/cookie-seen, and sets a persistent cookie, as a login
	// would.
	profilePage = `import http.server
class H(http.server.BaseHTTPRequestHandler):
    def do_GET(s):
        with open('/tmp/cookie-seen', 'a') as f:
            f.write(s.path + ' ' + (s.headers.get('Cookie') or '-') + '\n')
        s.send_response(200)
        s.send_header('Set-Cookie', 'gregale_login=metal-ok; Max-Age=86400; Path=/')
        s.send_header('Content-Type', 'text/html')
        s.end_headers()
        s.wfile.write(b'<h1>signed in</h1>')
    def log_message(s, *a):
        pass
http.server.HTTPServer(('127.0.0.1', 8123), H).serve_forever()
`
	desktopNote = "kept across desktop sessions"
)

func TestMetalAgentDesktopProfile(t *testing.T) {
	base := os.Getenv("FAAS_E2E_DESKTOP_BASE")
	if base == "" || os.Getenv("FAAS_TEST_KERNEL") == "" {
		t.Skip("set FAAS_E2E_DESKTOP_BASE (a desktop drive0 with this checkout's guest-init) and FAAS_TEST_KERNEL")
	}
	ctx := context.Background()
	root := stageDesktopDrives(t, base)
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	env := append(ageKeyEnv(t), "FAAS_STORAGE_BACKEND=local", "FAAS_STORAGE_ROOT="+root, "FAAS_SESSION_KEY="+hex.EncodeToString(key),
		"FAAS_SCHEDD_AGENT_RUNS=1", "FAAS_SCHEDD_AGENT_RUN_NODES=default-local", "FAAS_VMMD_AGENT_RUNS=1",
		"FAAS_SCHEDD_SANDBOXES=1", "FAAS_SCHEDD_SANDBOX_BASES=desktop", "FAAS_SCHEDD_SANDBOX_BASE_NODES=default-local",
		// agentd keeps saved profiles in the workspace store; without it
		// every save is refused and the profile stays empty.
		"FAAS_AGENTD_SANDBOXES=1", "FAAS_AGENTD_SANDBOX_WORKSPACES=1", "FAAS_SANDBOX_DESKTOP_BASE=1", "FAAS_SANDBOX_DESKTOP_PROFILES=1")
	pool := pgtest.OpenMigrated(t)
	h := e2etest.Start(t, pool, e2etest.APID|e2etest.Schedd|e2etest.VMMD|e2etest.GatewaySynthStub|e2etest.Agentd, env...)
	defer func() {
		if t.Failed() {
			h.DumpLogs(t)
		}
	}()
	if _, err := state.NewPgStore(h.Pool).UpsertRuntimeConfig(ctx, state.RuntimeConfigUpdate{Key: runtimeconfig.KeySandboxNodeMinFreeDiskGB,
		Scope: state.RuntimeConfigScopeGlobal, DesiredValue: json.RawMessage("0"), ApplyMode: state.RuntimeConfigApplyHot,
		Reason: "desktop metal test on a small test host"}); err != nil {
		t.Fatalf("turn the sandbox disk floor off: %v", err)
	}
	d := newDesktopTool(t, ctx, h)

	// The first session: a cookie from the page, and a file on the desktop.
	first := openProfileDesktop(t, ctx, d)
	d.mustExec(t, ctx, first, []string{"sh", "-c", "mkdir -p /home/app/Desktop && echo '" + desktopNote + "' > /home/app/Desktop/note.txt"})
	visitProfilePage(t, ctx, d, first)
	seen := d.mustExec(t, ctx, first, []string{"cat", "/tmp/cookie-seen"})
	t.Logf("first session's requests:\n%s", seen)
	// Chromium writes cookies to disk in the background, about every 30 s
	// (Chromium 96 and later in Default/Network/Cookies); the save at close
	// copies what is on disk, so wait for it there, then stop Chromium.
	onDisk := "for i in $(seq 120); do cat /home/app/.config/chromium/Default/Network/Cookies* /home/app/.config/chromium/Default/Cookies* 2>/dev/null | grep -a -q gregale_login && exit 0; sleep 0.5; done; exit 1"
	if got, err := d.exec(ctx, first, []string{"sh", "-c", onDisk}, false, false, 90*time.Second); err != nil || got.ExitCode != 0 {
		files, _ := d.exec(ctx, first, []string{"sh", "-c", "pgrep -a chromium | head -3; ls -la /home/app/.config/chromium/Default /home/app/.config/chromium/Default/Network"}, false, false, 20*time.Second)
		t.Fatalf("Chromium wrote no login cookie to disk in the first session: %v %+v\n%s", err, got, files.Stdout)
	}
	stopChromium(t, ctx, d, first)
	closed := time.Now()
	if _, err := d.http(ctx, http.MethodDelete, "/v1/sandboxes/"+first, nil, http.StatusOK); err != nil {
		t.Fatalf("close the first session: %v", err)
	}
	profile := waitProfileSaved(t, ctx, d, 1, 5*time.Minute)
	t.Logf("profile %s saved %d bytes (generation %d) %s after close", profile.Name, profile.Bytes, profile.Generation, time.Since(closed).Round(time.Millisecond))

	// The second session loads it: the file is there, and Chromium sends
	// the cookie back on its first request.
	second := openProfileDesktop(t, ctx, d)
	if got := d.mustExec(t, ctx, second, []string{"cat", "/home/app/Desktop/note.txt"}); strings.TrimSpace(got) != desktopNote {
		t.Fatalf("~/Desktop/note.txt in the second session is %q, want %q", got, desktopNote)
	}
	visitProfilePage(t, ctx, d, second)
	seen = d.mustExec(t, ctx, second, []string{"cat", "/tmp/cookie-seen"})
	t.Logf("second session's requests:\n%s", seen)
	firstLine, _, _ := strings.Cut(seen, "\n")
	if !strings.Contains(firstLine, "gregale_login=metal-ok") {
		t.Fatalf("Chromium did not send the saved login cookie in the second session: %q", firstLine)
	}
	// A session on a loaded profile saves it back too.
	closed = time.Now()
	if _, err := d.http(ctx, http.MethodDelete, "/v1/sandboxes/"+second, nil, http.StatusOK); err != nil {
		t.Fatalf("close the second session: %v", err)
	}
	profile = waitProfileSaved(t, ctx, d, 2, 5*time.Minute)
	t.Logf("profile %s saved again %d bytes (generation %d) %s after close", profile.Name, profile.Bytes, profile.Generation, time.Since(closed).Round(time.Millisecond))
}

// openProfileDesktop starts a desktop session on the test's profile and
// waits for it to be ready, its profile loaded.
func openProfileDesktop(t *testing.T, ctx context.Context, d *desktopTool) string {
	t.Helper()
	started := time.Now()
	body := api.CreateSandboxRequest{Preset: api.SandboxPresetDesktop, Resolution: "1280x800",
		DesktopProfile: &api.SandboxBrowserProfileRef{Name: desktopProfileName}}
	raw, err := d.http(ctx, http.MethodPost, "/v1/sandboxes", body, http.StatusCreated)
	if err != nil {
		t.Fatalf("create a desktop on profile %s: %v", desktopProfileName, err)
	}
	var sb struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &sb); err != nil || sb.ID == "" {
		t.Fatalf("create answered %s", raw)
	}
	deadline := time.Now().Add(6 * time.Minute)
	for {
		got, err := d.agents.Sandbox(ctx, d.account, sb.ID)
		if err == nil && got.State == agentstore.SandboxReady && got.InstanceID != "" {
			break
		}
		if err == nil && (got.State == agentstore.SandboxClosed || got.State == agentstore.SandboxExpired || got.State == agentstore.SandboxFailed) {
			t.Fatalf("desktop %s ended %s before it was ready", sb.ID, got.State)
		}
		if time.Now().After(deadline) {
			t.Fatalf("desktop %s not ready within 6m: %v", sb.ID, err)
		}
		time.Sleep(time.Second)
	}
	t.Logf("desktop %s ready on profile %s after %s", sb.ID, desktopProfileName, time.Since(started).Round(time.Millisecond))
	return sb.ID
}

// visitProfilePage serves the page and opens it in Chromium, then waits
// for Chromium's request.
func visitProfilePage(t *testing.T, ctx context.Context, d *desktopTool, session string) {
	t.Helper()
	if got, err := d.exec(ctx, session, []string{"python3", "-c", profilePage}, false, true, 10*time.Minute); err != nil || got.ExitCode != 0 {
		t.Fatalf("serve the page: %v %+v", err, got)
	}
	d.mustExec(t, ctx, session, []string{"sh", "-c", "for i in $(seq 50); do python3 -c 'import socket; socket.create_connection((\"127.0.0.1\", 8123), 1)' 2>/dev/null && exit 0; sleep 0.2; done; exit 1"})
	d.mustExec(t, ctx, session, []string{"gregale-desktop", "launch", "chromium", "--", "--no-first-run", "http://127.0.0.1:8123/"})
	d.mustExec(t, ctx, session, []string{"sh", "-c", "for i in $(seq 150); do grep -q '^/ ' /tmp/cookie-seen 2>/dev/null && exit 0; sleep 0.2; done; exit 1"})
}

// stopChromium ends Chromium as a person closing it would, and waits for
// it to exit.
func stopChromium(t *testing.T, ctx context.Context, d *desktopTool, session string) {
	t.Helper()
	d.mustExec(t, ctx, session, []string{"sh", "-c", "pkill -TERM -x chromium; for i in $(seq 100); do pgrep -x chromium >/dev/null || exit 0; sleep 0.2; done; exit 1"})
}

// waitProfileSaved waits for the closed session's save: the profile has
// reached generation and no session holds it.
func waitProfileSaved(t *testing.T, ctx context.Context, d *desktopTool, generation int, within time.Duration) api.SandboxBrowserProfile {
	t.Helper()
	deadline := time.Now().Add(within)
	var last string
	for time.Now().Before(deadline) {
		raw, err := d.http(ctx, http.MethodGet, "/v1/desktop-profiles", nil, http.StatusOK)
		if err == nil {
			last = string(raw)
			var list api.SandboxDesktopProfileList
			if json.Unmarshal(raw, &list) == nil {
				for _, p := range list.Items {
					if p.Name == desktopProfileName && p.Generation >= generation && p.Bytes > 0 && p.InUseBy == "" {
						return p
					}
				}
			}
		}
		time.Sleep(2 * time.Second)
	}
	t.Fatalf("profile %s not saved within %s; last list %s", desktopProfileName, within, last)
	return api.SandboxBrowserProfile{}
}

// mustExec runs argv as the desktop user in session's VM and answers its
// stdout; it fails the test on an error or a non-zero exit.
func (d *desktopTool) mustExec(t *testing.T, ctx context.Context, session string, argv []string) string {
	t.Helper()
	got, err := d.exec(ctx, session, argv, false, false, 60*time.Second)
	if err != nil || got.ExitCode != 0 {
		t.Fatalf("%v: %v exit %d %s", argv, err, got.ExitCode, got.Stderr)
	}
	return got.Stdout
}
