package main

// `gregale sandbox session ssh` (ADR-20261230150000): SSH into a session, and
// through it any editor that speaks SSH. The session's own sshd listens on
// guest loopback only and is reached over the session's TCP tunnel, so no
// port is public and the gateway authorizes every connection. This command
// is also the ProxyCommand ssh runs: it starts sshd when needed, records its
// host key, then splices ssh to the tunnel.

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/ssh"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	sandboxSSHUsage = "usage: gregale sandbox session ssh <id> [-- COMMAND...]\n       gregale sandbox session ssh <id> --editor code|cursor|zed [--folder DIR]\n       gregale sandbox session ssh --setup"
	// sandboxSSHPort is where the session's sshd listens, on loopback.
	sandboxSSHPort   = 22022
	sandboxSSHSuffix = ".gregale"
	// sandboxSSHStartMillis bounds starting sshd, its installation included.
	sandboxSSHStartMillis = 55_000
	sandboxSSHMusl        = "musl"
	// sandboxSSHDir is in the guest's memory. sandboxSSHGrace is how long,
	// in seconds, the session's variables stay there after the last
	// connection.
	sandboxSSHDir   = "/dev/shm/.gregale-ssh"
	sandboxSSHGrace = 30
	// sandboxSSHUnprepared is sandboxSSHStart's exit code when
	// sandboxSSHPrepare has to run first.
	sandboxSSHUnprepared = 42
)

// sandboxSSHStart makes the session's sshd accept the key $1 on loopback port
// $3 and prints its host key and C library. It runs as the sandbox user, so
// sshd can log in only that user. It is safe to run again, which every
// connection does: a session that came back from its files alone has no sshd.
//
// Its files are in $2, in memory, so no checkpoint of the disk or published
// tool carries the host key. ssh starts with an empty environment, so the
// session's own variables, which hold its proxies and placeholders for
// brokered credentials, are written to the file sshd reads. One with a line
// break cannot be. They may be secrets, and a checkpoint saves memory too, so
// the file goes when nobody has been connected for $4 seconds, and neither
// sshd nor the watcher that removes it has them in its own environment. sshd
// looks for that file in the user's home in /etc/passwd, which is not the
// session's HOME in agent-base (its user is node, renamed), so HOME is in the
// file too.
const sandboxSSHStart = `set -eu
umask 077
key=$1 dir=$2 port=$3 grace=$4 prepared=${5:-}
PATH=$PATH:/usr/sbin:/sbin
sshd=$(command -v sshd) || exit 42
# sshd gives each terminal to the group tty. Without root it can do that only
# when they are mounted with that group, and otherwise drops the connection.
tty=$(sed -n 's/^tty:[^:]*:\([0-9]*\):.*/\1/p' /etc/group)
if [ -z "$prepared" ] && [ -n "$tty" ] && grep -q ' /dev/pts devpts ' /proc/mounts 2>/dev/null &&
  ! grep -qE " /dev/pts devpts ([^ ]*,)?gid=$tty[, ]" /proc/mounts; then exit 42; fi
login=$(getent passwd "$(id -u)" 2>/dev/null | cut -d : -f 6) || :
login=${login:-$HOME}
mkdir -p "$dir" "$login/.ssh"
while ! mkdir "$dir/lock" 2>/dev/null; do
  if [ -n "$(find "$dir/lock" -prune -mmin +2 2>/dev/null)" ]; then rmdir "$dir/lock" 2>/dev/null || :; else sleep 0.1; fi
done
trap 'rmdir "$dir/lock" 2>/dev/null || :' EXIT
# Not every sh runs the EXIT trap when the time limit's signal ends it.
trap 'exit 143' HUP INT TERM
[ -s "$dir/host_key" ] || ssh-keygen -q -t ed25519 -N '' -C '' -f "$dir/host_key"
touch "$dir/authorized_keys"
grep -qxF -- "$key" "$dir/authorized_keys" || printf '%s\n' "$key" >>"$dir/authorized_keys"
hex=$(printf %04X "$port")
turn="$$ $(date +%s)"
echo "$turn" >"$dir/turn"
nl=$(printf '\001')
env -0 | tr '\n\000' '\001\n' | grep -v "$nl" | grep -E '^[A-Za-z_][A-Za-z0-9_]*=' |
  grep -vE '^(USER|LOGNAME|SHELL|PWD|OLDPWD|SHLVL|TERM|MAIL|_|SSH_(AUTH_SOCK|CLIENT|CONNECTION|ORIGINAL_COMMAND|TTY|USER_AUTH))=' >"$dir/environment.new" || :
mv "$dir/environment.new" "$dir/environment"
rm -f "$login/.ssh/environment"
ln -s "$dir/environment" "$login/.ssh/environment"
if [ -r /proc/net/tcp ]; then
  # The newest connection's watcher takes over from the ones before it.
  env -i PATH="$PATH" setsid sh -c 'dir=$1 turn=$2 open=$3 grace=$4
    newest() { [ "$(cat "$dir/turn" 2>/dev/null)" = "$turn" ]; }
    sleep "$grace"
    while newest && grep -qE "$open" /proc/net/tcp; do sleep "$grace"; done
    if newest; then rm -f "$dir/environment"; fi' \
    sh "$dir" "$turn" "^ *[0-9]+: 0100007F:$hex [0-9A-F]+:[0-9A-F]+ 01 " "$grace" </dev/null >/dev/null 2>&1 &
fi
# The process in the pid file may be another one by now, so its name and the
# port both have to be right.
running() {
  pid=$(cat "$dir/pid" 2>/dev/null) && [ -n "$pid" ] || return 1
  case $(cat "/proc/$pid/comm" 2>/dev/null || ps -o comm= -p "$pid" 2>/dev/null) in *sshd*) ;; *) return 1 ;; esac
  if [ -r /proc/net/tcp ]; then
    grep -qE "^ *[0-9]+: 0100007F:$hex [0-9A-F]+:[0-9A-F]+ 0A " /proc/net/tcp
  else
    nc -z 127.0.0.1 "$port" >/dev/null 2>&1
  fi
}
if ! running; then
  rm -f "$dir/pid" "$dir/log"
  cat >"$dir/config" <<CONFIG
ListenAddress 127.0.0.1
Port $port
HostKey "$dir/host_key"
PidFile "$dir/pid"
AuthorizedKeysFile "$dir/authorized_keys"
AuthenticationMethods publickey
PasswordAuthentication no
KbdInteractiveAuthentication no
PermitUserEnvironment yes
StrictModes no
ClientAliveInterval 30
ClientAliveCountMax 4
MaxStartups 64
MaxSessions 64
Subsystem sftp internal-sftp
CONFIG
  # Every connection comes from loopback: one bad login must not shut out the
  # rest. sshd before 9.8 does not know the option.
  cp "$dir/config" "$dir/config.new"
  echo "PerSourcePenalties no" >>"$dir/config.new"
  if "$sshd" -t -f "$dir/config.new" 2>/dev/null; then mv "$dir/config.new" "$dir/config"; else rm -f "$dir/config.new"; fi
  # Logins inherit sshd's umask, and their files are not private to them.
  (umask 022 && exec env -i PATH="$PATH" "$sshd" -f "$dir/config" -E "$dir/log") </dev/null >/dev/null 2>&1 || :
  # sshd goes to the background before it opens the port.
  tries=0
  until running; do
    tries=$((tries + 1))
    if [ "$tries" -gt 50 ]; then
      echo "The SSH server did not start:" >&2
      tail -n 5 "$dir/log" >&2 || :
      exit 1
    fi
    sleep 0.1
  done
fi
libc=glibc
for f in /lib/ld-musl-*; do [ -e "$f" ] && libc=musl; done
printf 'user %s\nlibc %s\nhostkey %s\n' "$(id -un)" "$libc" "$(cut -d ' ' -f 1,2 "$dir/host_key.pub")"
`

// sandboxSSHPrepare does what needs root: it adds an SSH server to an image
// without one and mounts terminals with the group tty. It runs through the
// API, because not every image has sudo.
const sandboxSSHPrepare = `set -e
PATH=$PATH:/usr/sbin:/sbin
tty=$(sed -n 's/^tty:[^:]*:\([0-9]*\):.*/\1/p' /etc/group)
[ -z "$tty" ] || mount -o "remount,gid=$tty,mode=620" /dev/pts >&2 || echo "Could not prepare terminals; only commands will work over SSH." >&2
if command -v sshd >/dev/null; then exit 0; fi
echo "Installing an SSH server..." >&2
if command -v apt-get >/dev/null; then
  export DEBIAN_FRONTEND=noninteractive
  apt-get -o DPkg::Lock::Timeout=50 update -qq
  apt-get -o DPkg::Lock::Timeout=50 install -y -qq --no-install-recommends openssh-server
elif command -v apk >/dev/null; then
  apk --wait 50 add --no-cache openssh-server
fi >&2
command -v sshd >/dev/null
`

type sandboxSSHServer struct {
	user, libc string
	hostKey    ssh.PublicKey
}

// parseSandboxSSHServer reads what sandboxSSHStart printed. The answer comes
// from the sandbox, which its code controls, so each value is checked before
// it reaches this computer's ssh files.
func parseSandboxSSHServer(out string) (sandboxSSHServer, error) {
	var s sandboxSSHServer
	for line := range strings.Lines(out) {
		name, value, _ := strings.Cut(strings.TrimSpace(line), " ")
		switch name {
		case "user":
			s.user = value
		case "libc":
			s.libc = value
		case "hostkey":
			key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(value))
			if err != nil {
				return s, fmt.Errorf("the sandbox sent an invalid host key: %w", err)
			}
			s.hostKey = key
		}
	}
	if s.hostKey == nil || !sandboxSSHUser.MatchString(s.user) {
		return s, errors.New("the sandbox did not report its SSH server")
	}
	return s, nil
}

var sandboxSSHUser = regexp.MustCompile("^[a-z_][a-z0-9_-]{0,31}$")

type sandboxSSHOptions struct {
	id      string
	setup   bool
	proxy   string
	editor  string
	folder  string
	command []string
}

func parseSandboxSSH(args []string) (sandboxSSHOptions, error) {
	var o sandboxSSHOptions
	for i, arg := range args {
		if arg == "--" {
			args, o.command = args[:i], args[i+1:]
			break
		}
	}
	fs := newFlagSet("sandbox session ssh", flag.ContinueOnError)
	fs.BoolVar(&o.setup, "setup", false, "add sandboxes to this computer's SSH configuration")
	fs.StringVar(&o.proxy, "proxy", "", "carry one SSH connection (ssh runs this itself)")
	fs.StringVar(&o.editor, "editor", "", "open the sandbox in this editor: code, cursor or zed")
	fs.StringVar(&o.folder, "folder", "/workspace", "the directory the editor opens")
	flags, positional := splitArgsForFlags(args, "setup")
	if err := fs.Parse(flags); err != nil || rejectUnexpectedFlagArgs(fs) {
		return o, errSandboxHandoffUsage
	}
	switch {
	case o.setup:
		if len(positional) != 0 || o.proxy != "" || o.editor != "" || len(o.command) != 0 {
			return o, errSandboxHandoffUsage
		}
		return o, nil
	case o.proxy != "":
		if len(positional) != 0 || o.editor != "" || len(o.command) != 0 {
			return o, errSandboxHandoffUsage
		}
		positional = []string{strings.TrimSuffix(strings.ToLower(o.proxy), sandboxSSHSuffix)}
	case len(positional) != 1 || (o.editor != "" && len(o.command) != 0):
		return o, errSandboxHandoffUsage
	}
	id, err := uuid.Parse(positional[0])
	if err != nil {
		return o, errors.New("the sandbox session ID must be a UUID")
	}
	o.id = id.String()
	if !strings.HasPrefix(o.folder, "/") || strings.ContainsAny(o.folder, "?#%\\\n\r") {
		return o, errors.New("--folder must be an absolute path in the sandbox")
	}
	if o.editor != "" && sandboxEditorArgs(o.editor, o.id, o.folder) == nil {
		return o, errors.New("--editor takes code, cursor or zed")
	}
	return o, nil
}

// sandboxEditorArgs is the command that opens folder in an editor, over the
// host the SSH configuration names; nil for an editor it does not know.
func sandboxEditorArgs(editor, id, folder string) []string {
	switch editor {
	case "code", "cursor":
		return []string{editor, "--remote", "ssh-remote+" + id + sandboxSSHSuffix, folder}
	case "zed":
		return []string{editor, "ssh://" + id + sandboxSSHSuffix + folder}
	}
	return nil
}

func cmdSandboxSessionSSH(args []string) int {
	o, err := parseSandboxSSH(args)
	if errors.Is(err, errSandboxHandoffUsage) {
		PrintUsage(os.Stderr, sandboxSSHUsage, "sandbox-sessions")
		return 1
	}
	if err != nil {
		return printErr("Invalid SSH options", err)
	}
	files, err := newSandboxSSHFiles()
	if err == nil {
		err = files.write()
	}
	if err != nil {
		return printErr("Could not prepare the SSH files", err)
	}
	if o.setup {
		return setupSandboxSSH(files)
	}
	client, err := authedClientWithDeployTimeout(api.SandboxDataTimeout)
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if o.proxy != "" {
		if err := proxySandboxSSH(ctx, client, files, o.id, stdioConn{}); err != nil {
			return printErr("Could not reach the sandbox over SSH", err)
		}
		return 0
	}
	if o.editor != "" {
		return openSandboxEditor(ctx, client, files, o)
	}
	// ssh runs this command again as its ProxyCommand, so nothing is started
	// or resumed here.
	exe, err := os.Executable()
	if err != nil {
		return printErr("Could not find this program", err)
	}
	return runSandboxSSHProgram(ctx, "ssh", sandboxSSHArgs(files.config, exe, profileOverride, o))
}

// sandboxSSHArgs is ssh's command line. A login starts in the home directory,
// so it moves to /workspace, where every other sandbox command starts. The
// shell is no login shell: Debian's /etc/profile replaces the PATH. As in
// plain ssh, the remote shell reads the command's words joined by spaces. The
// program ssh runs for the connection sees a --profile only if it is told.
func sandboxSSHArgs(config, exe, profile string, o sandboxSSHOptions) []string {
	host, enter := o.id+sandboxSSHSuffix, "cd /workspace 2>/dev/null; "
	args := []string{"-F", config}
	if profile != "" {
		args = append(args, "-o", "ProxyCommand="+sandboxSSHProxyCommand(exe, profile))
	}
	if len(o.command) == 0 {
		return append(args, "-t", host, enter+`exec "${SHELL:-/bin/sh}"`)
	}
	return append(args, host, enter+strings.Join(o.command, " "))
}

// openSandboxEditor adds sandboxes to the user's SSH configuration, which is
// the only one editors read, and opens the editor.
func openSandboxEditor(ctx context.Context, client *Client, files sandboxSSHFiles, o sandboxSSHOptions) int {
	if profileOverride != "" {
		return printErr("Could not open the editor", errors.New("editors connect with the active profile, not with --profile. Run gregale config profile use "+profileOverride+" first"))
	}
	server, err := startSandboxSSH(ctx, client, files, o.id)
	if err != nil {
		return printErr("Could not reach the sandbox over SSH", err)
	}
	if server.libc == sandboxSSHMusl && o.editor != "zed" {
		return printErr("Could not open the editor", errors.New("this sandbox runs Alpine Linux, which VS Code and Cursor do not support over SSH. Use a sandbox made with --preset ubuntu"))
	}
	if code := setupSandboxSSH(files); code != 0 {
		return code
	}
	argv := sandboxEditorArgs(o.editor, o.id, o.folder)
	if _, err := exec.LookPath(argv[0]); err != nil {
		return printErr("Could not open the editor", fmt.Errorf("the %s command is not installed on this computer. Connect the editor to the SSH host %s instead", argv[0], o.id+sandboxSSHSuffix))
	}
	return runSandboxSSHProgram(ctx, argv[0], argv[1:])
}

func runSandboxSSHProgram(ctx context.Context, name string, args []string) int {
	// Ctrl+C belongs to the remote program; ssh passes it on. SIGTERM is for
	// this command, and ends the connection with it.
	interrupts := make(chan os.Signal, 1)
	signal.Notify(interrupts, os.Interrupt)
	defer signal.Stop(interrupts)
	// ctx ends at Ctrl+C too, so its end does not count here.
	ctx, stop := signal.NotifyContext(context.WithoutCancel(ctx), syscall.SIGTERM)
	defer stop()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 5 * time.Second
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		return 128 + int(syscall.SIGTERM)
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() >= 0 {
		return exit.ExitCode()
	}
	if err != nil {
		return printErr("Could not run "+name, err)
	}
	return 0
}

// startSandboxSSH resumes a paused session, makes sure its sshd runs, and
// records its host key. The key arrives over the authorized API, so ssh never
// has to trust one on first use.
func startSandboxSSH(ctx context.Context, client *Client, files sandboxSSHFiles, id string) (sandboxSSHServer, error) {
	var server sandboxSSHServer
	key, err := files.publicKey()
	if err != nil {
		return server, err
	}
	session, err := client.GetSandbox(ctx, id)
	if err == nil {
		session, err = resumePausedSandbox(ctx, client, session, "")
	}
	if err == nil {
		session, err = sandboxReadyForCommands(ctx, client, session)
	}
	if err != nil {
		return server, err
	}
	start := []string{sandboxSSHStart, "sh", key, sandboxSSHDir, strconv.Itoa(sandboxSSHPort), strconv.Itoa(sandboxSSHGrace)}
	res, err := runSandboxSSHScript(ctx, client, session, "", start...)
	if err == nil && res.ExitCode == sandboxSSHUnprepared {
		if err = prepareSandboxSSH(ctx, client, session); err == nil {
			res, err = runSandboxSSHScript(ctx, client, session, "", append(start, "prepared")...)
		}
	}
	if err != nil {
		return server, err
	}
	if msg := sandboxSSHFailure(res); msg != "" {
		return server, errors.New(msg)
	}
	server, err = parseSandboxSSHServer(res.Stdout)
	if err != nil {
		return server, err
	}
	if server.user != "app" {
		return server, fmt.Errorf("this sandbox's image runs commands as %q; SSH needs the user app with ID 1000", server.user)
	}
	return server, files.trust(id, server.hostKey)
}

func prepareSandboxSSH(ctx context.Context, client *Client, session api.Sandbox) error {
	_, _ = fmt.Fprintln(osStderr, "Preparing the sandbox for SSH...")
	res, err := runSandboxSSHScript(ctx, client, session, "root", sandboxSSHPrepare)
	if err != nil {
		return err
	}
	if msg := sandboxSSHFailure(res); msg != "" {
		return errors.New("this sandbox has no SSH server and could not install one. It needs internet access (--network web) or an image with openssh-server. The installation said: " + msg)
	}
	return nil
}

func runSandboxSSHScript(ctx context.Context, client *Client, session api.Sandbox, runAs string, script ...string) (api.SandboxForegroundExecResult, error) {
	var res api.SandboxForegroundExecResult
	raw, err := client.SandboxData(ctx, session.ID, session.Token, http.MethodPost, "/exec", nil, sandboxExecRequest{
		Command: append([]string{"sh", "-c"}, script...), RunAs: runAs,
		TimeoutMillis: sandboxSSHStartMillis, MaxOutputBytes: 32 << 10,
	})
	if err != nil {
		return res, err
	}
	return res, json.Unmarshal(raw, &res)
}

// sandboxSSHFailure says why a script failed, in its last lines, or "".
func sandboxSSHFailure(res api.SandboxForegroundExecResult) string {
	if res.TimedOut {
		return "it took too long; try again"
	}
	if res.ExitCode == 0 && !res.Killed {
		return ""
	}
	lines := strings.Split(strings.TrimSpace(res.Stderr), "\n")
	if msg := strings.Join(lines[max(0, len(lines)-6):], "\n"); msg != "" {
		return msg
	}
	return fmt.Sprintf("exit %d", res.ExitCode)
}

// proxySandboxSSH carries one SSH connection. The host key is on disk before
// the first byte of the server reaches ssh, which reads it after that.
func proxySandboxSSH(ctx context.Context, client *Client, files sandboxSSHFiles, id string, local net.Conn) error {
	if _, err := startSandboxSSH(ctx, client, files, id); err != nil {
		return err
	}
	f := &sandboxForward{client: client, id: id, port: sandboxSSHPort}
	return f.forward(ctx, local)
}

// stdioConn is this process's standard input and output as a connection.
type stdioConn struct{}

func (stdioConn) Read(p []byte) (int, error)       { return os.Stdin.Read(p) }
func (stdioConn) Write(p []byte) (int, error)      { return os.Stdout.Write(p) }
func (stdioConn) Close() error                     { return os.Stdin.Close() }
func (stdioConn) LocalAddr() net.Addr              { return stdioAddr{} }
func (stdioConn) RemoteAddr() net.Addr             { return stdioAddr{} }
func (stdioConn) SetDeadline(time.Time) error      { return nil }
func (stdioConn) SetReadDeadline(time.Time) error  { return nil }
func (stdioConn) SetWriteDeadline(time.Time) error { return nil }

type stdioAddr struct{}

func (stdioAddr) Network() string { return "stdio" }
func (stdioAddr) String() string  { return "stdio" }

// sandboxSSHFiles are the CLI's own SSH files: a key only sandboxes accept,
// one known_hosts file per sandbox, and a configuration that names them.
type sandboxSSHFiles struct {
	dir, key, config, hosts string
}

func newSandboxSSHFiles() (sandboxSSHFiles, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return sandboxSSHFiles{}, err
	}
	dir := filepath.Join(home, ".config", "gregale", "ssh")
	return sandboxSSHFiles{dir: dir, key: filepath.Join(dir, "id_ed25519"), config: filepath.Join(dir, "config"), hosts: filepath.Join(dir, "hosts")}, nil
}

// write creates what is missing. Several proxies may run at once, so the key
// is linked into place: the first one wins and the others use it.
func (f sandboxSSHFiles) write() error {
	if strings.ContainsAny(f.dir, "\"\n") {
		return fmt.Errorf("the path %s cannot be used in an SSH configuration", f.dir)
	}
	if err := os.MkdirAll(f.hosts, 0o700); err != nil {
		return err
	}
	if _, err := os.Stat(f.key); errors.Is(err, os.ErrNotExist) {
		if err := f.newKey(); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return writeFileIfChanged(f.config, sandboxSSHConfig(f, exe), 0o600)
}

func (f sandboxSSHFiles) newKey() error {
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	block, err := ssh.MarshalPrivateKey(private, "gregale sandboxes")
	if err != nil {
		return err
	}
	tmp, err := writeTempFile(f.key, pem.EncodeToMemory(block), 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp) }()
	if err := os.Link(tmp, f.key); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return nil
}

func (f sandboxSSHFiles) publicKey() (string, error) {
	//nolint:forbidigo // the CLI's own key file under the user's configuration directory
	data, err := os.ReadFile(f.key)
	if err != nil {
		return "", err
	}
	signer, err := ssh.ParsePrivateKey(data)
	if err != nil {
		return "", fmt.Errorf("%s is damaged; delete it and try again: %w", f.key, err)
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey()))), nil
}

func (f sandboxSSHFiles) trust(id string, key ssh.PublicKey) error {
	host := id + sandboxSSHSuffix
	return writeFileIfChanged(filepath.Join(f.hosts, host), host+" "+string(ssh.MarshalAuthorizedKey(key)), 0o600)
}

// sandboxSSHConfig names every sandbox <id>.gregale. Editors start ssh with a
// short PATH, so ProxyCommand names this program in full.
func sandboxSSHConfig(f sandboxSSHFiles, exe string) string {
	path := func(p string) string { return `"` + strings.ReplaceAll(p, "%", "%%") + `"` }
	return "# Written by gregale sandbox session ssh. Changes here are lost.\n" +
		"Host *" + sandboxSSHSuffix + "\n" +
		"  User app\n" +
		"  IdentityFile " + path(f.key) + "\n" +
		"  IdentitiesOnly yes\n" +
		// The user's own configuration may turn these on for every host, and
		// a sandbox runs code that must not use this computer's keys.
		"  ForwardAgent no\n" +
		"  ForwardX11 no\n" +
		"  UserKnownHostsFile \"" + strings.ReplaceAll(f.hosts, "%", "%%") + "/%h\"\n" +
		"  StrictHostKeyChecking yes\n" +
		"  UpdateHostKeys no\n" +
		"  ServerAliveInterval 30\n" +
		"  ProxyCommand " + sandboxSSHProxyCommand(exe, "") + "\n"
}

// sandboxSSHProxyCommand runs this program or, once an update or another Node
// version has moved it, the gregale on the PATH.
func sandboxSSHProxyCommand(exe, profile string) string {
	command := `/bin/sh -c 'p=$0; [ -x "$p" ] || p=gregale; exec "$p" "$@"' ` + strings.ReplaceAll(shellQuoteSandboxSSH(exe), "%", "%%")
	if profile != "" {
		command += " --profile " + strings.ReplaceAll(shellQuoteSandboxSSH(profile), "%", "%%")
	}
	return command + " sandbox session ssh --proxy %h"
}

// shellQuoteSandboxSSH quotes for the shell ssh runs ProxyCommand with.
func shellQuoteSandboxSSH(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// setupSandboxSSH includes the CLI's configuration in the user's own, first,
// because a line after a Host block belongs to that block.
func setupSandboxSSH(files sandboxSSHFiles) int {
	if exe, err := os.Executable(); err == nil && strings.Contains(filepath.ToSlash(exe), "/_npx/") {
		return printErr("Could not change your SSH configuration", errors.New("npx keeps this program only for a while, and ssh needs it later. Install it with npm install -g gregale@rc first"))
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return printErr("Could not find your SSH configuration", err)
	}
	path := filepath.Join(home, ".ssh", "config")
	added, err := includeSandboxSSHConfig(path, files.config)
	if err != nil {
		return printErr("Could not change your SSH configuration", err)
	}
	if added {
		_, _ = fmt.Fprintf(osStderr, "Added one Include line to %s. Every sandbox is now the SSH host <id>%s.\n", path, sandboxSSHSuffix)
	}
	return 0
}

func includeSandboxSSHConfig(path, include string) (bool, error) {
	line := `Include "` + include + `"`
	// Follow a link, such as one into a dotfiles repository, rather than
	// replacing it.
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	//nolint:forbidigo // the user's own SSH configuration, which this command is asked to change
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	for existing := range strings.Lines(string(data)) {
		if strings.TrimSpace(existing) == line {
			return false, nil
		}
	}
	mode := os.FileMode(0o600)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return false, err
	}
	content := line + "\n"
	if len(data) > 0 {
		content += "\n" + string(data)
	}
	return true, writeFileIfChanged(path, content, mode)
}

// writeFileIfChanged replaces a file in one step.
func writeFileIfChanged(path, content string, mode os.FileMode) error {
	//nolint:forbidigo // callers pass the CLI's or the user's own SSH files
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, []byte(content)) {
		return nil
	}
	tmp, err := writeTempFile(path, []byte(content), mode)
	if err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func writeTempFile(path string, content []byte, mode os.FileMode) (string, error) {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*")
	if err != nil {
		return "", err
	}
	_, err = io.Copy(tmp, bytes.NewReader(content))
	err = errors.Join(err, tmp.Chmod(mode), tmp.Close())
	if err != nil {
		_ = os.Remove(tmp.Name())
		return "", err
	}
	return tmp.Name(), nil
}
