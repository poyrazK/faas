package journeys

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Ways into a running session besides exec (ADR-20261027090013 amendment
// "file links" and item 17, ADR-20261122132055 amendment "implicit
// resume"): a file link anyone can use without a token, a local port
// forwarded by the CLI, a public TCP port, and a data-plane call that
// resumes a paused session.

// keepingMainAlive runs check while calling the journey's main session every
// two minutes, so a long check on another session does not leave it idle
// past SandboxIdleExpirySec before close_session.
func (j *sandboxJourney) keepingMainAlive(check func(*testing.T)) func(*testing.T) {
	return func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		stopped := make(chan struct{})
		go func() {
			defer close(stopped)
			tick := time.NewTicker(2 * time.Minute)
			defer tick.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-tick.C:
					if err := j.ping(ctx); err != nil && ctx.Err() == nil {
						t.Logf("warning: keeping the main session alive: %v", err)
					}
				}
			}
		}()
		// The ping is cancelled, so stopping never waits on a hung request.
		defer func() { cancel(); <-stopped }()
		check(t)
	}
}

// ping reads the main session for a token valid now (one read at
// session_ready expires after SandboxTokenTTLSec) and runs `true` with it.
// The token is kept in j.token for close_session.
func (j *sandboxJourney) ping(ctx context.Context) error {
	read := j.request(ctx, http.MethodGet, j.tg.api+"/v1/sandboxes/"+j.id, j.key, nil)
	if read.err != nil || read.status != http.StatusOK {
		return fmt.Errorf("read the session: %s", j.tg.redact(read.String()))
	}
	var v sandboxView
	if err := json.Unmarshal(read.body, &v); err != nil || v.Token == "" {
		return fmt.Errorf("the session view has no token (state %q)", v.State)
	}
	j.tg.addSensitive(v.Token)
	j.token = v.Token
	run := j.request(ctx, http.MethodPost, j.tg.api+"/v1/sandboxes/"+j.id+"/exec", v.Token, []byte(`{"cmd":["true"]}`))
	if run.err != nil || run.status != http.StatusOK {
		return fmt.Errorf("exec: %s", j.tg.redact(run.String()))
	}
	return nil
}

// request sends one request with a bearer credential and a JSON body.
func (j *sandboxJourney) request(ctx context.Context, method, u, bearer string, body []byte) httpResult {
	req, err := http.NewRequestWithContext(ctx, method, u, bytes.NewReader(body))
	if err != nil {
		return httpResult{err: err}
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	req.Header.Set("User-Agent", "gregale-e2e-journeys")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return httpResult{err: err}
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return httpResult{status: resp.StatusCode, header: resp.Header, body: b, err: err}
}

// refreshToken reads the main session for a token valid now: the one read
// at session_ready lasts SandboxTokenTTLSec, which a slow run outlasts.
func (j *sandboxJourney) refreshToken(t *testing.T) {
	t.Helper()
	v := j.view(t, j.id)
	if v.Token == "" {
		t.Fatalf("the main session (state %s) has no token", v.State)
	}
	j.token = v.Token
}

// sandboxEchoPort is the guest port the TCP checks echo on.
const sandboxEchoPort = 7000

// fileLinks: a read link downloads a workspace file and a write link
// uploads one, each with no credential but the link itself.
func (j *sandboxJourney) fileLinks(t *testing.T) {
	j.refreshToken(t)
	j.mustRun(t, "", "printf link-ok > /workspace/link.txt")
	read := j.fileLink(t, "link.txt", "read")
	status, body := j.linkRequest(t, http.MethodGet, read, nil)
	if status == http.StatusNotFound && problemCode([]byte(body)) == "" {
		// Units release independently: apid signs links before the gateway
		// serves them (a bare 404 is the mux's, not a refused link).
		t.Skipf("this installation's gateway does not serve file links yet: %s", tail(body, 200))
	}
	if status != http.StatusOK || body != "link-ok" {
		t.Errorf("read link = %d %q, want 200 link-ok", status, tail(body, 200))
	}
	write := j.fileLink(t, "uploaded.txt", "write")
	if status, body := j.linkRequest(t, http.MethodPut, write, []byte("uploaded-ok")); status/100 != 2 {
		t.Fatalf("write link = %d %s", status, tail(body, 300))
	}
	if got := j.mustRun(t, "", "cat /workspace/uploaded.txt"); got != "uploaded-ok" {
		t.Errorf("after the write link /workspace/uploaded.txt holds %q, want uploaded-ok", got)
	}
	// A read link is for its own file only: the path in the query is ignored.
	if status, body := j.linkRequest(t, http.MethodGet, read+"&path=uploaded.txt", nil); status != http.StatusOK || body != "link-ok" {
		t.Errorf("read link with another path = %d %q, want its own file", status, tail(body, 200))
	}
}

// fileLink creates a link and answers its absolute URL.
func (j *sandboxJourney) fileLink(t *testing.T, path, op string) string {
	t.Helper()
	res := j.tg.apiCall(http.MethodPost, "/v1/sandboxes/"+j.id+"/file-links", map[string]any{"path": path, "op": op}, j.key)
	if res.err == nil && res.status == http.StatusNotFound && problemCode(res.body) == "" {
		t.Skip("file links are not deployed on this installation")
	}
	if res.err != nil || res.status/100 != 2 {
		t.Fatalf("create %s link: %s", op, j.tg.redact(res.String()))
	}
	var link struct {
		URL string `json:"url"`
	}
	err := json.Unmarshal(res.body, &link)
	if link.URL != "" {
		// The link is a credential: registered before anything is logged.
		j.tg.addSensitive(link.URL)
	}
	if err != nil || link.URL == "" {
		t.Fatalf("create %s link answered %s", op, j.tg.redact(tail(string(res.body), 300)))
	}
	u := link.URL
	if strings.HasPrefix(u, "/") {
		u = strings.TrimRight(j.tg.api, "/") + u
	}
	j.tg.addSensitive(u)
	return u
}

// linkRequest sends a file-link request with no Authorization header.
func (j *sandboxJourney) linkRequest(t *testing.T, method, u string, body []byte) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, u, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("User-Agent", "gregale-e2e-journeys")
	resp, err := httpClient.Do(req)
	if err != nil {
		t.Fatalf("%s file link: %v", method, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	return resp.StatusCode, string(b)
}

// startEcho runs a TCP echo server on sandboxEchoPort in a session and
// waits until it listens.
func (j *sandboxJourney) startEcho(t *testing.T, id, token string) {
	t.Helper()
	res := j.data(http.MethodPost, id, token, "/exec", nil, map[string]any{
		"cmd":        []string{"node", "-e", `require("net").createServer(s=>s.pipe(s)).listen(` + strconv.Itoa(sandboxEchoPort) + `)`},
		"background": true,
	})
	if res.err != nil || res.status/100 != 2 {
		t.Fatalf("start an echo server in the guest: %s", j.tg.redact(res.String()))
	}
	j.mustRunIn(t, id, token, `for i in $(seq 50); do node -e 'require("net").connect(`+strconv.Itoa(sandboxEchoPort)+`).on("connect",()=>process.exit(0)).on("error",()=>process.exit(1))' && exit 0; sleep 0.2; done; exit 1`)
}

// echoes dials addr and reports whether a line sent comes back.
func echoes(addr string) error {
	conn, err := net.DialTimeout("tcp", addr, 10*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
	if _, err := conn.Write([]byte("echo-ok\n")); err != nil {
		return err
	}
	got := make([]byte, len("echo-ok\n"))
	if _, err := io.ReadFull(conn, got); err != nil {
		return err
	}
	if string(got) != "echo-ok\n" {
		return fmt.Errorf("echo answered %q", got)
	}
	return nil
}

// waitEcho retries echoes until it succeeds or wait passes.
func waitEcho(addr string, wait time.Duration) error {
	deadline := time.Now().Add(wait)
	for {
		err := echoes(addr)
		if err == nil || time.Now().After(deadline) {
			return err
		}
		time.Sleep(time.Second)
	}
}

// portForward: `gregale sandbox session port-forward` serves a local port
// whose connections reach the session's port through the data plane.
func (j *sandboxJourney) portForward(t *testing.T) {
	j.refreshToken(t)
	j.startEcho(t, j.id, j.token)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// No --local-port: the CLI binds the session's port, or any free one
	// when that is taken, and says which; nothing can take it in between.
	cmd := exec.CommandContext(ctx, j.tg.cli, "--non-interactive", "--json=false", "sandbox", "session", "port-forward", j.id,
		strconv.Itoa(sandboxEchoPort))
	cmd.Env, cmd.Dir = j.tg.cliEnv(j.tg.token), j.tg.home
	// Ctrl-C stops the CLI; one that ignores it is killed 10 s later.
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = 10 * time.Second
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start port-forward: %v", err)
	}
	local := make(chan string, 1)
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		defer close(local)
		scan := bufio.NewScanner(stdout)
		for scan.Scan() {
			if m := forwardingLine.FindStringSubmatch(scan.Text()); m != nil {
				local <- m[1]
				break
			}
		}
		_, _ = io.Copy(io.Discard, stdout)
	}()
	var addr string
	select {
	case addr = <-local:
	case <-time.After(time.Minute):
	}
	echoErr := errors.New("the CLI never said where it listens")
	if addr != "" {
		echoErr = waitEcho(addr, time.Minute)
	}
	// Stop the CLI, and read all it wrote, before Wait closes the pipe.
	cancel()
	<-drained
	_ = cmd.Wait()
	said := stderr.String()
	// Only a CLI without the command skips: its own usage (a bad port or
	// flag) names port-forward and is a failure.
	missing := strings.Contains(said, "nknown command") || strings.Contains(said, `subcommand "port-forward"`) ||
		(strings.Contains(said, "usage:") && !strings.Contains(said, "port-forward"))
	if addr == "" && missing {
		t.Skipf("this gregale CLI has no sandbox session port-forward: %s", tail(said, 300))
	}
	if echoErr != nil {
		t.Fatalf("echo through port-forward: %v; CLI said: %s", echoErr, j.tg.redact(tail(said, 500)))
	}
}

// ssh: `gregale sandbox session ssh` runs a command as app with the real ssh,
// through the session's TCP tunnel, sees the workspace, and answers the
// command's exit code (ADR-20261230150000).
func (j *sandboxJourney) ssh(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("no ssh on this computer")
	}
	run := func(command string) (string, string, int) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, j.tg.cli, "--non-interactive", "--json=false", "sandbox", "session", "ssh", j.id, "--", command)
		cmd.Env, cmd.Dir = j.tg.cliEnv(j.tg.token), j.tg.home
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		_ = cmd.Run()
		return stdout.String(), stderr.String(), cmd.ProcessState.ExitCode()
	}
	out, said, code := run("id -un && test \"$PWD\" = /workspace && test -w . && exit 7")
	switch {
	case strings.Contains(said, "nknown command") || strings.Contains(said, `subcommand "ssh"`):
		t.Skipf("this gregale CLI has no sandbox session ssh: %s", tail(said, 300))
	case strings.Contains(said, "has no SSH server"):
		t.Skip("the sandbox image predates openssh-server, and this session has no internet access to install it")
	case out != "app\n" || code != 7:
		t.Fatalf("ssh answered %q with exit %d; want app and 7: %s", out, code, j.tg.redact(tail(said, 500)))
	}
	if out, said, code := run("echo again"); out != "again\n" || code != 0 {
		t.Fatalf("second ssh answered %q with exit %d: %s", out, code, j.tg.redact(tail(said, 500)))
	}
	// A shell needs a terminal, which sshd cannot always give without root.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	home, err := j.tg.cliHome(j.tg.token)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, "ssh", "-F", filepath.Join(home, ".config", "gregale", "ssh", "config"), "-tt", j.id+".gregale", "test -t 0 && echo terminal")
	cmd.Env, cmd.Dir = j.tg.cliEnv(j.tg.token), j.tg.home
	if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "terminal") {
		t.Fatalf("ssh on a terminal: %v: %s", err, j.tg.redact(tail(string(out), 500)))
	}
}

// forwardingLine is port-forward's "Forwarding <addr> to port …" line.
var forwardingLine = regexp.MustCompile(`Forwarding (\S+) to port`)

// publicTCP: `tcp: true` gives an exposed port a public host:port anyone
// can connect to; exposing it again without tcp keeps that address, and
// removing the port closes it.
func (j *sandboxJourney) publicTCP(t *testing.T) {
	j.refreshToken(t)
	// The probe passes when portForward's server already listens.
	j.startEcho(t, j.id, j.token)
	addr, public := j.exposeTCP(t, t, j.id)
	if err := waitEcho(addr, time.Minute); err != nil {
		t.Fatalf("echo through the public TCP port %s: %v", addr, err)
	}
	// The SDKs' expose helpers send no tcp: the address must survive them.
	again := j.tg.apiCall(http.MethodPost, "/v1/sandboxes/"+j.id+"/ports", map[string]any{"port": sandboxEchoPort, "visibility": "private"}, j.key)
	j.registerPreviewToken(again.body)
	var view struct {
		TCPPublicPort int `json:"tcp_public_port"`
	}
	if again.err != nil || again.status/100 != 2 || json.Unmarshal(again.body, &view) != nil || view.TCPPublicPort != public {
		t.Errorf("exposed again without tcp: %s; want tcp_public_port %d kept", j.tg.redact(again.String()), public)
	}
	if res := j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+j.id+"/ports/"+strconv.Itoa(sandboxEchoPort), nil, j.key); res.err != nil || res.status/100 != 2 {
		t.Fatalf("remove the port: %s", j.tg.redact(res.String()))
	}
	// The edge drops the port within its route cache and listener refresh.
	// Three failures in a row, so one network blip does not pass it.
	deadline := time.Now().Add(time.Minute)
	for failures := 0; failures < 3; time.Sleep(2 * time.Second) {
		if echoes(addr) != nil {
			failures++
			continue
		}
		failures = 0
		if time.Now().After(deadline) {
			t.Fatalf("the public TCP port %s still reaches the session a minute after the port was removed", addr)
		}
	}
}

// exposeTCP exposes sandboxEchoPort with a public TCP port and answers its
// address and number, skipping where the installation or plan has none.
//
// The port is released when release ends (t, or an enclosing test that
// holds it longer).
func (j *sandboxJourney) exposeTCP(t, release *testing.T, id string) (string, int) {
	t.Helper()
	res := j.tg.apiCall(http.MethodPost, "/v1/sandboxes/"+id+"/ports", map[string]any{"port": sandboxEchoPort, "tcp": true}, j.key)
	switch code := problemCode(res.body); {
	case res.err != nil:
		t.Fatalf("expose a public TCP port: %v", res.err)
	case res.status/100 == 2:
		// A private port's answer carries its preview token.
		j.registerPreviewToken(res.body)
	case code == "sandbox_unsupported":
		t.Skipf("public TCP ports are off on this installation: %s", tail(string(res.body), 300))
	case code == "sandbox_previews_off":
		t.Skip("exposed ports are off on this installation (FAAS_SANDBOX_PREVIEW_DOMAIN unset)")
	case code == "agent_limit" && strings.Contains(string(res.body), "SandboxTCPPublicPortsMax"):
		j.skipLimitHeld(t, res.body, "public TCP ports", j.holdsTCPPort)
	case res.status == http.StatusBadRequest && strings.Contains(string(res.body), "unknown field") && strings.Contains(string(res.body), "tcp"):
		// An apid from before public TCP ports refuses the unknown field.
		t.Skipf("this installation's apid has no public TCP ports: %s", tail(string(res.body), 300))
	case res.status/100 != 2:
		t.Fatalf("expose a public TCP port: %s", j.tg.redact(res.String()))
	}
	// The port is held from here, however the answer reads.
	j.releasePortOnCleanup(release, id)
	var v struct {
		TCPPublicPort int    `json:"tcp_public_port"`
		TCPAddress    string `json:"tcp_address"`
	}
	err := json.Unmarshal(res.body, &v)
	if err == nil && v.TCPAddress == "" && v.TCPPublicPort == 0 {
		// An apid from before public TCP ports ignores the field.
		t.Skip("this installation's apid exposed the port without a public TCP port (no tcp_address): it predates them")
	}
	if err != nil || v.TCPAddress == "" || v.TCPPublicPort < 50000 || v.TCPPublicPort > 59999 {
		t.Fatalf("expose a public TCP port answered %s", j.tg.redact(tail(string(res.body), 300)))
	}
	return v.TCPAddress, v.TCPPublicPort
}

// resumeRetryable reports an answer a client retries while a session
// resumes: a dropped connection, 503, 504, or 409 sandbox_not_ready.
func resumeRetryable(res httpResult) bool {
	switch {
	case res.err != nil:
		return true
	case res.status == http.StatusServiceUnavailable, res.status == http.StatusGatewayTimeout:
		return true
	case res.status == http.StatusConflict:
		return problemCode(res.body) == "sandbox_not_ready"
	}
	return false
}

// registerPreviewToken marks a port answer's preview token as a secret, so
// no failure message logs it.
func (j *sandboxJourney) registerPreviewToken(body []byte) {
	var p struct {
		PreviewToken string `json:"preview_token"`
	}
	if json.Unmarshal(body, &p) == nil && p.PreviewToken != "" {
		j.tg.addSensitive(p.PreviewToken)
	}
}

// releasePortOnCleanup removes sandboxEchoPort, and with it the public TCP
// port it holds against SandboxTCPPublicPortsMax, when t ends.
func (j *sandboxJourney) releasePortOnCleanup(t *testing.T, id string) {
	t.Cleanup(func() {
		j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+id+"/ports/"+strconv.Itoa(sandboxEchoPort), nil, j.key)
	})
}

// problemLimit is a limit problem's limit, or -1 without one.
func problemLimit(body []byte) int64 {
	var p struct {
		Limit *int64 `json:"limit"`
	}
	if json.Unmarshal(body, &p) != nil || p.Limit == nil {
		return -1
	}
	return *p.Limit
}

// implicitResume: a data-plane call with the token a session had before it
// paused resumes it and runs, answering a fresh token for the new VM; a
// public TCP port refuses connections while the session is paused (it does
// not resume it) and reaches the session again after. It runs on its own
// persistent session, skipping where those are off.
func (j *sandboxJourney) implicitResume(t *testing.T) {
	// The persistent check's session counts against SandboxPersistentMax
	// until its close completes.
	j.waitOwnPersistentEnded(t)
	id := j.createPersistent(t)
	token := j.waitReady(t, id)
	j.mustRunIn(t, id, token, "echo kept > /workspace/kept.txt")
	j.startEcho(t, id, token)
	addr := ""
	outer := t
	t.Run("public_tcp_before_pause", func(t *testing.T) {
		// Held for the pause and resume, so released when the check ends.
		exposed, _ := j.exposeTCP(t, outer, id)
		if err := waitEcho(exposed, time.Minute); err != nil {
			t.Fatalf("echo through %s before the pause: %v", exposed, err)
		}
		// Checked while paused and after the resume only once it worked.
		addr = exposed
	})
	// The token from before the pause, read just before it so its 15
	// minutes cover a slow pause and resume; a fresh token from the resume
	// expires no later than it.
	if v := j.persistentView(t, id); v.Token != "" {
		token = v.Token
	}
	if res := j.tg.apiCall(http.MethodPost, "/v1/sandboxes/"+id+"/pause", map[string]any{}, j.key); res.err != nil || res.status/100 != 2 {
		t.Fatalf("pause: %s", j.tg.redact(res.String()))
	}
	j.waitState(t, id, "paused", sandboxPauseWait, "pausing", "ready", "frozen")
	if addr != "" {
		for try := 0; try < 3; try++ {
			if err := echoes(addr); err == nil {
				t.Errorf("the public TCP port %s reached a paused session (dial %d)", addr, try+1)
				break
			}
			time.Sleep(2 * time.Second)
		}
		// A resume the connection started would show within seconds.
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(time.Second) {
			if v := j.persistentView(t, id); v.State != "paused" || v.ResumeRequestedAt != "" {
				t.Errorf("a public TCP connection resumed a paused session (state %s, resume requested %q)", v.State, v.ResumeRequestedAt)
				break
			}
		}
	}

	start := time.Now()
	call := func() httpResult {
		return j.data(http.MethodPost, id, token, "/exec", nil, map[string]any{"cmd": []string{"cat", "/workspace/kept.txt"}, "timeout_ms": 60000})
	}
	res := call()
	for attempt := 0; resumeRetryable(res) && attempt < 6; attempt++ {
		// A resume longer than the gateway's wait answers 503 with
		// Retry-After (or a proxy gives up first); the clients call
		// again, so does the journey.
		time.Sleep(5 * time.Second)
		res = call()
	}
	if res.err != nil || res.status != http.StatusOK {
		t.Fatalf("a call to the paused session with its old token: %s", j.tg.redact(res.String()))
	}
	t.Logf("a call resumed the paused session in %s", time.Since(start).Round(time.Millisecond))
	fresh := res.header.Get("X-Gregale-Sandbox-Token")
	if fresh == "" {
		t.Errorf("the resuming call answered no fresh token (X-Gregale-Sandbox-Token)")
	} else {
		j.tg.addSensitive(fresh)
		// The fresh token reaches the resumed VM directly: no resume, no
		// newer token.
		next := j.data(http.MethodPost, id, fresh, "/exec", nil, map[string]any{"cmd": []string{"true"}})
		if next.err != nil || next.status != http.StatusOK || next.header.Get("X-Gregale-Sandbox-Token") != "" {
			t.Errorf("a call with the fresh token: %s", j.tg.redact(next.String()))
		}
	}
	var out sandboxExec
	if err := json.Unmarshal(res.body, &out); err != nil || strings.TrimSpace(out.Stdout) != "kept" {
		t.Errorf("the resuming call answered %s, want kept", tail(string(res.body), 300))
	}
	if addr != "" {
		// The echo server was paused with the session's memory.
		if err := waitEcho(addr, time.Minute); err != nil {
			t.Errorf("the public TCP port %s after the resume: %v", addr, err)
		}
	}
	j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+id, nil, j.key)
}
