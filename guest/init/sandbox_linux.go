//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// sandboxGuest is set by sandbox mode before it can be captured: its
// commands start only after a restore's reseed (ADR-20261027090013 §2).
var sandboxGuest atomic.Bool

// runSandboxGuest serves a sandbox session until vmmd stops the VM, and
// powers off if the listener fails.
func runSandboxGuest(log *slog.Logger) error {
	if log == nil {
		log = slog.Default()
	}
	defer func() { _ = poweroffExecution() }()
	if err := bringUpLoopback(); err != nil {
		log.Warn("sandbox: loopback unavailable", "err", err)
	} else if err := startOutboundRelay(log); err != nil {
		log.Warn("sandbox: outbound relay unavailable", "err", err)
	}
	// A persistent session's workspace is its volume (ADR-20261122132055
	// §4); a volume that will not mount fails the boot, so the session
	// never writes its workspace to the root instead.
	volume, err := mountSandboxVolume(log)
	if err != nil {
		log.Error("sandbox: workspace volume", "err", err)
		return err
	}
	vols, err := bootNamedVolumes()
	if err != nil {
		log.Error("sandbox: named volumes", "err", err)
		return err
	}
	if err := prepareSandboxDirs(!volumesTakeE2BHome(vols)); err != nil {
		log.Error("sandbox: prepare workspace", "err", err)
		return err
	}
	// Named volumes mount before any command runs; one that does not mount
	// fails the boot (ADR-20261209094558 §2.4).
	if err := mountNamedVolumes(log); err != nil {
		log.Error("sandbox: named volumes", "err", err)
		return err
	}
	archiveExclude, err := readWorkspaceArchiveExclude()
	if err != nil {
		log.Error("sandbox: workspace archive exclusion", "err", err)
		return err
	}
	// A cold-booted session's drive1 is already its plan's size, so grow the
	// filesystem before a template's start command can fill it; vmmd's later
	// grow_workspace then finds nothing to do. A restored session never
	// comes through here: vmmd grows it after the restore.
	if !volume {
		growCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		if _, err := growSandboxLayer(growCtx, log, 0); err != nil {
			log.Warn("sandbox: workspace not grown at boot", "err", err)
		}
		cancel()
	}
	runner := execRunner{uid: sandboxUID, openPTY: openSandboxPTY, setSize: setAppTaskPTYSize, startLimited: startLimitedSandboxCommand}
	if os.Getpid() == 1 {
		runner.reap = startSandboxReaper().wait
	}
	srv := newSandboxServer(sandboxWorkspace, sandboxHome, sandboxUID, runner, log)
	defer srv.commands.closeServiceRestarts()
	srv.workspaceArchiveExclude = archiveExclude
	if srv.namedVolumes, err = bootNamedVolumes(); err != nil {
		return err // already mounted, so never
	}
	srv.docker.onVolume = volume
	srv.briefer = &sandboxBriefer{root: "/", ask: askSandboxHost(dialSandboxCLIHost), memMB: func() int { return sandboxLocalFacts().MemoryTotalMB }, log: log}
	if err := serveSandboxServices(context.Background(), srv, sandboxServicesSocket, log); err != nil {
		log.Warn("sandbox: services socket unavailable", "err", err)
	}
	// A template's ready command gates the listener, so vmmd's wait for the
	// sandbox port is the wait for the template (ADR-20261027090013).
	started, err := startSandboxTemplate(srv, runner, log)
	if err != nil {
		log.Error("sandbox: template startup", "err", err)
		return err
	}
	ln, err := listenGuestVsockBacklog(sandboxproto.VsockPort, sandboxMaxOperations)
	if err != nil {
		log.Error("sandbox: listen", "err", err)
		return err
	}
	defer func() { _ = ln.Close() }()
	sandboxGuest.Store(true)
	if err := listenResumeHook(log); err != nil {
		log.Warn("sandbox: resume listener unavailable", "err", err)
	}
	srv.templateStarted.Store(started)
	srv.ensureBrowserAreas(log)
	guestStage(sandboxReadyStage)
	ctx := context.Background()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return err
			}
			log.Warn("sandbox: accept", "err", err)
			continue
		}
		go srv.serve(ctx, conn)
	}
}

// startSandboxTemplate runs the manifest's start and ready commands, if any,
// and reports whether it ran them. A warm-snapshot capture boots without
// them; the restored session gets them by template_start. A docker
// session's manifest starts Docker first; if it or private access does not come
// up the commands do not run, and vmmd's docker_start or private_start ends
// the session.
func startSandboxTemplate(srv *sandboxServer, runner sandboxRunner, log *slog.Logger) (bool, error) {
	//nolint:forbidigo // the platform-staged manifest decideMode already validated
	data, err := os.ReadFile("/" + sandboxManifestRelativePath)
	if err != nil {
		return false, err
	}
	m, err := parseSandboxManifest(data)
	if err != nil || m.StartCmd == "" && m.ReadyCmd == "" {
		return false, err
	}
	// A brokered session trusts its CA and holds its placeholders before
	// Docker or the commands start; vmmd's egress_trust after the boot finds
	// them installed (ADR-20261208174206 §5).
	trust, brokered, err := readSandboxEgressTrustBoot("/")
	if err != nil {
		return false, err
	}
	if brokered {
		req := sandboxproto.Request{Op: sandboxproto.OpEgressTrust, EgressCA: trust.EgressCA, Env: trust.Env, DockerAuths: trust.DockerAuths}
		if err := req.Validate(); err != nil {
			return false, fmt.Errorf("%s: %w", sandboxEgressTrustBootRelativePath, err)
		}
		if _, err := srv.egressTrust(req); err != nil {
			return false, err
		}
	}
	if !srv.privateAtBoot("/") {
		return false, nil
	}
	boot, docker, err := readSandboxDockerBoot("/")
	if err != nil {
		return false, err
	}
	if docker && !srv.startDockerAtBoot(context.Background(), boot.RegistryMirror, time.Duration(api.SandboxDockerReadyTimeoutSec)*time.Second) {
		return false, nil
	}
	//nolint:forbidigo // a fixed guest log path guest-init owns
	out, err := os.OpenFile(sandboxStartLog, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return false, err
	}
	return true, runSandboxStartup(context.Background(), runner, m, sandboxWorkspace, sandboxHome, srv.commandEnv(nil), out, log)
}

// prepareSandboxDirs makes the workspace and the user's home, both owned by
// the session's user, and the link to the home at E2B's path when linkHome.
func prepareSandboxDirs(linkHome bool) error {
	for _, dir := range []string{sandboxWorkspace, sandboxHome} {
		//nolint:forbidigo // fixed guest directories guest-init owns, not customer paths
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		//nolint:forbidigo // fixed guest directories guest-init owns, not customer paths
		if err := os.Chown(dir, sandboxUID, sandboxUID); err != nil {
			return err
		}
	}
	return linkE2BHome(sandboxE2BHome, sandboxHome, linkHome)
}

// openSandboxPTY allocates a terminal owned by uid.
func openSandboxPTY(uid int) (*os.File, *os.File, error) {
	return openAppTaskPTY(&syscall.Credential{Uid: uint32(uid), Gid: uint32(uid)})
}

// sandboxReaper is PID 1's only wait4(-1) in a session: many commands run at
// once, so each would otherwise reap the others' exits. It hands each exit
// to the command that waits for its pid; orphans it adopted are reaped and
// dropped. An exit that arrives before its command waits is kept for it.
type sandboxReaper struct {
	mu      sync.Mutex
	waiters map[int]chan sandboxExit
	early   map[int]sandboxExit
	// wake tells a reaper with no children that a command started.
	wake chan struct{}
}

// maxEarlyExits bounds the exits kept for commands not yet waiting, which
// also holds orphans' exits until it is full.
const maxEarlyExits = 1024

func startSandboxReaper() *sandboxReaper {
	r := &sandboxReaper{waiters: map[int]chan sandboxExit{}, early: map[int]sandboxExit{}, wake: make(chan struct{}, 1)}
	go r.loop()
	return r
}

func (r *sandboxReaper) loop() {
	for {
		var status syscall.WaitStatus
		var usage syscall.Rusage
		pid, err := syscall.Wait4(-1, &status, 0, &usage)
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if errors.Is(err, syscall.ECHILD) {
			// No child: sleep until a command starts, without polling.
			<-r.wake
			continue
		}
		if err != nil || pid <= 0 {
			continue
		}
		lastProgramExit.Store(time.Now().UnixNano())
		r.deliver(pid, exitFromStatus(status, &usage))
	}
}

func (r *sandboxReaper) deliver(pid int, exit sandboxExit) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if ch, ok := r.waiters[pid]; ok {
		delete(r.waiters, pid)
		ch <- exit
		return
	}
	if len(r.early) >= maxEarlyExits {
		for old := range r.early {
			delete(r.early, old)
			break
		}
	}
	r.early[pid] = exit
}

// wait returns the channel pid's exit arrives on. A runner calls it right
// after starting pid, which also wakes a reaper that had no children.
func (r *sandboxReaper) wait(pid int) <-chan sandboxExit {
	select {
	case r.wake <- struct{}{}:
	default:
	}
	ch := make(chan sandboxExit, 1)
	r.mu.Lock()
	defer r.mu.Unlock()
	if exit, ok := r.early[pid]; ok {
		delete(r.early, pid)
		ch <- exit
		return ch
	}
	r.waiters[pid] = ch
	return ch
}
