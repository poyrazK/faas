//go:build metal

// adr: 20261124075005 — gregale_desktop end to end on one host (amendment 4):
// a stateless agent's tool call reaches apid's agent toolset, becomes a
// desktop session and sandbox_actions rows, agentd runs each through schedd
// and vmmd in a desktop VM booted from the platform desktop base, and apid
// posts every action's end with its screenshot into the thread's inbox.
//
// FAAS_E2E_DESKTOP_BASE is a desktop drive0 (the desktop image with this
// checkout's guest-init and gregale-desktop). The test stages it where an
// agent-pool imaged would, with the platform sandbox layer and a fixture
// scan sidecar, runs a scripted session, and then, with
// FAAS_E2E_DESKTOP_BRIDGE=127.0.0.1:port, serves the tool to an agent
// outside the host, over an ssh tunnel (scripts/agent-eval/desktop_eval.py
// --variants hosted --bridge URL), until it posts /done: POST /call runs one
// gregale_desktop call and answers its result and screenshot, POST /exec
// runs a command in the session's VM over vmmd's SandboxCall (task setup and
// checks only, never the agent's path). The bridge has no authentication
// and /exec runs as root in the VM, so it listens on loopback only.
package agentchain_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/e2etest"
	"github.com/onebox-faas/faas/pkg/runtimeconfig"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storagekey"
	"github.com/onebox-faas/faas/pkg/wire"
)

const desktopThread = "desktop-thread"

// desktopTool is one thread's gregale_desktop client against the harness.
type desktopTool struct {
	t        *testing.T
	h        *e2etest.Harness
	store    *state.PgStore
	agents   *agentstore.Store
	token    string
	account  string
	endpoint string
	callback string
	mu       sync.Mutex
	after    int64
}

// call runs one gregale_desktop call and waits for its tool result in the
// thread's inbox. It answers the result's text and, when the result names
// one, the screenshot.
func (d *desktopTool) call(ctx context.Context, args map[string]any, wait time.Duration) (string, []byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	id := "call-" + uuid.NewString()
	invocation := map[string]any{"operation": "gregale_desktop", "id": id, "call_id": id, "group_id": desktopThread,
		"callback_url": d.callback, "arguments": args}
	if _, err := d.http(ctx, http.MethodPost, "/v1/agent-tools/invoke", invocation, http.StatusOK); err != nil {
		return "", nil, err
	}
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		history, err := d.store.ReadManagedRealtimeChannelHistory(ctx, d.endpoint, api.AgentInboxChannel, d.after, 100)
		if err != nil {
			return "", nil, fmt.Errorf("read inbox: %w", err)
		}
		for _, msg := range history.Messages {
			d.after = max(d.after, msg.Sequence)
			data, err := d.inboxData(ctx, msg.Data, msg.Metadata)
			if err != nil {
				return "", nil, err
			}
			var result struct {
				ID   string `json:"id"`
				Text string `json:"text"`
			}
			if json.Unmarshal(data, &result) != nil || result.ID != id {
				continue
			}
			var shot struct {
				ScreenshotURL string `json:"screenshot_url"`
			}
			if json.Unmarshal([]byte(result.Text), &shot) != nil || shot.ScreenshotURL == "" {
				return result.Text, nil, nil
			}
			_, path, ok := strings.Cut(strings.TrimPrefix(shot.ScreenshotURL, "https://"), "/")
			if !ok {
				return result.Text, nil, fmt.Errorf("screenshot url %q", shot.ScreenshotURL)
			}
			image, err := d.http(ctx, http.MethodGet, "/"+path, nil, http.StatusOK)
			return result.Text, image, err
		}
		time.Sleep(150 * time.Millisecond)
	}
	return "", nil, fmt.Errorf("no tool result for %s within %s", id, wait)
}

// inboxData answers a history message's body. Tool replies are kept out of
// history: it holds a reference the owning account resolves through apid.
func (d *desktopTool) inboxData(ctx context.Context, data []byte, metadata map[string]string) ([]byte, error) {
	var ref struct {
		ID string `json:"gregale_inbox_payload"`
	}
	if json.Unmarshal(data, &ref) != nil || ref.ID == "" {
		return data, nil
	}
	body, err := d.http(ctx, http.MethodPost, "/v1/agent-tools/inbox/resolve", map[string]string{"gregale_inbox_payload": ref.ID,
		"endpoint_id": d.endpoint, "thread_id": metadata["thread_id"], "message_id": metadata["message_id"], "kind": metadata["kind"]}, http.StatusOK)
	if err != nil {
		return nil, fmt.Errorf("resolve inbox message: %w", err)
	}
	return body, nil
}

func (d *desktopTool) http(ctx context.Context, method, path string, body any, status int) ([]byte, error) {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, d.h.APIDURL+path, reader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+d.token)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = res.Body.Close() }()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != status {
		return nil, fmt.Errorf("%s %s: HTTP %d %s", method, path, res.StatusCode, data)
	}
	return data, nil
}

// execResult is a command's end in the session's VM.
type execResult struct {
	ExitCode int    `json:"exit_code"`
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
}

// exec runs argv in session's VM over vmmd's SandboxCall, as the data plane
// does: task setup and checks, outside the agent's path.
func (d *desktopTool) exec(ctx context.Context, session string, argv []string, root, background bool, timeout time.Duration) (execResult, error) {
	sb, err := d.agents.Sandbox(ctx, d.account, session)
	if err != nil {
		return execResult{}, err
	}
	if sb.InstanceID == "" {
		return execResult{}, fmt.Errorf("session %s has no instance yet (state %s)", session, sb.State)
	}
	conn, err := grpc.NewClient("unix://"+d.h.VMMDSock, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return execResult{}, err
	}
	defer func() { _ = conn.Close() }()
	ctx, cancel := context.WithTimeout(ctx, timeout+30*time.Second)
	defer cancel()
	stream, err := vmmdpb.NewVmmdClient(conn).SandboxCall(ctx)
	if err != nil {
		return execResult{}, err
	}
	runAs := sandboxproto.RunAsUser
	if root {
		runAs = sandboxproto.RunAsRoot
	}
	req, err := json.Marshal(sandboxproto.Request{Op: "exec", Argv: argv, RunAs: runAs, Background: background, TimeoutMillis: timeout.Milliseconds(), MaxOutputBytes: 1 << 20})
	if err != nil {
		return execResult{}, err
	}
	start := &vmmdpb.SandboxCallStart{Instance: sb.InstanceID, SandboxId: session, Request: req}
	if err := stream.Send(&vmmdpb.SandboxCallRequest{Message: &vmmdpb.SandboxCallRequest_Start{Start: start}}); err != nil {
		return execResult{}, err
	}
	_ = stream.CloseSend()
	var out execResult
	var stdout, stderr strings.Builder
	for {
		ev, err := stream.Recv()
		if err != nil {
			return out, fmt.Errorf("sandbox call: %w", err)
		}
		f := ev.GetFrame()
		switch f.GetType() {
		case sandboxproto.FrameStdout:
			stdout.Write(f.GetBody())
		case sandboxproto.FrameStderr:
			stderr.Write(f.GetBody())
		case sandboxproto.FrameResult:
			var r sandboxproto.ExecResult
			if err := json.Unmarshal(f.GetBody(), &r); err != nil {
				return out, err
			}
			return execResult{ExitCode: r.ExitCode, Stdout: stdout.String(), Stderr: stderr.String()}, nil
		case sandboxproto.FrameError:
			return out, fmt.Errorf("sandbox call error: %s", f.GetBody())
		}
	}
}

// stageSandboxDrives puts the kernel, runtime's base with its scan sidecar and the platform sandbox layer where vmmd reads them, under a
// storage root of the test's own.
func stageSandboxDrives(t *testing.T, runtime, base string) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "storage")
	put := func(key string, from string, data []byte) {
		path := filepath.Join(root, key)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if from != "" {
			// A reflink on XFS: the 2 GB drive costs no copy.
			if out, err := exec.Command("cp", "--reflink=auto", from, path).CombinedOutput(); err != nil {
				t.Fatalf("stage %s: %v %s", key, err, out)
			}
			return
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put(sched.KernelKey(os.Getenv("FAAS_TEST_FC_VERSION")), os.Getenv("FAAS_TEST_KERNEL"), nil)
	baseKey := storagekey.BaseForArch(runtime, "amd64")
	put(baseKey, base, nil)
	scan, _ := json.Marshal(map[string]any{"image": runtime + "-e2e", "findings": map[string]int{"CRITICAL": 0},
		"fix_available_findings": map[string]int{"CRITICAL": 0}})
	put(wire.ScanKeyForBaseKey(baseKey), "", scan)
	skel := filepath.Join(t.TempDir(), "sandbox-layer")
	marker := filepath.Join(skel, "upper", "etc", "faas", "sandbox.json")
	if err := os.MkdirAll(filepath.Dir(marker), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, []byte(`{"kind":"sandbox","version":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	layer := filepath.Join(t.TempDir(), "sandbox-layer.ext4")
	for _, args := range [][]string{{"truncate", "-s", "512M", layer},
		{"mkfs.ext4", "-q", "-O", "^has_journal", "-d", skel, "-L", "sandbox-layer", "-F", layer}} {
		if out, err := exec.Command(args[0], args[1:]...).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v %s", args[0], err, out)
		}
	}
	put(storagekey.SandboxLayerForArch("amd64"), layer, nil)
	return root
}

func TestMetalAgentDesktopTool(t *testing.T) {
	base := os.Getenv("FAAS_E2E_DESKTOP_BASE")
	if base == "" || os.Getenv("FAAS_TEST_KERNEL") == "" {
		t.Skip("set FAAS_E2E_DESKTOP_BASE (a desktop drive0 with this checkout's guest-init) and FAAS_TEST_KERNEL")
	}
	ctx := context.Background()
	root := stageSandboxDrives(t, storagekey.SandboxDesktopBaseRuntime, base)
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	env := append(ageKeyEnv(t), "FAAS_STORAGE_BACKEND=local", "FAAS_STORAGE_ROOT="+root, "FAAS_SESSION_KEY="+hex.EncodeToString(key),
		"FAAS_SCHEDD_AGENT_RUNS=1", "FAAS_SCHEDD_AGENT_RUN_NODES=default-local", "FAAS_VMMD_AGENT_RUNS=1",
		"FAAS_SCHEDD_SANDBOXES=1", "FAAS_SCHEDD_SANDBOX_BASES=desktop", "FAAS_SCHEDD_SANDBOX_BASE_NODES=default-local",
		"FAAS_AGENTD_SANDBOXES=1", "FAAS_SANDBOX_DESKTOP_BASE=1", "FAAS_SANDBOX_DESKTOP_RUNS=1", "FAAS_AGENTD_SANDBOX_DESKTOP_RUNS=1",
		"FAAS_SANDBOX_DESKTOP_RUN_FILES=1",
		// Runs read their screenshots from the artifact store, as on the control plane.
		"FAAS_AGENTD_SANDBOX_WORKSPACES=1",
		"FAAS_AGENTD_SANDBOX_DESKTOP_RUN_STEPS="+os.Getenv("FAAS_AGENTD_SANDBOX_DESKTOP_RUN_STEPS"),
		"FAAS_AGENTD_SANDBOX_DESKTOP_RUN_QUIET_WAITS="+os.Getenv("FAAS_AGENTD_SANDBOX_DESKTOP_RUN_STEPS"),
		"FAAS_AGENTD_SANDBOX_DESKTOP_RUN_WAIT_STEPS="+os.Getenv("FAAS_AGENTD_SANDBOX_DESKTOP_RUN_STEPS"), "FAAS_SANDBOX_WEB_NETWORK=1", "FAAS_SANDBOX_WEB_NODE_EGRESS=1")
	// FAAS_E2E_DESKTOP_WARM=1 measures the warm path: the first desktop
	// cold-boots, schedd captures its shape once it closes, and the second
	// open restores that capture.
	warm := os.Getenv("FAAS_E2E_DESKTOP_WARM") == "1"
	if warm {
		// vmmd writes captures under the store's snap/, which a fresh
		// local store lacks.
		if err := os.MkdirAll(filepath.Join(root, "snap"), 0o755); err != nil {
			t.Fatal(err)
		}
		env = append(env, "FAAS_SCHEDD_SANDBOX_SNAPSHOTS=1")
	}
	pool := pgtest.OpenMigrated(t)
	h := e2etest.Start(t, pool, e2etest.APID|e2etest.Schedd|e2etest.VMMD|e2etest.GatewaySynthStub|e2etest.Agentd, env...)
	defer func() {
		if t.Failed() {
			h.DumpLogs(t)
		}
	}()
	// A test host has far less free disk than the production floor keeps
	// for sandbox workspaces (sandbox_node_min_free_disk_gb, 20 GB); vmmd
	// applies the setting hot, and schedd retries a refused session.
	if _, err := state.NewPgStore(h.Pool).UpsertRuntimeConfig(ctx, state.RuntimeConfigUpdate{Key: runtimeconfig.KeySandboxNodeMinFreeDiskGB,
		Scope: state.RuntimeConfigScopeGlobal, DesiredValue: json.RawMessage("0"), ApplyMode: state.RuntimeConfigApplyHot,
		Reason: "desktop metal test on a small test host"}); err != nil {
		t.Fatalf("turn the sandbox disk floor off: %v", err)
	}
	d := newDesktopTool(t, ctx, h)

	// The scripted session: open, an editor, typing, the tree, an element
	// action, triple click, and the VM side channel the bridge's checks use.
	opened := time.Now()
	text, image, err := d.call(ctx, map[string]any{"action": "open", "resolution": "1280x800"}, 6*time.Minute)
	if err != nil || len(image) == 0 {
		t.Fatalf("open: %v %s", err, text)
	}
	var open struct {
		SessionID string `json:"session_id"`
		Error     string `json:"error"`
	}
	if err := json.Unmarshal([]byte(text), &open); err != nil || open.SessionID == "" {
		t.Fatalf("open answered %s", text)
	}
	t.Logf("desktop %s open with a %d-byte screenshot after %s", open.SessionID, len(image), time.Since(opened).Round(time.Millisecond))
	session := open.SessionID
	logStartTimeline(t, ctx, d, session)
	steps := []map[string]any{
		{"action": "launch", "app": "mousepad"},
		{"action": "type", "text": "first line\nsecond line"},
		// A triple click on the first line (the editor's text starts at
		// y 86, a line is about 17 px) selects all of it, so typing replaces
		// it; a double or single click would leave part of it.
		{"action": "triple_click", "x": 60, "y": 95},
		{"action": "type", "text": "REPLACED"},
		{"action": "tree"},
		{"action": "screenshot"},
	}
	var tree string
	for _, step := range steps {
		step["session_id"] = session
		began := time.Now()
		text, image, err := d.call(ctx, step, 2*time.Minute)
		if err != nil {
			t.Fatalf("%v: %v", step["action"], err)
		}
		var res struct {
			Output, Error string
		}
		_ = json.Unmarshal([]byte(text), &res)
		if res.Error != "" {
			t.Fatalf("%v: %s", step["action"], res.Error)
		}
		if step["action"] == "tree" {
			tree = res.Output
		}
		t.Logf("%-12v %6s screenshot %d bytes", step["action"], time.Since(began).Round(time.Millisecond), len(image))
	}
	if !strings.Contains(tree, "second line") || !strings.Contains(tree, "REPLACED") {
		t.Fatalf("the tree does not show the typed text:\n%s", tree)
	}
	if strings.Contains(tree, "first") || strings.Contains(tree, "REPLACED line") {
		t.Fatalf("triple_click did not select the whole first line:\n%s", tree)
	}
	got, err := d.exec(ctx, session, []string{"sh", "-c", "id -un; pgrep -c mousepad"}, false, false, 20*time.Second)
	if err != nil || got.ExitCode != 0 {
		t.Fatalf("exec in the VM: %v %+v", err, got)
	}
	t.Logf("VM side channel: %q", got.Stdout)
	logActionPhases(t, ctx, d, session)

	if text, _, err := d.call(ctx, map[string]any{"action": "close", "session_id": session}, time.Minute); err != nil || !strings.Contains(text, `"closed":true`) {
		t.Fatalf("close: %v %s", err, text)
	}
	runScriptedDesktopRun(t, ctx, d)
	runScriptedOpenAIDesktopRun(t, ctx, d)
	runOneCallDesktopRun(t, ctx, d)
	if addr := os.Getenv("FAAS_E2E_DESKTOP_BRIDGE"); addr != "" {
		serveDesktopBridge(t, ctx, d, addr)
		return
	}
	if warm {
		waitWarmCapture(t, root, 5*time.Minute)
	}
	// The node runs the next session from the same cached drives.
	opened = time.Now()
	text, _, err = d.call(ctx, map[string]any{"action": "open", "resolution": "1280x800"}, 6*time.Minute)
	open.SessionID = ""
	if err != nil || json.Unmarshal([]byte(text), &open) != nil || open.SessionID == "" {
		t.Fatalf("open a second desktop after the first closed: %v %s", err, text)
	}
	t.Logf("second desktop %s open after %s", open.SessionID, time.Since(opened).Round(time.Millisecond))
	logStartTimeline(t, ctx, d, open.SessionID)
	if text, _, err := d.call(ctx, map[string]any{"action": "close", "session_id": open.SessionID}, time.Minute); err != nil || !strings.Contains(text, `"closed":true`) {
		t.Fatalf("close the second desktop: %v %s", err, text)
	}
}

// logStartTimeline logs the guest's desktop start steps (gregale-desktop's
// timeline: seconds on the guest's monotonic clock, shown from the first).
func logStartTimeline(t *testing.T, ctx context.Context, d *desktopTool, session string) {
	t.Helper()
	got, err := d.exec(ctx, session, []string{"cat", "/tmp/gregale-desktop/timeline"}, false, false, 20*time.Second)
	if err != nil || got.ExitCode != 0 {
		t.Logf("start timeline: %v %+v", err, got)
		return
	}
	t.Logf("start timeline:%s", formatTimeline(got.Stdout))
	// Each process's CPU time so far and start, in ms since boot: what
	// competes for the guest's vCPUs at start.
	got, err = d.exec(ctx, session, []string{"sh", "-c", "cat /proc/[0-9]*/stat 2>/dev/null"}, false, false, 20*time.Second)
	if err == nil {
		t.Logf("start processes:\n%s", formatProcStats(got.Stdout))
	}
}

// formatTimeline shows gregale-desktop's timeline lines (event, monotonic
// seconds) as ms from the first line that parses.
func formatTimeline(raw string) string {
	var b strings.Builder
	var first float64
	found := false
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		event, at, _ := strings.Cut(line, " ")
		sec, err := strconv.ParseFloat(at, 64)
		if err != nil || event == "" {
			continue
		}
		if !found {
			first, found = sec, true
		}
		fmt.Fprintf(&b, " %s=%.0fms", event, (sec-first)*1000)
	}
	return b.String()
}

// formatProcStats lists /proc/PID/stat lines with more than 20 ms of CPU
// by start: name, CPU (utime+stime) and start, in ms (USER_HZ is 100). The
// name sits between the first "(" and the last ")", and may hold spaces,
// so the fields are counted after the last ")".
func formatProcStats(raw string) string {
	type proc struct {
		name       string
		cpu, start int
	}
	var procs []proc
	for _, line := range strings.Split(raw, "\n") {
		open, end := strings.IndexByte(line, '('), strings.LastIndexByte(line, ')')
		if open < 0 || end < open {
			continue
		}
		// After ")": state is field 3, utime 14, stime 15, starttime 22.
		f := strings.Fields(line[end+1:])
		if len(f) < 20 {
			continue
		}
		utime, err1 := strconv.Atoi(f[11])
		stime, err2 := strconv.Atoi(f[12])
		start, err3 := strconv.Atoi(f[19])
		if err1 != nil || err2 != nil || err3 != nil || utime+stime <= 2 {
			continue
		}
		procs = append(procs, proc{line[open+1 : end], (utime + stime) * 10, start * 10})
	}
	sort.Slice(procs, func(i, j int) bool { return procs[i].start < procs[j].start })
	var b strings.Builder
	for _, p := range procs {
		fmt.Fprintf(&b, "  %s cpu=%dms at=%dms\n", p.name, p.cpu, p.start)
	}
	return b.String()
}

// waitWarmCapture waits for schedd's capture of the desktop shape to land
// in local storage, then a moment more for schedd to record it.
func waitWarmCapture(t *testing.T, root string, within time.Duration) {
	t.Helper()
	started := time.Now()
	for time.Since(started) < within {
		mems, _ := filepath.Glob(filepath.Join(root, "snap", "sandbox-preset", "captures", "*", "v2", "mem"))
		if len(mems) > 0 {
			time.Sleep(5 * time.Second)
			t.Logf("warm desktop captured after %s", time.Since(started).Round(time.Second))
			return
		}
		time.Sleep(2 * time.Second)
	}
	t.Fatalf("no warm desktop capture under %s within %s", root, within)
}

// ageKeyEnv gives the daemons host and fleet age keys, as production
// hosts have: apid unseals realtime credentials and egress proxies with them.
func ageKeyEnv(t *testing.T) []string {
	t.Helper()
	dir := t.TempDir()
	var env []string
	for _, name := range []string{"HOST", "FLEET"} {
		identity, err := agekey.GenerateClassicIdentity()
		if err != nil {
			t.Fatal(err)
		}
		private := filepath.Join(dir, strings.ToLower(name)+".age")
		if err := os.WriteFile(private, []byte(identity.String()), 0o400); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(private+".pub", []byte(identity.Recipient().String()), 0o444); err != nil {
			t.Fatal(err)
		}
		env = append(env, "FAAS_"+name+"_AGE_IDENTITY_PATH="+private, "FAAS_"+name+"_AGE_RECIPIENT_PATH="+private+".pub")
		if name == "HOST" {
			env = append(env, "FAAS_HOST_KEY_PATH="+private)
		}
	}
	return env
}

func newDesktopTool(t *testing.T, ctx context.Context, h *e2etest.Harness) *desktopTool {
	t.Helper()
	token := h.SeedAccount(ctx, api.PlanPro, "agents")
	store := state.NewPgStore(h.Pool)
	acct, err := store.AccountByEmail(ctx, "e2e+pro+agents@test.example")
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "desktop-agent-" + uuid.NewString()[:8]})
	if err != nil {
		t.Fatal(err)
	}
	endpoint, err := store.CreateManagedRealtimeEndpointIfUnderQuota(ctx, state.ManagedRealtimeEndpoint{ID: uuid.NewString(), AccountID: acct.ID,
		AppID: app.ID, CallbackURL: "https://example.test/agent", ConnectPath: "/connect", MessagePath: "/message", DisconnectPath: "/disconnect",
		CallbackAuthTokenSealed: []byte("sealed"), AuthTokenSealed: []byte("sealed"), Enabled: true}, 10, 50)
	if err != nil {
		t.Fatal(err)
	}
	d := &desktopTool{t: t, h: h, store: store, agents: agentstore.New(h.Pool), token: token, account: acct.ID, endpoint: endpoint.ID}
	raw, err := d.http(ctx, http.MethodPost, "/v1/agent-callbacks", api.CreateAgentCallbackRequest{EndpointID: endpoint.ID, ThreadID: desktopThread,
		Kinds: []string{api.AgentCallbackKindToolResult}}, http.StatusCreated)
	if err != nil {
		t.Fatal(err)
	}
	var callback struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(raw, &callback); err != nil || callback.URL == "" {
		t.Fatalf("callback: %s %v", raw, err)
	}
	d.callback = callback.URL
	return d
}

// logActionPhases logs where each of the session's actions spent its time:
// waiting for agentd to hand it to the VM (pickup), running in schedd, vmmd
// and the guest (run), and waiting for apid to post its result (deliver).
func logActionPhases(t *testing.T, ctx context.Context, d *desktopTool, session string) {
	t.Helper()
	rows, err := d.h.Pool.Query(ctx, `SELECT seq, kind,
		extract(epoch FROM started_at - created_at) * 1000,
		extract(epoch FROM finished_at - started_at) * 1000,
		extract(epoch FROM delivered_at - finished_at) * 1000
		FROM sandbox_actions WHERE session_id = $1::uuid AND delivered_at IS NOT NULL ORDER BY seq`, session)
	if err != nil {
		t.Fatalf("action phases: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var seq int
		var kind string
		var pickup, run, deliver float64
		if err := rows.Scan(&seq, &kind, &pickup, &run, &deliver); err != nil {
			t.Fatalf("action phases: %v", err)
		}
		t.Logf("phases %2d %-22s pickup %5.0f ms  run %5.0f ms  deliver %5.0f ms", seq, kind, pickup, run, deliver)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("action phases: %v", err)
	}
}

// serveDesktopBridge serves gregale_desktop to an agent outside the host
// until it posts /done or FAAS_E2E_DESKTOP_BRIDGE_TIMEOUT passes.
func serveDesktopBridge(t *testing.T, ctx context.Context, d *desktopTool, addr string) {
	t.Helper()
	limit := 3 * time.Hour
	if v := os.Getenv("FAAS_E2E_DESKTOP_BRIDGE_TIMEOUT"); v != "" {
		if parsed, err := time.ParseDuration(v); err == nil {
			limit = parsed
		}
	}
	done := make(chan struct{})
	var once sync.Once
	mux := http.NewServeMux()
	writeJSON := func(w http.ResponseWriter, v any, err error) {
		w.Header().Set("Content-Type", "application/json")
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		_ = json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("GET /tool", func(w http.ResponseWriter, r *http.Request) {
		raw, err := d.http(r.Context(), http.MethodGet, "/v1/agent-tools/.well-known/rap-toolset", nil, http.StatusOK)
		if err != nil {
			writeJSON(w, nil, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(raw)
	})
	mux.HandleFunc("POST /call", func(w http.ResponseWriter, r *http.Request) {
		var args map[string]any
		if err := json.NewDecoder(r.Body).Decode(&args); err != nil {
			writeJSON(w, nil, err)
			return
		}
		began := time.Now()
		text, image, err := d.call(r.Context(), args, 6*time.Minute)
		t.Logf("bridge call %v %s err=%v", args["action"], time.Since(began).Round(time.Millisecond), err)
		writeJSON(w, map[string]any{"text": text, "image_base64": base64.StdEncoding.EncodeToString(image),
			"ms": time.Since(began).Milliseconds()}, err)
	})
	mux.HandleFunc("POST /exec", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			SessionID string   `json:"session_id"`
			Argv      []string `json:"argv"`
			Root      bool     `json:"root"`
			// Background starts the command and answers at once: a task's
			// server.
			Background bool `json:"background"`
			TimeoutS   int  `json:"timeout_s"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, nil, err)
			return
		}
		timeout := time.Duration(max(req.TimeoutS, 30)) * time.Second
		res, err := d.exec(r.Context(), req.SessionID, req.Argv, req.Root, req.Background, timeout)
		writeJSON(w, res, err)
	})
	addDesktopRunRoutes(t, mux, d, writeJSON)
	mux.HandleFunc("POST /done", func(w http.ResponseWriter, _ *http.Request) {
		once.Do(func() { close(done) })
		writeJSON(w, map[string]bool{"done": true}, nil)
	})
	// No authentication and a root /exec: reachable only from the host.
	if host, _, err := net.SplitHostPort(addr); err != nil || !net.ParseIP(host).IsLoopback() {
		t.Fatalf("FAAS_E2E_DESKTOP_BRIDGE=%q: the bridge listens on a loopback address only (127.0.0.1:port), reached over an ssh tunnel", addr)
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatalf("bridge listen: %v", err)
	}
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	t.Logf("gregale_desktop bridge on %s for up to %s", ln.Addr(), limit)
	select {
	case <-done:
	case <-time.After(limit):
		t.Logf("bridge: %s passed without /done", limit)
	}
	_ = srv.Shutdown(context.WithoutCancel(ctx))
	if errors.Is(ctx.Err(), context.Canceled) {
		t.Log("bridge: context canceled")
	}
}
