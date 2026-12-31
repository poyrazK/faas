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
)

// sandboxSSHStart makes the session's sshd accept the key $1 on loopback port
// $2 and prints its host key and C library. It runs as the sandbox user, so
// sshd can log in only that user. It is safe to run again, which every
// connection does: a session that came back from its files alone has no sshd.
//
// ssh starts with an empty environment, so the session's own variables, which
// hold its proxies and placeholders for brokered credentials, are written to
// the file sshd reads. One with a line break cannot be. sshd looks for that
// file in the user's home in /etc/passwd, which is not the session's HOME in
// agent-base (its user is node, renamed), so HOME is in the file too.
const sandboxSSHStart = `set -eu
umask 077
key=$1 port=$2 dir=$HOME/.gregale-ssh
PATH=$PATH:/usr/sbin:/sbin
login=$(getent passwd "$(id -u)" 2>/dev/null | cut -d : -f 6) || :
login=${login:-$HOME}
mkdir -p "$dir" "$login/.ssh"
while ! mkdir "$dir/lock" 2>/dev/null; do
  if [ -n "$(find "$dir/lock" -prune -mmin +2 2>/dev/null)" ]; then rmdir "$dir/lock" 2>/dev/null || :; else sleep 0.1; fi
done
trap 'rmdir "$dir/lock" 2>/dev/null || :' EXIT
# Not every sh runs the EXIT trap when the time limit's signal ends it.
trap 'exit 143' HUP INT TERM
if ! command -v sshd >/dev/null; then
  echo "Installing an SSH server in the sandbox..." >&2
  if command -v apt-get >/dev/null; then
    { sudo -n apt-get update -qq && sudo -n env DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends openssh-server; } >"$dir/install.log" 2>&1 || :
  elif command -v apk >/dev/null; then
    sudo -n apk add --no-cache openssh-server >"$dir/install.log" 2>&1 || :
  fi
  if ! command -v sshd >/dev/null; then
    echo "This sandbox has no SSH server and could not install one. It needs internet access (--network web) or an image with openssh-server." >&2
    exit 1
  fi
fi
sshd=$(command -v sshd)
[ -s "$dir/host_key" ] || ssh-keygen -q -t ed25519 -N '' -C '' -f "$dir/host_key"
touch "$dir/authorized_keys"
grep -qxF -- "$key" "$dir/authorized_keys" || printf '%s\n' "$key" >>"$dir/authorized_keys"
nl=$(printf '\001')
env -0 | tr '\n\000' '\001\n' | grep -v "$nl" | grep -E '^[A-Za-z_][A-Za-z0-9_]*=' |
  grep -vE '^(USER|LOGNAME|SHELL|PWD|OLDPWD|SHLVL|TERM|MAIL|_|SSH_[A-Z_]*)=' >"$login/.ssh/environment.new" || :
mv "$login/.ssh/environment.new" "$login/.ssh/environment"
pid=$(cat "$dir/pid" 2>/dev/null || :)
if [ -z "$pid" ] || ! ps -o args= -p "$pid" 2>/dev/null | grep -q sshd && ! cat "/proc/$pid/cmdline" 2>/dev/null | tr '\000' ' ' | grep -q sshd; then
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
  (umask 022 && exec "$sshd" -f "$dir/config" -E "$dir/log") </dev/null >/dev/null 2>&1 || {
    echo "The SSH server did not start:" >&2
    tail -n 5 "$dir/log" >&2
    exit 1
  }
fi
libc=glibc
for f in /lib/ld-musl-*; do [ -e "$f" ] && libc=musl; done
printf 'user %s\nlibc %s\nhostkey %s\n' "$(id -un)" "$libc" "$(cut -d ' ' -f 1,2 "$dir/host_key.pub")"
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
// so it moves to /workspace, where every other sandbox command starts. As in
// plain ssh, the remote shell reads the command's words joined by spaces. The
// program ssh runs for the connection sees a --profile only if it is told.
func sandboxSSHArgs(config, exe, profile string, o sandboxSSHOptions) []string {
	host, enter := o.id+sandboxSSHSuffix, "cd /workspace 2>/dev/null; "
	args := []string{"-F", config}
	if profile != "" {
		args = append(args, "-o", "ProxyCommand="+sandboxSSHProxyCommand(exe, profile))
	}
	if len(o.command) == 0 {
		return append(args, "-t", host, enter+`exec "${SHELL:-/bin/sh}" -l`)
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
	cmd := exec.CommandContext(ctx, name, args...)
	// Ctrl+C belongs to the remote program; ssh passes it on.
	cmd.Cancel = func() error { return nil }
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	err := cmd.Run()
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
	raw, err := client.SandboxData(ctx, session.ID, session.Token, http.MethodPost, "/exec", nil, sandboxExecRequest{
		Command:       []string{"sh", "-c", sandboxSSHStart, "sh", key, strconv.Itoa(sandboxSSHPort)},
		TimeoutMillis: sandboxSSHStartMillis, MaxOutputBytes: 32 << 10,
	})
	if err != nil {
		return server, err
	}
	var res api.SandboxForegroundExecResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return server, err
	}
	if res.ExitCode != 0 || res.TimedOut || res.Killed {
		msg := strings.TrimSpace(res.Stderr)
		if res.TimedOut {
			msg = "starting the SSH server took too long; try again"
		}
		if msg == "" {
			msg = fmt.Sprintf("starting the SSH server failed with exit %d", res.ExitCode)
		}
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

func sandboxSSHProxyCommand(exe, profile string) string {
	command := strings.ReplaceAll(shellQuoteSandboxSSH(exe), "%", "%%")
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
