package main

// adr: 20261207161113 §3 — docker_start: guest-init prepares Docker's
// storage and cgroups, writes daemon.json and runs dockerd until its socket
// answers. The session's commands then reach it at /var/run/docker.sock.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

const (
	// dockerConfigPath is the daemon.json guest-init writes; dockerd reads
	// it with --config-file.
	dockerConfigPath = "/etc/docker/daemon.json"
	// dockerSocketPath is where dockerd listens.
	dockerSocketPath = "/var/run/docker.sock"
	// dockerDataRoot is Docker's data root: a real ext4, never the root
	// overlay (§4).
	dockerDataRoot = "/var/lib/docker"
	// dockerVolumeDir holds a persistent session's Docker data, in its
	// volume's root (§4).
	dockerVolumeDir = ".gregale-docker"
	// dockerLogPath is dockerd's own output.
	dockerLogPath = "/var/log/gregale/dockerd.log"
	// dockerAddressPool is where container networks come from: clear of
	// the guest's own 10.0.0.0/30 and of every host address it reaches.
	dockerBridgeIP    = "172.30.0.1/24"
	dockerAddressPool = "172.30.0.0/16"
	// dockerRestarts and dockerRestartWindow bound restarts of a dockerd
	// that exits after it was ready.
	dockerRestarts      = 5
	dockerRestartWindow = 5 * time.Minute
	// dockerPingStep is how often docker_start asks dockerd whether it is up.
	dockerPingStep = 100 * time.Millisecond
	// dockerLogTail is how much of dockerd's log a failed start reports.
	dockerLogTail = 1200
)

// dockerEngine is the session's Docker Engine, started once: by
// docker_start, or at a cold boot before the manifest's commands.
type dockerEngine struct {
	mu      sync.Mutex
	started bool
	// atBoot is set when the cold boot started it (startDockerAtBoot), with
	// that start's outcome in bootVersion or bootErr.
	atBoot      bool
	bootVersion string
	bootErr     error
	// socket, configPath and logPath are the constants above; tests move
	// them.
	socket     string
	configPath string
	logPath    string
	// prepare readies the host side (storage and cgroups); the Linux
	// guest's prepareDockerHost unless a test replaces it.
	prepare func(log *slog.Logger, onVolume bool) error
	// onVolume is a persistent session's: its /workspace is its volume,
	// where Docker's data goes (§4). Set at boot, before any operation.
	onVolume bool
	// find is the dockerd binary on the guest's PATH, or "" (findDockerd).
	find func() string
	// relay listens on 127.0.0.1:guestPort and relays each connection to
	// the host's vsock port (startDockerMirrorRelay).
	relay func(guestPort int, vsockPort uint32) error
}

func newDockerEngine() *dockerEngine {
	return &dockerEngine{socket: dockerSocketPath, configPath: dockerConfigPath, logPath: dockerLogPath, prepare: prepareDockerHost, find: findDockerd, relay: startDockerMirrorRelay}
}

// dockerDaemonConfig is the daemon.json guest-init writes (§3). mirrors are
// host:port Docker Hub mirrors over plain HTTP: the node's cache, relayed on
// guest loopback to vmmd's vsock (§6). None leaves Docker Hub to dockerd.
func dockerDaemonConfig(mirrors []string) ([]byte, error) {
	cfg := map[string]any{
		"data-root":      dockerDataRoot,
		"storage-driver": "overlay2",
		"exec-opts":      []string{"native.cgroupdriver=cgroupfs"},
		"log-driver":     "local",
		"log-opts":       map[string]string{"max-size": "10m", "max-file": "3"},
		// Exposed ports dial guest loopback (§7): docker-proxy listens there.
		"userland-proxy":        true,
		"bip":                   dockerBridgeIP,
		"default-address-pools": []map[string]any{{"base": dockerAddressPool, "size": 24}},
		"ip6tables":             false,
		"live-restore":          false,
		// The socket's group is the session user's own gid: guest-init
		// starts commands with that gid and no supplementary groups, so the
		// image's docker group never applies to them.
		"group": strconv.Itoa(sandboxUID),
		"features":              map[string]bool{"containerd-snapshotter": false},
	}
	if len(mirrors) > 0 {
		urls := make([]string, 0, len(mirrors))
		for _, m := range mirrors {
			urls = append(urls, "http://"+m)
		}
		cfg["registry-mirrors"] = urls
		cfg["insecure-registries"] = mirrors
	}
	return json.MarshalIndent(cfg, "", "  ")
}

// findDockerd is the dockerd binary on the session's PATH, or "".
func findDockerd() string {
	for _, dir := range filepath.SplitList(sandboxDefaultPATH) {
		p := filepath.Join(dir, "dockerd")
		//nolint:forbidigo // a lookup on the guest's own PATH
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() && fi.Mode()&0o111 != 0 {
			return p
		}
	}
	return ""
}

// dockerStart answers docker_start: it starts dockerd once and waits until
// it answers on its socket, within req.TimeoutMillis. On a session whose
// cold boot already started it, before the manifest's commands, it answers
// that start's outcome.
func (s *sandboxServer) dockerStart(ctx context.Context, req sandboxproto.Request) (any, error) {
	e := s.docker
	e.mu.Lock()
	defer e.mu.Unlock()
	switch {
	case e.atBoot && e.bootErr != nil:
		return nil, e.bootErr
	case e.atBoot:
		return sandboxproto.DockerStartResult{Version: e.bootVersion}, nil
	case e.started:
		return nil, sandboxError(sandboxproto.CodeExists, "Docker already started")
	}
	version, err := e.startLocked(ctx, s, req.RegistryMirror, time.Duration(req.TimeoutMillis)*time.Millisecond)
	if err != nil {
		return nil, err
	}
	return sandboxproto.DockerStartResult{Version: version}, nil
}

// startDockerAtBoot starts Docker before a cold-booted session's manifest
// commands, which may use it (ADR-20261207161113 §3), and reports whether
// it is up. A failure is kept for the host's docker_start, which ends the
// session with it.
func (s *sandboxServer) startDockerAtBoot(ctx context.Context, mirror bool, timeout time.Duration) bool {
	e := s.docker
	e.mu.Lock()
	defer e.mu.Unlock()
	e.atBoot = true
	e.bootVersion, e.bootErr = e.startLocked(ctx, s, mirror, timeout)
	if e.bootErr != nil {
		s.log.Warn("sandbox: docker at boot; the template's commands do not run", "err", e.bootErr)
		return false
	}
	return true
}

// startLocked starts dockerd and waits until it answers, with e.mu held.
func (e *dockerEngine) startLocked(ctx context.Context, s *sandboxServer, mirror bool, timeout time.Duration) (string, error) {
	dockerd := e.find()
	if dockerd == "" {
		return "", sandboxError(sandboxproto.CodeUnsupported,
			"this image has no Docker Engine (no dockerd on PATH); start from a Gregale base or install docker-ce in the image")
	}
	if err := e.prepare(s.log, e.onVolume); err != nil {
		return "", sandboxError(sandboxproto.CodeStartFailed, "prepare Docker: %v", err)
	}
	cfg, err := dockerDaemonConfig(e.mirrors(s.log, mirror))
	if err != nil {
		return "", sandboxError(sandboxproto.CodeInternal, "encode daemon.json: %v", err)
	}
	if err := writeGuestFile(e.configPath, cfg, 0o644); err != nil {
		return "", sandboxError(sandboxproto.CodeStartFailed, "write daemon.json: %v", err)
	}
	//nolint:forbidigo // guest-init's own log directory
	if err := os.MkdirAll(filepath.Dir(e.logPath), 0o755); err != nil {
		return "", sandboxError(sandboxproto.CodeStartFailed, "make the Docker log directory: %v", err)
	}
	proc, exited, err := e.run(s, dockerd)
	if err != nil {
		return "", sandboxError(sandboxproto.CodeStartFailed, "start dockerd: %v", err)
	}
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	version, err := e.awaitReady(waitCtx, exited)
	if err != nil {
		// A dockerd that did not come up is stopped, not left running
		// unsupervised: the session fails, and nothing answers "already
		// started" to a later docker_start.
		stopDockerd(proc, exited)
		return "", sandboxError(sandboxproto.CodeStartFailed, "%v; dockerd log: %s", err, tailFile(e.logPath, dockerLogTail))
	}
	e.started = true
	go e.supervise(s, dockerd, exited)
	s.log.Info("sandbox: docker ready", "version", version)
	return version, nil
}

// mirrors starts the relay to vmmd's Docker Hub cache when vmmd serves one.
// A relay that cannot listen leaves dockerd pulling from Docker Hub itself.
func (e *dockerEngine) mirrors(log *slog.Logger, offered bool) []string {
	if !offered {
		return nil
	}
	if err := e.relay(sandboxproto.DockerMirrorGuestPort, sandboxproto.DockerMirrorHostPort); err != nil {
		log.Warn("sandbox: Docker Hub cache relay; pulling from Docker Hub directly", "err", err)
		return nil
	}
	return []string{net.JoinHostPort("127.0.0.1", strconv.Itoa(sandboxproto.DockerMirrorGuestPort))}
}

// dockerdStopGrace is how long a dockerd that failed to start gets to stop
// its containerd before it is killed.
const dockerdStopGrace = 5 * time.Second

// stopDockerd stops a dockerd: SIGTERM, then SIGKILL after the grace.
func stopDockerd(proc sandboxProcess, exited <-chan struct{}) {
	_ = proc.signal(syscall.SIGTERM)
	select {
	case <-exited:
		return
	case <-time.After(dockerdStopGrace):
	}
	_ = proc.signal(syscall.SIGKILL)
	<-exited
}

// run starts dockerd as root with its output in the log, and returns it and
// a channel closed when it exits.
func (e *dockerEngine) run(s *sandboxServer, dockerd string) (sandboxProcess, <-chan struct{}, error) {
	// The guest kernel has no iptables raw table, where dockerd puts its
	// direct-access DROP rules (ADR-20261207161113 §3). They guard container
	// addresses against other hosts on the bridge's L2 segment; inside the
	// VM the only neighbour is the host's own tap.
	env := append(sandboxEnv("/root", "root", false, nil), "DOCKER_INSECURE_NO_IPTABLES_RAW=1")
	spec := sandboxCommandSpec{argv: []string{dockerd, "--config-file", e.configPath}, env: env, dir: "/", root: true}
	proc, err := s.runner.start(spec)
	if err != nil {
		return nil, nil, err
	}
	//nolint:forbidigo // guest-init's own log
	logFile, err := os.OpenFile(e.logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o640)
	out := io.Discard
	if err == nil {
		out = logFile
	}
	var pumps sync.WaitGroup
	for _, r := range []io.Reader{proc.stdout(), proc.stderr()} {
		if r == nil {
			continue
		}
		pumps.Add(1)
		go func() {
			defer pumps.Done()
			_, _ = io.Copy(out, r)
		}()
	}
	// exited closes when dockerd itself exits, not when its output ends:
	// containerd and the shims it starts may inherit the pipes and hold
	// them open after dockerd is gone, and a start or a supervisor waiting
	// on EOF would then wait forever. The rest of the output is drained for
	// at most dockerdOutputDrain, then the pipes are closed under any
	// holder.
	exited := make(chan struct{})
	go func() {
		_ = proc.wait()
		close(exited)
		drained := make(chan struct{})
		go func() {
			pumps.Wait()
			close(drained)
		}()
		select {
		case <-drained:
		case <-time.After(dockerdOutputDrain):
		}
		proc.closeOutput()
		<-drained
		if logFile != nil {
			_ = logFile.Close()
		}
	}()
	return proc, exited, nil
}

// dockerdOutputDrain bounds how long an exited dockerd's output is read
// before its pipes are closed.
const dockerdOutputDrain = 2 * time.Second

// supervise restarts a dockerd that exits after it was ready, at most
// dockerRestarts times in dockerRestartWindow, with a growing pause.
func (e *dockerEngine) supervise(s *sandboxServer, dockerd string, exited <-chan struct{}) {
	var recent []time.Time
	for {
		<-exited
		now := s.now()
		kept := recent[:0]
		for _, t := range recent {
			if now.Sub(t) < dockerRestartWindow {
				kept = append(kept, t)
			}
		}
		recent = kept
		if len(recent) >= dockerRestarts {
			s.log.Error("sandbox: dockerd keeps exiting; not restarting it", "restarts", len(recent), "log", tailFile(e.logPath, dockerLogTail))
			// The session's own view of why Docker is gone: the log
			// `docker` users read (ADR-20261207161113 §3).
			e.noteGaveUp(len(recent))
			return
		}
		time.Sleep(time.Duration(len(recent)+1) * time.Second)
		recent = append(recent, s.now())
		s.log.Warn("sandbox: dockerd exited; restarting it", "restart", len(recent))
		_, next, err := e.run(s, dockerd)
		if err != nil {
			s.log.Error("sandbox: restart dockerd", "err", err)
			return
		}
		exited = next
	}
}

// noteGaveUp appends to dockerd's log that guest-init stopped restarting
// it, so a session whose `docker` cannot reach the daemon finds why there.
func (e *dockerEngine) noteGaveUp(restarts int) {
	//nolint:forbidigo // guest-init's own log
	f, err := os.OpenFile(e.logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o640)
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }()
	_, _ = fmt.Fprintf(f, "gregale: dockerd exited %d times within %s; guest-init no longer restarts it. "+
		"Docker stays down until the session restarts; the lines above say why it exited.\n", restarts, dockerRestartWindow)
}

// awaitReady polls dockerd's /_ping until it answers OK and returns its
// version, or fails when dockerd exits or ctx ends.
func (e *dockerEngine) awaitReady(ctx context.Context, exited <-chan struct{}) (string, error) {
	client := dockerSocketClient(e.socket)
	for {
		if version, err := dockerVersion(ctx, client); err == nil {
			return version, nil
		}
		select {
		case <-exited:
			return "", errors.New("dockerd exited before it was ready")
		case <-ctx.Done():
			return "", fmt.Errorf("dockerd did not answer: %w", ctx.Err())
		case <-time.After(dockerPingStep):
		}
	}
}

// dockerSocketClient is an HTTP client that reaches dockerd's unix socket.
func dockerSocketClient(socket string) *http.Client {
	return &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		},
	}}
}

// dockerVersion asks dockerd for /_ping, then /version.
func dockerVersion(ctx context.Context, client *http.Client) (string, error) {
	get := func(path string) ([]byte, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://docker"+path, nil)
		if err != nil {
			return nil, err
		}
		res, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer func() { _ = res.Body.Close() }()
		body, err := io.ReadAll(io.LimitReader(res.Body, 64<<10))
		if err != nil {
			return nil, err
		}
		if res.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("%s answered %d", path, res.StatusCode)
		}
		return body, nil
	}
	ping, err := get("/_ping")
	if err != nil {
		return "", err
	}
	if !bytes.Equal(bytes.TrimSpace(ping), []byte("OK")) {
		return "", fmt.Errorf("/_ping answered %q", ping)
	}
	body, err := get("/version")
	if err != nil {
		return "", err
	}
	var v struct {
		Version string `json:"Version"`
	}
	if err := json.Unmarshal(body, &v); err != nil {
		return "", fmt.Errorf("decode /version: %w", err)
	}
	return v.Version, nil
}

// writeGuestFile writes a guest-init file through a temporary sibling.
func writeGuestFile(path string, data []byte, mode os.FileMode) error {
	//nolint:forbidigo // a fixed guest path guest-init owns
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	//nolint:forbidigo // a fixed guest path guest-init owns
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return err
	}
	//nolint:forbidigo // a fixed guest path guest-init owns
	return os.Rename(tmp, path)
}

// tailFile is the last n bytes of a file, on one line, or "" when it
// cannot be read.
func tailFile(path string, n int64) string {
	//nolint:forbidigo // guest-init's own log
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	if fi, err := f.Stat(); err == nil && fi.Size() > n {
		_, _ = f.Seek(fi.Size()-n, io.SeekStart)
	}
	b, _ := io.ReadAll(io.LimitReader(f, n))
	return strings.Join(strings.Fields(string(b)), " ")
}
