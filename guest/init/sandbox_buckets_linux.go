//go:build linux

package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/bucketmount"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

const (
	bucketMountTimeout = 8 * time.Second
	// bucketMountReady is the helper's one line of output, once the folder
	// answers.
	bucketMountReady = "ready"
	// bucketHelperOOMScore makes the kernel prefer any customer process.
	bucketHelperOOMScore = "-900"
	// bucketHelperMemory is where the helper collects garbage eagerly; its
	// memory is the session's.
	bucketHelperMemory   = 128 << 20
	bucketRestartWait    = time.Second
	bucketRestartMaxWait = 30 * time.Second
)

// bucketHelper is the process behind one folder.
type bucketHelper struct {
	mount sandboxproto.BucketMount
	reap  func(int) <-chan sandboxExit
	log   *slog.Logger

	mu  sync.Mutex
	pid int
}

// startBucketHelper mounts one folder and keeps it mounted.
func startBucketHelper(m sandboxproto.BucketMount, reap func(int) <-chan sandboxExit, log *slog.Logger) (*bucketHelper, error) {
	//nolint:forbidigo // a mount point vmmd validated, made before the session's commands run
	if err := os.MkdirAll(m.MountPath, 0o755); err != nil {
		return nil, err
	}
	if err := ensureFuseDevice(); err != nil {
		return nil, fmt.Errorf("/dev/fuse: %w", err)
	}
	h := &bucketHelper{mount: m, reap: reap, log: log}
	exit, err := h.start()
	if err != nil {
		return nil, err
	}
	go h.supervise(exit)
	log.Info("sandbox: bucket folder mounted", "position", m.Position, "path", m.MountPath)
	return h, nil
}

// supervise mounts the folder again when its process ends. Files that were
// open then fail; the folder works again.
func (h *bucketHelper) supervise(exit <-chan sandboxExit) {
	wait := bucketRestartWait
	for {
		started := time.Now()
		<-exit
		h.setPID(0)
		if time.Since(started) > bucketRestartMaxWait {
			wait = bucketRestartWait
		}
		for {
			h.log.Warn("sandbox: bucket folder's process ended; mounting it again", "path", h.mount.MountPath)
			time.Sleep(wait)
			wait = min(2*wait, bucketRestartMaxWait)
			_ = unix.Unmount(h.mount.MountPath, unix.MNT_DETACH)
			next, err := h.start()
			if err == nil {
				exit = next
				break
			}
			h.log.Warn("sandbox: bucket folder not mounted", "path", h.mount.MountPath, "err", err)
		}
	}
}

// start runs the helper and waits until the folder answers.
func (h *bucketHelper) start() (<-chan sandboxExit, error) {
	out, in, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer func() { _ = out.Close() }()
	cmd := &exec.Cmd{
		// The image's root may not hold guest-init.
		Path: "/proc/self/exe", Args: []string{bucketMountHelperArg0, strconv.Itoa(h.mount.Position), h.mount.MountPath},
		Env: []string{}, Dir: "/", Stdout: in, Stderr: os.Stderr,
		SysProcAttr: &syscall.SysProcAttr{Setsid: true},
	}
	err = cmd.Start()
	_ = in.Close()
	if err != nil {
		return nil, err
	}
	exit := h.reaped(cmd)
	_ = out.SetReadDeadline(time.Now().Add(bucketMountTimeout))
	line, err := bufio.NewReader(io.LimitReader(out, 4096)).ReadString('\n')
	if line = strings.TrimSpace(line); line != bucketMountReady {
		_ = cmd.Process.Kill()
		if line == "" {
			line = fmt.Sprintf("the mount did not answer: %v", err)
		}
		return nil, errors.New(line)
	}
	h.setPID(cmd.Process.Pid)
	return exit, nil
}

// reaped returns the channel the process's exit arrives on.
func (h *bucketHelper) reaped(cmd *exec.Cmd) <-chan sandboxExit {
	if h.reap != nil {
		return h.reap(cmd.Process.Pid)
	}
	exit := make(chan sandboxExit, 1)
	go func() {
		_ = cmd.Wait()
		exit <- sandboxExit{}
	}()
	return exit
}

// refresh makes the helper forget the names it remembers.
func (h *bucketHelper) refresh() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.pid > 0 {
		_ = syscall.Kill(h.pid, syscall.SIGHUP)
	}
}

func (h *bucketHelper) setPID(pid int) {
	h.mu.Lock()
	h.pid = pid
	h.mu.Unlock()
}

// runBucketMountHelper is the helper process: it serves the folder until it
// is killed. Its first output line is "ready" or what went wrong.
func runBucketMountHelper(args []string) int {
	fail := func(err error) int {
		_, _ = fmt.Fprintln(os.Stdout, err)
		return 1
	}
	if len(args) != 2 {
		return fail(errors.New("usage: position path"))
	}
	position, err := strconv.Atoi(args[0])
	if err != nil {
		return fail(err)
	}
	//nolint:forbidigo // this process's own setting
	if err := os.WriteFile("/proc/self/oom_score_adj", []byte(bucketHelperOOMScore), 0); err != nil {
		slog.Warn("bucket folder: oom score", "err", err)
	}
	debug.SetMemoryLimit(bucketHelperMemory)
	refresh := make(chan os.Signal, 1)
	signal.Notify(refresh, syscall.SIGHUP)
	client := bucketmount.NewClient(position, api.SandboxBucketReadsInFlight, func(context.Context) (net.Conn, error) {
		c, err := dialHostVsock(sandboxproto.BucketHostPort)
		if err != nil {
			return nil, err
		}
		return hostConn{c}, nil
	})
	folder, err := bucketmount.Mount(args[1], sandboxUID, client)
	if err != nil {
		return fail(err)
	}
	if err := folder.WaitMount(); err != nil {
		return fail(err)
	}
	_, _ = fmt.Fprintln(os.Stdout, bucketMountReady)
	_ = os.Stdout.Close()
	go func() {
		for range refresh {
			folder.Refresh()
		}
	}()
	folder.Wait()
	return 0
}

// hostConn is a vsock stream as a net.Conn. The HTTP client closes it to end
// a read, so it needs no deadlines.
type hostConn struct{ *vsockConn }

func (hostConn) LocalAddr() net.Addr              { return hostAddr{} }
func (hostConn) RemoteAddr() net.Addr             { return hostAddr{} }
func (hostConn) SetDeadline(time.Time) error      { return nil }
func (hostConn) SetReadDeadline(time.Time) error  { return nil }
func (hostConn) SetWriteDeadline(time.Time) error { return nil }

type hostAddr struct{}

func (hostAddr) Network() string { return "vsock" }
func (hostAddr) String() string  { return "host" }
