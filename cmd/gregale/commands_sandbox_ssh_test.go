package main_test

// adr: 20261230150000 — `gregale sandbox session ssh` runs an sshd on the
// session's loopback, reaches it over the TCP tunnel, and takes its host key
// from the API.

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/signal"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestParseSandboxSSH(t *testing.T) {
	id := sessionID
	for _, tc := range []struct {
		name string
		args []string
		want string // id|editor|folder|command, or "" for a refusal
	}{
		{"shell", []string{id}, id + "||/workspace|"},
		{"command", []string{id, "--", "git", "--version"}, id + "||/workspace|git --version"},
		{"editor", []string{id, "--editor", "code", "--folder", "/workspace/app"}, id + "|code|/workspace/app|"},
		{"proxy host", []string{"--proxy", strings.ToUpper(id) + ".gregale"}, id + "||/workspace|"},
		{"setup", []string{"--setup"}, "||/workspace|"},
		{"no id", nil, ""},
		{"not an id", []string{"-oProxyCommand=x"}, ""},
		{"proxy to elsewhere", []string{"--proxy", "example.com"}, ""},
		{"editor with a command", []string{id, "--editor", "code", "--", "ls"}, ""},
		{"unknown editor", []string{id, "--editor", "vi"}, ""},
		{"relative folder", []string{id, "--editor", "code", "--folder", "app"}, ""},
		{"setup with an id", []string{"--setup", id}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := main.ParseSandboxSSH(tc.args)
			if (err != nil) != (tc.want == "") || (err == nil && got != tc.want) {
				t.Fatalf("got %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func TestSandboxSSHStartsInWorkspace(t *testing.T) {
	host := sessionID + ".gregale"
	for _, tc := range []struct{ args, want []string }{
		{[]string{sessionID}, []string{"-F", "/c", "-t", host, `cd /workspace 2>/dev/null; exec "${SHELL:-/bin/sh}"`}},
		{[]string{sessionID, "--", "git", "status"}, []string{"-F", "/c", host, "cd /workspace 2>/dev/null; git status"}},
	} {
		got, err := main.SandboxSSHArgs("/c", "/bin/gregale", "", tc.args)
		if err != nil || !slices.Equal(got, tc.want) {
			t.Errorf("%q: got %q, %v", tc.args, got, err)
		}
	}
	got, err := main.SandboxSSHArgs("/c", "/bin/gregale", "work", []string{sessionID, "--", "ls"})
	if want := `ProxyCommand=/bin/sh -c 'p=$0; [ -x "$p" ] || p=gregale; exec "$p" "$@"' '/bin/gregale' --profile 'work' sandbox session ssh --proxy %h`; err != nil || !slices.Contains(got, want) {
		t.Errorf("--profile is lost: %q, %v", got, err)
	}
}

// A user who forwards their agent to every host must not forward it to a
// sandbox, whose code could then use their keys.
func TestSandboxSSHConfigForwardsNoAgent(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("no ssh on this computer")
	}
	t.Setenv("HOME", t.TempDir())
	config, err := main.WriteSandboxSSHFiles()
	if err != nil {
		t.Fatal(err)
	}
	own := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(own, []byte("Host *\n  ForwardAgent yes\n  ForwardX11 yes\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := main.IncludeSandboxSSHConfig(own, config); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("ssh", "-G", "-F", own, sessionID+".gregale").CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	for _, want := range []string{"\nforwardagent no\n", "\nforwardx11 no\n"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("no %q in %s", want, out)
		}
	}
}

// SIGTERM to the CLI ends ssh too, or the sandbox stays awake and billed.
func TestSandboxSSHProgramStopsOnTerm(t *testing.T) {
	guard := make(chan os.Signal, 16) // keeps the signal from ending the test
	signal.Notify(guard, syscall.SIGTERM)
	defer signal.Stop(guard)
	done := make(chan int, 1)
	go func() { done <- main.RunSandboxSSHProgram(context.Background(), "sleep", []string{"60"}) }()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); {
		_ = syscall.Kill(os.Getpid(), syscall.SIGTERM)
		select {
		case code := <-done:
			if code != 143 {
				t.Fatalf("exit %d, want 143", code)
			}
			return
		case <-time.After(200 * time.Millisecond):
		}
	}
	t.Fatal("the program outlived SIGTERM")
}

func TestParseSandboxSSHServerRefusesBadAnswers(t *testing.T) {
	key := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl"
	if err := main.CheckSandboxSSHServer("user app\nlibc musl\nhostkey " + key + "\n"); err != nil {
		t.Fatal(err)
	}
	for _, out := range []string{"", "user app\n", "hostkey " + key + "\n", "user app\nhostkey junk\n", "user a b\nhostkey " + key + "\n", "user -oX\nhostkey " + key + "\n"} {
		if main.CheckSandboxSSHServer(out) == nil {
			t.Errorf("accepted %q", out)
		}
	}
}

func TestIncludeSandboxSSHConfig(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "dotfiles")
	if err := os.WriteFile(real, []byte("Host work\n  User me\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "config")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	for i, want := range []bool{true, false} {
		added, err := main.IncludeSandboxSSHConfig(link, "/x/config")
		if err != nil || added != want {
			t.Fatalf("run %d: added %v, %v", i, added, err)
		}
	}
	got, _ := os.ReadFile(real)
	if string(got) != "Include \"/x/config\"\n\nHost work\n  User me\n" {
		t.Fatalf("config = %q", got)
	}
	if info, _ := os.Lstat(link); info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("the link was replaced")
	}
	if info, _ := os.Stat(real); info.Mode().Perm() != 0o644 {
		t.Fatalf("mode = %v", info.Mode())
	}
}

// sshSandbox runs the session's commands on this computer, in a home of its
// own, and carries its TCP tunnels to a free local port.
type sshSandbox struct {
	t    *testing.T
	home string
	port string
	// tools holds a getent that finds nobody, so the script keeps to home
	// and leaves the real ~/.ssh alone.
	tools string
}

func (s *sshSandbox) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/v1/sandboxes/"+sessionID:
		exp := time.Now().Add(10 * time.Minute)
		_ = json.NewEncoder(w).Encode(api.Sandbox{ID: sessionID, State: "ready", Token: "sbx", TokenExpiresAt: &exp})
	case r.URL.Path == "/v1/sandboxes/"+sessionID+"/exec":
		s.exec(w, r)
	case strings.HasPrefix(r.URL.Path, "/v1/sandboxes/"+sessionID+"/tcp/"):
		s.tunnel(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (s *sshSandbox) exec(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Cmd []string `json:"cmd"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Cmd) == 0 {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	// The script's arguments end with its directory, port and grace.
	n := len(req.Cmd)
	req.Cmd[n-3], req.Cmd[n-2], req.Cmd[n-1] = filepath.Join(s.home, ".gregale-ssh"), s.port, "5"
	cmd := exec.Command(req.Cmd[0], req.Cmd[1:]...)
	cmd.Env = []string{"PATH=" + s.tools + ":" + os.Getenv("PATH"), "HOME=" + s.home, "SESSION_VAR=a b", "SECOND=line one\nHIDDEN=line two"}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	res := api.SandboxForegroundExecResult{Stderr: stderr.String()}
	if err != nil {
		res.ExitCode = 1
	}
	me, _ := user.Current()
	res.Stdout = strings.Replace(stdout.String(), "user "+me.Username+"\n", "user app\n", 1)
	_ = json.NewEncoder(w).Encode(res)
}

func (s *sshSandbox) tunnel(w http.ResponseWriter, r *http.Request) {
	conn, err := net.Dial("tcp", "127.0.0.1:"+s.port)
	if err != nil {
		s.t.Errorf("dial sshd: %v", err)
		http.Error(w, "closed", http.StatusBadGateway)
		return
	}
	defer func() { _ = conn.Close() }()
	ws, err := (&websocket.Upgrader{Subprotocols: []string{api.SandboxTCPSubprotocol}}).Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer func() { _ = ws.Close() }()
	go func() {
		for {
			_, msg, err := ws.ReadMessage()
			if err != nil || len(msg) == 0 {
				_ = conn.(*net.TCPConn).CloseWrite()
				return
			}
			_, _ = conn.Write(msg)
		}
	}()
	buf := make([]byte, 32<<10)
	for {
		n, err := conn.Read(buf)
		if n > 0 {
			_ = ws.WriteMessage(websocket.BinaryMessage, buf[:n])
		}
		if err != nil {
			_ = ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
			return
		}
	}
}

// TestSandboxSSHEndToEnd logs in with the real ssh, through the proxy, to a
// real sshd that the guest script started.
func TestSandboxSSHEndToEnd(t *testing.T) {
	t.Setenv("PATH", os.Getenv("PATH")+":/usr/sbin")
	for _, tool := range []string{"ssh", "sshd", "ssh-keygen", "nc"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("no %s on this computer", tool)
		}
	}
	if os.Getuid() == 0 {
		t.Skip("sshd run by root logs in differently from the sandbox's")
	}
	client, err := os.MkdirTemp("", "gssh") // short: ssh limits some paths
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(client) })
	t.Setenv("HOME", client)
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tools := t.TempDir()
	if err := os.WriteFile(filepath.Join(tools, "getent"), []byte("#!/bin/sh\nexit 2\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	guest := &sshSandbox{t: t, home: t.TempDir(), tools: tools, port: strconv.Itoa(free.Addr().(*net.TCPAddr).Port)}
	_ = free.Close()
	srv := httptest.NewServer(guest)
	t.Cleanup(srv.Close)
	t.Cleanup(func() {
		if pid, err := os.ReadFile(filepath.Join(guest.home, ".gregale-ssh", "pid")); err == nil {
			_ = exec.Command("kill", strings.TrimSpace(string(pid))).Run()
		}
	})
	config, err := main.WriteSandboxSSHFiles()
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				if err := main.ProxySandboxSSH(context.Background(), srv.URL, "fp_test_x", sessionID, conn); err != nil {
					t.Errorf("proxy: %v", err)
				}
			}()
		}
	}()
	me, _ := user.Current()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	login := func(input string, command ...string) string {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "ssh", "-F", config, "-o", "BatchMode=yes", "-o", "ProxyCommand=nc 127.0.0.1 "+port,
			"-l", me.Username, sessionID+".gregale")
		cmd.Args = append(cmd.Args, command...)
		cmd.Stdin = strings.NewReader(input)
		out, err := cmd.CombinedOutput()
		if err != nil {
			log, _ := os.ReadFile(filepath.Join(guest.home, ".gregale-ssh", "log"))
			t.Fatalf("ssh: %v\n%s\nsshd: %s", err, out, log)
		}
		return string(out)
	}
	big := strings.Repeat("0123456789abcdef", 20_000)
	if got := login(big, "cat"); got != big {
		t.Fatalf("echo of %d bytes came back as %d", len(big), len(got))
	}
	pidFile := filepath.Join(guest.home, ".gregale-ssh", "pid")
	first, _ := os.ReadFile(pidFile)
	if got := login("", "echo again"); got != "again\n" {
		t.Fatalf("second login = %q", got)
	}
	if got := login("", "-tt", "test -t 0 && echo terminal"); !strings.Contains(got, "terminal") {
		t.Fatalf("login on a terminal = %q", got)
	}
	if got := strings.TrimLeft(login("", "umask"), "0"); got != "22\n" {
		t.Fatalf("umask = %q; files made over SSH would be private", got)
	}
	if second, _ := os.ReadFile(pidFile); len(first) == 0 || !bytes.Equal(first, second) {
		t.Fatalf("sshd was started again: %q then %q", first, second)
	}
	env, _ := os.ReadFile(filepath.Join(guest.home, ".ssh", "environment"))
	if !strings.Contains(string(env), "SESSION_VAR=a b\n") || strings.Contains(string(env), "HIDDEN") || !strings.Contains(string(env), "HOME="+guest.home+"\n") {
		t.Fatalf("environment = %q", env)
	}
	keys, _ := os.ReadFile(filepath.Join(guest.home, ".gregale-ssh", "authorized_keys"))
	if strings.Count(string(keys), "\n") != 1 {
		t.Fatalf("authorized_keys = %q", keys)
	}
	restartSandboxSSH(t, pidFile, guest.port, login)
	if _, err := os.Stat("/proc/net/tcp"); err != nil {
		return // the guest is Linux
	}
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(guest.home, ".gregale-ssh", "environment")); os.IsNotExist(err) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the session's variables stayed after the last connection")
		}
	}
}

// restartSandboxSSH stops sshd and gives its pid to a process that only
// mentions sshd, as after a resume from files alone.
func restartSandboxSSH(t *testing.T, pidFile, port string, login func(input string, command ...string) string) {
	t.Helper()
	pid, _ := os.ReadFile(pidFile)
	if err := exec.Command("kill", strings.TrimSpace(string(pid))).Run(); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		conn, err := net.Dial("tcp", "127.0.0.1:"+port)
		if err != nil {
			break
		}
		_ = conn.Close()
	}
	other := exec.Command("sh", "-c", "sleep 60; : sshd")
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Process.Kill(); _ = other.Wait() }()
	if err := os.WriteFile(pidFile, []byte(strconv.Itoa(other.Process.Pid)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := login("", "echo back"); got != "back\n" {
		t.Fatalf("login after a restart = %q", got)
	}
}
